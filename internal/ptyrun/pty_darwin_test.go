//go:build darwin

package ptyrun

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestRunCommandInSharedPTYWithGuard_AbortsOnInteractivePrompt(t *testing.T) {
	start := time.Now()
	// Child writes interactive prompt directly to /dev/tty (simulating `op` prompting inside PTY)
	// and would otherwise block reading stdin for 30 seconds.
	script := `printf 'No accounts configured for use with 1Password CLI.\nDo you want to add an account manually now? [Y/n] ' > /dev/tty; sleep 30`
	_, ptyLog, err := RunCommandInSharedPTYWithGuard(
		"/bin/sh",
		[]string{"-c", script},
		os.Environ(),
		func(out string) (string, bool) {
			if strings.Contains(strings.ToLower(out), "do you want to add an account") {
				return "检测到交互式登录提示，已中止", true
			}
			return "", false
		},
	)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected guard abort error, got nil")
	}
	if !strings.Contains(ptyLog, "检测到交互式登录提示") {
		t.Fatalf("expected guard reason in ptyLog, got %q", ptyLog)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected fast abort (<3s), took %v", elapsed)
	}
}

func TestRunCommandInSharedPTYWithGuard_AllowsNormalOutput(t *testing.T) {
	out, _, err := RunCommandInSharedPTYWithGuard(
		"/bin/sh",
		[]string{"-c", `printf 'hello-pty'`},
		os.Environ(),
		func(out string) (string, bool) {
			if strings.Contains(out, "Enter the password") {
				return "prompt", true
			}
			return "", false
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(out) != "hello-pty" {
		t.Fatalf("expected hello-pty, got %q", string(out))
	}
}
