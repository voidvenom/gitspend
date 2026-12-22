//go:build linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/voidvenom/gitspend/internal/license"
)

const (
	linuxTIOCGPTN   = 0x80045430
	linuxTIOCSPTLCK = 0x40045431
)

type syncPromptWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	readyCh chan struct{}
	once    sync.Once
}

func newSyncPromptWriter() *syncPromptWriter {
	return &syncPromptWriter{readyCh: make(chan struct{})}
}

func (w *syncPromptWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	hasPrompt := bytes.Contains(w.buf.Bytes(), []byte("License key: "))
	w.mu.Unlock()

	if hasPrompt {
		w.once.Do(func() { close(w.readyCh) })
	}

	return n, err
}

func (w *syncPromptWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.buf.String()
}

func openLinuxPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()

	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("unable to open /dev/ptmx: %v", err)
	}

	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), linuxTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = master.Close()
		t.Fatalf("TIOCSPTLCK failed: %v", errno)
	}

	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), linuxTIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		_ = master.Close()
		t.Fatalf("TIOCGPTN failed: %v", errno)
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", ptn)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		t.Fatalf("open %s: %v", slavePath, err)
	}

	// Ensure canonical mode + ECHO are explicitly enabled before testing.
	var termios syscall.Termios
	if errno := ioctlTermios(slave.Fd(), syscall.TCGETS, &termios); errno != 0 {
		_ = slave.Close()
		_ = master.Close()
		t.Fatalf("TCGETS slave: %v", errno)
	}

	termios.Lflag |= syscall.ECHO | syscall.ICANON | syscall.ISIG
	if errno := ioctlTermios(slave.Fd(), syscall.TCSETS, &termios); errno != 0 {
		_ = slave.Close()
		_ = master.Close()
		t.Fatalf("TCSETS slave: %v", errno)
	}

	t.Cleanup(func() {
		_ = master.Close()
		_ = slave.Close()
	})

	return master, slave
}

func slaveEchoEnabled(t *testing.T, slave *os.File) bool {
	t.Helper()

	var termios syscall.Termios
	if errno := ioctlTermios(slave.Fd(), syscall.TCGETS, &termios); errno != 0 {
		t.Fatalf("TCGETS slave: %v", errno)
	}

	return termios.Lflag&syscall.ECHO != 0
}

func TestLinuxPTYEchoOffAndRestore(t *testing.T) {
	t.Run("normal read hides typed key and restores ECHO", func(t *testing.T) {
		master, slave := openLinuxPTY(t)

		if !isTerminalFile(slave) {
			t.Fatal("expected Linux PTY slave to be detected as terminal")
		}

		if !slaveEchoEnabled(t, slave) {
			t.Fatal("precondition: expected ECHO enabled on PTY slave")
		}

		pw := newSyncPromptWriter()
		type result struct {
			key string
			err error
		}
		done := make(chan result, 1)

		go func() {
			key, err := readInteractiveKey(t.Context(), slave, pw)
			done <- result{key: key, err: err}
		}()

		select {
		case <-pw.readyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for interactive prompt")
		}

		if slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO to be OFF while prompting on PTY")
		}

		const secretKey = "GSP-PRO-LINUX-PTY-SECRET"
		if _, err := master.Write([]byte(secretKey + "\n")); err != nil {
			t.Fatalf("write to PTY master: %v", err)
		}

		var res result
		select {
		case res = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for readInteractiveKey")
		}

		if res.err != nil || res.key != secretKey {
			t.Fatalf("readInteractiveKey = (%q, %v), want (%q, nil)", res.key, res.err, secretKey)
		}

		if !slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO to be restored after normal read")
		}

		masterFD := int(master.Fd())
		if err := syscall.SetNonblock(masterFD, true); err == nil {
			var echoed [256]byte
			n, _ := syscall.Read(masterFD, echoed[:])
			if n > 0 && strings.Contains(string(echoed[:n]), secretKey) {
				t.Fatalf("PTY master received echoed secret key: %q", string(echoed[:n]))
			}
		}

		if out := pw.String(); !strings.Contains(out, "License key: \n") || strings.Contains(out, secretKey) {
			t.Fatalf("unexpected stderr prompt output: %q", out)
		}
	})

	t.Run("EOF restores ECHO cleanly", func(t *testing.T) {
		master, slave := openLinuxPTY(t)
		pw := newSyncPromptWriter()
		done := make(chan error, 1)

		go func() {
			_, err := readInteractiveKey(t.Context(), slave, pw)
			done <- err
		}()

		select {
		case <-pw.readyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for prompt (EOF test)")
		}

		if slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO OFF during EOF test")
		}

		// Send Ctrl+D (canonical EOF) on empty line.
		if _, err := master.Write([]byte{0x04}); err != nil {
			t.Fatalf("write EOF to PTY master: %v", err)
		}

		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected error on EOF")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for EOF return")
		}

		if !slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO restored after EOF")
		}
	})

	t.Run("context cancel restores ECHO immediately", func(t *testing.T) {
		master, slave := openLinuxPTY(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		pw := newSyncPromptWriter()
		readerDone := make(chan struct{})
		done := make(chan error, 1)

		go func() {
			_, err := readInteractiveKeyWith(ctx, slave, pw, disableTerminalEcho, readerDone)
			done <- err
		}()

		select {
		case <-pw.readyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for prompt (cancel test)")
		}

		if slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO OFF during cancel test")
		}

		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for cancel return")
		}

		if !slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO restored immediately after context cancel")
		}

		// Closing master unblocks the reader goroutine cleanly without leaking.
		_ = master.Close()
		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for cancel reader goroutine exit")
		}
	})

	t.Run("real PTY restore failure returns secret-free error and finishes reader goroutine", func(t *testing.T) {
		master, slave := openLinuxPTY(t)
		pw := newSyncPromptWriter()
		readerDone := make(chan struct{})
		errSimulatedRestore := errors.New("simulated linux termios restore error")

		disableThenFailRestore := func(f *os.File) (func() error, error) {
			realRestore, err := disableTerminalEcho(f)
			if err != nil {
				return nil, err
			}

			t.Cleanup(func() {
				_ = realRestore()
			})

			return func() error {
				return errSimulatedRestore
			}, nil
		}

		type result struct {
			key string
			err error
		}
		done := make(chan result, 1)

		go func() {
			key, err := readInteractiveKeyWith(t.Context(), slave, pw, disableThenFailRestore, readerDone)
			done <- result{key: key, err: err}
		}()

		select {
		case <-pw.readyCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for prompt (restore failure test)")
		}

		if slaveEchoEnabled(t, slave) {
			t.Fatal("expected ECHO OFF while prompting on PTY")
		}

		const secretKey = "GSP-PRO-LINUX-RESTORE-FAIL"
		if _, err := master.Write([]byte(secretKey + "\n")); err != nil {
			t.Fatalf("write to PTY master: %v", err)
		}

		var res result
		select {
		case res = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for readInteractiveKeyWith return")
		}

		if res.key != "" || !errors.Is(res.err, errSimulatedRestore) {
			t.Fatalf("readInteractiveKeyWith = (%q, %v), want empty key and errSimulatedRestore", res.key, res.err)
		}

		if strings.Contains(res.err.Error(), secretKey) || strings.Contains(pw.String(), secretKey) {
			t.Fatalf("secret key leaked in restore failure error or stderr")
		}

		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reader goroutine after restore failure")
		}
	})
}

func TestLinuxPTYSIGINTHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_TTY_SIGINT_HELPER") != "1" {
		return
	}

	if err := runLinuxPTYSIGINTHelper(t.Context()); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "helper error: %v\n", err)
		os.Exit(1)
	}

	os.Exit(0)
}

func runLinuxPTYSIGINTHelper(ctx context.Context) error {
	deps := defaultDeps()
	deps.licenseOpts = license.Options{
		ConfigPath:  os.Getenv("GITSPEND_TEST_LICENSE_PATH"),
		DisableEnv:  true,
		DisableFile: true,
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := newRootCmd(deps)
	cmd.SetIn(os.Stdin)
	cmd.SetOut(os.Stdout)
	cmd.SetErr(os.Stderr)
	cmd.SetArgs([]string{"license", "activate", "--api", os.Getenv("GITSPEND_TEST_API_URL")})

	return cmd.ExecuteContext(sigCtx)
}

func TestLinuxPTYSIGINTChildProcess(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	master, slave := openLinuxPTY(t)
	tmpDir := t.TempDir()
	licPath := filepath.Join(tmpDir, "license.json")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestLinuxPTYSIGINTHelperProcess$")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"TERM=dumb",
		"HOME=" + tmpDir,
		"XDG_CONFIG_HOME=" + tmpDir,
		"GO_WANT_TTY_SIGINT_HELPER=1",
		"GITSPEND_TEST_API_URL=" + srv.URL,
		"GITSPEND_TEST_LICENSE_PATH=" + licPath,
		"GITSPEND_ACTIVATION_KEY=",
	}

	var (
		outMu      sync.Mutex
		ptyOut     strings.Builder
		promptOnce sync.Once
	)
	promptReady := make(chan struct{})
	masterDone := make(chan struct{})

	go func() {
		defer close(masterDone)

		buf := make([]byte, 1024)
		for {
			n, rErr := master.Read(buf)
			if n > 0 {
				outMu.Lock()
				ptyOut.Write(buf[:n])
				hasPrompt := strings.Contains(ptyOut.String(), "License key: ")
				outMu.Unlock()
				if hasPrompt {
					promptOnce.Do(func() { close(promptReady) })
				}
			}

			if rErr != nil {
				if errors.Is(rErr, io.EOF) || errors.Is(rErr, syscall.EIO) || errors.Is(rErr, os.ErrClosed) {
					return
				}

				return
			}
		}
	}()

	if err := cmd.Start(); err != nil {
		t.Fatalf("start child PTY helper: %v", err)
	}

	var waitErr error
	waitDone := make(chan struct{})
	waited := false

	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()

	t.Cleanup(func() {
		if !waited && cmd.Process != nil {
			_ = cmd.Process.Kill()
			<-waitDone
		}

		_ = slave.Close()
		_ = master.Close()
		<-masterDone
	})

	select {
	case <-promptReady:
	case <-time.After(5 * time.Second):
		outMu.Lock()
		seen := ptyOut.String()
		outMu.Unlock()
		t.Fatalf("timed out waiting for interactive prompt from child PTY helper; output=%q", seen)
	}

	if slaveEchoEnabled(t, slave) {
		t.Fatal("expected ECHO OFF while child waits at interactive key prompt")
	}

	const partialSecret = "GSP-PRO-PARTIAL-SIGINT-SECRET"
	if _, err := master.Write([]byte(partialSecret)); err != nil {
		t.Fatalf("write partial key to PTY master: %v", err)
	}

	// Let kernel canonical line discipline buffer partial input while ECHO is OFF before Ctrl+C.
	time.Sleep(25 * time.Millisecond)

	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatalf("write Ctrl+C (0x03) to PTY master: %v", err)
	}

	select {
	case <-waitDone:
		waited = true
		if waitErr == nil {
			t.Fatal("expected non-zero exit when child receives SIGINT at license prompt")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for child exit after SIGINT")
	}

	if !slaveEchoEnabled(t, slave) {
		t.Fatal("expected ECHO restored on PTY slave after SIGINT")
	}

	// Close slave fd now so Linux PTY master reader observes EIO/EOF and terminates cleanly.
	_ = slave.Close()
	select {
	case <-masterDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out draining PTY master reader after slave close")
	}

	outMu.Lock()
	capturedOut := ptyOut.String()
	outMu.Unlock()

	if strings.Contains(capturedOut, partialSecret) {
		t.Fatalf("partial secret key leaked into PTY output after SIGINT: %q", capturedOut)
	}

	if reqCount.Load() != 0 {
		t.Fatalf("expected 0 activation API requests after SIGINT, got %d", reqCount.Load())
	}

	if _, statErr := os.Stat(licPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("license file %s must not exist after SIGINT (statErr=%v)", licPath, statErr)
	}
}
