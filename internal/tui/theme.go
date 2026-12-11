// Package tui implements the interactive terminal UI dashboard for gitspend.
package tui

import (
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/voidvenom/gitspend/internal/model"
)

const (
	sevHigh   = "high"
	sevMedium = "medium"
	sevLow    = "low"

	minTermWidth  = 48
	minTermHeight = 12

	wideBreakpoint     = 120
	standardBreakpoint = 80
)

type theme struct {
	noColor bool
	ascii   bool

	brandBadge   lipgloss.Style
	activeTab    lipgloss.Style
	idleTab      lipgloss.Style
	headerMeta   lipgloss.Style
	sectionHead  lipgloss.Style
	tableHeader  lipgloss.Style
	muted        lipgloss.Style
	subtle       lipgloss.Style
	accent       lipgloss.Style
	good         lipgloss.Style
	warn         lipgloss.Style
	high         lipgloss.Style
	low          lipgloss.Style
	rowSelected  lipgloss.Style
	cardBox      lipgloss.Style
	detailBox    lipgloss.Style
	modalBox     lipgloss.Style
	tipBox       lipgloss.Style
	filterBar    lipgloss.Style
	sevHighPill  lipgloss.Style
	sevMedPill   lipgloss.Style
	sevLowPill   lipgloss.Style
	barFill      lipgloss.Style
	barWaste     lipgloss.Style
	barTrack     lipgloss.Style
	agentStyles  map[model.AgentType]lipgloss.Style
	borderPreset lipgloss.Border
}

func detectNoColor() bool {
	return os.Getenv("NO_COLOR") != "" || os.Getenv("GITSPEND_NO_COLOR") != ""
}

func detectASCII() bool {
	if os.Getenv("GITSPEND_ASCII") != "" {
		return true
	}

	term := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	if term == "dumb" {
		return true
	}

	for _, envKey := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		val := strings.TrimSpace(os.Getenv(envKey))
		if val == "" {
			continue
		}

		lower := strings.ToLower(val)

		return !strings.Contains(lower, "utf-8") && !strings.Contains(lower, "utf8")
	}

	return false
}

func newTheme(noColor, ascii bool) theme {
	border := lipgloss.RoundedBorder()
	if ascii {
		border = lipgloss.ASCIIBorder()
	}

	t := theme{
		noColor:      noColor,
		ascii:        ascii,
		borderPreset: border,
		agentStyles:  make(map[model.AgentType]lipgloss.Style),
	}

	if noColor {
		t.brandBadge = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
		t.activeTab = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
		t.idleTab = lipgloss.NewStyle().Faint(true).Padding(0, 1)
		t.headerMeta = lipgloss.NewStyle().Faint(true)
		t.sectionHead = lipgloss.NewStyle().Bold(true).Underline(true)
		t.tableHeader = lipgloss.NewStyle().Bold(true).Faint(true)
		t.muted = lipgloss.NewStyle().Faint(true)
		t.subtle = lipgloss.NewStyle().Faint(true)
		t.accent = lipgloss.NewStyle().Bold(true)
		t.good = lipgloss.NewStyle().Bold(true)
		t.warn = lipgloss.NewStyle().Bold(true)
		t.high = lipgloss.NewStyle().Bold(true).Reverse(true)
		t.low = lipgloss.NewStyle()
		t.rowSelected = lipgloss.NewStyle().Bold(true).Reverse(true)
		t.cardBox = lipgloss.NewStyle().Border(border).Padding(0, 1)
		t.detailBox = lipgloss.NewStyle().Border(border).Padding(0, 1)
		t.modalBox = lipgloss.NewStyle().Border(border).Padding(1, 2)
		t.tipBox = lipgloss.NewStyle().Border(border).Padding(0, 1)
		t.filterBar = lipgloss.NewStyle().Bold(true)
		t.sevHighPill = lipgloss.NewStyle().Bold(true).Reverse(true)
		t.sevMedPill = lipgloss.NewStyle().Bold(true)
		t.sevLowPill = lipgloss.NewStyle()
		t.barFill = lipgloss.NewStyle().Bold(true)
		t.barWaste = lipgloss.NewStyle().Bold(true)
		t.barTrack = lipgloss.NewStyle().Faint(true)

		for _, ag := range model.AllAgents {
			t.agentStyles[ag] = lipgloss.NewStyle().Bold(true)
		}

		return t
	}

	cBgBadge := lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#38BDF8"}
	cFgBadge := lipgloss.AdaptiveColor{Light: "#F8FAFC", Dark: "#090D16"}
	cSurface := lipgloss.AdaptiveColor{Light: "#E2E8F0", Dark: "#1E293B"}
	cRowSel := lipgloss.AdaptiveColor{Light: "#DBEAFE", Dark: "#172554"}
	cFg := lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#EDEFF2"}
	cMuted := lipgloss.AdaptiveColor{Light: "#475569", Dark: "#94A3B8"}
	cSubtle := lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#64748B"}
	cBorder := lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"}
	cAccent := lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"}
	cGood := lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"}
	cWarn := lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#F59E0B"}
	cHigh := lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	cLow := lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#7DD3FC"}
	cHighBg := lipgloss.AdaptiveColor{Light: "#FEE2E2", Dark: "#450A0A"}
	cMedBg := lipgloss.AdaptiveColor{Light: "#FEF3C7", Dark: "#451A03"}
	cLowBg := lipgloss.AdaptiveColor{Light: "#E0F2FE", Dark: "#082F49"}

	t.brandBadge = lipgloss.NewStyle().Bold(true).Foreground(cFgBadge).Background(cBgBadge).Padding(0, 1)
	t.activeTab = lipgloss.NewStyle().Bold(true).Foreground(cFgBadge).Background(cAccent).Padding(0, 1)
	t.idleTab = lipgloss.NewStyle().Foreground(cMuted).Background(cSurface).Padding(0, 1)
	t.headerMeta = lipgloss.NewStyle().Foreground(cMuted)
	t.sectionHead = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	t.tableHeader = lipgloss.NewStyle().Bold(true).Foreground(cMuted)
	t.muted = lipgloss.NewStyle().Foreground(cMuted)
	t.subtle = lipgloss.NewStyle().Foreground(cSubtle)
	t.accent = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	t.good = lipgloss.NewStyle().Bold(true).Foreground(cGood)
	t.warn = lipgloss.NewStyle().Bold(true).Foreground(cWarn)
	t.high = lipgloss.NewStyle().Bold(true).Foreground(cHigh)
	t.low = lipgloss.NewStyle().Bold(true).Foreground(cLow)
	t.rowSelected = lipgloss.NewStyle().Bold(true).Foreground(cFg).Background(cRowSel)
	t.cardBox = lipgloss.NewStyle().Border(border).BorderForeground(cBorder).Padding(0, 1)
	t.detailBox = lipgloss.NewStyle().Border(border).BorderForeground(cAccent).Padding(0, 1)
	t.modalBox = lipgloss.NewStyle().Border(border).BorderForeground(cAccent).Padding(1, 2)
	t.tipBox = lipgloss.NewStyle().Border(border).BorderForeground(cBorder).Padding(0, 1)
	t.filterBar = lipgloss.NewStyle().Bold(true).Foreground(cWarn)
	t.sevHighPill = lipgloss.NewStyle().Bold(true).Foreground(cHigh).Background(cHighBg)
	t.sevMedPill = lipgloss.NewStyle().Bold(true).Foreground(cWarn).Background(cMedBg)
	t.sevLowPill = lipgloss.NewStyle().Bold(true).Foreground(cLow).Background(cLowBg)
	t.barFill = lipgloss.NewStyle().Foreground(cAccent)
	t.barWaste = lipgloss.NewStyle().Foreground(cWarn)
	t.barTrack = lipgloss.NewStyle().Foreground(cBorder)

	t.agentStyles[model.AgentClaude] = lipgloss.NewStyle().Bold(true).Foreground(cWarn)
	t.agentStyles[model.AgentCodex] = lipgloss.NewStyle().Bold(true).Foreground(cGood)
	t.agentStyles[model.AgentOpenCode] = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	t.agentStyles[model.AgentGemini] = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#E11D48", Dark: "#FB7185"})

	return t
}

func (t theme) sepDot() string {
	if t.ascii {
		return " | "
	}

	return " ⋅ "
}

func (t theme) cursorMark(selected bool) string {
	if !selected {
		return " "
	}

	if t.ascii {
		return ">"
	}

	return "▸"
}

func (t theme) hRule(width int) string {
	if width <= 0 {
		return ""
	}

	ch := "─"
	if t.ascii {
		ch = "-"
	}

	return t.subtle.Render(strings.Repeat(ch, width))
}

func (t theme) severityBadge(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case sevHigh:
		return t.sevHighPill.Render("[HIGH]")
	case sevMedium:
		return t.sevMedPill.Render("[MED ]")
	default:
		return t.sevLowPill.Render("[LOW ]")
	}
}

func (t theme) agentTag(ag model.AgentType, width int) string {
	txt := padRight(truncWidth(string(ag), width, t.ascii), width)
	if st, ok := t.agentStyles[ag]; ok {
		return st.Render(txt)
	}

	return t.muted.Render(txt)
}

func (t theme) proportionBar(ratio float64, width int, isWaste bool) string {
	if width <= 0 {
		return ""
	}

	if ratio < 0 {
		ratio = 0
	}

	if ratio > 1 {
		ratio = 1
	}

	filled := int(ratio*float64(width) + 0.5)
	if ratio > 0 && filled == 0 {
		filled = 1
	}

	if filled > width {
		filled = width
	}

	empty := width - filled

	fillGlyph, emptyGlyph := "█", "░"
	if t.ascii {
		fillGlyph, emptyGlyph = "#", "."
	}

	fillStyle := t.barFill
	if isWaste {
		fillStyle = t.barWaste
	}

	var b strings.Builder
	if filled > 0 {
		b.WriteString(fillStyle.Render(strings.Repeat(fillGlyph, filled)))
	}

	if empty > 0 {
		b.WriteString(t.barTrack.Render(strings.Repeat(emptyGlyph, empty)))
	}

	return b.String()
}

func (t theme) sparkline(values []float64, maxBars int) string {
	if len(values) == 0 || maxBars <= 0 {
		return ""
	}

	if len(values) > maxBars {
		values = values[len(values)-maxBars:]
	}

	maxVal := 0.0
	for _, v := range values {
		if v > maxVal {
			maxVal = v
		}
	}

	levels := []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}
	if t.ascii {
		levels = []string{"_", ".", "-", ":", "=", "+", "*", "#"}
	}

	var b strings.Builder
	for _, v := range values {
		if maxVal <= 0 || v <= 0 {
			b.WriteString(t.barTrack.Render(levels[0]))
			continue
		}

		idx := min(max(int((v/maxVal)*float64(len(levels)-1)), 0), len(levels)-1)

		b.WriteString(t.barFill.Render(levels[idx]))
	}

	return b.String()
}

// sanitizeText removes terminal control characters and collapses whitespace
// so untrusted repo/branch/title metadata cannot inject escape sequences or newlines.
func sanitizeText(s string) string {
	if s == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(s))

	inCSI := false

	for _, r := range s {
		if r == '\x1b' {
			inCSI = true
			continue
		}

		if inCSI {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '~' {
				inCSI = false
			}

			continue
		}

		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}

		if unicode.IsControl(r) {
			continue
		}

		b.WriteRune(r)
	}

	return strings.TrimSpace(b.String())
}

// truncWidth truncates a plain string so its terminal display cell width is <= maxCells.
func truncWidth(s string, maxCells int, ascii bool) string {
	s = sanitizeText(s)
	if maxCells <= 0 {
		return ""
	}

	if lipgloss.Width(s) <= maxCells {
		return s
	}

	ellipsis := "…"
	if ascii {
		ellipsis = "..."
	}

	ellW := lipgloss.Width(ellipsis)
	if maxCells <= ellW {
		var b strings.Builder
		for _, r := range s {
			cand := b.String() + string(r)
			if lipgloss.Width(cand) > maxCells {
				break
			}

			b.WriteRune(r)
		}

		return b.String()
	}

	target := maxCells - ellW

	var b strings.Builder
	for _, r := range s {
		cand := b.String() + string(r)
		if lipgloss.Width(cand) > target {
			break
		}

		b.WriteRune(r)
	}

	return b.String() + ellipsis
}

// truncMiddle truncates long paths from the middle so both root and leaf stay legible.
func truncMiddle(s string, maxCells int, ascii bool) string {
	s = sanitizeText(s)
	if maxCells <= 0 {
		return ""
	}

	if lipgloss.Width(s) <= maxCells {
		return s
	}

	ellipsis := "…"
	if ascii {
		ellipsis = "..."
	}

	ellW := lipgloss.Width(ellipsis)
	if maxCells <= ellW+4 {
		return truncWidth(s, maxCells, ascii)
	}

	runes := []rune(s)
	budget := maxCells - ellW
	leftBudget := budget / 3
	rightBudget := budget - leftBudget

	var left strings.Builder
	for _, r := range runes {
		cand := left.String() + string(r)
		if lipgloss.Width(cand) > leftBudget {
			break
		}

		left.WriteRune(r)
	}

	var rightRunes []rune
	rightW := 0

	for _, r := range slices.Backward(runes) {
		rw := lipgloss.Width(string(r))
		if rightW+rw > rightBudget {
			break
		}

		rightW += rw
		rightRunes = append(rightRunes, r)
	}

	for i, j := 0, len(rightRunes)-1; i < j; i, j = i+1, j-1 {
		rightRunes[i], rightRunes[j] = rightRunes[j], rightRunes[i]
	}

	return left.String() + ellipsis + string(rightRunes)
}

func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}

	cw := lipgloss.Width(s)
	if cw >= width {
		return s
	}

	return s + strings.Repeat(" ", width-cw)
}

func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}

	cw := lipgloss.Width(s)
	if cw >= width {
		return s
	}

	return strings.Repeat(" ", width-cw) + s
}

func wrapWords(s string, width int, ascii bool) []string {
	s = sanitizeText(s)
	if width <= 4 {
		return []string{truncWidth(s, width, ascii)}
	}

	if s == "" {
		return nil
	}

	words := strings.Fields(s)
	if len(words) == 0 {
		return nil
	}

	lines := make([]string, 0, 2)
	cur := truncWidth(words[0], width, ascii)

	for _, w := range words[1:] {
		cand := cur + " " + w
		if lipgloss.Width(cand) <= width {
			cur = cand
			continue
		}

		lines = append(lines, cur)
		cur = truncWidth(w, width, ascii)
	}

	lines = append(lines, cur)

	return lines
}
