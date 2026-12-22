package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/voidvenom/gitspend/internal/model"
)

func sampleFixture() (model.ScanSummary, []model.Session) {
	now := time.Date(2026, 12, 11, 15, 30, 0, 0, time.UTC)
	sessions := []model.Session{
		{
			ID:           "sess-1",
			Agent:        model.AgentClaude,
			CWD:          "/home/dev/projects/gitspend/worktrees/feat-tui",
			RepoName:     "gitspend",
			GitBranch:    "feat/tui-overhaul",
			GitCommit:    "abc1234",
			StartTime:    now.Add(-22 * time.Minute),
			EndTime:      now.Add(-5 * time.Minute),
			DurationMs:   1_020_000,
			PrimaryModel: "claude-sonnet-4-5",
			Models: []model.ModelBreakdown{
				{
					Model:      "claude-sonnet-4-5",
					CostUSD:    8.40,
					CostSource: "reported",
					Tokens: model.TokenUsage{
						Input:      120_000,
						Output:     24_000,
						CacheRead:  480_000,
						CacheWrite: 35_000,
					},
				},
				{
					Model:      "claude-haiku-4-5",
					CostUSD:    0.85,
					CostSource: "estimated",
					Tokens: model.TokenUsage{
						Input:     40_000,
						Output:    8_000,
						CacheRead: 100_000,
					},
				},
			},
			Tokens: model.TokenUsage{
				Input:      160_000,
				Output:     32_000,
				CacheRead:  580_000,
				CacheWrite: 35_000,
			},
			CostUSD:           9.25,
			CostSource:        "reported",
			LinesAdded:        420,
			LinesRemoved:      95,
			FilesChanged:      6,
			Commits:           3,
			TurnCount:         24,
			ToolErrorCount:    16,
			MaxErrorStreak:    7,
			CompactionCount:   2,
			AbortedCount:      1,
			EstimatedWasteUSD: 4.10,
			WasteSignals: []model.WasteSignal{
				{
					Kind:              "error_loop",
					Severity:          "high",
					Title:             "Tool Error Loop",
					Detail:            "16 tool errors (max streak: 7 consecutive failures)",
					EstimatedWasteUSD: 3.10,
					Tip:               "Break out after 3 failed retries, inspect test/build output manually, or provide a tighter repro command.",
				},
				{
					Kind:              "compaction_churn",
					Severity:          "medium",
					Title:             "Compaction / Abort Churn",
					Detail:            "2 context compactions, 1 aborted turns",
					EstimatedWasteUSD: 1.00,
					Tip:               "Split large tasks into scoped sub-sessions per milestone.",
				},
			},
		},
		{
			ID:           "sess-2",
			Agent:        model.AgentCodex,
			CWD:          "/home/dev/projects/api-gateway",
			RepoName:     "api-gateway",
			GitBranch:    "fix/rate-limit",
			PrimaryModel: "gpt-5.3-codex",
			StartTime:    now.Add(-3 * time.Hour),
			EndTime:      now.Add(-2 * time.Hour),
			DurationMs:   3_600_000,
			Tokens: model.TokenUsage{
				Input:     90_000,
				Output:    18_000,
				CacheRead: 310_000,
			},
			CostUSD:           3.60,
			CostSource:        "estimated",
			LinesAdded:        145,
			LinesRemoved:      30,
			FilesChanged:      3,
			Commits:           2,
			TurnCount:         12,
			EstimatedWasteUSD: 0.72,
			WasteSignals: []model.WasteSignal{
				{
					Kind:              "low_cache_hit",
					Severity:          "low",
					Title:             "Cache Miss Tax",
					Detail:            "32.0% cache hit rate over 400.0K input tokens",
					EstimatedWasteUSD: 0.72,
					Tip:               "Keep prompt prefixes stable across turns.",
				},
			},
		},
		{
			ID:           "sess-3",
			Agent:        model.AgentOpenCode,
			CWD:          "/home/dev/projects/web-console",
			RepoName:     "web-console",
			GitBranch:    "main",
			PrimaryModel: "gemini-2.5-pro",
			StartTime:    now.Add(-24 * time.Hour),
			EndTime:      now.Add(-23 * time.Hour),
			DurationMs:   900_000,
			Tokens: model.TokenUsage{
				Input:     45_000,
				Output:    12_000,
				CacheRead: 210_000,
			},
			CostUSD:      1.45,
			CostSource:   "reported",
			LinesAdded:   88,
			LinesRemoved: 12,
			FilesChanged: 2,
			Commits:      1,
			TurnCount:    7,
		},
	}

	summary := model.ScanSummary{
		GeneratedAt:       now,
		Days:              30,
		SessionCount:      len(sessions),
		TotalCostUSD:      14.30,
		EstimatedWasteUSD: 4.82,
		WasteRatio:        4.82 / 14.30,
		CacheHitRatio:     0.768,
		TotalTokens: model.TokenUsage{
			Input:      295_000,
			Output:     62_000,
			CacheRead:  1_100_000,
			CacheWrite: 35_000,
		},
		TotalLinesAdded:   653,
		TotalLinesRemoved: 137,
		CostPer100LOC:     (14.30 / 790.0) * 100.0,
		Agents: []model.AgentSummary{
			{
				Agent:             model.AgentClaude,
				Sessions:          1,
				CostUSD:           9.25,
				EstimatedWasteUSD: 4.10,
				Tokens:            sessions[0].Tokens,
				LinesAdded:        420,
				LinesRemoved:      95,
			},
			{
				Agent:             model.AgentCodex,
				Sessions:          1,
				CostUSD:           3.60,
				EstimatedWasteUSD: 0.72,
				Tokens:            sessions[1].Tokens,
				LinesAdded:        145,
				LinesRemoved:      30,
			},
			{
				Agent:        model.AgentOpenCode,
				Sessions:     1,
				CostUSD:      1.45,
				Tokens:       sessions[2].Tokens,
				LinesAdded:   88,
				LinesRemoved: 12,
			},
		},
		Repos: []model.RepoSummary{
			{
				RepoName:          "gitspend",
				Sessions:          1,
				CostUSD:           9.25,
				EstimatedWasteUSD: 4.10,
				LinesAdded:        420,
				LinesRemoved:      95,
				Commits:           3,
				CostPer100LOC:     1.796,
				TopAgent:          model.AgentClaude,
			},
			{
				RepoName:          "api-gateway",
				Sessions:          1,
				CostUSD:           3.60,
				EstimatedWasteUSD: 0.72,
				LinesAdded:        145,
				LinesRemoved:      30,
				Commits:           2,
				CostPer100LOC:     2.057,
				TopAgent:          model.AgentCodex,
			},
			{
				RepoName:      "web-console",
				Sessions:      1,
				CostUSD:       1.45,
				LinesAdded:    88,
				LinesRemoved:  12,
				Commits:       1,
				CostPer100LOC: 1.45,
				TopAgent:      model.AgentOpenCode,
			},
		},
		Branches: []model.BranchSummary{
			{
				RepoName:          "gitspend",
				Branch:            "feat/tui-overhaul",
				Sessions:          1,
				CostUSD:           9.25,
				EstimatedWasteUSD: 4.10,
				LinesAdded:        420,
				LinesRemoved:      95,
				Commits:           3,
				CostPer100LOC:     1.796,
				TopAgent:          model.AgentClaude,
				LastActive:        now.Add(-5 * time.Minute),
			},
			{
				RepoName:          "api-gateway",
				Branch:            "fix/rate-limit",
				Sessions:          1,
				CostUSD:           3.60,
				EstimatedWasteUSD: 0.72,
				LinesAdded:        145,
				LinesRemoved:      30,
				Commits:           2,
				CostPer100LOC:     2.057,
				TopAgent:          model.AgentCodex,
				LastActive:        now.Add(-2 * time.Hour),
			},
			{
				RepoName:      "web-console",
				Branch:        "main",
				Sessions:      1,
				CostUSD:       1.45,
				LinesAdded:    88,
				LinesRemoved:  12,
				Commits:       1,
				CostPer100LOC: 1.45,
				TopAgent:      model.AgentOpenCode,
				LastActive:    now.Add(-23 * time.Hour),
			},
		},
		Daily: []model.DailyPoint{
			{Date: "2026-12-09", Sessions: 1, CostUSD: 1.45, EstimatedWasteUSD: 0, LinesChanged: 100},
			{Date: "2026-12-10", Sessions: 1, CostUSD: 3.60, EstimatedWasteUSD: 0.72, LinesChanged: 175},
			{Date: "2026-12-11", Sessions: 1, CostUSD: 9.25, EstimatedWasteUSD: 4.10, LinesChanged: 515},
		},
		TopWasteSessions: []model.Session{sessions[0], sessions[1]},
	}

	return summary, sessions
}

func mustSend(t *testing.T, m uiModel, msg tea.Msg) (uiModel, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(msg)
	next, ok := updated.(uiModel)
	if !ok {
		t.Fatalf("expected uiModel from Update, got %T", updated)
	}

	return next, cmd
}

func assertFrameFits(t *testing.T, view string, maxW, maxH int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) > maxH {
		t.Fatalf("frame height %d exceeds terminal height %d\n%s", len(lines), maxH, view)
	}

	for idx, line := range lines {
		cw := lipgloss.Width(line)
		if cw > maxW {
			t.Fatalf("line %d cell width %d exceeds max %d: %q", idx+1, cw, maxW, line)
		}
	}
}

func TestTUIAllTabsAndResponsiveSizes(t *testing.T) {
	sum, sess := sampleFixture()
	sizes := []struct {
		name string
		w    int
		h    int
	}{
		{"narrow-60x20", 60, 20},
		{"standard-80x24", 80, 24},
		{"medium-110x34", 110, 34},
		{"wide-140x42", 140, 42},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			m := newModel(sum, sess, false, false)
			m, _ = mustSend(t, m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

			for tabIdx, keyStr := range []string{"1", "2", "3", "4"} {
				m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(keyStr)})
				if int(m.active) != tabIdx {
					t.Fatalf("expected active tab %d, got %d", tabIdx, m.active)
				}

				view := m.View()
				assertFrameFits(t, view, sz.w, sz.h)

				if m.active != tabOverview {
					m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyEnter})
					if !m.detailOpen {
						t.Fatalf("expected detailOpen=true after Enter on tab %d", tabIdx)
					}

					detailView := m.View()
					assertFrameFits(t, detailView, sz.w, sz.h)

					if m.active == tabWaste || m.active == tabSessions {
						if !strings.Contains(detailView, "Waste Signals") {
							t.Fatalf("expected Waste Signals section in detail view at %s", sz.name)
						}
					}

					m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyEsc})
					if m.detailOpen {
						t.Fatalf("expected Esc to close detail panel on tab %d", tabIdx)
					}
				}
			}

			m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
			helpView := m.View()
			assertFrameFits(t, helpView, sz.w, sz.h)
			if !strings.Contains(helpView, "Keyboard Shortcuts") {
				t.Fatalf("expected help overlay text at %s", sz.name)
			}
		})
	}
}

func TestTUITooSmallAndQuit(t *testing.T) {
	sum, sess := sampleFixture()
	m := newModel(sum, sess, false, false)

	m, _ = mustSend(t, m, tea.WindowSizeMsg{Width: 40, Height: 10})
	view := m.View()
	if !strings.Contains(view, "Terminal too small") {
		t.Fatalf("expected too-small warning, got:\n%s", view)
	}
	assertFrameFits(t, view, 40, 10)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatalf("expected quit cmd on too-small screen")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg, got %T", cmd())
	}
}

func TestTUIKeyboardNavigationSortingAndFiltering(t *testing.T) {
	sum, sess := sampleFixture()
	m := newModel(sum, sess, false, false)

	m, _ = mustSend(t, m, tea.WindowSizeMsg{Width: 128, Height: 36})

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if m.active != tabRepos {
		t.Fatalf("expected tabRepos, got %v", m.active)
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyShiftTab})
	if m.active != tabOverview {
		t.Fatalf("expected tabOverview, got %v", m.active)
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if m.cursor != 1 {
		t.Fatalf("expected cursor=1, got %d", m.cursor)
	}
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if m.cursor != 0 {
		t.Fatalf("expected cursor=0, got %d", m.cursor)
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	wasteDetail := m.View()
	for _, want := range []string{"[HIGH]", "Tool Error Loop", "Break out after 3 failed retries", "claude-sonnet-4-5"} {
		if !strings.Contains(wasteDetail, want) {
			t.Fatalf("expected %q in Waste detail panel, got:\n%s", want, wasteDetail)
		}
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	if m.cursor != 1 {
		t.Fatalf("expected cursor=1 after ']', got %d", m.cursor)
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	prevSort := m.sessSort
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if m.sessSort == prevSort {
		t.Fatalf("expected sort kind to change on 's'")
	}

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !m.filtering {
		t.Fatalf("expected filtering=true")
	}

	for _, r := range "codexx" {
		m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.filter != "codex" {
		t.Fatalf("expected filter=%q, got %q", "codex", m.filter)
	}

	var cmd tea.Cmd
	m, cmd = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd != nil {
		t.Fatalf("did not expect quit while typing filter")
	}
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyBackspace})

	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.filtering || m.filter != "codex" {
		t.Fatalf("expected filter applied and filtering=false, got filtering=%v filter=%q", m.filtering, m.filter)
	}
	if len(m.filteredSessions()) != 1 {
		t.Fatalf("expected 1 codex session after filter, got %d", len(m.filteredSessions()))
	}

	m, cmd = mustSend(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || m.filter != "" {
		t.Fatalf("expected Esc to clear filter without quitting, got filter=%q", m.filter)
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatalf("expected quit cmd on Ctrl+C")
	}
}

func TestTUINoColorAndASCIIAndEmptyAndSanitization(t *testing.T) {
	sum, sess := sampleFixture()

	t.Setenv("NO_COLOR", "1")
	if !detectNoColor() {
		t.Fatalf("expected detectNoColor() == true when NO_COLOR=1")
	}

	m := newModel(sum, sess, true, false)
	m, _ = mustSend(t, m, tea.WindowSizeMsg{Width: 120, Height: 34})
	m, _ = mustSend(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	view := m.View()
	assertFrameFits(t, view, 120, 34)

	ansiColorRe := regexp.MustCompile(`\x1b\[[0-9;]*[349][0-9;]*m`)
	if ansiColorRe.MatchString(view) {
		t.Fatalf("found color SGR escape sequence under NO_COLOR mode")
	}
	if !strings.Contains(view, "[HIGH]") || !strings.Contains(view, "[3 Waste & Loops]") {
		t.Fatalf("expected monochrome badges and active tab markers in NO_COLOR mode")
	}

	mASCII := newModel(sum, sess, true, true)
	mASCII, _ = mustSend(t, mASCII, tea.WindowSizeMsg{Width: 100, Height: 30})
	asciiView := mASCII.View()
	assertFrameFits(t, asciiView, 100, 30)
	if strings.Contains(asciiView, "╭") || strings.Contains(asciiView, "█") {
		t.Fatalf("expected ASCII-only borders/bars in ASCII mode")
	}

	empty := newModel(model.ScanSummary{Days: 7}, nil, false, false)
	empty, _ = mustSend(t, empty, tea.WindowSizeMsg{Width: 90, Height: 26})
	for _, k := range []string{"1", "2", "3", "4"} {
		empty, _ = mustSend(t, empty, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		assertFrameFits(t, empty.View(), 90, 26)
	}

	dirtySess := []model.Session{
		{
			ID:           "dirty",
			Agent:        model.AgentClaude,
			RepoName:     "日本語リポジトリ\x1b[31mFAKE\x1b[0m🚀",
			GitBranch:    "feat/emoji-🧪-branch\nline2",
			PrimaryModel: "claude-sonnet-4-5",
			CostUSD:      2.0,
		},
	}
	dirtySum := model.ScanSummary{
		Days:         7,
		SessionCount: 1,
		TotalCostUSD: 2.0,
		Repos: []model.RepoSummary{
			{RepoName: dirtySess[0].RepoName, Sessions: 1, CostUSD: 2.0, TopAgent: model.AgentClaude},
		},
		Branches: []model.BranchSummary{
			{RepoName: dirtySess[0].RepoName, Branch: dirtySess[0].GitBranch, Sessions: 1, CostUSD: 2.0, TopAgent: model.AgentClaude},
		},
	}

	dm := newModel(dirtySum, dirtySess, false, false)
	dm, _ = mustSend(t, dm, tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, k := range []string{"1", "2", "4"} {
		dm, _ = mustSend(t, dm, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		dv := dm.View()
		assertFrameFits(t, dv, 80, 24)
		if strings.Contains(dv, "\x1b[31mFAKE") {
			t.Fatalf("expected untrusted ANSI sequence to be sanitized")
		}
	}

	// Overview jumpBottom clamps to maxOverviewScroll so stepping up works immediately.
	dm, _ = mustSend(t, dm, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	dm, _ = mustSend(t, dm, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	if dm.scroll != dm.maxOverviewScroll() {
		t.Fatalf("overview scroll after G = %d, want %d", dm.scroll, dm.maxOverviewScroll())
	}

	// sortBranches breaks ties case-insensitively on repo name before branch.
	brs := []model.BranchSummary{
		{RepoName: "app", Branch: "z"},
		{RepoName: "App", Branch: "a"},
	}
	sortBranches(brs, sortByName)
	if brs[0].Branch != "a" || brs[1].Branch != "z" {
		t.Fatalf("unexpected branch sort order: %+v", brs)
	}
}
