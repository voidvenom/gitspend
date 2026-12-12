package apiserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/license"
)

const testAdminToken = "0123456789abcdef0123456789abcdef"

type testHarness struct {
	srv      *Server
	store    *Store
	cfg      Config
	pubKey   ed25519.PublicKey
	verifier license.Verifier
	now      time.Time
}

func newTestHarness(t *testing.T, mutateCfg func(*Config)) *testHarness {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}

	seedB64 := base64.StdEncoding.EncodeToString(priv.Seed())
	dbPath := filepath.Join(t.TempDir(), "licenses.db")

	store, err := OpenStore(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	t.Cleanup(func() {
		_ = store.Close()
	})

	cfg := Config{
		PublicAddr:     "127.0.0.1:0",
		AdminAddr:      "127.0.0.1:0",
		DBPath:         dbPath,
		Ed25519SeedB64: seedB64,
		AdminToken:     testAdminToken,
		AllowedOrigins: []string{"https://gitspend.dev", "https://gitspend.pages.dev"},
		Version:        "0.2.0-test",
		Commit:         "abc123",
	}
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	srv, err := NewServer(cfg, store, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	srv.startTime = fixedNow
	srv.now = func() time.Time { return fixedNow }
	srv.activateLimiter.now = func() time.Time { return fixedNow }
	srv.waitlistLimiter.now = func() time.Time { return fixedNow }

	verifier, err := license.NewEd25519Verifier(pub)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	return &testHarness{
		srv:      srv,
		store:    store,
		cfg:      cfg,
		pubKey:   pub,
		verifier: verifier,
		now:      fixedNow,
	}
}

func doJSONReq(t *testing.T, h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}

	req := httptest.NewRequestWithContext(t.Context(), method, target, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	req.RemoteAddr = "203.0.113.10:4242"

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func TestStoreWALAndIdempotentMigrations(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "wal.db")

	s1, err := OpenStore(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("first OpenStore: %v", err)
	}

	var mode string
	if err := s1.db.QueryRowContext(t.Context(), "PRAGMA journal_mode;").Scan(&mode); err != nil {
		t.Fatalf("pragma journal_mode: %v", err)
	}

	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	if err := s1.Close(); err != nil {
		t.Fatalf("close s1: %v", err)
	}

	// Reopening existing DB should apply migrations idempotently.
	s2, err := OpenStore(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("second OpenStore: %v", err)
	}

	defer func() { _ = s2.Close() }()

	if err := s2.PingCheck(t.Context()); err != nil {
		t.Fatalf("PingCheck: %v", err)
	}
}

func TestHealthzAndCORS(t *testing.T) {
	t.Parallel()

	h := newTestHarness(t, nil)

	rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodGet, "/healthz", "", map[string]string{
		"Origin": "https://gitspend.dev",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://gitspend.dev" {
		t.Errorf("Access-Control-Allow-Origin = %q, want https://gitspend.dev", got)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}

	if body["status"] != "ok" || body["db"] != "ok" {
		t.Fatalf("unexpected healthz body: %+v", body)
	}

	// Preflight from disallowed origin omits ACAO.
	preflight := doJSONReq(t, h.srv.PublicHandler(), http.MethodOptions, "/v1/waitlist", "", map[string]string{
		"Origin": "https://evil.example",
	})
	if preflight.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", preflight.Code)
	}

	if got := preflight.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("disallowed origin leaked ACAO: %q", got)
	}
}

func TestActivateDeactivateLimitsAndTokenVerification(t *testing.T) {
	t.Parallel()

	h := newTestHarness(t, nil)

	// Disable limiter exhaustion during functional slot testing by using distinct IPs or large limit.
	h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

	_, err := h.store.CreateLicense(t.Context(), License{
		ID:              "lic_test_1",
		LicenseKey:      "GSP-TEAM-AAAA-BBBB-CCCC",
		HolderEmailHash: hashEmail("lead@acme.dev"),
		HolderLabel:     "l***@acme.dev",
		Tier:            "team",
		Billing:         "monthly",
		MaxActivations:  2,
	})
	if err != nil {
		t.Fatalf("CreateLicense: %v", err)
	}

	// Missing fields -> 400.
	badRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate", `{"license_key":""}`, nil)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("empty key status = %d, want 400", badRec.Code)
	}

	// Unknown key -> 404.
	missRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate", `{"license_key":"GSP-PRO-NOPE-NOPE-NOPE","machine_id":"m1"}`, nil)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing key status = %d, want 404", missRec.Code)
	}

	// Machine 1 activates (slot 1/2).
	rec1 := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-1","machine_label":"laptop","cli_version":"0.2.0"}`, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("activate mach-1 status = %d, want 200 (%s)", rec1.Code, rec1.Body.String())
	}

	var resp1 struct {
		Key             string `json:"key"`
		Algorithm       string `json:"algorithm"`
		Tier            string `json:"tier"`
		ActivationsUsed int    `json:"activations_used"`
		MaxActivations  int    `json:"max_activations"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode activate resp: %v", err)
	}

	if resp1.Algorithm != "ed25519" || resp1.Tier != "team" || resp1.ActivationsUsed != 1 || resp1.MaxActivations != 2 {
		t.Fatalf("unexpected activate resp: %+v", resp1)
	}

	// Verify gs1. token directly with machine_id binding via VerifyTokenForMachine!
	claims, err := license.VerifyTokenForMachine(resp1.Key, h.verifier, h.now, "mach-1")
	if err != nil {
		t.Fatalf("license.VerifyTokenForMachine(mach-1) failed: %v", err)
	}

	if claims.Tier != license.TierTeam || claims.Holder != "l***@acme.dev" || claims.MachineID != "mach-1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	if _, mismatchErr := license.VerifyTokenForMachine(resp1.Key, h.verifier, h.now, "mach-2"); !errors.Is(mismatchErr, license.ErrMachineMismatch) {
		t.Fatalf("expected ErrMachineMismatch when verifying mach-1 cert on mach-2, got: %v", mismatchErr)
	}

	hasTeamSync := false
	for _, f := range claims.Features {
		if f == string(license.FeatureTeamSync) {
			hasTeamSync = true
		}
	}

	if !hasTeamSync {
		t.Fatalf("expected team_sync feature in claims: %+v", claims.Features)
	}

	// Idempotent re-activation on mach-1 stays 1/2.
	rec1Again := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-1","cli_version":"0.2.1"}`, nil)
	if rec1Again.Code != http.StatusOK {
		t.Fatalf("re-activate mach-1 status = %d, want 200", rec1Again.Code)
	}

	// Machine 2 activates (slot 2/2) and receives its own mach-2 bound cert.
	rec2 := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-2"}`, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("activate mach-2 status = %d, want 200", rec2.Code)
	}

	var resp2 struct {
		Key             string `json:"key"`
		ActivationsUsed int    `json:"activations_used"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode activate mach-2 resp: %v", err)
	}

	if resp2.ActivationsUsed != 2 {
		t.Fatalf("mach-2 activations_used = %d, want 2", resp2.ActivationsUsed)
	}

	if _, err := license.VerifyTokenForMachine(resp2.Key, h.verifier, h.now, "mach-2"); err != nil {
		t.Fatalf("mach-2 cert failed verification for mach-2: %v", err)
	}

	if _, mismatchErr := license.VerifyTokenForMachine(resp2.Key, h.verifier, h.now, "mach-1"); !errors.Is(mismatchErr, license.ErrMachineMismatch) {
		t.Fatalf("expected ErrMachineMismatch for mach-2 cert on mach-1, got: %v", mismatchErr)
	}

	// Machine 3 hits slot limit -> 409.
	rec3 := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-3"}`, nil)
	if rec3.Code != http.StatusConflict {
		t.Fatalf("activate mach-3 status = %d, want 409 (%s)", rec3.Code, rec3.Body.String())
	}

	// Deactivate mach-1 -> frees slot (1/2 used).
	deact := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-1"}`, nil)
	if deact.Code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want 200 (%s)", deact.Code, deact.Body.String())
	}

	var deactResp struct {
		Status          string `json:"status"`
		Deactivated     bool   `json:"deactivated"`
		ActivationsUsed int    `json:"activations_used"`
	}
	if err := json.Unmarshal(deact.Body.Bytes(), &deactResp); err != nil {
		t.Fatal(err)
	}

	if !deactResp.Deactivated || deactResp.ActivationsUsed != 1 {
		t.Fatalf("unexpected deactivate response: %+v", deactResp)
	}

	// Now mach-3 can activate cleanly!
	rec3OK := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-AAAA-BBBB-CCCC","machine_id":"mach-3"}`, nil)
	if rec3OK.Code != http.StatusOK {
		t.Fatalf("activate mach-3 after deactivate status = %d, want 200", rec3OK.Code)
	}

	// Expired license -> 403.
	_, err = h.store.CreateLicense(t.Context(), License{
		ID:              "lic_exp",
		LicenseKey:      "GSP-PRO-EXP1-EXP2-EXP3",
		HolderEmailHash: hashEmail("exp@acme.dev"),
		Tier:            "pro",
		Billing:         "monthly",
		ExpiresAt:       h.now.Add(-time.Minute).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}

	expRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-PRO-EXP1-EXP2-EXP3","machine_id":"m-exp"}`, nil)
	if expRec.Code != http.StatusForbidden {
		t.Fatalf("expired license status = %d, want 403", expRec.Code)
	}
}

func TestWaitlistValidationHoneypotAndRateLimits(t *testing.T) {
	t.Parallel()

	h := newTestHarness(t, nil)

	// Honeypot populated -> silent 200, nothing stored in SQLite.
	botRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"bot@spam.example","team_size":"2-5","website":"https://spam.example"}`, nil)
	if botRec.Code != http.StatusOK {
		t.Fatalf("honeypot status = %d, want 200", botRec.Code)
	}

	entries, err := h.store.ListWaitlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 0 {
		t.Fatalf("expected 0 waitlist entries after honeypot, got %d", len(entries))
	}

	// Invalid email -> 400.
	badEmail := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"not-an-email","team_size":"2-5"}`, nil)
	if badEmail.Code != http.StatusBadRequest {
		t.Fatalf("bad email status = %d, want 400", badEmail.Code)
	}

	// Invalid team_size -> 400.
	badSize := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"dev@acme.dev","team_size":"999"}`, nil)
	if badSize.Code != http.StatusBadRequest {
		t.Fatalf("bad team_size status = %d, want 400", badSize.Code)
	}

	// Oversized body (>8KB) -> 413.
	hugeBody := `{"email":"dev@acme.dev","team_size":"2-5","pad":"` + strings.Repeat("a", 9000) + `"}`
	hugeRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist", hugeBody, map[string]string{"X-Real-IP": "198.51.100.66"})
	if hugeRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized waitlist body status = %d, want 413", hugeRec.Code)
	}

	// Rate limit check on waitlist (burst=3 for fixed IP; use a fresh IP).
	ipHeaders := map[string]string{"X-Real-IP": "198.51.100.77"}
	for i := range 3 {
		okRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
			`{"email":"eng@acme.dev","team_size":"6-15"}`, ipHeaders)
		if okRec.Code != http.StatusOK {
			t.Fatalf("waitlist call %d status = %d, want 200 (%s)", i+1, okRec.Code, okRec.Body.String())
		}
	}

	rlRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"eng@acme.dev","team_size":"6-15"}`, ipHeaders)
	if rlRec.Code != http.StatusTooManyRequests {
		t.Fatalf("4th waitlist request status = %d, want 429", rlRec.Code)
	}

	// Duplicate email upsert check.
	okUpdate := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"ENG@ACME.DEV","team_size":"16+"}`, map[string]string{"X-Real-IP": "198.51.100.88"})
	if okUpdate.Code != http.StatusOK {
		t.Fatalf("waitlist update status = %d, want 200", okUpdate.Code)
	}

	entries, err = h.store.ListWaitlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Email != "eng@acme.dev" || entries[0].TeamSize != "16+" {
		t.Fatalf("unexpected waitlist entries: %+v", entries)
	}

	// Activate endpoint rate limit (burst=5).
	actHeaders := map[string]string{"X-Real-IP": "198.51.100.99"}
	for i := range 5 {
		r := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate", `{}`, actHeaders)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("activate burst %d status = %d, want 400", i+1, r.Code)
		}
	}

	actLimited := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate", `{}`, actHeaders)
	if actLimited.Code != http.StatusTooManyRequests {
		t.Fatalf("6th activate request status = %d, want 429", actLimited.Code)
	}

	// Verify context cancellation works cleanly with OpenStore.
	cctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := OpenStore(cctx, filepath.Join(t.TempDir(), "canceled.db")); err == nil {
		t.Fatal("expected error when opening store with canceled context")
	}

	_ = bytes.NewBuffer(nil)
}
