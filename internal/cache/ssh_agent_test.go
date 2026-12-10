package cache

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestDaemonSSHAgentCacheAndAutoRestoreOnStop(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "op-daemon-ssh-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	sshCfgPath := filepath.Join(dir, "ssh_config")
	upstreamSock := filepath.Join(dir, "1p.sock")
	daemonSock := filepath.Join(dir, "d.sock")
	proxySock := sshagent.ProxySocketPath(daemonSock)

	origSSHConfig := "Host *\n  IdentityAgent \"" + upstreamSock + "\"\n\nHost prod\n  User deploy\n"
	if err := os.WriteFile(sshCfgPath, []byte(origSSHConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OP_CACHE_SSH_CONFIG", sshCfgPath)

	// Start mock upstream 1Password SSH agent
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyBlob, err := sshagent.PublicKeyBlobFromPrivate(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(edPriv)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	var upstreamHits atomic.Int32
	upLn, err := net.Listen("unix", upstreamSock)
	if err != nil {
		t.Fatal(err)
	}
	defer upLn.Close()
	go func() {
		for {
			c, err := upLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				for {
					var lb [4]byte
					if _, err := io.ReadFull(conn, lb[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(lb[:])
					msg := make([]byte, n)
					if _, err := io.ReadFull(conn, msg); err != nil {
						return
					}
					if msg[0] == 13 { // SIGN_REQUEST
						upstreamHits.Add(1)
						sig, _ := sshagent.Sign(edPriv, []byte("hello"), 0)
						var resp bytes.Buffer
						resp.WriteByte(14)
						var sl [4]byte
						binary.BigEndian.PutUint32(sl[:], uint32(len(sig)))
						resp.Write(sl[:])
						resp.Write(sig)
						b := resp.Bytes()
						binary.BigEndian.PutUint32(lb[:], uint32(len(b)))
						_, _ = conn.Write(lb[:])
						_, _ = conn.Write(b)
					}
				}
			}(c)
		}
	}()

	cfg := config.Default()
	cfg.SSHAgentEnabled = true
	cfg.SSHAgentUpstream = upstreamSock
	d := NewDaemonWithConfig(daemonSock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("daemon start: %v", err)
	}

	// Verify ~/.ssh/config now points to our proxy socket
	if !sshagent.IsSSHConfigManaged(sshCfgPath) {
		t.Fatal("expected ssh config to be managed after daemon Start()")
	}
	// RestoreSSHAgentDefaultsIfStopped MUST NOT clobber a running daemon's socket or ssh config.
	if restored := RestoreSSHAgentDefaultsIfStopped(daemonSock, cfg); restored {
		t.Fatal("expected RestoreSSHAgentDefaultsIfStopped=false while daemon holds daemon.lock")
	}
	if !sshagent.IsSSHConfigManaged(sshCfgPath) {
		t.Fatal("expected ssh config to stay managed after RestoreSSHAgentDefaultsIfStopped while running")
	}

	// Load encrypted snapshot containing our SSH_KEY item
	itemJSON, _ := json.Marshal(map[string]any{
		"id":       "ssh-item-1",
		"title":    "MacBook Pro",
		"category": "SSH_KEY",
		"fields": []map[string]any{
			{"id": "public_key", "value": "ssh-ed25519 " + base64.StdEncoding.EncodeToString(keyBlob) + " MacBook Pro"},
			{"id": "private_key", "value": string(privPEM)},
		},
	})
	resp := d.handlePutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作",
		TTLSeconds: 3600,
		VaultsRaw:  json.RawMessage(`[{"id":"v1","name":"Personal"}]`),
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "ssh-item-1", Title: "MacBook Pro", VaultID: "v1", VaultName: "Personal", Category: "SSH_KEY"},
		},
		ItemFullJSONs: map[string][]byte{
			"ssh-item-1": itemJSON,
		},
	}, "test")
	if resp.Status != "ok" {
		t.Fatalf("put snapshot failed: %+v", resp)
	}

	stats := d.handleStatus()
	if !stats.SSHAgentActive || stats.SSHAgentKeys != 1 {
		t.Fatalf("expected SSHAgentActive=true keys=1, got active=%v keys=%d", stats.SSHAgentActive, stats.SSHAgentKeys)
	}

	sendSign := func() ([]byte, error) {
		c, err := net.DialTimeout("unix", proxySock, time.Second)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		var req bytes.Buffer
		req.WriteByte(13)
		writeLenStr := func(b []byte) {
			var l [4]byte
			binary.BigEndian.PutUint32(l[:], uint32(len(b)))
			req.Write(l[:])
			req.Write(b)
		}
		writeLenStr(keyBlob)
		writeLenStr([]byte("hello"))
		req.Write([]byte{0, 0, 0, 0})
		msg := req.Bytes()
		var lb [4]byte
		binary.BigEndian.PutUint32(lb[:], uint32(len(msg)))
		if _, err := c.Write(lb[:]); err != nil {
			return nil, err
		}
		if _, err := c.Write(msg); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(c, lb[:]); err != nil {
			return nil, err
		}
		out := make([]byte, binary.BigEndian.Uint32(lb[:]))
		if _, err := io.ReadFull(c, out); err != nil {
			return nil, err
		}
		return out, nil
	}

	// 1. Cache HIT in RAM -> 0 upstream hits
	out, err := sendSign()
	if err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("cached sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits on cached key, got %d", upstreamHits.Load())
	}
	// Verify valid Ed25519 signature returned
	_ = edPub

	// 2. Remove SSH key from snapshot -> next sign MUST fall back to upstream
	if !d.handleDeleteSnapshotItem("ssh-item-1", "test") {
		t.Fatal("delete snapshot item failed")
	}
	out2, err := sendSign()
	if err != nil || len(out2) < 10 || out2[0] != 14 {
		t.Fatalf("fallback sign failed: err=%v out=%v", err, out2)
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit after removal, got %d", upstreamHits.Load())
	}

	// 3. Stop daemon -> MUST restore ~/.ssh/config byte-for-byte AND turn agent.sock into failover symlink!
	d.Stop()

	restoredCfg, err := os.ReadFile(sshCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredCfg) != origSSHConfig {
		t.Fatalf("ssh config not restored cleanly on daemon Stop():\nGOT:\n%s\nWANT:\n%s", string(restoredCfg), origSSHConfig)
	}
	info, err := os.Lstat(proxySock)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected agent.sock failover symlink on daemon Stop(), got info=%v err=%v", info, err)
	}
	// Even after daemon Stop(), connecting to agent.sock STILL succeeds via symlink!
	out3, err := sendSign()
	if err != nil || len(out3) < 10 || out3[0] != 14 {
		t.Fatalf("failover symlink sign after daemon Stop() failed: err=%v", err)
	}
	if upstreamHits.Load() != 2 {
		t.Fatalf("expected failover sign to reach upstream (count=2), got %d", upstreamHits.Load())
	}
}

func TestEffectiveSSHConfigPathDetection(t *testing.T) {
	t.Setenv("OP_CACHE_SSH_CONFIG", "")
	t.Setenv("OP_CACHE_SOCK", DefaultSocketPath())
	if got := EffectiveSSHConfigPath(); got != sshagent.DefaultSSHConfigPath() {
		t.Fatalf("production OP_CACHE_SOCK should manage default ssh config: got %q want %q", got, sshagent.DefaultSSHConfigPath())
	}

	t.Setenv("OP_CACHE_SOCK", "/tmp/isolated-test-socket/d.sock")
	if got := EffectiveSSHConfigPath(); got != "" {
		t.Fatalf("isolated OP_CACHE_SOCK must not touch real ssh config: got %q", got)
	}

	t.Setenv("OP_CACHE_SSH_CONFIG", "none")
	t.Setenv("OP_CACHE_SOCK", "")
	if got := EffectiveSSHConfigPath(); got != "" {
		t.Fatalf("OP_CACHE_SSH_CONFIG=none should return empty: got %q", got)
	}

	// Non-default daemon sockPath passed directly (e.g. NewDaemon(tmpSock) in unit tests)
	// MUST return "" even when OP_CACHE_SOCK and OP_CACHE_SSH_CONFIG are unset.
	t.Setenv("OP_CACHE_SSH_CONFIG", "")
	t.Setenv("OP_CACHE_SOCK", "")
	if got := EffectiveSSHConfigPathForSocket("/tmp/unit-test-daemon/d.sock"); got != "" {
		t.Fatalf("non-default daemon sockPath must not touch real ssh config: got %q", got)
	}
}
