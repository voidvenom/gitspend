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

	// 2. Manual license issuance -> 201 + valid gs1. token.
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

	if !strings.Contains(createRec.Body.String(), `"activations":[]`) {
		t.Fatalf("expected non-omitted empty activations slice in JSON: %s", createRec.Body.String())
	}

	claims, err := license.VerifyToken(created.OfflineToken, h.verifier, h.now)
	if err != nil || claims.Tier != license.TierPro || claims.Holder != "Acme Studio" {
		t.Fatalf("admin offline token failed VerifyToken: (%+v, %v)", claims, err)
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
	if err := h.store.UpsertWaitlist(t.Context(), "=cmd|' /C calc'!A0@example.com", "2-5", "+evil", h.now); err != nil {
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
}
