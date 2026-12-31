package classify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Action describes how the wrapper should handle a given op invocation.
type Action int

const (
	// ActionPassthrough invokes the real op binary directly via exec (zero overhead).
	ActionPassthrough Action = iota
	// ActionCacheable checks/populates the in-memory cache for read-only stdout commands.
	ActionCacheable
	// ActionMutate runs the real op binary and invalidates the in-memory cache.
	ActionMutate
)

func (a Action) String() string {
	switch a {
	case ActionCacheable:
		return "cacheable"
	case ActionMutate:
		return "mutate"
	default:
		return "passthrough"
	}
}

// Decision captures the classification outcome and non-sensitive command label.
type Decision struct {
	Action       Action
	CmdKey       string // e.g. "item get", "item list", "read", "whoami", or "" for unknown
	IsList       bool   // true for list/whoami queries that should use the shorter list TTL
	Summary      string // strictly non-sensitive command label (never secrets or unknown flag args)
	TargetHint   string // non-sensitive identifier (item name/ID or op:// ref, never secret value)
	MutateKind   string // "item_create", "item_edit", "item_delete", "item_move", or "full"
	MutateTarget string // non-sensitive item ID or title for single-item mutations
	MutateVault  string // optional --vault value for single-item mutations
	BypassCache  bool   // true when cache was explicitly bypassed (OP_NO_CACHE=1 / --cache=false / OP_DEBUG=1), including on mutations to suppress write-through
	BypassTarget string // non-sensitive item ID/title extracted from bypassed read/item get
	BypassVault  string // optional vault extracted from bypassed read/item get
}

type flagKind int

const (
	flagBool flagKind = iota + 1
	flagValue
)

// globalSafeFlags are official op 2.44.0 global flags safe to include in cached reads.
var globalSafeFlags = map[string]flagKind{
	"--account":        flagValue,
	"--config":         flagValue,
	"--encoding":       flagValue,
	"--format":         flagValue,
	"--session":        flagValue,
	"--cache":          flagBool,
	"--iso-timestamps": flagBool,
	"--no-color":       flagBool,
}

// commandSafeFlags enumerates the exact safe read-only flags for each cacheable command.
// Any flag outside globalSafeFlags ∪ commandSafeFlags forces ActionPassthrough.
var commandSafeFlags = map[string]map[string]flagKind{
	"read": {
		"-n":           flagBool,
		"--no-newline": flagBool,
		"-f":           flagBool,
		"--force":      flagBool,
	},
	"item get": {
		"--fields":          flagValue,
		"--vault":           flagValue,
		"--include-archive": flagBool,
		"--reveal":          flagBool,
	},
	"item list": {
		"--categories":      flagValue,
		"--tags":            flagValue,
		"--vault":           flagValue,
		"--favorite":        flagBool,
		"--include-archive": flagBool,
		"--long":            flagBool,
	},
	"vault list": {
		"--group":      flagValue,
		"--permission": flagValue,
		"--user":       flagValue,
	},
	"vault get": {},
	"user list": {"--group": flagValue, "--vault": flagValue},
	"user get": {
		"--me":          flagBool,
		"--public-key":  flagBool,
		"--fingerprint": flagBool,
	},
	"group list":   {"--user": flagValue, "--vault": flagValue},
	"group get":    {},
	"account list": {},
	"account get":  {},
	"whoami":       {},
}

// ExcludedSensitiveCategories are high-sensitivity financial/identity categories
// that must never be cached on-demand OR pre-authorized into memory.
var ExcludedSensitiveCategories = []string{
	"Credit Card",
	"Bank Account",
	"Driver License",
	"Passport",
	"Social Security Number",
	"Identity",
}

// IsExcludedCategory reports whether a category string matches any excluded sensitive category.
func IsExcludedCategory(cat string) bool {
	nc := normalizeCategoryName(cat)
	if nc == "" {
		return false
	}
	for _, ex := range ExcludedSensitiveCategories {
		if normalizeCategoryName(ex) == nc {
			return true
		}
	}
	return false
}

func normalizeCategoryName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	return strings.Join(strings.Fields(s), " ")
}

// managementCommands are top-level nouns whose unknown future subcommands might mutate vault state.
var managementCommands = map[string]bool{
	"account":         true,
	"connect":         true,
	"document":        true,
	"environment":     true,
	"events-api":      true,
	"group":           true,
	"item":            true,
	"plugin":          true,
	"provisioning":    true,
	"service-account": true,
	"user":            true,
	"vault":           true,
}

// explicitReadOnlyPassthrough are two-word management commands that are non-mutating
// and must pass straight through via exec without clearing cache.
var explicitReadOnlyPassthrough = map[string]bool{
	"plugin run":                true,
	"plugin inspect":            true,
	"plugin list":               true,
	"service-account ratelimit": true,
	"document get":              true,
	"document list":             true,
	"item template":             true,
	"item share":                true,
	"environment read":          true,
	"environment list":          true,
	"environment get":           true,
}

var knownReadOnlySubcommands = map[string]bool{
	"get":       true,
	"list":      true,
	"ls":        true,
	"help":      true,
	"template":  true,
	"inspect":   true,
	"details":   true,
	"ratelimit": true,
}

var mutatingTopLevel = map[string]bool{
	"signin":  true,
	"signout": true,
	"update":  true,
}

var mutatingSubcommands = map[string]bool{
	"create":     true,
	"edit":       true,
	"delete":     true,
	"move":       true,
	"share":      true,
	"add":        true,
	"forget":     true,
	"archive":    true,
	"unarchive":  true,
	"confirm":    true,
	"suspend":    true,
	"reactivate": true,
	"grant":      true,
	"revoke":     true,
	"put":        true,
	"update":     true,
	"rename":     true,
	"append":     true,
	"init":       true,
	"clear":      true,
	"configure":  true,
	"provision":  true,
}

// Analyze inspects args and env and returns a full Decision.
func Analyze(args []string, env []string) Decision {
	if len(args) == 0 {
		return Decision{Action: ActionPassthrough, Summary: "op"}
	}

	// Help and version flags never mutate state and always pass through.
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "-h" || arg == "--help" || arg == "-v" || arg == "--version" {
			return Decision{Action: ActionPassthrough, Summary: "op"}
		}
	}

	// Track whether caching is bypassed for read commands (NOTE: bypass flags do NOT
	// prevent mutating commands from invalidating the cache!).
	bypassCache := envBoolTrue(env, "OP_NO_CACHE") ||
		envBoolTrue(env, "OP_CACHE_DISABLE") ||
		envBoolFalse(env, "OP_CACHE") ||
		envBoolTrue(env, "OP_DEBUG")

	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--debug" || (strings.HasPrefix(arg, "--debug=") && isTruthyFlagVal(strings.TrimPrefix(arg, "--debug="))) {
			bypassCache = true
			continue
		}
		if strings.HasPrefix(arg, "--cache=") {
			val := strings.TrimPrefix(arg, "--cache=")
			if b, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(val))); err == nil && !b {
				bypassCache = true
			}
		}
	}

	// First pass: locate the top-level command by skipping only known global flags.
	cmdIdx := -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return Decision{Action: ActionPassthrough, Summary: "op"}
		}
		if strings.HasPrefix(arg, "-") {
			name, hasEq := splitFlagName(arg)
			kind, ok := globalSafeFlags[name]
			if !ok {
				// Unknown flag before command (e.g. --debug or future flag):
				// if it's --debug, skip it so we can still detect mutating commands;
				// otherwise pass through safely.
				if name == "--debug" {
					continue
				}
				return Decision{Action: ActionPassthrough, Summary: "op"}
			}
			if kind == flagValue && !hasEq {
				i++
			}
			continue
		}
		cmdIdx = i
		break
	}
	if cmdIdx < 0 {
		return Decision{Action: ActionPassthrough, Summary: "op"}
	}

	cmd := args[cmdIdx]
	if cmd == "help" || cmd == "completion" {
		return Decision{Action: ActionPassthrough, Summary: "op " + cmd}
	}
	if mutatingTopLevel[cmd] {
		return Decision{Action: ActionMutate, CmdKey: cmd, Summary: "op " + cmd, MutateKind: "full", BypassCache: bypassCache}
	}

	var cmdKey string
	var restStart int
	if cmd == "read" || cmd == "whoami" {
		cmdKey = cmd
		restStart = cmdIdx + 1
	} else if managementCommands[cmd] {
		subIdx := -1
		for i := cmdIdx + 1; i < len(args); i++ {
			arg := args[i]
			if arg == "--" {
				return Decision{Action: ActionPassthrough, Summary: "op " + cmd}
			}
			if strings.HasPrefix(arg, "-") {
				name, hasEq := splitFlagName(arg)
				if name == "--debug" {
					continue
				}
				kind, ok := globalSafeFlags[name]
				if !ok {
					return Decision{Action: ActionPassthrough, Summary: "op " + cmd}
				}
				if kind == flagValue && !hasEq {
					i++
				}
				continue
			}
			subIdx = i
			break
		}
		if subIdx < 0 {
			return Decision{Action: ActionPassthrough, Summary: "op " + cmd}
		}

		sub := args[subIdx]
		switch sub {
		case "ls":
			sub = "list"
		case "rm", "remove":
			sub = "delete"
		case "mv":
			sub = "move"
		}
		pair := cmd + " " + sub

		if explicitReadOnlyPassthrough[pair] {
			return Decision{Action: ActionPassthrough, CmdKey: pair, Summary: "op " + pair}
		}
		if mutatingSubcommands[sub] {
			kind, target, vault, dryRun := parseItemMutation(pair, args[subIdx+1:], env)
			if dryRun {
				return Decision{Action: ActionPassthrough, CmdKey: pair, Summary: "op " + pair}
			}
			return Decision{
				Action:       ActionMutate,
				CmdKey:       pair,
				Summary:      "op " + pair,
				MutateKind:   kind,
				MutateTarget: target,
				MutateVault:  vault,
				BypassCache:  bypassCache,
			}
		}
		if !knownReadOnlySubcommands[sub] {
			// Handle known 3-word read-only commands in op 2.44.0 / 2.45-beta (e.g. `op vault user list`,
			// `op vault group list`, `op group user list`, `op connect server list`, `op connect token list`,
			// `op environment secret get`, `op environment secret list`)
			// so they pass through without wiping an active cache/snapshot.
			if isNestedReadOnlyThreeWord(cmd, sub, args[subIdx+1:]) {
				return Decision{Action: ActionPassthrough, CmdKey: pair, Summary: "op " + pair}
			}
			// Unknown future subcommand under a management noun (except `plugin`, where
			// subcommands are mostly interactive wrappers): execute via real op & clear cache.
			if cmd == "plugin" {
				return Decision{Action: ActionPassthrough, CmdKey: pair, Summary: "op " + pair}
			}
			return Decision{Action: ActionMutate, CmdKey: pair, Summary: "op " + pair, MutateKind: "full", BypassCache: bypassCache}
		}
		cmdKey = pair
		restStart = subIdx + 1
	} else {
		return Decision{Action: ActionPassthrough, Summary: "op"}
	}

	// Now that mutating commands have already been handled above, apply read bypass.
	// Extract non-sensitive target/vault on bypassed `read`/`item get` so the wrapper can
	// evict stale cached entries after a forced bypass read succeeds.
	if bypassCache {
		bt, bv := parseBypassReadTarget(cmdKey, args[restStart:], env)
		return Decision{
			Action:       ActionPassthrough,
			CmdKey:       cmdKey,
			Summary:      "op " + cmdKey,
			BypassCache:  true,
			BypassTarget: bt,
			BypassVault:  bv,
		}
	}

	allowedFlags, isCacheableCmd := commandSafeFlags[cmdKey]
	if !isCacheableCmd {
		return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
	}

	// Second pass: strictly validate every remaining flag against globalSafeFlags ∪ allowedFlags.
	var targets []string
	var afterDoubleDash bool
	var hasMeFlag bool
	var vaultFlag string
	for i := restStart; i < len(args); i++ {
		arg := args[i]
		if afterDoubleDash {
			targets = append(targets, arg)
			continue
		}
		if arg == "--" {
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			// Handle combined short flags like `-nf` on commands with single-letter bool flags.
			if !strings.HasPrefix(arg, "--") && len(arg) > 2 && !strings.Contains(arg, "=") {
				allShortBool := true
				for _, ch := range arg[1:] {
					sf := "-" + string(ch)
					if allowedFlags[sf] != flagBool {
						allShortBool = false
						break
					}
				}
				if allShortBool {
					continue
				}
				return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
			}

			name, hasEq := splitFlagName(arg)
			kind, ok := allowedFlags[name]
			if !ok {
				kind, ok = globalSafeFlags[name]
			}
			if !ok {
				return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
			}
			if name == "--me" {
				hasMeFlag = true
			}
			if kind == flagValue {
				var val string
				if hasEq {
					_, val, _ = strings.Cut(arg, "=")
				} else {
					if i+1 >= len(args) {
						return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
					}
					i++
					val = args[i]
				}
				if name == "--vault" {
					vaultFlag = strings.TrimSpace(val)
				}
				if name == "--fields" && isOTPFieldValue(val) {
					return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
				}
				if name == "--categories" && cmdKey == "item list" {
					for _, c := range strings.Split(val, ",") {
						if IsExcludedCategory(c) {
							return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
						}
					}
				}
			}
			continue
		}
		targets = append(targets, arg)
	}

	switch cmdKey {
	case "read":
		if len(targets) != 1 || targets[0] == "-" || isOTPReference(targets[0]) {
			return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
		}
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: false, Summary: "op read", TargetHint: targets[0]}

	case "item get", "vault get", "group get":
		if len(targets) < 1 || targets[0] == "-" {
			return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
		}
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: false, Summary: "op " + cmdKey, TargetHint: targets[0]}

	case "user get":
		if !hasMeFlag && (len(targets) < 1 || targets[0] == "-") {
			return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
		}
		hint := ""
		if len(targets) >= 1 {
			hint = targets[0]
		} else if hasMeFlag {
			hint = "--me"
		}
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: false, Summary: "op " + cmdKey, TargetHint: hint}

	case "account get":
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: false, Summary: "op account get"}

	case "item list":
		hint := ""
		if vaultFlag != "" {
			hint = "vault: " + vaultFlag
		}
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: true, Summary: "op " + cmdKey, TargetHint: hint}

	case "vault list", "user list", "group list", "account list", "whoami":
		return Decision{Action: ActionCacheable, CmdKey: cmdKey, IsList: true, Summary: "op " + cmdKey}
	}

	return Decision{Action: ActionPassthrough, CmdKey: cmdKey, Summary: "op " + cmdKey}
}

// Classify is a convenience wrapper returning only the Action.
func Classify(args []string, env []string) Action {
	return Analyze(args, env).Action
}

// ContainsOTPOutput performs an output-side safety check before caching so that
// items containing live TOTP codes or otpauth seeds (even with custom field names
// or in bare human-readable `op item get` output) are never cached for hours.
func ContainsOTPOutput(cmdKey string, data []byte) bool {
	if cmdKey != "item get" && cmdKey != "read" {
		return false
	}
	if len(data) == 0 {
		return false
	}
	if bytes.Contains(data, []byte("otpauth://")) {
		return true
	}
	if cmdKey == "item get" {
		if bytes.Contains(data, []byte(`"type":"OTP"`)) ||
			bytes.Contains(data, []byte(`"type": "OTP"`)) ||
			bytes.Contains(data, []byte(`"totp":`)) {
			return true
		}
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) > 0 && trimmed[0] != '{' && trimmed[0] != '[' {
			// Human-readable output: check line labels for OTP/2FA fields.
			lower := strings.ToLower(string(trimmed))
			for _, kw := range []string{
				"one-time password:",
				"one-time:",
				"totp:",
				"otp:",
				"2fa:",
				"mfa:",
				"authenticator:",
				"验证码:",
				"验证码：",
				"动态码:",
				"动态码：",
			} {
				if strings.Contains(lower, kw) {
					return true
				}
			}
		}
	}
	return false
}

// ContainsExcludedCategoryOutput detects excluded financial/identity categories
// (Credit Card, Bank Account, Passport, Driver License, SSN, Identity) in `item get`
// or `item list` stdout so they are NEVER stored in on-demand RAM cache either.
func ContainsExcludedCategoryOutput(cmdKey string, data []byte) bool {
	if cmdKey != "item get" && cmdKey != "item list" {
		return false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		lower := strings.ToLower(string(trimmed))
		for _, token := range []string{
			`"credit_card"`, `"credit card"`,
			`"bank_account"`, `"bank account"`,
			`"driver_license"`, `"driver license"`,
			`"passport"`,
			`"social_security_number"`, `"social security number"`,
			`"identity"`,
		} {
			if strings.Contains(lower, `"category":`+token) || strings.Contains(lower, `"category": `+token) {
				return true
			}
		}
		return false
	}
	// Human-readable `op item get` line: `Category:  CREDIT_CARD` or `Category:  Credit Card`
	for _, line := range strings.Split(string(trimmed), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(l), "category:") {
			cat := strings.TrimSpace(l[len("category:"):])
			if IsExcludedCategory(cat) {
				return true
			}
		}
	}
	return false
}

func isTruthyFlagVal(v string) bool {
	b, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(v)))
	return err == nil && b
}

func isNestedReadOnlyThreeWord(cmd, sub string, rest []string) bool {
	validNested := (cmd == "vault" && (sub == "user" || sub == "group")) ||
		(cmd == "group" && sub == "user") ||
		(cmd == "connect" && (sub == "server" || sub == "token" || sub == "vault" || sub == "group")) ||
		(cmd == "environment" && sub == "secret")
	if !validNested {
		return false
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "-") {
			name, hasEq := splitFlagName(a)
			if name == "--debug" {
				continue
			}
			if kind, ok := globalSafeFlags[name]; ok {
				if kind == flagValue && !hasEq {
					i++
				}
				continue
			}
			if cmd == "environment" && sub == "secret" {
				if name == "--environment" {
					if !hasEq {
						i++
					}
					continue
				}
				if name == "--reveal" {
					continue
				}
			}
			// Unknown flag before the 3rd subcommand: if it has '=', it cannot swallow
			// the next token; otherwise return false conservatively so a flag value
			// like `--unknown list` can never mask a mutating subcommand.
			if !hasEq {
				return false
			}
			continue
		}
		return a == "list" || a == "ls" || a == "get"
	}
	return false
}

func splitFlagName(arg string) (name string, hasEq bool) {
	if idx := strings.IndexByte(arg, '='); idx >= 0 {
		return arg[:idx], true
	}
	return arg, false
}

// CacheKey builds a SHA-256 key incorporating argv, real op resolved binary path
// (auto-invalidating on Homebrew upgrades), and all relevant environment variables.
func CacheKey(args []string, env []string, realBinResolved string) string {
	h := sha256.New()
	h.Write([]byte("v2\x00"))
	h.Write([]byte("bin:"))
	h.Write([]byte(realBinResolved))
	h.Write([]byte{0})

	// Resolve relative `--config <path>` so different CWDs never collide.
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--config" && i+1 < len(args) {
			h.Write([]byte("arg:--config\x00"))
			h.Write([]byte("arg:"))
			h.Write([]byte(absOrRaw(args[i+1])))
			h.Write([]byte{0})
			i++
			continue
		}
		if strings.HasPrefix(a, "--config=") {
			val := strings.TrimPrefix(a, "--config=")
			h.Write([]byte("arg:--config="))
			h.Write([]byte(absOrRaw(val)))
			h.Write([]byte{0})
			continue
		}
		h.Write([]byte("arg:"))
		h.Write([]byte(a))
		h.Write([]byte{0})
	}

	var relevant []string
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "OP_") {
			if isWrapperEnvKey(k) {
				continue
			}
			relevant = append(relevant, kv)
			continue
		}
		switch k {
		case "HOME", "XDG_CONFIG_HOME", "TZ", "NO_COLOR", "CLICOLOR_FORCE":
			relevant = append(relevant, kv)
		}
	}
	sort.Strings(relevant)
	for _, kv := range relevant {
		h.Write([]byte("env:"))
		h.Write([]byte(kv))
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))
}

func absOrRaw(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func isWrapperEnvKey(k string) bool {
	switch k {
	case "OP_NO_CACHE", "OP_CACHE_DISABLE", "OP_CACHE_TTL", "OP_CACHE_SOCK",
		"OP_CACHE_DEBUG", "OP_CACHE_CONFIG", "OP_CACHE_INTERNAL_MODE", "OP_CACHE_ACTIVE",
		"OP_CACHE_ALLOW_MISS_FALLBACK", "OP_REAL_BIN":
		return true
	}
	return false
}

func isOTPReference(ref string) bool {
	decoded, err := url.QueryUnescape(ref)
	if err != nil {
		decoded = ref
	}
	lower := strings.ToLower(decoded)
	for _, kw := range []string{
		"attribute=otp",
		"/one-time password",
		"/one-time",
		"/totp",
		"/otp",
		"/2fa",
		"/mfa",
		"/authenticator",
		"验证码",
		"动态码",
		"一次性",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isOTPFieldValue(val string) bool {
	lower := strings.ToLower(val)
	for _, kw := range []string{
		"type=otp",
		"one-time",
		"totp",
		"2fa",
		"mfa",
		"authenticator",
		"验证码",
		"动态码",
		"一次性",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	for _, part := range strings.Split(lower, ",") {
		p := strings.TrimSpace(part)
		if p == "otp" || p == "label=otp" || p == "id=otp" {
			return true
		}
	}
	return false
}

func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):], true
		}
	}
	return "", false
}

func envBoolTrue(env []string, key string) bool {
	v, ok := envLookup(env, key)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func envBoolFalse(env []string, key string) bool {
	v, ok := envLookup(env, key)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// Summary returns a strictly non-sensitive short label for status/debug logging.
func Summary(args []string) string {
	return Analyze(args, nil).Summary
}

// Environ returns os.Environ().
func Environ() []string {
	return os.Environ()
}

var itemMutationValueFlags = map[string]bool{
	"--vault":             true,
	"--title":             true,
	"--tags":              true,
	"--url":               true,
	"--category":          true,
	"--template":          true,
	"--account":           true,
	"--config":            true,
	"--encoding":          true,
	"--format":            true,
	"--session":           true,
	"--emails":            true,
	"--expires-in":        true,
	"--current-vault":     true,
	"--destination-vault": true,
	"--file-name":         true,
}

var itemMutationBoolFlags = map[string]bool{
	"--favorite":          true,
	"--archive":           true,
	"--dry-run":           true,
	"--debug":             true,
	"--cache":             true,
	"--iso-timestamps":    true,
	"--no-color":          true,
	"--generate-password": true,
	"--reveal":            true,
	"--ssh-generate-key":  true,
	"--view-once":         true,
	"--share-link":        true,
}

func isItemEditFieldSpec(arg string) bool {
	if strings.Contains(arg, "=") {
		return true
	}
	// Official `op item edit` supports type-change and delete field specs without '=',
	// e.g. `section2.field5[delete]` or `field1[password]`.
	openIdx := strings.IndexByte(arg, '[')
	return openIdx > 0 && strings.HasSuffix(arg, "]")
}

// parseItemMutation classifies single-item mutations (`item create/edit/delete/move`) and
// document mutations (`document create/edit/delete`) so the daemon can perform surgical
// invalidation without wiping unrelated cached secrets or SSH keys.
// Never records field assignment arguments (anything containing '=' or '[...]').
func parseItemMutation(pair string, rest []string, env []string) (kind, target, vault string, dryRun bool) {
	switch pair {
	case "item create", "item edit", "item delete", "item move",
		"document create", "document edit", "document delete":
	default:
		return "full", "", "", false
	}

	if v, ok := envLookup(env, "OP_VAULT"); ok {
		vault = strings.TrimSpace(v)
	}

	isDocument := strings.HasPrefix(pair, "document ")
	var positionals []string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if afterDoubleDash {
			positionals = append(positionals, arg)
			continue
		}
		if arg == "--" {
			afterDoubleDash = true
			continue
		}
		if arg == "-" {
			if pair == "item create" || isDocument {
				// Stdin templates for creating items or mutating uncached documents never modify existing cached passwords/SSH keys.
				continue
			}
			return "full", "", vault, false
		}
		if strings.HasPrefix(arg, "-") {
			name, hasEq := splitFlagName(arg)
			if name == "--dry-run" {
				if !hasEq {
					dryRun = true
				} else if _, val, ok := strings.Cut(arg, "="); ok && isTruthyFlagVal(val) {
					dryRun = true
				}
				continue
			}
			if name == "--stdin" {
				if pair == "item create" || isDocument {
					continue
				}
				return "full", "", vault, false
			}
			if name == "--vault" || name == "--current-vault" {
				if hasEq {
					_, val, _ := strings.Cut(arg, "=")
					vault = strings.TrimSpace(val)
				} else if i+1 < len(rest) {
					i++
					vault = strings.TrimSpace(rest[i])
				}
				continue
			}
			if itemMutationValueFlags[name] {
				if !hasEq && i+1 < len(rest) {
					i++
				}
				continue
			}
			if itemMutationBoolFlags[name] {
				continue
			}
			// Unknown flag on item edit/delete/move: if it has no '=', conservatively fall back
			// to full clear so we never misinterpret its value as an item target.
			if !hasEq && pair != "item create" && !isDocument {
				return "full", "", vault, false
			}
			continue
		}
		// Skip field assignment args (e.g. "password=secret", "section.field[text]=val").
		if strings.Contains(arg, "=") {
			continue
		}
		// After the target item in `op item edit`, skip field type/delete specs like `section.field[delete]`.
		if pair == "item edit" && len(positionals) >= 1 && isItemEditFieldSpec(arg) {
			continue
		}
		positionals = append(positionals, arg)
	}

	if dryRun && (pair == "item create" || pair == "item edit") {
		return "", "", vault, true
	}

	if isDocument {
		return "list_only", "", vault, false
	}

	switch pair {
	case "item create":
		return "item_create", "", vault, false
	case "item edit":
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			return "full", "", vault, false
		}
		return "item_edit", strings.TrimSpace(positionals[0]), vault, false
	case "item delete":
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			return "full", "", vault, false
		}
		return "item_delete", strings.TrimSpace(positionals[0]), vault, false
	case "item move":
		if len(positionals) < 1 || strings.TrimSpace(positionals[0]) == "" {
			return "full", "", vault, false
		}
		return "item_move", strings.TrimSpace(positionals[0]), vault, false
	default:
		return "full", "", vault, false
	}
}

// parseBypassReadTarget extracts the non-sensitive item target and optional vault from a
// cache-bypassed `op item get` or `op read` invocation so the daemon can evict stale cache.
func parseBypassReadTarget(cmdKey string, rest []string, env []string) (target, vault string) {
	if cmdKey != "item get" && cmdKey != "read" {
		return "", ""
	}
	if v, ok := envLookup(env, "OP_VAULT"); ok && cmdKey == "item get" {
		vault = strings.TrimSpace(v)
	}
	allowed := commandSafeFlags[cmdKey]
	var positionals []string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if afterDoubleDash {
			positionals = append(positionals, arg)
			continue
		}
		if arg == "--" {
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, hasEq := splitFlagName(arg)
			if name == "--vault" {
				if hasEq {
					_, val, _ := strings.Cut(arg, "=")
					vault = strings.TrimSpace(val)
				} else if i+1 < len(rest) {
					i++
					vault = strings.TrimSpace(rest[i])
				}
				continue
			}
			kind, ok := allowed[name]
			if !ok {
				kind, ok = globalSafeFlags[name]
			}
			if ok && kind == flagValue && !hasEq && i+1 < len(rest) {
				i++
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	if len(positionals) == 0 || positionals[0] == "-" {
		return "", ""
	}
	if cmdKey == "item get" {
		return strings.TrimSpace(positionals[0]), vault
	}
	// Parse op://<vault>/<item>/<field> (never capture field or query params).
	ref := strings.TrimSpace(positionals[0])
	if !strings.HasPrefix(ref, "op://") {
		return "", ""
	}
	body := strings.TrimPrefix(ref, "op://")
	if idx := strings.IndexByte(body, '?'); idx >= 0 {
		body = body[:idx]
	}
	parts := strings.Split(body, "/")
	if len(parts) < 2 {
		return "", ""
	}
	v, _ := url.PathUnescape(parts[0])
	it, _ := url.PathUnescape(parts[1])
	return strings.TrimSpace(it), strings.TrimSpace(v)
}
