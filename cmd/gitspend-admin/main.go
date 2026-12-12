// Command gitspend-admin runs the localhost-only operator dashboard for gitspend-api.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/voidvenom/gitspend/internal/adminui"
)

var (
	// Version is overridden at build time via -ldflags.
	Version = "dev"
	// Commit is overridden at build time via -ldflags.
	Commit = "none"
	// Date is overridden at build time via -ldflags.
	Date = "unknown"
)

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("gitspend-admin", flag.ContinueOnError)
	fs.SetOutput(errOut)

	var (
		configPath string
		adminURL   string
		sshHost    string
		sshKey     string
		remotePort int
		port       int
		noOpen     bool
		showVer    bool
	)

	fs.StringVar(&configPath, "config", "", "Path to admin.json config file (default ~/.config/gitspend/admin.json)")
	fs.StringVar(&adminURL, "admin-url", "", "Direct upstream admin URL (https:// for remote, http:// for loopback only; overrides SSH tunnel)")
	fs.StringVar(&sshHost, "ssh-host", "", "SSH host for -L tunnel (e.g. user@api-host)")
	fs.StringVar(&sshKey, "ssh-key", "", "Path to SSH private key")
	fs.IntVar(&remotePort, "remote-port", 8781, "Remote localhost admin API port")
	fs.IntVar(&port, "port", 8787, "Localhost HTTP port to listen on")
	fs.BoolVar(&noOpen, "no-open", false, "Do not automatically open the dashboard in a browser")
	fs.BoolVar(&showVer, "version", false, "Print version metadata and exit")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if showVer {
		_, _ = fmt.Fprintf(out, "gitspend-admin %s (commit %s, built %s)\n", Version, Commit, Date)
		return 0
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	cfg, err := adminui.LoadConfig(adminui.CLIOverrides{
		ConfigPath:    configPath,
		AdminURL:      adminURL,
		SSHHost:       sshHost,
		SSHKey:        sshKey,
		SSHRemotePort: remotePort,
		Port:          port,
		PortSet:       setFlags["port"],
		RemotePortSet: setFlags["remote-port"],
		NoOpen:        noOpen,
		NoOpenSet:     setFlags["no-open"],
	})
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}

	upstreamURL := cfg.AdminURL
	mode := "direct"
	var tunnel *adminui.Tunnel

	if upstreamURL == "" {
		t, err := adminui.StartTunnel(ctx, cfg)
		if err != nil {
			_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}

		tunnel = t
		upstreamURL = t.LocalBaseURL()
		mode = "ssh_tunnel"

		defer func() {
			_ = t.Close()
		}()
	}

	srv, err := adminui.NewServer(upstreamURL, cfg.AdminToken, mode, tunnel)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}

	err = srv.Serve(ctx, cfg.Port, func(actualPort int) {
		listenURL := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(actualPort))
		_, _ = fmt.Fprintf(out, "gitspend-admin listening on %s (press Ctrl+C to stop)\n", listenURL)

		if !cfg.NoOpen {
			launchBrowser(ctx, listenURL)
		}
	})
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}

	return 0
}

func launchBrowser(ctx context.Context, rawURL string) {
	if !strings.HasPrefix(rawURL, "http://127.0.0.1:") {
		return
	}

	var bin string
	var args []string

	switch runtime.GOOS {
	case "darwin":
		bin = "open"
		args = []string{rawURL}
	case "windows":
		bin = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", rawURL}
	default:
		bin = "xdg-open"
		args = []string{rawURL}
	}

	//nolint:gosec // G204: rawURL is strictly constructed as http://127.0.0.1:<port> and passed without shell interpolation.
	cmd := exec.CommandContext(ctx, bin, args...)
	if err := cmd.Start(); err == nil {
		go func() {
			_ = cmd.Wait()
		}()
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()

	if code != 0 {
		os.Exit(code)
	}
}
