package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultLoadSaveRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")

	// Missing file returns defaults.
	got := LoadFrom(path)
	if !got.Enabled || got.TTLSeconds != DefaultTTLSeconds || got.InflightTimeoutSeconds != DefaultInflightTimeoutSeconds || !got.ClearOnScreenLock {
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
		ClearOnScreenLock:      false,
		PreauthScope:           "dev",
		PreauthTTLSeconds:      28800,
		PreauthKeepOnLock:      true,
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
