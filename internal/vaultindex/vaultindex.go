package vaultindex

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
)

// Preset scopes for one-click pre-authorization.
const (
	ScopeWork = "work" // Login, API, DB, Server, SSH, Password, Note, License, Email, Router (excludes financial & personal IDs)
	ScopeDev  = "dev"  // API Credential, Database, Server, SSH Key, Password, Login
	ScopeAll  = "all"  // All non-financial/non-ID categories (still excludes Credit Card, Bank Account, Passport, Driver License, SSN, Identity)
)

// ExcludedSensitiveCategories are financial and personal identity categories never loaded by default.
var ExcludedSensitiveCategories = []string{
	"Credit Card",
	"Bank Account",
	"Driver License",
	"Passport",
	"Social Security Number",
	"Identity",
}

// PresetCategories maps scope names to the exact comma-separated categories passed to `op item list --categories`.
func PresetCategories(scope string) []string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case ScopeDev:
		return []string{
			"API Credential",
			"Database",
			"Server",
			"SSH Key",
			"Password",
			"Login",
		}
	case ScopeAll:
		return []string{
			"Login",
			"API Credential",
			"Database",
			"Server",
			"SSH Key",
			"Password",
			"Secure Note",
			"Software License",
			"Email Account",
			"Wireless Router",
			"Membership",
			"Reward Program",
		}
	default: // ScopeWork
		return []string{
			"Login",
			"API Credential",
			"Database",
			"Server",
			"SSH Key",
			"Password",
			"Secure Note",
			"Software License",
			"Email Account",
			"Wireless Router",
		}
	}
}

// ScopeDisplayName returns a concise human-readable Chinese label for UI/status.
func ScopeDisplayName(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case ScopeDev:
		return "纯开发运维（排除银行卡/证件）"
	case ScopeAll:
		return "全量非金融条目（排除银行卡/证件）"
	default:
		return "工作与开发全量（排除银行卡/证件）"
	}
}

// Vault represents a 1Password vault summary from `op vault list --format json`.
type Vault struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Raw  json.RawMessage
}

// ItemMeta holds strictly non-sensitive metadata for fast matching & `op item list`.
// Secret field values are NEVER stored in ItemMeta.
type ItemMeta struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	VaultID     string          `json:"vault_id"`
	VaultName   string          `json:"vault_name"`
	Category    string          `json:"category"`
	Version     int             `json:"version,omitempty"`
	UpdatedAt   string          `json:"updated_at,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Favorite    bool            `json:"favorite,omitempty"`
	SummaryJSON json.RawMessage `json:"summary_json,omitempty"`
}

// SnapshotItemFingerprint holds strictly non-sensitive version metadata for incremental sync diffing.
type SnapshotItemFingerprint struct {
	ID        string `json:"id"`
	VaultID   string `json:"vault_id"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Version   int    `json:"version,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// SnapshotMeta describes the current active snapshot's scope and item fingerprints
// (strictly zero secret values) so preauth can reuse unchanged items incrementally.
type SnapshotMeta struct {
	Active       bool                      `json:"active"`
	Scope        string                    `json:"scope,omitempty"`
	VaultFilter  string                    `json:"vault_filter,omitempty"`
	TagsFilter   []string                  `json:"tags_filter,omitempty"`
	AccountScope string                    `json:"account_scope,omitempty"`
	Items        []SnapshotItemFingerprint `json:"items,omitempty"`
}

// SnapshotItemView is strictly non-sensitive item metadata exposed to the App's cache inspector.
type SnapshotItemView struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	VaultName string   `json:"vault_name"`
	Category  string   `json:"category"`
	Tags      []string `json:"tags,omitempty"`
}

// IncompleteScope records a non-sensitive vault/category slice whose list metadata is
// incomplete (e.g. a vault failed Step-2 listing, or an item was surgically evicted via
// delete-index). Empty VaultID or Category acts as a wildcard for that dimension.
type IncompleteScope struct {
	VaultID   string `json:"vault_id,omitempty"`
	VaultName string `json:"vault_name,omitempty"`
	Category  string `json:"category,omitempty"`
}

// SnapshotPayload is transmitted from `preauth` CLI to the daemon over the 0600 Unix socket.
type SnapshotPayload struct {
	Scope            string            `json:"scope"`
	ScopeLabel       string            `json:"scope_label"`
	CallerHint       string            `json:"caller_hint,omitempty"`
	Categories       []string          `json:"categories"`
	VaultFilter      string            `json:"vault_filter,omitempty"`
	TagsFilter       []string          `json:"tags_filter,omitempty"`
	AccountScope     string            `json:"account_scope,omitempty"`
	TTLSeconds       int64             `json:"ttl_seconds"`
	KeepOnLock       bool              `json:"keep_on_lock"`
	Incomplete       bool              `json:"incomplete,omitempty"`
	IncompleteVaults []IncompleteScope `json:"incomplete_vaults,omitempty"`
	FailedCount      int               `json:"failed_count,omitempty"`
	VaultsRaw        json.RawMessage   `json:"vaults_raw"`
	WhoamiRaw        json.RawMessage   `json:"whoami_raw,omitempty"`
	AccountsRaw      json.RawMessage   `json:"accounts_raw,omitempty"`
	ItemSummaries    []ItemMeta        `json:"item_summaries"`
	ItemFullJSONs    map[string][]byte `json:"item_full_jsons"`
	ReuseIDs         []string          `json:"reuse_ids,omitempty"`
}

// SnapshotSummary is strictly non-sensitive status metadata returned to CLI/App UI.
type SnapshotSummary struct {
	Active           bool               `json:"active"`
	Scope            string             `json:"scope,omitempty"`
	ScopeLabel       string             `json:"scope_label,omitempty"`
	Categories       []string           `json:"categories,omitempty"`
	VaultFilter      string             `json:"vault_filter,omitempty"`
	TagsFilter       []string           `json:"tags_filter,omitempty"`
	ItemCount        int                `json:"item_count"`
	ListItemCount    int                `json:"list_item_count,omitempty"`
	VaultCount       int                `json:"vault_count"`
	TotalBytes       int64              `json:"total_bytes"`
	CreatedAt        string             `json:"created_at,omitempty"`
	ExpiresAt        string             `json:"expires_at,omitempty"`
	TTLSeconds       int64              `json:"ttl_seconds,omitempty"`
	RemainingSeconds int64              `json:"remaining_seconds,omitempty"`
	KeepOnLock       bool               `json:"keep_on_lock"`
	Incomplete       bool               `json:"incomplete,omitempty"`
	FailedCount      int                `json:"failed_count,omitempty"`
	BudgetTruncated  bool               `json:"budget_truncated,omitempty"`
	IncompleteVaults []string           `json:"incomplete_vaults,omitempty"`
	NewItemsDetected int                `json:"new_items_detected,omitempty"`
	Items            []SnapshotItemView `json:"items,omitempty"`
}

// ParseVaults parses `op vault list --format json` output.
func ParseVaults(raw []byte) ([]Vault, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var rawList []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawList); err != nil {
		return nil, fmt.Errorf("parse vaults json: %w", err)
	}
	out := make([]Vault, 0, len(rawList))
	for _, r := range rawList {
		var v struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(r, &v); err != nil {
			continue
		}
		out = append(out, Vault{ID: v.ID, Name: v.Name, Raw: r})
	}
	return out, nil
}

// ParseItemSummaries parses `op item list --format json` output into non-sensitive ItemMeta records.
func ParseItemSummaries(raw []byte) ([]ItemMeta, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var rawList []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawList); err != nil {
		return nil, fmt.Errorf("parse item list json: %w", err)
	}
	out := make([]ItemMeta, 0, len(rawList))
	for _, r := range rawList {
		var m struct {
			ID        string   `json:"id"`
			Title     string   `json:"title"`
			Category  string   `json:"category"`
			Version   int      `json:"version"`
			UpdatedAt string   `json:"updated_at"`
			Tags      []string `json:"tags"`
			Favorite  bool     `json:"favorite"`
			Vault     struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"vault"`
		}
		if err := json.Unmarshal(r, &m); err != nil || m.ID == "" {
			continue
		}
		// Never store sensitive categories even if somehow returned.
		if isExcludedCategory(m.Category) {
			continue
		}
		out = append(out, ItemMeta{
			ID:          m.ID,
			Title:       m.Title,
			VaultID:     m.Vault.ID,
			VaultName:   m.Vault.Name,
			Category:    m.Category,
			Version:     m.Version,
			UpdatedAt:   m.UpdatedAt,
			Tags:        m.Tags,
			Favorite:    m.Favorite,
			SummaryJSON: r,
		})
	}
	return out, nil
}

// ParseItemStream decodes `op item get - --format json` output, which may be either
// a JSON array or a stream of concatenated JSON objects, and strips live OTP secrets/codes.
func ParseItemStream(raw []byte) (map[string][]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	result := make(map[string][]byte)
	if len(trimmed) == 0 {
		return result, nil
	}

	var rawItems []json.RawMessage
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, fmt.Errorf("parse item array json: %w", err)
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		for {
			var obj json.RawMessage
			err := dec.Decode(&obj)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("parse item stream json: %w", err)
			}
			if len(bytes.TrimSpace(obj)) > 0 {
				rawItems = append(rawItems, obj)
			}
		}
	}

	for _, rawObj := range rawItems {
		id, cat, sanitized, ok := sanitizeItemJSON(rawObj)
		if !ok || id == "" || isExcludedCategory(cat) {
			continue
		}
		result[id] = sanitized
	}
	return result, nil
}

// ParseSingleItem parses a single full item JSON object (e.g. from `op item create --format json`
// or `op item edit --format json`), strips live OTP secrets/codes, rejects excluded sensitive
// categories, and builds a strictly non-sensitive ItemMeta whose SummaryJSON whitelists only
// list-level metadata fields (never `fields`, `files`, or `sections`).
func ParseSingleItem(raw []byte) (ItemMeta, []byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ItemMeta{}, nil, false
	}

	// Ensure the payload is a single JSON object with no trailing garbage.
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var singleObj json.RawMessage
	if err := dec.Decode(&singleObj); err != nil {
		return ItemMeta{}, nil, false
	}
	defer zeroSlice(singleObj)
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ItemMeta{}, nil, false
	}

	id, cat, sanitized, ok := sanitizeItemJSON(singleObj)
	if !ok || id == "" || isExcludedCategory(cat) {
		zeroSlice(sanitized)
		return ItemMeta{}, nil, false
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(sanitized, &rawMap); err != nil {
		zeroSlice(sanitized)
		return ItemMeta{}, nil, false
	}

	var parsed struct {
		ID        string   `json:"id"`
		Title     string   `json:"title"`
		Category  string   `json:"category"`
		Version   int      `json:"version"`
		UpdatedAt string   `json:"updated_at"`
		Tags      []string `json:"tags"`
		Favorite  bool     `json:"favorite"`
		Vault     struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"vault"`
	}
	if err := json.Unmarshal(sanitized, &parsed); err != nil ||
		strings.TrimSpace(parsed.ID) == "" ||
		strings.TrimSpace(parsed.Title) == "" ||
		strings.TrimSpace(parsed.Category) == "" ||
		strings.TrimSpace(parsed.Vault.ID) == "" {
		zeroSlice(sanitized)
		return ItemMeta{}, nil, false
	}

	// Strictly whitelist non-sensitive summary keys matching `op item list --format json`
	// so secret `fields`/`files`/`sections` can NEVER leak into SummaryJSON.
	summaryAllowedKeys := []string{
		"id",
		"title",
		"version",
		"vault",
		"category",
		"last_edited_by",
		"created_at",
		"updated_at",
		"additional_information",
		"tags",
		"favorite",
		"urls",
	}
	summaryObj := make(map[string]json.RawMessage, len(summaryAllowedKeys))
	for _, k := range summaryAllowedKeys {
		if v, exists := rawMap[k]; exists {
			summaryObj[k] = v
		}
	}
	summaryBytes, err := json.Marshal(summaryObj)
	if err != nil {
		zeroSlice(sanitized)
		return ItemMeta{}, nil, false
	}

	meta := ItemMeta{
		ID:          parsed.ID,
		Title:       parsed.Title,
		VaultID:     parsed.Vault.ID,
		VaultName:   parsed.Vault.Name,
		Category:    parsed.Category,
		Version:     parsed.Version,
		UpdatedAt:   parsed.UpdatedAt,
		Tags:        parsed.Tags,
		Favorite:    parsed.Favorite,
		SummaryJSON: summaryBytes,
	}
	return meta, sanitized, true
}

// sanitizeItemJSON strips live TOTP codes and otpauth:// seeds from OTP fields so
// neither stale codes nor TOTP seeds are held in the snapshot, while preserving all
// other item fields (username, password, API keys, notes, custom fields).
func sanitizeItemJSON(raw []byte) (id string, category string, out []byte, ok bool) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", "", nil, false
	}
	id, _ = obj["id"].(string)
	category, _ = obj["category"].(string)
	if id == "" {
		return "", "", nil, false
	}

	modified := false
	if fields, hasFields := obj["fields"].([]any); hasFields {
		for _, f := range fields {
			fm, isMap := f.(map[string]any)
			if !isMap {
				continue
			}
			ftype, _ := fm["type"].(string)
			val, _ := fm["value"].(string)
			if strings.EqualFold(ftype, "OTP") || strings.Contains(val, "otpauth://") {
				delete(fm, "totp")
				delete(fm, "value")
				modified = true
			}
		}
	}

	if !modified {
		// Preserve compact canonical JSON.
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err == nil {
			return id, category, compact.Bytes(), true
		}
		return id, category, append([]byte(nil), raw...), true
	}

	b, err := json.Marshal(obj)
	if err != nil {
		return "", "", nil, false
	}
	return id, category, b, true
}

// CanonicalItemHash computes a deterministic SHA-256 hex digest of a sanitized
// single-item JSON payload (sorting JSON object keys via encoding/json.Marshal
// so whitespace or field ordering differences never cause false mismatches).
// Temporary canonical bytes are zeroed before returning.
func CanonicalItemHash(sanitized []byte) (string, bool) {
	trimmed := bytes.TrimSpace(sanitized)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	var obj any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", false
	}
	canonical, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	defer zeroSlice(canonical)
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), true
}

func isExcludedCategory(cat string) bool {
	nc := normalizeCategory(cat)
	for _, ex := range ExcludedSensitiveCategories {
		if normalizeCategory(ex) == nc {
			return true
		}
	}
	return false
}

func normalizeCategory(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	return strings.Join(strings.Fields(s), " ")
}

// AccountScopeKey computes a non-sensitive scope string isolating snapshots across accounts/configs.
// CLI flags take precedence over matching env vars, and secret token/session values are SHA-256 hashed
// so raw tokens never appear in SnapshotMeta or status outputs.
func AccountScopeKey(args []string, env []string) string {
	var cliAccount, cliConfig, cliSession string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		for _, fl := range []string{"--account", "--config", "--session"} {
			var v string
			found := false
			if a == fl && i+1 < len(args) {
				v = args[i+1]
				i++
				found = true
			} else if strings.HasPrefix(a, fl+"=") {
				v = strings.TrimPrefix(a, fl+"=")
				found = true
			}
			if found {
				v = strings.TrimSpace(v)
				switch fl {
				case "--account":
					cliAccount = v
				case "--config":
					cliConfig = v
				case "--session":
					cliSession = v
				}
			}
		}
	}

	var envAccount, envConfig string
	var parts []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		v = strings.TrimSpace(v)
		switch {
		case k == "OP_ACCOUNT":
			envAccount = v
		case k == "OP_CONFIG_DIR":
			envConfig = v
		case k == "OP_CONNECT_HOST":
			parts = append(parts, "connect_host="+v)
		case k == "OP_SERVICE_ACCOUNT_TOKEN" || k == "OP_CONNECT_TOKEN" || strings.HasPrefix(k, "OP_SESSION_"):
			parts = append(parts, k+"=sha256:"+shortSHA256(v))
		}
	}

	acct := cliAccount
	if acct == "" {
		acct = envAccount
	}
	if acct != "" {
		parts = append(parts, "account="+acct)
	}
	cfgDir := cliConfig
	if cfgDir == "" {
		cfgDir = envConfig
	}
	if cfgDir != "" {
		parts = append(parts, "config="+cfgDir)
	}
	if cliSession != "" {
		parts = append(parts, "session=sha256:"+shortSHA256(cliSession))
	}

	sort.Strings(parts)
	return strings.Join(parts, "\x00")
}

func shortSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

func splitAccountScope(scope string) (accountVal string, restKey string) {
	if scope == "" {
		return "", ""
	}
	var rest []string
	for _, p := range strings.Split(scope, "\x00") {
		if strings.HasPrefix(p, "account=") {
			accountVal = strings.TrimPrefix(p, "account=")
		} else if strings.HasPrefix(p, "--account=") {
			accountVal = strings.TrimPrefix(p, "--account=")
		} else if strings.HasPrefix(p, "OP_ACCOUNT=") {
			accountVal = strings.TrimPrefix(p, "OP_ACCOUNT=")
		} else if p != "" {
			rest = append(rest, p)
		}
	}
	sort.Strings(rest)
	return accountVal, strings.Join(rest, "\x00")
}

// DecryptItemFunc decrypts a single item's full JSON on demand from the daemon's encrypted map.
type DecryptItemFunc func(itemID string) ([]byte, error)

// ResolveResult represents the outcome of attempting to satisfy an `op` read query from the snapshot.
type ResolveResult struct {
	Matched           bool
	Output            []byte
	Summary           string
	TargetHint        string
	MissReason        string // non-sensitive reason code when Matched == false
	AuthoritativeMiss bool   // true when snapshot covers this scope completely and proves the requested vault/item/field is absent
	DenyMessage       string // non-sensitive diagnostic message returned to stderr when fast-failing
}

// QueryInput captures everything needed to try resolving an `op` command from a Snapshot.
type QueryInput struct {
	Args          []string
	AccountScope  string
	DefaultFormat string // from OP_FORMAT env var when --format flag is not explicitly passed
	DefaultVault  string // from OP_VAULT env var when --vault flag is not explicitly passed
}

// IndexState holds the non-sensitive metadata and scope rules of an active snapshot.
type IndexState struct {
	AccountScope  string
	Categories    []string          // normalized included categories
	VaultFilter   string            // non-empty if snapshot was restricted to one vault
	TagsFilter    []string          // non-empty if snapshot was restricted to specific tags
	Incomplete    bool              // legacy global incomplete flag (when MissingScopes is empty)
	MissingScopes []IncompleteScope // granular missing vault/category slices for op item list
	Vaults        []Vault
	VaultsRaw     json.RawMessage
	WhoamiRaw     json.RawMessage
	AccountsRaw   json.RawMessage
	Items         []ItemMeta // items whose full JSON is sealed in cipherItems
	ListItems     []ItemMeta // complete Step-2 non-sensitive summaries (used for op item list & ambiguity checks)
}

func (idx *IndexState) listSource() []ItemMeta {
	if len(idx.ListItems) > 0 {
		return idx.ListItems
	}
	return idx.Items
}

// AccountScopeMatches reports whether an incoming query's account scope refers to the
// same 1Password account and configuration as this snapshot.
func (idx *IndexState) AccountScopeMatches(inScope string) bool {
	if inScope == idx.AccountScope {
		return true
	}
	idxAcct, idxRest := splitAccountScope(idx.AccountScope)
	inAcct, inRest := splitAccountScope(inScope)
	// Hard isolation axes (config dir, service account, connect, sessions) MUST match exactly.
	if idxRest != inRest {
		return false
	}
	// Snapshot captured with default account ("") while query passes explicit --account / OP_ACCOUNT:
	// allow ONLY if the requested account uniquely identifies the exact Whoami account of this snapshot.
	if idxAcct == "" && inAcct != "" {
		return idx.whoamiMatchesAccount(inAcct)
	}
	// Snapshot captured with explicit account while query omits account:
	// allow ONLY if there is a single signed-in account and it matches Whoami.
	if idxAcct != "" && inAcct == "" {
		return idx.hasSingleAccount() && idx.whoamiMatchesAccount(idxAcct)
	}
	// Both specify an account identifier (e.g. email vs shorthand vs UUID): allow if both match Whoami.
	if idxAcct != "" && inAcct != "" {
		return idx.whoamiMatchesAccount(idxAcct) && idx.whoamiMatchesAccount(inAcct)
	}
	return false
}

func (idx *IndexState) whoamiMatchesAccount(selector string) bool {
	sel := strings.TrimSpace(selector)
	if sel == "" || len(bytes.TrimSpace(idx.WhoamiRaw)) == 0 {
		return false
	}
	var w struct {
		URL         string `json:"url"`
		Email       string `json:"email"`
		UserUUID    string `json:"user_uuid"`
		AccountUUID string `json:"account_uuid"`
	}
	if err := json.Unmarshal(idx.WhoamiRaw, &w); err != nil {
		return false
	}
	if (w.AccountUUID != "" && strings.EqualFold(sel, w.AccountUUID)) ||
		(w.UserUUID != "" && strings.EqualFold(sel, w.UserUUID)) {
		return true
	}
	if w.URL != "" {
		if strings.EqualFold(sel, w.URL) {
			return true
		}
		if u, err := url.Parse(w.URL); err == nil && u.Host != "" && strings.EqualFold(sel, u.Host) {
			return true
		}
	}
	// Look up shorthand & verify email uniqueness from AccountsRaw, strictly bound to w.AccountUUID.
	if len(bytes.TrimSpace(idx.AccountsRaw)) > 0 {
		var accs []struct {
			URL         string `json:"url"`
			Email       string `json:"email"`
			UserUUID    string `json:"user_uuid"`
			AccountUUID string `json:"account_uuid"`
			Shorthand   string `json:"shorthand"`
		}
		if err := json.Unmarshal(idx.AccountsRaw, &accs); err == nil {
			emailMatches := 0
			for _, a := range accs {
				if w.Email != "" && strings.EqualFold(a.Email, w.Email) {
					emailMatches++
				}
				if w.AccountUUID != "" && strings.EqualFold(a.AccountUUID, w.AccountUUID) {
					if a.Shorthand != "" && strings.EqualFold(sel, a.Shorthand) {
						return true
					}
					if a.URL != "" && strings.EqualFold(sel, a.URL) {
						return true
					}
				}
			}
			if w.Email != "" && emailMatches == 1 && strings.EqualFold(sel, w.Email) {
				return true
			}
		}
	} else if w.Email != "" && strings.EqualFold(sel, w.Email) {
		return true
	}
	return false
}

func (idx *IndexState) hasSingleAccount() bool {
	if len(bytes.TrimSpace(idx.AccountsRaw)) == 0 {
		return false
	}
	var accs []json.RawMessage
	return json.Unmarshal(idx.AccountsRaw, &accs) == nil && len(accs) == 1
}

// Resolve attempts to answer `op whoami`, `op account list`, `op vault list`,
// `op item list`, `op item get`, or `op read` directly from the encrypted in-memory snapshot.
// If the query asks for something outside the snapshot (e.g. an excluded Bank Account,
// archive items, unknown flags, ambiguous title, or missing item), it returns Matched=false
// so the caller seamlessly falls back to official `op`.
func (idx *IndexState) Resolve(in QueryInput, decrypt DecryptItemFunc) ResolveResult {
	if idx == nil || len(in.Args) == 0 {
		return ResolveResult{MissReason: "no_snapshot"}
	}
	if !idx.AccountScopeMatches(in.AccountScope) {
		return ResolveResult{MissReason: "account_scope_mismatch"}
	}

	parsed, ok := parseReadCommand(in.Args)
	if !ok {
		return ResolveResult{MissReason: "unsupported_command_or_flag"}
	}
	if parsed.format == "" && in.DefaultFormat != "" {
		parsed.format = strings.ToLower(strings.TrimSpace(in.DefaultFormat))
	}
	if !parsed.hasVaultFlag && in.DefaultVault != "" && (parsed.cmdKey == "item list" || parsed.cmdKey == "item get") {
		parsed.vault = strings.TrimSpace(in.DefaultVault)
	}

	switch parsed.cmdKey {
	case "whoami":
		return idx.resolveWhoami(parsed)
	case "account list":
		return idx.resolveAccountList(parsed)
	case "vault list":
		return idx.resolveVaultList(parsed)
	case "item list":
		return idx.resolveItemList(parsed)
	case "item get":
		return idx.resolveItemGet(parsed, decrypt)
	case "read":
		return idx.resolveRead(parsed, decrypt)
	default:
		// Note: `op vault get` is intentionally handled by on-demand cache rather than VaultsRaw
		// so full official vault schema fields (description, items, type, etc.) are preserved.
		return ResolveResult{MissReason: "unsupported_command_or_flag"}
	}
}

type parsedCmd struct {
	cmdKey         string
	format         string // "", "json", "human-readable"
	vault          string
	hasVaultFlag   bool
	categories     []string
	tags           []string
	fields         []string
	favorite       bool
	includeArchive bool
	longList       bool
	reveal         bool
	noNewline      bool
	hasUnsupported bool
	targets        []string
}

func parseBoolFlag(val string, hasEq bool) (bool, bool) {
	if !hasEq {
		return true, true
	}
	b, err := strconv.ParseBool(strings.TrimSpace(val))
	if err != nil {
		return false, false
	}
	return b, true
}

func parseReadCommand(args []string) (parsedCmd, bool) {
	var p parsedCmd
	var positional []string
	afterDD := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		if afterDD {
			positional = append(positional, a)
			continue
		}
		if a == "--" {
			afterDD = true
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			// Combined short flags for op read: -n, -f, -nf, -fn
			if !strings.HasPrefix(a, "--") && len(a) > 2 && !strings.Contains(a, "=") {
				for _, ch := range a[1:] {
					switch ch {
					case 'n':
						p.noNewline = true
					case 'f':
						// force flag on op read (only relevant for --out-file, which is already passthrough)
					default:
						p.hasUnsupported = true
					}
				}
				continue
			}

			name, val, hasEq := splitFlag(a)
			switch name {
			case "--format":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				p.format = strings.ToLower(strings.TrimSpace(v))
			case "--vault":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				v = strings.TrimSpace(v)
				if p.hasVaultFlag && !strings.EqualFold(p.vault, v) {
					p.hasUnsupported = true
				}
				p.vault = v
				p.hasVaultFlag = true
			case "--categories":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				addedCat := false
				for _, c := range strings.Split(v, ",") {
					if c = strings.TrimSpace(c); c != "" {
						p.categories = append(p.categories, c)
						addedCat = true
					}
				}
				if !addedCat {
					p.hasUnsupported = true
				}
			case "--tags":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				addedTag := false
				for _, t := range strings.Split(v, ",") {
					if t = strings.TrimSpace(t); t != "" {
						p.tags = append(p.tags, t)
						addedTag = true
					}
				}
				if !addedTag {
					p.hasUnsupported = true
				}
			case "--fields":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				for _, f := range strings.Split(v, ",") {
					if f = strings.TrimSpace(f); f != "" {
						p.fields = append(p.fields, f)
					}
				}
			case "--favorite":
				b, ok := parseBoolFlag(val, hasEq)
				if !ok {
					p.hasUnsupported = true
				} else {
					p.favorite = b
				}
			case "--include-archive":
				b, ok := parseBoolFlag(val, hasEq)
				if !ok {
					p.hasUnsupported = true
				} else {
					p.includeArchive = b
				}
			case "--long":
				b, ok := parseBoolFlag(val, hasEq)
				if !ok {
					p.hasUnsupported = true
				} else {
					p.longList = b
				}
			case "--reveal":
				b, ok := parseBoolFlag(val, hasEq)
				if !ok {
					p.hasUnsupported = true
				} else {
					p.reveal = b
				}
			case "-n", "--no-newline":
				b, ok := parseBoolFlag(val, hasEq)
				if !ok {
					p.hasUnsupported = true
				} else {
					p.noNewline = b
				}
			case "-f", "--force", "--cache", "--no-color":
				// Safe no-op flags for snapshot resolution
			case "--encoding":
				v, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
				enc := strings.ToLower(strings.TrimSpace(v))
				if enc != "utf-8" && enc != "utf8" {
					p.hasUnsupported = true
				}
			case "--account", "--config", "--session":
				_, next, ok := takeVal(args, i, val, hasEq)
				if !ok {
					return p, false
				}
				i = next
			default:
				// Any other flag (--group, --user, --permission, --iso-timestamps, etc.)
				// falls back to real op.
				p.hasUnsupported = true
			}
			continue
		}
		positional = append(positional, a)
	}

	if p.hasUnsupported || len(positional) == 0 {
		return p, false
	}

	switch positional[0] {
	case "whoami":
		if len(positional) != 1 {
			return p, false
		}
		p.cmdKey = "whoami"
		return p, true
	case "account":
		if len(positional) == 2 && (positional[1] == "list" || positional[1] == "ls") {
			p.cmdKey = "account list"
			return p, true
		}
		return p, false
	case "read":
		if len(positional) != 2 {
			return p, false
		}
		p.cmdKey = "read"
		p.targets = positional[1:]
		return p, true
	case "item":
		if len(positional) < 2 {
			return p, false
		}
		sub := positional[1]
		if sub == "ls" {
			sub = "list"
		}
		if sub == "list" && len(positional) == 2 {
			p.cmdKey = "item list"
			return p, true
		}
		if sub == "get" && len(positional) == 3 {
			p.cmdKey = "item get"
			p.targets = positional[2:]
			return p, true
		}
		return p, false
	case "vault":
		if len(positional) < 2 {
			return p, false
		}
		sub := positional[1]
		if sub == "ls" {
			sub = "list"
		}
		if sub == "list" && len(positional) == 2 {
			p.cmdKey = "vault list"
			return p, true
		}
		// `op vault get` is intentionally resolved via on-demand cache to preserve full vault schema.
		return p, false
	}
	return p, false
}

func splitFlag(a string) (name, val string, hasEq bool) {
	if idx := strings.IndexByte(a, '='); idx >= 0 {
		return a[:idx], a[idx+1:], true
	}
	return a, "", false
}

func takeVal(args []string, i int, eqVal string, hasEq bool) (string, int, bool) {
	if hasEq {
		return eqVal, i, true
	}
	if i+1 >= len(args) {
		return "", i, false
	}
	return args[i+1], i + 1, true
}

func (idx *IndexState) resolveWhoami(p parsedCmd) ResolveResult {
	if len(bytes.TrimSpace(idx.WhoamiRaw)) == 0 {
		return ResolveResult{}
	}
	if p.format == "json" {
		out := append(append([]byte(nil), bytes.TrimSpace(idx.WhoamiRaw)...), '\n')
		return ResolveResult{Matched: true, Output: out, Summary: "op whoami", TargetHint: "[内存索引]"}
	}
	if p.format == "" || p.format == "human-readable" {
		var w struct {
			URL         string `json:"url"`
			Email       string `json:"email"`
			UserUUID    string `json:"user_uuid"`
			AccountUUID string `json:"account_uuid"`
		}
		if err := json.Unmarshal(idx.WhoamiRaw, &w); err != nil {
			return ResolveResult{}
		}
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 8, 4, ' ', 0)
		fmt.Fprintf(tw, "URL:\t%s\n", w.URL)
		fmt.Fprintf(tw, "Email:\t%s\n", w.Email)
		fmt.Fprintf(tw, "User ID:\t%s\n", w.UserUUID)
		fmt.Fprintf(tw, "Account ID:\t%s\n", w.AccountUUID)
		_ = tw.Flush()
		return ResolveResult{Matched: true, Output: buf.Bytes(), Summary: "op whoami", TargetHint: w.Email}
	}
	return ResolveResult{}
}

func (idx *IndexState) resolveAccountList(p parsedCmd) ResolveResult {
	if len(bytes.TrimSpace(idx.AccountsRaw)) == 0 {
		return ResolveResult{}
	}
	if p.format == "json" {
		out := append(append([]byte(nil), bytes.TrimSpace(idx.AccountsRaw)...), '\n')
		return ResolveResult{Matched: true, Output: out, Summary: "op account list", TargetHint: "[内存索引]"}
	}
	if p.format == "" || p.format == "human-readable" {
		var accs []struct {
			URL         string `json:"url"`
			Email       string `json:"email"`
			UserUUID    string `json:"user_uuid"`
			AccountUUID string `json:"account_uuid"`
		}
		if err := json.Unmarshal(idx.AccountsRaw, &accs); err != nil {
			return ResolveResult{}
		}
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 8, 4, ' ', 0)
		fmt.Fprintln(tw, "URL\tEMAIL\tUSER ID")
		for _, a := range accs {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", a.URL, a.Email, a.UserUUID)
		}
		_ = tw.Flush()
		return ResolveResult{Matched: true, Output: buf.Bytes(), Summary: "op account list", TargetHint: fmt.Sprintf("共 %d 项", len(accs))}
	}
	return ResolveResult{}
}

func (idx *IndexState) resolveVaultList(p parsedCmd) ResolveResult {
	if len(idx.VaultsRaw) == 0 {
		return ResolveResult{}
	}
	if p.format == "json" {
		out := append(append([]byte(nil), bytes.TrimSpace(idx.VaultsRaw)...), '\n')
		return ResolveResult{Matched: true, Output: out, Summary: "op vault list", TargetHint: "[内存索引]"}
	}
	if p.format == "" || p.format == "human-readable" {
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 8, 4, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME")
		for _, v := range idx.Vaults {
			fmt.Fprintf(tw, "%s\t%s\n", v.ID, v.Name)
		}
		_ = tw.Flush()
		return ResolveResult{Matched: true, Output: buf.Bytes(), Summary: "op vault list", TargetHint: "[内存索引]"}
	}
	return ResolveResult{}
}

// MatchingVaultCount returns how many vaults in the snapshot match vaultRef by ID or name.
func (idx *IndexState) MatchingVaultCount(vaultRef string) int {
	n := 0
	for _, v := range idx.Vaults {
		if v.ID == vaultRef || strings.EqualFold(v.Name, vaultRef) {
			n++
		}
	}
	return n
}

func (idx *IndexState) missingScopeIntersects(ms IncompleteScope, p parsedCmd) bool {
	vaultIntersects := (ms.VaultID == "" && ms.VaultName == "") || p.vault == "" ||
		(ms.VaultID != "" && (ms.VaultID == p.vault || idx.SameVaultRef(ms.VaultID, p.vault))) ||
		(ms.VaultName != "" && (strings.EqualFold(ms.VaultName, p.vault) || idx.SameVaultRef(ms.VaultName, p.vault)))
	if !vaultIntersects {
		return false
	}
	catIntersects := ms.Category == "" || len(p.categories) == 0 || MatchesAnyCategory(ms.Category, p.categories)
	return catIntersects
}

func (idx *IndexState) resolveItemList(p parsedCmd) ResolveResult {
	if p.includeArchive {
		return ResolveResult{MissReason: "include_archive"}
	}
	if p.longList {
		return ResolveResult{MissReason: "long_list"}
	}
	// If snapshot was narrowed to a specific vault or tag set, only serve matching subsets.
	if idx.VaultFilter != "" {
		if p.vault == "" || !idx.SameVaultRef(p.vault, idx.VaultFilter) {
			return ResolveResult{MissReason: "vault_filter_mismatch"}
		}
	}
	if len(idx.TagsFilter) > 0 {
		if len(p.tags) == 0 || !tagsSubset(p.tags, idx.TagsFilter) {
			return ResolveResult{MissReason: "tags_filter_mismatch"}
		}
	}
	// If user explicitly asks for an excluded or uncovered category (e.g. --categories "Credit Card"),
	// fall back to real op rather than returning an empty list!
	for _, c := range p.categories {
		if !idx.hasCategory(c) {
			return ResolveResult{MissReason: "excluded_or_uncovered_category"}
		}
	}
	// If user filters by a vault unknown (or ambiguous) in our Vaults metadata, fall back or fast-fail.
	if p.vault != "" && len(idx.Vaults) > 0 {
		cnt := idx.MatchingVaultCount(p.vault)
		if cnt == 0 {
			res := ResolveResult{
				MissReason: "unknown_vault",
				Summary:    "op item list",
				TargetHint: "vault: " + p.vault,
			}
			if idx.VaultFilter == "" && !idx.Incomplete {
				res.AuthoritativeMiss = true
				res.DenyMessage = buildUnknownVaultDenyMessage(p.vault, idx.Vaults)
			}
			return res
		}
		if cnt > 1 {
			return ResolveResult{MissReason: "ambiguous_vault"}
		}
	}
	// Check granular missing scopes (Step-2 vault failures or surgically evicted items via delete-index).
	for _, ms := range idx.MissingScopes {
		if idx.missingScopeIntersects(ms, p) {
			if ms.Category == "" {
				return ResolveResult{MissReason: "incomplete_vault"}
			}
			return ResolveResult{MissReason: "incomplete_category"}
		}
	}
	// Backward compatibility: if legacy global Incomplete flag is set without granular scopes.
	if idx.Incomplete && len(idx.MissingScopes) == 0 {
		return ResolveResult{MissReason: "incomplete_snapshot"}
	}

	source := idx.listSource()
	filtered := make([]ItemMeta, 0, len(source))
	for _, it := range source {
		if p.vault != "" && !MatchesVault(it, p.vault) {
			continue
		}
		if p.favorite && !it.Favorite {
			continue
		}
		if len(p.categories) > 0 && !MatchesAnyCategory(it.Category, p.categories) {
			continue
		}
		if len(p.tags) > 0 && !MatchesAnyTag(it.Tags, p.tags) {
			continue
		}
		filtered = append(filtered, it)
	}

	hint := fmt.Sprintf("[内存索引] 共 %d 项", len(filtered))
	if p.format == "json" {
		rawArr := make([]json.RawMessage, 0, len(filtered))
		for _, it := range filtered {
			rawArr = append(rawArr, it.SummaryJSON)
		}
		b, err := json.Marshal(rawArr)
		if err != nil {
			return ResolveResult{MissReason: "marshal_error"}
		}
		b = append(b, '\n')
		return ResolveResult{Matched: true, Output: b, Summary: "op item list", TargetHint: hint}
	}
	if p.format == "" || p.format == "human-readable" {
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 8, 4, ' ', 0)
		fmt.Fprintln(tw, "ID\tTITLE\tVAULT\tCATEGORY")
		for _, it := range filtered {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.ID, it.Title, it.VaultName, it.Category)
		}
		_ = tw.Flush()
		return ResolveResult{Matched: true, Output: buf.Bytes(), Summary: "op item list", TargetHint: hint}
	}
	return ResolveResult{MissReason: "unsupported_format"}
}

func (idx *IndexState) resolveItemGet(p parsedCmd, decrypt DecryptItemFunc) ResolveResult {
	if p.includeArchive || len(p.targets) != 1 || decrypt == nil {
		return ResolveResult{}
	}
	target := p.targets[0]
	if target == "-" || target == "" {
		return ResolveResult{}
	}
	if p.format != "" && p.format != "json" && p.format != "human-readable" {
		return ResolveResult{}
	}

	if p.vault != "" && idx.VaultFilter == "" && len(idx.Vaults) > 0 {
		cnt := idx.MatchingVaultCount(p.vault)
		if cnt == 0 {
			res := ResolveResult{
				MissReason: "unknown_vault",
				Summary:    "op item get",
				TargetHint: fmt.Sprintf("%s (%s)", target, p.vault),
			}
			if !idx.Incomplete {
				res.AuthoritativeMiss = true
				res.DenyMessage = buildUnknownVaultDenyMessage(p.vault, idx.Vaults)
			}
			return res
		}
		if cnt > 1 {
			return ResolveResult{MissReason: "ambiguous_vault"}
		}
	}

	// Resolve title/ID against complete Step-2 listSource first so a duplicate item that
	// failed Step-3 cannot silently disappear and cause us to return the wrong item.
	var matches []ItemMeta
	for _, it := range idx.listSource() {
		if p.vault != "" && !MatchesVault(it, p.vault) {
			continue
		}
		if it.ID == target || strings.EqualFold(it.Title, target) {
			matches = append(matches, it)
		}
	}
	if len(matches) == 0 {
		hint := target
		if p.vault != "" {
			hint = fmt.Sprintf("%s (%s)", target, p.vault)
		}
		res := ResolveResult{
			MissReason: "item_not_found",
			Summary:    "op item get",
			TargetHint: hint,
		}
		if idx.isScopeAuthoritativeForLookup(p.vault) {
			res.AuthoritativeMiss = true
			suggestions := suggestSimilarItems(idx.listSource(), target, p.vault, 3)
			res.DenyMessage = buildItemNotFoundDenyMessage(target, p.vault, suggestions)
		}
		return res
	}
	if len(matches) > 1 {
		return ResolveResult{MissReason: "ambiguous_item"}
	}

	plain, err := decrypt(matches[0].ID)
	if err != nil || len(plain) == 0 {
		return ResolveResult{MissReason: "item_not_in_snapshot"}
	}
	defer zeroSlice(plain)

	if len(p.fields) == 0 && p.format == "json" {
		out := append(append([]byte(nil), bytes.TrimSpace(plain)...), '\n')
		return ResolveResult{Matched: true, Output: out, Summary: "op item get", TargetHint: formatItemHint(matches[0])}
	}

	// Human-readable bare `op item get <target>` (no --format json, no --fields):
	// prevents unattended agents that omit --format json from triggering Touch ID!
	if len(p.fields) == 0 {
		var full opFullItem
		if err := json.Unmarshal(plain, &full); err != nil {
			return ResolveResult{}
		}
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 8, 2, ' ', 0)
		fmt.Fprintf(tw, "ID:\t%s\n", matches[0].ID)
		fmt.Fprintf(tw, "Title:\t%s\n", matches[0].Title)
		fmt.Fprintf(tw, "Vault:\t%s (%s)\n", matches[0].VaultName, matches[0].VaultID)
		fmt.Fprintf(tw, "Category:\t%s\n", matches[0].Category)
		if len(matches[0].Tags) > 0 {
			fmt.Fprintf(tw, "Tags:\t%s\n", strings.Join(matches[0].Tags, ", "))
		}
		if len(full.Fields) > 0 {
			fmt.Fprintln(tw, "Fields:")
			for _, f := range full.Fields {
				if strings.EqualFold(f.Type, "OTP") {
					fmt.Fprintf(tw, "  %s:\t[use 'op item get %s --otp' for live OTP]\n", f.Label, matches[0].ID)
					continue
				}
				if f.Value == "" {
					continue
				}
				val := f.Value
				if isConcealedFieldType(f.Type) && !p.reveal {
					val = fmt.Sprintf("[use 'op item get %s --reveal' to reveal]", matches[0].ID)
				}
				lbl := f.Label
				if lbl == "" {
					lbl = f.ID
				}
				if f.Section != nil && f.Section.Label != "" {
					lbl = f.Section.Label + "." + lbl
				}
				fmt.Fprintf(tw, "  %s:\t%s\n", lbl, val)
			}
		}
		_ = tw.Flush()
		return ResolveResult{Matched: true, Output: buf.Bytes(), Summary: "op item get", TargetHint: formatItemHint(matches[0])}
	}

	// Handle `--fields ...` (supports repeated `--fields` flags)
	var full opFullItem
	if err := json.Unmarshal(plain, &full); err != nil {
		return ResolveResult{}
	}
	specs := p.fields
	if len(specs) == 0 {
		return ResolveResult{}
	}
	matchedFields, supported, found := selectFields(&full, specs)
	if !supported {
		return ResolveResult{}
	}
	if !found || len(matchedFields) == 0 {
		if hasOTPFieldSpec(specs) {
			return ResolveResult{}
		}
		return ResolveResult{
			MissReason:        "field_not_found",
			AuthoritativeMiss: true,
			Summary:           "op item get",
			TargetHint:        formatItemHint(matches[0]),
			DenyMessage:       buildFieldNotFoundDenyMessage(strings.Join(specs, ","), matches[0]),
		}
	}
	for _, mf := range matchedFields {
		if strings.EqualFold(mf.Type, "OTP") {
			return ResolveResult{}
		}
	}

	if p.format == "json" {
		var b []byte
		if len(specs) == 1 && len(matchedFields) == 1 {
			b, err = json.Marshal(matchedFields[0].raw)
		} else {
			raws := make([]json.RawMessage, 0, len(matchedFields))
			for _, mf := range matchedFields {
				raws = append(raws, mf.raw)
			}
			b, err = json.Marshal(raws)
		}
		if err != nil {
			return ResolveResult{}
		}
		b = append(b, '\n')
		return ResolveResult{Matched: true, Output: b, Summary: "op item get", TargetHint: formatItemHint(matches[0])}
	}

	// Plain text / CSV output for `--fields`
	vals := make([]string, 0, len(matchedFields))
	for _, mf := range matchedFields {
		if isConcealedFieldType(mf.Type) && !p.reveal {
			vals = append(vals, fmt.Sprintf("[use 'op item get %s --reveal' to reveal]", matches[0].ID))
		} else {
			vals = append(vals, mf.Value)
		}
	}
	if len(vals) == 1 {
		return ResolveResult{
			Matched:    true,
			Output:     []byte(vals[0] + "\n"),
			Summary:    "op item get",
			TargetHint: formatItemHint(matches[0]),
		}
	}
	var csvBuf bytes.Buffer
	w := csv.NewWriter(&csvBuf)
	_ = w.Write(vals)
	w.Flush()
	return ResolveResult{
		Matched:    true,
		Output:     csvBuf.Bytes(),
		Summary:    "op item get",
		TargetHint: formatItemHint(matches[0]),
	}
}

func (idx *IndexState) resolveRead(p parsedCmd, decrypt DecryptItemFunc) ResolveResult {
	if len(p.targets) != 1 || decrypt == nil {
		return ResolveResult{}
	}
	ref := p.targets[0]
	if !strings.HasPrefix(ref, "op://") {
		return ResolveResult{}
	}
	// Any query string (e.g. ?attribute=otp, ?ssh-format=openssh) falls back to real op for 100% accuracy.
	if strings.Contains(ref, "?") {
		return ResolveResult{}
	}

	rawPath := strings.TrimPrefix(ref, "op://")
	rawParts := strings.Split(rawPath, "/")
	if len(rawParts) != 3 && len(rawParts) != 4 {
		return ResolveResult{}
	}
	parts := make([]string, len(rawParts))
	for i, seg := range rawParts {
		dec, err := url.PathUnescape(seg)
		if err != nil {
			dec = seg
		}
		parts[i] = dec
	}

	vaultRef := parts[0]
	itemRef := parts[1]
	sectionRef := ""
	fieldRef := parts[2]
	if len(parts) == 4 {
		sectionRef = parts[2]
		fieldRef = parts[3]
	}
	if strings.TrimSpace(vaultRef) == "" || strings.TrimSpace(itemRef) == "" || strings.TrimSpace(fieldRef) == "" {
		return ResolveResult{}
	}
	if len(parts) == 4 && strings.TrimSpace(sectionRef) == "" {
		return ResolveResult{}
	}

	if idx.VaultFilter == "" && len(idx.Vaults) > 0 {
		cnt := idx.MatchingVaultCount(vaultRef)
		if cnt == 0 {
			res := ResolveResult{
				MissReason: "unknown_vault",
				Summary:    "op read",
				TargetHint: ref,
			}
			if !idx.Incomplete {
				res.AuthoritativeMiss = true
				res.DenyMessage = buildUnknownVaultDenyMessage(vaultRef, idx.Vaults)
			}
			return res
		}
		if cnt > 1 {
			return ResolveResult{MissReason: "ambiguous_vault"}
		}
	}

	var matches []ItemMeta
	for _, it := range idx.listSource() {
		if !MatchesVault(it, vaultRef) {
			continue
		}
		if it.ID == itemRef || strings.EqualFold(it.Title, itemRef) {
			matches = append(matches, it)
		}
	}
	if len(matches) == 0 {
		res := ResolveResult{
			MissReason: "item_not_found",
			Summary:    "op read",
			TargetHint: ref,
		}
		if idx.isScopeAuthoritativeForLookup(vaultRef) {
			res.AuthoritativeMiss = true
			suggestions := suggestSimilarItems(idx.listSource(), itemRef, vaultRef, 3)
			res.DenyMessage = buildItemNotFoundDenyMessage(itemRef, vaultRef, suggestions)
		}
		return res
	}
	if len(matches) > 1 {
		return ResolveResult{MissReason: "ambiguous_item"}
	}

	plain, err := decrypt(matches[0].ID)
	if err != nil || len(plain) == 0 {
		return ResolveResult{MissReason: "item_not_in_snapshot"}
	}
	defer zeroSlice(plain)

	var full opFullItem
	if err := json.Unmarshal(plain, &full); err != nil {
		return ResolveResult{}
	}

	var matched []*opField
	for i := range full.Fields {
		f := &full.Fields[i]
		if f.Reference != "" && strings.EqualFold(f.Reference, ref) {
			matched = append(matched, f)
			continue
		}
		if sectionRef != "" {
			if f.Section == nil {
				continue
			}
			if !strings.EqualFold(f.Section.Label, sectionRef) && f.Section.ID != sectionRef {
				continue
			}
		} else if f.Section != nil && f.Section.Label != "" {
			// In 1Password, 3-part op://vault/item/field still matches fields without section first,
			// and may match sectioned fields if unique. Keep track below.
		}
		if fieldMatchesName(f, fieldRef) {
			if sectionRef != "" || f.Section == nil || f.Section.Label == "" {
				matched = append(matched, f)
			}
		}
	}
	// Fallback: if 3-part reference didn't match a top-level field, check all fields regardless of section.
	if len(matched) == 0 && sectionRef == "" {
		for i := range full.Fields {
			f := &full.Fields[i]
			if fieldMatchesName(f, fieldRef) {
				matched = append(matched, f)
			}
		}
	}
	if len(matched) == 0 {
		if isOTPFieldRef(fieldRef) {
			return ResolveResult{}
		}
		fieldLabel := fieldRef
		if sectionRef != "" {
			fieldLabel = sectionRef + "/" + fieldRef
		}
		return ResolveResult{
			MissReason:        "field_not_found",
			AuthoritativeMiss: true,
			Summary:           "op read",
			TargetHint:        fmt.Sprintf("%s / %s", formatItemHint(matches[0]), fieldLabel),
			DenyMessage:       buildFieldNotFoundDenyMessage(fieldLabel, matches[0]),
		}
	}
	if len(matched) > 1 {
		return ResolveResult{MissReason: "ambiguous_field"}
	}
	if strings.EqualFold(matched[0].Type, "OTP") {
		return ResolveResult{}
	}

	out := matched[0].Value
	if !p.noNewline {
		out += "\n"
	}
	readableHint := fmt.Sprintf("%s / %s", formatItemHint(matches[0]), matched[0].Label)
	return ResolveResult{
		Matched:    true,
		Output:     []byte(out),
		Summary:    "op read",
		TargetHint: readableHint,
	}
}

func formatItemHint(m ItemMeta) string {
	if m.VaultName != "" {
		return fmt.Sprintf("%s (%s)", m.Title, m.VaultName)
	}
	return m.Title
}

type opSection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type opField struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Purpose   string          `json:"purpose"`
	Label     string          `json:"label"`
	Value     string          `json:"value"`
	Reference string          `json:"reference"`
	Section   *opSection      `json:"section,omitempty"`
	raw       json.RawMessage `json:"-"`
}

type opFullItem struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Fields []opField `json:"-"`
}

func (item *opFullItem) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID     string            `json:"id"`
		Title  string            `json:"title"`
		Fields []json.RawMessage `json:"fields"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	item.ID = raw.ID
	item.Title = raw.Title
	item.Fields = make([]opField, 0, len(raw.Fields))
	for _, rf := range raw.Fields {
		var f opField
		if err := json.Unmarshal(rf, &f); err == nil {
			f.raw = rf
			item.Fields = append(item.Fields, f)
		}
	}
	return nil
}

func isConcealedFieldType(t string) bool {
	return strings.EqualFold(t, "CONCEALED") || strings.EqualFold(t, "SSHKEY")
}

// SameVaultRef reports whether two vault identifiers (name or ID) refer to the same vault.
func (idx *IndexState) SameVaultRef(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	idA, idB := "", ""
	for _, v := range idx.Vaults {
		if v.ID == a || strings.EqualFold(v.Name, a) {
			idA = v.ID
		}
		if v.ID == b || strings.EqualFold(v.Name, b) {
			idB = v.ID
		}
	}
	return idA != "" && idA == idB
}

func fieldMatchesName(f *opField, target string) bool {
	if strings.TrimSpace(target) == "" {
		return false
	}
	if strings.EqualFold(f.Label, target) || strings.EqualFold(f.ID, target) {
		return true
	}
	if f.Purpose != "" && strings.EqualFold(f.Purpose, target) {
		return true
	}
	if strings.EqualFold(target, "notes") && (strings.EqualFold(f.ID, "notesPlain") || strings.EqualFold(f.Purpose, "NOTES")) {
		return true
	}
	return false
}

func splitFieldSpecs(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func selectFields(item *opFullItem, specs []string) ([]opField, bool, bool) {
	// Validate every spec's selector syntax up front so a missing earlier spec never masks
	// an unsupported later spec (e.g. `label=missing,purpose=PASSWORD`).
	for _, spec := range specs {
		if k, _, hasEq := strings.Cut(spec, "="); hasEq {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "label", "id", "type":
			default:
				return nil, false, false
			}
		}
	}

	var out []opField
	for _, spec := range specs {
		var matched []opField
		if k, v, hasEq := strings.Cut(spec, "="); hasEq {
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			switch k {
			case "label":
				for _, f := range item.Fields {
					if strings.EqualFold(f.Label, v) {
						matched = append(matched, f)
					}
				}
			case "id":
				for _, f := range item.Fields {
					if strings.EqualFold(f.ID, v) {
						matched = append(matched, f)
					}
				}
			case "type":
				for _, f := range item.Fields {
					if strings.EqualFold(f.Type, v) {
						matched = append(matched, f)
					}
				}
			default:
				return nil, false, false
			}
		} else {
			// Supports `section.field` or bare `label`/`id` (including dotted top-level field names like `api.key`).
			if sec, fld, hasDot := strings.Cut(spec, "."); hasDot {
				if strings.TrimSpace(sec) != "" && strings.TrimSpace(fld) != "" {
					for _, f := range item.Fields {
						if f.Section != nil && (strings.EqualFold(f.Section.Label, sec) || f.Section.ID == sec) && fieldMatchesName(&f, fld) {
							matched = append(matched, f)
						}
					}
				}
				if len(matched) == 0 {
					for _, f := range item.Fields {
						if (f.Section == nil || f.Section.Label == "") && fieldMatchesName(&f, spec) {
							matched = append(matched, f)
						}
					}
				}
			} else {
				for _, f := range item.Fields {
					if fieldMatchesName(&f, spec) {
						matched = append(matched, f)
					}
				}
			}
		}
		if len(matched) == 0 {
			return nil, true, false
		}
		out = append(out, matched...)
	}
	return out, true, true
}

func (idx *IndexState) isScopeAuthoritativeForLookup(vaultRef string) bool {
	if idx == nil || idx.Incomplete || len(idx.TagsFilter) > 0 {
		return false
	}
	if idx.VaultFilter != "" {
		if vaultRef == "" || !idx.SameVaultRef(vaultRef, idx.VaultFilter) {
			return false
		}
	}
	for _, ms := range idx.MissingScopes {
		vaultIntersects := (ms.VaultID == "" && ms.VaultName == "") || vaultRef == "" ||
			(ms.VaultID != "" && (ms.VaultID == vaultRef || idx.SameVaultRef(ms.VaultID, vaultRef))) ||
			(ms.VaultName != "" && (strings.EqualFold(ms.VaultName, vaultRef) || idx.SameVaultRef(ms.VaultName, vaultRef)))
		if vaultIntersects {
			return false
		}
	}
	return true
}

func isOTPFieldRef(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "otp" || n == "totp" || n == "one-time password" || n == "onetimepassword" || strings.Contains(n, "one-time")
}

func hasOTPFieldSpec(specs []string) bool {
	for _, spec := range specs {
		s := strings.TrimSpace(spec)
		if _, v, hasEq := strings.Cut(s, "="); hasEq {
			s = strings.TrimSpace(v)
		} else if _, fld, hasDot := strings.Cut(s, "."); hasDot && strings.TrimSpace(fld) != "" {
			if isOTPFieldRef(fld) {
				return true
			}
		}
		if isOTPFieldRef(s) {
			return true
		}
	}
	return false
}

func formatAvailableVaults(vaults []Vault) string {
	seen := make(map[string]struct{}, len(vaults))
	names := make([]string, 0, len(vaults))
	for _, v := range vaults {
		name := strings.TrimSpace(v.Name)
		if name == "" {
			name = v.ID
		}
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		names = append(names, name)
	}
	sort.Strings(names)
	const maxDisplay = 10
	if len(names) > maxDisplay {
		return fmt.Sprintf("%s (+%d more)", strings.Join(names[:maxDisplay], ", "), len(names)-maxDisplay)
	}
	return strings.Join(names, ", ")
}

func buildUnknownVaultDenyMessage(vaultRef string, vaults []Vault) string {
	avail := formatAvailableVaults(vaults)
	if avail != "" {
		return fmt.Sprintf("[ERROR] 1password-cli-cache: vault %q not found in active pre-auth snapshot (available vaults: %s). Use an existing vault, run 'op vault list', or pass OP_NO_CACHE=1 to query 1Password directly.", vaultRef, avail)
	}
	return fmt.Sprintf("[ERROR] 1password-cli-cache: vault %q not found in active pre-auth snapshot. Run 'op vault list', or pass OP_NO_CACHE=1 to query 1Password directly.", vaultRef)
}

func buildItemNotFoundDenyMessage(target, vaultRef string, suggestions []ItemMeta) string {
	scopeDesc := ""
	if strings.TrimSpace(vaultRef) != "" {
		scopeDesc = fmt.Sprintf(" in vault %q", vaultRef)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[ERROR] 1password-cli-cache: item %q not found%s in active pre-auth snapshot.", target, scopeDesc)
	if len(suggestions) > 0 {
		quoted := make([]string, 0, len(suggestions))
		for _, s := range suggestions {
			if vaultRef == "" && s.VaultName != "" {
				quoted = append(quoted, fmt.Sprintf("%q (%s)", s.Title, s.VaultName))
			} else {
				quoted = append(quoted, fmt.Sprintf("%q", s.Title))
			}
		}
		fmt.Fprintf(&sb, " Did you mean: %s?", strings.Join(quoted, ", "))
	}
	sb.WriteString(" Run 'op item list' to find the exact title/ID, or pass OP_NO_CACHE=1 to query 1Password directly (for newly added items or excluded sensitive categories).")
	return sb.String()
}

func buildFieldNotFoundDenyMessage(fieldRef string, item ItemMeta) string {
	return fmt.Sprintf("[ERROR] 1password-cli-cache: field %q not found on cached item %q (%s). Run 'op item get %s' to inspect its fields, or pass OP_NO_CACHE=1 to query 1Password directly.", fieldRef, item.Title, item.ID, item.ID)
}

func normalizeForFuzzy(s string) string {
	var b strings.Builder
	lastSpace := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func levenshteinRunes(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	prev := make([]int, len(a)+1)
	curr := make([]int, len(a)+1)
	for i := range prev {
		prev[i] = i
	}
	for j := 1; j <= len(b); j++ {
		curr[0] = j
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[i] + 1
			ins := curr[i-1] + 1
			sub := prev[i-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[i] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(a)]
}

func fuzzyTitleScore(normTarget string, targetTokens []string, normTitle string) float64 {
	if normTarget == "" || normTitle == "" {
		return 0
	}
	if normTarget == normTitle {
		return 1.0
	}
	score := 0.0
	if strings.Contains(normTitle, normTarget) || strings.Contains(normTarget, normTitle) {
		minLen := len([]rune(normTarget))
		maxLen := len([]rune(normTitle))
		if minLen > maxLen {
			minLen, maxLen = maxLen, minLen
		}
		if maxLen > 0 {
			score = 0.72 + 0.25*(float64(minLen)/float64(maxLen))
		}
	}
	titleTokens := strings.Fields(normTitle)
	if len(targetTokens) > 0 && len(titleTokens) > 0 {
		tSet := make(map[string]struct{}, len(titleTokens))
		for _, tok := range titleTokens {
			tSet[tok] = struct{}{}
		}
		overlap := 0
		for _, tok := range targetTokens {
			if _, ok := tSet[tok]; ok {
				overlap++
			}
		}
		union := len(targetTokens) + len(tSet) - overlap
		if union > 0 {
			jaccard := float64(overlap) / float64(union)
			if jaccard > score {
				score = jaccard
			}
		}
	}
	tr := []rune(normTarget)
	cr := []rune(normTitle)
	maxLen := len(tr)
	if len(cr) > maxLen {
		maxLen = len(cr)
	}
	if maxLen > 0 && maxLen <= 128 {
		dist := levenshteinRunes(tr, cr)
		sim := 1.0 - float64(dist)/float64(maxLen)
		if sim > score {
			score = sim
		}
	}
	return score
}

// suggestSimilarItems returns up to max non-sensitive item metadata candidates whose titles
// closely match target (e.g. missing punctuation like "HGJ LDAP blue.bot" -> "HGJ LDAP · blue.bot").
func suggestSimilarItems(items []ItemMeta, target, vaultRef string, max int) []ItemMeta {
	if max <= 0 || len(items) == 0 {
		return nil
	}
	normTarget := normalizeForFuzzy(target)
	if len([]rune(normTarget)) < 2 {
		return nil
	}
	targetTokens := strings.Fields(normTarget)

	type scored struct {
		item  ItemMeta
		score float64
	}
	seen := make(map[string]struct{}, len(items))
	cands := make([]scored, 0, 8)
	for _, it := range items {
		if vaultRef != "" && !MatchesVault(it, vaultRef) {
			continue
		}
		if strings.TrimSpace(it.Title) == "" {
			continue
		}
		normTitle := normalizeForFuzzy(it.Title)
		sc := fuzzyTitleScore(normTarget, targetTokens, normTitle)
		if sc < 0.55 {
			continue
		}
		dedupKey := strings.ToLower(it.VaultID + "\x00" + it.Title)
		if _, ok := seen[dedupKey]; ok {
			continue
		}
		seen[dedupKey] = struct{}{}
		cands = append(cands, scored{item: it, score: sc})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return strings.ToLower(cands[i].item.Title) < strings.ToLower(cands[j].item.Title)
	})
	if len(cands) > max {
		cands = cands[:max]
	}
	out := make([]ItemMeta, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.item)
	}
	return out
}

func (idx *IndexState) hasCategory(cat string) bool {
	nc := normalizeCategory(cat)
	for _, c := range idx.Categories {
		if normalizeCategory(c) == nc {
			return true
		}
	}
	return false
}

// MatchesVault reports whether it belongs to the specified vault ID or name.
func MatchesVault(it ItemMeta, vault string) bool {
	return it.VaultID == vault || strings.EqualFold(it.VaultName, vault)
}

// MatchesAnyCategory reports whether itemCat matches any category in cats (case/delimiter insensitive).
func MatchesAnyCategory(itemCat string, cats []string) bool {
	nc := normalizeCategory(itemCat)
	for _, c := range cats {
		if normalizeCategory(c) == nc {
			return true
		}
	}
	return false
}

// MatchesAnyTag reports whether itemTags satisfies any tag in wanted using 1Password's nested tag rule.
func MatchesAnyTag(itemTags []string, wanted []string) bool {
	for _, w := range wanted {
		wl := strings.ToLower(strings.TrimSpace(w))
		if wl == "" {
			continue
		}
		for _, t := range itemTags {
			tl := strings.ToLower(strings.TrimSpace(t))
			// 1Password nested tag rule: `--tags dev` matches `dev` and `dev/prod`.
			if tl == wl || strings.HasPrefix(tl, wl+"/") {
				return true
			}
		}
	}
	return false
}

func tagsSubset(requested []string, snapTags []string) bool {
	for _, r := range requested {
		rl := strings.ToLower(strings.TrimSpace(r))
		found := false
		for _, st := range snapTags {
			stl := strings.ToLower(strings.TrimSpace(st))
			if rl == stl || strings.HasPrefix(rl, stl+"/") {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func zeroSlice(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
