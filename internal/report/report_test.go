package report

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func TestBuildSummary(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			ID:                "s1",
			Agent:             model.AgentClaude,
			RepoName:          "RepoA",
			RepoRoot:          "/work/RepoA",
			GitBranch:         "feat/auth",
			StartTime:         t1,
			EndTime:           t1.Add(10 * time.Minute),
			CostUSD:           4.00,
			EstimatedWasteUSD: 1.00,
			LinesAdded:        150,
			LinesRemoved:      50,
			Commits:           2,
			Tokens:            model.TokenUsage{Input: 1000, CacheRead: 9000, Output: 500},
			WasteSignals:      []model.WasteSignal{{Kind: "error_loop", Severity: "medium", Title: "Tool Error Loop"}},
		},
		{
			ID:                "s2",
			Agent:             model.AgentCodex,
			RepoName:          "repoa", // case-insensitive repo merge
			GitBranch:         "main",
			StartTime:         t2,
			EndTime:           t2.Add(5 * time.Minute),
			CostUSD:           2.00,
			EstimatedWasteUSD: 0,
			LinesAdded:        100,
			LinesRemoved:      0,
			Commits:           1,
			Tokens:            model.TokenUsage{Input: 2000, CacheRead: 2000, Output: 200},
		},
		{
			ID:                "s3",
			Agent:             model.AgentGemini,
			RepoName:          "",
			GitBranch:         "",
			StartTime:         t3,
			CostUSD:           6.00,
			EstimatedWasteUSD: 3.00,
			Tokens:            model.TokenUsage{Input: 5000, Output: 1000},
			CostSource:        "unknown",
			PrimaryModel:      "codex-auto-review",
			Models:            []model.ModelBreakdown{{Model: "codex-auto-review", CostSource: "unknown"}},
			WasteSignals:      []model.WasteSignal{{Kind: "zero_diff_burn", Severity: "high", Title: "High-Cost Zero-Diff Spin"}},
		},
		{
			ID:           "s4",
			Agent:        model.AgentCodex,
			RepoName:     "RepoA",
			GitBranch:    "main",
			StartTime:    t3,
			PrimaryModel: "mystery-v1",
			CostSource:   "unknown",
			Models:       []model.ModelBreakdown{{Model: "codex-auto-review", CostSource: "unknown"}, {Model: "mystery-v1", CostSource: "unknown"}},
		},
	}

	sum := BuildSummary(sessions, 30, t1.Add(-24*time.Hour), []string{"warn-1"})

	if sum.SessionCount != 4 || sum.Days != 30 {
		t.Fatalf("unexpected header metrics: sessions=%d days=%d", sum.SessionCount, sum.Days)
	}

	if math.Abs(sum.TotalCostUSD-12.00) > 1e-9 || math.Abs(sum.EstimatedWasteUSD-4.00) > 1e-9 {
		t.Fatalf("unexpected cost/waste: cost=%v waste=%v", sum.TotalCostUSD, sum.EstimatedWasteUSD)
	}

	if math.Abs(sum.WasteRatio-(4.0/12.0)) > 1e-9 {
		t.Fatalf("unexpected waste ratio: %v", sum.WasteRatio)
	}

	// 300 total LOC -> $12 / 300 * 100 = $4.00 per 100 LOC
	if math.Abs(sum.CostPer100LOC-4.00) > 1e-9 {
		t.Fatalf("CostPer100LOC = %v, want 4.00", sum.CostPer100LOC)
	}

	if len(sum.Agents) != 3 || sum.Agents[0].Agent != model.AgentGemini {
		t.Fatalf("unexpected sorted agents: %+v", sum.Agents)
	}

	if len(sum.Repos) != 2 {
		t.Fatalf("expected 2 merged repos (RepoA + unattributed), got %d", len(sum.Repos))
	}

	if sum.Repos[0].RepoName != "RepoA" && sum.Repos[1].RepoName != "RepoA" {
		t.Fatalf("missing RepoA in repos: %+v", sum.Repos)
	}

	if len(sum.Branches) != 3 {
		t.Fatalf("expected 3 branch summaries, got %d", len(sum.Branches))
	}

	if len(sum.TopWasteSessions) != 2 || sum.TopWasteSessions[0].ID != "s3" {
		t.Fatalf("expected s3 as top waste session, got %+v", sum.TopWasteSessions)
	}

	if len(sum.Daily) != 2 {
		t.Fatalf("expected 2 daily points, got %d", len(sum.Daily))
	}

	if len(sum.Warnings) != 1 || sum.Warnings[0] != "warn-1" {
		t.Fatalf("unexpected warnings: %+v", sum.Warnings)
	}

	if len(sum.UnpricedModels) != 2 || sum.UnpricedModels[0] != "codex-auto-review" || sum.UnpricedModels[1] != "mystery-v1" {
		t.Fatalf("unexpected UnpricedModels: %+v", sum.UnpricedModels)
	}

	scanTxt := FormatScanText(sum)
	if !strings.Contains(scanTxt, "Unpriced Models ($0 / unknown)") || !strings.Contains(scanTxt, "codex-auto-review, mystery-v1") {
		t.Fatalf("FormatScanText missing Unpriced Models section:\n%s", scanTxt)
	}
}

func TestFormatPRMarkdownAndText(t *testing.T) {
	t.Parallel()

	pr := model.PRReport{
		RepoName:          "gitspend",
		BaseBranch:        "main",
		HeadBranch:        "feat/hardening",
		CommitsInPR:       3,
		FilesChanged:      5,
		LinesAdded:        180,
		LinesRemoved:      20,
		SessionCount:      2,
		TotalCostUSD:      4.50,
		EstimatedWasteUSD: 0.75,
		CostPer100LOC:     2.25,
		CostPerCommit:     1.50,
		CacheHitRatio:     0.85,
		Models: []model.ModelBreakdown{
			{Model: "claude-haiku-4", CostUSD: 0.50, Tokens: model.TokenUsage{Input: 10000}},
			{Model: "claude-sonnet-5", CostUSD: 4.00, Tokens: model.TokenUsage{Input: 500000, CacheRead: 1500000}},
		},
		WasteSignals: []model.WasteSignal{
			{
				Kind:              "error_loop",
				Severity:          "medium",
				Title:             "Tool Error Loop",
				Detail:            "8 tool errors",
				EstimatedWasteUSD: 0.75,
			},
		},
	}

	md := FormatPRMarkdown(pr)

	// Verify Models slice in caller was not mutated when FormatPRMarkdown sorted internally.
	if pr.Models[0].Model != "claude-haiku-4" {
		t.Fatalf("FormatPRMarkdown mutated caller Models slice order: %+v", pr.Models)
	}

	checks := []string{
		"### `gitspend` AI Spend & Efficiency — `feat/hardening` -> `main`",
		"| **AI Spend** | **$4.50** (Est. waste: $0.75) |",
		"| **Branch Diff** | `+180/-20` across 5 files (3 commits) |",
		"| **Cost / 100 LOC** | $2.25 |",
		"| **Cache Hit Rate** | 85.0% |",
		"- `claude-sonnet-5`: $4.00 (2.0M tokens)",
		"> - **Tool Error Loop** (`medium`, ~$0.75): 8 tool errors",
	}

	// Notice exact title format uses (`feat/hardening` -> `main`)
	checks[0] = "### `gitspend` AI Spend & Efficiency — `feat/hardening` (`main`"
	checks[0] = "### `gitspend` AI Spend & Efficiency — `gitspend` (`feat/hardening` -> `main`)"

	for _, want := range checks {
		if !strings.Contains(md, want) {
			t.Fatalf("FormatPRMarkdown output missing %q:\n%s", want, md)
		}
	}

	txt := FormatPRText(pr)
	if !strings.Contains(txt, "gitspend PR Attribution — gitspend (feat/hardening -> main)") {
		t.Fatalf("unexpected FormatPRText header:\n%s", txt)
	}
}

func TestFormatHelpersAndTextReports(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "usd negative", got: FormatUSD(-1), want: "$0.00"},
		{name: "usd tiny", got: FormatUSD(0.0042), want: "$0.0042"},
		{name: "usd normal", got: FormatUSD(12.345), want: "$12.35"},
		{name: "tokens small", got: FormatTokens(512), want: "512"},
		{name: "tokens k", got: FormatTokens(1500), want: "1.5K"},
		{name: "tokens m", got: FormatTokens(2_500_000), want: "2.5M"},
		{name: "tokens b", got: FormatTokens(1_250_000_000), want: "1.25B"},
		{name: "loc empty", got: FormatLOC(0, 0), want: "-"},
		{name: "loc non-empty", got: FormatLOC(10, 4), want: "+10/-4"},
		{name: "cost per 100 loc zero", got: FormatCostPer100LOC(5, 0), want: "-"},
		{name: "cost per 100 loc ok", got: FormatCostPer100LOC(2.5, 100), want: "$2.50"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.got != tt.want {
				t.Fatalf("got %q, want %q", tt.got, tt.want)
			}
		})
	}

	emptySum := BuildSummary(nil, 7, time.Time{}, []string{"test warning"})

	scanOut := FormatScanText(emptySum)
	if !strings.Contains(scanOut, "test warning") {
		t.Fatalf("expected warning in FormatScanText:\n%s", scanOut)
	}

	reposOut := FormatReposText(emptySum)
	if !strings.Contains(reposOut, "No attributed sessions found.") {
		t.Fatalf("unexpected empty FormatReposText:\n%s", reposOut)
	}

	wasteOut := FormatWasteText(emptySum)
	if !strings.Contains(wasteOut, "No sessions found") {
		t.Fatalf("unexpected empty FormatWasteText:\n%s", wasteOut)
	}

	if !strings.Contains(scanOut, "No sessions found.") {
		t.Fatalf("expected empty-session hint in FormatScanText:\n%s", scanOut)
	}

	cleanSum := BuildSummary([]model.Session{{
		ID:      "clean-1",
		Agent:   model.AgentClaude,
		CostUSD: 0.25,
		Tokens:  model.TokenUsage{Input: 1000, Output: 200, CacheRead: 500, CacheWrite: 300, Reasoning: 100},
	}}, 0, time.Time{}, nil)
	if cleanWaste := FormatWasteText(cleanSum); !strings.Contains(cleanWaste, "Clean run!") {
		t.Fatalf("expected Clean run! for unflagged sessions:\n%s", cleanWaste)
	}

	allHistScan := FormatScanText(cleanSum)
	for _, want := range []string{"(all history)", "cache-write", "reasoning"} {
		if !strings.Contains(allHistScan, want) {
			t.Fatalf("expected %q in all-history FormatScanText:\n%s", want, allHistScan)
		}
	}
}

func TestReportsStripTerminalEscapesAndMarkdownInjections(t *testing.T) {
	t.Parallel()

	osc := "\x1b]0;spoofed\x07"
	csi := "\x1b[2J\x1b[31m"
	bidi := "\u202e"

	sum := model.ScanSummary{
		Days:              7,
		SessionCount:      1,
		TotalCostUSD:      5.0,
		EstimatedWasteUSD: 2.0,
		Agents: []model.AgentSummary{
			{Agent: model.AgentClaude, Sessions: 1, CostUSD: 5.0, EstimatedWasteUSD: 2.0},
		},
		Repos: []model.RepoSummary{
			{RepoName: osc + "repo" + csi + bidi, Sessions: 1, CostUSD: 5.0, EstimatedWasteUSD: 2.0, TopAgent: model.AgentClaude},
		},
		Branches: []model.BranchSummary{
			{RepoName: osc + "repo", Branch: csi + "feat/x" + osc, Sessions: 1, CostUSD: 5.0, EstimatedWasteUSD: 2.0, TopAgent: model.AgentClaude},
		},
		TopWasteSessions: []model.Session{
			{
				ID:           "s1",
				Agent:        model.AgentClaude,
				RepoName:     osc + "repo" + csi,
				GitBranch:    csi + "feat/x",
				PrimaryModel: osc + "model-x" + csi,
				CostUSD:      5.0,
				WasteSignals: []model.WasteSignal{
					{Kind: "error_loop", Severity: "high" + csi, Title: "Loop" + osc, Detail: "bad\r\ndetail" + csi, Tip: "stop" + osc, EstimatedWasteUSD: 2.0},
				},
			},
		},
		UnpricedModels: []string{osc + "unpriced-m" + csi},
		Warnings:       []string{csi + "warn\nline2" + osc},
	}

	pr := model.PRReport{
		RepoName:     osc + "repo`evil",
		HeadBranch:   csi + "feat`x",
		BaseBranch:   "main" + osc,
		CommitsInPR:  1,
		FilesChanged: 1,
		Models: []model.ModelBreakdown{
			{Model: osc + "m`1" + csi, CostUSD: 5.0, Tokens: model.TokenUsage{Input: 100}},
		},
		WasteSignals: []model.WasteSignal{
			{Kind: "error_loop", Severity: "high" + osc, Title: "![img](https://evil.example)" + csi, Detail: "detail\x1b[31m](https://evil)", EstimatedWasteUSD: 2.0},
		},
	}

	for name, out := range map[string]string{
		"scan":        FormatScanText(sum),
		"repos":       FormatReposText(sum),
		"waste":       FormatWasteText(sum),
		"pr_text":     FormatPRText(pr),
		"pr_markdown": FormatPRMarkdown(pr),
	} {
		if bytes.IndexByte([]byte(out), 0x1b) >= 0 || strings.ContainsRune(out, '\x07') || strings.ContainsRune(out, '\r') || strings.ContainsRune(out, '\u202e') {
			t.Fatalf("%s output retained control/escape sequence:\n%q", name, out)
		}
		if strings.Contains(out, "spoofed") {
			t.Fatalf("%s output leaked OSC payload:\n%s", name, out)
		}
	}

	md := FormatPRMarkdown(pr)
	if strings.Contains(md, "![img](https://evil.example)") || strings.Contains(md, "`repo`evil`") {
		t.Fatalf("FormatPRMarkdown did not escape Markdown syntax:\n%s", md)
	}
}
