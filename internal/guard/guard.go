// Package guard evaluates spend and runaway-loop thresholds for coding-agent hooks and CI checks.
package guard

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	// ExitPass indicates all guard thresholds passed (or dry-run evaluation completed).
	ExitPass = 0
	// ExitError indicates a runtime or invalid-configuration failure.
	ExitError = 1
	// ExitViolation indicates one or more budget or runaway-loop thresholds were exceeded.
	ExitViolation = 2

	// DryRunNotice clearly labels dry-run guard previews so they cannot be mistaken for CI enforcement.
	DryRunNotice = "DRY-RUN PREVIEW (not enforcing — exits 0; Pro license required for exit-code-2 CI/hook enforcement)"
)

// Rule identifiers reported in Violation.Rule.
const (
	RuleMaxSession  = "max_session"
	RuleMaxDaily    = "max_daily"
	RuleMaxWastePct = "max_waste_pct"
	RuleMaxErrors   = "max_errors"
)

// ErrInvalidThreshold indicates an invalid or negative threshold configuration.
var ErrInvalidThreshold = errors.New("invalid guard threshold")

// Options defines budget and loop thresholds checked by Evaluate.
// Zero values disable the corresponding check.
type Options struct {
	MaxSessionUSD float64
	MaxDailyUSD   float64
	MaxWastePct   float64
	MaxErrors     int
	Repo          string
	DryRun        bool
}

// Violation captures a single failed budget or runaway-loop policy check.
type Violation struct {
	Rule    string  `json:"rule"`
	Subject string  `json:"subject"`
	Actual  float64 `json:"actual"`
	Limit   float64 `json:"limit"`
	Message string  `json:"message"`
}

// Summary aggregates the observed metrics over the evaluated sessions.
type Summary struct {
	RepoFilter        string  `json:"repo_filter,omitempty"`
	EvaluatedSessions int     `json:"evaluated_sessions"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	EstimatedWasteUSD float64 `json:"estimated_waste_usd"`
	WastePct          float64 `json:"waste_pct"`
	PeakSessionUSD    float64 `json:"peak_session_usd"`
	PeakDailyUSD      float64 `json:"peak_daily_usd"`
	PeakSessionErrors int     `json:"peak_session_errors"`
	ViolationCount    int     `json:"violation_count"`
}

// Result is the structured output of Evaluate, suitable for JSON hooks and CI checks.
type Result struct {
	Passed     bool        `json:"passed"`
	DryRun     bool        `json:"dry_run,omitempty"`
	ExitCode   int         `json:"exit_code"`
	Violations []Violation `json:"violations"`
	Summary    Summary     `json:"summary"`
}

// HasAnyLimit reports whether at least one budget or error threshold is enabled.
func (o Options) HasAnyLimit() bool {
	return o.MaxSessionUSD > 0 || o.MaxDailyUSD > 0 || o.MaxWastePct > 0 || o.MaxErrors > 0
}

// Validate checks that all configured guard thresholds are finite and within valid bounds.
func (o Options) Validate() error {
	if err := validateNonNegFloat("max-session", o.MaxSessionUSD); err != nil {
		return err
	}

	if err := validateNonNegFloat("max-daily", o.MaxDailyUSD); err != nil {
		return err
	}

	if err := validateNonNegFloat("max-waste-pct", o.MaxWastePct); err != nil {
		return err
	}

	if o.MaxWastePct > 100 {
		return fmt.Errorf("%w: max-waste-pct must be <= 100, got %.2f", ErrInvalidThreshold, o.MaxWastePct)
	}

	if o.MaxErrors < 0 {
		return fmt.Errorf("%w: max-errors must be >= 0, got %d", ErrInvalidThreshold, o.MaxErrors)
	}

	return nil
}

func validateNonNegFloat(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return fmt.Errorf("%w: %s must be a non-negative finite number", ErrInvalidThreshold, name)
	}

	return nil
}

// Evaluate checks sessions (and summary fallback when sessions is empty) against opts.
func Evaluate(summary model.ScanSummary, sessions []model.Session, opts Options) (Result, error) {
	if err := opts.Validate(); err != nil {
		return Result{DryRun: opts.DryRun, ExitCode: ExitError, Violations: []Violation{}}, err
	}

	repoFilter := strings.TrimSpace(opts.Repo)
	filtered := filterByRepo(sessions, repoFilter)
	dailyTotals := make(map[string]float64)

	var violations []Violation
	var sum Summary
	sum.RepoFilter = repoFilter

	if len(filtered) > 0 {
		violations = evaluateSessionSlice(filtered, opts, &sum, dailyTotals)
	} else if len(sessions) == 0 && repoFilter == "" {
		seedFromSummary(summary, &sum, dailyTotals)
	}

	violations = append(violations, evaluateDailyBudget(dailyTotals, opts, &sum)...)
	violations = append(violations, evaluateWastePct(repoFilter, opts, &sum)...)
	if violations == nil {
		violations = []Violation{}
	}

	sortViolations(violations)
	finalizeSummary(&sum, len(violations))

	passed := len(violations) == 0
	exitCode := ExitPass
	if !passed && !opts.DryRun {
		exitCode = ExitViolation
	}

	return Result{
		Passed:     passed,
		DryRun:     opts.DryRun,
		ExitCode:   exitCode,
		Violations: violations,
		Summary:    sum,
	}, nil
}

func evaluateSessionSlice(sessions []model.Session, opts Options, sum *Summary, dailyTotals map[string]float64) []Violation {
	var violations []Violation
	sum.EvaluatedSessions = len(sessions)

	for _, s := range sessions {
		cost := clampNonNeg(s.CostUSD)
		waste := clampNonNeg(s.EstimatedWasteUSD)
		sum.TotalCostUSD += cost
		sum.EstimatedWasteUSD += waste

		if cost > sum.PeakSessionUSD {
			sum.PeakSessionUSD = cost
		}

		if s.ToolErrorCount > sum.PeakSessionErrors {
			sum.PeakSessionErrors = s.ToolErrorCount
		}

		if day := sessionDayKey(s); day != "" {
			dailyTotals[day] += cost
		}

		if opts.MaxSessionUSD > 0 && round4(cost) > round4(opts.MaxSessionUSD) {
			subj := sessionLabel(s)
			violations = append(violations, Violation{
				Rule:    RuleMaxSession,
				Subject: subj,
				Actual:  round4(cost),
				Limit:   opts.MaxSessionUSD,
				Message: fmt.Sprintf("session %s spent %s (limit %s)", subj, formatUSD(cost), formatUSD(opts.MaxSessionUSD)),
			})
		}

		if opts.MaxErrors > 0 && s.ToolErrorCount > opts.MaxErrors {
			subj := sessionLabel(s)
			violations = append(violations, Violation{
				Rule:    RuleMaxErrors,
				Subject: subj,
				Actual:  float64(s.ToolErrorCount),
				Limit:   float64(opts.MaxErrors),
				Message: fmt.Sprintf("session %s recorded %d tool errors (limit %d)", subj, s.ToolErrorCount, opts.MaxErrors),
			})
		}
	}

	return violations
}

func seedFromSummary(summary model.ScanSummary, sum *Summary, dailyTotals map[string]float64) {
	sum.EvaluatedSessions = summary.SessionCount
	sum.TotalCostUSD = clampNonNeg(summary.TotalCostUSD)
	sum.EstimatedWasteUSD = clampNonNeg(summary.EstimatedWasteUSD)

	for _, dp := range summary.Daily {
		if dp.Date != "" {
			dailyTotals[dp.Date] += clampNonNeg(dp.CostUSD)
		}
	}
}

func evaluateDailyBudget(dailyTotals map[string]float64, opts Options, sum *Summary) []Violation {
	days := make([]string, 0, len(dailyTotals))
	for d, cost := range dailyTotals {
		if cost > sum.PeakDailyUSD {
			sum.PeakDailyUSD = cost
		}

		days = append(days, d)
	}

	sort.Strings(days)
	if opts.MaxDailyUSD <= 0 {
		return nil
	}

	var violations []Violation
	for _, d := range days {
		dayCost := dailyTotals[d]
		if round4(dayCost) > round4(opts.MaxDailyUSD) {
			violations = append(violations, Violation{
				Rule:    RuleMaxDaily,
				Subject: d,
				Actual:  round4(dayCost),
				Limit:   opts.MaxDailyUSD,
				Message: fmt.Sprintf("daily spend on %s was %s (limit %s)", d, formatUSD(dayCost), formatUSD(opts.MaxDailyUSD)),
			})
		}
	}

	return violations
}

func evaluateWastePct(repoFilter string, opts Options, sum *Summary) []Violation {
	if sum.TotalCostUSD <= 0 {
		return nil
	}

	sum.WastePct = (sum.EstimatedWasteUSD / sum.TotalCostUSD) * 100.0
	if opts.MaxWastePct <= 0 || round4(sum.WastePct) <= round4(opts.MaxWastePct) {
		return nil
	}

	subj := "all-repos"
	if repoFilter != "" {
		subj = repoFilter
	}

	return []Violation{{
		Rule:    RuleMaxWastePct,
		Subject: subj,
		Actual:  round2(sum.WastePct),
		Limit:   opts.MaxWastePct,
		Message: fmt.Sprintf("waste ratio %.1f%% exceeded limit %.1f%% ($%.2f / $%.2f)", sum.WastePct, opts.MaxWastePct, sum.EstimatedWasteUSD, sum.TotalCostUSD),
	}}
}

func sortViolations(violations []Violation) {
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].Rule != violations[j].Rule {
			return violations[i].Rule < violations[j].Rule
		}

		return violations[i].Subject < violations[j].Subject
	})
}

func finalizeSummary(sum *Summary, violationCount int) {
	sum.TotalCostUSD = round4(sum.TotalCostUSD)
	sum.EstimatedWasteUSD = round4(sum.EstimatedWasteUSD)
	sum.WastePct = round2(sum.WastePct)
	sum.PeakSessionUSD = round4(sum.PeakSessionUSD)
	sum.PeakDailyUSD = round4(sum.PeakDailyUSD)
	sum.ViolationCount = violationCount
}

func filterByRepo(sessions []model.Session, repo string) []model.Session {
	if repo == "" {
		return sessions
	}

	q := strings.ToLower(repo)
	out := make([]model.Session, 0, len(sessions))
	for _, s := range sessions {
		if strings.Contains(strings.ToLower(s.RepoName), q) || strings.Contains(strings.ToLower(s.CWD), q) {
			out = append(out, s)
		}
	}

	return out
}

func sessionDayKey(s model.Session) string {
	ref := s.EndTime
	if ref.IsZero() {
		ref = s.StartTime
	}

	if ref.IsZero() {
		return ""
	}

	return ref.Local().Format("2006-01-02")
}

func sessionLabel(s model.Session) string {
	id := sanitize.Terminal(s.ID)
	if id == "" {
		id = "unknown-session"
	}

	repo := sanitize.Terminal(s.RepoName)
	if repo == "" {
		return id
	}

	branch := sanitize.Terminal(s.GitBranch)
	if branch != "" && branch != "(unknown)" {
		return fmt.Sprintf("%s (%s/%s)", id, repo, branch)
	}

	return fmt.Sprintf("%s (%s)", id, repo)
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

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func formatUSD(v float64) string {
	v = clampNonNeg(v)
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}

	return fmt.Sprintf("$%.2f", v)
}

// FormatText renders a concise terminal report for guard evaluations.
func FormatText(res Result) string {
	var b strings.Builder

	if res.DryRun {
		b.WriteString(DryRunNotice + "\n")

		status := "PASS (no limits would be breached)"
		if !res.Passed {
			status = fmt.Sprintf("WOULD FAIL (%d policy violation(s) — not enforcing)", len(res.Violations))
		}

		fmt.Fprintf(&b, "gitspend guard (dry-run): %s\n", status)
	} else {
		status := "PASS"
		if !res.Passed {
			status = fmt.Sprintf("FAIL (%d policy violation(s))", len(res.Violations))
		}

		fmt.Fprintf(&b, "gitspend guard: %s\n", status)
	}

	fmt.Fprintf(&b, "Evaluated: %d session(s)  |  Total Spend: $%.2f  |  Est. Waste: $%.2f (%.1f%%)\n",
		res.Summary.EvaluatedSessions, res.Summary.TotalCostUSD, res.Summary.EstimatedWasteUSD, res.Summary.WastePct)
	fmt.Fprintf(&b, "Peaks:     Session $%.2f  |  Daily $%.2f  |  Errors %d\n",
		res.Summary.PeakSessionUSD, res.Summary.PeakDailyUSD, res.Summary.PeakSessionErrors)

	if len(res.Violations) > 0 {
		if res.DryRun {
			b.WriteString("\nViolations (would breach):\n")
		} else {
			b.WriteString("\nViolations:\n")
		}

		for _, v := range res.Violations {
			fmt.Fprintf(&b, "  - [%s] %s\n", sanitize.Terminal(v.Rule), sanitize.Terminal(v.Message))
		}
	}

	return b.String()
}
