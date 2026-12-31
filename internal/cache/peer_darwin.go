//go:build darwin

package cache

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
)

type cachedCaller struct {
	name      string
	expiresAt time.Time
}

type cachedSSHCaller struct {
	ctx       sshagent.CallerContext
	expiresAt time.Time
}

type procSnapshot struct {
	comm      string
	args      []string
	exactArgv bool
}

type cachedAgentFlag struct {
	isAgent   bool
	expiresAt time.Time
}

var (
	callerCacheMu    sync.Mutex
	callerCache      = make(map[int]cachedCaller)
	sshCallerCache   = make(map[int]cachedSSHCaller)
	agentCallerCache = make(map[int]cachedAgentFlag)
)

const (
	solLocal       = 0
	localPeerCred  = 0x001
	localPeerPID   = 0x002
	ctlKern        = 1
	kernProcArgs2  = 49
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

// resolveSSHCallerContext walks up the ancestor chain of an SSH Agent peer PID to produce
// a strictly non-sensitive CallerContext describing who initiated the request, what kind of
// SSH/Git operation it is, and (when available) the sanitized destination host/alias.
func resolveSSHCallerContext(pid int) sshagent.CallerContext {
	fallback := sshagent.CallerContext{Caller: "ssh", Command: "ssh-agent sign"}
	if pid <= 0 {
		return fallback
	}
	now := time.Now()
	callerCacheMu.Lock()
	if cc, ok := sshCallerCache[pid]; ok && now.Before(cc.expiresAt) {
		callerCacheMu.Unlock()
		return cc.ctx
	}
	callerCacheMu.Unlock()

	chain := readProcessChain(pid, 12, func(lower string) bool {
		return isInterpreterName(lower) || isSSHToolName(lower) || isGitProcessName(lower)
	})
	ctx := inspectSSHProcessChain(chain)
	if ctx.Caller == "" {
		ctx.Caller = "ssh"
	}
	if ctx.Command == "" {
		ctx.Command = "ssh-agent sign"
	}

	callerCacheMu.Lock()
	if len(sshCallerCache) > 256 {
		for k, v := range sshCallerCache {
			if !now.Before(v.expiresAt) {
				delete(sshCallerCache, k)
			}
		}
	}
	sshCallerCache[pid] = cachedSSHCaller{ctx: ctx, expiresAt: now.Add(2 * time.Second)}
	callerCacheMu.Unlock()
	return ctx
}

// readProcessArgvSysctl reads the exact NUL-delimited argv slice of pid via macOS
// sysctl(CTL_KERN, KERN_PROCARGS2, pid), avoiding whitespace splitting ambiguity and
// fork/exec overhead. It stops strictly after argc arguments and never reads envp.
func readProcessArgvSysctl(pid int) ([]string, bool) {
	if pid <= 0 {
		return nil, false
	}
	mib := [3]int32{ctlKern, kernProcArgs2, int32(pid)}
	var n uintptr
	_, _, errno := syscall.Syscall6(
		syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		3,
		0,
		uintptr(unsafe.Pointer(&n)),
		0,
		0,
	)
	if errno != 0 || n < 4 || n > 1024*1024 {
		return nil, false
	}
	buf := make([]byte, n)
	_, _, errno = syscall.Syscall6(
		syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		3,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&n)),
		0,
		0,
	)
	if errno != 0 || n < 4 {
		return nil, false
	}
	buf = buf[:n]

	argc := int(int32(binary.LittleEndian.Uint32(buf[:4])))
	if argc <= 0 || argc > 4096 {
		return nil, false
	}
	// Skip exec_path C-string and trailing NUL padding before argv[0].
	rest := buf[4:]
	nul := bytes.IndexByte(rest, 0)
	if nul < 0 {
		return nil, false
	}
	rest = rest[nul:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}

	args := make([]string, 0, argc)
	for len(args) < argc && len(rest) > 0 {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			break
		}
		args = append(args, string(rest[:end]))
		rest = rest[end+1:]
	}
	if len(args) == 0 {
		return nil, false
	}
	return args, true
}

func splitFallbackPSArgs(argsLine, fullComm, baseComm string) []string {
	trimmed := strings.TrimSpace(argsLine)
	if trimmed == "" {
		return nil
	}
	// Strip argv[0] prefix cleanly when fullComm itself contains spaces (e.g. "/Applications/My App/...").
	if fullComm != "" && strings.HasPrefix(trimmed, fullComm) {
		rest := trimmed[len(fullComm):]
		if rest == "" {
			return []string{baseComm}
		}
		if rest[0] == ' ' || rest[0] == '\t' {
			fields := strings.Fields(rest)
			out := make([]string, 0, 1+len(fields))
			out = append(out, baseComm)
			out = append(out, fields...)
			return out
		}
	}
	return strings.Fields(trimmed)
}

func readProcessChain(pid int, maxDepth int, needArgs func(lowerComm string) bool) []procSnapshot {
	cur := pid
	chain := make([]procSnapshot, 0, maxDepth)
	for depth := 0; depth < maxDepth && cur > 1; depth++ {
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
		if comm != "" {
			snap := procSnapshot{comm: comm}
			lower := strings.ToLower(comm)
			if needArgs != nil && needArgs(lower) {
				if exactArgs, ok := readProcessArgvSysctl(cur); ok {
					snap.args = exactArgs
					snap.exactArgv = true
				} else if argsOut, aerr := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", strconv.Itoa(cur)).Output(); aerr == nil {
					snap.args = splitFallbackPSArgs(string(argsOut), fullComm, comm)
					snap.exactArgv = false
				}
			}
			chain = append(chain, snap)
			if isKnownAgentOrApp(lower) {
				break
			}
		}
		if ppid <= 1 || ppid == cur {
			break
		}
		cur = ppid
	}
	return chain
}

func inspectSSHProcessChain(chain []procSnapshot) sshagent.CallerContext {
	var (
		fallback      string
		sshTool       string
		sshHost       string
		isGit         bool
		gitSubcmd     string
		interpreter   string
		scriptTag     string
		parentApp     string
		unknownParent string
	)

	for _, p := range chain {
		comm := strings.TrimSpace(p.comm)
		if comm == "" || comm == "op" || comm == "1password-cli-cache" {
			continue
		}
		if fallback == "" {
			fallback = friendlyAppName(comm)
		}
		lower := strings.ToLower(comm)

		switch {
		case isShellName(lower):
			// Keep walking to find launching tool/agent/terminal.
		case isSSHToolName(lower):
			normTool := normalizeSSHTool(lower)
			// Prefer higher-level transfer tools (scp/sftp/rsync) over their child `ssh` transport.
			if sshTool == "" || (sshTool == "ssh" && (normTool == "scp" || normTool == "sftp" || normTool == "rsync")) {
				sshTool = normTool
			}
			if sshHost == "" && len(p.args) > 0 {
				switch normTool {
				case "ssh", "tssh", "autossh":
					sshHost = extractSafeSSHHost(p.args, p.exactArgv)
				case "scp", "sftp", "rsync":
					sshHost = extractSafeRemoteHostFromTransfer(normTool, p.args, p.exactArgv)
				}
			}
		case isGitProcessName(lower):
			isGit = true
			if lower == "git" && gitSubcmd == "" && len(p.args) > 0 {
				gitSubcmd = extractSafeGitSubcommand(p.args)
			}
		case isInterpreterName(lower):
			if interpreter == "" {
				interpreter = friendlyAppName(comm)
			}
			if scriptTag == "" && len(p.args) > 0 {
				scriptTag = extractSafeScriptLabel(p.args)
			}
		case isKnownAgentOrApp(lower):
			parentApp = friendlyAppName(comm)
			goto done
		default:
			// Remember the first unknown intermediate launcher (e.g. make, gh, cargo, tmux)
			// as a fallback only, and keep walking to discover the real top-level Agent/App.
			if unknownParent == "" {
				unknownParent = friendlyAppName(comm)
			}
		}
	}

done:
	if parentApp == "" && unknownParent != "" {
		parentApp = unknownParent
	}
	cmd := "ssh-agent sign"
	if isGit {
		switch {
		case sshTool == "ssh-keygen" || isGitSignSubcommand(gitSubcmd):
			cmd = "git sign"
		case isGitNetworkSubcommand(gitSubcmd):
			cmd = "git " + gitSubcmd
		default:
			cmd = "git ssh"
		}
	} else {
		switch sshTool {
		case "scp", "sftp", "rsync":
			cmd = sshTool
		case "ssh", "tssh", "autossh":
			cmd = "ssh"
		default:
			cmd = "ssh-agent sign"
		}
	}

	actionTool := ""
	switch {
	case scriptTag != "":
		actionTool = scriptTag
	case isGit:
		actionTool = "Git"
	case sshTool != "":
		actionTool = sshTool
	case interpreter != "":
		actionTool = interpreter
	default:
		actionTool = fallback
	}

	caller := ""
	switch {
	case parentApp != "" && actionTool != "" && !strings.EqualFold(parentApp, actionTool):
		caller = parentApp + " · " + actionTool
	case parentApp != "":
		caller = parentApp
	case scriptTag != "" && interpreter != "":
		caller = interpreter + " (" + scriptTag + ")"
	case actionTool != "":
		caller = actionTool
	default:
		caller = "ssh"
	}

	return sshagent.CallerContext{
		Caller:  caller,
		Command: cmd,
		Target:  sshHost,
	}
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

		if comm != "" && comm != "op" && comm != "1password-cli-cache" {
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

// isAIAgentComm reports whether a process basename belongs to an AI coding agent or
// automated agent runner (as opposed to interactive human terminal emulators like Terminal/iTerm2/Ghostty).
func isAIAgentComm(lower string) bool {
	switch {
	case lower == "agy",
		strings.Contains(lower, "antigravity"),
		strings.Contains(lower, "claude"),
		strings.Contains(lower, "codex"),
		strings.Contains(lower, "grok"),
		lower == "orca-provider-exec",
		lower == "orca",
		strings.Contains(lower, "orca-agent"),
		strings.Contains(lower, "orca agent"),
		strings.Contains(lower, "cursor"),
		strings.Contains(lower, "windsurf"),
		lower == "opencode",
		lower == "aider",
		lower == "cline" || strings.HasPrefix(lower, "cline-") || strings.Contains(lower, "cline_"),
		strings.Contains(lower, "copilot"),
		strings.HasSuffix(lower, "-mcp"),
		strings.HasSuffix(lower, "_mcp"):
		return true
	}
	return false
}

// isInteractiveTerminalHostComm reports whether a process basename is an explicit human
// interactive terminal host (stopping upward traversal before an enclosing app such as Orca).
func isInteractiveTerminalHostComm(lower string) bool {
	switch lower {
	case "orca-terminal-host":
		return true
	}
	return false
}

// isAgentProcessChainSnapshots inspects an ordered child->ancestor process chain and
// reports whether the caller was spawned by an AI agent or automated runner.
// Encountering a Go test binary (*.test) or an explicit interactive terminal host stops
// traversal so unit tests and manual terminal tabs remain unaffected by enclosing apps.
func isAgentProcessChainSnapshots(chain []procSnapshot) bool {
	for _, p := range chain {
		comm := filepath.Base(strings.TrimPrefix(strings.TrimSpace(p.comm), "-"))
		lower := strings.ToLower(comm)
		if lower == "" {
			continue
		}
		if strings.HasSuffix(lower, ".test") || isInteractiveTerminalHostComm(lower) {
			return false
		}
		if isAIAgentComm(lower) {
			return true
		}
	}
	return false
}

// isAgentProcessChain walks up the ancestor chain of pid (up to 16 levels) to determine
// whether the request originated from an AI agent (even when wrapped in a PTY or nested scripts).
func isAgentProcessChain(pid int) bool {
	if pid <= 0 {
		return false
	}
	now := time.Now()
	callerCacheMu.Lock()
	if cc, ok := agentCallerCache[pid]; ok && now.Before(cc.expiresAt) {
		callerCacheMu.Unlock()
		return cc.isAgent
	}
	callerCacheMu.Unlock()

	cur := pid
	chain := make([]procSnapshot, 0, 16)
	for depth := 0; depth < 16 && cur > 1; depth++ {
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
		chain = append(chain, procSnapshot{comm: fullComm})
		if ppid <= 1 || ppid == cur {
			break
		}
		cur = ppid
	}

	isAgent := isAgentProcessChainSnapshots(chain)
	callerCacheMu.Lock()
	if len(agentCallerCache) > 256 {
		for k, v := range agentCallerCache {
			if !now.Before(v.expiresAt) {
				delete(agentCallerCache, k)
			}
		}
	}
	agentCallerCache[pid] = cachedAgentFlag{isAgent: isAgent, expiresAt: now.Add(2 * time.Second)}
	callerCacheMu.Unlock()
	return isAgent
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
		lower == "orca" || strings.HasPrefix(lower, "orca-") || strings.HasPrefix(lower, "orca "),
		strings.Contains(lower, "cursor"),
		strings.Contains(lower, "windsurf"),
		lower == "code" || strings.HasPrefix(lower, "code ") || strings.Contains(lower, "visual studio code"),
		lower == "zed",
		strings.Contains(lower, "1passwordclicache"),
		lower == "rex" || strings.HasPrefix(lower, "rex-") || strings.HasPrefix(lower, "rex "),
		lower == "terminal",
		strings.Contains(lower, "iterm"),
		lower == "warp",
		lower == "ghostty",
		lower == "alacritty",
		strings.Contains(lower, "orbstack"),
		strings.Contains(lower, "goland"),
		strings.Contains(lower, "intellij"),
		strings.Contains(lower, "pycharm"),
		strings.Contains(lower, "webstorm"),
		lower == "fork",
		lower == "tower",
		strings.Contains(lower, "sourcetree"),
		strings.Contains(lower, "github desktop"):
		return true
	}
	return false
}

func friendlyAppName(comm string) string {
	lower := strings.ToLower(comm)
	switch {
	case lower == "1passwordclicache":
		return "本应用"
	case lower == "agy" || strings.Contains(lower, "antigravity"):
		return "AGY"
	case strings.Contains(lower, "claude"):
		return "Claude"
	case strings.Contains(lower, "codex"):
		return "Codex"
	case strings.Contains(lower, "grok"):
		return "Grok"
	case lower == "orca" || strings.HasPrefix(lower, "orca-") || strings.HasPrefix(lower, "orca "):
		return "Orca"
	case strings.Contains(lower, "cursor"):
		return "Cursor"
	case strings.Contains(lower, "windsurf"):
		return "Windsurf"
	case lower == "code" || strings.HasPrefix(lower, "code ") || strings.Contains(lower, "visual studio code"):
		return "VS Code"
	case lower == "zed":
		return "Zed"
	case strings.Contains(lower, "iterm"):
		return "iTerm2"
	case lower == "terminal":
		return "Terminal"
	case lower == "ghostty":
		return "Ghostty"
	case lower == "warp":
		return "Warp"
	case lower == "alacritty":
		return "Alacritty"
	case lower == "rex" || strings.HasPrefix(lower, "rex-") || strings.HasPrefix(lower, "rex "):
		return "Rex"
	case strings.Contains(lower, "orbstack"):
		return "OrbStack"
	case strings.Contains(lower, "goland"):
		return "GoLand"
	case strings.Contains(lower, "intellij"):
		return "IntelliJ IDEA"
	case strings.Contains(lower, "pycharm"):
		return "PyCharm"
	case strings.Contains(lower, "webstorm"):
		return "WebStorm"
	case lower == "fork":
		return "Fork"
	case lower == "tower":
		return "Tower"
	case strings.Contains(lower, "sourcetree"):
		return "SourceTree"
	case strings.Contains(lower, "github desktop"):
		return "GitHub Desktop"
	case strings.HasPrefix(lower, "python"):
		return "Python"
	default:
		return comm
	}
}

func isSSHToolName(lower string) bool {
	switch lower {
	case "ssh", "tssh", "ssh-keygen", "scp", "sftp", "rsync", "autossh":
		return true
	}
	return false
}

func normalizeSSHTool(lower string) string {
	switch lower {
	case "tssh", "ssh-keygen", "scp", "sftp", "rsync", "autossh":
		return lower
	default:
		return "ssh"
	}
}

func isGitProcessName(lower string) bool {
	return lower == "git" || strings.HasPrefix(lower, "git-")
}

func isGitNetworkSubcommand(sub string) bool {
	switch sub {
	case "push", "pull", "fetch", "clone", "ls-remote", "submodule":
		return true
	}
	return false
}

func isGitSignSubcommand(sub string) bool {
	switch sub {
	case "commit", "tag", "merge", "rebase", "cherry-pick", "revert":
		return true
	}
	return false
}

// extractSafeGitSubcommand extracts ONLY a whitelisted git subcommand from ps args,
// never reading repository URLs, credentials, branches, or commit messages.
func extractSafeGitSubcommand(args []string) string {
	if len(args) <= 1 {
		return ""
	}
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			return ""
		}
		if strings.HasPrefix(tok, "-") {
			switch tok {
			case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--exec-path", "--config-env", "--list-cmds":
				i++
			}
			continue
		}
		sub := strings.ToLower(strings.TrimSpace(tok))
		if isGitNetworkSubcommand(sub) || isGitSignSubcommand(sub) {
			return sub
		}
		return ""
	}
	return ""
}

// extractSafeSSHHost extracts ONLY the sanitized destination host/alias from an ssh/tssh
// command line (e.g. "github.com", "pve"), stripping usernames, URL credentials/paths,
// all option values (-i, -o, -J, -L, -P, etc.), and NEVER reading remote command arguments.
// When exactArgv is false (fallback ps whitespace-split args), ambiguous option values that
// may contain spaces (e.g. `-o "User alice"` or spaced `-i` paths) cause a conservative ""
// return so option values or usernames can never be mistaken for a destination host.
func extractSafeSSHHost(args []string, exactArgv bool) string {
	if len(args) <= 1 {
		return ""
	}
	// OpenSSH flags (including 9.2+ -P tag) that take a separate value argument.
	const sshValFlags = "BbcDEeFIiJLlmOoPpQRSWw"
	// Flags whose values frequently contain spaces (paths, ProxyCommand, key-value options)
	// and therefore cannot be safely parsed when argv was reconstructed via whitespace splitting.
	const psAmbiguousSSHFlags = "EFiISWJ"
	afterDD := false
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if !afterDD && tok == "--" {
			afterDD = true
			continue
		}
		if !afterDD && strings.HasPrefix(tok, "-") && len(tok) > 1 {
			if strings.HasPrefix(tok, "--") {
				// Long flags (e.g. tssh --proxy <val>): only skip safely when value is inline (`--k=v`).
				// Without `=`, we cannot tell if the next arg is a flag value or destination host.
				if !strings.Contains(tok, "=") {
					return ""
				}
				continue
			}
			for j := 1; j < len(tok); j++ {
				ch := tok[j]
				if strings.IndexByte(sshValFlags, ch) >= 0 {
					hasAttached := j < len(tok)-1
					if !exactArgv && strings.IndexByte(psAmbiguousSSHFlags, ch) >= 0 {
						return ""
					}
					if ch == 'o' {
						var optVal string
						if hasAttached {
							optVal = tok[j+1:]
						} else if i+1 < len(args) {
							optVal = args[i+1]
						} else {
							return ""
						}
						// In whitespace-split ps fallback, `-o "User alice"` splits into `-o User alice`
						// (no `=` in optVal). Refuse to guess so `alice` is never leaked as a host.
						if !exactArgv && !strings.Contains(optVal, "=") {
							return ""
						}
					}
					if !hasAttached {
						i++ // value is in the next argument
					}
					break
				}
			}
			continue
		}
		// First positional argument is the destination; NEVER inspect any subsequent remote command args.
		return sanitizeSSHHost(tok)
	}
	return ""
}

// extractSafeRemoteHostFromTransfer extracts ONLY the sanitized remote host/alias from
// scp/sftp/rsync arguments (e.g. "user@nas:/backup" -> "nas"), never retaining paths or filenames.
func extractSafeRemoteHostFromTransfer(tool string, args []string, exactArgv bool) string {
	if len(args) <= 1 {
		return ""
	}
	var valFlags string
	var psAmbiguousFlags string
	switch tool {
	case "scp":
		valFlags = "cDFiJlLoPSX"
		psAmbiguousFlags = "FiJS"
	case "sftp":
		valFlags = "BbcDFiJloPRSX"
		psAmbiguousFlags = "bFiJS"
	case "rsync":
		valFlags = "eTf"
		psAmbiguousFlags = "efT"
	}
	knownLongValueFlags := map[string]bool{
		"--rsh":           true,
		"--exclude":       true,
		"--include":       true,
		"--filter":        true,
		"--chmod":         true,
		"--chown":         true,
		"--bwlimit":       true,
		"--password-file": true,
	}
	knownLongBoolFlags := map[string]bool{
		"--archive":  true,
		"--verbose":  true,
		"--compress": true,
		"--progress": true,
		"--delete":   true,
		"--dry-run":  true,
		"--partial":  true,
		"--human-readable": true,
	}
	afterDD := false
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if !afterDD && tok == "--" {
			afterDD = true
			continue
		}
		if !afterDD && strings.HasPrefix(tok, "-") && len(tok) > 1 {
			if strings.HasPrefix(tok, "--") {
				if strings.Contains(tok, "=") {
					if !exactArgv && (strings.HasPrefix(tok, "--rsh=") || strings.HasPrefix(tok, "--filter=")) {
						return ""
					}
					continue
				}
				if knownLongBoolFlags[tok] {
					continue
				}
				if knownLongValueFlags[tok] {
					if !exactArgv && (tok == "--rsh" || tok == "--filter") {
						return ""
					}
					i++
					continue
				}
				// Unknown long flag without `=` (e.g. `--usermap admin:1000`): fail closed.
				return ""
			}
			for j := 1; j < len(tok); j++ {
				ch := tok[j]
				if strings.IndexByte(valFlags, ch) >= 0 {
					hasAttached := j < len(tok)-1
					if !exactArgv && strings.IndexByte(psAmbiguousFlags, ch) >= 0 {
						return ""
					}
					if ch == 'o' {
						var optVal string
						if hasAttached {
							optVal = tok[j+1:]
						} else if i+1 < len(args) {
							optVal = args[i+1]
						} else {
							return ""
						}
						if !exactArgv && !strings.Contains(optVal, "=") {
							return ""
						}
					}
					if !hasAttached {
						i++
					}
					break
				}
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(tok), "ssh://") || strings.HasPrefix(strings.ToLower(tok), "scp://") || strings.HasPrefix(strings.ToLower(tok), "sftp://") {
			if h := sanitizeSSHHost(tok); h != "" {
				return h
			}
			continue
		}
		// Match remote spec `[user@]host:path` or `[user@][ipv6]:path` (skip local paths starting with `/` or `.`).
		if !strings.HasPrefix(tok, "/") && !strings.HasPrefix(tok, ".") {
			if bracketEnd := strings.Index(tok, "]:"); bracketEnd > 0 {
				prefix := tok[:bracketEnd+1]
				if !strings.Contains(prefix, "/") {
					if h := sanitizeSSHHost(prefix); h != "" {
						return h
					}
				}
			} else if colon := strings.IndexByte(tok, ':'); colon > 0 {
				prefix := tok[:colon]
				if !strings.Contains(prefix, "/") {
					if h := sanitizeSSHHost(prefix); h != "" {
						return h
					}
				}
			} else if tool == "sftp" {
				if h := sanitizeSSHHost(tok); h != "" {
					return h
				}
			}
		}
	}
	return ""
}

func sanitizeSSHHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip ssh:// / scp:// / sftp:// URL wrapper safely, dropping userinfo, port, path, and query.
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		s = u.Hostname()
	} else {
		// Strip leading user@ if present.
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			s = s[at+1:]
		}
		// Strip [ipv6] brackets if present.
		if strings.HasPrefix(s, "[") {
			if end := strings.IndexByte(s, ']'); end > 1 && end == len(s)-1 {
				s = s[1:end]
			} else {
				return ""
			}
		}
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") {
		return ""
	}
	// Only allow colons for valid literal IP addresses (IPv6); reject arbitrary `key:value` or `host:port`.
	if strings.ContainsRune(s, ':') {
		if ip := net.ParseIP(s); ip == nil {
			return ""
		}
		return truncateRunes(s, 40)
	}
	// Strictly allow hostname / SSH config alias / IPv4 characters only.
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_'
		if !ok {
			return ""
		}
	}
	return truncateRunes(s, 40)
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
