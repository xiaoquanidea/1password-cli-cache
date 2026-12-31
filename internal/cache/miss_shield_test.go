package cache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestIsAgentProcessChainSnapshots(t *testing.T) {
	cases := []struct {
		name  string
		chain []procSnapshot
		want  bool
	}{
		{
			name: "AGY inside Orca PTY with nested npm/node",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "zsh"},
				{comm: "node"},
				{comm: "/opt/homebrew/bin/agy"},
				{comm: "/Applications/Orca.app/Contents/MacOS/orca-provider-exec"},
			},
			want: true,
		},
		{
			name: "Claude Code spawning python script",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "python3"},
				{comm: "claude"},
			},
			want: true,
		},
		{
			name: "Codex CLI",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "sh"},
				{comm: "codex"},
			},
			want: true,
		},
		{
			name: "Human interactive Ghostty terminal",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "-zsh"},
				{comm: "/Applications/Ghostty.app/Contents/MacOS/ghostty"},
			},
			want: false,
		},
		{
			name: "Human manual terminal tab inside Orca terminal host (even under Orca.app)",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "-zsh"},
				{comm: "orca-terminal-host"},
				{comm: "/Applications/Orca.app/Contents/MacOS/Orca"},
			},
			want: false,
		},
		{
			name: "AGY running inside Orca terminal host is still recognized as AI agent",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "zsh"},
				{comm: "/opt/homebrew/bin/agy"},
				{comm: "orca-terminal-host"},
				{comm: "/Applications/Orca.app/Contents/MacOS/Orca"},
			},
			want: true,
		},
		{
			name: "Orca Agents with space in process name",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "zsh"},
				{comm: "/Users/xiao/Library/Application Support/orca/app.noindex/Orca Agents.app/Contents/MacOS/Orca Agents"},
			},
			want: true,
		},
		{
			name: "Unrelated binary containing cline substring is not misclassified",
			chain: []procSnapshot{
				{comm: "op"},
				{comm: "incline"},
			},
			want: false,
		},
		{
			name: "Go test binary stops traversal before outer agent",
			chain: []procSnapshot{
				{comm: "cache.test"},
				{comm: "go"},
				{comm: "agy"},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAgentProcessChainSnapshots(tc.chain); got != tc.want {
				t.Fatalf("isAgentProcessChainSnapshots(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestDaemonSnapshotMissShieldPolicies(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.SnapshotMissPolicy = config.SnapshotMissPolicyAgents
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	t.Setenv("OP_CACHE_CONFIG", cfgPath)

	dir, err := os.MkdirTemp("/tmp", "opms-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")
	d := NewDaemonWithConfig(sock, cfg)
	agentFlag := false
	d.agentDetector = func(int) bool { return agentFlag }
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	itemJSON := []byte(`{"id":"item-1","title":"HGJ LDAP · blue.bot","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","type":"CONCEALED","value":"secret"}]}`)
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		TTLSeconds: 3600,
		Categories: []string{"Login"},
		VaultsRaw:  json.RawMessage(`[{"id":"v1","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{{
			ID: "item-1", Title: "HGJ LDAP · blue.bot", VaultID: "v1", VaultName: "Personal", Category: "LOGIN",
			SummaryJSON: json.RawMessage(`{"id":"item-1","title":"HGJ LDAP · blue.bot","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`),
		}},
		ItemFullJSONs: map[string][]byte{"item-1": itemJSON},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// 1. Default policy "agents": interactive human terminal (NonInteractive=false, agentFlag=false) -> falls back as Miss
	outHuman, err := client.AcquireWithOptions(AcquireOptions{
		Key:            "k-human-unknown-vault",
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		NonInteractive: false,
	})
	if err != nil || outHuman.Result != AcquireMiss || outHuman.MissReason != "unknown_vault" {
		t.Fatalf("interactive human terminal should fall back on agents policy, got %+v err=%v", outHuman, err)
	}
	client.Abort("k-human-unknown-vault", outHuman.Token)

	stBefore := mustStatus(t, client)
	missesBefore := stBefore.Misses

	// 2. Default policy "agents": AI agent inside PTY (NonInteractive=false, agentFlag=true) -> DENIED with 0 miss count increment!
	agentFlag = true
	outAgent, err := client.AcquireWithOptions(AcquireOptions{
		Key:            "k-agent-unknown-vault",
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		NonInteractive: false,
	})
	if err != nil || outAgent.Result != AcquireDenied || outAgent.MissReason != "unknown_vault" {
		t.Fatalf("AI agent must be denied on unknown_vault, got %+v err=%v", outAgent, err)
	}
	if !strings.Contains(outAgent.DenyMessage, "Personal") {
		t.Fatalf("expected available vaults hint in DenyMessage, got %q", outAgent.DenyMessage)
	}

	// 3. Default policy "agents": non-TTY script (NonInteractive=true, agentFlag=false) -> DENIED
	agentFlag = false
	outScript, err := client.AcquireWithOptions(AcquireOptions{
		Key:            "k-script-typo",
		Args:           []string{"read", "op://Personal/HGJ LDAP blue.bot/password"},
		NonInteractive: true,
	})
	if err != nil || outScript.Result != AcquireDenied || outScript.MissReason != "item_not_found" {
		t.Fatalf("non-TTY script must be denied on item_not_found, got %+v err=%v", outScript, err)
	}
	if !strings.Contains(outScript.DenyMessage, "HGJ LDAP · blue.bot") {
		t.Fatalf("expected similar title hint in DenyMessage, got %q", outScript.DenyMessage)
	}

	// Verify blocked events recorded cleanly and did NOT inflate Misses
	stAfter := mustStatus(t, client)
	if stAfter.Misses != missesBefore {
		t.Fatalf("blocked events must not increment Misses: before=%d after=%d", missesBefore, stAfter.Misses)
	}
	blockedCount := 0
	for _, ev := range stAfter.RecentEvents {
		if ev.Outcome == "blocked" {
			blockedCount++
		}
	}
	if blockedCount < 2 {
		t.Fatalf("expected >=2 blocked events in RecentEvents, got %d (%+v)", blockedCount, stAfter.RecentEvents)
	}

	// 4. AllowMissFallback escape hatch overrides block even for AI agent
	agentFlag = true
	outEscape, err := client.AcquireWithOptions(AcquireOptions{
		Key:               "k-agent-escape",
		Args:              []string{"item", "list", "--vault", "BlueIce-Dev"},
		NonInteractive:    true,
		AllowMissFallback: true,
	})
	if err != nil || outEscape.Result != AcquireMiss {
		t.Fatalf("AllowMissFallback=true must allow fallback, got %+v err=%v", outEscape, err)
	}
	client.Abort("k-agent-escape", outEscape.Token)

	// 5. Switch policy to "strict" -> even interactive human terminal is denied
	cfg.SnapshotMissPolicy = config.SnapshotMissPolicyStrict
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo strict: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig strict: %v", err)
	}
	agentFlag = false
	outStrict, err := client.AcquireWithOptions(AcquireOptions{
		Key:            "k-strict-human",
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		NonInteractive: false,
	})
	if err != nil || outStrict.Result != AcquireDenied {
		t.Fatalf("strict policy must deny even interactive terminal, got %+v err=%v", outStrict, err)
	}

	// 6. Switch policy to "passthrough" -> even AI agent + non-TTY falls back
	cfg.SnapshotMissPolicy = config.SnapshotMissPolicyPassthrough
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo passthrough: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig passthrough: %v", err)
	}
	agentFlag = true
	outPass, err := client.AcquireWithOptions(AcquireOptions{
		Key:            "k-pass-agent",
		Args:           []string{"item", "list", "--vault", "BlueIce-Dev"},
		NonInteractive: true,
	})
	if err != nil || outPass.Result != AcquireMiss {
		t.Fatalf("passthrough policy must fall back, got %+v err=%v", outPass, err)
	}
	client.Abort("k-pass-agent", outPass.Token)
}

func mustStatus(t *testing.T, c *Client) *DaemonStats {
	t.Helper()
	st, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return st
}
