package sshagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnableDirectModeAndModeSwitching(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	proxySock := filepath.Join(dir, "agent.sock")

	orig := strings.Join([]string{
		"Host mybox",
		"  HostName 10.0.0.5",
		"",
		"Host * # 1Password default",
		`  IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"`,
		"",
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Enable direct mode (Host * compatible with tssh)
	upstream, err := EnableSSHConfigWithMode(cfgPath, proxySock, ModeDirect)
	if err != nil {
		t.Fatalf("EnableSSHConfigWithMode(direct): %v", err)
	}
	if !strings.Contains(upstream, "2BUA8C4S2C.com.1password") {
		t.Fatalf("expected upstream 1Password socket detected, got %q", upstream)
	}
	if gotMode := SSHConfigMode(cfgPath); gotMode != ModeDirect {
		t.Fatalf("SSHConfigMode = %q, want %q", gotMode, ModeDirect)
	}
	rawDirect, _ := os.ReadFile(cfgPath)
	sDirect := string(rawDirect)
	if strings.Contains(sDirect, "Match exec") {
		t.Fatalf("direct mode must not emit Match exec:\n%s", sDirect)
	}
	if !strings.Contains(sDirect, "Host *\n  IdentityAgent ") {
		t.Fatalf("direct mode must emit Host * IdentityAgent block:\n%s", sDirect)
	}
	// Block must appear BEFORE user's `Host * # 1Password default`
	if strings.Index(sDirect, blockStartMark) > strings.Index(sDirect, "Host * # 1Password default") {
		t.Fatalf("managed block must precede user's Host * (with inline comment):\n%s", sDirect)
	}

	// 2. Switch direct -> match idempotently
	if _, err := EnableSSHConfigWithMode(cfgPath, proxySock, ModeMatch); err != nil {
		t.Fatalf("switch to match: %v", err)
	}
	if gotMode := SSHConfigMode(cfgPath); gotMode != ModeMatch {
		t.Fatalf("SSHConfigMode after switch = %q, want %q", gotMode, ModeMatch)
	}

	// 3. Lossless restore matches original byte-for-byte
	if err := RestoreSSHConfig(cfgPath); err != nil {
		t.Fatalf("RestoreSSHConfig: %v", err)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(after) != orig {
		t.Fatalf("restore mismatch:\nGOT:\n%s\nWANT:\n%s", string(after), orig)
	}
}

func TestGlobalIdentityAgentClosingHostWildcard(t *testing.T) {
	dir := t.TempDir()
	proxySock := filepath.Join(dir, "agent.sock")
	orig := `IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
ServerAliveInterval 60
`
	for _, mode := range []string{ModeMatch, ModeDirect} {
		cfgPath := filepath.Join(dir, "config-"+mode)
		if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := EnableSSHConfigWithMode(cfgPath, proxySock, mode); err != nil {
			t.Fatalf("EnableSSHConfigWithMode(%s): %v", mode, err)
		}
		raw, _ := os.ReadFile(cfgPath)
		s := string(raw)
		if !strings.Contains(s, "\nHost *\n"+blockEndMark+"\nIdentityAgent ") {
			t.Fatalf("mode %s must emit closing Host * before original global IdentityAgent:\n%s", mode, s)
		}
		if err := RestoreSSHConfig(cfgPath); err != nil {
			t.Fatalf("restore(%s): %v", mode, err)
		}
		after, _ := os.ReadFile(cfgPath)
		if string(after) != orig {
			t.Fatalf("restore(%s) mismatch:\nGOT:\n%q\nWANT:\n%q", mode, string(after), orig)
		}
	}
}

func TestParseGitCoreSSHCommand(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".gitconfig")
	content := `[user]
	name = Alice
[core]
	editor = vim
	sshCommand = "/usr/bin/ssh" # force OpenSSH
[pull]
	rebase = true
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := parseGitCoreSSHCommand(p); got != "/usr/bin/ssh" {
		t.Fatalf("parseGitCoreSSHCommand = %q, want /usr/bin/ssh", got)
	}
}
