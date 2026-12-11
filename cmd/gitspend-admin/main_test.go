package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
	t.Setenv("GITSPEND_ADMIN_TOKEN", "")
	t.Setenv("GITSPEND_ADMIN_URL", "")
	t.Setenv("GITSPEND_SSH_HOST", "")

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
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"active_licenses":1}`))
	}))
	defer upstream.Close()

	t.Setenv("GITSPEND_ADMIN_TOKEN", "test-operator-token-with-at-least-32-chars")
	t.Setenv("GITSPEND_ADMIN_URL", upstream.URL)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out, errOut bytes.Buffer
	done := make(chan int, 1)

	go func() {
		done <- run(ctx, []string{"--port", "0", "--no-open"}, &out, &errOut)
	}()

	time.Sleep(80 * time.Millisecond)
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("expected clean exit 0, got %d (%s)", code, errOut.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gitspend-admin did not shut down cleanly")
	}

	if !strings.Contains(out.String(), "gitspend-admin listening on http://127.0.0.1:") {
		t.Fatalf("expected listening banner, got %q", out.String())
	}
}
