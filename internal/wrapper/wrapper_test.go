package wrapper

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func shortTempSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "opwt-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	_ = os.Chmod(dir, 0o700)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func makeFakeOp(t *testing.T) (binPath, counterPath string) {
	t.Helper()
	dir := t.TempDir()
	counterPath = filepath.Join(dir, "count")
	binPath = filepath.Join(dir, "real-op")
	script := `#!/bin/sh
COUNT_FILE="` + counterPath + `"
n=0
if [ -f "$COUNT_FILE" ]; then n=$(cat "$COUNT_FILE"); fi
n=$((n + 1))
echo "$n" > "$COUNT_FILE"

if [ "$1" = "item" ] && [ "$2" = "get" ] && [ "$3" = "fail-item" ]; then
  echo "not found" >&2
  exit 1
fi
if [ "$1" = "vault" ] && [ "$2" = "delete" ] && [ "$3" = "fail-vault" ]; then
  echo "vault not found" >&2
  exit 1
fi
if [ "$1" = "item" ] && [ "$2" = "get" ] && [ "$3" = "otp-item" ]; then
  echo '{"id":"otp-item","fields":[{"type":"OTP","totp":"123456"}]}'
  exit 0
fi
echo "call=$n args=$*"
`
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake op: %v", err)
	}
	return binPath, counterPath
}

func readCount(t *testing.T, counterPath string) int {
	t.Helper()
	b, err := os.ReadFile(counterPath)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func TestWrapperEndToEnd(t *testing.T) {
	realBin, counterPath := makeFakeOp(t)
	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	run := func(args []string, extraEnv ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		env := append(os.Environ(), extraEnv...)
		code := Run(Options{
			RealBin: realBin,
			Args:    args,
			Env:     env,
			Stdout:  &out,
			Stderr:  &errBuf,
			Client:  client,
			Config:  &cfg,
			TTL:     10 * time.Minute,
			UseExec: false,
		})
		return code, out.String(), errBuf.String()
	}

	// 1. First read misses and runs real op
	code, out1, _ := run([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || !strings.Contains(out1, "call=1") {
		t.Fatalf("first call unexpected: code=%d out=%q", code, out1)
	}

	// 2. Second identical read hits cache
	code, out2, _ := run([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || out2 != out1 || readCount(t, counterPath) != 1 {
		t.Fatalf("second call should hit cache: code=%d out=%q count=%d", code, out2, readCount(t, counterPath))
	}

	// 3. OP_NO_CACHE=1 bypasses cache
	code, out3, _ := run([]string{"item", "get", "gitlab", "--format", "json"}, "OP_NO_CACHE=1")
	if code != 0 || !strings.Contains(out3, "call=2") || readCount(t, counterPath) != 2 {
		t.Fatalf("OP_NO_CACHE should bypass: code=%d out=%q count=%d", code, out3, readCount(t, counterPath))
	}

	// 4. --otp is NEVER cached
	code, outOtp1, _ := run([]string{"item", "get", "gitlab", "--otp"})
	code2, outOtp2, _ := run([]string{"item", "get", "gitlab", "--otp"})
	if code != 0 || code2 != 0 || outOtp1 == outOtp2 {
		t.Fatalf("--otp must never be cached: out1=%q out2=%q", outOtp1, outOtp2)
	}

	// 5. Output-side OTP detection: item containing `"type":"OTP"` must NOT be cached
	prevCount := readCount(t, counterPath)
	code, _, _ = run([]string{"item", "get", "otp-item", "--format", "json"})
	code2, _, _ = run([]string{"item", "get", "otp-item", "--format", "json"})
	if code != 0 || code2 != 0 || readCount(t, counterPath) != prevCount+2 {
		t.Fatalf("output containing OTP field must not be cached: count=%d want=%d", readCount(t, counterPath), prevCount+2)
	}

	// 6. Failed command is NEVER cached and preserves exit code + stderr
	code, _, errOut := run([]string{"item", "get", "fail-item"})
	if code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("failure should preserve code/stderr: code=%d err=%q", code, errOut)
	}
	prevCount = readCount(t, counterPath)
	code, _, _ = run([]string{"item", "get", "fail-item"})
	if code != 1 || readCount(t, counterPath) != prevCount+1 {
		t.Fatalf("failed command should not be cached")
	}

	// 7. Mutating command automatically invalidates cache (even with OP_NO_CACHE=1!)
	code, _, _ = run([]string{"item", "edit", "gitlab", "password=new"}, "OP_NO_CACHE=1")
	if code != 0 {
		t.Fatalf("mutate command failed: %d", code)
	}
	prevCount = readCount(t, counterPath)
	code, outAfterEdit, _ := run([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || readCount(t, counterPath) != prevCount+1 || outAfterEdit == out1 {
		t.Fatalf("cache should have been invalidated after OP_NO_CACHE=1 item edit: count=%d out=%q", readCount(t, counterPath), outAfterEdit)
	}

	// 8. Failed global mutation (exit != 0) MUST NOT wipe cached entries!
	prevCount = readCount(t, counterPath)
	code, _, _ = run([]string{"vault", "delete", "fail-vault"})
	if code != 1 {
		t.Fatalf("expected fail-vault exit 1, got %d", code)
	}
	code, outAfterFailMut, _ := run([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || outAfterFailMut != outAfterEdit || readCount(t, counterPath) != prevCount+1 {
		t.Fatalf("failed vault delete must NOT wipe cache: code=%d count=%d want=%d", code, readCount(t, counterPath), prevCount+1)
	}

	// 9. Mutating command STILL clears cache even when cfg.Enabled=false
	disabledCfg := config.Default()
	disabledCfg.Enabled = false
	var outMut bytes.Buffer
	code = Run(Options{
		RealBin: realBin,
		Args:    []string{"item", "delete", "gitlab"},
		Env:     os.Environ(),
		Stdout:  &outMut,
		Stderr:  &bytes.Buffer{},
		Client:  client,
		Config:  &disabledCfg,
		UseExec: false,
	})
	if code != 0 {
		t.Fatalf("mutate while disabled failed: %d", code)
	}
	st, err := client.Status()
	if err != nil || st.Entries != 0 {
		t.Fatalf("mutate while disabled must clear cache, got entries=%d err=%v", st.Entries, err)
	}
}

func TestWrapperCrossAccountListReconcilePreservesSnapshot(t *testing.T) {
	dir := t.TempDir()
	realBin := filepath.Join(dir, "real-op")
	script := `#!/bin/sh
echo '[{"id":"foreign-1","title":"Foreign","vault":{"id":"vf","name":"ForeignVault"},"category":"LOGIN","version":1}]'
`
	if err := os.WriteFile(realBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake op: %v", err)
	}

	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	item1 := []byte(`{"id":"i1","title":"Primary Secret","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"top-secret"}]}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         "work",
		ScopeLabel:    "工作与开发全量",
		Categories:    []string{"Login"},
		TTLSeconds:    3600,
		KeepOnLock:    true,
		VaultsRaw:     []byte(`[{"id":"v1","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "Primary Secret", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1}},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// 1. Running `op item list --account secondary --format json` must NOT wipe primary snapshot!
	var out, errBuf bytes.Buffer
	code := Run(Options{
		RealBin: realBin,
		Args:    []string{"item", "list", "--account", "secondary", "--format", "json"},
		Env:     os.Environ(),
		Stdout:  &out,
		Stderr:  &errBuf,
		Client:  client,
		Config:  &cfg,
		TTL:     10 * time.Minute,
	})
	if code != 0 {
		t.Fatalf("cross-account item list failed: code=%d err=%q", code, errBuf.String())
	}
	st, err := client.Status()
	if err != nil || st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.ItemCount != 1 {
		t.Fatalf("cross-account item list wiped primary snapshot! snap=%+v err=%v", st.Snapshot, err)
	}

	// 2. Running `op item list --config /tmp/alt-op --format json` must also skip reconciliation!
	out.Reset()
	errBuf.Reset()
	code = Run(Options{
		RealBin: realBin,
		Args:    []string{"item", "list", "--config", "/tmp/alt-op", "--format", "json"},
		Env:     os.Environ(),
		Stdout:  &out,
		Stderr:  &errBuf,
		Client:  client,
		Config:  &cfg,
		TTL:     10 * time.Minute,
	})
	if code != 0 {
		t.Fatalf("--config item list failed: code=%d err=%q", code, errBuf.String())
	}
	st, err = client.Status()
	if err != nil || st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.ItemCount != 1 {
		t.Fatalf("--config item list wiped primary snapshot! snap=%+v err=%v", st.Snapshot, err)
	}
}
