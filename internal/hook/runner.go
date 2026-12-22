package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/gitattr"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/parser"
	"github.com/voidvenom/gitspend/internal/pricing"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const maxHookStdinBytes = 16 * 1024 * 1024 // 16 MiB bounded stdin payload read

// Outcome classifies the runtime result of a Claude Code hook evaluation.
type Outcome string

const (
	// OutcomeAllow indicates the tool call is permitted (empty stdout, exit 0).
	OutcomeAllow Outcome = "allow"
	// OutcomeBlocked indicates a policy limit was exceeded and a structured PreToolUse
	// deny+stop JSON decision was emitted on stdout (exit 0).
	OutcomeBlocked Outcome = "blocked"
	// OutcomeLicenseError indicates Pro license verification failed (empty stdout, exit 3).
	OutcomeLicenseError Outcome = "license_error"
	// OutcomeOperationalError indicates invalid input, bad config, or a missing/corrupt transcript (empty stdout, exit 1).
	OutcomeOperationalError Outcome = "operational_error"
)

// Violation describes a single exceeded budget or tool-error guardrail.
type Violation struct {
	Rule    string  `json:"rule"`
	Actual  float64 `json:"actual"`
	Limit   float64 `json:"limit"`
	Message string  `json:"message"`
}

// Payload models ONLY the metadata fields of Claude Code's hook stdin JSON payload.
// Privacy invariant: raw prompt/assistant/tool text fields (tool_input, tool_response,
// last_assistant_message) are intentionally excluded so they are never decoded or stored.
type Payload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	PermissionMode string `json:"permission_mode"`
	HookEventName  string `json:"hook_event_name"`
	ToolName       string `json:"tool_name"`
	ToolUseID      string `json:"tool_use_id"`
	AgentID        string `json:"agent_id"`
	AgentType      string `json:"agent_type"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// SpecificOutput holds Claude Code's PreToolUse hookSpecificOutput control fields.
type SpecificOutput struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

// Response is the structured JSON decision written to stdout on a PreToolUse policy breach.
// Setting both continue=false and hookSpecificOutput.permissionDecision="deny" denies the
// pending tool call AND stops Claude's current turn with stopReason shown to the user.
type Response struct {
	Continue           bool            `json:"continue"`
	StopReason         string          `json:"stopReason"`
	HookSpecificOutput *SpecificOutput `json:"hookSpecificOutput,omitempty"`
}

// RunOptions configures a single execution of the Claude Code hook runner.
type RunOptions struct {
	Agent       string
	Policy      Policy
	ClaudeDir   string
	HomeDir     string
	Calc        *pricing.Calculator
	LicenseOpts license.Options
	RequirePro  bool
	Now         func() time.Time
}

// RunResult summarizes the outcome, exit code, observed metrics, and any violations or errors.
type RunResult struct {
	Outcome        Outcome     `json:"outcome"`
	ExitCode       int         `json:"exit_code"`
	Event          string      `json:"event,omitempty"`
	SessionID      string      `json:"session_id,omitempty"`
	SessionCostUSD float64     `json:"session_cost_usd,omitempty"`
	DailyCostUSD   float64     `json:"daily_cost_usd,omitempty"`
	SessionErrors  int         `json:"session_errors,omitempty"`
	DailyScanRan   bool        `json:"daily_scan_ran,omitempty"`
	Violations     []Violation `json:"violations,omitempty"`
	Response       *Response   `json:"response,omitempty"`
	Err            error       `json:"-"`
}

// Run executes the Claude Code hook runtime against a stdin JSON payload.
//
// Contract (verified against Claude Code hooks spec):
//   - Pass (within limits, repo out-of-scope, or Stop event): empty stdout, exit 0.
//   - Policy breach on PreToolUse: emits ONLY the single structured deny+stop JSON object on stdout, exit 0.
//   - License error: empty stdout, diagnostic on stderr (when non-nil), exit 3 (ExitLicenseRequired).
//   - Operational / corrupt or missing transcript error: empty stdout, diagnostic on stderr (when non-nil), exit 1.
//
// Callers that print returned errors themselves (e.g. via cmd/gitspend main) may pass stderr=nil
// to avoid duplicate error lines while preserving RunResult.Err and RunResult.ExitCode.
func Run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, opts RunOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return operationalError(stderr, fmt.Errorf("gitspend hook canceled: %w", err))
	}

	if _, err := ValidateAgent(opts.Agent); err != nil {
		return operationalError(stderr, err)
	}

	if err := opts.Policy.ValidateThresholds(); err != nil {
		return operationalError(stderr, err)
	}

	if licRes, blocked := enforceHookLicense(ctx, stderr, opts); blocked {
		return licRes
	}

	payload, err := readHookPayload(stdin)
	if err != nil {
		return operationalError(stderr, err)
	}

	event, shouldEvaluate := classifyHookEvent(payload.HookEventName)
	if !shouldEvaluate {
		return RunResult{
			Outcome:   OutcomeAllow,
			ExitCode:  ExitPass,
			Event:     event,
			SessionID: sanitize.Terminal(payload.SessionID),
		}
	}

	if !opts.Policy.HasAnyLimit() {
		return RunResult{
			Outcome:   OutcomeAllow,
			ExitCode:  ExitPass,
			Event:     event,
			SessionID: sanitize.Terminal(payload.SessionID),
		}
	}

	repoFilter := strings.TrimSpace(opts.Policy.Repo)
	if repoFilter != "" && strings.TrimSpace(payload.CWD) != "" && !pathMatchesRepo(payload.CWD, repoFilter) {
		return RunResult{
			Outcome:   OutcomeAllow,
			ExitCode:  ExitPass,
			Event:     event,
			SessionID: sanitize.Terminal(payload.SessionID),
		}
	}

	return evaluatePreToolUse(ctx, stdout, stderr, payload, event, repoFilter, opts)
}

func enforceHookLicense(ctx context.Context, stderr io.Writer, opts RunOptions) (RunResult, bool) {
	status := license.LoadWithContext(ctx, opts.LicenseOpts)
	dec := license.Check(status, FeatureHook, opts.RequirePro)
	if dec.Allowed {
		return RunResult{}, false
	}

	err := dec.UpgradeErr
	if err == nil {
		err = fmt.Errorf("%w for Claude Code guard hook", license.ErrProRequired)
	}

	if status.Source != "none" && status.Reason != "" {
		reason := sanitize.Terminal(status.Reason)
		if reason != "" && !strings.Contains(err.Error(), reason) {
			err = fmt.Errorf("%w (%s)", err, reason)
		}
	}

	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "gitspend hook license error: %v\n", err)
	}

	return RunResult{
		Outcome:  OutcomeLicenseError,
		ExitCode: ExitLicenseRequired,
		Err:      err,
	}, true
}

func evaluatePreToolUse(
	ctx context.Context,
	stdout, stderr io.Writer,
	payload Payload,
	event, repoFilter string,
	opts RunOptions,
) RunResult {
	claudeDir, err := resolveClaudeDir(opts.ClaudeDir)
	if err != nil {
		return operationalError(stderr, err)
	}

	transcriptPath, err := resolveTranscriptPath(payload, claudeDir, opts.HomeDir)
	if err != nil {
		return operationalError(stderr, err)
	}

	calc := opts.Calc
	if calc == nil {
		calc = pricing.NewDefault()
	}

	activeSess, _, err := parser.ParseClaudeFile(ctx, transcriptPath, calc)
	if err != nil {
		return operationalError(stderr, fmt.Errorf("reading claude transcript: %w", err))
	}

	if activeSess.CWD == "" && strings.TrimSpace(payload.CWD) != "" {
		activeSess.CWD = strings.TrimSpace(payload.CWD)
	}

	if activeSess.RepoName == "" && activeSess.CWD != "" {
		activeSess.RepoName = gitattr.InferRepoNameFromPath(activeSess.CWD)
	}

	if repoFilter != "" && !sessionMatchesRepo(activeSess, repoFilter) {
		return RunResult{
			Outcome:   OutcomeAllow,
			ExitCode:  ExitPass,
			Event:     event,
			SessionID: sanitize.Terminal(activeSess.ID),
		}
	}

	res := RunResult{
		Outcome:        OutcomeAllow,
		ExitCode:       ExitPass,
		Event:          event,
		SessionID:      sanitize.Terminal(activeSess.ID),
		SessionCostUSD: round4(clampNonNeg(activeSess.CostUSD)),
		SessionErrors:  activeSess.ToolErrorCount,
	}

	violations := evaluateSessionPolicy(activeSess, opts.Policy)

	if opts.Policy.MaxDailyUSD > 0 {
		nowFn := opts.Now
		if nowFn == nil {
			nowFn = time.Now
		}

		dailyCost, dayKey := evaluateClaudeDailySpend(ctx, claudeDir, activeSess, repoFilter, nowFn(), calc)
		res.DailyScanRan = true
		res.DailyCostUSD = round4(dailyCost)

		if round4(dailyCost) > round4(opts.Policy.MaxDailyUSD) {
			msg := fmt.Sprintf("Claude daily spend on %s reached %s (limit %s)", dayKey, formatUSD(dailyCost), formatUSD(opts.Policy.MaxDailyUSD))
			if repoFilter != "" {
				msg = fmt.Sprintf("Claude daily spend for repo %s on %s reached %s (limit %s)", sanitize.Terminal(repoFilter), dayKey, formatUSD(dailyCost), formatUSD(opts.Policy.MaxDailyUSD))
			}

			violations = append(violations, Violation{
				Rule:    RuleMaxDaily,
				Actual:  round4(dailyCost),
				Limit:   opts.Policy.MaxDailyUSD,
				Message: msg,
			})
		}
	}

	if len(violations) == 0 {
		return res
	}

	reason := buildStopReason(violations)
	resp := Response{
		Continue:   false,
		StopReason: reason,
		HookSpecificOutput: &SpecificOutput{
			HookEventName:            EventPreToolUse,
			PermissionDecision:       "deny",
			PermissionDecisionReason: reason,
		},
	}

	if err := writeHookResponse(stdout, resp); err != nil {
		return operationalError(stderr, fmt.Errorf("writing hook decision JSON: %w", err))
	}

	res.Outcome = OutcomeBlocked
	res.ExitCode = ExitPass
	res.Violations = violations
	res.Response = &resp

	return res
}

func evaluateSessionPolicy(sess model.Session, policy Policy) []Violation {
	var violations []Violation

	cost := clampNonNeg(sess.CostUSD)
	if policy.MaxSessionUSD > 0 && round4(cost) > round4(policy.MaxSessionUSD) {
		violations = append(violations, Violation{
			Rule:    RuleMaxSession,
			Actual:  round4(cost),
			Limit:   policy.MaxSessionUSD,
			Message: fmt.Sprintf("session spend %s exceeded --max-session %s", formatUSD(cost), formatUSD(policy.MaxSessionUSD)),
		})
	}

	if policy.MaxErrors > 0 && sess.ToolErrorCount > policy.MaxErrors {
		violations = append(violations, Violation{
			Rule:    RuleMaxErrors,
			Actual:  float64(sess.ToolErrorCount),
			Limit:   float64(policy.MaxErrors),
			Message: fmt.Sprintf("session recorded %d tool errors (limit %d)", sess.ToolErrorCount, policy.MaxErrors),
		})
	}

	return violations
}

func evaluateClaudeDailySpend(
	ctx context.Context,
	claudeDir string,
	activeSess model.Session,
	repoFilter string,
	now time.Time,
	calc *pricing.Calculator,
) (float64, string) {
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	tomorrowStart := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	dayKey := todayStart.Format("2006-01-02")

	sessions, _ := parser.ParseClaudeDirSince(ctx, claudeDir, todayStart, calc)

	seenPaths := make(map[string]struct{}, len(sessions)+1)
	seenIDs := make(map[string]struct{}, len(sessions)+1)

	var total float64

	addIfEligible := func(s model.Session) {
		if s.Agent != "" && s.Agent != model.AgentClaude {
			return
		}

		if s.SourcePath != "" {
			clean := filepath.Clean(s.SourcePath)
			if _, dup := seenPaths[clean]; dup {
				return
			}

			seenPaths[clean] = struct{}{}
		}

		if s.ID != "" {
			if _, dup := seenIDs[s.ID]; dup {
				return
			}

			seenIDs[s.ID] = struct{}{}
		}

		ref := sessionTimestamp(s)
		if ref.IsZero() || ref.Before(todayStart) || !ref.Before(tomorrowStart) {
			return
		}

		if s.RepoName == "" && s.CWD != "" {
			s.RepoName = gitattr.InferRepoNameFromPath(s.CWD)
		}

		if repoFilter != "" && !sessionMatchesRepo(s, repoFilter) {
			return
		}

		total += clampNonNeg(s.CostUSD)
	}

	// Count the freshly parsed active session first so it takes precedence over any cached copy.
	addIfEligible(activeSess)

	for _, s := range sessions {
		addIfEligible(s)
	}

	return total, dayKey
}

func classifyHookEvent(rawEvent string) (string, bool) {
	event := strings.TrimSpace(rawEvent)
	if event == "" {
		return EventPreToolUse, true
	}

	if strings.EqualFold(event, EventPreToolUse) {
		return EventPreToolUse, true
	}

	if strings.EqualFold(event, EventStop) {
		// Never block Stop events (blocking Stop forces Claude to keep working).
		return EventStop, false
	}

	return sanitize.Terminal(event), false
}

func readHookPayload(r io.Reader) (Payload, error) {
	if r == nil {
		return Payload{}, errors.New("hook stdin reader is nil")
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxHookStdinBytes+1))
	if err != nil {
		return Payload{}, fmt.Errorf("reading hook stdin payload: %w", err)
	}

	if len(raw) > maxHookStdinBytes {
		return Payload{}, fmt.Errorf("hook stdin payload exceeds %d byte limit", maxHookStdinBytes)
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Payload{}, errors.New("invalid hook stdin payload: expected JSON object")
	}

	var payload Payload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return Payload{}, fmt.Errorf("parsing hook stdin JSON: %w", err)
	}

	return payload, nil
}

func resolveClaudeDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed != "" {
		return filepath.Clean(trimmed), nil
	}

	return DefaultClaudeProjectsDir()
}

func resolveTranscriptPath(payload Payload, claudeDir, homeDir string) (string, error) {
	if raw := strings.TrimSpace(payload.TranscriptPath); raw != "" {
		expanded, err := expandTilde(raw, homeDir)
		if err != nil {
			return "", err
		}

		return confineTranscriptPath(expanded, claudeDir)
	}

	if sid := strings.TrimSpace(payload.SessionID); sid != "" {
		p, err := parser.FindClaudeTranscript(claudeDir, sid)
		if err != nil {
			return "", fmt.Errorf("locating claude transcript for session %s: %w", sanitize.Terminal(sid), err)
		}

		return p, nil
	}

	return "", errors.New("hook payload missing transcript_path and session_id")
}

func confineTranscriptPath(candidate, claudeDir string) (string, error) {
	absClaude, err := filepath.Abs(claudeDir)
	if err != nil {
		return "", fmt.Errorf("resolving claude projects directory: %w", err)
	}

	absTarget, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("resolving transcript path: %w", err)
	}

	if !strings.EqualFold(filepath.Ext(absTarget), ".jsonl") {
		return "", errors.New("transcript_path must reference a .jsonl file inside the Claude projects directory")
	}

	rel, baseDir, ok := relativeUnderDir(absClaude, absTarget)
	if !ok {
		return "", errors.New("transcript_path must be inside the Claude projects directory")
	}

	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return "", fmt.Errorf("opening claude projects directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := verifyNoSymlinkRegular(root, rel); err != nil {
		return "", err
	}

	return filepath.Join(baseDir, rel), nil
}

func relativeUnderDir(baseDir, target string) (rel, resolvedBase string, ok bool) {
	if r, err := filepath.Rel(baseDir, target); err == nil && filepath.IsLocal(r) && r != "." && r != ".." {
		return r, baseDir, true
	}

	evalBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return "", "", false
	}

	if r, err := filepath.Rel(evalBase, target); err == nil && filepath.IsLocal(r) && r != "." && r != ".." {
		return r, evalBase, true
	}

	return "", "", false
}

func verifyNoSymlinkRegular(root *os.Root, rel string) error {
	parts := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	prefix := ""

	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}

		if prefix == "" {
			prefix = part
		} else {
			prefix = filepath.Join(prefix, part)
		}

		info, err := root.Lstat(prefix)
		if err != nil {
			return fmt.Errorf("inspecting transcript path: %w", err)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("refusing symlink in transcript_path")
		}

		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return errors.New("transcript_path must reference a regular file")
		}
	}

	return nil
}

func expandTilde(raw, homeDir string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}

	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home := strings.TrimSpace(homeDir)
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("resolving home directory: %w", err)
			}
		}

		if p == "~" {
			return home, nil
		}

		return filepath.Join(home, p[2:]), nil
	}

	return p, nil
}

func sessionTimestamp(s model.Session) time.Time {
	if !s.EndTime.IsZero() {
		return s.EndTime
	}

	return s.StartTime
}

func pathMatchesRepo(cwd, repoFilter string) bool {
	q := strings.ToLower(strings.TrimSpace(repoFilter))
	if q == "" {
		return true
	}

	inferred := gitattr.InferRepoNameFromPath(cwd)

	return strings.Contains(strings.ToLower(inferred), q) || strings.Contains(strings.ToLower(cwd), q)
}

func sessionMatchesRepo(s model.Session, repoFilter string) bool {
	q := strings.ToLower(strings.TrimSpace(repoFilter))
	if q == "" {
		return true
	}

	return strings.Contains(strings.ToLower(s.RepoName), q) || strings.Contains(strings.ToLower(s.CWD), q)
}

func buildStopReason(violations []Violation) string {
	msgs := make([]string, 0, len(violations))
	for _, v := range violations {
		msgs = append(msgs, sanitize.Terminal(v.Message))
	}

	return "gitspend guard: " + strings.Join(msgs, "; ")
}

func writeHookResponse(stdout io.Writer, resp Response) error {
	if stdout == nil {
		return nil
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return err
	}

	data = append(data, '\n')
	_, err = stdout.Write(data)

	return err
}

func operationalError(stderr io.Writer, err error) RunResult {
	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "gitspend hook error: %v\n", err)
	}

	return RunResult{
		Outcome:  OutcomeOperationalError,
		ExitCode: ExitOperationalError,
		Err:      err,
	}
}
