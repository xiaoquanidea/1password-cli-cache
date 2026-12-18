package cache

import (
	"testing"

	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
)

func TestExtractSafeScriptLabel(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"python script", []string{"/opt/homebrew/bin/Python", "-u", "drive.py", "grok", "--secret=123"}, "drive.py"},
		{"python full path script", []string{"Python", "/Users/alice/scripts/sync_gitlab.py", "--verbose"}, "sync_gitlab.py"},
		{"python module", []string{"Python", "-B", "-m", "tests.integration.media.fresh_batch", "run"}, "fresh_batch"},
		{"python inline -c must not leak", []string{"python3", "-c", "import os; print('secret')"}, ""},
		{"node script", []string{"node", "/app/bin/worker.mjs"}, "worker.mjs"},
		{"mcp bin", []string{"python", "/Users/alice/.cache/uv/bin/mcp-server-fetch"}, "mcp-server-fetch"},
		{"bare interpreter", []string{"Python"}, ""},
	}
	for _, tc := range cases {
		if got := extractSafeScriptLabel(tc.args); got != tc.want {
			t.Errorf("%s: extractSafeScriptLabel(%v) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestExtractSafeSSHHost(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"simple alias", []string{"ssh", "pve", "uptime"}, "pve"},
		{"user at host with remote cmd", []string{"ssh", "-o", "SendEnv=GIT_PROTOCOL", "git@github.com", "git-receive-pack", "'org/secret-repo.git'"}, "github.com"},
		{"double dash before destination", []string{"/usr/bin/ssh", "-o", "BatchMode=yes", "--", "git@gitlab.example.com", "git-upload-pack", "repo"}, "gitlab.example.com"},
		{"attached and combined flags", []string{"ssh", "-4vT", "-p2222", "-i/Users/alice/.ssh/id", "-vl", "root", "docker.lan", "echo secret=123"}, "docker.lan"},
		{"ssh url strips userinfo port path query", []string{"ssh", "ssh://alice:topsecret@git.example.com:2222/org/repo?token=xyz"}, "git.example.com"},
		{"ipv6 bracketed", []string{"ssh", "root@[2001:db8::1]"}, "2001:db8::1"},
		{"rejects suspicious host with spaces or query", []string{"ssh", "host?secret=1"}, ""},
		{"no destination", []string{"ssh", "-V"}, ""},
	}
	for _, tc := range cases {
		if got := extractSafeSSHHost(tc.args); got != tc.want {
			t.Errorf("%s: extractSafeSSHHost(%v) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestExtractSafeRemoteHostFromTransfer(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args []string
		want string
	}{
		{"scp upload strips path and user", "scp", []string{"scp", "-P", "2222", "-i", "/key", "./secret.txt", "root@nas:/srv/private/file"}, "nas"},
		{"scp ipv6 remote", "scp", []string{"scp", "local.bin", "root@[2001:db8::2]:/tmp/out"}, "2001:db8::2"},
		{"rsync strips rsh option and path", "rsync", []string{"rsync", "-avz", "-e", "ssh -p 2222", "./dist/", "deploy@prod-web:/var/www/app"}, "prod-web"},
		{"sftp bare host", "sftp", []string{"sftp", "-P", "2222", "alice@backup.lan"}, "backup.lan"},
		{"sftp host with path", "sftp", []string{"sftp", "alice@backup.lan:/exports/db"}, "backup.lan"},
		{"local paths only", "rsync", []string{"rsync", "-a", "./a", "/tmp/b"}, ""},
	}
	for _, tc := range cases {
		if got := extractSafeRemoteHostFromTransfer(tc.tool, tc.args); got != tc.want {
			t.Errorf("%s: extractSafeRemoteHostFromTransfer(%q, %v) = %q, want %q", tc.name, tc.tool, tc.args, got, tc.want)
		}
	}
}

func TestExtractSafeGitSubcommand(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"git push with -C and -c", []string{"git", "-C", "/Users/alice/repo", "-c", "core.sshCommand=ssh", "push", "origin", "main"}, "push"},
		{"git fetch", []string{"git", "fetch", "--all"}, "fetch"},
		{"git pull", []string{"git", "--no-pager", "pull", "--ff-only"}, "pull"},
		{"git commit sign", []string{"git", "commit", "-S", "-m", "secret message"}, "commit"},
		{"non-whitelisted subcommand ignored", []string{"git", "config", "user.email", "a@b.com"}, ""},
	}
	for _, tc := range cases {
		if got := extractSafeGitSubcommand(tc.args); got != tc.want {
			t.Errorf("%s: extractSafeGitSubcommand(%v) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestInspectSSHProcessChain(t *testing.T) {
	cases := []struct {
		name  string
		chain []procSnapshot
		want  sshagent.CallerContext
	}{
		{
			name: "AGY git push to github",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-o", "SendEnv=GIT_PROTOCOL", "git@github.com", "git-receive-pack", "'owner/repo.git'"}},
				{comm: "git", args: []string{"git", "push", "-u", "origin", "feat/branch"}},
				{comm: "zsh"},
				{comm: "agy"},
				{comm: "orca-provider-exec"},
			},
			want: sshagent.CallerContext{Caller: "AGY · Git", Command: "git push", Target: "github.com"},
		},
		{
			name: "AGY direct ssh command to host alias",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "pve", "cat /etc/hostname"}},
				{comm: "zsh"},
				{comm: "agy"},
			},
			want: sshagent.CallerContext{Caller: "AGY · ssh", Command: "ssh", Target: "pve"},
		},
		{
			name: "Orca non-AGY git fetch",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "git@gitlab.internal", "git-upload-pack", "team/app"}},
				{comm: "git-remote-ssh"},
				{comm: "git", args: []string{"git", "-C", "/tmp/w", "fetch", "origin"}},
				{comm: "zsh"},
				{comm: "Orca Agents"},
			},
			want: sshagent.CallerContext{Caller: "Orca · Git", Command: "git fetch", Target: "gitlab.internal"},
		},
		{
			name: "Rex terminal ssh",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-p", "22", "root@docker"}},
				{comm: "zsh"},
				{comm: "rex"},
			},
			want: sshagent.CallerContext{Caller: "Rex · ssh", Command: "ssh", Target: "docker"},
		},
		{
			name: "AGY python script running rsync",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-l", "deploy", "prod-web", "rsync --server"}},
				{comm: "rsync", args: []string{"rsync", "-avz", "./dist/", "deploy@prod-web:/var/www"}},
				{comm: "python3", args: []string{"python3", "/Users/xiao/scripts/deploy.py", "--prod"}},
				{comm: "zsh"},
				{comm: "agy"},
			},
			want: sshagent.CallerContext{Caller: "AGY · deploy.py", Command: "rsync", Target: "prod-web"},
		},
		{
			name: "Claude git commit SSH signing",
			chain: []procSnapshot{
				{comm: "ssh-keygen", args: []string{"ssh-keygen", "-Y", "sign", "-n", "git"}},
				{comm: "git", args: []string{"git", "commit", "-S", "-m", "feat: update"}},
				{comm: "zsh"},
				{comm: "claude"},
			},
			want: sshagent.CallerContext{Caller: "Claude · Git", Command: "git sign", Target: ""},
		},
		{
			name: "Terminal scp transfer",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-x", "-oForwardAgent=no", "root@nas", "scp -t /data"}},
				{comm: "scp", args: []string{"scp", "backup.tar.gz", "root@nas:/data/"}},
				{comm: "zsh"},
				{comm: "Terminal"},
			},
			want: sshagent.CallerContext{Caller: "Terminal · scp", Command: "scp", Target: "nas"},
		},
		{
			name: "Empty chain falls back cleanly",
			chain: nil,
			want:  sshagent.CallerContext{Caller: "ssh", Command: "ssh-agent sign", Target: ""},
		},
	}
	for _, tc := range cases {
		got := inspectSSHProcessChain(tc.chain)
		if got != tc.want {
			t.Errorf("%s:\n got  = %+v\n want = %+v", tc.name, got, tc.want)
		}
	}

	// Ensure unrelated process names containing substrings like "fork" or "regex" are not misclassified.
	if isKnownAgentOrApp("forkexec") || isKnownAgentOrApp("regex-helper") || isKnownAgentOrApp("xcodebuild") {
		t.Fatalf("unrelated process names must not match isKnownAgentOrApp")
	}
}
