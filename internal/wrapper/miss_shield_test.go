package wrapper

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestWrapperSnapshotMissShieldZeroRealOpCalls(t *testing.T) {
	realBin, counterPath := makeFakeOp(t)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.SnapshotMissPolicy = config.SnapshotMissPolicyAgents
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	t.Setenv("OP_CACHE_CONFIG", cfgPath)

	sock := shortTempSock(t)
	d := cache.NewDaemon(sock, 10*time.Minute)
	if err := d.Start(); err != nil {
		t.Fatalf("Start daemon: %v", err)
	}
	defer d.Stop()

	client := cache.NewClient(sock)
	itemJSON := []byte(`{
		"id": "item-hgj",
		"title": "HGJ LDAP · blue.bot",
		"vault": {"id": "v-personal", "name": "Personal"},
		"category": "LOGIN",
		"fields": [
			{"id": "username", "label": "username", "type": "STRING", "value": "blue.bot"},
			{"id": "password", "label": "password", "type": "CONCEALED", "value": "TOP-SECRET-VALUE"}
		]
	}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		TTLSeconds: 3600,
		Categories: []string{"Login", "Server", "API Credential"},
		VaultsRaw:  json.RawMessage(`[{"id":"v-personal","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{{
			ID:          "item-hgj",
			Title:       "HGJ LDAP · blue.bot",
			VaultID:     "v-personal",
			VaultName:   "Personal",
			Category:    "LOGIN",
			SummaryJSON: json.RawMessage(`{"id":"item-hgj","title":"HGJ LDAP · blue.bot","vault":{"id":"v-personal","name":"Personal"},"category":"LOGIN"}`),
		}},
		ItemFullJSONs: map[string][]byte{"item-hgj": itemJSON},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	nonTTY := true
	tty := false

	// 1. Non-interactive blind vault guess -> exit 1, 0 real op invocations, helpful stderr
	var out1, err1 bytes.Buffer
	code := Run(Options{
		RealBin:        realBin,
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		Env:            []string{"HOME=/tmp"},
		Stdout:         &out1,
		Stderr:         &err1,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 1 {
		t.Fatalf("expected exit code 1 for blocked unknown_vault, got %d", code)
	}
	if readCount(t, counterPath) != 0 {
		t.Fatalf("real op MUST NOT be called when blocked, count=%d", readCount(t, counterPath))
	}
	if !strings.Contains(err1.String(), "Personal") || !strings.Contains(err1.String(), "OP_NO_CACHE=1") {
		t.Fatalf("unexpected stderr for unknown_vault: %q", err1.String())
	}

	// 2. Non-interactive typo in item title -> exit 1, 0 real op invocations, fuzzy hint without secret
	var out2, err2 bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"read", "op://Personal/HGJ LDAP blue.bot/password"},
		Env:            []string{"HOME=/tmp"},
		Stdout:         &out2,
		Stderr:         &err2,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 1 || readCount(t, counterPath) != 0 {
		t.Fatalf("expected fast-fail with 0 real op calls, code=%d count=%d stderr=%q", code, readCount(t, counterPath), err2.String())
	}
	if !strings.Contains(err2.String(), `"HGJ LDAP · blue.bot"`) || strings.Contains(err2.String(), "TOP-SECRET-VALUE") {
		t.Fatalf("unexpected stderr for item_not_found: %q", err2.String())
	}

	// 3. Non-interactive missing field -> exit 1, 0 real op invocations
	var out3, err3 bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"read", "op://Personal/HGJ LDAP · blue.bot/nonexistent"},
		Env:            []string{"HOME=/tmp"},
		Stdout:         &out3,
		Stderr:         &err3,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 1 || readCount(t, counterPath) != 0 {
		t.Fatalf("expected fast-fail for field_not_found, code=%d count=%d stderr=%q", code, readCount(t, counterPath), err3.String())
	}

	// 4. Escape hatch OP_NO_CACHE=1 bypasses shield and hits real op
	var out4, err4 bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		Env:            []string{"HOME=/tmp", "OP_NO_CACHE=1"},
		Stdout:         &out4,
		Stderr:         &err4,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 0 || readCount(t, counterPath) != 1 {
		t.Fatalf("OP_NO_CACHE=1 must reach real op, code=%d count=%d stderr=%q", code, readCount(t, counterPath), err4.String())
	}

	// 5. Escape hatch OP_CACHE_ALLOW_MISS_FALLBACK=1 reaches real op on miss and stores
	// on-demand cache under the SAME cache key so subsequent normal calls hit RAM directly!
	var out5, err5 bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"read", "op://Personal/Brand New Item/password"},
		Env:            []string{"HOME=/tmp", "OP_CACHE_ALLOW_MISS_FALLBACK=1"},
		Stdout:         &out5,
		Stderr:         &err5,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 0 || readCount(t, counterPath) != 2 {
		t.Fatalf("OP_CACHE_ALLOW_MISS_FALLBACK=1 must reach real op, code=%d count=%d stderr=%q", code, readCount(t, counterPath), err5.String())
	}
	var out5Hit, err5Hit bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"read", "op://Personal/Brand New Item/password"},
		Env:            []string{"HOME=/tmp"},
		Stdout:         &out5Hit,
		Stderr:         &err5Hit,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &nonTTY,
	})
	if code != 0 || readCount(t, counterPath) != 2 || out5Hit.String() != out5.String() {
		t.Fatalf("subsequent call without OP_CACHE_ALLOW_MISS_FALLBACK must hit cached entry with 0 extra real op calls, code=%d count=%d out=%q err=%q",
			code, readCount(t, counterPath), out5Hit.String(), err5Hit.String())
	}

	// 6. Interactive terminal (NonInteractive=false) on default "agents" policy falls back to real op
	var out6, err6 bytes.Buffer
	code = Run(Options{
		RealBin:        realBin,
		Args:           []string{"item", "list", "--vault", "OtherMissingVault"},
		Env:            []string{"HOME=/tmp"},
		Stdout:         &out6,
		Stderr:         &err6,
		Client:         client,
		Config:         &cfg,
		NonInteractive: &tty,
	})
	if code != 0 || readCount(t, counterPath) != 3 {
		t.Fatalf("interactive terminal should fall back to real op under agents policy, code=%d count=%d stderr=%q", code, readCount(t, counterPath), err6.String())
	}
}
