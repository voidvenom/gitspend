package adminui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
		{"remote http rejected", Config{AdminToken: "secret", AdminURL: "http://remote.example:8781", SSHRemotePort: 8781}},
		{"embedded url creds rejected", Config{AdminToken: "secret", AdminURL: "https://user:pass@remote.example:8781", SSHRemotePort: 8781}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}

	for _, okURL := range []string{"http://127.0.0.1:8781", "http://localhost:8781", "http://[::1]:8781", "https://admin.example.com:8781"} {
		cfg := Config{AdminToken: "secret", AdminURL: okURL, SSHRemotePort: 8781}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected %q to validate, got %v", okURL, err)
		}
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

func adminReq(t *testing.T, method, path, body string, withHeader bool) *http.Request {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1:8787"+path, r)
	if withHeader {
		req.Header.Set("X-Gitspend-Admin", "1")
	}
	return req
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
		req := adminReq(t, http.MethodGet, asset.path, "", false)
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
	srv.Handler().ServeHTTP(recStatus, adminReq(t, http.MethodGet, "/api/tunnel-status", "", true))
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
	srv.Handler().ServeHTTP(recLic, adminReq(t, http.MethodGet, "/api/licenses?q=acme&status=active", "", true))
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
	srv.Handler().ServeHTTP(recCSV, adminReq(t, http.MethodGet, "/api/waitlist.csv", "", true))
	if recCSV.Code != http.StatusOK || !strings.Contains(recCSV.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected CSV response, got code=%d ct=%q", recCSV.Code, recCSV.Header().Get("Content-Type"))
	}

	// 5. CSRF protection rejects both GET and mutating requests without X-Gitspend-Admin: 1.
	for _, badReq := range []*http.Request{
		adminReq(t, http.MethodGet, "/api/licenses", "", false),
		adminReq(t, http.MethodGet, "/api/waitlist", "", false),
		adminReq(t, http.MethodGet, "/api/waitlist.csv", "", false),
		adminReq(t, http.MethodGet, "/api/overview", "", false),
		adminReq(t, http.MethodGet, "/api/tunnel-status", "", false),
		adminReq(t, http.MethodPost, "/api/licenses", `{}`, false),
		adminReq(t, http.MethodPost, "/api/licenses/lic-1/revoke", `{"reason":"test"}`, false),
		adminReq(t, http.MethodPost, "/api/licenses/lic-1/rotate", `{"reset_activations":true}`, false),
		adminReq(t, http.MethodDelete, "/api/licenses/lic-1", "", false),
		adminReq(t, http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", "", false),
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, badReq)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without X-Gitspend-Admin header on %s %s, got %d", badReq.Method, badReq.URL.Path, rec.Code)
		}
	}

	// 6. CSRF protection rejects cross-origin Origin / Sec-Fetch-Site / mismatched port on GET & POST.
	badOriginReq := adminReq(t, http.MethodPost, "/api/licenses", `{}`, true)
	badOriginReq.Header.Set("Origin", "https://evil.example")
	recOrigin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOrigin, badOriginReq)
	if recOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted Origin, got %d", recOrigin.Code)
	}

	badGetOrigin := adminReq(t, http.MethodGet, "/api/licenses", "", true)
	badGetOrigin.Header.Set("Origin", "http://127.0.0.1:9999")
	recGetOrigin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGetOrigin, badGetOrigin)
	if recGetOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong-port Origin on GET when boundPort=0, got %d", recGetOrigin.Code)
	}

	badGetFetchSite := adminReq(t, http.MethodGet, "/api/waitlist", "", true)
	badGetFetchSite.Header.Set("Sec-Fetch-Site", "cross-site")
	recGetSite := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGetSite, badGetFetchSite)
	if recGetSite.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site on GET, got %d", recGetSite.Code)
	}

	// 7. Valid POST with X-Gitspend-Admin: 1 and localhost Origin succeeds and reaches upstream.
	srv.boundPort.Store(8787)
	for _, badHost := range []string{"attacker.invalid", "attacker.invalid:8787", "127.0.0.1.evil.com:8787", "127.0.0.1:9999", ""} {
		hReq := adminReq(t, http.MethodGet, "/api/licenses", "", true)
		hReq.Host = badHost
		hRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(hRec, hReq)
		if hRec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("Host %q status = %d, want 421", badHost, hRec.Code)
		}
	}

	goodPost := adminReq(t, http.MethodPost, "/api/licenses/lic-1/revoke", `{"reason":"refund"}`, true)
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
	wrongPortReq := adminReq(t, http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", "", true)
	wrongPortReq.Header.Set("Origin", "http://127.0.0.1:9999")
	recWrongPort := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recWrongPort, wrongPortReq)
	if recWrongPort.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched port Origin, got %d", recWrongPort.Code)
	}

	// 9. Valid DELETE activation route succeeds.
	goodDel := adminReq(t, http.MethodDelete, "/api/licenses/lic-1/activations/mach-1", "", true)
	goodDel.Header.Set("Origin", "http://localhost:8787")
	recDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDel, goodDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE activation, got %d", recDel.Code)
	}

	// 10. Valid POST rotate route forwards payload upstream.
	goodRotate := adminReq(t, http.MethodPost, "/api/licenses/lic-1/rotate", `{"reset_activations":true,"unrevoke":true}`, true)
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
	goodLicDel := adminReq(t, http.MethodDelete, "/api/licenses/lic-1", "", true)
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

func TestAdminConfigFilePermissionsAndServerHardening(t *testing.T) {
	if runtime.GOOS != "windows" {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "admin.json")
		body := `{"admin_url":"https://admin.example.com","admin_token":"super-secret-admin-bearer-token-32bytes"}`

		for _, badPerm := range []os.FileMode{0o644, 0o640, 0o604} {
			if err := os.WriteFile(cfgPath, []byte(body), badPerm); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(cfgPath, badPerm); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadConfig(CLIOverrides{ConfigPath: cfgPath}); err == nil {
				t.Fatalf("expected LoadConfig to reject admin.json mode %#o", badPerm)
			}
		}

		if err := os.Chmod(cfgPath, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(CLIOverrides{ConfigPath: cfgPath}); err != nil {
			t.Fatalf("expected LoadConfig to accept 0600 admin.json, got %v", err)
		}
	}

	if _, err := NewServer("http://remote.example:8781", "super-secret-admin-bearer-token-32bytes", modeDirect, nil); err == nil {
		t.Fatal("expected NewServer to reject remote plain HTTP upstream URL")
	}

	if _, err := NewServer("https://user:pass@admin.example.com", "super-secret-admin-bearer-token-32bytes", modeDirect, nil); err == nil {
		t.Fatal("expected NewServer to reject URL with embedded credentials")
	}

	// Redirect blocking: 302/307 upstream must never forward Authorization or contact redirect target.
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusTemporaryRedirect)
	}))
	defer redirUpstream.Close()

	srvRedir, err := NewServer(redirUpstream.URL, "super-secret-admin-bearer-token-32bytes", modeDirect, nil)
	if err != nil {
		t.Fatal(err)
	}

	recRedir := httptest.NewRecorder()
	srvRedir.Handler().ServeHTTP(recRedir, adminReq(t, http.MethodGet, "/api/overview", "", true))
	if recRedir.Code != http.StatusBadGateway {
		t.Fatalf("redirecting upstream status = %d, want 502", recRedir.Code)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target received %d request(s), want 0", targetHits.Load())
	}

	// Dead SSH tunnel must fail closed before sending Authorization header to local listener.
	var deadTunnelUpstreamHits atomic.Int32
	rogueLocal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		deadTunnelUpstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer rogueLocal.Close()

	deadTunnel := &Tunnel{
		localAddr: strings.TrimPrefix(rogueLocal.URL, "http://"),
		cancel:    func() {},
		waitCh:    make(chan error, 1),
	}
	deadTunnel.exited.Store(true)

	srvDead, err := NewServer(rogueLocal.URL, "super-secret-admin-bearer-token-32bytes", modeSSHTunnel, deadTunnel)
	if err != nil {
		t.Fatal(err)
	}

	recDead := httptest.NewRecorder()
	srvDead.Handler().ServeHTTP(recDead, adminReq(t, http.MethodGet, "/api/licenses", "", true))
	if recDead.Code != http.StatusBadGateway {
		t.Fatalf("dead tunnel proxy status = %d, want 502", recDead.Code)
	}
	if deadTunnelUpstreamHits.Load() != 0 {
		t.Fatalf("dead tunnel leaked %d request(s) to local listener", deadTunnelUpstreamHits.Load())
	}

	// Unix socket forward helper + private 0700 socket directory cleanup.
	args := buildSSHArgsForForward("/tmp/gs-123/a.sock:127.0.0.1:8781", Config{
		SSHHost:       "ops@example.invalid",
		SSHRemotePort: 8781,
	})
	if !strings.Contains(strings.Join(args, " "), "-L /tmp/gs-123/a.sock:127.0.0.1:8781") {
		t.Fatalf("unexpected Unix socket ssh args: %v", args)
	}

	if runtime.GOOS != "windows" {
		dir, sock, sockErr := createPrivateSocketPath()
		if sockErr != nil {
			t.Fatal(sockErr)
		}
		info, statErr := os.Stat(dir)
		if statErr != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("socket dir mode = %v (%v), want 0700", info, statErr)
		}
		waitCh := make(chan error, 1)
		waitCh <- nil
		tun := &Tunnel{socketDir: dir, socketPath: sock, cancel: func() {}, waitCh: waitCh}
		if tun.LocalBaseURL() != "http://127.0.0.1" {
			t.Fatalf("Unix socket LocalBaseURL = %q, want http://127.0.0.1", tun.LocalBaseURL())
		}
		_ = tun.Close()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected Tunnel.Close to remove socket dir %s", dir)
		}
	}
}

func TestRedactURLForErrorAndNoSecretLeakage(t *testing.T) {
	const (
		secretUser  = "SECRET_USER_MARKER_994"
		secretPW    = "SECRET_PW_MARKER_991"
		secretQuery = "SECRET_QUERY_MARKER_992"
		secretFrag  = "SECRET_FRAG_MARKER_993"
	)

	secretMarkers := []string{secretUser, secretPW, secretQuery, secretFrag}
	assertNoSecrets := func(t *testing.T, contextLabel, got string) {
		t.Helper()
		for _, marker := range secretMarkers {
			if strings.Contains(got, marker) {
				t.Fatalf("%s leaked secret marker %q in %q", contextLabel, marker, got)
			}
		}
	}

	redactCases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "http creds and query",
			raw:  "http://" + secretUser + ":" + secretPW + "@remote.example:8781?token=" + secretQuery,
			want: "http://remote.example:8781 [redacted]",
		},
		{
			name: "https creds path query and fragment",
			raw:  "https://" + secretUser + ":" + secretPW + "@remote.example:8781/admin?token=" + secretQuery + "#frag=" + secretFrag,
			want: "https://remote.example:8781/admin [redacted]",
		},
		{
			name: "ftp creds and secret query",
			raw:  "ftp://" + secretUser + ":" + secretPW + "@remote.example?secret=" + secretQuery,
			want: "ftp://remote.example [redacted]",
		},
		{
			name: "clean url unchanged",
			raw:  "https://remote.example:8781/admin",
			want: "https://remote.example:8781/admin",
		},
		{
			name: "malformed port with creds",
			raw:  "http://" + secretUser + ":" + secretPW + "@remote.example:8781:badport?token=" + secretQuery,
			want: "(malformed URL)",
		},
		{
			name: "typo missing at-sign puts password in port",
			raw:  "https://" + secretUser + ":" + secretPW + ":8781",
			want: "(malformed URL)",
		},
		{
			name: "empty host with creds",
			raw:  "https://" + secretUser + ":" + secretPW + "@",
			want: "(malformed URL)",
		},
		{
			name: "opaque url with creds",
			raw:  "mailto:" + secretUser + ":" + secretPW + "@remote.example",
			want: "(malformed URL)",
		},
	}

	for _, tc := range redactCases {
		t.Run("redact/"+tc.name, func(t *testing.T) {
			got := redactURLForError(tc.raw)
			assertNoSecrets(t, "redactURLForError", got)
			if got != tc.want {
				t.Fatalf("redactURLForError() = %q, want %q", got, tc.want)
			}
		})
	}

	validationCases := []struct {
		name         string
		rawURL       string
		wantContains string
	}{
		{
			name:         "http creds and query",
			rawURL:       "http://" + secretUser + ":" + secretPW + "@remote.example:8781?token=" + secretQuery,
			wantContains: "remote.example:8781",
		},
		{
			name:         "https creds and query",
			rawURL:       "https://" + secretUser + ":" + secretPW + "@remote.example:8781?token=" + secretQuery,
			wantContains: "remote.example:8781",
		},
		{
			name:         "ftp creds and query",
			rawURL:       "ftp://" + secretUser + ":" + secretPW + "@remote.example:8781?secret=" + secretQuery,
			wantContains: "remote.example:8781",
		},
		{
			name:         "remote http with secret query only",
			rawURL:       "http://remote.example:8781?token=" + secretQuery,
			wantContains: "remote.example:8781",
		},
		{
			name:         "https with secret query only",
			rawURL:       "https://remote.example:8781?token=" + secretQuery,
			wantContains: "remote.example:8781",
		},
		{
			name:         "https with secret fragment only",
			rawURL:       "https://remote.example:8781/api#secret=" + secretFrag,
			wantContains: "remote.example:8781",
		},
		{
			name:         "malformed url with creds and query",
			rawURL:       "http://" + secretUser + ":" + secretPW + "@remote.example:8781:badport?token=" + secretQuery,
			wantContains: "(malformed URL)",
		},
		{
			name:         "missing at-sign puts password in port error",
			rawURL:       "https://" + secretUser + ":" + secretPW + ":8781",
			wantContains: "(malformed URL)",
		},
		{
			name:         "empty host with creds",
			rawURL:       "https://" + secretUser + ":" + secretPW + "@",
			wantContains: "(malformed URL)",
		},
	}

	for _, tc := range validationCases {
		t.Run("validate/"+tc.name, func(t *testing.T) {
			cfg := Config{
				AdminURL:      tc.rawURL,
				AdminToken:    "test-token-abcdefghijklmnopqrstuvwxyz",
				SSHRemotePort: 8781,
			}

			valErr := cfg.Validate()
			if valErr == nil {
				t.Fatalf("Config.Validate() succeeded for %q, want error", tc.name)
			}

			assertNoSecrets(t, "Config.Validate", valErr.Error())
			if !strings.Contains(valErr.Error(), tc.wantContains) {
				t.Fatalf("Config.Validate() error = %q, want substring %q", valErr.Error(), tc.wantContains)
			}

			// Verify LoadConfig via env override (isolate HOME so host admin.json is ignored).
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)
			t.Setenv("USERPROFILE", tmpDir)
			t.Setenv("GITSPEND_ADMIN_URL", tc.rawURL)
			t.Setenv("GITSPEND_ADMIN_TOKEN", "test-token-abcdefghijklmnopqrstuvwxyz")
			t.Setenv("GITSPEND_SSH_HOST", "")
			t.Setenv("GITSPEND_SSH_KEY", "")
			t.Setenv("GITSPEND_SSH_REMOTE_PORT", "")

			_, envErr := LoadConfig(CLIOverrides{})
			if envErr == nil {
				t.Fatalf("LoadConfig(env) succeeded for %q, want error", tc.name)
			}
			assertNoSecrets(t, "LoadConfig(env)", envErr.Error())
			if !strings.Contains(envErr.Error(), tc.wantContains) {
				t.Fatalf("LoadConfig(env) error = %q, want substring %q", envErr.Error(), tc.wantContains)
			}

			// Verify LoadConfig via admin.json file (no env override).
			t.Setenv("GITSPEND_ADMIN_URL", "")
			cfgPath := filepath.Join(tmpDir, "admin.json")
			filePayload, marshalErr := json.Marshal(map[string]string{
				"admin_url":   tc.rawURL,
				"admin_token": "test-token-abcdefghijklmnopqrstuvwxyz",
			})
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if err := os.WriteFile(cfgPath, filePayload, 0o600); err != nil {
				t.Fatal(err)
			}

			_, fileErr := LoadConfig(CLIOverrides{ConfigPath: cfgPath})
			if fileErr == nil {
				t.Fatalf("LoadConfig(file) succeeded for %q, want error", tc.name)
			}
			assertNoSecrets(t, "LoadConfig(file)", fileErr.Error())
			if !strings.Contains(fileErr.Error(), tc.wantContains) {
				t.Fatalf("LoadConfig(file) error = %q, want substring %q", fileErr.Error(), tc.wantContains)
			}

			// Verify NewServer error redaction.
			_, srvErr := NewServer(tc.rawURL, "test-token-abcdefghijklmnopqrstuvwxyz", modeDirect, nil)
			if srvErr == nil {
				t.Fatalf("NewServer() succeeded for %q, want error", tc.name)
			}
			assertNoSecrets(t, "NewServer", srvErr.Error())
			if !strings.Contains(srvErr.Error(), tc.wantContains) {
				t.Fatalf("NewServer() error = %q, want substring %q", srvErr.Error(), tc.wantContains)
			}
		})
	}
}

func doRealAdminRequest(t *testing.T, client *http.Client, baseURL, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Gitspend-Admin", "1")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s failed: %v", path, err)
	}
	return resp
}

func TestAdminProxyStreamsLargeCSVAndCapsJSON(t *testing.T) {
	const (
		secretToken = "super-secret-admin-bearer-token-32bytes"
		totalRows   = 70000 // ~10.8 MiB realistic CSV (> 10 MiB and > 8 MiB JSON cap)
	)

	var upstreamCSVBytes atomic.Int64

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/v1/admin/waitlist.csv":
			if r.URL.Query().Get("limit") == "bad" {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"limit must be a positive integer"}`))
				return
			}

			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
			w.WriteHeader(http.StatusOK)

			bw := bufio.NewWriterSize(w, 32<<10)
			var written int64
			writeStr := func(s string) bool {
				n, err := bw.WriteString(s)
				written += int64(n)
				return err == nil
			}

			if !writeStr("id,email,team_size,source,created_at,notes\n") {
				return
			}

			for i := 1; i <= totalRows; i++ {
				row := fmt.Sprintf(
					"%d,waitlist-operator-%06d@example.invalid,11-50,landing-benchmark-cta,2026-12-12T20:00:00Z,realistic-waitlist-export-payload-padding-0123456789abcdef\n",
					i, i,
				)
				if !writeStr(row) {
					return
				}
			}
			_ = bw.Flush()
			upstreamCSVBytes.Store(written)

		case "/v1/admin/waitlist":
			// Non-streaming JSON route exceeding the 8 MiB proxy buffer cap.
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if r.URL.Query().Get("limit") == "999999" {
				// Even if upstream claims text/csv, non-CSV routes must enforce the 8 MiB cap.
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			}
			w.WriteHeader(http.StatusOK)
			chunk := bytes.Repeat([]byte("a"), 64<<10)
			for range (maxProxyRespBytes / (64 << 10)) + 2 {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	srv, err := NewServer(upstream.URL, secretToken, modeDirect, nil)
	if err != nil {
		t.Fatal(err)
	}

	adminSrv := httptest.NewServer(srv.Handler())
	defer adminSrv.Close()

	client := &http.Client{Timeout: 30 * time.Second}

	// 1. Stream >10 MiB realistic CSV end-to-end through adminui.
	csvResp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv")
	defer func() {
		_ = csvResp.Body.Close()
	}()

	if csvResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/waitlist.csv status = %d, want 200", csvResp.StatusCode)
	}
	if got := csvResp.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", got)
	}
	if got := csvResp.Header.Get("Content-Disposition"); got != `attachment; filename="waitlist.csv"` {
		t.Fatalf("Content-Disposition = %q, want attachment filename", got)
	}
	if got := csvResp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	var (
		gotBytes  int64
		lineCount int
		firstLine string
		lastLine  string
	)
	br := bufio.NewReaderSize(csvResp.Body, 32<<10)
	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			gotBytes += int64(len(line))
			lineCount++
			if lineCount == 1 {
				firstLine = strings.TrimSuffix(line, "\n")
			}
			lastLine = strings.TrimSuffix(line, "\n")
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			t.Fatalf("reading streamed CSV failed after %d lines (%d bytes): %v", lineCount, gotBytes, readErr)
		}
	}

	wantBytes := upstreamCSVBytes.Load()
	if gotBytes <= 10<<20 {
		t.Fatalf("expected >10 MiB streamed CSV, got %d bytes", gotBytes)
	}
	if gotBytes != wantBytes {
		t.Fatalf("streamed byte count = %d, want exact upstream count %d", gotBytes, wantBytes)
	}
	if lineCount != totalRows+1 {
		t.Fatalf("streamed row count = %d, want %d (header + %d rows)", lineCount, totalRows+1, totalRows)
	}
	if firstLine != "id,email,team_size,source,created_at,notes" {
		t.Fatalf("unexpected CSV header: %q", firstLine)
	}
	if !strings.HasPrefix(lastLine, "70000,waitlist-operator-070000@example.invalid,") {
		t.Fatalf("unexpected final CSV row: %q", lastLine)
	}
	t.Logf("streamed CSV end-to-end: %d bytes (%d rows)", gotBytes, lineCount)

	// 2. Non-200 JSON error on /api/waitlist.csv still uses bounded error pass-through cleanly.
	badCSVResp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv?limit=bad")
	defer func() {
		_ = badCSVResp.Body.Close()
	}()

	badBody, err := io.ReadAll(badCSVResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if badCSVResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /api/waitlist.csv?limit=bad status = %d, want 400", badCSVResp.StatusCode)
	}
	if !strings.Contains(string(badBody), "limit must be a positive integer") {
		t.Fatalf("expected upstream 400 JSON error body, got %q", string(badBody))
	}

	// 3. >8 MiB JSON response on /api/waitlist MUST still fail with 502.
	bigJSONResp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist")
	defer func() {
		_ = bigJSONResp.Body.Close()
	}()

	bigJSONBody, err := io.ReadAll(bigJSONResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if bigJSONResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("GET /api/waitlist (>8 MiB) status = %d, want 502", bigJSONResp.StatusCode)
	}
	if !strings.Contains(string(bigJSONBody), "upstream response exceeded size limit") {
		t.Fatalf("expected size limit error message, got %q", string(bigJSONBody))
	}

	// 4. Even if upstream returns text/csv on a non-CSV route (/api/waitlist), 8 MiB cap still holds.
	bigNonCSVRouteResp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist?limit=999999")
	defer func() {
		_ = bigNonCSVRouteResp.Body.Close()
	}()
	_, _ = io.Copy(io.Discard, bigNonCSVRouteResp.Body)
	if bigNonCSVRouteResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("GET /api/waitlist?limit=999999 (>8 MiB text/csv on non-CSV route) status = %d, want 502", bigNonCSVRouteResp.StatusCode)
	}
}

func TestAdminProxyStreamingIncrementalAndBoundedMemory(t *testing.T) {
	const secretToken = "super-secret-admin-bearer-token-32bytes"

	// Part A: Synchronization barrier proves chunk 1 arrives at the HTTP client
	// BEFORE upstream produces chunk 2, and WriteTimeout override prevents a
	// short http.Server.WriteTimeout from killing a slower stream.
	t.Run("incremental_barrier_and_write_timeout_override", func(t *testing.T) {
		chunk1Seen := make(chan struct{})
		upstreamDone := make(chan error, 1)

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/admin/waitlist.csv" {
				w.WriteHeader(http.StatusNotFound)
				return
			}

			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
			w.WriteHeader(http.StatusOK)

			rc := http.NewResponseController(w)
			_, _ = w.Write([]byte("id,email\n1,chunk1@example.invalid\n"))
			_ = rc.Flush()

			// Block until client proves it already received chunk 1!
			select {
			case <-chunk1Seen:
			case <-time.After(5 * time.Second):
				upstreamDone <- errors.New("timed out waiting for client to receive chunk 1 (proxy buffered response)")
				return
			case <-r.Context().Done():
				upstreamDone <- r.Context().Err()
				return
			}

			// Sleep longer than adminSrv.Config.WriteTimeout (100ms) to verify
			// ResponseController.SetWriteDeadline lifted the fixed WriteTimeout.
			time.Sleep(150 * time.Millisecond)

			_, _ = w.Write([]byte("2,chunk2@example.invalid\n"))
			_ = rc.Flush()
			upstreamDone <- nil
		}))
		defer upstream.Close()

		srv, err := NewServer(upstream.URL, secretToken, modeDirect, nil)
		if err != nil {
			t.Fatal(err)
		}

		adminSrv := httptest.NewUnstartedServer(srv.Handler())
		adminSrv.Config.WriteTimeout = 100 * time.Millisecond
		adminSrv.Start()
		defer adminSrv.Close()

		client := &http.Client{Timeout: 10 * time.Second}
		resp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv")
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		br := bufio.NewReader(resp.Body)
		hdr, err := br.ReadString('\n')
		if err != nil || hdr != "id,email\n" {
			t.Fatalf("header read = (%q, %v), want id,email\\n", hdr, err)
		}

		row1, err := br.ReadString('\n')
		if err != nil || row1 != "1,chunk1@example.invalid\n" {
			t.Fatalf("chunk 1 read = (%q, %v), want row 1", row1, err)
		}

		// Signal upstream ONLY after chunk 1 has arrived end-to-end at client.
		close(chunk1Seen)

		row2, err := br.ReadString('\n')
		if err != nil || row2 != "2,chunk2@example.invalid\n" {
			t.Fatalf("chunk 2 read = (%q, %v), want row 2 after WriteTimeout window", row2, err)
		}

		if tail, err := io.ReadAll(br); err != nil || len(tail) != 0 {
			t.Fatalf("expected clean EOF after chunk 2, got (%q, %v)", string(tail), err)
		}

		if upErr := <-upstreamDone; upErr != nil {
			t.Fatalf("upstream streaming error: %v", upErr)
		}
	})

	// Part B: Stream ~16 MiB CSV and verify live heap does NOT grow proportionally.
	t.Run("bounded_memory_16mib_stream", func(t *testing.T) {
		const streamTargetBytes = 16 << 20 // 16 MiB
		rowBytes := []byte("123456,stream-mem-check@example.invalid,51+,cli-benchmark,2026-12-12T20:00:00Z,bounded-ram-streaming-payload-0123456789abcdef0123456789abcdef0123456789abcdef\n")

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/admin/waitlist.csv" {
				w.WriteHeader(http.StatusNotFound)
				return
			}

			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
			w.WriteHeader(http.StatusOK)

			bw := bufio.NewWriterSize(w, 32<<10)
			_, _ = bw.WriteString("id,email,team_size,source,created_at,notes\n")
			for written := 0; written < streamTargetBytes; written += len(rowBytes) {
				if _, err := bw.Write(rowBytes); err != nil {
					return
				}
			}
			_ = bw.Flush()
		}))
		defer upstream.Close()

		srv, err := NewServer(upstream.URL, secretToken, modeDirect, nil)
		if err != nil {
			t.Fatal(err)
		}

		adminSrv := httptest.NewServer(srv.Handler())
		defer adminSrv.Close()

		client := &http.Client{Timeout: 30 * time.Second}

		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)

		resp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv")
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		copyBuf := make([]byte, 32<<10)
		n, err := io.CopyBuffer(io.Discard, resp.Body, copyBuf)
		if err != nil {
			t.Fatalf("stream read failed: %v", err)
		}

		var peakApprox runtime.MemStats
		runtime.ReadMemStats(&peakApprox)
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)

		if n < streamTargetBytes {
			t.Fatalf("streamed %d bytes, want >= %d", n, streamTargetBytes)
		}

		// With io.CopyBuffer + pooled 32 KiB chunks, TotalAlloc delta stays tiny
		// (well below stream size) whereas io.ReadAll would allocate >32 MiB.
		totalAllocDelta := peakApprox.TotalAlloc - before.TotalAlloc
		var heapDelta uint64
		if after.HeapAlloc > before.HeapAlloc {
			heapDelta = after.HeapAlloc - before.HeapAlloc
		}

		t.Logf("streamed %d bytes: TotalAlloc delta=%d bytes, post-GC HeapAlloc delta=%d bytes",
			n, totalAllocDelta, heapDelta)

		if totalAllocDelta > 8<<20 {
			t.Fatalf("TotalAlloc delta %d bytes too large for 16 MiB streaming proxy (expected < 8 MiB)", totalAllocDelta)
		}
		if heapDelta > 4<<20 {
			t.Fatalf("post-GC HeapAlloc delta %d bytes too large for 16 MiB streaming proxy (expected < 4 MiB)", heapDelta)
		}
	})
}

func TestAdminProxyStreamingMidStreamUpstreamAbort(t *testing.T) {
	const secretToken = "super-secret-admin-bearer-token-32bytes"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/admin/overview" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}

		if r.URL.Path != "/v1/admin/waitlist.csv" {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		conn, bufrw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, "hijack failed", http.StatusInternalServerError)
			return
		}

		chunk1 := "id,email,team_size\n1,alice@example.invalid,2-5\n2,bob@example.invalid,6-10\n"
		rawResp := fmt.Sprintf(
			"HTTP/1.1 200 OK\r\nContent-Type: text/csv; charset=utf-8\r\nContent-Disposition: attachment; filename=\"waitlist.csv\"\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
			len(chunk1), chunk1,
		)
		_, _ = bufrw.WriteString(rawResp)
		_ = bufrw.Flush()
		// Close TCP mid-chunked-stream WITHOUT sending the terminating "0\r\n\r\n" chunk.
		_ = conn.Close()
	}))
	defer upstream.Close()

	srv, err := NewServer(upstream.URL, secretToken, modeDirect, nil)
	if err != nil {
		t.Fatal(err)
	}

	var serverErrLogs bytes.Buffer
	adminSrv := httptest.NewUnstartedServer(srv.Handler())
	adminSrv.Config.ErrorLog = log.New(&serverErrLogs, "", 0)
	adminSrv.Start()
	defer adminSrv.Close()

	client := &http.Client{Timeout: 10 * time.Second}
	resp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv")
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	partial, readErr := io.ReadAll(resp.Body)
	if readErr == nil {
		t.Fatalf("expected mid-stream transport/EOF error on aborted upstream CSV, got nil (body=%q)", string(partial))
	}

	bodyStr := string(partial)
	if !strings.Contains(bodyStr, "1,alice@example.invalid,2-5") {
		t.Fatalf("expected initial CSV rows before abort, got %q", bodyStr)
	}
	if strings.Contains(bodyStr, `{"error"`) || strings.Contains(bodyStr, "failed to read upstream") {
		t.Fatalf("proxy injected JSON error text into aborted CSV stream: %q", bodyStr)
	}
	if logs := strings.TrimSpace(serverErrLogs.String()); logs != "" {
		t.Fatalf("expected http.ErrAbortHandler to suppress panic log spam, got %q", logs)
	}
	t.Logf("mid-stream abort propagated cleanly to client: err=%v, partialBytes=%d", readErr, len(partial))

	// Confirm the admin server remains healthy for subsequent requests after aborting one stream.
	okResp := doRealAdminRequest(t, client, adminSrv.URL, "/api/overview")
	defer func() {
		_ = okResp.Body.Close()
	}()

	okBody, err := io.ReadAll(okResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if okResp.StatusCode != http.StatusOK || string(okBody) != `{"ok":true}` {
		t.Fatalf("subsequent /api/overview after abort = (%d, %q), want (200, {\"ok\":true})", okResp.StatusCode, string(okBody))
	}
}

func TestAdminProxyStreamsCSVOverUnixSocketTunnel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket forwarding is POSIX-only")
	}

	const (
		secretToken = "super-secret-admin-bearer-token-32bytes"
		targetBytes = 9 << 20 // 9 MiB (> 8 MiB buffered cap)
	)

	dir, sock, err := createPrivateSocketPath()
	if err != nil {
		t.Fatal(err)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}

	row := []byte("1,unix-stream@example.invalid,2-5,ssh-tunnel,2026-12-12T20:00:00Z,unix-socket-streaming-verification-padding-0123456789abcdef\n")
	upSrv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/admin/waitlist.csv" || r.Header.Get("Authorization") != "Bearer "+secretToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
			w.WriteHeader(http.StatusOK)

			bw := bufio.NewWriterSize(w, 32<<10)
			for written := 0; written < targetBytes; written += len(row) {
				if _, err := bw.Write(row); err != nil {
					return
				}
			}
			_ = bw.Flush()
		}),
	}
	go func() {
		_ = upSrv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = upSrv.Close()
		_ = ln.Close()
	})

	waitCh := make(chan error, 1)
	waitCh <- nil
	tun := &Tunnel{
		socketDir:  dir,
		socketPath: sock,
		cancel:     func() {},
		waitCh:     waitCh,
	}
	t.Cleanup(func() {
		_ = tun.Close()
	})

	srv, err := NewServer(tun.LocalBaseURL(), secretToken, modeSSHTunnel, tun)
	if err != nil {
		t.Fatal(err)
	}

	adminSrv := httptest.NewServer(srv.Handler())
	defer adminSrv.Close()

	client := &http.Client{Timeout: 30 * time.Second}
	resp := doRealAdminRequest(t, client, adminSrv.URL, "/api/waitlist.csv")
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unix socket CSV stream status = %d, want 200", resp.StatusCode)
	}

	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		t.Fatalf("unix socket CSV stream read error: %v", err)
	}
	if n < targetBytes {
		t.Fatalf("unix socket CSV stream bytes = %d, want >= %d", n, targetBytes)
	}
	t.Logf("streamed %d bytes over Unix-socket SSH tunnel transport", n)
}
