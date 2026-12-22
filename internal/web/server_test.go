package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func webTestFixture() (model.ScanSummary, []model.Session) {
	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	sessions := []model.Session{
		{
			ID:                "s1",
			Agent:             model.AgentCodex,
			RepoName:          "gitspend",
			GitBranch:         "main",
			PrimaryModel:      "gpt-5.3-codex",
			StartTime:         now.Add(-30 * time.Minute),
			EndTime:           now,
			CostUSD:           4.50,
			EstimatedWasteUSD: 2.10,
			LinesAdded:        120,
			LinesRemoved:      30,
			WasteSignals: []model.WasteSignal{
				{
					Kind:              "error_loop",
					Severity:          "high",
					Title:             "Tool Error Loop",
					Detail:            "15 errors",
					EstimatedWasteUSD: 2.10,
					Tip:               "Stop after 3 retries",
				},
			},
		},
		{
			ID:           "s2",
			Agent:        model.AgentClaude,
			RepoName:     "api-gateway",
			GitBranch:    "feat/cache",
			PrimaryModel: "claude-sonnet-4-5",
			StartTime:    now.Add(-25 * time.Hour),
			EndTime:      now.Add(-24 * time.Hour),
			CostUSD:      2.25,
			LinesAdded:   80,
			LinesRemoved: 10,
		},
		{
			ID:                "s3",
			Agent:             model.AgentOpenCode,
			RepoName:          "gitspend",
			GitBranch:         "feat/tui",
			PrimaryModel:      "gemini-2.5-pro",
			StartTime:         now.Add(-2 * time.Hour),
			EndTime:           now.Add(-1 * time.Hour),
			CostUSD:           1.80,
			EstimatedWasteUSD: 0.45,
			WasteSignals: []model.WasteSignal{
				{
					Kind:              "low_cache_hit",
					Severity:          "medium",
					Title:             "Cache Miss Tax",
					Detail:            "25% cache hit",
					EstimatedWasteUSD: 0.45,
					Tip:               "Keep prefix steady",
				},
			},
		},
	}

	sum := model.ScanSummary{
		GeneratedAt:       now,
		Days:              30,
		SessionCount:      len(sessions),
		TotalCostUSD:      8.55,
		EstimatedWasteUSD: 2.55,
		WasteRatio:        2.55 / 8.55,
		Repos: []model.RepoSummary{
			{RepoName: "gitspend", Sessions: 2, CostUSD: 6.30, EstimatedWasteUSD: 2.55, TopAgent: model.AgentCodex},
			{RepoName: "api-gateway", Sessions: 1, CostUSD: 2.25, TopAgent: model.AgentClaude},
		},
		Branches: []model.BranchSummary{
			{RepoName: "gitspend", Branch: "main", Sessions: 1, CostUSD: 4.50, EstimatedWasteUSD: 2.10, TopAgent: model.AgentCodex},
			{RepoName: "api-gateway", Branch: "feat/cache", Sessions: 1, CostUSD: 2.25, TopAgent: model.AgentClaude},
			{RepoName: "gitspend", Branch: "feat/tui", Sessions: 1, CostUSD: 1.80, EstimatedWasteUSD: 0.45, TopAgent: model.AgentOpenCode},
		},
		TopWasteSessions: []model.Session{sessions[0], sessions[2]},
	}

	return sum, sessions
}

func webReq(t *testing.T, method, path string) *http.Request {
	t.Helper()
	return httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1:7420"+path, nil)
}

func assertSecurityHeaders(t *testing.T, h http.Header, isAPI bool) {
	t.Helper()
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", got)
	}
	if got := h.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("expected X-Frame-Options=DENY, got %q", got)
	}
	if got := h.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("expected Referrer-Policy=no-referrer, got %q", got)
	}

	csp := h.Get("Content-Security-Policy")
	if csp == "" || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("expected strict CSP header, got %q", csp)
	}
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP must not contain unsafe-inline or unsafe-eval: %q", csp)
	}

	if isAPI {
		if cc := h.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control=no-store on API response, got %q", cc)
		}
	}
}

func TestWebDashboardStaticAssetsAndHeaders(t *testing.T) {
	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, false)

	assets := []struct {
		path string
		want string
	}{
		{"/", "gitspend"},
		{"/app.css", "--bg"},
		{"/app.js", "/api/summary"},
		{"/i18n.js", "GITSPEND_I18N"},
	}

	for _, tc := range assets {
		req := webReq(t, http.MethodGet, tc.path)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d", tc.path, rec.Code)
		}
		assertSecurityHeaders(t, rec.Header(), false)
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("expected %q in response body of %s", tc.want, tc.path)
		}
	}

	// Non-GET/HEAD should be rejected.
	postReq := webReq(t, http.MethodPost, "/api/summary")
	postRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /api/summary, got %d", postRec.Code)
	}
}

func TestWebAPISummaryReposWasteAndSessionFilters(t *testing.T) {
	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, false)

	// /api/summary
	recSum := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recSum, webReq(t, http.MethodGet, "/api/summary"))
	if recSum.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/summary, got %d", recSum.Code)
	}
	assertSecurityHeaders(t, recSum.Header(), true)
	var gotSum model.ScanSummary
	if err := json.Unmarshal(recSum.Body.Bytes(), &gotSum); err != nil {
		t.Fatal(err)
	}
	if gotSum.TotalCostUSD != 8.55 || gotSum.SessionCount != 3 {
		t.Fatalf("unexpected /api/summary payload: %+v", gotSum)
	}

	// /api/repos unfiltered and filtered
	recRepos := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recRepos, webReq(t, http.MethodGet, "/api/repos?agent=claude"))
	if recRepos.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/repos, got %d", recRepos.Code)
	}
	assertSecurityHeaders(t, recRepos.Header(), true)
	var reposPayload struct {
		Repos    []model.RepoSummary   `json:"repos"`
		Branches []model.BranchSummary `json:"branches"`
	}
	if err := json.Unmarshal(recRepos.Body.Bytes(), &reposPayload); err != nil {
		t.Fatal(err)
	}
	if len(reposPayload.Repos) != 1 || reposPayload.Repos[0].RepoName != "api-gateway" {
		t.Fatalf("expected 1 claude repo (api-gateway), got %+v", reposPayload.Repos)
	}
	if len(reposPayload.Branches) != 1 || reposPayload.Branches[0].Branch != "feat/cache" {
		t.Fatalf("expected 1 claude branch (feat/cache), got %+v", reposPayload.Branches)
	}

	// /api/waste severity + repo filter
	recWaste := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recWaste, webReq(t, http.MethodGet, "/api/waste?severity=high&repo=gitspend"))
	if recWaste.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/waste, got %d", recWaste.Code)
	}
	assertSecurityHeaders(t, recWaste.Header(), true)
	var wasteOut []model.Session
	if err := json.Unmarshal(recWaste.Body.Bytes(), &wasteOut); err != nil {
		t.Fatal(err)
	}
	if len(wasteOut) != 1 || wasteOut[0].ID != "s1" {
		t.Fatalf("expected only s1 on high severity waste filter, got %+v", wasteOut)
	}

	// /api/sessions query filters
	cases := []struct {
		name     string
		url      string
		wantIDs  []string
		wantJSON string
	}{
		{"all", "/api/sessions", []string{"s1", "s2", "s3"}, ""},
		{"agent", "/api/sessions?agent=codex", []string{"s1"}, ""},
		{"repo+branch", "/api/sessions?repo=gitspend&branch=feat/tui", []string{"s3"}, ""},
		{"waste_only", "/api/sessions?waste_only=1", []string{"s1", "s3"}, ""},
		{"q_search", "/api/sessions?q=sonnet", []string{"s2"}, ""},
		{"date", "/api/sessions?date=" + sessions[0].EndTime.Local().Format("2006-01-02"), []string{"s1", "s3"}, ""},
		{"empty_not_null", "/api/sessions?agent=nonexistent", nil, "[]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, webReq(t, http.MethodGet, tc.url))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 on %s, got %d", tc.url, rec.Code)
			}
			assertSecurityHeaders(t, rec.Header(), true)

			if tc.wantJSON != "" && strings.TrimSpace(rec.Body.String()) != tc.wantJSON {
				t.Fatalf("expected raw JSON %s, got %s", tc.wantJSON, rec.Body.String())
			}

			var out []model.Session
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if len(out) != len(tc.wantIDs) {
				t.Fatalf("url %s: expected %d sessions %v, got %d", tc.url, len(tc.wantIDs), tc.wantIDs, len(out))
			}
			for i, wantID := range tc.wantIDs {
				if out[i].ID != wantID {
					t.Fatalf("url %s: index %d expected %s, got %s", tc.url, i, wantID, out[i].ID)
				}
			}
		})
	}
}

func TestDashboardPlanReturnsOnlyProEntitlement(t *testing.T) {
	t.Parallel()
	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, true)
	rec := httptest.NewRecorder()

	srv.Handler().ServeHTTP(rec, webReq(t, http.MethodGet, "/api/plan"))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"pro_active":true}` {
		t.Fatalf("unexpected plan response, HTTP %d: %s", rec.Code, rec.Body.String())
	}
	assertSecurityHeaders(t, rec.Header(), true)

	req := webReq(t, http.MethodGet, "/api/plan")
	req.Header.Set("Origin", "https://example.org")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin plan request got HTTP %d, want 403", rec.Code)
	}
}

func TestWebServerServeGracefulShutdownAndPortValidation(t *testing.T) {
	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, false)

	if err := srv.Serve(context.Background(), -1); err == nil {
		t.Fatalf("expected error on negative port")
	}
	if err := srv.Serve(context.Background(), 70000); err == nil {
		t.Fatalf("expected error on port > 65535")
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ctx, 0)
	}()

	time.Sleep(40 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("expected clean nil on graceful shutdown, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("server did not shut down within 3s")
	}
}

func TestWebHostAllowlistAndFetchMetadataAndNoSessionTitle(t *testing.T) {
	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, false)
	srv.boundPort.Store(7420)

	for _, badHost := range []string{"attacker.invalid", "attacker.invalid:7420", "127.0.0.1.evil.com:7420", "127.0.0.1:9999", ""} {
		req := webReq(t, http.MethodGet, "/api/sessions")
		req.Host = badHost
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("Host %q status = %d, want 421", badHost, rec.Code)
		}
	}

	for _, okHost := range []string{"127.0.0.1:7420", "localhost:7420", "[::1]:7420"} {
		req := webReq(t, http.MethodGet, "/api/sessions")
		req.Host = okHost
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Host %q status = %d, want 200", okHost, rec.Code)
		}
	}

	crossSite := webReq(t, http.MethodGet, "/api/sessions")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	recCross := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recCross, crossSite)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site GET status = %d, want 403", recCross.Code)
	}

	for _, badOrigin := range []string{"https://evil.example", "http://127.0.0.1:9999"} {
		req := webReq(t, http.MethodGet, "/api/sessions")
		req.Header.Set("Origin", badOrigin)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("bad Origin %q GET status = %d, want 403", badOrigin, rec.Code)
		}
	}

	for _, ep := range []string{"/api/sessions", "/api/waste"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, webReq(t, http.MethodGet, ep))
		if rec.Code != http.StatusOK {
			t.Fatalf("endpoint %s status = %d", ep, rec.Code)
		}
		var rows []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if _, hasTitle := row["title"]; hasTitle {
				t.Fatalf("endpoint %s unexpectedly serialized session title: %+v", ep, row)
			}
		}
	}
}

func TestWebServerSetOnListenCalledOnlyAfterBind(t *testing.T) {
	t.Parallel()

	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, false)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	gotPort := make(chan int, 1)
	srv.SetOnListen(func(port int) {
		gotPort <- port
		cancel()
	})

	if err := srv.Serve(ctx, 0); err != nil {
		t.Fatalf("Serve(0) failed: %v", err)
	}

	select {
	case p := <-gotPort:
		if p <= 0 {
			t.Fatalf("expected bound port > 0, got %d", p)
		}
	default:
		t.Fatal("expected SetOnListen callback to run after bind")
	}
}

func TestWebServerPlanCheckerUpdatesDynamically(t *testing.T) {
	t.Parallel()

	sum, sessions := webTestFixture()
	srv := NewServer(sum, sessions, true)

	active := true
	srv.SetPlanChecker(func(context.Context) bool { return active })

	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, webReq(t, http.MethodGet, "/api/plan"))
	if strings.TrimSpace(rec1.Body.String()) != `{"pro_active":true}` {
		t.Fatalf("before revoke = %s", rec1.Body.String())
	}

	active = false
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, webReq(t, http.MethodGet, "/api/plan"))
	if strings.TrimSpace(rec2.Body.String()) != `{"pro_active":false}` {
		t.Fatalf("after revoke = %s", rec2.Body.String())
	}
}
