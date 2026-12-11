// Command gitspend-api runs the pure-Go license activation, Polar webhook, waitlist, and private admin API server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/voidvenom/gitspend/internal/apiserver"
)

var (
	// Version is the semantic version injected via ldflags at build time.
	Version = "0.1.0-dev"
	// Commit is the git commit SHA injected via ldflags at build time.
	Commit = "none"
	// Date is the UTC build timestamp injected via ldflags at build time.
	Date = "unknown"
)

func main() {
	os.Exit(mainCode())
}

func mainCode() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := apiserver.LoadConfigFromEnv(Version, Commit)

	if err := run(ctx, os.Args[1:], cfg, os.Stdout, logger); err != nil {
		logger.Error("gitspend-api exited with error", slog.String("err", err.Error()))
		return 1
	}

	return 0
}

func run(ctx context.Context, args []string, cfg apiserver.Config, stdout io.Writer, logger *slog.Logger) error {
	fs := flag.NewFlagSet("gitspend-api", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	showVersion := fs.Bool("version", false, "Print version metadata and exit")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "gitspend-api %s (commit %s, built %s)\n", Version, Commit, Date)
		return nil
	}

	if err := cfg.Validate(); err != nil {
		return err
	}

	store, err := apiserver.OpenStore(ctx, cfg.DBPath)
	if err != nil {
		return err
	}

	defer func() { _ = store.Close() }()

	srv, err := apiserver.NewServer(cfg, store, logger)
	if err != nil {
		return err
	}

	return serveDualListeners(ctx, cfg.PublicAddr, cfg.AdminAddr, srv, logger)
}

func serveDualListeners(ctx context.Context, publicAddr, adminAddr string, srv *apiserver.Server, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	var lc net.ListenConfig

	pubLn, err := lc.Listen(ctx, "tcp", publicAddr)
	if err != nil {
		return fmt.Errorf("listen public %s: %w", publicAddr, err)
	}

	admLn, err := lc.Listen(ctx, "tcp", adminAddr)
	if err != nil {
		_ = pubLn.Close()
		return fmt.Errorf("listen admin %s: %w", adminAddr, err)
	}

	pubSrv := newHTTPServer(publicAddr, srv.PublicHandler())
	admSrv := newHTTPServer(adminAddr, srv.AdminHandler())

	logger.Info("gitspend-api listening",
		slog.String("public_addr", pubLn.Addr().String()),
		slog.String("admin_addr", admLn.Addr().String()),
		slog.String("version", Version),
	)

	errCh := make(chan error, 2)

	var wg sync.WaitGroup
	wg.Go(func() {
		if serveErr := pubSrv.Serve(pubLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("public server: %w", serveErr)
		}
	})

	wg.Go(func() {
		if serveErr := admSrv.Serve(admLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("admin server: %w", serveErr)
		}
	})

	var runtimeErr error

	select {
	case <-ctx.Done():
	case runtimeErr = <-errCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_ = pubSrv.Shutdown(shutdownCtx)
	_ = admSrv.Shutdown(shutdownCtx)

	wg.Wait()

	return runtimeErr
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}
