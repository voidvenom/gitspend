package parser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	maxCodexDecompressedBytes int64  = 512 * 1024 * 1024 // 512 MiB zstd bomb guard
	maxCodexZstdWindowBytes   uint64 = 32 * 1024 * 1024  // 32 MiB max decoder window
	maxCodexZstdMemoryBytes   uint64 = 64 * 1024 * 1024  // 64 MiB max decoder memory
)

var errDecompressedSizeExceeded = errors.New("decompressed session log exceeds maximum allowed size")

type codexEnvelope struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexPayload struct {
	Type             string            `json:"type"`
	ID               string            `json:"id"`
	SessionID        string            `json:"session_id"`
	CWD              string            `json:"cwd"`
	Timestamp        string            `json:"timestamp"`
	Model            string            `json:"model"`
	ModelProvider    string            `json:"model_provider"`
	Output           json.RawMessage   `json:"output"`
	Git              *codexGitMeta     `json:"git"`
	Info             *codexTokenInfo   `json:"info"`
	ThreadTokenUsage *codexTokenTotals `json:"thread_token_usage"`
	TurnTokenUsage   *codexTokenTotals `json:"turn_token_usage"`
	Usage            *codexTokenTotals `json:"usage"`
}

type codexGitMeta struct {
	Branch        string `json:"branch"`
	CommitHash    string `json:"commit_hash"`
	RepositoryURL string `json:"repository_url"`
}

type codexTokenInfo struct {
	TotalTokenUsage *codexTokenTotals `json:"total_token_usage"`
	LastTokenUsage  *codexTokenTotals `json:"last_token_usage"`
}

type codexTokenTotals struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

type limitedStreamReader struct {
	r     io.Reader
	limit int64
	read  int64
}

var codexZstdPool = sync.Pool{
	New: func() any {
		dec, err := newCodexZstdReader(nil)
		if err != nil {
			return nil
		}

		return dec
	},
}

func newCodexZstdReader(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(
		r,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(maxCodexZstdWindowBytes),
		zstd.WithDecoderMaxMemory(maxCodexZstdMemoryBytes),
	)
}

func (l *limitedStreamReader) Read(p []byte) (int, error) {
	if l.read > l.limit {
		return 0, errDecompressedSizeExceeded
	}

	remaining := l.limit - l.read
	if int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}

	n, err := l.r.Read(p)
	l.read += int64(n)

	if l.read > l.limit {
		return 0, errDecompressedSizeExceeded
	}

	return n, err
}

type codexParseState struct {
	sess            model.Session
	modelCounts     map[string]int
	primaryModel    string
	maxCum          codexTokenTotals
	fallbackLastSum codexTokenTotals
	hasCumulative   bool
	tokenEvents     int
	curErrStreak    int
}

var exitCodeErrRe = regexp.MustCompile(`(?i)(exit code:\s*[1-9]\d*|process exited with code\s+[1-9]\d*|"exit_code"\s*:\s*[1-9]\d*|"is_error"\s*:\s*true)`)

func parseCodexDir(ctx context.Context, codexDir string, since time.Time, calc *pricing.Calculator) ([]model.Session, []string) {
	if ctx.Err() != nil {
		return nil, nil
	}

	if _, err := os.Stat(codexDir); err != nil {
		return nil, nil
	}

	var paths []string

	walkErr := filepath.WalkDir(codexDir, func(path string, d fs.DirEntry, err error) error {
		if cErr := ctx.Err(); cErr != nil {
			return fmt.Errorf("codex walk canceled: %w", cErr)
		}

		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // skip unreadable entries and continue walking remaining session logs
		}

		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".jsonl") && !strings.HasSuffix(lower, ".jsonl.zst") {
			return nil
		}

		if !since.IsZero() {
			if info, statErr := d.Info(); statErr == nil && info.ModTime().Before(since) {
				return nil
			}
		}

		paths = append(paths, path)

		return nil
	})

	var warnings []string
	if walkErr != nil && !errors.Is(walkErr, ctx.Err()) {
		warnings = append(warnings, fmt.Sprintf("codex walk warning: %v", walkErr))
	}

	parsed, poolWarns := runWorkerPool(ctx, paths, func(c context.Context, path string) (model.Session, string, error) {
		return parseCodexFile(c, path, calc)
	})
	warnings = append(warnings, poolWarns...)

	sessions := make([]model.Session, 0, len(parsed))
	for _, s := range parsed {
		if s.Tokens.Total() == 0 && s.CostUSD == 0 {
			continue
		}

		sessions = append(sessions, s)
	}

	return sessions, warnings
}

func parseCodexFile(ctx context.Context, path string, calc *pricing.Calculator) (model.Session, string, error) {
	cleanPath := filepath.Clean(path)

	f, info, err := openRegularFileNoFollow(cleanPath)
	if err != nil {
		return model.Session{}, fmt.Sprintf("codex open %s: %v", filepath.Base(cleanPath), err), fmt.Errorf("codex open %s: %w", filepath.Base(cleanPath), err)
	}
	defer func() {
		_ = f.Close()
	}()

	isZst := strings.HasSuffix(strings.ToLower(cleanPath), ".zst")
	if !isZst && info.Size() > maxCodexDecompressedBytes {
		return model.Session{},
			fmt.Sprintf("codex transcript %s exceeds %d byte limit", filepath.Base(cleanPath), maxCodexDecompressedBytes),
			fmt.Errorf("codex transcript %s: %w", filepath.Base(cleanPath), errDecompressedSizeExceeded)
	}

	var reader io.Reader = &limitedStreamReader{r: f, limit: maxCodexDecompressedBytes}

	if isZst {
		zr, zerr := acquireCodexZstdReader(f)
		if zerr != nil {
			return model.Session{}, fmt.Sprintf("codex zstd %s: %v", filepath.Base(cleanPath), zerr), fmt.Errorf("codex zstd %s: %w", filepath.Base(cleanPath), zerr)
		}
		defer releaseCodexZstdReader(zr)

		reader = &limitedStreamReader{r: zr, limit: maxCodexDecompressedBytes}
	}

	baseID := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(cleanPath), ".zst"), ".jsonl")
	state := &codexParseState{
		sess: model.Session{
			ID:         baseID,
			Agent:      model.AgentCodex,
			SourcePath: cleanPath,
		},
		modelCounts: make(map[string]int),
	}

	readErr := readLines(reader, func(raw []byte) error {
		if cErr := ctx.Err(); cErr != nil {
			return fmt.Errorf("codex parse canceled: %w", cErr)
		}

		state.processLine(raw)

		return nil
	})
	if readErr != nil {
		return model.Session{}, fmt.Sprintf("codex read %s: %v", filepath.Base(cleanPath), readErr), fmt.Errorf("codex read %s: %w", filepath.Base(cleanPath), readErr)
	}

	state.finalize(info, calc)

	return state.sess, "", nil
}

func acquireCodexZstdReader(r io.Reader) (*zstd.Decoder, error) {
	if dec, ok := codexZstdPool.Get().(*zstd.Decoder); ok && dec != nil {
		if err := dec.Reset(r); err == nil {
			return dec, nil
		}

		dec.Close()
	}

	return newCodexZstdReader(r)
}

func releaseCodexZstdReader(dec *zstd.Decoder) {
	if dec == nil {
		return
	}

	if err := dec.Reset(nil); err != nil {
		dec.Close()
		return
	}

	codexZstdPool.Put(dec)
}

func (st *codexParseState) processLine(raw []byte) {
	var env codexEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	if ts := parseFlexibleTimestamp(env.Timestamp); !ts.IsZero() {
		if st.sess.StartTime.IsZero() || ts.Before(st.sess.StartTime) {
			st.sess.StartTime = ts
		}

		if st.sess.EndTime.IsZero() || ts.After(st.sess.EndTime) {
			st.sess.EndTime = ts
		}
	}

	if len(env.Payload) == 0 {
		return
	}

	var pl codexPayload
	if err := json.Unmarshal(env.Payload, &pl); err != nil {
		return
	}

	switch env.Type {
	case "session_meta":
		st.applySessionMeta(pl)
	case "turn_context":
		st.sess.TurnCount++

		if pl.CWD != "" && st.sess.CWD == "" {
			st.sess.CWD = pl.CWD
		}

		if pl.Model != "" {
			st.modelCounts[pl.Model]++
			st.primaryModel = pl.Model
		}
	case "event_msg":
		st.applyEventMsg(pl)
	case "token_usage_record":
		st.applyTokenUsageRecord(pl)
	case "response_item":
		st.applyResponseItem(pl)
	}
}

func (st *codexParseState) applySessionMeta(pl codexPayload) {
	if pl.ID != "" {
		st.sess.ID = pl.ID
	} else if pl.SessionID != "" {
		st.sess.ID = pl.SessionID
	}

	if pl.CWD != "" && st.sess.CWD == "" {
		st.sess.CWD = pl.CWD
	}

	if ts := parseFlexibleTimestamp(pl.Timestamp); !ts.IsZero() {
		if st.sess.StartTime.IsZero() || ts.Before(st.sess.StartTime) {
			st.sess.StartTime = ts
		}
	}

	if pl.Git != nil {
		if pl.Git.Branch != "" && st.sess.GitBranch == "" {
			st.sess.GitBranch = pl.Git.Branch
		}

		if pl.Git.CommitHash != "" && st.sess.GitCommit == "" {
			st.sess.GitCommit = pl.Git.CommitHash
		}

		if pl.Git.RepositoryURL != "" && st.sess.RepoName == "" {
			st.sess.RepoName = repoNameFromURL(pl.Git.RepositoryURL)
		}
	}
}

func (st *codexParseState) applyEventMsg(pl codexPayload) {
	switch pl.Type {
	case "token_count":
		st.tokenEvents++

		if pl.Info == nil {
			return
		}

		if pl.Info.TotalTokenUsage != nil && pl.Info.TotalTokenUsage.TotalTokens > 0 {
			st.hasCumulative = true
			st.maxCum = maxTotals(st.maxCum, *pl.Info.TotalTokenUsage)
		} else if pl.Info.LastTokenUsage != nil {
			addTotals(&st.fallbackLastSum, *pl.Info.LastTokenUsage)
		}
	case "turn_aborted":
		st.sess.AbortedCount++
	case "compaction":
		st.sess.CompactionCount++
	}
}

func (st *codexParseState) applyTokenUsageRecord(pl codexPayload) {
	st.tokenEvents++

	switch {
	case pl.ThreadTokenUsage != nil && pl.ThreadTokenUsage.TotalTokens > 0:
		st.hasCumulative = true
		st.maxCum = maxTotals(st.maxCum, *pl.ThreadTokenUsage)
	case pl.TurnTokenUsage != nil && pl.TurnTokenUsage.TotalTokens > 0:
		st.fallbackLastSum = maxTotals(st.fallbackLastSum, *pl.TurnTokenUsage)
	case pl.Usage != nil && pl.Usage.TotalTokens > 0:
		addTotals(&st.fallbackLastSum, *pl.Usage)
	}
}

func (st *codexParseState) applyResponseItem(pl codexPayload) {
	if pl.Type != "custom_tool_call_output" && pl.Type != "function_call_output" {
		return
	}

	if isCodexToolError(pl.Output) {
		st.sess.ToolErrorCount++
		st.curErrStreak++

		if st.curErrStreak > st.sess.MaxErrorStreak {
			st.sess.MaxErrorStreak = st.curErrStreak
		}
	} else {
		st.curErrStreak = 0
	}
}

func (st *codexParseState) finalize(info fs.FileInfo, calc *pricing.Calculator) {
	if st.sess.TurnCount == 0 && st.tokenEvents > 0 {
		st.sess.TurnCount = st.tokenEvents
	}

	// Pick the most frequent model used in turn_context (deterministic tie-break).
	bestCount := -1
	for m, cnt := range st.modelCounts {
		if cnt > bestCount || (cnt == bestCount && m < st.primaryModel) {
			bestCount = cnt
			st.primaryModel = m
		}
	}

	if st.primaryModel == "" {
		st.primaryModel = "gpt-5"
	}

	st.sess.PrimaryModel = st.primaryModel

	chosen := st.fallbackLastSum
	if st.hasCumulative {
		chosen = st.maxCum
	}

	// In Codex logs, cached_input_tokens is a subset of input_tokens and
	// reasoning_output_tokens is a subset of output_tokens.
	cachedIn := max(0, chosen.CachedInputTokens)
	nonCachedIn := max(0, max(0, chosen.InputTokens)-cachedIn)
	st.sess.Tokens = model.TokenUsage{
		Input:      nonCachedIn,
		CacheRead:  cachedIn,
		CacheWrite: max(0, chosen.CacheWriteInputTokens),
		Output:     max(0, chosen.OutputTokens),
		Reasoning:  max(0, chosen.ReasoningOutputTokens),
	}

	cost, src := calc.Estimate(st.primaryModel, st.sess.Tokens)
	st.sess.CostUSD = cost
	st.sess.CostSource = src
	st.sess.Models = []model.ModelBreakdown{
		{
			Model:      st.primaryModel,
			Tokens:     st.sess.Tokens,
			CostUSD:    cost,
			CostSource: src,
		},
	}

	if (st.sess.StartTime.IsZero() || st.sess.EndTime.IsZero()) && info != nil {
		if st.sess.EndTime.IsZero() {
			st.sess.EndTime = info.ModTime()
		}

		if st.sess.StartTime.IsZero() {
			st.sess.StartTime = st.sess.EndTime
		}
	}

	if !st.sess.StartTime.IsZero() && !st.sess.EndTime.IsZero() && st.sess.EndTime.After(st.sess.StartTime) {
		st.sess.DurationMs = st.sess.EndTime.Sub(st.sess.StartTime).Milliseconds()
	}
}

func addTotals(dst *codexTokenTotals, src codexTokenTotals) {
	dst.InputTokens += src.InputTokens
	dst.CachedInputTokens += src.CachedInputTokens
	dst.CacheWriteInputTokens += src.CacheWriteInputTokens
	dst.OutputTokens += src.OutputTokens
	dst.ReasoningOutputTokens += src.ReasoningOutputTokens
	dst.TotalTokens += src.TotalTokens
}

func maxTotals(a, b codexTokenTotals) codexTokenTotals {
	if b.TotalTokens > a.TotalTokens {
		return b
	}

	if b.TotalTokens == a.TotalTokens && (b.InputTokens+b.OutputTokens) > (a.InputTokens+a.OutputTokens) {
		return b
	}

	return a
}

func isCodexToolError(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return exitCodeErrRe.MatchString(asStr)
	}

	return exitCodeErrRe.MatchString(string(raw))
}

func repoNameFromURL(rawURL string) string {
	return sanitize.RepoNameFromURL(rawURL)
}
