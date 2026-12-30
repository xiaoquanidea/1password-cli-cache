package analytics

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

const (
	SchemaVersion         = 1
	defaultFlushInterval  = 2 * time.Second
	defaultBatchSize      = 50
	defaultQueueCapacity  = 1024
	pruneInterval         = 6 * time.Hour
	estimatedTouchIDSecs  = 2 // conservative seconds saved per avoided Touch ID prompt
	defaultTopLimit       = 10
	defaultHourlyWindowHr = 36
)

// EventRecord represents a single sanitized audit/telemetry event persisted to SQLite.
// Secret values or ciphertexts are never recorded.
type EventRecord struct {
	ID          int64  `json:"id,omitempty"`
	Timestamp   int64  `json:"ts"`
	TimeRFC3339 string `json:"timestamp,omitempty"`
	Day         string `json:"day"`
	Hour        string `json:"hour"`
	Channel     string `json:"channel"`              // "op", "ssh", "daemon"
	Outcome     string `json:"outcome"`              // "hit", "miss", "preauth", "clear", "delete", "keep"
	HitSource   string `json:"hit_source,omitempty"` // "snapshot", "ondemand", "ssh_key"
	Caller      string `json:"caller"`
	Command     string `json:"command"`
	TargetHint  string `json:"target_hint,omitempty"`
	MissReason  string `json:"miss_reason,omitempty"`
	SizeBytes   int    `json:"size_bytes,omitempty"`
}

// DailyStat holds permanent per-day aggregated metrics (retained even after detailed events are pruned).
type DailyStat struct {
	Day            string `json:"day"`
	Hits           uint64 `json:"hits"`
	Misses         uint64 `json:"misses"`
	OpSnapshotHits uint64 `json:"op_snapshot_hits"`
	OpOndemandHits uint64 `json:"op_ondemand_hits"`
	SSHHits        uint64 `json:"ssh_hits"`
	SSHMisses      uint64 `json:"ssh_misses"`
	PreauthCount   uint64 `json:"preauth_count"`
	BytesServed    int64  `json:"bytes_served"`
}

// BreakdownItem summarizes hits/misses for a single caller or target_hint.
type BreakdownItem struct {
	Name   string `json:"name"`
	Hits   uint64 `json:"hits"`
	Misses uint64 `json:"misses"`
	Total  uint64 `json:"total"`
}

// ReasonCount summarizes miss counts grouped by miss_reason.
type ReasonCount struct {
	Reason string `json:"reason"`
	Count  uint64 `json:"count"`
}

// ReportSummary aggregates counters over a query window (or lifetime).
type ReportSummary struct {
	Hits                  uint64  `json:"hits"`
	Misses                uint64  `json:"misses"`
	HitRate               float64 `json:"hit_rate"`
	OpSnapshotHits        uint64  `json:"op_snapshot_hits"`
	OpOndemandHits        uint64  `json:"op_ondemand_hits"`
	SSHHits               uint64  `json:"ssh_hits"`
	SSHMisses             uint64  `json:"ssh_misses"`
	PreauthCount          uint64  `json:"preauth_count"`
	BytesServed           int64   `json:"bytes_served"`
	ActiveDays            int     `json:"active_days"`
	EstimatedSavedSeconds int64   `json:"estimated_saved_seconds"`
}

// Report is the structured analytics payload returned by both IPC and CLI.
type Report struct {
	DBPath        string          `json:"db_path"`
	Days          int             `json:"days"` // 0 = all time
	FromDay       string          `json:"from_day,omitempty"`
	ToDay         string          `json:"to_day,omitempty"`
	GeneratedAt   string          `json:"generated_at"`
	Summary       ReportSummary   `json:"summary"`
	Lifetime      ReportSummary   `json:"lifetime"`
	Daily         []DailyStat     `json:"daily"`
	TopCallers    []BreakdownItem `json:"top_callers"`
	TopTargets    []BreakdownItem `json:"top_targets"`
	MissReasons   []ReasonCount   `json:"miss_reasons"`
	EventCount    int64           `json:"event_count"`
	RetentionDays int             `json:"retention_days"`
}

// HydratedState restores daemon in-memory counters, hourly chart buckets, and recent events on startup.
type HydratedState struct {
	Hits        uint64
	Misses      uint64
	TodayDate   string
	TodayHits   uint64
	TodayMisses uint64
	Hourly      map[string][2]uint64 // "2006-01-02T15" -> [hits, misses]
	Recent      []EventRecord        // chronological oldest -> newest
}

// Options configures a Store instance.
type Options struct {
	RetentionDays    int
	RecordTargetHint bool
	ReadOnly         bool
	FlushInterval    time.Duration
	BatchSize        int
}

type writeOp struct {
	ev    *EventRecord
	flush chan struct{}
}

// Store persists non-sensitive cache telemetry to a local SQLite database using
// WAL mode and an asynchronous single-writer batching loop so hot paths never block on disk I/O.
type Store struct {
	path     string
	readOnly bool

	dbMu sync.Mutex
	db   *sqliteDB

	retentionDays    atomic.Int64
	recordTargetHint atomic.Bool
	dropped          atomic.Uint64

	flushInterval time.Duration
	batchSize     int

	queue     chan writeOp
	stopCh    chan struct{}
	doneCh    chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
}

// DefaultDBPath returns ~/.local/share/1password-cli-cache/analytics.db.
func DefaultDBPath() string {
	home, err := config.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("1password-cli-cache-%d", os.Getuid()), "analytics.db")
	}
	return filepath.Join(home, ".local", "share", "1password-cli-cache", "analytics.db")
}

// ResolveDBPath returns OP_CACHE_ANALYTICS_DB if set ("none"/"off" disables persistence),
// otherwise DefaultDBPath().
func ResolveDBPath() string {
	if custom := strings.TrimSpace(os.Getenv("OP_CACHE_ANALYTICS_DB")); custom != "" {
		if strings.EqualFold(custom, "none") || strings.EqualFold(custom, "off") {
			return ""
		}
		return custom
	}
	return DefaultDBPath()
}

// Open initializes (or opens read-only) the SQLite analytics store.
// In read-write mode, corrupt databases are automatically quarantined (.corrupt.<ts>) and recreated.
func Open(path string, opts Options) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("empty analytics db path")
	}
	flushInterval := opts.FlushInterval
	if flushInterval <= 0 {
		flushInterval = defaultFlushInterval
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}

	if opts.ReadOnly {
		db, err := openSQLite(path, true)
		if err != nil {
			return nil, err
		}
		s := &Store{
			path:          path,
			readOnly:      true,
			db:            db,
			flushInterval: flushInterval,
			batchSize:     batchSize,
		}
		s.retentionDays.Store(int64(opts.RetentionDays))
		s.recordTargetHint.Store(opts.RecordTargetHint)
		return s, nil
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create analytics dir: %w", err)
	}
	_ = os.Chmod(dir, 0o700)

	db, err := openAndInitWritable(path)
	if err != nil {
		// Automatically quarantine corrupt/unreadable DB files and start fresh so daemon startup is never blocked.
		if errors.Is(err, errSQLiteCorrupt) || looksCorruptError(err) {
			quarantineCorruptDB(path)
			db, err = openAndInitWritable(path)
		}
		if err != nil {
			return nil, err
		}
	}
	hardenDBPerms(path)

	s := &Store{
		path:          path,
		readOnly:      false,
		db:            db,
		flushInterval: flushInterval,
		batchSize:     batchSize,
		queue:         make(chan writeOp, defaultQueueCapacity),
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
	s.retentionDays.Store(int64(opts.RetentionDays))
	s.recordTargetHint.Store(opts.RecordTargetHint)

	if opts.RetentionDays > 0 {
		_, _ = s.pruneLocked(time.Now(), opts.RetentionDays)
	}

	go s.writerLoop()
	return s, nil
}

func openAndInitWritable(path string) (*sqliteDB, error) {
	db, err := openSQLite(path, false)
	if err != nil {
		return nil, err
	}
	if err := initSchemaAndPragmas(db); err != nil {
		_ = db.close()
		return nil, err
	}
	return db, nil
}

func initSchemaAndPragmas(db *sqliteDB) error {
	if err := db.exec(`PRAGMA journal_mode = WAL;`); err != nil {
		return err
	}
	if err := db.exec(`PRAGMA synchronous = NORMAL;`); err != nil {
		return err
	}
	if err := db.exec(`PRAGMA temp_store = MEMORY;`); err != nil {
		return err
	}

	// Quick integrity check detects corrupted pages early without full table scan overhead.
	st, err := db.prepare(`PRAGMA quick_check(1);`)
	if err != nil {
		return err
	}
	hasRow, stepErr := st.step()
	result := ""
	if hasRow {
		result = strings.ToLower(strings.TrimSpace(st.columnText(0)))
	}
	st.finalize()
	if stepErr != nil {
		return stepErr
	}
	if result != "" && result != "ok" {
		return fmt.Errorf("%w: quick_check=%s", errSQLiteCorrupt, result)
	}

	ddl := `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_stats (
	day              TEXT PRIMARY KEY,
	hits             INTEGER NOT NULL DEFAULT 0,
	misses           INTEGER NOT NULL DEFAULT 0,
	op_snapshot_hits INTEGER NOT NULL DEFAULT 0,
	op_ondemand_hits INTEGER NOT NULL DEFAULT 0,
	ssh_hits         INTEGER NOT NULL DEFAULT 0,
	ssh_misses       INTEGER NOT NULL DEFAULT 0,
	preauth_count    INTEGER NOT NULL DEFAULT 0,
	bytes_served     INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS events (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	ts          INTEGER NOT NULL,
	day         TEXT    NOT NULL,
	hour        TEXT    NOT NULL,
	channel     TEXT    NOT NULL,
	outcome     TEXT    NOT NULL,
	hit_source  TEXT    NOT NULL DEFAULT '',
	caller      TEXT    NOT NULL DEFAULT '',
	command     TEXT    NOT NULL DEFAULT '',
	target_hint TEXT    NOT NULL DEFAULT '',
	miss_reason TEXT    NOT NULL DEFAULT '',
	size_bytes  INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_events_ts          ON events(ts);
CREATE INDEX IF NOT EXISTS idx_events_day_outcome ON events(day, outcome);
CREATE INDEX IF NOT EXISTS idx_events_hour        ON events(hour);

INSERT OR REPLACE INTO meta(key, value) VALUES ('schema_version', '1');
`
	return db.exec(ddl)
}

func looksCorruptError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not a database") ||
		strings.Contains(msg, "malformed") ||
		strings.Contains(msg, "corrupt")
}

func quarantineCorruptDB(path string) {
	ts := time.Now().Format("20060102-150405")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src := path + suffix
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, fmt.Sprintf("%s.corrupt.%s%s", path, ts, suffix))
		}
	}
}

func hardenDBPerms(path string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(path+suffix, 0o600)
	}
}

// Path returns the database file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// DroppedCount returns how many events were dropped because the async queue was full.
func (s *Store) DroppedCount() uint64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

// UpdateOptions updates runtime retention and target-hint privacy settings without reopening the DB.
func (s *Store) UpdateOptions(retentionDays int, recordTargetHint bool) {
	if s == nil {
		return
	}
	s.retentionDays.Store(int64(retentionDays))
	s.recordTargetHint.Store(recordTargetHint)
}

// Record enqueues an event asynchronously for batched persistence. Never blocks the caller.
func (s *Store) Record(ev EventRecord) {
	if s == nil || s.readOnly || s.closed.Load() {
		return
	}
	if ev.Timestamp == 0 {
		now := time.Now()
		ev.Timestamp = now.Unix()
		if ev.Day == "" {
			ev.Day = now.Format("2006-01-02")
		}
		if ev.Hour == "" {
			ev.Hour = now.Format("2006-01-02T15")
		}
	} else {
		t := time.Unix(ev.Timestamp, 0).In(time.Local)
		if ev.Day == "" {
			ev.Day = t.Format("2006-01-02")
		}
		if ev.Hour == "" {
			ev.Hour = t.Format("2006-01-02T15")
		}
	}
	if ev.Channel == "" {
		ev.Channel = "op"
	}
	if ev.Caller == "" {
		ev.Caller = "op"
	}
	if ev.Command == "" {
		ev.Command = "op"
	}
	if !s.recordTargetHint.Load() {
		ev.TargetHint = ""
	}

	evCopy := ev
	select {
	case s.queue <- writeOp{ev: &evCopy}:
	default:
		s.dropped.Add(1)
	}
}

// Flush synchronously waits until all previously enqueued events are committed to SQLite.
func (s *Store) Flush() {
	if s == nil || s.readOnly || s.closed.Load() {
		return
	}
	ch := make(chan struct{})
	select {
	case s.queue <- writeOp{flush: ch}:
	case <-s.doneCh:
		return
	}
	select {
	case <-ch:
	case <-s.doneCh:
	}
}

// Close flushes all pending events, runs WAL checkpoint(TRUNCATE), and closes SQLite cleanly.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if !s.readOnly && s.stopCh != nil {
			close(s.stopCh)
			<-s.doneCh
		}
		s.dbMu.Lock()
		defer s.dbMu.Unlock()
		if s.db != nil {
			if !s.readOnly {
				_ = s.db.exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
			}
			closeErr = s.db.close()
			s.db = nil
		}
	})
	return closeErr
}

func (s *Store) writerLoop() {
	defer close(s.doneCh)

	flushTicker := time.NewTicker(s.flushInterval)
	defer flushTicker.Stop()

	pruneTicker := time.NewTicker(pruneInterval)
	defer pruneTicker.Stop()

	batch := make([]EventRecord, 0, s.batchSize)
	waiters := make([]chan struct{}, 0, 4)

	commit := func() {
		if len(batch) > 0 {
			s.dbMu.Lock()
			_ = s.insertBatchLocked(batch)
			hardenDBPerms(s.path)
			s.dbMu.Unlock()
			batch = batch[:0]
		}
		for _, w := range waiters {
			close(w)
		}
		waiters = waiters[:0]
	}

	for {
		select {
		case op := <-s.queue:
			if op.ev != nil {
				batch = append(batch, *op.ev)
				if len(batch) >= s.batchSize {
					commit()
				}
			}
			if op.flush != nil {
				waiters = append(waiters, op.flush)
				commit()
			}
		case <-flushTicker.C:
			if len(batch) > 0 || len(waiters) > 0 {
				commit()
			}
		case now := <-pruneTicker.C:
			commit()
			if days := int(s.retentionDays.Load()); days > 0 {
				s.dbMu.Lock()
				_, _ = s.pruneLocked(now, days)
				s.dbMu.Unlock()
			}
		case <-s.stopCh:
			// Drain every item already queued before shutdown.
			for {
				select {
				case op := <-s.queue:
					if op.ev != nil {
						batch = append(batch, *op.ev)
					}
					if op.flush != nil {
						waiters = append(waiters, op.flush)
					}
				default:
					commit()
					return
				}
			}
		}
	}
}

func (s *Store) insertBatchLocked(batch []EventRecord) error {
	if s.db == nil || len(batch) == 0 {
		return nil
	}
	if err := s.db.exec(`BEGIN IMMEDIATE;`); err != nil {
		return err
	}

	evStmt, err := s.db.prepare(`
INSERT INTO events(ts, day, hour, channel, outcome, hit_source, caller, command, target_hint, miss_reason, size_bytes)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);`)
	if err != nil {
		_ = s.db.exec(`ROLLBACK;`)
		return err
	}
	defer evStmt.finalize()

	dailyStmt, err := s.db.prepare(`
INSERT INTO daily_stats(day, hits, misses, op_snapshot_hits, op_ondemand_hits, ssh_hits, ssh_misses, preauth_count, bytes_served)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(day) DO UPDATE SET
	hits             = hits + excluded.hits,
	misses           = misses + excluded.misses,
	op_snapshot_hits = op_snapshot_hits + excluded.op_snapshot_hits,
	op_ondemand_hits = op_ondemand_hits + excluded.op_ondemand_hits,
	ssh_hits         = ssh_hits + excluded.ssh_hits,
	ssh_misses       = ssh_misses + excluded.ssh_misses,
	preauth_count    = preauth_count + excluded.preauth_count,
	bytes_served     = bytes_served + excluded.bytes_served;`)
	if err != nil {
		_ = s.db.exec(`ROLLBACK;`)
		return err
	}
	defer dailyStmt.finalize()

	for _, ev := range batch {
		evStmt.reset()
		_ = evStmt.bindInt64(1, ev.Timestamp)
		_ = evStmt.bindText(2, ev.Day)
		_ = evStmt.bindText(3, ev.Hour)
		_ = evStmt.bindText(4, ev.Channel)
		_ = evStmt.bindText(5, ev.Outcome)
		_ = evStmt.bindText(6, ev.HitSource)
		_ = evStmt.bindText(7, ev.Caller)
		_ = evStmt.bindText(8, ev.Command)
		_ = evStmt.bindText(9, ev.TargetHint)
		_ = evStmt.bindText(10, ev.MissReason)
		_ = evStmt.bindInt64(11, int64(ev.SizeBytes))
		if _, err := evStmt.step(); err != nil {
			_ = s.db.exec(`ROLLBACK;`)
			return err
		}

		var hits, misses, opSnap, opOnDemand, sshHits, sshMisses, preauth, bytesServed int64
		switch ev.Outcome {
		case "hit":
			hits = 1
			if ev.SizeBytes > 0 {
				bytesServed = int64(ev.SizeBytes)
			}
			switch {
			case ev.Channel == "ssh" || ev.HitSource == "ssh_key":
				sshHits = 1
			case ev.HitSource == "snapshot":
				opSnap = 1
			case ev.HitSource == "ondemand":
				opOnDemand = 1
			}
		case "miss":
			misses = 1
			if ev.Channel == "ssh" {
				sshMisses = 1
			}
		case "preauth":
			preauth = 1
		}

		if hits > 0 || misses > 0 || preauth > 0 {
			dailyStmt.reset()
			_ = dailyStmt.bindText(1, ev.Day)
			_ = dailyStmt.bindInt64(2, hits)
			_ = dailyStmt.bindInt64(3, misses)
			_ = dailyStmt.bindInt64(4, opSnap)
			_ = dailyStmt.bindInt64(5, opOnDemand)
			_ = dailyStmt.bindInt64(6, sshHits)
			_ = dailyStmt.bindInt64(7, sshMisses)
			_ = dailyStmt.bindInt64(8, preauth)
			_ = dailyStmt.bindInt64(9, bytesServed)
			if _, err := dailyStmt.step(); err != nil {
				_ = s.db.exec(`ROLLBACK;`)
				return err
			}
		}
	}

	if err := s.db.exec(`COMMIT;`); err != nil {
		_ = s.db.exec(`ROLLBACK;`)
		return err
	}
	return nil
}

// Prune deletes detailed events older than retentionDays (daily_stats is never pruned).
// Returns the number of rows deleted.
func (s *Store) Prune(now time.Time, retentionDays int) (int64, error) {
	if s == nil || s.readOnly || retentionDays <= 0 {
		return 0, nil
	}
	s.Flush()
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	return s.pruneLocked(now, retentionDays)
}

func (s *Store) pruneLocked(now time.Time, retentionDays int) (int64, error) {
	if s.db == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()

	// Count rows to delete for accurate reporting without requiring sqlite3_changes binding.
	cntStmt, err := s.db.prepare(`SELECT COUNT(*) FROM events WHERE ts < ?;`)
	if err != nil {
		return 0, err
	}
	if err := cntStmt.bindInt64(1, cutoff); err != nil {
		cntStmt.finalize()
		return 0, err
	}
	var toDelete int64
	ok, stepErr := cntStmt.step()
	if ok {
		toDelete = cntStmt.columnInt64(0)
	}
	cntStmt.finalize()
	if stepErr != nil {
		return 0, stepErr
	}
	if toDelete == 0 {
		return 0, nil
	}

	delStmt, err := s.db.prepare(`DELETE FROM events WHERE ts < ?;`)
	if err != nil {
		return 0, err
	}
	defer delStmt.finalize()
	if err := delStmt.bindInt64(1, cutoff); err != nil {
		return 0, err
	}
	if _, err := delStmt.step(); err != nil {
		return 0, err
	}
	return toDelete, nil
}

// Hydrate loads persisted lifetime counters, today's counters, recent 36h hourly buckets,
// and up to maxEvents most recent audit events so daemon restarts are seamless.
func (s *Store) Hydrate(now time.Time, maxEvents int) (*HydratedState, error) {
	if s == nil {
		return nil, nil
	}
	if !s.readOnly {
		s.Flush()
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		return nil, errors.New("analytics store closed")
	}

	today := now.Format("2006-01-02")
	st := &HydratedState{
		TodayDate: today,
		Hourly:    make(map[string][2]uint64),
	}

	// 1. Lifetime totals from daily_stats.
	lifeStmt, err := s.db.prepare(`SELECT COALESCE(SUM(hits), 0), COALESCE(SUM(misses), 0) FROM daily_stats;`)
	if err != nil {
		return nil, err
	}
	ok, stepErr := lifeStmt.step()
	if ok {
		st.Hits = nonNegUint64(lifeStmt.columnInt64(0))
		st.Misses = nonNegUint64(lifeStmt.columnInt64(1))
	}
	lifeStmt.finalize()
	if stepErr != nil {
		return nil, stepErr
	}

	// 2. Today's totals from daily_stats.
	todayStmt, err := s.db.prepare(`SELECT hits, misses FROM daily_stats WHERE day = ?;`)
	if err != nil {
		return nil, err
	}
	if err := todayStmt.bindText(1, today); err != nil {
		todayStmt.finalize()
		return nil, err
	}
	ok, stepErr = todayStmt.step()
	if ok {
		st.TodayHits = nonNegUint64(todayStmt.columnInt64(0))
		st.TodayMisses = nonNegUint64(todayStmt.columnInt64(1))
	}
	todayStmt.finalize()
	if stepErr != nil {
		return nil, stepErr
	}

	// 3. Recent 36 hours buckets from events.
	cutoffHour := now.Add(-defaultHourlyWindowHr * time.Hour).Format("2006-01-02T15")
	hourStmt, err := s.db.prepare(`
SELECT hour,
       SUM(CASE WHEN outcome = 'hit'  THEN 1 ELSE 0 END),
       SUM(CASE WHEN outcome = 'miss' THEN 1 ELSE 0 END)
FROM events
WHERE hour >= ? AND outcome IN ('hit', 'miss')
GROUP BY hour;`)
	if err != nil {
		return nil, err
	}
	_ = hourStmt.bindText(1, cutoffHour)
	for {
		ok, err := hourStmt.step()
		if err != nil {
			hourStmt.finalize()
			return nil, err
		}
		if !ok {
			break
		}
		hk := hourStmt.columnText(0)
		if hk != "" {
			st.Hourly[hk] = [2]uint64{
				nonNegUint64(hourStmt.columnInt64(1)),
				nonNegUint64(hourStmt.columnInt64(2)),
			}
		}
	}
	hourStmt.finalize()

	// 4. Recent events (newest N, reversed to chronological order for Daemon.events).
	if maxEvents > 0 {
		evStmt, err := s.db.prepare(`
SELECT id, ts, day, hour, channel, outcome, hit_source, caller, command, target_hint, miss_reason, size_bytes
FROM events
ORDER BY ts DESC, id DESC
LIMIT ?;`)
		if err != nil {
			return nil, err
		}
		_ = evStmt.bindInt64(1, int64(maxEvents))
		var rev []EventRecord
		for {
			ok, err := evStmt.step()
			if err != nil {
				evStmt.finalize()
				return nil, err
			}
			if !ok {
				break
			}
			ts := evStmt.columnInt64(1)
			rev = append(rev, EventRecord{
				ID:          evStmt.columnInt64(0),
				Timestamp:   ts,
				TimeRFC3339: time.Unix(ts, 0).In(time.Local).Format(time.RFC3339),
				Day:         evStmt.columnText(2),
				Hour:        evStmt.columnText(3),
				Channel:     evStmt.columnText(4),
				Outcome:     evStmt.columnText(5),
				HitSource:   evStmt.columnText(6),
				Caller:      evStmt.columnText(7),
				Command:     evStmt.columnText(8),
				TargetHint:  evStmt.columnText(9),
				MissReason:  evStmt.columnText(10),
				SizeBytes:   int(evStmt.columnInt64(11)),
			})
		}
		evStmt.finalize()

		st.Recent = make([]EventRecord, len(rev))
		for i := range rev {
			st.Recent[len(rev)-1-i] = rev[i]
		}
	}

	return st, nil
}

// QueryReport builds a structured multi-day analytics report.
// days <= 0 queries all available history.
func (s *Store) QueryReport(now time.Time, days int) (*Report, error) {
	if s == nil {
		return nil, errors.New("analytics store not available")
	}
	if !s.readOnly {
		s.Flush()
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		return nil, errors.New("analytics store closed")
	}

	if days < 0 {
		days = 0
	}
	toDay := now.Format("2006-01-02")
	fromDay := ""
	if days > 0 {
		fromDay = now.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	}

	rep := &Report{
		DBPath:        s.path,
		Days:          days,
		FromDay:       fromDay,
		ToDay:         toDay,
		GeneratedAt:   now.Format(time.RFC3339),
		Daily:         []DailyStat{},
		TopCallers:    []BreakdownItem{},
		TopTargets:    []BreakdownItem{},
		MissReasons:   []ReasonCount{},
		RetentionDays: int(s.retentionDays.Load()),
	}

	// 1. Lifetime summary from daily_stats.
	lifeSummary, err := s.querySummaryLocked("")
	if err != nil {
		return nil, err
	}
	rep.Lifetime = lifeSummary

	// 2. Window summary & daily rows.
	if days == 0 {
		rep.Summary = lifeSummary
	} else {
		winSummary, err := s.querySummaryLocked(fromDay)
		if err != nil {
			return nil, err
		}
		rep.Summary = winSummary
	}

	dailySQL := `
SELECT day, hits, misses, op_snapshot_hits, op_ondemand_hits, ssh_hits, ssh_misses, preauth_count, bytes_served
FROM daily_stats`
	if fromDay != "" {
		dailySQL += ` WHERE day >= ?`
	}
	dailySQL += ` ORDER BY day ASC;`
	dStmt, err := s.db.prepare(dailySQL)
	if err != nil {
		return nil, err
	}
	if fromDay != "" {
		_ = dStmt.bindText(1, fromDay)
	}
	for {
		ok, err := dStmt.step()
		if err != nil {
			dStmt.finalize()
			return nil, err
		}
		if !ok {
			break
		}
		rep.Daily = append(rep.Daily, DailyStat{
			Day:            dStmt.columnText(0),
			Hits:           nonNegUint64(dStmt.columnInt64(1)),
			Misses:         nonNegUint64(dStmt.columnInt64(2)),
			OpSnapshotHits: nonNegUint64(dStmt.columnInt64(3)),
			OpOndemandHits: nonNegUint64(dStmt.columnInt64(4)),
			SSHHits:        nonNegUint64(dStmt.columnInt64(5)),
			SSHMisses:      nonNegUint64(dStmt.columnInt64(6)),
			PreauthCount:   nonNegUint64(dStmt.columnInt64(7)),
			BytesServed:    dStmt.columnInt64(8),
		})
	}
	dStmt.finalize()

	// 3. Top callers in window.
	callers, err := s.queryBreakdownLocked("caller", fromDay, defaultTopLimit)
	if err != nil {
		return nil, err
	}
	rep.TopCallers = callers

	// 4. Top targets in window (only non-empty target_hint).
	targets, err := s.queryBreakdownLocked("target_hint", fromDay, defaultTopLimit)
	if err != nil {
		return nil, err
	}
	rep.TopTargets = targets

	// 5. Miss reasons in window.
	reasons, err := s.queryMissReasonsLocked(fromDay, defaultTopLimit)
	if err != nil {
		return nil, err
	}
	rep.MissReasons = reasons

	// 6. Total detailed events count.
	cntStmt, err := s.db.prepare(`SELECT COUNT(*) FROM events;`)
	if err != nil {
		return nil, err
	}
	ok, stepErr := cntStmt.step()
	if ok {
		rep.EventCount = cntStmt.columnInt64(0)
	}
	cntStmt.finalize()
	if stepErr != nil {
		return nil, stepErr
	}

	return rep, nil
}

func (s *Store) querySummaryLocked(fromDay string) (ReportSummary, error) {
	query := `
SELECT COALESCE(SUM(hits), 0),
       COALESCE(SUM(misses), 0),
       COALESCE(SUM(op_snapshot_hits), 0),
       COALESCE(SUM(op_ondemand_hits), 0),
       COALESCE(SUM(ssh_hits), 0),
       COALESCE(SUM(ssh_misses), 0),
       COALESCE(SUM(preauth_count), 0),
       COALESCE(SUM(bytes_served), 0),
       COUNT(*)
FROM daily_stats`
	if fromDay != "" {
		query += ` WHERE day >= ?`
	}
	query += `;`

	st, err := s.db.prepare(query)
	if err != nil {
		return ReportSummary{}, err
	}
	defer st.finalize()
	if fromDay != "" {
		_ = st.bindText(1, fromDay)
	}
	var out ReportSummary
	if ok, err := st.step(); err != nil {
		return ReportSummary{}, err
	} else if ok {
		out.Hits = nonNegUint64(st.columnInt64(0))
		out.Misses = nonNegUint64(st.columnInt64(1))
		out.OpSnapshotHits = nonNegUint64(st.columnInt64(2))
		out.OpOndemandHits = nonNegUint64(st.columnInt64(3))
		out.SSHHits = nonNegUint64(st.columnInt64(4))
		out.SSHMisses = nonNegUint64(st.columnInt64(5))
		out.PreauthCount = nonNegUint64(st.columnInt64(6))
		out.BytesServed = st.columnInt64(7)
		out.ActiveDays = int(st.columnInt64(8))
	}
	if total := out.Hits + out.Misses; total > 0 {
		out.HitRate = math.Round((float64(out.Hits)/float64(total))*10000) / 100
	}
	out.EstimatedSavedSeconds = int64(out.Hits) * estimatedTouchIDSecs
	return out, nil
}

func (s *Store) queryBreakdownLocked(column, fromDay string, limit int) ([]BreakdownItem, error) {
	if column != "caller" && column != "target_hint" {
		return nil, fmt.Errorf("unsupported breakdown column %q", column)
	}
	where := fmt.Sprintf(`outcome IN ('hit', 'miss') AND %s != ''`, column)
	if fromDay != "" {
		where += ` AND day >= ?`
	}
	query := fmt.Sprintf(`
SELECT %s,
       SUM(CASE WHEN outcome = 'hit'  THEN 1 ELSE 0 END) AS h,
       SUM(CASE WHEN outcome = 'miss' THEN 1 ELSE 0 END) AS m,
       COUNT(*) AS total
FROM events
WHERE %s
GROUP BY %s
ORDER BY total DESC, %s ASC
LIMIT ?;`, column, where, column, column)

	st, err := s.db.prepare(query)
	if err != nil {
		return nil, err
	}
	defer st.finalize()
	idx := 1
	if fromDay != "" {
		_ = st.bindText(idx, fromDay)
		idx++
	}
	_ = st.bindInt64(idx, int64(limit))

	out := []BreakdownItem{}
	for {
		ok, err := st.step()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		out = append(out, BreakdownItem{
			Name:   st.columnText(0),
			Hits:   nonNegUint64(st.columnInt64(1)),
			Misses: nonNegUint64(st.columnInt64(2)),
			Total:  nonNegUint64(st.columnInt64(3)),
		})
	}
	return out, nil
}

func (s *Store) queryMissReasonsLocked(fromDay string, limit int) ([]ReasonCount, error) {
	where := `outcome = 'miss'`
	if fromDay != "" {
		where += ` AND day >= ?`
	}
	query := fmt.Sprintf(`
SELECT CASE WHEN miss_reason = '' THEN 'unknown' ELSE miss_reason END AS r,
       COUNT(*) AS cnt
FROM events
WHERE %s
GROUP BY r
ORDER BY cnt DESC, r ASC
LIMIT ?;`, where)

	st, err := s.db.prepare(query)
	if err != nil {
		return nil, err
	}
	defer st.finalize()
	idx := 1
	if fromDay != "" {
		_ = st.bindText(idx, fromDay)
		idx++
	}
	_ = st.bindInt64(idx, int64(limit))

	out := []ReasonCount{}
	for {
		ok, err := st.step()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		out = append(out, ReasonCount{
			Reason: st.columnText(0),
			Count:  nonNegUint64(st.columnInt64(1)),
		})
	}
	return out, nil
}

// ExportEvents streams events in the given window ("days <= 0" for all) as CSV or JSONL.
func (s *Store) ExportEvents(w io.Writer, now time.Time, days int, format string) (int, error) {
	if s == nil {
		return 0, errors.New("analytics store not available")
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		return 0, fmt.Errorf("unsupported export format %q (use jsonl or csv)", format)
	}
	if !s.readOnly {
		s.Flush()
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		return 0, errors.New("analytics store closed")
	}

	fromDay := ""
	if days > 0 {
		fromDay = now.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	}

	query := `
SELECT id, ts, day, hour, channel, outcome, hit_source, caller, command, target_hint, miss_reason, size_bytes
FROM events`
	if fromDay != "" {
		query += ` WHERE day >= ?`
	}
	query += ` ORDER BY ts ASC, id ASC;`

	st, err := s.db.prepare(query)
	if err != nil {
		return 0, err
	}
	defer st.finalize()
	if fromDay != "" {
		_ = st.bindText(1, fromDay)
	}

	var cw *csv.Writer
	var enc *json.Encoder
	if format == "csv" {
		cw = csv.NewWriter(w)
		if err := cw.Write([]string{
			"id", "timestamp", "day", "hour", "channel", "outcome",
			"hit_source", "caller", "command", "target_hint", "miss_reason", "size_bytes",
		}); err != nil {
			return 0, err
		}
	} else {
		enc = json.NewEncoder(w)
	}

	count := 0
	for {
		ok, err := st.step()
		if err != nil {
			return count, err
		}
		if !ok {
			break
		}
		ts := st.columnInt64(1)
		ev := EventRecord{
			ID:          st.columnInt64(0),
			Timestamp:   ts,
			TimeRFC3339: time.Unix(ts, 0).In(time.Local).Format(time.RFC3339),
			Day:         st.columnText(2),
			Hour:        st.columnText(3),
			Channel:     st.columnText(4),
			Outcome:     st.columnText(5),
			HitSource:   st.columnText(6),
			Caller:      st.columnText(7),
			Command:     st.columnText(8),
			TargetHint:  st.columnText(9),
			MissReason:  st.columnText(10),
			SizeBytes:   int(st.columnInt64(11)),
		}
		if format == "csv" {
			if err := cw.Write([]string{
				strconv.FormatInt(ev.ID, 10),
				ev.TimeRFC3339,
				ev.Day,
				ev.Hour,
				ev.Channel,
				ev.Outcome,
				ev.HitSource,
				ev.Caller,
				ev.Command,
				ev.TargetHint,
				ev.MissReason,
				strconv.Itoa(ev.SizeBytes),
			}); err != nil {
				return count, err
			}
		} else {
			if err := enc.Encode(ev); err != nil {
				return count, err
			}
		}
		count++
	}
	if cw != nil {
		cw.Flush()
		if err := cw.Error(); err != nil {
			return count, err
		}
	}
	return count, nil
}

// Reset deletes detailed events and (unless eventsOnly is true) permanent daily_stats.
func (s *Store) Reset(eventsOnly bool) error {
	if s == nil {
		return nil
	}
	if s.readOnly {
		return errors.New("cannot reset read-only analytics store")
	}
	s.Flush()
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		return errors.New("analytics store closed")
	}
	if err := s.db.exec(`BEGIN IMMEDIATE;`); err != nil {
		return err
	}
	if err := s.db.exec(`DELETE FROM events;`); err != nil {
		_ = s.db.exec(`ROLLBACK;`)
		return err
	}
	if !eventsOnly {
		if err := s.db.exec(`DELETE FROM daily_stats;`); err != nil {
			_ = s.db.exec(`ROLLBACK;`)
			return err
		}
	}
	if err := s.db.exec(`COMMIT;`); err != nil {
		_ = s.db.exec(`ROLLBACK;`)
		return err
	}
	_ = s.db.exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return nil
}

// EmptyReport returns a valid zero-valued report when no database file exists yet.
func EmptyReport(dbPath string, now time.Time, days, retentionDays int) *Report {
	if days < 0 {
		days = 0
	}
	toDay := now.Format("2006-01-02")
	fromDay := ""
	if days > 0 {
		fromDay = now.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	}
	return &Report{
		DBPath:        dbPath,
		Days:          days,
		FromDay:       fromDay,
		ToDay:         toDay,
		GeneratedAt:   now.Format(time.RFC3339),
		Daily:         []DailyStat{},
		TopCallers:    []BreakdownItem{},
		TopTargets:    []BreakdownItem{},
		MissReasons:   []ReasonCount{},
		RetentionDays: retentionDays,
	}
}

func nonNegUint64(v int64) uint64 {
	if v <= 0 {
		return 0
	}
	return uint64(v)
}
