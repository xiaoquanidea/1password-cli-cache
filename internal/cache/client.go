package cache

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

type AcquireResult int

const (
	AcquireMiss AcquireResult = iota
	AcquireHit
	AcquireTimeout
	AcquireDenied
)

// AcquireOptions configures an acquire RPC request to the daemon.
type AcquireOptions struct {
	Key               string
	Args              []string
	AccountScope      string
	DefaultFormat     string
	DefaultVault      string
	NonInteractive    bool
	AllowMissFallback bool
	Timeout           time.Duration
}

// AcquireOutcome captures the full daemon response for an acquire request.
type AcquireOutcome struct {
	Result      AcquireResult
	Data        []byte
	Token       string
	HitSource   string
	MissReason  string
	DenyMessage string
}

type Client struct {
	sockPath string
	selfBin  string
}

func NewClient(sockPath string) *Client {
	self, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	return &Client{
		sockPath: sockPath,
		selfBin:  self,
	}
}

func (c *Client) SetSelfBin(bin string) {
	c.selfBin = bin
}

const daemonLaunchdLabel = "com.xiaoquanidea.1password-cli-cache.daemon"

// EnsureRunning lazily starts the background daemon with a minimal sanitized environment
// (never leaking transient shell secrets like AWS/GitHub tokens into the long-lived daemon).
func (c *Client) EnsureRunning() error {
	if c.ping() {
		return nil
	}
	if c.selfBin == "" {
		return errors.New("cannot determine 1password-cli-cache binary path")
	}

	// On macOS production runs, prefer starting the daemon via `launchctl bootstrap gui/<uid>`
	// so `launchd` is the daemon's responsible process instead of an ad-hoc-signed GUI .app bundle.
	// Otherwise macOS attributes child `op` calls to `1Password CLI Cache.app`, which causes
	// 1Password Desktop App Integration to reject biometric authorization prompts.
	if runtime.GOOS == "darwin" &&
		os.Getenv("OP_CACHE_NO_LAUNCHD") == "" &&
		filepath.Clean(c.sockPath) == filepath.Clean(DefaultSocketPath()) {
		if c.tryStartViaLaunchd() {
			return nil
		}
	}

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devNull.Close()

	cmd := exec.Command(c.selfBin, "daemon")
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = sanitizedDaemonEnv(c.sockPath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start daemon: %w", err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if c.ping() {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return errors.New("timed out waiting for 1password-cli-cache daemon")
}

func (c *Client) tryStartViaLaunchd() bool {
	dir := filepath.Dir(c.sockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	_ = os.Chmod(dir, 0o700)

	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	serviceTarget := fmt.Sprintf("%s/%s", domain, daemonLaunchdLabel)

	// Clear any previous exited job with the same label before bootstrapping.
	_ = exec.Command("/bin/launchctl", "bootout", serviceTarget).Run()

	plistPath := filepath.Join(dir, "daemon.launchd.plist")
	plistData := buildDaemonLaunchdPlist(daemonLaunchdLabel, c.selfBin, sanitizedDaemonEnv(c.sockPath))
	if err := os.WriteFile(plistPath, plistData, 0o600); err != nil {
		return false
	}
	defer os.Remove(plistPath)

	if err := exec.Command("/bin/launchctl", "bootstrap", domain, plistPath).Run(); err != nil {
		return false
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if c.ping() {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

// BootoutDaemonLaunchd cleans up any exited launchd job entry for the production daemon.
func BootoutDaemonLaunchd(sockPath string) {
	if runtime.GOOS != "darwin" {
		return
	}
	if filepath.Clean(sockPath) != filepath.Clean(DefaultSocketPath()) {
		return
	}
	serviceTarget := fmt.Sprintf("gui/%d/%s", os.Getuid(), daemonLaunchdLabel)
	_ = exec.Command("/bin/launchctl", "bootout", serviceTarget).Run()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func buildDaemonLaunchdPlist(label, binPath string, env []string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	b.WriteString("  <key>Label</key>\n  <string>" + xmlEscape(label) + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	b.WriteString("    <string>" + xmlEscape(binPath) + "</string>\n")
	b.WriteString("    <string>daemon</string>\n")
	b.WriteString("  </array>\n")
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			b.WriteString("    <key>" + xmlEscape(k) + "</key>\n")
			b.WriteString("    <string>" + xmlEscape(v) + "</string>\n")
		}
	}
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n  <false/>\n")
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

func sanitizedDaemonEnv(sockPath string) []string {
	env := make([]string, 0, 10)
	for _, k := range []string{"HOME", "USER", "LOGNAME", "PATH", "OP_CACHE_CONFIG", "OP_CACHE_SSH_CONFIG", "OP_CACHE_ANALYTICS_DB", "OP_REAL_BIN"} {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			env = append(env, k+"="+v)
		}
	}
	env = append(env,
		"OP_CACHE_SOCK="+sockPath,
		"OP_CACHE_INTERNAL_MODE=daemon",
	)
	return env
}

func (c *Client) dial() (net.Conn, error) {
	if err := verifySocketSecurity(c.sockPath); err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", c.sockPath, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if err := verifyPeerUID(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c *Client) ping() bool {
	conn, err := c.dial()
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// WaitStopped polls until the daemon socket is no longer accepting connections.
func (c *Client) WaitStopped(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !c.ping() {
			return true
		}
		time.Sleep(30 * time.Millisecond)
	}
	return !c.ping()
}

func (c *Client) do(req Request, timeout time.Duration) (*Response, error) {
	conn, err := c.dial()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	origPayload := payload
	payload = append(payload, '\n')
	defer func() {
		zeroBytes(origPayload)
		zeroBytes(payload)
	}()
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}

	reader := bufio.NewReaderSize(conn, 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		zeroBytes(line)
		return nil, err
	}
	defer zeroBytes(line)

	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *Client) Acquire(key string) (AcquireResult, []byte, string, error) {
	return c.AcquireWithTimeout(key, 190*time.Second)
}

func (c *Client) AcquireWithTimeout(key string, timeout time.Duration) (AcquireResult, []byte, string, error) {
	return c.AcquireWithQuery(key, nil, "", "", timeout)
}

func (c *Client) AcquireWithQuery(key string, args []string, accountScope, defaultFormat string, timeout time.Duration) (AcquireResult, []byte, string, error) {
	res, data, tok, _, _, err := c.AcquireWithQueryEx(key, args, accountScope, defaultFormat, "", timeout)
	return res, data, tok, err
}

func (c *Client) AcquireWithQueryEx(key string, args []string, accountScope, defaultFormat, defaultVault string, timeout time.Duration) (AcquireResult, []byte, string, string, string, error) {
	out, err := c.AcquireWithOptions(AcquireOptions{
		Key:           key,
		Args:          args,
		AccountScope:  accountScope,
		DefaultFormat: defaultFormat,
		DefaultVault:  defaultVault,
		Timeout:       timeout,
	})
	return out.Result, out.Data, out.Token, out.HitSource, out.MissReason, err
}

func (c *Client) AcquireWithOptions(opts AcquireOptions) (AcquireOutcome, error) {
	timeout := opts.Timeout
	if timeout < 15*time.Second {
		timeout = 15 * time.Second
	}
	resp, err := c.do(Request{
		Op:                "acquire",
		Key:               opts.Key,
		Args:              opts.Args,
		AccountScope:      opts.AccountScope,
		DefaultFormat:     opts.DefaultFormat,
		DefaultVault:      opts.DefaultVault,
		NonInteractive:    opts.NonInteractive,
		AllowMissFallback: opts.AllowMissFallback,
	}, timeout)
	if err != nil {
		return AcquireOutcome{Result: AcquireMiss}, err
	}
	switch resp.Status {
	case "hit":
		return AcquireOutcome{Result: AcquireHit, Data: resp.Data, HitSource: resp.HitSource}, nil
	case "miss":
		return AcquireOutcome{Result: AcquireMiss, Token: resp.Token, MissReason: resp.MissReason}, nil
	case "deny":
		return AcquireOutcome{Result: AcquireDenied, MissReason: resp.MissReason, DenyMessage: resp.DenyMessage}, nil
	case "timeout":
		return AcquireOutcome{Result: AcquireTimeout}, nil
	default:
		return AcquireOutcome{Result: AcquireMiss}, errors.New(resp.Error)
	}
}

func (c *Client) GetSnapshotMeta() (*vaultindex.SnapshotMeta, error) {
	resp, err := c.do(Request{Op: "snapshot_meta"}, 3*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, errors.New(resp.Error)
	}
	if resp.SnapshotMeta == nil {
		return &vaultindex.SnapshotMeta{Active: false}, nil
	}
	return resp.SnapshotMeta, nil
}

func (c *Client) PutSnapshot(snap *vaultindex.SnapshotPayload) (*vaultindex.SnapshotSummary, error) {
	resp, err := c.do(Request{Op: "put_snapshot", Snapshot: snap}, 20*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, errors.New(resp.Error)
	}
	return resp.Snapshot, nil
}

func (c *Client) ReportPreauthProgress(p PreauthProgress) {
	_, _ = c.do(Request{Op: "preauth_progress", Progress: &p}, 1*time.Second)
}

func (c *Client) StartPreauth(pr PreauthRequest) error {
	resp, err := c.do(Request{Op: "start_preauth", Preauth: &pr}, 3*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) CancelPreauth() error {
	resp, err := c.do(Request{Op: "cancel_preauth"}, 2*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) Put(key, token string, ttl time.Duration, data []byte, summary string) error {
	return c.PutWithHint(key, token, ttl, data, summary, "")
}

func (c *Client) PutWithHint(key, token string, ttl time.Duration, data []byte, summary, targetHint string) error {
	return c.PutWithUpsert(key, token, ttl, data, summary, targetHint, "", nil, nil)
}

func (c *Client) PutWithUpsert(key, token string, ttl time.Duration, data []byte, summary, targetHint, accountScope string, item *vaultindex.ItemMeta, fullJSON []byte) error {
	resp, err := c.do(Request{
		Op:           "put",
		Key:          key,
		Token:        token,
		TTLSeconds:   int64(ttl.Seconds()),
		Data:         data,
		Summary:      summary,
		TargetHint:   targetHint,
		AccountScope: accountScope,
		UpsertItem:   item,
		UpsertData:   fullJSON,
	}, 10*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) Abort(key, token string) {
	c.AbortWithInfo(key, token, "", "")
}

func (c *Client) AbortWithInfo(key, token, summary, targetHint string) {
	if key == "" || token == "" {
		return
	}
	_, _ = c.do(Request{Op: "abort", Key: key, Token: token, Summary: summary, TargetHint: targetHint}, 1*time.Second)
}

func (c *Client) Clear() (int, error) {
	return c.ClearWithReason("")
}

func (c *Client) ClearWithReason(reason string) (int, error) {
	return c.ClearWithSource(reason, "")
}

func (c *Client) ClearWithSource(reason, source string) (int, error) {
	resp, err := c.do(Request{Op: "clear", Reason: reason, Source: source}, 2*time.Second)
	if err != nil {
		return 0, err
	}
	if resp.Status != "ok" {
		return 0, errors.New(resp.Error)
	}
	return resp.Cleared, nil
}

func (c *Client) InvalidateMutation(kind, target, vault, reason string) (int, error) {
	return c.InvalidateMutationWithUpsert(kind, target, vault, reason, "", nil, nil)
}

func (c *Client) InvalidateBypassRead(target, vault, reason, contentHash string) (int, error) {
	resp, err := c.do(Request{
		Op:                "invalidate_mutation",
		MutateKind:        "bypass_read",
		MutateTarget:      target,
		MutateVault:       vault,
		Reason:            reason,
		BypassContentHash: contentHash,
	}, 2*time.Second)
	if err != nil {
		return 0, err
	}
	if resp.Status != "ok" {
		return 0, errors.New(resp.Error)
	}
	return resp.Cleared, nil
}

func (c *Client) InvalidateMutationWithUpsert(kind, target, vault, reason, accountScope string, item *vaultindex.ItemMeta, fullJSON []byte) (int, error) {
	resp, err := c.do(Request{
		Op:           "invalidate_mutation",
		MutateKind:   kind,
		MutateTarget: target,
		MutateVault:  vault,
		Reason:       reason,
		AccountScope: accountScope,
		UpsertItem:   item,
		UpsertData:   fullJSON,
	}, 2*time.Second)
	if err != nil {
		return 0, err
	}
	if resp.Status != "ok" {
		return 0, errors.New(resp.Error)
	}
	return resp.Cleared, nil
}

func (c *Client) ReconcileList(items []vaultindex.ItemMeta, vault string, full bool) (int, error) {
	return c.ReconcileListWithScope(items, vault, "", full)
}

func (c *Client) ReconcileListWithScope(items []vaultindex.ItemMeta, vault, accountScope string, full bool) (int, error) {
	resp, err := c.do(Request{
		Op:             "reconcile_list",
		AccountScope:   accountScope,
		ReconcileItems: items,
		ReconcileVault: vault,
		ReconcileFull:  full,
	}, 2*time.Second)
	if err != nil {
		return 0, err
	}
	if resp.Status != "ok" {
		return 0, errors.New(resp.Error)
	}
	return resp.Cleared, nil
}

func (c *Client) FetchCatalog(refresh bool) (*CatalogInfo, error) {
	resp, err := c.do(Request{Op: "catalog", Refresh: refresh}, 130*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, errors.New(resp.Error)
	}
	if resp.Catalog == nil {
		return &CatalogInfo{Vaults: []string{}, Tags: []string{}}, nil
	}
	return resp.Catalog, nil
}

func (c *Client) Delete(id string) (bool, error) {
	resp, err := c.do(Request{Op: "delete", ID: id}, 2*time.Second)
	if err != nil {
		return false, err
	}
	if resp.Status != "ok" {
		return false, errors.New(resp.Error)
	}
	return resp.Deleted, nil
}

func (c *Client) DeleteSnapshotItem(id string) (bool, error) {
	resp, err := c.do(Request{Op: "delete_snapshot_item", ID: id}, 2*time.Second)
	if err != nil {
		return false, err
	}
	if resp.Status != "ok" {
		return false, errors.New(resp.Error)
	}
	return resp.Deleted, nil
}

func (c *Client) ReloadConfig() (*DaemonStats, error) {
	resp, err := c.do(Request{Op: "reload_config"}, 2*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" {
		return nil, errors.New(resp.Error)
	}
	return resp.Stats, nil
}

func (c *Client) Status() (*DaemonStats, error) {
	resp, err := c.do(Request{Op: "status"}, 2*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" || resp.Stats == nil {
		return nil, errors.New(resp.Error)
	}
	return resp.Stats, nil
}

func (c *Client) Shutdown() error {
	resp, err := c.do(Request{Op: "shutdown"}, 2*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) AnalyticsReport(days int) (*analytics.Report, error) {
	resp, err := c.do(Request{Op: "analytics", AnalyticsDays: days}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if resp.Status != "ok" || resp.Analytics == nil {
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return nil, errors.New("empty analytics response")
	}
	return resp.Analytics, nil
}

func (c *Client) FlushAnalytics() error {
	resp, err := c.do(Request{Op: "analytics_flush"}, 5*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) ResetAnalytics(eventsOnly bool) error {
	resp, err := c.do(Request{Op: "analytics_reset", EventsOnly: eventsOnly}, 5*time.Second)
	if err != nil {
		return err
	}
	if resp.Status != "ok" {
		return errors.New(resp.Error)
	}
	return nil
}
