package license

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	validateProofPrefix  = "gs1-val"
	validateNonceBytes   = 16
	clockWatermarkName   = ".license-clock"
	maxWatermarkFileSize = 64
)

// ValidateRequest is the strictly metadata-only payload sent to POST /v1/licenses/validate.
type ValidateRequest struct {
	Token           string `json:"token"`
	MachineID       string `json:"machine_id"`
	LegacyMachineID string `json:"legacy_machine_id,omitempty"`
	Nonce           string `json:"nonce"`
}

// ValidateResponse is the JSON payload returned by POST /v1/licenses/validate.
// Active responses require a verified proof.
type ValidateResponse struct {
	Valid            bool   `json:"valid"`
	Status           string `json:"status,omitempty"`
	Revoked          bool   `json:"revoked,omitempty"`
	Deactivated      bool   `json:"deactivated,omitempty"`
	Expired          bool   `json:"expired,omitempty"`
	Reason           string `json:"reason,omitempty"`
	Error            string `json:"error,omitempty"`
	ServerTime       string `json:"server_time,omitempty"`
	NextCheckSeconds int    `json:"next_check_seconds,omitempty"`
	Nonce            string `json:"nonce,omitempty"`
	Signature        string `json:"signature,omitempty"`
	Key              string `json:"key,omitempty"`
}

// ValidatorFunc checks a cryptographically verified token against the license server.
type ValidatorFunc func(ctx context.Context, req ValidateRequest) (ValidateResponse, error)

// ValidateProofPayload builds the canonical message signed by the license server when
// attesting that a license validation response is currently active.
func ValidateProofPayload(nonce, licenseID, machineID, status, serverTime string) []byte {
	return []byte(
		validateProofPrefix + "\n" +
			nonce + "\n" +
			licenseID + "\n" +
			strings.TrimSpace(machineID) + "\n" +
			status + "\n" +
			serverTime,
	)
}

// LoadWithContext evaluates environment and config-file licenses offline first, and when
// opts.Validate is set and an active Pro/Team token is found, checks revocation and slot status
// online via opts.Validate. Short-lived tokens (<= 72h, e.g. 1-day trials) and tokens carrying
// require_online=true fail closed whenever the server is unreachable or unsupported.
func LoadWithContext(ctx context.Context, opts Options) Status {
	return loadWithContext(ctx, opts, newValidateNonce)
}

func loadWithContext(ctx context.Context, opts Options, nonceSource func() (string, error)) Status {
	if ctx == nil {
		ctx = context.Background()
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	verifier := opts.Verifier
	if verifier == nil {
		verifier = DefaultVerifier()
	}

	cfgPath := opts.ConfigPath
	if cfgPath == "" && !opts.DisableFile {
		cfgPath, _ = DefaultConfigPath()
	}

	base := Status{
		Tier:         TierFree,
		Source:       sourceNone,
		ConfigPath:   cfgPath,
		Algorithm:    verifier.Algorithm(),
		RequirePro:   opts.RequirePro,
		Reason:       "no license configured",
		Capabilities: capabilitiesForTier(TierFree),
	}

	source, token, found, readErr := resolveRawToken(opts, cfgPath)
	if !found {
		return base
	}

	if readErr != nil {
		base.Source = source
		base.Reason = readErr.Error()
		return base
	}

	localNow := nowFn().UTC()
	effectiveNow := localNow

	useWatermark := opts.Validate != nil && cfgPath != "" && !opts.DisableFile
	if useWatermark {
		if wm, ok := readClockWatermark(cfgPath); ok && wm.After(effectiveNow.Add(maxClockSkew)) {
			effectiveNow = wm
		}
	}

	allowedMachineIDs := resolveAllowedMachineIDs(opts)
	status, claims, ok := evaluateTokenWithClaims(base, source, token, verifier, effectiveNow, allowedMachineIDs)
	if !ok {
		if status.Expired && useWatermark {
			writeClockWatermark(cfgPath, effectiveNow)
		}

		return status
	}

	if opts.Validate == nil {
		return status
	}

	if useWatermark {
		writeClockWatermark(cfgPath, effectiveNow)
	}

	return verifyOnline(ctx, nonceSource, opts, base, status, source, cfgPath, token, claims, verifier, allowedMachineIDs, effectiveNow, useWatermark)
}

func resolveRawToken(opts Options, cfgPath string) (source, token string, found bool, err error) {
	if !opts.DisableEnv {
		envKey := strings.TrimSpace(opts.EnvKey)
		if envKey == "" {
			envKey = strings.TrimSpace(os.Getenv(EnvLicenseKey))
		}

		if envKey != "" {
			return sourceEnv, envKey, true, nil
		}
	}

	if opts.DisableFile || cfgPath == "" {
		return sourceNone, "", false, nil
	}

	tok, ok, loadErr := loadTokenFromFile(cfgPath)
	if !ok {
		return sourceNone, "", false, nil
	}

	return sourceFile, tok, true, loadErr
}

func evaluateTokenWithClaims(
	base Status,
	source, token string,
	verifier Verifier,
	now time.Time,
	allowedMachineIDs []string,
) (Status, Claims, bool) {
	base.Source = source

	claims, err := VerifyTokenForMachines(token, verifier, now, allowedMachineIDs...)
	if err != nil {
		base.Reason = err.Error()
		if errors.Is(err, ErrExpired) {
			base.Expired = true
		}

		return base, Claims{}, false
	}

	tier := normalizeTier(claims.Tier)
	if tier == TierFree {
		base.Reason = "license claims specify free tier"
		return base, Claims{}, false
	}

	base.Tier = tier
	base.Valid = true
	base.Active = true
	base.DeviceBound = strings.TrimSpace(claims.MachineID) != ""
	base.LicenseID = claims.LicenseID
	base.Holder = claims.Holder
	base.ExpiresAt = claims.ExpiresAt
	base.Reason = "active"
	base.Capabilities = capabilitiesForTier(tier)

	return base, claims, true
}

func verifyOnline(
	ctx context.Context,
	nonceSource func() (string, error),
	opts Options,
	base, active Status,
	source, cfgPath, token string,
	claims Claims,
	verifier Verifier,
	allowedMachineIDs []string,
	effectiveNow time.Time,
	useWatermark bool,
) Status {
	mustVerify := requiresOnlineValidation(claims, effectiveNow)

	nonce, err := nonceSource()
	if err != nil {
		if mustVerify {
			return inactiveStatus(base, source, ErrValidationRequired.Error())
		}

		return active
	}

	resp, valErr := opts.Validate(ctx, buildValidateRequest(token, allowedMachineIDs, nonce))
	if valErr != nil {
		return handleValidationError(base, active, source, valErr, mustVerify)
	}

	if rej, rejected := evaluateRejectedResponse(base, source, resp); rejected {
		removeFileLicense(source, cfgPath)
		return rej
	}

	serverTime, ok := verifyActiveValidationProof(resp, nonce, claims, verifier)
	if !ok {
		return inactiveStatus(base, source, "license validation signature verification failed")
	}

	if serverTime.After(effectiveNow) {
		effectiveNow = serverTime
	}

	if useWatermark {
		writeClockWatermark(cfgPath, effectiveNow)
	}

	if st, denied := checkClaimsAgainstServerTime(base, source, cfgPath, claims, serverTime); denied {
		return st
	}

	active = maybeApplyRefreshedToken(base, active, claims, source, cfgPath, token, resp.Key, verifier, effectiveNow, allowedMachineIDs)
	active.VerifiedOnline = true
	active.Reason = "active (verified)"

	return active
}

func buildValidateRequest(token string, allowedMachineIDs []string, nonce string) ValidateRequest {
	req := ValidateRequest{Token: token, Nonce: nonce}
	if len(allowedMachineIDs) > 0 {
		req.MachineID = allowedMachineIDs[0]
	}

	if len(allowedMachineIDs) > 1 {
		req.LegacyMachineID = allowedMachineIDs[1]
	}

	return req
}

func removeFileLicense(source, cfgPath string) {
	if source == sourceFile && cfgPath != "" {
		_ = RemoveFile(cfgPath)
	}
}

func checkClaimsAgainstServerTime(base Status, source, cfgPath string, claims Claims, serverTime time.Time) (Status, bool) {
	if !claims.ExpiresAt.IsZero() && serverTime.After(claims.ExpiresAt) {
		removeFileLicense(source, cfgPath)
		expired := inactiveStatus(base, source, ErrExpired.Error())
		expired.Expired = true

		return expired, true
	}

	if !claims.IssuedAt.IsZero() && serverTime.Add(maxClockSkew).Before(claims.IssuedAt) {
		return inactiveStatus(base, source, ErrNotYetValid.Error()), true
	}

	return Status{}, false
}

func maybeApplyRefreshedToken(
	base, active Status,
	current Claims,
	source, cfgPath, currentToken, rawKey string,
	verifier Verifier,
	effectiveNow time.Time,
	allowedMachineIDs []string,
) Status {
	refreshed := strings.TrimSpace(rawKey)
	if refreshed == "" || refreshed == strings.TrimSpace(currentToken) {
		return active
	}

	newStatus, newClaims, valid := evaluateTokenWithClaims(base, source, refreshed, verifier, effectiveNow, allowedMachineIDs)
	if !valid || !canReplaceClaims(current, newClaims) {
		return active
	}

	if source == sourceFile && cfgPath != "" {
		_ = SaveFile(cfgPath, File{Key: refreshed, Algorithm: verifier.Algorithm()})
	}

	return newStatus
}

func canReplaceClaims(current, candidate Claims) bool {
	if current.LicenseID != candidate.LicenseID {
		return false
	}

	if !current.IssuedAt.IsZero() && (candidate.IssuedAt.IsZero() || candidate.IssuedAt.Before(current.IssuedAt)) {
		return false
	}

	if current.RequireOnline && !candidate.RequireOnline {
		return false
	}

	if strings.TrimSpace(current.MachineID) != "" && strings.TrimSpace(candidate.MachineID) == "" {
		return false
	}

	return true
}

func handleValidationError(base, active Status, source string, err error, mustVerify bool) Status {
	if errors.Is(err, ErrValidationUnsupported) {
		if mustVerify {
			return inactiveStatus(base, source, ErrValidationUnsupported.Error())
		}

		active.Reason = "active (offline; server does not support online validation)"
		return active
	}

	if mustVerify {
		return inactiveStatus(base, source, fmt.Sprintf("%s: server unreachable", ErrValidationRequired))
	}

	active.Reason = "active (offline; server unreachable)"
	return active
}

func evaluateRejectedResponse(base Status, source string, resp ValidateResponse) (Status, bool) {
	st := strings.ToLower(strings.TrimSpace(resp.Status))
	detail := strings.ToLower(strings.TrimSpace(resp.Reason + " " + resp.Error))
	kind := classifyRejectionKind(resp, st, detail)

	if kind == "" && resp.Valid && (st == "" || st == "active") {
		return Status{}, false
	}

	out := inactiveStatus(base, source, "")
	switch kind {
	case "revoked":
		out.Revoked = true
		out.Reason = ErrRevoked.Error()
	case "deactivated":
		out.Deactivated = true
		out.Reason = ErrDeactivated.Error()
	case "expired":
		out.Expired = true
		out.Reason = ErrExpired.Error()
	case "not_found":
		out.Revoked = true
		out.Reason = "license no longer found"
	default:
		out.Reason = firstSanitizedReason(resp.Reason, resp.Error, "license validation rejected")
	}

	return out, true
}

func classifyRejectionKind(resp ValidateResponse, st, detail string) string {
	switch {
	case resp.Revoked || st == "revoked" || strings.Contains(detail, "revoked"):
		return "revoked"
	case resp.Deactivated || st == "deactivated" || st == "slot_deactivated" || strings.Contains(detail, "deactivat") || strings.Contains(detail, "not activated"):
		return "deactivated"
	case resp.Expired || st == "expired" || strings.Contains(detail, "expired"):
		return "expired"
	case st == "not_found":
		return "not_found"
	default:
		return ""
	}
}

func firstSanitizedReason(candidates ...string) string {
	for _, c := range candidates {
		if msg := sanitize.Terminal(strings.TrimSpace(c)); msg != "" {
			return msg
		}
	}

	return ""
}

func verifyActiveValidationProof(resp ValidateResponse, nonce string, claims Claims, verifier Verifier) (time.Time, bool) {
	if !resp.Valid {
		return time.Time{}, false
	}

	if resp.Nonce != "" && subtle.ConstantTimeCompare([]byte(resp.Nonce), []byte(nonce)) != 1 {
		return time.Time{}, false
	}

	serverTime, ok := parseServerTime(resp.ServerTime)
	if !ok {
		return time.Time{}, false
	}

	sigStr := strings.TrimSpace(resp.Signature)
	if sigStr == "" {
		return time.Time{}, false
	}

	sigBytes, err := base64.RawURLEncoding.Strict().DecodeString(sigStr)
	if err != nil || len(sigBytes) == 0 {
		return time.Time{}, false
	}

	payload := ValidateProofPayload(nonce, claims.LicenseID, claims.MachineID, "active", strings.TrimSpace(resp.ServerTime))
	if err := verifier.Verify(payload, sigBytes); err != nil {
		return time.Time{}, false
	}

	return serverTime, true
}

func parseServerTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}

	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, false
	}

	return t.UTC(), true
}

func requiresOnlineValidation(claims Claims, now time.Time) bool {
	if claims.RequireOnline {
		return true
	}

	if claims.ExpiresAt.IsZero() {
		return false
	}

	if !claims.IssuedAt.IsZero() {
		return claims.ExpiresAt.Sub(claims.IssuedAt) <= shortLivedTokenMaxAge
	}

	return claims.ExpiresAt.Sub(now) <= shortLivedTokenMaxAge
}

func inactiveStatus(base Status, source, reason string) Status {
	base.Tier = TierFree
	base.Valid = false
	base.Active = false
	base.Source = source
	base.Reason = reason
	base.Capabilities = capabilitiesForTier(TierFree)

	return base
}

func newValidateNonce() (string, error) {
	var buf [validateNonceBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generating validation nonce: %w", err)
	}

	return hex.EncodeToString(buf[:]), nil
}

func readClockWatermark(cfgPath string) (time.Time, bool) {
	dir := filepath.Dir(filepath.Clean(cfgPath))
	root, err := os.OpenRoot(dir)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = root.Close() }()

	linfo, err := root.Lstat(clockWatermarkName)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() || linfo.Size() > maxWatermarkFileSize {
		return time.Time{}, false
	}

	f, err := root.Open(clockWatermarkName)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return time.Time{}, false
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxWatermarkFileSize))
	if err != nil {
		return time.Time{}, false
	}

	sec, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, false
	}

	return time.Unix(sec, 0).UTC(), true
}

func writeClockWatermark(cfgPath string, t time.Time) {
	sec := t.UTC().Unix()
	if sec <= 0 {
		return
	}

	if prev, ok := readClockWatermark(cfgPath); ok && prev.Unix() >= sec {
		return
	}

	dir := filepath.Dir(filepath.Clean(cfgPath))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}

	target := filepath.Join(dir, clockWatermarkName)
	if info, err := os.Lstat(target); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return
	}

	tmp, err := os.CreateTemp(dir, ".license-clock-*.tmp")
	if err != nil {
		return
	}

	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}

	if _, err := io.WriteString(tmp, strconv.FormatInt(sec, 10)+"\n"); err != nil {
		_ = tmp.Close()
		return
	}

	if err := tmp.Close(); err != nil {
		return
	}

	if err := os.Rename(tmpName, target); err != nil {
		return
	}

	cleanup = false
}
