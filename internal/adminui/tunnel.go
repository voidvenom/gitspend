package adminui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	tunnelReadyTimeout = 10 * time.Second
	tunnelDialTimeout  = 200 * time.Millisecond
	tunnelPollInterval = 75 * time.Millisecond
	maxStderrCapture   = 2048
)

// Tunnel manages an ssh -L forward (Unix socket on POSIX, loopback TCP on Windows) to the remote admin API.
type Tunnel struct {
	localAddr  string
	socketDir  string
	socketPath string
	cancel     context.CancelFunc
	cmd        *exec.Cmd
	waitCh     chan error
	stderr     *limitedBuffer
	mu         sync.Mutex
	closed     bool
	exited     atomic.Bool
}

// StartTunnel creates an isolated SSH -L forward and waits until it is ready while ssh remains alive.
func StartTunnel(ctx context.Context, cfg Config) (*Tunnel, error) {
	if err := validateSafeSSHArg(cfg.SSHHost, "ssh_host"); err != nil {
		return nil, err
	}

	if cfg.SSHKey != "" {
		if err := validateSafeSSHArg(cfg.SSHKey, "ssh_key"); err != nil {
			return nil, err
		}
	}

	if cfg.SSHRemotePort < 1 || cfg.SSHRemotePort > 65535 {
		return nil, fmt.Errorf("invalid ssh_remote_port %d", cfg.SSHRemotePort)
	}

	if ctx == nil {
		ctx = context.Background()
	}

	var (
		localAddr  string
		socketDir  string
		socketPath string
		args       []string
	)

	if runtime.GOOS != "windows" {
		dir, sock, err := createPrivateSocketPath()
		if err != nil {
			return nil, err
		}

		socketDir = dir
		socketPath = sock
		forward := fmt.Sprintf("%s:127.0.0.1:%d", sock, cfg.SSHRemotePort)
		args = buildSSHArgsForForward(forward, cfg)
	} else {
		localPort, err := allocFreeLocalPort(ctx)
		if err != nil {
			return nil, err
		}

		localAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
		args = buildSSHArgs(localPort, cfg)
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	//nolint:gosec // G204: ssh executable and operator-configured arguments are validated against flag injection and executed directly without a shell.
	cmd := exec.CommandContext(cmdCtx, "ssh", args...)
	stderrBuf := &limitedBuffer{limit: maxStderrCapture}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		cancel()
		if socketDir != "" {
			_ = os.RemoveAll(socketDir)
		}

		return nil, fmt.Errorf("start ssh tunnel: %w", err)
	}

	t := &Tunnel{
		localAddr:  localAddr,
		socketDir:  socketDir,
		socketPath: socketPath,
		cancel:     cancel,
		cmd:        cmd,
		waitCh:     make(chan error, 1),
		stderr:     stderrBuf,
	}

	go func() {
		err := cmd.Wait()
		t.exited.Store(true)
		t.waitCh <- err
	}()

	if err := t.waitUntilReady(ctx); err != nil {
		_ = t.Close()
		return nil, err
	}

	return t, nil
}

func createPrivateSocketPath() (string, string, error) {
	dir, err := os.MkdirTemp("", "gs-*")
	if err != nil {
		return "", "", fmt.Errorf("create ssh socket directory: %w", err)
	}

	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		_ = os.RemoveAll(dir)
		return "", "", fmt.Errorf("unexpected ssh socket directory permissions on %s", dir)
	}

	return dir, filepath.Join(dir, "a.sock"), nil
}

func buildSSHArgs(localPort int, cfg Config) []string {
	forward := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, cfg.SSHRemotePort)
	return buildSSHArgsForForward(forward, cfg)
}

func buildSSHArgsForForward(forward string, cfg Config) []string {
	args := make([]string, 0, 16)
	if cfg.SSHKey != "" {
		args = append(args, "-i", cfg.SSHKey)
	}

	args = append(args,
		"-N",
		"-o", "BatchMode=yes",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-L", forward,
		"--",
		cfg.SSHHost,
	)

	return args
}

func allocFreeLocalPort(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate local port: %w", err)
	}

	defer func() {
		_ = ln.Close()
	}()

	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address type")
	}

	return addr.Port, nil
}

func (t *Tunnel) waitUntilReady(ctx context.Context) error {
	deadline := time.NewTimer(tunnelReadyTimeout)
	defer deadline.Stop()

	ticker := time.NewTicker(tunnelPollInterval)
	defer ticker.Stop()

	dialer := net.Dialer{Timeout: tunnelDialTimeout}
	network, targetAddr := t.dialTarget()

	for {
		if err := t.checkEarlyExit(); err != nil {
			return err
		}

		conn, err := dialer.DialContext(ctx, network, targetAddr)
		if err == nil {
			_ = conn.Close()
			if exitErr := t.checkEarlyExit(); exitErr != nil {
				return exitErr
			}

			return nil
		}

		select {
		case waitErr := <-t.waitCh:
			return t.prematureExitError(waitErr)
		case <-deadline.C:
			return fmt.Errorf("timed out after %s waiting for ssh tunnel on %s (%s)",
				tunnelReadyTimeout, targetAddr, strings.TrimSpace(t.stderr.String()))
		case <-ctx.Done():
			return fmt.Errorf("canceled waiting for ssh tunnel: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (t *Tunnel) dialTarget() (string, string) {
	if t.socketPath != "" {
		return "unix", t.socketPath
	}

	return "tcp", t.localAddr
}

func (t *Tunnel) checkEarlyExit() error {
	select {
	case waitErr := <-t.waitCh:
		return t.prematureExitError(waitErr)
	default:
		if t.exited.Load() {
			return errors.New("ssh tunnel exited prematurely")
		}

		return nil
	}
}

func (t *Tunnel) prematureExitError(waitErr error) error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()

	snippet := strings.TrimSpace(t.stderr.String())
	if snippet != "" {
		return fmt.Errorf("ssh tunnel exited prematurely (%w): %s", waitErr, snippet)
	}

	return fmt.Errorf("ssh tunnel exited prematurely: %w", waitErr)
}

// LocalBaseURL returns the local URL backed by the SSH tunnel.
func (t *Tunnel) LocalBaseURL() string {
	if t != nil && t.socketPath != "" {
		return "http://127.0.0.1"
	}

	return "http://" + t.localAddr
}

// UnixSocketPath returns the private local Unix socket path when Unix-socket forwarding is active.
func (t *Tunnel) UnixSocketPath() string {
	if t == nil {
		return ""
	}

	return t.socketPath
}

// Alive reports whether the underlying SSH child process has not exited.
func (t *Tunnel) Alive() bool {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()

	return !closed && !t.exited.Load()
}

// Close terminates the SSH tunnel child process cleanly and removes any private socket directory.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	if t.closed {
		sockDir := t.socketDir
		t.mu.Unlock()
		if sockDir != "" {
			_ = os.RemoveAll(sockDir)
		}

		return nil
	}

	t.closed = true
	sockDir := t.socketDir
	t.mu.Unlock()

	if sockDir != "" {
		defer func() {
			_ = os.RemoveAll(sockDir)
		}()
	}

	t.cancel()

	select {
	case err := <-t.waitCh:
		return err
	case <-time.After(2 * time.Second):
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}

		return <-t.waitCh
	}
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}

	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}
