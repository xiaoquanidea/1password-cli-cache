package sshagent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

const (
	managedMarker   = "# managed by 1password-cli-cache"
	origLinePrefix  = "# op-cache-orig: "
	blockStartMark  = "# >>> 1password-cli-cache ssh-agent >>>"
	blockEndMark    = "# <<< 1password-cli-cache ssh-agent <<<"

	// ModeMatch uses OpenSSH `Match exec` so SSH automatically falls back to 1Password
	// whenever the App/daemon is not running, crashed, or killed.
	ModeMatch = "match"
	// ModeDirect uses a plain `Host *` IdentityAgent block compatible with non-OpenSSH
	// clients such as trzsz-ssh (tssh) that do not evaluate `Match exec`. Clean daemon
	// stop atomically replaces agent.sock with a failover symlink to upstream 1Password.
	ModeDirect = "direct"
)

// DefaultUpstreamSocket returns 1Password's official macOS SSH Agent socket path.
func DefaultUpstreamSocket() string {
	home, err := config.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Group Containers", "2BUA8C4S2C.com.1password", "t", "agent.sock")
}

// DefaultSSHConfigPath returns ~/.ssh/config.
func DefaultSSHConfigPath() string {
	home, err := config.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// ProxySocketPath derives the SSH Agent proxy socket path beside the cache daemon socket.
func ProxySocketPath(daemonSockPath string) string {
	return filepath.Join(filepath.Dir(daemonSockPath), "agent.sock")
}

// ExpandHome expands leading ~/ in a path.
func ExpandHome(p string) string {
	s := strings.TrimSpace(strings.Trim(p, `"`))
	if strings.HasPrefix(s, "~/") {
		if home, err := config.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, s[2:])
		}
	}
	return s
}

// ContractHome replaces $HOME prefix with ~/ for clean ~/.ssh/config formatting.
func ContractHome(p string) string {
	home, err := config.UserHomeDir()
	if err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(os.PathSeparator)) {
			return "~/" + strings.TrimPrefix(p, home+string(os.PathSeparator))
		}
	}
	return p
}

// InstallFailoverSymlink atomically replaces proxySock with a symlink pointing directly to
// upstreamSock (1Password's official agent.sock), ensuring zero SSH downtime whenever the
// cache daemon is stopped or disabled.
func InstallFailoverSymlink(proxySock, upstreamSock string) error {
	if proxySock == "" || upstreamSock == "" {
		return nil
	}
	upstream := ExpandHome(upstreamSock)
	if upstream == "" || upstream == proxySock {
		return nil
	}
	dir := filepath.Dir(proxySock)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmpLink := fmt.Sprintf("%s.failover-%d.tmp", proxySock, os.Getpid())
	_ = os.Remove(tmpLink)
	if err := os.Symlink(upstream, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, proxySock); err != nil {
		_ = os.Remove(tmpLink)
		// Fallback to remove + symlink if rename over existing socket failed.
		_ = os.Remove(proxySock)
		return os.Symlink(upstream, proxySock)
	}
	return nil
}

// PeekUpstreamFromSSHConfig reads ~/.ssh/config (read-only) to discover an existing
// wildcard IdentityAgent socket path that is not proxySock itself.
func PeekUpstreamFromSSHConfig(sshConfigPath, proxySock string) string {
	if sshConfigPath == "" {
		return ""
	}
	raw, err := os.ReadFile(sshConfigPath)
	if err != nil {
		return ""
	}
	return peekUpstreamFromContent(string(raw), proxySock)
}

func peekUpstreamFromContent(content, proxySock string) string {
	proxyExpanded := ExpandHome(proxySock)
	lines := strings.Split(content, "\n")
	inWildcardOrGlobal := true
	inManagedBlock := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == blockStartMark {
			inManagedBlock = true
			continue
		}
		if inManagedBlock {
			if trim == blockEndMark {
				inManagedBlock = false
			}
			continue
		}
		if strings.HasPrefix(trim, origLinePrefix) {
			origLine := strings.TrimSpace(strings.TrimPrefix(trim, origLinePrefix))
			if val := ExpandHome(parseIdentityAgentValue(origLine)); val != "" && !strings.EqualFold(val, "none") && val != proxyExpanded {
				return val
			}
			continue
		}
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		fields := fieldsWithoutComment(trim)
		if len(fields) == 0 {
			continue
		}
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
			inWildcardOrGlobal = len(fields) == 2 && fields[1] == "*"
			continue
		}
		if len(fields) >= 1 && strings.EqualFold(fields[0], "Match") {
			inWildcardOrGlobal = false
			continue
		}
		if inWildcardOrGlobal && strings.EqualFold(fields[0], "IdentityAgent") && !strings.Contains(line, managedMarker) {
			if val := ExpandHome(parseIdentityAgentValue(trim)); val != "" && !strings.EqualFold(val, "none") && val != proxyExpanded {
				return val
			}
		}
	}
	return ""
}

func shellHomePath(p string) string {
	c := ContractHome(p)
	if strings.HasPrefix(c, "~/") {
		return "$HOME/" + c[2:]
	}
	if c == "~" {
		return "$HOME"
	}
	return p
}

func buildMatchExecBlock(proxySock string) []string {
	proxyDisplay := ContractHome(proxySock)
	quotedProxy := fmt.Sprintf("%q", proxyDisplay)
	safeShellPath := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(shellHomePath(proxySock))
	// Only route SSH to the cache proxy when the macOS App AND cache daemon are both running
	// and agent.sock is a live Unix socket (not a failover symlink). If the App is not running,
	// crashed, or was force-killed, Match exec returns non-zero and OpenSSH falls straight
	// through to the user's untouched 1Password IdentityAgent below.
	matchCmd := fmt.Sprintf(
		`test ! -L \"%s\" && test -S \"%s\" && pgrep -xq 1PasswordCLICache && pgrep -fq '[1]password-cli-cache daemon'`,
		safeShellPath, safeShellPath,
	)
	return []string{
		blockStartMark,
		fmt.Sprintf(`Match exec "%s"`, matchCmd),
		fmt.Sprintf("  IdentityAgent %s", quotedProxy),
		blockEndMark,
	}
}

func buildDirectBlock(proxySock string) []string {
	proxyDisplay := ContractHome(proxySock)
	quotedProxy := fmt.Sprintf("%q", proxyDisplay)
	// Plain `Host *` block placed before the user's `Host *` (first-match-wins in OpenSSH,
	// trzsz-ssh / tssh, and Go ssh_config parsers) without modifying the user's original
	// 1Password IdentityAgent line. On daemon stop, agent.sock becomes a failover symlink
	// directly to 1Password's upstream socket; disabling or uninstalling removes this block.
	return []string{
		blockStartMark,
		"Host *",
		fmt.Sprintf("  IdentityAgent %s", quotedProxy),
		blockEndMark,
	}
}

func stripManagedContent(content string) (string, bool) {
	if !strings.Contains(content, managedMarker) && !strings.Contains(content, blockStartMark) {
		return content, false
	}

	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inAddedBlock := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)

		if trim == blockStartMark {
			inAddedBlock = true
			continue
		}
		if inAddedBlock {
			if trim == blockEndMark {
				inAddedBlock = false
			}
			continue
		}

		// Backward compatibility with legacy inline `# op-cache-orig:` format.
		if strings.HasPrefix(trim, origLinePrefix) {
			indent := leadingWhitespace(line)
			orig := strings.TrimPrefix(trim, origLinePrefix)
			out = append(out, indent+orig)
			if i+1 < len(lines) && strings.Contains(lines[i+1], managedMarker) {
				i++
			}
			continue
		}
		if strings.Contains(line, managedMarker) {
			continue
		}
		out = append(out, line)
	}

	return strings.Join(out, "\n"), true
}

// EnableSSHConfig inserts a conditional `Match exec` block into ~/.ssh/config right before
// the user's `Host *` (or global IdentityAgent) without modifying or commenting out their
// original 1Password IdentityAgent line.
func EnableSSHConfig(sshConfigPath, proxySock string) (detectedUpstream string, err error) {
	return EnableSSHConfigWithMode(sshConfigPath, proxySock, ModeMatch)
}

// EnableSSHConfigWithMode inserts either a conditional `Match exec` block (ModeMatch, default)
// or a plain `Host *` block (ModeDirect, compatible with tssh and other non-OpenSSH clients)
// right before the user's `Host *` (or global IdentityAgent). Calling RestoreSSHConfig removes
// either block losslessly.
func EnableSSHConfigWithMode(sshConfigPath, proxySock, mode string) (detectedUpstream string, err error) {
	if sshConfigPath == "" || proxySock == "" {
		return "", nil
	}

	var content string
	modePerm := os.FileMode(0o600)
	if info, statErr := os.Stat(sshConfigPath); statErr == nil {
		modePerm = info.Mode().Perm()
		if raw, rerr := os.ReadFile(sshConfigPath); rerr == nil {
			content = string(raw)
		}
	}

	// Normalize by stripping any existing managed block (or legacy inline markers) first so
	// repeated calls or mode switches are idempotent and keep the user's original config untouched.
	clean, _ := stripManagedContent(content)
	detectedUpstream = peekUpstreamFromContent(clean, proxySock)

	var block []string
	if strings.EqualFold(strings.TrimSpace(mode), ModeDirect) {
		block = buildDirectBlock(proxySock)
	} else {
		block = buildMatchExecBlock(proxySock)
	}

	var out string
	if clean == "" {
		out = strings.Join(block, "\n") + "\n"
	} else {
		lines := strings.Split(clean, "\n")
		insertIdx := -1
		insertBeforeGlobal := false
		inGlobal := true
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") {
				continue
			}
			fields := fieldsWithoutComment(trim)
			if len(fields) == 0 {
				continue
			}
			if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
				inGlobal = false
				if len(fields) == 2 && fields[1] == "*" {
					insertIdx = i
					break
				}
				continue
			}
			if len(fields) >= 1 && strings.EqualFold(fields[0], "Match") {
				inGlobal = false
				continue
			}
			if inGlobal && strings.EqualFold(fields[0], "IdentityAgent") {
				insertIdx = i
				insertBeforeGlobal = true
				break
			}
		}

		// When inserting above a bare top-level global IdentityAgent (no preceding Host *),
		// emit a closing `Host *` inside the managed block before blockEndMark so:
		//   - in ModeMatch: subsequent global directives are NOT swallowed into Match exec
		//   - in ModeDirect: non-OpenSSH parsers don't merge both IdentityAgent lines into one Host * block
		if insertBeforeGlobal && len(block) >= 2 {
			closed := make([]string, 0, len(block)+1)
			closed = append(closed, block[:len(block)-1]...)
			closed = append(closed, "Host *")
			closed = append(closed, block[len(block)-1])
			block = closed
		}

		updated := make([]string, 0, len(lines)+len(block))
		if insertIdx >= 0 {
			updated = append(updated, lines[:insertIdx]...)
			updated = append(updated, block...)
			updated = append(updated, lines[insertIdx:]...)
		} else if len(lines) > 0 && lines[len(lines)-1] == "" {
			// File ended with trailing newline: splice block right before trailing empty element.
			updated = append(updated, lines[:len(lines)-1]...)
			updated = append(updated, block...)
			updated = append(updated, "")
		} else {
			updated = append(updated, lines...)
			updated = append(updated, block...)
		}
		out = strings.Join(updated, "\n")
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
	}

	if out == content {
		return detectedUpstream, nil
	}
	if err := writeFileAtomic(sshConfigPath, []byte(out), modePerm); err != nil {
		return detectedUpstream, err
	}
	return detectedUpstream, nil
}

// RestoreSSHConfig cleanly removes the managed Match exec block (and any legacy inline
// markers) from ~/.ssh/config, restoring the file byte-for-byte to the user's original config.
func RestoreSSHConfig(sshConfigPath string) error {
	if sshConfigPath == "" {
		return nil
	}
	info, err := os.Stat(sshConfigPath)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(sshConfigPath)
	if err != nil {
		return err
	}
	result, changed := stripManagedContent(string(raw))
	if !changed {
		return nil
	}
	return writeFileAtomic(sshConfigPath, []byte(result), info.Mode().Perm())
}

// IsSSHConfigManaged reports whether ~/.ssh/config currently contains a 1password-cli-cache SSH Agent rule.
func IsSSHConfigManaged(sshConfigPath string) bool {
	return SSHConfigMode(sshConfigPath) != ""
}

// SSHConfigMode reports the active managed routing mode in ~/.ssh/config ("match", "direct", or "").
func SSHConfigMode(sshConfigPath string) string {
	if sshConfigPath == "" {
		return ""
	}
	raw, err := os.ReadFile(sshConfigPath)
	if err != nil {
		return ""
	}
	s := string(raw)
	if start := strings.Index(s, blockStartMark); start >= 0 {
		sub := s[start:]
		if end := strings.Index(sub, blockEndMark); end >= 0 {
			sub = sub[:end]
		}
		for _, line := range strings.Split(sub, "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "Match ") || strings.HasPrefix(trim, "match ") {
				return ModeMatch
			}
			if strings.HasPrefix(trim, "Host ") || strings.HasPrefix(trim, "host ") {
				return ModeDirect
			}
		}
		return ModeMatch
	}
	if strings.Contains(s, managedMarker) {
		return ModeDirect
	}
	return ""
}

func parseIdentityAgentValue(trimmedLine string) string {
	// Strip inline comment outside quotes if any
	rest := trimmedLine
	if len(rest) < len("IdentityAgent") {
		return ""
	}
	rest = strings.TrimSpace(rest[len("IdentityAgent"):])
	rest = strings.TrimPrefix(rest, "=")
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, `"`) {
		if end := strings.Index(rest[1:], `"`); end >= 0 {
			return rest[1 : 1+end]
		}
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func fieldsWithoutComment(trimmedLine string) []string {
	inQuote := false
	for i := 0; i < len(trimmedLine); i++ {
		if trimmedLine[i] == '"' {
			inQuote = !inQuote
		} else if trimmedLine[i] == '#' && !inQuote {
			trimmedLine = trimmedLine[:i]
			break
		}
	}
	return strings.Fields(trimmedLine)
}

func leadingWhitespace(s string) string {
	for i, r := range s {
		if r != ' ' && r != '\t' {
			return s[:i]
		}
	}
	return ""
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ssh-config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if perm == 0 {
		perm = 0o600
	}
	_ = tmp.Chmod(perm)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
