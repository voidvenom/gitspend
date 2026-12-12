// Package adminui provides the localhost-only operator dashboard and SSH-tunneled admin proxy for gitspend-api.
package adminui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	defaultLocalPort     = 8787
	defaultSSHRemotePort = 8781
	maxConfigFileBytes   = 1 << 20 // 1 MiB
)

// Config holds operator connection settings for gitspend-admin.
type Config struct {
	AdminURL      string `json:"admin_url"`
	AdminToken    string `json:"admin_token"`
	SSHHost       string `json:"ssh_host"`
	SSHKey        string `json:"ssh_key"`
	SSHRemotePort int    `json:"ssh_remote_port"`
	Port          int    `json:"port"`
	NoOpen        bool   `json:"no_open"`
	ConfigPath    string `json:"-"`
}

// CLIOverrides captures optional command-line flag overrides applied last.
type CLIOverrides struct {
	ConfigPath    string
	AdminURL      string
	AdminToken    string
	SSHHost       string
	SSHKey        string
	SSHRemotePort int
	Port          int
	PortSet       bool
	RemotePortSet bool
	NoOpen        bool
	NoOpenSet     bool
}

// DefaultConfigPath returns ~/.config/gitspend/admin.json when a home directory is resolvable.
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}

	return filepath.Join(home, ".config", "gitspend", "admin.json"), nil
}

// LoadConfig resolves configuration using precedence: defaults -> JSON file -> env -> CLI flags.
func LoadConfig(overrides CLIOverrides) (Config, error) {
	cfg := Config{
		SSHRemotePort: defaultSSHRemotePort,
		Port:          defaultLocalPort,
	}

	cfgPath := strings.TrimSpace(overrides.ConfigPath)
	explicitPath := cfgPath != ""
	if cfgPath == "" {
		if defPath, err := DefaultConfigPath(); err == nil {
			cfgPath = defPath
		}
	}

	if cfgPath != "" {
		cfg.ConfigPath = cfgPath
		if err := mergeJSONConfig(&cfg, cfgPath, explicitPath); err != nil {
			return Config{}, err
		}
	}

	if err := applyEnvOverrides(&cfg); err != nil {
		return Config{}, err
	}

	applyCLIOverrides(&cfg, overrides)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func mergeJSONConfig(cfg *Config, path string, required bool) error {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)

	root, err := os.OpenRoot(dir)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("open config directory %s: %w", dir, err)
	}

	defer func() {
		_ = root.Close()
	}()

	f, err := root.Open(base)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("open config file %s: %w", clean, err)
	}

	defer func() {
		_ = f.Close()
	}()

	if err := validateAdminConfigFile(f, clean); err != nil {
		return err
	}

	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return fmt.Errorf("read config file %s: %w", clean, err)
	}

	if len(data) > maxConfigFileBytes {
		return fmt.Errorf("config file %s exceeds 1 MiB limit", clean)
	}

	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}

	var fileCfg Config
	if err := json.Unmarshal(data, &fileCfg); err != nil {
		return fmt.Errorf("parse config JSON %s: %w", clean, err)
	}

	applyFileConfig(cfg, fileCfg)

	return nil
}

func validateAdminConfigFile(f *os.File, clean string) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat config file %s: %w", clean, err)
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("config file %s must be a regular file", clean)
	}

	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("config file %s has overly permissive mode %04o (run: chmod 600 %s)", clean, info.Mode().Perm(), clean)
	}

	return nil
}

func applyFileConfig(cfg *Config, fileCfg Config) {
	if fileCfg.AdminURL != "" {
		cfg.AdminURL = strings.TrimSpace(fileCfg.AdminURL)
	}

	if fileCfg.AdminToken != "" {
		cfg.AdminToken = strings.TrimSpace(fileCfg.AdminToken)
	}

	if fileCfg.SSHHost != "" {
		cfg.SSHHost = strings.TrimSpace(fileCfg.SSHHost)
	}

	if fileCfg.SSHKey != "" {
		cfg.SSHKey = strings.TrimSpace(fileCfg.SSHKey)
	}

	if fileCfg.SSHRemotePort > 0 {
		cfg.SSHRemotePort = fileCfg.SSHRemotePort
	}

	if fileCfg.Port > 0 {
		cfg.Port = fileCfg.Port
	}

	if fileCfg.NoOpen {
		cfg.NoOpen = true
	}
}

func applyEnvOverrides(cfg *Config) error {
	if v := strings.TrimSpace(os.Getenv("GITSPEND_ADMIN_URL")); v != "" {
		cfg.AdminURL = v
	}

	if v := strings.TrimSpace(os.Getenv("GITSPEND_ADMIN_TOKEN")); v != "" {
		cfg.AdminToken = v
	}

	if v := strings.TrimSpace(os.Getenv("GITSPEND_SSH_HOST")); v != "" {
		cfg.SSHHost = v
	}

	if v := strings.TrimSpace(os.Getenv("GITSPEND_SSH_KEY")); v != "" {
		cfg.SSHKey = v
	}

	if v := strings.TrimSpace(os.Getenv("GITSPEND_SSH_REMOTE_PORT")); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid GITSPEND_SSH_REMOTE_PORT %q: must be 1..65535", v)
		}

		cfg.SSHRemotePort = p
	}

	return nil
}

func applyCLIOverrides(cfg *Config, o CLIOverrides) {
	if v := strings.TrimSpace(o.AdminURL); v != "" {
		cfg.AdminURL = v
	}

	if v := strings.TrimSpace(o.AdminToken); v != "" {
		cfg.AdminToken = v
	}

	if v := strings.TrimSpace(o.SSHHost); v != "" {
		cfg.SSHHost = v
	}

	if v := strings.TrimSpace(o.SSHKey); v != "" {
		cfg.SSHKey = v
	}

	if o.RemotePortSet {
		cfg.SSHRemotePort = o.SSHRemotePort
	}

	if o.PortSet {
		cfg.Port = o.Port
	}

	if o.NoOpenSet {
		cfg.NoOpen = o.NoOpen
	}
}

// Validate checks that required fields, ports, and connection mode are valid.
func (c Config) Validate() error {
	if strings.TrimSpace(c.AdminToken) == "" {
		return errors.New("admin_token is required (set GITSPEND_ADMIN_TOKEN or admin.json)")
	}

	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("invalid local port %d: must be 0..65535", c.Port)
	}

	if c.SSHRemotePort < 1 || c.SSHRemotePort > 65535 {
		return fmt.Errorf("invalid ssh_remote_port %d: must be 1..65535", c.SSHRemotePort)
	}

	if c.AdminURL == "" && c.SSHHost == "" {
		return errors.New("either admin_url (GITSPEND_ADMIN_URL) or ssh_host (GITSPEND_SSH_HOST) must be set")
	}

	if c.AdminURL != "" {
		if _, err := validateUpstreamURL(c.AdminURL); err != nil {
			return err
		}
	}

	if c.SSHHost != "" {
		if err := validateSafeSSHArg(c.SSHHost, "ssh_host"); err != nil {
			return err
		}
	}

	if c.SSHKey != "" {
		if err := validateSafeSSHArg(c.SSHKey, "ssh_key"); err != nil {
			return err
		}
	}

	return nil
}

// redactURLForError strips credentials, query parameters, and fragments from raw
// so error messages retain only non-secret scheme/host/path diagnostics.
func redactURLForError(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "(malformed URL)"
	}

	var b strings.Builder
	if u.Scheme != "" {
		b.WriteString(u.Scheme)
		b.WriteString("://")
	} else {
		b.WriteString("//")
	}

	b.WriteString(u.Host)
	b.WriteString(u.Path)

	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		b.WriteString(" [redacted]")
	}

	return b.String()
}

func validateUpstreamURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid admin_url %s", redactURLForError(rawURL))
	}

	safeURL := redactURLForError(rawURL)

	if u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("invalid admin_url %q: must include host without embedded credentials", safeURL)
	}

	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !isLoopbackHostName(u.Hostname()) {
			return nil, fmt.Errorf("refusing non-TLS remote admin_url %q (use https:// or SSH tunnel)", safeURL)
		}
	default:
		return nil, fmt.Errorf("invalid admin_url %q: scheme must be https (or http on loopback)", safeURL)
	}

	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return nil, fmt.Errorf("invalid admin_url %q: must not include query parameters or fragment", safeURL)
	}

	return u, nil
}

func validateSafeSSHArg(val, field string) error {
	if strings.HasPrefix(val, "-") {
		return fmt.Errorf("invalid %s: must not start with '-'", field)
	}

	if strings.ContainsAny(val, "\r\n\x00") {
		return fmt.Errorf("invalid %s: contains control characters", field)
	}

	return nil
}
