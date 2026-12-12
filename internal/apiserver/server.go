package apiserver

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/voidvenom/gitspend/internal/license"
)

const (
	maxWebhookBodyBytes  = 256 << 10 // 256 KiB
	maxActivateBodyBytes = 16 << 10  // 16 KiB
	maxWaitlistBodyBytes = 8 << 10   // 8 KiB
	maxIDLen             = 256
	maxEmailLen          = 254

	tierPro        = "pro"
	tierTeam       = "team"
	billingOneTime = "one_time"
	billingMonthly = "monthly"
	jsonKeyStatus  = "status"

	polarNegTTL        = 60 * time.Second
	maxPolarNegEntries = 2048
	polarConcurrency   = 4
	healthCheckTimeout = 2 * time.Second
)

// Server hosts both the public license/webhook/waitlist mux and the private admin mux.
type Server struct {
	cfg             Config
	store           *Store
	logger          *slog.Logger
	httpClient      *http.Client
	startTime       time.Time
	now             func() time.Time
	activateLimiter *ipRateLimiter
	waitlistLimiter *ipRateLimiter
	healthLimiter   *ipRateLimiter
	polarLimiter    *ipRateLimiter
	polarSem        chan struct{}
	polarNegMu      sync.Mutex
	polarNegCache   map[string]time.Time
	allowedOrigins  map[string]bool
	publicHandler   http.Handler
	adminHandler    http.Handler
}

// NewServer validates cfg and initializes public and admin HTTP handlers backed by store.
func NewServer(cfg Config, store *Store, logger *slog.Logger) (*Server, error) {
	if store == nil {
		return nil, errors.New("store is required")
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	origins := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/"))
		if norm != "" {
			origins[norm] = true
		}
	}

	nowFn := time.Now

	s := &Server{
		cfg:    cfg,
		store:  store,
		logger: logger,
		httpClient: &http.Client{
			Timeout: polarValidateTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("HTTP redirects are disabled")
			},
		},
		startTime:       nowFn(),
		now:             nowFn,
		activateLimiter: newIPRateLimiter(10, 5, nowFn),
		waitlistLimiter: newIPRateLimiter(5, 3, nowFn),
		healthLimiter:   newIPRateLimiter(60, 20, nowFn),
		polarLimiter:    newIPRateLimiter(20, 10, nowFn),
		polarSem:        make(chan struct{}, polarConcurrency),
		polarNegCache:   make(map[string]time.Time),
		allowedOrigins:  origins,
	}

	s.publicHandler = s.buildPublicHandler()
	s.adminHandler = s.buildAdminHandler()

	return s, nil
}

// PublicHandler returns the public HTTP handler (healthz, Polar webhook, license activate/deactivate, waitlist).
func (s *Server) PublicHandler() http.Handler {
	return s.publicHandler
}

// AdminHandler returns the private bearer-authenticated admin HTTP handler.
func (s *Server) AdminHandler() http.Handler {
	return s.adminHandler
}

func (s *Server) buildPublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("POST /v1/webhooks/polar", s.handlePolarWebhook)
	mux.HandleFunc("POST /v1/licenses/activate", s.handleActivate)
	mux.HandleFunc("POST /v1/licenses/deactivate", s.handleDeactivate)
	mux.HandleFunc("POST /v1/waitlist", s.handleWaitlist)

	return withSecurityHeaders(s.withCORS(mux))
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")

		next.ServeHTTP(w, r)
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(s.allowedOrigins) > 0 {
			w.Header().Add("Vary", "Origin")
		}

		origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
		if origin != "" && s.allowedOrigins[strings.ToLower(origin)] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	return clientIPFromRequest(r, s.cfg.trustedProxyPrefixes)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !s.healthLimiter.allow(s.clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeErrorJSON(w, http.StatusTooManyRequests, "rate limit exceeded")

		return
	}

	pingCtx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
	defer cancel()

	if err := s.store.PingCheck(pingCtx); err != nil {
		s.logger.Error("healthz db check failed", slog.String("err", err.Error()))
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			jsonKeyStatus: "error",
			"db":          "error",
		})

		return
	}

	uptime := max(int64(0), int64(s.now().Sub(s.startTime).Seconds()))
	writeJSON(w, http.StatusOK, map[string]any{
		jsonKeyStatus: "ok",
		"db":          "ok",
		"version":     s.cfg.Version,
		"uptime_sec":  uptime,
	})
}

func (s *Server) handlePolarWebhook(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(s.cfg.PolarWebhookSecret) == "" {
		writeErrorJSON(w, http.StatusForbidden, "webhook secret not configured")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeErrorJSON(w, http.StatusRequestEntityTooLarge, "webhook payload too large")
			return
		}

		writeErrorJSON(w, http.StatusBadRequest, "failed to read webhook body")

		return
	}

	if err := VerifyPolarWebhookSignature(s.cfg.PolarWebhookSecret, r.Header, rawBody, s.now()); err != nil {
		s.logger.Warn("rejected polar webhook signature", slog.String("reason", err.Error()))
		writeErrorJSON(w, http.StatusForbidden, "invalid webhook signature")

		return
	}

	eventID := strings.TrimSpace(r.Header.Get("webhook-id"))

	dup, evType, err := s.store.ProcessPolarWebhook(r.Context(), eventID, rawBody, s.now())
	if err != nil {
		if errors.Is(err, ErrInvalidWebhookPayload) {
			writeErrorJSON(w, http.StatusBadRequest, "invalid webhook payload")
			return
		}

		s.logger.Error("process polar webhook failed", slog.String("event_type", evType), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to process webhook")

		return
	}

	if dup {
		writeJSON(w, http.StatusAccepted, map[string]string{jsonKeyStatus: "duplicate"})
		return
	}

	s.logger.Info("processed polar webhook", slog.String("event_id", eventID), slog.String("event_type", evType))
	writeJSON(w, http.StatusAccepted, map[string]string{jsonKeyStatus: "accepted"})
}

type activateReq struct {
	LicenseKey      string `json:"license_key"`
	MachineID       string `json:"machine_id"`
	LegacyMachineID string `json:"legacy_machine_id,omitempty"`
	MachineLabel    string `json:"machine_label"`
	CLIVersion      string `json:"cli_version"`
}

func (s *Server) handleActivate(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.activateLimiter.allow(ip) {
		w.Header().Set("Retry-After", "60")
		writeErrorJSON(w, http.StatusTooManyRequests, "rate limit exceeded")

		return
	}

	var req activateReq
	if !decodeLimitedJSON(w, r, maxActivateBodyBytes, &req) {
		return
	}

	licKey := strings.TrimSpace(req.LicenseKey)
	machineID := strings.TrimSpace(req.MachineID)
	legacyMachineID := strings.TrimSpace(req.LegacyMachineID)
	machineLabel := cleanShortField(req.MachineLabel, 128)
	cliVersion := cleanShortField(req.CLIVersion, 64)

	if licKey == "" || machineID == "" || len(licKey) > maxIDLen || len(machineID) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, "license_key and machine_id are required")
		return
	}

	if len(legacyMachineID) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, "legacy_machine_id exceeds maximum length")
		return
	}

	lic, used, err := s.activateWithFallback(r.Context(), licKey, machineID, legacyMachineID, machineLabel, cliVersion)
	if err != nil {
		s.writeActivateError(w, err)
		return
	}

	token, err := s.signLicenseToken(lic, machineID)
	if err != nil {
		s.logger.Error("sign license token failed", slog.String("license_id", lic.ID), slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to sign license token")

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"key":              token,
		"algorithm":        "ed25519",
		"tier":             lic.Tier,
		"billing":          lic.Billing,
		"expires_at":       lic.ExpiresAt,
		"activations_used": used,
		"max_activations":  lic.MaxActivations,
	})
}

func (s *Server) activateWithFallback(ctx context.Context, licKey, machineID, legacyMachineID, label, cliVer string) (License, int, error) {
	now := s.now()

	lic, used, err := s.store.ActivateMachine(ctx, licKey, machineID, legacyMachineID, label, cliVer, now)
	if errors.Is(err, ErrNotFound) && s.cfg.PolarOrgID != "" {
		found, valErr := s.ValidatePolarKeyFallback(ctx, licKey)
		if valErr != nil {
			s.logger.Warn("polar validate fallback error", slog.String("err", valErr.Error()))
		} else if found {
			return s.store.ActivateMachine(ctx, licKey, machineID, legacyMachineID, label, cliVer, now)
		}
	}

	return lic, used, err
}

func (s *Server) writeActivateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeErrorJSON(w, http.StatusNotFound, "license key not found")
	case errors.Is(err, ErrLicenseRevoked):
		writeErrorJSON(w, http.StatusForbidden, "license has been revoked")
	case errors.Is(err, ErrLicenseExpired):
		writeErrorJSON(w, http.StatusForbidden, "license has expired")
	case errors.Is(err, ErrActivationLimitReached):
		writeErrorJSON(w, http.StatusConflict, "activation limit reached; deactivate an unused machine slot first")
	default:
		s.logger.Error("license activation error", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to activate license")
	}
}

type deactivateReq struct {
	Token           string `json:"token,omitempty"`
	LicenseKey      string `json:"license_key,omitempty"`
	MachineID       string `json:"machine_id"`
	LegacyMachineID string `json:"legacy_machine_id,omitempty"`
}

func (s *Server) handleDeactivate(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.activateLimiter.allow(ip) {
		w.Header().Set("Retry-After", "60")
		writeErrorJSON(w, http.StatusTooManyRequests, "rate limit exceeded")

		return
	}

	var req deactivateReq
	if !decodeLimitedJSON(w, r, maxActivateBodyBytes, &req) {
		return
	}

	token := strings.TrimSpace(req.Token)
	licKey := strings.TrimSpace(req.LicenseKey)
	machineID := strings.TrimSpace(req.MachineID)
	legacyMachineID := strings.TrimSpace(req.LegacyMachineID)

	if machineID == "" || len(machineID) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, "machine_id is required")
		return
	}

	if len(legacyMachineID) > maxIDLen {
		writeErrorJSON(w, http.StatusBadRequest, "legacy_machine_id exceeds maximum length")
		return
	}

	var (
		deactivated bool
		used        int
		err         error
	)

	switch {
	case token != "":
		licID, boundMachineID, verErr := s.verifyDeactivateToken(token, machineID, legacyMachineID)
		if verErr != nil {
			writeErrorJSON(w, http.StatusForbidden, "invalid license token for machine deactivation")
			return
		}

		deactivated, used, err = s.store.DeactivateMachineByID(r.Context(), licID, boundMachineID)
	case licKey != "" && len(licKey) <= maxIDLen:
		deactivated, used, err = s.store.DeactivateMachine(r.Context(), licKey, machineID, legacyMachineID)
	default:
		writeErrorJSON(w, http.StatusBadRequest, "token or license_key and machine_id are required")
		return
	}

	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErrorJSON(w, http.StatusNotFound, "license key not found")
			return
		}

		s.logger.Error("license deactivation error", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to deactivate license")

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		jsonKeyStatus:      "ok",
		"deactivated":      deactivated,
		"activations_used": used,
	})
}

func (s *Server) verifyDeactivateToken(token, machineID, legacyMachineID string) (string, string, error) {
	verifier, err := license.NewEd25519Verifier(s.cfg.publicKey)
	if err != nil {
		return "", "", err
	}

	claims, err := license.VerifyToken(token, verifier, s.now())
	if err != nil && !errors.Is(err, license.ErrExpired) {
		return "", "", err
	}

	licID := strings.TrimSpace(claims.LicenseID)
	boundMachineID := strings.TrimSpace(claims.MachineID)
	if licID == "" || boundMachineID == "" {
		return "", "", errors.New("unbound token cannot deactivate a machine slot")
	}

	matched := subtle.ConstantTimeCompare([]byte(boundMachineID), []byte(machineID)) == 1
	if !matched && legacyMachineID != "" {
		matched = subtle.ConstantTimeCompare([]byte(boundMachineID), []byte(legacyMachineID)) == 1
	}

	if !matched {
		return "", "", license.ErrMachineMismatch
	}

	return licID, boundMachineID, nil
}

type waitlistReq struct {
	Email    string `json:"email"`
	TeamSize string `json:"team_size"`
	Website  string `json:"website"`
}

func (s *Server) handleWaitlist(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.waitlistLimiter.allow(ip) {
		w.Header().Set("Retry-After", "60")
		writeErrorJSON(w, http.StatusTooManyRequests, "rate limit exceeded")

		return
	}

	var req waitlistReq
	if !decodeLimitedJSON(w, r, maxWaitlistBodyBytes, &req) {
		return
	}

	// Honeypot field: silently return 200 without storing bots.
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
		return
	}

	email, ok := validateWaitlistEmail(req.Email)
	if !ok {
		writeErrorJSON(w, http.StatusBadRequest, "valid email address is required")
		return
	}

	teamSize := strings.TrimSpace(req.TeamSize)
	if !isValidTeamSize(teamSize) {
		writeErrorJSON(w, http.StatusBadRequest, "team_size must be one of 2-5, 6-15, or 16+")
		return
	}

	if err := s.store.UpsertWaitlist(r.Context(), email, teamSize, "web", s.cfg.MaxWaitlistRows, s.now()); err != nil {
		if errors.Is(err, ErrWaitlistFull) {
			writeErrorJSON(w, http.StatusServiceUnavailable, "waitlist is currently full")
			return
		}

		s.logger.Error("waitlist insert failed", slog.String("err", err.Error()))
		writeErrorJSON(w, http.StatusInternalServerError, "failed to save waitlist request")

		return
	}

	s.logger.Info("waitlist signup recorded", slog.String("team_size", teamSize))
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

func (s *Server) isPolarNegCached(keyHash string) bool {
	now := s.now()

	s.polarNegMu.Lock()
	defer s.polarNegMu.Unlock()

	exp, ok := s.polarNegCache[keyHash]
	if !ok {
		return false
	}

	if !now.Before(exp) {
		delete(s.polarNegCache, keyHash)
		return false
	}

	return true
}

func (s *Server) setPolarNegCache(keyHash string) {
	now := s.now()

	s.polarNegMu.Lock()
	defer s.polarNegMu.Unlock()

	if len(s.polarNegCache) >= maxPolarNegEntries {
		s.prunePolarNegCacheLocked(now)
	}

	s.polarNegCache[keyHash] = now.Add(polarNegTTL)
}

func (s *Server) prunePolarNegCacheLocked(now time.Time) {
	for k, exp := range s.polarNegCache {
		if !now.Before(exp) {
			delete(s.polarNegCache, k)
		}
	}

	if len(s.polarNegCache) < maxPolarNegEntries {
		return
	}

	type entry struct {
		k   string
		exp time.Time
	}

	items := make([]entry, 0, len(s.polarNegCache))
	for k, exp := range s.polarNegCache {
		items = append(items, entry{k: k, exp: exp})
	}

	slices.SortFunc(items, func(a, b entry) int {
		if a.exp.Before(b.exp) {
			return -1
		}

		if a.exp.After(b.exp) {
			return 1
		}

		return cmp.Compare(a.k, b.k)
	})

	evict := min(len(items), max(1, maxPolarNegEntries/8))
	for i := range evict {
		delete(s.polarNegCache, items[i].k)
	}
}

func (s *Server) signLicenseToken(lic License, machineID string) (string, error) {
	var expiresAt time.Time
	if lic.ExpiresAt != "" {
		if parsed, err := parseFlexibleRFC3339(lic.ExpiresAt); err == nil {
			expiresAt = parsed.UTC()
		}
	}

	claims := license.Claims{
		LicenseID: lic.ID,
		Tier:      license.Tier(lic.Tier),
		Holder:    lic.HolderLabel,
		MachineID: strings.TrimSpace(machineID),
		IssuedAt:  s.now().UTC(),
		ExpiresAt: expiresAt,
		Features:  featuresForTier(lic.Tier),
	}

	token, err := license.EncodeEd25519Token(claims, s.cfg.privateKey)
	if err != nil {
		return "", fmt.Errorf("encode ed25519 token: %w", err)
	}

	return token, nil
}

func featuresForTier(tier string) []string {
	feats := []string{
		string(license.FeatureExportBasic),
		string(license.FeatureGuard),
		string(license.FeatureExportClient),
		string(license.FeatureExportHTML),
	}

	if strings.EqualFold(strings.TrimSpace(tier), string(license.TierTeam)) {
		feats = append(feats, string(license.FeatureTeamSync))
	}

	return feats
}

func validateWaitlistEmail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 5 || len(trimmed) > maxEmailLen {
		return "", false
	}

	if strings.ContainsAny(trimmed, " \t\r\n\x00<>") {
		return "", false
	}

	addr, err := mail.ParseAddress(trimmed)
	if err != nil || !strings.EqualFold(addr.Address, trimmed) {
		return "", false
	}

	local, domain, ok := strings.Cut(addr.Address, "@")
	if !ok || local == "" || domain == "" {
		return "", false
	}

	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", false
	}

	return strings.ToLower(addr.Address), true
}

func isValidTeamSize(size string) bool {
	switch size {
	case "2-5", "6-15", "16+":
		return true
	default:
		return false
	}
}

func cleanShortField(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)

	if len(s) > maxLen {
		return s[:maxLen]
	}

	return s
}

func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeErrorJSON(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}

		writeErrorJSON(w, http.StatusBadRequest, "failed to read request body")

		return false
	}

	if len(strings.TrimSpace(string(raw))) == 0 {
		writeErrorJSON(w, http.StatusBadRequest, "empty JSON body")
		return false
	}

	if err := json.Unmarshal(raw, dst); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal serialization error"}`))

		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeErrorJSON(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
