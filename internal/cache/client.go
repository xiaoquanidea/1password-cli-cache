package cache

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

type AcquireResult int

const (
	AcquireMiss AcquireResult = iota
	AcquireHit
	AcquireTimeout
)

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

// EnsureRunning lazily starts the background daemon with a minimal sanitized environment
// (never leaking transient shell secrets like AWS/GitHub tokens into the long-lived daemon).
func (c *Client) EnsureRunning() error {
	if c.ping() {
		return nil
	}
	if c.selfBin == "" {
		return errors.New("cannot determine onepassword-cli-cache binary path")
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
	return errors.New("timed out waiting for onepassword-cli-cache daemon")
}

func sanitizedDaemonEnv(sockPath string) []string {
	env := make([]string, 0, 10)
	for _, k := range []string{"HOME", "USER", "LOGNAME", "PATH", "OP_CACHE_CONFIG", "OP_REAL_BIN"} {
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
	if timeout < 15*time.Second {
		timeout = 15 * time.Second
	}
	resp, err := c.do(Request{Op: "acquire", Key: key, Args: args, AccountScope: accountScope, DefaultFormat: defaultFormat}, timeout)
	if err != nil {
		return AcquireMiss, nil, "", err
	}
	switch resp.Status {
	case "hit":
		return AcquireHit, resp.Data, "", nil
	case "miss":
		return AcquireMiss, nil, resp.Token, nil
	case "timeout":
		return AcquireTimeout, nil, "", nil
	default:
		return AcquireMiss, nil, "", errors.New(resp.Error)
	}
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
	resp, err := c.do(Request{
		Op:         "put",
		Key:        key,
		Token:      token,
		TTLSeconds: int64(ttl.Seconds()),
		Data:       data,
		Summary:    summary,
		TargetHint: targetHint,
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
	if key == "" || token == "" {
		return
	}
	_, _ = c.do(Request{Op: "abort", Key: key, Token: token}, 1*time.Second)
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
