package guard

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func guardFixture() []model.Session {
	day1 := time.Date(2026, 6, 14, 14, 0, 0, 0, time.Local)
	day2 := time.Date(2026, 6, 15, 11, 0, 0, 0, time.Local)

	return []model.Session{
		{
			ID:                "s-alpha-1",
			Agent:             model.AgentClaude,
			RepoName:          "alpha",
			GitBranch:         "main",
			EndTime:           day1,
			CostUSD:           12.00,
			EstimatedWasteUSD: 3.00,
			ToolErrorCount:    2,
		},
		{
			ID:                "s-alpha-2",
			Agent:             model.AgentCodex,
			RepoName:          "alpha",
			GitBranch:         "feat/api",
			EndTime:           day2,
			CostUSD:           28.00,
			EstimatedWasteUSD: 14.00,
			ToolErrorCount:    9,
		},
		{
			ID:                "s-beta-1",
			Agent:             model.AgentOpenCode,
			RepoName:          "beta",
			GitBranch:         "fix/lint",
			EndTime:           day2,
			CostUSD:           15.00,
			EstimatedWasteUSD: 1.50,
			ToolErrorCount:    1,
		},
	}
}

func TestEvaluateThresholds(t *testing.T) {
	t.Parallel()

	sessions := guardFixture()

	tests := []struct {
		name           string
		opts           Options
		wantPassed     bool
		wantExit       int
		wantViolations int
		wantRules      []string
	}{
		{
			name: "all thresholds pass",
			opts: Options{
				MaxSessionUSD: 50,
				MaxDailyUSD:   100,
				MaxWastePct:   40,
				MaxErrors:     10,
			},
			wantPassed:     true,
			wantExit:       ExitPass,
			wantViolations: 0,
		},
		{
			name: "max session violated",
			opts: Options{
				MaxSessionUSD: 20,
			},
			wantPassed:     false,
			wantExit:       ExitViolation,
			wantViolations: 1,
			wantRules:      []string{RuleMaxSession},
		},
		{
			name: "max daily violated on day2",
			opts: Options{
				MaxDailyUSD: 30,
			},
			wantPassed:     false,
			wantExit:       ExitViolation,
			wantViolations: 1,
			wantRules:      []string{RuleMaxDaily},
		},
		{
			name: "max waste pct violated",
			opts: Options{
				MaxWastePct: 25,
			},
			wantPassed:     false,
			wantExit:       ExitViolation,
			wantViolations: 1,
			wantRules:      []string{RuleMaxWastePct},
		},
		{
			name: "max errors violated",
			opts: Options{
				MaxErrors: 5,
			},
			wantPassed:     false,
			wantExit:       ExitViolation,
			wantViolations: 1,
			wantRules:      []string{RuleMaxErrors},
		},
		{
			name: "repo filter scopes evaluation to beta only",
			opts: Options{
				Repo:          "beta",
				MaxSessionUSD: 20,
				MaxDailyUSD:   20,
				MaxWastePct:   15,
				MaxErrors:     2,
			},
			wantPassed:     true,
			wantExit:       ExitPass,
			wantViolations: 0,
		},
		{
			name: "multiple violations across rules",
			opts: Options{
				Repo:          "alpha",
				MaxSessionUSD: 25,
				MaxDailyUSD:   25,
				MaxWastePct:   30,
				MaxErrors:     5,
			},
			wantPassed:     false,
			wantExit:       ExitViolation,
			wantViolations: 4,
			wantRules:      []string{RuleMaxDaily, RuleMaxErrors, RuleMaxSession, RuleMaxWastePct},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, err := Evaluate(model.ScanSummary{}, sessions, tt.opts)
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}

			if res.Passed != tt.wantPassed {
				t.Errorf("Passed = %v, want %v (violations=%+v)", res.Passed, tt.wantPassed, res.Violations)
			}

			if res.ExitCode != tt.wantExit {
				t.Errorf("ExitCode = %d, want %d", res.ExitCode, tt.wantExit)
			}

			if len(res.Violations) != tt.wantViolations {
				t.Fatalf("len(Violations) = %d, want %d (%+v)", len(res.Violations), tt.wantViolations, res.Violations)
			}

			for i, wantRule := range tt.wantRules {
				if res.Violations[i].Rule != wantRule {
					t.Errorf("Violations[%d].Rule = %q, want %q", i, res.Violations[i].Rule, wantRule)
				}
			}
		})
	}
}

func TestEvaluateInvalidThresholds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts Options
	}{
		{name: "negative max session", opts: Options{MaxSessionUSD: -1}},
		{name: "nan max daily", opts: Options{MaxDailyUSD: math.NaN()}},
		{name: "waste pct over 100", opts: Options{MaxWastePct: 120}},
		{name: "negative max errors", opts: Options{MaxErrors: -2}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, err := Evaluate(model.ScanSummary{}, nil, tt.opts)
			if !errors.Is(err, ErrInvalidThreshold) {
				t.Fatalf("err = %v, want ErrInvalidThreshold", err)
			}

			if res.ExitCode != ExitError {
				t.Errorf("ExitCode = %d, want %d", res.ExitCode, ExitError)
			}
		})
	}
}

func TestFormatText(t *testing.T) {
	t.Parallel()

	res, err := Evaluate(model.ScanSummary{}, guardFixture(), Options{MaxSessionUSD: 20})
	if err != nil {
		t.Fatal(err)
	}

	txt := FormatText(res)
	for _, want := range []string{"FAIL", "max_session", "s-alpha-2", "$28.00"} {
		if !strings.Contains(txt, want) {
			t.Errorf("FormatText missing %q:\n%s", want, txt)
		}
	}
}
