package cache

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

func TestDaemonSecurityTTLClampAndTotalBytesEviction(t *testing.T) {
	sock := shortTempSock(t)
	cfg := config.Default()
	cfg.MaxEntries = 512
	cfg.MaxEntryBytes = 256 * 1024
	cfg.MaxTotalBytes = 1 * 1024 * 1024 // 1 MiB total cap

	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	c := NewClient(sock)

	// 1. TTL clamp: attempting 99999999s must be clamped to <= config.MaxTTLSeconds (86400s).
	res, _, tok, err := c.Acquire("ttl-clamp-key")
	if err != nil || res != AcquireMiss {
		t.Fatalf("Acquire: res=%v err=%v", res, err)
	}
	if err := c.Put("ttl-clamp-key", tok, 99999999*time.Second, []byte("val"), "op read"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	st, err := c.Status()
	if err != nil || len(st.Items) != 1 {
		t.Fatalf("Status: %+v err=%v", st, err)
	}
	if st.Items[0].RemainingSeconds > config.MaxTTLSeconds {
		t.Fatalf("TTL not clamped: remaining=%d > max=%d", st.Items[0].RemainingSeconds, config.MaxTTLSeconds)
	}

	// 2. MaxTotalBytes eviction: insert 6 x 200KB entries into a 1MiB cap -> total_bytes must stay <= 1MiB.
	chunk := bytes.Repeat([]byte("A"), 200*1024)
	for i := 0; i < 6; i++ {
		k := fmt.Sprintf("big-%d", i)
		r, _, tk, err := c.Acquire(k)
		if err != nil || r != AcquireMiss {
			t.Fatalf("Acquire %s: %v", k, err)
		}
		if err := c.Put(k, tk, 10*time.Minute, chunk, "op item get"); err != nil {
			t.Fatalf("Put %s: %v", k, err)
		}
	}
	st, err = c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.TotalBytes > cfg.MaxTotalBytes {
		t.Fatalf("TotalBytes %d exceeded MaxTotalBytes %d", st.TotalBytes, cfg.MaxTotalBytes)
	}
	if st.Entries > 5 {
		t.Fatalf("expected oldest big entries evicted, got %d entries", st.Entries)
	}
}

func TestDaemonLargeStatusOver64KBAndWireLimit(t *testing.T) {
	sock := shortTempSock(t)
	cfg := config.Default()
	cfg.MaxEntries = 512
	cfg.MaxEntryBytes = 64 * 1024

	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	c := NewClient(sock)

	// Populate 400 entries so formatted JSON status exceeds macOS 64KB pipe buffer.
	for i := 0; i < 400; i++ {
		k := fmt.Sprintf("entry-key-%04d-abcdef", i)
		r, _, tk, err := c.Acquire(k)
		if err != nil || r != AcquireMiss {
			t.Fatalf("Acquire %d: %v", i, err)
		}
		if err := c.Put(k, tk, 10*time.Minute, []byte("ok"), "op item get"); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}

	st, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Entries != 400 || len(st.Items) != 400 {
		t.Fatalf("expected 400 items, got entries=%d items=%d", st.Entries, len(st.Items))
	}
	pretty, _ := json.MarshalIndent(st, "", "  ")
	if len(pretty) <= 65536 {
		t.Fatalf("expected >64KB status JSON payload, got %d bytes", len(pretty))
	}

	// Verify unique item IDs across all 400 entries (prevents SwiftUI ForEach collisions).
	seen := make(map[string]bool, len(st.Items))
	for _, it := range st.Items {
		if seen[it.ID] {
			t.Fatalf("duplicate item ID detected: %q", it.ID)
		}
		seen[it.ID] = true
	}

	// Oversized garbage frame (without newline) must not crash or hang the daemon.
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatalf("raw dial: %v", err)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write(bytes.Repeat([]byte("X"), 300*1024))
	_ = conn.Close()

	// Daemon must still respond normally right after oversized frame.
	if _, err := c.Status(); err != nil {
		t.Fatalf("daemon unhealthy after oversized frame: %v", err)
	}
}

func TestDaemonReleasesInflightWhenLeaderProcessDies(t *testing.T) {
	sock := shortTempSock(t)
	cfg := config.Default()
	cfg.InflightTimeoutSeconds = 180 // 3 minutes, but dead leader must release in ~2-4s!

	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	// Spawn a short-lived child process that acquires an inflight lease and immediately exits
	// without calling Put or Abort (simulating SIGKILL on leader).
	py := fmt.Sprintf(`
import socket, json
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.connect(%q)
s.sendall(b'{"op":"acquire","key":"dead-leader-key"}\n')
data = s.recv(4096)
assert b'"miss"' in data, data
s.close()
`, sock)
	cmd := exec.Command("python3", "-c", py)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("leader helper failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	// Now acquire the same key from our process: sweepLoop (2s) + processAlive check
	// must detect the dead leader PID and grant us MISS in well under 5s (not 180s!).
	start := time.Now()
	c := NewClient(sock)
	res, _, tok, err := c.AcquireWithTimeout("dead-leader-key", 10*time.Second)
	elapsed := time.Since(start)
	if err != nil || res != AcquireMiss || tok == "" {
		t.Fatalf("expected swift MISS after dead leader, got res=%v tok=%q err=%v in %v", res, tok, err, elapsed)
	}
	c.Abort("dead-leader-key", tok)
	if elapsed > 6*time.Second {
		t.Fatalf("dead leader recovery took too long: %v", elapsed)
	}
}
