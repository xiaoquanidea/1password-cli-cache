package sshagent

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKeyParsingAndSigningAllAlgorithms(t *testing.T) {
	msg := []byte("ssh-handshake-challenge-payload")

	// 1. Ed25519 PKCS#8
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPKCS8, err := x509.MarshalPKCS8PrivateKey(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	edPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: edPKCS8})
	parsedEd, err := ParsePrivateKeyPEM(edPEM)
	if err != nil {
		t.Fatalf("parse ed25519 pkcs8: %v", err)
	}
	sigBlob, err := Sign(parsedEd, msg, 0)
	if err != nil {
		t.Fatalf("sign ed25519: %v", err)
	}
	algo, rest, err := readSSHString(sigBlob)
	if err != nil || string(algo) != "ssh-ed25519" {
		t.Fatalf("unexpected ed25519 sig algo: %q err=%v", algo, err)
	}
	sigBytes, _, err := readSSHString(rest)
	if err != nil || !ed25519.Verify(edPub, msg, sigBytes) {
		t.Fatal("ed25519 signature verification failed")
	}

	// 2. RSA PKCS#8 with SHA-256 and SHA-512 flags
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaPKCS8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	rsaPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaPKCS8})
	parsedRSA, err := ParsePrivateKeyPEM(rsaPEM)
	if err != nil {
		t.Fatalf("parse rsa pkcs8: %v", err)
	}
	rsaSig256, err := Sign(parsedRSA, msg, FlagRSASHA256)
	if err != nil {
		t.Fatalf("sign rsa-sha2-256: %v", err)
	}
	algo, rest, _ = readSSHString(rsaSig256)
	if string(algo) != "rsa-sha2-256" {
		t.Fatalf("want rsa-sha2-256, got %q", algo)
	}
	sigBytes, _, _ = readSSHString(rest)
	sum256 := sha256.Sum256(msg)
	if err := rsa.VerifyPKCS1v15(&rsaKey.PublicKey, crypto.SHA256, sum256[:], sigBytes); err != nil {
		t.Fatalf("rsa-sha2-256 verify failed: %v", err)
	}

	rsaSig512, err := Sign(parsedRSA, msg, FlagRSASHA512)
	if err != nil {
		t.Fatalf("sign rsa-sha2-512: %v", err)
	}
	algo, rest, _ = readSSHString(rsaSig512)
	if string(algo) != "rsa-sha2-512" {
		t.Fatalf("want rsa-sha2-512, got %q", algo)
	}
	sigBytes, _, _ = readSSHString(rest)
	sum512 := sha512.Sum512(msg)
	if err := rsa.VerifyPKCS1v15(&rsaKey.PublicKey, crypto.SHA512, sum512[:], sigBytes); err != nil {
		t.Fatalf("rsa-sha2-512 verify failed: %v", err)
	}

	// 3. ECDSA P-256 PKCS#8
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	ecPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecPKCS8})
	parsedEC, err := ParsePrivateKeyPEM(ecPEM)
	if err != nil {
		t.Fatalf("parse ecdsa pkcs8: %v", err)
	}
	ecSig, err := Sign(parsedEC, msg, 0)
	if err != nil {
		t.Fatalf("sign ecdsa: %v", err)
	}
	algo, rest, _ = readSSHString(ecSig)
	if string(algo) != "ecdsa-sha2-nistp256" {
		t.Fatalf("want ecdsa-sha2-nistp256, got %q", algo)
	}
	rsBlob, _, _ := readSSHString(rest)
	rBytes, rem, _ := readSSHString(rsBlob)
	sBytes, _, _ := readSSHString(rem)
	if !ecdsa.Verify(&ecKey.PublicKey, sum256[:], new(big.Int).SetBytes(rBytes), new(big.Int).SetBytes(sBytes)) {
		t.Fatal("ecdsa signature verification failed")
	}

	// 4. Op JSON extraction round-trip
	blob, err := PublicKeyBlobFromPrivate(parsedEd)
	if err != nil {
		t.Fatal(err)
	}
	opPayload, _ := json.Marshal(map[string]any{
		"id":       "ssh-1",
		"title":    "MacBook Pro",
		"category": "SSH_KEY",
		"fields": []map[string]any{
			{"id": "public_key", "value": "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " MacBook Pro"},
			{"id": "private_key", "value": string(edPEM)},
		},
	})
	pubEntry, ok := ExtractPublicKeyFromOpJSON(opPayload)
	if !ok || !bytes.Equal(pubEntry.Blob, blob) || pubEntry.Comment != "MacBook Pro" {
		t.Fatalf("ExtractPublicKeyFromOpJSON mismatch: ok=%v comment=%q", ok, pubEntry.Comment)
	}
	signer, title, err := ExtractPrivateKeyFromOpJSON(opPayload)
	if err != nil || title != "MacBook Pro" {
		t.Fatalf("ExtractPrivateKeyFromOpJSON failed: %v", err)
	}
	ZeroPrivateKey(signer)

	// 5. OpenSSH private key format (`openssh-key-v1\0`) for Ed25519
	var privBody bytes.Buffer
	binary.Write(&privBody, binary.BigEndian, uint32(0x11223344))
	binary.Write(&privBody, binary.BigEndian, uint32(0x11223344))
	writeSSHString(&privBody, []byte("ssh-ed25519"))
	writeSSHString(&privBody, edPub)
	writeSSHString(&privBody, edPriv)
	writeSSHString(&privBody, []byte("test-comment"))
	for pad := byte(1); privBody.Len()%8 != 0; pad++ {
		privBody.WriteByte(pad)
	}
	var ossh bytes.Buffer
	ossh.WriteString("openssh-key-v1\x00")
	writeSSHString(&ossh, []byte("none"))
	writeSSHString(&ossh, []byte("none"))
	writeSSHString(&ossh, nil)
	binary.Write(&ossh, binary.BigEndian, uint32(1))
	writeSSHString(&ossh, blob)
	writeSSHString(&ossh, privBody.Bytes())
	osshPEM := pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: ossh.Bytes()})
	parsedOSSH, err := ParsePrivateKeyPEM(osshPEM)
	if err != nil {
		t.Fatalf("parse openssh ed25519 key failed: %v", err)
	}
	osshSig, err := Sign(parsedOSSH, msg, 0)
	if err != nil {
		t.Fatalf("sign openssh ed25519 key failed: %v", err)
	}
	_, rest, _ = readSSHString(osshSig)
	rawOSSH, _, _ := readSSHString(rest)
	if !ed25519.Verify(edPub, msg, rawOSSH) {
		t.Fatal("openssh ed25519 signature verification failed")
	}
	ZeroPrivateKey(parsedOSSH)
}

func TestSSHConfigEnableAndRestoreLossless(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	original := "# user comment\n\nHost *\n  IdentityAgent \"~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock\"\n\nHost prod\n  HostName 10.0.0.1\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	proxySock := filepath.Join(dir, "agent.sock")
	upstream, err := EnableSSHConfig(cfgPath, proxySock)
	if err != nil {
		t.Fatalf("EnableSSHConfig failed: %v", err)
	}
	if !strings.HasSuffix(upstream, "2BUA8C4S2C.com.1password/t/agent.sock") {
		t.Fatalf("unexpected detected upstream: %q", upstream)
	}
	if !IsSSHConfigManaged(cfgPath) {
		t.Fatal("expected IsSSHConfigManaged=true")
	}

	// Verify the user's original 1Password Host * + IdentityAgent stays completely untouched
	// and the Match exec block is inserted right above Host *.
	enabledBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	enabledStr := string(enabledBytes)
	origLine := `  IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"`
	if !strings.Contains(enabledStr, origLine) {
		t.Fatalf("expected original 1Password IdentityAgent line to stay untouched:\n%s", enabledStr)
	}
	matchPos := strings.Index(enabledStr, "Match exec ")
	hostStarPos := strings.Index(enabledStr, "\nHost *\n")
	if matchPos < 0 || hostStarPos < 0 || matchPos > hostStarPos {
		t.Fatalf("expected Match exec block immediately before Host *:\n%s", enabledStr)
	}

	// PeekUpstreamFromSSHConfig must still discover 1Password upstream while managed.
	if peeked := PeekUpstreamFromSSHConfig(cfgPath, proxySock); !strings.HasSuffix(peeked, "2BUA8C4S2C.com.1password/t/agent.sock") {
		t.Fatalf("PeekUpstreamFromSSHConfig while managed returned %q", peeked)
	}

	// Idempotent second enable
	if _, err := EnableSSHConfig(cfgPath, proxySock); err != nil {
		t.Fatalf("second EnableSSHConfig failed: %v", err)
	}
	enabledAgain, _ := os.ReadFile(cfgPath)
	if string(enabledAgain) != enabledStr {
		t.Fatalf("second EnableSSHConfig was not idempotent:\nGOT:\n%s\nWANT:\n%s", string(enabledAgain), enabledStr)
	}

	// Restore must match original byte-for-byte
	if err := RestoreSSHConfig(cfgPath); err != nil {
		t.Fatalf("RestoreSSHConfig failed: %v", err)
	}
	if IsSSHConfigManaged(cfgPath) {
		t.Fatal("expected IsSSHConfigManaged=false after restore")
	}
	restored, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != original {
		t.Fatalf("restored config mismatch:\nGOT:\n%s\nWANT:\n%s", string(restored), original)
	}

	// Also verify lossless enable/restore when config has NO Host * block.
	noStarPath := filepath.Join(dir, "config_nostar")
	noStarOrig := "Host prod\n  HostName 10.0.0.1\n"
	if err := os.WriteFile(noStarPath, []byte(noStarOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableSSHConfig(noStarPath, proxySock); err != nil {
		t.Fatal(err)
	}
	if err := RestoreSSHConfig(noStarPath); err != nil {
		t.Fatal(err)
	}
	noStarRestored, _ := os.ReadFile(noStarPath)
	if string(noStarRestored) != noStarOrig {
		t.Fatalf("no-star restored mismatch:\nGOT:\n%q\nWANT:\n%q", string(noStarRestored), noStarOrig)
	}
}

type mockProvider struct {
	cachedBlob []byte
	cachedPriv ed25519.PrivateKey
	hits       atomic.Int32
	misses     atomic.Int32
}

func (m *mockProvider) VerifyPeer(conn net.Conn) error { return nil }
func (m *mockProvider) ResolveCaller(conn net.Conn) string { return "git" }
func (m *mockProvider) SignCached(keyBlob, data []byte, flags uint32, caller string) ([]byte, string, bool, error) {
	if bytes.Equal(keyBlob, m.cachedBlob) {
		m.hits.Add(1)
		sig, err := Sign(m.cachedPriv, data, flags)
		return sig, "MacBook Pro", true, err
	}
	return nil, "", false, nil
}
func (m *mockProvider) CachedPublicKeys() []PublicKeyEntry {
	return []PublicKeyEntry{{Blob: m.cachedBlob, Comment: "MacBook Pro", ItemID: "k1"}}
}
func (m *mockProvider) RecordPassthrough(caller, keyHint string) {
	m.misses.Add(1)
}

func TestServerCacheHitMissAndStopFailoverSymlink(t *testing.T) {
	// Keep temp socket paths short for macOS sun_path 104-byte limit.
	dir, err := os.MkdirTemp("/tmp", "op-ssh-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	upstreamSock := filepath.Join(dir, "up.sock")
	proxySock := filepath.Join(dir, "agent.sock")

	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	cachedBlob, _ := PublicKeyBlobFromPrivate(edPriv)

	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherBlob, _ := PublicKeyBlobFromPrivate(otherPriv)

	var upstreamSignCalls atomic.Int32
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
					msg, err := readAgentMessage(conn)
					if err != nil {
						return
					}
					switch msg[0] {
					case msgRequestIdentities:
						_ = writeAgentMessage(conn, encodeIdentitiesAnswer([]PublicKeyEntry{
							{Blob: cachedBlob, Comment: "MacBook Pro"},
							{Blob: otherBlob, Comment: "Uncached Key"},
						}))
					case msgSignRequest:
						upstreamSignCalls.Add(1)
						kb, data, flags, err := parseSignRequest(msg[1:])
						if err != nil {
							_ = writeAgentMessage(conn, []byte{msgFailure})
							continue
						}
						var signer crypto.Signer = otherPriv
						if bytes.Equal(kb, cachedBlob) {
							signer = edPriv
						}
						sig, err := Sign(signer, data, flags)
						if err != nil {
							_ = writeAgentMessage(conn, []byte{msgFailure})
							continue
						}
						var resp bytes.Buffer
						resp.WriteByte(msgSignResponse)
						writeSSHString(&resp, sig)
						_ = writeAgentMessage(conn, resp.Bytes())
					}
				}
			}(c)
		}
	}()

	prov := &mockProvider{cachedBlob: cachedBlob, cachedPriv: edPriv}
	srv := NewServer(proxySock, upstreamSock, prov)
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}

	signVia := func(sock string, keyBlob, data []byte) ([]byte, error) {
		c, err := net.Dial("unix", sock)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		var req bytes.Buffer
		req.WriteByte(msgSignRequest)
		writeSSHString(&req, keyBlob)
		writeSSHString(&req, data)
		var fbuf [4]byte
		binary.BigEndian.PutUint32(fbuf[:], 0)
		req.Write(fbuf[:])
		if err := writeAgentMessage(c, req.Bytes()); err != nil {
			return nil, err
		}
		resp, err := readAgentMessage(c)
		if err != nil {
			return nil, err
		}
		if len(resp) == 0 || resp[0] != msgSignResponse {
			t.Fatalf("expected msgSignResponse, got %v", resp)
		}
		sigBlob, _, err := readSSHString(resp[1:])
		return sigBlob, err
	}

	payload := []byte("git-push-auth-challenge")

	// 1. Cached key -> signed in RAM, 0 upstream sign calls!
	sigBlob, err := signVia(proxySock, cachedBlob, payload)
	if err != nil {
		t.Fatalf("cached sign failed: %v", err)
	}
	_, rest, _ := readSSHString(sigBlob)
	rawSig, _, _ := readSSHString(rest)
	if !ed25519.Verify(edPub, payload, rawSig) {
		t.Fatal("cached ed25519 sig invalid")
	}
	if upstreamSignCalls.Load() != 0 || prov.hits.Load() != 1 {
		t.Fatalf("expected 0 upstream calls & 1 cache hit, got upstream=%d hits=%d", upstreamSignCalls.Load(), prov.hits.Load())
	}

	// 2. Uncached key -> transparently forwarded to upstream!
	sigBlob2, err := signVia(proxySock, otherBlob, payload)
	if err != nil {
		t.Fatalf("uncached sign failed: %v", err)
	}
	_, rest, _ = readSSHString(sigBlob2)
	rawSig2, _, _ := readSSHString(rest)
	if !ed25519.Verify(otherPub, payload, rawSig2) {
		t.Fatal("upstream ed25519 sig invalid")
	}
	if upstreamSignCalls.Load() != 1 || prov.misses.Load() != 1 {
		t.Fatalf("expected 1 upstream call & 1 miss, got upstream=%d misses=%d", upstreamSignCalls.Load(), prov.misses.Load())
	}

	// 3. Stop server -> proxySock MUST become a failover symlink straight to upstreamSock!
	srv.Stop()
	info, err := os.Lstat(proxySock)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected failover symlink after Stop(), got info=%v err=%v", info, err)
	}
	// Connecting through proxySock after Stop() STILL succeeds directly via upstream!
	sigBlob3, err := signVia(proxySock, cachedBlob, payload)
	if err != nil {
		t.Fatalf("sign after Stop() via failover symlink failed: %v", err)
	}
	_, rest, _ = readSSHString(sigBlob3)
	rawSig3, _, _ := readSSHString(rest)
	if !ed25519.Verify(edPub, payload, rawSig3) {
		t.Fatal("failover ed25519 sig invalid")
	}
	if upstreamSignCalls.Load() != 2 {
		t.Fatalf("expected failover sign to hit upstream directly (count=2), got %d", upstreamSignCalls.Load())
	}
}

func TestServerIdentitiesFallbackWhenUpstreamLockedOrEmpty(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "op-ssh-lock-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	upstreamSock := filepath.Join(dir, "up.sock")
	proxySock := filepath.Join(dir, "agent.sock")

	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	cachedBlob, _ := PublicKeyBlobFromPrivate(edPriv)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherBlob, _ := PublicKeyBlobFromPrivate(otherPriv)

	// mode: 0 = msgFailure (locked), 1 = 0 keys (locked/hidden), 2 = 1 upstream key (unlocked, respects agent.toml)
	var mode atomic.Int32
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
					msg, err := readAgentMessage(conn)
					if err != nil {
						return
					}
					if msg[0] == msgRequestIdentities {
						switch mode.Load() {
						case 0:
							_ = writeAgentMessage(conn, []byte{msgFailure})
						case 1:
							_ = writeAgentMessage(conn, encodeIdentitiesAnswer(nil))
						case 2:
							_ = writeAgentMessage(conn, encodeIdentitiesAnswer([]PublicKeyEntry{
								{Blob: otherBlob, Comment: "AgentTomlOnly"},
							}))
						}
					}
				}
			}(c)
		}
	}()

	prov := &mockProvider{cachedBlob: cachedBlob, cachedPriv: edPriv}
	srv := NewServer(proxySock, upstreamSock, prov)
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	defer srv.Stop()

	listKeys := func() []byte {
		t.Helper()
		c, err := net.Dial("unix", proxySock)
		if err != nil {
			t.Fatalf("dial proxy: %v", err)
		}
		defer c.Close()
		if err := writeAgentMessage(c, []byte{msgRequestIdentities}); err != nil {
			t.Fatalf("write identities req: %v", err)
		}
		resp, err := readAgentMessage(c)
		if err != nil {
			t.Fatalf("read identities resp: %v", err)
		}
		return resp
	}

	// 1. Upstream returns msgFailure (locked) -> MUST fall back to cached RAM public key!
	mode.Store(0)
	resp0 := listKeys()
	if cnt, ok := identitiesAnswerCount(resp0); !ok || cnt != 1 || !bytes.Contains(resp0, cachedBlob) {
		t.Fatalf("expected fallback to 1 cached key on upstream msgFailure, got ok=%v cnt=%d resp=%x", ok, cnt, resp0)
	}

	// 2. Upstream returns 0 keys (locked) -> MUST fall back to cached RAM public key!
	mode.Store(1)
	resp1 := listKeys()
	if cnt, ok := identitiesAnswerCount(resp1); !ok || cnt != 1 || !bytes.Contains(resp1, cachedBlob) {
		t.Fatalf("expected fallback to 1 cached key on upstream 0 keys, got ok=%v cnt=%d resp=%x", ok, cnt, resp1)
	}

	// 3. Upstream returns >=1 key (unlocked with agent.toml filter) -> MUST preserve upstream response verbatim!
	mode.Store(2)
	resp2 := listKeys()
	if cnt, ok := identitiesAnswerCount(resp2); !ok || cnt != 1 || !bytes.Contains(resp2, otherBlob) || bytes.Contains(resp2, cachedBlob) {
		t.Fatalf("expected verbatim upstream key list when unlocked, got ok=%v cnt=%d", ok, cnt)
	}

	// 4. Upstream returns msgFailure AND no cached keys -> MUST forward msgFailure verbatim.
	srvNoCache := NewServer(filepath.Join(dir, "agent-empty.sock"), upstreamSock, nil)
	if err := srvNoCache.Start(); err != nil {
		t.Fatalf("start empty-provider server: %v", err)
	}
	defer srvNoCache.Stop()
	mode.Store(0)
	c, err := net.Dial("unix", srvNoCache.SocketPath())
	if err != nil {
		t.Fatalf("dial empty-provider proxy: %v", err)
	}
	defer c.Close()
	_ = writeAgentMessage(c, []byte{msgRequestIdentities})
	respFail, err := readAgentMessage(c)
	if err != nil || len(respFail) != 1 || respFail[0] != msgFailure {
		t.Fatalf("expected msgFailure passthrough with no cached keys, got resp=%v err=%v", respFail, err)
	}
}

type mockContextualProvider struct {
	mockProvider
	ctx        CallerContext
	lastHitCtx CallerContext
	lastPasCtx CallerContext
	lastPasKey string
	ctxHits    atomic.Int32
	ctxMisses  atomic.Int32
}

func (m *mockContextualProvider) ResolveCallerContext(conn net.Conn) CallerContext { return m.ctx }
func (m *mockContextualProvider) SignCachedWithContext(keyBlob, data []byte, flags uint32, ctx CallerContext) ([]byte, string, bool, error) {
	if bytes.Equal(keyBlob, m.cachedBlob) {
		m.lastHitCtx = ctx
		m.ctxHits.Add(1)
		sig, err := Sign(m.cachedPriv, data, flags)
		return sig, "MacBook Pro", true, err
	}
	return nil, "", false, nil
}
func (m *mockContextualProvider) RecordPassthroughWithContext(ctx CallerContext, keyHint string) {
	m.lastPasCtx = ctx
	m.lastPasKey = keyHint
	m.ctxMisses.Add(1)
}

func TestServerDispatchesContextualProviderOverUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "op-ssh-ctx-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	upstreamSock := filepath.Join(dir, "up.sock")
	proxySock := filepath.Join(dir, "agent.sock")

	_, cachedPriv, _ := ed25519.GenerateKey(rand.Reader)
	cachedBlob, _ := PublicKeyBlobFromPrivate(cachedPriv)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherBlob, _ := PublicKeyBlobFromPrivate(otherPriv)

	// Minimal mock upstream SSH agent that signs with otherPriv.
	upLn, err := net.Listen("unix", upstreamSock)
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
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
					msg, err := readAgentMessage(conn)
					if err != nil || len(msg) == 0 {
						return
					}
					if msg[0] == msgSignRequest {
						_, data, flags, _ := parseSignRequest(msg[1:])
						sig, _ := Sign(otherPriv, data, flags)
						var resp bytes.Buffer
						resp.WriteByte(msgSignResponse)
						writeSSHString(&resp, sig)
						_ = writeAgentMessage(conn, resp.Bytes())
					}
				}
			}(c)
		}
	}()

	prov := &mockContextualProvider{
		mockProvider: mockProvider{cachedBlob: cachedBlob, cachedPriv: cachedPriv},
		ctx:          CallerContext{Caller: "AGY · Git", Command: "git push", Target: "github.com"},
	}
	srv := NewServer(proxySock, upstreamSock, prov)
	if err := srv.Start(); err != nil {
		t.Fatalf("start contextual proxy: %v", err)
	}
	defer srv.Stop()

	conn, err := net.Dial("unix", proxySock)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	sendSign := func(blob []byte) []byte {
		var req bytes.Buffer
		req.WriteByte(msgSignRequest)
		writeSSHString(&req, blob)
		writeSSHString(&req, []byte("challenge-data"))
		req.Write([]byte{0, 0, 0, 0})
		if err := writeAgentMessage(conn, req.Bytes()); err != nil {
			t.Fatalf("write sign request: %v", err)
		}
		resp, err := readAgentMessage(conn)
		if err != nil {
			t.Fatalf("read sign response: %v", err)
		}
		return resp
	}

	// 1. Cached key MUST hit SignCachedWithContext with full CallerContext.
	if resp := sendSign(cachedBlob); len(resp) < 10 || resp[0] != msgSignResponse {
		t.Fatalf("expected cached sign response, got %x", resp)
	}
	if prov.ctxHits.Load() != 1 || prov.hits.Load() != 0 || prov.lastHitCtx != prov.ctx {
		t.Fatalf("expected SignCachedWithContext hit with %+v, got ctxHits=%d legacyHits=%d ctx=%+v", prov.ctx, prov.ctxHits.Load(), prov.hits.Load(), prov.lastHitCtx)
	}

	// 2. Uncached key MUST forward upstream and call RecordPassthroughWithContext with full CallerContext.
	if resp := sendSign(otherBlob); len(resp) < 10 || resp[0] != msgSignResponse {
		t.Fatalf("expected upstream sign response, got %x", resp)
	}
	if prov.ctxMisses.Load() != 1 || prov.misses.Load() != 0 || prov.lastPasCtx != prov.ctx || prov.lastPasKey != "ssh-ed25519" {
		t.Fatalf("expected RecordPassthroughWithContext with %+v, got ctxMisses=%d legacyMisses=%d ctx=%+v key=%q", prov.ctx, prov.ctxMisses.Load(), prov.misses.Load(), prov.lastPasCtx, prov.lastPasKey)
	}
}
