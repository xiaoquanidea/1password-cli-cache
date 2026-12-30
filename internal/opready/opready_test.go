package opready

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckWithOptions_AllStates(t *testing.T) {
	t.Run("op_missing_and_app_missing", func(t *testing.T) {
		dir := t.TempDir()
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{filepath.Join(dir, "Applications", "1Password.app")},
			SettingsPath:     filepath.Join(dir, "missing", "settings.json"),
			OpConfigPath:     filepath.Join(dir, ".config", "op", "config"),
			FindOpFunc:       func() (string, error) { return "", errors.New("not found") },
			IsAppRunningFunc: func() bool { return false },
		})
		if st.Ready || st.Code != CodeOpMissing {
			t.Fatalf("expected op_missing, got %+v", st)
		}
		if st.OpInstalled || st.AppInstalled {
			t.Fatalf("expected both op and app uninstalled, got %+v", st)
		}
		if !strings.Contains(st.ActionHint, "1password-cli") || !strings.Contains(st.ActionHint, "1password ") {
			t.Fatalf("expected combined install hint, got %q", st.ActionHint)
		}
	})

	t.Run("op_missing_with_app_ready", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "op-config"),
			FindOpFunc:       func() (string, error) { return "", errors.New("not found") },
			IsAppRunningFunc: func() bool { return true },
		})
		if st.Ready || st.Code != CodeOpMissing {
			t.Fatalf("expected op_missing, got %+v", st)
		}
		if !st.AppInstalled || !st.AppInitialized || !st.AppRunning || !st.CLIIntegrationEnabled {
			t.Fatalf("expected desktop flags populated even when op missing, got %+v", st)
		}
	})

	t.Run("app_missing", func(t *testing.T) {
		dir := t.TempDir()
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{filepath.Join(dir, "no-app")},
			SettingsPath:     filepath.Join(dir, "no-settings.json"),
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return false },
		})
		if st.Ready || st.Code != CodeAppMissing || st.AuthMode != "desktop_app" {
			t.Fatalf("expected app_missing, got %+v", st)
		}
		if !st.OpInstalled || st.AppInstalled {
			t.Fatalf("unexpected install flags: %+v", st)
		}
	})

	t.Run("app_not_setup", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     filepath.Join(dir, "no-settings.json"),
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return false },
		})
		if st.Ready || st.Code != CodeAppNotSetup {
			t.Fatalf("expected app_not_setup, got %+v", st)
		}
		if !st.AppInstalled || st.AppInitialized || st.CLIIntegrationEnabled {
			t.Fatalf("unexpected flags: %+v", st)
		}
	})

	t.Run("cli_integration_disabled_explicit_false", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"developers.cliSharedLockState.enabled": false}`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return true },
		})
		if st.Ready || st.Code != CodeCLIIntegrationDisabled {
			t.Fatalf("expected cli_integration_disabled, got %+v", st)
		}
		if !st.AppInstalled || !st.AppInitialized || !st.AppRunning || st.CLIIntegrationEnabled {
			t.Fatalf("unexpected flags: %+v", st)
		}
	})

	t.Run("cli_integration_disabled_key_absent", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"appearance.theme": "dark"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return true },
		})
		if st.Ready || st.Code != CodeCLIIntegrationDisabled {
			t.Fatalf("expected cli_integration_disabled when key absent, got %+v", st)
		}
	})

	t.Run("app_not_running", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return false },
		})
		if st.Ready || st.Code != CodeAppNotRunning {
			t.Fatalf("expected app_not_running, got %+v", st)
		}
		if !st.CLIIntegrationEnabled || st.AppRunning {
			t.Fatalf("unexpected flags: %+v", st)
		}
	})

	t.Run("desktop_ready", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return true },
		})
		if !st.Ready || st.Code != CodeReady || st.AuthMode != "desktop_app" {
			t.Fatalf("expected ready desktop_app, got %+v", st)
		}
	})

	t.Run("malformed_settings_conservative_allow", func(t *testing.T) {
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{not-valid-json`), 0o600); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return true },
		})
		if !st.Ready || st.Code != CodeReady {
			t.Fatalf("expected conservative allow when settings.json unreadable/malformed, got %+v", st)
		}
	})

	t.Run("directory_permission_denied_conservative_allow_when_app_installed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0000 directory permissions")
		}
		dir := t.TempDir()
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		lockedDir := filepath.Join(dir, "locked-container")
		if err := os.MkdirAll(lockedDir, 0o700); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(lockedDir, "settings.json")
		if err := os.WriteFile(settingsPath, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lockedDir, 0o000); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(lockedDir, 0o700) }()

		st := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{appDir},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return true },
		})
		if !st.Ready || st.Code != CodeReady || !st.SettingsUnreadable {
			t.Fatalf("expected conservative allow with SettingsUnreadable=true on directory EACCES/EPERM when app installed, got %+v", st)
		}

		// When app is NOT installed and NOT running, directory permission error must NOT falsely mark AppInstalled.
		stMissing := CheckWithOptions(Options{
			HomeDir:          dir,
			AppPaths:         []string{filepath.Join(dir, "missing.app")},
			SettingsPath:     settingsPath,
			OpConfigPath:     filepath.Join(dir, "no-op-config"),
			FindOpFunc:       func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc: func() bool { return false },
		})
		if stMissing.Ready || stMissing.Code != CodeAppMissing || stMissing.AppInstalled {
			t.Fatalf("expected app_missing without false AppInstalled on locked dir, got %+v", stMissing)
		}
	})
}

func TestCheckWithOptions_HeadlessAndCustomModes(t *testing.T) {
	dir := t.TempDir()
	baseOpts := Options{
		HomeDir:          dir,
		AppPaths:         []string{filepath.Join(dir, "no-app")},
		SettingsPath:     filepath.Join(dir, "no-settings.json"),
		OpConfigPath:     filepath.Join(dir, "no-op-config"),
		FindOpFunc:       func() (string, error) { return "/tmp/fake-op", nil },
		IsAppRunningFunc: func() bool { return false },
	}

	t.Run("custom_bin", func(t *testing.T) {
		opts := baseOpts
		opts.Env = []string{"OP_REAL_BIN=/tmp/fake-op"}
		st := CheckWithOptions(opts)
		if !st.Ready || st.AuthMode != "custom_bin" {
			t.Fatalf("expected ready custom_bin, got %+v", st)
		}
	})

	t.Run("service_account", func(t *testing.T) {
		opts := baseOpts
		opts.Env = []string{"OP_SERVICE_ACCOUNT_TOKEN=ops_dummy_token_for_unit_test"}
		st := CheckWithOptions(opts)
		if !st.Ready || st.AuthMode != "service_account" {
			t.Fatalf("expected ready service_account, got %+v", st)
		}
	})

	t.Run("session_env", func(t *testing.T) {
		opts := baseOpts
		opts.Env = []string{"OP_SESSION_my=dummy_session_token"}
		st := CheckWithOptions(opts)
		if !st.Ready || st.AuthMode != "session" {
			t.Fatalf("expected ready session, got %+v", st)
		}
	})

	t.Run("standalone_cli_accounts", func(t *testing.T) {
		opCfg := filepath.Join(dir, "op-config.json")
		if err := os.WriteFile(opCfg, []byte(`{"accounts":[{"shorthand":"my"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts
		opts.OpConfigPath = opCfg
		st := CheckWithOptions(opts)
		if !st.Ready || st.AuthMode != "standalone_cli" {
			t.Fatalf("expected ready standalone_cli, got %+v", st)
		}
	})

	t.Run("empty_accounts_null_does_not_bypass", func(t *testing.T) {
		opCfg := filepath.Join(dir, "op-config-empty.json")
		if err := os.WriteFile(opCfg, []byte(`{"accounts":null}`), 0o600); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts
		opts.OpConfigPath = opCfg
		st := CheckWithOptions(opts)
		if st.Ready || st.Code != CodeAppMissing {
			t.Fatalf("expected app_missing when accounts is null, got %+v", st)
		}
	})
}

func TestDetectInteractivePrompt(t *testing.T) {
	positives := []string{
		"No accounts configured for use with 1Password CLI.\nDo you want to add an account manually now? [Y/n] ",
		"\x1b[1mEnter the sign-in address for your 1Password account:\x1b[0m ",
		"Enter the password for alice@example.com at my.1password.com: ",
		"Select account (use the arrow keys to navigate):",
		"Select an account to use:",
		"Choose an account:",
		"There are no accounts configured for use with 1Password CLI.",
	}
	for _, s := range positives {
		msg, ok := DetectInteractivePrompt(s)
		if !ok || msg == "" {
			t.Errorf("expected interactive prompt detection for %q", s)
		}
	}

	negatives := []string{
		"",
		`[{"id":"v1","name":"Personal"}]`,
		"[ERROR] 2026/12/25 18:00:00 authorization prompt dismissed",
		"vault list completed",
	}
	for _, s := range negatives {
		if msg, ok := DetectInteractivePrompt(s); ok {
			t.Errorf("unexpected prompt match for %q -> %q", s, msg)
		}
	}
}

func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	found := false
	val := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, prefix); ok {
			found = true
			val = v
		}
	}
	return val, found
}

func TestApplyBiometricUnlockEnv(t *testing.T) {
	readyDesktop := Status{Ready: true, Code: CodeReady, AuthMode: "desktop_app"}

	t.Run("desktop_app_injects_true_when_unset", func(t *testing.T) {
		orig := []string{"HOME=/tmp/u", "PATH=/usr/bin"}
		got := readyDesktop.ApplyBiometricUnlockEnv(orig)
		if v, ok := envLookup(got, "OP_BIOMETRIC_UNLOCK_ENABLED"); !ok || v != "true" {
			t.Fatalf("expected OP_BIOMETRIC_UNLOCK_ENABLED=true, got %v", got)
		}
		if _, ok := envLookup(orig, "OP_BIOMETRIC_UNLOCK_ENABLED"); ok {
			t.Fatalf("must not mutate caller slice")
		}
	})

	t.Run("desktop_app_replaces_empty_value", func(t *testing.T) {
		got := readyDesktop.ApplyBiometricUnlockEnv([]string{"HOME=/tmp/u", "OP_BIOMETRIC_UNLOCK_ENABLED="})
		if v, ok := envLookup(got, "OP_BIOMETRIC_UNLOCK_ENABLED"); !ok || v != "true" {
			t.Fatalf("expected empty OP_BIOMETRIC_UNLOCK_ENABLED replaced with true, got %v", got)
		}
		count := 0
		for _, kv := range got {
			if strings.HasPrefix(kv, "OP_BIOMETRIC_UNLOCK_ENABLED=") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("expected single OP_BIOMETRIC_UNLOCK_ENABLED entry, got %v", got)
		}
	})

	t.Run("desktop_app_respects_explicit_false_and_true", func(t *testing.T) {
		for _, explicit := range []string{"false", "0", "true", "1"} {
			got := readyDesktop.ApplyBiometricUnlockEnv([]string{"OP_BIOMETRIC_UNLOCK_ENABLED=" + explicit})
			if v, ok := envLookup(got, "OP_BIOMETRIC_UNLOCK_ENABLED"); !ok || v != explicit {
				t.Fatalf("expected explicit %q preserved, got %v", explicit, got)
			}
		}
	})

	t.Run("non_desktop_and_unready_modes_never_inject", func(t *testing.T) {
		cases := []Status{
			{Ready: true, Code: CodeReady, AuthMode: "service_account"},
			{Ready: true, Code: CodeReady, AuthMode: "session"},
			{Ready: true, Code: CodeReady, AuthMode: "standalone_cli"},
			{Ready: true, Code: CodeReady, AuthMode: "custom_bin"},
			{Ready: false, Code: CodeCLIIntegrationDisabled, AuthMode: "desktop_app"},
			{Ready: false, Code: CodeAppNotRunning, AuthMode: "desktop_app"},
		}
		for _, st := range cases {
			got := st.ApplyBiometricUnlockEnv([]string{"HOME=/tmp/u"})
			if _, ok := envLookup(got, "OP_BIOMETRIC_UNLOCK_ENABLED"); ok {
				t.Fatalf("mode=%q ready=%v must not inject OP_BIOMETRIC_UNLOCK_ENABLED, got %v", st.AuthMode, st.Ready, got)
			}
		}
	})
}

func TestNeedsBiometricEnvFallbackWithOptions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0000 directory permissions")
	}

	dir := t.TempDir()
	readableSettings := filepath.Join(dir, "readable-settings.json")
	if err := os.WriteFile(readableSettings, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	lockedDir := filepath.Join(dir, "locked")
	if err := os.MkdirAll(lockedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockedSettings := filepath.Join(lockedDir, "settings.json")
	if err := os.WriteFile(lockedSettings, []byte(`{"developers.cliSharedLockState.enabled": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(lockedDir, 0o700) }()

	standaloneCfg := filepath.Join(dir, "standalone-op-config.json")
	if err := os.WriteFile(standaloneCfg, []byte(`{"accounts":[{"shorthand":"my"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	missingCfg := filepath.Join(dir, "missing-op-config.json")

	t.Run("readable_settings_skips_without_running_probe", func(t *testing.T) {
		probed := false
		got := NeedsBiometricEnvFallbackWithOptions(Options{
			HomeDir:      dir,
			SettingsPath: readableSettings,
			OpConfigPath: missingCfg,
			IsAppRunningFunc: func() bool {
				probed = true
				return true
			},
		}, []string{"read", "op://Work/DB/password"})
		if got || probed {
			t.Fatalf("readable settings.json must return false immediately without spawning pgrep: got=%v probed=%v", got, probed)
		}
	})

	t.Run("tcc_eperm_and_running_desktop_returns_true", func(t *testing.T) {
		got := NeedsBiometricEnvFallbackWithOptions(Options{
			HomeDir:          dir,
			SettingsPath:     lockedSettings,
			OpConfigPath:     missingCfg,
			IsAppRunningFunc: func() bool { return true },
		}, []string{"item", "get", "Prod DB", "--format=json"})
		if !got {
			t.Fatalf("expected true when settings.json is EACCES/EPERM and 1Password Desktop is running")
		}
	})

	t.Run("tcc_eperm_with_global_flags_before_subcommand", func(t *testing.T) {
		got := NeedsBiometricEnvFallbackWithOptions(Options{
			HomeDir:          dir,
			SettingsPath:     lockedSettings,
			OpConfigPath:     missingCfg,
			IsAppRunningFunc: func() bool { return true },
		}, []string{"--account", "my", "read", "op://Work/DB/password"})
		if !got {
			t.Fatalf("expected true for --account my read ...")
		}

		// Account management commands must never be forced into biometric desktop mode.
		for _, blocked := range [][]string{
			{"signin"},
			{"--account", "my", "signin"},
			{"signout"},
			{"account", "add"},
			{"--version"},
			{"help"},
		} {
			if NeedsBiometricEnvFallbackWithOptions(Options{
				HomeDir:          dir,
				SettingsPath:     lockedSettings,
				OpConfigPath:     missingCfg,
				IsAppRunningFunc: func() bool { return true },
			}, blocked) {
				t.Fatalf("expected false for excluded command %v", blocked)
			}
		}
	})

	t.Run("guards_respect_explicit_env_headless_and_standalone", func(t *testing.T) {
		cases := []struct {
			name    string
			env     []string
			opCfg   string
			running bool
		}{
			{"explicit_false", []string{"OP_BIOMETRIC_UNLOCK_ENABLED=false"}, missingCfg, true},
			{"explicit_true", []string{"OP_BIOMETRIC_UNLOCK_ENABLED=true"}, missingCfg, true},
			{"service_account", []string{"OP_SERVICE_ACCOUNT_TOKEN=ops_test"}, missingCfg, true},
			{"session_env", []string{"OP_SESSION_my=sess_test"}, missingCfg, true},
			{"custom_real_bin", []string{"OP_REAL_BIN=/tmp/fake-op"}, missingCfg, true},
			{"standalone_accounts", nil, standaloneCfg, true},
			{"desktop_not_running", nil, missingCfg, false},
		}
		for _, tc := range cases {
			got := NeedsBiometricEnvFallbackWithOptions(Options{
				HomeDir:          dir,
				Env:              tc.env,
				SettingsPath:     lockedSettings,
				OpConfigPath:     tc.opCfg,
				IsAppRunningFunc: func() bool { return tc.running },
			}, []string{"read", "op://Work/DB/password"})
			if got {
				t.Fatalf("case %q expected false, got true", tc.name)
			}
		}
	})

	t.Run("skip_settings_probe_never_touches_tcc_and_respects_flags", func(t *testing.T) {
		// Even with an unreadable settings.json path, SkipSettingsProbe=true succeeds without reading it.
		appDir := filepath.Join(dir, "1Password.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		st := CheckWithOptions(Options{
			HomeDir:           dir,
			AppPaths:          []string{appDir},
			SettingsPath:      lockedSettings,
			OpConfigPath:      missingCfg,
			SkipSettingsProbe: true,
			FindOpFunc:        func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc:  func() bool { return true },
		})
		if !st.Ready || st.Code != CodeReady || st.AuthMode != "desktop_app" || st.SettingsUnreadable {
			t.Fatalf("expected clean ready without touching settings.json, got %+v", st)
		}

		// Stopped desktop app is still detected cleanly without probing settings.json.
		stStopped := CheckWithOptions(Options{
			HomeDir:           dir,
			AppPaths:          []string{appDir},
			SettingsPath:      lockedSettings,
			OpConfigPath:      missingCfg,
			SkipSettingsProbe: true,
			FindOpFunc:        func() (string, error) { return "/opt/homebrew/bin/op", nil },
			IsAppRunningFunc:  func() bool { return false },
		})
		if stStopped.Ready || stStopped.Code != CodeAppNotRunning {
			t.Fatalf("expected app_not_running with SkipSettingsProbe=true, got %+v", stStopped)
		}

		// NeedsBiometricEnvFallbackWithOptions with SkipSettingsProbe=true injects for normal commands...
		if !NeedsBiometricEnvFallbackWithOptions(Options{
			HomeDir:           dir,
			SettingsPath:      readableSettings,
			OpConfigPath:      missingCfg,
			SkipSettingsProbe: true,
			IsAppRunningFunc:  func() bool { return true },
		}, []string{"item", "get", "Prod DB"}) {
			t.Fatalf("expected true when SkipSettingsProbe=true and desktop app is running")
		}

		// ...and skips explicit --session / --help / -h / --version / -v flags.
		for _, skipped := range [][]string{
			{"item", "get", "--help"},
			{"read", "-h"},
			{"--version"},
			{"-v"},
			{"item", "get", "Prod DB", "--session", "tok123"},
			{"--session=tok123", "read", "op://Work/DB/password"},
		} {
			if NeedsBiometricEnvFallbackWithOptions(Options{
				HomeDir:           dir,
				SettingsPath:      lockedSettings,
				OpConfigPath:      missingCfg,
				SkipSettingsProbe: true,
				IsAppRunningFunc:  func() bool { return true },
			}, skipped) {
				t.Fatalf("expected false for flag-skipped args %v", skipped)
			}
		}
	})
}
