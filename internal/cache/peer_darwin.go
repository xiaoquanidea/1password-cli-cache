//go:build darwin

package cache

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type cachedCaller struct {
	name      string
	expiresAt time.Time
}

var (
	callerCacheMu sync.Mutex
	callerCache   = make(map[int]cachedCaller)
)

const (
	solLocal       = 0
	localPeerCred  = 0x001
	localPeerPID   = 0x002
)

// xucred matches macOS <sys/ucred.h> struct xucred.
type xucred struct {
	Version uint32
	UID     uint32
	Ngroups int16
	_       [2]byte
	Groups  [16]uint32
}

// peerPID returns the PID of the peer connected to a Unix domain socket, or 0 if unavailable.
func peerPID(conn net.Conn) int {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0
	}
	var pid int
	_ = raw.Control(func(fd uintptr) {
		if v, err := syscall.GetsockoptInt(int(fd), solLocal, localPeerPID); err == nil && v > 0 {
			pid = v
		}
	})
	return pid
}

// verifyPeerUID ensures the peer on a Unix domain socket runs as the current UID.
func verifyPeerUID(conn net.Conn) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a unix socket connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred xucred
	var optErr error
	err = raw.Control(func(fd uintptr) {
		length := uint32(unsafe.Sizeof(cred))
		_, _, errno := syscall.Syscall6(
			syscall.SYS_GETSOCKOPT,
			fd,
			solLocal,
			localPeerCred,
			uintptr(unsafe.Pointer(&cred)),
			uintptr(unsafe.Pointer(&length)),
			0,
		)
		if errno != 0 {
			optErr = errno
		}
	})
	if err != nil {
		return err
	}
	if optErr != nil {
		return optErr
	}
	if int(cred.UID) != os.Getuid() {
		return errors.New("unix socket peer UID mismatch")
	}
	return nil
}

// processAlive reports whether pid currently exists on the local host.
func processAlive(pid int) bool {
	if pid <= 0 {
		return true
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// resolveCallerName walks up the ancestor chain of pid to produce a concise,
// human-readable, strictly non-sensitive caller label (e.g. "Claude · drive.py",
// "AGY · Python", "Python (sync.py)", "zsh") instead of opaque "op" or bare "Python".
func resolveCallerName(pid int) string {
	if pid <= 0 {
		return "unknown"
	}
	now := time.Now()
	callerCacheMu.Lock()
	if cc, ok := callerCache[pid]; ok && now.Before(cc.expiresAt) {
		callerCacheMu.Unlock()
		return cc.name
	}
	callerCacheMu.Unlock()

	name := resolveCallerNameUncached(pid)
	callerCacheMu.Lock()
	if len(callerCache) > 256 {
		for k, v := range callerCache {
			if !now.Before(v.expiresAt) {
				delete(callerCache, k)
			}
		}
	}
	callerCache[pid] = cachedCaller{name: name, expiresAt: now.Add(2 * time.Second)}
	callerCacheMu.Unlock()
	return name
}

func resolveCallerNameUncached(pid int) string {
	cur := pid
	var fallback string
	var scriptTag string
	var interpreter string
	var parentApp string

	for depth := 0; depth < 8 && cur > 1; depth++ {
		// NOTE: On macOS, `comm=` is ONLY untruncated when it is the LAST column of `ps`.
		out, err := exec.Command("/bin/ps", "-ww", "-o", "ppid=,comm=", "-p", strconv.Itoa(cur)).Output()
		if err != nil {
			break
		}
		line := strings.TrimSpace(string(out))
		if line == "" {
			break
		}
		spIdx := strings.IndexAny(line, " \t")
		if spIdx < 0 {
			break
		}
		ppid, _ := strconv.Atoi(strings.TrimSpace(line[:spIdx]))
		fullComm := strings.TrimSpace(line[spIdx+1:])
		comm := filepath.Base(strings.TrimPrefix(fullComm, "-"))

		if comm != "" && comm != "op" && comm != "onepassword-cli-cache" {
			if fallback == "" {
				fallback = friendlyAppName(comm)
			}
			lower := strings.ToLower(comm)
			switch {
			case isShellName(lower):
				// Keep walking to find launching agent/app.
			case isInterpreterName(lower):
				if interpreter == "" {
					interpreter = friendlyAppName(comm)
				}
				if scriptTag == "" {
					if argsOut, aerr := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", strconv.Itoa(cur)).Output(); aerr == nil {
						scriptTag = extractSafeScriptLabel(strings.Fields(strings.TrimSpace(string(argsOut))))
					}
				}
				// Keep walking to check if an AI agent (Claude/AGY/Codex/Rex) launched this script.
			case isKnownAgentOrApp(lower):
				parentApp = friendlyAppName(comm)
				depth = 8 // found top-level caller
			default:
				if parentApp == "" && interpreter == "" {
					return friendlyAppName(comm)
				}
				if parentApp == "" {
					parentApp = friendlyAppName(comm)
					depth = 8
				}
			}
		}

		if ppid <= 1 || ppid == cur {
			break
		}
		cur = ppid
	}

	if parentApp != "" && scriptTag != "" {
		return parentApp + " · " + scriptTag
	}
	if parentApp != "" && interpreter != "" {
		return parentApp + " · " + interpreter
	}
	if parentApp != "" {
		return parentApp
	}
	if scriptTag != "" && interpreter != "" {
		return interpreter + " (" + scriptTag + ")"
	}
	if interpreter != "" {
		return interpreter
	}
	if fallback != "" {
		return fallback
	}
	return "op"
}

func isShellName(lower string) bool {
	switch lower {
	case "sh", "zsh", "bash", "fish", "dash", "login", "script", "env", "caffeinate", "timeout", "nohup":
		return true
	}
	return false
}

func isInterpreterName(lower string) bool {
	if strings.HasPrefix(lower, "python") || strings.HasPrefix(lower, "node") {
		return true
	}
	switch lower {
	case "ruby", "perl", "bun", "deno", "osascript", "uv":
		return true
	}
	return false
}

func isKnownAgentOrApp(lower string) bool {
	switch {
	case strings.Contains(lower, "claude"),
		strings.Contains(lower, "codex"),
		strings.Contains(lower, "antigravity"),
		lower == "agy",
		strings.Contains(lower, "grok"),
		strings.Contains(lower, "cursor"),
		strings.Contains(lower, "onepasswordclicache"),
		strings.Contains(lower, "rex"),
		lower == "terminal",
		strings.Contains(lower, "iterm"),
		lower == "warp",
		lower == "ghostty",
		lower == "alacritty":
		return true
	}
	return false
}

func friendlyAppName(comm string) string {
	lower := strings.ToLower(comm)
	switch {
	case lower == "onepasswordclicache":
		return "本应用"
	case lower == "agy" || strings.Contains(lower, "antigravity"):
		return "AGY"
	case strings.Contains(lower, "claude"):
		return "Claude"
	case strings.Contains(lower, "codex"):
		return "Codex"
	case strings.Contains(lower, "grok"):
		return "Grok"
	case strings.HasPrefix(lower, "python"):
		return "Python"
	default:
		return comm
	}
}

// extractSafeScriptLabel extracts ONLY a script filename (e.g. "drive.py") or python -m module tail
// from ps args, never leaking flags, paths, or inline code arguments.
func extractSafeScriptLabel(args []string) string {
	// Skip arg[0] which is the interpreter executable path itself.
	if len(args) <= 1 {
		return ""
	}
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if tok == "-c" || tok == "-e" || tok == "--eval" {
			// Inline code: never read the following code string.
			return ""
		}
		if tok == "-m" && i+1 < len(args) {
			mod := strings.TrimSpace(args[i+1])
			if mod != "" && !strings.ContainsAny(mod, " \t=") {
				parts := strings.Split(mod, ".")
				return truncateRunes(parts[len(parts)-1], 28)
			}
			return ""
		}
		// Skip common valued flags like `python3 -W ignore script.py` or `-X utf8`
		if tok == "-W" || tok == "-X" || tok == "--check-hash-based-pycs" {
			i++
			continue
		}
		// Skip `uv run` subcommand wrapper
		if tok == "run" && i == 1 {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		// Reject key=value tokens that might look like arguments rather than script paths.
		if strings.Contains(tok, "=") {
			continue
		}
		base := filepath.Base(tok)
		lowerBase := strings.ToLower(base)
		for _, ext := range []string{".py", ".js", ".ts", ".mjs", ".cjs", ".rb", ".sh", ".pl"} {
			if strings.HasSuffix(lowerBase, ext) {
				return truncateRunes(base, 32)
			}
		}
		// Also accept known binary-style entrypoints in bin/ (e.g. mcp-server-fetch)
		if strings.Contains(tok, "/bin/") && len(base) > 0 {
			return truncateRunes(base, 32)
		}
		break
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func disableCoreDumps() {
	_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})
}

func lockMemory(b []byte) {
	if len(b) > 0 {
		_ = syscall.Mlock(b)
	}
}

func verifySocketSecurity(sockPath string) error {
	uid := uint32(os.Getuid())
	dir := sockPath
	if idx := len(sockPath) - 1; idx > 0 {
		for idx >= 0 && sockPath[idx] != '/' {
			idx--
		}
		if idx > 0 {
			dir = sockPath[:idx]
		}
	}

	dInfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if dInfo.Mode()&os.ModeSymlink != 0 || !dInfo.IsDir() {
		return errors.New("socket directory is not a real directory")
	}
	if st, ok := dInfo.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return errors.New("socket directory is not owned by current user")
	}
	if dInfo.Mode().Perm()&0o077 != 0 {
		return errors.New("socket directory permissions are too permissive")
	}

	sInfo, err := os.Lstat(sockPath)
	if err != nil {
		return err
	}
	if sInfo.Mode()&os.ModeSymlink != 0 || sInfo.Mode()&os.ModeSocket == 0 {
		return errors.New("socket path is not a real unix socket")
	}
	if st, ok := sInfo.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return errors.New("socket file is not owned by current user")
	}
	if sInfo.Mode().Perm()&0o077 != 0 {
		return errors.New("socket file permissions are too permissive")
	}
	return nil
}
