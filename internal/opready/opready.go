package opready

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/realop"
)

// Code classifies the 1Password runtime readiness state for pre-authorization and CLI caching.
type Code string

const (
	CodeReady                  Code = "ready"
	CodeOpMissing              Code = "op_missing"
	CodeAppMissing             Code = "app_missing"
	CodeAppNotSetup            Code = "app_not_setup"
	CodeCLIIntegrationDisabled Code = "cli_integration_disabled"
	CodeAppNotRunning          Code = "app_not_running"
)

// Status describes passive, read-only 1Password environment readiness (zero Touch ID prompts).
type Status struct {
	Ready                 bool   `json:"ready"`
	Code                  Code   `json:"code"`
	AuthMode              string `json:"auth_mode,omitempty"`
	OpInstalled           bool   `json:"op_installed"`
	OpPath                string `json:"op_path,omitempty"`
	AppInstalled          bool   `json:"app_installed"`
	AppPath               string `json:"app_path,omitempty"`
	AppRunning            bool   `json:"app_running"`
	AppInitialized        bool   `json:"app_initialized"`
	CLIIntegrationEnabled bool   `json:"cli_integration_enabled"`
	SettingsUnreadable    bool   `json:"settings_unreadable,omitempty"`
	Message               string `json:"message,omitempty"`
	ActionHint            string `json:"action_hint,omitempty"`
}

// FullMessage returns a concise, actionable Chinese summary combining Message and ActionHint.
func (s Status) FullMessage() string {
	m := strings.TrimSpace(s.Message)
	h := strings.TrimSpace(s.ActionHint)
	switch {
	case m != "" && h != "":
		return m + "：" + h
	case m != "":
		return m
	default:
		return h
	}
}

// Options allows deterministic testing with injected paths, environment, and process probes.
type Options struct {
	HomeDir           string
	Env               []string
	AppPaths          []string
	SettingsPath      string
	OpConfigPath      string
	SkipSettingsProbe bool
	FindOpFunc        func() (string, error)
	IsAppRunningFunc  func() bool
}

// DefaultSettingsPath returns 1Password 8's macOS Group Container settings.json path.
func DefaultSettingsPath(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(
		home,
		"Library",
		"Group Containers",
		"2BUA8C4S2C.com.1password",
		"Library",
		"Application Support",
		"1Password",
		"Data",
		"settings",
		"settings.json",
	)
}

// DefaultAppPaths returns standard macOS installation paths for 1Password.app.
func DefaultAppPaths(home string) []string {
	paths := []string{"/Applications/1Password.app"}
	if home != "" {
		paths = append(paths, filepath.Join(home, "Applications", "1Password.app"))
	}
	return paths
}

// Check runs a fast (<5ms), strictly read-only readiness probe of the local 1Password environment.
// On macOS, it skips reading 1Password's protected Group Container settings.json to avoid
// triggering macOS TCC "Data Access Blocked" system notifications; desktop IPC is enforced via
// OP_BIOMETRIC_UNLOCK_ENABLED=true instead.
func Check() Status {
	home, _ := config.UserHomeDir()
	return CheckWithOptions(Options{
		HomeDir:           home,
		Env:               os.Environ(),
		SkipSettingsProbe: runtime.GOOS == "darwin",
	})
}

// CheckWithOptions inspects the 1Password CLI and Desktop App readiness using injectable probes.
func CheckWithOptions(opts Options) Status {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = config.UserHomeDir()
	}

	envMap := envSliceToMap(opts.Env)

	findOp := opts.FindOpFunc
	if findOp == nil {
		findOp = realop.Find
	}
	isRunning := opts.IsAppRunningFunc
	if isRunning == nil {
		isRunning = is1PasswordDesktopRunning
	}

	appPaths := opts.AppPaths
	if len(appPaths) == 0 {
		appPaths = DefaultAppPaths(home)
	}
	settingsPath := strings.TrimSpace(opts.SettingsPath)
	if settingsPath == "" {
		settingsPath = DefaultSettingsPath(home)
	}
	opConfigPath := strings.TrimSpace(opts.OpConfigPath)
	if opConfigPath == "" {
		opConfigPath = resolveOpConfigPath(home, envMap)
	}

	st := Status{}

	// 1. Check official `op` CLI binary.
	if opBin, err := findOp(); err == nil && strings.TrimSpace(opBin) != "" {
		st.OpInstalled = true
		st.OpPath = opBin
	}

	// 2. Always probe Desktop App state passively so UI checklists show accurate per-step status.
	for _, p := range appPaths {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			st.AppInstalled = true
			st.AppPath = p
			break
		}
	}

	var settingsState desktopSettingsState
	if !opts.SkipSettingsProbe {
		settingsState = readDesktopSettings(settingsPath)
		if settingsState.exists {
			st.AppInitialized = true
			// If settings.json exists in the 1Password 8 Group Container, the app was installed
			// even if located in a non-standard folder.
			st.AppInstalled = true
			if settingsState.parsed {
				st.CLIIntegrationEnabled = settingsState.cliEnabled
			} else {
				// Unreadable or malformed settings.json: do not falsely block; let Layer 2 guard handle stalls.
				st.CLIIntegrationEnabled = true
			}
		}
	}

	// Check running state whenever the app appears installed or not found in standard paths
	// (catches apps running from a custom folder without touching 1Password IPC).
	st.AppRunning = isRunning()
	if st.AppRunning {
		st.AppInstalled = true
	}

	if opts.SkipSettingsProbe {
		// On macOS production runs we intentionally never open 1Password's Group Container
		// settings.json (which triggers TCC "Data Access Blocked" notifications). When
		// 1Password Desktop is installed, rely on OP_BIOMETRIC_UNLOCK_ENABLED=true + IPC
		// error mapping & Layer 2 PTY guard to surface any unconfigured/disabled state.
		if st.AppInstalled {
			st.AppInitialized = true
			st.CLIIntegrationEnabled = true
		}
	} else if settingsState.unreadable && st.AppInstalled {
		// If macOS TCC / directory permissions prevented reading settings.json (EPERM/EACCES),
		// conservatively allow when 1Password Desktop is installed or running so we never falsely
		// block legitimate users; Layer 2 PTY prompt guard still catches real stalls.
		st.SettingsUnreadable = true
		if !settingsState.exists {
			st.AppInitialized = true
			st.CLIIntegrationEnabled = true
		}
	}

	// 3. Evaluate final readiness code.
	if !st.OpInstalled {
		st.Ready = false
		st.Code = CodeOpMissing
		st.Message = "未检测到官方 1Password CLI（op）"
		if !st.AppInstalled {
			st.ActionHint = "请先安装 1Password 桌面端和官方 CLI（brew install --cask 1password 1password-cli），并在 1Password「设置 → 开发者」中开启 CLI 集成"
		} else {
			st.ActionHint = "请先安装官方 1Password CLI（brew install --cask 1password-cli）"
		}
		return st
	}

	// Explicit mock / custom binary override (used by isolated E2E tests and custom setups).
	if strings.TrimSpace(envMap["OP_REAL_BIN"]) != "" {
		st.Ready = true
		st.Code = CodeReady
		st.AuthMode = "custom_bin"
		return st
	}

	// Non-desktop headless authentication modes supported directly by official `op`.
	if strings.TrimSpace(envMap["OP_SERVICE_ACCOUNT_TOKEN"]) != "" {
		st.Ready = true
		st.Code = CodeReady
		st.AuthMode = "service_account"
		return st
	}
	for k, v := range envMap {
		if strings.HasPrefix(k, "OP_SESSION_") && strings.TrimSpace(v) != "" {
			st.Ready = true
			st.Code = CodeReady
			st.AuthMode = "session"
			return st
		}
	}
	if hasStandaloneOpAccounts(opConfigPath) {
		st.Ready = true
		st.Code = CodeReady
		st.AuthMode = "standalone_cli"
		return st
	}

	// Standard macOS 1Password Desktop App integration checks.
	st.AuthMode = "desktop_app"
	if !st.AppInstalled {
		st.Ready = false
		st.Code = CodeAppMissing
		st.Message = "未检测到 1Password 桌面端"
		st.ActionHint = "请先安装并登录 1Password 桌面端（brew install --cask 1password 或前往 1password.com 下载），再在「设置 → 开发者」中开启「与 1Password CLI 集成」"
		return st
	}

	if !st.AppInitialized {
		st.Ready = false
		st.Code = CodeAppNotSetup
		st.Message = "1Password 桌面端尚未完成登录初始化"
		st.ActionHint = "请先打开 1Password 登录账号，然后在「设置 → 开发者」中开启「与 1Password CLI 集成」"
		return st
	}

	if !st.CLIIntegrationEnabled {
		st.Ready = false
		st.Code = CodeCLIIntegrationDisabled
		st.Message = "尚未开启 1Password CLI 集成"
		st.ActionHint = "请打开 1Password → 设置 → 开发者，开启「与 1Password CLI 集成（Integrate with 1Password CLI）」"
		return st
	}

	if !st.AppRunning {
		st.Ready = false
		st.Code = CodeAppNotRunning
		st.Message = "1Password 桌面端未运行"
		st.ActionHint = "请先打开并解锁 1Password 桌面端，再重新点击一键提前授权"
		return st
	}

	st.Ready = true
	st.Code = CodeReady
	return st
}

// ApplyBiometricUnlockEnv returns an environment slice with OP_BIOMETRIC_UNLOCK_ENABLED=true
// added when readiness resolved to desktop_app mode and no explicit non-empty
// OP_BIOMETRIC_UNLOCK_ENABLED value is already present.
//
// On macOS Sonoma/Sequoia/Tahoe, background daemons and GUI-launched helpers can be
// blocked by TCC App Data Protection (EPERM) from reading 1Password's Group Container
// settings.json. Without OP_BIOMETRIC_UNLOCK_ENABLED=true, official `op` treats that
// EPERM as "CLI integration disabled / no accounts configured" even when 1Password
// Desktop is running with CLI integration enabled. Setting the env var skips the
// settings.json disk read and connects directly to 1Password Desktop over IPC.
func (s Status) ApplyBiometricUnlockEnv(env []string) []string {
	if !s.Ready || s.AuthMode != "desktop_app" {
		return env
	}
	return EnsureBiometricUnlockEnv(env)
}

// EnsureBiometricUnlockEnv returns an environment slice guaranteed to contain a non-empty
// OP_BIOMETRIC_UNLOCK_ENABLED value. If the caller already set an explicit non-empty value
// (including "false" or "0"), env is returned unchanged.
func EnsureBiometricUnlockEnv(env []string) []string {
	lastVal := ""
	hasEmpty := false
	for _, kv := range env {
		if val, ok := strings.CutPrefix(kv, "OP_BIOMETRIC_UNLOCK_ENABLED="); ok {
			trimmed := strings.TrimSpace(val)
			lastVal = trimmed
			if trimmed == "" {
				hasEmpty = true
			}
		}
	}
	if lastVal != "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if hasEmpty && strings.HasPrefix(kv, "OP_BIOMETRIC_UNLOCK_ENABLED=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "OP_BIOMETRIC_UNLOCK_ENABLED=true")
}

// NeedsBiometricEnvFallback reports whether a direct/passthrough `op` invocation should
// inject OP_BIOMETRIC_UNLOCK_ENABLED=true so official `op` connects to 1Password Desktop
// over IPC without reading TCC-protected settings.json.
func NeedsBiometricEnvFallback(env []string, args []string) bool {
	home := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok && strings.TrimSpace(v) != "" {
			home = strings.TrimSpace(v)
		}
	}
	if home == "" {
		home, _ = config.UserHomeDir()
	}
	return NeedsBiometricEnvFallbackWithOptions(Options{
		HomeDir:           home,
		Env:               env,
		SkipSettingsProbe: runtime.GOOS == "darwin",
	}, args)
}

// NeedsBiometricEnvFallbackWithOptions is the testable core of NeedsBiometricEnvFallback.
func NeedsBiometricEnvFallbackWithOptions(opts Options, args []string) bool {
	if argsHasSkipBiometricFlag(args) {
		return false
	}
	switch firstOpSubcommand(args) {
	case "", "signin", "signout", "account", "help", "completion":
		return false
	}

	envMap := envSliceToMap(opts.Env)
	if strings.TrimSpace(envMap["OP_BIOMETRIC_UNLOCK_ENABLED"]) != "" {
		return false
	}
	if strings.TrimSpace(envMap["OP_REAL_BIN"]) != "" {
		return false
	}
	if strings.TrimSpace(envMap["OP_SERVICE_ACCOUNT_TOKEN"]) != "" {
		return false
	}
	for k, v := range envMap {
		if strings.HasPrefix(k, "OP_SESSION_") && strings.TrimSpace(v) != "" {
			return false
		}
	}

	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = config.UserHomeDir()
	}
	if !opts.SkipSettingsProbe {
		settingsPath := strings.TrimSpace(opts.SettingsPath)
		if settingsPath == "" {
			settingsPath = DefaultSettingsPath(home)
		}
		if !readDesktopSettings(settingsPath).unreadable {
			return false
		}
	}

	opConfigPath := strings.TrimSpace(opts.OpConfigPath)
	if opConfigPath == "" {
		opConfigPath = resolveOpConfigPath(home, envMap)
	}
	if hasStandaloneOpAccounts(opConfigPath) {
		return false
	}

	isRunning := opts.IsAppRunningFunc
	if isRunning == nil {
		isRunning = is1PasswordDesktopRunning
	}
	return isRunning()
}

func argsHasSkipBiometricFlag(args []string) bool {
	for _, raw := range args {
		a := strings.TrimSpace(raw)
		if a == "--" {
			return false
		}
		switch {
		case a == "-h" || a == "--help" || a == "-v" || a == "--version":
			return true
		case a == "--session" || strings.HasPrefix(a, "--session="):
			return true
		}
	}
	return false
}

func firstOpSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if a == "" {
			continue
		}
		if a == "--" {
			return ""
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") {
				switch a {
				case "--account", "--session", "--config", "--encoding", "--format", "--vault":
					i++
				}
			}
			continue
		}
		return strings.ToLower(a)
	}
	return ""
}

type desktopSettingsState struct {
	exists     bool
	parsed     bool
	unreadable bool
	cliEnabled bool
}

func readDesktopSettings(path string) desktopSettingsState {
	if path == "" {
		return desktopSettingsState{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return desktopSettingsState{exists: false}
		}
		if errors.Is(err, os.ErrPermission) {
			return desktopSettingsState{unreadable: true}
		}
		// File exists (or container path exists) but couldn't be read for another reason.
		if _, statErr := os.Stat(path); statErr == nil {
			return desktopSettingsState{exists: true, parsed: false, unreadable: true}
		}
		return desktopSettingsState{exists: false}
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return desktopSettingsState{exists: true, parsed: false}
	}
	enabled := false
	if v, ok := raw["developers.cliSharedLockState.enabled"]; ok {
		if b, isBool := v.(bool); isBool {
			enabled = b
		}
	}
	return desktopSettingsState{
		exists:     true,
		parsed:     true,
		cliEnabled: enabled,
	}
}

func resolveOpConfigPath(home string, envMap map[string]string) string {
	if dir := strings.TrimSpace(envMap["OP_CONFIG_DIR"]); dir != "" {
		return filepath.Join(dir, "config")
	}
	if xdg := strings.TrimSpace(envMap["XDG_CONFIG_HOME"]); xdg != "" {
		return filepath.Join(xdg, "op", "config")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "op", "config")
}

func hasStandaloneOpAccounts(configPath string) bool {
	if configPath == "" {
		return false
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return false
	}
	var parsed struct {
		Accounts []json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return false
	}
	return len(parsed.Accounts) > 0
}

func is1PasswordDesktopRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	pgrepBin := "/usr/bin/pgrep"
	if _, err := os.Stat(pgrepBin); err != nil {
		pgrepBin = "pgrep"
	}
	out, err := exec.CommandContext(ctx, pgrepBin, "-x", "1Password").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			m[kv[:idx]] = kv[idx+1:]
		}
	}
	return m
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// DetectInteractivePrompt inspects stderr or hidden PTY output from official `op`
// and detects interactive CLI prompts that would otherwise hang indefinitely in a
// non-interactive background PTY.
func DetectInteractivePrompt(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	cleaned := ansiEscapeRe.ReplaceAllString(raw, "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	lower := strings.ToLower(cleaned)

	switch {
	case strings.Contains(lower, "no accounts configured") ||
		strings.Contains(lower, "there are no accounts") ||
		strings.Contains(lower, "do you want to add an account") ||
		strings.Contains(lower, "add an account manually") ||
		strings.Contains(lower, "enter the sign-in address") ||
		strings.Contains(lower, "enter your secret key"):
		return "未检测到 1Password 桌面端 CLI 集成或已登录账号，请先打开 1Password 登录并在「设置 → 开发者」中开启「与 1Password CLI 集成」", true
	case strings.Contains(lower, "enter the password for") ||
		strings.Contains(lower, "enter your account password") ||
		strings.Contains(lower, "enter your master password") ||
		strings.Contains(lower, "please enter your password"):
		return "1Password CLI 正在等待终端输入主密码（未连接桌面端集成），请确认 1Password 桌面端已打开解锁并开启「与 1Password CLI 集成」", true
	case strings.Contains(lower, "select account") ||
		strings.Contains(lower, "select an account") ||
		strings.Contains(lower, "choose an account") ||
		strings.Contains(lower, "use the arrow keys to navigate"):
		return "1Password CLI 需要交互选择账号，请先在 1Password 桌面端确认账号状态后重试", true
	default:
		return "", false
	}
}
