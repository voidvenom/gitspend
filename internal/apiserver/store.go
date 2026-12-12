package apiserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	// Register pure-Go SQLite driver for database/sql.
	_ "modernc.org/sqlite"
)

var (
	// ErrNotFound indicates a requested license or activation record was not found.
	ErrNotFound = errors.New("record not found")
	// ErrLicenseRevoked indicates the license has been revoked.
	ErrLicenseRevoked = errors.New("license revoked")
	// ErrLicenseExpired indicates the license expiration timestamp has passed.
	ErrLicenseExpired = errors.New("license expired")
	// ErrActivationLimitReached indicates all machine activation slots are occupied.
	ErrActivationLimitReached = errors.New("activation limit reached")
	// ErrWaitlistFull indicates the waitlist table reached its configured safety row cap.
	ErrWaitlistFull = errors.New("waitlist capacity reached")
)

const (
	defaultListLimit     = 200
	maxListLimit         = 1000
	defaultCSVLimit      = 10000
	maxCSVLimit          = 50000
	activationChunkLimit = 500
)

// Store manages persistent SQLite WAL storage for licenses, activations, webhooks, and waitlist signups.
type Store struct {
	db     *sql.DB
	dbPath string
}

// License represents a row in the licenses table along with optional hydrated machine activations.
type License struct {
	ID                  string       `json:"id"`
	LicenseKey          string       `json:"license_key"`
	PolarLicenseID      string       `json:"polar_license_id,omitempty"`
	PolarOrderID        string       `json:"polar_order_id,omitempty"`
	PolarSubscriptionID string       `json:"polar_subscription_id,omitempty"`
	HolderEmailHash     string       `json:"holder_email_hash"`
	HolderLabel         string       `json:"holder_label,omitempty"`
	Tier                string       `json:"tier"`
	Billing             string       `json:"billing"`
	AmountCents         int64        `json:"amount_cents"`
	Currency            string       `json:"currency"`
	MaxActivations      int          `json:"max_activations"`
	ExpiresAt           string       `json:"expires_at,omitempty"`
	RevokedAt           string       `json:"revoked_at,omitempty"`
	RevokeReason        string       `json:"revoke_reason,omitempty"`
	CreatedAt           string       `json:"created_at"`
	UpdatedAt           string       `json:"updated_at"`
	Activations         []Activation `json:"activations"`
}

// Activation represents an activated machine slot bound to a license.
type Activation struct {
	LicenseID    string `json:"license_id"`
	MachineID    string `json:"machine_id"`
	MachineLabel string `json:"machine_label,omitempty"`
	CLIVersion   string `json:"cli_version,omitempty"`
	ActivatedAt  string `json:"activated_at"`
	LastSeenAt   string `json:"last_seen_at"`
}

// WebhookEvent represents a processed or ignored Polar webhook delivery.
type WebhookEvent struct {
	EventID    string `json:"event_id"`
	EventType  string `json:"event_type"`
	Status     string `json:"status"`
	Summary    string `json:"summary,omitempty"`
	ReceivedAt string `json:"received_at"`
}

// WaitlistEntry represents a Team Sync early-access signup.
type WaitlistEntry struct {
	ID        int64  `json:"id"`
	Email     string `json:"email"`
	TeamSize  string `json:"team_size"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
}

// CurrencyRevenue summarizes paid revenue grouped by currency.
type CurrencyRevenue struct {
	Currency    string `json:"currency"`
	AmountCents int64  `json:"amount_cents"`
}

// OverviewStats aggregates operational KPIs for /v1/admin/overview.
type OverviewStats struct {
	TotalLicenses     int               `json:"total_licenses"`
	ActiveLicenses    int               `json:"active_licenses"`
	RevokedLicenses   int               `json:"revoked_licenses"`
	TotalActivations  int               `json:"total_activations"`
	WaitlistCount     int               `json:"waitlist_count"`
	RevenueByCurrency []CurrencyRevenue `json:"revenue_by_currency"`
	DBSizeBytes       int64             `json:"db_size_bytes"`
	RecentEvents      []WebhookEvent    `json:"recent_events"`
}

// OpenStore opens SQLite in WAL mode with single-writer safety and applies idempotent migrations.
func OpenStore(ctx context.Context, dbPath string) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	clean := filepath.Clean(dbPath)
	if !isMemoryDB(dbPath) {
		dir := filepath.Dir(clean)
		if dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("create db directory %s: %w", dir, err)
			}
		}
	} else {
		clean = dbPath
	}

	db, err := sql.Open("sqlite", clean)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", clean, err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db, dbPath: clean}

	if err := s.initPragmasAndSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	if err := s.QuickCheck(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	if !isMemoryDB(dbPath) && runtime.GOOS != "windows" {
		if err := tightenSQLiteFilePerms(s.dbPath); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	return s, nil
}

func tightenSQLiteFilePerms(dbPath string) error {
	if err := os.Chmod(dbPath, 0o600); err != nil {
		return fmt.Errorf("chmod sqlite db %s: %w", dbPath, err)
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Chmod(dbPath+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("chmod sqlite companion %s: %w", dbPath+suffix, err)
		}
	}

	return nil
}

// Close closes the underlying SQLite connection pool.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}

	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close sqlite: %w", err)
	}

	return nil
}

func isMemoryDB(p string) bool {
	return p == ":memory:" || strings.Contains(p, "mode=memory")
}

func (s *Store) initPragmasAndSchema(ctx context.Context) error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	}

	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("apply sqlite pragma %q: %w", p, err)
		}
	}

	migrations := []string{
		`CREATE TABLE IF NOT EXISTS licenses (
			id TEXT PRIMARY KEY,
			license_key TEXT UNIQUE NOT NULL,
			polar_license_id TEXT NOT NULL DEFAULT '',
			polar_order_id TEXT NOT NULL DEFAULT '',
			polar_subscription_id TEXT NOT NULL DEFAULT '',
			holder_email_hash TEXT NOT NULL,
			holder_label TEXT NOT NULL DEFAULT '',
			tier TEXT NOT NULL,
			billing TEXT NOT NULL,
			amount_cents INTEGER NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'USD',
			max_activations INTEGER NOT NULL DEFAULT 5,
			expires_at TEXT NOT NULL DEFAULT '',
			revoked_at TEXT NOT NULL DEFAULT '',
			revoke_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS activations (
			license_id TEXT NOT NULL REFERENCES licenses(id) ON DELETE CASCADE,
			machine_id TEXT NOT NULL,
			machine_label TEXT NOT NULL DEFAULT '',
			cli_version TEXT NOT NULL DEFAULT '',
			activated_at TEXT NOT NULL,
			last_seen_at TEXT NOT NULL,
			PRIMARY KEY (license_id, machine_id)
		);`,
		`CREATE TABLE IF NOT EXISTS webhook_events (
			event_id TEXT PRIMARY KEY,
			event_type TEXT NOT NULL,
			status TEXT NOT NULL,
			summary TEXT NOT NULL DEFAULT '',
			received_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS waitlist (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			email TEXT UNIQUE NOT NULL,
			team_size TEXT NOT NULL,
			source TEXT NOT NULL DEFAULT 'web',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_licenses_polar_order_id ON licenses(polar_order_id);`,
		`CREATE INDEX IF NOT EXISTS idx_licenses_polar_subscription_id ON licenses(polar_subscription_id);`,
		`CREATE INDEX IF NOT EXISTS idx_licenses_polar_license_id ON licenses(polar_license_id);`,
		`CREATE INDEX IF NOT EXISTS idx_licenses_created_at ON licenses(created_at);`,
	}

	for _, stmt := range migrations {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("run migration: %w", err)
		}
	}

	return nil
}

// PingCheck verifies lightweight SQLite responsiveness for /healthz.
func (s *Store) PingCheck(ctx context.Context) error {
	var one int
	if err := s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("select 1: %w", err)
	}

	return nil
}

// QuickCheck runs SQLite structural integrity verification on startup or maintenance.
func (s *Store) QuickCheck(ctx context.Context) error {
	var check string
	if err := s.db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
		return fmt.Errorf("pragma quick_check: %w", err)
	}

	if !strings.EqualFold(strings.TrimSpace(check), "ok") {
		return fmt.Errorf("quick_check returned %q", check)
	}

	return nil
}

// CreateLicense inserts a new license row into SQLite.
func (s *Store) CreateLicense(ctx context.Context, lic License) (License, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if lic.ID == "" {
		id, err := randomID("lic")
		if err != nil {
			return License{}, err
		}

		lic.ID = id
	}

	if lic.CreatedAt == "" {
		lic.CreatedAt = now
	}

	if lic.UpdatedAt == "" {
		lic.UpdatedAt = now
	}

	if lic.Currency == "" {
		lic.Currency = "USD"
	}

	if lic.MaxActivations <= 0 {
		lic.MaxActivations = 5
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO licenses (
			id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		lic.ID, lic.LicenseKey, lic.PolarLicenseID, lic.PolarOrderID, lic.PolarSubscriptionID,
		lic.HolderEmailHash, lic.HolderLabel, lic.Tier, lic.Billing, lic.AmountCents, lic.Currency,
		lic.MaxActivations, lic.ExpiresAt, lic.RevokedAt, lic.RevokeReason, lic.CreatedAt, lic.UpdatedAt,
	)
	if err != nil {
		return License{}, fmt.Errorf("insert license: %w", err)
	}

	return lic, nil
}

// GetLicenseByKey retrieves a license by its public license key.
func (s *Store) GetLicenseByKey(ctx context.Context, key string) (License, error) {
	return scanLicenseRow(s.db.QueryRowContext(ctx, `
		SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		FROM licenses WHERE license_key = ?`, key))
}

// GetLicenseByID retrieves a license by primary ID along with its activations.
func (s *Store) GetLicenseByID(ctx context.Context, id string) (License, error) {
	lic, err := scanLicenseRow(s.db.QueryRowContext(ctx, `
		SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		FROM licenses WHERE id = ?`, id))
	if err != nil {
		return License{}, err
	}

	acts, err := s.listActivationsForLicense(ctx, lic.ID)
	if err != nil {
		return License{}, err
	}

	lic.Activations = acts

	return lic, nil
}

// ActivateMachine records, refreshes, or migrates a machine slot for licenseKey under transactional slot enforcement.
func (s *Store) ActivateMachine(
	ctx context.Context,
	licenseKey, machineID, legacyMachineID, machineLabel, cliVersion string,
	now time.Time,
) (License, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return License{}, 0, fmt.Errorf("begin activate tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	lic, err := scanLicenseRow(tx.QueryRowContext(ctx, `
		SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		FROM licenses WHERE license_key = ?`, licenseKey))
	if err != nil {
		return License{}, 0, err
	}

	if lic.RevokedAt != "" {
		return lic, 0, ErrLicenseRevoked
	}

	if lic.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339, lic.ExpiresAt)
		if parseErr == nil && now.After(exp) {
			return lic, 0, ErrLicenseExpired
		}
	}

	nowStr := now.UTC().Format(time.RFC3339)

	if count, upErr := upsertOrMigrateActivationTx(ctx, tx, lic, machineID, legacyMachineID, machineLabel, cliVersion, nowStr); upErr != nil {
		return lic, count, upErr
	}

	var used int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM activations WHERE license_id = ?`, lic.ID).Scan(&used); err != nil {
		return License{}, 0, fmt.Errorf("recount activations: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return License{}, 0, fmt.Errorf("commit activation: %w", err)
	}

	return lic, used, nil
}

func upsertOrMigrateActivationTx(
	ctx context.Context,
	tx *sql.Tx,
	lic License,
	machineID, legacyMachineID, machineLabel, cliVersion, nowStr string,
) (int, error) {
	var exists int
	err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM activations WHERE license_id = ? AND machine_id = ?`,
		lic.ID, machineID,
	).Scan(&exists)

	switch {
	case err == nil:
		if _, err := tx.ExecContext(ctx, `
			UPDATE activations
			SET last_seen_at = ?,
				machine_label = CASE WHEN ? != '' THEN ? ELSE machine_label END,
				cli_version = CASE WHEN ? != '' THEN ? ELSE cli_version END
			WHERE license_id = ? AND machine_id = ?`,
			nowStr, machineLabel, machineLabel, cliVersion, cliVersion, lic.ID, machineID,
		); err != nil {
			return 0, fmt.Errorf("update activation: %w", err)
		}

		return 0, nil
	case errors.Is(err, sql.ErrNoRows):
		migrated, migErr := migrateLegacyActivationTx(ctx, tx, lic.ID, machineID, legacyMachineID, machineLabel, cliVersion, nowStr)
		if migErr != nil {
			return 0, migErr
		}

		if migrated {
			return 0, nil
		}

		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM activations WHERE license_id = ?`, lic.ID).Scan(&count); err != nil {
			return 0, fmt.Errorf("count activations: %w", err)
		}

		maxSlots := max(1, lic.MaxActivations)
		if count >= maxSlots {
			return count, ErrActivationLimitReached
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO activations (license_id, machine_id, machine_label, cli_version, activated_at, last_seen_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			lic.ID, machineID, machineLabel, cliVersion, nowStr, nowStr,
		); err != nil {
			return 0, fmt.Errorf("insert activation: %w", err)
		}

		return 0, nil
	default:
		return 0, fmt.Errorf("check activation: %w", err)
	}
}

func migrateLegacyActivationTx(
	ctx context.Context,
	tx *sql.Tx,
	licenseID, machineID, legacyMachineID, machineLabel, cliVersion, nowStr string,
) (bool, error) {
	if legacyMachineID == "" || legacyMachineID == machineID {
		return false, nil
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE activations
		SET machine_id = ?,
			last_seen_at = ?,
			machine_label = CASE WHEN ? != '' THEN ? ELSE machine_label END,
			cli_version = CASE WHEN ? != '' THEN ? ELSE cli_version END
		WHERE license_id = ? AND machine_id = ?`,
		machineID, nowStr, machineLabel, machineLabel, cliVersion, cliVersion, licenseID, legacyMachineID,
	)
	if err != nil {
		return false, fmt.Errorf("migrate legacy activation: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check migrated activation rows: %w", err)
	}

	return affected > 0, nil
}

// DeactivateMachine removes a machine slot for licenseKey (falling back to legacyMachineID when distinct)
// and returns whether a slot was deleted plus remaining count.
func (s *Store) DeactivateMachine(ctx context.Context, licenseKey, machineID, legacyMachineID string) (bool, int, error) {
	return s.deactivateMachine(ctx, licenseKey, machineID, legacyMachineID, false)
}

// DeactivateMachineByID removes an exact machine slot for licenseID and returns whether a slot was deleted plus remaining count.
func (s *Store) DeactivateMachineByID(ctx context.Context, licenseID, machineID string) (bool, int, error) {
	return s.deactivateMachine(ctx, licenseID, machineID, "", true)
}

func (s *Store) deactivateMachine(ctx context.Context, lookupVal, machineID, legacyMachineID string, byID bool) (bool, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, fmt.Errorf("begin deactivate tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	query := `SELECT id FROM licenses WHERE license_key = ?`
	if byID {
		query = `SELECT id FROM licenses WHERE id = ?`
	}

	var licID string
	if err := tx.QueryRowContext(ctx, query, lookupVal).Scan(&licID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, 0, ErrNotFound
		}

		return false, 0, fmt.Errorf("lookup license: %w", err)
	}

	return deactivateMachineByIDTx(ctx, tx, licID, machineID, legacyMachineID)
}

func deactivateMachineByIDTx(ctx context.Context, tx *sql.Tx, licID, machineID, legacyMachineID string) (bool, int, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM activations WHERE license_id = ? AND machine_id = ?`, licID, machineID)
	if err != nil {
		return false, 0, fmt.Errorf("delete activation: %w", err)
	}

	affected, _ := res.RowsAffected()
	if affected == 0 && legacyMachineID != "" && legacyMachineID != machineID {
		legacyRes, legacyErr := tx.ExecContext(ctx, `DELETE FROM activations WHERE license_id = ? AND machine_id = ?`, licID, legacyMachineID)
		if legacyErr != nil {
			return false, 0, fmt.Errorf("delete legacy activation: %w", legacyErr)
		}

		affected, _ = legacyRes.RowsAffected()
	}

	var used int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM activations WHERE license_id = ?`, licID).Scan(&used); err != nil {
		return false, 0, fmt.Errorf("count activations: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("commit deactivate: %w", err)
	}

	return affected > 0, used, nil
}

// RemoveActivation deletes a machine activation slot by license ID and machine ID.
func (s *Store) RemoveActivation(ctx context.Context, licenseID, machineID string) error {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM licenses WHERE id = ?`, licenseID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}

		return fmt.Errorf("lookup license: %w", err)
	}

	res, err := s.db.ExecContext(ctx, `DELETE FROM activations WHERE license_id = ? AND machine_id = ?`, licenseID, machineID)
	if err != nil {
		return fmt.Errorf("delete activation: %w", err)
	}

	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}

	return nil
}

// RevokeLicense marks a license as revoked with a reason.
func (s *Store) RevokeLicense(ctx context.Context, licenseID, reason string, now time.Time) (License, error) {
	nowStr := now.UTC().Format(time.RFC3339)

	res, err := s.db.ExecContext(ctx, `
		UPDATE licenses SET revoked_at = ?, revoke_reason = ?, updated_at = ?
		WHERE id = ?`,
		nowStr, reason, nowStr, licenseID,
	)
	if err != nil {
		return License{}, fmt.Errorf("revoke license: %w", err)
	}

	if affected, _ := res.RowsAffected(); affected == 0 {
		return License{}, ErrNotFound
	}

	return s.GetLicenseByID(ctx, licenseID)
}

// UnrevokeLicense clears revocation metadata from a license.
func (s *Store) UnrevokeLicense(ctx context.Context, licenseID string, now time.Time) (License, error) {
	nowStr := now.UTC().Format(time.RFC3339)

	res, err := s.db.ExecContext(ctx, `
		UPDATE licenses SET revoked_at = '', revoke_reason = '', updated_at = ?
		WHERE id = ?`,
		nowStr, licenseID,
	)
	if err != nil {
		return License{}, fmt.Errorf("unrevoke license: %w", err)
	}

	if affected, _ := res.RowsAffected(); affected == 0 {
		return License{}, ErrNotFound
	}

	return s.GetLicenseByID(ctx, licenseID)
}

// DeleteLicense permanently removes a license and all of its machine activations.
func (s *Store) DeleteLicense(ctx context.Context, licenseID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM activations WHERE license_id = ?`, licenseID); err != nil {
		return fmt.Errorf("delete activations: %w", err)
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM licenses WHERE id = ?`, licenseID)
	if err != nil {
		return fmt.Errorf("delete license: %w", err)
	}

	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrNotFound
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete: %w", err)
	}

	return nil
}

// RotateLicenseKey replaces a license's public activation key and optionally resets slots or revocation state.
func (s *Store) RotateLicenseKey(
	ctx context.Context,
	licenseID, newKey string,
	resetActivations, unrevoke bool,
	now time.Time,
) (License, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return License{}, "", fmt.Errorf("begin rotate tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var prevKey string
	if err := tx.QueryRowContext(ctx, `SELECT license_key FROM licenses WHERE id = ?`, licenseID).Scan(&prevKey); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return License{}, "", ErrNotFound
		}

		return License{}, "", fmt.Errorf("lookup license for rotate: %w", err)
	}

	nowStr := now.UTC().Format(time.RFC3339)
	if unrevoke {
		_, err = tx.ExecContext(ctx, `
			UPDATE licenses SET license_key = ?, revoked_at = '', revoke_reason = '', updated_at = ?
			WHERE id = ?`,
			newKey, nowStr, licenseID,
		)
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE licenses SET license_key = ?, updated_at = ?
			WHERE id = ?`,
			newKey, nowStr, licenseID,
		)
	}

	if err != nil {
		return License{}, "", fmt.Errorf("update rotated license key: %w", err)
	}

	if resetActivations {
		if _, err := tx.ExecContext(ctx, `DELETE FROM activations WHERE license_id = ?`, licenseID); err != nil {
			return License{}, "", fmt.Errorf("clear activations on rotate: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return License{}, "", fmt.Errorf("commit rotate: %w", err)
	}

	updated, err := s.GetLicenseByID(ctx, licenseID)
	if err != nil {
		return License{}, "", err
	}

	return updated, prevKey, nil
}

// ListLicenses searches licenses by substring query and status ("all", "active", "revoked"), hydrating activations.
func (s *Store) ListLicenses(ctx context.Context, query, status string, limit, offset int) ([]License, int, error) {
	limit, offset = clampPage(limit, offset, defaultListLimit, maxListLimit)
	nowStr := time.Now().UTC().Format(time.RFC3339)

	trimmedQ := strings.ToLower(strings.TrimSpace(query))
	hasQuery := trimmedQ != ""
	q := "%" + escapeSQLLike(trimmedQ) + "%"

	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		st = "all"
	}

	const whereClause = `
		WHERE (NOT ? OR LOWER(license_key) LIKE ? ESCAPE '\' OR LOWER(holder_label) LIKE ? ESCAPE '\' OR LOWER(polar_order_id) LIKE ? ESCAPE '\' OR LOWER(id) LIKE ? ESCAPE '\')
		  AND (
			? = 'all'
			OR (? = 'revoked' AND revoked_at != '')
			OR (? = 'active' AND revoked_at = '' AND (expires_at = '' OR expires_at > ?))
		  )`

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM licenses `+whereClause,
		hasQuery, q, q, q, q,
		st, st, st, nowStr,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count licenses: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, license_key, polar_license_id, polar_order_id, polar_subscription_id,
			holder_email_hash, holder_label, tier, billing, amount_cents, currency,
			max_activations, expires_at, revoked_at, revoke_reason, created_at, updated_at
		FROM licenses `+whereClause+`
		ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		hasQuery, q, q, q, q,
		st, st, st, nowStr,
		limit, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query licenses: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make([]License, 0)

	for rows.Next() {
		var lic License
		if err := rows.Scan(
			&lic.ID, &lic.LicenseKey, &lic.PolarLicenseID, &lic.PolarOrderID, &lic.PolarSubscriptionID,
			&lic.HolderEmailHash, &lic.HolderLabel, &lic.Tier, &lic.Billing, &lic.AmountCents, &lic.Currency,
			&lic.MaxActivations, &lic.ExpiresAt, &lic.RevokedAt, &lic.RevokeReason, &lic.CreatedAt, &lic.UpdatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan license: %w", err)
		}

		lic.Activations = make([]Activation, 0)
		out = append(out, lic)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate licenses: %w", err)
	}

	if err := s.hydrateActivations(ctx, out); err != nil {
		return nil, 0, err
	}

	return out, total, nil
}

func (s *Store) hydrateActivations(ctx context.Context, licenses []License) error {
	for start := 0; start < len(licenses); start += activationChunkLimit {
		end := min(len(licenses), start+activationChunkLimit)
		if err := s.hydrateActivationChunk(ctx, licenses[start:end]); err != nil {
			return err
		}
	}

	return nil
}

func (s *Store) hydrateActivationChunk(ctx context.Context, chunk []License) error {
	if len(chunk) == 0 {
		return nil
	}

	idxByID := make(map[string]int, len(chunk))
	ids := make([]string, len(chunk))

	for i, lic := range chunk {
		idxByID[lic.ID] = i
		ids[i] = lic.ID
	}

	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("marshal activation ids: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT license_id, machine_id, machine_label, cli_version, activated_at, last_seen_at
		FROM activations
		WHERE license_id IN (SELECT value FROM json_each(?))
		ORDER BY activated_at ASC`,
		string(idsJSON),
	)
	if err != nil {
		return fmt.Errorf("query activations batch: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var a Activation
		if err := rows.Scan(&a.LicenseID, &a.MachineID, &a.MachineLabel, &a.CLIVersion, &a.ActivatedAt, &a.LastSeenAt); err != nil {
			return fmt.Errorf("scan activation: %w", err)
		}

		if idx, ok := idxByID[a.LicenseID]; ok {
			chunk[idx].Activations = append(chunk[idx].Activations, a)
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate activations batch: %w", err)
	}

	return nil
}

func escapeSQLLike(s string) string {
	return strings.NewReplacer(
		`\`, `\\`,
		`%`, `\%`,
		`_`, `\_`,
	).Replace(s)
}

func clampPage(limit, offset, defLimit, maxLimit int) (int, int) {
	if limit <= 0 {
		limit = defLimit
	}

	if limit > maxLimit {
		limit = maxLimit
	}

	if offset < 0 {
		offset = 0
	}

	return limit, offset
}

func (s *Store) listActivationsForLicense(ctx context.Context, licenseID string) ([]Activation, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT license_id, machine_id, machine_label, cli_version, activated_at, last_seen_at
		FROM activations WHERE license_id = ? ORDER BY activated_at ASC`,
		licenseID,
	)
	if err != nil {
		return nil, fmt.Errorf("query activations: %w", err)
	}

	defer func() { _ = rows.Close() }()

	acts := make([]Activation, 0)

	for rows.Next() {
		var a Activation
		if err := rows.Scan(&a.LicenseID, &a.MachineID, &a.MachineLabel, &a.CLIVersion, &a.ActivatedAt, &a.LastSeenAt); err != nil {
			return nil, fmt.Errorf("scan activation: %w", err)
		}

		acts = append(acts, a)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate activations: %w", err)
	}

	return acts, nil
}

// UpsertWaitlist stores or updates a Team Sync waitlist signup while enforcing maxRows for new inserts.
func (s *Store) UpsertWaitlist(ctx context.Context, email, teamSize, source string, maxRows int, now time.Time) error {
	if source == "" {
		source = "web"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin waitlist tx: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if err := ensureWaitlistCapacityTx(ctx, tx, email, maxRows); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO waitlist (email, team_size, source, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(email) DO UPDATE SET team_size = excluded.team_size`,
		email, teamSize, source, now.UTC().Format(time.RFC3339),
	); err != nil {
		return fmt.Errorf("upsert waitlist: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit waitlist tx: %w", err)
	}

	return nil
}

func ensureWaitlistCapacityTx(ctx context.Context, tx *sql.Tx, email string, maxRows int) error {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM waitlist WHERE email = ?`, email).Scan(&exists)
	if err == nil {
		return nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check waitlist email: %w", err)
	}

	if maxRows <= 0 {
		return nil
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM waitlist`).Scan(&count); err != nil {
		return fmt.Errorf("count waitlist: %w", err)
	}

	if count >= maxRows {
		return ErrWaitlistFull
	}

	return nil
}

// ListWaitlist returns paginated Team Sync waitlist signups ordered newest-first alongside the total count.
func (s *Store) ListWaitlist(ctx context.Context, limit, offset int) ([]WaitlistEntry, int, error) {
	limit, offset = clampPage(limit, offset, defaultListLimit, maxListLimit)

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM waitlist`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count waitlist: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, email, team_size, source, created_at
		FROM waitlist ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query waitlist: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make([]WaitlistEntry, 0)

	for rows.Next() {
		var item WaitlistEntry
		if err := rows.Scan(&item.ID, &item.Email, &item.TeamSize, &item.Source, &item.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan waitlist: %w", err)
		}

		out = append(out, item)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate waitlist: %w", err)
	}

	return out, total, nil
}

// StreamWaitlist iterates bounded waitlist rows in newest-first order and invokes fn per row.
func (s *Store) StreamWaitlist(ctx context.Context, limit, offset int, fn func(WaitlistEntry) error) error {
	limit, offset = clampPage(limit, offset, defaultCSVLimit, maxCSVLimit)

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, email, team_size, source, created_at
		FROM waitlist ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return fmt.Errorf("stream waitlist: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var item WaitlistEntry
		if err := rows.Scan(&item.ID, &item.Email, &item.TeamSize, &item.Source, &item.CreatedAt); err != nil {
			return fmt.Errorf("scan waitlist stream: %w", err)
		}

		if err := fn(item); err != nil {
			return err
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate waitlist stream: %w", err)
	}

	return nil
}

// ListEvents returns up to limit recent webhook events ordered newest-first.
func (s *Store) ListEvents(ctx context.Context, limit int) ([]WebhookEvent, error) {
	if limit <= 0 {
		limit = 100
	}

	if limit > 500 {
		limit = 500
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT event_id, event_type, status, summary, received_at
		FROM webhook_events ORDER BY received_at DESC, rowid DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make([]WebhookEvent, 0)

	for rows.Next() {
		var ev WebhookEvent
		if err := rows.Scan(&ev.EventID, &ev.EventType, &ev.Status, &ev.Summary, &ev.ReceivedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}

		out = append(out, ev)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}

	return out, nil
}

// Overview collects operational KPIs, revenue by currency, DB size, and recent webhook events.
func (s *Store) Overview(ctx context.Context) (OverviewStats, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)

	var stats OverviewStats

	if err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN revoked_at = '' AND (expires_at = '' OR expires_at > ?) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN revoked_at != '' THEN 1 ELSE 0 END), 0)
		FROM licenses`, nowStr).Scan(&stats.TotalLicenses, &stats.ActiveLicenses, &stats.RevokedLicenses); err != nil {
		return OverviewStats{}, fmt.Errorf("query license counts: %w", err)
	}

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activations`).Scan(&stats.TotalActivations); err != nil {
		return OverviewStats{}, fmt.Errorf("query activation count: %w", err)
	}

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM waitlist`).Scan(&stats.WaitlistCount); err != nil {
		return OverviewStats{}, fmt.Errorf("query waitlist count: %w", err)
	}

	rev, err := s.queryRevenueByCurrency(ctx)
	if err != nil {
		return OverviewStats{}, err
	}

	stats.RevenueByCurrency = rev
	stats.DBSizeBytes = s.dbSizeBytes()

	events, err := s.ListEvents(ctx, 10)
	if err != nil {
		return OverviewStats{}, err
	}

	stats.RecentEvents = events

	return stats, nil
}

func (s *Store) queryRevenueByCurrency(ctx context.Context) ([]CurrencyRevenue, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT currency, COALESCE(SUM(amount_cents), 0)
		FROM licenses
		WHERE revoked_at = '' AND amount_cents > 0
		GROUP BY currency
		ORDER BY currency ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("query revenue: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make([]CurrencyRevenue, 0)

	for rows.Next() {
		var r CurrencyRevenue
		if err := rows.Scan(&r.Currency, &r.AmountCents); err != nil {
			return nil, fmt.Errorf("scan revenue: %w", err)
		}

		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate revenue: %w", err)
	}

	return out, nil
}

func (s *Store) dbSizeBytes() int64 {
	if isMemoryDB(s.dbPath) {
		return 0
	}

	var total int64

	for _, p := range []string{s.dbPath, s.dbPath + "-wal", s.dbPath + "-shm"} {
		if info, err := os.Stat(p); err == nil {
			total += info.Size()
		}
	}

	return total
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLicenseRow(row rowScanner) (License, error) {
	var lic License
	err := row.Scan(
		&lic.ID, &lic.LicenseKey, &lic.PolarLicenseID, &lic.PolarOrderID, &lic.PolarSubscriptionID,
		&lic.HolderEmailHash, &lic.HolderLabel, &lic.Tier, &lic.Billing, &lic.AmountCents, &lic.Currency,
		&lic.MaxActivations, &lic.ExpiresAt, &lic.RevokedAt, &lic.RevokeReason, &lic.CreatedAt, &lic.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return License{}, ErrNotFound
		}

		return License{}, fmt.Errorf("scan license row: %w", err)
	}

	return lic, nil
}

func randomID(prefix string) (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}

	return prefix + "_" + hex.EncodeToString(buf[:]), nil
}
