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
		if !st.Ready || st.Code != CodeReady {
			t.Fatalf("expected conservative allow on directory EACCES/EPERM when app installed, got %+v", st)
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
