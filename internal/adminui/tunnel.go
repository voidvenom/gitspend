package adminui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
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

// Tunnel manages an ssh -L localhost port forward to the remote admin API listener.
type Tunnel struct {
	localAddr string
	cancel    context.CancelFunc
	cmd       *exec.Cmd
	waitCh    chan error
	stderr    *limitedBuffer
	mu        sync.Mutex
	closed    bool
	exited    atomic.Bool
}

// StartTunnel allocates a free local 127.0.0.1 port, launches ssh -L, and waits until it accepts TCP connections.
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

	localPort, err := allocFreeLocalPort(ctx)
	if err != nil {
		return nil, err
	}

	localAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	args := buildSSHArgs(localPort, cfg)

	if ctx == nil {
		ctx = context.Background()
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	//nolint:gosec // G204: ssh executable and operator-configured arguments are validated against flag injection and executed directly without a shell.
	cmd := exec.CommandContext(cmdCtx, "ssh", args...)
	stderrBuf := &limitedBuffer{limit: maxStderrCapture}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start ssh tunnel: %w", err)
	}

	t := &Tunnel{
		localAddr: localAddr,
		cancel:    cancel,
		cmd:       cmd,
		waitCh:    make(chan error, 1),
		stderr:    stderrBuf,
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

func buildSSHArgs(localPort int, cfg Config) []string {
	args := make([]string, 0, 16)
	if cfg.SSHKey != "" {
		args = append(args, "-i", cfg.SSHKey)
	}

	forward := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, cfg.SSHRemotePort)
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

	for {
		conn, err := dialer.DialContext(ctx, "tcp", t.localAddr)
		if err == nil {
			_ = conn.Close()
			return nil
		}

		select {
		case waitErr := <-t.waitCh:
			t.mu.Lock()
			t.closed = true
			t.mu.Unlock()

			snippet := strings.TrimSpace(t.stderr.String())
			if snippet != "" {
				return fmt.Errorf("ssh tunnel exited prematurely (%w): %s", waitErr, snippet)
			}

			return fmt.Errorf("ssh tunnel exited prematurely: %w", waitErr)
		case <-deadline.C:
			return fmt.Errorf("timed out after %s waiting for ssh tunnel on %s (%s)",
				tunnelReadyTimeout, t.localAddr, strings.TrimSpace(t.stderr.String()))
		case <-ctx.Done():
			return fmt.Errorf("canceled waiting for ssh tunnel: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// LocalBaseURL returns the local http://127.0.0.1:<port> URL backed by the SSH tunnel.
func (t *Tunnel) LocalBaseURL() string {
	return "http://" + t.localAddr
}

// Alive reports whether the underlying SSH child process has not exited.
func (t *Tunnel) Alive() bool {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()

	return !closed && !t.exited.Load()
}

// Close terminates the SSH tunnel child process cleanly.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}

	t.closed = true
	t.mu.Unlock()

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
