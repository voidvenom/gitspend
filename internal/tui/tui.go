package tui

import (
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/voidvenom/gitspend/internal/model"
)

type tabID int

const (
	tabOverview tabID = iota
	tabRepos
	tabWaste
	tabSessions
)

type sortKind int

const (
	sortBySpend sortKind = iota
	sortByWaste
	sortByCostPerLOC
	sortBySessions
	sortByName
	sortByRecent
	sortBySeverity
	sortByTokens
	sortByLOC
)

type uiModel struct {
	summary      model.ScanSummary
	sessions     []model.Session
	active       tabID
	cursor       int
	scroll       int
	detailOpen   bool
	detailScroll int
	helpOpen     bool
	filtering    bool
	filter       string
	repoSort     sortKind
	wasteSort    sortKind
	sessSort     sortKind
	width        int
	height       int
	theme        theme
}

// Run launches the interactive Bubble Tea dashboard.
func Run(summary model.ScanSummary, sessions []model.Session) error {
	m := newModel(summary, sessions, detectNoColor(), detectASCII())
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()

	return err
}

func newModel(summary model.ScanSummary, sessions []model.Session, noColor, ascii bool) uiModel {
	copied := slices.Clone(sessions)
	sortSessions(copied, sortByRecent)

	return uiModel{
		summary:   summary,
		sessions:  copied,
		active:    tabOverview,
		repoSort:  sortBySpend,
		wasteSort: sortByWaste,
		sessSort:  sortByRecent,
		width:     110,
		height:    34,
		theme:     newTheme(noColor, ascii),
	}
}

func (m uiModel) Init() tea.Cmd {
	return nil
}

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.clampScroll()

		return m, nil

	case tea.KeyMsg:
		if m.filtering {
			return m.handleFilterKey(msg)
		}

		if m.helpOpen {
			return m.handleHelpKey(msg)
		}

		return m.handleNavKey(msg)
	}

	return m, nil
}

func (m uiModel) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyCtrlZ:
		return m, tea.Suspend
	case tea.KeyEnter:
		m.filtering = false
		m.clampSelection()

		return m, nil
	case tea.KeyEsc:
		m.filtering = false
		m.filter = ""
		m.cursor = 0
		m.scroll = 0

		return m, nil
	case tea.KeyBackspace:
		r := []rune(m.filter)
		if len(r) > 0 {
			m.filter = string(r[:len(r)-1])
			m.cursor = 0
			m.scroll = 0
		}

		return m, nil
	case tea.KeyCtrlU:
		m.filter = ""
		m.cursor = 0
		m.scroll = 0

		return m, nil
	case tea.KeyUp, tea.KeyCtrlK:
		m.moveCursor(-1)
		return m, nil
	case tea.KeyDown, tea.KeyCtrlJ:
		m.moveCursor(1)
		return m, nil
	case tea.KeySpace:
		m.filter += " "
		m.cursor = 0
		m.scroll = 0

		return m, nil
	case tea.KeyRunes:
		m.filter += string(msg.Runes)
		m.cursor = 0
		m.scroll = 0

		return m, nil
	default:
		return m, nil
	}
}

func (m uiModel) handleHelpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "ctrl+z":
		return m, tea.Suspend
	case "?", "esc", "q":
		m.helpOpen = false
	}

	return m, nil
}

func (m uiModel) handleNavKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "ctrl+z":
		return m, tea.Suspend
	case "?":
		m.helpOpen = true
		return m, nil
	case "esc":
		m.handleEscape()
		return m, nil
	case "/":
		m.filtering = true
		return m, nil
	}

	if m.handleTabSwitchKey(k) {
		return m, nil
	}

	m.handleMotionAndActionKey(k)
	return m, nil
}

func (m *uiModel) handleTabSwitchKey(k string) bool {
	switch k {
	case "1":
		m.switchTab(tabOverview)
	case "2":
		m.switchTab(tabRepos)
	case "3":
		m.switchTab(tabWaste)
	case "4":
		m.switchTab(tabSessions)
	case "tab", "right", "l":
		m.switchTab((m.active + 1) % 4)
	case "shift+tab", "left", "h":
		m.switchTab((m.active + 3) % 4)
	default:
		return false
	}

	return true
}

func (m *uiModel) handleMotionAndActionKey(k string) {
	switch k {
	case "enter", "d":
		m.toggleDetail()
	case "s":
		m.cycleSort()
	case "]", "n":
		m.stepDetailItem(1)
	case "[", "p":
		m.stepDetailItem(-1)
	case "down", "j":
		m.stepDown(1)
	case "up", "k":
		m.stepUp(1)
	case "pgdown", "ctrl+d":
		m.stepDown(m.pageStep())
	case "pgup", "ctrl+u":
		m.stepUp(m.pageStep())
	case "g", "home":
		m.cursor = 0
		m.scroll = 0
		m.detailScroll = 0
	case "G", "end":
		m.jumpBottom()
	}
}

func (m *uiModel) handleEscape() {
	if m.detailOpen {
		m.detailOpen = false
		m.detailScroll = 0

		return
	}

	if m.filter != "" {
		m.filter = ""
		m.cursor = 0
		m.scroll = 0
	}
}

func (m *uiModel) switchTab(t tabID) {
	m.active = t
	m.cursor = 0
	m.scroll = 0
	m.detailOpen = false
	m.detailScroll = 0
}

func (m *uiModel) toggleDetail() {
	if m.active == tabOverview {
		return
	}

	if m.currentListLen() == 0 {
		m.detailOpen = false
		return
	}

	m.detailOpen = !m.detailOpen
	m.detailScroll = 0
}

func (m *uiModel) stepDetailItem(delta int) {
	if m.active == tabOverview || !m.detailOpen {
		return
	}

	m.moveCursor(delta)
	m.detailScroll = 0
}

func (m *uiModel) cycleSort() {
	switch m.active {
	case tabOverview:
		return
	case tabRepos:
		order := []sortKind{sortBySpend, sortByWaste, sortByCostPerLOC, sortBySessions, sortByName}
		m.repoSort = nextSort(m.repoSort, order)
	case tabWaste:
		order := []sortKind{sortByWaste, sortBySpend, sortBySeverity, sortByRecent}
		m.wasteSort = nextSort(m.wasteSort, order)
	case tabSessions:
		order := []sortKind{sortByRecent, sortBySpend, sortByWaste, sortByTokens, sortByLOC}
		m.sessSort = nextSort(m.sessSort, order)
	}

	m.cursor = 0
	m.scroll = 0
	m.detailScroll = 0
}

func nextSort(cur sortKind, order []sortKind) sortKind {
	for i, k := range order {
		if k == cur {
			return order[(i+1)%len(order)]
		}
	}

	return order[0]
}

func (m *uiModel) stepDown(n int) {
	if m.active == tabOverview {
		m.scroll = min(m.scroll+n, m.maxOverviewScroll())
		return
	}

	if m.detailOpen && m.isFullScreenDetail() {
		m.detailScroll += n
		return
	}

	m.moveCursor(n)
}

func (m *uiModel) stepUp(n int) {
	if m.active == tabOverview {
		m.scroll = max(0, m.scroll-n)
		return
	}

	if m.detailOpen && m.isFullScreenDetail() {
		m.detailScroll = max(0, m.detailScroll-n)
		return
	}

	m.moveCursor(-n)
}

func (m *uiModel) jumpBottom() {
	if m.active == tabOverview {
		m.scroll = m.maxOverviewScroll()
		return
	}

	count := m.currentListLen()
	if count > 0 {
		m.cursor = count - 1
		m.ensureCursorVisible()
	}
}

func (m *uiModel) moveCursor(delta int) {
	count := m.currentListLen()
	if count == 0 {
		m.cursor = 0
		m.scroll = 0

		return
	}

	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}

	if m.cursor >= count {
		m.cursor = count - 1
	}

	m.ensureCursorVisible()
}

func (m *uiModel) clampSelection() {
	count := m.currentListLen()
	if count == 0 {
		m.cursor = 0
		m.scroll = 0
		m.detailOpen = false

		return
	}

	if m.cursor >= count {
		m.cursor = count - 1
	}

	if m.cursor < 0 {
		m.cursor = 0
	}

	m.ensureCursorVisible()
}

func (m *uiModel) clampScroll() {
	if m.scroll < 0 {
		m.scroll = 0
	}

	if m.active == tabOverview {
		m.scroll = min(m.scroll, m.maxOverviewScroll())
	}

	if m.detailScroll < 0 {
		m.detailScroll = 0
	}

	m.ensureCursorVisible()
}

func (m *uiModel) ensureCursorVisible() {
	vis := m.listVisibleRows()
	if vis <= 0 {
		return
	}

	if m.cursor < m.scroll {
		m.scroll = m.cursor
	}

	if m.cursor >= m.scroll+vis {
		m.scroll = m.cursor - vis + 1
	}

	if m.scroll < 0 {
		m.scroll = 0
	}
}

func (m uiModel) pageStep() int {
	vis := m.listVisibleRows()
	if vis <= 2 {
		return 1
	}

	return max(1, vis/2)
}

func (m uiModel) bodyHeight() int {
	headerRows := 2
	if m.filtering || m.filter != "" {
		headerRows = 3
	}

	footerRows := 2

	h := m.height - headerRows - footerRows
	if h < 6 {
		return 6
	}

	return h
}

func (m uiModel) isWideSplit() bool {
	return m.width >= wideBreakpoint && m.detailOpen
}

func (m uiModel) isBottomSplit() bool {
	return m.width < wideBreakpoint && m.detailOpen && m.height >= 26
}

func (m uiModel) isFullScreenDetail() bool {
	return m.detailOpen && !m.isWideSplit() && !m.isBottomSplit()
}

func (m uiModel) listVisibleRows() int {
	bh := m.bodyHeight()

	reserved := 3 // sub-bar + header + divider
	if m.isBottomSplit() {
		bh = max(5, bh/2-1)
	}

	rows := bh - reserved
	if rows < 3 {
		return 3
	}

	return rows
}

func (m uiModel) currentListLen() int {
	switch m.active {
	case tabOverview:
		return 0
	case tabRepos:
		return len(m.filteredBranches())
	case tabWaste:
		return len(m.filteredWasteSessions())
	case tabSessions:
		return len(m.filteredSessions())
	default:
		return 0
	}
}

func (m uiModel) matchesFilter(parts ...string) bool {
	if m.filter == "" {
		return true
	}

	// Smart-case: lowercase query matches case-insensitively; mixed-case matches strictly.
	hasUpper := strings.ToLower(m.filter) != m.filter
	q := m.filter
	if !hasUpper {
		q = strings.ToLower(q)
	}

	for _, p := range parts {
		cand := p
		if !hasUpper {
			cand = strings.ToLower(cand)
		}

		if strings.Contains(cand, q) {
			return true
		}
	}

	return false
}

func (m uiModel) filteredBranches() []model.BranchSummary {
	out := make([]model.BranchSummary, 0, len(m.summary.Branches))
	for _, br := range m.summary.Branches {
		if m.matchesFilter(br.RepoName, br.Branch, string(br.TopAgent)) {
			out = append(out, br)
		}
	}

	sortBranches(out, m.repoSort)

	return out
}

func (m uiModel) filteredWasteSessions() []model.Session {
	out := make([]model.Session, 0, len(m.summary.TopWasteSessions))
	for _, s := range m.summary.TopWasteSessions {
		if m.sessionMatches(s) {
			out = append(out, s)
		}
	}

	sortWasteSessions(out, m.wasteSort)

	return out
}

func (m uiModel) filteredSessions() []model.Session {
	out := make([]model.Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if m.sessionMatches(s) {
			out = append(out, s)
		}
	}

	sortSessions(out, m.sessSort)

	return out
}

func (m uiModel) sessionMatches(s model.Session) bool {
	if m.filter == "" {
		return true
	}

	if m.matchesFilter(s.RepoName, s.GitBranch, s.PrimaryModel, string(s.Agent)) {
		return true
	}

	for _, sig := range s.WasteSignals {
		if m.matchesFilter(sig.Severity, sig.Title, sig.Kind, sig.Detail) {
			return true
		}
	}

	return false
}

func sortBranches(branches []model.BranchSummary, by sortKind) {
	sort.Slice(branches, func(i, j int) bool {
		a, b := branches[i], branches[j]

		switch by {
		case sortByWaste:
			if a.EstimatedWasteUSD != b.EstimatedWasteUSD {
				return a.EstimatedWasteUSD > b.EstimatedWasteUSD
			}
		case sortByCostPerLOC:
			if a.CostPer100LOC != b.CostPer100LOC {
				return a.CostPer100LOC > b.CostPer100LOC
			}
		case sortBySessions:
			if a.Sessions != b.Sessions {
				return a.Sessions > b.Sessions
			}
		case sortByName:
			la, lb := strings.ToLower(a.RepoName), strings.ToLower(b.RepoName)
			if la != lb {
				return la < lb
			}

			ba, bb := strings.ToLower(a.Branch), strings.ToLower(b.Branch)
			if ba != bb {
				return ba < bb
			}
		case sortBySpend, sortByRecent, sortBySeverity, sortByTokens, sortByLOC:
			// fall through to default spend ordering
		}

		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}

		if a.Sessions != b.Sessions {
			return a.Sessions > b.Sessions
		}

		if a.RepoName != b.RepoName {
			return a.RepoName < b.RepoName
		}

		return a.Branch < b.Branch
	})
}

func sortWasteSessions(sessions []model.Session, by sortKind) {
	sort.Slice(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]

		switch by {
		case sortBySpend:
			if a.CostUSD != b.CostUSD {
				return a.CostUSD > b.CostUSD
			}
		case sortBySeverity:
			sa, sb := severityRank(topSeverity(a)), severityRank(topSeverity(b))
			if sa != sb {
				return sa > sb
			}
		case sortByRecent:
			ta, tb := sessionRefTime(a), sessionRefTime(b)
			if !ta.Equal(tb) {
				return ta.After(tb)
			}
		case sortByWaste, sortByCostPerLOC, sortBySessions, sortByName, sortByTokens, sortByLOC:
			// default waste descending
		}

		if a.EstimatedWasteUSD != b.EstimatedWasteUSD {
			return a.EstimatedWasteUSD > b.EstimatedWasteUSD
		}

		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}

		return a.ID < b.ID
	})
}

func sortSessions(sessions []model.Session, by sortKind) {
	sort.Slice(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]

		switch by {
		case sortBySpend:
			if a.CostUSD != b.CostUSD {
				return a.CostUSD > b.CostUSD
			}
		case sortByWaste:
			if a.EstimatedWasteUSD != b.EstimatedWasteUSD {
				return a.EstimatedWasteUSD > b.EstimatedWasteUSD
			}
		case sortByTokens:
			if a.Tokens.Total() != b.Tokens.Total() {
				return a.Tokens.Total() > b.Tokens.Total()
			}
		case sortByLOC:
			if a.TotalLinesChanged() != b.TotalLinesChanged() {
				return a.TotalLinesChanged() > b.TotalLinesChanged()
			}
		case sortByRecent, sortByCostPerLOC, sortBySessions, sortByName, sortBySeverity:
			// default most recent first
		}

		ta, tb := sessionRefTime(a), sessionRefTime(b)
		if !ta.Equal(tb) {
			return ta.After(tb)
		}

		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}

		return a.ID < b.ID
	})
}

func sortLabel(k sortKind, ascii bool) string {
	desc, asc := "▾", "▴"
	if ascii {
		desc, asc = "v", "^"
	}

	switch k {
	case sortBySpend:
		return "Spend " + desc
	case sortByWaste:
		return "Waste " + desc
	case sortByCostPerLOC:
		return "$/100LOC " + desc
	case sortBySessions:
		return "Sessions " + desc
	case sortByName:
		return "Repo " + asc
	case sortByRecent:
		return "Recent " + desc
	case sortBySeverity:
		return "Severity " + desc
	case sortByTokens:
		return "Tokens " + desc
	case sortByLOC:
		return "Lines " + desc
	default:
		return "Spend " + desc
	}
}

func sessionRefTime(s model.Session) time.Time {
	if !s.EndTime.IsZero() {
		return s.EndTime
	}

	return s.StartTime
}

func topSeverity(s model.Session) string {
	best := ""
	bestRank := 0

	for _, sig := range s.WasteSignals {
		r := severityRank(sig.Severity)
		if r > bestRank {
			bestRank = r
			best = strings.ToLower(strings.TrimSpace(sig.Severity))
		}
	}

	if best == "" {
		return sevLow
	}

	return best
}

func severityRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case sevHigh:
		return 3
	case sevMedium:
		return 2
	case sevLow:
		return 1
	default:
		return 0
	}
}
