package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultTTLSeconds             = 3 * 24 * 3600   // 3d unified cache duration (matches pre-auth default)
	DefaultListTTLSeconds         = 60              // 60s for list/whoami
	DefaultInflightTimeoutSeconds = 180             // 3m
	DefaultMaxEntries             = 512
	DefaultMaxEntryBytes          = 2 * 1024 * 1024  // 2 MiB
	DefaultMaxTotalBytes          = 64 * 1024 * 1024 // 64 MiB
	DefaultPreauthScope           = "work"
	DefaultPreauthTTLSeconds      = 3 * 24 * 3600 // 3d unified cache duration
	DefaultSSHAgentMode           = "match"       // "match" (OpenSSH Match exec) or "direct" (Host * compatible with tssh)
	DefaultAnalyticsRetentionDays = 90            // 90d detailed events; daily_stats kept forever

	SnapshotMissPolicyAgents      = "agents"      // fast-fail authoritative snapshot misses for AI agents / non-TTY callers
	SnapshotMissPolicyStrict      = "strict"      // fast-fail authoritative snapshot misses for all callers
	SnapshotMissPolicyPassthrough = "passthrough" // always fall back to official op on snapshot miss
	DefaultSnapshotMissPolicy     = SnapshotMissPolicyAgents

	MinTTLSeconds             = 60
	MaxTTLSeconds             = 7 * 24 * 3600 // 7d unified max cache duration
	MaxPreauthTTLSeconds      = 7 * 24 * 3600 // 7d for long-running unattended tasks
	MinListTTLSeconds         = 10
	MaxListTTLSeconds         = 3600
	MinInflightTimeoutSeconds = 10
	MaxInflightTimeoutSeconds = 600
	MinMaxEntries             = 16
	MaxMaxEntries             = 4096
	MinMaxEntryBytes          = 64 * 1024
	MaxMaxEntryBytes          = 16 * 1024 * 1024
	MinMaxTotalBytes          = 1 * 1024 * 1024
	MaxMaxTotalBytes          = 512 * 1024 * 1024
	MinAnalyticsRetentionDays = 7
	MaxAnalyticsRetentionDays = 3650
)

// WarmupItem describes a user-configured read-only command to pre-authorize in one batch.
type WarmupItem struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Args    []string `json:"args"`
	Enabled bool     `json:"enabled"`
}

// Config stores persistent user settings for 1password-cli-cache.
type Config struct {
	Enabled                bool         `json:"enabled"`
	TTLSeconds             int64        `json:"ttl_seconds"`
	ListTTLSeconds         int64        `json:"list_ttl_seconds"`
	InflightTimeoutSeconds int64        `json:"inflight_timeout_seconds"`
	MaxEntries             int          `json:"max_entries"`
	MaxEntryBytes          int          `json:"max_entry_bytes"`
	MaxTotalBytes          int64        `json:"max_total_bytes"`
	ClearOnScreenLock      bool         `json:"clear_on_screen_lock"`
	PreauthScope           string       `json:"preauth_scope"`
	PreauthTTLSeconds      int64        `json:"preauth_ttl_seconds"`
	PreauthKeepOnLock      bool         `json:"preauth_keep_on_lock"`
	SSHAgentEnabled           bool         `json:"ssh_agent_enabled"`
	SSHAgentMode              string       `json:"ssh_agent_mode,omitempty"`
	SSHAgentUpstream          string       `json:"ssh_agent_upstream,omitempty"`
	AnalyticsEnabled          bool         `json:"analytics_enabled"`
	AnalyticsRetentionDays    int          `json:"analytics_retention_days"`
	AnalyticsRecordTargetHint bool         `json:"analytics_record_target_hint"`
	SnapshotMissPolicy        string       `json:"snapshot_miss_policy,omitempty"`
	KnownOpVersion            string       `json:"known_op_version,omitempty"`
	WarmupItems               []WarmupItem `json:"warmup_items,omitempty"`
}

// Default returns the default configuration.
func Default() Config {
	return Config{
		Enabled:                true,
		TTLSeconds:             DefaultTTLSeconds,
		ListTTLSeconds:         DefaultListTTLSeconds,
		InflightTimeoutSeconds: DefaultInflightTimeoutSeconds,
		MaxEntries:             DefaultMaxEntries,
		MaxEntryBytes:          DefaultMaxEntryBytes,
		MaxTotalBytes:          DefaultMaxTotalBytes,
		ClearOnScreenLock:      false,
		PreauthScope:           DefaultPreauthScope,
		PreauthTTLSeconds:      DefaultPreauthTTLSeconds,
		PreauthKeepOnLock:      true,
		SSHAgentEnabled:           false,
		SSHAgentMode:              DefaultSSHAgentMode,
		AnalyticsEnabled:          true,
		AnalyticsRetentionDays:    DefaultAnalyticsRetentionDays,
		AnalyticsRecordTargetHint: true,
		SnapshotMissPolicy:        DefaultSnapshotMissPolicy,
		WarmupItems:               []WarmupItem{},
	}
}

// UserHomeDir returns the user's real home directory. When invoked inside a
// Homebrew 7.0 cask install_steps sandbox (which overrides $HOME to a temporary
// `/var/homebrew/sandbox/cask-.../home` directory), it falls back to the OS
// account home via os/user so shim/config/socket/SSH operations target the real home.
func UserHomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" && !strings.Contains(home, "/homebrew/sandbox/") {
		return home, nil
	}
	if u, uerr := user.Current(); uerr == nil && u.HomeDir != "" {
		return u.HomeDir, nil
	}
	return home, err
}

// Path returns the config file path (~/.config/1password-cli-cache/config.json).
func Path() string {
	if custom := strings.TrimSpace(os.Getenv("OP_CACHE_CONFIG")); custom != "" {
		return custom
	}
	home, err := UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("1password-cli-cache-%d", os.Getuid()), "config.json")
	}
	return filepath.Join(home, ".config", "1password-cli-cache", "config.json")
}

// Load reads config from disk, filling defaults for missing file or unset numeric fields.
func Load() Config {
	return LoadFrom(Path())
}

// LoadFrom reads config from an explicit path.
func LoadFrom(path string) Config {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	parsed := cfg
	if err := json.Unmarshal(data, &parsed); err != nil {
		return cfg
	}
	return parsed.Clamp()
}

// Validate checks whether all config fields are within allowed bounds.
func (c Config) Validate() error {
	if c.TTLSeconds < MinTTLSeconds || c.TTLSeconds > MaxTTLSeconds {
		return fmt.Errorf("ttl_seconds must be between %d and %d", MinTTLSeconds, MaxTTLSeconds)
	}
	if c.ListTTLSeconds < MinListTTLSeconds || c.ListTTLSeconds > MaxListTTLSeconds {
		return fmt.Errorf("list_ttl_seconds must be between %d and %d", MinListTTLSeconds, MaxListTTLSeconds)
	}
	if c.InflightTimeoutSeconds < MinInflightTimeoutSeconds || c.InflightTimeoutSeconds > MaxInflightTimeoutSeconds {
		return fmt.Errorf("inflight_timeout_seconds must be between %d and %d", MinInflightTimeoutSeconds, MaxInflightTimeoutSeconds)
	}
	if c.MaxEntries < MinMaxEntries || c.MaxEntries > MaxMaxEntries {
		return fmt.Errorf("max_entries must be between %d and %d", MinMaxEntries, MaxMaxEntries)
	}
	if c.MaxEntryBytes < MinMaxEntryBytes || c.MaxEntryBytes > MaxMaxEntryBytes {
		return fmt.Errorf("max_entry_bytes must be between %d and %d", MinMaxEntryBytes, MaxMaxEntryBytes)
	}
	if c.MaxTotalBytes < MinMaxTotalBytes || c.MaxTotalBytes > MaxMaxTotalBytes {
		return fmt.Errorf("max_total_bytes must be between %d and %d", MinMaxTotalBytes, MaxMaxTotalBytes)
	}
	if int64(c.MaxEntryBytes) > c.MaxTotalBytes {
		return fmt.Errorf("max_entry_bytes (%d) cannot exceed max_total_bytes (%d)", c.MaxEntryBytes, c.MaxTotalBytes)
	}
	switch strings.ToLower(strings.TrimSpace(c.PreauthScope)) {
	case "work", "dev", "all":
	default:
		return fmt.Errorf("preauth_scope must be one of work, dev, all (got %q)", c.PreauthScope)
	}
	if c.PreauthTTLSeconds < MinTTLSeconds || c.PreauthTTLSeconds > MaxPreauthTTLSeconds {
		return fmt.Errorf("preauth_ttl_seconds must be between %d and %d", MinTTLSeconds, MaxPreauthTTLSeconds)
	}
	switch strings.ToLower(strings.TrimSpace(c.SSHAgentMode)) {
	case "", "match", "direct":
	default:
		return fmt.Errorf("ssh_agent_mode must be match or direct (got %q)", c.SSHAgentMode)
	}
	if c.AnalyticsRetentionDays != 0 && (c.AnalyticsRetentionDays < MinAnalyticsRetentionDays || c.AnalyticsRetentionDays > MaxAnalyticsRetentionDays) {
		return fmt.Errorf("analytics_retention_days must be 0 (forever) or between %d and %d", MinAnalyticsRetentionDays, MaxAnalyticsRetentionDays)
	}
	switch strings.ToLower(strings.TrimSpace(c.SnapshotMissPolicy)) {
	case "", SnapshotMissPolicyAgents, SnapshotMissPolicyStrict, SnapshotMissPolicyPassthrough:
	default:
		return fmt.Errorf("snapshot_miss_policy must be one of agents, strict, passthrough (got %q)", c.SnapshotMissPolicy)
	}
	return nil
}

// Clamp replaces out-of-range numeric values with safe bounds.
func (c Config) Clamp() Config {
	if c.TTLSeconds < MinTTLSeconds {
		c.TTLSeconds = DefaultTTLSeconds
	} else if c.TTLSeconds > MaxTTLSeconds {
		c.TTLSeconds = MaxTTLSeconds
	}
	if c.ListTTLSeconds < MinListTTLSeconds {
		c.ListTTLSeconds = DefaultListTTLSeconds
	} else if c.ListTTLSeconds > MaxListTTLSeconds {
		c.ListTTLSeconds = MaxListTTLSeconds
	}
	if c.InflightTimeoutSeconds < MinInflightTimeoutSeconds {
		c.InflightTimeoutSeconds = DefaultInflightTimeoutSeconds
	} else if c.InflightTimeoutSeconds > MaxInflightTimeoutSeconds {
		c.InflightTimeoutSeconds = MaxInflightTimeoutSeconds
	}
	if c.MaxEntries < MinMaxEntries {
		c.MaxEntries = DefaultMaxEntries
	} else if c.MaxEntries > MaxMaxEntries {
		c.MaxEntries = MaxMaxEntries
	}
	if c.MaxEntryBytes < MinMaxEntryBytes {
		c.MaxEntryBytes = DefaultMaxEntryBytes
	} else if c.MaxEntryBytes > MaxMaxEntryBytes {
		c.MaxEntryBytes = MaxMaxEntryBytes
	}
	if c.MaxTotalBytes < MinMaxTotalBytes {
		c.MaxTotalBytes = DefaultMaxTotalBytes
	} else if c.MaxTotalBytes > MaxMaxTotalBytes {
		c.MaxTotalBytes = MaxMaxTotalBytes
	}
	switch strings.ToLower(strings.TrimSpace(c.PreauthScope)) {
	case "work", "dev", "all":
		c.PreauthScope = strings.ToLower(strings.TrimSpace(c.PreauthScope))
	default:
		c.PreauthScope = DefaultPreauthScope
	}
	if c.PreauthTTLSeconds < MinTTLSeconds {
		c.PreauthTTLSeconds = DefaultPreauthTTLSeconds
	} else if c.PreauthTTLSeconds > MaxPreauthTTLSeconds {
		c.PreauthTTLSeconds = MaxPreauthTTLSeconds
	}
	switch strings.ToLower(strings.TrimSpace(c.SSHAgentMode)) {
	case "direct":
		c.SSHAgentMode = "direct"
	default:
		c.SSHAgentMode = DefaultSSHAgentMode
	}
	if c.AnalyticsRetentionDays < 0 {
		c.AnalyticsRetentionDays = DefaultAnalyticsRetentionDays
	} else if c.AnalyticsRetentionDays > 0 && c.AnalyticsRetentionDays < MinAnalyticsRetentionDays {
		c.AnalyticsRetentionDays = MinAnalyticsRetentionDays
	} else if c.AnalyticsRetentionDays > MaxAnalyticsRetentionDays {
		c.AnalyticsRetentionDays = MaxAnalyticsRetentionDays
	}
	switch strings.ToLower(strings.TrimSpace(c.SnapshotMissPolicy)) {
	case SnapshotMissPolicyStrict:
		c.SnapshotMissPolicy = SnapshotMissPolicyStrict
	case SnapshotMissPolicyPassthrough:
		c.SnapshotMissPolicy = SnapshotMissPolicyPassthrough
	default:
		c.SnapshotMissPolicy = DefaultSnapshotMissPolicy
	}
	return c
}

func (c Config) TTL() time.Duration {
	return time.Duration(c.TTLSeconds) * time.Second
}

func (c Config) ListTTL() time.Duration {
	return time.Duration(c.ListTTLSeconds) * time.Second
}

func (c Config) InflightTimeout() time.Duration {
	return time.Duration(c.InflightTimeoutSeconds) * time.Second
}

// Save atomically writes the configuration to Path() with 0700 dir and 0600 file perms.
func Save(c Config) error {
	return SaveTo(Path(), c)
}

// SaveTo atomically writes the configuration using a unique temp file (symlink & race safe).
func SaveTo(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	_ = os.Chmod(dir, 0o700)

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmpFile, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename config: %w", err)
	}
	cleanup = false
	return nil
}

// ParseDurationSeconds parses either a day duration ("3d", "7d"), a Go duration
// ("4h", "30m", "180s"), or integer seconds ("14400").
func ParseDurationSeconds(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "d") && len(lower) > 1 {
		if days, err := strconv.ParseInt(lower[:len(lower)-1], 10, 64); err == nil && days > 0 {
			return days * 24 * 3600, nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		secs := int64(d.Seconds())
		if secs <= 0 {
			return 0, errors.New("duration must be positive")
		}
		return secs, nil
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil && secs > 0 {
		return secs, nil
	}
	return 0, fmt.Errorf("invalid duration %q (use e.g. 4h, 3d, 30m, 180s, or seconds)", raw)
}
