// Package apiserver implements the pure-Go license, webhook, waitlist, and private admin HTTP server.
package apiserver

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	// DefaultPublicAddr is the default listen address for public license, webhook, and waitlist endpoints.
	DefaultPublicAddr = "127.0.0.1:8780"
	// DefaultAdminAddr is the default loopback-only listen address for private admin endpoints.
	DefaultAdminAddr = "127.0.0.1:8781"
	// DefaultDBPath is the default SQLite WAL database path.
	DefaultDBPath = "licenses.db"
	// DefaultPolarAPIBase is the default Polar.sh API base URL for license-key validation fallback.
	DefaultPolarAPIBase = "https://api.polar.sh"

	minAdminTokenBytes = 32
)

var (
	// ErrInvalidConfig indicates missing or invalid server startup configuration.
	ErrInvalidConfig = errors.New("invalid apiserver configuration")
	// ErrInvalidSeed indicates a missing or malformed Ed25519 private key seed.
	ErrInvalidSeed = errors.New("invalid ed25519 seed")
	// ErrWeakAdminToken indicates the admin bearer token is shorter than 32 bytes.
	ErrWeakAdminToken = errors.New("admin token must be at least 32 characters")
)

// Config holds runtime configuration for both public and private admin API servers.
type Config struct {
	PublicAddr         string
	AdminAddr          string
	DBPath             string
	Ed25519SeedB64     string
	AdminToken         string
	PolarWebhookSecret string
	PolarOrgID         string
	PolarAPIBase       string
	AllowedOrigins     []string
	Version            string
	Commit             string

	privateKey ed25519.PrivateKey
	publicKey  ed25519.PublicKey
}

// LoadConfigFromEnv constructs Config from GITSPEND_* environment variables and build metadata.
func LoadConfigFromEnv(version, commit string) Config {
	return Config{
		PublicAddr:         envOrDefault("GITSPEND_PUBLIC_ADDR", DefaultPublicAddr),
		AdminAddr:          envOrDefault("GITSPEND_ADMIN_ADDR", DefaultAdminAddr),
		DBPath:             envOrDefault("GITSPEND_DB_PATH", DefaultDBPath),
		Ed25519SeedB64:     strings.TrimSpace(os.Getenv("GITSPEND_ED25519_SEED_B64")),
		AdminToken:         strings.TrimSpace(os.Getenv("GITSPEND_ADMIN_TOKEN")),
		PolarWebhookSecret: strings.TrimSpace(os.Getenv("GITSPEND_POLAR_WEBHOOK_SECRET")),
		PolarOrgID:         strings.TrimSpace(os.Getenv("GITSPEND_POLAR_ORG_ID")),
		PolarAPIBase:       envOrDefault("GITSPEND_POLAR_API_BASE", DefaultPolarAPIBase),
		AllowedOrigins:     ParseAllowedOrigins(os.Getenv("GITSPEND_ALLOWED_ORIGINS")),
		Version:            version,
		Commit:             commit,
	}
}

// ParseAllowedOrigins splits a comma-separated list of CORS origins into normalized values.
func ParseAllowedOrigins(raw string) []string {
	var out []string

	for part := range strings.SplitSeq(raw, ",") {
		trimmed := strings.TrimRight(strings.TrimSpace(part), "/")
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}

// Validate normalizes defaults, checks the admin token length, and derives the Ed25519 keypair.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("%w: nil config", ErrInvalidConfig)
	}

	if strings.TrimSpace(c.PublicAddr) == "" {
		c.PublicAddr = DefaultPublicAddr
	}

	if strings.TrimSpace(c.AdminAddr) == "" {
		c.AdminAddr = DefaultAdminAddr
	}

	if strings.TrimSpace(c.DBPath) == "" {
		c.DBPath = DefaultDBPath
	}

	if strings.TrimSpace(c.PolarAPIBase) == "" {
		c.PolarAPIBase = DefaultPolarAPIBase
	}

	c.PolarAPIBase = strings.TrimRight(strings.TrimSpace(c.PolarAPIBase), "/")

	if len(c.AdminToken) < minAdminTokenBytes {
		return fmt.Errorf("%w (got %d bytes)", ErrWeakAdminToken, len(c.AdminToken))
	}

	priv, pub, err := parseEd25519Seed(c.Ed25519SeedB64)
	if err != nil {
		return err
	}

	c.privateKey = priv
	c.publicKey = pub

	if c.Version == "" {
		c.Version = "dev"
	}

	if c.Commit == "" {
		c.Commit = "none"
	}

	return nil
}

// PublicKeyB64 returns the base64-encoded Ed25519 public key derived from the configured seed.
func (c Config) PublicKeyB64() string {
	if len(c.publicKey) != ed25519.PublicKeySize {
		return ""
	}

	return base64.StdEncoding.EncodeToString(c.publicKey)
}

func parseEd25519Seed(seedB64 string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(seedB64)
	if trimmed == "" {
		return nil, nil, fmt.Errorf("%w: GITSPEND_ED25519_SEED_B64 is required", ErrInvalidSeed)
	}

	seed, err := decodeBase64Flexible(trimmed)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode base64: %w", ErrInvalidSeed, err)
	}

	if len(seed) != ed25519.SeedSize {
		return nil, nil, fmt.Errorf("%w: expected %d seed bytes, got %d", ErrInvalidSeed, ed25519.SeedSize, len(seed))
	}

	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, nil, fmt.Errorf("%w: failed to extract public key", ErrInvalidSeed)
	}

	return priv, pub, nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}

	return nil, errors.New("not valid base64")
}

func envOrDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}

	return fallback
}
