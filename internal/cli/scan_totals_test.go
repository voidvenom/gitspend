package cli

import (
	"encoding/json"
	"maps"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/report"
)

func TestScanTotalsJSON(t *testing.T) {
	t.Parallel()

	_, sessions := cliTestFixture()
	sessions = append(sessions, model.Session{
		ID: "private-id", RepoName: "private-repo", CWD: "/private/path", GitBranch: "private-branch",
		CostUSD: 7.625,
		Models: []model.ModelBreakdown{
			{Model: "priced", CostUSD: 7.625, CostSource: "reported"},
			{Model: "private-model", CostSource: "unknown"},
		},
	})
	sum := report.BuildSummary(sessions, 30, time.Time{}, []string{"private-warning"})
	deps := testDeps(sum, sessions)
	want := map[string]float64{
		"schema_version": 1, "days": 30, "session_count": 2,
		"total_cost_usd": 20.125, "estimated_waste_usd": 3.5,
		"unpriced_model_count": 1, "warning_count": 1,
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"totals only", []string{"scan", "--totals-json"}},
		{"totals take precedence over full JSON", []string{"--json", "scan", "--totals-json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err := runCLI(deps, tc.args...)
			if err != nil || stderr != "" {
				t.Fatalf("unexpected scan error %v, stderr length %d", err, len(stderr))
			}
			var got map[string]float64
			if err := json.Unmarshal([]byte(out), &got); err != nil || !maps.Equal(got, want) {
				t.Fatal("expected only the seven numeric fields with the original scan totals")
			}
		})
	}

	full, _, err := runCLI(deps, "scan", "--json")
	if err != nil || !strings.Contains(full, "private-repo") || !strings.Contains(full, "private-warning") {
		t.Fatal("full scan JSON no longer includes local details")
	}
}

func TestScanTotalsBoundaries(t *testing.T) {
	t.Parallel()

	out, _, err := runCLI(testDeps(model.ScanSummary{}, nil), "scan", "--days", "0", "--totals-json")
	if err != nil || !strings.Contains(out, `"total_cost_usd": 0`) || !strings.Contains(out, `"days": 0`) {
		t.Fatal("empty all-history scan must produce zero totals")
	}
	for _, tc := range []struct {
		name string
		sum  model.ScanSummary
	}{
		{"negative cost", model.ScanSummary{TotalCostUSD: -1}},
		{"negative waste", model.ScanSummary{EstimatedWasteUSD: -1}},
		{"infinite cost", model.ScanSummary{TotalCostUSD: math.Inf(1)}},
		{"invalid waste", model.ScanSummary{EstimatedWasteUSD: math.NaN()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := runCLI(testDeps(tc.sum, nil), "scan", "--totals-json")
			if err == nil || out != "" {
				t.Fatal("invalid totals must fail without emitting any JSON")
			}
		})
	}
}
