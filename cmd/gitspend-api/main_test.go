package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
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

	// Clean dual-listener startup and immediate graceful cancellation.
	validCfg := apiserver.Config{
		PublicAddr:     "127.0.0.1:0",
		AdminAddr:      "127.0.0.1:0",
		DBPath:         filepath.Join(t.TempDir(), "api.db"),
		Ed25519SeedB64: base64.StdEncoding.EncodeToString(priv.Seed()),
		AdminToken:     "0123456789abcdef0123456789abcdef",
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	if err := run(ctx, nil, validCfg, &out, nil); err != nil {
		t.Fatalf("run dual listeners graceful shutdown failed: %v", err)
	}
}
