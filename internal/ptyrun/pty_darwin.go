//go:build darwin

package ptyrun

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// RunInSharedPTY executes a shell script inside a single freshly allocated macOS PTY
// (with Setsid + Setctty) so all sequential commands inside the script share one
// controlling TTY even when invoked from a headless GUI App.
func RunInSharedPTY(script string, env []string) (string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return "", fmt.Errorf("open /dev/ptmx: %w", err)
	}
	defer master.Close()

	if err := ioctl(master.Fd(), syscall.TIOCPTYGRANT, 0); err != nil {
		return "", fmt.Errorf("TIOCPTYGRANT: %w", err)
	}
	if err := ioctl(master.Fd(), syscall.TIOCPTYUNLK, 0); err != nil {
		return "", fmt.Errorf("TIOCPTYUNLK: %w", err)
	}
	var nameBuf [128]byte
	if err := ioctl(master.Fd(), syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); err != nil {
		return "", fmt.Errorf("TIOCPTYGNAME: %w", err)
	}
	n := bytes.IndexByte(nameBuf[:], 0)
	if n < 0 {
		n = len(nameBuf)
	}
	slaveName := string(nameBuf[:n])

	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return "", fmt.Errorf("open slave %s: %w", slaveName, err)
	}

	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return "", fmt.Errorf("start pty shell: %w", err)
	}
	// Close slave in parent so reading master observes EOF when child exits.
	_ = slave.Close()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	stopSig := make(chan struct{})
	childPID := cmd.Process.Pid
	go func() {
		for {
			select {
			case sig := <-sigCh:
				if s, ok := sig.(syscall.Signal); ok {
					_ = syscall.Kill(-childPID, s)
				}
			case <-stopSig:
				return
			}
		}
	}()

	var out bytes.Buffer
	doneRead := make(chan struct{})
	go func() {
		_, _ = io.Copy(&out, master)
		close(doneRead)
	}()

	waitErr := cmd.Wait()
	close(stopSig)
	signal.Stop(sigCh)
	_ = master.Close()
	<-doneRead
	return out.String(), waitErr
}

// RunInSharedPTYWithPipe runs a shell script inside a freshly allocated controlling PTY
// (stdin + stderr attached to the PTY slave so 1Password CLI shares one Touch ID session),
// while streaming raw stdout cleanly over a dedicated OS pipe into memory (zero disk files,
// zero PTY \r\n corruption).
func RunInSharedPTYWithPipe(script string, env []string) (stdout []byte, ptyLog string, err error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("open /dev/ptmx: %w", err)
	}
	defer master.Close()

	if err := ioctl(master.Fd(), syscall.TIOCPTYGRANT, 0); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYGRANT: %w", err)
	}
	if err := ioctl(master.Fd(), syscall.TIOCPTYUNLK, 0); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYUNLK: %w", err)
	}
	var nameBuf [128]byte
	if err := ioctl(master.Fd(), syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYGNAME: %w", err)
	}
	n := bytes.IndexByte(nameBuf[:], 0)
	if n < 0 {
		n = len(nameBuf)
	}
	slaveName := string(nameBuf[:n])

	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("open slave %s: %w", slaveName, err)
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		_ = slave.Close()
		return nil, "", fmt.Errorf("create stdout pipe: %w", err)
	}

	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = pw
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, "", fmt.Errorf("start pty shell: %w", err)
	}
	_ = slave.Close()
	_ = pw.Close()

	var outBuf bytes.Buffer
	var logBuf bytes.Buffer
	doneOut := make(chan struct{})
	doneLog := make(chan struct{})

	go func() {
		_, _ = io.Copy(&outBuf, pr)
		_ = pr.Close()
		close(doneOut)
	}()
	go func() {
		_, _ = io.Copy(&logBuf, master)
		close(doneLog)
	}()

	waitErr := cmd.Wait()
	_ = master.Close()
	<-doneOut
	<-doneLog
	return outBuf.Bytes(), logBuf.String(), waitErr
}

// RunCommandInSharedPTY launches an arbitrary executable inside a freshly allocated
// controlling PTY session (Setsid + Setctty, stdin & stderr bound to PTY slave) while
// capturing its clean stdout over a dedicated OS pipe. All child processes spawned by
// that executable inherit the same controlling TTY and share a single 1Password Touch ID session.
func RunCommandInSharedPTY(bin string, args []string, env []string) (stdout []byte, ptyLog string, err error) {
	return RunCommandInSharedPTYWithGuard(bin, args, env, nil)
}

// RunCommandInSharedPTYWithGuard is like RunCommandInSharedPTY, with an optional live
// output guard invoked as bytes arrive on the PTY master (e.g. direct /dev/tty writes).
// If guard returns (reason, true), the PTY process group is terminated immediately and
// reason is returned as ptyLog and err instead of hanging until a timeout.
func RunCommandInSharedPTYWithGuard(
	bin string,
	args []string,
	env []string,
	guard func(ptyOutput string) (string, bool),
) (stdout []byte, ptyLog string, err error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("open /dev/ptmx: %w", err)
	}
	defer master.Close()

	if err := ioctl(master.Fd(), syscall.TIOCPTYGRANT, 0); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYGRANT: %w", err)
	}
	if err := ioctl(master.Fd(), syscall.TIOCPTYUNLK, 0); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYUNLK: %w", err)
	}
	var nameBuf [128]byte
	if err := ioctl(master.Fd(), syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); err != nil {
		return nil, "", fmt.Errorf("TIOCPTYGNAME: %w", err)
	}
	n := bytes.IndexByte(nameBuf[:], 0)
	if n < 0 {
		n = len(nameBuf)
	}
	slaveName := string(nameBuf[:n])

	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("open slave %s: %w", slaveName, err)
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		_ = slave.Close()
		return nil, "", fmt.Errorf("create stdout pipe: %w", err)
	}

	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = pw
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, "", fmt.Errorf("start pty command: %w", err)
	}
	_ = slave.Close()
	_ = pw.Close()

	// Forward termination signals to the child PTY session's entire process group so
	// canceling preauth immediately terminates both the worker and any child `op`.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	stopSig := make(chan struct{})
	childPID := cmd.Process.Pid
	go func() {
		for {
			select {
			case sig := <-sigCh:
				if s, ok := sig.(syscall.Signal); ok {
					_ = syscall.Kill(-childPID, s)
				}
			case <-stopSig:
				return
			}
		}
	}()

	var outBuf bytes.Buffer
	var logBuf bytes.Buffer
	var guardMu sync.Mutex
	var guardReason string
	doneOut := make(chan struct{})
	doneLog := make(chan struct{})

	go func() {
		_, _ = io.Copy(&outBuf, pr)
		_ = pr.Close()
		close(doneOut)
	}()
	go func() {
		defer close(doneLog)
		if guard == nil {
			_, _ = io.Copy(&logBuf, master)
			return
		}
		tmp := make([]byte, 4096)
		triggered := false
		for {
			nr, rerr := master.Read(tmp)
			if nr > 0 {
				logBuf.Write(tmp[:nr])
				if !triggered {
					if reason, matched := guard(logBuf.String()); matched {
						triggered = true
						guardMu.Lock()
						guardReason = reason
						guardMu.Unlock()
						_ = syscall.Kill(-childPID, syscall.SIGTERM)
						go func() {
							t := time.NewTimer(500 * time.Millisecond)
							defer t.Stop()
							select {
							case <-t.C:
								_ = syscall.Kill(-childPID, syscall.SIGKILL)
							case <-stopSig:
							}
						}()
					}
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	close(stopSig)
	signal.Stop(sigCh)

	guardMu.Lock()
	reason := guardReason
	guardMu.Unlock()
	if reason != "" {
		// Ensure no grandchild (e.g. `op`) outlives the worker and keeps the PTY slave open.
		_ = syscall.Kill(-childPID, syscall.SIGKILL)
	}

	_ = master.Close()
	<-doneOut
	<-doneLog

	if reason != "" {
		return outBuf.Bytes(), reason, fmt.Errorf("%s", reason)
	}
	return outBuf.Bytes(), logBuf.String(), waitErr
}

func ioctl(fd, req, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	if errno != 0 {
		return errno
	}
	return nil
}
