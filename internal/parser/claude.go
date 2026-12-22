package parser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

const (
	maxClaudeFileBytes  = 256 * 1024 * 1024 // 256 MiB bounded total transcript size
	costSourceEstimated = "estimated"
)

// ErrCorruptClaudeLog indicates a non-empty Claude JSONL transcript contained no valid JSON records.
var ErrCorruptClaudeLog = errors.New("corrupt claude transcript log")

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

type claudeRecord struct {
	Type              string          `json:"type"`
	SessionID         string          `json:"sessionId"`
	SessionIDSnake    string          `json:"session_id"`
	CWD               string          `json:"cwd"`
	GitBranch         string          `json:"gitBranch"`
	Timestamp         string          `json:"timestamp"`
	RequestID         string          `json:"requestId"`
	UUID              string          `json:"uuid"`
	StartTime         int64           `json:"startTime"`
	TotalCostUSD      float64         `json:"totalCostUSD"`
	TotalLinesAdded   int             `json:"totalLinesAdded"`
	TotalLinesRemoved int             `json:"totalLinesRemoved"`
	TotalDuration     int64           `json:"totalDuration"`
	ModelUsage        json.RawMessage `json:"modelUsage"`
	Message           json.RawMessage `json:"message"`
}

type claudeModelUsageEntry struct {
	InputTokens              int64   `json:"inputTokens"`
	OutputTokens             int64   `json:"outputTokens"`
	CacheReadInputTokens     int64   `json:"cacheReadInputTokens"`
	CacheCreationInputTokens int64   `json:"cacheCreationInputTokens"`
	ThinkingTokens           int64   `json:"thinkingTokens"`
	CostUSD                  float64 `json:"costUSD"`
}

type claudeAssistantMessage struct {
	ID    string          `json:"id"`
	Model string          `json:"model"`
	Usage *claudeMsgUsage `json:"usage"`
}

type claudeUserMessage struct {
	Content json.RawMessage `json:"content"`
}

type claudeMsgUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

type claudeContentPart struct {
	Type    string `json:"type"`
	IsError bool   `json:"is_error"`
}

type claudeDedupMsg struct {
	model string
	usage model.TokenUsage
}

type claudeParseState struct {
	sess              model.Session
	dedup             map[string]claudeDedupMsg
	dedupOrder        []string
	hasCostState      bool
	latestCostState   claudeRecord
	latestModelUsage  map[string]claudeModelUsageEntry
	costStateMsgCount int
	curErrStreak      int
	lineNum           int
	validLines        int
	malformedLines    int
}

// ParseClaudeFile parses a single Claude Code JSONL transcript directly with bounded I/O.
// It avoids scanning unrelated agent stores or historical sessions, making it suitable for hook hot paths.
func ParseClaudeFile(ctx context.Context, path string, calc *pricing.Calculator) (model.Session, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return model.Session{}, "", fmt.Errorf("claude parse canceled: %w", err)
	}

	if strings.TrimSpace(path) == "" {
		return model.Session{}, "claude transcript path is empty", errors.New("claude transcript path is empty")
	}

	if calc == nil {
		calc = pricing.NewDefault()
	}

	return parseClaudeFile(ctx, path, calc)
}

// ParseClaudeDirSince scans only Claude Code JSONL transcripts under claudeDir whose modification
// time and session timestamp are at or after since, sorted newest-first.
// It never touches Codex, OpenCode, or Gemini log stores.
func ParseClaudeDirSince(ctx context.Context, claudeDir string, since time.Time, calc *pricing.Calculator) ([]model.Session, []string) {
	if ctx == nil {
		ctx = context.Background()
	}

	if ctx.Err() != nil {
		return nil, nil
	}

	if strings.TrimSpace(claudeDir) == "" {
		claudeDir = DefaultOptions().ClaudeDir
	}

	if calc == nil {
		calc = pricing.NewDefault()
	}

	sessions, warnings := parseClaudeDir(ctx, claudeDir, since, calc)
	sessions = filterSessionsSince(sessions, since)

	sort.Slice(sessions, func(i, j int) bool {
		return compareSessionsNewest(sessions[i], sessions[j])
	})

	return sessions, warnings
}

// FindClaudeTranscript locates a Claude Code transcript file by sessionID under claudeDir
// using directory-entry stat lookups without reading unrelated session logs.
func FindClaudeTranscript(claudeDir, sessionID string) (string, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || sid == "." || sid == ".." || strings.ContainsAny(sid, "/\\\x00") || filepath.Base(sid) != sid {
		return "", fmt.Errorf("invalid claude session id %q", sessionID)
	}

	if strings.TrimSpace(claudeDir) == "" {
		claudeDir = DefaultOptions().ClaudeDir
	}

	cleanDir := filepath.Clean(claudeDir)
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return "", fmt.Errorf("read claude projects dir: %w", err)
	}
	defer func() { _ = root.Close() }()

	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		return "", fmt.Errorf("read claude projects dir: %w", err)
	}

	targetName := sid + ".jsonl"

	var (
		bestPath string
		bestMod  time.Time
	)

	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}

		rel := filepath.Join(entry.Name(), targetName)
		info, statErr := root.Lstat(rel)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}

		if bestPath == "" || info.ModTime().After(bestMod) {
			bestPath = filepath.Join(cleanDir, rel)
			bestMod = info.ModTime()
		}
	}

	if bestPath == "" {
		return "", fmt.Errorf("claude transcript for session %q: %w", sid, os.ErrNotExist)
	}

	return bestPath, nil
}

func parseClaudeDir(ctx context.Context, claudeDir string, since time.Time, calc *pricing.Calculator) ([]model.Session, []string) {
	if ctx.Err() != nil {
		return nil, nil
	}

	if _, err := os.Stat(claudeDir); err != nil {
		return nil, nil
	}

	paths, err := filepath.Glob(filepath.Join(claudeDir, "*", "*.jsonl"))
	if err != nil {
		return nil, []string{fmt.Sprintf("claude glob error: %v", err)}
	}

	if !since.IsZero() {
		filtered := paths[:0]
		for _, p := range paths {
			if ctx.Err() != nil {
				return nil, nil
			}

			if info, statErr := os.Stat(p); statErr == nil && info.ModTime().Before(since) {
				continue
			}

			filtered = append(filtered, p)
		}

		paths = filtered
	}

	parsed, warnings := runWorkerPool(ctx, paths, func(c context.Context, path string) (model.Session, string, error) {
		return parseClaudeFile(c, path, calc)
	})

	sessions := make([]model.Session, 0, len(parsed))
	for _, s := range parsed {
		if s.Tokens.Total() == 0 && s.CostUSD == 0 {
			continue
		}

		sessions = append(sessions, s)
	}

	return sessions, warnings
}

func parseClaudeFile(ctx context.Context, path string, calc *pricing.Calculator) (model.Session, string, error) {
	cleanPath := filepath.Clean(path)

	f, info, err := openRegularFileNoFollow(cleanPath)
	if err != nil {
		return model.Session{}, fmt.Sprintf("claude open %s: %v", filepath.Base(cleanPath), err), fmt.Errorf("claude open %s: %w", filepath.Base(cleanPath), err)
	}
	defer func() {
		_ = f.Close()
	}()

	if info.Size() > maxClaudeFileBytes {
		return model.Session{},
			fmt.Sprintf("claude transcript %s exceeds %d byte limit", filepath.Base(cleanPath), maxClaudeFileBytes),
			fmt.Errorf("claude transcript %s exceeds %d byte limit", filepath.Base(cleanPath), maxClaudeFileBytes)
	}

	state := &claudeParseState{
		sess: model.Session{
			ID:         strings.TrimSuffix(filepath.Base(cleanPath), ".jsonl"),
			Agent:      model.AgentClaude,
			SourcePath: cleanPath,
		},
		dedup:      make(map[string]claudeDedupMsg),
		dedupOrder: make([]string, 0, 32),
	}

	limited := &io.LimitedReader{R: f, N: maxClaudeFileBytes + 1}

	readErr := readLines(limited, func(raw []byte) error {
		if cErr := ctx.Err(); cErr != nil {
			return fmt.Errorf("claude parse canceled: %w", cErr)
		}

		state.processLine(raw)

		return nil
	})
	if readErr != nil {
		return model.Session{}, fmt.Sprintf("claude read %s: %v", filepath.Base(cleanPath), readErr), fmt.Errorf("claude read %s: %w", filepath.Base(cleanPath), readErr)
	}

	if limited.N == 0 {
		return model.Session{},
			fmt.Sprintf("claude transcript %s exceeds %d byte limit", filepath.Base(cleanPath), maxClaudeFileBytes),
			fmt.Errorf("claude transcript %s exceeds %d byte limit", filepath.Base(cleanPath), maxClaudeFileBytes)
	}

	if state.validLines == 0 && state.malformedLines > 0 {
		return model.Session{},
			fmt.Sprintf("claude corrupt %s: %d malformed line(s)", filepath.Base(cleanPath), state.malformedLines),
			fmt.Errorf("claude parse %s: %w (%d malformed line(s))", filepath.Base(cleanPath), ErrCorruptClaudeLog, state.malformedLines)
	}

	state.sess.TurnCount = len(state.dedupOrder)

	state.finalizeTimestamps(info.ModTime())

	if state.hasCostState && (state.latestCostState.TotalCostUSD > 0 || len(state.latestModelUsage) > 0) {
		state.finalizeFromCostState(calc)
	} else {
		state.finalizeFromAssistantMessages(calc)
	}

	if state.sess.DurationMs == 0 && !state.sess.StartTime.IsZero() && !state.sess.EndTime.IsZero() && state.sess.EndTime.After(state.sess.StartTime) {
		state.sess.DurationMs = state.sess.EndTime.Sub(state.sess.StartTime).Milliseconds()
	}

	return state.sess, "", nil
}

func (st *claudeParseState) finalizeTimestamps(modTime time.Time) {
	if st.hasCostState && st.latestCostState.StartTime > 0 && st.sess.StartTime.IsZero() {
		st.sess.StartTime = time.UnixMilli(st.latestCostState.StartTime)
	}

	if st.sess.EndTime.IsZero() {
		st.sess.EndTime = modTime
	}

	if st.sess.StartTime.IsZero() {
		st.sess.StartTime = st.sess.EndTime
	}
}

func (st *claudeParseState) processLine(raw []byte) {
	st.lineNum++

	if st.lineNum == 1 {
		raw = bytes.TrimPrefix(raw, utf8BOM)
	}

	if len(raw) == 0 || raw[0] != '{' {
		st.malformedLines++
		return
	}

	var rec claudeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		st.malformedLines++
		return // ignore malformed line cleanly when valid records exist
	}

	st.validLines++
	st.applyRecordMetadata(rec)

	switch rec.Type {
	case "assistant":
		st.applyAssistantRecord(rec)
	case "cost-state":
		var muMap map[string]claudeModelUsageEntry
		if len(rec.ModelUsage) > 0 {
			if err := json.Unmarshal(rec.ModelUsage, &muMap); err != nil {
				muMap = nil
			}
		}

		if rec.TotalCostUSD > 0 || len(muMap) > 0 {
			st.hasCostState = true
			st.latestCostState = rec
			st.latestModelUsage = muMap
			st.costStateMsgCount = len(st.dedupOrder)
		}
	case "user":
		st.applyUserToolResults(rec)
	}
}

func (st *claudeParseState) applyRecordMetadata(rec claudeRecord) {
	if rec.SessionID != "" {
		st.sess.ID = rec.SessionID
	} else if rec.SessionIDSnake != "" {
		st.sess.ID = rec.SessionIDSnake
	}

	if rec.CWD != "" {
		st.sess.CWD = rec.CWD
	}

	if rec.GitBranch != "" {
		st.sess.GitBranch = rec.GitBranch
	}

	if ts := parseFlexibleTimestamp(rec.Timestamp); !ts.IsZero() {
		if st.sess.StartTime.IsZero() || ts.Before(st.sess.StartTime) {
			st.sess.StartTime = ts
		}

		if st.sess.EndTime.IsZero() || ts.After(st.sess.EndTime) {
			st.sess.EndTime = ts
		}
	}
}

func (st *claudeParseState) applyAssistantRecord(rec claudeRecord) {
	if len(rec.Message) == 0 {
		return
	}

	var msg claudeAssistantMessage
	if err := json.Unmarshal(rec.Message, &msg); err != nil || msg.Usage == nil {
		return
	}

	key := msg.ID
	if key == "" {
		key = rec.RequestID
	}

	if key == "" {
		key = rec.UUID
	}

	if key == "" {
		key = fmt.Sprintf("line-%d", st.lineNum)
	}

	u := model.TokenUsage{
		Input:      max(0, msg.Usage.InputTokens),
		Output:     max(0, msg.Usage.OutputTokens),
		CacheRead:  max(0, msg.Usage.CacheReadInputTokens),
		CacheWrite: max(0, msg.Usage.CacheCreationInputTokens),
	}

	prev, exists := st.dedup[key]
	if !exists {
		st.dedupOrder = append(st.dedupOrder, key)
		st.dedup[key] = claudeDedupMsg{model: msg.Model, usage: u}

		return
	}

	// Keep the highest/latest token counts for streaming message chunks.
	if u.Total() >= prev.usage.Total() {
		mName := msg.Model
		if mName == "" {
			mName = prev.model
		}

		st.dedup[key] = claudeDedupMsg{model: mName, usage: u}
	}
}

func (st *claudeParseState) applyUserToolResults(rec claudeRecord) {
	if len(rec.Message) == 0 {
		return
	}

	// Fast path: skip decoding user prompt messages that cannot contain tool_result blocks.
	if !bytes.Contains(rec.Message, []byte("tool_result")) && !bytes.Contains(rec.Message, []byte(`\u`)) {
		return
	}

	var msg claudeUserMessage
	if err := json.Unmarshal(rec.Message, &msg); err != nil || len(msg.Content) == 0 {
		return
	}

	var parts []claudeContentPart
	if err := json.Unmarshal(msg.Content, &parts); err != nil {
		return
	}

	for _, p := range parts {
		if p.Type != "tool_result" {
			continue
		}

		if p.IsError {
			st.sess.ToolErrorCount++
			st.curErrStreak++

			if st.curErrStreak > st.sess.MaxErrorStreak {
				st.sess.MaxErrorStreak = st.curErrStreak
			}
		} else {
			st.curErrStreak = 0
		}
	}
}

func (st *claudeParseState) finalizeFromCostState(calc *pricing.Calculator) {
	st.sess.LinesAdded = st.latestCostState.TotalLinesAdded
	st.sess.LinesRemoved = st.latestCostState.TotalLinesRemoved

	if st.latestCostState.TotalDuration > 0 {
		st.sess.DurationMs = st.latestCostState.TotalDuration
	}

	if st.latestCostState.StartTime > 0 && st.sess.StartTime.IsZero() {
		st.sess.StartTime = time.UnixMilli(st.latestCostState.StartTime)
	}

	var (
		totalTokens      model.TokenUsage
		sumEntryCost     float64
		breakdownByModel = make(map[string]model.ModelBreakdown, len(st.latestModelUsage))
	)

	for modelName, mu := range st.latestModelUsage {
		u := model.TokenUsage{
			Input:      max(0, mu.InputTokens),
			Output:     max(0, mu.OutputTokens),
			CacheRead:  max(0, mu.CacheReadInputTokens),
			CacheWrite: max(0, mu.CacheCreationInputTokens),
			Reasoning:  max(0, mu.ThinkingTokens),
		}
		totalTokens.Add(u)

		cost := mu.CostUSD
		src := costSourceReported

		if cost <= 0 {
			cost, src = calc.Estimate(modelName, u)
		}

		sumEntryCost += cost
		breakdownByModel[modelName] = model.ModelBreakdown{
			Model:      modelName,
			Tokens:     u,
			CostUSD:    cost,
			CostSource: src,
		}
	}

	// Some sessions have cost-state with empty modelUsage; keep pre-cost-state assistant token counts if so.
	if totalTokens.Total() == 0 && st.costStateMsgCount > 0 {
		for _, k := range st.dedupOrder[:st.costStateMsgCount] {
			totalTokens.Add(st.dedup[k].usage)
		}
	}

	// Add incremental assistant usage recorded after the latest cost-state snapshot
	// (e.g. a resumed active session where cost-state has not been flushed again yet).
	postCost := st.addPostCostStateDelta(calc, &totalTokens, breakdownByModel)

	breakdowns := make([]model.ModelBreakdown, 0, len(breakdownByModel))
	for _, mb := range breakdownByModel {
		breakdowns = append(breakdowns, mb)
	}

	st.sess.Tokens = totalTokens
	st.sess.Models = sortModelBreakdowns(breakdowns)
	st.sess.PrimaryModel = pickPrimaryModel(st.sess.Models)

	if st.latestCostState.TotalCostUSD > 0 {
		st.sess.CostUSD = st.latestCostState.TotalCostUSD + postCost
		if postCost == 0 {
			st.sess.CostSource = costSourceReported
		} else {
			st.sess.CostSource = costSourceEstimated
		}
	} else {
		st.sess.CostUSD = sumEntryCost + postCost
		st.sess.CostSource = dominantCostSource(st.sess.Models)
	}
}

func (st *claudeParseState) addPostCostStateDelta(
	calc *pricing.Calculator,
	totalTokens *model.TokenUsage,
	breakdownByModel map[string]model.ModelBreakdown,
) float64 {
	if st.costStateMsgCount >= len(st.dedupOrder) {
		return 0
	}

	postByModel := make(map[string]model.TokenUsage)
	for _, k := range st.dedupOrder[st.costStateMsgCount:] {
		dm := st.dedup[k]

		mName := dm.model
		if mName == "" {
			mName = modelUnknown
		}

		u := postByModel[mName]
		u.Add(dm.usage)
		postByModel[mName] = u
		totalTokens.Add(dm.usage)
	}

	var postCost float64
	for mName, u := range postByModel {
		deltaCost, deltaSrc := calc.Estimate(mName, u)
		postCost += deltaCost

		if cur, ok := breakdownByModel[mName]; ok {
			cur.Tokens.Add(u)
			cur.CostUSD += deltaCost
			if deltaCost > 0 && cur.CostSource == costSourceReported {
				cur.CostSource = costSourceEstimated
			}

			breakdownByModel[mName] = cur
		} else {
			breakdownByModel[mName] = model.ModelBreakdown{
				Model:      mName,
				Tokens:     u,
				CostUSD:    deltaCost,
				CostSource: deltaSrc,
			}
		}
	}

	return postCost
}

func (st *claudeParseState) finalizeFromAssistantMessages(calc *pricing.Calculator) {
	byModel := make(map[string]model.TokenUsage)
	for _, k := range st.dedupOrder {
		dm := st.dedup[k]

		mName := dm.model
		if mName == "" {
			mName = modelUnknown
		}

		u := byModel[mName]
		u.Add(dm.usage)
		byModel[mName] = u
		st.sess.Tokens.Add(dm.usage)
	}

	var breakdowns []model.ModelBreakdown

	for mName, u := range byModel {
		cost, src := calc.Estimate(mName, u)
		st.sess.CostUSD += cost
		breakdowns = append(breakdowns, model.ModelBreakdown{
			Model:      mName,
			Tokens:     u,
			CostUSD:    cost,
			CostSource: src,
		})
	}

	st.sess.Models = sortModelBreakdowns(breakdowns)
	st.sess.PrimaryModel = pickPrimaryModel(st.sess.Models)
	st.sess.CostSource = dominantCostSource(st.sess.Models)
}

func sortModelBreakdowns(in []model.ModelBreakdown) []model.ModelBreakdown {
	sort.Slice(in, func(i, j int) bool {
		if in[i].CostUSD != in[j].CostUSD {
			return in[i].CostUSD > in[j].CostUSD
		}

		if in[i].Tokens.Total() != in[j].Tokens.Total() {
			return in[i].Tokens.Total() > in[j].Tokens.Total()
		}

		return in[i].Model < in[j].Model
	})

	return in
}

func pickPrimaryModel(models []model.ModelBreakdown) string {
	for _, m := range models {
		if m.Model != "" && m.Model != "<synthetic>" && m.Model != modelUnknown {
			return m.Model
		}
	}

	if len(models) > 0 {
		return models[0].Model
	}

	return ""
}

func dominantCostSource(models []model.ModelBreakdown) string {
	for _, m := range models {
		if m.Model == "<synthetic>" {
			continue
		}

		if m.CostSource == costSourceReported {
			return costSourceReported
		}
	}

	for _, m := range models {
		if m.Model == "<synthetic>" {
			continue
		}

		if m.CostSource == costSourceEstimated {
			return costSourceEstimated
		}
	}

	for _, m := range models {
		if m.CostSource == "free" {
			return "free"
		}
	}

	return modelUnknown
}
