// Package export generates strictly metadata-only client billing statements in CSV, Markdown, and HTML.
package export

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

// Format identifies a supported report export output format.
type Format string

const (
	// FormatCSV renders spreadsheet-safe CSV line items.
	FormatCSV Format = "csv"
	// FormatMarkdown renders a GitHub-flavored Markdown billing report.
	FormatMarkdown Format = "markdown"
	// FormatHTML renders a print/PDF-ready standalone HTML invoice.
	FormatHTML Format = "html"
)

const (
	defaultCurrency  = "USD"
	maxMarkupPercent = 1000.0
)

var (
	// ErrUnsupportedFormat indicates an unrecognized export format was requested.
	ErrUnsupportedFormat = errors.New("unsupported export format")
	// ErrInvalidOptions indicates invalid export options such as negative markup.
	ErrInvalidOptions = errors.New("invalid export options")
)

// Options configures client and team billing report generation.
type Options struct {
	Format        Format
	ClientName    string
	ProjectName   string
	Currency      string
	MarkupPercent float64
	IncludeWaste  bool
	GeneratedAt   time.Time
}

// ParseFormat normalizes user-provided format names into a supported Format.
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "csv":
		return FormatCSV, nil
	case "md", "markdown":
		return FormatMarkdown, nil
	case "html", "htm":
		return FormatHTML, nil
	default:
		return "", fmt.Errorf("%w %q (supported: csv, markdown, html)", ErrUnsupportedFormat, raw)
	}
}

func (o Options) validateAndNormalize() (Options, error) {
	if o.Format == "" {
		o.Format = FormatCSV
	} else {
		f, err := ParseFormat(string(o.Format))
		if err != nil {
			return Options{}, err
		}

		o.Format = f
	}

	if math.IsNaN(o.MarkupPercent) || math.IsInf(o.MarkupPercent, 0) || o.MarkupPercent < 0 || o.MarkupPercent > maxMarkupPercent {
		return Options{}, fmt.Errorf("%w: markup percent must be between 0 and %.0f", ErrInvalidOptions, maxMarkupPercent)
	}

	cur := strings.ToUpper(strings.TrimSpace(o.Currency))
	if cur == "" {
		cur = defaultCurrency
	}

	if !isValidCurrencyCode(cur) {
		return Options{}, fmt.Errorf("%w: invalid currency code %q", ErrInvalidOptions, o.Currency)
	}

	o.Currency = cur
	o.ClientName = cleanText(o.ClientName)
	o.ProjectName = cleanText(o.ProjectName)

	return o, nil
}

func isValidCurrencyCode(cur string) bool {
	if len(cur) < 1 || len(cur) > 8 {
		return false
	}

	for i := range len(cur) {
		ch := cur[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'

		if !isUpper && !isDigit {
			return false
		}
	}

	return true
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")

	return strings.TrimSpace(s)
}

// Render generates a strictly metadata-only client/team report in the requested format.
func Render(summary model.ScanSummary, sessions []model.Session, opts Options) ([]byte, error) {
	var buf bytes.Buffer
	if err := Write(&buf, summary, sessions, opts); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// Write streams a strictly metadata-only client/team report to w.
func Write(w io.Writer, summary model.ScanSummary, sessions []model.Session, opts Options) error {
	if w == nil {
		return fmt.Errorf("%w: nil output writer", ErrInvalidOptions)
	}

	norm, err := opts.validateAndNormalize()
	if err != nil {
		return err
	}

	data := buildBillingReport(summary, sessions, norm)

	switch norm.Format {
	case FormatCSV:
		return writeCSV(w, data)
	case FormatMarkdown:
		return writeMarkdown(w, data)
	case FormatHTML:
		return writeHTML(w, data)
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedFormat, norm.Format)
	}
}

type billingReport struct {
	ClientName        string
	ProjectName       string
	Currency          string
	MarkupPercent     float64
	HasMarkup         bool
	IncludeWaste      bool
	GeneratedAt       time.Time
	GeneratedAtLabel  string
	StatementID       string
	PeriodLabel       string
	SessionCount      int
	TotalTokens       int64
	TotalLinesAdded   int
	TotalLinesRemoved int
	CostPer100LOC     float64
	CacheHitPct       float64
	BaseTotal         float64
	MarkupTotal       float64
	BillableTotal     float64
	WasteTotal        float64
	WastePct          float64
	Repos             []repoRow
	Agents            []agentRow
	Sessions          []sessionRow
}

type repoRow struct {
	RepoName    string
	Sessions    int
	TopAgent    string
	LinesAdded  int
	LinesRemove int
	BaseCost    float64
	MarkupCost  float64
	Billable    float64
	WasteCost   float64
}

type agentRow struct {
	Agent      string
	Sessions   int
	Tokens     int64
	BaseCost   float64
	MarkupCost float64
	Billable   float64
	WasteCost  float64
}

type sessionRow struct {
	ID            string
	DateUTC       string
	DurationSec   int64
	Agent         string
	RepoName      string
	Branch        string
	Model         string
	Turns         int
	Commits       int
	LinesAdded    int
	LinesRemoved  int
	TokensInput   int64
	TokensOutput  int64
	TokensCacheRd int64
	TokensCacheWr int64
	TokensTotal   int64
	CostSource    string
	BaseCost      float64
	MarkupAmount  float64
	Billable      float64
	WasteCost     float64
	WasteSummary  string
}

func buildBillingReport(summary model.ScanSummary, sessions []model.Session, opts Options) billingReport {
	genAt := opts.GeneratedAt
	if genAt.IsZero() {
		genAt = summary.GeneratedAt
	}

	if genAt.IsZero() {
		genAt = time.Now().UTC()
	} else {
		genAt = genAt.UTC()
	}

	period := "All history"
	if summary.Days > 0 {
		period = fmt.Sprintf("Last %d days", summary.Days)
	}

	rep := billingReport{
		ClientName:       opts.ClientName,
		ProjectName:      opts.ProjectName,
		Currency:         opts.Currency,
		MarkupPercent:    opts.MarkupPercent,
		HasMarkup:        opts.MarkupPercent > 0,
		IncludeWaste:     opts.IncludeWaste,
		GeneratedAt:      genAt,
		GeneratedAtLabel: genAt.Format("2006-01-02 15:04 UTC"),
		PeriodLabel:      period,
	}

	mult := opts.MarkupPercent / 100.0
	rep.Sessions = buildSessionRows(sessions, mult)

	if summary.SessionCount > 0 || summary.TotalCostUSD > 0 || len(summary.Repos) > 0 {
		populateFromSummary(&rep, summary, mult)
	} else if len(sessions) > 0 {
		populateFromSessions(&rep, sessions, mult)
	}

	rep.MarkupTotal = rep.BaseTotal * mult
	rep.BillableTotal = rep.BaseTotal + rep.MarkupTotal
	if rep.BaseTotal > 0 {
		rep.WastePct = (rep.WasteTotal / rep.BaseTotal) * 100.0
	}

	rep.StatementID = fmt.Sprintf("DC-%s-%03d", genAt.Format("20060102"), rep.SessionCount)

	return rep
}

func buildSessionRows(sessions []model.Session, markupMult float64) []sessionRow {
	rows := make([]sessionRow, 0, len(sessions))
	for _, s := range sessions {
		base := nonNeg(s.CostUSD)
		markup := base * markupMult
		billable := base + markup
		waste := nonNeg(s.EstimatedWasteUSD)

		repo := cleanText(s.RepoName)
		if repo == "" {
			repo = "unattributed"
		}

		branch := cleanText(s.GitBranch)
		if branch == "" {
			branch = "(unknown)"
		}

		modelName := cleanText(s.PrimaryModel)
		if modelName == "" {
			modelName = "unknown"
		}

		ref := s.EndTime
		if ref.IsZero() {
			ref = s.StartTime
		}

		dt := "-"
		if !ref.IsZero() {
			dt = ref.UTC().Format("2006-01-02 15:04")
		}

		rows = append(rows, sessionRow{
			ID:            cleanText(s.ID),
			DateUTC:       dt,
			DurationSec:   max(0, s.DurationMs/1000),
			Agent:         cleanText(string(s.Agent)),
			RepoName:      repo,
			Branch:        branch,
			Model:         modelName,
			Turns:         s.TurnCount,
			Commits:       s.Commits,
			LinesAdded:    s.LinesAdded,
			LinesRemoved:  s.LinesRemoved,
			TokensInput:   s.Tokens.Input,
			TokensOutput:  s.Tokens.Output,
			TokensCacheRd: s.Tokens.CacheRead,
			TokensCacheWr: s.Tokens.CacheWrite,
			TokensTotal:   s.Tokens.Total(),
			CostSource:    cleanText(s.CostSource),
			BaseCost:      base,
			MarkupAmount:  markup,
			Billable:      billable,
			WasteCost:     waste,
			WasteSummary:  summarizeWasteSignals(s.WasteSignals),
		})
	}

	return rows
}

func populateFromSummary(rep *billingReport, sum model.ScanSummary, markupMult float64) {
	rep.SessionCount = sum.SessionCount
	rep.TotalTokens = sum.TotalTokens.Total()
	rep.TotalLinesAdded = sum.TotalLinesAdded
	rep.TotalLinesRemoved = sum.TotalLinesRemoved
	rep.CostPer100LOC = nonNeg(sum.CostPer100LOC)
	rep.CacheHitPct = sum.CacheHitRatio * 100.0
	rep.BaseTotal = nonNeg(sum.TotalCostUSD)
	rep.WasteTotal = nonNeg(sum.EstimatedWasteUSD)

	for _, r := range sum.Repos {
		base := nonNeg(r.CostUSD)
		markup := base * markupMult
		rep.Repos = append(rep.Repos, repoRow{
			RepoName:    fallbackStr(cleanText(r.RepoName), "unattributed"),
			Sessions:    r.Sessions,
			TopAgent:    cleanText(string(r.TopAgent)),
			LinesAdded:  r.LinesAdded,
			LinesRemove: r.LinesRemoved,
			BaseCost:    base,
			MarkupCost:  markup,
			Billable:    base + markup,
			WasteCost:   nonNeg(r.EstimatedWasteUSD),
		})
	}

	for _, ag := range sum.Agents {
		base := nonNeg(ag.CostUSD)
		markup := base * markupMult
		rep.Agents = append(rep.Agents, agentRow{
			Agent:      cleanText(string(ag.Agent)),
			Sessions:   ag.Sessions,
			Tokens:     ag.Tokens.Total(),
			BaseCost:   base,
			MarkupCost: markup,
			Billable:   base + markup,
			WasteCost:  nonNeg(ag.EstimatedWasteUSD),
		})
	}
}

func populateFromSessions(rep *billingReport, sessions []model.Session, markupMult float64) {
	rep.SessionCount = len(sessions)

	var totalTokens model.TokenUsage
	repoAcc := make(map[string]*repoRow)
	agentAcc := make(map[string]*agentRow)

	for _, s := range sessions {
		base := nonNeg(s.CostUSD)
		waste := nonNeg(s.EstimatedWasteUSD)

		rep.BaseTotal += base
		rep.WasteTotal += waste
		rep.TotalLinesAdded += s.LinesAdded
		rep.TotalLinesRemoved += s.LinesRemoved
		totalTokens.Add(s.Tokens)

		rName := fallbackStr(cleanText(s.RepoName), "unattributed")
		rr, ok := repoAcc[rName]
		if !ok {
			rr = &repoRow{RepoName: rName, TopAgent: cleanText(string(s.Agent))}
			repoAcc[rName] = rr
		}

		rr.Sessions++
		rr.LinesAdded += s.LinesAdded
		rr.LinesRemove += s.LinesRemoved
		rr.BaseCost += base
		rr.WasteCost += waste

		agName := fallbackStr(cleanText(string(s.Agent)), "unknown")
		ar, ok := agentAcc[agName]
		if !ok {
			ar = &agentRow{Agent: agName}
			agentAcc[agName] = ar
		}

		ar.Sessions++
		ar.Tokens += s.Tokens.Total()
		ar.BaseCost += base
		ar.WasteCost += waste
	}

	rep.TotalTokens = totalTokens.Total()
	rep.CacheHitPct = totalTokens.CacheHitRatio() * 100.0
	if loc := rep.TotalLinesAdded + rep.TotalLinesRemoved; loc > 0 {
		rep.CostPer100LOC = (rep.BaseTotal / float64(loc)) * 100.0
	}

	for _, rr := range repoAcc {
		rr.MarkupCost = rr.BaseCost * markupMult
		rr.Billable = rr.BaseCost + rr.MarkupCost
		rep.Repos = append(rep.Repos, *rr)
	}

	sort.Slice(rep.Repos, func(i, j int) bool {
		return rep.Repos[i].BaseCost > rep.Repos[j].BaseCost
	})

	for _, ar := range agentAcc {
		ar.MarkupCost = ar.BaseCost * markupMult
		ar.Billable = ar.BaseCost + ar.MarkupCost
		rep.Agents = append(rep.Agents, *ar)
	}

	sort.Slice(rep.Agents, func(i, j int) bool {
		return rep.Agents[i].BaseCost > rep.Agents[j].BaseCost
	})
}

func summarizeWasteSignals(signals []model.WasteSignal) string {
	if len(signals) == 0 {
		return ""
	}

	parts := make([]string, 0, len(signals))
	for _, sig := range signals {
		parts = append(parts, fmt.Sprintf("[%s] %s", strings.ToUpper(cleanText(sig.Severity)), cleanText(sig.Title)))
	}

	return strings.Join(parts, "; ")
}

func writeCSV(w io.Writer, rep billingReport) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeaders(rep.IncludeWaste)); err != nil {
		return fmt.Errorf("writing csv header: %w", err)
	}

	if len(rep.Sessions) == 0 && (rep.SessionCount > 0 || rep.BaseTotal > 0) {
		if err := cw.Write(csvSummaryRow(rep)); err != nil {
			return fmt.Errorf("writing csv summary row: %w", err)
		}
	}

	for _, s := range rep.Sessions {
		if err := cw.Write(csvSessionRow(rep, s)); err != nil {
			return fmt.Errorf("writing csv row: %w", err)
		}
	}

	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("flushing csv: %w", err)
	}

	return nil
}

func csvHeaders(includeWaste bool) []string {
	headers := []string{
		"record_type",
		"client",
		"project",
		"currency",
		"session_id",
		"date_utc",
		"duration_sec",
		"agent",
		"repo",
		"branch",
		"model",
		"turns",
		"commits",
		"lines_added",
		"lines_removed",
		"tokens_input",
		"tokens_output",
		"tokens_cache_read",
		"tokens_cache_write",
		"tokens_total",
		"cost_source",
		"base_cost",
		"markup_pct",
		"markup_amount",
		"billable_amount",
	}

	if includeWaste {
		headers = append(headers, "estimated_waste", "waste_signals")
	}

	return headers
}

func csvSummaryRow(rep billingReport) []string {
	row := []string{
		"summary",
		sanitizeCSVCell(rep.ClientName),
		sanitizeCSVCell(rep.ProjectName),
		sanitizeCSVCell(rep.Currency),
		"",
		sanitizeCSVCell(rep.GeneratedAt.Format("2006-01-02 15:04")),
		"0",
		"",
		"",
		"",
		"",
		"0",
		"0",
		strconv.Itoa(rep.TotalLinesAdded),
		strconv.Itoa(rep.TotalLinesRemoved),
		"0",
		"0",
		"0",
		"0",
		strconv.FormatInt(rep.TotalTokens, 10),
		"aggregate",
		formatCSVDecimal(rep.BaseTotal),
		formatCSVDecimal(rep.MarkupPercent),
		formatCSVDecimal(rep.MarkupTotal),
		formatCSVDecimal(rep.BillableTotal),
	}

	if rep.IncludeWaste {
		row = append(row, formatCSVDecimal(rep.WasteTotal), "")
	}

	return row
}

func csvSessionRow(rep billingReport, s sessionRow) []string {
	row := []string{
		"session",
		sanitizeCSVCell(rep.ClientName),
		sanitizeCSVCell(rep.ProjectName),
		sanitizeCSVCell(rep.Currency),
		sanitizeCSVCell(s.ID),
		sanitizeCSVCell(s.DateUTC),
		strconv.FormatInt(s.DurationSec, 10),
		sanitizeCSVCell(s.Agent),
		sanitizeCSVCell(s.RepoName),
		sanitizeCSVCell(s.Branch),
		sanitizeCSVCell(s.Model),
		strconv.Itoa(s.Turns),
		strconv.Itoa(s.Commits),
		strconv.Itoa(s.LinesAdded),
		strconv.Itoa(s.LinesRemoved),
		strconv.FormatInt(s.TokensInput, 10),
		strconv.FormatInt(s.TokensOutput, 10),
		strconv.FormatInt(s.TokensCacheRd, 10),
		strconv.FormatInt(s.TokensCacheWr, 10),
		strconv.FormatInt(s.TokensTotal, 10),
		sanitizeCSVCell(s.CostSource),
		formatCSVDecimal(s.BaseCost),
		formatCSVDecimal(rep.MarkupPercent),
		formatCSVDecimal(s.MarkupAmount),
		formatCSVDecimal(s.Billable),
	}

	if rep.IncludeWaste {
		row = append(row, formatCSVDecimal(s.WasteCost), sanitizeCSVCell(s.WasteSummary))
	}

	return row
}

// sanitizeCSVCell defends spreadsheet exports against formula injection
// (=, +, -, @, tab, CR) even when preceded by whitespace.
func sanitizeCSVCell(s string) string {
	s = cleanText(s)
	if s == "" {
		return ""
	}

	trimmed := strings.TrimLeft(s, " \t\r\n")
	if isCSVFormulaPrefix(s[0]) || (trimmed != "" && isCSVFormulaPrefix(trimmed[0])) {
		return "'" + s
	}

	return s
}

func isCSVFormulaPrefix(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func formatCSVDecimal(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		v = 0
	}

	return fmt.Sprintf("%.4f", v)
}

func writeMarkdown(w io.Writer, rep billingReport) error {
	var b strings.Builder

	b.WriteString("# AI Coding Agent Billing Report\n\n")

	if rep.ClientName != "" {
		fmt.Fprintf(&b, "- **Client:** %s\n", sanitizeMarkdownCell(rep.ClientName))
	}

	if rep.ProjectName != "" {
		fmt.Fprintf(&b, "- **Project:** %s\n", sanitizeMarkdownCell(rep.ProjectName))
	}

	fmt.Fprintf(&b, "- **Statement ID:** `%s`\n", rep.StatementID)
	fmt.Fprintf(&b, "- **Period:** %s\n", rep.PeriodLabel)
	fmt.Fprintf(&b, "- **Generated:** %s\n", rep.GeneratedAtLabel)
	fmt.Fprintf(&b, "- **Currency:** %s\n", rep.Currency)

	if rep.HasMarkup {
		fmt.Fprintf(&b, "- **Agency Pass-Through Markup:** %.2f%%\n", rep.MarkupPercent)
	}

	b.WriteString("\n## Billing Summary\n\n")
	b.WriteString("| Metric | Value |\n")
	b.WriteString("| :--- | :--- |\n")
	fmt.Fprintf(&b, "| **Sessions** | %d |\n", rep.SessionCount)
	fmt.Fprintf(&b, "| **Lines Changed** | `+%d / -%d` |\n", rep.TotalLinesAdded, rep.TotalLinesRemoved)
	fmt.Fprintf(&b, "| **Total Tokens** | %s |\n", formatTokens(rep.TotalTokens))
	fmt.Fprintf(&b, "| **Cache Hit Rate** | %.1f%% |\n", rep.CacheHitPct)
	fmt.Fprintf(&b, "| **Base AI Spend** | %s |\n", formatMoney(rep.BaseTotal, rep.Currency))

	if rep.HasMarkup {
		fmt.Fprintf(&b, "| **Markup (%.2f%%)** | %s |\n", rep.MarkupPercent, formatMoney(rep.MarkupTotal, rep.Currency))
	}

	fmt.Fprintf(&b, "| **Total Billable** | **%s** |\n", formatMoney(rep.BillableTotal, rep.Currency))

	if rep.IncludeWaste {
		fmt.Fprintf(&b, "| **Est. Runaway Waste** | %s (%.1f%%) |\n", formatMoney(rep.WasteTotal, rep.Currency), rep.WastePct)
	}

	if len(rep.Repos) > 0 {
		b.WriteString("\n## Breakdown by Repository\n\n")
		b.WriteString("| Repository | Sessions | Top Agent | Lines +/- | Base | Billable |\n")
		b.WriteString("| :--- | ---: | :--- | :--- | ---: | ---: |\n")

		for _, r := range rep.Repos {
			fmt.Fprintf(&b, "| %s | %d | %s | `+%d/-%d` | %s | %s |\n",
				sanitizeMarkdownCell(r.RepoName), r.Sessions, sanitizeMarkdownCell(r.TopAgent),
				r.LinesAdded, r.LinesRemove, formatMoney(r.BaseCost, rep.Currency), formatMoney(r.Billable, rep.Currency))
		}
	}

	if len(rep.Agents) > 0 {
		b.WriteString("\n## Breakdown by Agent\n\n")
		b.WriteString("| Agent | Sessions | Tokens | Base | Billable |\n")
		b.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")

		for _, ag := range rep.Agents {
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %s |\n",
				sanitizeMarkdownCell(ag.Agent), ag.Sessions, formatTokens(ag.Tokens),
				formatMoney(ag.BaseCost, rep.Currency), formatMoney(ag.Billable, rep.Currency))
		}
	}

	if len(rep.Sessions) > 0 {
		b.WriteString("\n## Session Line Items\n\n")
		if rep.IncludeWaste {
			b.WriteString("| Date (UTC) | Session | Agent | Repository | Branch | Model | Lines +/- | Base | Billable | Waste | Signals |\n")
			b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: | ---: | ---: | :--- |\n")
		} else {
			b.WriteString("| Date (UTC) | Session | Agent | Repository | Branch | Model | Lines +/- | Base | Billable |\n")
			b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: | ---: |\n")
		}

		for _, s := range rep.Sessions {
			if rep.IncludeWaste {
				fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %s | `+%d/-%d` | %s | %s | %s | %s |\n",
					sanitizeMarkdownCell(s.DateUTC), sanitizeMarkdownCell(s.ID), sanitizeMarkdownCell(s.Agent),
					sanitizeMarkdownCell(s.RepoName), sanitizeMarkdownCell(s.Branch), sanitizeMarkdownCell(s.Model),
					s.LinesAdded, s.LinesRemoved, formatMoney(s.BaseCost, rep.Currency), formatMoney(s.Billable, rep.Currency),
					formatMoney(s.WasteCost, rep.Currency), sanitizeMarkdownCell(s.WasteSummary))
			} else {
				fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %s | `+%d/-%d` | %s | %s |\n",
					sanitizeMarkdownCell(s.DateUTC), sanitizeMarkdownCell(s.ID), sanitizeMarkdownCell(s.Agent),
					sanitizeMarkdownCell(s.RepoName), sanitizeMarkdownCell(s.Branch), sanitizeMarkdownCell(s.Model),
					s.LinesAdded, s.LinesRemoved, formatMoney(s.BaseCost, rep.Currency), formatMoney(s.Billable, rep.Currency))
			}
		}
	}

	b.WriteString("\n---\n*Metadata-only statement generated locally by `gitspend`. Zero prompt text or source code stored or transmitted.*\n")

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing markdown report: %w", err)
	}

	return nil
}

func sanitizeMarkdownCell(s string) string {
	s = cleanText(s)
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "`", "'")

	return s
}

var invoiceTmpl = template.Must(template.New("invoice").Funcs(template.FuncMap{
	"money":  formatMoney,
	"tokens": formatTokens,
	"pct": func(v float64) string {
		return fmt.Sprintf("%.1f%%", v)
	},
	"markupPct": func(v float64) string {
		return fmt.Sprintf("%.2f%%", v)
	},
}).Parse(invoiceHTMLTemplate))

func writeHTML(w io.Writer, rep billingReport) error {
	if err := invoiceTmpl.Execute(w, rep); err != nil {
		return fmt.Errorf("rendering html invoice: %w", err)
	}

	return nil
}

func formatMoney(v float64, cur string) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		v = 0
	}

	sym := currencySymbol(cur)
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("%s%.4f", sym, v)
	}

	return fmt.Sprintf("%s%.2f", sym, v)
}

func currencySymbol(cur string) string {
	switch strings.ToUpper(cur) {
	case "USD":
		return "$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "JPY":
		return "¥"
	case "TRY":
		return "₺"
	default:
		return cur + " "
	}
}

func formatTokens(n int64) string {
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

func nonNeg(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}

	return v
}

func fallbackStr(val, fb string) string {
	if val == "" {
		return fb
	}

	return val
}

const invoiceHTMLTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>AI Usage Invoice{{if .ClientName}} — {{.ClientName}}{{end}}{{if .ProjectName}} ({{.ProjectName}}){{end}}</title>
  <style>
    :root {
      --bg: #f1f5f9;
      --paper: #ffffff;
      --ink: #0f172a;
      --muted: #475569;
      --subtle: #64748b;
      --border: #e2e8f0;
      --border-strong: #cbd5e1;
      --accent: #0f4c81;
      --accent-soft: #eff6ff;
      --warn: #b45309;
      --warn-bg: #fffbeb;
      --font: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
      --mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      padding: 28px 18px;
      background: var(--bg);
      color: var(--ink);
      font-family: var(--font);
      font-size: 13px;
      line-height: 1.45;
      -webkit-font-smoothing: antialiased;
    }
    .no-print {
      max-width: 960px;
      margin: 0 auto 12px auto;
      padding: 10px 14px;
      background: #e2e8f0;
      color: #1e293b;
      border-radius: 6px;
      font-size: 12px;
      display: flex;
      justify-content: space-between;
      align-items: center;
    }
    .sheet {
      max-width: 960px;
      margin: 0 auto;
      background: var(--paper);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 34px 38px;
      box-shadow: 0 4px 20px rgba(15, 23, 42, 0.06);
    }
    .header {
      display: flex;
      justify-content: space-between;
      align-items: flex-start;
      gap: 24px;
      padding-bottom: 22px;
      border-bottom: 2px solid var(--ink);
      margin-bottom: 22px;
    }
    .brand-tag {
      display: inline-block;
      font-family: var(--mono);
      font-size: 11px;
      font-weight: 700;
      letter-spacing: 0.08em;
      text-transform: uppercase;
      color: var(--accent);
      background: var(--accent-soft);
      padding: 3px 8px;
      border-radius: 4px;
      margin-bottom: 8px;
    }
    h1 {
      margin: 0;
      font-size: 24px;
      font-weight: 700;
      letter-spacing: -0.02em;
    }
    .subtitle {
      margin: 4px 0 0 0;
      color: var(--muted);
      font-size: 13px;
    }
    .meta-grid {
      text-align: right;
      font-size: 12px;
      color: var(--muted);
    }
    .meta-grid div { margin-bottom: 3px; }
    .meta-grid strong { color: var(--ink); font-weight: 600; }
    .bill-parties {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
      gap: 16px;
      margin-bottom: 22px;
      padding: 14px 16px;
      background: #f8fafc;
      border: 1px solid var(--border);
      border-radius: 6px;
    }
    .party-label {
      font-size: 10px;
      font-weight: 700;
      text-transform: uppercase;
      letter-spacing: 0.06em;
      color: var(--subtle);
      margin-bottom: 4px;
    }
    .party-val {
      font-size: 14px;
      font-weight: 600;
      color: var(--ink);
    }
    .kpis {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(165px, 1fr));
      gap: 12px;
      margin-bottom: 24px;
    }
    .kpi {
      border: 1px solid var(--border);
      border-radius: 6px;
      padding: 12px 14px;
      background: #fff;
    }
    .kpi.primary {
      border-color: var(--accent);
      background: var(--accent-soft);
    }
    .kpi-label {
      font-size: 11px;
      color: var(--muted);
      text-transform: uppercase;
      letter-spacing: 0.04em;
    }
    .kpi-val {
      margin-top: 4px;
      font-size: 20px;
      font-weight: 700;
      font-family: var(--mono);
      font-variant-numeric: tabular-nums;
    }
    .kpi-sub {
      margin-top: 2px;
      font-size: 11px;
      color: var(--subtle);
    }
    h2 {
      font-size: 13px;
      font-weight: 700;
      text-transform: uppercase;
      letter-spacing: 0.05em;
      color: var(--muted);
      margin: 24px 0 8px 0;
    }
    table {
      width: 100%;
      border-collapse: collapse;
      margin-bottom: 16px;
      font-size: 12px;
    }
    th {
      text-align: left;
      padding: 8px 8px;
      border-bottom: 2px solid var(--border-strong);
      color: var(--muted);
      font-size: 11px;
      font-weight: 700;
      text-transform: uppercase;
      letter-spacing: 0.04em;
    }
    td {
      padding: 7px 8px;
      border-bottom: 1px solid var(--border);
      vertical-align: top;
    }
    .num {
      text-align: right;
      font-family: var(--mono);
      font-variant-numeric: tabular-nums;
      white-space: nowrap;
    }
    .mono {
      font-family: var(--mono);
      font-size: 11px;
    }
    .totals-box {
      margin-top: 14px;
      margin-left: auto;
      max-width: 340px;
      border: 1px solid var(--border-strong);
      border-radius: 6px;
      padding: 12px 16px;
      background: #f8fafc;
    }
    .total-row {
      display: flex;
      justify-content: space-between;
      padding: 4px 0;
      font-size: 13px;
    }
    .total-row.grand {
      margin-top: 6px;
      padding-top: 8px;
      border-top: 2px solid var(--ink);
      font-size: 16px;
      font-weight: 700;
    }
    .waste-badge {
      display: inline-block;
      padding: 2px 6px;
      border-radius: 4px;
      font-size: 11px;
      background: var(--warn-bg);
      color: var(--warn);
      border: 1px solid #fde68a;
    }
    .footer {
      margin-top: 28px;
      padding-top: 12px;
      border-top: 1px solid var(--border);
      font-size: 11px;
      color: var(--subtle);
      display: flex;
      justify-content: space-between;
      gap: 12px;
      flex-wrap: wrap;
    }
    @page {
      size: A4;
      margin: 13mm 14mm;
    }
    @media print {
      body {
        background: #ffffff;
        padding: 0;
        print-color-adjust: exact;
        -webkit-print-color-adjust: exact;
      }
      .no-print { display: none !important; }
      .sheet {
        max-width: none;
        border: none;
        border-radius: 0;
        box-shadow: none;
        padding: 0;
      }
      thead { display: table-header-group; }
      tr { break-inside: avoid; }
    }
  </style>
</head>
<body>
  <div class="no-print">
    <span>Print-ready AI engineering billing statement generated locally by <strong>gitspend</strong>.</span>
    <span>Tip: Use <strong>Print &rarr; Save as PDF</strong> to issue a client PDF.</span>
  </div>
  <main class="sheet">
    <header class="header">
      <div>
        <div class="brand-tag">gitspend · Billing Statement</div>
        <h1>AI Coding Agent Usage Invoice</h1>
        <p class="subtitle">Git-attributed token spend and engineering output summary</p>
      </div>
      <div class="meta-grid">
        <div>Statement ID: <strong class="mono">{{.StatementID}}</strong></div>
        <div>Period: <strong>{{.PeriodLabel}}</strong></div>
        <div>Generated: <strong>{{.GeneratedAtLabel}}</strong></div>
        <div>Currency: <strong>{{.Currency}}</strong></div>
      </div>
    </header>

    <section class="bill-parties">
      <div>
        <div class="party-label">Bill To / Client</div>
        <div class="party-val">{{if .ClientName}}{{.ClientName}}{{else}}Internal Engineering / Unassigned{{end}}</div>
      </div>
      <div>
        <div class="party-label">Project / Engagement</div>
        <div class="party-val">{{if .ProjectName}}{{.ProjectName}}{{else}}AI-Assisted Software Delivery{{end}}</div>
      </div>
      <div>
        <div class="party-label">Billing Terms</div>
        <div class="party-val">{{if .HasMarkup}}Pass-through + {{markupPct .MarkupPercent}} markup{{else}}Direct pass-through (0% markup){{end}}</div>
      </div>
    </section>

    <section class="kpis">
      <div class="kpi primary">
        <div class="kpi-label">Total Billable</div>
        <div class="kpi-val">{{money .BillableTotal .Currency}}</div>
        <div class="kpi-sub">{{.Currency}} statement total</div>
      </div>
      <div class="kpi">
        <div class="kpi-label">Base AI Spend</div>
        <div class="kpi-val">{{money .BaseTotal .Currency}}</div>
        <div class="kpi-sub">{{if .HasMarkup}}Markup: {{money .MarkupTotal .Currency}}{{else}}At cost{{end}}</div>
      </div>
      <div class="kpi">
        <div class="kpi-label">Sessions &amp; Output</div>
        <div class="kpi-val">{{.SessionCount}}</div>
        <div class="kpi-sub">+{{.TotalLinesAdded}} / -{{.TotalLinesRemoved}} LOC</div>
      </div>
      <div class="kpi">
        <div class="kpi-label">Tokens &amp; Cache</div>
        <div class="kpi-val">{{tokens .TotalTokens}}</div>
        <div class="kpi-sub">Cache hit {{pct .CacheHitPct}}</div>
      </div>
      {{if .IncludeWaste}}
      <div class="kpi">
        <div class="kpi-label">Est. Loop Waste</div>
        <div class="kpi-val">{{money .WasteTotal .Currency}}</div>
        <div class="kpi-sub">{{pct .WastePct}} of base spend</div>
      </div>
      {{end}}
    </section>

    {{if .Repos}}
    <h2>Repository Attribution</h2>
    <table>
      <thead>
        <tr>
          <th>Repository</th>
          <th class="num">Sessions</th>
          <th>Primary Agent</th>
          <th class="num">Lines +/-</th>
          <th class="num">Base Cost</th>
          <th class="num">Billable</th>
        </tr>
      </thead>
      <tbody>
        {{range .Repos}}
        <tr>
          <td><strong>{{.RepoName}}</strong></td>
          <td class="num">{{.Sessions}}</td>
          <td class="mono">{{.TopAgent}}</td>
          <td class="num">+{{.LinesAdded}} / -{{.LinesRemove}}</td>
          <td class="num">{{money .BaseCost $.Currency}}</td>
          <td class="num"><strong>{{money .Billable $.Currency}}</strong></td>
        </tr>
        {{end}}
      </tbody>
    </table>
    {{end}}

    {{if .Sessions}}
    <h2>Session Line Items</h2>
    <table>
      <thead>
        <tr>
          <th>Date (UTC)</th>
          <th>Session</th>
          <th>Agent</th>
          <th>Repository / Branch</th>
          <th>Model</th>
          <th class="num">Tokens</th>
          <th class="num">Lines +/-</th>
          <th class="num">Base</th>
          <th class="num">Billable</th>
          {{if .IncludeWaste}}<th>Waste</th>{{end}}
        </tr>
      </thead>
      <tbody>
        {{range .Sessions}}
        <tr>
          <td class="mono">{{.DateUTC}}</td>
          <td class="mono">{{.ID}}</td>
          <td class="mono">{{.Agent}}</td>
          <td><strong>{{.RepoName}}</strong> <span class="mono">({{.Branch}})</span></td>
          <td class="mono">{{.Model}}</td>
          <td class="num">{{tokens .TokensTotal}}</td>
          <td class="num">+{{.LinesAdded}}/-{{.LinesRemoved}}</td>
          <td class="num">{{money .BaseCost $.Currency}}</td>
          <td class="num"><strong>{{money .Billable $.Currency}}</strong></td>
          {{if $.IncludeWaste}}
          <td>
            {{if gt .WasteCost 0.0}}
              <span class="waste-badge">{{money .WasteCost $.Currency}}</span>
            {{else}}
              -
            {{end}}
          </td>
          {{end}}
        </tr>
        {{end}}
      </tbody>
    </table>
    {{end}}

    <section class="totals-box">
      <div class="total-row">
        <span>Base AI Spend</span>
        <span class="mono">{{money .BaseTotal .Currency}}</span>
      </div>
      {{if .HasMarkup}}
      <div class="total-row">
        <span>Agency Markup ({{markupPct .MarkupPercent}})</span>
        <span class="mono">{{money .MarkupTotal .Currency}}</span>
      </div>
      {{end}}
      <div class="total-row grand">
        <span>Total Billable ({{.Currency}})</span>
        <span class="mono">{{money .BillableTotal .Currency}}</span>
      </div>
    </section>

    <footer class="footer">
      <span>Metadata-only statement generated locally by gitspend.</span>
      <span>Zero prompt text or source code stored or transmitted.</span>
    </footer>
  </main>
</body>
</html>
`
