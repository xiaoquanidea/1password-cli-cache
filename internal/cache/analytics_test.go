package cache

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestAnalyticsIsolationForTestSocket(t *testing.T) {
	t.Setenv("OP_CACHE_ANALYTICS_DB", "")
	tmpSock := filepath.Join(t.TempDir(), "isolated.sock")
	if got := EffectiveAnalyticsDBPathForSocket(tmpSock); got != "" {
		t.Fatalf("expected empty analytics db path for isolated test socket, got %q", got)
	}
	t.Setenv("OP_CACHE_ANALYTICS_DB", "none")
	if got := EffectiveAnalyticsDBPathForSocket(DefaultSocketPath()); got != "" {
		t.Fatalf("expected empty path when OP_CACHE_ANALYTICS_DB=none, got %q", got)
	}
}

func TestDaemonAnalyticsPersistenceRestartHydrationAndChannels(t *testing.T) {
	tmpDir, err := os.MkdirTemp("/tmp", "op-analytics-*")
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
	cfg.SSHAgentEnabled = true
	cfg.AnalyticsEnabled = true
	cfg.AnalyticsRetentionDays = 90
	cfg.AnalyticsRecordTargetHint = true
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo config: %v", err)
	}

	d1 := NewDaemonWithConfig(sock, cfg)
	if err := d1.Start(); err != nil {
		t.Fatalf("d1.Start: %v", err)
	}
	client := NewClient(sock)

	// 1. On-demand miss + hit
	res, _, tok, err := client.Acquire("key-ondemand")
	if err != nil || res != AcquireMiss || tok == "" {
		t.Fatalf("expected initial miss, got res=%v err=%v", res, err)
	}
	if err := client.PutWithHint("key-ondemand", tok, time.Hour, []byte("secret-value"), "op read", "op://Dev/API/token"); err != nil {
		t.Fatalf("PutWithHint: %v", err)
	}
	res, data, _, err := client.Acquire("key-ondemand")
	if err != nil || res != AcquireHit || string(data) != "secret-value" {
		t.Fatalf("expected on-demand hit, got res=%v data=%q err=%v", res, string(data), err)
	}

	// 2. Snapshot preauth + snapshot hit + SSH hit + SSH miss
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	keyBlob, err := sshagent.PublicKeyBlobFromPrivate(priv)
	if err != nil {
		t.Fatalf("PublicKeyBlobFromPrivate: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	privBlock := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	pubStr := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(keyBlob) + " work-key"
	sshItemJSON, _ := json.Marshal(map[string]any{
		"id":       "ssh-1",
		"title":    "Work SSH",
		"category": "SSH_KEY",
		"vault":    map[string]any{"id": "v1", "name": "Dev"},
		"fields": []map[string]any{
			{"id": "private_key", "label": "private key", "value": string(privBlock)},
			{"id": "public_key", "label": "public key", "value": pubStr},
		},
	})
	secretItemJSON, _ := json.Marshal(map[string]any{
		"id":       "item-1",
		"title":    "DB Password",
		"category": "LOGIN",
		"vault":    map[string]any{"id": "v1", "name": "Dev"},
		"fields": []map[string]any{
			{"id": "password", "label": "password", "value": "hunter2"},
		},
	})
	snapPayload := &vaultindex.SnapshotPayload{
		Scope:      "dev",
		ScopeLabel: "Dev",
		TTLSeconds: 3600,
		VaultsRaw:  json.RawMessage(`[{"id":"v1","name":"Dev"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "item-1", Title: "DB Password", Category: "LOGIN", VaultID: "v1", VaultName: "Dev"},
			{ID: "ssh-1", Title: "Work SSH", Category: "SSH_KEY", VaultID: "v1", VaultName: "Dev"},
		},
		ItemFullJSONs: map[string][]byte{
			"item-1": secretItemJSON,
			"ssh-1":  sshItemJSON,
		},
	}
	if _, err := client.PutSnapshot(snapPayload); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// Snapshot hit via op read
	res, data, _, hitSrc, _, err := client.AcquireWithQueryEx(
		"key-snap",
		[]string{"read", "op://Dev/DB Password/password"},
		"", "", "", 5*time.Second,
	)
	if err != nil || res != AcquireHit || hitSrc != "snapshot" || string(data) != "hunter2\n" {
		t.Fatalf("expected snapshot hit, got res=%v src=%q data=%q err=%v", res, hitSrc, string(data), err)
	}

	// SSH sign hit + passthrough miss directly via Daemon provider methods
	cachedKeys := d1.CachedPublicKeys()
	if len(cachedKeys) != 1 {
		t.Fatalf("expected 1 cached SSH public key, got %d", len(cachedKeys))
	}
	sig, _, ok, err := d1.SignCachedWithContext(cachedKeys[0].Blob, []byte("challenge"), 0, sshagent.CallerContext{
		Caller:  "git",
		Command: "ssh-agent sign",
		Target:  "github.com",
	})
	if err != nil || !ok || len(sig) == 0 {
		t.Fatalf("expected cached SSH sign hit, ok=%v err=%v", ok, err)
	}
	d1.RecordPassthroughWithContext(sshagent.CallerContext{
		Caller:  "ssh",
		Command: "ssh-agent sign",
		Target:  "bastion.internal",
	}, "Other Key")

	// Query live report before stop (must flush buffered writes automatically).
	liveRep, err := client.AnalyticsReport(30)
	if err != nil {
		t.Fatalf("AnalyticsReport live: %v", err)
	}
	if liveRep.Summary.Hits != 3 || liveRep.Summary.Misses != 2 {
		t.Fatalf("expected live hits=3 misses=2, got hits=%d misses=%d", liveRep.Summary.Hits, liveRep.Summary.Misses)
	}
	if liveRep.Summary.OpOndemandHits != 1 || liveRep.Summary.OpSnapshotHits != 1 || liveRep.Summary.SSHHits != 1 || liveRep.Summary.SSHMisses != 1 || liveRep.Summary.PreauthCount != 1 {
		t.Fatalf("unexpected channel breakdown: %+v", liveRep.Summary)
	}

	// Stop d1 (must flush & checkpoint cleanly before releasing lock).
	d1.Stop()

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected sqlite db persisted at %s: %v", dbPath, err)
	}

	// Start fresh d2 on same socket & DB and verify hydrated status!
	d2 := NewDaemonWithConfig(sock, cfg)
	if err := d2.Start(); err != nil {
		t.Fatalf("d2.Start: %v", err)
	}
	defer d2.Stop()

	st2, err := client.Status()
	if err != nil {
		t.Fatalf("d2 Status: %v", err)
	}
	if st2.Hits != 3 || st2.Misses != 2 || st2.TodayHits != 3 || st2.TodayMisses != 2 {
		t.Fatalf("expected hydrated counters hits=3/misses=2, got hits=%d misses=%d todayHits=%d todayMisses=%d",
			st2.Hits, st2.Misses, st2.TodayHits, st2.TodayMisses)
	}
	if len(st2.RecentEvents) < 6 {
		t.Fatalf("expected hydrated recent events >= 6, got %d", len(st2.RecentEvents))
	}

	// Verify ResetAnalytics clears both SQLite and live daemon counters.
	if err := client.ResetAnalytics(false); err != nil {
		t.Fatalf("ResetAnalytics: %v", err)
	}
	stAfterReset, err := client.Status()
	if err != nil {
		t.Fatalf("Status after reset: %v", err)
	}
	if stAfterReset.Hits != 0 || stAfterReset.Misses != 0 || stAfterReset.TodayHits != 0 || len(stAfterReset.RecentEvents) != 0 {
		t.Fatalf("expected counters & events reset, got hits=%d misses=%d events=%d",
			stAfterReset.Hits, stAfterReset.Misses, len(stAfterReset.RecentEvents))
	}

	// Verify config reload disabling analytics stops persisting new events.
	cfg.AnalyticsEnabled = false
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo disable analytics: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	res, _, tok2, err := client.Acquire("key-after-disable")
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected miss after disable, res=%v err=%v", res, err)
	}
	client.AbortWithInfo("key-after-disable", tok2, "op read", "Skipped")
	repDisabled, err := client.AnalyticsReport(30)
	if err != nil {
		t.Fatalf("AnalyticsReport after disable: %v", err)
	}
	if repDisabled.Lifetime.Misses != 0 || repDisabled.EventCount != 0 {
		t.Fatalf("expected 0 persisted records while analytics_enabled=false, got %+v", repDisabled)
	}
}
