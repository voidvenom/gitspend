// Package report aggregates session metrics into summaries and renders text/Markdown output.
package report

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

type summaryAccumulator struct {
	sum              model.ScanSummary
	agentMap         map[model.AgentType]*model.AgentSummary
	repoMap          map[string]*model.RepoSummary
	repoTokens       map[string]*model.TokenUsage
	repoAgentSpend   map[string]map[model.AgentType]float64
	branchMap        map[string]*model.BranchSummary
	branchAgentSpend map[string]map[model.AgentType]float64
	dailyMap         map[string]*model.DailyPoint
	wasteSessions    []model.Session
	unpricedSet      map[string]bool
}

func newSummaryAccumulator(sessionCount, days int, since time.Time, warnings []string) *summaryAccumulator {
	return &summaryAccumulator{
		sum: model.ScanSummary{
			GeneratedAt:  time.Now().UTC(),
			Since:        since,
			Days:         days,
			SessionCount: sessionCount,
			Warnings:     warnings,
		},
		agentMap:         make(map[model.AgentType]*model.AgentSummary),
		repoMap:          make(map[string]*model.RepoSummary),
		repoTokens:       make(map[string]*model.TokenUsage),
		repoAgentSpend:   make(map[string]map[model.AgentType]float64),
		branchMap:        make(map[string]*model.BranchSummary),
		branchAgentSpend: make(map[string]map[model.AgentType]float64),
		dailyMap:         make(map[string]*model.DailyPoint),
		unpricedSet:      make(map[string]bool),
	}
}

func (a *summaryAccumulator) addSession(s model.Session) {
	a.sum.TotalCostUSD += s.CostUSD
	a.sum.EstimatedWasteUSD += s.EstimatedWasteUSD
	a.sum.TotalTokens.Add(s.Tokens)
	a.sum.TotalLinesAdded += s.LinesAdded
	a.sum.TotalLinesRemoved += s.LinesRemoved

	a.addAgent(s)

	rName := s.RepoName
	if rName == "" {
		rName = "unattributed"
	}

	rKey := strings.ToLower(rName)
	refTime := sessionRefTime(s)

	a.addRepo(s, rName, rKey, refTime)
	a.addBranch(s, rName, rKey, refTime)
	a.addDaily(s, refTime)

	if len(s.WasteSignals) > 0 {
		a.wasteSessions = append(a.wasteSessions, s)
	}

	a.collectUnpricedModels(s)
}

func (a *summaryAccumulator) collectUnpricedModels(s model.Session) {
	for _, mb := range s.Models {
		if mb.CostSource == "unknown" && mb.Model != "" && mb.Model != "<synthetic>" {
			a.unpricedSet[mb.Model] = true
		}
	}

	if len(s.Models) == 0 && s.CostSource == "unknown" && s.PrimaryModel != "" && s.PrimaryModel != "<synthetic>" {
		a.unpricedSet[s.PrimaryModel] = true
	}
}

func (a *summaryAccumulator) addAgent(s model.Session) {
	ag, ok := a.agentMap[s.Agent]
	if !ok {
		ag = &model.AgentSummary{Agent: s.Agent}
		a.agentMap[s.Agent] = ag
	}

	ag.Sessions++
	ag.Tokens.Add(s.Tokens)
	ag.CostUSD += s.CostUSD
	ag.EstimatedWasteUSD += s.EstimatedWasteUSD
	ag.LinesAdded += s.LinesAdded
	ag.LinesRemoved += s.LinesRemoved
}

func (a *summaryAccumulator) addRepo(s model.Session, rName, rKey string, refTime time.Time) {
	rs, ok := a.repoMap[rKey]
	if !ok {
		rs = &model.RepoSummary{
			RepoName: rName,
			RepoRoot: s.RepoRoot,
		}
		a.repoMap[rKey] = rs
		a.repoTokens[rKey] = &model.TokenUsage{}
		a.repoAgentSpend[rKey] = make(map[model.AgentType]float64)
	}

	if rs.RepoRoot == "" && s.RepoRoot != "" {
		rs.RepoRoot = s.RepoRoot
	}

	rs.Sessions++
	rs.CostUSD += s.CostUSD
	rs.EstimatedWasteUSD += s.EstimatedWasteUSD
	rs.LinesAdded += s.LinesAdded
	rs.LinesRemoved += s.LinesRemoved
	rs.Commits += s.Commits
	a.repoTokens[rKey].Add(s.Tokens)
	a.repoAgentSpend[rKey][s.Agent] += s.CostUSD

	if refTime.After(rs.LastActive) {
		rs.LastActive = refTime
	}
}

func (a *summaryAccumulator) addBranch(s model.Session, rName, rKey string, refTime time.Time) {
	brName := s.GitBranch
	if brName == "" {
		brName = "(unknown)"
	}

	bKey := rKey + "\x00" + brName

	bs, ok := a.branchMap[bKey]
	if !ok {
		bs = &model.BranchSummary{
			RepoName: rName,
			RepoRoot: s.RepoRoot,
			Branch:   brName,
		}
		a.branchMap[bKey] = bs
		a.branchAgentSpend[bKey] = make(map[model.AgentType]float64)
	}

	bs.Sessions++
	bs.CostUSD += s.CostUSD
	bs.EstimatedWasteUSD += s.EstimatedWasteUSD
	bs.LinesAdded += s.LinesAdded
	bs.LinesRemoved += s.LinesRemoved
	bs.Commits += s.Commits
	a.branchAgentSpend[bKey][s.Agent] += s.CostUSD

	if refTime.After(bs.LastActive) {
		bs.LastActive = refTime
	}
}

func (a *summaryAccumulator) addDaily(s model.Session, refTime time.Time) {
	if refTime.IsZero() {
		return
	}

	day := refTime.Local().Format("2006-01-02")

	dp, ok := a.dailyMap[day]
	if !ok {
		dp = &model.DailyPoint{Date: day}
		a.dailyMap[day] = dp
	}

	dp.Sessions++
	dp.CostUSD += s.CostUSD
	dp.EstimatedWasteUSD += s.EstimatedWasteUSD
	dp.LinesChanged += s.TotalLinesChanged()
}

func (a *summaryAccumulator) finalize() model.ScanSummary {
	if a.sum.TotalCostUSD > 0 {
		a.sum.WasteRatio = a.sum.EstimatedWasteUSD / a.sum.TotalCostUSD
	}

	a.sum.CacheHitRatio = a.sum.TotalTokens.CacheHitRatio()
	if loc := a.sum.TotalLinesAdded + a.sum.TotalLinesRemoved; loc > 0 {
		a.sum.CostPer100LOC = (a.sum.TotalCostUSD / float64(loc)) * 100.0
	}

	a.sum.Agents = make([]model.AgentSummary, 0, len(a.agentMap))
	for _, ag := range a.agentMap {
		a.sum.Agents = append(a.sum.Agents, *ag)
	}

	sort.Slice(a.sum.Agents, func(i, j int) bool {
		return compareSpendDesc(
			a.sum.Agents[i].CostUSD, a.sum.Agents[j].CostUSD,
			a.sum.Agents[i].Sessions, a.sum.Agents[j].Sessions,
			string(a.sum.Agents[i].Agent), string(a.sum.Agents[j].Agent),
		)
	})

	a.sum.Branches = make([]model.BranchSummary, 0, len(a.branchMap))
	repoBranches := make(map[string][]model.BranchSummary)
	for bKey, bs := range a.branchMap {
		if loc := bs.LinesAdded + bs.LinesRemoved; loc > 0 {
			bs.CostPer100LOC = (bs.CostUSD / float64(loc)) * 100.0
		}

		bs.TopAgent = pickTopAgent(a.branchAgentSpend[bKey])
		a.sum.Branches = append(a.sum.Branches, *bs)
		rKey, _, _ := strings.Cut(bKey, "\x00")
		repoBranches[rKey] = append(repoBranches[rKey], *bs)
	}

	sort.Slice(a.sum.Branches, func(i, j int) bool {
		bi, bj := a.sum.Branches[i], a.sum.Branches[j]
		if bi.CostUSD != bj.CostUSD || bi.Sessions != bj.Sessions || bi.Branch != bj.Branch {
			return compareSpendDesc(bi.CostUSD, bj.CostUSD, bi.Sessions, bj.Sessions, bi.Branch, bj.Branch)
		}

		if bi.RepoName != bj.RepoName {
			return bi.RepoName < bj.RepoName
		}

		return bi.RepoRoot < bj.RepoRoot
	})

	a.sum.Repos = make([]model.RepoSummary, 0, len(a.repoMap))

	for rKey, rs := range a.repoMap {
		if loc := rs.LinesAdded + rs.LinesRemoved; loc > 0 {
			rs.CostPer100LOC = (rs.CostUSD / float64(loc)) * 100.0
		}

		rs.CacheHitRatio = a.repoTokens[rKey].CacheHitRatio()
		rs.TopAgent = pickTopAgent(a.repoAgentSpend[rKey])
		brs := repoBranches[rKey]
		sort.Slice(brs, func(i, j int) bool {
			if brs[i].CostUSD != brs[j].CostUSD {
				return brs[i].CostUSD > brs[j].CostUSD
			}
			return brs[i].Branch < brs[j].Branch
		})
		rs.Branches = brs
		a.sum.Repos = append(a.sum.Repos, *rs)
	}

	sort.Slice(a.sum.Repos, func(i, j int) bool {
		return compareSpendDesc(
			a.sum.Repos[i].CostUSD, a.sum.Repos[j].CostUSD,
			a.sum.Repos[i].Sessions, a.sum.Repos[j].Sessions,
			a.sum.Repos[i].RepoName, a.sum.Repos[j].RepoName,
		)
	})

	a.sum.Daily = make([]model.DailyPoint, 0, len(a.dailyMap))
	for _, dp := range a.dailyMap {
		a.sum.Daily = append(a.sum.Daily, *dp)
	}

	sort.Slice(a.sum.Daily, func(i, j int) bool {
		return a.sum.Daily[i].Date < a.sum.Daily[j].Date
	})

	sort.Slice(a.wasteSessions, func(i, j int) bool {
		if a.wasteSessions[i].EstimatedWasteUSD != a.wasteSessions[j].EstimatedWasteUSD {
			return a.wasteSessions[i].EstimatedWasteUSD > a.wasteSessions[j].EstimatedWasteUSD
		}
		if a.wasteSessions[i].CostUSD != a.wasteSessions[j].CostUSD {
			return a.wasteSessions[i].CostUSD > a.wasteSessions[j].CostUSD
		}
		return a.wasteSessions[i].ID < a.wasteSessions[j].ID
	})
	if a.wasteSessions == nil {
		a.wasteSessions = []model.Session{}
	}

	a.sum.TopWasteSessions = a.wasteSessions

	if len(a.unpricedSet) > 0 {
		unpriced := make([]string, 0, len(a.unpricedSet))
		for m := range a.unpricedSet {
			unpriced = append(unpriced, m)
		}

		sort.Strings(unpriced)
		a.sum.UnpricedModels = unpriced
	}

	return a.sum
}

// BuildSummary aggregates enriched sessions into a complete ScanSummary.
func BuildSummary(sessions []model.Session, days int, since time.Time, warnings []string) model.ScanSummary {
	acc := newSummaryAccumulator(len(sessions), days, since, warnings)
	for _, s := range sessions {
		acc.addSession(s)
	}

	return acc.finalize()
}

func compareSpendDesc(costA, costB float64, sessA, sessB int, nameA, nameB string) bool {
	if costA != costB {
		return costA > costB
	}

	if sessA != sessB {
		return sessA > sessB
	}

	return nameA < nameB
}

func sessionRefTime(s model.Session) time.Time {
	if !s.EndTime.IsZero() {
		return s.EndTime
	}

	return s.StartTime
}

func pickTopAgent(m map[model.AgentType]float64) model.AgentType {
	var best model.AgentType

	bestVal := -1.0
	for ag, v := range m {
		if v > bestVal || (v == bestVal && ag < best) {
			bestVal = v
			best = ag
		}
	}

	return best
}

// FormatUSD formats a dollar amount compactly.
func FormatUSD(v float64) string {
	if v < 0 {
		v = 0
	}

	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}

	return fmt.Sprintf("$%.2f", v)
}

// FormatTokens formats large token counts with K / M / B suffixes.
func FormatTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

// FormatLOC formats added/removed counts.
func FormatLOC(added, removed int) string {
	if added == 0 && removed == 0 {
		return "-"
	}

	return fmt.Sprintf("+%d/-%d", added, removed)
}

// FormatCostPer100LOC formats $/100 LOC or "-" when no diff lines exist.
func FormatCostPer100LOC(v float64, loc int) string {
	if loc <= 0 {
		return "-"
	}

	return FormatUSD(v)
}

func truncate(s string, maxLen int) string {
	s = sanitize.Terminal(s)
	if maxLen <= 3 || len(s) <= maxLen {
		return s
	}

	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}

	return string(r[:maxLen-1]) + "…"
}

func periodLabel(days int) string {
	if days <= 0 {
		return "all history"
	}

	return fmt.Sprintf("last %d days", days)
}

func formatTokenBreakdown(u model.TokenUsage) string {
	parts := []string{
		FormatTokens(u.Input) + " in",
		FormatTokens(u.Output) + " out",
		FormatTokens(u.CacheRead) + " cache-read",
	}
	if u.CacheWrite > 0 {
		parts = append(parts, FormatTokens(u.CacheWrite)+" cache-write")
	}

	if u.Reasoning > 0 {
		parts = append(parts, FormatTokens(u.Reasoning)+" reasoning")
	}

	return strings.Join(parts, " / ")
}

// FormatScanText renders the executive summary for terminal output.
func FormatScanText(sum model.ScanSummary) string {
	var b strings.Builder

	fmt.Fprintf(&b, "gitspend — Git-Aware AI Coding Spend & Waste Report (%s)\n", periodLabel(sum.Days))
	b.WriteString("====================================================================\n")
	fmt.Fprintf(&b, "Total Spend:      %-12s   Est. Waste:    %s (%.1f%%)\n",
		FormatUSD(sum.TotalCostUSD), FormatUSD(sum.EstimatedWasteUSD), sum.WasteRatio*100)
	fmt.Fprintf(&b, "Sessions:         %-12d   Cache Hit:     %.1f%%\n",
		sum.SessionCount, sum.CacheHitRatio*100)
	loc := sum.TotalLinesAdded + sum.TotalLinesRemoved
	fmt.Fprintf(&b, "Lines Changed:    %-12s   Cost/100 LOC:  %s\n",
		FormatLOC(sum.TotalLinesAdded, sum.TotalLinesRemoved), FormatCostPer100LOC(sum.CostPer100LOC, loc))
	fmt.Fprintf(&b, "Tokens:           %s total (%s)\n",
		FormatTokens(sum.TotalTokens.Total()),
		formatTokenBreakdown(sum.TotalTokens))

	if sum.SessionCount == 0 {
		b.WriteString("\nNo sessions found. Scanned ~/.claude/projects, ~/.codex/sessions, ~/.local/share/opencode/opencode.db, and ~/.gemini/tmp (try --days 0 for all history).\n")
	}

	if len(sum.Agents) > 0 {
		b.WriteString("\nBy Agent\n")
		b.WriteString("--------\n")
		fmt.Fprintf(&b, "%-11s %8s %10s %10s %12s %14s\n", "AGENT", "SESSIONS", "SPEND", "WASTE", "TOKENS", "LINES +/-")

		for _, ag := range sum.Agents {
			fmt.Fprintf(&b, "%-11s %8d %10s %10s %12s %14s\n",
				sanitize.Terminal(string(ag.Agent)), ag.Sessions, FormatUSD(ag.CostUSD), FormatUSD(ag.EstimatedWasteUSD),
				FormatTokens(ag.Tokens.Total()), FormatLOC(ag.LinesAdded, ag.LinesRemoved))
		}
	}

	if len(sum.Repos) > 0 {
		b.WriteString("\nTop Repositories\n")
		b.WriteString("----------------\n")
		fmt.Fprintf(&b, "%-24s %6s %10s %10s %13s %9s %9s\n", "REPO", "SESS", "SPEND", "WASTE", "LINES +/-", "$/100LOC", "TOP AGENT")

		limit := min(len(sum.Repos), 12)
		for _, r := range sum.Repos[:limit] {
			rLoc := r.LinesAdded + r.LinesRemoved
			fmt.Fprintf(&b, "%-24s %6d %10s %10s %13s %9s %9s\n",
				truncate(r.RepoName, 24), r.Sessions, FormatUSD(r.CostUSD), FormatUSD(r.EstimatedWasteUSD),
				FormatLOC(r.LinesAdded, r.LinesRemoved), FormatCostPer100LOC(r.CostPer100LOC, rLoc), sanitize.Terminal(string(r.TopAgent)))
		}
	}

	if len(sum.TopWasteSessions) > 0 {
		b.WriteString("\nTop Waste & Runaway Loop Alerts\n")
		b.WriteString("-------------------------------\n")

		limit := min(len(sum.TopWasteSessions), 5)
		for _, s := range sum.TopWasteSessions[:limit] {
			sigTitles := make([]string, 0, len(s.WasteSignals))
			for _, sig := range s.WasteSignals {
				sigTitles = append(sigTitles, fmt.Sprintf("[%s] %s", strings.ToUpper(sanitize.Terminal(sig.Severity)), sanitize.Terminal(sig.Title)))
			}

			fmt.Fprintf(&b, "• %s (%s / %s) — Spend %s, Est. Waste %s\n",
				truncate(s.RepoName, 24), sanitize.Terminal(string(s.Agent)), truncate(s.GitBranch, 24),
				FormatUSD(s.CostUSD), FormatUSD(s.EstimatedWasteUSD))
			fmt.Fprintf(&b, "  Signals: %s\n", strings.Join(sigTitles, ", "))

			if len(s.WasteSignals) > 0 {
				fmt.Fprintf(&b, "  Detail:  %s\n", sanitize.Terminal(s.WasteSignals[0].Detail))
			}
		}
	}

	if len(sum.UnpricedModels) > 0 {
		b.WriteString("\nUnpriced Models ($0 / unknown)\n")
		b.WriteString("------------------------------\n")

		unpriced := make([]string, 0, len(sum.UnpricedModels))
		for _, m := range sum.UnpricedModels {
			unpriced = append(unpriced, sanitize.Terminal(m))
		}

		fmt.Fprintf(&b, "  %s\n", strings.Join(unpriced, ", "))
		b.WriteString("  Tip: run `gitspend pricing sync` or add rates to ~/.config/gitspend/pricing.json\n")
	}

	if len(sum.Warnings) > 0 {
		b.WriteString("\nWarnings\n")

		for _, w := range sum.Warnings {
			fmt.Fprintf(&b, "  ! %s\n", sanitize.Terminal(w))
		}
	}

	return b.String()
}

// FormatReposText renders the repository and branch cost breakdown table.
func FormatReposText(sum model.ScanSummary) string {
	var b strings.Builder

	fmt.Fprintf(&b, "Repository & Branch Attribution (%s)\n", periodLabel(sum.Days))
	b.WriteString("==================================================\n")

	if len(sum.Branches) == 0 {
		b.WriteString("No attributed sessions found.\n")

		return b.String()
	}

	fmt.Fprintf(&b, "%-22s %-24s %5s %9s %9s %13s %9s %9s\n",
		"REPO", "BRANCH", "SESS", "SPEND", "WASTE", "LINES +/-", "$/100LOC", "AGENT")

	for _, br := range sum.Branches {
		loc := br.LinesAdded + br.LinesRemoved
		fmt.Fprintf(&b, "%-22s %-24s %5d %9s %9s %13s %9s %9s\n",
			truncate(br.RepoName, 22), truncate(br.Branch, 24),
			br.Sessions, FormatUSD(br.CostUSD), FormatUSD(br.EstimatedWasteUSD),
			FormatLOC(br.LinesAdded, br.LinesRemoved),
			FormatCostPer100LOC(br.CostPer100LOC, loc), sanitize.Terminal(string(br.TopAgent)))
	}

	return b.String()
}

// FormatWasteText renders all flagged sessions sorted by estimated waste descending.
func FormatWasteText(sum model.ScanSummary) string {
	var b strings.Builder

	fmt.Fprintf(&b, "Runaway Loop & Waste Report (%s)\n", periodLabel(sum.Days))
	b.WriteString("==========================================\n")
	fmt.Fprintf(&b, "Flagged sessions: %d / %d  |  Est. Waste: %s / %s (%.1f%%)\n\n",
		len(sum.TopWasteSessions), sum.SessionCount,
		FormatUSD(sum.EstimatedWasteUSD), FormatUSD(sum.TotalCostUSD), sum.WasteRatio*100)

	if sum.SessionCount == 0 {
		b.WriteString("No sessions found in this window (try --days 0 or check ~/.claude/projects, ~/.codex/sessions, ~/.local/share/opencode/opencode.db, and ~/.gemini/tmp).\n")

		return b.String()
	}

	if len(sum.TopWasteSessions) == 0 {
		b.WriteString("Clean run! No runaway loops or significant waste signals detected.\n")

		return b.String()
	}

	for idx, s := range sum.TopWasteSessions {
		fmt.Fprintf(&b, "%d. %s [%s] branch=%s model=%s\n",
			idx+1, sanitize.Terminal(s.RepoName), sanitize.Terminal(string(s.Agent)), sanitize.Terminal(s.GitBranch), sanitize.Terminal(s.PrimaryModel))
		fmt.Fprintf(&b, "   Spend: %s  |  Est. Waste: %s  |  Turns: %d  |  Lines: %s\n",
			FormatUSD(s.CostUSD), FormatUSD(s.EstimatedWasteUSD), s.TurnCount,
			FormatLOC(s.LinesAdded, s.LinesRemoved))

		for _, sig := range s.WasteSignals {
			fmt.Fprintf(&b, "   - [%s] %s (~%s): %s\n",
				strings.ToUpper(sanitize.Terminal(sig.Severity)), sanitize.Terminal(sig.Title), FormatUSD(sig.EstimatedWasteUSD), sanitize.Terminal(sig.Detail))
			fmt.Fprintf(&b, "     Tip: %s\n", sanitize.Terminal(sig.Tip))
		}

		b.WriteString("\n")
	}

	return b.String()
}

// FormatPRText renders a human-readable PR / branch attribution report.
func FormatPRText(pr model.PRReport) string {
	var b strings.Builder

	fmt.Fprintf(&b, "gitspend PR Attribution — %s (%s -> %s)\n",
		sanitize.Terminal(pr.RepoName), sanitize.Terminal(pr.HeadBranch), sanitize.Terminal(pr.BaseBranch))
	b.WriteString("============================================================\n")
	fmt.Fprintf(&b, "Commits in branch: %-6d  Files changed: %d\n", pr.CommitsInPR, pr.FilesChanged)
	fmt.Fprintf(&b, "Diff Lines:        %-14s\n", FormatLOC(pr.LinesAdded, pr.LinesRemoved))
	fmt.Fprintf(&b, "Matched Sessions:  %-6d  Cache Hit:     %.1f%%\n", pr.SessionCount, pr.CacheHitRatio*100)
	fmt.Fprintf(&b, "Total AI Spend:    %-10s  Est. Waste:  %s\n", FormatUSD(pr.TotalCostUSD), FormatUSD(pr.EstimatedWasteUSD))
	loc := pr.LinesAdded + pr.LinesRemoved
	fmt.Fprintf(&b, "Cost / 100 LOC:    %-10s  Cost/Commit: %s\n",
		FormatCostPer100LOC(pr.CostPer100LOC, loc), FormatCostPer100LOC(pr.CostPerCommit, pr.CommitsInPR))

	if len(pr.Models) > 0 {
		b.WriteString("\nModels\n------\n")

		models := slices.Clone(pr.Models)
		sort.Slice(models, func(i, j int) bool {
			if models[i].CostUSD != models[j].CostUSD {
				return models[i].CostUSD > models[j].CostUSD
			}
			return models[i].Model < models[j].Model
		})

		for _, m := range models {
			fmt.Fprintf(&b, "  %-32s %10s  (%s tokens)\n",
				truncate(m.Model, 32), FormatUSD(m.CostUSD), FormatTokens(m.Tokens.Total()))
		}
	}

	if len(pr.WasteSignals) > 0 {
		b.WriteString("\nWaste Signals\n-------------\n")

		for _, sig := range pr.WasteSignals {
			fmt.Fprintf(&b, "  - [%s] %s (~%s): %s\n",
				strings.ToUpper(sanitize.Terminal(sig.Severity)), sanitize.Terminal(sig.Title), FormatUSD(sig.EstimatedWasteUSD), sanitize.Terminal(sig.Detail))
		}
	}

	return b.String()
}

// FormatPRMarkdown renders a clean GitHub PR comment Markdown summary.
func FormatPRMarkdown(pr model.PRReport) string {
	var b strings.Builder

	loc := pr.LinesAdded + pr.LinesRemoved
	fmt.Fprintf(&b, "### `gitspend` AI Spend & Efficiency — `%s` (`%s` -> `%s`)\n\n",
		sanitize.MarkdownCodeSpan(pr.RepoName), sanitize.MarkdownCodeSpan(pr.HeadBranch), sanitize.MarkdownCodeSpan(pr.BaseBranch))
	b.WriteString("| Metric | Value |\n")
	b.WriteString("| :--- | :--- |\n")
	fmt.Fprintf(&b, "| **AI Spend** | **%s** (Est. waste: %s) |\n", FormatUSD(pr.TotalCostUSD), FormatUSD(pr.EstimatedWasteUSD))
	fmt.Fprintf(&b, "| **Matched Sessions** | %d |\n", pr.SessionCount)
	fmt.Fprintf(&b, "| **Branch Diff** | `%s` across %d files (%d commits) |\n", FormatLOC(pr.LinesAdded, pr.LinesRemoved), pr.FilesChanged, pr.CommitsInPR)
	fmt.Fprintf(&b, "| **Cost / 100 LOC** | %s |\n", FormatCostPer100LOC(pr.CostPer100LOC, loc))
	fmt.Fprintf(&b, "| **Cache Hit Rate** | %.1f%% |\n", pr.CacheHitRatio*100)

	if len(pr.Models) > 0 {
		b.WriteString("\n**Models Used:**\n")

		models := slices.Clone(pr.Models)
		sort.Slice(models, func(i, j int) bool {
			if models[i].CostUSD != models[j].CostUSD {
				return models[i].CostUSD > models[j].CostUSD
			}
			if models[i].Tokens.Total() != models[j].Tokens.Total() {
				return models[i].Tokens.Total() > models[j].Tokens.Total()
			}
			return models[i].Model < models[j].Model
		})

		for _, m := range models {
			fmt.Fprintf(&b, "- `%s`: %s (%s tokens)\n", sanitize.MarkdownCodeSpan(m.Model), FormatUSD(m.CostUSD), FormatTokens(m.Tokens.Total()))
		}
	}

	if len(pr.WasteSignals) > 0 {
		b.WriteString("\n> **Runaway / Waste Alerts:**\n")

		for _, sig := range pr.WasteSignals {
			fmt.Fprintf(&b, "> - **%s** (`%s`, ~%s): %s\n",
				sanitize.MarkdownCell(sig.Title), sanitize.MarkdownCodeSpan(sig.Severity), FormatUSD(sig.EstimatedWasteUSD), sanitize.MarkdownCell(sig.Detail))
		}
	}

	return b.String()
}
