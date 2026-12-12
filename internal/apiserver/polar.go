package apiserver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxWebhookDrift        = 5 * time.Minute
	subscriptionGraceDays  = 14
	polarValidateTimeout   = 5 * time.Second
	maxPolarValidateBytes  = 64 * 1024
	defaultMaxActivations  = 5
	pendingLicensePrefix   = "PENDING-"
	polarStatusGranted     = "granted"
	webhookStatusProcessed = "processed"
	webhookStatusIgnored   = "ignored"
)

var (
	// ErrWebhookUnauthorized indicates missing secret, invalid signature, or stale timestamp.
	ErrWebhookUnauthorized = errors.New("unauthorized webhook signature")
	// ErrInvalidWebhookPayload indicates malformed webhook JSON payload.
	ErrInvalidWebhookPayload = errors.New("invalid webhook payload")
)

type polarWebhookEnvelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type polarWebhookData struct {
	ID               string                  `json:"id"`
	Status           string                  `json:"status"`
	Paid             bool                    `json:"paid"`
	Amount           int64                   `json:"amount"`
	TotalAmount      int64                   `json:"total_amount"`
	Currency         string                  `json:"currency"`
	OrderID          string                  `json:"order_id"`
	SubscriptionID   string                  `json:"subscription_id"`
	CustomerID       string                  `json:"customer_id"`
	CurrentPeriodEnd string                  `json:"current_period_end"`
	RevokedAt        string                  `json:"revoked_at"`
	EndedAt          string                  `json:"ended_at"`
	Customer         *polarCustomer          `json:"customer"`
	Product          *polarProduct           `json:"product"`
	Metadata         map[string]any          `json:"metadata"`
	Properties       *polarBenefitProperties `json:"properties"`
}

type polarCustomer struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

type polarProduct struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Metadata map[string]any `json:"metadata"`
}

type polarBenefitProperties struct {
	LicenseKey       string         `json:"license_key"`
	LicenseKeyID     string         `json:"license_key_id"`
	MaxActivations   int            `json:"max_activations"`
	LimitActivations int            `json:"limit_activations"`
	ExpiresAt        string         `json:"expires_at"`
	Metadata         map[string]any `json:"metadata"`
}

type polarValidateRequest struct {
	Key            string `json:"key"`
	OrganizationID string `json:"organization_id"`
}

type polarValidateResponse struct {
	ID               string         `json:"id"`
	Key              string         `json:"key"`
	Status           string         `json:"status"`
	LimitActivations int            `json:"limit_activations"`
	MaxActivations   int            `json:"max_activations"`
	ExpiresAt        string         `json:"expires_at"`
	Customer         *polarCustomer `json:"customer"`
	Metadata         map[string]any `json:"metadata"`
}

// VerifyPolarWebhookSignature verifies Standard Webhooks / Polar HMAC-SHA256 signatures and 5-minute timestamp drift.
func VerifyPolarWebhookSignature(secret string, headers http.Header, rawBody []byte, now time.Time) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("%w: webhook secret not configured", ErrWebhookUnauthorized)
	}

	webhookID := strings.TrimSpace(headers.Get("webhook-id"))
	webhookTS := strings.TrimSpace(headers.Get("webhook-timestamp"))
	webhookSig := strings.TrimSpace(headers.Get("webhook-signature"))

	if webhookID == "" || webhookTS == "" || webhookSig == "" {
		return fmt.Errorf("%w: missing standard webhook headers", ErrWebhookUnauthorized)
	}

	tsSec, err := strconv.ParseInt(webhookTS, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid webhook-timestamp", ErrWebhookUnauthorized)
	}

	drift := now.Sub(time.Unix(tsSec, 0))
	if drift < 0 {
		drift = -drift
	}

	if drift > maxWebhookDrift {
		return fmt.Errorf("%w: webhook timestamp outside 5-minute window", ErrWebhookUnauthorized)
	}

	candidates := polarSecretCandidates(secret)
	if len(candidates) == 0 {
		return fmt.Errorf("%w: empty secret candidates", ErrWebhookUnauthorized)
	}

	signed := webhookID + "." + webhookTS + "." + string(rawBody)
	expectedMACs := make([][]byte, 0, len(candidates))

	for _, key := range candidates {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(signed))
		expectedMACs = append(expectedMACs, mac.Sum(nil))
	}

	for part := range strings.FieldsSeq(webhookSig) {
		version, sigB64, ok := strings.Cut(part, ",")
		if !ok || version != "v1" || sigB64 == "" {
			continue
		}

		sigBytes, err := decodeSignatureB64(sigB64)
		if err != nil {
			continue
		}

		for _, expected := range expectedMACs {
			if hmac.Equal(sigBytes, expected) {
				return nil
			}
		}
	}

	return fmt.Errorf("%w: signature mismatch", ErrWebhookUnauthorized)
}

func polarSecretCandidates(secret string) [][]byte {
	var out [][]byte

	seen := make(map[string]bool)
	add := func(b []byte) {
		if len(b) == 0 {
			return
		}

		k := string(b)
		if seen[k] {
			return
		}

		seen[k] = true
		out = append(out, b)
	}

	switch {
	case strings.HasPrefix(secret, "whsec_"):
		trimmed := strings.TrimPrefix(secret, "whsec_")
		if decoded, err := decodeBase64Flexible(trimmed); err == nil {
			add(decoded)
		}

		add([]byte(secret))
	case strings.HasPrefix(secret, "polar_whs_"):
		add([]byte(secret))

		trimmed := strings.TrimPrefix(secret, "polar_whs_")
		if decoded, err := decodeBase64Flexible(trimmed); err == nil {
			add(decoded)
		}
	default:
		add([]byte(secret))

		if decoded, err := decodeBase64Flexible(secret); err == nil {
			add(decoded)
		}
	}

	return out
}

func decodeSignatureB64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}

	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}

	return nil, errors.New("invalid base64 signature")
}

// ProcessPolarWebhook records webhook_events idempotently and updates SQLite license state in a single transaction.
// It returns duplicate=true when eventID was already processed.
func (s *Store) ProcessPolarWebhook(ctx context.Context, eventID string, rawBody []byte, now time.Time) (duplicate bool, eventType string, err error) {
	var env polarWebhookEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return false, "", fmt.Errorf("%w: %w", ErrInvalidWebhookPayload, err)
	}

	eventType = strings.TrimSpace(env.Type)
	if eventType == "" {
		return false, "", fmt.Errorf("%w: missing event type", ErrInvalidWebhookPayload)
	}

	var data polarWebhookData
	if len(env.Data) > 0 && string(bytes.TrimSpace(env.Data)) != "null" {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			return false, eventType, fmt.Errorf("%w: data: %w", ErrInvalidWebhookPayload, err)
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, eventType, fmt.Errorf("begin webhook tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM webhook_events WHERE event_id = ?`, eventID).Scan(&exists)

	switch {
	case err == nil:
		return true, eventType, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, eventType, fmt.Errorf("check webhook idempotency: %w", err)
	}

	status, summary, procErr := applyPolarEventTx(ctx, tx, eventType, data, now)
	if procErr != nil {
		return false, eventType, procErr
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO webhook_events (event_id, event_type, status, summary, received_at)
		VALUES (?, ?, ?, ?, ?)`,
		eventID, eventType, status, summary, now.UTC().Format(time.RFC3339),
	); err != nil {
		return false, eventType, fmt.Errorf("insert webhook_event: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, eventType, fmt.Errorf("commit webhook tx: %w", err)
	}

	return false, eventType, nil
}

func applyPolarEventTx(ctx context.Context, tx *sql.Tx, eventType string, data polarWebhookData, now time.Time) (string, string, error) {
	switch eventType {
	case "order.paid", "order.created":
		return handlePolarOrderEventTx(ctx, tx, eventType, data, now)
	case "benefit_grant.created", "benefit_grant.updated":
		return handlePolarBenefitGrantTx(ctx, tx, eventType, data, now)
	case "order.refunded", "benefit_grant.revoked", "subscription.revoked", "subscription.canceled":
		return handlePolarRevokeTx(ctx, tx, eventType, data, now)
	case "subscription.active", "subscription.updated":
		return handlePolarSubscriptionTx(ctx, tx, eventType, data, now)
	default:
		return webhookStatusIgnored, "unhandled event type", nil
	}
}

func handlePolarOrderEventTx(ctx context.Context, tx *sql.Tx, eventType string, data polarWebhookData, now time.Time) (string, string, error) {
	isPaid := eventType == "order.paid" || strings.EqualFold(data.Status, "paid") || data.Paid
	if !isPaid {
		return webhookStatusIgnored, "order not paid", nil
	}

	orderID := strings.TrimSpace(data.ID)
	if orderID == "" {
		orderID = strings.TrimSpace(data.OrderID)
	}

	if orderID == "" {
		return webhookStatusIgnored, "missing order id", nil
	}

	email := ""
	if data.Customer != nil {
		email = data.Customer.Email
	}

	emailHash := hashEmail(email)
	holderLabel := maskEmail(email)

	amount := data.TotalAmount
	if amount == 0 {
		amount = data.Amount
	}

	currency := strings.ToUpper(strings.TrimSpace(data.Currency))
	if currency == "" {
		currency = "USD"
	}

	tier := extractTierFromMeta(data.Product, data.Metadata, nil)
	billing := extractBillingFromMeta(data.Product, data.Metadata, data.SubscriptionID)
	nowStr := now.UTC().Format(time.RFC3339)

	existing, found, err := findLicenseTx(ctx, tx, "", orderID, data.SubscriptionID, "")
	if err != nil {
		return "", "", err
	}

	if found {
		if _, err := tx.ExecContext(ctx, `
			UPDATE licenses
			SET polar_order_id = ?,
				polar_subscription_id = CASE WHEN ? != '' THEN ? ELSE polar_subscription_id END,
				holder_email_hash = CASE WHEN ? != '' THEN ? ELSE holder_email_hash END,
				holder_label = CASE WHEN ? != '' THEN ? ELSE holder_label END,
				tier = ?,
				billing = ?,
				amount_cents = ?,
				currency = ?,
				updated_at = ?
			WHERE id = ?`,
			orderID,
			data.SubscriptionID, data.SubscriptionID,
			emailHash, emailHash,
			holderLabel, holderLabel,
			tier, billing, amount, currency, nowStr, existing.ID,
		); err != nil {
			return "", "", fmt.Errorf("update license from order: %w", err)
		}

		return webhookStatusProcessed, fmt.Sprintf("updated order=%s tier=%s", orderID, tier), nil
	}

	licID, err := randomID("lic")
	if err != nil {
		return "", "", err
	}

	pendingKey := pendingLicensePrefix + orderID
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO licenses (
			id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		) VALUES (?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?)`,
		licID, pendingKey, orderID, data.SubscriptionID,
		emailHash, holderLabel, tier, billing, amount, currency,
		defaultMaxActivations, nowStr, nowStr,
	); err != nil {
		return "", "", fmt.Errorf("insert pending license from order: %w", err)
	}

	return webhookStatusProcessed, fmt.Sprintf("created pending order=%s tier=%s", orderID, tier), nil
}

func handlePolarBenefitGrantTx(ctx context.Context, tx *sql.Tx, eventType string, data polarWebhookData, now time.Time) (string, string, error) {
	if data.Properties == nil || strings.TrimSpace(data.Properties.LicenseKey) == "" {
		return webhookStatusIgnored, "benefit_grant missing license_key", nil
	}

	licKey := strings.TrimSpace(data.Properties.LicenseKey)
	polarLicID := strings.TrimSpace(data.Properties.LicenseKeyID)
	maxAct := data.Properties.MaxActivations

	if maxAct <= 0 {
		maxAct = data.Properties.LimitActivations
	}

	if maxAct <= 0 {
		maxAct = defaultMaxActivations
	}

	email := ""
	if data.Customer != nil {
		email = data.Customer.Email
	}

	emailHash := hashEmail(email)
	holderLabel := maskEmail(email)
	nowStr := now.UTC().Format(time.RFC3339)

	revokedAt := ""
	revokeReason := ""

	if strings.TrimSpace(data.RevokedAt) != "" {
		revokedAt = normalizeRFC3339OrNow(data.RevokedAt, now)
		revokeReason = eventType
	}

	expiresAt := normalizeOptionalRFC3339(data.Properties.ExpiresAt)

	existing, found, err := findLicenseTx(ctx, tx, polarLicID, data.OrderID, data.SubscriptionID, licKey)
	if err != nil {
		return "", "", err
	}

	if found {
		nextKey := existing.LicenseKey
		if nextKey == "" || strings.HasPrefix(nextKey, pendingLicensePrefix) {
			nextKey = licKey
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE licenses
			SET license_key = ?,
				polar_license_id = CASE WHEN ? != '' THEN ? ELSE polar_license_id END,
				polar_order_id = CASE WHEN ? != '' THEN ? ELSE polar_order_id END,
				polar_subscription_id = CASE WHEN ? != '' THEN ? ELSE polar_subscription_id END,
				holder_email_hash = CASE WHEN holder_email_hash = '' AND ? != '' THEN ? ELSE holder_email_hash END,
				holder_label = CASE WHEN holder_label = '' AND ? != '' THEN ? ELSE holder_label END,
				max_activations = ?,
				expires_at = CASE WHEN ? != '' THEN ? ELSE expires_at END,
				revoked_at = CASE WHEN ? != '' THEN ? ELSE revoked_at END,
				revoke_reason = CASE WHEN ? != '' THEN ? ELSE revoke_reason END,
				updated_at = ?
			WHERE id = ?`,
			nextKey,
			polarLicID, polarLicID,
			data.OrderID, data.OrderID,
			data.SubscriptionID, data.SubscriptionID,
			emailHash, emailHash,
			holderLabel, holderLabel,
			maxAct,
			expiresAt, expiresAt,
			revokedAt, revokedAt,
			revokeReason, revokeReason,
			nowStr, existing.ID,
		); err != nil {
			return "", "", fmt.Errorf("update license from benefit_grant: %w", err)
		}

		return webhookStatusProcessed, "bound key to " + existing.ID, nil
	}

	licID, err := randomID("lic")
	if err != nil {
		return "", "", err
	}

	tier := extractTierFromMeta(data.Product, data.Metadata, data.Properties.Metadata)
	billing := extractBillingFromMeta(data.Product, data.Metadata, data.SubscriptionID)

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO licenses (
			id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 'USD', ?, ?, ?, ?, ?, ?)`,
		licID, licKey, polarLicID, data.OrderID, data.SubscriptionID,
		emailHash, holderLabel, tier, billing,
		maxAct, expiresAt, revokedAt, revokeReason, nowStr, nowStr,
	); err != nil {
		return "", "", fmt.Errorf("insert license from benefit_grant: %w", err)
	}

	return webhookStatusProcessed, "created license " + licID, nil
}

func handlePolarRevokeTx(ctx context.Context, tx *sql.Tx, eventType string, data polarWebhookData, now time.Time) (string, string, error) {
	orderID := data.OrderID
	subID := data.SubscriptionID

	switch eventType {
	case "order.refunded":
		if orderID == "" {
			orderID = data.ID
		}
	case "subscription.revoked", "subscription.canceled":
		if subID == "" {
			subID = data.ID
		}
	}

	var polarLicID, licKey string
	if data.Properties != nil {
		polarLicID = data.Properties.LicenseKeyID
		licKey = data.Properties.LicenseKey
	}

	existing, found, err := findLicenseTx(ctx, tx, polarLicID, orderID, subID, licKey)
	if err != nil {
		return "", "", err
	}

	if !found {
		return webhookStatusIgnored, "no matching license to revoke", nil
	}

	nowStr := now.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `
		UPDATE licenses SET revoked_at = ?, revoke_reason = ?, updated_at = ?
		WHERE id = ?`,
		nowStr, eventType, nowStr, existing.ID,
	); err != nil {
		return "", "", fmt.Errorf("revoke license from webhook: %w", err)
	}

	return webhookStatusProcessed, "revoked " + existing.ID, nil
}

func handlePolarSubscriptionTx(ctx context.Context, tx *sql.Tx, eventType string, data polarWebhookData, now time.Time) (string, string, error) {
	subID := strings.TrimSpace(data.ID)
	if subID == "" {
		subID = strings.TrimSpace(data.SubscriptionID)
	}

	if subID == "" {
		return webhookStatusIgnored, "missing subscription id", nil
	}

	existing, found, err := findLicenseTx(ctx, tx, "", data.OrderID, subID, "")
	if err != nil {
		return "", "", err
	}

	if !found {
		return webhookStatusIgnored, "subscription license not found", nil
	}

	nowStr := now.UTC().Format(time.RFC3339)

	if strings.TrimSpace(data.RevokedAt) != "" {
		revAt := normalizeRFC3339OrNow(data.RevokedAt, now)
		if _, err := tx.ExecContext(ctx, `
			UPDATE licenses SET revoked_at = ?, revoke_reason = ?, updated_at = ?
			WHERE id = ?`,
			revAt, eventType, nowStr, existing.ID,
		); err != nil {
			return "", "", fmt.Errorf("revoke subscription license: %w", err)
		}

		return webhookStatusProcessed, "revoked subscription " + subID, nil
	}

	expiresAt := existing.ExpiresAt
	if cpe := strings.TrimSpace(data.CurrentPeriodEnd); cpe != "" {
		if parsed, err := parseFlexibleRFC3339(cpe); err == nil {
			expiresAt = parsed.Add(subscriptionGraceDays * 24 * time.Hour).UTC().Format(time.RFC3339)
		}
	}

	clearRevoke := strings.EqualFold(data.Status, "active") &&
		data.RevokedAt == "" &&
		data.EndedAt == "" &&
		isPolarAutoRevokeReason(existing.RevokeReason)

	if _, err := tx.ExecContext(ctx, `
		UPDATE licenses
		SET expires_at = ?,
			revoked_at = CASE WHEN ? THEN '' ELSE revoked_at END,
			revoke_reason = CASE WHEN ? THEN '' ELSE revoke_reason END,
			updated_at = ?
		WHERE id = ?`,
		expiresAt, clearRevoke, clearRevoke, nowStr, existing.ID,
	); err != nil {
		return "", "", fmt.Errorf("update subscription license: %w", err)
	}

	return webhookStatusProcessed, "updated subscription " + subID, nil
}

func findLicenseTx(ctx context.Context, tx *sql.Tx, polarLicID, orderID, subID, licKey string) (License, bool, error) {
	queries := []struct {
		query string
		val   string
	}{
		{query: `SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id, holder_email_hash, holder_label, tier, billing, amount_cents, currency, max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at FROM licenses WHERE polar_license_id = ? LIMIT 1`, val: strings.TrimSpace(polarLicID)},
		{query: `SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id, holder_email_hash, holder_label, tier, billing, amount_cents, currency, max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at FROM licenses WHERE license_key = ? LIMIT 1`, val: strings.TrimSpace(licKey)},
		{query: `SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id, holder_email_hash, holder_label, tier, billing, amount_cents, currency, max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at FROM licenses WHERE polar_order_id = ? LIMIT 1`, val: strings.TrimSpace(orderID)},
		{query: `SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id, holder_email_hash, holder_label, tier, billing, amount_cents, currency, max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at FROM licenses WHERE polar_subscription_id = ? LIMIT 1`, val: strings.TrimSpace(subID)},
	}

	for _, q := range queries {
		if q.val == "" {
			continue
		}

		lic, err := scanLicenseRow(tx.QueryRowContext(ctx, q.query, q.val))
		if err == nil {
			return lic, true, nil
		}

		if !errors.Is(err, ErrNotFound) {
			return License{}, false, err
		}
	}

	return License{}, false, nil
}

// ValidatePolarKeyFallback queries Polar's customer portal validate endpoint and upserts the granted license into SQLite.
func (s *Server) ValidatePolarKeyFallback(ctx context.Context, licenseKey string) (bool, error) {
	if s.cfg.PolarOrgID == "" {
		return false, nil
	}

	keyHash := hashEmail(licenseKey)
	if s.isPolarNegCached(keyHash) {
		return false, nil
	}

	if s.polarLimiter != nil && !s.polarLimiter.allow("global") {
		return false, errors.New("polar validate rate limit exceeded")
	}

	if s.polarSem != nil {
		select {
		case s.polarSem <- struct{}{}:
			defer func() { <-s.polarSem }()
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	if s.isPolarNegCached(keyHash) {
		return false, nil
	}

	parsed, granted, err := s.fetchPolarValidation(ctx, licenseKey, keyHash)
	if err != nil || !granted {
		return false, err
	}

	if err := s.upsertPolarValidatedLicense(ctx, licenseKey, parsed); err != nil {
		return false, err
	}

	return true, nil
}

func (s *Server) fetchPolarValidation(ctx context.Context, licenseKey, keyHash string) (polarValidateResponse, bool, error) {
	vctx, cancel := context.WithTimeout(ctx, polarValidateTimeout)
	defer cancel()

	bodyBytes, err := json.Marshal(polarValidateRequest{
		Key:            licenseKey,
		OrganizationID: s.cfg.PolarOrgID,
	})
	if err != nil {
		return polarValidateResponse{}, false, fmt.Errorf("marshal polar validate: %w", err)
	}

	endpoint := s.cfg.PolarAPIBase + "/v1/customer-portal/license-keys/validate"

	req, err := http.NewRequestWithContext(vctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return polarValidateResponse{}, false, fmt.Errorf("build polar validate request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitspend-api/1.0")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return polarValidateResponse{}, false, fmt.Errorf("call polar validate: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			s.setPolarNegCache(keyHash)
		}

		return polarValidateResponse{}, false, nil
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPolarValidateBytes))
	if err != nil {
		return polarValidateResponse{}, false, fmt.Errorf("read polar validate response: %w", err)
	}

	var parsed polarValidateResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return polarValidateResponse{}, false, fmt.Errorf("parse polar validate response: %w", err)
	}

	if !strings.EqualFold(strings.TrimSpace(parsed.Status), polarStatusGranted) {
		s.setPolarNegCache(keyHash)
		return polarValidateResponse{}, false, nil
	}

	return parsed, true, nil
}

func (s *Server) upsertPolarValidatedLicense(ctx context.Context, licenseKey string, parsed polarValidateResponse) error {
	maxAct := parsed.LimitActivations
	if maxAct <= 0 {
		maxAct = parsed.MaxActivations
	}

	if maxAct <= 0 {
		maxAct = defaultMaxActivations
	}

	email := ""
	if parsed.Customer != nil {
		email = parsed.Customer.Email
	}

	expiresAt := normalizeOptionalRFC3339(parsed.ExpiresAt)
	billing := billingOneTime

	if expiresAt != "" {
		billing = billingMonthly
	}

	tier := extractTierFromMeta(nil, parsed.Metadata, nil)
	nowStr := s.now().UTC().Format(time.RFC3339)

	licID, err := randomID("lic")
	if err != nil {
		return err
	}

	_, err = s.store.db.ExecContext(ctx, `
		INSERT INTO licenses (
			id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		) VALUES (?, ?, ?, '', '', ?, ?, ?, ?, 0, 'USD', ?, ?, '', '', ?, ?)
		ON CONFLICT(license_key) DO UPDATE SET
			polar_license_id = CASE WHEN excluded.polar_license_id != '' THEN excluded.polar_license_id ELSE licenses.polar_license_id END,
			max_activations = excluded.max_activations,
			expires_at = CASE WHEN excluded.expires_at != '' THEN excluded.expires_at ELSE licenses.expires_at END,
			updated_at = excluded.updated_at`,
		licID, licenseKey, parsed.ID,
		hashEmail(email), maskEmail(email), tier, billing,
		maxAct, expiresAt, nowStr, nowStr,
	)
	if err != nil {
		return fmt.Errorf("upsert validated polar license: %w", err)
	}

	return nil
}

func isPolarAutoRevokeReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "subscription.revoked", "subscription.canceled", "benefit_grant.revoked":
		return true
	default:
		return false
	}
}

func extractTierFromMeta(prod *polarProduct, meta1, meta2 map[string]any) string {
	for _, m := range []map[string]any{metaValue(prod), meta1, meta2} {
		if m == nil {
			continue
		}

		if raw, ok := m["tier"].(string); ok {
			switch strings.ToLower(strings.TrimSpace(raw)) {
			case tierTeam:
				return tierTeam
			case tierPro:
				return tierPro
			}
		}
	}

	return tierPro
}

func extractBillingFromMeta(prod *polarProduct, meta map[string]any, subscriptionID string) string {
	for _, m := range []map[string]any{metaValue(prod), meta} {
		if m == nil {
			continue
		}

		if raw, ok := m["billing"].(string); ok {
			norm := strings.ToLower(strings.TrimSpace(raw))
			if norm == billingMonthly || norm == billingOneTime {
				return norm
			}
		}
	}

	if strings.TrimSpace(subscriptionID) != "" {
		return billingMonthly
	}

	return billingOneTime
}

func metaValue(p *polarProduct) map[string]any {
	if p == nil {
		return nil
	}

	return p.Metadata
}

func hashEmail(email string) string {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(norm))

	return hex.EncodeToString(sum[:])
}

func maskEmail(email string) string {
	norm := strings.TrimSpace(email)
	if norm == "" {
		return ""
	}

	local, domain, ok := strings.Cut(norm, "@")
	if !ok || local == "" || domain == "" {
		return "***"
	}

	runes := []rune(local)

	return string(runes[0]) + "***@" + strings.ToLower(domain)
}

func parseFlexibleRFC3339(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("invalid timestamp %q", s)
}

func normalizeOptionalRFC3339(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	if t, err := parseFlexibleRFC3339(s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}

	return ""
}

func normalizeRFC3339OrNow(s string, now time.Time) string {
	if norm := normalizeOptionalRFC3339(s); norm != "" {
		return norm
	}

	return now.UTC().Format(time.RFC3339)
}
