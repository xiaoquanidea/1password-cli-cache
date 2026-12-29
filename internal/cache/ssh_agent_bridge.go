package cache

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
)

// EffectiveSSHConfigPath returns the ~/.ssh/config path to manage for the active socket,
// or "" during isolated tests.
func EffectiveSSHConfigPath() string {
	return EffectiveSSHConfigPathForSocket(SocketPath())
}

// EffectiveSSHConfigPathForSocket returns the ~/.ssh/config path to manage for a specific
// daemon socket path. Any non-default socket (e.g. unit tests calling NewDaemon(tmpSock)
// without OP_CACHE_SOCK) returns "" unless OP_CACHE_SSH_CONFIG is explicitly set, ensuring
// isolated tests can NEVER clobber the user's real ~/.ssh/config.
func EffectiveSSHConfigPathForSocket(daemonSockPath string) string {
	if custom := strings.TrimSpace(os.Getenv("OP_CACHE_SSH_CONFIG")); custom != "" {
		if strings.EqualFold(custom, "none") {
			return ""
		}
		return custom
	}
	defaultSock := filepath.Clean(DefaultSocketPath())
	if customSock := strings.TrimSpace(os.Getenv("OP_CACHE_SOCK")); customSock != "" {
		if filepath.Clean(customSock) != defaultSock {
			return ""
		}
	}
	if strings.TrimSpace(daemonSockPath) != "" {
		if filepath.Clean(daemonSockPath) != defaultSock {
			return ""
		}
	}
	return sshagent.DefaultSSHConfigPath()
}

// EffectiveSSHUpstream returns the configured upstream 1Password SSH agent socket path,
// rejecting any self-referential path that would loop back into proxySock.
func EffectiveSSHUpstream(cfg config.Config, proxySock ...string) string {
	var proxyExpanded string
	if len(proxySock) > 0 && proxySock[0] != "" {
		proxyExpanded = sshagent.ExpandHome(proxySock[0])
	}
	if strings.TrimSpace(cfg.SSHAgentUpstream) != "" {
		cand := sshagent.ExpandHome(cfg.SSHAgentUpstream)
		if cand != "" && cand != proxyExpanded {
			return cand
		}
	}
	return sshagent.DefaultUpstreamSocket()
}

// RestoreSSHAgentDefaults restores ~/.ssh/config back to the original 1Password IdentityAgent
// and replaces proxy agent.sock with a failover symlink pointing directly to upstream.
func RestoreSSHAgentDefaults(daemonSockPath string, cfg config.Config) {
	if cfgPath := EffectiveSSHConfigPathForSocket(daemonSockPath); cfgPath != "" {
		_ = sshagent.RestoreSSHConfig(cfgPath)
	}
	proxySock := sshagent.ProxySocketPath(daemonSockPath)
	upstream := EffectiveSSHUpstream(cfg, proxySock)
	if proxySock != "" && upstream != "" {
		if _, err := os.Lstat(proxySock); err == nil {
			_ = sshagent.InstallFailoverSymlink(proxySock, upstream)
		}
	}
}

// TerminateLockedDaemon attempts to send SIGTERM to the PID recorded in daemon.lock
// when the lock is currently held by another process (fallback for sandboxed environments
// where Unix domain socket connections return EPERM). Returns true if a signal was sent.
func TerminateLockedDaemon(sockPath string) bool {
	if sockPath == "" {
		return false
	}
	lockPath := filepath.Join(filepath.Dir(sockPath), "daemon.lock")
	lf, err := os.OpenFile(lockPath, os.O_RDONLY, 0o600)
	if err != nil {
		return false
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		// Lock was free — no daemon is running.
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		return false
	}
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 || pid == os.Getpid() {
		return false
	}
	return syscall.Kill(pid, syscall.SIGTERM) == nil
}

// RestoreSSHAgentDefaultsIfStopped acquires daemon.lock non-blockingly and only restores
// ~/.ssh/config + failover symlink if no daemon currently holds the lock. This prevents
// async crash watchdogs or concurrent stop calls from clobbering a freshly restarted daemon.
func RestoreSSHAgentDefaultsIfStopped(daemonSockPath string, cfg config.Config) bool {
	dir := filepath.Dir(daemonSockPath)
	lockPath := filepath.Join(dir, "daemon.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		if flockErr := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); flockErr != nil {
			_ = lf.Close()
			return false
		}
		defer func() {
			_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
			_ = lf.Close()
		}()
	}
	RestoreSSHAgentDefaults(daemonSockPath, cfg)
	return true
}

func (d *Daemon) syncSSHAgent(allowStart bool) {
	d.sshSyncMu.Lock()
	defer d.sshSyncMu.Unlock()

	proxySock := sshagent.ProxySocketPath(d.sockPath)
	sshCfgPath := EffectiveSSHConfigPathForSocket(d.sockPath)

	d.mu.Lock()
	want := allowStart && !d.stopping && d.cfg.SSHAgentEnabled
	routingMode := d.cfg.SSHAgentMode
	upstream := EffectiveSSHUpstream(d.cfg, proxySock)
	hasConfiguredUpstream := strings.TrimSpace(d.cfg.SSHAgentUpstream) != ""
	curSrv := d.sshServer
	d.mu.Unlock()

	if !want {
		if curSrv != nil {
			curSrv.Stop()
			d.mu.Lock()
			if d.sshServer == curSrv {
				d.sshServer = nil
			}
			d.mu.Unlock()
		} else if proxySock != "" && upstream != "" {
			if _, err := os.Lstat(proxySock); err == nil {
				_ = sshagent.InstallFailoverSymlink(proxySock, upstream)
			}
		}
		if sshCfgPath != "" {
			_ = sshagent.RestoreSSHConfig(sshCfgPath)
		}
		return
	}

	// Peek existing upstream from ~/.ssh/config before binding so custom upstreams are honored immediately.
	if !hasConfiguredUpstream && sshCfgPath != "" {
		if peeked := sshagent.PeekUpstreamFromSSHConfig(sshCfgPath, proxySock); peeked != "" {
			upstream = peeked
		}
	}

	if curSrv == nil {
		srv := sshagent.NewServer(proxySock, upstream, d)
		if err := srv.Start(); err != nil {
			if sshCfgPath != "" {
				_ = sshagent.RestoreSSHConfig(sshCfgPath)
			}
			return
		}
		d.mu.Lock()
		if d.stopping || !d.cfg.SSHAgentEnabled {
			d.mu.Unlock()
			srv.Stop()
			if sshCfgPath != "" {
				_ = sshagent.RestoreSSHConfig(sshCfgPath)
			}
			return
		}
		d.sshServer = srv
		d.mu.Unlock()
	}

	if sshCfgPath != "" {
		if detected, err := sshagent.EnableSSHConfigWithMode(sshCfgPath, proxySock, routingMode); err == nil && detected != "" {
			d.mu.Lock()
			if d.cfg.SSHAgentUpstream == "" {
				d.cfg.SSHAgentUpstream = detected
			}
			d.mu.Unlock()
		}
	}
}

// --- sshagent.Provider implementation on *Daemon ---

func (d *Daemon) VerifyPeer(conn net.Conn) error {
	return verifyPeerUID(conn)
}

func (d *Daemon) ResolveCaller(conn net.Conn) string {
	return d.ResolveCallerContext(conn).Caller
}

func (d *Daemon) ResolveCallerContext(conn net.Conn) sshagent.CallerContext {
	pid := peerPID(conn)
	if pid <= 0 {
		return sshagent.CallerContext{Caller: "ssh", Command: "ssh-agent sign"}
	}
	return resolveSSHCallerContext(pid)
}

func formatSSHTargetHint(keyTitle, host string) string {
	keyTitle = strings.TrimSpace(keyTitle)
	host = strings.TrimSpace(host)
	if keyTitle == "" {
		keyTitle = "SSH Key"
	}
	if host == "" {
		return keyTitle
	}
	return keyTitle + " · " + host
}

func (d *Daemon) SignCached(keyBlob, data []byte, flags uint32, caller string) ([]byte, string, bool, error) {
	return d.SignCachedWithContext(keyBlob, data, flags, sshagent.CallerContext{
		Caller:  caller,
		Command: "ssh-agent sign",
	})
}

func (d *Daemon) SignCachedWithContext(keyBlob, data []byte, flags uint32, ctx sshagent.CallerContext) ([]byte, string, bool, error) {
	now := time.Now()
	d.mu.Lock()
	if d.stopping || !d.cfg.Enabled || !d.cfg.SSHAgentEnabled {
		d.mu.Unlock()
		return nil, "", false, nil
	}
	d.expireSnapshotLocked(now)
	if d.snapshot == nil || len(d.snapshot.sshPubKeys) == 0 {
		d.mu.Unlock()
		return nil, "", false, nil
	}
	pubEntry, ok := d.snapshot.sshPubKeys[string(keyBlob)]
	if !ok {
		d.mu.Unlock()
		return nil, "", false, nil
	}
	si, ok := d.snapshot.cipherItems[pubEntry.ItemID]
	if !ok {
		d.mu.Unlock()
		return nil, "", false, nil
	}
	plain, err := d.decryptSnapshotLocked(si.ciphertext)
	d.mu.Unlock()
	if err != nil {
		return nil, "", false, err
	}
	defer zeroBytes(plain)

	signer, title, err := sshagent.ExtractPrivateKeyFromOpJSON(plain)
	if err != nil {
		return nil, title, false, err
	}
	defer sshagent.ZeroPrivateKey(signer)

	sigBlob, err := sshagent.Sign(signer, data, flags)
	if err != nil {
		return nil, title, false, err
	}
	if title == "" {
		title = pubEntry.Comment
	}
	if title == "" {
		title = "SSH Key"
	}

	cmd := strings.TrimSpace(ctx.Command)
	if cmd == "" {
		cmd = "ssh-agent sign"
	}
	caller := strings.TrimSpace(ctx.Caller)
	if caller == "" {
		caller = "ssh"
	}
	targetHint := formatSSHTargetHint(title, ctx.Target)

	d.mu.Lock()
	evNow := time.Now()
	d.recordMetricLocked(evNow, true)
	d.recordEventLocked(evNow, "ssh", "hit", "ssh_key", caller, cmd, targetHint, "", len(sigBlob))
	d.mu.Unlock()
	return sigBlob, title, true, nil
}

func (d *Daemon) CachedPublicKeys() []sshagent.PublicKeyEntry {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping || !d.cfg.Enabled || !d.cfg.SSHAgentEnabled {
		return nil
	}
	d.expireSnapshotLocked(now)
	if d.snapshot == nil || len(d.snapshot.sshPubKeys) == 0 {
		return nil
	}
	out := make([]sshagent.PublicKeyEntry, 0, len(d.snapshot.sshPubKeys))
	for _, entry := range d.snapshot.sshPubKeys {
		out = append(out, entry)
	}
	return out
}

func (d *Daemon) RecordPassthrough(caller, keyHint string) {
	d.RecordPassthroughWithContext(sshagent.CallerContext{
		Caller:  caller,
		Command: "ssh-agent sign",
	}, keyHint)
}

func (d *Daemon) RecordPassthroughWithContext(ctx sshagent.CallerContext, keyHint string) {
	now := time.Now()
	cmd := strings.TrimSpace(ctx.Command)
	if cmd == "" {
		cmd = "ssh-agent sign"
	}
	caller := strings.TrimSpace(ctx.Caller)
	if caller == "" {
		caller = "ssh"
	}
	targetHint := formatSSHTargetHint(keyHint, ctx.Target)

	d.mu.Lock()
	defer d.mu.Unlock()
	d.expireSnapshotLocked(now)
	reason := "ssh_key_not_cached"
	switch {
	case !d.cfg.Enabled:
		reason = "cache_paused"
	case d.snapshot == nil:
		reason = "no_snapshot"
	case len(d.snapshot.sshPubKeys) == 0:
		reason = "no_ssh_keys_in_snapshot"
	}
	d.recordMetricLocked(now, false)
	d.recordEventLocked(now, "ssh", "miss", "", caller, cmd, targetHint, reason, 0)
}
