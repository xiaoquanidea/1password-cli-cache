package wrapper

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/classify"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/opready"
	"github.com/xiaoquanidea/1password-cli-cache/internal/realop"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

// Options configures a wrapper invocation (making it easy to unit-test without syscall.Exec).
type Options struct {
	RealBin string
	Args    []string
	Env     []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Client         *cache.Client
	Config         *config.Config
	TTL            time.Duration
	UseExec        bool
	Debug          bool
	NonInteractive *bool // optional override for TTY detection in tests
}

// Run executes an `op` command according to classification rules and returns the exit code.
func Run(opts Options) int {
	if opts.Env == nil {
		opts.Env = os.Environ()
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	// Recursion guard: if we were somehow invoked recursively, immediately exec real op.
	if hasEnv(opts.Env, "OP_CACHE_ACTIVE") {
		return runPassthrough(opts)
	}

	var cfg config.Config
	if opts.Config != nil {
		cfg = opts.Config.Clamp()
	} else {
		cfg = config.Load()
	}

	decision := classify.Analyze(opts.Args, opts.Env)
	if opts.Debug {
		fmt.Fprintf(opts.Stderr, "[1password-cli-cache] action=%s cmd=%q\n", decision.Action.String(), decision.Summary)
	}

	// Even when caching is paused (cfg.Enabled == false), mutating commands MUST still
	// invalidate affected daemon entries so stale secrets never resurrect on re-enable.
	// Guard against accidental snapshot wipes when a command fails (non-zero exit code),
	// while still invalidating on signout or batch item delete where partial changes may occur.
	if decision.Action == classify.ActionMutate {
		captureJSON := cfg.Enabled &&
			!decision.BypassCache &&
			opts.Client != nil &&
			(decision.MutateKind == "item_create" || decision.MutateKind == "item_edit") &&
			canCaptureMutationJSON(opts.Args, opts.Env)

		var code int
		var captured []byte
		var capExceeded bool
		if captureJSON {
			limit := cfg.MaxEntryBytes
			if limit <= 0 {
				limit = cache.MaxEntryBytes
			}
			capBuf := &cappedBuffer{limit: limit}
			multiOut := io.MultiWriter(opts.Stdout, capBuf)
			code = runSubprocess(opts, multiOut)
			captured = capBuf.buf.Bytes()
			capExceeded = capBuf.exceeded
			defer zeroSlice(captured)
		} else {
			code = runSubprocess(opts, opts.Stdout)
		}

		shouldInvalidate := code == 0 ||
			decision.CmdKey == "signout" ||
			(decision.CmdKey == "item delete" && decision.MutateKind == "full")
		if shouldInvalidate && opts.Client != nil {
			var upsertItem *vaultindex.ItemMeta
			var upsertData []byte
			if captureJSON && code == 0 && !capExceeded {
				if meta, sanitized, ok := vaultindex.ParseSingleItem(captured); ok {
					upsertItem = &meta
					upsertData = sanitized
					defer zeroSlice(upsertData)
				}
			}
			acctScope := ""
			if upsertItem != nil {
				acctScope = vaultindex.AccountScopeKey(opts.Args, opts.Env)
			}
			_, _ = opts.Client.InvalidateMutationWithUpsert(
				decision.MutateKind,
				decision.MutateTarget,
				decision.MutateVault,
				"写操作自动失效 ("+decision.Summary+")",
				acctScope,
				upsertItem,
				upsertData,
			)
			if opts.Debug {
				fmt.Fprintf(opts.Stderr, "[1password-cli-cache] invalidated cache after mutating command (kind=%s target=%q write_through=%v)\n", decision.MutateKind, decision.MutateTarget, upsertItem != nil)
			}
		} else if !shouldInvalidate && opts.Debug {
			fmt.Fprintf(opts.Stderr, "[1password-cli-cache] skipped invalidation for failed mutating command (exit=%d cmd=%q)\n", code, decision.Summary)
		}
		return code
	}

	if !cfg.Enabled {
		if opts.Debug {
			fmt.Fprintln(opts.Stderr, "[1password-cli-cache] disabled via config -> passthrough")
		}
		return runPassthrough(opts)
	}

	if decision.Action == classify.ActionCacheable {
		return runCacheable(opts, cfg, decision)
	}

	// Forced bypass reads (`OP_NO_CACHE=1` / `--cache=false`):
	// - On `item get` / `read`: after real `op` succeeds, evict stale cached entries so subsequent
	//   normal `op` calls never fall back to an old secret. When output is a standard full-item JSON
	//   from `op item get`, send ONLY its non-secret canonical SHA-256 hash so the daemon preserves
	//   unchanged pre-authorized snapshot items (including SSH keys) without ever writing plaintext
	//   secrets on OP_NO_CACHE=1.
	// - On `item list` (JSON): passively reconcile fresh version/updated_at metadata against
	//   the active snapshot with zero extra Touch ID prompts!
	if decision.BypassCache && opts.Client != nil {
		if decision.BypassTarget != "" {
			if decision.CmdKey == "item get" && isStandardFullItemGetJSON(opts.Args, opts.Env) {
				limit := cfg.MaxEntryBytes
				if limit <= 0 {
					limit = cache.MaxEntryBytes
				}
				capBuf := &cappedBuffer{limit: limit}
				multiOut := io.MultiWriter(opts.Stdout, capBuf)
				code := runSubprocess(opts, multiOut)
				captured := capBuf.buf.Bytes()
				defer zeroSlice(captured)
				if code == 0 {
					contentHash := ""
					if !capBuf.exceeded {
						if _, sanitized, ok := vaultindex.ParseSingleItem(captured); ok {
							if h, hok := vaultindex.CanonicalItemHash(sanitized); hok {
								contentHash = h
							}
							zeroSlice(sanitized)
						}
					}
					_, _ = opts.Client.InvalidateBypassRead(
						decision.BypassTarget,
						decision.BypassVault,
						"穿透读取刷新缓存 ("+decision.Summary+")",
						contentHash,
					)
				}
				return code
			}
			code := runSubprocess(opts, opts.Stdout)
			if code == 0 {
				_, _ = opts.Client.InvalidateMutation(
					"bypass_read",
					decision.BypassTarget,
					decision.BypassVault,
					"穿透读取刷新缓存 ("+decision.Summary+")",
				)
			}
			return code
		}
		if decision.CmdKey == "item list" {
			capBuf := &cappedBuffer{limit: cfg.MaxEntryBytes}
			multiOut := io.MultiWriter(opts.Stdout, capBuf)
			code := runSubprocess(opts, multiOut)
			captured := capBuf.buf.Bytes()
			defer zeroSlice(captured)
			if code == 0 && !capBuf.exceeded {
				maybeReconcileItemList(opts, captured)
			}
			return code
		}
	}

	return runPassthrough(opts)
}

func runCacheable(opts Options, cfg config.Config, decision classify.Decision) int {
	if opts.Client == nil {
		return runPassthrough(opts)
	}
	if err := opts.Client.EnsureRunning(); err != nil {
		if opts.Debug {
			fmt.Fprintf(opts.Stderr, "[1password-cli-cache] daemon unavailable (%v), falling back to real op\n", err)
		}
		return runPassthrough(opts)
	}

	resolvedReal := realop.ResolvedPath(opts.RealBin)
	key := classify.CacheKey(opts.Args, opts.Env, resolvedReal)
	acctScope := vaultindex.AccountScopeKey(opts.Args, opts.Env)
	envFormat := strings.ToLower(strings.TrimSpace(envValue(opts.Env, "OP_FORMAT")))
	envVault := strings.TrimSpace(envValue(opts.Env, "OP_VAULT"))
	envEncoding := strings.ToLower(strings.TrimSpace(envValue(opts.Env, "OP_ENCODING")))
	bypassReason := ""
	switch {
	case isTruthyEnv(opts.Env, "OP_INCLUDE_ARCHIVE"):
		bypassReason = "OP_INCLUDE_ARCHIVE"
	case isTruthyEnv(opts.Env, "OP_ISO_TIMESTAMPS"):
		bypassReason = "OP_ISO_TIMESTAMPS"
	case envEncoding != "" && envEncoding != "utf-8" && envEncoding != "utf8":
		bypassReason = "OP_ENCODING=" + envEncoding
	}

	var queryArgs []string
	if bypassReason == "" {
		queryArgs = opts.Args
	}
	nonInteractive := false
	if opts.NonInteractive != nil {
		nonInteractive = *opts.NonInteractive
	} else if f, ok := opts.Stdin.(*os.File); ok {
		nonInteractive = !IsTerminal(f)
	}
	allowMissFallback := isTruthyEnv(opts.Env, "OP_CACHE_ALLOW_MISS_FALLBACK")

	acq, err := opts.Client.AcquireWithOptions(cache.AcquireOptions{
		Key:               key,
		Args:              queryArgs,
		AccountScope:      acctScope,
		DefaultFormat:     envFormat,
		DefaultVault:      envVault,
		NonInteractive:    nonInteractive,
		AllowMissFallback: allowMissFallback,
		Timeout:           cfg.InflightTimeout() + 10*time.Second,
	})
	if err != nil {
		if opts.Debug {
			fmt.Fprintf(opts.Stderr, "[1password-cli-cache] acquire error (%v), falling back to real op\n", err)
		}
		return runPassthrough(opts)
	}
	res, data, token, hitSource, missReason := acq.Result, acq.Data, acq.Token, acq.HitSource, acq.MissReason

	if res == cache.AcquireHit {
		if opts.Debug {
			if hitSource != "" {
				fmt.Fprintf(opts.Stderr, "[1password-cli-cache] cache HIT (source=%s)\n", hitSource)
			} else {
				fmt.Fprintln(opts.Stderr, "[1password-cli-cache] cache HIT")
			}
		}
		_, writeErr := opts.Stdout.Write(data)
		zeroSlice(data)
		if writeErr != nil {
			if errors.Is(writeErr, syscall.EPIPE) {
				return 141
			}
			return 1
		}
		return 0
	}

	if res == cache.AcquireDenied {
		if opts.Debug {
			fmt.Fprintf(opts.Stderr, "[1password-cli-cache] blocked authoritative snapshot miss (reason=%s) -> fast-fail without calling real op\n", missReason)
		}
		msg := strings.TrimSpace(acq.DenyMessage)
		if msg == "" {
			msg = "[ERROR] 1password-cli-cache: requested target not found in active pre-auth snapshot. Pass OP_NO_CACHE=1 to query 1Password directly."
		}
		fmt.Fprintln(opts.Stderr, msg)
		return 1
	}

	if res == cache.AcquireTimeout {
		if opts.Debug {
			fmt.Fprintln(opts.Stderr, "[1password-cli-cache] inflight wait timeout -> direct passthrough")
		}
		return runPassthrough(opts)
	}

	if opts.Debug {
		reason := missReason
		if bypassReason != "" {
			reason = "bypass_env:" + bypassReason
		}
		if reason != "" {
			fmt.Fprintf(opts.Stderr, "[1password-cli-cache] cache MISS (snapshot_miss=%s) -> invoking real op\n", reason)
		} else {
			fmt.Fprintln(opts.Stderr, "[1password-cli-cache] cache MISS -> invoking real op")
		}
	}

	limit := cfg.MaxEntryBytes
	if limit <= 0 {
		limit = cache.MaxEntryBytes
	}
	capBuf := &cappedBuffer{limit: limit}
	multiOut := io.MultiWriter(opts.Stdout, capBuf)
	code := runSubprocess(opts, multiOut)

	captured := capBuf.buf.Bytes()
	defer zeroSlice(captured)

	// Passively reconcile any fresh real `op item list --format json` output against the active
	// snapshot (0 extra Touch ID prompts!) to auto-evict remotely modified/deleted items.
	if code == 0 && !capBuf.exceeded && decision.CmdKey == "item list" {
		maybeReconcileItemList(opts, captured)
	}

	if code == 0 && !capBuf.exceeded &&
		!classify.ContainsOTPOutput(decision.CmdKey, captured) &&
		!classify.ContainsExcludedCategoryOutput(decision.CmdKey, captured) {
		ttl := effectiveTTL(opts, cfg, decision)
		hint := enrichTargetHint(decision.CmdKey, decision.TargetHint, captured)
		var upsertItem *vaultindex.ItemMeta
		var upsertData []byte
		if decision.CmdKey == "item get" && bypassReason == "" && isStandardFullItemGetJSON(opts.Args, opts.Env) {
			if meta, sanitized, ok := vaultindex.ParseSingleItem(captured); ok {
				upsertItem = &meta
				upsertData = sanitized
				defer zeroSlice(upsertData)
			}
		}
		if err := opts.Client.PutWithUpsert(key, token, ttl, captured, decision.Summary, hint, acctScope, upsertItem, upsertData); err != nil {
			if opts.Debug {
				fmt.Fprintf(opts.Stderr, "[1password-cli-cache] put error: %v\n", err)
			}
			opts.Client.AbortWithInfo(key, token, decision.Summary, hint)
		}
	} else {
		abortHint := decision.TargetHint
		if code == 0 && classify.ContainsOTPOutput(decision.CmdKey, captured) {
			if opts.Debug {
				fmt.Fprintln(opts.Stderr, "[1password-cli-cache] skipped caching output containing OTP/TOTP")
			}
			if abortHint != "" {
				abortHint += "（含动态码，不缓存）"
			} else {
				abortHint = "含动态码，不缓存"
			}
		} else if code == 0 && classify.ContainsExcludedCategoryOutput(decision.CmdKey, captured) {
			if opts.Debug {
				fmt.Fprintln(opts.Stderr, "[1password-cli-cache] skipped caching excluded financial/identity category")
			}
			if abortHint != "" {
				abortHint += "（敏感分类，不缓存）"
			} else {
				abortHint = "敏感分类，不缓存"
			}
		} else if code != 0 {
			if abortHint != "" {
				abortHint += "（未完成或已取消）"
			} else {
				abortHint = "未完成或已取消"
			}
		}
		opts.Client.AbortWithInfo(key, token, decision.Summary, abortHint)
	}
	return code
}

// isStandardFullItemGetJSON reports whether args/env invoke `op item get` returning a
// full single-item JSON object in standard UTF-8 / non-ISO format (no `--fields`,
// `--share-link`, `--include-archive`, `--iso-timestamps`, or custom `--config`).
func isStandardFullItemGetJSON(args, env []string) bool {
	if isTruthyEnv(env, "OP_INCLUDE_ARCHIVE") || isTruthyEnv(env, "OP_ISO_TIMESTAMPS") {
		return false
	}
	envEnc := strings.ToLower(strings.TrimSpace(envValue(env, "OP_ENCODING")))
	if envEnc != "" && envEnc != "utf-8" && envEnc != "utf8" {
		return false
	}
	format := strings.ToLower(strings.TrimSpace(envValue(env, "OP_FORMAT")))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "--format" && i+1 < len(args):
			i++
			format = strings.ToLower(strings.TrimSpace(args[i]))
		case strings.HasPrefix(arg, "--format="):
			format = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--format=")))
		case arg == "--fields" || strings.HasPrefix(arg, "--fields="):
			return false
		case arg == "--otp" || strings.HasPrefix(arg, "--otp="):
			return false
		case arg == "--share-link" || strings.HasPrefix(arg, "--share-link="):
			return false
		case arg == "--include-archive":
			return false
		case strings.HasPrefix(arg, "--include-archive="):
			v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--include-archive=")))
			if v != "false" && v != "0" {
				return false
			}
		case arg == "--iso-timestamps":
			return false
		case strings.HasPrefix(arg, "--iso-timestamps="):
			v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--iso-timestamps=")))
			if v != "false" && v != "0" {
				return false
			}
		case arg == "--encoding" && i+1 < len(args):
			i++
			enc := strings.ToLower(strings.TrimSpace(args[i]))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				return false
			}
		case strings.HasPrefix(arg, "--encoding="):
			enc := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--encoding=")))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				return false
			}
		case arg == "--config" || strings.HasPrefix(arg, "--config="):
			return false
		}
	}
	return format == "json"
}

// enrichTargetHint turns opaque 1Password UUIDs (e.g. "item1111111111111111111111")
// into human-readable non-sensitive item/vault titles parsed from JSON stdout metadata.
func enrichTargetHint(cmdKey, fallbackHint string, stdout []byte) string {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return fallbackHint
	}
	switch cmdKey {
	case "item get":
		if trimmed[0] == '{' {
			var meta struct {
				Title string `json:"title"`
				Vault struct {
					Name string `json:"name"`
				} `json:"vault"`
			}
			if err := json.Unmarshal(trimmed, &meta); err == nil && strings.TrimSpace(meta.Title) != "" {
				if strings.TrimSpace(meta.Vault.Name) != "" {
					return fmt.Sprintf("%s (%s)", meta.Title, meta.Vault.Name)
				}
				return meta.Title
			}
		}
	case "vault get":
		if trimmed[0] == '{' {
			var meta struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(trimmed, &meta); err == nil && strings.TrimSpace(meta.Name) != "" {
				return meta.Name
			}
		}
	case "item list", "vault list":
		if trimmed[0] == '[' {
			var arr []json.RawMessage
			if err := json.Unmarshal(trimmed, &arr); err == nil {
				return fmt.Sprintf("共 %d 项", len(arr))
			}
		}
	}
	return fallbackHint
}

// maybeReconcileItemList passively extracts non-sensitive item metadata (ID, version, updated_at,
// and SummaryJSON when output uses standard UTF-8/non-ISO format) from a completed real
// `op item list --format json` run and sends it to the daemon so remotely edited/deleted items
// are auto-evicted and stale list scopes can self-heal with zero extra Touch ID prompts.
func maybeReconcileItemList(opts Options, stdout []byte) {
	if opts.Client == nil {
		return
	}
	if isTruthyEnv(opts.Env, "OP_INCLUDE_ARCHIVE") {
		return
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return
	}
	// Never reconcile archived lists or filtered-by-category/tags/favorite lists as full deletions.
	vaultFilter := strings.TrimSpace(envValue(opts.Env, "OP_VAULT"))
	hasNarrowFilter := false
	preserveSummaryJSON := !isTruthyEnv(opts.Env, "OP_ISO_TIMESTAMPS")
	envEnc := strings.ToLower(strings.TrimSpace(envValue(opts.Env, "OP_ENCODING")))
	if envEnc != "" && envEnc != "utf-8" && envEnc != "utf8" {
		preserveSummaryJSON = false
	}
	hasVaultFlag := false
	for i := 0; i < len(opts.Args); i++ {
		arg := opts.Args[i]
		if arg == "--" {
			break
		}
		if arg == "--include-archive" || strings.HasPrefix(arg, "--include-archive=") ||
			arg == "--config" || strings.HasPrefix(arg, "--config=") {
			return
		}
		if arg == "--favorite" || strings.HasPrefix(arg, "--favorite=") ||
			arg == "--categories" || strings.HasPrefix(arg, "--categories=") ||
			arg == "--tags" || strings.HasPrefix(arg, "--tags=") {
			hasNarrowFilter = true
			continue
		}
		if arg == "--iso-timestamps" {
			preserveSummaryJSON = false
			continue
		}
		if strings.HasPrefix(arg, "--iso-timestamps=") {
			v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--iso-timestamps=")))
			if v != "false" && v != "0" {
				preserveSummaryJSON = false
			}
			continue
		}
		if arg == "--encoding" && i+1 < len(opts.Args) {
			i++
			enc := strings.ToLower(strings.TrimSpace(opts.Args[i]))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				preserveSummaryJSON = false
			}
			continue
		}
		if strings.HasPrefix(arg, "--encoding=") {
			enc := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--encoding=")))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				preserveSummaryJSON = false
			}
			continue
		}
		if arg == "--vault" && i+1 < len(opts.Args) {
			i++
			v := strings.TrimSpace(opts.Args[i])
			if hasVaultFlag && !strings.EqualFold(vaultFilter, v) {
				hasNarrowFilter = true
			}
			vaultFilter = v
			hasVaultFlag = true
		} else if strings.HasPrefix(arg, "--vault=") {
			v := strings.TrimSpace(strings.TrimPrefix(arg, "--vault="))
			if hasVaultFlag && !strings.EqualFold(vaultFilter, v) {
				hasNarrowFilter = true
			}
			vaultFilter = v
			hasVaultFlag = true
		}
	}
	summaries, err := vaultindex.ParseItemSummaries(trimmed)
	if err != nil {
		return
	}
	isFull := !hasNarrowFilter && vaultFilter == ""
	reconcileVault := ""
	if !hasNarrowFilter && vaultFilter != "" {
		reconcileVault = vaultFilter
	}
	keepSummaryJSON := preserveSummaryJSON && (isFull || reconcileVault != "")
	payload := make([]vaultindex.ItemMeta, 0, len(summaries))
	for _, s := range summaries {
		if !keepSummaryJSON {
			s.SummaryJSON = nil
		}
		payload = append(payload, s)
	}
	acctScope := vaultindex.AccountScopeKey(opts.Args, opts.Env)
	_, _ = opts.Client.ReconcileListWithScope(payload, reconcileVault, acctScope, isFull)
}

func effectiveTTL(opts Options, cfg config.Config, decision classify.Decision) time.Duration {
	if opts.TTL > 0 {
		return opts.TTL
	}
	if raw := strings.TrimSpace(envValue(opts.Env, "OP_CACHE_TTL")); raw != "" {
		return cache.ParseTTL(raw, cfg.TTL())
	}
	if decision.IsList {
		return cfg.ListTTL()
	}
	// Return 0 so the daemon applies the unified cache duration (aligning to the
	// active pre-auth snapshot's expiry when present, or the unified TTL otherwise).
	return 0
}

func buildChildOpEnv(env []string, args []string) []string {
	childEnv := append(append([]string(nil), env...), "OP_CACHE_ACTIVE=1")
	if opready.NeedsBiometricEnvFallback(env, args) {
		childEnv = opready.EnsureBiometricUnlockEnv(childEnv)
	}
	return childEnv
}

func buildChildOpEnvWithOptions(opts opready.Options, args []string) []string {
	childEnv := append(append([]string(nil), opts.Env...), "OP_CACHE_ACTIVE=1")
	if opready.NeedsBiometricEnvFallbackWithOptions(opts, args) {
		childEnv = opready.EnsureBiometricUnlockEnv(childEnv)
	}
	return childEnv
}

func runPassthrough(opts Options) int {
	childEnv := buildChildOpEnv(opts.Env, opts.Args)
	if opts.UseExec {
		argv := append([]string{opts.RealBin}, opts.Args...)
		err := syscall.Exec(opts.RealBin, argv, childEnv)
		fmt.Fprintf(opts.Stderr, "1password-cli-cache: failed to exec %s: %v\n", opts.RealBin, err)
		return 127
	}
	return runSubprocessWithEnv(opts, childEnv, opts.Stdout)
}

func runSubprocess(opts Options, stdout io.Writer) int {
	childEnv := buildChildOpEnv(opts.Env, opts.Args)
	return runSubprocessWithEnv(opts, childEnv, stdout)
}

func runSubprocessWithEnv(opts Options, childEnv []string, stdout io.Writer) int {
	cmd := exec.Command(opts.RealBin, opts.Args...)
	cmd.Env = childEnv
	cmd.Stdin = opts.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = opts.Stderr

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(opts.Stderr, "1password-cli-cache: failed to start %s: %v\n", opts.RealBin, err)
		return 127
	}

	sigCh := make(chan os.Signal, 3)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	doneCh := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigCh:
				if cmd.Process != nil {
					_ = cmd.Process.Signal(sig)
				}
			case <-doneCh:
				return
			}
		}
	}()

	err := cmd.Wait()
	close(doneCh)
	signal.Stop(sigCh)

	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exitErr.ExitCode()
	}
	if errors.Is(err, syscall.EPIPE) {
		return 141
	}
	return 1
}

// IsTerminal reports whether f is attached to a character device (TTY).
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if !c.exceeded {
		if c.buf.Len()+len(p) > c.limit {
			c.exceeded = true
			zeroSlice(c.buf.Bytes())
			c.buf.Reset()
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}

func zeroSlice(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func hasEnv(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

func isTruthyEnv(env []string, key string) bool {
	switch strings.ToLower(strings.TrimSpace(envValue(env, key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

// canCaptureMutationJSON reports whether an `item create` / `item edit` invocation requests
// standard UTF-8 non-ISO JSON output safe for write-through into the active snapshot.
// Non-JSON invocations return false so stdout stays directly attached (preserving TTY behavior).
func canCaptureMutationJSON(args []string, env []string) bool {
	if isTruthyEnv(env, "OP_ISO_TIMESTAMPS") {
		return false
	}
	envEnc := strings.ToLower(strings.TrimSpace(envValue(env, "OP_ENCODING")))
	if envEnc != "" && envEnc != "utf-8" && envEnc != "utf8" {
		return false
	}
	format := strings.ToLower(strings.TrimSpace(envValue(env, "OP_FORMAT")))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == "--config" || strings.HasPrefix(arg, "--config=") {
			return false
		}
		if arg == "--iso-timestamps" {
			return false
		}
		if strings.HasPrefix(arg, "--iso-timestamps=") {
			v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--iso-timestamps=")))
			if v != "false" && v != "0" {
				return false
			}
			continue
		}
		if arg == "--encoding" && i+1 < len(args) {
			i++
			enc := strings.ToLower(strings.TrimSpace(args[i]))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				return false
			}
			continue
		}
		if strings.HasPrefix(arg, "--encoding=") {
			enc := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--encoding=")))
			if enc != "" && enc != "utf-8" && enc != "utf8" {
				return false
			}
			continue
		}
		if arg == "--format" && i+1 < len(args) {
			i++
			format = strings.ToLower(strings.TrimSpace(args[i]))
			continue
		}
		if strings.HasPrefix(arg, "--format=") {
			format = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--format=")))
			continue
		}
	}
	return format == "json"
}
