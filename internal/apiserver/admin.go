package apiserver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	keyAlphabet            = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	billingManual          = "manual"
	errMsgInvalidLicenseID = "invalid license id"
	errMsgLicenseNotFound  = "license not found"
)

func (s *Server) buildAdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/admin/overview", s.handleAdminOverview)
	mux.HandleFunc("GET /v1/admin/licenses", s.handleAdminListLicenses)
	mux.HandleFunc("POST /v1/admin/licenses", s.handleAdminCreateLicense)
	mux.HandleFunc("DELETE /v1/admin/licenses/{id}", s.handleAdminDeleteLicense)
	mux.HandleFunc("POST /v1/admin/licenses/{id}/revoke", s.handleAdminRevokeLicense)
	mux.HandleFunc("POST /v1/admin/licenses/{id}/unrevoke", s.handleAdminUnrevokeLicense)
	mux.HandleFunc("POST /v1/admin/licenses/{id}/rotate", s.handleAdminRotateLicense)
	mux.HandleFunc("DELETE /v1/admin/licenses/{id}/activations/{machine_id}", s.handleAdminDeleteActivation)
	mux.HandleFunc("GET /v1/admin/events", s.handleAdminEvents)
	mux.HandleFunc("GET /v1/admin/waitlist", s.handleAdminWaitlist)
	mux.HandleFunc("GET /v1/admin/waitlist.csv", s.handleAdminWaitlistCSV)

	return withSecurityHeaders(s.withAdminAuth(mux))
}

func (s *Server) withAdminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")

		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.AdminToken)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeErrorJSON(w, http.StatusUnauthorized, "unauthorized")

			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.Overview(r.Context())
	if err != nil {
		s.logger.Error("admin overview failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to load overview")

		return
	}

	uptime := max(int64(0), int64(s.now().Sub(s.startTime).Seconds()))

	writeJSON(w, http.StatusOK, map[string]any{
		"total_licenses":            stats.TotalLicenses,
		"active_licenses":           stats.ActiveLicenses,
		"revoked_licenses":          stats.RevokedLicenses,
		"total_activations":         stats.TotalActivations,
		"waitlist_count":            stats.WaitlistCount,
		"revenue_by_currency":       stats.RevenueByCurrency,
		"db_size_bytes":             stats.DBSizeBytes,
		"uptime_sec":                uptime,
		"pubkey_b64":                s.cfg.PublicKeyB64(),
		"polar_webhook_configured":  s.cfg.PolarWebhookSecret != "",
		"polar_fallback_configured": s.cfg.PolarOrgID != "",
		"version":                   s.cfg.Version,
		"recent_events":             stats.RecentEvents,
	})
}

func (s *Server) handleAdminListLicenses(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(jsonKeyStatus)))

	if status != "" && status != "all" && status != "active" && status != "revoked" {
		writeErrorJSON(w, http.StatusBadRequest, "status must be one of all, active, or revoked")
		return
	}

	limit, offset, err := parsePaginationParams(r, defaultListLimit, maxListLimit)
	if err != nil {
		writeErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	items, total, err := s.store.ListLicenses(r.Context(), q, status, limit, offset)
	if err != nil {
		s.logger.Error("admin list licenses failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to list licenses")

		return
	}

	setPaginationHeaders(w, total, limit, offset)
	writeJSON(w, http.StatusOK, items)
}

type adminCreateLicenseReq struct {
	HolderLabel         string `json:"holder_label"`
	Tier                string `json:"tier"`
	Billing             string `json:"billing"`
	MaxActivations      int    `json:"max_activations"`
	ExpiresDays         int    `json:"expires_days"`
	IncludeUnboundToken bool   `json:"include_unbound_token"`
}

func (s *Server) handleAdminCreateLicense(w http.ResponseWriter, r *http.Request) {
	var req adminCreateLicenseReq
	if !decodeLimitedJSON(w, r, maxActivateBodyBytes, &req) {
		return
	}

	tier := strings.ToLower(strings.TrimSpace(req.Tier))
	if tier != tierPro && tier != tierTeam {
		writeErrorJSON(w, http.StatusBadRequest, "tier must be pro or team")
		return
	}

	billing := strings.ToLower(strings.TrimSpace(req.Billing))
	switch billing {
	case "":
		billing = billingOneTime
	case "comp":
		billing = billingManual
	}

	if billing != billingOneTime && billing != billingMonthly && billing != billingManual {
		writeErrorJSON(w, http.StatusBadRequest, "billing must be one_time, monthly, or manual")
		return
	}

	maxAct := req.MaxActivations
	if maxAct == 0 {
		maxAct = defaultMaxActivations
	}

	if maxAct < 1 || maxAct > 1000 {
		writeErrorJSON(w, http.StatusBadRequest, "max_activations must be between 1 and 1000")
		return
	}

	if req.ExpiresDays < 0 || req.ExpiresDays > 36500 {
		writeErrorJSON(w, http.StatusBadRequest, "expires_days must be between 0 and 36500")
		return
	}

	var expiresAt string
	if req.ExpiresDays > 0 {
		expiresAt = s.now().UTC().Add(time.Duration(req.ExpiresDays) * 24 * time.Hour).Format(time.RFC3339)
	}

	licKey, err := generateLicenseKey(tier)
	if err != nil {
		s.logger.Error("generate license key failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to generate license key")

		return
	}

	label := cleanShortField(req.HolderLabel, 128)
	nowStr := s.now().UTC().Format(time.RFC3339)

	lic, err := s.store.CreateLicense(r.Context(), License{
		LicenseKey:      licKey,
		HolderEmailHash: hashEmail(label),
		HolderLabel:     label,
		Tier:            tier,
		Billing:         billing,
		Currency:        "USD",
		MaxActivations:  maxAct,
		ExpiresAt:       expiresAt,
		CreatedAt:       nowStr,
		UpdatedAt:       nowStr,
	})
	if err != nil {
		s.logger.Error("create license failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to create license")

		return
	}

	var offlineToken string
	if req.IncludeUnboundToken {
		offlineToken, err = s.signLicenseToken(lic, "")
		if err != nil {
			s.logger.Error("sign offline token failed", slog.String("license_id", lic.ID), slog.String("err", err.Error()))
			writeErrorJSON(w, http.StatusInternalServerError, "failed to sign offline token")

			return
		}
	}

	lic.Activations = []Activation{}

	s.logger.Info("issued manual license",
		slog.String("license_id", lic.ID),
		slog.String("tier", lic.Tier),
		slog.Bool("include_unbound_token", req.IncludeUnboundToken),
	)

	resp := map[string]any{
		"license": lic,
	}
	if offlineToken != "" {
		resp["offline_token"] = offlineToken
	}

	writeJSON(w, http.StatusCreated, resp)
}

type adminRevokeReq struct {
	Reason string `json:"reason"`
}

type adminRotateReq struct {
	ResetActivations *bool `json:"reset_activations,omitempty"`
	Unrevoke         bool  `json:"unrevoke"`
}

func readLicensePathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, errMsgInvalidLicenseID)
		return "", false
	}

	return id, true
}

func readOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) (bool, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxActivateBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeErrorJSON(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false, false
		}

		writeErrorJSON(w, http.StatusBadRequest, "failed to read request body")

		return false, false
	}

	if len(strings.TrimSpace(string(raw))) == 0 {
		return false, true
	}

	if !decodeJSONBytes(w, raw, dst) {
		return false, false
	}

	return true, true
}

func (s *Server) handleAdminRevokeLicense(w http.ResponseWriter, r *http.Request) {
	id, ok := readLicensePathID(w, r)
	if !ok {
		return
	}

	reason := "admin_revoked"

	var req adminRevokeReq
	hasBody, ok := readOptionalJSON(w, r, &req)
	if !ok {
		return
	}

	if hasBody {
		if cleaned := cleanShortField(req.Reason, 128); cleaned != "" {
			reason = cleaned
		}
	}

	lic, err := s.store.RevokeLicense(r.Context(), id, reason, s.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, errMsgLicenseNotFound)
			return
		}

		s.logger.Error("revoke license failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to revoke license")

		return
	}

	s.logger.Info("revoked license", slog.String("license_id", id))
	writeJSON(w, http.StatusOK, lic)
}

func (s *Server) handleAdminUnrevokeLicense(w http.ResponseWriter, r *http.Request) {
	id, ok := readLicensePathID(w, r)
	if !ok {
		return
	}

	lic, err := s.store.UnrevokeLicense(r.Context(), id, s.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, errMsgLicenseNotFound)
			return
		}

		s.logger.Error("unrevoke license failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to unrevoke license")

		return
	}

	s.logger.Info("unrevoked license", slog.String("license_id", id))
	writeJSON(w, http.StatusOK, lic)
}

func (s *Server) handleAdminDeleteLicense(w http.ResponseWriter, r *http.Request) {
	id, ok := readLicensePathID(w, r)
	if !ok {
		return
	}

	if err := s.store.DeleteLicense(r.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, errMsgLicenseNotFound)
			return
		}

		s.logger.Error("delete license failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to delete license")

		return
	}

	s.logger.Info("deleted license", slog.String("license_id", id))
	writeJSON(w, http.StatusOK, map[string]any{
		jsonKeyStatus: "ok",
		"deleted":     true,
		"id":          id,
	})
}

func (s *Server) handleAdminRotateLicense(w http.ResponseWriter, r *http.Request) {
	id, ok := readLicensePathID(w, r)
	if !ok {
		return
	}

	var req adminRotateReq
	hasBody, ok := readOptionalJSON(w, r, &req)
	if !ok {
		return
	}

	resetActivations := true
	if hasBody && req.ResetActivations != nil {
		resetActivations = *req.ResetActivations
	}

	existing, err := s.store.GetLicenseByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, errMsgLicenseNotFound)
			return
		}

		s.logger.Error("load license for rotate failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to load license")

		return
	}

	newKey, err := generateLicenseKey(existing.Tier)
	if err != nil {
		s.logger.Error("generate rotated license key failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to generate replacement license key")

		return
	}

	updated, prevKey, err := s.store.RotateLicenseKey(r.Context(), id, newKey, resetActivations, req.Unrevoke, s.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, errMsgLicenseNotFound)
			return
		}

		s.logger.Error("rotate license key failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to rotate license key")

		return
	}

	s.logger.Info("rotated license key",
		slog.String("license_id", id),
		slog.Bool("reset_activations", resetActivations),
		slog.Bool("unrevoke", req.Unrevoke),
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"license":      updated,
		"previous_key": prevKey,
	})
}

func (s *Server) handleAdminDeleteActivation(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	machineID := strings.TrimSpace(r.PathValue("machine_id"))

	if id == "" || machineID == "" || len(id) > maxIDLen || len(machineID) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, "invalid license_id or machine_id")
		return
	}

	if err := s.store.RemoveActivation(r.Context(), id, machineID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, "license or machine activation not found")
			return
		}

		s.logger.Error("delete activation failed", slog.String("license_id", id), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to remove activation")

		return
	}

	s.logger.Info("removed activation", slog.String("license_id", id))
	writeJSON(w, http.StatusOK, map[string]any{jsonKeyStatus: "ok", "deleted": true})
}

func (s *Server) handleAdminEvents(w http.ResponseWriter, r *http.Request) {
	limit := 100

	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			writeErrorJSON(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}

		limit = min(v, 500)
	}

	events, err := s.store.ListEvents(r.Context(), limit)
	if err != nil {
		s.logger.Error("admin list events failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to load events")

		return
	}

	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleAdminWaitlist(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parsePaginationParams(r, defaultListLimit, maxListLimit)
	if err != nil {
		writeErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	items, total, err := s.store.ListWaitlist(r.Context(), limit, offset)
	if err != nil {
		s.logger.Error("admin list waitlist failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to load waitlist")

		return
	}

	setPaginationHeaders(w, total, limit, offset)
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminWaitlistCSV(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parsePaginationParams(r, defaultCSVLimit, maxCSVLimit)
	if err != nil {
		writeErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	cw := csv.NewWriter(w)
	started := false

	ensureHeader := func() error {
		if started {
			return nil
		}

		started = true
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="waitlist.csv"`)
		w.WriteHeader(http.StatusOK)

		return cw.Write([]string{"id", "email", "team_size", "source", "created_at"})
	}

	streamErr := s.store.StreamWaitlist(r.Context(), limit, offset, func(item WaitlistEntry) error {
		if err := ensureHeader(); err != nil {
			return err
		}

		return cw.Write([]string{
			strconv.FormatInt(item.ID, 10),
			sanitizeCSVCell(item.Email),
			sanitizeCSVCell(item.TeamSize),
			sanitizeCSVCell(item.Source),
			sanitizeCSVCell(item.CreatedAt),
		})
	})
	if streamErr != nil {
		if !started {
			s.logger.Error("admin waitlist csv failed", slog.String("err", streamErr.Error()))
			writeErrorJSON(w, http.StatusInternalServerError, "failed to load waitlist")

			return
		}

		s.logger.Error("admin waitlist csv write failed", slog.String("err", streamErr.Error()))

		return
	}

	if err := ensureHeader(); err != nil {
		s.logger.Error("admin waitlist csv header failed", slog.String("err", err.Error()))
		return
	}

	cw.Flush()

	if err := cw.Error(); err != nil {
		s.logger.Error("admin waitlist csv flush failed", slog.String("err", err.Error()))
	}
}

func parsePaginationParams(r *http.Request, defLimit, maxLimit int) (int, int, error) {
	limit := defLimit
	offset := 0

	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return 0, 0, errors.New("limit must be a positive integer")
		}

		limit = min(v, maxLimit)
	}

	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}

		offset = v
	}

	return limit, offset, nil
}

func setPaginationHeaders(w http.ResponseWriter, total, limit, offset int) {
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	w.Header().Set("X-Limit", strconv.Itoa(limit))
	w.Header().Set("X-Offset", strconv.Itoa(offset))
}

func sanitizeCSVCell(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)

	if s == "" {
		return ""
	}

	trimmed := strings.TrimLeft(s, " \t\r\n")
	if isCSVFormulaPrefix(s[0]) || (trimmed != "" && isCSVFormulaPrefix(trimmed[0])) {
		return "'" + s
	}

	return s
}

func isCSVFormulaPrefix(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func decodeJSONBytes(w http.ResponseWriter, raw []byte, dst any) bool {
	if err := json.Unmarshal(raw, dst); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return false
	}

	return true
}

func generateLicenseKey(tier string) (string, error) {
	prefix := "GSP-PRO"
	if strings.EqualFold(tier, "team") {
		prefix = "GSP-TEAM"
	}

	groups := make([]string, 3)
	maxIdx := big.NewInt(int64(len(keyAlphabet)))

	for g := range 3 {
		var buf [4]byte
		for i := range 4 {
			n, err := rand.Int(rand.Reader, maxIdx)
			if err != nil {
				return "", fmt.Errorf("random key char: %w", err)
			}

			buf[i] = keyAlphabet[n.Int64()]
		}

		groups[g] = string(buf[:])
	}

	return fmt.Sprintf("%s-%s-%s-%s", prefix, groups[0], groups[1], groups[2]), nil
}
