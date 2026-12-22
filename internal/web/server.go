// Package web serves the localhost-only embedded gitspend observability dashboard and JSON APIs.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

const (
	strictCSP    = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	jsonKeyError = "error"
)

//go:embed static/index.html static/app.css static/app.js static/i18n.js
var staticFS embed.FS

// Server serves the local-only gitspend dashboard and JSON APIs.
type Server struct {
	summary     model.ScanSummary
	sessions    []model.Session
	proActive   bool
	mux         *http.ServeMux
	handler     http.Handler
	boundPort   atomic.Int64
	onListen    atomic.Pointer[func(int)]
	planChecker atomic.Pointer[func(context.Context) bool]
}

// NewServer creates a configured HTTP handler for the embedded UI and JSON endpoints.
func NewServer(summary model.ScanSummary, sessions []model.Session, proActive bool) *Server {
	s := &Server{
		summary:   summary,
		sessions:  sessions,
		proActive: proActive,
		mux:       http.NewServeMux(),
	}
	s.routes()
	s.handler = withSecurityHeaders(s.withLoopbackHostCheck(s.mux))

	return s
}

// SetOnListen registers an optional callback invoked with the bound TCP port right after the listener opens.
func (s *Server) SetOnListen(fn func(port int)) {
	if fn == nil {
		s.onListen.Store(nil)
		return
	}

	s.onListen.Store(&fn)
}

// SetPlanChecker registers an optional callback consulted by /api/plan to re-check Pro entitlement.
func (s *Server) SetPlanChecker(fn func(context.Context) bool) {
	if fn == nil {
		s.planChecker.Store(nil)
		return
	}

	s.planChecker.Store(&fn)
}

// BoundPort returns the active TCP port once Serve has bound a listener (0 otherwise).
func (s *Server) BoundPort() int {
	return int(s.boundPort.Load())
}

// Handler returns the root HTTP handler wrapped with security headers.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) routes() {
	sub, err := fs.Sub(staticFS, "static")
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

	s.mux.HandleFunc("/api/summary", s.handleSummary)
	s.mux.HandleFunc("/api/repos", s.handleRepos)
	s.mux.HandleFunc("/api/waste", s.handleWaste)
	s.mux.HandleFunc("/api/sessions", s.handleSessions)
	s.mux.HandleFunc("/api/plan", s.handlePlan)
}

func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	if !s.requireGET(w, r) {
		return
	}

	proActive := s.proActive
	if fnPtr := s.planChecker.Load(); fnPtr != nil && *fnPtr != nil {
		proActive = (*fnPtr)(r.Context())
	}

	writeJSON(w, http.StatusOK, map[string]bool{"pro_active": proActive})
}

func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	if !s.requireGET(w, r) {
		return
	}

	writeJSON(w, http.StatusOK, s.summary)
}

func (s *Server) handleRepos(w http.ResponseWriter, r *http.Request) {
	if !s.requireGET(w, r) {
		return
	}

	query := r.URL.Query()
	agentFilter := strings.ToLower(strings.TrimSpace(query.Get("agent")))
	repoFilter := strings.ToLower(strings.TrimSpace(query.Get("repo")))
	q := strings.ToLower(strings.TrimSpace(query.Get("q")))

	repos := make([]model.RepoSummary, 0, len(s.summary.Repos))
	for _, rp := range s.summary.Repos {
		if !matchRepoFilter(rp.RepoName, string(rp.TopAgent), agentFilter, repoFilter, q, "") {
			continue
		}

		repos = append(repos, rp)
	}

	branches := make([]model.BranchSummary, 0, len(s.summary.Branches))
	for _, br := range s.summary.Branches {
		if !matchRepoFilter(br.RepoName, string(br.TopAgent), agentFilter, repoFilter, q, br.Branch) {
			continue
		}

		branches = append(branches, br)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"repos":    repos,
		"branches": branches,
	})
}

func matchRepoFilter(repoName, topAgent, agentFilter, repoFilter, q, branch string) bool {
	if agentFilter != "" && !strings.EqualFold(topAgent, agentFilter) {
		return false
	}

	if repoFilter != "" && !strings.Contains(strings.ToLower(repoName), repoFilter) {
		return false
	}

	if q != "" {
		hay := strings.ToLower(repoName + " " + branch + " " + topAgent)
		if !strings.Contains(hay, q) {
			return false
		}
	}

	return true
}

func (s *Server) handleWaste(w http.ResponseWriter, r *http.Request) {
	if !s.requireGET(w, r) {
		return
	}

	query := r.URL.Query()
	agentFilter := strings.ToLower(strings.TrimSpace(query.Get("agent")))
	repoFilter := strings.ToLower(strings.TrimSpace(query.Get("repo")))
	sevFilter := strings.ToLower(strings.TrimSpace(query.Get("severity")))
	q := strings.ToLower(strings.TrimSpace(query.Get("q")))

	filtered := make([]model.Session, 0, len(s.summary.TopWasteSessions))
	for _, sess := range s.summary.TopWasteSessions {
		if !matchSessionFilters(sess, agentFilter, repoFilter, "", q, false, "") {
			continue
		}

		if sevFilter != "" && !sessionHasSeverity(sess, sevFilter) {
			continue
		}

		filtered = append(filtered, sess)
	}

	writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireGET(w, r) {
		return
	}

	query := r.URL.Query()
	agentFilter := strings.ToLower(strings.TrimSpace(query.Get("agent")))
	repoFilter := strings.ToLower(strings.TrimSpace(query.Get("repo")))
	branchFilter := strings.ToLower(strings.TrimSpace(query.Get("branch")))
	dateFilter := strings.TrimSpace(query.Get("date"))
	wasteOnlyRaw := strings.ToLower(strings.TrimSpace(query.Get("waste_only")))
	wasteOnly := wasteOnlyRaw == "1" || wasteOnlyRaw == "true"
	q := strings.ToLower(strings.TrimSpace(query.Get("q")))

	filtered := make([]model.Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		if !matchSessionFilters(sess, agentFilter, repoFilter, branchFilter, q, wasteOnly, dateFilter) {
			continue
		}

		filtered = append(filtered, sess)
	}

	writeJSON(w, http.StatusOK, filtered)
}

func matchSessionFilters(sess model.Session, agentFilter, repoFilter, branchFilter, q string, wasteOnly bool, dateFilter string) bool {
	if agentFilter != "" && !strings.EqualFold(string(sess.Agent), agentFilter) {
		return false
	}

	if repoFilter != "" && !strings.Contains(strings.ToLower(sess.RepoName), repoFilter) {
		return false
	}

	if branchFilter != "" && !strings.Contains(strings.ToLower(sess.GitBranch), branchFilter) {
		return false
	}

	if wasteOnly && len(sess.WasteSignals) == 0 {
		return false
	}

	if dateFilter != "" {
		ref := sess.EndTime
		if ref.IsZero() {
			ref = sess.StartTime
		}

		if ref.IsZero() || ref.Local().Format("2006-01-02") != dateFilter {
			return false
		}
	}

	if q != "" {
		hay := strings.ToLower(sess.RepoName + " " + sess.GitBranch + " " + sess.PrimaryModel + " " + string(sess.Agent))
		if !strings.Contains(hay, q) {
			return false
		}
	}

	return true
}

func sessionHasSeverity(sess model.Session, sev string) bool {
	for _, sig := range sess.WasteSignals {
		if strings.EqualFold(sig.Severity, sev) {
			return true
		}
	}

	return false
}

func (s *Server) requireGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{jsonKeyError: "method not allowed"})

		return false
	}

	if fetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); fetchSite != "" &&
		fetchSite != "same-origin" && fetchSite != "none" {
		writeJSON(w, http.StatusForbidden, map[string]string{jsonKeyError: "forbidden: cross-site request blocked"})
		return false
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !s.isAllowedOrigin(origin, r.Host) {
		writeJSON(w, http.StatusForbidden, map[string]string{jsonKeyError: "forbidden: invalid Origin header"})
		return false
	}

	return true
}

func (s *Server) withLoopbackHostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLoopbackHost(r.Host, s.boundPort.Load()) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusMisdirectedRequest, map[string]string{jsonKeyError: "forbidden: invalid Host header"})
			} else {
				http.Error(w, "invalid Host header", http.StatusMisdirectedRequest)
			}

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

// ListenAndServe binds strictly to 127.0.0.1:<port> so local metrics stay local.
func (s *Server) ListenAndServe(port int) error {
	return s.Serve(context.Background(), port)
}

// Serve binds strictly to 127.0.0.1:<port> with hardened timeouts and shuts down gracefully when ctx is canceled.
func (s *Server) Serve(ctx context.Context, port int) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 0 and 65535", port)
	}

	if ctx == nil {
		ctx = context.Background()
	}

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	var lc net.ListenConfig

	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.boundPort.Store(int64(tcpAddr.Port))
	}

	if fnPtr := s.onListen.Load(); fnPtr != nil && *fnPtr != nil {
		(*fnPtr)(int(s.boundPort.Load()))
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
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

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", strictCSP)

		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode response"}`))

		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}
