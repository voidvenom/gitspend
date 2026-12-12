package adminui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigPrecedenceAndValidation(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "admin.json")

	rawCfg := `{
		"admin_url": "http://127.0.0.1:9001",
		"admin_token": "file-token-abcdefghijklmnopqrstuvwxyz",
		"ssh_host": "ops@example.invalid",
		"ssh_key": "/tmp/id_test",
		"ssh_remote_port": 8799,
		"port": 8801
	}`
	if err := os.WriteFile(cfgPath, []byte(rawCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GITSPEND_ADMIN_URL", "http://127.0.0.1:9002")
	t.Setenv("GITSPEND_ADMIN_TOKEN", "env-token-abcdefghijklmnopqrstuvwxyz")
	t.Setenv("GITSPEND_SSH_HOST", "")
	t.Setenv("GITSPEND_SSH_KEY", "")
	t.Setenv("GITSPEND_SSH_REMOTE_PORT", "8899")

	cfg, err := LoadConfig(CLIOverrides{
		ConfigPath: cfgPath,
		Port:       8910,
		PortSet:    true,
		NoOpen:     true,
		NoOpenSet:  true,
	})
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.AdminURL != "http://127.0.0.1:9002" {
		t.Fatalf("expected env AdminURL override, got %q", cfg.AdminURL)
	}

	if cfg.AdminToken != "env-token-abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("expected env AdminToken override, got %q", cfg.AdminToken)
	}

	if cfg.SSHRemotePort != 8899 {
		t.Fatalf("expected env SSHRemotePort=8899, got %d", cfg.SSHRemotePort)
	}

	if cfg.Port != 8910 || !cfg.NoOpen {
		t.Fatalf("expected CLI overrides Port=8910 NoOpen=true, got %+v", cfg)
	}
}

func TestConfigValidationRejectsBadInputs(t *testing.T) {
	t.Setenv("GITSPEND_ADMIN_TOKEN", "")
	t.Setenv("GITSPEND_ADMIN_URL", "")
	t.Setenv("GITSPEND_SSH_HOST", "")

	cases := []struct {
		name string
		cfg  Config
	}{
		{"missing token", Config{AdminURL: "http://127.0.0.1:8781", SSHRemotePort: 8781}},
		{"missing url and ssh", Config{AdminToken: "secret", SSHRemotePort: 8781}},
		{"bad port", Config{AdminToken: "secret", AdminURL: "http://127.0.0.1:8781", SSHRemotePort: 8781, Port: 70000}},
		{"ssh host flag injection", Config{AdminToken: "secret", SSHHost: "-oProxyCommand=evil", SSHRemotePort: 8781}},
		{"ssh key flag injection", Config{AdminToken: "secret", SSHHost: "ops@example.invalid", SSHKey: "-evil", SSHRemotePort: 8781}},
		{"bad scheme", Config{AdminToken: "secret", AdminURL: "ftp://127.0.0.1:8781", SSHRemotePort: 8781}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestBuildSSHArgsIncludesSafetyOptions(t *testing.T) {
	args := buildSSHArgs(18781, Config{
		SSHHost:       "ops@example.invalid",
		SSHKey:        "/path/to/test_key",
		SSHRemotePort: 8781,
	})
	joined := strings.Join(args, " ")

	for _, want := range []string{
		"-i /path/to/test_key",
		"-N",
		"BatchMode=yes",
		"ExitOnForwardFailure=yes",
		"-L 127.0.0.1:18781:127.0.0.1:8781",
		"-- ops@example.invalid",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in ssh args %q", want, joined)
		}
	}
}

func assertAdminSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected nosniff, got %q", got)
	}

	if got := h.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("expected DENY, got %q", got)
	}

	csp := h.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("expected strict CSP without unsafe-inline, got %q", csp)
	}
}

func TestAdminServerStaticAndProxyAndCSRF(t *testing.T) {
	const secretToken = "super-secret-admin-bearer-token-32bytes"

	var (
		mu          sync.Mutex
		seenAuth    string
		seenMethod  string
		seenPath    string
		seenQuery   string
		seenReqBody string
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		mu.Lock()
		seenAuth = r.Header.Get("Authorization")
		seenMethod = r.Method
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		seenReqBody = string(body)
		mu.Unlock()

		if r.URL.Path == "/v1/admin/waitlist.csv" {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("id,email,team_size\n1,a@example.invalid,2-5\n"))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv, err := NewServer(upstream.URL, secretToken, modeDirect, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Static files & strict security headers.
	for _, asset := range []struct {
		path string
		want string
	}{
		{"/", "gitspend-admin"},
		{"/app.css", "#34d399"},
		{"/app.js", "X-Gitspend-Admin"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, asset.path, nil)
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d", asset.path, rec.Code)
		}

		assertAdminSecurityHeaders(t, rec.Header())
		if !strings.Contains(rec.Body.String(), asset.want) {
			t.Fatalf("expected %q in %s", asset.want, asset.path)
		}
	}

	// 2. Local tunnel status endpoint (never leaks token).
	recStatus := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStatus, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/tunnel-status", nil))
	if recStatus.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/tunnel-status, got %d", recStatus.Code)
	}

	var statusOut struct {
		Mode      string `json:"mode"`
		Connected bool   `json:"connected"`
	}
	if err := json.Unmarshal(recStatus.Body.Bytes(), &statusOut); err != nil {
		t.Fatal(err)
	}

	if statusOut.Mode != modeDirect || !statusOut.Connected {
		t.Fatalf("unexpected tunnel-status: %+v", statusOut)
	}

	// 3. Proxy GET routes inject Bearer server-side & forward query params.
	recLic := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recLic, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/licenses?q=acme&status=active", nil))
	if recLic.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/licenses, got %d", recLic.Code)
	}

	mu.Lock()
	if seenAuth != "Bearer "+secretToken {
		t.Fatalf("expected Bearer injection, got %q", seenAuth)
	}

	if seenPath != "/v1/admin/licenses" || !strings.Contains(seenQuery, "q=acme") || !strings.Contains(seenQuery, "status=active") {
		t.Fatalf("unexpected upstream request: %s?%s", seenPath, seenQuery)
	}
	mu.Unlock()

	if strings.Contains(recLic.Body.String(), secretToken) {
		t.Fatalf("admin token must never appear in browser response")
	}

	// 4. CSV download route preserves Content-Type and Content-Disposition.
	recCSV := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recCSV, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/waitlist.csv", nil))
	if recCSV.Code != http.StatusOK || !strings.Contains(recCSV.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected CSV response, got code=%d ct=%q", recCSV.Code, recCSV.Header().Get("Content-Type"))
	}

	// 5. CSRF protection rejects mutating requests without X-Gitspend-Admin: 1.
	for _, badReq := range []*http.Request{
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses", strings.NewReader(`{}`)),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses/lic-1/revoke", strings.NewReader(`{"reason":"test"}`)),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses/lic-1/rotate", strings.NewReader(`{"reset_activations":true}`)),
		httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/licenses/lic-1", nil),
		httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", nil),
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, badReq)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without X-Gitspend-Admin header on %s %s, got %d", badReq.Method, badReq.URL.Path, rec.Code)
		}
	}

	// 6. CSRF protection rejects cross-origin Origin headers even when X-Gitspend-Admin: 1 is set.
	badOriginReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses", strings.NewReader(`{}`))
	badOriginReq.Header.Set("X-Gitspend-Admin", "1")
	badOriginReq.Header.Set("Origin", "https://evil.example")
	recOrigin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOrigin, badOriginReq)
	if recOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted Origin, got %d", recOrigin.Code)
	}

	// 7. Valid POST with X-Gitspend-Admin: 1 and localhost Origin succeeds and reaches upstream.
	srv.boundPort.Store(8787)
	goodPost := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses/lic-1/revoke", strings.NewReader(`{"reason":"refund"}`))
	goodPost.Header.Set("X-Gitspend-Admin", "1")
	goodPost.Header.Set("Origin", "http://127.0.0.1:8787")
	recGood := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGood, goodPost)
	if recGood.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid CSRF POST, got %d (%s)", recGood.Code, recGood.Body.String())
	}

	mu.Lock()
	if seenMethod != http.MethodPost || seenPath != "/v1/admin/licenses/lic-1/revoke" || seenReqBody != `{"reason":"refund"}` {
		t.Fatalf("unexpected upstream revoke payload: %s %s %s", seenMethod, seenPath, seenReqBody)
	}
	mu.Unlock()

	// 8. Wrong port Origin rejected when boundPort is set.
	wrongPortReq := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", nil)
	wrongPortReq.Header.Set("X-Gitspend-Admin", "1")
	wrongPortReq.Header.Set("Origin", "http://127.0.0.1:9999")
	recWrongPort := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recWrongPort, wrongPortReq)
	if recWrongPort.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched port Origin, got %d", recWrongPort.Code)
	}

	// 9. Valid DELETE activation route succeeds.
	goodDel := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", nil)
	goodDel.Header.Set("X-Gitspend-Admin", "1")
	goodDel.Header.Set("Origin", "http://localhost:8787")
	recDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDel, goodDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE activation, got %d", recDel.Code)
	}

	// 10. Valid POST rotate route forwards payload upstream.
	goodRotate := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/licenses/lic-1/rotate", strings.NewReader(`{"reset_activations":true,"unrevoke":true}`))
	goodRotate.Header.Set("X-Gitspend-Admin", "1")
	goodRotate.Header.Set("Origin", "http://localhost:8787")
	recRotate := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recRotate, goodRotate)
	if recRotate.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST rotate, got %d (%s)", recRotate.Code, recRotate.Body.String())
	}

	mu.Lock()
	if seenMethod != http.MethodPost || seenPath != "/v1/admin/licenses/lic-1/rotate" || !strings.Contains(seenReqBody, `"reset_activations":true`) {
		t.Fatalf("unexpected upstream rotate payload: %s %s %s", seenMethod, seenPath, seenReqBody)
	}
	mu.Unlock()

	// 11. Valid DELETE license route forwards upstream.
	goodLicDel := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/licenses/lic-1", nil)
	goodLicDel.Header.Set("X-Gitspend-Admin", "1")
	goodLicDel.Header.Set("Origin", "http://127.0.0.1:8787")
	recLicDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recLicDel, goodLicDel)
	if recLicDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE license, got %d (%s)", recLicDel.Code, recLicDel.Body.String())
	}

	mu.Lock()
	if seenMethod != http.MethodDelete || seenPath != "/v1/admin/licenses/lic-1" {
		t.Fatalf("unexpected upstream delete license request: %s %s", seenMethod, seenPath)
	}
	mu.Unlock()
}

func TestAdminServerServeGracefulShutdown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	srv, err := NewServer(upstream.URL, "super-secret-admin-bearer-token-32bytes", modeDirect, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	readyCh := make(chan int, 1)
	errCh := make(chan error, 1)

	go func() {
		errCh <- srv.Serve(ctx, 0, func(actualPort int) {
			readyCh <- actualPort
		})
	}()

	select {
	case p := <-readyCh:
		if p <= 0 {
			t.Fatalf("expected positive ephemeral port, got %d", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not bind in time")
	}

	cancel()

	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			t.Fatalf("expected clean shutdown, got %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down cleanly")
	}
}
