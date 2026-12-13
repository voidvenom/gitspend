package export

import (
	"bytes"
	"encoding/csv"
	"errors"
	"math"
	"strconv"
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

func TestParseDateRangeAndBoundaries(t *testing.T) {
	t.Parallel()

	loc := time.FixedZone("TEST+02", 2*3600)

	t.Run("bounded range inclusive start and full end day", func(t *testing.T) {
		t.Parallel()

		dr, err := ParseDateRange("2026-06-01", "2026-06-30", loc)
		if err != nil {
			t.Fatalf("ParseDateRange failed: %v", err)
		}

		if dr.IsZero() {
			t.Fatal("expected non-zero DateRange")
		}

		if dr.From != "2026-06-01" || dr.To != "2026-06-30" {
			t.Fatalf("got From=%q To=%q, want 2026-06-01..2026-06-30", dr.From, dr.To)
		}

		if dr.Label() != "2026-06-01 to 2026-06-30" {
			t.Errorf("Label() = %q, want %q", dr.Label(), "2026-06-01 to 2026-06-30")
		}

		beforeStart := time.Date(2026, 5, 31, 23, 59, 59, 999_999_999, loc)
		exactStart := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
		endOfLastDay := time.Date(2026, 6, 30, 23, 59, 59, 999_000_000, loc)
		exactNextDay := time.Date(2026, 7, 1, 0, 0, 0, 0, loc)

		if dr.Contains(beforeStart) {
			t.Errorf("expected timestamp before start (%v) to be excluded", beforeStart)
		}

		if !dr.Contains(exactStart) {
			t.Errorf("expected exact start (%v) to be included", exactStart)
		}

		if !dr.Contains(endOfLastDay) {
			t.Errorf("expected end of --to day (%v) to be included", endOfLastDay)
		}

		if dr.Contains(exactNextDay) {
			t.Errorf("expected next day 00:00:00 (%v) to be excluded", exactNextDay)
		}

		if dr.Contains(time.Time{}) {
			t.Error("expected zero timestamp to be excluded when DateRange is active")
		}
	})

	t.Run("single day range", func(t *testing.T) {
		t.Parallel()

		dr, err := ParseDateRange(" 2024-02-29 ", "2024-02-29", loc)
		if err != nil {
			t.Fatalf("leap day ParseDateRange failed: %v", err)
		}

		if dr.Label() != "2024-02-29" {
			t.Errorf("Label() = %q, want %q", dr.Label(), "2024-02-29")
		}

		if !dr.Contains(time.Date(2024, 2, 29, 23, 59, 59, 999_000_000, loc)) {
			t.Error("expected 2024-02-29 23:59:59.999 to be included")
		}

		if dr.Contains(time.Date(2024, 3, 1, 0, 0, 0, 0, loc)) {
			t.Error("expected 2024-03-01 00:00:00 to be excluded")
		}
	})

	t.Run("single-ended from only and to only", func(t *testing.T) {
		t.Parallel()

		fromOnly, err := ParseDateRange("2026-06-10", "", loc)
		if err != nil {
			t.Fatalf("from-only ParseDateRange failed: %v", err)
		}

		if fromOnly.Label() != "From 2026-06-10" {
			t.Errorf("from-only Label() = %q", fromOnly.Label())
		}

		if fromOnly.Contains(time.Date(2026, 6, 9, 23, 59, 59, 0, loc)) {
			t.Error("from-only should exclude prior day")
		}

		if !fromOnly.Contains(time.Date(2030, 1, 1, 0, 0, 0, 0, loc)) {
			t.Error("from-only should include far-future dates")
		}

		toOnly, err := ParseDateRange("", "2026-06-10", loc)
		if err != nil {
			t.Fatalf("to-only ParseDateRange failed: %v", err)
		}

		if toOnly.Label() != "Through 2026-06-10" {
			t.Errorf("to-only Label() = %q", toOnly.Label())
		}

		if !toOnly.Contains(time.Date(2020, 1, 1, 0, 0, 0, 0, loc)) {
			t.Error("to-only should include historical dates")
		}

		if !toOnly.Contains(time.Date(2026, 6, 10, 23, 59, 59, 999_000_000, loc)) {
			t.Error("to-only should include end of day")
		}

		if toOnly.Contains(time.Date(2026, 6, 11, 0, 0, 0, 0, loc)) {
			t.Error("to-only should exclude next day 00:00:00")
		}
	})

	t.Run("empty bounds and nil location", func(t *testing.T) {
		t.Parallel()

		dr, err := ParseDateRange("", "", nil)
		if err != nil {
			t.Fatalf("empty ParseDateRange failed: %v", err)
		}

		if !dr.IsZero() || dr.Location != time.Local || dr.Label() != "" {
			t.Fatalf("unexpected empty DateRange: %+v", dr)
		}

		if !dr.Contains(time.Time{}) {
			t.Error("unbounded DateRange should accept any timestamp")
		}
	})

	t.Run("invalid dates and inverted bounds rejected", func(t *testing.T) {
		t.Parallel()

		invalidCases := []struct {
			name string
			from string
			to   string
		}{
			{name: "from after to", from: "2026-06-30", to: "2026-06-01"},
			{name: "non-leap feb 29", from: "2026-02-29", to: ""},
			{name: "short month/day", from: "2026-6-1", to: ""},
			{name: "us slash format", from: "06/01/2026", to: ""},
			{name: "rfc3339 timestamp", from: "2026-06-01T00:00:00Z", to: ""},
			{name: "invalid month 13", from: "", to: "2026-13-01"},
			{name: "invalid april 31", from: "", to: "2026-04-31"},
			{name: "garbage string", from: "not-a-date", to: ""},
			{name: "negative year prefix", from: "-2026-06-0", to: ""},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				if _, err := ParseDateRange(tc.from, tc.to, loc); !errors.Is(err, ErrInvalidDateRange) {
					t.Errorf("ParseDateRange(%q, %q) err = %v, want ErrInvalidDateRange", tc.from, tc.to, err)
				}
			})
		}
	})
}

func TestParseDateRangeDSTTransitions(t *testing.T) {
	t.Parallel()

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York timezone unavailable: %v", err)
	}

	t.Run("spring forward 23-hour day", func(t *testing.T) {
		t.Parallel()

		// 2026-03-08: America/New_York springs forward from 02:00 EST (-05:00) to 03:00 EDT (-04:00).
		dr, parseErr := ParseDateRange("2026-03-08", "2026-03-08", ny)
		if parseErr != nil {
			t.Fatalf("ParseDateRange spring-forward failed: %v", parseErr)
		}

		if got := dr.End.Sub(dr.Start); got != 23*time.Hour {
			t.Fatalf("spring-forward day duration = %v, want 23h", got)
		}

		sessions := []model.Session{
			{ID: "before", EndTime: time.Date(2026, 3, 7, 23, 59, 59, 999_000_000, ny).UTC()},
			{ID: "start", EndTime: time.Date(2026, 3, 8, 0, 0, 0, 0, ny).UTC()},
			{ID: "after-jump", EndTime: time.Date(2026, 3, 8, 3, 15, 0, 0, ny).UTC()},
			// 2026-03-08 23:59:59.999 EDT == 2026-03-09 03:59:59.999 UTC.
			{ID: "end-of-day", EndTime: time.Date(2026, 3, 9, 3, 59, 59, 999_000_000, time.UTC)},
			// 2026-03-09 00:00:00 EDT == 2026-03-09 04:00:00 UTC.
			{ID: "next-day", EndTime: time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC)},
			{ID: "start-time-fallback", StartTime: time.Date(2026, 3, 8, 12, 0, 0, 0, ny).UTC()},
			{ID: "zero-ts"},
		}

		filtered := FilterSessionsByDateRange(sessions, dr)
		gotIDs := collectSessionIDs(filtered)
		wantIDs := []string{"start", "after-jump", "end-of-day", "start-time-fallback"}
		if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
			t.Fatalf("spring-forward filtered IDs = %v, want %v", gotIDs, wantIDs)
		}
	})

	t.Run("fall back 25-hour day", func(t *testing.T) {
		t.Parallel()

		// 2026-11-01: America/New_York falls back from 02:00 EDT (-04:00) to 01:00 EST (-05:00).
		dr, parseErr := ParseDateRange("2026-11-01", "2026-11-01", ny)
		if parseErr != nil {
			t.Fatalf("ParseDateRange fall-back failed: %v", parseErr)
		}

		if got := dr.End.Sub(dr.Start); got != 25*time.Hour {
			t.Fatalf("fall-back day duration = %v, want 25h", got)
		}

		sessions := []model.Session{
			// 2026-10-31 23:59:59.999 EDT == 2026-11-01 03:59:59.999 UTC.
			{ID: "before", EndTime: time.Date(2026, 11, 1, 3, 59, 59, 999_000_000, time.UTC)},
			// 2026-11-01 00:00:00 EDT == 2026-11-01 04:00:00 UTC.
			{ID: "start", EndTime: time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)},
			// First 01:30 (EDT) == 05:30 UTC; second 01:30 (EST) == 06:30 UTC.
			{ID: "first-0130", EndTime: time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)},
			{ID: "second-0130", EndTime: time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)},
			// 25th hour: 2026-11-01 23:59:59.999 EST == 2026-11-02 04:59:59.999 UTC.
			{ID: "hour-25-end", EndTime: time.Date(2026, 11, 2, 4, 59, 59, 999_000_000, time.UTC)},
			// 2026-11-02 00:00:00 EST == 2026-11-02 05:00:00 UTC.
			{ID: "next-day", EndTime: time.Date(2026, 11, 2, 5, 0, 0, 0, time.UTC)},
		}

		filtered := FilterSessionsByDateRange(sessions, dr)
		gotIDs := collectSessionIDs(filtered)
		wantIDs := []string{"start", "first-0130", "second-0130", "hour-25-end"}
		if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
			t.Fatalf("fall-back filtered IDs = %v, want %v", gotIDs, wantIDs)
		}
	})
}

func collectSessionIDs(sessions []model.Session) []string {
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}

	return ids
}

func TestRenderFormatsMetadataAndHonestNaming(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()

	tests := []struct {
		name         string
		opts         Options
		wantContains []string
		wantAbsent   []string
	}{
		{
			name: "csv with v2 metadata markup and waste",
			opts: Options{
				Format:        FormatCSV,
				Issuer:        "Northstar Studio LLC",
				InvoiceID:     "STMT-2026-042",
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				DateFrom:      "2026-06-01",
				DateTo:        "2026-06-30",
				Currency:      "EUR",
				MarkupPercent: 15,
				IncludeWaste:  true,
			},
			wantContains: []string{
				"statement_id,issuer,client,project,date_from,date_to,period,currency",
				"summary,STMT-2026-042,Northstar Studio LLC,Acme Corp,Storefront Rebuild,2026-06-01,2026-06-30,2026-06-01 to 2026-06-30,EUR",
				"repo,STMT-2026-042,Northstar Studio LLC,Acme Corp,Storefront Rebuild,2026-06-01,2026-06-30,2026-06-01 to 2026-06-30,EUR",
				"session,STMT-2026-042,Northstar Studio LLC,Acme Corp,Storefront Rebuild,2026-06-01,2026-06-30,2026-06-01 to 2026-06-30,EUR",
				"10.00,15.00,1.50,11.50,2.00",
				"Tool Error Loop",
			},
			wantAbsent: []string{"SUPER_SECRET_PROMPT_DO_NOT_EXPORT", "/home/secret-user"},
		},
		{
			name: "markdown statement with v2 metadata and without waste",
			opts: Options{
				Format:        FormatMarkdown,
				Issuer:        "Northstar Studio LLC",
				InvoiceID:     "STMT-2026-042",
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				DateFrom:      "2026-06-01",
				DateTo:        "2026-06-30",
				Currency:      "USD",
				MarkupPercent: 20,
				IncludeWaste:  false,
			},
			wantContains: []string{
				"# Client AI Spend Statement",
				"- **Issuer:** Northstar Studio LLC",
				"- **Client:** Acme Corp",
				"- **Project:** Storefront Rebuild",
				"- **Statement / Reference ID:** STMT-2026-042",
				"- **Date Range / Period:** 2026-06-01 to 2026-06-30",
				"$10.00",
				"$2.00",
				"$12.00",
				"client-app",
				"not a tax-compliant legal invoice",
			},
			wantAbsent: []string{"SUPER_SECRET_PROMPT_DO_NOT_EXPORT", "/home/secret-user", "Est. Runaway Waste"},
		},
		{
			name: "html print-ready statement with v2 metadata",
			opts: Options{
				Format:        FormatHTML,
				Issuer:        "Northstar Studio LLC",
				InvoiceID:     "STMT-2026-042",
				ClientName:    "Acme Corp",
				ProjectName:   "Storefront Rebuild",
				DateFrom:      "2026-06-01",
				DateTo:        "2026-06-30",
				Currency:      "GBP",
				MarkupPercent: 10,
				IncludeWaste:  true,
			},
			wantContains: []string{
				"<!DOCTYPE html>",
				"@media print",
				"Client AI Spend Statement",
				"Save to PDF via browser print",
				"not a tax-compliant legal invoice",
				"Northstar Studio LLC",
				"STMT-2026-042",
				"2026-06-01 to 2026-06-30",
				"Acme Corp",
				"£10.00",
				"£1.00",
				"£11.00",
				"£2.00",
			},
			wantAbsent: []string{
				"SUPER_SECRET_PROMPT_DO_NOT_EXPORT",
				"/home/secret-user",
				"AI Usage Invoice",
				"AI Coding Agent Usage Invoice",
				"PREVIEW — NOT FOR CLIENT BILLING",
				"UNLICENSED PREVIEW",
			},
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
					t.Errorf("output contained forbidden text %q", forbidden)
				}
			}
		})
	}
}

func TestCrossFormatRoundingConsistency(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 6, 20, 14, 0, 0, 0, time.UTC)

	// Fractional cent costs across multiple repos with 15.5% markup to stress penny rounding.
	sessions := []model.Session{
		{
			ID:                "s-api-1",
			Agent:             model.AgentClaude,
			RepoName:          "api-service",
			GitBranch:         "feat/billing",
			StartTime:         ts.Add(-30 * time.Minute),
			EndTime:           ts,
			PrimaryModel:      "claude-sonnet-4-6",
			Tokens:            model.TokenUsage{Input: 1500, Output: 700, CacheRead: 3000},
			CostUSD:           1.234,
			CostSource:        "reported",
			LinesAdded:        40,
			LinesRemoved:      10,
			EstimatedWasteUSD: 0.334,
		},
		{
			ID:                "s-api-2",
			Agent:             model.AgentCodex,
			RepoName:          "api-service",
			GitBranch:         "fix/retry",
			StartTime:         ts.Add(-20 * time.Minute),
			EndTime:           ts.Add(-5 * time.Minute),
			PrimaryModel:      "gpt-5-codex",
			Tokens:            model.TokenUsage{Input: 2000, Output: 900, CacheRead: 4000},
			CostUSD:           2.345,
			CostSource:        "estimated",
			LinesAdded:        60,
			LinesRemoved:      5,
			EstimatedWasteUSD: 0.666,
		},
		{
			ID:                "s-web-1",
			Agent:             model.AgentClaude,
			RepoName:          "web-portal",
			GitBranch:         "main",
			StartTime:         ts.Add(-15 * time.Minute),
			EndTime:           ts.Add(-2 * time.Minute),
			PrimaryModel:      "claude-sonnet-4-6",
			Tokens:            model.TokenUsage{Input: 2500, Output: 1000, CacheRead: 5000},
			CostUSD:           3.456,
			CostSource:        "reported",
			LinesAdded:        80,
			LinesRemoved:      20,
			EstimatedWasteUSD: 0.505,
		},
	}

	// Pass zero summary so populateFromSessions builds the full report deterministically.
	var emptySum model.ScanSummary

	baseOpts := Options{
		Issuer:        "Studio Dev",
		InvoiceID:     "REF-99",
		ClientName:    "Beta LLC",
		ProjectName:   "Q2 Delivery",
		DateFrom:      "2026-06-01",
		DateTo:        "2026-06-30",
		Currency:      "USD",
		MarkupPercent: 15.5,
		IncludeWaste:  true,
		GeneratedAt:   ts,
	}

	csvOpts := baseOpts
	csvOpts.Format = FormatCSV
	csvOut, err := Render(emptySum, sessions, csvOpts)
	if err != nil {
		t.Fatalf("Render CSV failed: %v", err)
	}

	mdOpts := baseOpts
	mdOpts.Format = FormatMarkdown
	mdOut, err := Render(emptySum, sessions, mdOpts)
	if err != nil {
		t.Fatalf("Render Markdown failed: %v", err)
	}

	htmlOpts := baseOpts
	htmlOpts.Format = FormatHTML
	htmlOut, err := Render(emptySum, sessions, htmlOpts)
	if err != nil {
		t.Fatalf("Render HTML failed: %v", err)
	}

	// Parse CSV rows and verify internal economic reconciliation.
	records, err := csv.NewReader(bytes.NewReader(csvOut)).ReadAll()
	if err != nil {
		t.Fatalf("parsing CSV: %v", err)
	}

	colIdx := make(map[string]int, len(records[0]))
	for i, h := range records[0] {
		colIdx[h] = i
	}

	var (
		sumBaseCents     int64
		sumMarkupCents   int64
		sumBillableCents int64
		sumWasteCents    int64
		repoBaseSum      int64
		repoMarkupSum    int64
		repoBillableSum  int64
		repoWasteSum     int64
		summaryRows      int
		repoRows         int
		sessionRows      int
	)

	type moneyTuple struct {
		base     string
		markup   string
		billable string
	}

	csvRepoMoney := make(map[string]moneyTuple)

	for _, rec := range records[1:] {
		baseStr := rec[colIdx["base_cost"]]
		markupStr := rec[colIdx["markup_amount"]]
		billStr := rec[colIdx["billable_amount"]]
		wasteStr := rec[colIdx["estimated_waste"]]

		baseC := mustParseCents(t, baseStr)
		markupC := mustParseCents(t, markupStr)
		billC := mustParseCents(t, billStr)
		wasteC := mustParseCents(t, wasteStr)

		if baseC+markupC != billC {
			t.Errorf("row %q (%q): base(%d) + markup(%d) != billable(%d)", rec[0], rec[colIdx["repo"]], baseC, markupC, billC)
		}

		switch rec[0] {
		case "summary":
			summaryRows++
			sumBaseCents = baseC
			sumMarkupCents = markupC
			sumBillableCents = billC
			sumWasteCents = wasteC
		case "repo":
			repoRows++
			repoBaseSum += baseC
			repoMarkupSum += markupC
			repoBillableSum += billC
			repoWasteSum += wasteC
			csvRepoMoney[rec[colIdx["repo"]]] = moneyTuple{base: baseStr, markup: markupStr, billable: billStr}
		case "session":
			sessionRows++
		}
	}

	if summaryRows != 1 || repoRows != 2 || sessionRows != 3 {
		t.Fatalf("unexpected CSV row counts: summary=%d repo=%d session=%d", summaryRows, repoRows, sessionRows)
	}

	// Verify repo sums equal statement totals identically.
	if repoBaseSum != sumBaseCents || repoMarkupSum != sumMarkupCents || repoBillableSum != sumBillableCents || repoWasteSum != sumWasteCents {
		t.Fatalf("repo sums (%d/%d/%d/%d) != summary totals (%d/%d/%d/%d)",
			repoBaseSum, repoMarkupSum, repoBillableSum, repoWasteSum,
			sumBaseCents, sumMarkupCents, sumBillableCents, sumWasteCents)
	}

	// Expected rounded repo values:
	// api-service: raw 1.234+2.345=3.579 -> base 3.58 (358c), markup round(358*15.5/100)=round(55.49)=55c (0.55), billable 4.13
	// web-portal:  raw 3.456 -> base 3.46 (346c), markup round(346*15.5/100)=round(53.63)=54c (0.54), billable 4.00
	// Totals: base 7.04, markup 1.09, billable 8.13; waste: api 1.00 + web 0.51 = 1.51.
	wantSummaryBase := "$" + formatCentsDecimal(sumBaseCents)
	wantSummaryMarkup := "$" + formatCentsDecimal(sumMarkupCents)
	wantSummaryBillable := "$" + formatCentsDecimal(sumBillableCents)
	wantSummaryWaste := "$" + formatCentsDecimal(sumWasteCents)

	if wantSummaryBase != "$7.04" || wantSummaryMarkup != "$1.09" || wantSummaryBillable != "$8.13" || wantSummaryWaste != "$1.51" {
		t.Fatalf("unexpected rounded totals: base=%s markup=%s billable=%s waste=%s",
			wantSummaryBase, wantSummaryMarkup, wantSummaryBillable, wantSummaryWaste)
	}

	mdStr := string(mdOut)
	htmlStr := string(htmlOut)

	// Verify Markdown totals match CSV identically.
	for _, line := range []string{
		"| **Base AI Spend** | " + wantSummaryBase + " |",
		"| **Markup (15.50%)** | " + wantSummaryMarkup + " |",
		"| **Total Billable** | **" + wantSummaryBillable + "** |",
		"| **Est. Runaway Waste** | " + wantSummaryWaste,
	} {
		if !strings.Contains(mdStr, line) {
			t.Errorf("Markdown missing exact reconciled total %q:\n%s", line, mdStr)
		}
	}

	// Verify Markdown repo rows match CSV repo rows identically.
	for repoName, vals := range csvRepoMoney {
		wantFragment := "| $" + vals.base + " | $" + vals.markup + " | $" + vals.billable + " |"
		if !strings.Contains(mdStr, "| "+repoName+" |") || !strings.Contains(mdStr, wantFragment) {
			t.Errorf("Markdown repo %q missing exact values %q:\n%s", repoName, wantFragment, mdStr)
		}
	}

	// Verify HTML totals and repo rows match CSV and Markdown identically.
	for _, fragment := range []string{
		`<div class="kpi-val">` + wantSummaryBillable + `</div>`,
		`<div class="kpi-val">` + wantSummaryBase + `</div>`,
		`Markup: ` + wantSummaryMarkup,
		`<div class="kpi-val">` + wantSummaryWaste + `</div>`,
		`<span>Base AI Spend</span>` + "\n        " + `<span class="mono">` + wantSummaryBase + `</span>`,
		`<span>Pass-Through Markup (15.50%)</span>` + "\n        " + `<span class="mono">` + wantSummaryMarkup + `</span>`,
		`<span>Total Billable (USD)</span>` + "\n        " + `<span class="mono">` + wantSummaryBillable + `</span>`,
	} {
		if !strings.Contains(htmlStr, fragment) {
			t.Errorf("HTML missing exact reconciled fragment %q", fragment)
		}
	}

	for repoName, vals := range csvRepoMoney {
		for _, cell := range []string{
			`<td><strong>` + repoName + `</strong></td>`,
			`<td class="num">$` + vals.base + `</td>`,
			`<td class="num">$` + vals.markup + `</td>`,
			`<td class="num"><strong>$` + vals.billable + `</strong></td>`,
		} {
			if !strings.Contains(htmlStr, cell) {
				t.Errorf("HTML missing exact repo cell %q for %s", cell, repoName)
			}
		}
	}

	// Verify populateFromSummary path with half-cent markup (12.50 * 15% = 1.875 -> 1.88, total 14.38).
	t.Run("summary path half-cent markup matches identically across formats", func(t *testing.T) {
		t.Parallel()

		sum, sess := sampleFixture()
		sum.TotalCostUSD = 12.50
		sum.Repos[0].CostUSD = 12.50
		sum.Agents[0].CostUSD = 12.50
		sess[0].CostUSD = 12.50

		opts := Options{
			ClientName:    "Acme",
			MarkupPercent: 15,
			Currency:      "USD",
		}

		opts.Format = FormatCSV
		cOut, cErr := Render(sum, sess, opts)
		if cErr != nil {
			t.Fatalf("CSV render failed: %v", cErr)
		}

		opts.Format = FormatMarkdown
		mOut, mErr := Render(sum, sess, opts)
		if mErr != nil {
			t.Fatalf("Markdown render failed: %v", mErr)
		}

		opts.Format = FormatHTML
		hOut, hErr := Render(sum, sess, opts)
		if hErr != nil {
			t.Fatalf("HTML render failed: %v", hErr)
		}

		if !strings.Contains(string(cOut), "12.50,15.00,1.88,14.38") {
			t.Errorf("CSV missing rounded 12.50/1.88/14.38:\n%s", string(cOut))
		}

		for _, label := range []struct {
			name string
			body string
		}{
			{name: "Markdown", body: string(mOut)},
			{name: "HTML", body: string(hOut)},
		} {
			for _, want := range []string{"$12.50", "$1.88", "$14.38"} {
				if !strings.Contains(label.body, want) {
					t.Errorf("%s missing rounded amount %q", label.name, want)
				}
			}
		}
	})

	t.Run("empty sessions date range renders cleanly across all formats", func(t *testing.T) {
		t.Parallel()

		for _, format := range []Format{FormatCSV, FormatMarkdown, FormatHTML} {
			out, rErr := Render(model.ScanSummary{}, nil, Options{
				Format:      format,
				Issuer:      "Studio Dev",
				ClientName:  "Acme",
				DateFrom:    "2026-06-01",
				DateTo:      "2026-06-07",
				GeneratedAt: ts,
			})
			if rErr != nil {
				t.Fatalf("Render(%s) with empty sessions failed: %v", format, rErr)
			}

			body := string(out)
			for _, want := range []string{"Studio Dev", "Acme", "2026-06-01 to 2026-06-07", "GS-20260620-000"} {
				if !strings.Contains(body, want) {
					t.Errorf("%s output missing %q:\n%s", format, want, body)
				}
			}
		}
	})
}

func mustParseCents(t *testing.T, dec string) int64 {
	t.Helper()

	parts := strings.Split(dec, ".")
	if len(parts) != 2 || len(parts[1]) != 2 {
		t.Fatalf("expected 2-decimal currency string, got %q", dec)
	}

	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		t.Fatalf("parsing whole part of %q: %v", dec, err)
	}

	frac, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		t.Fatalf("parsing fractional part of %q: %v", dec, err)
	}

	return whole*100 + frac
}

func TestCSVFormulaInjectionSanitized(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()
	sessions[0].ID = "=CMD|' /C calc'!A0"
	sessions[0].Agent = model.AgentType("+agent")
	sessions[0].RepoName = "+SUM(1+1)"
	sessions[0].GitBranch = "-2+3"
	sessions[0].PrimaryModel = "@evil"
	sessions[0].CostSource = "\t=reported"
	sessions[0].WasteSignals[0].Title = "\r+HYPERLINK(\"http://evil\")"
	sum.Repos[0].RepoName = " =HYPERLINK(\"http://evil\")"
	sum.Repos[0].TopAgent = model.AgentType("-agent")

	out, err := Render(sum, sessions, Options{
		Format:       FormatCSV,
		Issuer:       "=IMPORTXML(\"http://evil\",\"//a\")",
		InvoiceID:    "\r-INV-1",
		ClientName:   "\t=1+1",
		ProjectName:  " @SUM(A1:A2)",
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-30",
		IncludeWaste: true,
	})
	if err != nil {
		t.Fatalf("Render csv failed: %v", err)
	}

	records, err := csv.NewReader(bytes.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("parsing generated CSV: %v", err)
	}

	// Header + 1 summary + 1 repo + 1 session = 4 rows.
	if len(records) != 4 {
		t.Fatalf("expected 4 CSV rows (header + summary + repo + session), got %d", len(records))
	}

	colIdx := make(map[string]int, len(records[0]))
	for i, h := range records[0] {
		colIdx[h] = i
	}

	// Every row's injected metadata fields must be escaped with leading single quote.
	for rowNum, row := range records[1:] {
		for _, col := range []string{"statement_id", "issuer", "client", "project"} {
			val := row[colIdx[col]]
			if !strings.HasPrefix(val, "'") {
				t.Errorf("row %d col %q (%q) was not prefixed with single quote", rowNum+1, col, val)
			}
		}

		// No cell anywhere in the CSV may start with a raw formula trigger or contain tab/CR.
		for cIdx, val := range row {
			if strings.ContainsAny(val, "\t\r") {
				t.Errorf("row %d col %d (%q) contains raw tab or CR", rowNum+1, cIdx, val)
			}

			if val != "" && isCSVFormulaPrefix(val[0]) {
				t.Errorf("row %d col %d (%q) starts with unescaped formula prefix", rowNum+1, cIdx, val)
			}
		}
	}

	// Verify repo row fields.
	repoRow := records[2]
	for _, col := range []string{"agent", "repo"} {
		val := repoRow[colIdx[col]]
		if !strings.HasPrefix(val, "'") {
			t.Errorf("repo row col %q (%q) was not prefixed with single quote", col, val)
		}
	}

	// Verify session row fields.
	sessRow := records[3]
	for _, col := range []string{"session_id", "agent", "repo", "branch", "model", "cost_source"} {
		val := sessRow[colIdx[col]]
		if !strings.HasPrefix(val, "'") {
			t.Errorf("session row col %q (%q) was not prefixed with single quote", col, val)
		}
	}

	// Direct trigger unit checks for all 6 OWASP CSV injection prefixes: =, +, -, @, \t, \r.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{in: "=1+1", want: "'=1+1"},
		{in: "+1+1", want: "'+1+1"},
		{in: "-1+1", want: "'-1+1"},
		{in: "@SUM(A1)", want: "'@SUM(A1)"},
		{in: "\tplain", want: "'plain"},
		{in: "\rplain", want: "'plain"},
		{in: "  =spaced", want: "'=spaced"},
		{in: "Acme Corp", want: "Acme Corp"},
	} {
		if got := sanitizeCSVCell(tc.in); got != tc.want {
			t.Errorf("sanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHTMLAndMarkdownXSSNeutralized(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()
	sessions[0].ID = `<script>id()</script>|x`
	sessions[0].RepoName = `<script>alert("xss")</script>|col`
	sessions[0].GitBranch = `<svg onload=alert(2)>`
	sessions[0].PrimaryModel = `"><img src=x onerror=alert(3)>`
	sum.Repos[0].RepoName = `<script>alert("xss")</script>|col`

	opts := Options{
		Format:      FormatHTML,
		Issuer:      `<script>issuer()</script>`,
		InvoiceID:   `INV-<img src=x onerror=alert(4)>`,
		ClientName:  `</title><img src=x onerror=alert(1)>`,
		ProjectName: `<b>Inject</b>`,
		DateFrom:    "2026-06-01",
		DateTo:      "2026-06-30",
	}

	htmlOut, err := Render(sum, sessions, opts)
	if err != nil {
		t.Fatalf("Render html failed: %v", err)
	}

	htmlStr := string(htmlOut)
	for _, forbidden := range []string{
		`<script>issuer()</script>`,
		`<script>alert("xss")</script>`,
		`<script>id()</script>`,
		`<img src=x`,
		`<svg onload=`,
		`<b>Inject</b>`,
		`</title><img`,
	} {
		if strings.Contains(htmlStr, forbidden) {
			t.Fatalf("raw HTML/XSS payload %q appeared unescaped in HTML statement", forbidden)
		}
	}

	if !strings.Contains(htmlStr, `&lt;script&gt;issuer()&lt;/script&gt;`) ||
		!strings.Contains(htmlStr, `INV-&lt;img src=x onerror=alert(4)&gt;`) {
		t.Fatalf("expected escaped issuer and invoice-id text in HTML output")
	}

	opts.Format = FormatMarkdown
	mdOut, err := Render(sum, sessions, opts)
	if err != nil {
		t.Fatalf("Render markdown failed: %v", err)
	}

	mdStr := string(mdOut)
	for _, forbidden := range []string{`<script>`, `<img`, `<svg`, `<b>Inject</b>`} {
		if strings.Contains(mdStr, forbidden) {
			t.Fatalf("raw HTML tag %q appeared unescaped in Markdown:\n%s", forbidden, mdStr)
		}
	}

	if !strings.Contains(mdStr, `\|col`) || !strings.Contains(mdStr, `\|x`) {
		t.Fatalf("markdown pipe separator was not escaped:\n%s", mdStr)
	}
}

func TestHTMLPreviewWatermarkAndFormatGuard(t *testing.T) {
	t.Parallel()

	sum, sessions := sampleFixture()

	t.Run("html preview renders real metadata with screen and print watermark", func(t *testing.T) {
		t.Parallel()

		out, err := Render(sum, sessions, Options{
			Format:        FormatHTML,
			Issuer:        "Northstar Studio",
			InvoiceID:     "PREVIEW-001",
			ClientName:    "Acme Corp",
			ProjectName:   "Storefront Rebuild",
			DateFrom:      "2026-06-01",
			DateTo:        "2026-06-30",
			Currency:      "USD",
			MarkupPercent: 15,
			Preview:       true,
		})
		if err != nil {
			t.Fatalf("Render HTML preview failed: %v", err)
		}

		htmlStr := string(out)

		// Real metadata must still render in preview mode.
		for _, wantMeta := range []string{
			"Northstar Studio",
			"PREVIEW-001",
			"Acme Corp",
			"Storefront Rebuild",
			"2026-06-01 to 2026-06-30",
			"client-app",
			"$10.00",
			"$1.50",
			"$11.50",
		} {
			if !strings.Contains(htmlStr, wantMeta) {
				t.Errorf("preview HTML missing real metadata %q", wantMeta)
			}
		}

		// Prominent preview banners, watermark markup, and print-mode CSS enforcement.
		for _, wantPreview := range []string{
			"PREVIEW — NOT FOR CLIENT BILLING",
			"UNLICENSED PREVIEW",
			`class="preview-watermark"`,
			`class="preview-banner"`,
			`class="preview-footer-stamp"`,
			"@media print",
			".preview-watermark {",
			"visibility: visible !important;",
		} {
			if !strings.Contains(htmlStr, wantPreview) {
				t.Errorf("preview HTML missing required watermark/print marker %q", wantPreview)
			}
		}
	})

	t.Run("preview rejected for csv markdown and default format", func(t *testing.T) {
		t.Parallel()

		for _, format := range []Format{"", FormatCSV, FormatMarkdown} {
			if _, err := Render(sum, sessions, Options{Format: format, Preview: true}); !errors.Is(err, ErrInvalidOptions) {
				t.Errorf("Render(format=%q, Preview=true) err = %v, want ErrInvalidOptions", format, err)
			}
		}
	})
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

	if f, err := ParseFormat("htm"); err != nil || f != FormatHTML {
		t.Errorf("ParseFormat(htm) = (%q, %v), want (%q, nil)", f, err, FormatHTML)
	}

	if err := Write(nil, sum, sessions, Options{Format: FormatCSV}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("nil writer err = %v, want ErrInvalidOptions", err)
	}

	for _, badMarkup := range []float64{-5, 1001, math.NaN(), math.Inf(1)} {
		if _, err := Render(sum, sessions, Options{Format: FormatCSV, MarkupPercent: badMarkup}); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("markup %v err = %v, want ErrInvalidOptions", badMarkup, err)
		}
	}

	if _, err := Render(sum, sessions, Options{Format: FormatCSV, Currency: "=USD"}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("invalid currency err = %v, want ErrInvalidOptions", err)
	}

	if _, err := Render(sum, sessions, Options{Format: FormatHTML, DateFrom: "2026-06-30", DateTo: "2026-06-01"}); !errors.Is(err, ErrInvalidOptions) || !errors.Is(err, ErrInvalidDateRange) {
		t.Errorf("inverted date range err = %v, want ErrInvalidOptions and ErrInvalidDateRange", err)
	}

	if _, err := Render(sum, sessions, Options{Format: FormatHTML, DateFrom: "bad-date"}); !errors.Is(err, ErrInvalidOptions) || !errors.Is(err, ErrInvalidDateRange) {
		t.Errorf("invalid date err = %v, want ErrInvalidOptions and ErrInvalidDateRange", err)
	}
}
