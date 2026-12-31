package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

var DaemonVersion = "0.9.29"

const (
	ProtocolVersion = 4

	DefaultTTL    = 4 * time.Hour
	MaxEntryBytes = 2 * 1024 * 1024 // 2 MiB per cached entry
	MaxEntries    = 512
	InflightTTL   = 180 * time.Second
	MaxEvents     = 300
)

// DefaultSocketPath returns the standard production daemon socket path (ignoring OP_CACHE_SOCK).
func DefaultSocketPath() string {
	if home, err := config.UserHomeDir(); err == nil && home != "" {
		p := filepath.Join(home, "Library", "Caches", "op-cache", "d.sock")
		if len(p) <= 96 {
			return p
		}
	}
	return filepath.Join("/tmp", fmt.Sprintf("op-cache-%d", os.Getuid()), "d.sock")
}

// SocketPath returns a deterministic, short, per-user Unix domain socket path
// that does NOT depend on $TMPDIR.
func SocketPath() string {
	if custom := strings.TrimSpace(os.Getenv("OP_CACHE_SOCK")); custom != "" {
		return custom
	}
	return DefaultSocketPath()
}

// ParseTTL parses OP_CACHE_TTL (duration like "4h", "30m" or integer seconds),
// clamped to [1s, config.MaxTTLSeconds].
func ParseTTL(raw string, fallback time.Duration) time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return clampTTL(fallback)
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return clampTTL(d)
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil && secs > 0 {
		return clampTTL(time.Duration(secs) * time.Second)
	}
	return clampTTL(fallback)
}

func clampTTL(d time.Duration) time.Duration {
	maxD := time.Duration(config.MaxTTLSeconds) * time.Second
	if d > maxD {
		return maxD
	}
	if d <= 0 {
		return DefaultTTL
	}
	return d
}

// EffectiveTTL returns OP_CACHE_TTL if set, otherwise the persisted config TTL.
func EffectiveTTL() time.Duration {
	cfg := config.Load()
	return ParseTTL(os.Getenv("OP_CACHE_TTL"), cfg.TTL())
}

// PreauthProgress reports live bulk pre-authorization progress to the App UI.
type PreauthProgress struct {
	Running   bool   `json:"running"`
	Phase     string `json:"phase,omitempty"` // "waiting_auth", "fetching", "saving"
	Scope     string `json:"scope,omitempty"`
	Loaded    int    `json:"loaded"`
	Total     int    `json:"total"`
	LastError string `json:"last_error,omitempty"`
}

// PreauthRequest carries options for daemon-launched detached pre-authorization.
type PreauthRequest struct {
	Scope       string `json:"scope,omitempty"`
	TTL         string `json:"ttl,omitempty"`
	Vault       string `json:"vault,omitempty"`
	Tags        string `json:"tags,omitempty"`
	KeepOnLock  *bool  `json:"keep_on_lock,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	Full        bool   `json:"full,omitempty"`
}

// CatalogInfo holds strictly non-sensitive 1Password vault names and tag names
// for UI scope-filtering dropdowns (never secret values or item content).
type CatalogInfo struct {
	Vaults []string `json:"vaults"`
	Tags   []string `json:"tags"`
}

type Request struct {
	Op            string                      `json:"op"`
	ID            string                      `json:"id,omitempty"`
	Key           string                      `json:"key,omitempty"`
	Token         string                      `json:"token,omitempty"`
	TTLSeconds    int64                       `json:"ttl_seconds,omitempty"`
	Data          []byte                      `json:"data,omitempty"`
	Summary       string                      `json:"summary,omitempty"`
	TargetHint    string                      `json:"target_hint,omitempty"`
	Reason         string                      `json:"reason,omitempty"`
	Source         string                      `json:"source,omitempty"` // e.g. "screen_lock"
	Refresh        bool                        `json:"refresh,omitempty"`
	MutateKind        string                      `json:"mutate_kind,omitempty"`
	MutateTarget      string                      `json:"mutate_target,omitempty"`
	MutateVault       string                      `json:"mutate_vault,omitempty"`
	BypassContentHash string                      `json:"bypass_content_hash,omitempty"`
	UpsertItem        *vaultindex.ItemMeta        `json:"upsert_item,omitempty"`
	UpsertData        []byte                      `json:"upsert_data,omitempty"`
	ReconcileItems []vaultindex.ItemMeta       `json:"reconcile_items,omitempty"`
	ReconcileVault string                      `json:"reconcile_vault,omitempty"`
	ReconcileFull  bool                        `json:"reconcile_full,omitempty"`
	Args              []string                    `json:"args,omitempty"`
	AccountScope      string                      `json:"account_scope,omitempty"`
	DefaultFormat     string                      `json:"default_format,omitempty"`
	DefaultVault      string                      `json:"default_vault,omitempty"`
	NonInteractive    bool                        `json:"non_interactive,omitempty"`
	AllowMissFallback bool                        `json:"allow_miss_fallback,omitempty"`
	Snapshot          *vaultindex.SnapshotPayload `json:"snapshot,omitempty"`
	Progress      *PreauthProgress            `json:"progress,omitempty"`
	Preauth       *PreauthRequest             `json:"preauth,omitempty"`
	AnalyticsDays int                         `json:"analytics_days,omitempty"`
	EventsOnly    bool                        `json:"events_only,omitempty"`
}

type Response struct {
	Status       string                      `json:"status"`
	Error        string                      `json:"error,omitempty"`
	Token        string                      `json:"token,omitempty"`
	Data         []byte                      `json:"data,omitempty"`
	HitSource    string                      `json:"hit_source,omitempty"`   // "snapshot" or "ondemand"
	MissReason   string                      `json:"miss_reason,omitempty"`  // non-sensitive reason snapshot did not match
	DenyMessage  string                      `json:"deny_message,omitempty"` // non-sensitive diagnostic error when Status == "deny"
	Cleared      int                         `json:"cleared,omitempty"`
	Deleted      bool                        `json:"deleted,omitempty"`
	Stats        *DaemonStats                `json:"stats,omitempty"`
	Snapshot     *vaultindex.SnapshotSummary `json:"snapshot,omitempty"`
	SnapshotMeta *vaultindex.SnapshotMeta    `json:"snapshot_meta,omitempty"`
	Catalog      *CatalogInfo                `json:"catalog,omitempty"`
	Analytics    *analytics.Report           `json:"analytics,omitempty"`
}

// CachedItemSummary exposes strictly non-sensitive metadata for UI/status views.
type CachedItemSummary struct {
	ID               string `json:"id"`
	Summary          string `json:"summary"`
	TargetHint       string `json:"target_hint,omitempty"`
	CreatedAt        string `json:"created_at"`
	ExpiresAt        string `json:"expires_at"`
	TTLSeconds       int64  `json:"ttl_seconds"`
	RemainingSeconds int64  `json:"remaining_seconds"`
	SizeBytes        int    `json:"size_bytes"`
}

// ActivityEvent records a non-sensitive audit entry (never secret values).
type ActivityEvent struct {
	ID         string `json:"id"`
	Timestamp  string `json:"timestamp"`
	Caller     string `json:"caller"`
	Command    string `json:"command"`
	TargetHint string `json:"target_hint,omitempty"`
	Outcome    string `json:"outcome"` // "hit", "miss", "blocked", "preauth", "clear", "delete"
	SizeBytes  int    `json:"size_bytes,omitempty"`
	MissReason string `json:"miss_reason,omitempty"`
}

// SnapshotEndInfo records why and when the most recent pre-auth snapshot ended,
// preserved across event-ring rollovers so the UI can clearly explain why Touch ID resumed.
type SnapshotEndInfo struct {
	Kind      string `json:"kind"` // "expired", "cleared", "mutation", "screen_lock", "emptied"
	Reason    string `json:"reason"`
	EndedAt   string `json:"ended_at"`
	ItemCount int    `json:"item_count,omitempty"`
}

// HourlyBucket aggregates hits and misses per local hour for the dashboard chart.
type HourlyBucket struct {
	Hour   string `json:"hour"`
	Hits   uint64 `json:"hits"`
	Misses uint64 `json:"misses"`
}

type DaemonStats struct {
	DaemonVersion     string              `json:"daemon_version"`
	ProtocolVersion   int                 `json:"protocol_version"`
	PID               int                 `json:"pid"`
	StartedAt         string              `json:"started_at"`
	UptimeSeconds     int64               `json:"uptime_seconds"`
	DefaultTTLSeconds int64               `json:"default_ttl_seconds"`
	Entries           int                 `json:"entries"`
	TotalBytes        int64               `json:"total_bytes"`
	Inflight          int                 `json:"inflight"`
	Hits              uint64              `json:"hits"`
	Misses            uint64              `json:"misses"`
	TodayHits         uint64                      `json:"today_hits"`
	TodayMisses       uint64                      `json:"today_misses"`
	Socket            string                      `json:"socket"`
	SSHAgentSocket    string                      `json:"ssh_agent_socket,omitempty"`
	SSHAgentActive    bool                        `json:"ssh_agent_active,omitempty"`
	SSHAgentKeys      int                         `json:"ssh_agent_keys,omitempty"`
	SSHConfigManaged  bool                        `json:"ssh_config_managed,omitempty"`
	SSHConfigMode     string                      `json:"ssh_config_mode,omitempty"`
	Config            config.Config               `json:"config"`
	Snapshot          *vaultindex.SnapshotSummary `json:"snapshot,omitempty"`
	LastSnapshotEnd   *SnapshotEndInfo            `json:"last_snapshot_end,omitempty"`
	Catalog           *CatalogInfo                `json:"catalog,omitempty"`
	PreauthProgress   *PreauthProgress            `json:"preauth_progress,omitempty"`
	Items             []CachedItemSummary         `json:"items"`
	Hourly            []HourlyBucket      `json:"hourly"`
	RecentEvents      []ActivityEvent     `json:"recent_events"`
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
	runtime.KeepAlive(b)
}
