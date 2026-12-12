package apiserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func signStandardWebhook(t *testing.T, hmacKey []byte, id string, ts int64, body string) map[string]string {
	t.Helper()

	tsStr := strconv.FormatInt(ts, 10)
	signed := id + "." + tsStr + "." + body

	mac := hmac.New(sha256.New, hmacKey)
	mac.Write([]byte(signed))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	return map[string]string{
		"webhook-id":        id,
		"webhook-timestamp": tsStr,
		"webhook-signature": "v1," + sig,
	}
}

func TestPolarWebhookSignatureVariants(t *testing.T) {
	t.Parallel()

	t.Run("missing webhook secret rejects with 403", func(t *testing.T) {
		t.Parallel()

		h := newTestHarness(t, func(c *Config) {
			c.PolarWebhookSecret = ""
		})

		rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", `{"type":"order.paid"}`, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("whsec_ decoded secret and stale/bad signatures", func(t *testing.T) {
		t.Parallel()

		rawKey := []byte("0123456789abcdef0123456789abcdef")
		secret := "whsec_" + base64.StdEncoding.EncodeToString(rawKey)

		h := newTestHarness(t, func(c *Config) {
			c.PolarWebhookSecret = secret
		})

		body := `{"type":"ping","data":{}}`
		ts := h.now.Unix()

		// Missing headers -> 403.
		if rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("missing headers status = %d, want 403", rec.Code)
		}

		// Stale timestamp (>5 min) -> 403.
		staleHdr := signStandardWebhook(t, rawKey, "ev_stale", ts-301, body)
		if rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, staleHdr); rec.Code != http.StatusForbidden {
			t.Fatalf("stale ts status = %d, want 403", rec.Code)
		}

		// Wrong key signature -> 403.
		badHdr := signStandardWebhook(t, []byte("wrong-key"), "ev_bad", ts, body)
		if rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, badHdr); rec.Code != http.StatusForbidden {
			t.Fatalf("bad sig status = %d, want 403", rec.Code)
		}

		// Valid signature with invalid JSON -> 400.
		badJSONHdr := signStandardWebhook(t, rawKey, "ev_badjson", ts, "{invalid")
		if rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", "{invalid", badJSONHdr); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad json status = %d, want 400", rec.Code)
		}

		// Valid signature -> 202, replay -> 202 duplicate.
		okHdr := signStandardWebhook(t, rawKey, "ev_ok", ts, body)
		rec1 := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, okHdr)
		if rec1.Code != http.StatusAccepted || !strings.Contains(rec1.Body.String(), `"accepted"`) {
			t.Fatalf("valid webhook = %d %s, want 202 accepted", rec1.Code, rec1.Body.String())
		}

		rec2 := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, okHdr)
		if rec2.Code != http.StatusAccepted || !strings.Contains(rec2.Body.String(), `"duplicate"`) {
			t.Fatalf("duplicate webhook = %d %s, want 202 duplicate", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("polar_whs_ raw literal secret signature", func(t *testing.T) {
		t.Parallel()

		polarSecret := "polar_whs_test_secret_material_1234567890"
		h := newTestHarness(t, func(c *Config) {
			c.PolarWebhookSecret = polarSecret
		})

		body := `{"type":"order.paid","data":{"id":"ord_1","total_amount":2900,"currency":"usd","customer":{"email":"Alice@Example.com"},"product":{"metadata":{"tier":"pro","billing":"one_time"}}}}`
		hdr := signStandardWebhook(t, []byte(polarSecret), "ev_polar_1", h.now.Unix(), body)
		hdr["webhook-signature"] = "v1,invalidSig== " + hdr["webhook-signature"]

		rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, hdr)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("polar_whs_ status = %d, want 202 (%s)", rec.Code, rec.Body.String())
		}

		// Verify raw email was hashed & masked, never stored raw.
		items, total, err := h.store.ListLicenses(t.Context(), "ord_1", "all", 50, 0)
		if err != nil || total != 1 || len(items) != 1 {
			t.Fatalf("ListLicenses = (%+v, %d, %v), want 1 item", items, total, err)
		}

		if items[0].HolderLabel != "A***@example.com" || items[0].HolderEmailHash != hashEmail("alice@example.com") {
			t.Fatalf("unexpected email masking/hashing: %+v", items[0])
		}

		if items[0].LicenseKey != "PENDING-ord_1" || items[0].AmountCents != 2900 || items[0].Currency != "USD" {
			t.Fatalf("unexpected order license row: %+v", items[0])
		}
	})
}

func TestPolarWebhookLifecycleAndFallback(t *testing.T) {
	t.Parallel()

	secret := "polar_whs_lifecycle_secret_1234567890"

	polarAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/customer-portal/license-keys/validate" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}

		var req polarValidateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}

		if req.Key == "GSP-PRO-FALL-BACK-0001" && req.OrganizationID == "org_test_123" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": "plk_fallback_1",
				"key": "GSP-PRO-FALL-BACK-0001",
				"status": "granted",
				"limit_activations": 5,
				"customer": {"email": "fallback@example.com"}
			}`))

			return
		}

		http.NotFound(w, r)
	}))
	defer polarAPI.Close()

	h := newTestHarness(t, func(c *Config) {
		c.PolarWebhookSecret = secret
		c.PolarOrgID = "org_test_123"
		c.PolarAPIBase = polarAPI.URL
	})
	h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

	sendWH := func(id, body string) {
		hdr := signStandardWebhook(t, []byte(secret), id, h.now.Unix(), body)
		rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/webhooks/polar", body, hdr)

		if rec.Code != http.StatusAccepted {
			t.Fatalf("webhook %s failed: %d %s", id, rec.Code, rec.Body.String())
		}
	}

	// 1. Out-of-order: benefit_grant.created arrives BEFORE order.paid.
	sendWH("ev_bg_1", `{
		"type": "benefit_grant.created",
		"data": {
			"id": "bg_1",
			"order_id": "ord_sub_1",
			"subscription_id": "sub_1",
			"customer": {"email": "teamlead@acme.io"},
			"properties": {
				"license_key": "GSP-TEAM-SUB1-0000-0001",
				"license_key_id": "plk_sub_1",
				"max_activations": 10
			}
		}
	}`)

	// 2. order.paid arrives second and updates revenue/tier without clobbering license_key.
	sendWH("ev_ord_1", `{
		"type": "order.paid",
		"data": {
			"id": "ord_sub_1",
			"subscription_id": "sub_1",
			"total_amount": 4900,
			"currency": "usd",
			"customer": {"email": "teamlead@acme.io"},
			"product": {"metadata": {"tier": "team", "billing": "monthly"}}
		}
	}`)

	// 3. subscription.active sets expires_at = current_period_end + 14 days grace.
	periodEnd := h.now.Add(30 * 24 * time.Hour).Format(time.RFC3339)
	sendWH("ev_sub_1", `{
		"type": "subscription.active",
		"data": {
			"id": "sub_1",
			"status": "active",
			"current_period_end": "`+periodEnd+`"
		}
	}`)

	lic, err := h.store.GetLicenseByKey(t.Context(), "GSP-TEAM-SUB1-0000-0001")
	if err != nil {
		t.Fatalf("GetLicenseByKey: %v", err)
	}

	if lic.Tier != "team" || lic.Billing != "monthly" || lic.AmountCents != 4900 || lic.MaxActivations != 10 {
		t.Fatalf("unexpected merged subscription license: %+v", lic)
	}

	wantExp := h.now.Add((30 + 14) * 24 * time.Hour).Format(time.RFC3339)
	if lic.ExpiresAt != wantExp {
		t.Fatalf("ExpiresAt = %q, want %q", lic.ExpiresAt, wantExp)
	}

	// 4. order.refunded revokes the license and blocks activation.
	sendWH("ev_ref_1", `{"type":"order.refunded","data":{"id":"ord_sub_1","subscription_id":"sub_1"}}`)

	actRevoked := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-TEAM-SUB1-0000-0001","machine_id":"m1"}`, nil)
	if actRevoked.Code != http.StatusForbidden {
		t.Fatalf("revoked license activate status = %d, want 403", actRevoked.Code)
	}

	// 5. Fallback Polar validate on unknown local key -> upserts & activates cleanly.
	actFallback := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"GSP-PRO-FALL-BACK-0001","machine_id":"m-fb"}`, nil)
	if actFallback.Code != http.StatusOK {
		t.Fatalf("fallback activate status = %d, want 200 (%s)", actFallback.Code, actFallback.Body.String())
	}

	fbLic, err := h.store.GetLicenseByKey(t.Context(), "GSP-PRO-FALL-BACK-0001")
	if err != nil || fbLic.HolderLabel != "f***@example.com" || fbLic.PolarLicenseID != "plk_fallback_1" {
		t.Fatalf("unexpected fallback license in SQLite: (%+v, %v)", fbLic, err)
	}

	// 6. subscription.updated(active) clears Polar auto-revokes,
	//    but NEVER clears a manual admin revocation.
	_, err = h.store.CreateLicense(t.Context(), License{
		ID:                  "lic_sub_keep",
		LicenseKey:          "GSP-TEAM-KEEP-0000-0001",
		PolarSubscriptionID: "sub_keep_1",
		HolderEmailHash:     hashEmail("keep@acme.io"),
		Tier:                "team",
		Billing:             "monthly",
		MaxActivations:      5,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := h.store.RevokeLicense(t.Context(), "lic_sub_keep", "abuse_manual", h.now); err != nil {
		t.Fatal(err)
	}

	sendWH("ev_sub_keep_upd", `{
		"type": "subscription.updated",
		"data": {"id": "sub_keep_1", "status": "active", "current_period_end": "`+periodEnd+`"}
	}`)

	kept, err := h.store.GetLicenseByID(t.Context(), "lic_sub_keep")
	if err != nil {
		t.Fatal(err)
	}

	if kept.RevokedAt == "" || kept.RevokeReason != "abuse_manual" {
		t.Fatalf("subscription.updated cleared manual admin revocation: %+v", kept)
	}

	// 7. subscription.canceled revokes and subsequent subscription.updated(active) reactivates.
	_, err = h.store.CreateLicense(t.Context(), License{
		ID:                  "lic_sub_auto",
		LicenseKey:          "GSP-TEAM-AUTO-0000-0001",
		PolarSubscriptionID: "sub_auto_1",
		HolderEmailHash:     hashEmail("auto@acme.io"),
		Tier:                "team",
		Billing:             "monthly",
		MaxActivations:      5,
	})
	if err != nil {
		t.Fatal(err)
	}

	sendWH("ev_sub_auto_cancel", `{"type":"subscription.canceled","data":{"id":"sub_auto_1"}}`)
	canceled, err := h.store.GetLicenseByID(t.Context(), "lic_sub_auto")
	if err != nil || canceled.RevokedAt == "" || canceled.RevokeReason != "subscription.canceled" {
		t.Fatalf("expected subscription.canceled revocation, got %+v (%v)", canceled, err)
	}

	sendWH("ev_sub_auto_renew", `{
		"type": "subscription.updated",
		"data": {"id": "sub_auto_1", "status": "active", "current_period_end": "`+periodEnd+`"}
	}`)
	reactivated, err := h.store.GetLicenseByID(t.Context(), "lic_sub_auto")
	if err != nil || reactivated.RevokedAt != "" {
		t.Fatalf("expected Polar auto-revoke to clear on active renewal, got %+v (%v)", reactivated, err)
	}
}

func TestPolarFallbackNegativeCacheAndRedirectRefusal(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	redirectTargetHit := atomic.Bool{}

	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()

	polarAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redir/v1/customer-portal/license-keys/validate" {
			http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
			return
		}

		http.NotFound(w, r)
	}))
	defer polarAPI.Close()

	h := newTestHarness(t, func(c *Config) {
		c.PolarOrgID = "org_neg_test"
		c.PolarAPIBase = polarAPI.URL
	})
	h.srv.activateLimiter = newIPRateLimiter(100, 100, h.srv.now)

	for i := range 3 {
		rec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
			`{"license_key":"GSP-PRO-MISS-MISS-0001","machine_id":"m-1"}`, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("miss %d status = %d, want 404", i, rec.Code)
		}
	}

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected negative cache to limit upstream calls to 1, got %d", got)
	}

	// Redirecting Polar base URL must be refused without contacting target.
	hRedir := newTestHarness(t, func(c *Config) {
		c.PolarOrgID = "org_neg_test"
		c.PolarAPIBase = polarAPI.URL + "/redir"
	})
	_, err := hRedir.srv.ValidatePolarKeyFallback(t.Context(), "GSP-PRO-REDIR-0001")
	if err == nil {
		t.Fatal("expected error when upstream Polar API attempts HTTP redirect")
	}

	if redirectTargetHit.Load() {
		t.Fatal("redirect target was contacted despite CheckRedirect policy")
	}
}
