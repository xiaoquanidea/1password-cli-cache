package wrapper

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/classify"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/opready"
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

func TestWrapperPassiveReconcileSelfHealsListAndBypassReadPreservesList(t *testing.T) {
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "op-calls.log")
	realBin := filepath.Join(dir, "real-op")
	script := `#!/bin/sh
echo "$*" >> "` + counterFile + `"
case "$1 $2" in
  "item create")
    echo '{"id":"i3","title":"Created Item"}'
    ;;
  "item list")
    if [ "$OP_INCLUDE_ARCHIVE" = "true" ]; then
      echo '[{"id":"i1","title":"Stable App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1},{"id":"i-arch","title":"Archived Item","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1}]'
    else
      echo '[{"id":"i1","title":"Stable App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1},{"id":"i2","title":"Rotated App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":2},{"id":"i3","title":"Created Item","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1},{"id":"i4","title":"Other App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1},{"id":"cc1","title":"Corp Visa","vault":{"id":"v1","name":"Personal"},"category":"CREDIT_CARD","version":1}]'
    fi
    ;;
  "item get")
    case "$3" in
      i2|"Rotated App")
        echo '{"id":"i2","title":"Rotated App","version":2,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"new-rotated-pass"}]}'
        ;;
      i1|"Stable App")
        echo '{"id":"i1","title":"Stable App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"fresh-stable-pass"}]}'
        ;;
      *)
        echo '{"id":"i3","title":"Created Item","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"created-pass"}]}'
        ;;
    esac
    ;;
  *)
    echo '{}'
    ;;
esac
`
	if err := os.WriteFile(realBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake op: %v", err)
	}
	countCalls := func() int {
		b, err := os.ReadFile(counterFile)
		if err != nil {
			return 0
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) == 1 && lines[0] == "" {
			return 0
		}
		return len(lines)
	}

	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	item1 := []byte(`{"id":"i1","title":"Stable App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"old-stable-pass"}]}`)
	item2 := []byte(`{"id":"i2","title":"Rotated App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"old-rotated-pass"}]}`)
	item4 := []byte(`{"id":"i4","title":"Other App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"other-pass"}]}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作与开发全量",
		Categories: []string{"Login"},
		TTLSeconds: 3600,
		KeepOnLock: true,
		VaultsRaw:  []byte(`[{"id":"v1","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Stable App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Stable App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1}`)},
			{ID: "i2", Title: "Rotated App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i2","title":"Rotated App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1}`)},
			{ID: "i4", Title: "Other App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i4","title":"Other App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": item1, "i2": item2, "i4": item4},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	runOp := func(args []string, extraEnv ...string) (int, string) {
		t.Helper()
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
		})
		return code, out.String()
	}

	// 1. `op item create --vault Personal` marks Personal list stale (1 upstream call).
	if code, _ := runOp([]string{"item", "create", "--vault", "Personal", "--category", "Login", "--title", "Created Item"}); code != 0 {
		t.Fatalf("item create failed: code=%d", code)
	}
	if got := countCalls(); got != 1 {
		t.Fatalf("expected 1 upstream call after item create, got %d", got)
	}

	// 2. First `op item list --format json` misses once (incomplete_vault), returns full list including
	//    a CREDIT_CARD (refused from on-demand cache!), passively reconciles & self-heals snapshot ListItems!
	code, out1 := runOp([]string{"item", "list", "--format", "json"})
	if code != 0 || !strings.Contains(out1, "Created Item") {
		t.Fatalf("first item list failed: code=%d out=%q", code, out1)
	}
	if got := countCalls(); got != 2 {
		t.Fatalf("expected 2 upstream calls after first item list, got %d", got)
	}

	// 3. Second & third `op item list --format json` MUST hit healed snapshot with 0 upstream calls,
	//    include Created Item & Rotated App, and NEVER contain Corp Visa (CREDIT_CARD)!
	for i := 0; i < 2; i++ {
		code, outHit := runOp([]string{"item", "list", "--format", "json"})
		if code != 0 {
			t.Fatalf("repeat item list #%d failed: code=%d", i+1, code)
		}
		if !strings.Contains(outHit, "Created Item") || !strings.Contains(outHit, "Rotated App") || !strings.Contains(outHit, "Stable App") {
			t.Fatalf("healed snapshot list missing expected items: %q", outHit)
		}
		if strings.Contains(outHit, "Corp Visa") || strings.Contains(outHit, "CREDIT_CARD") {
			t.Fatalf("excluded CREDIT_CARD leaked into healed snapshot ListItems: %q", outHit)
		}
	}
	if got := countCalls(); got != 2 {
		t.Fatalf("repeat item list calls should hit healed snapshot with 0 extra upstream calls, got total=%d", got)
	}

	// 4. Unchanged Stable App STILL hits snapshot (0 upstream calls), while remotely rotated Rotated App
	//    misses snapshot once and fetches fresh secret!
	code, stableOut := runOp([]string{"item", "get", "Stable App", "--format", "json"})
	if code != 0 || !strings.Contains(stableOut, "old-stable-pass") {
		t.Fatalf("Stable App should hit snapshot: code=%d out=%q", code, stableOut)
	}
	if got := countCalls(); got != 2 {
		t.Fatalf("Stable App should not hit upstream, got total=%d", got)
	}
	code, rotatedOut := runOp([]string{"item", "get", "Rotated App", "--format", "json"})
	if code != 0 || !strings.Contains(rotatedOut, "new-rotated-pass") {
		t.Fatalf("Rotated App should fetch fresh secret: code=%d out=%q", code, rotatedOut)
	}
	if got := countCalls(); got != 3 {
		t.Fatalf("Rotated App should trigger exactly 1 upstream fetch, got total=%d", got)
	}

	// 5. OP_NO_CACHE=1 bypass read of Stable App evicts ONLY its secret (not ListItems / MissingScopes!):
	//    next `op item list` MUST still hit snapshot (0 upstream calls), while next `op item get Stable App` fetches fresh!
	code, bypassOut := runOp([]string{"item", "get", "Stable App", "--format", "json"}, "OP_NO_CACHE=1")
	if code != 0 || !strings.Contains(bypassOut, "fresh-stable-pass") {
		t.Fatalf("bypass read Stable App failed: code=%d out=%q", code, bypassOut)
	}
	if got := countCalls(); got != 4 {
		t.Fatalf("bypass read should hit upstream once, got total=%d", got)
	}
	code, listAfterBypass := runOp([]string{"item", "list", "--format", "json"})
	if code != 0 || !strings.Contains(listAfterBypass, "Stable App") || !strings.Contains(listAfterBypass, "Other App") {
		t.Fatalf("item list after bypass_read must hit snapshot & keep Stable App: code=%d out=%q", code, listAfterBypass)
	}
	if got := countCalls(); got != 4 {
		t.Fatalf("item list after bypass_read must NOT hit upstream, got total=%d", got)
	}
	// Normal `op item get Stable App` after bypass_read must fetch fresh secret (no stale snapshot secret!),
	// while unrelated Other App still hits snapshot with 0 upstream calls!
	code, stableFresh := runOp([]string{"item", "get", "Stable App", "--format", "json"})
	if code != 0 || !strings.Contains(stableFresh, "fresh-stable-pass") {
		t.Fatalf("Stable App after bypass_read must return fresh secret: code=%d out=%q", code, stableFresh)
	}
	if got := countCalls(); got != 5 {
		t.Fatalf("Stable App after bypass_read should fetch once from upstream, got total=%d", got)
	}
	code, otherHit := runOp([]string{"item", "get", "Other App", "--format", "json"})
	if code != 0 || !strings.Contains(otherHit, "other-pass") {
		t.Fatalf("Other App should still hit snapshot: code=%d out=%q", code, otherHit)
	}
	if got := countCalls(); got != 5 {
		t.Fatalf("Other App should hit snapshot with 0 upstream calls, got total=%d", got)
	}

	// 6. OP_INCLUDE_ARCHIVE=true item list MUST NOT pollute ListItems with archived items!
	code, archOut := runOp([]string{"item", "list", "--format", "json"}, "OP_INCLUDE_ARCHIVE=true")
	if code != 0 || !strings.Contains(archOut, "Archived Item") {
		t.Fatalf("archive item list failed: code=%d out=%q", code, archOut)
	}
	code, listAfterArch := runOp([]string{"item", "list", "--format", "json"})
	if code != 0 || strings.Contains(listAfterArch, "Archived Item") {
		t.Fatalf("OP_INCLUDE_ARCHIVE=true polluted snapshot ListItems: %q", listAfterArch)
	}
	if got := countCalls(); got != 6 {
		t.Fatalf("normal item list after archive list should still hit snapshot (total=6), got %d", got)
	}
}

func TestWrapperCreateAndEditWriteThroughToSnapshot(t *testing.T) {
	dir := t.TempDir()
	counterPath := filepath.Join(dir, "count")
	fakeOp := filepath.Join(dir, "real-op")
	script := `#!/bin/sh
COUNT_FILE="` + counterPath + `"
n=0
if [ -f "$COUNT_FILE" ]; then n=$(cat "$COUNT_FILE"); fi
n=$((n + 1))
echo "$n" > "$COUNT_FILE"

case "$*" in
  *"item create"*"--category"*"Credit Card"*)
    printf '%s\n' '{"id":"cc1","title":"Corp Card","version":1,"vault":{"id":"v1","name":"Personal"},"category":"CREDIT_CARD","fields":[{"id":"ccnum","type":"CONCEALED","label":"number","value":"4111-1111"}]}'
    exit 0
    ;;
  *"item create"*"--format"*"json"*"Example DB"*|*"item create"*"Example DB"*"--format"*"json"*)
    printf '%s\n' '{"id":"db1","title":"Example DB","version":1,"updated_at":"2026-12-18T16:03:13Z","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work/ops"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-db-1","reference":"op://Personal/Example DB/password"},{"id":"otp1","type":"OTP","label":"one-time password","value":"otpauth://totp/ExampleDB?secret=SEED123","totp":"654321"}]}'
    exit 0
    ;;
  *"item create"*"Bypass DB"*)
    printf '%s\n' '{"id":"db-bypass","title":"Bypass DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-bypass"}]}'
    exit 0
    ;;
  *"item create"*"Paused DB"*)
    printf '%s\n' '{"id":"db-paused","title":"Paused DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-paused"}]}'
    exit 0
    ;;
  *"item create"*"Other Acct DB"*)
    printf '%s\n' '{"id":"db-other","title":"Other Acct DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-other"}]}'
    exit 0
    ;;
  *"item create"*"Env Format DB"*)
    printf '%s\n' '{"id":"db-envfmt","title":"Env Format DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-envfmt"}]}'
    exit 0
    ;;
  *"item create"*"Plain Text DB"*)
    printf 'ID: db-plain\nTitle: Plain Text DB\n'
    exit 0
    ;;
  *"item edit"*"db1"*"--cache=false"*)
    printf '%s\n' '{"id":"db1","title":"Example DB Renamed","version":3,"updated_at":"2026-12-18T16:06:00Z","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work/ops"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-db-bypass-edit"}]}'
    exit 0
    ;;
  *"item edit"*"db1"*"--format"*"json"*)
    printf '%s\n' '{"id":"db1","title":"Example DB Renamed","version":2,"updated_at":"2026-12-18T16:05:00Z","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work/ops"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-db-2","reference":"op://Personal/Example DB Renamed/password"}]}'
    exit 0
    ;;
  *"item edit"*"db-envfmt"*)
    printf '%s\n' '{"id":"db-envfmt","title":"Env Format DB","version":2,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"secret-envfmt-bypass"}]}'
    exit 0
    ;;
  *)
    printf '%s\n' '{"id":"fallback","title":"Fallback"}'
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeOp, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake op: %v", err)
	}

	sock := shortTempSock(t)
	cfg := config.Default()
	d := cache.NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	whoamiRaw := []byte(`{"url":"https://my.1password.com","email":"dev@example.com","user_uuid":"u1","account_uuid":"acct-1"}`)
	accountsRaw := []byte(`[{"url":"https://my.1password.com","email":"dev@example.com","user_uuid":"u1","account_uuid":"acct-1","shorthand":"my"}]`)
	existingJSON := []byte(`{"id":"i1","title":"Existing App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"existing-pass"}]}`)

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:        vaultindex.ScopeWork,
		ScopeLabel:   vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		AccountScope: "",
		Categories:   vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:   600,
		KeepOnLock:   true,
		VaultsRaw:    vaultsRaw,
		WhoamiRaw:    whoamiRaw,
		AccountsRaw:  accountsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Existing App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Existing App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": existingJSON},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	runOp := func(c config.Config, args []string, extraEnv ...string) (int, string) {
		var out, errBuf bytes.Buffer
		env := append([]string{"PATH=" + os.Getenv("PATH")}, extraEnv...)
		code := Run(Options{
			RealBin: fakeOp,
			Args:    args,
			Env:     env,
			Stdout:  &out,
			Stderr:  &errBuf,
			Client:  client,
			Config:  &c,
			UseExec: false,
		})
		return code, out.String()
	}

	// 1. op item create --format json writes through into active snapshot.
	code, createOut := runOp(cfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Example DB", "--format", "json"})
	if code != 0 || !strings.Contains(createOut, `"id":"db1"`) {
		t.Fatalf("item create failed: code=%d out=%q", code, createOut)
	}
	if got := readCount(t, counterPath); got != 1 {
		t.Fatalf("expected 1 real op call after create, got %d", got)
	}

	// 2. Immediate `op item get`, `op read`, and `op item list` MUST ALL hit snapshot with 0 extra real op calls!
	code, getOut := runOp(cfg, []string{"item", "get", "Example DB", "--format", "json"})
	if code != 0 || !strings.Contains(getOut, `"secret-db-1"`) {
		t.Fatalf("immediate item get after create should hit snapshot: code=%d out=%q", code, getOut)
	}
	if strings.Contains(getOut, "SEED123") || strings.Contains(getOut, "654321") {
		t.Fatalf("write-through MUST strip OTP seed and live totp code: %q", getOut)
	}
	if got := readCount(t, counterPath); got != 1 {
		t.Fatalf("immediate item get triggered extra real op call (count=%d)", got)
	}

	code, readOut := runOp(cfg, []string{"read", "op://Personal/Example DB/password"})
	if code != 0 || readOut != "secret-db-1\n" {
		t.Fatalf("immediate op read after create failed: code=%d out=%q", code, readOut)
	}
	if got := readCount(t, counterPath); got != 1 {
		t.Fatalf("immediate op read triggered extra real op call (count=%d)", got)
	}

	code, listOut := runOp(cfg, []string{"item", "list", "--vault", "Personal", "--format", "json"})
	if code != 0 || !strings.Contains(listOut, `"Example DB"`) || !strings.Contains(listOut, `"Existing App"`) {
		t.Fatalf("immediate item list after create failed: code=%d out=%q", code, listOut)
	}
	if strings.Contains(listOut, "secret-db-1") || strings.Contains(listOut, `"fields"`) {
		t.Fatalf("SummaryJSON in item list MUST NOT leak secret values or fields: %q", listOut)
	}
	if got := readCount(t, counterPath); got != 1 {
		t.Fatalf("immediate item list triggered extra real op call (count=%d)", got)
	}

	// 3. op item edit --format json updates snapshot in-place (including title rename) with 0 extra reads!
	code, editOut := runOp(cfg, []string{"item", "edit", "db1", "--title", "Example DB Renamed", "--format", "json"})
	if code != 0 || !strings.Contains(editOut, `"secret-db-2"`) {
		t.Fatalf("item edit failed: code=%d out=%q", code, editOut)
	}
	if got := readCount(t, counterPath); got != 2 {
		t.Fatalf("expected 2 real op calls after edit, got %d", got)
	}

	code, getRenamed := runOp(cfg, []string{"item", "get", "Example DB Renamed", "--format", "json"})
	if code != 0 || !strings.Contains(getRenamed, `"secret-db-2"`) {
		t.Fatalf("immediate item get after edit should hit snapshot with new value: code=%d out=%q", code, getRenamed)
	}
	if got := readCount(t, counterPath); got != 2 {
		t.Fatalf("immediate item get after edit triggered extra real op call (count=%d)", got)
	}

	// Old title must no longer resolve from snapshot.
	resOld, _, tokOld, _, missOld, err := client.AcquireWithQueryEx("k-old-title", []string{"item", "get", "Example DB", "--format", "json"}, "", "", "", 5*time.Second)
	if err != nil || resOld != cache.AcquireMiss || missOld != "item_not_found" {
		t.Fatalf("old title after rename must miss with item_not_found, got res=%v miss=%q err=%v", resOld, missOld, err)
	}
	client.Abort("k-old-title", tokOld)

	// 3b. OP_FORMAT=json also enables write-through on item create.
	code, envFmtOut := runOp(cfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Env Format DB"}, "OP_FORMAT=json")
	if code != 0 || !strings.Contains(envFmtOut, `"id":"db-envfmt"`) {
		t.Fatalf("OP_FORMAT=json item create failed: code=%d out=%q", code, envFmtOut)
	}
	callsBeforeEnvGet := readCount(t, counterPath)
	code, getEnvFmt := runOp(cfg, []string{"item", "get", "Env Format DB", "--format", "json"})
	if code != 0 || !strings.Contains(getEnvFmt, `"secret-envfmt"`) || readCount(t, counterPath) != callsBeforeEnvGet {
		t.Fatalf("OP_FORMAT=json created item should hit snapshot with 0 extra calls: code=%d out=%q calls=%d/%d", code, getEnvFmt, readCount(t, counterPath), callsBeforeEnvGet)
	}

	// 4. Safety guards: Excluded category, OP_NO_CACHE=1, --cache=false, paused config, cross-account MUST NOT write through.
	// Explicitly assert stdout contains each expected mock ID so stubs can never silently fall through to fallback!
	code, ccOut := runOp(cfg, []string{"item", "create", "--category", "Credit Card", "--vault", "Personal", "--title", "Corp Card", "--format", "json"})
	if code != 0 || !strings.Contains(ccOut, `"id":"cc1"`) {
		t.Fatalf("credit card create unexpected: code=%d out=%q", code, ccOut)
	}
	code, bypassOut := runOp(cfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Bypass DB", "--format", "json"}, "OP_NO_CACHE=1")
	if code != 0 || !strings.Contains(bypassOut, `"id":"db-bypass"`) {
		t.Fatalf("bypass create unexpected: code=%d out=%q", code, bypassOut)
	}
	code, cacheFalseOut := runOp(cfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Bypass DB", "--cache=false", "--format", "json"})
	if code != 0 || !strings.Contains(cacheFalseOut, `"id":"db-bypass"`) {
		t.Fatalf("--cache=false create unexpected: code=%d out=%q", code, cacheFalseOut)
	}
	pausedCfg := cfg
	pausedCfg.Enabled = false
	code, pausedOut := runOp(pausedCfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Paused DB", "--format", "json"})
	if code != 0 || !strings.Contains(pausedOut, `"id":"db-paused"`) {
		t.Fatalf("paused create unexpected: code=%d out=%q", code, pausedOut)
	}
	code, otherAcctOut := runOp(cfg, []string{"item", "create", "--account", "other.1password.com", "--category", "Database", "--vault", "Personal", "--title", "Other Acct DB", "--format", "json"})
	if code != 0 || !strings.Contains(otherAcctOut, `"id":"db-other"`) {
		t.Fatalf("cross-account create unexpected: code=%d out=%q", code, otherAcctOut)
	}

	// Bypassed `item edit` (--cache=false / OP_NO_CACHE=1) MUST evict old snapshot item WITHOUT writing through new secret!
	code, editBypassOut := runOp(cfg, []string{"item", "edit", "db1", "--cache=false", "--format", "json"})
	if code != 0 || !strings.Contains(editBypassOut, `"secret-db-bypass-edit"`) {
		t.Fatalf("--cache=false edit unexpected: code=%d out=%q", code, editBypassOut)
	}
	code, editNoCacheOut := runOp(cfg, []string{"item", "edit", "db-envfmt", "--format", "json"}, "OP_NO_CACHE=1")
	if code != 0 || !strings.Contains(editNoCacheOut, `"secret-envfmt-bypass"`) {
		t.Fatalf("OP_NO_CACHE=1 edit unexpected: code=%d out=%q", code, editNoCacheOut)
	}

	st, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	for _, it := range st.Snapshot.Items {
		if it.ID == "cc1" || it.ID == "db-bypass" || it.ID == "db-paused" || it.ID == "db-other" || it.ID == "db1" || it.ID == "db-envfmt" {
			t.Fatalf("forbidden or bypass-edited item %+v must NOT be present in snapshot", it)
		}
	}

	// 5. Plain-text (non-JSON) item create still falls back gracefully and marks vault list stale.
	code, _ = runOp(cfg, []string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Plain Text DB"})
	if code != 0 {
		t.Fatalf("plain create failed: %d", code)
	}
	resListAfterPlain, _, tokListAfterPlain, _, missListAfterPlain, err := client.AcquireWithQueryEx(
		"k-list-after-plain-create",
		[]string{"item", "list", "--vault", "Personal", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resListAfterPlain != cache.AcquireMiss || missListAfterPlain != "incomplete_vault" {
		t.Fatalf("non-JSON create should still mark vault list incomplete_vault, got res=%v miss=%q err=%v", resListAfterPlain, missListAfterPlain, err)
	}
	client.Abort("k-list-after-plain-create", tokListAfterPlain)
}

func TestEffectiveTTLUnifiedAndOverrides(t *testing.T) {
	cfg := config.Default()
	cfg.TTLSeconds = 4 * 3600
	cfg.PreauthTTLSeconds = 8 * 3600
	cfg.ListTTLSeconds = 75

	getDecision := classify.Analyze([]string{"item", "get", "GitLab"}, nil)
	if got := effectiveTTL(Options{}, cfg, getDecision); got != 0 {
		t.Fatalf("expected normal item get to return 0 (delegate to daemon unified TTL), got %v", got)
	}

	readDecision := classify.Analyze([]string{"read", "op://Personal/GitLab/password"}, nil)
	if got := effectiveTTL(Options{}, cfg, readDecision); got != 0 {
		t.Fatalf("expected normal op read to return 0 (delegate to daemon unified TTL), got %v", got)
	}

	listDecision := classify.Analyze([]string{"item", "list", "--format", "json"}, nil)
	if got := effectiveTTL(Options{}, cfg, listDecision); got != 75*time.Second {
		t.Fatalf("expected item list to use cfg.ListTTL()=75s, got %v", got)
	}

	if got := effectiveTTL(Options{Env: []string{"OP_CACHE_TTL=2m"}}, cfg, getDecision); got != 2*time.Minute {
		t.Fatalf("expected OP_CACHE_TTL=2m override, got %v", got)
	}

	if got := effectiveTTL(Options{TTL: 5 * time.Minute, Env: []string{"OP_CACHE_TTL=2m"}}, cfg, getDecision); got != 5*time.Minute {
		t.Fatalf("expected explicit opts.TTL=5m to take highest precedence, got %v", got)
	}
}

func TestWrapperEnvironmentSecretAndProvisioningCompat(t *testing.T) {
	realBin, counterPath := makeFakeOp(t)
	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	item1 := []byte(`{"id":"i1","title":"Stable App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"snap-pass"}]}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作与开发全量",
		Categories: []string{"Login"},
		TTLSeconds: 3600,
		KeepOnLock: true,
		VaultsRaw:  []byte(`[{"id":"v1","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Stable App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Stable App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","version":1}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	runOp := func(args []string) (int, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := Run(Options{
			RealBin: realBin,
			Args:    args,
			Env:     []string{"PATH=" + os.Getenv("PATH")},
			Stdout:  &out,
			Stderr:  &errBuf,
			Client:  client,
			Config:  &cfg,
			TTL:     10 * time.Minute,
		})
		return code, out.String()
	}

	// Warm on-demand cache (1 upstream call).
	code, out1 := runOp([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || readCount(t, counterPath) != 1 {
		t.Fatalf("warm on-demand cache failed: code=%d count=%d", code, readCount(t, counterPath))
	}

	// Read-only op 2.43+/2.44/2.45-beta environment queries pass through to real op
	// and MUST NOT wipe active preauth snapshot or on-demand cache.
	readOnlyEnvCmds := [][]string{
		{"environment", "get", "Staging"},
		{"environment", "secret", "list", "Staging", "--format=dotenv", "--reveal"},
		{"environment", "secret", "--format=dotenv", "--reveal", "list", "Staging"},
		{"environment", "secret", "get", "API_KEY", "--environment", "Staging", "--reveal"},
		{"environment", "secret", "--environment", "Staging", "--reveal", "get", "API_KEY"},
	}
	for _, args := range readOnlyEnvCmds {
		if c, _ := runOp(args); c != 0 {
			t.Fatalf("read-only %v failed: code=%d", args, c)
		}
	}
	callsAfterEnvReads := readCount(t, counterPath)
	if callsAfterEnvReads != 1+len(readOnlyEnvCmds) {
		t.Fatalf("expected %d upstream calls after passthrough env reads, got %d", 1+len(readOnlyEnvCmds), callsAfterEnvReads)
	}

	// Verify both on-demand entry AND preauth snapshot are still served with 0 extra upstream calls.
	code, out2 := runOp([]string{"item", "get", "gitlab", "--format", "json"})
	if code != 0 || out2 != out1 || readCount(t, counterPath) != callsAfterEnvReads {
		t.Fatalf("on-demand cache should remain intact after environment secret reads: code=%d count=%d", code, readCount(t, counterPath))
	}
	code, snapOut := runOp([]string{"read", "op://Personal/Stable App/password"})
	if code != 0 || strings.TrimSpace(snapOut) != "snap-pass" || readCount(t, counterPath) != callsAfterEnvReads {
		t.Fatalf("preauth snapshot should remain intact after environment secret reads: code=%d out=%q count=%d", code, snapOut, readCount(t, counterPath))
	}

	// Mutating op 2.44.0 command (`op provisioning configure`) MUST invalidate cache & snapshot.
	if c, _ := runOp([]string{"provisioning", "configure"}); c != 0 {
		t.Fatalf("provisioning configure failed: code=%d", c)
	}
	st, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Snapshot != nil && st.Snapshot.Active {
		t.Fatalf("expected provisioning configure to clear active snapshot")
	}
	if st.Entries != 0 {
		t.Fatalf("expected provisioning configure to clear on-demand entries, got %d", st.Entries)
	}
}

func makeTestEd25519SSHItemJSON(t *testing.T, id, title, vaultID, vaultName string, version int) ([]byte, []byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	var keyBlob bytes.Buffer
	writeStr := func(b []byte) {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(b)))
		keyBlob.Write(l[:])
		keyBlob.Write(b)
	}
	writeStr([]byte("ssh-ed25519"))
	writeStr(pub)

	pubLine := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(keyBlob.Bytes()) + " " + title
	compact, err := json.Marshal(map[string]any{
		"id":       id,
		"title":    title,
		"version":  version,
		"category": "SSH_KEY",
		"vault":    map[string]any{"id": vaultID, "name": vaultName},
		"fields": []map[string]any{
			{"id": "public_key", "type": "STRING", "label": "public key", "value": pubLine},
			{"id": "private_key", "type": "SSHKEY", "label": "private key", "value": string(privPEM)},
		},
	})
	if err != nil {
		t.Fatalf("marshal ssh item: %v", err)
	}
	pretty, err := json.MarshalIndent(map[string]any{
		"fields": []map[string]any{
			{"label": "public key", "type": "STRING", "id": "public_key", "value": pubLine},
			{"label": "private key", "type": "SSHKEY", "id": "private_key", "value": string(privPEM)},
		},
		"vault":    map[string]any{"name": vaultName, "id": vaultID},
		"category": "SSH_KEY",
		"version":  version,
		"title":    title,
		"id":       id,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal pretty ssh item: %v", err)
	}
	return compact, pretty
}

func TestBypassReadPreservesUnchangedSSHKeyAndSelfHealsStale(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("OP_CACHE_CONFIG", cfgPath)
	t.Setenv("OP_CACHE_SSH_CONFIG", "none")
	testCfg := config.Default()
	testCfg.SSHAgentEnabled = true
	if err := config.SaveTo(cfgPath, testCfg); err != nil {
		t.Fatalf("SaveTo config: %v", err)
	}

	counterPath := filepath.Join(dir, "count")
	sshOutFile := filepath.Join(dir, "ssh_item.json")
	manualOutFile := filepath.Join(dir, "manual_item.json")
	fakeOp := filepath.Join(dir, "real-op")

	sshCompactV1, sshPrettyV1 := makeTestEd25519SSHItemJSON(t, "ssh-item-1", "Test Laptop SSH", "va111111111111111111111111", "Personal", 1)
	_, sshPrettyV2 := makeTestEd25519SSHItemJSON(t, "ssh-item-1", "Test Laptop SSH", "va111111111111111111111111", "Personal", 2)
	manualItemJSON := []byte(`{"id":"manual-1","title":"Manually Evicted","version":1,"vault":{"id":"va111111111111111111111111","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"m-pass"}]}`)

	if err := os.WriteFile(sshOutFile, sshPrettyV1, 0o600); err != nil {
		t.Fatalf("write sshOutFile: %v", err)
	}
	if err := os.WriteFile(manualOutFile, manualItemJSON, 0o600); err != nil {
		t.Fatalf("write manualOutFile: %v", err)
	}

	script := `#!/bin/sh
COUNT_FILE="` + counterPath + `"
n=0
if [ -f "$COUNT_FILE" ]; then n=$(cat "$COUNT_FILE"); fi
n=$((n + 1))
echo "$n" > "$COUNT_FILE"
case "$*" in
  *"ssh-item-1"*)
    cat "` + sshOutFile + `"
    ;;
  *"manual-1"*)
    cat "` + manualOutFile + `"
    ;;
  *)
    echo '{}'
    ;;
esac
`
	if err := os.WriteFile(fakeOp, []byte(script), 0o755); err != nil {
		t.Fatalf("write fakeOp: %v", err)
	}

	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作与开发全量",
		Categories: []string{"Login", "SSH Key"},
		TTLSeconds: 3600,
		KeepOnLock: true,
		VaultsRaw:  []byte(`[{"id":"va111111111111111111111111","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "ssh-item-1", Title: "Test Laptop SSH", VaultID: "va111111111111111111111111", VaultName: "Personal", Category: "SSH_KEY", Version: 1, SummaryJSON: []byte(`{"id":"ssh-item-1","title":"Test Laptop SSH","vault":{"id":"va111111111111111111111111","name":"Personal"},"category":"SSH_KEY","version":1}`)},
			{ID: "manual-1", Title: "Manually Evicted", VaultID: "va111111111111111111111111", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"manual-1","title":"Manually Evicted","vault":{"id":"va111111111111111111111111","name":"Personal"},"category":"LOGIN","version":1}`)},
		},
		ItemFullJSONs: map[string][]byte{
			"ssh-item-1": sshCompactV1,
			"manual-1":   manualItemJSON,
		},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	runOp := func(args []string, extraEnv ...string) (int, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		env := append([]string{"PATH=" + os.Getenv("PATH")}, extraEnv...)
		code := Run(Options{
			RealBin: fakeOp,
			Args:    args,
			Env:     env,
			Stdout:  &out,
			Stderr:  &errBuf,
			Client:  client,
			Config:  &cfg,
			TTL:     10 * time.Minute,
		})
		return code, out.String()
	}

	st0, err := client.Status()
	if err != nil || st0.SSHAgentKeys != 1 {
		t.Fatalf("expected 1 cached SSH key initially, got %+v err=%v", st0, err)
	}

	// 1. Read-only OP_NO_CACHE=1 get of UNCHANGED SSH key (even with pretty JSON / different key order)
	//    MUST NOT evict the snapshot item or drop sshPubKeys!
	code, bypassOut1 := runOp([]string{"item", "get", "ssh-item-1", "--format=json"}, "OP_NO_CACHE=1")
	if code != 0 || !strings.Contains(bypassOut1, "Test Laptop SSH") {
		t.Fatalf("unchanged bypass read failed: code=%d out=%q", code, bypassOut1)
	}
	st1, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st1.SSHAgentKeys != 1 {
		t.Fatalf("unchanged OP_NO_CACHE=1 read must preserve SSH key in RAM, got SSHAgentKeys=%d", st1.SSHAgentKeys)
	}
	if st1.Snapshot == nil || st1.Snapshot.ItemCount != 2 {
		t.Fatalf("unchanged OP_NO_CACHE=1 read must preserve snapshot ItemCount=2, got %+v", st1.Snapshot)
	}
	for _, ev := range st1.RecentEvents {
		if ev.Outcome == "delete" && strings.Contains(ev.TargetHint, "Test Laptop SSH") {
			t.Fatalf("unchanged OP_NO_CACHE=1 read must not log spurious delete event: %+v", ev)
		}
	}

	// 2. When the SSH key actually rotated on upstream, OP_NO_CACHE=1 read MUST evict the stale snapshot key
	//    (and never write secrets on OP_NO_CACHE=1).
	if err := os.WriteFile(sshOutFile, sshPrettyV2, 0o600); err != nil {
		t.Fatalf("write rotated sshOutFile: %v", err)
	}
	code, _ = runOp([]string{"item", "get", "ssh-item-1", "--format=json"}, "OP_NO_CACHE=1")
	if code != 0 {
		t.Fatalf("rotated bypass read failed: code=%d", code)
	}
	st2, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st2.SSHAgentKeys != 0 {
		t.Fatalf("rotated OP_NO_CACHE=1 read must evict stale SSH key, got SSHAgentKeys=%d", st2.SSHAgentKeys)
	}

	// 3. Subsequent normal `op item get ssh-item-1 --format=json` fetches v2 once and self-heals snapshot + sshPubKeys!
	callsBeforeHeal := readCount(t, counterPath)
	code, healedOut := runOp([]string{"item", "get", "ssh-item-1", "--format=json"})
	if code != 0 || !strings.Contains(healedOut, `"version": 2`) {
		t.Fatalf("normal item get after stale eviction failed: code=%d out=%q", code, healedOut)
	}
	if got := readCount(t, counterPath); got != callsBeforeHeal+1 {
		t.Fatalf("expected 1 upstream fetch to heal snapshot, got %d -> %d", callsBeforeHeal, got)
	}
	st3, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st3.SSHAgentKeys != 1 {
		t.Fatalf("normal item get should self-heal SSHAgentKeys back to 1, got %d", st3.SSHAgentKeys)
	}
	if st3.Entries != 0 {
		t.Fatalf("self-healed snapshot item should not duplicate into on-demand entries, got Entries=%d", st3.Entries)
	}
	// Follow-up read hits healed snapshot with 0 upstream calls.
	code, hitOut := runOp([]string{"item", "get", "ssh-item-1", "--format=json"})
	if code != 0 || !strings.Contains(hitOut, `"version":2`) || readCount(t, counterPath) != callsBeforeHeal+1 {
		t.Fatalf("expected healed snapshot hit with 0 extra calls: code=%d count=%d out=%q", code, readCount(t, counterPath), hitOut)
	}

	// 4. Manually evicted item (`delete-index`) MUST NOT be resurrected into snapshot by normal `op item get`.
	if deleted, err := client.DeleteSnapshotItem("manual-1"); err != nil || !deleted {
		t.Fatalf("DeleteSnapshotItem(manual-1) failed: deleted=%v err=%v", deleted, err)
	}
	code, _ = runOp([]string{"item", "get", "manual-1", "--format=json"})
	if code != 0 {
		t.Fatalf("normal get of manually deleted item failed: code=%d", code)
	}
	st4, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	for _, it := range st4.Snapshot.Items {
		if it.ID == "manual-1" {
			t.Fatalf("manually deleted snapshot item must NOT be resurrected into snapshot: %+v", it)
		}
	}
	if st4.Entries != 1 {
		t.Fatalf("manually deleted item should fall back to on-demand entry only, got Entries=%d", st4.Entries)
	}
}

func TestEditWithVaultIDEvictsOnDemandEntryByVaultName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OP_CACHE_CONFIG", filepath.Join(dir, "config.json"))
	t.Setenv("OP_CACHE_SSH_CONFIG", "none")
	counterPath := filepath.Join(dir, "count")
	stateFile := filepath.Join(dir, "tag")
	if err := os.WriteFile(stateFile, []byte("old-tag"), 0o600); err != nil {
		t.Fatalf("write stateFile: %v", err)
	}
	fakeOp := filepath.Join(dir, "real-op")

	const personalVaultID = "va111111111111111111111111"
	const workVaultID = "va222222222222222222222222"

	script := `#!/bin/sh
COUNT_FILE="` + counterPath + `"
n=0
if [ -f "$COUNT_FILE" ]; then n=$(cat "$COUNT_FILE"); fi
n=$((n + 1))
echo "$n" > "$COUNT_FILE"
TAG=$(cat "` + stateFile + `")
case "$1 $2" in
  "item get")
    case "$*" in
      *"Work"*|*"` + workVaultID + `"*)
        echo '{"id":"it-work","title":"Shared Console","version":1,"vault":{"id":"` + workVaultID + `","name":"Work"},"category":"LOGIN","tags":["work/ops"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"work-pw"}]}'
        ;;
      *)
        echo '{"id":"it-personal","title":"Shared Console","version":1,"vault":{"id":"` + personalVaultID + `","name":"Personal"},"category":"LOGIN","tags":["'"$TAG"'"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"personal-pw"}]}'
        ;;
    esac
    ;;
  "read op://Personal/Shared")
    echo "personal-$TAG"
    ;;
  "read "*)
    echo "personal-$TAG"
    ;;
  "item edit")
    echo "new-tag" > "` + stateFile + `"
    case "$*" in
      *"--format"*)
        echo '{"id":"it-personal","title":"Shared Console","version":2,"vault":{"id":"` + personalVaultID + `","name":"Personal"},"category":"LOGIN","tags":["new-tag"],"fields":[{"id":"password","type":"CONCEALED","label":"password","value":"personal-new-tag"}]}'
        ;;
      *)
        echo "Edited Shared Console"
        ;;
    esac
    ;;
  *)
    echo '{}'
    ;;
esac
`
	if err := os.WriteFile(fakeOp, []byte(script), 0o755); err != nil {
		t.Fatalf("write fakeOp: %v", err)
	}

	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	cfg := config.Default()

	// Install snapshot that knows vault ID <-> Name mappings (without it-personal / it-work in snapshot
	// so `op item get` caches them in on-demand entries with enriched `Title (VaultName)` targetHint).
	otherJSON := []byte(`{"id":"other-1","title":"Other","version":1,"vault":{"id":"` + personalVaultID + `","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"p"}]}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作与开发全量",
		Categories: []string{"Login"},
		TTLSeconds: 3600,
		VaultsRaw:  []byte(`[{"id":"` + personalVaultID + `","name":"Personal"},{"id":"` + workVaultID + `","name":"Work"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "other-1", Title: "Other", VaultID: personalVaultID, VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"other-1","title":"Other","vault":{"id":"` + personalVaultID + `","name":"Personal"},"category":"LOGIN","version":1}`)},
		},
		ItemFullJSONs: map[string][]byte{"other-1": otherJSON},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	runOp := func(args []string) (int, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := Run(Options{
			RealBin: fakeOp,
			Args:    args,
			Env:     []string{"PATH=" + os.Getenv("PATH")},
			Stdout:  &out,
			Stderr:  &errBuf,
			Client:  client,
			Config:  &cfg,
			TTL:     10 * time.Minute,
		})
		return code, out.String()
	}

	// Warm on-demand entries for Personal (get + read) and Work (get).
	if c, o := runOp([]string{"item", "get", "it-personal", "--format=json"}); c != 0 || !strings.Contains(o, "old-tag") {
		t.Fatalf("warm personal get failed: %d %q", c, o)
	}
	if c, o := runOp([]string{"read", "op://Personal/Shared Console/password"}); c != 0 || strings.TrimSpace(o) != "personal-old-tag" {
		t.Fatalf("warm personal read failed: %d %q", c, o)
	}
	if c, o := runOp([]string{"item", "get", "it-work", "--vault", "Work", "--format=json"}); c != 0 || !strings.Contains(o, "work/ops") {
		t.Fatalf("warm work get failed: %d %q", c, o)
	}

	// Edit it-personal using Vault ID (NOT vault name "Personal") + JSON write-through.
	if c, o := runOp([]string{"item", "edit", "it-personal", "--vault", personalVaultID, "--tags", "new-tag", "--format=json"}); c != 0 || !strings.Contains(o, "new-tag") {
		t.Fatalf("edit with vault ID failed: %d %q", c, o)
	}

	// Personal on-demand get + read MUST be evicted (no stale "old-tag"!), while Work entry MUST remain cached.
	callsBeforeWorkCheck := readCount(t, counterPath)
	if c, o := runOp([]string{"item", "get", "it-work", "--vault", "Work", "--format=json"}); c != 0 || !strings.Contains(o, "work/ops") || readCount(t, counterPath) != callsBeforeWorkCheck {
		t.Fatalf("Work vault on-demand entry should remain cached after Personal edit: code=%d calls=%d/%d out=%q", c, readCount(t, counterPath), callsBeforeWorkCheck, o)
	}
	if c, o := runOp([]string{"item", "get", "it-personal", "--format=json"}); c != 0 || !strings.Contains(o, "new-tag") {
		t.Fatalf("Personal get after vault-ID edit must return new-tag, not stale old-tag: code=%d out=%q", c, o)
	}
	if c, o := runOp([]string{"read", "op://Personal/Shared Console/password"}); c != 0 || strings.TrimSpace(o) != "personal-new-tag" {
		t.Fatalf("Personal op read after vault-ID edit must return fresh value: code=%d out=%q", c, o)
	}

	// Cold on-demand mode (no snapshot, plain-text edit with 26-char vault ID) must fail-safe evict `Title (Personal)`.
	if _, err := client.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if err := os.WriteFile(stateFile, []byte("old-tag"), 0o600); err != nil {
		t.Fatalf("reset stateFile: %v", err)
	}
	if c, o := runOp([]string{"item", "get", "Shared Console", "--format=json"}); c != 0 || !strings.Contains(o, "old-tag") {
		t.Fatalf("cold warm failed: %d %q", c, o)
	}
	if c, _ := runOp([]string{"item", "edit", "Shared Console", "--vault", personalVaultID, "--tags", "new-tag"}); c != 0 {
		t.Fatalf("cold plain edit failed: %d", c)
	}
	if c, o := runOp([]string{"item", "get", "Shared Console", "--format=json"}); c != 0 || !strings.Contains(o, "new-tag") {
		t.Fatalf("cold get after vault-ID plain edit must not return stale old-tag: code=%d out=%q", c, o)
	}
}

func TestBuildChildOpEnv_BiometricFallbackOnTCCBlock(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0000 directory permissions")
	}

	dir := t.TempDir()
	lockedDir := filepath.Join(dir, "locked")
	if err := os.MkdirAll(lockedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockedSettings := filepath.Join(lockedDir, "settings.json")
	if err := os.WriteFile(lockedSettings, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(lockedDir, 0o700) }()

	hasKV := func(env []string, want string) bool {
		for _, kv := range env {
			if kv == want {
				return true
			}
		}
		return false
	}

	// TCC-blocked settings.json + running 1Password Desktop -> injects OP_BIOMETRIC_UNLOCK_ENABLED=true.
	got := buildChildOpEnvWithOptions(opready.Options{
		HomeDir:          dir,
		Env:              []string{"HOME=" + dir, "PATH=/usr/bin"},
		SettingsPath:     lockedSettings,
		OpConfigPath:     filepath.Join(dir, "missing-op-config"),
		IsAppRunningFunc: func() bool { return true },
	}, []string{"read", "op://Work/API/token"})
	if !hasKV(got, "OP_CACHE_ACTIVE=1") || !hasKV(got, "OP_BIOMETRIC_UNLOCK_ENABLED=true") {
		t.Fatalf("expected OP_CACHE_ACTIVE=1 and OP_BIOMETRIC_UNLOCK_ENABLED=true, got %v", got)
	}

	// Excluded command `signin` must NOT receive OP_BIOMETRIC_UNLOCK_ENABLED=true.
	gotSignin := buildChildOpEnvWithOptions(opready.Options{
		HomeDir:          dir,
		Env:              []string{"HOME=" + dir, "PATH=/usr/bin"},
		SettingsPath:     lockedSettings,
		OpConfigPath:     filepath.Join(dir, "missing-op-config"),
		IsAppRunningFunc: func() bool { return true },
	}, []string{"signin"})
	if !hasKV(gotSignin, "OP_CACHE_ACTIVE=1") || hasKV(gotSignin, "OP_BIOMETRIC_UNLOCK_ENABLED=true") {
		t.Fatalf("signin must not receive OP_BIOMETRIC_UNLOCK_ENABLED=true, got %v", gotSignin)
	}
}
