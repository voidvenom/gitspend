package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/voidvenom/diffcost/internal/model"
	"github.com/voidvenom/diffcost/internal/pricing"
)

type claudeRecord struct {
	Type              string          `json:"type"`
	SessionID         string          `json:"sessionId"`
	SessionIDSnake    string          `json:"session_id"`
	CWD               string          `json:"cwd"`
	GitBranch         string          `json:"gitBranch"`
	Timestamp         string          `json:"timestamp"`
	RequestID         string          `json:"requestId"`
	UUID              string          `json:"uuid"`
	AITitle           string          `json:"aiTitle"`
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

type claudeMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Usage   *claudeMsgUsage `json:"usage"`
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
	sess             model.Session
	dedup            map[string]claudeDedupMsg
	dedupOrder       []string
	hasCostState     bool
	latestCostState  claudeRecord
	latestModelUsage map[string]claudeModelUsageEntry
	curErrStreak     int
	lineNum          int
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

	f, err := os.Open(cleanPath)
	if err != nil {
		return model.Session{}, fmt.Sprintf("claude open %s: %v", filepath.Base(cleanPath), err), fmt.Errorf("claude open %s: %w", filepath.Base(cleanPath), err)
	}
	defer func() {
		_ = f.Close()
	}()

	state := &claudeParseState{
		sess: model.Session{
			ID:         strings.TrimSuffix(filepath.Base(cleanPath), ".jsonl"),
			Agent:      model.AgentClaude,
			SourcePath: cleanPath,
		},
		dedup:      make(map[string]claudeDedupMsg),
		dedupOrder: make([]string, 0, 32),
	}

	readErr := readLines(f, func(raw []byte) error {
		if cErr := ctx.Err(); cErr != nil {
			return fmt.Errorf("claude parse canceled: %w", cErr)
		}

		state.processLine(raw)

		return nil
	})
	if readErr != nil {
		return model.Session{}, fmt.Sprintf("claude read %s: %v", filepath.Base(cleanPath), readErr), fmt.Errorf("claude read %s: %w", filepath.Base(cleanPath), readErr)
	}

	state.sess.TurnCount = len(state.dedupOrder)

	if state.sess.StartTime.IsZero() || state.sess.EndTime.IsZero() {
		if info, statErr := f.Stat(); statErr == nil {
			if state.sess.EndTime.IsZero() {
				state.sess.EndTime = info.ModTime()
			}

			if state.sess.StartTime.IsZero() {
				state.sess.StartTime = state.sess.EndTime
			}
		}
	}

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

func (st *claudeParseState) processLine(raw []byte) {
	st.lineNum++

	var rec claudeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return // ignore malformed line cleanly
	}

	st.applyRecordMetadata(rec)

	switch rec.Type {
	case "assistant":
		st.applyAssistantRecord(rec)
	case "cost-state":
		st.hasCostState = true
		st.latestCostState = rec

		if len(rec.ModelUsage) > 0 {
			var muMap map[string]claudeModelUsageEntry
			if err := json.Unmarshal(rec.ModelUsage, &muMap); err == nil {
				st.latestModelUsage = muMap
			}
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

	if rec.AITitle != "" {
		st.sess.Title = rec.AITitle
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

	var msg claudeMessage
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
		Input:      msg.Usage.InputTokens,
		Output:     msg.Usage.OutputTokens,
		CacheRead:  msg.Usage.CacheReadInputTokens,
		CacheWrite: msg.Usage.CacheCreationInputTokens,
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

	var msg claudeMessage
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
		totalTokens  model.TokenUsage
		breakdowns   []model.ModelBreakdown
		sumEntryCost float64
	)

	for modelName, mu := range st.latestModelUsage {
		u := model.TokenUsage{
			Input:      mu.InputTokens,
			Output:     mu.OutputTokens,
			CacheRead:  mu.CacheReadInputTokens,
			CacheWrite: mu.CacheCreationInputTokens,
			Reasoning:  mu.ThinkingTokens,
		}
		totalTokens.Add(u)

		cost := mu.CostUSD
		src := costSourceReported

		if cost == 0 {
			cost, src = calc.Estimate(modelName, u)
		}

		sumEntryCost += cost
		breakdowns = append(breakdowns, model.ModelBreakdown{
			Model:      modelName,
			Tokens:     u,
			CostUSD:    cost,
			CostSource: src,
		})
	}

	// Some sessions have cost-state with empty modelUsage; keep assistant token counts if so.
	if totalTokens.Total() == 0 && len(st.dedupOrder) > 0 {
		for _, k := range st.dedupOrder {
			totalTokens.Add(st.dedup[k].usage)
		}
	}

	st.sess.Tokens = totalTokens
	st.sess.Models = sortModelBreakdowns(breakdowns)
	st.sess.PrimaryModel = pickPrimaryModel(st.sess.Models)

	if st.latestCostState.TotalCostUSD > 0 {
		st.sess.CostUSD = st.latestCostState.TotalCostUSD
		st.sess.CostSource = costSourceReported
	} else {
		st.sess.CostUSD = sumEntryCost
		st.sess.CostSource = dominantCostSource(st.sess.Models)
	}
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

		if m.CostSource == "estimated" {
			return "estimated"
		}
	}

	for _, m := range models {
		if m.CostSource == "free" {
			return "free"
		}
	}

	return modelUnknown
}
