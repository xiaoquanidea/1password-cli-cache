package cache

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func shortTempSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "opct-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	_ = os.Chmod(dir, 0o700)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func TestDaemonHitMissExpireClearAndAuth(t *testing.T) {
	sock := shortTempSock(t)
	d := NewDaemon(sock, 2*time.Second)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	// Verify flock rejects a second daemon on the same directory.
	d2 := NewDaemon(sock, 2*time.Second)
	if err := d2.Start(); err == nil {
		d2.Stop()
		t.Fatal("expected second daemon on same socket dir to fail flock")
	}

	c := NewClient(sock)

	// Unauthenticated Put without inflight token must be rejected (anti-poisoning).
	if err := c.Put("forged-key", "", 10*time.Second, []byte("evil"), "op read"); err == nil {
		t.Fatal("expected empty-token Put to be rejected")
	}
	if err := c.Put("forged-key", "fake-token", 10*time.Second, []byte("evil"), "op read"); err == nil {
		t.Fatal("expected fake-token Put to be rejected")
	}

	// 1. First acquire -> miss
	res, _, tok, err := c.Acquire("k1")
	if err != nil || res != AcquireMiss || tok == "" {
		t.Fatalf("expected miss with token, got res=%v tok=%q err=%v", res, tok, err)
	}

	// 2. Put value with 1s TTL (encrypted in RAM)
	if err := c.Put("k1", tok, 1*time.Second, []byte("secret-value\n"), "op read"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// 3. Second acquire -> hit (decrypted accurately)
	res, data, _, err := c.Acquire("k1")
	if err != nil || res != AcquireHit || string(data) != "secret-value\n" {
		t.Fatalf("expected hit with payload, got res=%v data=%q err=%v", res, string(data), err)
	}

	// 4. Status reflects 1 entry, 1 hit, 1 miss, unique item ID
	stats, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if stats.Entries != 1 || stats.Hits != 1 || stats.Misses != 1 || len(stats.Items) != 1 || stats.Items[0].ID == "" {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// 5. Clear during in-flight request prevents stale resurrection (generation check)
	res, _, inflightTok, err := c.Acquire("k-inflight")
	if err != nil || res != AcquireMiss || inflightTok == "" {
		t.Fatalf("expected miss for k-inflight")
	}
	cleared, err := c.Clear()
	if err != nil || cleared != 1 {
		t.Fatalf("Clear: cleared=%d err=%v", cleared, err)
	}
	// Now the pre-clear inflight request finishes and tries to Put: must NOT populate cache!
	if err := c.Put("k-inflight", inflightTok, 10*time.Second, []byte("stale-pre-lock"), "op read"); err != nil {
		t.Fatalf("Put after clear: %v", err)
	}
	statsAfter, _ := c.Status()
	if statsAfter.Entries != 0 {
		t.Fatalf("expected 0 entries after pre-clear inflight Put, got %d", statsAfter.Entries)
	}

	// 6. Expiration test
	res, _, tok3, err := c.Acquire("k2")
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected miss for k2")
	}
	if err := c.Put("k2", tok3, 1*time.Second, []byte("short"), "op read"); err != nil {
		t.Fatalf("Put k2: %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	res, _, tok4, err := c.Acquire("k2")
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected expired k2 to miss, got res=%v", res)
	}
	c.Abort("k2", tok4)
}

func TestDaemonSingleFlightDeduplication(t *testing.T) {
	sock := shortTempSock(t)
	d := NewDaemon(sock, 10*time.Second)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	const workers = 6
	var fetches atomic.Int32
	var hits atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := NewClient(sock)
			res, data, tok, err := c.Acquire("shared-key")
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			if res == AcquireHit {
				if string(data) != "dedup-ok" {
					t.Errorf("unexpected data: %q", string(data))
				}
				hits.Add(1)
				return
			}
			fetches.Add(1)
			time.Sleep(120 * time.Millisecond)
			if err := c.Put("shared-key", tok, 10*time.Second, []byte("dedup-ok"), "op item get"); err != nil {
				t.Errorf("Put: %v", err)
			}
		}()
	}

	wg.Wait()
	if fetches.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream fetch across %d concurrent callers, got %d", workers, fetches.Load())
	}
	if hits.Load() != workers-1 {
		t.Fatalf("expected %d deduplicated hits, got %d", workers-1, hits.Load())
	}
}

func TestDaemonAbortRecordsMatchingMissEvent(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "op-abort-ev-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")
	d := NewDaemon(sock, 10*time.Second)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	c := NewClient(sock)
	res, _, tok, err := c.Acquire("k-abort")
	if err != nil || res != AcquireMiss || tok == "" {
		t.Fatalf("expected miss, got res=%v tok=%q err=%v", res, tok, err)
	}
	c.AbortWithInfo("k-abort", tok, "op item list", "未完成或已取消")

	stats, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if stats.Misses != 1 {
		t.Fatalf("expected Misses=1, got %d", stats.Misses)
	}
	missEvents := 0
	for _, ev := range stats.RecentEvents {
		if ev.Outcome == "miss" && ev.Command == "op item list" && ev.TargetHint == "未完成或已取消" {
			missEvents++
		}
	}
	if missEvents != 1 {
		t.Fatalf("expected 1 matching miss event after AbortWithInfo, got %d (events=%+v)", missEvents, stats.RecentEvents)
	}
}

func TestDaemonStartPreauthPreflightDoesNotLeakRunning(t *testing.T) {
	t.Setenv("OP_REAL_BIN", filepath.Join(t.TempDir(), "nonexistent-op"))

	sock := shortTempSock(t)
	d := NewDaemon(sock, 10*time.Second)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	c := NewClient(sock)
	err := c.StartPreauth(PreauthRequest{Scope: "work", TTL: "4h"})
	if err == nil {
		t.Fatalf("expected StartPreauth preflight error when op binary missing")
	}
	if !strings.Contains(err.Error(), "1Password CLI") {
		t.Fatalf("expected actionable CLI guidance error, got: %v", err)
	}

	stats, serr := c.Status()
	if serr != nil {
		t.Fatalf("Status: %v", serr)
	}
	if stats.PreauthProgress != nil && stats.PreauthProgress.Running {
		t.Fatalf("preauthProgress.Running must stay false after preflight failure, got %+v", stats.PreauthProgress)
	}
}
