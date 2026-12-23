// Package export generates strictly metadata-only client AI spend statements in CSV, Markdown, and HTML.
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
	"github.com/voidvenom/gitspend/internal/sanitize"
)

// Format identifies a supported report export output format.
type Format string

const (
	// FormatCSV renders spreadsheet-safe CSV summary, repository, and session line items.
	FormatCSV Format = "csv"
	// FormatMarkdown renders a GitHub-flavored Markdown client AI spend statement.
	FormatMarkdown Format = "markdown"
	// FormatHTML renders a print-ready standalone HTML client AI spend statement (save to PDF via browser print).
	FormatHTML Format = "html"
)

const (
	defaultCurrency  = "USD"
	maxMarkupPercent = 1000.0
	dateLayout       = "2006-01-02"
	dateTimeLayout   = "2006-01-02 15:04"
	unattributedRepo = "unattributed"
	unknownLabel     = "unknown"
)

var (
	// ErrUnsupportedFormat indicates an unrecognized export format was requested.
	ErrUnsupportedFormat = errors.New("unsupported export format")
	// ErrInvalidOptions indicates invalid export options such as negative markup or unsupported preview format.
	ErrInvalidOptions = errors.New("invalid export options")
	// ErrInvalidDateRange indicates malformed YYYY-MM-DD bounds or an inverted date range (from > to).
	ErrInvalidDateRange = errors.New("invalid date range")
)

// DateRange represents an inclusive calendar date filter resolved in a specific time.Location.
// Start is inclusive (00:00:00 in Location on From) and End is exclusive (00:00:00 in Location on To+1 day).
type DateRange struct {
	From     string
	To       string
	Start    time.Time
	End      time.Time
	Location *time.Location
}

// ParseDateRange parses optional YYYY-MM-DD calendar date bounds in loc (defaulting to time.Local if nil).
// From is inclusive starting at 00:00:00 local time on that date.
// To covers the entire calendar day using an exclusive upper bound at 00:00:00 on the following day in loc,
// which handles 23-hour and 25-hour DST transitions accurately.
func ParseDateRange(fromStr, toStr string, loc *time.Location) (DateRange, error) {
	if loc == nil {
		loc = time.Local
	}

	dr := DateRange{Location: loc}
	fromTrim := strings.TrimSpace(fromStr)
	toTrim := strings.TrimSpace(toStr)

	var (
		fromY, toY int
		fromM, toM time.Month
		fromD, toD int
		err        error
	)

	if fromTrim != "" {
		fromY, fromM, fromD, err = parseStrictDate(fromTrim)
		if err != nil {
			return DateRange{}, fmt.Errorf("%w: invalid --from date %q (expected YYYY-MM-DD): %w", ErrInvalidDateRange, fromStr, err)
		}

		dr.From = fromTrim
		dr.Start = time.Date(fromY, fromM, fromD, 0, 0, 0, 0, loc)
	}

	if toTrim != "" {
		toY, toM, toD, err = parseStrictDate(toTrim)
		if err != nil {
			return DateRange{}, fmt.Errorf("%w: invalid --to date %q (expected YYYY-MM-DD): %w", ErrInvalidDateRange, toStr, err)
		}

		dr.To = toTrim
		dr.End = time.Date(toY, toM, toD+1, 0, 0, 0, 0, loc)
	}

	if dr.From != "" && dr.To != "" && dr.From > dr.To {
		return DateRange{}, fmt.Errorf("%w: --from (%s) must not be after --to (%s)", ErrInvalidDateRange, dr.From, dr.To)
	}

	return dr, nil
}

func parseStrictDate(s string) (int, time.Month, int, error) {
	if len(s) != len(dateLayout) || s[4] != '-' || s[7] != '-' {
		return 0, 0, 0, errors.New("must match YYYY-MM-DD")
	}

	for i := range len(s) {
		if i == 4 || i == 7 {
			continue
		}

		if s[i] < '0' || s[i] > '9' {
			return 0, 0, 0, errors.New("must contain ASCII digits")
		}
	}

	parsed, err := time.Parse(dateLayout, s)
	if err != nil {
		return 0, 0, 0, err
	}

	if parsed.Format(dateLayout) != s {
		return 0, 0, 0, errors.New("non-canonical calendar date")
	}

	y, m, d := parsed.Date()
	return y, m, d, nil
}

// IsZero reports whether neither lower nor upper calendar bounds are configured.
func (dr DateRange) IsZero() bool {
	return dr.Start.IsZero() && dr.End.IsZero()
}

// Contains reports whether t falls within the configured calendar date range.
// When dr is zero, Contains returns true. When dr is active, a zero timestamp returns false.
func (dr DateRange) Contains(t time.Time) bool {
	if dr.IsZero() {
		return true
	}

	if t.IsZero() {
		return false
	}

	loc := dr.Location
	if loc == nil {
		loc = time.Local
	}

	inLoc := t.In(loc)
	if !dr.Start.IsZero() && inLoc.Before(dr.Start) {
		return false
	}

	if !dr.End.IsZero() && !inLoc.Before(dr.End) {
		return false
	}

	return true
}

// Label returns a normalized human-readable date range label, or "" when unbounded.
func (dr DateRange) Label() string {
	switch {
	case dr.From != "" && dr.To != "":
		if dr.From == dr.To {
			return dr.From
		}

		return dr.From + " to " + dr.To
	case dr.From != "":
		return "From " + dr.From
	case dr.To != "":
		return "Through " + dr.To
	default:
		return ""
	}
}

// FilterSessionsByDateRange returns sessions whose reference timestamp falls within dr.
// Each session uses EndTime when non-zero, falling back to StartTime.
func FilterSessionsByDateRange(sessions []model.Session, dr DateRange) []model.Session {
	if len(sessions) == 0 {
		return nil
	}

	if dr.IsZero() {
		out := make([]model.Session, len(sessions))
		copy(out, sessions)
		return out
	}

	out := make([]model.Session, 0, len(sessions))
	for _, s := range sessions {
		if dr.Contains(sessionRefTime(s)) {
			out = append(out, s)
		}
	}

	return out
}

func sessionRefTime(s model.Session) time.Time {
	if !s.EndTime.IsZero() {
		return s.EndTime
	}

	return s.StartTime
}

// Options configures client and team AI spend statement generation.
type Options struct {
	Format        Format
	ClientName    string
	ProjectName   string
	Issuer        string
	InvoiceID     string
	DateFrom      string
	DateTo        string
	Currency      string
	MarkupPercent float64
	IncludeWaste  bool
	Preview       bool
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

	if o.Preview && o.Format != FormatHTML {
		return Options{}, fmt.Errorf("%w: preview mode is only supported for html format (got %s)", ErrInvalidOptions, o.Format)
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

	if strings.TrimSpace(o.DateFrom) != "" || strings.TrimSpace(o.DateTo) != "" {
		dr, err := ParseDateRange(o.DateFrom, o.DateTo, time.UTC)
		if err != nil {
			return Options{}, fmt.Errorf("%w: %w", ErrInvalidOptions, err)
		}

		o.DateFrom = dr.From
		o.DateTo = dr.To
	} else {
		o.DateFrom = ""
		o.DateTo = ""
	}

	o.Currency = cur
	o.ClientName = cleanText(o.ClientName)
	o.ProjectName = cleanText(o.ProjectName)
	o.Issuer = cleanText(o.Issuer)
	o.InvoiceID = cleanText(o.InvoiceID)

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
	return sanitize.Terminal(s)
}

// Render generates a strictly metadata-only client AI spend statement in the requested format.
func Render(summary model.ScanSummary, sessions []model.Session, opts Options) ([]byte, error) {
	var buf bytes.Buffer
	if err := Write(&buf, summary, sessions, opts); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// Write streams a strictly metadata-only client AI spend statement to w.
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
	ClientName         string
	ProjectName        string
	Issuer             string
	StatementID        string
	DateFrom           string
	DateTo             string
	PeriodLabel        string
	Currency           string
	MarkupPercent      float64
	HasMarkup          bool
	IncludeWaste       bool
	Preview            bool
	GeneratedAt        time.Time
	GeneratedAtLabel   string
	SessionCount       int
	TotalTokensInput   int64
	TotalTokensOutput  int64
	TotalTokensCacheRd int64
	TotalTokensCacheWr int64
	TotalTokens        int64
	TotalLinesAdded    int
	TotalLinesRemoved  int
	CostPer100LOC      float64
	CacheHitPct        float64
	rawBaseTotal       float64
	rawWasteTotal      float64
	BaseCents          int64
	MarkupCents        int64
	BillableCents      int64
	WasteCents         int64
	WastePct           float64
	Repos              []repoRow
	Agents             []agentRow
	Sessions           []sessionRow
}

type repoRow struct {
	RepoName      string
	Sessions      int
	TopAgent      string
	LinesAdded    int
	LinesRemove   int
	rawBase       float64
	rawWaste      float64
	BaseCents     int64
	MarkupCents   int64
	BillableCents int64
	WasteCents    int64
}

type agentRow struct {
	Agent         string
	Sessions      int
	Tokens        int64
	rawBase       float64
	rawWaste      float64
	BaseCents     int64
	MarkupCents   int64
	BillableCents int64
	WasteCents    int64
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
	rawBase       float64
	rawWaste      float64
	BaseCents     int64
	MarkupCents   int64
	BillableCents int64
	WasteCents    int64
	WasteSummary  string
}

func buildBillingReport(summary model.ScanSummary, sessions []model.Session, opts Options) billingReport {
	genAt := resolveGeneratedAt(opts.GeneratedAt, summary.GeneratedAt)
	period := resolvePeriodLabel(opts.DateFrom, opts.DateTo, summary.Days)

	rep := billingReport{
		ClientName:       opts.ClientName,
		ProjectName:      opts.ProjectName,
		Issuer:           opts.Issuer,
		DateFrom:         opts.DateFrom,
		DateTo:           opts.DateTo,
		PeriodLabel:      period,
		Currency:         opts.Currency,
		MarkupPercent:    opts.MarkupPercent,
		HasMarkup:        opts.MarkupPercent > 0,
		IncludeWaste:     opts.IncludeWaste,
		Preview:          opts.Preview,
		GeneratedAt:      genAt,
		GeneratedAtLabel: genAt.Format(dateTimeLayout + " UTC"),
	}

	rep.Sessions = buildSessionRows(sessions)

	if summary.SessionCount > 0 || summary.TotalCostUSD > 0 || len(summary.Repos) > 0 {
		populateFromSummary(&rep, summary)
	} else if len(sessions) > 0 {
		populateFromSessions(&rep, sessions)
	}

	finalizeRounding(&rep, opts.MarkupPercent)

	if opts.InvoiceID != "" {
		rep.StatementID = opts.InvoiceID
	} else {
		rep.StatementID = fmt.Sprintf("GS-%s-%03d", genAt.Format("20060102"), rep.SessionCount)
	}

	return rep
}

func resolveGeneratedAt(optTime, sumTime time.Time) time.Time {
	genAt := optTime
	if genAt.IsZero() {
		genAt = sumTime
	}

	if genAt.IsZero() {
		return time.Now().UTC()
	}

	return genAt.UTC()
}

func resolvePeriodLabel(dateFrom, dateTo string, days int) string {
	if label := (DateRange{From: dateFrom, To: dateTo}).Label(); label != "" {
		return label
	}

	if days > 0 {
		return fmt.Sprintf("Last %d days", days)
	}

	return "All history"
}

// finalizeRounding computes all rounded cent totals once so HTML, Markdown, and CSV match identically.
func finalizeRounding(rep *billingReport, markupPercent float64) {
	for i := range rep.Sessions {
		s := &rep.Sessions[i]
		s.BaseCents = toCents(s.rawBase)
		s.MarkupCents = roundPercentCents(s.BaseCents, markupPercent)
		s.BillableCents = s.BaseCents + s.MarkupCents
		s.WasteCents = toCents(s.rawWaste)
	}

	for i := range rep.Repos {
		r := &rep.Repos[i]
		r.BaseCents = toCents(r.rawBase)
		r.MarkupCents = roundPercentCents(r.BaseCents, markupPercent)
		r.BillableCents = r.BaseCents + r.MarkupCents
		r.WasteCents = toCents(r.rawWaste)
	}

	for i := range rep.Agents {
		ag := &rep.Agents[i]
		ag.BaseCents = toCents(ag.rawBase)
		ag.MarkupCents = roundPercentCents(ag.BaseCents, markupPercent)
		ag.BillableCents = ag.BaseCents + ag.MarkupCents
		ag.WasteCents = toCents(ag.rawWaste)
	}

	if len(rep.Repos) > 0 {
		var baseSum, markupSum, wasteSum int64
		for _, r := range rep.Repos {
			baseSum += r.BaseCents
			markupSum += r.MarkupCents
			wasteSum += r.WasteCents
		}

		rep.BaseCents = baseSum
		rep.MarkupCents = markupSum
		rep.BillableCents = baseSum + markupSum
		rep.WasteCents = wasteSum
	} else {
		rep.BaseCents = toCents(rep.rawBaseTotal)
		rep.MarkupCents = roundPercentCents(rep.BaseCents, markupPercent)
		rep.BillableCents = rep.BaseCents + rep.MarkupCents
		rep.WasteCents = toCents(rep.rawWasteTotal)
	}

	if rep.BaseCents > 0 {
		rep.WastePct = (float64(rep.WasteCents) / float64(rep.BaseCents)) * 100.0
	}
}

func buildSessionRows(sessions []model.Session) []sessionRow {
	rows := make([]sessionRow, 0, len(sessions))
	for _, s := range sessions {
		repo := fallbackStr(cleanText(s.RepoName), unattributedRepo)
		branch := fallbackStr(cleanText(s.GitBranch), "(unknown)")
		modelName := fallbackStr(cleanText(s.PrimaryModel), unknownLabel)

		ref := sessionRefTime(s)
		dt := "N/A"
		if !ref.IsZero() {
			dt = ref.UTC().Format(dateTimeLayout)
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
			rawBase:       nonNeg(s.CostUSD),
			rawWaste:      nonNeg(s.EstimatedWasteUSD),
			WasteSummary:  summarizeWasteSignals(s.WasteSignals),
		})
	}

	return rows
}

func populateFromSummary(rep *billingReport, sum model.ScanSummary) {
	rep.SessionCount = sum.SessionCount
	rep.TotalTokensInput = sum.TotalTokens.Input
	rep.TotalTokensOutput = sum.TotalTokens.Output
	rep.TotalTokensCacheRd = sum.TotalTokens.CacheRead
	rep.TotalTokensCacheWr = sum.TotalTokens.CacheWrite
	rep.TotalTokens = sum.TotalTokens.Total()
	rep.TotalLinesAdded = sum.TotalLinesAdded
	rep.TotalLinesRemoved = sum.TotalLinesRemoved
	rep.CostPer100LOC = nonNeg(sum.CostPer100LOC)
	rep.CacheHitPct = sum.CacheHitRatio * 100.0
	rep.rawBaseTotal = nonNeg(sum.TotalCostUSD)
	rep.rawWasteTotal = nonNeg(sum.EstimatedWasteUSD)

	for _, r := range sum.Repos {
		rep.Repos = append(rep.Repos, repoRow{
			RepoName:    fallbackStr(cleanText(r.RepoName), unattributedRepo),
			Sessions:    r.Sessions,
			TopAgent:    cleanText(string(r.TopAgent)),
			LinesAdded:  r.LinesAdded,
			LinesRemove: r.LinesRemoved,
			rawBase:     nonNeg(r.CostUSD),
			rawWaste:    nonNeg(r.EstimatedWasteUSD),
		})
	}

	for _, ag := range sum.Agents {
		rep.Agents = append(rep.Agents, agentRow{
			Agent:    cleanText(string(ag.Agent)),
			Sessions: ag.Sessions,
			Tokens:   ag.Tokens.Total(),
			rawBase:  nonNeg(ag.CostUSD),
			rawWaste: nonNeg(ag.EstimatedWasteUSD),
		})
	}
}

func populateFromSessions(rep *billingReport, sessions []model.Session) {
	rep.SessionCount = len(sessions)

	var totalTokens model.TokenUsage
	repoAcc := make(map[string]*repoRow)
	repoAgentSpend := make(map[string]map[string]float64)
	agentAcc := make(map[string]*agentRow)

	for _, s := range sessions {
		base := nonNeg(s.CostUSD)
		waste := nonNeg(s.EstimatedWasteUSD)

		rep.rawBaseTotal += base
		rep.rawWasteTotal += waste
		rep.TotalLinesAdded += s.LinesAdded
		rep.TotalLinesRemoved += s.LinesRemoved
		totalTokens.Add(s.Tokens)

		rName := fallbackStr(cleanText(s.RepoName), unattributedRepo)
		rr, ok := repoAcc[rName]
		if !ok {
			rr = &repoRow{RepoName: rName}
			repoAcc[rName] = rr
			repoAgentSpend[rName] = make(map[string]float64)
		}

		agName := fallbackStr(cleanText(string(s.Agent)), unknownLabel)
		rr.Sessions++
		rr.LinesAdded += s.LinesAdded
		rr.LinesRemove += s.LinesRemoved
		rr.rawBase += base
		rr.rawWaste += waste
		repoAgentSpend[rName][agName] += base

		ar, ok := agentAcc[agName]
		if !ok {
			ar = &agentRow{Agent: agName}
			agentAcc[agName] = ar
		}

		ar.Sessions++
		ar.Tokens += s.Tokens.Total()
		ar.rawBase += base
		ar.rawWaste += waste
	}

	rep.TotalTokensInput = totalTokens.Input
	rep.TotalTokensOutput = totalTokens.Output
	rep.TotalTokensCacheRd = totalTokens.CacheRead
	rep.TotalTokensCacheWr = totalTokens.CacheWrite
	rep.TotalTokens = totalTokens.Total()
	rep.CacheHitPct = totalTokens.CacheHitRatio() * 100.0
	if loc := rep.TotalLinesAdded + rep.TotalLinesRemoved; loc > 0 {
		rep.CostPer100LOC = (rep.rawBaseTotal / float64(loc)) * 100.0
	}

	for rName, rr := range repoAcc {
		rr.TopAgent = pickTopAgentName(repoAgentSpend[rName])
		rep.Repos = append(rep.Repos, *rr)
	}

	sort.Slice(rep.Repos, func(i, j int) bool {
		if rep.Repos[i].rawBase != rep.Repos[j].rawBase {
			return rep.Repos[i].rawBase > rep.Repos[j].rawBase
		}

		return rep.Repos[i].RepoName < rep.Repos[j].RepoName
	})

	for _, ar := range agentAcc {
		rep.Agents = append(rep.Agents, *ar)
	}

	sort.Slice(rep.Agents, func(i, j int) bool {
		if rep.Agents[i].rawBase != rep.Agents[j].rawBase {
			return rep.Agents[i].rawBase > rep.Agents[j].rawBase
		}

		return rep.Agents[i].Agent < rep.Agents[j].Agent
	})
}

func pickTopAgentName(spend map[string]float64) string {
	bestName := ""
	bestSpend := -1.0
	for name, val := range spend {
		if val > bestSpend || (val == bestSpend && (bestName == "" || name < bestName)) {
			bestSpend = val
			bestName = name
		}
	}

	return bestName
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

	if err := cw.Write(csvSummaryRow(rep)); err != nil {
		return fmt.Errorf("writing csv summary row: %w", err)
	}

	for _, r := range rep.Repos {
		if err := cw.Write(csvRepoRow(rep, r)); err != nil {
			return fmt.Errorf("writing csv repo row: %w", err)
		}
	}

	for _, s := range rep.Sessions {
		if err := cw.Write(csvSessionRow(rep, s)); err != nil {
			return fmt.Errorf("writing csv session row: %w", err)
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
		"statement_id",
		"issuer",
		"client",
		"project",
		"date_from",
		"date_to",
		"period",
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

func csvMetadataPrefix(recordType string, rep billingReport) []string {
	return []string{
		sanitizeCSVCell(recordType),
		sanitizeCSVCell(rep.StatementID),
		sanitizeCSVCell(rep.Issuer),
		sanitizeCSVCell(rep.ClientName),
		sanitizeCSVCell(rep.ProjectName),
		sanitizeCSVCell(rep.DateFrom),
		sanitizeCSVCell(rep.DateTo),
		sanitizeCSVCell(rep.PeriodLabel),
		sanitizeCSVCell(rep.Currency),
	}
}

func csvSummaryRow(rep billingReport) []string {
	row := append(csvMetadataPrefix("summary", rep),
		"",
		sanitizeCSVCell(rep.GeneratedAt.Format(dateTimeLayout)),
		"0",
		"",
		"",
		"",
		"",
		"0",
		"0",
		strconv.Itoa(rep.TotalLinesAdded),
		strconv.Itoa(rep.TotalLinesRemoved),
		strconv.FormatInt(rep.TotalTokensInput, 10),
		strconv.FormatInt(rep.TotalTokensOutput, 10),
		strconv.FormatInt(rep.TotalTokensCacheRd, 10),
		strconv.FormatInt(rep.TotalTokensCacheWr, 10),
		strconv.FormatInt(rep.TotalTokens, 10),
		"aggregate",
		formatCentsDecimal(rep.BaseCents),
		formatPercentDecimal(rep.MarkupPercent),
		formatCentsDecimal(rep.MarkupCents),
		formatCentsDecimal(rep.BillableCents),
	)

	if rep.IncludeWaste {
		row = append(row, formatCentsDecimal(rep.WasteCents), "")
	}

	return row
}

func csvRepoRow(rep billingReport, r repoRow) []string {
	row := append(csvMetadataPrefix("repo", rep),
		"",
		"",
		"0",
		sanitizeCSVCell(r.TopAgent),
		sanitizeCSVCell(r.RepoName),
		"",
		"",
		"0",
		"0",
		strconv.Itoa(r.LinesAdded),
		strconv.Itoa(r.LinesRemove),
		"0",
		"0",
		"0",
		"0",
		"0",
		"repo_aggregate",
		formatCentsDecimal(r.BaseCents),
		formatPercentDecimal(rep.MarkupPercent),
		formatCentsDecimal(r.MarkupCents),
		formatCentsDecimal(r.BillableCents),
	)

	if rep.IncludeWaste {
		row = append(row, formatCentsDecimal(r.WasteCents), "")
	}

	return row
}

func csvSessionRow(rep billingReport, s sessionRow) []string {
	row := append(csvMetadataPrefix("session", rep),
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
		formatCentsDecimal(s.BaseCents),
		formatPercentDecimal(rep.MarkupPercent),
		formatCentsDecimal(s.MarkupCents),
		formatCentsDecimal(s.BillableCents),
	)

	if rep.IncludeWaste {
		row = append(row, formatCentsDecimal(s.WasteCents), sanitizeCSVCell(s.WasteSummary))
	}

	return row
}

// sanitizeCSVCell defends spreadsheet exports against formula injection
// (=, +, -, @, tab, CR) even when preceded by whitespace.
func sanitizeCSVCell(raw string) string {
	hadTrigger := hasCSVFormulaTrigger(raw)
	s := cleanText(raw)
	if s == "" {
		return ""
	}

	if hadTrigger || hasCSVFormulaTrigger(s) {
		return "'" + s
	}

	return s
}

func hasCSVFormulaTrigger(s string) bool {
	if s == "" {
		return false
	}

	if isCSVFormulaPrefix(s[0]) {
		return true
	}

	trimmed := strings.TrimLeft(s, " \t\r\n")
	return trimmed != "" && isCSVFormulaPrefix(trimmed[0])
}

func isCSVFormulaPrefix(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func toCents(v float64) int64 {
	scaled := math.Round(nonNeg(v) * 100.0)
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}

	return int64(scaled)
}

func roundPercentCents(baseCents int64, pct float64) int64 {
	if baseCents <= 0 || math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 {
		return 0
	}

	scaled := math.Round((float64(baseCents) * pct) / 100.0)
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}

	return int64(scaled)
}

func formatCentsDecimal(cents int64) string {
	if cents <= 0 {
		return "0.00"
	}

	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func formatCentsMoney(cents int64, cur string) string {
	return currencySymbol(cur) + formatCentsDecimal(cents)
}

func formatPercentDecimal(v float64) string {
	return fmt.Sprintf("%.2f", nonNeg(v))
}

func writeMarkdown(w io.Writer, rep billingReport) error {
	var b strings.Builder

	writeMarkdownHeader(&b, rep)
	writeMarkdownSummary(&b, rep)
	writeMarkdownRepos(&b, rep)
	writeMarkdownAgents(&b, rep)
	writeMarkdownSessions(&b, rep)

	b.WriteString("\n---\n*Metadata-only Client AI Spend Statement generated locally by `gitspend` (billable cost statement; not a tax-compliant legal invoice). Zero prompt text or source code stored or transmitted.*\n")

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing markdown report: %w", err)
	}

	return nil
}

func writeMarkdownHeader(b *strings.Builder, rep billingReport) {
	b.WriteString("# Client AI Spend Statement\n\n")

	if rep.Issuer != "" {
		fmt.Fprintf(b, "- **Issuer:** %s\n", sanitizeMarkdownCell(rep.Issuer))
	}

	if rep.ClientName != "" {
		fmt.Fprintf(b, "- **Client:** %s\n", sanitizeMarkdownCell(rep.ClientName))
	}

	if rep.ProjectName != "" {
		fmt.Fprintf(b, "- **Project:** %s\n", sanitizeMarkdownCell(rep.ProjectName))
	}

	fmt.Fprintf(b, "- **Statement / Reference ID:** %s\n", sanitizeMarkdownCell(rep.StatementID))
	fmt.Fprintf(b, "- **Date Range / Period:** %s\n", sanitizeMarkdownCell(rep.PeriodLabel))
	fmt.Fprintf(b, "- **Generated:** %s\n", rep.GeneratedAtLabel)
	if rep.Currency != defaultCurrency {
		fmt.Fprintf(b, "- **Currency:** %s (display label only; no FX conversion from USD)\n", rep.Currency)
	} else {
		fmt.Fprintf(b, "- **Currency:** %s\n", rep.Currency)
	}

	if rep.HasMarkup {
		fmt.Fprintf(b, "- **Pass-Through Markup:** %.2f%%\n", rep.MarkupPercent)
	}
}

func writeMarkdownSummary(b *strings.Builder, rep billingReport) {
	b.WriteString("\n## Statement Summary\n\n")
	b.WriteString("| Metric | Value |\n")
	b.WriteString("| :--- | :--- |\n")
	fmt.Fprintf(b, "| **Sessions** | %d |\n", rep.SessionCount)
	fmt.Fprintf(b, "| **Lines Changed** | `+%d / -%d` |\n", rep.TotalLinesAdded, rep.TotalLinesRemoved)
	fmt.Fprintf(b, "| **Total Tokens** | %s |\n", formatTokens(rep.TotalTokens))
	fmt.Fprintf(b, "| **Cache Hit Rate** | %.1f%% |\n", rep.CacheHitPct)
	fmt.Fprintf(b, "| **Base AI Spend** | %s |\n", formatCentsMoney(rep.BaseCents, rep.Currency))

	if rep.HasMarkup {
		fmt.Fprintf(b, "| **Markup (%.2f%%)** | %s |\n", rep.MarkupPercent, formatCentsMoney(rep.MarkupCents, rep.Currency))
	}

	fmt.Fprintf(b, "| **Total Billable** | **%s** |\n", formatCentsMoney(rep.BillableCents, rep.Currency))

	if rep.IncludeWaste {
		fmt.Fprintf(b, "| **Est. Runaway Waste** | %s (%.1f%%) |\n", formatCentsMoney(rep.WasteCents, rep.Currency), rep.WastePct)
	}
}

func writeMarkdownRepos(b *strings.Builder, rep billingReport) {
	if len(rep.Repos) == 0 {
		return
	}

	b.WriteString("\n## Breakdown by Repository\n\n")
	if rep.HasMarkup {
		b.WriteString("| Repository | Sessions | Top Agent | Lines +/- | Base | Markup | Billable |\n")
		b.WriteString("| :--- | ---: | :--- | :--- | ---: | ---: | ---: |\n")
	} else {
		b.WriteString("| Repository | Sessions | Top Agent | Lines +/- | Base | Billable |\n")
		b.WriteString("| :--- | ---: | :--- | :--- | ---: | ---: |\n")
	}

	for _, r := range rep.Repos {
		if rep.HasMarkup {
			fmt.Fprintf(b, "| %s | %d | %s | `+%d/-%d` | %s | %s | %s |\n",
				sanitizeMarkdownCell(r.RepoName), r.Sessions, sanitizeMarkdownCell(r.TopAgent),
				r.LinesAdded, r.LinesRemove, formatCentsMoney(r.BaseCents, rep.Currency),
				formatCentsMoney(r.MarkupCents, rep.Currency), formatCentsMoney(r.BillableCents, rep.Currency))
		} else {
			fmt.Fprintf(b, "| %s | %d | %s | `+%d/-%d` | %s | %s |\n",
				sanitizeMarkdownCell(r.RepoName), r.Sessions, sanitizeMarkdownCell(r.TopAgent),
				r.LinesAdded, r.LinesRemove, formatCentsMoney(r.BaseCents, rep.Currency),
				formatCentsMoney(r.BillableCents, rep.Currency))
		}
	}
}

func writeMarkdownAgents(b *strings.Builder, rep billingReport) {
	if len(rep.Agents) == 0 {
		return
	}

	b.WriteString("\n## Breakdown by Agent\n\n")
	if rep.HasMarkup {
		b.WriteString("| Agent | Sessions | Tokens | Base | Markup | Billable |\n")
		b.WriteString("| :--- | ---: | ---: | ---: | ---: | ---: |\n")
	} else {
		b.WriteString("| Agent | Sessions | Tokens | Base | Billable |\n")
		b.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")
	}

	for _, ag := range rep.Agents {
		if rep.HasMarkup {
			fmt.Fprintf(b, "| %s | %d | %s | %s | %s | %s |\n",
				sanitizeMarkdownCell(ag.Agent), ag.Sessions, formatTokens(ag.Tokens),
				formatCentsMoney(ag.BaseCents, rep.Currency), formatCentsMoney(ag.MarkupCents, rep.Currency),
				formatCentsMoney(ag.BillableCents, rep.Currency))
		} else {
			fmt.Fprintf(b, "| %s | %d | %s | %s | %s |\n",
				sanitizeMarkdownCell(ag.Agent), ag.Sessions, formatTokens(ag.Tokens),
				formatCentsMoney(ag.BaseCents, rep.Currency), formatCentsMoney(ag.BillableCents, rep.Currency))
		}
	}
}

func writeMarkdownSessions(b *strings.Builder, rep billingReport) {
	if len(rep.Sessions) == 0 {
		return
	}

	b.WriteString("\n## Session Line Items\n\n")
	writeMarkdownSessionsHeader(b, rep.HasMarkup, rep.IncludeWaste)

	for _, s := range rep.Sessions {
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | `+%d/-%d` | %s",
			sanitizeMarkdownCell(s.DateUTC), sanitizeMarkdownCell(s.ID), sanitizeMarkdownCell(s.Agent),
			sanitizeMarkdownCell(s.RepoName), sanitizeMarkdownCell(s.Branch), sanitizeMarkdownCell(s.Model),
			s.LinesAdded, s.LinesRemoved, formatCentsMoney(s.BaseCents, rep.Currency))

		if rep.HasMarkup {
			fmt.Fprintf(b, " | %s", formatCentsMoney(s.MarkupCents, rep.Currency))
		}

		fmt.Fprintf(b, " | %s", formatCentsMoney(s.BillableCents, rep.Currency))

		if rep.IncludeWaste {
			fmt.Fprintf(b, " | %s | %s", formatCentsMoney(s.WasteCents, rep.Currency), sanitizeMarkdownCell(s.WasteSummary))
		}

		b.WriteString(" |\n")
	}
}

func writeMarkdownSessionsHeader(b *strings.Builder, hasMarkup, includeWaste bool) {
	b.WriteString("| Date (UTC) | Session | Agent | Repository | Branch | Model | Lines +/- | Base")
	if hasMarkup {
		b.WriteString(" | Markup")
	}

	b.WriteString(" | Billable")
	if includeWaste {
		b.WriteString(" | Waste | Signals")
	}

	b.WriteString(" |\n")

	b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---:")
	if hasMarkup {
		b.WriteString(" | ---:")
	}

	b.WriteString(" | ---:")
	if includeWaste {
		b.WriteString(" | ---: | :---")
	}

	b.WriteString(" |\n")
}

func sanitizeMarkdownCell(s string) string {
	return sanitize.MarkdownCell(s)
}

var statementTmpl = template.Must(template.New("statement").Funcs(template.FuncMap{
	"money":  formatCentsMoney,
	"tokens": formatTokens,
	"pct": func(v float64) string {
		return fmt.Sprintf("%.1f%%", v)
	},
	"markupPct": func(v float64) string {
		return fmt.Sprintf("%.2f%%", v)
	},
}).Parse(statementHTMLTemplate))

func writeHTML(w io.Writer, rep billingReport) error {
	if err := statementTmpl.Execute(w, rep); err != nil {
		return fmt.Errorf("rendering html statement: %w", err)
	}

	return nil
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

const statementHTMLTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Client AI Spend Statement{{if .Preview}} [UNLICENSED PREVIEW]{{end}}{{if .ClientName}} — {{.ClientName}}{{end}}{{if .ProjectName}} ({{.ProjectName}}){{end}}</title>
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
      gap: 12px;
      flex-wrap: wrap;
    }
    .sheet {
      position: relative;
      max-width: 960px;
      margin: 0 auto;
      background: var(--paper);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 34px 38px;
      box-shadow: 0 4px 20px rgba(15, 23, 42, 0.06);
      overflow: hidden;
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
      grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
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
        overflow: visible;
      }
      thead { display: table-header-group; }
      tr { break-inside: avoid; }
    }
  </style>
  {{if .Preview}}
  <style>
    .preview-banner {
      margin-bottom: 20px;
      padding: 12px 16px;
      background: #fef2f2;
      border: 2px solid #dc2626;
      border-radius: 6px;
      color: #991b1b;
    }
    .preview-banner-title {
      font-family: var(--mono);
      font-size: 13px;
      font-weight: 800;
      letter-spacing: 0.08em;
      text-transform: uppercase;
    }
    .preview-banner-sub {
      margin-top: 4px;
      font-size: 12px;
      color: #7f1d1d;
    }
    .preview-badge {
      display: inline-block;
      margin-left: 8px;
      padding: 3px 8px;
      border-radius: 4px;
      background: #dc2626;
      color: #ffffff;
      font-family: var(--mono);
      font-size: 11px;
      font-weight: 700;
      letter-spacing: 0.06em;
      text-transform: uppercase;
    }
    .preview-watermark {
      position: fixed;
      inset: 0;
      z-index: 9999;
      pointer-events: none;
      display: flex;
      flex-direction: column;
      justify-content: space-around;
      align-items: center;
      overflow: hidden;
      user-select: none;
    }
    .preview-watermark-text {
      font-family: var(--mono);
      font-size: 36px;
      font-weight: 800;
      letter-spacing: 0.12em;
      text-transform: uppercase;
      color: rgba(185, 28, 28, 0.16);
      transform: rotate(-30deg);
      white-space: nowrap;
    }
    .preview-footer-stamp {
      margin-top: 16px;
      padding: 8px 12px;
      border: 1px dashed #dc2626;
      border-radius: 4px;
      text-align: center;
      font-family: var(--mono);
      font-size: 11px;
      font-weight: 700;
      letter-spacing: 0.06em;
      color: #991b1b;
      background: #fef2f2;
    }
    @media print {
      .preview-banner,
      .preview-footer-stamp {
        display: block !important;
        visibility: visible !important;
        print-color-adjust: exact !important;
        -webkit-print-color-adjust: exact !important;
      }
      .preview-badge {
        display: inline-block !important;
        visibility: visible !important;
        print-color-adjust: exact !important;
        -webkit-print-color-adjust: exact !important;
      }
      .preview-watermark {
        display: flex !important;
        visibility: visible !important;
        position: fixed !important;
        inset: 0 !important;
        print-color-adjust: exact !important;
        -webkit-print-color-adjust: exact !important;
      }
      .preview-watermark-text {
        color: rgba(185, 28, 28, 0.22) !important;
      }
    }
  </style>
  {{end}}
</head>
<body>
  {{if .Preview}}
  <div class="preview-watermark" aria-hidden="true">
    <div class="preview-watermark-text">PREVIEW — NOT FOR CLIENT BILLING</div>
    <div class="preview-watermark-text">UNLICENSED PREVIEW</div>
    <div class="preview-watermark-text">PREVIEW — NOT FOR CLIENT BILLING</div>
  </div>
  {{end}}
  <div class="no-print">
    {{if .Preview}}
    <span><strong>UNLICENSED PREVIEW</strong> generated locally from your metadata by <strong>gitspend</strong>.</span>
    <span>Watermarked preview only — activate gitspend Pro for unwatermarked HTML, CSV, and Markdown statements. <a href="https://gitspend.dev/#pricing" rel="noreferrer">Compare plans</a></span>
    {{else}}
    <span>Print-ready HTML client AI spend statement generated locally by <strong>gitspend</strong>.</span>
    <span>Save to PDF via browser print (<strong>Print &rarr; Save as PDF</strong>).</span>
    {{end}}
  </div>
  <main class="sheet">
    {{if .Preview}}
    <div class="preview-banner" role="alert">
      <div class="preview-banner-title">PREVIEW — NOT FOR CLIENT BILLING · UNLICENSED PREVIEW</div>
      <div class="preview-banner-sub">This watermarked HTML preview renders your local metadata for layout review only and is not intended as a final client deliverable.</div>
    </div>
    {{end}}
    <header class="header">
      <div>
        <div class="brand-tag">gitspend · Client AI Spend Statement</div>{{if .Preview}}<span class="preview-badge">UNLICENSED PREVIEW</span>{{end}}
        <h1>Client AI Spend Statement</h1>
        <p class="subtitle">Git-attributed AI coding agent billable cost statement</p>
      </div>
      <div class="meta-grid">
        <div>Statement / Reference ID: <strong class="mono">{{.StatementID}}</strong></div>
        <div>Date Range / Period: <strong>{{.PeriodLabel}}</strong></div>
        <div>Generated: <strong>{{.GeneratedAtLabel}}</strong></div>
        <div>Currency: <strong>{{.Currency}}</strong>{{if ne .Currency "USD"}} <span>(display label only; no FX conversion from USD)</span>{{end}}</div>
      </div>
    </header>

    <section class="bill-parties">
      {{if .Issuer}}
      <div>
        <div class="party-label">Issued By</div>
        <div class="party-val">{{.Issuer}}</div>
      </div>
      {{end}}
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
        <div class="kpi-val">{{money .BillableCents .Currency}}</div>
        <div class="kpi-sub">{{.Currency}} statement total</div>
      </div>
      <div class="kpi">
        <div class="kpi-label">Base AI Spend</div>
        <div class="kpi-val">{{money .BaseCents .Currency}}</div>
        <div class="kpi-sub">{{if .HasMarkup}}Markup: {{money .MarkupCents .Currency}}{{else}}At cost{{end}}</div>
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
        <div class="kpi-val">{{money .WasteCents .Currency}}</div>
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
          {{if .HasMarkup}}<th class="num">Markup</th>{{end}}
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
          <td class="num">{{money .BaseCents $.Currency}}</td>
          {{if $.HasMarkup}}<td class="num">{{money .MarkupCents $.Currency}}</td>{{end}}
          <td class="num"><strong>{{money .BillableCents $.Currency}}</strong></td>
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
          {{if .HasMarkup}}<th class="num">Markup</th>{{end}}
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
          <td class="num">{{money .BaseCents $.Currency}}</td>
          {{if $.HasMarkup}}<td class="num">{{money .MarkupCents $.Currency}}</td>{{end}}
          <td class="num"><strong>{{money .BillableCents $.Currency}}</strong></td>
          {{if $.IncludeWaste}}
          <td>
            {{if gt .WasteCents 0}}
              <span class="waste-badge">{{money .WasteCents $.Currency}}</span>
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
        <span class="mono">{{money .BaseCents .Currency}}</span>
      </div>
      {{if .HasMarkup}}
      <div class="total-row">
        <span>Pass-Through Markup ({{markupPct .MarkupPercent}})</span>
        <span class="mono">{{money .MarkupCents .Currency}}</span>
      </div>
      {{end}}
      <div class="total-row grand">
        <span>Total Billable ({{.Currency}})</span>
        <span class="mono">{{money .BillableCents .Currency}}</span>
      </div>
    </section>

    {{if .Preview}}
    <div class="preview-footer-stamp">PREVIEW — NOT FOR CLIENT BILLING · UNLICENSED PREVIEW</div>
    {{end}}

    <footer class="footer">
      <span>Metadata-only Client AI Spend Statement generated locally by gitspend (billable cost statement; not a tax-compliant legal invoice).</span>
      <span>Zero prompt text or source code stored or transmitted.</span>
    </footer>
  </main>
</body>
</html>
`
