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
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	adminStrictCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	modeSSHTunnel = "ssh_tunnel"
	modeDirect    = "direct"

	maxProxyReqBytes        = 64 << 10 // 64 KiB
	maxProxyRespBytes       = 8 << 20  // 8 MiB
	streamCopyBufSize       = 32 << 10 // 32 KiB
	upstreamTimeout         = 15 * time.Second
	streamChunkWriteTimeout = 30 * time.Second
)

var streamCopyBufPool = sync.Pool{
	New: func() any {
		return new([streamCopyBufSize]byte)
	},
}

//go:embed static/index.html static/app.css static/app.js
var adminStaticFS embed.FS

// Server serves the localhost-only gitspend admin UI and proxies authenticated requests to gitspend-api.
type Server struct {
	upstream     *url.URL
	adminToken   string
	mode         string
	tunnel       *Tunnel
	client       *http.Client
	streamClient *http.Client
	mux          *http.ServeMux
	handler      http.Handler
	boundPort    atomic.Int64
}

// NewServer constructs a hardened localhost admin server targeting upstreamURL with adminToken.
func NewServer(upstreamURL, adminToken, mode string, tunnel *Tunnel) (*Server, error) {
	u, err := validateUpstreamURL(upstreamURL)
	if err != nil {
		return nil, err
	}

	tok := strings.TrimSpace(adminToken)
	if tok == "" {
		return nil, errors.New("admin token is required")
	}

	if mode != modeSSHTunnel && mode != modeDirect {
		mode = modeDirect
	}

	tr := newUpstreamTransport(tunnel, upstreamTimeout)
	checkRedirect := func(*http.Request, []*http.Request) error {
		return errors.New("upstream redirects are disabled")
	}

	httpClient := &http.Client{
		Timeout:       upstreamTimeout,
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}

	// streamClient omits a total-body Timeout so large CSV exports do not abort
	// mid-transfer while Transport.ResponseHeaderTimeout still bounds dial/header wait.
	streamClient := &http.Client{
		Timeout:       0,
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}

	s := &Server{
		upstream:     u,
		adminToken:   tok,
		mode:         mode,
		tunnel:       tunnel,
		client:       httpClient,
		streamClient: streamClient,
		mux:          http.NewServeMux(),
	}
	s.routes()
	s.handler = withAdminSecurityHeaders(s.withLoopbackHostCheck(s.mux))

	return s, nil
}

func newUpstreamTransport(tunnel *Tunnel, responseHeaderTimeout time.Duration) *http.Transport {
	var tr *http.Transport
	if baseTr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = baseTr.Clone()
	} else {
		tr = &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		}
	}

	if responseHeaderTimeout > 0 {
		tr.ResponseHeaderTimeout = responseHeaderTimeout
	}

	if tunnel != nil && tunnel.UnixSocketPath() != "" {
		sockPath := tunnel.UnixSocketPath()
		tr.Proxy = nil
		tr.DialContext = func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: upstreamTimeout}
			return d.DialContext(dialCtx, "unix", sockPath)
		}
	}

	return tr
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

func (s *Server) withLoopbackHostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLoopbackHost(r.Host, s.boundPort.Load()) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeAdminError(w, http.StatusMisdirectedRequest, "forbidden: invalid Host header")
			} else {
				http.Error(w, "invalid Host header", http.StatusMisdirectedRequest)
			}

			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) withCSRFProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) isAllowedOrigin(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return false
	}

	if !isLoopbackHostName(u.Hostname()) {
		return false
	}

	bound := s.boundPort.Load()
	if bound > 0 {
		return u.Port() == strconv.FormatInt(bound, 10)
	}

	if _, reqPort, err := net.SplitHostPort(strings.TrimSpace(reqHost)); err == nil && reqPort != "" {
		return u.Port() == reqPort
	}

	return u.Port() == ""
}

func isAllowedLoopbackHost(rawHost string, boundPort int64) bool {
	hostTrim := strings.TrimSpace(rawHost)
	if hostTrim == "" || strings.ContainsAny(hostTrim, " \t\r\n/\\@") {
		return false
	}

	if boundPort > 0 {
		h, p, err := net.SplitHostPort(hostTrim)
		if err != nil || p != strconv.FormatInt(boundPort, 10) {
			return false
		}

		return isLoopbackHostName(h)
	}

	if h, p, err := net.SplitHostPort(hostTrim); err == nil {
		pn, convErr := strconv.Atoi(p)
		if convErr != nil || pn < 1 || pn > 65535 {
			return false
		}

		return isLoopbackHostName(h)
	}

	if strings.HasPrefix(hostTrim, "[") && strings.HasSuffix(hostTrim, "]") {
		return strings.EqualFold(hostTrim[1:len(hostTrim)-1], "::1")
	}

	return isLoopbackHostName(hostTrim)
}

func isLoopbackHostName(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api")

	switch {
	case p == "/tunnel-status" && r.Method == http.MethodGet:
		s.handleTunnelStatus(w, r)
	case p == "/overview" && r.Method == http.MethodGet:
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/overview", nil, false, false)
	case p == "/licenses" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "q", "status", "limit", "offset")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/licenses", q, false, false)
	case p == "/licenses" && r.Method == http.MethodPost:
		s.proxyUpstream(w, r, http.MethodPost, "/v1/admin/licenses", nil, true, false)
	case p == "/events" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "limit")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/events", q, false, false)
	case p == "/waitlist" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "limit", "offset")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/waitlist", q, false, false)
	case p == "/waitlist.csv" && r.Method == http.MethodGet:
		q := pickQueryParams(r.URL.Query(), "limit", "offset")
		s.proxyUpstream(w, r, http.MethodGet, "/v1/admin/waitlist.csv", q, false, true)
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
		s.proxyUpstream(w, r, http.MethodDelete, targetPath, nil, false, false)

	case len(parts) == 2 && r.Method == http.MethodPost && (parts[1] == "revoke" || parts[1] == "unrevoke" || parts[1] == "rotate"):
		id, ok := cleanPathSegment(parts[0])
		if !ok {
			writeAdminError(w, http.StatusBadRequest, "invalid license id")
			return
		}

		targetPath := fmt.Sprintf("/v1/admin/licenses/%s/%s", url.PathEscape(id), parts[1])
		s.proxyUpstream(w, r, http.MethodPost, targetPath, nil, true, false)

	case len(parts) == 3 && r.Method == http.MethodDelete && parts[1] == "activations":
		id, okID := cleanPathSegment(parts[0])
		mid, okMid := cleanPathSegment(parts[2])
		if !okID || !okMid {
			writeAdminError(w, http.StatusBadRequest, "invalid license or machine id")
			return
		}

		targetPath := fmt.Sprintf("/v1/admin/licenses/%s/activations/%s", url.PathEscape(id), url.PathEscape(mid))
		s.proxyUpstream(w, r, http.MethodDelete, targetPath, nil, false, false)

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
		network := "tcp"
		targetAddr := s.upstreamHostPort()
		if s.tunnel != nil && s.tunnel.UnixSocketPath() != "" {
			network = "unix"
			targetAddr = s.tunnel.UnixSocketPath()
		}

		conn, err := dialer.DialContext(r.Context(), network, targetAddr)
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

func (s *Server) proxyUpstream(w http.ResponseWriter, r *http.Request, method, upstreamPath string, query url.Values, forwardBody, allowStream bool) {
	if s.tunnel != nil && !s.tunnel.Alive() {
		writeAdminError(w, http.StatusBadGateway, "ssh tunnel is not running")
		return
	}

	target := *s.upstream
	basePath := strings.TrimSuffix(s.upstream.Path, "/")
	target.Path = basePath + upstreamPath
	target.RawPath = ""
	target.Fragment = ""
	if len(query) > 0 {
		target.RawQuery = query.Encode()
	} else {
		target.RawQuery = ""
	}

	bodyReader, ok := readProxyRequestBody(w, r, forwardBody)
	if !ok {
		return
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

	client := s.client
	if allowStream {
		client = s.streamClient
	}

	resp, err := client.Do(req)
	if err != nil {
		writeAdminError(w, http.StatusBadGateway, "upstream admin API unreachable (check SSH tunnel or GITSPEND_ADMIN_URL)")
		return
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	if allowStream && isStreamableCSVResponse(resp) {
		streamUpstreamResponse(w, r, resp)
		return
	}

	writeBufferedUpstreamResponse(w, resp)
}

func readProxyRequestBody(w http.ResponseWriter, r *http.Request, forwardBody bool) (io.Reader, bool) {
	if !forwardBody || r.Body == nil {
		return nil, true
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyReqBytes+1))
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "failed to read request body")
		return nil, false
	}

	if len(raw) > maxProxyReqBytes {
		writeAdminError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	}

	if len(raw) == 0 {
		return nil, true
	}

	return bytes.NewReader(raw), true
}

func isStreamableCSVResponse(resp *http.Response) bool {
	if resp == nil || resp.StatusCode != http.StatusOK {
		return false
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if mediaType, _, err := mime.ParseMediaType(ct); err == nil && strings.EqualFold(mediaType, "text/csv") {
			return true
		}
	}

	if disp := resp.Header.Get("Content-Disposition"); disp != "" {
		if dispType, _, err := mime.ParseMediaType(disp); err == nil && strings.EqualFold(dispType, "attachment") {
			return true
		}
	}

	return false
}

func writeBufferedUpstreamResponse(w http.ResponseWriter, resp *http.Response) {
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

func streamUpstreamResponse(w http.ResponseWriter, r *http.Request, resp *http.Response) {
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/csv; charset=utf-8"
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	if disp := resp.Header.Get("Content-Disposition"); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}

	rc := http.NewResponseController(w)
	// Lift http.Server's fixed total-response WriteTimeout so large CSV exports
	// can stream incrementally; per-chunk write deadlines are applied below.
	canSetDeadline := rc.SetWriteDeadline(time.Time{}) == nil

	w.WriteHeader(resp.StatusCode)
	if flushErr := rc.Flush(); flushErr != nil && !errors.Is(flushErr, errors.ErrUnsupported) {
		return
	}

	sw := &streamResponseWriter{
		w:              w,
		rc:             rc,
		canSetDeadline: canSetDeadline,
		chunkTimeout:   streamChunkWriteTimeout,
	}

	bufPtr := getStreamCopyBuf()
	defer putStreamCopyBuf(bufPtr)

	_, err := io.CopyBuffer(sw, readerOnly{resp.Body}, bufPtr[:])
	if err != nil {
		if sw.writeErr != nil || r.Context().Err() != nil {
			return
		}

		// Headers and partial CSV rows are already on the wire, so we must never
		// append a JSON error payload onto the CSV body. Panicking with
		// http.ErrAbortHandler is net/http's documented signal to tear down the
		// downstream connection without logging a panic stack or emitting a
		// terminating chunk, forcing clients to observe an EOF/transport error
		// instead of silently accepting a truncated 200 OK CSV.
		panic(http.ErrAbortHandler)
	}
}

type readerOnly struct {
	io.Reader
}

type streamResponseWriter struct {
	w              http.ResponseWriter
	rc             *http.ResponseController
	canSetDeadline bool
	chunkTimeout   time.Duration
	writeErr       error
}

func (sw *streamResponseWriter) Write(p []byte) (int, error) {
	if sw.canSetDeadline && sw.chunkTimeout > 0 {
		_ = sw.rc.SetWriteDeadline(time.Now().Add(sw.chunkTimeout))
	}

	n, err := sw.w.Write(p)
	if err != nil {
		sw.writeErr = err
		return n, err
	}

	if flushErr := sw.rc.Flush(); flushErr != nil && !errors.Is(flushErr, errors.ErrUnsupported) {
		sw.writeErr = flushErr
		return n, flushErr
	}

	if sw.canSetDeadline {
		_ = sw.rc.SetWriteDeadline(time.Time{})
	}

	return n, nil
}

func getStreamCopyBuf() *[streamCopyBufSize]byte {
	buf, ok := streamCopyBufPool.Get().(*[streamCopyBufSize]byte)
	if !ok || buf == nil {
		return new([streamCopyBufSize]byte)
	}

	return buf
}

func putStreamCopyBuf(buf *[streamCopyBufSize]byte) {
	if buf != nil {
		clear(buf[:])
		streamCopyBufPool.Put(buf)
	}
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
