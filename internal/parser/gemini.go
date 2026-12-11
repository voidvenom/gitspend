package parser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/voidvenom/diffcost/internal/model"
	"github.com/voidvenom/diffcost/internal/pricing"
)

const maxGeminiFileBytes = 64 * 1024 * 1024 // 64 MiB

var errGeminiFileTooLarge = errors.New("gemini session file exceeds maximum size")

type geminiSessionFile struct {
	SessionID   string              `json:"sessionId"`
	ProjectHash string              `json:"projectHash"`
	StartTime   string              `json:"startTime"`
	LastUpdated string              `json:"lastUpdated"`
	CWD         string              `json:"cwd"`
	Messages    []geminiChatMessage `json:"messages"`
}

type geminiChatMessage struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	Timestamp string            `json:"timestamp"`
	Model     string            `json:"model"`
	Tokens    *geminiTokenUsage `json:"tokens"`
}

type geminiTokenUsage struct {
	Input    int64 `json:"input"`
	Output   int64 `json:"output"`
	Cached   int64 `json:"cached"`
	Thoughts int64 `json:"thoughts"`
	Tool     int64 `json:"tool"`
	Total    int64 `json:"total"`
}

func parseGeminiDir(ctx context.Context, geminiDir string, since time.Time, calc *pricing.Calculator) ([]model.Session, []string) {
	if ctx.Err() != nil {
		return nil, nil
	}

	if _, err := os.Stat(geminiDir); err != nil {
		return nil, nil
	}

	paths, err := filepath.Glob(filepath.Join(geminiDir, "*", "chats", "*.json"))
	if err != nil {
		return nil, []string{fmt.Sprintf("gemini glob error: %v", err)}
	}

	if len(paths) == 0 {
		return nil, nil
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
		return parseGeminiFile(c, path, calc)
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

func parseGeminiFile(ctx context.Context, path string, calc *pricing.Calculator) (model.Session, string, error) {
	if err := ctx.Err(); err != nil {
		return model.Session{}, "", fmt.Errorf("gemini parse canceled: %w", err)
	}

	cleanPath := filepath.Clean(path)

	data, err := readGeminiBounded(cleanPath, maxGeminiFileBytes)
	if err != nil {
		return model.Session{}, fmt.Sprintf("gemini read %s: %v", filepath.Base(cleanPath), err), fmt.Errorf("gemini read %s: %w", filepath.Base(cleanPath), err)
	}

	var gf geminiSessionFile
	if err := json.Unmarshal(data, &gf); err != nil {
		return model.Session{}, fmt.Sprintf("gemini parse %s: %v", filepath.Base(cleanPath), err), fmt.Errorf("gemini parse %s: %w", filepath.Base(cleanPath), err)
	}

	id := gf.SessionID
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(cleanPath), ".json")
	}

	sess := model.Session{
		ID:         id,
		Agent:      model.AgentGemini,
		SourcePath: cleanPath,
		CWD:        gf.CWD,
		StartTime:  parseFlexibleTimestamp(gf.StartTime),
		EndTime:    parseFlexibleTimestamp(gf.LastUpdated),
	}

	byModel := accumulateGeminiMessages(&sess, gf.Messages)

	var breakdowns []model.ModelBreakdown

	for mName, u := range byModel {
		billable := u
		billable.Output += u.Reasoning
		cost, src := calc.Estimate(mName, billable)
		sess.CostUSD += cost
		breakdowns = append(breakdowns, model.ModelBreakdown{
			Model:      mName,
			Tokens:     u,
			CostUSD:    cost,
			CostSource: src,
		})
	}

	sess.Models = sortModelBreakdowns(breakdowns)
	sess.PrimaryModel = pickPrimaryModel(sess.Models)
	sess.CostSource = dominantCostSource(sess.Models)

	if sess.DurationMs == 0 && !sess.StartTime.IsZero() && !sess.EndTime.IsZero() && sess.EndTime.After(sess.StartTime) {
		sess.DurationMs = sess.EndTime.Sub(sess.StartTime).Milliseconds()
	}

	return sess, "", nil
}

func readGeminiBounded(cleanPath string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(cleanPath) //nolint:gosec // G304: discovered from user's Gemini log directory
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	if info, err := f.Stat(); err == nil && info.Size() > maxBytes {
		return nil, fmt.Errorf("%d bytes: %w", info.Size(), errGeminiFileTooLarge)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}

	if int64(len(data)) > maxBytes {
		return nil, errGeminiFileTooLarge
	}

	return data, nil
}

func accumulateGeminiMessages(sess *model.Session, messages []geminiChatMessage) map[string]model.TokenUsage {
	byModel := make(map[string]model.TokenUsage)

	for _, m := range messages {
		if ts := parseFlexibleTimestamp(m.Timestamp); !ts.IsZero() {
			if sess.StartTime.IsZero() || ts.Before(sess.StartTime) {
				sess.StartTime = ts
			}

			if sess.EndTime.IsZero() || ts.After(sess.EndTime) {
				sess.EndTime = ts
			}
		}

		if m.Tokens == nil {
			continue
		}

		sess.TurnCount++

		mName := m.Model
		if mName == "" {
			mName = "gemini-2.5-pro"
		}

		nonCached := m.Tokens.Input - m.Tokens.Cached
		if nonCached < 0 {
			nonCached = m.Tokens.Input
		}

		u := model.TokenUsage{
			Input:     nonCached,
			Output:    m.Tokens.Output,
			CacheRead: m.Tokens.Cached,
			Reasoning: m.Tokens.Thoughts,
		}
		cur := byModel[mName]
		cur.Add(u)
		byModel[mName] = cur
		sess.Tokens.Add(u)
	}

	return byModel
}
