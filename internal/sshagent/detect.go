package sshagent

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

// SSHClientInfo summarizes the active `ssh` binary resolved from PATH and git's SSH config.
type SSHClientInfo struct {
	Path          string `json:"path,omitempty"`
	ResolvedPath  string `json:"resolved_path,omitempty"`
	Kind          string `json:"kind,omitempty"` // "openssh", "tssh", "other", ""
	Version       string `json:"version,omitempty"`
	GitSSHCommand string `json:"git_ssh_command,omitempty"`
}

// DetectSSHClient inspects PATH's `ssh` binary and git's effective SSH command without
// invoking `/usr/bin/git` (which would trigger Apple's CLT install dialog on CLT-less Macs).
func DetectSSHClient() SSHClientInfo {
	var info SSHClientInfo
	if p, err := exec.LookPath("ssh"); err == nil && p != "" {
		info.Path = p
		if realP, rerr := filepath.EvalSymlinks(p); rerr == nil && realP != "" {
			info.ResolvedPath = realP
		} else {
			info.ResolvedPath = p
		}
		info.Kind, info.Version = classifySSHBinary(p, info.ResolvedPath)
	}
	info.GitSSHCommand = detectGitSSHCommand()
	return info
}

func classifySSHBinary(path, resolved string) (kind, version string) {
	base := strings.ToLower(filepath.Base(resolved))
	if strings.Contains(base, "tssh") || strings.Contains(base, "trzsz") {
		ver := probeSSHVersion(path)
		return "tssh", ver
	}
	ver := probeSSHVersion(path)
	lowerVer := strings.ToLower(ver)
	if strings.Contains(lowerVer, "openssh") {
		return "openssh", ver
	}
	if strings.Contains(lowerVer, "trzsz") || strings.Contains(lowerVer, "tssh") {
		return "tssh", ver
	}
	if resolved == "/usr/bin/ssh" {
		return "openssh", ver
	}
	return "other", ver
}

func probeSSHVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, "-V").CombinedOutput()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// ProbeOpenSSHIdentityAgent runs `/usr/bin/ssh -G <host>` (falling back to PATH `ssh`)
// with a short timeout to read the effective IdentityAgent evaluated by OpenSSH.
// Only call this in `doctor` or explicit non-fast diagnostics (it executes Match exec).
func ProbeOpenSSHIdentityAgent(host string) string {
	if host == "" {
		host = "github.com"
	}
	bin := "/usr/bin/ssh"
	if _, err := os.Stat(bin); err != nil {
		var lerr error
		bin, lerr = exec.LookPath("ssh")
		if lerr != nil {
			return ""
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-G", host).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trim), "identityagent ") {
			return strings.TrimSpace(trim[len("identityagent "):])
		}
	}
	return ""
}

// detectGitSSHCommand checks GIT_SSH_COMMAND / GIT_SSH env vars and parses
// ~/.gitconfig / $XDG_CONFIG_HOME/git/config directly in Go to read core.sshCommand.
func detectGitSSHCommand() string {
	if v := strings.TrimSpace(os.Getenv("GIT_SSH_COMMAND")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("GIT_SSH")); v != "" {
		return v
	}
	var candidates []string
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "git", "config"))
	} else if home, err := config.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".config", "git", "config"))
	}
	if home, err := config.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".gitconfig"))
	}
	// Later files override earlier ones (Git global precedence: ~/.gitconfig overrides XDG).
	result := ""
	for _, p := range candidates {
		if val := parseGitCoreSSHCommand(p); val != "" {
			result = val
		}
	}
	return result
}

func parseGitCoreSSHCommand(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	inCore := false
	val := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			inCore = (sec == "core")
			continue
		}
		if !inCore {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "sshcommand") {
			// Strip inline comments outside quotes and unquote.
			v = stripGitConfigComment(strings.TrimSpace(v))
			val = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return val
}

func stripGitConfigComment(s string) string {
	inQuote := false
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inQuote = !inQuote
		} else if !inQuote && (s[i] == '#' || s[i] == ';') {
			return s[:i]
		}
	}
	return s
}
