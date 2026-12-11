package export

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func sampleFixture() (model.ScanSummary, []model.Session) {
	ts := time.Date(2026, 6, 15, 10, 30, 0, 0, time.UTC)
	sessions := []model.Session{
		{
			ID:                "sess-1",
			Agent:             model.AgentClaude,
			SourcePath:        "/home/secret-user/.claude/projects/secret.jsonl",
			CWD:               "/home/secret-user/private/client-app",
			RepoRoot:          "/home/secret-user/private/client-app",
			RepoName:          "client-app",
			GitBranch:         "feat/checkout",
			Title:             "SUPER_SECRET_PROMPT_DO_NOT_EXPORT",
			StartTime:         ts.Add(-20 * time.Minute),
			EndTime:           ts,
			DurationMs:        1200_000,
			PrimaryModel:      "claude-sonnet-4-6",
			Tokens:            model.TokenUsage{Input: 1000, Output: 500, CacheRead: 4000},
			CostUSD:           10.00,
			CostSource:        "reported",
			LinesAdded:        120,
			LinesRemoved:      30,
			Commits:           2,
			TurnCount:         8,
			EstimatedWasteUSD: 2.00,
			WasteSignals: []model.WasteSignal{
				{Kind: "error_loop", Severity: "medium", Title: "Tool Error Loop", EstimatedWasteUSD: 2.00},
			},
		},
	}

	sum := model.ScanSummary{
		GeneratedAt:       ts,
		Days:              30,
		SessionCount:      1,
		TotalCostUSD:      10.00,
		EstimatedWasteUSD: 2.00,
		WasteRatio:        0.20,
		CacheHitRatio:     0.80,
		TotalTokens:       model.TokenUsage{Input: 1000, Output: 500, CacheRead: 4000},
		TotalLinesAdded:   120,
		TotalLinesRemoved: 30,
		CostPer100LOC:     6.67,
		Agents: []model.AgentSummary{
			{Agent: model.AgentClaude, Sessions: 1, Tokens: sessions[0].Tokens, CostUSD: 10.00, EstimatedWasteUSD: 2.00},
		},
		Repos: []model.RepoSummary{
			{RepoName: "client-app", Sessions: 1, TopAgent: model.AgentClaude, LinesAdded: 120, LinesRemoved: 30, CostUSD: 10.00, EstimatedWasteUSD: 2.00},
		},
	}

	return sum, sessions
}

func TestRenderFormatsAndMarkup(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()

	tests := []struct {
		name         string
		opts         Options
		wantContains []string
		wantAbsent   []string
	}{
		{
			name: "csv with markup and waste",
			opts: Options{
				Format:        FormatCSV,
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				Currency:      "EUR",
				MarkupPercent: 15,
				IncludeWaste:  true,
			},
			wantContains: []string{"Acme Corp", "Storefront Rebuild", "EUR", "10.0000", "1.5000", "11.5000", "2.0000", "Tool Error Loop"},
			wantAbsent:   []string{"SUPER_SECRET_PROMPT_DO_NOT_EXPORT", "/home/secret-user"},
		},
		{
			name: "markdown without waste",
			opts: Options{
				Format:        FormatMarkdown,
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				Currency:      "USD",
				MarkupPercent: 20,
				IncludeWaste:  false,
			},
			wantContains: []string{"# AI Coding Agent Billing Report", "Acme Corp", "$10.00", "$12.00", "client-app"},
			wantAbsent:   []string{"SUPER_SECRET_PROMPT_DO_NOT_EXPORT", "/home/secret-user", "Est. Runaway Waste"},
		},
		{
			name: "html print ready invoice",
			opts: Options{
				Format:        FormatHTML,
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				Currency:      "GBP",
				MarkupPercent: 10,
				IncludeWaste:  true,
			},
			wantContains: []string{"<!DOCTYPE html>", "@media print", "Acme Corp", "£10.00", "£11.00", "£2.00"},
			wantAbsent:   []string{"SUPER_SECRET_PROMPT_DO_NOT_EXPORT", "/home/secret-user"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, err := Render(sum, sessions, tt.opts)
			if err != nil {
				t.Fatalf("Render failed: %v", err)
			}

			body := string(out)
			for _, want := range tt.wantContains {
				if !strings.Contains(body, want) {
					t.Errorf("output missing %q:\n%s", want, body)
				}
			}

			for _, forbidden := range tt.wantAbsent {
				if strings.Contains(body, forbidden) {
					t.Errorf("output leaked forbidden metadata %q", forbidden)
				}
			}
		})
	}
}

func TestCSVFormulaInjectionSanitized(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()
	sessions[0].ID = "=CMD|' /C calc'!A0"
	sessions[0].RepoName = "+SUM(1+1)"
	sessions[0].GitBranch = "-2+3"
	sessions[0].PrimaryModel = "@evil"
	sum.Repos[0].RepoName = " =HYPERLINK(\"http://evil\")"

	out, err := Render(sum, sessions, Options{
		Format:      FormatCSV,
		ClientName:  "\t=1+1",
		ProjectName: " @SUM(A1:A2)",
	})
	if err != nil {
		t.Fatalf("Render csv failed: %v", err)
	}

	r := csv.NewReader(bytes.NewReader(out))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parsing generated CSV: %v", err)
	}

	if len(records) != 2 {
		t.Fatalf("expected 2 CSV rows (header + session), got %d", len(records))
	}

	row := records[1]
	guardedIndexes := []int{1, 2, 4, 8, 9, 10}
	for _, idx := range guardedIndexes {
		if !strings.HasPrefix(row[idx], "'") {
			t.Errorf("col %d (%q) was not prefixed with single quote against formula injection", idx, row[idx])
		}
	}
}

func TestHTMLAndMarkdownXSSNeutralized(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()
	sessions[0].RepoName = `<script>alert("xss")</script>|col`
	sum.Repos[0].RepoName = `<script>alert("xss")</script>|col`

	htmlOut, err := Render(sum, sessions, Options{
		Format:      FormatHTML,
		ClientName:  `<img src=x onerror=alert(1)>`,
		ProjectName: `<b>Inject</b>`,
	})
	if err != nil {
		t.Fatalf("Render html failed: %v", err)
	}

	htmlStr := string(htmlOut)
	if strings.Contains(htmlStr, `<script>alert("xss")</script>`) || strings.Contains(htmlStr, `<img src=x`) {
		t.Fatalf("raw HTML/script tag appeared unescaped in HTML invoice")
	}

	mdOut, err := Render(sum, sessions, Options{Format: FormatMarkdown})
	if err != nil {
		t.Fatalf("Render markdown failed: %v", err)
	}

	mdStr := string(mdOut)
	if strings.Contains(mdStr, `<script>`) || !strings.Contains(mdStr, `\|col`) {
		t.Fatalf("markdown cell was not properly escaped:\n%s", mdStr)
	}
}

func TestOptionsValidationAndParseFormat(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()

	if _, err := ParseFormat("pdf"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("ParseFormat(pdf) err = %v, want ErrUnsupportedFormat", err)
	}

	if f, err := ParseFormat("md"); err != nil || f != FormatMarkdown {
		t.Errorf("ParseFormat(md) = (%q, %v), want (%q, nil)", f, err, FormatMarkdown)
	}

	if _, err := Render(sum, sessions, Options{Format: FormatCSV, MarkupPercent: -5}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("negative markup err = %v, want ErrInvalidOptions", err)
	}

	if _, err := Render(sum, sessions, Options{Format: FormatCSV, Currency: "=USD"}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("invalid currency err = %v, want ErrInvalidOptions", err)
	}
}
