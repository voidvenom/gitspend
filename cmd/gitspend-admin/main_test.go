package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func isolateAdminEnv(t *testing.T) {
	t.Helper()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITSPEND_ADMIN_TOKEN", "")
	t.Setenv("GITSPEND_ADMIN_URL", "")
	t.Setenv("GITSPEND_SSH_HOST", "")
	t.Setenv("GITSPEND_SSH_KEY", "")
	t.Setenv("GITSPEND_SSH_REMOTE_PORT", "")
}

func TestVersionFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"--version"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0 for --version, got %d (%s)", code, errOut.String())
	}

	if !strings.Contains(out.String(), "gitspend-admin") {
		t.Fatalf("expected gitspend-admin in version output, got %q", out.String())
	}
}

func TestMissingConfigReturnsError(t *testing.T) {
	isolateAdminEnv(t)

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"--no-open"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("expected exit 1 on missing token/target, got %d", code)
	}

	if !strings.Contains(errOut.String(), "admin_token") {
		t.Fatalf("expected admin_token error, got %q", errOut.String())
	}
}

func TestDirectModeStartupAndGracefulShutdown(t *testing.T) {
	isolateAdminEnv(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"active_licenses":1}`))
	}))
	defer upstream.Close()

	t.Setenv("GITSPEND_ADMIN_TOKEN", "test-operator-token-with-at-least-32-chars")
	t.Setenv("GITSPEND_ADMIN_URL", upstream.URL)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out, errOut syncBuffer
	done := make(chan int, 1)

	go func() {
		done <- run(ctx, []string{"--port", "0", "--no-open"}, &out, &errOut)
	}()

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for !strings.Contains(out.String(), "gitspend-admin listening on http://127.0.0.1:") {
		select {
		case code := <-done:
			t.Fatalf("run exited early with code %d: out=%q err=%q", code, out.String(), errOut.String())
		case <-deadline.C:
			cancel()
			t.Fatalf("timed out waiting for listening banner; out=%q err=%q", out.String(), errOut.String())
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("expected clean exit 0, got %d (%s)", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gitspend-admin did not shut down cleanly")
	}
}
