package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	code := fn()
	_ = w.Close()
	os.Stdout = old

	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	_ = r.Close()
	return code, buf.String()
}

func TestStatsCLIRunningAndStopped(t *testing.T) {
	tmpDir, err := os.MkdirTemp("/tmp", "op-stats-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	sock := filepath.Join(tmpDir, "d.sock")
	dbPath := filepath.Join(tmpDir, "analytics.db")
	cfgPath := filepath.Join(tmpDir, "config.json")

	t.Setenv("OP_CACHE_SOCK", sock)
	t.Setenv("OP_CACHE_ANALYTICS_DB", dbPath)
	t.Setenv("OP_CACHE_CONFIG", cfgPath)
	t.Setenv("OP_CACHE_SSH_CONFIG", "none")

	cfg := config.Default()
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}

	// 1. `stats path` prints configured DB path.
	code, out := captureStdout(t, func() int { return runCLI([]string{"stats", "path"}) })
	if code != 0 || strings.TrimSpace(out) != dbPath {
		t.Fatalf("stats path: code=%d out=%q want=%q", code, out, dbPath)
	}

	// 2. Start daemon and generate 1 miss + 1 hit.
	d := cache.NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("d.Start: %v", err)
	}
	client := cache.NewClient(sock)
	res, _, tok, err := client.Acquire("cli-test-key")
	if err != nil || res != cache.AcquireMiss {
		t.Fatalf("Acquire miss: res=%v err=%v", res, err)
	}
	if err := client.PutWithHint("cli-test-key", tok, time.Hour, []byte("val"), "op read", "op://Dev/App/secret"); err != nil {
		t.Fatalf("PutWithHint: %v", err)
	}
	res, _, _, err = client.Acquire("cli-test-key")
	if err != nil || res != cache.AcquireHit {
		t.Fatalf("Acquire hit: res=%v err=%v", res, err)
	}

	// 3. `stats --json` while daemon is running.
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "--days=7", "--json"}) })
	if code != 0 {
		t.Fatalf("stats --json running failed: code=%d out=%s", code, out)
	}
	var rep analytics.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal stats json: %v\nout=%s", err, out)
	}
	if rep.Summary.Hits != 1 || rep.Summary.Misses != 1 || rep.EventCount != 2 {
		t.Fatalf("unexpected running stats report: %+v", rep)
	}

	// 4. `stats export --format=csv` while daemon is running (triggers flush before streaming).
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "export", "--days=7", "--format=csv"}) })
	if code != 0 {
		t.Fatalf("stats export csv failed: code=%d", code)
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(rows) != 3 { // header + 2 events
		t.Fatalf("expected 3 csv rows, got %d err=%v out=%q", len(rows), err, out)
	}

	// 5. Stop daemon and verify `stats --json` still reads persisted SQLite directly!
	d.Stop()
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "--days=30", "--json"}) })
	if code != 0 {
		t.Fatalf("stats --json stopped failed: code=%d", code)
	}
	var repStopped analytics.Report
	if err := json.Unmarshal([]byte(out), &repStopped); err != nil {
		t.Fatalf("unmarshal stopped stats json: %v", err)
	}
	if repStopped.Lifetime.Hits != 1 || repStopped.Lifetime.Misses != 1 {
		t.Fatalf("expected persisted lifetime hits=1 misses=1 after daemon stop, got %+v", repStopped.Lifetime)
	}

	// 6. `stats reset events-only` (missing --) MUST fail with exit code 2 and NOT wipe data!
	code, _ = captureStdout(t, func() int { return runCLI([]string{"stats", "reset", "events-only"}) })
	if code != 2 {
		t.Fatalf("expected stats reset with unexpected positional arg to return 2, got %d", code)
	}
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "--json"}) })
	var repStillIntact analytics.Report
	_ = json.Unmarshal([]byte(out), &repStillIntact)
	if repStillIntact.Lifetime.Hits != 1 || repStillIntact.EventCount != 2 {
		t.Fatalf("expected bad stats reset arg to preserve data, got hits=%d events=%d", repStillIntact.Lifetime.Hits, repStillIntact.EventCount)
	}

	// 7. `stats reset --events-only` when stopped preserves daily_stats, full reset clears all.
	code, _ = captureStdout(t, func() int { return runCLI([]string{"stats", "reset", "--events-only"}) })
	if code != 0 {
		t.Fatalf("stats reset --events-only failed: code=%d", code)
	}
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "--json"}) })
	if code != 0 {
		t.Fatalf("stats --json after events-only reset failed")
	}
	var repAfterEvents analytics.Report
	_ = json.Unmarshal([]byte(out), &repAfterEvents)
	if repAfterEvents.EventCount != 0 || repAfterEvents.Lifetime.Hits != 1 {
		t.Fatalf("expected events=0 and lifetime hits=1 preserved, got events=%d hits=%d",
			repAfterEvents.EventCount, repAfterEvents.Lifetime.Hits)
	}

	code, _ = captureStdout(t, func() int { return runCLI([]string{"stats", "reset"}) })
	if code != 0 {
		t.Fatalf("stats reset failed: code=%d", code)
	}
	code, out = captureStdout(t, func() int { return runCLI([]string{"stats", "--json"}) })
	var repCleared analytics.Report
	_ = json.Unmarshal([]byte(out), &repCleared)
	if repCleared.Lifetime.Hits != 0 || repCleared.Lifetime.Misses != 0 || len(repCleared.Daily) != 0 {
		t.Fatalf("expected everything cleared after full reset, got %+v", repCleared)
	}

	// 7. Unknown stats subcommand must return exit code 2 (not silently print default report).
	code, _ = captureStdout(t, func() int { return runCLI([]string{"stats", "exprt"}) })
	if code != 2 {
		t.Fatalf("expected unknown stats subcommand to return 2, got %d", code)
	}

	// 8. Negative --analytics-retention-days must fail validation instead of being silently ignored.
	code, _ = captureStdout(t, func() int { return runCLI([]string{"config", "set", "--analytics-retention-days=-5"}) })
	if code == 0 {
		t.Fatalf("expected negative --analytics-retention-days to fail validation, got code 0")
	}
}
