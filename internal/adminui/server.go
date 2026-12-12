package adminui

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	adminStrictCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	modeSSHTunnel = "ssh_tunnel"
	modeDirect    = "direct"

	maxProxyReqBytes  = 64 << 10 // 64 KiB
	maxProxyRespBytes = 8 << 20  // 8 MiB
	upstreamTimeout   = 15 * time.Second
)

//go:embed static/index.html static/app.css static/app.js
var adminStaticFS embed.FS

// Server serves the localhost-only gitspend admin UI and proxies authenticated requests to gitspend-api.
type Server struct {
	upstream   *url.URL
	adminToken string
	mode       string
	tunnel     *Tunnel
	client     *http.Client
	mux        *http.ServeMux
	handler    http.Handler
	boundPort  atomic.Int64
}

// NewServer constructs a hardened localhost admin server targeting upstreamURL with adminToken.
func NewServer(upstreamURL, adminToken, mode string, tunnel *Tunnel) (*Server, error) {
	u, err := url.Parse(strings.TrimSpace(upstreamURL))
	if err != nil {
		return nil, fmt.Errorf("parse upstream url: %w", err)
	}

	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid upstream url %q: must use http/https with host", upstreamURL)
	}

	tok := strings.TrimSpace(adminToken)
	if tok == "" {
		return nil, errors.New("admin token is required")
	}

	if mode != modeSSHTunnel && mode != modeDirect {
		mode = modeDirect
	}

	s := &Server{
		upstream:   u,
		adminToken: tok,
		mode:       mode,
		tunnel:     tunnel,
		client: &http.Client{
			Timeout: upstreamTimeout,
		},
		mux: http.NewServeMux(),
	}
	s.routes()
	s.handler = withAdminSecurityHeaders(s.mux)

	return s, nil
}

// Handler returns the root HTTP handler wrapped with security headers.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// BoundPort returns the active TCP port once Serve has bound a listener (0 otherwise).
func (s *Server) BoundPort() int {
	return int(s.boundPort.Load())
}

// Serve binds strictly to 127.0.0.1:<port> and runs until ctx is canceled.
func (s *Server) Serve(ctx context.Context, port int, onReady func(actualPort int)) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 0 and 65535", port)
	}

	if ctx == nil {
		ctx = context.Background()
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	var lc net.ListenConfig

	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.boundPort.Store(int64(tcpAddr.Port))
		if onReady != nil {
			onReady(tcpAddr.Port)
		}
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	select {
	case serveErr := <-errCh:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}

		return serveErr
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		shutdownErr := httpSrv.Shutdown(shutdownCtx)
		serveErr := <-errCh

		if shutdownErr != nil {
			return fmt.Errorf("shutdown server: %w", shutdownErr)
		}

		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}

		return nil
	}
}

func (s *Server) routes() {
	sub, err := fs.Sub(adminStaticFS, "static")
	if err == nil {
		fileSrv := http.FileServer(http.FS(sub))
		s.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

				return
			}

			w.Header().Set("Cache-Control", "no-cache")
			fileSrv.ServeHTTP(w, r)
		}))
	}

	s.mux.Handle("/api/", s.withCSRFProtection(http.HandlerFunc(s.handleAPI)))
}

func (s *Server) withCSRFProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isMutatingMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		if r.Header.Get("X-Gitspend-Admin") != "1" {
			writeAdminError(w, http.StatusForbidden, "forbidden: missing X-Gitspend-Admin header")
			return
		}

		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !s.isAllowedOrigin(origin, r.Host) {
			writeAdminError(w, http.StatusForbidden, "forbidden: invalid Origin header")
			return
		}

		if fetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); fetchSite != "" &&
			fetchSite != "same-origin" && fetchSite != "none" {
			writeAdminError(w, http.StatusForbidden, "forbidden: cross-site request blocked")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodDelete, http.MethodPut, http.MethodPatch:
		return true
	default:
		return false
	}
}

func (s *Server) isAllowedOrigin(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}

	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}

	bound := s.boundPort.Load()
	if bound > 0 {
		return u.Port() == strconv.FormatInt(bound, 10)
	}

	if _, reqPort, err := net.SplitHostPort(reqHost); err == nil && reqPort != "" {
		return u.Port() == reqPort
	}

	return true
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api")

	switch {
	case p == "/tunnel-status" && r.Method == http.MethodGet:
		s.handleTunnelStatus(w, r)
	case p == "/overview" && r.Method == http.MethodGet:
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/overview", nil, false)
	case p == "/licenses" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "q", "status")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/licenses", q, false)
	case p == "/licenses" && r.Method == http.MethodPost:
		s.proxyUpstream(w, r, http.MethodPost, "/v1/admin/licenses", nil, true)
	case p == "/events" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "limit")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/events", q, false)
	case p == "/waitlist" && r.Method == http.MethodGet:
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/waitlist", nil, false)
	case p == "/waitlist.csv" && r.Method == http.MethodGet:
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/waitlist.csv", nil, false)
	case strings.HasPrefix(p, "/licenses/"):
		s.handleLicenseSubroute(w, r, strings.TrimPrefix(p, "/licenses/"))
	default:
		writeAdminError(w, http.StatusNotFound, "unknown admin endpoint")
	}
}

func (s *Server) handleLicenseSubroute(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 1 && r.Method == http.MethodDelete:
		id, ok := cleanPathSegment(parts[0])
		if !ok {
			writeAdminError(w, http.StatusBadRequest, "invalid license id")
			return
		}

		targetPath := "/v1/admin/licenses/" + url.PathEscape(id)
		s.proxyUpstream(w, r, http.MethodDelete, targetPath, nil, false)

	case len(parts) == 2 && r.Method == http.MethodPost && (parts[1] == "revoke" || parts[1] == "unrevoke" || parts[1] == "rotate"):
		id, ok := cleanPathSegment(parts[0])
		if !ok {
			writeAdminError(w, http.StatusBadRequest, "invalid license id")
			return
		}

		targetPath := fmt.Sprintf("/v1/admin/licenses/%s/%s", url.PathEscape(id), parts[1])
		s.proxyUpstream(w, r, http.MethodPost, targetPath, nil, true)

	case len(parts) == 3 && r.Method == http.MethodDelete && parts[1] == "activations":
		id, okID := cleanPathSegment(parts[0])
		mid, okMid := cleanPathSegment(parts[2])
		if !okID || !okMid {
			writeAdminError(w, http.StatusBadRequest, "invalid license or machine id")
			return
		}

		targetPath := fmt.Sprintf("/v1/admin/licenses/%s/activations/%s", url.PathEscape(id), url.PathEscape(mid))
		s.proxyUpstream(w, r, http.MethodDelete, targetPath, nil, false)

	default:
		writeAdminError(w, http.StatusNotFound, "unknown license action")
	}
}

func cleanPathSegment(seg string) (string, bool) {
	if seg == "" || seg == "." || seg == ".." || len(seg) > 256 {
		return "", false
	}

	if strings.ContainsAny(seg, "/\\\x00\r\n") {
		return "", false
	}

	return seg, true
}

func pickQueryParams(vals url.Values, allowed ...string) url.Values {
	out := url.Values{}
	for _, k := range allowed {
		if v := strings.TrimSpace(vals.Get(k)); v != "" {
			out.Set(k, v)
		}
	}

	return out
}

func (s *Server) handleTunnelStatus(w http.ResponseWriter, r *http.Request) {
	connected := s.tunnel == nil || s.tunnel.Alive()

	if connected {
		dialer := net.Dialer{Timeout: 250 * time.Millisecond}
		conn, err := dialer.DialContext(r.Context(), "tcp", s.upstreamHostPort())
		if err != nil {
			connected = false
		} else {
			_ = conn.Close()
		}
	}

	writeAdminJSON(w, http.StatusOK, map[string]any{
		"mode":      s.mode,
		"connected": connected,
	})
}

func (s *Server) upstreamHostPort() string {
	host := s.upstream.Host
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}

	if s.upstream.Scheme == "https" {
		return net.JoinHostPort(host, "443")
	}

	return net.JoinHostPort(host, "80")
}

func (s *Server) proxyUpstream(w http.ResponseWriter, r *http.Request, method, upstreamPath string, query url.Values, forwardBody bool) {
	target := *s.upstream
	basePath := strings.TrimSuffix(s.upstream.Path, "/")
	target.Path = basePath + upstreamPath
	target.RawPath = ""
	if len(query) > 0 {
		target.RawQuery = query.Encode()
	} else {
		target.RawQuery = ""
	}

	var bodyReader io.Reader
	if forwardBody && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyReqBytes+1))
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, "failed to read request body")
			return
		}

		if len(raw) > maxProxyReqBytes {
			writeAdminError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}

		if len(raw) > 0 {
			bodyReader = bytes.NewReader(raw)
		}
	}

	req, err := http.NewRequestWithContext(r.Context(), method, target.String(), bodyReader)
	if err != nil {
		writeAdminError(w, http.StatusInternalServerError, "failed to construct upstream request")
		return
	}

	req.Header.Set("Authorization", "Bearer "+s.adminToken)
	if forwardBody {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(req)
	if err != nil {
		writeAdminError(w, http.StatusBadGateway, "upstream admin API unreachable (check SSH tunnel or GITSPEND_ADMIN_URL)")
		return
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyRespBytes+1))
	if err != nil {
		writeAdminError(w, http.StatusBadGateway, "failed to read upstream response")
		return
	}

	if len(respBody) > maxProxyRespBytes {
		writeAdminError(w, http.StatusBadGateway, "upstream response exceeded size limit")
		return
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	if disp := resp.Header.Get("Content-Disposition"); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}

	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}

func withAdminSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", adminStrictCSP)

		next.ServeHTTP(w, r)
	})
}

func writeAdminError(w http.ResponseWriter, status int, msg string) {
	writeAdminJSON(w, status, map[string]string{"error": msg})
}

func writeAdminJSON(w http.ResponseWriter, status int, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode JSON response"}`))

		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}
