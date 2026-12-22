// Package hook manages Claude Code PreToolUse guard hooks and evaluates
// session/daily spend and tool-error budgets with metadata-only parsing.
package hook

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	// AgentClaude is the sole coding agent currently supported by gitspend hooks.
	AgentClaude = "claude"

	// EventPreToolUse is the Claude Code hook event registered by gitspend.
	EventPreToolUse = "PreToolUse"
	// EventStop is the Claude Code Stop event (never blocked by gitspend).
	EventStop = "Stop"

	// DefaultMatcher matches all Claude Code tool calls in PreToolUse.
	DefaultMatcher = "*"
	// DefaultTimeoutSec is the default Claude Code command hook timeout in seconds.
	DefaultTimeoutSec = 10

	// FeatureHook identifies the Pro entitlement required for hook install and runtime enforcement.
	FeatureHook license.Feature = "hook"

	// ExitPass indicates either an allowed tool call (empty stdout) or a structured
	// PreToolUse JSON deny+stop decision emitted on stdout per Claude Code's hook spec.
	ExitPass = 0
	// ExitOperationalError indicates invalid configuration, malformed input, or a missing/corrupt transcript.
	ExitOperationalError = 1
	// ExitLicenseRequired indicates a missing, expired, or invalid Pro license.
	ExitLicenseRequired = 3
)

// Policy rule identifiers reported in Violation.Rule.
const (
	RuleMaxSession = "max_session"
	RuleMaxDaily   = "max_daily"
	RuleMaxErrors  = "max_errors"
)

// InterventionBehaviorSummary states the exact, verified Claude Code PreToolUse intervention
// behavior and its documented platform limits.
const InterventionBehaviorSummary = "Intercepts Claude Code PreToolUse tool calls; on breach, denies the pending tool call and stops the current turn with a metadata-only stopReason (does not kill the Claude CLI process; stops only the subagent when triggered inside one; does not fire on text-only turns; active-session spend is estimated from asynchronously flushed assistant usage and tool errors appear after tool completion)."

var (
	// ErrUnsupportedAgent indicates an agent other than Claude Code was requested.
	ErrUnsupportedAgent = errors.New("unsupported hook agent")
	// ErrInvalidPolicy indicates invalid thresholds, unsafe arguments, or missing limits.
	ErrInvalidPolicy = errors.New("invalid hook policy")
	// ErrMalformedSettings indicates ~/.claude/settings.json is corrupt or has an invalid schema.
	ErrMalformedSettings = errors.New("malformed claude settings.json")
	// ErrSymlinkSettings indicates the target settings path is a symlink or non-regular file.
	ErrSymlinkSettings = errors.New("unsafe settings.json path")
)

// Policy defines the budget and tool-error guardrails enforced by a Claude Code hook.
// Zero values disable the corresponding rule.
type Policy struct {
	MaxSessionUSD float64 `json:"max_session_usd,omitempty"`
	MaxDailyUSD   float64 `json:"max_daily_usd,omitempty"`
	MaxErrors     int     `json:"max_errors,omitempty"`
	Repo          string  `json:"repo,omitempty"`
}

// HasAnyLimit reports whether at least one spend or error limit is enabled.
func (p Policy) HasAnyLimit() bool {
	return p.MaxSessionUSD > 0 || p.MaxDailyUSD > 0 || p.MaxErrors > 0
}

// ValidateThresholds checks that all configured values are finite, non-negative, and safe for hook invocation.
func (p Policy) ValidateThresholds() error {
	if err := validateNonNegFloat("max-session", p.MaxSessionUSD); err != nil {
		return err
	}

	if err := validateNonNegFloat("max-daily", p.MaxDailyUSD); err != nil {
		return err
	}

	if p.MaxErrors < 0 {
		return fmt.Errorf("%w: max-errors must be >= 0, got %d", ErrInvalidPolicy, p.MaxErrors)
	}

	if err := validateRepoFilter(p.Repo); err != nil {
		return err
	}

	return nil
}

// Validate checks thresholds and requires at least one active limit before installing a hook.
func (p Policy) Validate() error {
	if err := p.ValidateThresholds(); err != nil {
		return err
	}

	if !p.HasAnyLimit() {
		return fmt.Errorf("%w: at least one limit (--max-session, --max-daily, or --max-errors) must be > 0", ErrInvalidPolicy)
	}

	return nil
}

// FormatLimits renders a concise, single-line metadata summary of active policy limits.
func (p Policy) FormatLimits() string {
	parts := make([]string, 0, 4)
	if p.MaxSessionUSD > 0 {
		parts = append(parts, "max-session="+formatUSD(p.MaxSessionUSD))
	}

	if p.MaxDailyUSD > 0 {
		parts = append(parts, "max-daily="+formatUSD(p.MaxDailyUSD))
	}

	if p.MaxErrors > 0 {
		parts = append(parts, fmt.Sprintf("max-errors=%d", p.MaxErrors))
	}

	if repo := strings.TrimSpace(p.Repo); repo != "" {
		parts = append(parts, "repo="+sanitize.Terminal(repo))
	}

	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, ", ")
}

// ValidateAgent verifies that agent targets Claude Code (the only supported hook agent).
func ValidateAgent(agent string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(agent))
	if norm == AgentClaude {
		return AgentClaude, nil
	}

	if norm == "" {
		return "", fmt.Errorf("%w: --agent is required (only %q / Claude Code is supported)", ErrUnsupportedAgent, AgentClaude)
	}

	return "", fmt.Errorf("%w: %q (only %q / Claude Code is currently supported; Codex, OpenCode, and Gemini hooks are not supported)", ErrUnsupportedAgent, sanitize.Terminal(agent), AgentClaude)
}

// DefaultClaudeSettingsPath resolves ~/.claude/settings.json.
func DefaultClaudeSettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}

	return filepath.Join(home, ".claude", "settings.json"), nil
}

// DefaultClaudeProjectsDir resolves ~/.claude/projects.
func DefaultClaudeProjectsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}

	return filepath.Join(home, ".claude", "projects"), nil
}

func validateNonNegFloat(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return fmt.Errorf("%w: %s must be a non-negative finite number", ErrInvalidPolicy, name)
	}

	return nil
}

func validateRepoFilter(repo string) error {
	trimmed := strings.TrimSpace(repo)
	if trimmed == "" {
		return nil
	}

	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("%w: repo filter must not start with '-'", ErrInvalidPolicy)
	}

	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(";&|$`<>()\"'\\*?!~{}[]", r) {
			return fmt.Errorf("%w: repo filter contains unsupported character %q", ErrInvalidPolicy, r)
		}
	}

	return nil
}

func validateBinaryPath(bin string) (string, error) {
	trimmed := strings.TrimSpace(bin)
	if trimmed == "" {
		return "gitspend", nil
	}

	forbidden := ";&|$`<>()\"'*?[]{}~"
	if runtime.GOOS != "windows" {
		forbidden += `\`
	}

	for _, r := range trimmed {
		if unicode.IsControl(r) || strings.ContainsRune(forbidden, r) {
			return "", fmt.Errorf("%w: binary path contains unsafe character %q", ErrInvalidPolicy, r)
		}
	}

	return trimmed, nil
}

func clampNonNeg(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}

	return v
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func formatUSD(v float64) string {
	v = clampNonNeg(v)
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}

	return fmt.Sprintf("$%.2f", v)
}

func formatFloatFlag(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
