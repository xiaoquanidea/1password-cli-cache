package cache

import (
	"os"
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

func TestReadProcessArgvSysctlSelf(t *testing.T) {
	args, ok := readProcessArgvSysctl(os.Getpid())
	if !ok || len(args) == 0 {
		t.Fatalf("expected readProcessArgvSysctl(self) to succeed, got ok=%v args=%v", ok, args)
	}
	if args[0] != os.Args[0] {
		t.Fatalf("argv[0] mismatch: got %q want %q", args[0], os.Args[0])
	}
}

func TestExtractSafeSSHHost(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		exactArgv bool
		want      string
	}{
		{"simple alias", []string{"ssh", "pve", "uptime"}, true, "pve"},
		{"user at host with remote cmd", []string{"ssh", "-o", "SendEnv=GIT_PROTOCOL", "git@github.com", "git-receive-pack", "'org/secret-repo.git'"}, false, "github.com"},
		{"double dash before destination", []string{"/usr/bin/ssh", "-o", "BatchMode=yes", "--", "git@gitlab.example.com", "git-upload-pack", "repo"}, false, "gitlab.example.com"},
		{"attached and combined flags (exact argv)", []string{"ssh", "-4vT", "-p2222", "-i/Users/alice/.ssh/id", "-vl", "root", "docker.lan", "echo secret=123"}, true, "docker.lan"},
		{"openssh 9.2+ -P tag option skipped", []string{"ssh", "-P", "prod_tag", "github.com"}, true, "github.com"},
		{"exact argv preserves spaced -o option safely", []string{"ssh", "-o", "User alice", "pve"}, true, "pve"},
		{"ps fallback rejects split -o without =", []string{"ssh", "-o", "User", "alice", "pve"}, false, ""},
		{"ps fallback rejects spaced -i path", []string{"ssh", "-i", "/tmp/my", "secret_key", "pve"}, false, ""},
		{"tssh unknown --long-flag without = fails closed", []string{"tssh", "--proxy", "jump", "prod"}, true, ""},
		{"tssh --long-flag=val skipped safely", []string{"tssh", "--proxy=jump", "prod"}, true, "prod"},
		{"ssh url strips userinfo port path query", []string{"ssh", "ssh://alice:topsecret@git.example.com:2222/org/repo?token=xyz"}, true, "git.example.com"},
		{"ipv6 bracketed", []string{"ssh", "root@[2001:db8::1]"}, true, "2001:db8::1"},
		{"rejects non-ipv6 colon secret:token", []string{"ssh", "secret:token"}, true, ""},
		{"rejects host:port without scheme", []string{"ssh", "example.com:2222"}, true, ""},
		{"rejects suspicious host with spaces or query", []string{"ssh", "host?secret=1"}, true, ""},
		{"no destination", []string{"ssh", "-V"}, true, ""},
	}
	for _, tc := range cases {
		if got := extractSafeSSHHost(tc.args, tc.exactArgv); got != tc.want {
			t.Errorf("%s: extractSafeSSHHost(%v, exact=%v) = %q, want %q", tc.name, tc.args, tc.exactArgv, got, tc.want)
		}
	}
}

func TestExtractSafeRemoteHostFromTransfer(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		args      []string
		exactArgv bool
		want      string
	}{
		{"scp upload strips path and user (exact argv)", "scp", []string{"scp", "-P", "2222", "-i", "/key", "./secret.txt", "root@nas:/srv/private/file"}, true, "nas"},
		{"scp ps fallback rejects -i path ambiguity", "scp", []string{"scp", "-i", "/tmp/my", "secret:key", "root@nas:/srv/file"}, false, ""},
		{"scp ipv6 remote", "scp", []string{"scp", "local.bin", "root@[2001:db8::2]:/tmp/out"}, true, "2001:db8::2"},
		{"rsync strips rsh option and path (exact argv)", "rsync", []string{"rsync", "-avz", "-e", "ssh -L 127.0.0.1:8080:internal:443", "./dist/", "deploy@prod-web:/var/www/app"}, true, "prod-web"},
		{"rsync ps fallback rejects split -e", "rsync", []string{"rsync", "-avz", "-e", "ssh", "-L", "127.0.0.1:8080:internal:443", "./dist/", "deploy@prod-web:/var/www/app"}, false, ""},
		{"rsync rejects unknown long option without =", "rsync", []string{"rsync", "--usermap", "admin:1000", "./a", "deploy@prod:/app"}, true, ""},
		{"sftp bare host", "sftp", []string{"sftp", "-P", "2222", "alice@backup.lan"}, false, "backup.lan"},
		{"sftp host with path", "sftp", []string{"sftp", "alice@backup.lan:/exports/db"}, false, "backup.lan"},
		{"local paths only", "rsync", []string{"rsync", "-a", "./a", "/tmp/b"}, true, ""},
	}
	for _, tc := range cases {
		if got := extractSafeRemoteHostFromTransfer(tc.tool, tc.args, tc.exactArgv); got != tc.want {
			t.Errorf("%s: extractSafeRemoteHostFromTransfer(%q, %v, exact=%v) = %q, want %q", tc.name, tc.tool, tc.args, tc.exactArgv, got, tc.want)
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
				{comm: "ssh", args: []string{"ssh", "-o", "SendEnv=GIT_PROTOCOL", "git@github.com", "git-receive-pack", "'owner/repo.git'"}, exactArgv: true},
				{comm: "git", args: []string{"git", "push", "-u", "origin", "feat/branch"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "agy"},
				{comm: "orca-provider-exec"},
			},
			want: sshagent.CallerContext{Caller: "AGY · Git", Command: "git push", Target: "github.com"},
		},
		{
			name: "AGY direct ssh command to host alias",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "pve", "cat /etc/hostname"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "agy"},
			},
			want: sshagent.CallerContext{Caller: "AGY · ssh", Command: "ssh", Target: "pve"},
		},
		{
			name: "AGY git push via gh CLI intermediate launcher",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "git@github.com", "git-receive-pack", "'o/r'"}, exactArgv: true},
				{comm: "git", args: []string{"git", "push", "origin", "main"}, exactArgv: true},
				{comm: "gh"},
				{comm: "zsh"},
				{comm: "agy"},
			},
			want: sshagent.CallerContext{Caller: "AGY · Git", Command: "git push", Target: "github.com"},
		},
		{
			name: "Claude ssh via make intermediate launcher",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "prod", "systemctl restart app"}, exactArgv: true},
				{comm: "make"},
				{comm: "zsh"},
				{comm: "claude"},
			},
			want: sshagent.CallerContext{Caller: "Claude · ssh", Command: "ssh", Target: "prod"},
		},
		{
			name: "Unknown launcher without known top-level app falls back cleanly",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "prod", "uptime"}, exactArgv: true},
				{comm: "make"},
				{comm: "cron"},
			},
			want: sshagent.CallerContext{Caller: "make · ssh", Command: "ssh", Target: "prod"},
		},
		{
			name: "Orca non-AGY git fetch",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "git@gitlab.internal", "git-upload-pack", "team/app"}, exactArgv: true},
				{comm: "git-remote-ssh"},
				{comm: "git", args: []string{"git", "-C", "/tmp/w", "fetch", "origin"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "Orca Agents"},
			},
			want: sshagent.CallerContext{Caller: "Orca · Git", Command: "git fetch", Target: "gitlab.internal"},
		},
		{
			name: "Rex terminal ssh",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-p", "22", "root@docker"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "rex"},
			},
			want: sshagent.CallerContext{Caller: "Rex · ssh", Command: "ssh", Target: "docker"},
		},
		{
			name: "AGY python script running rsync",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-l", "deploy", "prod-web", "rsync --server"}, exactArgv: true},
				{comm: "rsync", args: []string{"rsync", "-avz", "./dist/", "deploy@prod-web:/var/www"}, exactArgv: true},
				{comm: "python3", args: []string{"python3", "/Users/xiao/scripts/deploy.py", "--prod"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "agy"},
			},
			want: sshagent.CallerContext{Caller: "AGY · deploy.py", Command: "rsync", Target: "prod-web"},
		},
		{
			name: "Claude git commit SSH signing",
			chain: []procSnapshot{
				{comm: "ssh-keygen", args: []string{"ssh-keygen", "-Y", "sign", "-n", "git"}, exactArgv: true},
				{comm: "git", args: []string{"git", "commit", "-S", "-m", "feat: update"}, exactArgv: true},
				{comm: "zsh"},
				{comm: "claude"},
			},
			want: sshagent.CallerContext{Caller: "Claude · Git", Command: "git sign", Target: ""},
		},
		{
			name: "Terminal scp transfer",
			chain: []procSnapshot{
				{comm: "ssh", args: []string{"ssh", "-x", "-oForwardAgent=no", "root@nas", "scp -t /data"}, exactArgv: true},
				{comm: "scp", args: []string{"scp", "backup.tar.gz", "root@nas:/data/"}, exactArgv: true},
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
	if got := friendlyAppName("goland"); got != "GoLand" {
		t.Fatalf("expected GoLand, got %q", got)
	}
}
