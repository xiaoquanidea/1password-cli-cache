package sshagent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	msgFailure           byte = 5
	msgRequestIdentities byte = 11
	msgIdentitiesAnswer  byte = 12
	msgSignRequest       byte = 13
	msgSignResponse      byte = 14

	maxAgentMessageBytes = 1024 * 1024 // 1 MiB safety cap
)

// CallerContext carries strictly non-sensitive SSH/Git invocation context resolved from
// the peer process tree so audit events accurately reconstruct the real-world scenario.
type CallerContext struct {
	Caller  string // e.g. "AGY · Git", "AGY · ssh", "Terminal · scp", "ssh"
	Command string // e.g. "git push", "git fetch", "git sign", "ssh", "scp", "rsync", or "ssh-agent sign"
	Target  string // optional sanitized host/alias, e.g. "github.com", "pve" (never username, path, or remote cmd)
}

// Provider bridges the SSH Agent server to the daemon's encrypted in-memory snapshot and audit log.
type Provider interface {
	VerifyPeer(conn net.Conn) error
	ResolveCaller(conn net.Conn) string
	SignCached(keyBlob, data []byte, flags uint32, caller string) (sigBlob []byte, keyTitle string, hit bool, err error)
	CachedPublicKeys() []PublicKeyEntry
	RecordPassthrough(caller, keyHint string)
}

// ContextualProvider is an optional extension of Provider that supplies rich non-sensitive
// caller/command/target context for SSH and Git signing events.
type ContextualProvider interface {
	ResolveCallerContext(conn net.Conn) CallerContext
	SignCachedWithContext(keyBlob, data []byte, flags uint32, ctx CallerContext) (sigBlob []byte, keyTitle string, hit bool, err error)
	RecordPassthroughWithContext(ctx CallerContext, keyHint string)
}

// Server listens on a 0600 Unix domain socket speaking the OpenSSH Agent protocol.
// Cached SSH keys are signed directly in RAM (<1ms, 0 Touch ID popups); uncached keys
// and all other agent operations transparently forward to upstream (1Password's agent.sock).
// On Stop(), the listening socket is atomically replaced with a failover symlink to upstream.
type Server struct {
	sockPath     string
	upstreamSock string
	provider     Provider

	mu       sync.Mutex
	listener net.Listener
	stopCh   chan struct{}
	stopped  bool
}

func NewServer(sockPath, upstreamSock string, provider Provider) *Server {
	return &Server{
		sockPath:     sockPath,
		upstreamSock: ExpandHome(upstreamSock),
		provider:     provider,
		stopCh:       make(chan struct{}),
	}
}

func (s *Server) SocketPath() string {
	return s.sockPath
}

func (s *Server) UpstreamSocket() string {
	return s.upstreamSock
}

// Start binds the 0600 Unix domain socket and starts accepting OpenSSH agent connections.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return errors.New("ssh agent server already stopped")
	}
	if s.listener != nil {
		return nil
	}

	dir := filepath.Dir(s.sockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create ssh agent socket dir: %w", err)
	}
	_ = os.Chmod(dir, 0o700)

	// Remove any previous failover symlink or stale socket before listening.
	_ = os.Remove(s.sockPath)

	oldMask := syscall.Umask(0o077)
	ln, err := net.Listen("unix", s.sockPath)
	syscall.Umask(oldMask)
	if err != nil {
		return fmt.Errorf("listen ssh agent socket: %w", err)
	}
	// Disable auto-unlink on Close() so Stop() can atomically swap in the failover symlink
	// without any external stop/restore racing with UnixListener.Close().
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(s.sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(s.sockPath)
		return fmt.Errorf("chmod ssh agent socket: %w", err)
	}
	s.listener = ln
	go s.acceptLoop(ln)
	return nil
}

// Stop closes the listener and atomically installs a failover symlink pointing directly
// to upstreamSock (1Password's official agent.sock) so SSH continues working seamlessly.
func (s *Server) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	close(s.stopCh)
	ln := s.listener
	s.listener = nil
	s.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	if s.upstreamSock != "" {
		_ = InstallFailoverSymlink(s.sockPath, s.upstreamSock)
	} else {
		_ = os.Remove(s.sockPath)
	}
}

func (s *Server) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.stopCh:
				return
			default:
				continue
			}
		}
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()

	if s.provider != nil {
		if err := s.provider.VerifyPeer(conn); err != nil {
			return
		}
	}

	ctxProvider, hasCtxProvider := s.provider.(ContextualProvider)
	callerCtx := CallerContext{Caller: "ssh", Command: "ssh-agent sign"}
	if hasCtxProvider {
		resolved := ctxProvider.ResolveCallerContext(conn)
		if resolved.Caller != "" {
			callerCtx.Caller = resolved.Caller
		}
		if resolved.Command != "" {
			callerCtx.Command = resolved.Command
		}
		callerCtx.Target = resolved.Target
	} else if s.provider != nil {
		if c := s.provider.ResolveCaller(conn); c != "" {
			callerCtx.Caller = c
		}
	}

	var upstream net.Conn
	defer func() {
		if upstream != nil {
			_ = upstream.Close()
		}
	}()

	ensureUpstream := func() (net.Conn, error) {
		if upstream != nil {
			return upstream, nil
		}
		if s.upstreamSock == "" {
			return nil, errors.New("no upstream ssh agent configured")
		}
		c, err := net.DialTimeout("unix", s.upstreamSock, 2*time.Second)
		if err != nil {
			return nil, err
		}
		upstream = c
		return upstream, nil
	}

	forwardUpstream := func(rawMsg []byte) ([]byte, error) {
		up, err := ensureUpstream()
		if err != nil {
			return nil, err
		}
		if err := writeAgentMessage(up, rawMsg); err != nil {
			_ = up.Close()
			upstream = nil
			// Retry once on broken pipe / stale upstream connection.
			up, err = ensureUpstream()
			if err != nil {
				return nil, err
			}
			if err := writeAgentMessage(up, rawMsg); err != nil {
				_ = up.Close()
				upstream = nil
				return nil, err
			}
		}
		resp, err := readAgentMessage(up)
		if err != nil {
			_ = up.Close()
			upstream = nil
			return nil, err
		}
		return resp, nil
	}

	for {
		msg, err := readAgentMessage(conn)
		if err != nil {
			return
		}
		if len(msg) == 0 {
			_ = writeAgentMessage(conn, []byte{msgFailure})
			continue
		}

		switch msg[0] {
		case msgRequestIdentities:
			// Forward to upstream 1Password first (never prompts Touch ID when unlocked) so full
			// key list and agent.toml ordering stay 100% faithful. Fall back to RAM cached keys if
			// upstream is unreachable OR returns failure / 0 keys (e.g. 1Password Desktop is locked
			// during unattended keep_on_lock mode).
			resp, err := forwardUpstream(msg)
			if err == nil {
				if count, ok := identitiesAnswerCount(resp); ok && count > 0 {
					if err := writeAgentMessage(conn, resp); err != nil {
						return
					}
					continue
				}
			}
			var keys []PublicKeyEntry
			if s.provider != nil {
				keys = s.provider.CachedPublicKeys()
			}
			if err == nil && len(keys) == 0 {
				if err := writeAgentMessage(conn, resp); err != nil {
					return
				}
				continue
			}
			if err := writeAgentMessage(conn, encodeIdentitiesAnswer(keys)); err != nil {
				return
			}

		case msgSignRequest:
			keyBlob, data, flags, parseErr := parseSignRequest(msg[1:])
			if parseErr == nil && s.provider != nil {
				var (
					sigBlob []byte
					hit     bool
					signErr error
				)
				if hasCtxProvider {
					sigBlob, _, hit, signErr = ctxProvider.SignCachedWithContext(keyBlob, data, flags, callerCtx)
				} else {
					sigBlob, _, hit, signErr = s.provider.SignCached(keyBlob, data, flags, callerCtx.Caller)
				}
				if hit && signErr == nil {
					var resp bytes.Buffer
					resp.WriteByte(msgSignResponse)
					writeSSHString(&resp, sigBlob)
					if err := writeAgentMessage(conn, resp.Bytes()); err != nil {
						return
					}
					continue
				}
			}

			// Cache miss / paused / expired / uncached key -> forward transparently to 1Password.
			keyHint := "SSH Key"
			if parseErr == nil && len(keyBlob) > 0 {
				if kt, _, err := readSSHString(keyBlob); err == nil && len(kt) > 0 {
					keyHint = string(kt)
				}
			}
			resp, err := forwardUpstream(msg)
			if err != nil {
				if writeErr := writeAgentMessage(conn, []byte{msgFailure}); writeErr != nil {
					return
				}
				continue
			}
			if s.provider != nil {
				if hasCtxProvider {
					ctxProvider.RecordPassthroughWithContext(callerCtx, keyHint)
				} else {
					s.provider.RecordPassthrough(callerCtx.Caller, keyHint)
				}
			}
			if err := writeAgentMessage(conn, resp); err != nil {
				return
			}

		default:
			resp, err := forwardUpstream(msg)
			if err != nil {
				if writeErr := writeAgentMessage(conn, []byte{msgFailure}); writeErr != nil {
					return
				}
				continue
			}
			if err := writeAgentMessage(conn, resp); err != nil {
				return
			}
		}
	}
}

func parseSignRequest(payload []byte) (keyBlob []byte, data []byte, flags uint32, err error) {
	keyBlob, rest, err := readSSHString(payload)
	if err != nil {
		return nil, nil, 0, err
	}
	data, rest, err = readSSHString(rest)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(rest) < 4 {
		return nil, nil, 0, errors.New("truncated sign request flags")
	}
	flags = binary.BigEndian.Uint32(rest[:4])
	return keyBlob, data, flags, nil
}

func identitiesAnswerCount(resp []byte) (uint32, bool) {
	if len(resp) < 5 || resp[0] != msgIdentitiesAnswer {
		return 0, false
	}
	return binary.BigEndian.Uint32(resp[1:5]), true
}

func encodeIdentitiesAnswer(keys []PublicKeyEntry) []byte {
	var buf bytes.Buffer
	buf.WriteByte(msgIdentitiesAnswer)
	var countBuf [4]byte
	binary.BigEndian.PutUint32(countBuf[:], uint32(len(keys)))
	buf.Write(countBuf[:])
	for _, k := range keys {
		writeSSHString(&buf, k.Blob)
		writeSSHString(&buf, []byte(k.Comment))
	}
	return buf.Bytes()
}

func readAgentMessage(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > maxAgentMessageBytes {
		return nil, fmt.Errorf("invalid ssh agent message length %d", n)
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func writeAgentMessage(w io.Writer, msg []byte) error {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(msg)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(msg)
	return err
}
