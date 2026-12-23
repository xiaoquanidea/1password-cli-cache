package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildTestBinary(t *testing.T) (cliBin, opSymlink string) {
	t.Helper()
	dir := t.TempDir()
	cliBin = filepath.Join(dir, "1password-cli-cache")
	cmd := exec.Command("go", "build", "-o", cliBin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}
	opSymlink = filepath.Join(dir, "op")
	if err := os.Symlink(cliBin, opSymlink); err != nil {
		t.Fatalf("symlink op: %v", err)
	}
	return cliBin, opSymlink
}

func TestBinaryEndToEndSecurityAndCompatibility(t *testing.T) {
	cliBin, opSymlink := buildTestBinary(t)

	// Short temp dir for Unix socket (under macOS 104-byte sun_path limit).
	sockDir, err := os.MkdirTemp("/tmp", "ope2e-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	_ = os.Chmod(sockDir, 0o700)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	sockPath := filepath.Join(sockDir, "d.sock")
	cfgPath := filepath.Join(sockDir, "config.json")
	countFile := filepath.Join(sockDir, "count")
	fakeOp := filepath.Join(sockDir, "real-op")

	fakeScript := fmt.Sprintf(`#!/bin/sh
COUNT_FILE=%q
n=0
if [ -f "$COUNT_FILE" ]; then n=$(cat "$COUNT_FILE"); fi
n=$((n + 1))
echo "$n" > "$COUNT_FILE"

if [ "$1" = "--version" ]; then
  echo "2.43.0"
  exit 0
fi
if [ "$1" = "item" ] && [ "$2" = "get" ] && [ "$3" = "sigterm-me" ]; then
  kill -TERM $$
  sleep 1
fi
echo "call=$n args=$*"
`, countFile)
	if err := os.WriteFile(fakeOp, []byte(fakeScript), 0o755); err != nil {
		t.Fatalf("write fakeOp: %v", err)
	}

	baseEnv := []string{
		"HOME=" + sockDir,
		"USER=" + os.Getenv("USER"),
		"PATH=/usr/bin:/bin",
		"OP_REAL_BIN=" + fakeOp,
		"OP_CACHE_SOCK=" + sockPath,
		"OP_CACHE_CONFIG=" + cfgPath,
	}

	runCmd := func(bin string, args []string, extraEnv ...string) (int, string, string) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(append([]string(nil), baseEnv...), extraEnv...)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		return code, outBuf.String(), errBuf.String()
	}

	t.Cleanup(func() {
		_, _, _ = runCmd(cliBin, []string{"stop"})
	})

	// 1. Cold start via `op item get` with a transient secret in env -> daemon must NOT inherit it!
	code, out1, err1 := runCmd(opSymlink, []string{"item", "get", "myitem", "--format", "json"},
		"LEAK_CANARY_TOKEN=should_never_enter_daemon",
		"OP_CACHE_DEBUG=1",
	)
	if code != 0 || !strings.Contains(out1, "call=1") {
		t.Fatalf("first op item get failed: code=%d out=%q err=%q", code, out1, err1)
	}

	// Verify daemon PID and confirm LEAK_CANARY_TOKEN is absent from daemon's env (`ps eww -p <pid>`).
	code, stRaw, _ := runCmd(cliBin, []string{"status", "--json"})
	if code != 0 {
		t.Fatalf("status --json failed: %d", code)
	}
	var st statusJSON
	if err := json.Unmarshal([]byte(stRaw), &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if !st.Running || st.PID <= 0 || st.Entries != 1 {
		t.Fatalf("unexpected daemon status: %+v", st)
	}
	psOut, _ := exec.Command("ps", "eww", "-p", fmt.Sprintf("%d", st.PID)).CombinedOutput()
	if strings.Contains(string(psOut), "LEAK_CANARY_TOKEN") {
		t.Fatalf("SECURITY FAILURE: daemon inherited transient shell env LEAK_CANARY_TOKEN!")
	}

	// 2. Second `op item get` hits cache (regardless of different TMPDIR!)
	code, out2, err2 := runCmd(opSymlink, []string{"item", "get", "myitem", "--format", "json"},
		"TMPDIR=/var/tmp",
		"OP_CACHE_DEBUG=1",
	)
	if code != 0 || out2 != out1 || !strings.Contains(err2, "cache HIT") {
		t.Fatalf("expected cache HIT across TMPDIR: code=%d out=%q err=%q", code, out2, err2)
	}

	// 3. `op plugin run` must pass through WITHOUT clearing cache!
	code, _, _ = runCmd(opSymlink, []string{"plugin", "run", "--", "aws", "sts"})
	if code != 0 {
		t.Fatalf("plugin run failed: %d", code)
	}
	code, out3, err3 := runCmd(opSymlink, []string{"item", "get", "myitem", "--format", "json"}, "OP_CACHE_DEBUG=1")
	if code != 0 || out3 != out1 || !strings.Contains(err3, "cache HIT") {
		t.Fatalf("plugin run must NOT clear cache: code=%d out=%q err=%q", code, out3, err3)
	}

	// 4. `op item ls` alias caches with short list TTL (~60s)
	code, _, _ = runCmd(opSymlink, []string{"item", "ls"})
	if code != 0 {
		t.Fatalf("item ls failed: %d", code)
	}
	_, stRaw, _ = runCmd(cliBin, []string{"status", "--json", "--fast"})
	_ = json.Unmarshal([]byte(stRaw), &st)
	if st.Entries != 2 {
		t.Fatalf("expected 2 entries (item get + item ls), got %d", st.Entries)
	}
	foundShortList := false
	for _, it := range st.Items {
		if it.Summary == "op item list" && it.RemainingSeconds <= 60 && it.RemainingSeconds > 0 {
			foundShortList = true
		}
	}
	if !foundShortList {
		t.Fatalf("expected op item ls to use <=60s list TTL, items=%+v", st.Items)
	}

	// 5. `op signin` MUST clear cache
	code, _, _ = runCmd(opSymlink, []string{"signin"})
	if code != 0 {
		t.Fatalf("signin failed: %d", code)
	}
	_, stRaw, _ = runCmd(cliBin, []string{"status", "--json", "--fast"})
	_ = json.Unmarshal([]byte(stRaw), &st)
	if st.Entries != 0 {
		t.Fatalf("signin must clear cache, got %d entries", st.Entries)
	}

	// 6. Direct POSIX Unix socket `{"op":"clear"}\n` (exact Swift lock-screen path) works in <50ms
	_, _, _ = runCmd(opSymlink, []string{"item", "get", "lock-test"})
	start := time.Now()
	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("direct unix dial: %v", err)
	}
	_, _ = conn.Write([]byte("{\"op\":\"clear\"}\n"))
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	_ = conn.Close()
	elapsed := time.Since(start)
	if err != nil || !strings.Contains(string(buf[:n]), `"ok"`) || elapsed > 100*time.Millisecond {
		t.Fatalf("direct sync clear failed: resp=%q err=%v elapsed=%v", string(buf[:n]), err, elapsed)
	}
	_, stRaw, _ = runCmd(cliBin, []string{"status", "--json", "--fast"})
	_ = json.Unmarshal([]byte(stRaw), &st)
	if st.Entries != 0 {
		t.Fatalf("expected 0 entries after direct socket clear, got %d", st.Entries)
	}

	// 7. OP_REAL_BIN pointing to self must fail cleanly (no infinite recursion)
	code, _, errSelf := runCmd(opSymlink, []string{"--version"}, "OP_REAL_BIN="+opSymlink)
	if code != 127 || !strings.Contains(errSelf, "recurse") {
		t.Fatalf("expected self-recursion error (127), got code=%d err=%q", code, errSelf)
	}

	// 8. POSIX signal exit code: SIGTERM (15) -> 128 + 15 = 143
	code, _, _ = runCmd(opSymlink, []string{"item", "get", "sigterm-me"})
	if code != 143 {
		t.Fatalf("expected SIGTERM exit code 143, got %d", code)
	}

	// 9. Single-flag CLI `config set --ttl=1h` and `--preauth-ttl=2h` stay synced with effective unified TTL
	code, _, errCfg1 := runCmd(cliBin, []string{"config", "set", "--ttl=1h"})
	if code != 0 {
		t.Fatalf("config set --ttl=1h failed: code=%d err=%q", code, errCfg1)
	}
	_, stRaw1, _ := runCmd(cliBin, []string{"status", "--json", "--fast"})
	var stTTL struct {
		Config struct {
			TTLSeconds        int64 `json:"ttl_seconds"`
			PreauthTTLSeconds int64 `json:"preauth_ttl_seconds"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(stRaw1), &stTTL); err != nil {
		t.Fatalf("unmarshal status after --ttl=1h: %v", err)
	}
	if stTTL.Config.TTLSeconds != 3600 || stTTL.Config.PreauthTTLSeconds != 3600 {
		t.Fatalf("single-flag --ttl=1h did not sync unified TTL: %+v", stTTL)
	}
	_, statusHuman1, _ := runCmd(cliBin, []string{"status", "--fast"})
	if !strings.Contains(statusHuman1, "TTL (get):   1h0m0s") {
		t.Fatalf("expected human status to reflect 1h0m0s unified TTL, got:\n%s", statusHuman1)
	}

	code, _, errCfg2 := runCmd(cliBin, []string{"config", "set", "--preauth-ttl=2h"})
	if code != 0 {
		t.Fatalf("config set --preauth-ttl=2h failed: code=%d err=%q", code, errCfg2)
	}
	_, stRaw2, _ := runCmd(cliBin, []string{"status", "--json", "--fast"})
	if err := json.Unmarshal([]byte(stRaw2), &stTTL); err != nil {
		t.Fatalf("unmarshal status after --preauth-ttl=2h: %v", err)
	}
	if stTTL.Config.TTLSeconds != 7200 || stTTL.Config.PreauthTTLSeconds != 7200 {
		t.Fatalf("single-flag --preauth-ttl=2h did not sync unified TTL: %+v", stTTL)
	}
	_, statusHuman2, _ := runCmd(cliBin, []string{"status", "--fast"})
	if !strings.Contains(statusHuman2, "TTL (get):   2h0m0s") {
		t.Fatalf("expected human status to reflect 2h0m0s unified TTL, got:\n%s", statusHuman2)
	}
}
