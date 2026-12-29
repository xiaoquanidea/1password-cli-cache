package analytics

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStoreRecordFlushHydrateAndRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "analytics.db")
	now := time.Now().Truncate(time.Second)
	yesterday := now.AddDate(0, 0, -1)

	st, err := Open(dbPath, Options{
		RetentionDays:    90,
		RecordTargetHint: true,
		FlushInterval:    50 * time.Millisecond,
		BatchSize:        10,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Verify 0600 permissions on DB file.
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat db: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms on db, got %o", info.Mode().Perm())
	}

	// Yesterday events + today events across op (snapshot/ondemand), ssh, and daemon preauth.
	st.Record(EventRecord{
		Timestamp:  yesterday.Unix(),
		Channel:    "op",
		Outcome:    "hit",
		HitSource:  "snapshot",
		Caller:     "claude",
		Command:    "op read",
		TargetHint: "Prod DB",
		SizeBytes:  128,
	})
	st.Record(EventRecord{
		Timestamp:  yesterday.Unix() + 1,
		Channel:    "op",
		Outcome:    "miss",
		Caller:     "claude",
		Command:    "op item get",
		TargetHint: "Staging API",
		MissReason: "no_snapshot",
	})
	st.Record(EventRecord{
		Timestamp:  now.Unix() - 10,
		Channel:    "op",
		Outcome:    "hit",
		HitSource:  "ondemand",
		Caller:     "codex",
		Command:    "op item get",
		TargetHint: "Staging API",
		SizeBytes:  256,
	})
	st.Record(EventRecord{
		Timestamp:  now.Unix() - 5,
		Channel:    "ssh",
		Outcome:    "hit",
		HitSource:  "ssh_key",
		Caller:     "git",
		Command:    "ssh-agent sign",
		TargetHint: "Work Key · github.com",
		SizeBytes:  64,
	})
	st.Record(EventRecord{
		Timestamp:  now.Unix() - 3,
		Channel:    "ssh",
		Outcome:    "miss",
		Caller:     "ssh",
		Command:    "ssh-agent sign",
		TargetHint: "Unknown Key",
		MissReason: "ssh_key_not_cached",
	})
	st.Record(EventRecord{
		Timestamp: now.Unix() - 1,
		Channel:   "daemon",
		Outcome:   "preauth",
		Caller:    "App",
		Command:   "preauth",
		SizeBytes: 1024,
	})

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify full hydration across restart.
	st2, err := Open(dbPath, Options{
		RetentionDays:    90,
		RecordTargetHint: true,
	})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer st2.Close()

	hy, err := st2.Hydrate(now, 300)
	if err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if hy.Hits != 3 || hy.Misses != 2 {
		t.Fatalf("expected lifetime hits=3 misses=2, got hits=%d misses=%d", hy.Hits, hy.Misses)
	}
	if hy.TodayHits != 2 || hy.TodayMisses != 1 {
		t.Fatalf("expected today hits=2 misses=1, got hits=%d misses=%d", hy.TodayHits, hy.TodayMisses)
	}
	if len(hy.Recent) != 6 {
		t.Fatalf("expected 6 recent events, got %d", len(hy.Recent))
	}
	if hy.Recent[0].Timestamp > hy.Recent[len(hy.Recent)-1].Timestamp {
		t.Fatalf("expected recent events in chronological order")
	}

	// Verify multi-day report breakdown.
	rep, err := st2.QueryReport(now, 7)
	if err != nil {
		t.Fatalf("QueryReport: %v", err)
	}
	if len(rep.Daily) != 2 {
		t.Fatalf("expected 2 daily rows, got %d", len(rep.Daily))
	}
	if rep.Summary.OpSnapshotHits != 1 || rep.Summary.OpOndemandHits != 1 || rep.Summary.SSHHits != 1 || rep.Summary.SSHMisses != 1 || rep.Summary.PreauthCount != 1 {
		t.Fatalf("unexpected channel breakdown: %+v", rep.Summary)
	}
	if rep.Summary.BytesServed != 128+256+64 {
		t.Fatalf("expected bytes_served=448, got %d", rep.Summary.BytesServed)
	}
	if len(rep.TopCallers) == 0 || rep.TopCallers[0].Name != "claude" || rep.TopCallers[0].Total != 2 {
		t.Fatalf("unexpected top callers: %+v", rep.TopCallers)
	}
	if len(rep.MissReasons) != 2 {
		t.Fatalf("expected 2 miss reasons, got %+v", rep.MissReasons)
	}
}

func TestPruneDeletesOldEventsButPreservesDailyStats(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "analytics.db")
	now := time.Now().Truncate(time.Second)
	old := now.AddDate(0, 0, -120)

	st, err := Open(dbPath, Options{
		RetentionDays:    0, // insert old event without auto-pruning on Open
		RecordTargetHint: true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	st.Record(EventRecord{
		Timestamp: old.Unix(),
		Channel:   "op",
		Outcome:   "hit",
		HitSource: "snapshot",
		Caller:    "old-script",
		Command:   "op read",
	})
	st.Record(EventRecord{
		Timestamp: now.Unix(),
		Channel:   "op",
		Outcome:   "hit",
		HitSource: "ondemand",
		Caller:    "new-script",
		Command:   "op read",
	})
	st.Flush()

	deleted, err := st.Prune(now, 90)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 old event pruned, got %d", deleted)
	}

	rep, err := st.QueryReport(now, 0)
	if err != nil {
		t.Fatalf("QueryReport: %v", err)
	}
	if rep.EventCount != 1 {
		t.Fatalf("expected 1 remaining event, got %d", rep.EventCount)
	}
	// Permanent daily_stats MUST still contain both days!
	if rep.Lifetime.Hits != 2 || len(rep.Daily) != 2 {
		t.Fatalf("expected daily_stats preserved across prune (lifetime hits=2, days=2), got hits=%d days=%d", rep.Lifetime.Hits, len(rep.Daily))
	}
}

func TestTargetHintPrivacyRedaction(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "analytics.db")
	now := time.Now().Truncate(time.Second)

	st, err := Open(dbPath, Options{
		RetentionDays:    90,
		RecordTargetHint: false,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	st.Record(EventRecord{
		Timestamp:  now.Unix(),
		Channel:    "op",
		Outcome:    "hit",
		HitSource:  "snapshot",
		Caller:     "claude",
		Command:    "op read",
		TargetHint: "Top Secret Prod Key",
	})
	st.Flush()

	hy, err := st.Hydrate(now, 10)
	if err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if len(hy.Recent) != 1 || hy.Recent[0].TargetHint != "" {
		t.Fatalf("expected target_hint redacted when disabled, got %+v", hy.Recent)
	}
}

func TestCorruptDatabaseQuarantineAndRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "analytics.db")
	if err := os.WriteFile(dbPath, []byte("this is definitely not a valid sqlite database file"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	st, err := Open(dbPath, Options{RetentionDays: 90, RecordTargetHint: true})
	if err != nil {
		t.Fatalf("Open should auto-recover corrupt db, got err: %v", err)
	}
	defer st.Close()

	st.Record(EventRecord{
		Timestamp: time.Now().Unix(),
		Channel:   "op",
		Outcome:   "hit",
		HitSource: "snapshot",
		Caller:    "test",
		Command:   "op read",
	})
	st.Flush()

	// Ensure backup file was created.
	matches, _ := filepath.Glob(dbPath + ".corrupt.*")
	if len(matches) == 0 {
		t.Fatalf("expected quarantined .corrupt backup file next to %s", dbPath)
	}
	rep, err := st.QueryReport(time.Now(), 7)
	if err != nil || rep.Lifetime.Hits != 1 {
		t.Fatalf("expected recovered db to accept writes, rep=%+v err=%v", rep, err)
	}
}

func TestConcurrentWritesAndResetAndExport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "analytics.db")
	now := time.Now().Truncate(time.Second)

	st, err := Open(dbPath, Options{
		RetentionDays:    90,
		RecordTargetHint: true,
		FlushInterval:    20 * time.Millisecond,
		BatchSize:        15,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				st.Record(EventRecord{
					Timestamp:  now.Unix(),
					Channel:    "op",
					Outcome:    "hit",
					HitSource:  "snapshot",
					Caller:     "worker",
					Command:    "op read",
					TargetHint: "Shared Item",
					SizeBytes:  10,
				})
			}
		}(w)
	}
	wg.Wait()
	st.Flush()

	rep, err := st.QueryReport(now, 7)
	if err != nil {
		t.Fatalf("QueryReport: %v", err)
	}
	wantTotal := uint64(workers * perWorker)
	if rep.Lifetime.Hits != wantTotal || rep.EventCount != int64(wantTotal) {
		t.Fatalf("expected %d hits/events, got hits=%d events=%d", wantTotal, rep.Lifetime.Hits, rep.EventCount)
	}

	// Test CSV export.
	var csvBuf bytes.Buffer
	n, err := st.ExportEvents(&csvBuf, now, 7, "csv")
	if err != nil || n != int(wantTotal) {
		t.Fatalf("ExportEvents csv: n=%d err=%v", n, err)
	}
	rows, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil || len(rows) != int(wantTotal)+1 {
		t.Fatalf("expected %d csv rows incl header, got %d err=%v", wantTotal+1, len(rows), err)
	}

	// Test JSONL export.
	var jsonlBuf bytes.Buffer
	n, err = st.ExportEvents(&jsonlBuf, now, 7, "jsonl")
	if err != nil || n != int(wantTotal) {
		t.Fatalf("ExportEvents jsonl: n=%d err=%v", n, err)
	}
	lines := strings.Split(strings.TrimSpace(jsonlBuf.String()), "\n")
	if len(lines) != int(wantTotal) {
		t.Fatalf("expected %d jsonl lines, got %d", wantTotal, len(lines))
	}
	var parsed EventRecord
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil || parsed.Caller != "worker" {
		t.Fatalf("unexpected jsonl line: %s (err=%v)", lines[0], err)
	}

	// Test events-only reset preserves daily_stats.
	if err := st.Reset(true); err != nil {
		t.Fatalf("Reset(eventsOnly=true): %v", err)
	}
	repAfterEventsReset, err := st.QueryReport(now, 7)
	if err != nil {
		t.Fatalf("QueryReport after events reset: %v", err)
	}
	if repAfterEventsReset.EventCount != 0 || repAfterEventsReset.Lifetime.Hits != wantTotal {
		t.Fatalf("expected events=0 and lifetime hits=%d preserved, got events=%d hits=%d",
			wantTotal, repAfterEventsReset.EventCount, repAfterEventsReset.Lifetime.Hits)
	}

	// Test full reset clears both tables.
	if err := st.Reset(false); err != nil {
		t.Fatalf("Reset(eventsOnly=false): %v", err)
	}
	repAfterFullReset, err := st.QueryReport(now, 7)
	if err != nil {
		t.Fatalf("QueryReport after full reset: %v", err)
	}
	if repAfterFullReset.EventCount != 0 || repAfterFullReset.Lifetime.Hits != 0 || len(repAfterFullReset.Daily) != 0 {
		t.Fatalf("expected everything cleared, got %+v", repAfterFullReset)
	}
}
