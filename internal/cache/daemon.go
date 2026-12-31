package cache

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
	"github.com/xiaoquanidea/1password-cli-cache/internal/classify"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/opready"
	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

type snapshotItem struct {
	ciphertext []byte // AES-256-GCM nonce || ciphertext (encrypted under snapshotAEAD)
	plainSize  int
}

type encryptedSnapshot struct {
	seq              uint64
	scope            string
	scopeLabel       string
	categories       []string
	vaultFilter      string
	tagsFilter       []string
	index            *vaultindex.IndexState
	cipherItems      map[string]snapshotItem
	sshPubKeys       map[string]sshagent.PublicKeyEntry
	totalBytes       int64
	createdAt        time.Time
	expiresAt        time.Time // wall-clock deadline (tracks real time across macOS sleep)
	expiresAtMono    time.Time // monotonic deadline (prevents backward clock jumps extending TTL)
	ttlSeconds       int64
	keepOnLock       bool
	failedCount      int
	budgetTruncated  bool
	incompleteVaults []string
	newItemHints     map[string]struct{}
}

type cacheEntry struct {
	id            string
	ciphertext    []byte // AES-256-GCM nonce || ciphertext
	plainSize     int
	ttlSeconds    int64
	expiresAt     time.Time // wall-clock deadline (tracks real time across macOS sleep)
	expiresAtMono time.Time // monotonic deadline (prevents backward clock jumps extending TTL)
	createdAt     time.Time
	summary       string
	targetHint    string
}

// wallClock strips the monotonic clock reading so comparisons and durations track real
// calendar time across macOS sleep/wake cycles.
func wallClock(t time.Time) time.Time {
	return t.Round(0)
}

// isExpired returns true if either real wall-clock time OR awake monotonic time has reached
// the deadline. Secrets never survive past expires_at across sleep AND backward clock jumps
// can never extend a secret's RAM lifetime.
func isExpired(now, expiresAtWall, expiresAtMono time.Time) bool {
	if !wallClock(now).Before(expiresAtWall) {
		return true
	}
	if !expiresAtMono.IsZero() && !now.Before(expiresAtMono) {
		return true
	}
	return false
}

// remainingDuration returns min(wallRemaining, monoRemaining), clamped >= 0, so
// remaining_seconds always matches expires_at across sleep and never grows on clock rollback.
func remainingDuration(now, expiresAtWall, expiresAtMono time.Time) time.Duration {
	rem := expiresAtWall.Sub(wallClock(now))
	if !expiresAtMono.IsZero() {
		if monoRem := expiresAtMono.Sub(now); monoRem < rem {
			rem = monoRem
		}
	}
	if rem < 0 {
		return 0
	}
	return rem
}

type inflightCall struct {
	token        string
	done         chan struct{}
	expiresAt    time.Time
	startedAt    time.Time
	gen          uint64
	snapshotSeq  uint64
	accountScope string
	peerPID      int
	caller       string
	missReason   string
}

type hourStat struct {
	hits   uint64
	misses uint64
}

// Daemon holds cached op outputs strictly in RAM (encrypted under an ephemeral mlock'd key)
// and serves requests over a per-user Unix domain socket protected by flock + peer UID checks.
type Daemon struct {
	sockPath  string
	startedAt time.Time

	mu              sync.Mutex
	cfg             config.Config
	masterKey       []byte
	aead            cipher.AEAD
	snapshotKey     []byte
	snapshotAEAD    cipher.AEAD
	stopping        bool
	generation      uint64
	snapshotSeq     uint64
	agentDetector   func(pid int) bool // optional test hook; defaults to isAgentProcessChain
	nextEntryID     uint64
	nextEventID     uint64
	totalBytes      int64
	entries         map[string]*cacheEntry
	inflight        map[string]*inflightCall
	snapshot        *encryptedSnapshot
	lastSnapshotEnd *SnapshotEndInfo
	catalogVaults   []string
	catalogTags     []string
	preauthProgress PreauthProgress
	preauthSeq      uint64
	preauthGen      uint64
	preauthPID      int
	preauthPGID     int
	preauthErrUntil time.Time
	hits            uint64
	misses          uint64
	todayDate       string
	todayHits       uint64
	todayMisses     uint64
	hourly          map[string]*hourStat // key: "2006-01-02T15"
	events          []ActivityEvent
	eventTimes      []time.Time

	lockFile        *os.File
	listener        net.Listener
	sshSyncMu       sync.Mutex
	sshServer       *sshagent.Server
	analyticsSyncMu sync.Mutex
	analytics       *analytics.Store
	stopCh          chan struct{}
	stoppedCh chan struct{}
	stopOnce  sync.Once
}

func NewDaemon(sockPath string, defaultTTL time.Duration) *Daemon {
	cfg := config.Load()
	if defaultTTL > 0 {
		secs := int64(defaultTTL.Seconds())
		cfg.TTLSeconds = secs
		cfg.PreauthTTLSeconds = secs
	}
	return NewDaemonWithConfig(sockPath, cfg)
}

func NewDaemonWithConfig(sockPath string, cfg config.Config) *Daemon {
	cfg = cfg.Clamp()
	now := time.Now()
	d := &Daemon{
		sockPath:  sockPath,
		startedAt: now,
		cfg:       cfg,
		entries:   make(map[string]*cacheEntry),
		inflight:  make(map[string]*inflightCall),
		todayDate: now.Format("2006-01-02"),
		hourly:    make(map[string]*hourStat),
		events:    make([]ActivityEvent, 0, MaxEvents),
		stopCh:    make(chan struct{}),
		stoppedCh: make(chan struct{}),
	}
	d.initKeyLocked()
	d.initSnapshotKeyLocked()
	return d
}

func (d *Daemon) initKeyLocked() {
	if len(d.masterKey) == 0 {
		d.masterKey = make([]byte, 32)
		lockMemory(d.masterKey)
	} else {
		zeroBytes(d.masterKey)
	}
	if _, err := rand.Read(d.masterKey); err != nil {
		panic("op-cache: failed to generate random memory key: " + err.Error())
	}
	block, err := aes.NewCipher(d.masterKey)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	d.aead = aead
}

func (d *Daemon) initSnapshotKeyLocked() {
	if len(d.snapshotKey) == 0 {
		d.snapshotKey = make([]byte, 32)
		lockMemory(d.snapshotKey)
	} else {
		zeroBytes(d.snapshotKey)
	}
	if _, err := rand.Read(d.snapshotKey); err != nil {
		panic("op-cache: failed to generate random snapshot key: " + err.Error())
	}
	block, err := aes.NewCipher(d.snapshotKey)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	d.snapshotAEAD = aead
}

func (d *Daemon) encryptLocked(plain []byte) ([]byte, error) {
	if d.aead == nil {
		return nil, errors.New("daemon stopping")
	}
	nonce := make([]byte, d.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return d.aead.Seal(nonce, nonce, plain, nil), nil
}

func (d *Daemon) decryptLocked(sealed []byte) ([]byte, error) {
	if d.aead == nil {
		return nil, errors.New("daemon stopping")
	}
	ns := d.aead.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("corrupted ciphertext")
	}
	return d.aead.Open(nil, sealed[:ns], sealed[ns:], nil)
}

func (d *Daemon) encryptSnapshotLocked(plain []byte) ([]byte, error) {
	if d.snapshotAEAD == nil {
		return nil, errors.New("daemon stopping")
	}
	nonce := make([]byte, d.snapshotAEAD.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return d.snapshotAEAD.Seal(nonce, nonce, plain, nil), nil
}

func (d *Daemon) decryptSnapshotLocked(sealed []byte) ([]byte, error) {
	if d.snapshotAEAD == nil {
		return nil, errors.New("daemon stopping")
	}
	ns := d.snapshotAEAD.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("corrupted ciphertext")
	}
	return d.snapshotAEAD.Open(nil, sealed[:ns], sealed[ns:], nil)
}

func (d *Daemon) recordMetricLocked(now time.Time, isHit bool) {
	day := now.Format("2006-01-02")
	if day != d.todayDate {
		d.todayDate = day
		d.todayHits = 0
		d.todayMisses = 0
	}
	hk := now.Format("2006-01-02T15")
	hs, ok := d.hourly[hk]
	if !ok {
		hs = &hourStat{}
		d.hourly[hk] = hs
		// Prune buckets older than 36 hours.
		cutoff := now.Add(-36 * time.Hour).Format("2006-01-02T15")
		for k := range d.hourly {
			if k < cutoff {
				delete(d.hourly, k)
			}
		}
	}
	if isHit {
		d.hits++
		d.todayHits++
		hs.hits++
	} else {
		d.misses++
		d.todayMisses++
		hs.misses++
	}
}

func (d *Daemon) appendEventLocked(now time.Time, caller, cmd, hint, outcome string, sizeBytes int) {
	d.recordEventLocked(now, "daemon", outcome, "", caller, cmd, hint, "", sizeBytes)
}

func (d *Daemon) appendEventWithReasonLocked(evTime time.Time, caller, cmd, hint, outcome string, sizeBytes int, missReason string) {
	d.recordEventLocked(evTime, "daemon", outcome, "", caller, cmd, hint, missReason, sizeBytes)
}

func (d *Daemon) recordEventLocked(evTime time.Time, channel, outcome, hitSource, caller, cmd, hint, missReason string, sizeBytes int) {
	if evTime.IsZero() {
		evTime = time.Now()
	}
	d.nextEventID++
	if caller == "" {
		caller = "op"
	}
	if cmd == "" {
		cmd = "op"
	}
	ev := ActivityEvent{
		ID:         fmt.Sprintf("ev-%d", d.nextEventID),
		Timestamp:  evTime.Format(time.RFC3339),
		Caller:     caller,
		Command:    cmd,
		TargetHint: hint,
		Outcome:    outcome,
		SizeBytes:  sizeBytes,
		MissReason: missReason,
	}

	// Maintain chronological order stably so delayed miss completions (recorded with
	// Acquire startedAt) never invert ahead of concurrent incremental sync events.
	pos := len(d.events)
	for pos > 0 && evTime.Before(d.eventTimes[pos-1]) {
		pos--
	}
	d.events = append(d.events, ActivityEvent{})
	d.eventTimes = append(d.eventTimes, time.Time{})
	if pos < len(d.events)-1 {
		copy(d.events[pos+1:], d.events[pos:])
		copy(d.eventTimes[pos+1:], d.eventTimes[pos:])
	}
	d.events[pos] = ev
	d.eventTimes[pos] = evTime

	if len(d.events) > MaxEvents {
		trim := len(d.events) - MaxEvents
		copy(d.events, d.events[trim:])
		d.events = d.events[:MaxEvents]
		copy(d.eventTimes, d.eventTimes[trim:])
		d.eventTimes = d.eventTimes[:MaxEvents]
	}

	d.persistEventLocked(evTime, channel, outcome, hitSource, caller, cmd, hint, missReason, sizeBytes)
}

// Start creates the 0700 directory, acquires an exclusive flock, and listens on a 0600 Unix socket.
func (d *Daemon) Start() error {
	disableCoreDumps()

	dir := filepath.Dir(d.sockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create socket dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod socket dir: %w", err)
	}

	lockPath := filepath.Join(dir, "daemon.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open lock file: %w", err)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lf.Close()
		return errors.New("daemon already running on " + d.sockPath)
	}
	// Record PID inside the locked file so `stop` can still terminate the daemon cleanly
	// if Unix socket connections are blocked by a sandbox (e.g. Homebrew 7.0 Seatbelt).
	_ = lf.Truncate(0)
	_, _ = lf.Seek(0, 0)
	_, _ = lf.WriteString(fmt.Sprintf("%d\n", os.Getpid()))
	_ = lf.Sync()

	_ = os.Remove(d.sockPath)

	oldMask := syscall.Umask(0o077)
	ln, err := net.Listen("unix", d.sockPath)
	syscall.Umask(oldMask)
	if err != nil {
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
		return fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(d.sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(d.sockPath)
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
		return fmt.Errorf("chmod socket: %w", err)
	}

	d.lockFile = lf
	d.listener = ln

	d.syncAnalytics(true, true)
	d.syncSSHAgent(true)

	go d.sweepLoop()
	go d.acceptLoop()
	return nil
}

// Run starts the daemon and blocks until shutdown signal or Stop().
func (d *Daemon) Run() error {
	if err := d.Start(); err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-sigCh:
		d.Stop()
	case <-d.stopCh:
	}
	<-d.stoppedCh
	return nil
}

// Stop shuts down the daemon, shreds the memory keys and all cached ciphertexts, kills any active preauth worker, and releases the socket + flock.
func (d *Daemon) Stop() {
	d.stopOnce.Do(func() {
		defer close(d.stoppedCh)
		close(d.stopCh)
		if d.listener != nil {
			_ = d.listener.Close()
		}
		d.mu.Lock()
		d.stopping = true
		d.preauthSeq++
		pgid := d.preauthPGID
		pid := d.preauthPID
		d.preauthProgress = PreauthProgress{}
		d.preauthPID = 0
		d.preauthPGID = 0
		d.generation++
		for k, e := range d.entries {
			zeroBytes(e.ciphertext)
			delete(d.entries, k)
		}
		d.shredSnapshotLocked()
		d.totalBytes = 0
		for k, in := range d.inflight {
			evTime := in.startedAt
			if evTime.IsZero() {
				evTime = time.Now()
			}
			reason := in.missReason
			if reason == "" {
				reason = "daemon_stopped"
			}
			d.persistEventLocked(evTime, "op", "miss", "", in.caller, "op", "", reason, 0)
			close(in.done)
			delete(d.inflight, k)
		}
		zeroBytes(d.masterKey)
		zeroBytes(d.snapshotKey)
		d.aead = nil
		d.snapshotAEAD = nil
		d.mu.Unlock()

		killPreauthProcess(pgid, pid)
		d.syncSSHAgent(false)
		// Flush and checkpoint SQLite BEFORE releasing daemon.lock so an immediate restart
		// observes all committed metrics and events cleanly.
		d.syncAnalytics(false, false)

		_ = os.Remove(d.sockPath)
		if d.lockFile != nil {
			_ = syscall.Flock(int(d.lockFile.Fd()), syscall.LOCK_UN)
			_ = d.lockFile.Close()
		}
	})
}

func killPreauthProcess(pgid, pid int) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	if pid > 0 && pid != pgid {
		if g, err := syscall.Getpgid(pid); err == nil && g == pid && g != syscall.Getpgrp() {
			_ = syscall.Kill(-g, syscall.SIGTERM)
		} else {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}

func (d *Daemon) acceptLoop() {
	for {
		conn, err := d.listener.Accept()
		if err != nil {
			select {
			case <-d.stopCh:
				return
			default:
				continue
			}
		}
		go d.handleConn(conn)
	}
}

func (d *Daemon) sweepLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	tickCount := 0
	for {
		select {
		case <-d.stopCh:
			return
		case now := <-ticker.C:
			tickCount++
			d.mu.Lock()
			for k, in := range d.inflight {
				if !now.Before(in.expiresAt) || (in.peerPID > 0 && !processAlive(in.peerPID)) {
					evTime := in.startedAt
					if evTime.IsZero() {
						evTime = now
					}
					reason := in.missReason
					if reason == "" {
						reason = "inflight_expired"
					}
					d.recordEventLocked(evTime, "op", "miss", "", in.caller, "op", "", reason, 0)
					close(in.done)
					delete(d.inflight, k)
				}
			}
			if d.preauthProgress.Running && d.preauthPID > 0 && !processAlive(d.preauthPID) {
				d.preauthProgress = PreauthProgress{}
				d.preauthPID = 0
				d.preauthPGID = 0
			}
			d.expireSnapshotLocked(now)
			if tickCount%15 == 0 {
				for k, e := range d.entries {
					if isExpired(now, e.expiresAt, e.expiresAtMono) {
						d.deleteEntryLocked(k, e)
					}
				}
			}
			d.mu.Unlock()
		}
	}
}

func (d *Daemon) handleConn(conn net.Conn) {
	defer conn.Close()

	if err := verifyPeerUID(conn); err != nil {
		return
	}
	callerPID := peerPID(conn)

	d.mu.Lock()
	deadlineDur := d.cfg.InflightTimeout() + 20*time.Second
	maxWireBytes := d.cfg.MaxTotalBytes*4/3 + 512*1024
	if maxWireBytes < 32*1024*1024 {
		maxWireBytes = 32 * 1024 * 1024
	}
	d.mu.Unlock()
	if deadlineDur < 60*time.Second {
		deadlineDur = 60 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(deadlineDur))

	limited := io.LimitReader(conn, maxWireBytes)
	reader := bufio.NewReaderSize(limited, 32*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		zeroBytes(line)
		return
	}
	defer zeroBytes(line)

	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		d.writeResp(conn, Response{Status: "error", Error: "invalid json"})
		return
	}
	defer zeroBytes(req.Data)
	defer func() {
		if req.Snapshot != nil {
			for k, b := range req.Snapshot.ItemFullJSONs {
				zeroBytes(b)
				delete(req.Snapshot.ItemFullJSONs, k)
			}
		}
	}()

	switch req.Op {
	case "acquire":
		caller := resolveCallerName(callerPID)
		resp := d.handleAcquire(req.Key, req.Args, req.AccountScope, req.DefaultFormat, req.DefaultVault, req.NonInteractive, req.AllowMissFallback, callerPID, caller)
		defer zeroBytes(resp.Data)
		d.writeResp(conn, resp)
	case "put":
		resp := d.handlePut(req)
		d.writeResp(conn, resp)
	case "put_snapshot":
		caller := resolveCallerName(callerPID)
		resp := d.handlePutSnapshot(req.Snapshot, caller)
		d.writeResp(conn, resp)
	case "snapshot_meta":
		resp := d.handleSnapshotMeta()
		d.writeResp(conn, resp)
	case "preauth_progress":
		d.handlePreauthProgress(req.Progress, callerPID)
		d.writeResp(conn, Response{Status: "ok"})
	case "start_preauth":
		resp := d.handleStartPreauth(req.Preauth)
		d.writeResp(conn, resp)
	case "catalog":
		resp := d.handleCatalog(req.Refresh)
		d.writeResp(conn, resp)
	case "cancel_preauth":
		d.handleCancelPreauth()
		d.writeResp(conn, Response{Status: "ok"})
	case "abort":
		resp := d.handleAbort(req)
		d.writeResp(conn, resp)
	case "clear":
		caller := resolveCallerName(callerPID)
		n := d.handleClear(caller, req.Reason, req.Source)
		d.writeResp(conn, Response{Status: "ok", Cleared: n})
	case "invalidate_mutation":
		caller := resolveCallerName(callerPID)
		n := d.handleInvalidateMutation(req, caller)
		d.writeResp(conn, Response{Status: "ok", Cleared: n})
	case "reconcile_list":
		caller := resolveCallerName(callerPID)
		n := d.handleReconcileList(req, caller)
		d.writeResp(conn, Response{Status: "ok", Cleared: n})
	case "delete":
		caller := resolveCallerName(callerPID)
		ok := d.handleDelete(req.ID, caller)
		d.writeResp(conn, Response{Status: "ok", Deleted: ok})
	case "delete_snapshot_item":
		caller := resolveCallerName(callerPID)
		ok := d.handleDeleteSnapshotItem(req.ID, caller)
		d.writeResp(conn, Response{Status: "ok", Deleted: ok})
	case "reload_config":
		stats := d.handleReloadConfig()
		d.writeResp(conn, Response{Status: "ok", Stats: stats})
	case "status":
		stats := d.handleStatus()
		d.writeResp(conn, Response{Status: "ok", Stats: stats})
	case "analytics":
		resp := d.handleAnalytics(req.AnalyticsDays)
		d.writeResp(conn, resp)
	case "analytics_flush":
		resp := d.handleAnalyticsFlush()
		d.writeResp(conn, resp)
	case "analytics_reset":
		resp := d.handleAnalyticsReset(req.EventsOnly)
		d.writeResp(conn, resp)
	case "shutdown":
		d.writeResp(conn, Response{Status: "ok"})
		go d.Stop()
	default:
		d.writeResp(conn, Response{Status: "error", Error: "unknown op"})
	}
}

func (d *Daemon) handleAcquire(key string, args []string, accountScope, defaultFormat, defaultVault string, nonInteractive, allowMissFallback bool, callerPID int, caller string) Response {
	if key == "" {
		return Response{Status: "error", Error: "empty key"}
	}

	checkedAgent := false
	cachedIsAgent := false

	for {
		now := time.Now()
		d.mu.Lock()
		if d.stopping {
			d.mu.Unlock()
			return Response{Status: "error", Error: "daemon stopping"}
		}
		waitTimeout := d.cfg.InflightTimeout()

		if e, ok := d.entries[key]; ok {
			if !isExpired(now, e.expiresAt, e.expiresAtMono) {
				plain, err := d.decryptLocked(e.ciphertext)
				if err == nil {
					d.recordMetricLocked(now, true)
					d.recordEventLocked(now, "op", "hit", "ondemand", caller, e.summary, e.targetHint, "", e.plainSize)
					d.mu.Unlock()
					return Response{Status: "hit", Data: plain, HitSource: "ondemand"}
				}
			}
			d.deleteEntryLocked(key, e)
		}

		// Try resolving directly from the active encrypted vault snapshot before triggering Touch ID.
		snapMissReason := "no_snapshot"
		if d.snapshot != nil {
			d.expireSnapshotLocked(now)
			if d.snapshot != nil {
				snapMissReason = ""
				if len(args) == 0 {
					snapMissReason = "bypass_env"
				} else {
					res := d.snapshot.index.Resolve(vaultindex.QueryInput{
						Args:          args,
						AccountScope:  accountScope,
						DefaultFormat: defaultFormat,
						DefaultVault:  defaultVault,
					}, func(itemID string) ([]byte, error) {
						si, ok := d.snapshot.cipherItems[itemID]
						if !ok {
							return nil, errors.New("item not in snapshot")
						}
						return d.decryptSnapshotLocked(si.ciphertext)
					})
					if res.Matched {
						d.recordMetricLocked(now, true)
						d.recordEventLocked(now, "op", "hit", "snapshot", caller, res.Summary, res.TargetHint, "", len(res.Output))
						d.mu.Unlock()
						return Response{Status: "hit", Data: res.Output, HitSource: "snapshot"}
					}
					snapMissReason = res.MissReason
					if res.AuthoritativeMiss && !allowMissFallback {
						policy := d.cfg.SnapshotMissPolicy
						if policy == "" {
							policy = config.DefaultSnapshotMissPolicy
						}
						shouldDeny := false
						switch policy {
						case config.SnapshotMissPolicyPassthrough:
							shouldDeny = false
						case config.SnapshotMissPolicyStrict:
							shouldDeny = true
						default: // SnapshotMissPolicyAgents
							if nonInteractive {
								shouldDeny = true
							} else if !checkedAgent {
								detector := d.agentDetector
								if detector == nil {
									detector = isAgentProcessChain
								}
								d.mu.Unlock()
								cachedIsAgent = detector(callerPID)
								checkedAgent = true
								continue
							} else {
								shouldDeny = cachedIsAgent
							}
						}
						if shouldDeny {
							summary := res.Summary
							if summary == "" {
								summary = "op"
							}
							d.recordEventLocked(now, "op", "blocked", "", caller, summary, res.TargetHint, res.MissReason, 0)
							d.mu.Unlock()
							return Response{
								Status:      "deny",
								MissReason:  res.MissReason,
								DenyMessage: res.DenyMessage,
							}
						}
					}
				}
			}
		}

		if in, ok := d.inflight[key]; ok {
			if now.Before(in.expiresAt) && (in.peerPID == 0 || processAlive(in.peerPID)) {
				done := in.done
				d.mu.Unlock()
				select {
				case <-done:
					continue
				case <-d.stopCh:
					return Response{Status: "error", Error: "daemon stopping"}
				case <-time.After(waitTimeout):
					return Response{Status: "timeout"}
				}
			}
			evTime := in.startedAt
			if evTime.IsZero() {
				evTime = now
			}
			reason := in.missReason
			if reason == "" {
				reason = "inflight_expired"
			}
			d.recordEventLocked(evTime, "op", "miss", "", in.caller, "op", "", reason, 0)
			close(in.done)
			delete(d.inflight, key)
		}

		tok := randomToken()
		snapSeq := uint64(0)
		if d.snapshot != nil {
			snapSeq = d.snapshot.seq
		}
		d.inflight[key] = &inflightCall{
			token:        tok,
			done:         make(chan struct{}),
			expiresAt:    now.Add(waitTimeout),
			startedAt:    now,
			gen:          d.generation,
			snapshotSeq:  snapSeq,
			accountScope: accountScope,
			peerPID:      callerPID,
			caller:       caller,
			missReason:   snapMissReason,
		}
		d.recordMetricLocked(now, false)
		d.mu.Unlock()
		return Response{Status: "miss", Token: tok, MissReason: snapMissReason}
	}
}

func (d *Daemon) handlePut(req Request) Response {
	defer zeroBytes(req.Data)
	defer zeroBytes(req.UpsertData)

	if req.Key == "" || req.Token == "" {
		return Response{Status: "error", Error: "missing key or inflight token"}
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.stopping {
		return Response{Status: "error", Error: "daemon stopping"}
	}

	in, ok := d.inflight[req.Key]
	if !ok || in.token != req.Token {
		return Response{Status: "error", Error: "invalid or expired inflight token"}
	}

	defer func() {
		close(in.done)
		delete(d.inflight, req.Key)
	}()

	if in.gen != d.generation {
		evTime := in.startedAt
		if evTime.IsZero() {
			evTime = time.Now()
		}
		d.persistEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
		return Response{Status: "ok"}
	}

	now := time.Now()
	d.expireSnapshotLocked(now)
	evTime := in.startedAt
	if evTime.IsZero() {
		evTime = now
	}

	var (
		ttlSecs       int64
		expiresAt     time.Time
		expiresAtMono time.Time
	)
	if req.TTLSeconds > 0 {
		ttlSecs = req.TTLSeconds
		if ttlSecs > config.MaxTTLSeconds {
			ttlSecs = config.MaxTTLSeconds
		}
		ttl := time.Duration(ttlSecs) * time.Second
		expiresAt = wallClock(now).Add(ttl)
		expiresAtMono = now.Add(ttl)
	} else if d.snapshot != nil && !isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		// Align on-demand secret entries with the active pre-auth snapshot so they expire together.
		expiresAt = d.snapshot.expiresAt
		expiresAtMono = d.snapshot.expiresAtMono
		remSecs := int64(remainingDuration(now, expiresAt, expiresAtMono).Seconds())
		if remSecs < 1 {
			remSecs = 1
		}
		ttlSecs = remSecs
	} else {
		ttlSecs = d.unifiedTTLSecondsLocked()
		ttl := time.Duration(ttlSecs) * time.Second
		expiresAt = wallClock(now).Add(ttl)
		expiresAtMono = now.Add(ttl)
	}

	// If a newer snapshot was installed while this missing-item request waited on real op
	// and that snapshot (in the matching account scope) already contains the item, skip storing
	// a duplicate on-demand entry and avoid falsely flagging new_items_detected.
	isMissingReason := in.missReason == "item_not_found" || in.missReason == "item_not_in_snapshot"
	if isMissingReason && d.snapshot != nil && d.snapshot.index != nil &&
		d.snapshot.seq != in.snapshotSeq &&
		d.snapshot.index.AccountScopeMatches(in.accountScope) &&
		d.snapshotCoversPutLocked(req.Summary, req.TargetHint, req.Data) {
		d.recordEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
		return Response{Status: "ok"}
	}

	// Self-heal active pre-authorized snapshot when a normal full-JSON `op item get` fetches an
	// item that is still in snapshot.index.ListItems (e.g. evicted by a stale bypass_read or remote
	// reconcile version bump, NOT manually deleted via delete-index) so cipherItems and sshPubKeys
	// recover automatically without duplicating the secret in on-demand entries.
	if req.UpsertItem != nil && len(req.UpsertData) > 0 && d.snapshot != nil && d.snapshot.index != nil &&
		!isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		if _, alreadyInCipher := d.snapshot.cipherItems[req.UpsertItem.ID]; !alreadyInCipher {
			inList := false
			for _, lm := range d.snapshot.index.ListItems {
				if lm.ID == req.UpsertItem.ID {
					inList = true
					break
				}
			}
			if inList {
				acctScope := req.AccountScope
				if acctScope == "" {
					acctScope = in.accountScope
				}
				if _, healed := d.upsertSnapshotItemLocked(now, *req.UpsertItem, req.UpsertData, acctScope); healed {
					d.recordEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
					return Response{Status: "ok"}
				}
			}
		}
	}

	if len(req.Data) <= d.cfg.MaxEntryBytes {
		sealed, err := d.encryptLocked(req.Data)
		if err != nil {
			d.persistEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
			return Response{Status: "error", Error: "encrypt failed"}
		}

		if old, exists := d.entries[req.Key]; exists {
			d.deleteEntryLocked(req.Key, old)
		}
		d.evictToFitLocked(int64(len(req.Data)))

		d.nextEntryID++
		d.entries[req.Key] = &cacheEntry{
			id:            fmt.Sprintf("e-%d", d.nextEntryID),
			ciphertext:    sealed,
			plainSize:     len(req.Data),
			ttlSeconds:    ttlSecs,
			createdAt:     now,
			expiresAt:     expiresAt,
			expiresAtMono: expiresAtMono,
			summary:       req.Summary,
			targetHint:    req.TargetHint,
		}
		d.totalBytes += int64(len(req.Data))
		d.recordSnapshotNewItemLocked(now, req.Summary, req.TargetHint, req.Key, in.missReason, in.accountScope, req.Data)
		d.recordEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
	} else {
		d.recordSnapshotNewItemLocked(now, req.Summary, req.TargetHint, req.Key, in.missReason, in.accountScope, req.Data)
		d.recordEventLocked(evTime, "op", "miss", "", in.caller, req.Summary, req.TargetHint, in.missReason, len(req.Data))
	}

	return Response{Status: "ok"}
}

func (d *Daemon) snapshotCoversPutLocked(summary, targetHint string, data []byte) bool {
	if d.snapshot == nil || d.snapshot.index == nil {
		return false
	}
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(summary)), "op ")
	if !strings.HasPrefix(s, "item get") && !strings.HasPrefix(s, "read") {
		return false
	}

	// Prefer exact item ID extracted from JSON stdout when available.
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var meta struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(trimmed, &meta); err == nil && meta.ID != "" {
			if _, ok := d.snapshot.cipherItems[meta.ID]; ok {
				return true
			}
		}
	}

	target, vault := parseTargetAndVaultHint(targetHint)
	if target == "" {
		return false
	}
	for _, it := range d.snapshot.index.Items {
		if _, hasCipher := d.snapshot.cipherItems[it.ID]; !hasCipher {
			continue
		}
		if snapshotItemMatchesTarget(it, target, vault) {
			return true
		}
	}
	return false
}

func parseTargetAndVaultHint(hint string) (target, vault string) {
	h := strings.TrimSpace(hint)
	if h == "" {
		return "", ""
	}
	if strings.HasPrefix(h, "op://") {
		body := strings.TrimPrefix(h, "op://")
		if q := strings.IndexByte(body, '?'); q >= 0 {
			body = body[:q]
		}
		parts := strings.Split(body, "/")
		if len(parts) >= 2 {
			v, err := url.PathUnescape(parts[0])
			if err != nil {
				v = parts[0]
			}
			it, err := url.PathUnescape(parts[1])
			if err != nil {
				it = parts[1]
			}
			return strings.TrimSpace(it), strings.TrimSpace(v)
		}
		return "", ""
	}
	if strings.HasSuffix(h, ")") {
		if idx := strings.LastIndex(h, " ("); idx > 0 {
			return strings.TrimSpace(h[:idx]), strings.TrimSpace(h[idx+2 : len(h)-1])
		}
	}
	return h, ""
}

func (d *Daemon) recordSnapshotNewItemLocked(now time.Time, summary, targetHint, key, missReason, accountScope string, data []byte) {
	if d.snapshot == nil || d.snapshot.index == nil || isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		return
	}
	if missReason != "item_not_found" && missReason != "item_not_in_snapshot" {
		return
	}
	if !d.snapshot.index.AccountScopeMatches(accountScope) {
		return
	}
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(summary)), "op ")
	if !strings.HasPrefix(s, "item get") && !strings.HasPrefix(s, "read") {
		return
	}
	if d.snapshotCoversPutLocked(summary, targetHint, data) {
		return
	}
	hint := strings.TrimSpace(targetHint)
	if hint == "" {
		hint = key
	}
	if hint == "" {
		return
	}
	if d.snapshot.newItemHints == nil {
		d.snapshot.newItemHints = make(map[string]struct{})
	}
	d.snapshot.newItemHints[hint] = struct{}{}
}

func (d *Daemon) deleteEntryLocked(key string, e *cacheEntry) {
	d.totalBytes -= int64(e.plainSize)
	if d.totalBytes < 0 {
		d.totalBytes = 0
	}
	zeroBytes(e.ciphertext)
	delete(d.entries, key)
}

func (d *Daemon) snapshotBytesLocked() int64 {
	if d.snapshot == nil {
		return 0
	}
	return d.snapshot.totalBytes
}

func (d *Daemon) evictToFitLocked(incomingBytes int64) {
	for len(d.entries) >= d.cfg.MaxEntries || (d.totalBytes+d.snapshotBytesLocked()+incomingBytes > d.cfg.MaxTotalBytes && len(d.entries) > 0) {
		if !d.evictOldestLocked() {
			break
		}
	}
}

func (d *Daemon) evictOldestLocked() bool {
	var oldestKey string
	var oldestTime time.Time
	for k, e := range d.entries {
		if oldestKey == "" || e.createdAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = e.createdAt
		}
	}
	if oldestKey == "" {
		return false
	}
	d.deleteEntryLocked(oldestKey, d.entries[oldestKey])
	return true
}

func (d *Daemon) handleAbort(req Request) Response {
	if req.Key == "" || req.Token == "" {
		return Response{Status: "ok"}
	}
	d.mu.Lock()
	if in, ok := d.inflight[req.Key]; ok && in.token == req.Token {
		close(in.done)
		delete(d.inflight, req.Key)
		// Keep recent_events consistent with todayMisses/hourly misses recorded in handleAcquire.
		cmd := strings.TrimSpace(req.Summary)
		if cmd == "" {
			cmd = "op"
		}
		evTime := in.startedAt
		if evTime.IsZero() {
			evTime = time.Now()
		}
		d.recordEventLocked(evTime, "op", "miss", "", in.caller, cmd, req.TargetHint, in.missReason, 0)
	}
	d.mu.Unlock()
	return Response{Status: "ok"}
}

func (d *Daemon) handleDelete(id, caller string) bool {
	if id == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, e := range d.entries {
		if e.id == id {
			summary := e.summary
			hint := e.targetHint
			d.deleteEntryLocked(k, e)
			d.appendEventLocked(time.Now(), caller, summary, hint, "delete", 0)
			return true
		}
	}
	return false
}

func (d *Daemon) handleStartPreauth(pr *PreauthRequest) Response {
	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		return Response{Status: "error", Error: "daemon stopping"}
	}
	if !d.cfg.Enabled {
		d.mu.Unlock()
		return Response{Status: "error", Error: "缓存当前已暂停，请先启用缓存"}
	}
	if d.preauthProgress.Running {
		if d.preauthPID > 0 && !processAlive(d.preauthPID) {
			d.preauthProgress = PreauthProgress{}
			d.preauthPID = 0
			d.preauthPGID = 0
		} else {
			d.mu.Unlock()
			return Response{Status: "ok"}
		}
	}
	d.mu.Unlock()

	// Run passive read-only environment readiness check outside the mutex so we fail fast
	// with actionable guidance instead of entering waiting_auth and stalling in a hidden PTY.
	if readiness := opready.Check(); !readiness.Ready {
		return Response{Status: "error", Error: readiness.FullMessage()}
	}

	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		return Response{Status: "error", Error: "daemon stopping"}
	}
	if !d.cfg.Enabled {
		d.mu.Unlock()
		return Response{Status: "error", Error: "缓存当前已暂停，请先启用缓存"}
	}
	if d.preauthProgress.Running {
		if d.preauthPID > 0 && !processAlive(d.preauthPID) {
			d.preauthProgress = PreauthProgress{}
			d.preauthPID = 0
			d.preauthPGID = 0
		} else {
			d.mu.Unlock()
			return Response{Status: "ok"}
		}
	}
	cfgSnap := d.cfg
	scope := cfgSnap.PreauthScope
	ttlStr := fmt.Sprintf("%d", cfgSnap.PreauthTTLSeconds)
	keepOnLock := cfgSnap.PreauthKeepOnLock
	vaultFilter := ""
	tagsFilter := ""
	concurrency := 0
	fullReload := false
	if pr != nil {
		if s := strings.TrimSpace(pr.Scope); s != "" {
			scope = s
		}
		if t := strings.TrimSpace(pr.TTL); t != "" {
			ttlStr = t
		}
		if pr.KeepOnLock != nil {
			keepOnLock = *pr.KeepOnLock
		}
		vaultFilter = strings.TrimSpace(pr.Vault)
		tagsFilter = strings.TrimSpace(pr.Tags)
		concurrency = pr.Concurrency
		fullReload = pr.Full
	}
	if scope == "" {
		scope = vaultindex.ScopeWork
	}
	scopeLabel := vaultindex.ScopeDisplayName(scope)
	d.preauthSeq++
	mySeq := d.preauthSeq
	d.preauthGen = d.generation
	d.preauthProgress = PreauthProgress{
		Running: true,
		Phase:   "waiting_auth",
		Scope:   scopeLabel,
	}
	d.preauthErrUntil = time.Time{}
	d.mu.Unlock()

	self, err := os.Executable()
	if err != nil {
		d.setPreauthErrorIfSeq(mySeq, "无法定位 CLI 可执行文件："+err.Error())
		return Response{Status: "error", Error: err.Error()}
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
		self = resolved
	}

	args := []string{
		"preauth",
		"--scope=" + scope,
		fmt.Sprintf("--keep-on-lock=%v", keepOnLock),
	}
	if ttlStr != "" {
		args = append(args, "--ttl="+ttlStr)
	}
	if vaultFilter != "" {
		args = append(args, "--vault="+vaultFilter)
	}
	if tagsFilter != "" {
		args = append(args, "--tags="+tagsFilter)
	}
	if concurrency > 0 {
		args = append(args, fmt.Sprintf("--concurrency=%d", concurrency))
	}
	if fullReload {
		args = append(args, "--full")
	}

	cmd := exec.Command(self, args...)
	home, _ := config.UserHomeDir()
	basePath := fmt.Sprintf("%s/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin", home)
	if curPath := os.Getenv("PATH"); curPath != "" {
		basePath = basePath + ":" + curPath
	}
	cmd.Env = []string{
		"HOME=" + home,
		"USER=" + os.Getenv("USER"),
		"LOGNAME=" + os.Getenv("LOGNAME"),
		"PATH=" + basePath,
		"TERM=xterm-256color",
		"TMPDIR=" + os.TempDir(),
		"OP_CACHE_SOCK=" + d.sockPath,
		"OP_CACHE_CONFIG=" + config.Path(),
		"OP_PREAUTH_SOURCE=app",
	}
	if realBinEnv := strings.TrimSpace(os.Getenv("OP_REAL_BIN")); realBinEnv != "" {
		cmd.Env = append(cmd.Env, "OP_REAL_BIN="+realBinEnv)
	}
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf

	if err := cmd.Start(); err != nil {
		d.setPreauthErrorIfSeq(mySeq, "启动预授权失败："+err.Error())
		return Response{Status: "error", Error: err.Error()}
	}

	pid := cmd.Process.Pid
	d.mu.Lock()
	if d.stopping || d.preauthSeq != mySeq {
		// Cancelled or daemon stopping while cmd.Start() was in flight -> kill immediately.
		d.mu.Unlock()
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		go func() { _ = cmd.Wait() }()
		return Response{Status: "ok"}
	}
	d.preauthPID = pid
	d.preauthPGID = pid
	d.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		d.mu.Lock()
		defer d.mu.Unlock()
		// Ignore stale exit from an older/cancelled run so we never clobber a newer run or flash errors after Cancel.
		if d.preauthSeq != mySeq {
			return
		}
		if d.preauthPGID == pid {
			d.preauthPGID = 0
		}
		if d.preauthPID == pid {
			d.preauthPID = 0
		}
		if waitErr != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = "预授权未完成或已取消"
			}
			d.preauthProgress = PreauthProgress{
				Running:   false,
				LastError: msg,
			}
			d.preauthErrUntil = time.Now().Add(15 * time.Second)
		} else {
			d.preauthProgress.Running = false
		}
	}()

	return Response{Status: "ok"}
}

func (d *Daemon) handleCancelPreauth() {
	d.mu.Lock()
	d.preauthSeq++
	pgid := d.preauthPGID
	pid := d.preauthPID
	d.preauthProgress = PreauthProgress{}
	d.preauthPID = 0
	d.preauthPGID = 0
	d.preauthErrUntil = time.Time{}
	d.mu.Unlock()

	killPreauthProcess(pgid, pid)
}

func (d *Daemon) setPreauthErrorIfSeq(seq uint64, msg string) {
	d.mu.Lock()
	if d.preauthSeq == seq {
		d.preauthProgress = PreauthProgress{Running: false, LastError: msg}
		d.preauthPID = 0
		d.preauthPGID = 0
		d.preauthErrUntil = time.Now().Add(15 * time.Second)
	}
	d.mu.Unlock()
}

func (d *Daemon) handlePreauthProgress(p *PreauthProgress, callerPID int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping {
		return
	}
	if p == nil || !p.Running {
		// Only clear progress if it belongs to a CLI-run preauth or matches current runner.
		if d.preauthPGID > 0 && callerPID != d.preauthPID && callerPID != d.preauthPGID {
			// Check if callerPID is a child of current preauth (skip clobbering if another run owns it).
			if !d.preauthProgress.Running {
				return
			}
		}
		lastErr := ""
		if p != nil && p.LastError != "" {
			lastErr = p.LastError
			d.preauthErrUntil = time.Now().Add(15 * time.Second)
		}
		d.preauthProgress = PreauthProgress{Running: false, LastError: lastErr}
		if d.preauthPGID == 0 {
			d.preauthPID = 0
		}
		return
	}
	// If a daemon-launched run was cancelled (preauthPGID == 0 and Running == false) and a late
	// progress packet arrives from a dying worker, ignore it if its phase isn't initial waiting_auth.
	if !d.preauthProgress.Running && d.preauthPGID == 0 && p.Phase != "waiting_auth" && p.Phase != "fetching" {
		return
	}
	wasRunning := d.preauthProgress.Running
	d.preauthProgress = *p
	d.preauthErrUntil = time.Time{}
	if !wasRunning && d.preauthPGID == 0 {
		d.preauthGen = d.generation
		if callerPID > 0 {
			d.preauthPID = callerPID
			if g, err := syscall.Getpgid(callerPID); err == nil && g == callerPID && g != syscall.Getpgrp() {
				d.preauthPGID = g
			}
		}
	}
}

func (d *Daemon) shredSnapshotLocked() {
	if d.snapshot == nil {
		return
	}
	for id, si := range d.snapshot.cipherItems {
		zeroBytes(si.ciphertext)
		delete(d.snapshot.cipherItems, id)
	}
	d.snapshot = nil
}

func (d *Daemon) expireSnapshotLocked(now time.Time) {
	if d.snapshot == nil || !isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		return
	}
	cnt := len(d.snapshot.cipherItems)
	d.shredSnapshotLocked()
	if !d.stopping {
		d.initSnapshotKeyLocked()
	}
	d.lastSnapshotEnd = &SnapshotEndInfo{
		Kind:      "expired",
		Reason:    "预授权到期自动销毁",
		EndedAt:   now.Format(time.RFC3339),
		ItemCount: cnt,
	}
	d.appendEventLocked(now, "daemon", "预授权到期自动销毁", fmt.Sprintf("%d 条", cnt), "clear", 0)
}

func (d *Daemon) handleSnapshotMeta() Response {
	d.mu.Lock()
	defer d.mu.Unlock()

	now := time.Now()
	d.expireSnapshotLocked(now)
	if d.snapshot == nil || d.snapshot.index == nil {
		return Response{Status: "ok", SnapshotMeta: &vaultindex.SnapshotMeta{Active: false}}
	}
	items := make([]vaultindex.SnapshotItemFingerprint, 0, len(d.snapshot.index.Items))
	for _, m := range d.snapshot.index.Items {
		if _, ok := d.snapshot.cipherItems[m.ID]; !ok {
			continue
		}
		items = append(items, vaultindex.SnapshotItemFingerprint{
			ID:        m.ID,
			VaultID:   m.VaultID,
			Title:     m.Title,
			Category:  m.Category,
			Version:   m.Version,
			UpdatedAt: m.UpdatedAt,
		})
	}
	meta := &vaultindex.SnapshotMeta{
		Active:       true,
		Scope:        d.snapshot.scope,
		VaultFilter:  d.snapshot.vaultFilter,
		TagsFilter:   append([]string(nil), d.snapshot.tagsFilter...),
		AccountScope: d.snapshot.index.AccountScope,
		Items:        items,
	}
	return Response{Status: "ok", SnapshotMeta: meta}
}

func (d *Daemon) handlePutSnapshot(payload *vaultindex.SnapshotPayload, caller string) Response {
	if payload == nil {
		return Response{Status: "error", Error: "empty snapshot"}
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.stopping {
		return Response{Status: "error", Error: "daemon stopping"}
	}
	if !d.cfg.Enabled {
		return Response{Status: "error", Error: "cache is disabled"}
	}
	// If a full clear/mutation occurred after this preauth run started, discard stale snapshot.
	if (d.preauthProgress.Running || d.preauthPGID > 0) && d.preauthGen != d.generation {
		d.preauthProgress = PreauthProgress{}
		d.preauthPID = 0
		d.preauthPGID = 0
		return Response{Status: "error", Error: "缓存已在预授权期间被清空，本次快照已丢弃"}
	}

	ttlSecs := payload.TTLSeconds
	if ttlSecs <= 0 {
		ttlSecs = d.cfg.PreauthTTLSeconds
	}
	if ttlSecs > config.MaxPreauthTTLSeconds {
		ttlSecs = config.MaxPreauthTTLSeconds
	}

	vaults, err := vaultindex.ParseVaults(payload.VaultsRaw)
	if err != nil {
		return Response{Status: "error", Error: err.Error()}
	}

	// Zero-leak incremental merge: decrypt ONLY requested unchanged item IDs inside
	// daemon RAM before rotating the ephemeral snapshot key, so secrets never leave
	// the daemon process during incremental sync.
	now := time.Now()
	reusedPlain := make(map[string][]byte)
	defer func() {
		for k, b := range reusedPlain {
			zeroBytes(b)
			delete(reusedPlain, k)
		}
	}()
	if len(payload.ReuseIDs) > 0 && d.snapshot != nil && !isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		for _, id := range payload.ReuseIDs {
			if _, replaced := payload.ItemFullJSONs[id]; replaced {
				continue
			}
			si, ok := d.snapshot.cipherItems[id]
			if !ok {
				continue
			}
			plain, derr := d.decryptSnapshotLocked(si.ciphertext)
			if derr == nil && len(plain) > 0 {
				reusedPlain[id] = plain
			}
		}
	}

	// Rotate snapshot key fresh for the new snapshot (old snapshot shredded below).
	d.shredSnapshotLocked()
	d.initSnapshotKeyLocked()

	totalIncoming := len(payload.ItemFullJSONs) + len(reusedPlain)
	cipherItems := make(map[string]snapshotItem, totalIncoming)
	sshPubKeys := make(map[string]sshagent.PublicKeyEntry)
	var snapBytes int64
	budgetTruncated := false
	reusedCount := 0
	fetchedCount := 0

	sealItem := func(id string, plain []byte) (ok bool, fatalErr error) {
		need := int64(len(plain))
		for d.totalBytes+snapBytes+need > d.cfg.MaxTotalBytes && len(d.entries) > 0 {
			if !d.evictOldestLocked() {
				break
			}
		}
		if d.totalBytes+snapBytes+need > d.cfg.MaxTotalBytes {
			budgetTruncated = true
			return false, nil
		}
		sealed, err := d.encryptSnapshotLocked(plain)
		if err != nil {
			return false, err
		}
		cipherItems[id] = snapshotItem{ciphertext: sealed, plainSize: len(plain)}
		if pubEntry, hasPub := sshagent.ExtractPublicKeyFromOpJSON(plain); hasPub {
			pubEntry.ItemID = id
			sshPubKeys[string(pubEntry.Blob)] = pubEntry
		}
		snapBytes += need
		return true, nil
	}

	shredPartial := func() {
		for k, si := range cipherItems {
			zeroBytes(si.ciphertext)
			delete(cipherItems, k)
		}
	}

	for id, plain := range payload.ItemFullJSONs {
		ok, serr := sealItem(id, plain)
		zeroBytes(plain)
		if serr != nil {
			shredPartial()
			return Response{Status: "error", Error: "encrypt snapshot item failed"}
		}
		if !ok {
			break
		}
		fetchedCount++
	}
	if !budgetTruncated {
		for id, plain := range reusedPlain {
			if _, exists := cipherItems[id]; exists {
				continue
			}
			ok, serr := sealItem(id, plain)
			if serr != nil {
				shredPartial()
				return Response{Status: "error", Error: "encrypt snapshot item failed"}
			}
			if !ok {
				break
			}
			reusedCount++
		}
	}

	// Only retain summaries whose full JSON made it into cipherItems for Items (secret cache),
	// while preserving the complete non-sensitive Step-2 ItemSummaries in ListItems so a single
	// failed item get or 64 MiB budget truncation does not disable `op item list` resolution.
	keptMeta := make([]vaultindex.ItemMeta, 0, len(payload.ItemSummaries))
	for _, m := range payload.ItemSummaries {
		if _, ok := cipherItems[m.ID]; ok {
			keptMeta = append(keptMeta, m)
		}
	}
	listItems := append([]vaultindex.ItemMeta(nil), payload.ItemSummaries...)

	missingScopes := append([]vaultindex.IncompleteScope(nil), payload.IncompleteVaults...)
	incompleteVaultNames := make([]string, 0, len(payload.IncompleteVaults))
	for _, iv := range payload.IncompleteVaults {
		name := iv.VaultName
		if name == "" {
			name = iv.VaultID
		}
		if name != "" {
			incompleteVaultNames = append(incompleteVaultNames, name)
		}
	}
	failedCount := payload.FailedCount
	if missingSecretCount := len(payload.ItemSummaries) - len(keptMeta); missingSecretCount > failedCount && !budgetTruncated {
		failedCount = missingSecretCount
	}
	// Legacy global incomplete flag: only set when caller flagged Incomplete without granular info
	// (e.g. an older CLI or direct unit test passing Incomplete=true with no FailedCount/IncompleteVaults).
	legacyListIncomplete := payload.Incomplete && len(payload.IncompleteVaults) == 0 && payload.FailedCount == 0 && !budgetTruncated && len(payload.ItemSummaries) == len(keptMeta)

	d.snapshotSeq++
	d.snapshot = &encryptedSnapshot{
		seq:         d.snapshotSeq,
		scope:       payload.Scope,
		scopeLabel:  payload.ScopeLabel,
		categories:  payload.Categories,
		vaultFilter: payload.VaultFilter,
		tagsFilter:  payload.TagsFilter,
		index: &vaultindex.IndexState{
			AccountScope:  payload.AccountScope,
			Categories:    payload.Categories,
			VaultFilter:   payload.VaultFilter,
			TagsFilter:    payload.TagsFilter,
			Incomplete:    legacyListIncomplete,
			MissingScopes: missingScopes,
			Vaults:        vaults,
			VaultsRaw:     payload.VaultsRaw,
			WhoamiRaw:     payload.WhoamiRaw,
			AccountsRaw:   payload.AccountsRaw,
			Items:         keptMeta,
			ListItems:     listItems,
		},
		cipherItems:      cipherItems,
		sshPubKeys:       sshPubKeys,
		totalBytes:       snapBytes,
		createdAt:        now,
		expiresAt:        wallClock(now).Add(time.Duration(ttlSecs) * time.Second),
		expiresAtMono:    now.Add(time.Duration(ttlSecs) * time.Second),
		ttlSeconds:       ttlSecs,
		keepOnLock:       payload.KeepOnLock,
		failedCount:      failedCount,
		budgetTruncated:  budgetTruncated,
		incompleteVaults: incompleteVaultNames,
	}
	d.lastSnapshotEnd = nil
	d.mergeCatalogFromSnapshotLocked(vaults, listItems)

	d.preauthProgress = PreauthProgress{}
	d.preauthPID = 0
	d.preauthPGID = 0
	label := payload.ScopeLabel
	if label == "" {
		label = "全量预授权"
	}
	eventCaller := caller
	if strings.TrimSpace(payload.CallerHint) != "" {
		eventCaller = strings.TrimSpace(payload.CallerHint)
	}
	eventCmd := "一键预授权"
	eventHint := fmt.Sprintf("%s · %d 条", label, len(cipherItems))
	if reusedCount > 0 {
		eventCmd = "增量同步"
		if fetchedCount == 0 {
			eventHint = fmt.Sprintf("%s · %d 条（无变更 · 已续期）", label, len(cipherItems))
		} else {
			eventHint = fmt.Sprintf("%s · %d 条（更新 %d · 复用 %d）", label, len(cipherItems), fetchedCount, reusedCount)
		}
	}
	d.appendEventLocked(now, eventCaller, eventCmd, eventHint, "preauth", int(snapBytes))
	summary := d.snapshotSummaryLocked(now)
	return Response{Status: "ok", Snapshot: summary}
}

func (d *Daemon) evictSnapshotItemLocked(itemID string, markMissingScope bool) (string, bool) {
	return d.evictSnapshotItemOptsLocked(itemID, true, markMissingScope)
}

func (d *Daemon) evictSnapshotItemOptsLocked(itemID string, removeFromList bool, markMissingScope bool) (string, bool) {
	if d.snapshot == nil || itemID == "" {
		return "", false
	}
	si, exists := d.snapshot.cipherItems[itemID]
	if !exists {
		return "", false
	}
	// If keeping the item in ListItems (e.g. bypass_read secret-only eviction) on a snapshot
	// whose ListItems was not populated separately, copy Items first so listSource() stays intact.
	if !removeFromList && len(d.snapshot.index.ListItems) == 0 && len(d.snapshot.index.Items) > 0 {
		d.snapshot.index.ListItems = append([]vaultindex.ItemMeta(nil), d.snapshot.index.Items...)
	}

	d.snapshot.totalBytes -= int64(si.plainSize)
	if d.snapshot.totalBytes < 0 {
		d.snapshot.totalBytes = 0
	}
	zeroBytes(si.ciphertext)
	delete(d.snapshot.cipherItems, itemID)
	for blobKey, pub := range d.snapshot.sshPubKeys {
		if pub.ItemID == itemID {
			delete(d.snapshot.sshPubKeys, blobKey)
		}
	}

	title := itemID
	var removedMeta *vaultindex.ItemMeta
	nextItems := make([]vaultindex.ItemMeta, 0, len(d.snapshot.index.Items))
	for _, it := range d.snapshot.index.Items {
		if it.ID == itemID {
			cp := it
			removedMeta = &cp
			if it.Title != "" {
				if it.VaultName != "" {
					title = fmt.Sprintf("%s (%s)", it.Title, it.VaultName)
				} else {
					title = it.Title
				}
			}
			continue
		}
		nextItems = append(nextItems, it)
	}
	d.snapshot.index.Items = nextItems
	if removeFromList && len(d.snapshot.index.ListItems) > 0 {
		nextList := make([]vaultindex.ItemMeta, 0, len(d.snapshot.index.ListItems))
		for _, it := range d.snapshot.index.ListItems {
			if it.ID == itemID {
				if removedMeta == nil {
					cp := it
					removedMeta = &cp
				}
				continue
			}
			nextList = append(nextList, it)
		}
		d.snapshot.index.ListItems = nextList
	}
	if markMissingScope {
		if removedMeta != nil {
			d.appendMissingScopeLocked(vaultindex.IncompleteScope{
				VaultID:   removedMeta.VaultID,
				VaultName: removedMeta.VaultName,
				Category:  removedMeta.Category,
			})
		} else {
			d.snapshot.index.Incomplete = true
		}
	}

	// If the last item was removed, retire the empty snapshot cleanly and rotate snapshot key.
	if len(d.snapshot.cipherItems) == 0 {
		d.shredSnapshotLocked()
		d.initSnapshotKeyLocked()
		d.lastSnapshotEnd = &SnapshotEndInfo{
			Kind:      "emptied",
			Reason:    "提前授权条目已全部移出",
			EndedAt:   time.Now().Format(time.RFC3339),
			ItemCount: 1,
		}
	}
	return title, true
}

func (d *Daemon) appendMissingScopeLocked(ms vaultindex.IncompleteScope) {
	if d.snapshot == nil || d.snapshot.index == nil {
		return
	}
	for _, cur := range d.snapshot.index.MissingScopes {
		if cur.VaultID == ms.VaultID && strings.EqualFold(cur.VaultName, ms.VaultName) && strings.EqualFold(cur.Category, ms.Category) {
			return
		}
	}
	d.snapshot.index.MissingScopes = append(d.snapshot.index.MissingScopes, ms)
}

func (d *Daemon) handleDeleteSnapshotItem(itemID, caller string) bool {
	if itemID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var itemTitle, itemVaultID, itemVaultName string
	if d.snapshot != nil && d.snapshot.index != nil {
		for _, it := range d.snapshot.index.Items {
			if it.ID == itemID {
				itemTitle = it.Title
				itemVaultID = it.VaultID
				itemVaultName = it.VaultName
				break
			}
		}
	}
	var vaultAliases []string
	if itemVaultName != "" {
		vaultAliases = append(vaultAliases, itemVaultName)
	}
	if itemVaultID != "" && !strings.EqualFold(itemVaultID, itemVaultName) {
		vaultAliases = append(vaultAliases, itemVaultID)
	}
	title, ok := d.evictSnapshotItemLocked(itemID, true)
	if !ok {
		return false
	}
	// Also evict any stale on-demand cache entries for this same item so removing it from
	// the pre-auth index guarantees the next read fetches a fresh value from official op.
	for k, e := range d.entries {
		if onDemandEntryMatchesTarget(e, itemID, vaultAliases) ||
			(itemTitle != "" && onDemandEntryMatchesTarget(e, itemTitle, vaultAliases)) {
			d.deleteEntryLocked(k, e)
		}
	}
	d.appendEventLocked(time.Now(), caller, "移出预授权索引", title, "delete", 0)
	return true
}

func isListSummary(summary string) bool {
	s := strings.ToLower(strings.TrimSpace(summary))
	return s == "op item list" || s == "op vault list" || strings.HasSuffix(s, " list")
}

func snapshotItemMatchesTarget(it vaultindex.ItemMeta, target, vault string) bool {
	if vault != "" {
		if it.VaultID != vault && !strings.EqualFold(it.VaultName, vault) {
			return false
		}
	}
	return it.ID == target || strings.EqualFold(it.Title, target)
}

// looksLikeOpID reports whether s looks like an opaque 1Password 26-char lowercase alphanumeric ID.
func looksLikeOpID(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// resolveVaultAliasesLocked returns all known equivalent vault identifiers (vault ID and vault name)
// for a requested `--vault` selector so on-demand targetHint matching works identically whether the
// caller passed a vault ID or vault name.
func (d *Daemon) resolveVaultAliasesLocked(vault string, upsert *vaultindex.ItemMeta, matchedItems []vaultindex.ItemMeta) []string {
	v := strings.TrimSpace(vault)
	if v == "" {
		return nil
	}
	aliases := []string{v}
	addAlias := func(cand string) {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			return
		}
		for _, ex := range aliases {
			if strings.EqualFold(ex, cand) {
				return
			}
		}
		aliases = append(aliases, cand)
	}
	if upsert != nil && (strings.EqualFold(upsert.VaultID, v) || strings.EqualFold(upsert.VaultName, v)) {
		addAlias(upsert.VaultID)
		addAlias(upsert.VaultName)
	}
	if d.snapshot != nil && d.snapshot.index != nil {
		for _, sv := range d.snapshot.index.Vaults {
			if strings.EqualFold(sv.ID, v) || strings.EqualFold(sv.Name, v) {
				addAlias(sv.ID)
				addAlias(sv.Name)
			}
		}
	}
	for _, it := range matchedItems {
		if strings.EqualFold(it.VaultID, v) || strings.EqualFold(it.VaultName, v) {
			addAlias(it.VaultID)
			addAlias(it.VaultName)
		}
	}
	return aliases
}

func vaultMatchesAliases(vaultPart string, vaultAliases []string) bool {
	if len(vaultAliases) == 0 {
		return true
	}
	for _, a := range vaultAliases {
		if strings.EqualFold(vaultPart, a) {
			return true
		}
	}
	// Fail-safe when no ID<->Name resolution was available (only the raw caller selector exists)
	// and one side is an opaque 1Password Vault ID while the other is a human vault name.
	if len(vaultAliases) == 1 && looksLikeOpID(vaultAliases[0]) != looksLikeOpID(vaultPart) {
		return true
	}
	return false
}

func onDemandEntryMatchesTarget(e *cacheEntry, target string, vaultAliases []string) bool {
	if target == "" {
		return false
	}
	h := strings.TrimSpace(e.targetHint)
	if h == "" {
		return false
	}
	if h == target || strings.EqualFold(h, target) {
		return true
	}
	// Match "Title (Vault)" enriched target hints from `op item get`.
	if strings.HasSuffix(h, ")") {
		if idx := strings.LastIndex(h, " ("); idx > 0 {
			titlePart := strings.TrimSpace(h[:idx])
			vaultPart := strings.TrimSpace(h[idx+2 : len(h)-1])
			if strings.EqualFold(titlePart, target) && vaultMatchesAliases(vaultPart, vaultAliases) {
				return true
			}
		}
	}
	// Match op://<vault>/<item>/<field> references from `op read`.
	if strings.HasPrefix(h, "op://") {
		body := strings.TrimPrefix(h, "op://")
		if q := strings.IndexByte(body, '?'); q >= 0 {
			body = body[:q]
		}
		parts := strings.Split(body, "/")
		if len(parts) >= 2 && strings.EqualFold(strings.TrimSpace(parts[1]), target) &&
			vaultMatchesAliases(strings.TrimSpace(parts[0]), vaultAliases) {
			return true
		}
	}
	return false
}

func (d *Daemon) upsertSnapshotItemLocked(now time.Time, meta vaultindex.ItemMeta, plain []byte, accountScope string) (string, bool) {
	if d.stopping || !d.cfg.Enabled || d.snapshot == nil || d.snapshot.index == nil || meta.ID == "" || len(plain) == 0 {
		return "", false
	}
	if isExpired(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono) {
		return "", false
	}
	if !d.snapshot.index.AccountScopeMatches(accountScope) {
		return "", false
	}
	if meta.VaultName == "" && meta.VaultID != "" {
		for _, v := range d.snapshot.index.Vaults {
			if v.ID == meta.VaultID && v.Name != "" {
				meta.VaultName = v.Name
				break
			}
		}
	}
	if !itemMatchesSnapshotScope(d.snapshot, meta) {
		return "", false
	}
	trimmedSummary := bytes.TrimSpace(meta.SummaryJSON)
	if len(trimmedSummary) == 0 || trimmedSummary[0] != '{' {
		return "", false
	}
	meta.SummaryJSON = append([]byte(nil), trimmedSummary...)

	var oldSize int64
	oldItem, hadOld := d.snapshot.cipherItems[meta.ID]
	if hadOld {
		oldSize = int64(oldItem.plainSize)
	}
	delta := int64(len(plain)) - oldSize
	if delta > 0 {
		if d.snapshot.totalBytes+delta > d.cfg.MaxTotalBytes {
			return "", false
		}
		for d.totalBytes+d.snapshot.totalBytes+delta > d.cfg.MaxTotalBytes && len(d.entries) > 0 {
			if !d.evictOldestLocked() {
				break
			}
		}
		if d.totalBytes+d.snapshot.totalBytes+delta > d.cfg.MaxTotalBytes {
			return "", false
		}
	}

	sealed, err := d.encryptSnapshotLocked(plain)
	if err != nil {
		return "", false
	}

	if hadOld {
		zeroBytes(oldItem.ciphertext)
	}
	d.snapshot.cipherItems[meta.ID] = snapshotItem{ciphertext: sealed, plainSize: len(plain)}
	d.snapshotSeq++
	d.snapshot.seq = d.snapshotSeq
	d.snapshot.totalBytes += delta
	if d.snapshot.totalBytes < 0 {
		d.snapshot.totalBytes = 0
	}

	// Sync SSH public key index for created/edited SSH Key items.
	for blobKey, pub := range d.snapshot.sshPubKeys {
		if pub.ItemID == meta.ID {
			delete(d.snapshot.sshPubKeys, blobKey)
		}
	}
	if pubEntry, hasPub := sshagent.ExtractPublicKeyFromOpJSON(plain); hasPub {
		pubEntry.ItemID = meta.ID
		d.snapshot.sshPubKeys[string(pubEntry.Blob)] = pubEntry
	}

	// Upsert metadata in index.Items and (when populated) index.ListItems.
	upsertMetaSlice := func(slice []vaultindex.ItemMeta, item vaultindex.ItemMeta) []vaultindex.ItemMeta {
		for i := range slice {
			if slice[i].ID == item.ID {
				slice[i] = item
				return slice
			}
		}
		return append(slice, item)
	}
	d.snapshot.index.Items = upsertMetaSlice(d.snapshot.index.Items, meta)
	if len(d.snapshot.index.ListItems) > 0 {
		d.snapshot.index.ListItems = upsertMetaSlice(d.snapshot.index.ListItems, meta)
	}

	label := meta.Title
	if label == "" {
		label = meta.ID
	} else if meta.VaultName != "" {
		label = fmt.Sprintf("%s (%s)", meta.Title, meta.VaultName)
	}

	// Clear any pending newItemHints referring to this now-synced item.
	if len(d.snapshot.newItemHints) > 0 {
		for h := range d.snapshot.newItemHints {
			if h == meta.ID || strings.EqualFold(h, meta.Title) || strings.EqualFold(h, label) {
				delete(d.snapshot.newItemHints, h)
				continue
			}
			t, v := parseTargetAndVaultHint(h)
			if t != "" && snapshotItemMatchesTarget(meta, t, v) {
				delete(d.snapshot.newItemHints, h)
			}
		}
	}

	d.mergeCatalogFromSnapshotLocked(nil, []vaultindex.ItemMeta{meta})
	return label, true
}

// handleInvalidateMutation performs surgical cache invalidation for single-item mutations
// (`item_create`, `item_edit`, `item_delete`, `item_move`) and forced bypass reads (`bypass_read`),
// preserving unrelated pre-authorized items and SSH keys while preventing stale secrets and log spam.
// For `item_create` and `item_edit` that supply a sanitized full JSON item, it atomically writes
// the item through into the active matching snapshot so immediate reads hit RAM with 0 extra Touch ID.
func (d *Daemon) handleInvalidateMutation(req Request, caller string) int {
	defer zeroBytes(req.UpsertData)

	kind := strings.ToLower(strings.TrimSpace(req.MutateKind))
	target := strings.TrimSpace(req.MutateTarget)
	vault := strings.TrimSpace(req.MutateVault)

	// Global / unrecognized mutations fall back to full clear, but stay silent when cache is already empty.
	if kind == "" || kind == "full" || (kind != "item_create" && kind != "list_only" && kind != "bypass_read" && target == "") {
		d.mu.Lock()
		empty := len(d.entries) == 0 && d.snapshot == nil && !d.preauthProgress.Running
		d.mu.Unlock()
		if empty {
			return 0
		}
		return d.handleClear(caller, req.Reason, "mutation")
	}

	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()

	d.expireSnapshotLocked(now)
	affected := 0
	var evictedLabels []string

	if kind == "item_create" || kind == "list_only" {
		// Never wipe existing passwords or SSH keys when creating an item or mutating uncached documents;
		// invalidate list caches and, when sanitized JSON was captured, write through into the active snapshot.
		for k, e := range d.entries {
			if isListSummary(e.summary) {
				d.deleteEntryLocked(k, e)
				affected++
			}
		}
		if kind == "item_create" && req.UpsertItem != nil && len(req.UpsertData) > 0 {
			if lbl, ok := d.upsertSnapshotItemLocked(now, *req.UpsertItem, req.UpsertData, req.AccountScope); ok {
				affected++
				d.appendEventLocked(now, caller, "新增条目同步 (op item create)", lbl+"（已写入快照）", "delete", 0)
				return affected
			}
		}
		markedSnap := false
		if d.snapshot != nil {
			d.appendMissingScopeLocked(vaultindex.IncompleteScope{VaultName: vault})
			markedSnap = true
		}
		if affected > 0 || markedSnap {
			cmdLabel := "新增条目同步 (op item create)"
			if kind == "list_only" {
				if strings.TrimSpace(req.Reason) != "" {
					cmdLabel = strings.Replace(req.Reason, "写操作自动失效", "列表同步", 1)
				} else {
					cmdLabel = "列表缓存同步"
				}
			}
			hint := "列表缓存已刷新，已有快照保留"
			if vault != "" {
				hint = fmt.Sprintf("库 %s 列表已刷新，已有快照保留", vault)
			}
			d.appendEventLocked(now, caller, cmdLabel, hint, "delete", 0)
		}
		return affected
	}

	// Single-item surgical invalidation (`item_edit`, `item_delete`, `item_move`, `bypass_read`).
	if target == "" {
		return 0
	}

	var matchedIDs []string
	var matchedTitles []string
	var matchedItems []vaultindex.ItemMeta
	exactIDMatch := false
	hasMatchedID := func(id string) bool {
		for _, mid := range matchedIDs {
			if mid == id {
				return true
			}
		}
		return false
	}
	if d.snapshot != nil && d.snapshot.index != nil {
		for _, it := range d.snapshot.index.Items {
			matchByUpsertID := kind == "item_edit" && req.UpsertItem != nil && req.UpsertItem.ID != "" && it.ID == req.UpsertItem.ID
			if snapshotItemMatchesTarget(it, target, vault) || matchByUpsertID {
				if !hasMatchedID(it.ID) {
					matchedIDs = append(matchedIDs, it.ID)
					matchedItems = append(matchedItems, it)
				}
				if it.Title != "" {
					matchedTitles = append(matchedTitles, it.Title)
				}
				if it.ID == target {
					exactIDMatch = true
				}
			}
		}
	}
	vaultAliases := d.resolveVaultAliasesLocked(vault, req.UpsertItem, matchedItems)

	// Evict matching on-demand entries (plus list entries for mutations, not bypass_read).
	// Do this before upsert so freed on-demand bytes are available under MaxTotalBytes and stale values never linger.
	evictTargets := append([]string{target}, matchedIDs...)
	evictTargets = append(evictTargets, matchedTitles...)
	if kind == "item_edit" && req.UpsertItem != nil {
		if req.UpsertItem.ID != "" {
			evictTargets = append(evictTargets, req.UpsertItem.ID)
		}
		if req.UpsertItem.Title != "" {
			evictTargets = append(evictTargets, req.UpsertItem.Title)
		}
	}
	for k, e := range d.entries {
		if kind != "bypass_read" && isListSummary(e.summary) {
			d.deleteEntryLocked(k, e)
			affected++
			continue
		}
		for _, t := range evictTargets {
			if onDemandEntryMatchesTarget(e, t, vaultAliases) {
				lbl := e.targetHint
				if lbl == "" {
					lbl = target
				}
				d.deleteEntryLocked(k, e)
				affected++
				if len(evictedLabels) == 0 {
					evictedLabels = append(evictedLabels, lbl)
				}
				break
			}
		}
	}

	// For `item_edit` with sanitized JSON output, attempt atomic in-place snapshot write-through.
	if kind == "item_edit" && req.UpsertItem != nil && len(req.UpsertData) > 0 && d.snapshot != nil {
		if lbl, ok := d.upsertSnapshotItemLocked(now, *req.UpsertItem, req.UpsertData, req.AccountScope); ok {
			// If ambiguous target matched any other snapshot IDs besides the edited item, evict them defensively.
			for _, id := range matchedIDs {
				if id != req.UpsertItem.ID {
					_, _ = d.evictSnapshotItemOptsLocked(id, true, true)
				}
			}
			affected++
			d.appendEventLocked(now, caller, "编辑条目同步 (op item edit)", lbl+"（已更新快照）", "delete", 0)
			return affected
		}
	}

	if d.snapshot != nil && d.snapshot.index != nil {
		// Forced bypass reads (`OP_NO_CACHE=1 op item get/read`) only evict cached secret bodies so
		// the next read fetches a fresh value, without dropping list metadata or poisoning MissingScopes.
		removeFromList := kind != "bypass_read"
		markListStale := kind != "bypass_read"
		if kind == "item_delete" && len(matchedIDs) == 1 && exactIDMatch {
			// Exact single-ID deletion removes the item cleanly from ListItems without needing list fallback.
			markListStale = false
		}
		bypassHash := strings.TrimSpace(req.BypassContentHash)
		for _, id := range matchedIDs {
			if kind == "bypass_read" && bypassHash != "" {
				if si, exists := d.snapshot.cipherItems[id]; exists {
					if plain, derr := d.decryptSnapshotLocked(si.ciphertext); derr == nil {
						curHash, hok := vaultindex.CanonicalItemHash(plain)
						zeroBytes(plain)
						if hok && curHash == bypassHash {
							// Live bypass read matches cached snapshot item byte-for-byte; keep
							// snapshot entry and any indexed SSH public key intact.
							continue
						}
					}
				}
			}
			if lbl, ok := d.evictSnapshotItemOptsLocked(id, removeFromList, markListStale); ok {
				affected++
				evictedLabels = append(evictedLabels, lbl)
			}
		}
		// If edit/move/delete targeted an item not currently in snapshot, still mark the vault's list stale.
		if len(matchedIDs) == 0 && kind != "bypass_read" && d.snapshot != nil {
			d.appendMissingScopeLocked(vaultindex.IncompleteScope{VaultName: vault})
		}
	}

	if affected == 0 {
		// Suppress noisy "0 条" logs when nothing cached was affected.
		return 0
	}

	cmdLabel := req.Reason
	if cmdLabel == "" {
		cmdLabel = "精准失效 (" + kind + ")"
	} else {
		cmdLabel = strings.Replace(cmdLabel, "写操作自动失效", "精准失效", 1)
	}
	hint := target
	if len(evictedLabels) > 0 {
		hint = evictedLabels[0]
		if len(evictedLabels) > 1 {
			hint = fmt.Sprintf("%s 等 %d 项", evictedLabels[0], len(evictedLabels))
		}
	}
	d.appendEventLocked(now, caller, cmdLabel, hint, "delete", 0)
	return affected
}

// handleReconcileList passively compares fresh metadata from an actual `op item list --format json`
// run against the active in-memory snapshot (0 extra Touch ID prompts!), auto-evicting any item
// modified or deleted in 1Password Desktop/Web/Mobile and flagging newly added items.
func (d *Daemon) handleReconcileList(req Request, caller string) int {
	if len(req.ReconcileItems) == 0 && !req.ReconcileFull && strings.TrimSpace(req.ReconcileVault) == "" {
		return 0
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()

	// Never reconcile items from a different 1Password account against this snapshot (would falsely
	// treat every item in the snapshot as remotely deleted!).
	d.expireSnapshotLocked(now)
	if d.snapshot != nil && d.snapshot.index != nil && !d.snapshot.index.AccountScopeMatches(req.AccountScope) {
		return 0
	}

	// Harvest fresh vault & tag names into the non-secret catalog for UI dropdowns.
	d.mergeCatalogFromSnapshotLocked(nil, req.ReconcileItems)

	if d.snapshot == nil || d.snapshot.index == nil {
		return 0
	}

	freshByID := make(map[string]vaultindex.ItemMeta, len(req.ReconcileItems))
	for _, it := range req.ReconcileItems {
		if it.ID != "" {
			freshByID[it.ID] = it
		}
	}

	scopeVault := strings.TrimSpace(req.ReconcileVault)
	// Refresh snapshot ListItems & heal MissingScopes only when the fresh list covers the full
	// account or a known vault AND every item carries its non-sensitive SummaryJSON.
	canRefreshList := req.ReconcileFull || (scopeVault != "" && (len(d.snapshot.index.Vaults) == 0 || d.snapshot.index.MatchingVaultCount(scopeVault) == 1))
	if canRefreshList {
		for _, it := range req.ReconcileItems {
			trimmed := bytes.TrimSpace(it.SummaryJSON)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				canRefreshList = false
				break
			}
		}
	}

	var updatedIDs []string
	var deletedIDs []string
	var updatedTitles []string
	var deletedTitles []string

	snapshotItemsCopy := append([]vaultindex.ItemMeta(nil), d.snapshot.index.Items...)
	for _, old := range snapshotItemsCopy {
		if fresh, exists := freshByID[old.ID]; exists {
			changed := (fresh.Version > 0 && old.Version > 0 && fresh.Version != old.Version) ||
				(fresh.UpdatedAt != "" && old.UpdatedAt != "" && fresh.UpdatedAt != old.UpdatedAt) ||
				(fresh.Title != "" && old.Title != "" && fresh.Title != old.Title) ||
				(fresh.VaultID != "" && old.VaultID != "" && fresh.VaultID != old.VaultID)
			if changed {
				updatedIDs = append(updatedIDs, old.ID)
				if old.Title != "" {
					updatedTitles = append(updatedTitles, old.Title)
				}
			}
			continue
		}
		// Item missing from fresh list -> deleted remotely (only conclude deletion if the list covered its scope).
		if req.ReconcileFull || (scopeVault != "" && snapshotItemInVault(d.snapshot.index, old, scopeVault)) {
			deletedIDs = append(deletedIDs, old.ID)
			if old.Title != "" {
				deletedTitles = append(deletedTitles, old.Title)
			}
		}
	}

	evicted := 0
	var evictedLabels []string
	for _, id := range updatedIDs {
		// When we are refreshing ListItems from this fresh list below, do not re-poison MissingScopes.
		if lbl, ok := d.evictSnapshotItemOptsLocked(id, true, !canRefreshList); ok {
			evicted++
			evictedLabels = append(evictedLabels, lbl)
		}
	}
	for _, id := range deletedIDs {
		if lbl, ok := d.evictSnapshotItemLocked(id, false); ok {
			evicted++
			evictedLabels = append(evictedLabels, lbl)
		}
	}

	// Also evict any matching on-demand entries for remotely updated/deleted items.
	if len(updatedIDs) > 0 || len(deletedIDs) > 0 {
		allChanged := make([]string, 0, len(updatedIDs)+len(deletedIDs)+len(updatedTitles)+len(deletedTitles))
		allChanged = append(allChanged, updatedIDs...)
		allChanged = append(allChanged, deletedIDs...)
		allChanged = append(allChanged, updatedTitles...)
		allChanged = append(allChanged, deletedTitles...)
		for k, e := range d.entries {
			for _, t := range allChanged {
				if onDemandEntryMatchesTarget(e, t, nil) {
					d.deleteEntryLocked(k, e)
					evicted++
					break
				}
			}
		}
	}

	// Refresh non-sensitive ListItems + heal covered MissingScopes AND detect new/modified items
	// matching the active snapshot's scope so the App displays its incremental sync strip.
	if d.snapshot != nil && d.snapshot.index != nil {
		scopedFresh := make([]vaultindex.ItemMeta, 0, len(req.ReconcileItems))
		seenFresh := make(map[string]struct{}, len(req.ReconcileItems))
		var newHints []string
		for _, fresh := range req.ReconcileItems {
			if !itemMatchesSnapshotScope(d.snapshot, fresh) {
				continue
			}
			if _, dup := seenFresh[fresh.ID]; dup {
				continue
			}
			seenFresh[fresh.ID] = struct{}{}
			scopedFresh = append(scopedFresh, fresh)
			if _, inSnap := d.snapshot.cipherItems[fresh.ID]; !inSnap {
				newHints = append(newHints, fresh.ID)
			}
		}
		if len(newHints) > 0 {
			if d.snapshot.newItemHints == nil {
				d.snapshot.newItemHints = make(map[string]struct{}, len(newHints))
			}
			for _, id := range newHints {
				d.snapshot.newItemHints[id] = struct{}{}
			}
		}

		if canRefreshList {
			if req.ReconcileFull {
				d.snapshot.index.ListItems = scopedFresh
				d.snapshot.index.MissingScopes = nil
				d.snapshot.index.Incomplete = false
				d.snapshot.incompleteVaults = nil
			} else if scopeVault != "" {
				baseList := d.snapshot.index.ListItems
				if len(baseList) == 0 {
					baseList = d.snapshot.index.Items
				}
				nextList := make([]vaultindex.ItemMeta, 0, len(baseList)+len(scopedFresh))
				seenNext := make(map[string]struct{}, len(baseList)+len(scopedFresh))
				for _, existing := range baseList {
					if snapshotItemInVault(d.snapshot.index, existing, scopeVault) {
						continue
					}
					// If an item moved from another vault into scopeVault (including ListItems-only items
					// not present in Items/cipherItems), drop its stale entry from the old vault so
					// ListItems never holds duplicate IDs or ghost entries across vaults.
					if fresh, inFresh := freshByID[existing.ID]; inFresh && snapshotItemInVault(d.snapshot.index, fresh, scopeVault) {
						continue
					}
					if _, dup := seenNext[existing.ID]; dup {
						continue
					}
					seenNext[existing.ID] = struct{}{}
					nextList = append(nextList, existing)
				}
				for _, fresh := range scopedFresh {
					if !snapshotItemInVault(d.snapshot.index, fresh, scopeVault) {
						continue
					}
					if _, dup := seenNext[fresh.ID]; dup {
						continue
					}
					seenNext[fresh.ID] = struct{}{}
					nextList = append(nextList, fresh)
				}
				d.snapshot.index.ListItems = nextList

				// Heal MissingScopes covered by this vault (and global wildcards if this is the only vault).
				coversAllVaults := (len(d.snapshot.index.Vaults) == 1 && d.snapshot.index.MatchingVaultCount(scopeVault) == 1) ||
					(d.snapshot.vaultFilter != "" && d.snapshot.index.SameVaultRef(d.snapshot.vaultFilter, scopeVault))
				if len(d.snapshot.index.MissingScopes) > 0 {
					keptScopes := make([]vaultindex.IncompleteScope, 0, len(d.snapshot.index.MissingScopes))
					for _, ms := range d.snapshot.index.MissingScopes {
						isWildcard := ms.VaultID == "" && ms.VaultName == ""
						matchesVaultScope := (ms.VaultID != "" && d.snapshot.index.SameVaultRef(ms.VaultID, scopeVault)) ||
							(ms.VaultName != "" && d.snapshot.index.SameVaultRef(ms.VaultName, scopeVault))
						if matchesVaultScope || (isWildcard && coversAllVaults) {
							continue
						}
						keptScopes = append(keptScopes, ms)
					}
					d.snapshot.index.MissingScopes = keptScopes
				}
				if coversAllVaults {
					d.snapshot.index.Incomplete = false
				}
				if len(d.snapshot.incompleteVaults) > 0 {
					keptNames := make([]string, 0, len(d.snapshot.incompleteVaults))
					for _, vn := range d.snapshot.incompleteVaults {
						if d.snapshot.index.SameVaultRef(vn, scopeVault) {
							continue
						}
						keptNames = append(keptNames, vn)
					}
					d.snapshot.incompleteVaults = keptNames
				}
			}
		}
	}

	if evicted > 0 {
		hint := fmt.Sprintf("%d 项", evicted)
		if len(evictedLabels) == 1 {
			hint = evictedLabels[0]
		} else if len(evictedLabels) > 1 {
			hint = fmt.Sprintf("%s 等 %d 项", evictedLabels[0], len(evictedLabels))
		}
		label := "远端变更自动失效"
		if len(updatedIDs) == 0 && len(deletedIDs) > 0 {
			label = "远端删除自动移出"
		}
		d.appendEventLocked(now, caller, label, hint, "delete", 0)
	}
	return evicted
}

func snapshotItemInVault(idx *vaultindex.IndexState, it vaultindex.ItemMeta, vaultRef string) bool {
	if vaultRef == "" {
		return false
	}
	if vaultindex.MatchesVault(it, vaultRef) {
		return true
	}
	if idx != nil {
		if it.VaultID != "" && idx.SameVaultRef(it.VaultID, vaultRef) {
			return true
		}
		if it.VaultName != "" && idx.SameVaultRef(it.VaultName, vaultRef) {
			return true
		}
	}
	return false
}

func itemMatchesSnapshotScope(snap *encryptedSnapshot, it vaultindex.ItemMeta) bool {
	if snap == nil || it.ID == "" {
		return false
	}
	if classify.IsExcludedCategory(it.Category) {
		return false
	}
	if len(snap.categories) > 0 && !vaultindex.MatchesAnyCategory(it.Category, snap.categories) {
		return false
	}
	if snap.vaultFilter != "" && !snapshotItemInVault(snap.index, it, snap.vaultFilter) {
		return false
	}
	if len(snap.tagsFilter) > 0 && !vaultindex.MatchesAnyTag(it.Tags, snap.tagsFilter) {
		return false
	}
	return true
}

func (d *Daemon) snapshotSummaryLocked(now time.Time) *vaultindex.SnapshotSummary {
	d.expireSnapshotLocked(now)
	if d.snapshot == nil {
		return &vaultindex.SnapshotSummary{Active: false}
	}
	rem := int64(remainingDuration(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono).Seconds())
	views := make([]vaultindex.SnapshotItemView, 0, len(d.snapshot.index.Items))
	for _, it := range d.snapshot.index.Items {
		views = append(views, vaultindex.SnapshotItemView{
			ID:        it.ID,
			Title:     it.Title,
			VaultName: it.VaultName,
			Category:  it.Category,
			Tags:      it.Tags,
		})
	}
	sort.Slice(views, func(i, j int) bool {
		li := strings.ToLower(views[i].Title)
		lj := strings.ToLower(views[j].Title)
		if li == lj {
			return views[i].ID < views[j].ID
		}
		return li < lj
	})
	isIncomplete := d.snapshot.index.Incomplete || len(d.snapshot.index.MissingScopes) > 0 || d.snapshot.failedCount > 0 || d.snapshot.budgetTruncated
	listCount := len(d.snapshot.index.ListItems)
	if listCount == 0 {
		listCount = len(d.snapshot.index.Items)
	}
	return &vaultindex.SnapshotSummary{
		Active:           true,
		Scope:            d.snapshot.scope,
		ScopeLabel:       d.snapshot.scopeLabel,
		Categories:       d.snapshot.categories,
		VaultFilter:      d.snapshot.vaultFilter,
		TagsFilter:       d.snapshot.tagsFilter,
		ItemCount:        len(d.snapshot.cipherItems),
		ListItemCount:    listCount,
		VaultCount:       len(d.snapshot.index.Vaults),
		TotalBytes:       d.snapshot.totalBytes,
		CreatedAt:        d.snapshot.createdAt.Format(time.RFC3339),
		ExpiresAt:        d.snapshot.expiresAt.Format(time.RFC3339),
		TTLSeconds:       d.snapshot.ttlSeconds,
		RemainingSeconds: rem,
		KeepOnLock:       d.snapshot.keepOnLock,
		Incomplete:       isIncomplete,
		FailedCount:      d.snapshot.failedCount,
		BudgetTruncated:  d.snapshot.budgetTruncated,
		IncompleteVaults: d.snapshot.incompleteVaults,
		NewItemsDetected: len(d.snapshot.newItemHints),
		Items:            views,
	}
}

func (d *Daemon) handleClear(caller, reason, source string) int {
	d.mu.Lock()
	now := time.Now()

	// Authoritative daemon-side check for clear_on_screen_lock (immune to stale App config).
	if source == "screen_lock" && !d.cfg.ClearOnScreenLock {
		d.mu.Unlock()
		return 0
	}

	// Prune already-expired entries and expired snapshot first so emptiness/counts are exact.
	for k, e := range d.entries {
		if isExpired(now, e.expiresAt, e.expiresAtMono) {
			d.deleteEntryLocked(k, e)
		}
	}
	d.expireSnapshotLocked(now)

	// Unattended mode: on screen_lock with active keepOnLock snapshot, STILL shred on-demand
	// d.entries (rotating d.masterKey!) while keeping ONLY the encrypted pre-auth snapshot.
	if source == "screen_lock" && d.snapshot != nil && d.snapshot.keepOnLock {
		clearedEntries := len(d.entries)
		if clearedEntries > 0 {
			d.generation++
			for k, e := range d.entries {
				zeroBytes(e.ciphertext)
				delete(d.entries, k)
			}
			d.totalBytes = 0
			d.initKeyLocked()
		}
		rem := time.Duration(int64(remainingDuration(now, d.snapshot.expiresAt, d.snapshot.expiresAtMono).Seconds())) * time.Second
		hint := fmt.Sprintf("剩余 %s", rem)
		if clearedEntries > 0 {
			hint = fmt.Sprintf("已清 %d 条临时缓存 · 索引剩余 %s", clearedEntries, rem)
		}
		d.appendEventLocked(now, caller, "锁屏保留（挂机模式）", hint, "keep", 0)
		d.mu.Unlock()
		return clearedEntries
	}

	// Skip noisy audit events when screen-lock fires while RAM is already completely empty.
	if source == "screen_lock" && len(d.entries) == 0 && d.snapshot == nil {
		d.mu.Unlock()
		return 0
	}

	d.generation++
	// Full clear also cancels any in-flight preauth so pre-clear secrets can never resurrect.
	d.preauthSeq++
	pgid := d.preauthPGID
	pid := d.preauthPID
	if d.preauthProgress.Running {
		d.preauthProgress = PreauthProgress{}
		d.preauthPID = 0
		d.preauthPGID = 0
	}

	n := len(d.entries)
	snapN := 0
	if d.snapshot != nil {
		snapN = len(d.snapshot.cipherItems)
		d.shredSnapshotLocked()
	}
	for k, e := range d.entries {
		zeroBytes(e.ciphertext)
		delete(d.entries, k)
	}
	d.totalBytes = 0
	d.catalogVaults = nil
	d.catalogTags = nil
	d.initKeyLocked()
	d.initSnapshotKeyLocked()
	if reason == "" {
		reason = "清空缓存"
	}
	if snapN > 0 {
		endKind := "cleared"
		switch source {
		case "screen_lock":
			endKind = "screen_lock"
		case "mutation":
			endKind = "mutation"
		}
		d.lastSnapshotEnd = &SnapshotEndInfo{
			Kind:      endKind,
			Reason:    reason,
			EndedAt:   now.Format(time.RFC3339),
			ItemCount: snapN,
		}
	}
	hint := fmt.Sprintf("%d 条", n)
	if snapN > 0 {
		hint = fmt.Sprintf("%d 条 + 索引 %d 条", n, snapN)
	}
	d.appendEventLocked(now, caller, reason, hint, "clear", 0)
	d.mu.Unlock()

	if pgid > 0 || pid > 0 {
		killPreauthProcess(pgid, pid)
	}
	return n + snapN
}

func (d *Daemon) unifiedTTLSecondsLocked() int64 {
	ttlSecs := d.cfg.PreauthTTLSeconds
	if ttlSecs <= 0 {
		ttlSecs = d.cfg.TTLSeconds
	}
	if ttlSecs <= 0 {
		ttlSecs = config.DefaultTTLSeconds
	}
	if ttlSecs > config.MaxTTLSeconds {
		ttlSecs = config.MaxTTLSeconds
	}
	return ttlSecs
}

func (d *Daemon) handleReloadConfig() *DaemonStats {
	newCfg := config.Load()
	d.mu.Lock()
	oldClearOnLock := d.cfg.ClearOnScreenLock
	oldKeepOnLock := d.cfg.PreauthKeepOnLock
	d.cfg = newCfg
	if d.snapshot != nil {
		if newCfg.PreauthKeepOnLock != oldKeepOnLock {
			d.snapshot.keepOnLock = newCfg.PreauthKeepOnLock
		} else if !oldClearOnLock && newCfg.ClearOnScreenLock && !newCfg.PreauthKeepOnLock {
			// Transitioning from legacy (clear=false, keep=false) to unified "clear on lock"
			// (clear=true, keep=false) must also clear an active snapshot created with keepOnLock=true.
			d.snapshot.keepOnLock = false
		}
	}
	for len(d.entries) > d.cfg.MaxEntries || (d.totalBytes+d.snapshotBytesLocked() > d.cfg.MaxTotalBytes && len(d.entries) > 0) {
		if !d.evictOldestLocked() {
			break
		}
	}
	d.mu.Unlock()
	d.syncAnalytics(true, false)
	d.syncSSHAgent(true)
	return d.handleStatus()
}

func (d *Daemon) handleStatus() *DaemonStats {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()

	if now.Format("2006-01-02") != d.todayDate {
		d.todayDate = now.Format("2006-01-02")
		d.todayHits = 0
		d.todayMisses = 0
	}

	items := make([]CachedItemSummary, 0, len(d.entries))
	for k, e := range d.entries {
		if isExpired(now, e.expiresAt, e.expiresAtMono) {
			d.deleteEntryLocked(k, e)
			continue
		}
		rem := int64(remainingDuration(now, e.expiresAt, e.expiresAtMono).Seconds())
		summary := e.summary
		if summary == "" {
			summary = "op"
		}
		items = append(items, CachedItemSummary{
			ID:               e.id,
			Summary:          summary,
			TargetHint:       e.targetHint,
			CreatedAt:        e.createdAt.Format(time.RFC3339),
			ExpiresAt:        e.expiresAt.Format(time.RFC3339),
			TTLSeconds:       e.ttlSeconds,
			RemainingSeconds: rem,
			SizeBytes:        e.plainSize,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt == items[j].CreatedAt {
			return items[i].ID < items[j].ID
		}
		return items[i].CreatedAt > items[j].CreatedAt
	})

	// Build last 12 hours chart series (chronological).
	hourly := make([]HourlyBucket, 0, 12)
	for offset := 11; offset >= 0; offset-- {
		t := now.Add(-time.Duration(offset) * time.Hour)
		hk := t.Format("2006-01-02T15")
		b := HourlyBucket{Hour: t.Format("15:00")}
		if hs, ok := d.hourly[hk]; ok {
			b.Hits = hs.hits
			b.Misses = hs.misses
		}
		hourly = append(hourly, b)
	}

	// Copy recent events newest-first.
	recent := make([]ActivityEvent, 0, len(d.events))
	for i := len(d.events) - 1; i >= 0; i-- {
		recent = append(recent, d.events[i])
	}

	snapSummary := d.snapshotSummaryLocked(now)
	totalMem := d.totalBytes
	if snapSummary.Active {
		totalMem += snapSummary.TotalBytes
	}

	progCopy := d.preauthProgress
	if !progCopy.Running && progCopy.LastError != "" && !d.preauthErrUntil.IsZero() && now.After(d.preauthErrUntil) {
		d.preauthProgress.LastError = ""
		progCopy.LastError = ""
	}
	sshActive := d.sshServer != nil
	sshKeys := 0
	if d.snapshot != nil && d.cfg.Enabled && d.cfg.SSHAgentEnabled {
		sshKeys = len(d.snapshot.sshPubKeys)
	}
	sshSock := ""
	if sshActive {
		sshSock = d.sshServer.SocketPath()
	}
	sshCfgMode := sshagent.SSHConfigMode(EffectiveSSHConfigPathForSocket(d.sockPath))
	sshCfgManaged := sshCfgMode != ""

	var catalogCopy *CatalogInfo
	if len(d.catalogVaults) > 0 || len(d.catalogTags) > 0 {
		catalogCopy = &CatalogInfo{
			Vaults: append([]string(nil), d.catalogVaults...),
			Tags:   append([]string(nil), d.catalogTags...),
		}
	}

	var lastEndCopy *SnapshotEndInfo
	if !snapSummary.Active && d.lastSnapshotEnd != nil {
		cp := *d.lastSnapshotEnd
		lastEndCopy = &cp
	}

	uptime := wallClock(now).Sub(wallClock(d.startedAt))
	if monoUp := now.Sub(d.startedAt); monoUp > uptime {
		uptime = monoUp
	}
	if uptime < 0 {
		uptime = 0
	}

	return &DaemonStats{
		DaemonVersion:     DaemonVersion,
		ProtocolVersion:   ProtocolVersion,
		PID:               os.Getpid(),
		StartedAt:         d.startedAt.Format(time.RFC3339),
		UptimeSeconds:     int64(uptime.Seconds()),
		DefaultTTLSeconds: d.unifiedTTLSecondsLocked(),
		Entries:           len(d.entries),
		TotalBytes:        totalMem,
		Inflight:          len(d.inflight),
		Hits:              d.hits,
		Misses:            d.misses,
		TodayHits:         d.todayHits,
		TodayMisses:       d.todayMisses,
		Socket:            d.sockPath,
		SSHAgentSocket:    sshSock,
		SSHAgentActive:    sshActive,
		SSHAgentKeys:      sshKeys,
		SSHConfigManaged:  sshCfgManaged,
		SSHConfigMode:     sshCfgMode,
		Config:            d.cfg,
		Snapshot:          snapSummary,
		LastSnapshotEnd:   lastEndCopy,
		Catalog:           catalogCopy,
		PreauthProgress:   &progCopy,
		Items:             items,
		Hourly:            hourly,
		RecentEvents:      recent,
	}
}

func mergeUniqueSortedStrings(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	out := make([]string, 0, len(existing)+len(incoming))
	for _, list := range [][]string{existing, incoming} {
		for _, s := range list {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if _, dup := seen[s]; !dup {
				seen[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i])
		lj := strings.ToLower(out[j])
		if li == lj {
			return out[i] < out[j]
		}
		return li < lj
	})
	return out
}

func (d *Daemon) mergeCatalogFromSnapshotLocked(vaults []vaultindex.Vault, items []vaultindex.ItemMeta) {
	vNames := make([]string, 0, len(vaults))
	for _, v := range vaults {
		if name := strings.TrimSpace(v.Name); name != "" {
			vNames = append(vNames, name)
		}
	}
	tNames := make([]string, 0, 32)
	for _, it := range items {
		if name := strings.TrimSpace(it.VaultName); name != "" {
			vNames = append(vNames, name)
		}
		for _, tag := range it.Tags {
			if t := strings.TrimSpace(tag); t != "" {
				tNames = append(tNames, t)
			}
		}
	}
	d.catalogVaults = mergeUniqueSortedStrings(d.catalogVaults, vNames)
	d.catalogTags = mergeUniqueSortedStrings(d.catalogTags, tNames)
}

// handleCatalog returns non-sensitive 1Password vault names & tag names.
// When !refresh and RAM already holds a catalog (from preauth or a previous fetch), it responds
// in <1ms with zero Touch ID prompts. Otherwise it spawns `self catalog --local` from the
// daemon (PPID=1, clean env) so 1Password Desktop App's ancestor validation always succeeds.
func (d *Daemon) handleCatalog(refresh bool) Response {
	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		return Response{Status: "error", Error: "daemon stopping"}
	}
	if !refresh && (len(d.catalogVaults) > 0 || len(d.catalogTags) > 0) {
		cat := &CatalogInfo{
			Vaults: append([]string(nil), d.catalogVaults...),
			Tags:   append([]string(nil), d.catalogTags...),
		}
		d.mu.Unlock()
		return Response{Status: "ok", Catalog: cat}
	}
	d.mu.Unlock()

	if readiness := opready.Check(); !readiness.Ready {
		return Response{Status: "error", Error: readiness.FullMessage()}
	}

	self, err := os.Executable()
	if err != nil {
		return Response{Status: "error", Error: "无法定位 CLI 可执行文件：" + err.Error()}
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
		self = resolved
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "catalog", "--local")
	home, _ := config.UserHomeDir()
	basePath := fmt.Sprintf("%s/.local/share/1password-cli-cache/bin:%s/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin", home, home)
	if curPath := os.Getenv("PATH"); curPath != "" {
		basePath = basePath + ":" + curPath
	}
	cmd.Env = []string{
		"HOME=" + home,
		"USER=" + os.Getenv("USER"),
		"LOGNAME=" + os.Getenv("LOGNAME"),
		"PATH=" + basePath,
		"TERM=xterm-256color",
		"TMPDIR=" + os.TempDir(),
		"OP_CACHE_SOCK=" + d.sockPath,
		"OP_CACHE_CONFIG=" + config.Path(),
	}
	if realBinEnv := strings.TrimSpace(os.Getenv("OP_REAL_BIN")); realBinEnv != "" {
		cmd.Env = append(cmd.Env, "OP_REAL_BIN="+realBinEnv)
	}
	cmd.Dir = home
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			if ctx.Err() == context.DeadlineExceeded {
				msg = "等待 1Password 授权或响应超时"
			} else {
				msg = err.Error()
			}
		}
		return Response{Status: "error", Error: msg}
	}

	var parsed CatalogInfo
	if err := json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &parsed); err != nil {
		return Response{Status: "error", Error: "解析 1Password 目录失败：" + err.Error()}
	}
	vaults := mergeUniqueSortedStrings(nil, parsed.Vaults)
	tags := mergeUniqueSortedStrings(nil, parsed.Tags)

	d.mu.Lock()
	if !d.stopping {
		d.catalogVaults = vaults
		d.catalogTags = tags
	}
	d.mu.Unlock()

	return Response{
		Status: "ok",
		Catalog: &CatalogInfo{
			Vaults: vaults,
			Tags:   tags,
		},
	}
}

func (d *Daemon) writeResp(conn net.Conn, resp Response) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	orig := b
	b = append(b, '\n')
	defer func() {
		zeroBytes(orig)
		zeroBytes(b)
	}()
	_, _ = conn.Write(b)
}

func randomToken() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}
