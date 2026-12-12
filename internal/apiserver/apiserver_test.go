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
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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

	_, priv, err := ed25519.GenerateKey(rand.Reader)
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
	srv.healthLimiter.now = func() time.Time { return fixedNow }
	srv.polarLimiter.now = func() time.Time { return fixedNow }

	verifier, err := license.NewEd25519Verifier(cfg.publicKey)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	return &testHarness{
		srv:      srv,
		store:    store,
		cfg:      cfg,
		pubKey:   cfg.publicKey,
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

	req.RemoteAddr = "127.0.0.1:4242"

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

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(dbPath)
		if statErr != nil {
			t.Fatal(statErr)
		}

		if info.Mode().Perm() != 0o600 {
			t.Fatalf("SQLite db mode = %#o, want 0600", info.Mode().Perm())
		}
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

	// Deactivate mach-1 via signed device-bound gs1 token -> frees slot (1/2 used).
	// Tampered, wrong-machine, or unbound tokens must be rejected with 403.
	badDeact := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
		`{"token":"`+resp1.Key+`","machine_id":"mach-2"}`, nil)
	if badDeact.Code != http.StatusForbidden {
		t.Fatalf("wrong-machine token deactivate status = %d, want 403", badDeact.Code)
	}

	unboundTok, err := h.srv.signLicenseToken(License{ID: "lic_test_1", Tier: "team", HolderLabel: "l***@acme.dev"}, "")
	if err != nil {
		t.Fatal(err)
	}

	unboundDeact := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
		`{"token":"`+unboundTok+`","machine_id":"mach-1"}`, nil)
	if unboundDeact.Code != http.StatusForbidden {
		t.Fatalf("unbound token deactivate status = %d, want 403", unboundDeact.Code)
	}

	deact := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
		`{"token":"`+resp1.Key+`","machine_id":"mach-1"}`, nil)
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

	entries, totalWL, err := h.store.ListWaitlist(t.Context(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}

	if totalWL != 0 || len(entries) != 0 {
		t.Fatalf("expected 0 waitlist entries after honeypot, got %d (%d)", len(entries), totalWL)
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

	entries, totalWL, err = h.store.ListWaitlist(t.Context(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}

	if totalWL != 1 || len(entries) != 1 || entries[0].Email != "eng@acme.dev" || entries[0].TeamSize != "16+" {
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

func TestRateLimiterTrustedProxyEvictionIPv6AndWaitlistCap(t *testing.T) {
	t.Parallel()

	// 1. Untrusted RemoteAddr cannot spoof X-Real-IP or X-Forwarded-For.
	h := newTestHarness(t, nil)
	for i := range 3 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/waitlist",
			strings.NewReader(`{"email":"a@acme.dev","team_size":"2-5"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Real-IP", "198.51.100."+strconv.Itoa(i+1))
		req.Header.Set("X-Forwarded-For", "198.51.100."+strconv.Itoa(i+10))
		req.RemoteAddr = "203.0.113.55:1234"
		rec := httptest.NewRecorder()
		h.srv.PublicHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("untrusted call %d status = %d, want 200", i+1, rec.Code)
		}
	}

	spoofReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/waitlist",
		strings.NewReader(`{"email":"a@acme.dev","team_size":"2-5"}`))
	spoofReq.Header.Set("Content-Type", "application/json")
	spoofReq.Header.Set("X-Real-IP", "198.51.100.250")
	spoofReq.RemoteAddr = "203.0.113.55:9999"
	spoofRec := httptest.NewRecorder()
	h.srv.PublicHandler().ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when untrusted peer spoofs X-Real-IP, got %d", spoofRec.Code)
	}

	// 2. Trusted loopback honors rightmost untrusted X-Forwarded-For and buckets IPv6 /64 together.
	for i := range 3 {
		rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
			`{"email":"v6@acme.dev","team_size":"2-5"}`, map[string]string{
				"X-Forwarded-For": "198.51.100.9, 2001:db8:abcd:1::" + strconv.Itoa(i+1) + ", 127.0.0.1",
			})
		if rec.Code != http.StatusOK {
			t.Fatalf("ipv6 /64 call %d status = %d, want 200", i+1, rec.Code)
		}
	}

	v6Blocked := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"v6@acme.dev","team_size":"2-5"}`, map[string]string{
			"X-Forwarded-For": "198.51.100.99, 2001:db8:abcd:1::ffff",
		})
	if v6Blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected same IPv6 /64 to be throttled (429), got %d", v6Blocked.Code)
	}

	// 3. Bucket eviction removes oldest idle entries without wiping newer active/throttled IPs.
	now := h.now
	lim := newIPRateLimiterWithCap(10, 1, 8, func() time.Time { return now })
	for i := range 7 {
		_ = lim.allow("192.0.2." + strconv.Itoa(i+1))
		now = now.Add(time.Millisecond)
	}
	if !lim.allow("198.0.2.99") {
		t.Fatal("expected first call for 198.0.2.99 to succeed")
	}
	if lim.allow("198.0.2.99") {
		t.Fatal("expected second call for 198.0.2.99 to be throttled")
	}
	// Adding a few new IPs triggers oldest-entry eviction (192.0.2.1...), while newer throttled 198.0.2.99 stays throttled.
	for i := range 3 {
		now = now.Add(time.Millisecond)
		_ = lim.allow("192.0.2." + strconv.Itoa(i+50))
	}
	if lim.allow("198.0.2.99") {
		t.Fatal("eviction must not wipe newer throttled IP")
	}

	// 4. Waitlist global row cap returns 503 on overflow while allowing existing email updates.
	hCap := newTestHarness(t, func(c *Config) {
		c.MaxWaitlistRows = 2
	})
	hCap.srv.waitlistLimiter = newIPRateLimiter(100, 100, hCap.srv.now)

	for _, email := range []string{"u1@acme.dev", "u2@acme.dev"} {
		rec := doJSONReq(t, hCap.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
			`{"email":"`+email+`","team_size":"2-5"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("insert %s status = %d", email, rec.Code)
		}
	}

	upd := doJSONReq(t, hCap.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"u1@acme.dev","team_size":"16+"}`, nil)
	if upd.Code != http.StatusOK {
		t.Fatalf("existing email update at cap status = %d, want 200", upd.Code)
	}

	fullRec := doJSONReq(t, hCap.srv.PublicHandler(), http.MethodPost, "/v1/waitlist",
		`{"email":"u3@acme.dev","team_size":"2-5"}`, nil)
	if fullRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("waitlist overflow status = %d, want 503", fullRec.Code)
	}

	// 5. /healthz has rate limit.
	hHealth := newTestHarness(t, nil)
	hHealth.srv.healthLimiter = newIPRateLimiter(60, 2, hHealth.srv.now)
	for range 2 {
		if r := doJSONReq(t, hHealth.srv.PublicHandler(), http.MethodGet, "/healthz", "", nil); r.Code != http.StatusOK {
			t.Fatalf("healthz status = %d", r.Code)
		}
	}
	if r := doJSONReq(t, hHealth.srv.PublicHandler(), http.MethodGet, "/healthz", "", nil); r.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd healthz status = %d, want 429", r.Code)
	}
}

// TEST-ONLY, NON-PRODUCTION golden constants for legacy macOS/Windows slot migration & deactivation tests.
// Never use these test values in production builds or real user licenses.
const (
	goldenTestOnlyEd25519SeedB64 = "Z2l0c3BlbmQtdGVzdC1vbmx5LWdvbGRlbi1zZWVkMDE="

	goldenLegacyMacID      = "7a83483e0a223c68558684cc2d7bd73b3a11def9b2a4e540219b3fb7b25945d9"
	goldenUpgradedMacID    = "2e80984230bde05af12a37c5326650e79252b390f697b698a25c0fb81f711433"
	goldenOtherMacID       = "4424c9daf65e15b416e536f05ea289b4ea885d043797385b7776c7314ad5af62"
	goldenOtherLegacyMacID = "3ead51b377056f99fc04821235f9957354e3aa461d9d7f55f579d6381ab84bfe"
	goldenLegacyWinID      = "7238102fa7049cadd5bfb2b3562d6ddffa2c064d82fd60cf027fab9187190f9c"
	goldenUpgradedWinID    = "dcc218e1f2545bd502fe065de84996c4ccd442802becdf330000eb2a9804547e"

	goldenLegacyMacToken         = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19sZWdhY3kiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoibWFjQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6IjdhODM0ODNlMGEyMjNjNjg1NTg2ODRjYzJkN2JkNzNiM2ExMWRlZjliMmE0ZTU0MDIxOWIzZmI3YjI1OTQ1ZDkiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTExVDEyOjAwOjAwWiJ9.smUmpX9s3IHSVzMuaKaXugPdO0jeOxu5IJ34fNZUJB1fpOdK6DMC5sdfndfZGYC6WhdKFjsPifsfkEUSHu3ICw"
	goldenTamperedLegacyMacToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19sZWdhY3kiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoibWFjQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6IjdhODM0ODNlMGEyMjNjNjg1NTg2ODRjYzJkN2JkNzNiM2ExMWRlZjliMmE0ZTU0MDIxOWIzZmI3YjI1OTQ1ZDkiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTExVDEyOjAwOjAwWiJ9.tmUmpX9s3IHSVzMuaKaXugPdO0jeOxu5IJ34fNZUJB1fpOdK6DMC5sdfndfZGYC6WhdKFjsPifsfkEUSHu3ICw"
)

func TestLegacyMachineIDSlotMigrationAndDeactivate(t *testing.T) {
	t.Parallel()

	t.Run("activate migrates full 1/1 legacy slot in place without 409", func(t *testing.T) {
		t.Parallel()

		h := newTestHarness(t, nil)
		h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

		_, err := h.store.CreateLicense(t.Context(), License{
			ID:              "lic_mig_1",
			LicenseKey:      "GSP-PRO-MIG1-MIG2-MIG3",
			HolderEmailHash: hashEmail("mac@acme.dev"),
			HolderLabel:     "m***@acme.dev",
			Tier:            "pro",
			Billing:         "one_time",
			MaxActivations:  1,
		})
		if err != nil {
			t.Fatalf("CreateLicense: %v", err)
		}

		// Step 1: Pre-upgrade macOS client activates using golden legacy empty-OS-ID fingerprint (1/1 full).
		recLegacy := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-MIG1-MIG2-MIG3","machine_id":"`+goldenLegacyMacID+`","machine_label":"darwin-arm64","cli_version":"0.1.9"}`, nil)
		if recLegacy.Code != http.StatusOK {
			t.Fatalf("legacy activate status = %d, want 200 (%s)", recLegacy.Code, recLegacy.Body.String())
		}

		// Step 2: Different machine with non-matching legacy_machine_id still hits 409 on full 1/1 license.
		recOther := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-MIG1-MIG2-MIG3","machine_id":"`+goldenOtherMacID+`","legacy_machine_id":"`+goldenOtherLegacyMacID+`"}`, nil)
		if recOther.Code != http.StatusConflict {
			t.Fatalf("other machine activate status = %d, want 409 (%s)", recOther.Code, recOther.Body.String())
		}

		// Step 3: Upgraded macOS client activates with golden IOPlatformUUID ID + legacy_machine_id -> migrates in place!
		recUpgrade := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-MIG1-MIG2-MIG3","machine_id":"`+goldenUpgradedMacID+`","legacy_machine_id":"`+goldenLegacyMacID+`","machine_label":"darwin-arm64","cli_version":"0.2.0"}`, nil)
		if recUpgrade.Code != http.StatusOK {
			t.Fatalf("upgraded activate status = %d, want 200 (%s)", recUpgrade.Code, recUpgrade.Body.String())
		}

		var upResp struct {
			Key             string `json:"key"`
			ActivationsUsed int    `json:"activations_used"`
			MaxActivations  int    `json:"max_activations"`
		}
		if err := json.Unmarshal(recUpgrade.Body.Bytes(), &upResp); err != nil {
			t.Fatalf("decode upgrade resp: %v", err)
		}

		if upResp.ActivationsUsed != 1 || upResp.MaxActivations != 1 {
			t.Fatalf("expected 1/1 after in-place migration, got %d/%d", upResp.ActivationsUsed, upResp.MaxActivations)
		}

		claims, err := license.VerifyTokenForMachine(upResp.Key, h.verifier, h.now, goldenUpgradedMacID)
		if err != nil {
			t.Fatalf("new token must verify strictly against upgraded machine_id: %v", err)
		}

		if claims.MachineID != goldenUpgradedMacID {
			t.Fatalf("new token MachineID = %q, want %q", claims.MachineID, goldenUpgradedMacID)
		}

		if _, err := license.VerifyTokenForMachine(upResp.Key, h.verifier, h.now, goldenLegacyMacID); !errors.Is(err, license.ErrMachineMismatch) {
			t.Fatalf("new token should be bound to upgraded ID, not legacy ID: err=%v", err)
		}

		stored, err := h.store.GetLicenseByID(t.Context(), "lic_mig_1")
		if err != nil {
			t.Fatalf("GetLicenseByID: %v", err)
		}

		if len(stored.Activations) != 1 || stored.Activations[0].MachineID != goldenUpgradedMacID || stored.Activations[0].CLIVersion != "0.2.0" {
			t.Fatalf("expected single migrated activation row for %s, got %+v", goldenUpgradedMacID, stored.Activations)
		}
	})

	t.Run("deactivate frees legacy slot via frozen golden legacy token and rejects tampered/wrong IDs with 403", func(t *testing.T) {
		t.Parallel()

		h := newTestHarness(t, func(cfg *Config) {
			cfg.Ed25519SeedB64 = goldenTestOnlyEd25519SeedB64
		})
		h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

		_, err := h.store.CreateLicense(t.Context(), License{
			ID:              "lic_mac_legacy",
			LicenseKey:      "GSP-PRO-DTOK-DTOK-DTOK",
			HolderEmailHash: hashEmail("tok@acme.dev"),
			HolderLabel:     "t***@acme.dev",
			Tier:            "pro",
			Billing:         "one_time",
			MaxActivations:  2,
		})
		if err != nil {
			t.Fatalf("CreateLicense: %v", err)
		}

		// Record the pre-upgrade Mac slot + a second unrelated slot to confirm only the golden token-bound slot is deleted.
		recLegacy := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-DTOK-DTOK-DTOK","machine_id":"`+goldenLegacyMacID+`"}`, nil)
		if recLegacy.Code != http.StatusOK {
			t.Fatalf("legacy activate status = %d", recLegacy.Code)
		}

		recSecond := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-DTOK-DTOK-DTOK","machine_id":"`+goldenOtherMacID+`"}`, nil)
		if recSecond.Code != http.StatusOK {
			t.Fatalf("second activate status = %d", recSecond.Code)
		}

		// Tampered golden token -> 403.
		tamperedRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
			`{"token":"`+goldenTamperedLegacyMacToken+`","machine_id":"`+goldenUpgradedMacID+`","legacy_machine_id":"`+goldenLegacyMacID+`"}`, nil)
		if tamperedRec.Code != http.StatusForbidden {
			t.Fatalf("tampered legacy deactivate status = %d, want 403 (%s)", tamperedRec.Code, tamperedRec.Body.String())
		}

		// Wrong-machine request (neither machine_id nor legacy_machine_id matches token's bound ID) -> 403.
		wrongRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
			`{"token":"`+goldenLegacyMacToken+`","machine_id":"`+goldenOtherMacID+`","legacy_machine_id":"`+goldenOtherLegacyMacID+`"}`, nil)
		if wrongRec.Code != http.StatusForbidden {
			t.Fatalf("wrong-machine legacy deactivate status = %d, want 403 (%s)", wrongRec.Code, wrongRec.Body.String())
		}

		// Upgraded Mac sends frozen golden legacy token + new machine_id + matching legacy_machine_id -> deletes exact legacy slot.
		okRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
			`{"token":"`+goldenLegacyMacToken+`","machine_id":"`+goldenUpgradedMacID+`","legacy_machine_id":"`+goldenLegacyMacID+`"}`, nil)
		if okRec.Code != http.StatusOK {
			t.Fatalf("legacy token deactivate status = %d, want 200 (%s)", okRec.Code, okRec.Body.String())
		}

		var deactResp struct {
			Deactivated     bool `json:"deactivated"`
			ActivationsUsed int  `json:"activations_used"`
		}
		if err := json.Unmarshal(okRec.Body.Bytes(), &deactResp); err != nil {
			t.Fatal(err)
		}

		if !deactResp.Deactivated || deactResp.ActivationsUsed != 1 {
			t.Fatalf("unexpected deactivate resp: %+v (want deactivated=true, activations_used=1)", deactResp)
		}

		stored, err := h.store.GetLicenseByID(t.Context(), "lic_mac_legacy")
		if err != nil {
			t.Fatal(err)
		}

		if len(stored.Activations) != 1 || stored.Activations[0].MachineID != goldenOtherMacID {
			t.Fatalf("expected only unrelated machine %s to remain, got %+v", goldenOtherMacID, stored.Activations)
		}
	})

	t.Run("deactivate frees legacy slot via license_key fallback", func(t *testing.T) {
		t.Parallel()

		h := newTestHarness(t, nil)
		h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

		_, err := h.store.CreateLicense(t.Context(), License{
			ID:              "lic_deact_key",
			LicenseKey:      "GSP-PRO-DKEY-DKEY-DKEY",
			HolderEmailHash: hashEmail("win@acme.dev"),
			HolderLabel:     "w***@acme.dev",
			Tier:            "pro",
			Billing:         "one_time",
			MaxActivations:  1,
		})
		if err != nil {
			t.Fatalf("CreateLicense: %v", err)
		}

		recLegacy := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-DKEY-DKEY-DKEY","machine_id":"`+goldenLegacyWinID+`"}`, nil)
		if recLegacy.Code != http.StatusOK {
			t.Fatalf("legacy win activate status = %d", recLegacy.Code)
		}

		recDeact := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
			`{"license_key":"GSP-PRO-DKEY-DKEY-DKEY","machine_id":"`+goldenUpgradedWinID+`","legacy_machine_id":"`+goldenLegacyWinID+`"}`, nil)
		if recDeact.Code != http.StatusOK {
			t.Fatalf("legacy key deactivate status = %d, want 200 (%s)", recDeact.Code, recDeact.Body.String())
		}

		var deactResp struct {
			Deactivated     bool `json:"deactivated"`
			ActivationsUsed int  `json:"activations_used"`
		}
		if err := json.Unmarshal(recDeact.Body.Bytes(), &deactResp); err != nil {
			t.Fatal(err)
		}

		if !deactResp.Deactivated || deactResp.ActivationsUsed != 0 {
			t.Fatalf("unexpected key-fallback deactivate resp: %+v", deactResp)
		}

		// Subsequent deactivate when no slot matches returns deactivated=false.
		recAgain := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/deactivate",
			`{"license_key":"GSP-PRO-DKEY-DKEY-DKEY","machine_id":"`+goldenUpgradedWinID+`","legacy_machine_id":"`+goldenLegacyWinID+`"}`, nil)
		if recAgain.Code != http.StatusOK {
			t.Fatalf("repeat deactivate status = %d, want 200", recAgain.Code)
		}

		if err := json.Unmarshal(recAgain.Body.Bytes(), &deactResp); err != nil {
			t.Fatal(err)
		}

		if deactResp.Deactivated || deactResp.ActivationsUsed != 0 {
			t.Fatalf("expected deactivated=false on repeat deactivate, got %+v", deactResp)
		}
	})
}
