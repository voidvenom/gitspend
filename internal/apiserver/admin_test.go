package apiserver

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/voidvenom/gitspend/internal/license"
)

func TestAdminAuthAndEndpoints(t *testing.T) {
	t.Parallel()

	h := newTestHarness(t, func(c *Config) {
		c.PolarWebhookSecret = "whsec_dGVzdHNlY3JldA=="
		c.PolarOrgID = "org_admin_test"
	})

	// 1. Auth checks: missing & wrong token -> 401.
	if rec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/overview", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	if rec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/overview", "", map[string]string{
		"Authorization": "Bearer wrong-token",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}

	authHdr := map[string]string{"Authorization": "Bearer " + testAdminToken}

	// 2. Manual license issuance omits unbound token by default -> 201 without offline_token.
	createRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses",
		`{"holder_label":"Acme Studio","tier":"pro","billing":"one_time","max_activations":3,"expires_days":30}`, authHdr)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create license status = %d, want 201 (%s)", createRec.Code, createRec.Body.String())
	}

	var created struct {
		License      License `json:"license"`
		OfflineToken string  `json:"offline_token"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created license: %v", err)
	}

	if !strings.HasPrefix(created.License.LicenseKey, "GSP-PRO-") || created.License.MaxActivations != 3 {
		t.Fatalf("unexpected issued license: %+v", created.License)
	}

	if created.OfflineToken != "" || strings.Contains(createRec.Body.String(), `"offline_token"`) {
		t.Fatalf("expected default manual issuance to omit offline_token, got: %s", createRec.Body.String())
	}

	if !strings.Contains(createRec.Body.String(), `"activations":[]`) {
		t.Fatalf("expected non-omitted empty activations slice in JSON: %s", createRec.Body.String())
	}

	// 2b. Opt-in include_unbound_token=true mints a portable CI/headless token.
	ciRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses",
		`{"holder_label":"CI Runner","tier":"pro","billing":"one_time","max_activations":1,"expires_days":30,"include_unbound_token":true}`, authHdr)
	if ciRec.Code != http.StatusCreated {
		t.Fatalf("create CI license status = %d, want 201 (%s)", ciRec.Code, ciRec.Body.String())
	}

	var createdCI struct {
		License      License `json:"license"`
		OfflineToken string  `json:"offline_token"`
	}
	if err := json.Unmarshal(ciRec.Body.Bytes(), &createdCI); err != nil {
		t.Fatalf("decode CI license: %v", err)
	}

	claims, err := license.VerifyToken(createdCI.OfflineToken, h.verifier, h.now)
	if err != nil || claims.Tier != license.TierPro || claims.Holder != "CI Runner" || claims.MachineID != "" {
		t.Fatalf("admin unbound offline token failed VerifyToken: (%+v, %v)", claims, err)
	}

	if delCI := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses/"+createdCI.License.ID+"/revoke", `{"reason":"test_cleanup"}`, authHdr); delCI.Code != http.StatusOK {
		t.Fatalf("cleanup revoke CI license status = %d", delCI.Code)
	}

	// Activate one machine via public API so admin list/delete activation can inspect & delete it.
	actRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"`+created.License.LicenseKey+`","machine_id":"mac-1","machine_label":"mbp"}`, nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate status = %d, want 200", actRec.Code)
	}

	// 3. List licenses with search & status filter.
	listRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/licenses?q=acme&status=active", "", authHdr)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list licenses status = %d, want 200", listRec.Code)
	}

	var listed []License
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode listed licenses: %v", err)
	}

	if len(listed) != 1 || len(listed[0].Activations) != 1 || listed[0].Activations[0].MachineID != "mac-1" {
		t.Fatalf("unexpected listed licenses: %+v", listed)
	}

	// 4. Delete activation slot.
	delRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodDelete, "/v1/admin/licenses/"+created.License.ID+"/activations/mac-1", "", authHdr)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete activation status = %d, want 200 (%s)", delRec.Code, delRec.Body.String())
	}

	// 5. Revoke & unrevoke license.
	revRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses/"+created.License.ID+"/revoke", `{"reason":"manual_test"}`, authHdr)
	if revRec.Code != http.StatusOK || !strings.Contains(revRec.Body.String(), `"manual_test"`) {
		t.Fatalf("revoke status = %d (%s)", revRec.Code, revRec.Body.String())
	}

	unrevRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses/"+created.License.ID+"/unrevoke", "", authHdr)
	if unrevRec.Code != http.StatusOK || strings.Contains(unrevRec.Body.String(), `"revoked_at"`) {
		t.Fatalf("unrevoke status = %d (%s)", unrevRec.Code, unrevRec.Body.String())
	}

	// 6. Overview KPIs & Events.
	ovRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/overview", "", authHdr)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("overview status = %d, want 200", ovRec.Code)
	}

	var ov map[string]any
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}

	if ov["pubkey_b64"] != h.cfg.PublicKeyB64() || ov["polar_webhook_configured"] != true || ov["polar_fallback_configured"] != true {
		t.Fatalf("unexpected overview payload: %+v", ov)
	}

	evRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/events?limit=10", "", authHdr)
	if evRec.Code != http.StatusOK {
		t.Fatalf("events status = %d, want 200", evRec.Code)
	}

	// 7. Waitlist JSON + CSV formula injection defense.
	if err := h.store.UpsertWaitlist(t.Context(), "=cmd|' /C calc'!A0@example.com", "2-5", "+evil", DefaultMaxWaitlistRows, h.now); err != nil {
		t.Fatal(err)
	}

	wlRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/waitlist", "", authHdr)
	if wlRec.Code != http.StatusOK {
		t.Fatalf("waitlist status = %d, want 200", wlRec.Code)
	}

	csvRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/waitlist.csv", "", authHdr)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("waitlist.csv status = %d, want 200", csvRec.Code)
	}

	rows, err := csv.NewReader(strings.NewReader(csvRec.Body.String())).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("parse waitlist csv = (%+v, %v)", rows, err)
	}

	if !strings.HasPrefix(rows[1][1], "'=") || !strings.HasPrefix(rows[1][3], "'+") {
		t.Fatalf("CSV formula injection not neutralized: %+v", rows[1])
	}

	// 8. Admin pagination, X-Total-Count, and SQL LIKE wildcard escaping.
	for _, holder := range []string{"100%_match", "plain_user"} {
		rec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses",
			`{"holder_label":"`+holder+`","tier":"pro","billing":"one_time","max_activations":1}`, authHdr)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s failed: %d", holder, rec.Code)
		}
	}

	likeRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/licenses?q=100%25_&limit=10&offset=0", "", authHdr)
	if likeRec.Code != http.StatusOK {
		t.Fatalf("like query status = %d, want 200", likeRec.Code)
	}

	var likeItems []License
	if err := json.Unmarshal(likeRec.Body.Bytes(), &likeItems); err != nil {
		t.Fatal(err)
	}

	if len(likeItems) != 1 || likeItems[0].HolderLabel != "100%_match" {
		t.Fatalf("LIKE escaping failed, got %+v", likeItems)
	}

	pageRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/licenses?limit=1&offset=1", "", authHdr)
	if pageRec.Code != http.StatusOK || pageRec.Header().Get("X-Limit") != "1" || pageRec.Header().Get("X-Offset") != "1" {
		t.Fatalf("unexpected pagination response: code=%d headers=%v", pageRec.Code, pageRec.Header())
	}

	var pageItems []License
	if err := json.Unmarshal(pageRec.Body.Bytes(), &pageItems); err != nil {
		t.Fatal(err)
	}

	if len(pageItems) != 1 {
		t.Fatalf("expected 1 paged item, got %d", len(pageItems))
	}

	badPage := doJSONReq(t, h.srv.AdminHandler(), http.MethodGet, "/v1/admin/waitlist?limit=-5", "", authHdr)
	if badPage.Code != http.StatusBadRequest {
		t.Fatalf("negative limit status = %d, want 400", badPage.Code)
	}
}

func TestAdminRotateDeleteAndBillingNorm(t *testing.T) {
	t.Parallel()

	h := newTestHarness(t, nil)
	authHdr := map[string]string{"Authorization": "Bearer " + testAdminToken}

	// 1. Legacy "comp" billing normalizes to "manual" cleanly.
	compRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses",
		`{"holder_label":"Comp User","tier":"pro","billing":"comp","max_activations":2}`, authHdr)
	if compRec.Code != http.StatusCreated {
		t.Fatalf("comp create status = %d, want 201 (%s)", compRec.Code, compRec.Body.String())
	}

	var compResp struct {
		License License `json:"license"`
	}
	if err := json.Unmarshal(compRec.Body.Bytes(), &compResp); err != nil {
		t.Fatalf("decode comp license: %v", err)
	}

	if compResp.License.Billing != billingManual {
		t.Fatalf("billing = %q, want %q", compResp.License.Billing, billingManual)
	}

	// 2. Activate a machine, revoke the license, then rotate with reset_activations + unrevoke.
	actRec := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"`+compResp.License.LicenseKey+`","machine_id":"mach-rotate-1"}`, nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate before rotate status = %d (%s)", actRec.Code, actRec.Body.String())
	}

	revRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses/"+compResp.License.ID+"/revoke",
		`{"reason":"test_key"}`, authHdr)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d (%s)", revRec.Code, revRec.Body.String())
	}

	rotRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodPost, "/v1/admin/licenses/"+compResp.License.ID+"/rotate",
		`{"reset_activations":true,"unrevoke":true}`, authHdr)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d, want 200 (%s)", rotRec.Code, rotRec.Body.String())
	}

	var rotResp struct {
		License     License `json:"license"`
		PreviousKey string  `json:"previous_key"`
	}
	if err := json.Unmarshal(rotRec.Body.Bytes(), &rotResp); err != nil {
		t.Fatalf("decode rotate resp: %v", err)
	}

	if rotResp.PreviousKey != compResp.License.LicenseKey {
		t.Fatalf("previous_key = %q, want %q", rotResp.PreviousKey, compResp.License.LicenseKey)
	}

	if rotResp.License.LicenseKey == rotResp.PreviousKey || !strings.HasPrefix(rotResp.License.LicenseKey, "GSP-PRO-") {
		t.Fatalf("unexpected rotated key: %q (prev=%q)", rotResp.License.LicenseKey, rotResp.PreviousKey)
	}

	if rotResp.License.RevokedAt != "" || len(rotResp.License.Activations) != 0 {
		t.Fatalf("expected unrevoked license with cleared activations, got: %+v", rotResp.License)
	}

	// Old key stops working while new key activates cleanly.
	oldAct := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"`+rotResp.PreviousKey+`","machine_id":"mach-rotate-2"}`, nil)
	if oldAct.Code != http.StatusNotFound {
		t.Fatalf("old key activate status = %d, want 404", oldAct.Code)
	}

	newAct := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"`+rotResp.License.LicenseKey+`","machine_id":"mach-rotate-2"}`, nil)
	if newAct.Code != http.StatusOK {
		t.Fatalf("new key activate status = %d, want 200 (%s)", newAct.Code, newAct.Body.String())
	}

	// 3. Permanent DELETE removes license + activations, leaving 404 thereafter.
	delRec := doJSONReq(t, h.srv.AdminHandler(), http.MethodDelete, "/v1/admin/licenses/"+compResp.License.ID, "", authHdr)
	if delRec.Code != http.StatusOK || !strings.Contains(delRec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete license status = %d (%s)", delRec.Code, delRec.Body.String())
	}

	delAgain := doJSONReq(t, h.srv.AdminHandler(), http.MethodDelete, "/v1/admin/licenses/"+compResp.License.ID, "", authHdr)
	if delAgain.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", delAgain.Code)
	}

	goneAct := doJSONReq(t, h.srv.PublicHandler(), http.MethodPost, "/v1/licenses/activate",
		`{"license_key":"`+rotResp.License.LicenseKey+`","machine_id":"mach-rotate-3"}`, nil)
	if goneAct.Code != http.StatusNotFound {
		t.Fatalf("activate deleted key status = %d, want 404", goneAct.Code)
	}
}
