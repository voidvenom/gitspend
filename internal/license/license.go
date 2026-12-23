// Package license provides offline-first Ed25519/HMAC license verification and feature entitlements.
package license

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	// RequirePro toggles strict enforcement of Pro/Team entitlements.
	// Core commands and explicit previews remain free.
	RequirePro = true

	// EnvLicenseKey is the environment variable checked for an offline license token.
	EnvLicenseKey = "GITSPEND_LICENSE_KEY"

	tokenPrefix           = "gs1"
	maxLicenseFileBytes   = 64 * 1024
	minHMACKeyBytes       = 32
	maxClockSkew          = 15 * time.Minute
	shortLivedTokenMaxAge = 72 * time.Hour
	sourceNone            = "none"
	sourceFile            = "file"
	sourceEnv             = "env"

	// Public Ed25519 verification key for offline license tokens (no private key in repo).
	defaultEd25519PubKeyB64 = "YPTXiqYvdRIXEVm2R9kSGu+wGC+0FBSrAtDU4f6BjGc="
)

// Tier represents the license tier granted to the local installation.
type Tier string

const (
	// TierFree represents the default open-source tier.
	TierFree Tier = "free"
	// TierPro unlocks client spend statement exports, guard enforcement, and Claude Code guard hooks.
	TierPro Tier = "pro"
	// TierTeam unlocks Pro capabilities plus multi-developer Team Sync.
	TierTeam Tier = "team"
)

// Feature identifies a capability subject to entitlement checks.
type Feature string

const (
	// FeatureExportBasic covers final CSV/Markdown spend statement exports.
	FeatureExportBasic Feature = "export_basic"
	// FeatureExportClient covers client/project branding and pass-through markup exports.
	FeatureExportClient Feature = "export_client"
	// FeatureExportHTML covers final standalone print-ready HTML spend statements.
	FeatureExportHTML Feature = "export_html"
	// FeatureGuard covers budget and runaway-loop policy enforcement (exit 2 on breach).
	FeatureGuard Feature = "guard"
	// FeatureHook covers Claude Code budget guard hook installation and runtime enforcement.
	FeatureHook Feature = "hook"
	// FeatureTeamSync covers multi-developer team synchronization.
	FeatureTeamSync Feature = "team_sync"
)

var (
	// ErrProRequired is returned when RequirePro is active and a Pro feature is invoked without a license.
	ErrProRequired = errors.New("pro license required")
	// ErrInvalidToken indicates a malformed or non-matching license token.
	ErrInvalidToken = errors.New("invalid license token")
	// ErrInvalidSignature indicates cryptographic verification failed.
	ErrInvalidSignature = errors.New("license signature verification failed")
	// ErrExpired indicates the license expiration timestamp has passed.
	ErrExpired = errors.New("license has expired")
	// ErrNotYetValid indicates the license issued_at timestamp is further in the future than allowed clock skew.
	ErrNotYetValid = errors.New("license is not yet valid")
	// ErrRevoked indicates the license server reported this license as revoked.
	ErrRevoked = errors.New("license has been revoked")
	// ErrDeactivated indicates the license server reported this device slot is no longer active.
	ErrDeactivated = errors.New("license has been deactivated on this machine")
	// ErrValidationRequired indicates a short-lived or online-required license could not be verified online.
	ErrValidationRequired = errors.New("online license verification required")
	// ErrValidationUnsupported indicates the configured license server does not expose /v1/licenses/validate.
	ErrValidationUnsupported = errors.New("license server does not support online revocation checks")
	// ErrMachineMismatch indicates a device-bound license certificate does not match this machine.
	ErrMachineMismatch = errors.New("license is bound to a different machine")
)

// Claims holds signed metadata inside an offline license token.
type Claims struct {
	LicenseID     string    `json:"license_id,omitempty"`
	Tier          Tier      `json:"tier"`
	Holder        string    `json:"holder,omitempty"`
	MachineID     string    `json:"machine_id,omitempty"`
	IssuedAt      time.Time `json:"issued_at,omitzero"`
	ExpiresAt     time.Time `json:"expires_at,omitzero"`
	RequireOnline bool      `json:"require_online,omitempty"`
	Features      []string  `json:"features,omitempty"`
}

// File represents the optional JSON license file stored at ~/.config/gitspend/license.json.
type File struct {
	Key        string `json:"key,omitempty"`
	LicenseKey string `json:"license_key,omitempty"`
	Payload    string `json:"payload,omitempty"`
	Signature  string `json:"signature,omitempty"`
	Algorithm  string `json:"algorithm,omitempty"`
}

// Verifier validates detached signatures over raw license payload bytes.
type Verifier interface {
	Verify(payload, signature []byte) error
	Algorithm() string
}

// Ed25519Verifier verifies Ed25519-signed license payloads.
type Ed25519Verifier struct {
	pub ed25519.PublicKey
}

// NewEd25519Verifier constructs an Ed25519 verifier from a 32-byte public key.
func NewEd25519Verifier(pubKey []byte) (*Ed25519Verifier, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("ed25519 public key must be %d bytes, got %d", ed25519.PublicKeySize, len(pubKey))
	}

	cp := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(cp, pubKey)

	return &Ed25519Verifier{pub: cp}, nil
}

// Algorithm returns the verifier algorithm identifier.
func (v *Ed25519Verifier) Algorithm() string {
	return "ed25519"
}

// Verify validates signature against payload using Ed25519.
func (v *Ed25519Verifier) Verify(payload, signature []byte) error {
	if v == nil || len(v.pub) != ed25519.PublicKeySize {
		return ErrInvalidSignature
	}

	if len(signature) != ed25519.SignatureSize || !ed25519.Verify(v.pub, payload, signature) {
		return ErrInvalidSignature
	}

	return nil
}

// HMACVerifier verifies HMAC-SHA256-signed license payloads.
type HMACVerifier struct {
	secret []byte
}

// NewHMACVerifier constructs an HMAC-SHA256 verifier requiring at least 32 bytes of key material.
func NewHMACVerifier(secret []byte) (*HMACVerifier, error) {
	if len(secret) < minHMACKeyBytes {
		return nil, fmt.Errorf("hmac secret must be at least %d bytes, got %d", minHMACKeyBytes, len(secret))
	}

	cp := make([]byte, len(secret))
	copy(cp, secret)

	return &HMACVerifier{secret: cp}, nil
}

// Algorithm returns the verifier algorithm identifier.
func (v *HMACVerifier) Algorithm() string {
	return "hmac-sha256"
}

// Verify validates signature against payload in constant time using HMAC-SHA256.
func (v *HMACVerifier) Verify(payload, signature []byte) error {
	if v == nil || len(v.secret) < minHMACKeyBytes {
		return ErrInvalidSignature
	}

	mac := hmac.New(sha256.New, v.secret)
	mac.Write(payload)
	expected := mac.Sum(nil)

	if !hmac.Equal(signature, expected) {
		return ErrInvalidSignature
	}

	return nil
}

// DefaultVerifier returns the built-in Ed25519 offline license verifier.
func DefaultVerifier() Verifier {
	raw, err := base64.StdEncoding.DecodeString(defaultEd25519PubKeyB64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return &Ed25519Verifier{}
	}

	v, err := NewEd25519Verifier(raw)
	if err != nil {
		return &Ed25519Verifier{}
	}

	return v
}

// Status summarizes the resolved local license state and entitlements.
type Status struct {
	Tier           Tier      `json:"tier"`
	Valid          bool      `json:"valid"`
	Active         bool      `json:"active"`
	Expired        bool      `json:"expired"`
	Revoked        bool      `json:"revoked,omitempty"`
	Deactivated    bool      `json:"deactivated,omitempty"`
	VerifiedOnline bool      `json:"verified_online,omitempty"`
	DeviceBound    bool      `json:"device_bound"`
	Source         string    `json:"source"`
	ConfigPath     string    `json:"config_path,omitempty"`
	LicenseID      string    `json:"license_id,omitempty"`
	Holder         string    `json:"holder,omitempty"`
	Algorithm      string    `json:"algorithm,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitzero"`
	RequirePro     bool      `json:"require_pro"`
	Reason         string    `json:"reason,omitempty"`
	Capabilities   []string  `json:"capabilities"`
}

// HasTier reports whether status represents an active license at or above required tier.
func (s Status) HasTier(required Tier) bool {
	if required == TierFree {
		return true
	}

	if !s.Active || !s.Valid {
		return false
	}

	switch required {
	case TierPro:
		return s.Tier == TierPro || s.Tier == TierTeam
	case TierTeam:
		return s.Tier == TierTeam
	default:
		return false
	}
}

// Options configures how Load and LoadWithContext discover and validate a license.
type Options struct {
	EnvKey          string
	ConfigPath      string
	MachineID       string
	LegacyMachineID string
	Verifier        Verifier
	Validate        ValidatorFunc
	Now             func() time.Time
	RequirePro      bool
	DisableEnv      bool
	DisableFile     bool
}

// DefaultOptions returns standard environment and config-path discovery options.
func DefaultOptions() Options {
	cfgPath, _ := DefaultConfigPath()

	return Options{
		ConfigPath: cfgPath,
		Verifier:   DefaultVerifier(),
		Now:        time.Now,
		RequirePro: RequirePro,
	}
}

// DefaultFilePath resolves ~/.config/gitspend/license.json (matching DefaultOptions().ConfigPath).
func DefaultFilePath() (string, error) {
	return DefaultConfigPath()
}

// DefaultConfigPath resolves ~/.config/gitspend/license.json (or $XDG_CONFIG_HOME/gitspend/license.json).
func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "gitspend", "license.json"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}

	return filepath.Join(home, ".config", "gitspend", "license.json"), nil
}

// Load evaluates environment and config-file licenses without leaking raw keys.
func Load(opts Options) Status {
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

	allowedMachineIDs := resolveAllowedMachineIDs(opts)

	if !opts.DisableEnv {
		envKey := strings.TrimSpace(opts.EnvKey)
		if envKey == "" {
			envKey = strings.TrimSpace(os.Getenv(EnvLicenseKey))
		}

		if envKey != "" {
			return evaluateToken(base, sourceEnv, envKey, verifier, nowFn(), allowedMachineIDs)
		}
	}

	if opts.DisableFile || cfgPath == "" {
		return base
	}

	token, found, err := loadTokenFromFile(cfgPath)
	if !found {
		return base
	}

	if err != nil {
		base.Source = sourceFile
		base.Reason = err.Error()
		return base
	}

	return evaluateToken(base, sourceFile, token, verifier, nowFn(), allowedMachineIDs)
}

func resolveAllowedMachineIDs(opts Options) []string {
	primary := strings.TrimSpace(opts.MachineID)
	legacy := strings.TrimSpace(opts.LegacyMachineID)
	if primary != "" {
		if legacy != "" && legacy != primary {
			return []string{primary, legacy}
		}

		return []string{primary}
	}

	ids := MachineIDs()
	if legacy != "" && !slices.Contains(ids, legacy) {
		ids = append(ids, legacy)
	}

	return ids
}

// ReadFile safely reads and parses a license JSON file within its parent directory root.
func ReadFile(path string) (File, bool, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return File{}, false, errors.New("license path cannot be empty")
	}

	dir := filepath.Dir(clean)
	name := filepath.Base(clean)

	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, false, nil
		}

		return File{}, true, fmt.Errorf("opening license config dir: %w", err)
	}
	defer func() { _ = root.Close() }()

	linfo, err := root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, false, nil
		}

		return File{}, true, fmt.Errorf("inspecting license file: %w", err)
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		return File{}, true, errors.New("refusing to read symlinked license file")
	}

	if !linfo.Mode().IsRegular() {
		return File{}, true, errors.New("license file is not a regular file")
	}

	f, err := root.Open(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, false, nil
		}

		return File{}, true, fmt.Errorf("opening license file: %w", err)
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil {
		return File{}, true, fmt.Errorf("stat license file: %w", err)
	}

	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return File{}, true, errors.New("license file changed or is not a regular file")
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxLicenseFileBytes+1))
	if err != nil {
		return File{}, true, fmt.Errorf("reading license file: %w", err)
	}

	if len(raw) > maxLicenseFileBytes {
		return File{}, true, fmt.Errorf("license file exceeds %d byte limit", maxLicenseFileBytes)
	}

	var lf File
	if err := json.Unmarshal(raw, &lf); err != nil {
		return File{}, true, fmt.Errorf("parsing license file: %w", err)
	}

	return lf, true, nil
}

// SaveFile atomically writes f to path with 0o700 directory and 0o600 file permissions.
func SaveFile(path string, f File) error {
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if cleanPath == "" || cleanPath == "." {
		return errors.New("license path cannot be empty")
	}

	dir := filepath.Dir(cleanPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating license directory: %w", err)
	}

	if info, err := os.Lstat(cleanPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("refusing to replace symlinked license file")
	}

	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling license file: %w", err)
	}

	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".license-*.json.tmp")
	if err != nil {
		return fmt.Errorf("creating temp license file: %w", err)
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
		return fmt.Errorf("setting temp license file permissions: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing temp license file: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing temp license file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temp license file: %w", err)
	}

	if err := os.Rename(tmpName, cleanPath); err != nil {
		return fmt.Errorf("replacing license file: %w", err)
	}

	cleanup = false

	return nil
}

// RemoveFile deletes the license file at path, ignoring missing-file errors.
func RemoveFile(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return errors.New("license path cannot be empty")
	}

	if err := os.Remove(clean); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing license file: %w", err)
	}

	return nil
}

// MachineID returns a deterministic, privacy-safe SHA-256 hex machine fingerprint.
func MachineID() string {
	host, _ := os.Hostname()
	return machineIDFromComponents(osMachineID(), host, runtime.GOOS, runtime.GOARCH)
}

// LegacyMachineID returns the pre-hardware-ID fingerprint (empty OS ID) previously computed on macOS and Windows.
func LegacyMachineID() string {
	host, _ := os.Hostname()
	return machineIDFromComponents("", host, runtime.GOOS, runtime.GOARCH)
}

// MachineIDs returns accepted local machine fingerprints in preference order.
// Always starts with MachineID(). On macOS and Windows only, when a platform hardware ID
// is present and differs from LegacyMachineID(), the legacy fingerprint is appended for
// offline upgrade compatibility. On Linux, only MachineID() is returned so /etc/machine-id
// binding is never weakened.
func MachineIDs() []string {
	host, _ := os.Hostname()
	return machineIDsForPlatform(osMachineID(), host, runtime.GOOS, runtime.GOARCH)
}

func machineIDFromComponents(osID, host, goos, goarch string) string {
	raw := strings.TrimSpace(osID) + "|" + strings.TrimSpace(host) + "|" + strings.TrimSpace(goos) + "|" + strings.TrimSpace(goarch)
	sum := sha256.Sum256([]byte(raw))

	return hex.EncodeToString(sum[:])
}

func machineIDsForPlatform(osID, host, goos, goarch string) []string {
	cleanOSID := strings.TrimSpace(osID)
	primary := machineIDFromComponents(cleanOSID, host, goos, goarch)
	if (goos == "darwin" || goos == "windows") && cleanOSID != "" {
		legacy := machineIDFromComponents("", host, goos, goarch)
		if legacy != primary {
			return []string{primary, legacy}
		}
	}

	return []string{primary}
}

func parseIOPlatformUUID(raw string) string {
	for line := range strings.SplitSeq(raw, "\n") {
		if !strings.Contains(line, `"IOPlatformUUID"`) {
			continue
		}

		_, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}

		trimmed := strings.TrimSpace(val)
		trimmed = strings.Trim(trimmed, `"`)
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" || len(trimmed) > 128 || strings.ContainsAny(trimmed, " \t\r\n\x00") {
			return ""
		}

		return trimmed
	}

	return ""
}

func loadTokenFromFile(path string) (string, bool, error) {
	lf, found, err := ReadFile(path)
	if !found || err != nil {
		return "", found, err
	}

	if key := strings.TrimSpace(lf.Key); key != "" {
		return key, true, nil
	}

	if payload, sig := strings.TrimSpace(lf.Payload), strings.TrimSpace(lf.Signature); payload != "" && sig != "" {
		return tokenPrefix + "." + payload + "." + sig, true, nil
	}

	return "", true, errors.New("license file missing key or payload/signature")
}

func evaluateToken(base Status, source, token string, verifier Verifier, now time.Time, allowedMachineIDs []string) Status {
	base.Source = source

	claims, err := VerifyTokenForMachines(token, verifier, now, allowedMachineIDs...)
	if err != nil {
		base.Reason = err.Error()
		if errors.Is(err, ErrExpired) {
			base.Expired = true
		}

		return base
	}

	tier := normalizeTier(claims.Tier)
	if tier == TierFree {
		base.Reason = "license claims specify free tier"
		return base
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

	return base
}

// VerifyTokenForMachine parses and verifies a gs1 token and enforces single machine_id binding if present.
func VerifyTokenForMachine(token string, v Verifier, now time.Time, machineID string) (Claims, error) {
	return VerifyTokenForMachines(token, v, now, machineID)
}

// VerifyTokenForMachines parses and verifies a gs1 token and enforces that any embedded machine_id
// matches at least one non-empty ID in allowedMachineIDs using constant-time comparison.
func VerifyTokenForMachines(token string, v Verifier, now time.Time, allowedMachineIDs ...string) (Claims, error) {
	claims, err := VerifyToken(token, v, now)
	if err != nil {
		return Claims{}, err
	}

	expectedMachine := strings.TrimSpace(claims.MachineID)
	if expectedMachine == "" {
		return claims, nil
	}

	expectedBytes := []byte(expectedMachine)
	for _, candidate := range allowedMachineIDs {
		actual := strings.TrimSpace(candidate)
		if actual == "" {
			continue
		}

		if subtle.ConstantTimeCompare([]byte(actual), expectedBytes) == 1 {
			return claims, nil
		}
	}

	return Claims{}, ErrMachineMismatch
}

// VerifyToken parses and cryptographically verifies a compact gs1.<payload>.<sig> token.
func VerifyToken(token string, v Verifier, now time.Time) (Claims, error) {
	if v == nil {
		return Claims{}, ErrInvalidSignature
	}

	trimmed := strings.TrimSpace(token)
	if len(trimmed) == 0 || len(trimmed) > maxLicenseFileBytes {
		return Claims{}, ErrInvalidToken
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] != tokenPrefix {
		return Claims{}, ErrInvalidToken
	}

	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil || len(payload) == 0 {
		return Claims{}, fmt.Errorf("%w: invalid payload encoding", ErrInvalidToken)
	}

	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(sig) == 0 {
		return Claims{}, fmt.Errorf("%w: invalid signature encoding", ErrInvalidToken)
	}

	if err := v.Verify(payload, sig); err != nil {
		return Claims{}, err
	}

	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Claims{}, fmt.Errorf("%w: malformed claims", ErrInvalidToken)
	}

	if !claims.IssuedAt.IsZero() && !claims.ExpiresAt.IsZero() && claims.ExpiresAt.Before(claims.IssuedAt) {
		return Claims{}, fmt.Errorf("%w: expires_at precedes issued_at", ErrInvalidToken)
	}

	if !claims.IssuedAt.IsZero() && now.Add(maxClockSkew).Before(claims.IssuedAt) {
		return claims, ErrNotYetValid
	}

	if !claims.ExpiresAt.IsZero() && now.After(claims.ExpiresAt) {
		return claims, ErrExpired
	}

	return claims, nil
}

// Decision describes the outcome of checking a Feature against a license Status.
type Decision struct {
	Allowed    bool
	Notice     string
	UpgradeErr error
}

// Check evaluates whether feature is permitted under status and enforcement mode.
func Check(status Status, feature Feature, requirePro bool) Decision {
	requiredTier := requiredTierForFeature(feature)
	if status.HasTier(requiredTier) {
		return Decision{Allowed: true}
	}

	action, hint := featureUpgradeContext(feature)
	if requirePro {
		return Decision{
			Allowed:    false,
			UpgradeErr: buildUpgradeError(status, action, hint),
		}
	}

	var notice string
	if requiredTier != TierFree {
		notice = fmt.Sprintf("note: Pro preview active (%s) — activate a license via 'gitspend license activate' or %s", action, EnvLicenseKey)
	}

	return Decision{
		Allowed: true,
		Notice:  notice,
	}
}

func buildUpgradeError(status Status, action, hint string) error {
	if status.Source != "" && status.Source != sourceNone {
		reason := sanitize.Terminal(status.Reason)
		if reason == "" {
			reason = "inactive license"
		}

		return fmt.Errorf(
			"%w for %s (%s from %s): inspect with 'gitspend license status' or reactivate via 'gitspend license activate'",
			ErrProRequired, action, reason, sanitize.Terminal(status.Source),
		)
	}

	return fmt.Errorf("%w for %s: %s", ErrProRequired, action, hint)
}

func featureUpgradeContext(f Feature) (action, hint string) {
	const (
		activateHint = "activate Pro via 'gitspend license activate' or " + EnvLicenseKey + "; compare plans: https://gitspend.dev/#pricing"
		exportHint   = "preview free with 'gitspend export --format html --preview', or " + activateHint
	)

	switch f {
	case FeatureExportBasic:
		return "final spend statement export (CSV/Markdown)", exportHint
	case FeatureExportClient:
		return "client spend statement export (branding/markup)", exportHint
	case FeatureExportHTML:
		return "final HTML spend statement export", exportHint
	case FeatureGuard:
		return "guard budget enforcement (exit 2 on breach)",
			"preview free with 'gitspend guard --dry-run', or " + activateHint
	case FeatureHook:
		return "Claude Code guard hook enforcement",
			"inspect or remove hooks free with 'gitspend hook status' or 'gitspend hook uninstall', or " + activateHint
	case FeatureTeamSync:
		return "team synchronization",
			"activate a Team license via 'gitspend license activate' or " + EnvLicenseKey
	default:
		return string(f), activateHint
	}
}

func requiredTierForFeature(f Feature) Tier {
	switch f {
	case FeatureExportBasic, FeatureExportClient, FeatureExportHTML, FeatureGuard, FeatureHook:
		return TierPro
	case FeatureTeamSync:
		return TierTeam
	default:
		return TierPro
	}
}

func normalizeTier(t Tier) Tier {
	switch Tier(strings.ToLower(strings.TrimSpace(string(t)))) {
	case TierPro:
		return TierPro
	case TierTeam:
		return TierTeam
	case TierFree:
		return TierFree
	default:
		return TierFree
	}
}

func capabilitiesForTier(t Tier) []string {
	switch t {
	case TierTeam:
		return []string{
			"local_scan_and_pr",
			"guard_dry_run_preview",
			"html_statement_preview",
			"guard_enforcement",
			"claude_code_guard_hook",
			"client_spend_statements",
			"team_sync",
		}
	case TierPro:
		return []string{
			"local_scan_and_pr",
			"guard_dry_run_preview",
			"html_statement_preview",
			"guard_enforcement",
			"claude_code_guard_hook",
			"client_spend_statements",
		}
	case TierFree:
		return []string{
			"local_scan_and_pr",
			"guard_dry_run_preview",
			"html_statement_preview",
		}
	default:
		return nil
	}
}

// FormatStatusText renders a concise, secret-free summary of license status.
func FormatStatusText(s Status) string {
	var b strings.Builder

	b.WriteString("gitspend License Status\n")
	b.WriteString("=======================\n")
	fmt.Fprintf(&b, "Tier:          %s\n", sanitize.Terminal(string(s.Tier)))
	fmt.Fprintf(&b, "Active:        %t\n", s.Active)
	fmt.Fprintf(&b, "Source:        %s\n", sanitize.Terminal(s.Source))

	if s.ConfigPath != "" {
		fmt.Fprintf(&b, "Config Path:   %s\n", sanitize.Terminal(s.ConfigPath))
	}

	if s.LicenseID != "" {
		fmt.Fprintf(&b, "License ID:    %s\n", sanitize.Terminal(s.LicenseID))
	}

	if s.Holder != "" {
		fmt.Fprintf(&b, "Holder:        %s\n", sanitize.Terminal(s.Holder))
	}

	if !s.ExpiresAt.IsZero() {
		fmt.Fprintf(&b, "Expires At:    %s\n", s.ExpiresAt.UTC().Format(time.RFC3339))
	}

	if s.Revoked {
		b.WriteString("Revoked:       true\n")
	}

	if s.Deactivated {
		b.WriteString("Deactivated:   true\n")
	}

	if s.Active {
		bound := "no (unbound token)"
		if s.DeviceBound {
			bound = "yes (this machine)"
		}

		fmt.Fprintf(&b, "Device Bound:  %s\n", bound)
		if s.VerifiedOnline {
			b.WriteString("Verification:  online\n")
		}
	}

	mode := "mvp-preview (soft notice)"
	if s.RequirePro {
		mode = "enforced"
	}

	caps := make([]string, 0, len(s.Capabilities))
	for _, capName := range s.Capabilities {
		caps = append(caps, sanitize.Terminal(capName))
	}

	fmt.Fprintf(&b, "Enforcement:   %s\n", mode)
	fmt.Fprintf(&b, "Status Note:   %s\n", sanitize.Terminal(s.Reason))
	fmt.Fprintf(&b, "Capabilities:  %s\n", strings.Join(caps, ", "))
	if !s.Active && s.Source == sourceNone {
		b.WriteString("Activate Pro:  gitspend license activate\n")
		b.WriteString("Compare plans: https://gitspend.dev/#pricing\n")
	}

	return b.String()
}
