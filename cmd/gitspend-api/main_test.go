package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/apiserver"
)

func TestRunVersionAndConfigValidation(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := run(t.Context(), []string{"--version"}, apiserver.Config{}, &out, nil); err != nil {
		t.Fatalf("--version failed: %v", err)
	}

	if !strings.Contains(out.String(), "gitspend-api") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	// Short admin token rejected before binding ports.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	weakCfg := apiserver.Config{
		Ed25519SeedB64: base64.StdEncoding.EncodeToString(priv.Seed()),
		AdminToken:     "too-short",
		DBPath:         filepath.Join(t.TempDir(), "db.sqlite"),
	}
	if err := run(t.Context(), nil, weakCfg, &out, nil); !errors.Is(err, apiserver.ErrWeakAdminToken) {
		t.Fatalf("expected ErrWeakAdminToken, got %v", err)
	}

	// Clean dual-listener startup and deterministic graceful cancellation.
	validCfg := apiserver.Config{
		PublicAddr:     "127.0.0.1:0",
		AdminAddr:      "127.0.0.1:0",
		DBPath:         filepath.Join(t.TempDir(), "api.db"),
		Ed25519SeedB64: base64.StdEncoding.EncodeToString(priv.Seed()),
		AdminToken:     "0123456789abcdef0123456789abcdef",
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	ready := make(chan struct{})
	logger := slog.New(&notifyHandler{
		inner:  slog.DiscardHandler,
		target: "gitspend-api listening",
		ready:  ready,
	})

	errCh := make(chan error, 1)

	go func() {
		errCh <- run(ctx, nil, validCfg, io.Discard, logger)
	}()

	var timedOut bool

	select {
	case <-ready:
	case err := <-errCh:
		t.Fatalf("run exited before listening: %v", err)
	case <-ctx.Done():
		timedOut = true
	}

	cancel()

	if err := <-errCh; timedOut {
		t.Fatalf("timed out waiting for gitspend-api listening (run err: %v)", err)
	} else if err != nil {
		t.Fatalf("run dual listeners graceful shutdown failed: %v", err)
	}
}

type notifyHandler struct {
	inner  slog.Handler
	target string
	once   sync.Once
	ready  chan struct{}
}

func (h *notifyHandler) Enabled(context.Context, slog.Level) bool {
	return true
}

func (h *notifyHandler) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Message == h.target {
		h.once.Do(func() {
			close(h.ready)
		})
	}

	return h.inner.Handle(ctx, rec)
}

func (h *notifyHandler) WithAttrs([]slog.Attr) slog.Handler {
	return h
}

func (h *notifyHandler) WithGroup(string) slog.Handler {
	return h
}
