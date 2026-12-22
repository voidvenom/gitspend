package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/report"
)

func (m uiModel) View() string {
	w := m.width
	if w <= 0 {
		w = 80
	}

	h := m.height
	if h <= 0 {
		h = 24
	}

	if w < minTermWidth || h < minTermHeight {
		return m.renderTooSmall(w, h)
	}

	var sections []string
	sections = append(sections, m.renderHeader(w))

	if m.filtering || m.filter != "" {
		sections = append(sections, m.renderFilterBar(w))
	}

	bodyH := m.bodyHeight()

	var body string
	if m.helpOpen {
		body = m.renderHelpOverlay(w, bodyH)
	} else {
		body = m.renderActiveTab(w, bodyH)
	}

	sections = append(sections, fitHeight(body, bodyH))
	sections = append(sections, m.renderFooter(w))

	return strings.Join(sections, "\n")
}

func (m uiModel) renderTooSmall(w, h int) string {
	t := m.theme
	msg := strings.Join([]string{
		t.high.Render("Terminal too small"),
		fmt.Sprintf("Need >= %dx%d, got %dx%d", minTermWidth, minTermHeight, w, h),
		t.muted.Render("Resize window or press q to quit"),
	}, "\n")

	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, msg)
}

func (m uiModel) renderHeader(w int) string {
	t := m.theme

	badgeText := "gitspend"
	if t.noColor {
		badgeText = "[gitspend]"
	}

	badge := t.brandBadge.Render(badgeText)
	tabs := m.renderTabStrip(w)

	left := badge + " " + tabs
	right := ""

	winLbl := "all"
	if m.summary.Days > 0 {
		winLbl = fmt.Sprintf("%dd", m.summary.Days)
	}

	meta := fmt.Sprintf("%s%s%s%s%ds",
		winLbl, t.sepDot(), report.FormatUSD(m.summary.TotalCostUSD), t.sepDot(), m.summary.SessionCount)
	rightRendered := t.headerMeta.Render(meta)

	if lipgloss.Width(left)+2+lipgloss.Width(rightRendered) <= w {
		gap := w - lipgloss.Width(left) - lipgloss.Width(rightRendered)
		right = strings.Repeat(" ", gap) + rightRendered
	}

	line := left + right
	if lipgloss.Width(line) > w {
		line = truncWidth(stripANSIForWidthSafety(line, t.ascii), w, t.ascii)
	}

	return line + "\n" + t.hRule(w)
}

func (m uiModel) renderTabStrip(w int) string {
	t := m.theme

	labels := []string{"1 Overview", "2 Repos & Branches", "3 Waste & Loops", "4 Sessions"}
	if w < 96 {
		labels = []string{"1 Overview", "2 Repos", "3 Waste", "4 Sessions"}
	}

	if w < 72 {
		labels = []string{"1 Ov", "2 Repo", "3 Waste", "4 Sess"}
	}

	parts := make([]string, len(labels))
	for i, lbl := range labels {
		if tabID(i) == m.active {
			if t.noColor {
				parts[i] = t.activeTab.Render("[" + lbl + "]")
			} else {
				parts[i] = t.activeTab.Render(lbl)
			}
		} else {
			parts[i] = t.idleTab.Render(lbl)
		}
	}

	sep := " "
	if w < 72 {
		sep = ""
	}

	return strings.Join(parts, sep)
}

func (m uiModel) renderFilterBar(w int) string {
	t := m.theme
	cursor := ""
	hint := "Enter apply · Esc clear"
	mode := "Filter:"

	if m.filtering {
		cursor = "_"
		mode = "Filter (typing):"
	} else {
		hint = "/ edit · Esc clear"
	}

	if t.ascii {
		hint = strings.ReplaceAll(hint, "·", "|")
	}

	countStr := ""
	if m.active != tabOverview {
		countStr = fmt.Sprintf(" (%d/%d)", m.currentListLen(), m.totalListLen())
	}

	qMax := max(8, w-lipgloss.Width(mode)-lipgloss.Width(countStr)-lipgloss.Width(hint)-8)
	qShown := truncWidth(m.filter, qMax, t.ascii) + cursor

	left := t.filterBar.Render(fmt.Sprintf("%s %q%s", mode, qShown, countStr))
	right := t.muted.Render(hint)

	if lipgloss.Width(left)+2+lipgloss.Width(right) <= w {
		gap := w - lipgloss.Width(left) - lipgloss.Width(right)
		return left + strings.Repeat(" ", gap) + right
	}

	return left
}

func (m uiModel) totalListLen() int {
	switch m.active {
	case tabOverview:
		return 0
	case tabRepos:
		return len(m.summary.Branches)
	case tabWaste:
		return len(m.summary.TopWasteSessions)
	case tabSessions:
		return len(m.sessions)
	default:
		return 0
	}
}

func (m uiModel) renderActiveTab(w, bodyH int) string {
	switch m.active {
	case tabOverview:
		return m.renderOverview(w, bodyH)
	case tabRepos:
		return m.renderRepos(w, bodyH)
	case tabWaste:
		return m.renderWaste(w, bodyH)
	case tabSessions:
		return m.renderSessions(w, bodyH)
	default:
		return ""
	}
}

func (m uiModel) maxOverviewScroll() int {
	w := m.width
	if w <= 0 {
		w = 80
	}

	h := m.height
	if h <= 0 {
		h = 24
	}

	if w < minTermWidth || h < minTermHeight {
		return 0
	}

	lines := strings.Count(m.overviewContent(w), "\n") + 1
	return max(lines-m.bodyHeight(), 0)
}

func (m uiModel) renderOverview(w, bodyH int) string {
	return sliceLines(m.overviewContent(w), m.scroll, bodyH)
}

func (m uiModel) overviewContent(w int) string {
	t := m.theme
	s := m.summary
	loc := s.TotalLinesAdded + s.TotalLinesRemoved

	var blocks []string
	blocks = append(blocks, m.renderOverviewKPIs(w, s, loc))
	blocks = append(blocks, "")

	if w >= 124 {
		leftW := (w * 56) / 100
		rightW := w - leftW - 2
		leftCol := m.renderAgentBreakdown(leftW)
		rightCol := m.renderDailyPanel(rightW)
		blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top, padBlockWidth(leftCol, leftW), "  ", rightCol))
	} else {
		blocks = append(blocks, m.renderAgentBreakdown(w))
		if len(s.Daily) > 0 {
			blocks = append(blocks, "")
			blocks = append(blocks, m.renderDailyCompact(w))
		}
	}

	blocks = append(blocks, "")
	blocks = append(blocks, m.renderTopRepos(w))

	if len(s.TopWasteSessions) > 0 {
		blocks = append(blocks, "")
		blocks = append(blocks, m.renderOverviewWasteTeaser(w))
	}

	if len(s.Warnings) > 0 {
		blocks = append(blocks, "")
		blocks = append(blocks, t.warn.Render("! "+truncWidth(s.Warnings[0], max(10, w-4), t.ascii)))
	}

	return strings.Join(blocks, "\n")
}

func (m uiModel) renderOverviewKPIs(w int, s model.ScanSummary, loc int) string {
	t := m.theme
	highCount := countHighSeveritySessions(s.TopWasteSessions)

	if w < standardBreakpoint {
		row1 := fmt.Sprintf("Spend %s   Waste %s (%.1f%%)   Sess %d",
			t.good.Render(report.FormatUSD(s.TotalCostUSD)),
			t.warn.Render(report.FormatUSD(s.EstimatedWasteUSD)),
			s.WasteRatio*100,
			s.SessionCount,
		)
		row2 := fmt.Sprintf("Cache %s   $/100LOC %s   Flagged %s",
			t.accent.Render(fmt.Sprintf("%.1f%%", s.CacheHitRatio*100)),
			t.accent.Render(report.FormatCostPer100LOC(s.CostPer100LOC, loc)),
			formatFlaggedCount(t, len(s.TopWasteSessions), highCount),
		)

		return row1 + "\n" + row2
	}

	// 5 single-border cards side by side; each card width includes 2-cell border.
	gapCount := 4
	cardTotalW := max((w-gapCount)/5, 15)

	innerW := cardTotalW - 2 // v1 lipgloss excludes border from Width()
	textW := innerW - 2      // Padding(0, 1) takes 2 cells

	flagSub := fmt.Sprintf("%d high sev", highCount)
	if len(s.TopWasteSessions) == 0 {
		flagSub = "clean run"
	}

	wasteStyle := t.warn
	if s.WasteRatio >= 0.30 {
		wasteStyle = t.high
	}

	flagStyle := t.good
	if len(s.TopWasteSessions) > 0 {
		flagStyle = t.warn
	}

	if highCount > 0 {
		flagStyle = t.high
	}

	sessSub := fmt.Sprintf("%d sessions", s.SessionCount)
	if textW < 12 {
		sessSub = fmt.Sprintf("%d sess", s.SessionCount)
	}

	wasteSub := fmt.Sprintf("%.1f%% of spend", s.WasteRatio*100)
	if textW < 14 {
		wasteSub = fmt.Sprintf("%.1f%% spend", s.WasteRatio*100)
	}

	items := []struct {
		lbl string
		val string
		sub string
		st  lipgloss.Style
	}{
		{"TOTAL SPEND", report.FormatUSD(s.TotalCostUSD), sessSub, t.good},
		{"EST. WASTE", report.FormatUSD(s.EstimatedWasteUSD), wasteSub, wasteStyle},
		{"CACHE HIT", fmt.Sprintf("%.1f%%", s.CacheHitRatio*100), report.FormatTokens(s.TotalTokens.CacheRead) + " read", t.accent},
		{"$/100 LOC", report.FormatCostPer100LOC(s.CostPer100LOC, loc), report.FormatLOC(s.TotalLinesAdded, s.TotalLinesRemoved), t.accent},
		{"WASTE LOOPS", strconv.Itoa(len(s.TopWasteSessions)), flagSub, flagStyle},
	}

	cards := make([]string, len(items))
	box := t.cardBox.Width(innerW)

	for i, it := range items {
		l1 := t.muted.Render(truncWidth(it.lbl, textW, t.ascii))
		l2 := it.st.Render(truncWidth(it.val, textW, t.ascii))
		l3 := t.subtle.Render(truncWidth(it.sub, textW, t.ascii))
		cards[i] = box.Render(l1 + "\n" + l2 + "\n" + l3)
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, cards[0], " ", cards[1], " ", cards[2], " ", cards[3], " ", cards[4])
}

func formatFlaggedCount(t theme, flagged, high int) string {
	txt := fmt.Sprintf("%d (%d high)", flagged, high)
	if high > 0 {
		return t.high.Render(txt)
	}

	if flagged > 0 {
		return t.warn.Render(txt)
	}

	return t.good.Render("0")
}

func countHighSeveritySessions(sessions []model.Session) int {
	n := 0
	for _, s := range sessions {
		if topSeverity(s) == sevHigh {
			n++
		}
	}

	return n
}

func (m uiModel) renderAgentBreakdown(w int) string {
	t := m.theme
	s := m.summary

	var lines []string
	lines = append(lines, t.sectionHead.Render("Agent Spend & Share"))

	showBar := w >= 66
	showTokens := w >= 86
	barW := 10
	if w >= 100 {
		barW = 14
	}

	var hdr []string
	hdr = append(hdr, padRight("AGENT", 10))
	hdr = append(hdr, padLeft("SESS", 5))
	hdr = append(hdr, padLeft("SPEND", 9))
	if showBar {
		hdr = append(hdr, padRight("SHARE", barW+5))
	}

	hdr = append(hdr, padLeft("WASTE", 9))
	if showTokens {
		hdr = append(hdr, padLeft("TOKENS", 8))
	}

	lines = append(lines, t.tableHeader.Render(strings.Join(hdr, " ")))

	totalSpend := s.TotalCostUSD
	if totalSpend <= 0 {
		for _, ag := range s.Agents {
			totalSpend += ag.CostUSD
		}
	}

	shown := 0
	for _, ag := range s.Agents {
		if !m.matchesFilter(string(ag.Agent)) {
			continue
		}

		shown++
		share := 0.0
		if totalSpend > 0 {
			share = ag.CostUSD / totalSpend
		}

		var cols []string
		cols = append(cols, t.agentTag(ag.Agent, 10))
		cols = append(cols, padLeft(strconv.Itoa(ag.Sessions), 5))
		cols = append(cols, padLeft(report.FormatUSD(ag.CostUSD), 9))
		if showBar {
			pct := fmt.Sprintf("%3.0f%%", share*100)
			cols = append(cols, t.proportionBar(share, barW, false)+" "+t.muted.Render(pct))
		}

		wTxt := padLeft(report.FormatUSD(ag.EstimatedWasteUSD), 9)
		if ag.EstimatedWasteUSD > 0 {
			wTxt = t.warn.Render(wTxt)
		}

		cols = append(cols, wTxt)
		if showTokens {
			cols = append(cols, padLeft(report.FormatTokens(ag.Tokens.Total()), 8))
		}

		lines = append(lines, strings.Join(cols, " "))
	}

	if shown == 0 {
		lines = append(lines, t.muted.Render("No agents match filter."))
	}

	return strings.Join(lines, "\n")
}

func (m uiModel) renderDailyPanel(w int) string {
	t := m.theme
	daily := m.summary.Daily

	var lines []string
	lines = append(lines, t.sectionHead.Render("Daily Spend & Waste"))

	if len(daily) == 0 {
		lines = append(lines, t.muted.Render("No daily activity in this window."))
		return strings.Join(lines, "\n")
	}

	vals := make([]float64, len(daily))
	maxCost := 0.0
	peakDate := ""

	for i, d := range daily {
		vals[i] = d.CostUSD
		if d.CostUSD > maxCost {
			maxCost = d.CostUSD
			peakDate = d.Date
		}
	}

	spark := t.sparkline(vals, min(20, max(6, w-26)))
	lines = append(lines, fmt.Sprintf("%s  %s", spark, t.muted.Render(fmt.Sprintf("peak %s (%s)", report.FormatUSD(maxCost), shortDate(peakDate)))))

	start := 0
	if len(daily) > 6 {
		start = len(daily) - 6
	}

	barW := min(max(8, w-34), 18)

	for _, d := range daily[start:] {
		ratio := 0.0
		if maxCost > 0 {
			ratio = d.CostUSD / maxCost
		}

		isWasteHeavy := d.CostUSD > 0 && (d.EstimatedWasteUSD/d.CostUSD) >= 0.30
		bar := t.proportionBar(ratio, barW, isWasteHeavy)
		wasteNote := ""
		if d.EstimatedWasteUSD > 0 {
			wasteNote = t.warn.Render(fmt.Sprintf(" (!%s)", report.FormatUSD(d.EstimatedWasteUSD)))
		}

		row := fmt.Sprintf("%s %s %s%s",
			t.muted.Render(padRight(shortDate(d.Date), 5)),
			bar,
			padLeft(report.FormatUSD(d.CostUSD), 8),
			wasteNote,
		)
		lines = append(lines, row)
	}

	return strings.Join(lines, "\n")
}

func (m uiModel) renderDailyCompact(w int) string {
	t := m.theme
	daily := m.summary.Daily

	vals := make([]float64, len(daily))
	maxCost := 0.0
	peakDate := ""

	for i, d := range daily {
		vals[i] = d.CostUSD
		if d.CostUSD > maxCost {
			maxCost = d.CostUSD
			peakDate = d.Date
		}
	}

	spark := t.sparkline(vals, max(8, min(30, w-38)))

	return fmt.Sprintf("%s %s  %s",
		t.sectionHead.Render("Daily Trend:"),
		spark,
		t.muted.Render(fmt.Sprintf("peak %s (%s, %d active days)", report.FormatUSD(maxCost), shortDate(peakDate), len(daily))),
	)
}

func (m uiModel) renderTopRepos(w int) string {
	t := m.theme
	s := m.summary

	var lines []string
	lines = append(lines, t.sectionHead.Render("Top Repositories"))

	showBar := w >= 88
	showLOC := w >= 80
	showAgent := w >= 112
	barW := 10
	if w >= 120 {
		barW = 14
	}

	repoW := 22
	if w < standardBreakpoint {
		repoW = max(14, w-38)
	} else if w >= wideBreakpoint {
		repoW = 28
	}

	var hdr []string
	hdr = append(hdr, padRight("REPO", repoW))
	hdr = append(hdr, padLeft("SESS", 5))
	hdr = append(hdr, padLeft("SPEND", 9))
	if showBar {
		hdr = append(hdr, padRight("SHARE", barW+5))
	}

	hdr = append(hdr, padLeft("WASTE", 9))
	if showLOC {
		hdr = append(hdr, padLeft("LINES +/-", 13))
	}

	hdr = append(hdr, padLeft("$/100LOC", 9))
	if showAgent {
		hdr = append(hdr, padRight("TOP AGENT", 10))
	}

	lines = append(lines, t.tableHeader.Render(strings.Join(hdr, " ")))

	totalSpend := s.TotalCostUSD
	if totalSpend <= 0 && len(s.Repos) > 0 {
		totalSpend = s.Repos[0].CostUSD
	}

	shown := 0
	for _, r := range s.Repos {
		if !m.matchesFilter(r.RepoName, string(r.TopAgent)) {
			continue
		}

		shown++
		if shown > 8 {
			break
		}

		share := 0.0
		if totalSpend > 0 {
			share = r.CostUSD / totalSpend
		}

		rloc := r.LinesAdded + r.LinesRemoved

		var cols []string
		cols = append(cols, padRight(truncWidth(r.RepoName, repoW, t.ascii), repoW))
		cols = append(cols, padLeft(strconv.Itoa(r.Sessions), 5))
		cols = append(cols, padLeft(report.FormatUSD(r.CostUSD), 9))
		if showBar {
			pct := fmt.Sprintf("%3.0f%%", share*100)
			cols = append(cols, t.proportionBar(share, barW, false)+" "+t.muted.Render(pct))
		}

		wStr := padLeft(report.FormatUSD(r.EstimatedWasteUSD), 9)
		if r.EstimatedWasteUSD > 0 {
			wStr = t.warn.Render(wStr)
		}

		cols = append(cols, wStr)
		if showLOC {
			cols = append(cols, padLeft(report.FormatLOC(r.LinesAdded, r.LinesRemoved), 13))
		}

		cols = append(cols, padLeft(report.FormatCostPer100LOC(r.CostPer100LOC, rloc), 9))
		if showAgent {
			cols = append(cols, t.agentTag(r.TopAgent, 10))
		}

		lines = append(lines, strings.Join(cols, " "))
	}

	if shown == 0 {
		lines = append(lines, t.muted.Render("No repositories in this window."))
	}

	return strings.Join(lines, "\n")
}

func (m uiModel) renderOverviewWasteTeaser(w int) string {
	t := m.theme
	top := m.summary.TopWasteSessions[0]
	sev := topSeverity(top)
	sigTitle := ""
	if len(top.WasteSignals) > 0 {
		sigTitle = top.WasteSignals[0].Title
	}

	head := fmt.Sprintf("%s %s %s  Spend %s  Waste %s  %s",
		t.sectionHead.Render("Top Waste Alert:"),
		t.severityBadge(sev),
		truncWidth(top.RepoName, 22, t.ascii),
		report.FormatUSD(top.CostUSD),
		t.warn.Render(report.FormatUSD(top.EstimatedWasteUSD)),
		t.muted.Render(truncWidth(sigTitle, max(12, w-68), t.ascii)),
	)

	hint := t.muted.Render("Press 3 to inspect all runaway loops and tips")

	return truncLine(head, w, t.ascii) + "\n" + hint
}

func (m uiModel) renderRepos(w, bodyH int) string {
	t := m.theme
	branches := m.filteredBranches()

	subBar := fmt.Sprintf("%s  %s  %s",
		t.sectionHead.Render("Repositories & Branches"),
		t.muted.Render(fmt.Sprintf("%d/%d", len(branches), len(m.summary.Branches))),
		t.muted.Render("Sort [s]: "+sortLabel(m.repoSort, t.ascii)),
	)

	if len(branches) == 0 {
		empty := "No attributed branches found."
		if m.filter != "" {
			empty = fmt.Sprintf("No branches match filter %q. Press Esc to clear.", m.filter)
		}

		return subBar + "\n\n" + t.muted.Render(empty)
	}

	if m.isWideSplit() {
		leftW := (w * 56) / 100
		rightW := w - leftW - 2
		listView := m.renderBranchTable(branches, leftW, bodyH, subBar)
		sel := branches[clampIdx(m.cursor, len(branches))]
		detail := m.renderBranchInspector(sel, rightW, bodyH)

		return lipgloss.JoinHorizontal(lipgloss.Top, padBlockWidth(listView, leftW), "  ", detail)
	}

	if m.isBottomSplit() {
		topH := max(6, bodyH/2)
		botH := bodyH - topH - 1
		listView := m.renderBranchTable(branches, w, topH, subBar)
		sel := branches[clampIdx(m.cursor, len(branches))]
		detail := m.renderBranchInspector(sel, w, botH)

		return listView + "\n" + t.hRule(w) + "\n" + detail
	}

	if m.isFullScreenDetail() {
		sel := branches[clampIdx(m.cursor, len(branches))]
		return m.renderBranchInspector(sel, w, bodyH)
	}

	return m.renderBranchTable(branches, w, bodyH, subBar)
}

func (m uiModel) renderBranchTable(branches []model.BranchSummary, w, maxH int, subBar string) string {
	t := m.theme

	showBar := w >= 104
	showLOC := w >= 86
	showAgent := w >= 78
	barW := 10

	fixed := 2 + 5 + 9 + 9 + 9 + 6 // cursor + sess + spend + waste + $/100loc + spaces
	if showBar {
		fixed += barW + 6
	}

	if showLOC {
		fixed += 14
	}

	if showAgent {
		fixed += 10
	}

	rem := max(20, w-fixed)
	repoW := max(10, (rem*44)/100)
	branchW := max(10, rem-repoW)

	var hdr []string
	hdr = append(hdr, " "+padRight("REPO", repoW))
	hdr = append(hdr, padRight("BRANCH", branchW))
	hdr = append(hdr, padLeft("SESS", 5))
	hdr = append(hdr, padLeft("SPEND", 9))
	if showBar {
		hdr = append(hdr, padRight("SHARE", barW+5))
	}

	hdr = append(hdr, padLeft("WASTE", 9))
	if showLOC {
		hdr = append(hdr, padLeft("LINES +/-", 13))
	}

	hdr = append(hdr, padLeft("$/100LOC", 9))
	if showAgent {
		hdr = append(hdr, padRight("AGENT", 9))
	}

	totalSpend := m.summary.TotalCostUSD
	if totalSpend <= 0 {
		totalSpend = 1
	}

	visRows := max(1, maxH-3)
	start, end := visibleWindow(m.scroll, visRows, len(branches))

	lines := make([]string, 0, visRows+3)
	lines = append(lines, truncLine(subBar, w, t.ascii))
	lines = append(lines, t.tableHeader.Render(strings.Join(hdr, " ")))
	lines = append(lines, t.hRule(w))

	for idx := start; idx < end; idx++ {
		br := branches[idx]
		selected := idx == m.cursor
		loc := br.LinesAdded + br.LinesRemoved

		var cols []string
		cols = append(cols, t.cursorMark(selected)+padRight(truncWidth(br.RepoName, repoW, t.ascii), repoW))
		cols = append(cols, padRight(truncWidth(br.Branch, branchW, t.ascii), branchW))
		cols = append(cols, padLeft(strconv.Itoa(br.Sessions), 5))
		cols = append(cols, padLeft(report.FormatUSD(br.CostUSD), 9))
		if showBar {
			share := br.CostUSD / totalSpend
			pct := fmt.Sprintf("%3.0f%%", share*100)
			cols = append(cols, t.proportionBar(share, barW, false)+" "+t.muted.Render(pct))
		}

		wCol := padLeft(report.FormatUSD(br.EstimatedWasteUSD), 9)
		if !selected && br.EstimatedWasteUSD > 0 {
			wCol = t.warn.Render(wCol)
		}

		cols = append(cols, wCol)
		if showLOC {
			cols = append(cols, padLeft(report.FormatLOC(br.LinesAdded, br.LinesRemoved), 13))
		}

		cols = append(cols, padLeft(report.FormatCostPer100LOC(br.CostPer100LOC, loc), 9))
		if showAgent {
			if selected {
				cols = append(cols, padRight(truncWidth(string(br.TopAgent), 9, t.ascii), 9))
			} else {
				cols = append(cols, t.agentTag(br.TopAgent, 9))
			}
		}

		row := strings.Join(cols, " ")
		if selected {
			row = t.rowSelected.Render(padRight(truncLine(row, w, t.ascii), w))
		}

		lines = append(lines, row)
	}

	return strings.Join(lines, "\n")
}

func (m uiModel) renderBranchInspector(br model.BranchSummary, w, maxH int) string {
	t := m.theme
	innerW := max(20, w-2)
	textW := max(16, innerW-2)

	loc := br.LinesAdded + br.LinesRemoved
	wastePct := 0.0
	if br.CostUSD > 0 {
		wastePct = (br.EstimatedWasteUSD / br.CostUSD) * 100
	}

	var lines []string
	lines = append(lines, t.accent.Render(truncWidth(br.RepoName+" / "+br.Branch, textW, t.ascii)))
	lines = append(lines, t.muted.Render(fmt.Sprintf("Top Agent: %s  Commits: %d  Sessions: %d",
		br.TopAgent, br.Commits, br.Sessions)))
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("Spend: %s   Waste: %s (%.1f%%)",
		t.good.Render(report.FormatUSD(br.CostUSD)),
		t.warn.Render(report.FormatUSD(br.EstimatedWasteUSD)),
		wastePct,
	))
	lines = append(lines, fmt.Sprintf("Diff:  %s   $/100LOC: %s",
		report.FormatLOC(br.LinesAdded, br.LinesRemoved),
		report.FormatCostPer100LOC(br.CostPer100LOC, loc),
	))

	if !br.LastActive.IsZero() {
		lines = append(lines, t.muted.Render("Last active: "+br.LastActive.Local().Format("2006-01-02 15:04")))
	}

	lines = append(lines, "")
	lines = append(lines, t.sectionHead.Render("Recent Sessions on Branch"))

	matched := 0
	for _, s := range m.sessions {
		if !strings.EqualFold(s.RepoName, br.RepoName) && (br.RepoName != "unattributed" || s.RepoName != "") {
			continue
		}

		bName := s.GitBranch
		if bName == "" {
			bName = "(unknown)"
		}

		if bName != br.Branch {
			continue
		}

		matched++
		if matched > 8 {
			break
		}

		dt := "-"
		if !s.EndTime.IsZero() {
			dt = s.EndTime.Local().Format("01-02 15:04")
		}

		row := fmt.Sprintf("%s %-8s %8s  !%s  %s",
			dt,
			truncWidth(string(s.Agent), 8, t.ascii),
			report.FormatUSD(s.CostUSD),
			report.FormatUSD(s.EstimatedWasteUSD),
			truncWidth(s.PrimaryModel, max(10, textW-44), t.ascii),
		)
		lines = append(lines, truncWidth(row, textW, t.ascii))
	}

	if matched == 0 {
		lines = append(lines, t.muted.Render("No individual session rows attached."))
	}

	body := sliceLines(strings.Join(lines, "\n"), m.detailScroll, max(3, maxH-2))

	return t.detailBox.Width(innerW).Render(body)
}

func (m uiModel) renderWaste(w, bodyH int) string {
	t := m.theme
	wasteSess := m.filteredWasteSessions()

	subBar := fmt.Sprintf("%s  %s  %s",
		t.sectionHead.Render("Runaway Loops & Waste"),
		t.muted.Render(fmt.Sprintf("%d/%d flagged", len(wasteSess), len(m.summary.TopWasteSessions))),
		t.muted.Render("Sort [s]: "+sortLabel(m.wasteSort, t.ascii)),
	)

	if len(wasteSess) == 0 {
		msg := t.good.Render("✓ No runaway loops or waste signals triggered in this time window.")
		if m.filter != "" {
			msg = t.muted.Render(fmt.Sprintf("No waste sessions match filter %q. Press Esc to clear.", m.filter))
		}

		return subBar + "\n\n" + msg
	}

	if m.isWideSplit() {
		leftW := (w * 54) / 100
		rightW := w - leftW - 2
		listView := m.renderWasteTable(wasteSess, leftW, bodyH, subBar)
		sel := wasteSess[clampIdx(m.cursor, len(wasteSess))]
		detail := m.renderSessionInspector(sel, rightW, bodyH)

		return lipgloss.JoinHorizontal(lipgloss.Top, padBlockWidth(listView, leftW), "  ", detail)
	}

	if m.isBottomSplit() {
		topH := max(6, bodyH/2)
		botH := bodyH - topH - 1
		listView := m.renderWasteTable(wasteSess, w, topH, subBar)
		sel := wasteSess[clampIdx(m.cursor, len(wasteSess))]
		detail := m.renderSessionInspector(sel, w, botH)

		return listView + "\n" + t.hRule(w) + "\n" + detail
	}

	if m.isFullScreenDetail() {
		sel := wasteSess[clampIdx(m.cursor, len(wasteSess))]
		return m.renderSessionInspector(sel, w, bodyH)
	}

	return m.renderWasteTable(wasteSess, w, bodyH, subBar)
}

func (m uiModel) renderWasteTable(sessions []model.Session, w, maxH int, subBar string) string {
	t := m.theme

	showBranch := w >= 88
	showBar := w >= 112
	barW := 8

	fixed := 2 + 6 + 9 + 9 + 9 + 6 // cursor + sev + agent + spend + waste + spaces
	if showBar {
		fixed += barW + 1
	}

	rem := max(18, w-fixed)
	repoW := max(10, (rem*28)/100)
	branchW := 0
	if showBranch {
		branchW = max(10, (rem*26)/100)
	}

	sigW := max(10, rem-repoW-branchW)

	var hdr []string
	hdr = append(hdr, " "+padRight("SEV", 6))
	hdr = append(hdr, padRight("REPO", repoW))
	if showBranch {
		hdr = append(hdr, padRight("BRANCH", branchW))
	}

	hdr = append(hdr, padRight("AGENT", 8))
	hdr = append(hdr, padLeft("SPEND", 8))
	hdr = append(hdr, padLeft("WASTE", 8))
	if showBar {
		hdr = append(hdr, padRight("RATIO", barW))
	}

	hdr = append(hdr, padRight("TOP SIGNAL", sigW))

	visRows := max(1, maxH-3)
	start, end := visibleWindow(m.scroll, visRows, len(sessions))

	lines := make([]string, 0, visRows+3)
	lines = append(lines, truncLine(subBar, w, t.ascii))
	lines = append(lines, t.tableHeader.Render(strings.Join(hdr, " ")))
	lines = append(lines, t.hRule(w))

	for idx := start; idx < end; idx++ {
		s := sessions[idx]
		selected := idx == m.cursor
		sev := topSeverity(s)
		sigTitle := "-"
		if len(s.WasteSignals) > 0 {
			sigTitle = s.WasteSignals[0].Title
			if len(s.WasteSignals) > 1 {
				sigTitle = fmt.Sprintf("%s (+%d)", sigTitle, len(s.WasteSignals)-1)
			}
		}

		sevCell := t.severityBadge(sev)
		if selected {
			sevCell = fmt.Sprintf("[%-4s]", shortSevLabel(sev))
		}

		var cols []string
		cols = append(cols, t.cursorMark(selected)+sevCell)
		cols = append(cols, padRight(truncWidth(s.RepoName, repoW, t.ascii), repoW))
		if showBranch {
			cols = append(cols, padRight(truncWidth(s.GitBranch, branchW, t.ascii), branchW))
		}

		if selected {
			cols = append(cols, padRight(truncWidth(string(s.Agent), 8, t.ascii), 8))
		} else {
			cols = append(cols, t.agentTag(s.Agent, 8))
		}

		cols = append(cols, padLeft(report.FormatUSD(s.CostUSD), 8))

		wStr := padLeft(report.FormatUSD(s.EstimatedWasteUSD), 8)
		if !selected {
			wStr = t.warn.Render(wStr)
		}

		cols = append(cols, wStr)
		if showBar {
			ratio := 0.0
			if s.CostUSD > 0 {
				ratio = s.EstimatedWasteUSD / s.CostUSD
			}

			if selected {
				cols = append(cols, padRight(fmt.Sprintf("%3.0f%%", ratio*100), barW))
			} else {
				cols = append(cols, t.proportionBar(ratio, barW, true))
			}
		}

		cols = append(cols, padRight(truncWidth(sigTitle, sigW, t.ascii), sigW))

		row := strings.Join(cols, " ")
		if selected {
			row = t.rowSelected.Render(padRight(truncLine(row, w, t.ascii), w))
		}

		lines = append(lines, row)
	}

	return strings.Join(lines, "\n")
}

func shortSevLabel(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case sevHigh:
		return "HIGH"
	case sevMedium:
		return "MED"
	default:
		return "LOW"
	}
}

func (m uiModel) renderSessions(w, bodyH int) string {
	t := m.theme
	sessions := m.filteredSessions()

	subBar := fmt.Sprintf("%s  %s  %s",
		t.sectionHead.Render("Sessions"),
		t.muted.Render(fmt.Sprintf("%d/%d", len(sessions), len(m.sessions))),
		t.muted.Render("Sort [s]: "+sortLabel(m.sessSort, t.ascii)),
	)

	if len(sessions) == 0 {
		msg := "No sessions found in this window."
		if m.filter != "" {
			msg = fmt.Sprintf("No sessions match filter %q. Press Esc to clear.", m.filter)
		}

		return subBar + "\n\n" + t.muted.Render(msg)
	}

	if m.isWideSplit() {
		leftW := (w * 54) / 100
		rightW := w - leftW - 2
		listView := m.renderSessionsTable(sessions, leftW, bodyH, subBar)
		sel := sessions[clampIdx(m.cursor, len(sessions))]
		detail := m.renderSessionInspector(sel, rightW, bodyH)

		return lipgloss.JoinHorizontal(lipgloss.Top, padBlockWidth(listView, leftW), "  ", detail)
	}

	if m.isBottomSplit() {
		topH := max(6, bodyH/2)
		botH := bodyH - topH - 1
		listView := m.renderSessionsTable(sessions, w, topH, subBar)
		sel := sessions[clampIdx(m.cursor, len(sessions))]
		detail := m.renderSessionInspector(sel, w, botH)

		return listView + "\n" + t.hRule(w) + "\n" + detail
	}

	if m.isFullScreenDetail() {
		sel := sessions[clampIdx(m.cursor, len(sessions))]
		return m.renderSessionInspector(sel, w, bodyH)
	}

	return m.renderSessionsTable(sessions, w, bodyH, subBar)
}

type sessionColsCfg struct {
	repoW      int
	branchW    int
	modelW     int
	showBranch bool
	showModel  bool
	showTokens bool
	showLOC    bool
	showStatus bool
}

func computeSessionCols(w int) sessionColsCfg {
	cfg := sessionColsCfg{
		showBranch: w >= 78,
		showModel:  w >= 96,
		showTokens: w >= 88,
		showLOC:    w >= 114,
		showStatus: w >= 124,
	}

	fixed := 2 + 11 + 8 + 8 + 8 + 6 // cursor + date + agent + spend + waste + spaces
	if cfg.showTokens {
		fixed += 8
	}

	if cfg.showLOC {
		fixed += 12
	}

	if cfg.showStatus {
		fixed += 7
	}

	rem := max(14, w-fixed)
	cfg.repoW = rem

	switch {
	case cfg.showBranch && cfg.showModel:
		cfg.repoW = max(10, (rem*30)/100)
		cfg.branchW = max(10, (rem*32)/100)
		cfg.modelW = max(10, rem-cfg.repoW-cfg.branchW)
	case cfg.showBranch:
		cfg.repoW = max(10, (rem*48)/100)
		cfg.branchW = max(10, rem-cfg.repoW)
	}

	return cfg
}

func (m uiModel) renderSessionsTable(sessions []model.Session, w, maxH int, subBar string) string {
	t := m.theme
	cfg := computeSessionCols(w)

	var hdr []string
	hdr = append(hdr, " "+padRight("DATE", 11))
	hdr = append(hdr, padRight("AGENT", 8))
	hdr = append(hdr, padRight("REPO", cfg.repoW))
	if cfg.showBranch {
		hdr = append(hdr, padRight("BRANCH", cfg.branchW))
	}

	if cfg.showModel {
		hdr = append(hdr, padRight("MODEL", cfg.modelW))
	}

	hdr = append(hdr, padLeft("SPEND", 8))
	hdr = append(hdr, padLeft("WASTE", 8))
	if cfg.showLOC {
		hdr = append(hdr, padLeft("LINES", 11))
	}

	if cfg.showTokens {
		hdr = append(hdr, padLeft("TOKENS", 7))
	}

	if cfg.showStatus {
		hdr = append(hdr, padRight("STATE", 6))
	}

	visRows := max(1, maxH-3)
	start, end := visibleWindow(m.scroll, visRows, len(sessions))

	lines := make([]string, 0, visRows+3)
	lines = append(lines, truncLine(subBar, w, t.ascii))
	lines = append(lines, t.tableHeader.Render(strings.Join(hdr, " ")))
	lines = append(lines, t.hRule(w))

	for idx := start; idx < end; idx++ {
		lines = append(lines, m.renderSessionTableRow(sessions[idx], idx == m.cursor, w, cfg))
	}

	return strings.Join(lines, "\n")
}

func (m uiModel) renderSessionTableRow(s model.Session, selected bool, w int, cfg sessionColsCfg) string {
	t := m.theme

	dt := "-"
	if ref := sessionRefTime(s); !ref.IsZero() {
		dt = ref.Local().Format("01-02 15:04")
	}

	var cols []string
	cols = append(cols, t.cursorMark(selected)+padRight(dt, 11))
	if selected {
		cols = append(cols, padRight(truncWidth(string(s.Agent), 8, t.ascii), 8))
	} else {
		cols = append(cols, t.agentTag(s.Agent, 8))
	}

	cols = append(cols, padRight(truncWidth(s.RepoName, cfg.repoW, t.ascii), cfg.repoW))
	if cfg.showBranch {
		cols = append(cols, padRight(truncWidth(s.GitBranch, cfg.branchW, t.ascii), cfg.branchW))
	}

	if cfg.showModel {
		cols = append(cols, padRight(truncWidth(s.PrimaryModel, cfg.modelW, t.ascii), cfg.modelW))
	}

	cols = append(cols, padLeft(report.FormatUSD(s.CostUSD), 8))

	wStr := padLeft(report.FormatUSD(s.EstimatedWasteUSD), 8)
	if !selected && s.EstimatedWasteUSD > 0 {
		wStr = t.warn.Render(wStr)
	}

	cols = append(cols, wStr)
	if cfg.showLOC {
		cols = append(cols, padLeft(report.FormatLOC(s.LinesAdded, s.LinesRemoved), 11))
	}

	if cfg.showTokens {
		cols = append(cols, padLeft(report.FormatTokens(s.Tokens.Total()), 7))
	}

	if cfg.showStatus {
		cols = append(cols, formatSessionStatusCell(t, s, selected))
	}

	row := strings.Join(cols, " ")
	if selected {
		return t.rowSelected.Render(padRight(truncLine(row, w, t.ascii), w))
	}

	return row
}

func formatSessionStatusCell(t theme, s model.Session, selected bool) string {
	if len(s.WasteSignals) == 0 {
		if selected {
			return "OK    "
		}

		return t.good.Render("OK    ")
	}

	sev := topSeverity(s)
	if selected {
		return fmt.Sprintf("[%-4s]", shortSevLabel(sev))
	}

	return t.severityBadge(sev)
}

func (m uiModel) renderSessionInspector(s model.Session, w, maxH int) string {
	t := m.theme
	innerW := max(20, w-2)
	textW := max(16, innerW-2)

	var lines []string
	title := s.RepoName
	if s.GitBranch != "" {
		title += " / " + s.GitBranch
	}

	lines = append(lines, t.accent.Render(truncWidth(title, textW, t.ascii)))

	metaParts := []string{string(s.Agent)}
	if s.PrimaryModel != "" {
		metaParts = append(metaParts, s.PrimaryModel)
	}

	if ref := sessionRefTime(s); !ref.IsZero() {
		metaParts = append(metaParts, ref.Local().Format("2006-01-02 15:04"))
	}

	if s.DurationMs > 0 {
		metaParts = append(metaParts, formatDuration(s.DurationMs))
	}

	lines = append(lines, t.muted.Render(truncWidth(strings.Join(metaParts, " · "), textW, t.ascii)))

	if s.CWD != "" {
		lines = append(lines, t.subtle.Render("CWD: "+truncMiddle(s.CWD, max(10, textW-5), t.ascii)))
	}

	lines = append(lines, "")

	wastePct := 0.0
	if s.CostUSD > 0 {
		wastePct = (s.EstimatedWasteUSD / s.CostUSD) * 100
	}

	lines = append(lines, fmt.Sprintf("Spend: %s (%s)   Waste: %s (%.1f%%)",
		t.good.Render(report.FormatUSD(s.CostUSD)),
		truncWidth(s.CostSource, 10, t.ascii),
		t.warn.Render(report.FormatUSD(s.EstimatedWasteUSD)),
		wastePct,
	))

	lines = append(lines, fmt.Sprintf("Diff:  %s (%d files, %d commits)   Cache: %.1f%%",
		report.FormatLOC(s.LinesAdded, s.LinesRemoved),
		s.FilesChanged,
		s.Commits,
		s.Tokens.CacheHitRatio()*100,
	))

	lines = append(lines, fmt.Sprintf("Turns: %d   Errors: %d (streak %d)   Compactions: %d   Aborts: %d",
		s.TurnCount, s.ToolErrorCount, s.MaxErrorStreak, s.CompactionCount, s.AbortedCount,
	))

	lines = append(lines, fmt.Sprintf("Tokens: %s total (in %s / out %s / cacheR %s / cacheW %s)",
		report.FormatTokens(s.Tokens.Total()),
		report.FormatTokens(s.Tokens.Input),
		report.FormatTokens(s.Tokens.Output),
		report.FormatTokens(s.Tokens.CacheRead),
		report.FormatTokens(s.Tokens.CacheWrite),
	))

	lines = append(lines, "")
	lines = append(lines, t.sectionHead.Render("Waste Signals & Actionable Tips"))

	if len(s.WasteSignals) == 0 {
		lines = append(lines, t.good.Render("✓ Clean session — no waste signals triggered."))
	} else {
		for _, sig := range s.WasteSignals {
			hdr := fmt.Sprintf("%s %s (~%s)",
				t.severityBadge(sig.Severity),
				truncWidth(sig.Title, max(12, textW-20), t.ascii),
				report.FormatUSD(sig.EstimatedWasteUSD),
			)
			lines = append(lines, truncLine(hdr, textW, t.ascii))

			for _, dl := range wrapWords(sig.Detail, max(10, textW-2), t.ascii) {
				lines = append(lines, "  "+dl)
			}

			if sig.Tip != "" {
				for idx, tl := range wrapWords("Tip: "+sig.Tip, max(10, textW-2), t.ascii) {
					if idx == 0 {
						lines = append(lines, "  "+t.muted.Render(tl))
					} else {
						lines = append(lines, "  "+t.muted.Render("     "+tl))
					}
				}
			}
		}
	}

	if len(s.Models) > 0 {
		lines = append(lines, "")
		lines = append(lines, t.sectionHead.Render("Model Breakdown"))
		modelW := max(12, textW-24)
		for _, mb := range s.Models {
			row := fmt.Sprintf("%s %8s  %7s tok",
				padRight(truncWidth(mb.Model, modelW, t.ascii), modelW),
				report.FormatUSD(mb.CostUSD),
				report.FormatTokens(mb.Tokens.Total()),
			)
			lines = append(lines, truncWidth(row, textW, t.ascii))
		}
	}

	body := sliceLines(strings.Join(lines, "\n"), m.detailScroll, max(3, maxH-2))

	return t.detailBox.Width(innerW).Render(body)
}

func (m uiModel) renderHelpOverlay(w, bodyH int) string {
	t := m.theme

	modalW := min(72, w-4)
	if modalW < 40 {
		modalW = w - 2
	}

	innerW := modalW - 6 // border (2) + Padding(1, 2) (4)

	rows := [][2]string{
		{"1-4 / Tab / h,l", "Switch dashboard tabs"},
		{"j,k / ↑,↓", "Move cursor or scroll view"},
		{"PgUp,PgDn / g,G", "Page scroll / jump top-bottom"},
		{"Enter / d", "Toggle detail inspector panel"},
		{"[ / ] or p / n", "Prev / next item while inspecting"},
		{"s", "Cycle active table sort column"},
		{"/", "Live smart-case substring filter"},
		{"Esc", "Close help / detail / clear filter"},
		{"?", "Toggle this keyboard help"},
		{"q / Ctrl+C", "Quit gitspend TUI (Ctrl+Z suspend)"},
	}

	var lines []string
	lines = append(lines, t.sectionHead.Render("gitspend Keyboard Shortcuts"))
	lines = append(lines, "")

	keyColW := 18
	descW := max(14, innerW-keyColW-2)

	for _, r := range rows {
		line := t.accent.Render(padRight(r[0], keyColW)) + "  " + truncWidth(r[1], descW, t.ascii)
		lines = append(lines, line)
	}

	lines = append(lines, "")
	lines = append(lines, t.muted.Render(truncWidth("Env: NO_COLOR=1 (monochrome)  GITSPEND_ASCII=1 (ASCII borders)", innerW, t.ascii)))
	lines = append(lines, t.muted.Render("Press Esc, ?, or q to close"))

	box := t.modalBox.Width(modalW - 2).Render(strings.Join(lines, "\n"))

	return lipgloss.Place(w, bodyH, lipgloss.Center, lipgloss.Center, box)
}

func (m uiModel) renderFooter(w int) string {
	t := m.theme
	sep := t.sepDot()

	var hints []string
	switch {
	case m.helpOpen:
		hints = []string{"Esc/?/q close help", "Ctrl+C quit"}
	case m.filtering:
		hints = []string{"type query", "↑/↓ move", "Enter apply", "Esc clear"}
	case m.detailOpen && m.active != tabOverview:
		hints = []string{"Esc close detail", "[/] prev/next", "j/k scroll", "? help", "q quit"}
	case m.active == tabOverview:
		hints = []string{"1-4/Tab view", "j/k scroll", "/ filter", "? help", "q quit"}
	default:
		hints = []string{"1-4/Tab view", "j/k move", "Enter detail", "s sort", "/ filter", "? help", "q quit"}
	}

	pos := ""
	if m.active != tabOverview && !m.helpOpen {
		total := m.currentListLen()
		if total > 0 {
			pos = fmt.Sprintf("%d/%d", clampIdx(m.cursor, total)+1, total)
		} else {
			pos = "0/0"
		}
	}

	posRendered := ""
	posW := 0
	if pos != "" {
		posRendered = t.muted.Render(pos)
		posW = lipgloss.Width(posRendered) + 2
	}

	avail := max(12, w-posW)
	hintStr := buildFittingHints(hints, sep, avail)
	left := t.muted.Render(hintStr)

	line := left
	if posRendered != "" {
		gap := max(w-lipgloss.Width(left)-lipgloss.Width(posRendered), 1)
		line = left + strings.Repeat(" ", gap) + posRendered
	}

	return t.hRule(w) + "\n" + truncLine(line, w, t.ascii)
}

func buildFittingHints(hints []string, sep string, maxW int) string {
	if len(hints) == 0 {
		return ""
	}

	// Keep highest-priority hints on left + "? help" and "q quit" on right when space shrinks.
	chosen := make([]string, 0, len(hints))
	curW := 0

	for _, h := range hints {
		addW := lipgloss.Width(h)
		if len(chosen) > 0 {
			addW += lipgloss.Width(sep)
		}

		if curW+addW <= maxW {
			chosen = append(chosen, h)
			curW += addW
		}
	}

	if len(chosen) == 0 {
		return truncWidth(hints[len(hints)-1], maxW, true)
	}

	return strings.Join(chosen, sep)
}

func shortDate(d string) string {
	if len(d) >= 10 {
		return d[5:10]
	}

	return d
}

func formatDuration(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}

	if d < time.Hour {
		m := int(d.Minutes())
		s := int(d.Seconds()) % 60

		return fmt.Sprintf("%dm%02ds", m, s)
	}

	h := int(d.Hours())
	m := int(d.Minutes()) % 60

	return fmt.Sprintf("%dh%02dm", h, m)
}

func clampIdx(idx, length int) int {
	if length <= 0 {
		return 0
	}

	if idx < 0 {
		return 0
	}

	if idx >= length {
		return length - 1
	}

	return idx
}

func visibleWindow(scroll, vis, total int) (int, int) {
	if total <= 0 {
		return 0, 0
	}

	if scroll < 0 {
		scroll = 0
	}

	if scroll >= total {
		scroll = total - 1
	}

	end := min(scroll+vis, total)

	return scroll, end
}

func sliceLines(s string, offset, maxLines int) string {
	lines := strings.Split(s, "\n")
	if maxLines <= 0 {
		return ""
	}

	if offset < 0 {
		offset = 0
	}

	maxOffset := max(len(lines)-maxLines, 0)

	if offset > maxOffset {
		offset = maxOffset
	}

	end := min(offset+maxLines, len(lines))

	return strings.Join(lines[offset:end], "\n")
}

func fitHeight(s string, targetH int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > targetH {
		lines = lines[:targetH]
	}

	for len(lines) < targetH {
		lines = append(lines, "")
	}

	return strings.Join(lines, "\n")
}

func padBlockWidth(s string, targetW int) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = padRight(l, targetW)
	}

	return strings.Join(lines, "\n")
}

func truncLine(line string, maxW int, ascii bool) string {
	if lipgloss.Width(line) <= maxW {
		return line
	}

	return truncWidth(stripANSIForWidthSafety(line, ascii), maxW, ascii)
}

func stripANSIForWidthSafety(s string, ascii bool) string {
	_ = ascii
	var b strings.Builder
	b.Grow(len(s))

	inEsc := false
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			continue
		}

		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}

			continue
		}

		b.WriteRune(r)
	}

	return b.String()
}
