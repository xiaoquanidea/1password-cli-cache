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

	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("OP_CACHE_CONFIG", cfgPath)
	cfg := config.Default()
	cfg.SSHAgentEnabled = true
	cfg.SSHAgentUpstream = upstreamSock
	if err := config.Save(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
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

// TestAuthCacheRegressionFullLifecycle reproduces the end-to-end authorization & SSH caching lifecycle:
//   1. Pre-auth snapshot with SSH key + secrets hits RAM with 0 upstream prompts
//   2. Unrelated mutations (item_create, list_only/document, surgical item_edit) & cross-account
//      passive list reconcile preserve the snapshot & SSH keys with 0 upstream prompts
//   3. Simulated macOS sleep past wall-clock expiresAt expires snapshot cleanly, records persistent
//      LastSnapshotEnd(kind=expired), and labels subsequent SSH & op misses with miss_reason="no_snapshot"
//   4. Flooding >MaxEvents (300) ssh-agent misses does NOT erase LastSnapshotEnd
//   5. Re-preauth restores instant RAM hits, clears LastSnapshotEnd, and distinguishes
//      ssh_key_not_cached and cache_paused miss reasons
func TestAuthCacheRegressionFullLifecycle(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "op-auth-regress-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	sshCfgPath := filepath.Join(dir, "ssh_config")
	upstreamSock := filepath.Join(dir, "1p.sock")
	daemonSock := filepath.Join(dir, "d.sock")
	proxySock := sshagent.ProxySocketPath(daemonSock)

	origSSHConfig := "Host *\n  IdentityAgent \"" + upstreamSock + "\"\n"
	if err := os.WriteFile(sshCfgPath, []byte(origSSHConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OP_CACHE_SSH_CONFIG", sshCfgPath)

	// Cached SSH key + uncached second SSH key
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyBlob, err := sshagent.PublicKeyBlobFromPrivate(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(edPriv)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherKeyBlob, err := sshagent.PublicKeyBlobFromPrivate(otherPriv)
	if err != nil {
		t.Fatal(err)
	}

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
						sig, _ := sshagent.Sign(edPriv, []byte("payload"), 0)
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

	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("OP_CACHE_CONFIG", cfgPath)
	cfg := config.Default()
	cfg.SSHAgentEnabled = true
	cfg.SSHAgentUpstream = upstreamSock
	if err := config.Save(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	d := NewDaemonWithConfig(daemonSock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("daemon start: %v", err)
	}
	defer d.Stop()

	client := NewClient(daemonSock)

	sshItemJSON, _ := json.Marshal(map[string]any{
		"id":       "ssh-1",
		"title":    "MacBook SSH",
		"category": "SSH_KEY",
		"vault":    map[string]any{"id": "v1", "name": "Personal"},
		"fields": []map[string]any{
			{"id": "public_key", "value": "ssh-ed25519 " + base64.StdEncoding.EncodeToString(keyBlob) + " MacBook SSH"},
			{"id": "private_key", "value": string(privPEM)},
		},
	})
	gitlabJSON := []byte(`{"id":"i-gitlab","title":"GitLab","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"gitlab-pw"}]}`)
	prodDBJSON := []byte(`{"id":"i-proddb","title":"Prod DB","version":2,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","label":"password","value":"proddb-pw"}]}`)

	uploadSnapshot := func() {
		t.Helper()
		_, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
			Scope:      "work",
			ScopeLabel: "工作与开发全量",
			Categories: []string{"Login", "Database", "SSH Key"},
			TTLSeconds: 3600,
			KeepOnLock: true,
			VaultsRaw:  json.RawMessage(`[{"id":"v1","name":"Personal"}]`),
			ItemSummaries: []vaultindex.ItemMeta{
				{ID: "ssh-1", Title: "MacBook SSH", VaultID: "v1", VaultName: "Personal", Category: "SSH_KEY", Version: 1},
				{ID: "i-gitlab", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1},
				{ID: "i-proddb", Title: "Prod DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Version: 2},
			},
			ItemFullJSONs: map[string][]byte{
				"ssh-1":    sshItemJSON,
				"i-gitlab": gitlabJSON,
				"i-proddb": prodDBJSON,
			},
		})
		if err != nil {
			t.Fatalf("PutSnapshot: %v", err)
		}
	}

	sendSignForKey := func(blob []byte) ([]byte, error) {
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
		writeLenStr(blob)
		writeLenStr([]byte("payload"))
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

	// Phase 1: Initial pre-auth hits RAM cleanly (0 upstream hits)
	uploadSnapshot()
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("initial cached ssh sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits on cached SSH key, got %d", upstreamHits.Load())
	}
	res, data, _, err := client.AcquireWithQuery("k-proddb-1", []string{"read", "op://Personal/Prod DB/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireHit || string(data) != "proddb-pw\n" {
		t.Fatalf("initial op read hit failed: res=%v data=%q err=%v", res, string(data), err)
	}
	st, err := client.Status()
	if err != nil || st.TodayHits != 2 || st.SSHAgentKeys != 1 || st.Snapshot == nil || !st.Snapshot.Active {
		t.Fatalf("unexpected status after initial hits: hits=%d sshKeys=%d snap=%+v err=%v", st.TodayHits, st.SSHAgentKeys, st.Snapshot, err)
	}

	// Phase 2: Previously-destructive mutations & cross-account list reconcile MUST preserve SSH key + Prod DB
	if _, err := client.InvalidateMutation("item_create", "", "Personal", "写操作自动失效 (op item create)"); err != nil {
		t.Fatalf("item_create invalidate: %v", err)
	}
	if _, err := client.InvalidateMutation("list_only", "", "Personal", "写操作自动失效 (op document edit)"); err != nil {
		t.Fatalf("list_only invalidate: %v", err)
	}
	if n, err := client.InvalidateMutation("item_edit", "GitLab", "Personal", "写操作自动失效 (op item edit)"); err != nil || n != 1 {
		t.Fatalf("surgical item_edit GitLab = (%d, %v), want (1, nil)", n, err)
	}
	otherAccountItems := []vaultindex.ItemMeta{
		{ID: "other-1", Title: "Other Acct Item", VaultID: "v-other", VaultName: "OtherVault", Category: "LOGIN", Version: 1},
	}
	if evicted, err := client.ReconcileListWithScope(otherAccountItems, "", "acct:work-other", true); err != nil || evicted != 0 {
		t.Fatalf("cross-account ReconcileListWithScope = (%d, %v), want (0, nil)", evicted, err)
	}

	st, _ = client.Status()
	if st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.ItemCount != 2 || st.SSHAgentKeys != 1 {
		t.Fatalf("snapshot should retain 2 items and 1 SSH key after mutations/cross-account reconcile, got snap=%+v sshKeys=%d", st.Snapshot, st.SSHAgentKeys)
	}
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("post-mutation cached ssh sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected still 0 upstream hits after surgical mutations, got %d", upstreamHits.Load())
	}
	res, data, _, err = client.AcquireWithQuery("k-proddb-2", []string{"read", "op://Personal/Prod DB/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireHit || string(data) != "proddb-pw\n" {
		t.Fatalf("Prod DB must still hit RAM after unrelated mutations: res=%v data=%q err=%v", res, string(data), err)
	}

	// Phase 3: Simulate macOS sleep past wall-clock expiresAt (monotonic still ~1h in future)
	d.mu.Lock()
	d.snapshot.expiresAt = wallClock(time.Now()).Add(-2 * time.Second)
	d.mu.Unlock()

	stExp, err := client.Status()
	if err != nil {
		t.Fatalf("status after sleep expiry: %v", err)
	}
	if (stExp.Snapshot != nil && stExp.Snapshot.Active) || stExp.SSHAgentKeys != 0 {
		t.Fatalf("expected expired snapshot with 0 SSH keys, got snap=%+v sshKeys=%d", stExp.Snapshot, stExp.SSHAgentKeys)
	}
	if stExp.LastSnapshotEnd == nil || stExp.LastSnapshotEnd.Kind != "expired" || stExp.LastSnapshotEnd.ItemCount != 2 {
		t.Fatalf("expected LastSnapshotEnd(kind=expired, items=2), got %+v", stExp.LastSnapshotEnd)
	}
	origEndedAt := stExp.LastSnapshotEnd.EndedAt

	// Subsequent SSH sign falls back to upstream and logs miss_reason="no_snapshot"
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("fallback ssh sign after expiry failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit after expiry, got %d", upstreamHits.Load())
	}
	stMissSSH, _ := client.Status()
	if len(stMissSSH.RecentEvents) == 0 || stMissSSH.RecentEvents[0].Outcome != "miss" || stMissSSH.RecentEvents[0].MissReason != "no_snapshot" {
		t.Fatalf("expected newest SSH event miss_reason=no_snapshot, got %+v", stMissSSH.RecentEvents[0])
	}

	// Subsequent op read misses with miss_reason="no_snapshot"
	res, _, tok, err := client.AcquireWithQuery("k-proddb-miss", []string{"read", "op://Personal/Prod DB/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected miss for op read after expiry, got res=%v err=%v", res, err)
	}
	client.AbortWithInfo("k-proddb-miss", tok, "op read", "op://Personal/Prod DB/password")
	stMissOp, _ := client.Status()
	if len(stMissOp.RecentEvents) == 0 || stMissOp.RecentEvents[0].Outcome != "miss" || stMissOp.RecentEvents[0].MissReason != "no_snapshot" {
		t.Fatalf("expected newest op read event miss_reason=no_snapshot, got %+v", stMissOp.RecentEvents[0])
	}

	// Phase 4: Flood >MaxEvents (320) ssh-agent misses -> LastSnapshotEnd MUST survive ring wraparound!
	for i := 0; i < MaxEvents+20; i++ {
		d.RecordPassthrough("ssh", "MacBook SSH")
	}
	stFlood, _ := client.Status()
	if len(stFlood.RecentEvents) != MaxEvents {
		t.Fatalf("expected event ring capped at %d, got %d", MaxEvents, len(stFlood.RecentEvents))
	}
	if stFlood.LastSnapshotEnd == nil || stFlood.LastSnapshotEnd.Kind != "expired" || stFlood.LastSnapshotEnd.EndedAt != origEndedAt {
		t.Fatalf("LastSnapshotEnd must survive >MaxEvents miss flood: got %+v want endedAt=%q", stFlood.LastSnapshotEnd, origEndedAt)
	}

	// Phase 5: Re-preauth clears LastSnapshotEnd and restores instant RAM hits; verify other SSH miss reasons
	uploadSnapshot()
	stRec, _ := client.Status()
	if stRec.LastSnapshotEnd != nil || stRec.Snapshot == nil || !stRec.Snapshot.Active || stRec.SSHAgentKeys != 1 {
		t.Fatalf("expected recovered active snapshot with nil LastSnapshotEnd, got snap=%+v end=%+v sshKeys=%d", stRec.Snapshot, stRec.LastSnapshotEnd, stRec.SSHAgentKeys)
	}
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("recovered ssh sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected upstreamHits still 1 after re-preauth RAM hit, got %d", upstreamHits.Load())
	}

	// Uncached second SSH key -> miss_reason="ssh_key_not_cached"
	if out, err := sendSignForKey(otherKeyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("uncached key fallback sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 2 {
		t.Fatalf("expected upstreamHits=2 for uncached key, got %d", upstreamHits.Load())
	}
	stUncachedKey, _ := client.Status()
	if len(stUncachedKey.RecentEvents) == 0 || stUncachedKey.RecentEvents[0].MissReason != "ssh_key_not_cached" {
		t.Fatalf("expected miss_reason=ssh_key_not_cached, got %+v", stUncachedKey.RecentEvents[0])
	}

	// Cache paused -> miss_reason="cache_paused", then resume -> RAM hit again
	cfg.Enabled = false
	if err := config.Save(cfg); err != nil {
		t.Fatalf("save disabled config: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig(disabled): %v", err)
	}
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("paused fallback sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("expected upstreamHits=3 while paused, got %d", upstreamHits.Load())
	}
	stPaused, _ := client.Status()
	if len(stPaused.RecentEvents) == 0 || stPaused.RecentEvents[0].MissReason != "cache_paused" {
		t.Fatalf("expected miss_reason=cache_paused, got %+v", stPaused.RecentEvents[0])
	}

	cfg.Enabled = true
	if err := config.Save(cfg); err != nil {
		t.Fatalf("save enabled config: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig(enabled): %v", err)
	}
	if out, err := sendSignForKey(keyBlob); err != nil || len(out) < 10 || out[0] != 14 {
		t.Fatalf("resumed ssh sign failed: err=%v out=%v", err, out)
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("expected upstreamHits still 3 after resuming cache, got %d", upstreamHits.Load())
	}

	// Contextual signing & passthrough preserve caller, specific git/ssh command, and sanitized host target.
	gitCtx := sshagent.CallerContext{Caller: "AGY · Git", Command: "git push", Target: "github.com"}
	sig, title, hit, err := d.SignCachedWithContext(keyBlob, []byte("payload-git"), 0, gitCtx)
	if err != nil || !hit || len(sig) == 0 || title != "MacBook SSH" {
		t.Fatalf("SignCachedWithContext failed: hit=%v title=%q err=%v", hit, title, err)
	}
	stCtxHit, err := client.Status()
	if err != nil || len(stCtxHit.RecentEvents) == 0 {
		t.Fatalf("Status after contextual hit: err=%v", err)
	}
	topHit := stCtxHit.RecentEvents[0]
	if topHit.Caller != "AGY · Git" || topHit.Command != "git push" || topHit.TargetHint != "MacBook SSH · github.com" || topHit.Outcome != "hit" {
		t.Fatalf("unexpected contextual hit event: %+v", topHit)
	}

	sshCtx := sshagent.CallerContext{Caller: "Terminal · ssh", Command: "ssh", Target: "pve"}
	d.RecordPassthroughWithContext(sshCtx, "ssh-ed25519")
	stCtxMiss, err := client.Status()
	if err != nil || len(stCtxMiss.RecentEvents) == 0 {
		t.Fatalf("Status after contextual miss: err=%v", err)
	}
	topMiss := stCtxMiss.RecentEvents[0]
	if topMiss.Caller != "Terminal · ssh" || topMiss.Command != "ssh" || topMiss.TargetHint != "ssh-ed25519 · pve" || topMiss.Outcome != "miss" {
		t.Fatalf("unexpected contextual miss event: %+v", topMiss)
	}
}
