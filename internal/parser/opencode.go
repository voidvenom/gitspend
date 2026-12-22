package parser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	// Register pure-Go SQLite driver for database/sql.
	_ "modernc.org/sqlite"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

const (
	tableSessionV2 = "session_v2"
	tableSession   = "session"
)

var (
	allowedSessionTables = map[string]string{
		tableSessionV2: tableSessionV2,
		tableSession:   tableSession,
	}

	pragmaTableInfoQueries = map[string]string{
		tableSessionV2: "PRAGMA table_info(session_v2)",
		tableSession:   "PRAGMA table_info(session)",
	}

	allowedMessageCountQueries = map[string]string{
		"session_message": "SELECT session_id, COUNT(*) FROM session_message WHERE session_id IS NOT NULL GROUP BY session_id",
		"message":         "SELECT session_id, COUNT(*) FROM message WHERE session_id IS NOT NULL GROUP BY session_id",
	}
)

type openCodeColSpec struct {
	name     string
	fallback string
}

var openCodeSessionColumns = []openCodeColSpec{
	{name: "id", fallback: "''"},
	{name: "directory", fallback: "''"},
	{name: "path", fallback: "''"},
	{name: "summary_additions", fallback: "0"},
	{name: "summary_deletions", fallback: "0"},
	{name: "summary_files", fallback: "0"},
	{name: "cost", fallback: "0.0"},
	{name: "tokens_input", fallback: "0"},
	{name: "tokens_output", fallback: "0"},
	{name: "tokens_reasoning", fallback: "0"},
	{name: "tokens_cache_read", fallback: "0"},
	{name: "tokens_cache_write", fallback: "0"},
	{name: "model", fallback: "''"},
	{name: "time_created", fallback: "0"},
	{name: "time_updated", fallback: "0"},
}

func parseOpenCodeDB(ctx context.Context, dbPath string, since time.Time, calc *pricing.Calculator) ([]model.Session, []string) {
	if ctx == nil {
		ctx = context.Background()
	}

	if ctx.Err() != nil {
		return nil, nil
	}

	info, err := os.Lstat(dbPath)
	if err != nil {
		return nil, nil
	}

	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, []string{fmt.Sprintf("opencode skip %s: refusing symlink or non-regular file", filepath.Base(dbPath))}
	}

	dsn := sqliteReadOnlyDSN(dbPath)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, []string{fmt.Sprintf("opencode open %s: %v", dbPath, err)}
	}
	defer func() {
		_ = db.Close()
	}()

	// Single read-only connection prevents lock contention with a live OpenCode process.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)

	tables, err := listSQLiteTables(ctx, db)
	if err != nil {
		if errors.Is(err, ctx.Err()) {
			return nil, nil
		}

		return nil, []string{fmt.Sprintf("opencode schema %s: %v", dbPath, err)}
	}

	var warnings []string

	turnCounts := make(map[string]int)

	for _, msgTbl := range []string{"session_message", "message"} {
		if !tables[msgTbl] {
			continue
		}

		if err := loadOpenCodeTurnCounts(ctx, db, msgTbl, turnCounts); err != nil && !errors.Is(err, ctx.Err()) {
			warnings = append(warnings, fmt.Sprintf("opencode turns %s: %v", msgTbl, err))
		}
	}

	seen := make(map[string]bool)

	var sessions []model.Session

	for _, tbl := range []string{tableSessionV2, tableSession} {
		if !tables[tbl] {
			continue
		}

		rows, warn := queryOpenCodeTable(ctx, db, tbl, dbPath, seen, turnCounts, calc)
		if warn != "" {
			warnings = append(warnings, warn)
		}

		sessions = append(sessions, rows...)
	}

	return filterSessionsSince(sessions, since), warnings
}

func listSQLiteTables(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, fmt.Errorf("query sqlite_master: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	out := make(map[string]bool)

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan table name: %w", err)
		}

		out[name] = true
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sqlite tables: %w", err)
	}

	return out, nil
}

func tableColumns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	query, ok := pragmaTableInfoQueries[table]
	if !ok {
		return nil, fmt.Errorf("disallowed sqlite table %q", table)
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("pragma table_info %s: %w", table, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	cols := make(map[string]bool)

	for rows.Next() {
		var (
			cid         int
			name, ctype string
			notnull, pk int
			dflt        sql.NullString
		)

		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("scan table_info %s: %w", table, err)
		}

		cols[name] = true
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate table_info %s: %w", table, err)
	}

	return cols, nil
}

func loadOpenCodeTurnCounts(ctx context.Context, db *sql.DB, table string, dst map[string]int) error {
	query, ok := allowedMessageCountQueries[table]
	if !ok {
		return fmt.Errorf("disallowed message table %q", table)
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query %s: %w", table, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	for rows.Next() {
		var (
			sid string
			cnt int
		)

		if err := rows.Scan(&sid, &cnt); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}

		if cnt > dst[sid] {
			dst[sid] = cnt
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s: %w", table, err)
	}

	return nil
}

func buildOpenCodeSessionQuery(table string, cols map[string]bool) (string, error) {
	safeTable, ok := allowedSessionTables[table]
	if !ok {
		return "", fmt.Errorf("disallowed session table %q", table)
	}

	exprs := make([]string, 0, len(openCodeSessionColumns))
	for _, spec := range openCodeSessionColumns {
		if cols[spec.name] {
			exprs = append(exprs, "COALESCE("+spec.name+", "+spec.fallback+")")
		} else {
			exprs = append(exprs, spec.fallback)
		}
	}

	return "SELECT " + strings.Join(exprs, ", ") + " FROM " + safeTable, nil
}

func queryOpenCodeTable(
	ctx context.Context,
	db *sql.DB,
	table string,
	dbPath string,
	seen map[string]bool,
	turnCounts map[string]int,
	calc *pricing.Calculator,
) ([]model.Session, string) {
	cols, err := tableColumns(ctx, db, table)
	if err != nil {
		if errors.Is(err, ctx.Err()) {
			return nil, ""
		}

		return nil, fmt.Sprintf("opencode pragma %s: %v", table, err)
	}

	query, err := buildOpenCodeSessionQuery(table, cols)
	if err != nil {
		return nil, fmt.Sprintf("opencode query build %s: %v", table, err)
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		if errors.Is(err, ctx.Err()) {
			return nil, ""
		}

		return nil, fmt.Sprintf("opencode query %s: %v", table, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var (
		out      []model.Session
		firstErr string
	)

	for rows.Next() {
		sess, ok, scanErr := scanOpenCodeSessionRow(rows, dbPath, seen, turnCounts, calc)
		if scanErr != nil {
			if firstErr == "" {
				firstErr = fmt.Sprintf("opencode scan %s: %v", table, scanErr)
			}

			continue
		}

		if ok {
			out = append(out, sess)
		}
	}

	if err := rows.Err(); err != nil {
		if errors.Is(err, ctx.Err()) {
			return out, ""
		}

		return out, fmt.Sprintf("opencode rows %s: %v", table, err)
	}

	return out, firstErr
}

func scanOpenCodeSessionRow(
	rows *sql.Rows,
	dbPath string,
	seen map[string]bool,
	turnCounts map[string]int,
	calc *pricing.Calculator,
) (model.Session, bool, error) {
	var (
		id, directory, pathCol      string
		additions, deletions, files int
		reportedCost                float64
		tIn, tOut, tReason          int64
		tCacheRead, tCacheWrite     int64
		modelRaw                    string
		tCreated, tUpdated          int64
	)

	if err := rows.Scan(
		&id, &directory, &pathCol,
		&additions, &deletions, &files,
		&reportedCost, &tIn, &tOut, &tReason, &tCacheRead, &tCacheWrite,
		&modelRaw, &tCreated, &tUpdated,
	); err != nil {
		return model.Session{}, false, fmt.Errorf("scan row: %w", err)
	}

	if id == "" || seen[id] {
		return model.Session{}, false, nil
	}

	seen[id] = true

	u := model.TokenUsage{
		Input:      max(0, tIn),
		Output:     max(0, tOut),
		Reasoning:  max(0, tReason),
		CacheRead:  max(0, tCacheRead),
		CacheWrite: max(0, tCacheWrite),
	}
	if u.Total() == 0 && (reportedCost <= 0 || math.IsNaN(reportedCost) || math.IsInf(reportedCost, 0)) {
		return model.Session{}, false, nil
	}

	cwd := directory
	if cwd == "" {
		cwd = pathCol
	}

	modelID := parseOpenCodeModel(modelRaw)
	startTime := flexUnixTime(tCreated)

	endTime := flexUnixTime(tUpdated)
	if endTime.IsZero() {
		endTime = startTime
	}

	var durMs int64
	if !startTime.IsZero() && !endTime.IsZero() && endTime.After(startTime) {
		durMs = endTime.Sub(startTime).Milliseconds()
	}

	cost := reportedCost
	src := costSourceReported

	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		// In OpenCode, tokens_reasoning is separate from tokens_output.
		billable := u
		billable.Output += u.Reasoning
		cost, src = calc.Estimate(modelID, billable)
	}

	turns := turnCounts[id]
	if turns == 0 && u.Output > 0 {
		turns = 1
	}

	return model.Session{
		ID:           id,
		Agent:        model.AgentOpenCode,
		SourcePath:   dbPath,
		CWD:          cwd,
		StartTime:    startTime,
		EndTime:      endTime,
		DurationMs:   durMs,
		PrimaryModel: modelID,
		Tokens:       u,
		CostUSD:      cost,
		CostSource:   src,
		LinesAdded:   max(0, additions),
		LinesRemoved: max(0, deletions),
		FilesChanged: max(0, files),
		TurnCount:    turns,
		Models: []model.ModelBreakdown{
			{
				Model:      modelID,
				Tokens:     u,
				CostUSD:    cost,
				CostSource: src,
			},
		},
	}, true, nil
}

func parseOpenCodeModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return modelUnknown
	}

	if strings.HasPrefix(s, "{") {
		var obj struct {
			ID         string `json:"id"`
			ModelID    string `json:"modelID"`
			ProviderID string `json:"providerID"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			if obj.ID != "" {
				return obj.ID
			}

			if obj.ModelID != "" {
				return obj.ModelID
			}
		}
	}

	return s
}

func flexUnixTime(ts int64) time.Time {
	if ts <= 0 {
		return time.Time{}
	}

	if ts > 1_000_000_000_000 {
		return time.UnixMilli(ts)
	}

	return time.Unix(ts, 0)
}

func sqliteReadOnlyDSN(dbPath string) string {
	slashed := filepath.ToSlash(dbPath)
	replacer := strings.NewReplacer(
		"%", "%25",
		"?", "%3F",
		"#", "%23",
	)

	return "file:" + replacer.Replace(slashed) + "?mode=ro&_pragma=busy_timeout(2000)"
}
