package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultLoadSaveRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")

	// Missing file returns defaults (3d unified TTL, stay active on screen lock).
	got := LoadFrom(path)
	if DefaultTTLSeconds != 3*24*3600 || DefaultPreauthTTLSeconds != 3*24*3600 {
		t.Fatalf("expected 3d default constants, got ttl=%d preauth=%d", DefaultTTLSeconds, DefaultPreauthTTLSeconds)
	}
	if !got.Enabled || got.TTLSeconds != DefaultTTLSeconds || got.PreauthTTLSeconds != DefaultPreauthTTLSeconds ||
		got.InflightTimeoutSeconds != DefaultInflightTimeoutSeconds || got.ClearOnScreenLock || !got.PreauthKeepOnLock {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	custom := Config{
		Enabled:                false,
		TTLSeconds:             7200,
		ListTTLSeconds:         120,
		InflightTimeoutSeconds: 240,
		MaxEntries:             256,
		MaxEntryBytes:          1024 * 1024,
		MaxTotalBytes:          32 * 1024 * 1024,
		ClearOnScreenLock:      true,
		PreauthScope:           "dev",
		PreauthTTLSeconds:      28800,
		PreauthKeepOnLock:      false,
		SSHAgentMode:           "direct",
		SnapshotMissPolicy:     SnapshotMissPolicyStrict,
		KnownOpVersion:         "2.43.0",
		WarmupItems: []WarmupItem{
			{ID: "w-1", Label: "Vaults", Args: []string{"vault", "list"}, Enabled: true},
		},
	}
	if err := SaveTo(path, custom); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 config perms, got %o", info.Mode().Perm())
	}

	loaded := LoadFrom(path)
	if !reflect.DeepEqual(loaded, custom) {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", loaded, custom)
	}
}

func TestParseDurationSeconds(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"4h", 14400},
		{"30m", 1800},
		{"180s", 180},
		{"3600", 3600},
		{"3d", 259200},
		{"7d", 604800},
	}
	for _, tc := range cases {
		got, err := ParseDurationSeconds(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseDurationSeconds(%q) = (%d, %v), want %d", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseDurationSeconds("bad"); err == nil {
		t.Fatal("expected error for invalid duration")
	}
}

func TestPreauthExtendedTTLUpTo7Days(t *testing.T) {
	c := Default()
	c.PreauthTTLSeconds = 7 * 24 * 3600
	if err := c.Validate(); err != nil {
		t.Fatalf("7-day preauth TTL should be valid: %v", err)
	}
	c.PreauthTTLSeconds = 10 * 24 * 3600
	if err := c.Validate(); err == nil {
		t.Fatal("expected >7d preauth TTL to fail validation")
	}
	clamped := c.Clamp()
	if clamped.PreauthTTLSeconds != MaxPreauthTTLSeconds {
		t.Fatalf("expected clamped preauth TTL=%d, got %d", MaxPreauthTTLSeconds, clamped.PreauthTTLSeconds)
	}
	// Unified on-demand TTL also supports up to 7 days and rejects >7d.
	c2 := Default()
	c2.TTLSeconds = 3 * 24 * 3600
	if err := c2.Validate(); err != nil {
		t.Fatalf("3-day unified TTL should be valid: %v", err)
	}
	c2.TTLSeconds = 10 * 24 * 3600
	if err := c2.Validate(); err == nil {
		t.Fatal("expected >7d TTL to fail validation")
	}
	if clamped2 := c2.Clamp(); clamped2.TTLSeconds != MaxTTLSeconds {
		t.Fatalf("expected clamped TTL=%d, got %d", MaxTTLSeconds, clamped2.TTLSeconds)
	}
}

func TestUserHomeDirBypassesHomebrewSandbox(t *testing.T) {
	t.Setenv("HOME", "/opt/homebrew/var/homebrew/sandbox/cask-abc123/home")
	got, err := UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	if got == "" || got == "/opt/homebrew/var/homebrew/sandbox/cask-abc123/home" {
		t.Fatalf("expected real user home dir instead of sandbox temp home, got %q", got)
	}
}

func TestSnapshotMissPolicyValidationAndClamp(t *testing.T) {
	c := Default()
	if c.SnapshotMissPolicy != SnapshotMissPolicyAgents {
		t.Fatalf("default snapshot_miss_policy = %q, want %q", c.SnapshotMissPolicy, SnapshotMissPolicyAgents)
	}
	for _, valid := range []string{"", "agents", "strict", "passthrough", "STRICT"} {
		c.SnapshotMissPolicy = valid
		if err := c.Validate(); err != nil {
			t.Fatalf("expected policy %q to be valid, got %v", valid, err)
		}
	}
	c.SnapshotMissPolicy = "invalid-mode"
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid snapshot_miss_policy to fail validation")
	}
	if clamped := c.Clamp(); clamped.SnapshotMissPolicy != SnapshotMissPolicyAgents {
		t.Fatalf("Clamp() invalid policy = %q, want %q", clamped.SnapshotMissPolicy, SnapshotMissPolicyAgents)
	}
	c.SnapshotMissPolicy = " STRICT "
	if clamped := c.Clamp(); clamped.SnapshotMissPolicy != SnapshotMissPolicyStrict {
		t.Fatalf("Clamp() normalized policy = %q, want %q", clamped.SnapshotMissPolicy, SnapshotMissPolicyStrict)
	}
}

func TestSSHAgentModeValidation(t *testing.T) {
	c := Default()
	if c.SSHAgentMode != DefaultSSHAgentMode {
		t.Fatalf("expected default ssh_agent_mode=%q, got %q", DefaultSSHAgentMode, c.SSHAgentMode)
	}
	c.SSHAgentMode = "direct"
	if err := c.Validate(); err != nil {
		t.Fatalf("expected direct mode to be valid: %v", err)
	}
	c.SSHAgentMode = "bogus"
	if err := c.Validate(); err == nil {
		t.Fatal("expected bogus ssh_agent_mode to fail validation")
	}
	if clamped := c.Clamp(); clamped.SSHAgentMode != DefaultSSHAgentMode {
		t.Fatalf("expected bogus mode to clamp to %q, got %q", DefaultSSHAgentMode, clamped.SSHAgentMode)
	}
}

func TestAnalyticsConfigDefaultsValidationAndLegacyMigration(t *testing.T) {
	// Legacy config JSON lacking analytics_* keys must load with analytics enabled and 90d retention.
	path := filepath.Join(t.TempDir(), "legacy-config.json")
	legacy := `{"enabled":true,"ttl_seconds":14400,"preauth_scope":"dev"}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	got := LoadFrom(path)
	if !got.AnalyticsEnabled || got.AnalyticsRetentionDays != DefaultAnalyticsRetentionDays || !got.AnalyticsRecordTargetHint {
		t.Fatalf("expected legacy config to inherit analytics defaults, got %+v", got)
	}

	// Explicit retention=0 (forever) and analytics_enabled=false must be preserved.
	explicitPath := filepath.Join(t.TempDir(), "explicit-config.json")
	explicit := Default()
	explicit.AnalyticsEnabled = false
	explicit.AnalyticsRetentionDays = 0
	explicit.AnalyticsRecordTargetHint = false
	if err := SaveTo(explicitPath, explicit); err != nil {
		t.Fatalf("SaveTo explicit: %v", err)
	}
	loaded := LoadFrom(explicitPath)
	if loaded.AnalyticsEnabled || loaded.AnalyticsRetentionDays != 0 || loaded.AnalyticsRecordTargetHint {
		t.Fatalf("expected explicit analytics settings preserved, got %+v", loaded)
	}

	// Out-of-range retention fails Validate() and clamps cleanly.
	bad := Default()
	bad.AnalyticsRetentionDays = 3
	if err := bad.Validate(); err == nil {
		t.Fatal("expected retention=3 to fail validation")
	}
	if clamped := bad.Clamp(); clamped.AnalyticsRetentionDays != MinAnalyticsRetentionDays {
		t.Fatalf("expected retention=3 to clamp to %d, got %d", MinAnalyticsRetentionDays, clamped.AnalyticsRetentionDays)
	}
	bad.AnalyticsRetentionDays = -5
	if err := bad.Validate(); err == nil {
		t.Fatal("expected negative retention to fail validation")
	}
	if clamped := bad.Clamp(); clamped.AnalyticsRetentionDays != DefaultAnalyticsRetentionDays {
		t.Fatalf("expected negative retention to clamp to %d, got %d", DefaultAnalyticsRetentionDays, clamped.AnalyticsRetentionDays)
	}
	bad.AnalyticsRetentionDays = 99999
	if err := bad.Validate(); err == nil {
		t.Fatal("expected oversized retention to fail validation")
	}
	if clamped := bad.Clamp(); clamped.AnalyticsRetentionDays != MaxAnalyticsRetentionDays {
		t.Fatalf("expected oversized retention to clamp to %d, got %d", MaxAnalyticsRetentionDays, clamped.AnalyticsRetentionDays)
	}
}
