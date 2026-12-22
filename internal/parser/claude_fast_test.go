package parser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

func TestParseClaudeFileDirectAndCorrupt(t *testing.T) {
	t.Parallel()

	calc := pricing.NewDefault()
	tmp := t.TempDir()

	t.Run("parses single transcript directly with metadata only", func(t *testing.T) {
		t.Parallel()

		p := filepath.Join(tmp, "active.jsonl")
		lines := strings.Join([]string{
			"\xef\xbb\xbf" + `{"type":"user","sessionId":"sess-active","cwd":"/work/myrepo","gitBranch":"feat/hooks","timestamp":"2026-12-13T09:00:00Z","message":{"content":[{"type":"text","text":"SECRET_PROMPT_SHOULD_NEVER_APPEAR"}]}}`,
			`{"type":"assistant","sessionId":"sess-active","cwd":"/work/myrepo","gitBranch":"feat/hooks","timestamp":"2026-12-13T09:00:05Z","message":{"id":"msg-1","model":"claude-sonnet-4-5","content":[{"type":"text","text":"SECRET_ASSISTANT_REPLY"}],"usage":{"input_tokens":20000,"output_tokens":1500,"cache_read_input_tokens":50000,"cache_creation_input_tokens":2000}}}`,
			`{"type":"user","sessionId":"sess-active","timestamp":"2026-12-13T09:00:10Z","message":{"content":[{"type":"tool_result","is_error":true,"content":"SECRET_TOOL_STDERR"}]}}`,
			`{"type":"cost-state","sessionId":"sess-active","totalCostUSD":0.85,"totalLinesAdded":15,"totalLinesRemoved":3,"totalDuration":10000,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":20000,"outputTokens":1500,"cacheReadInputTokens":50000,"cacheCreationInputTokens":2000,"costUSD":0.85}}}`,
		}, "\n")
		if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}

		sess, warn, err := ParseClaudeFile(context.Background(), p, calc)
		if err != nil {
			t.Fatalf("ParseClaudeFile error: %v", err)
		}

		if warn != "" {
			t.Fatalf("unexpected warning: %q", warn)
		}

		if sess.ID != "sess-active" || sess.Agent != model.AgentClaude || sess.CWD != "/work/myrepo" || sess.GitBranch != "feat/hooks" {
			t.Fatalf("unexpected session metadata: %+v", sess)
		}

		if sess.CostUSD != 0.85 || sess.ToolErrorCount != 1 || sess.MaxErrorStreak != 1 {
			t.Fatalf("unexpected cost/errors: cost=%v errs=%d streak=%d", sess.CostUSD, sess.ToolErrorCount, sess.MaxErrorStreak)
		}

		raw, err := json.Marshal(sess)
		if err != nil {
			t.Fatal(err)
		}

		for _, forbidden := range []string{"SECRET_PROMPT_SHOULD_NEVER_APPEAR", "SECRET_ASSISTANT_REPLY", "SECRET_TOOL_STDERR"} {
			if bytes.Contains(raw, []byte(forbidden)) {
				t.Fatalf("privacy violation: %q leaked into session JSON", forbidden)
			}
		}
	})

	t.Run("empty transcript returns zero-cost session", func(t *testing.T) {
		t.Parallel()

		p := filepath.Join(tmp, "empty-sess.jsonl")
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		sess, _, err := ParseClaudeFile(context.Background(), p, nil)
		if err != nil {
			t.Fatalf("expected nil error for empty fresh transcript, got %v", err)
		}

		if sess.ID != "empty-sess" || sess.CostUSD != 0 || sess.ToolErrorCount != 0 {
			t.Fatalf("unexpected empty session: %+v", sess)
		}
	})

	t.Run("corrupt transcript returns ErrCorruptClaudeLog", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			body string
		}{
			{name: "broken json", body: "{not-json\nstill-broken\n"},
			{name: "json null and primitives", body: "null\n123\n[]\n\"text\"\n"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p := filepath.Join(t.TempDir(), "corrupt.jsonl")
				if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}

				_, _, err := ParseClaudeFile(context.Background(), p, calc)
				if !errors.Is(err, ErrCorruptClaudeLog) {
					t.Fatalf("expected ErrCorruptClaudeLog, got %v", err)
				}
			})
		}
	})

	t.Run("missing file, directory, empty path, and canceled context", func(t *testing.T) {
		t.Parallel()

		if _, _, err := ParseClaudeFile(context.Background(), "", calc); err == nil {
			t.Fatal("expected error for empty path")
		}

		if _, _, err := ParseClaudeFile(context.Background(), filepath.Join(tmp, "missing.jsonl"), calc); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist, got %v", err)
		}

		if _, _, err := ParseClaudeFile(context.Background(), tmp, calc); err == nil {
			t.Fatal("expected error when transcript path is a directory")
		}

		cctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, _, err := ParseClaudeFile(cctx, filepath.Join(tmp, "active.jsonl"), calc); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

func TestParseClaudeDirSinceMtimeAndTimestampFilter(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	projA := filepath.Join(root, "proj-a")
	projB := filepath.Join(root, "proj-b")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Second)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	yesterday := todayStart.Add(-3 * time.Hour)

	// 1. Old mtime file with corrupt body: mtime pre-filter must skip it without even reading it (0 warnings!).
	oldSkipped := filepath.Join(projA, "old-skipped.jsonl")
	if err := os.WriteFile(oldSkipped, []byte("{{{corrupt-old-file"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chtimes(oldSkipped, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}

	// 2. Copied old session (mtime is today, but record timestamps are yesterday): timestamp filter must exclude it.
	copiedOld := filepath.Join(projA, "copied-old.jsonl")
	copiedOldBody := fmt.Sprintf(`{"type":"cost-state","sessionId":"copied-old","cwd":"/repo/a","timestamp":%q,"totalCostUSD":9.99}`, yesterday.UTC().Format(time.RFC3339))
	if err := os.WriteFile(copiedOld, []byte(copiedOldBody+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Today's session 1 (earlier today).
	t1 := todayStart.Add(10 * time.Minute)
	today1 := filepath.Join(projA, "today-1.jsonl")
	today1Body := fmt.Sprintf(`{"type":"cost-state","sessionId":"today-1","cwd":"/repo/a","timestamp":%q,"totalCostUSD":1.50}`, t1.UTC().Format(time.RFC3339))
	if err := os.WriteFile(today1, []byte(today1Body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Today's session 2 (later today, different project).
	t2 := todayStart.Add(30 * time.Minute)
	today2 := filepath.Join(projB, "today-2.jsonl")
	today2Body := fmt.Sprintf(`{"type":"cost-state","sessionId":"today-2","cwd":"/repo/b","timestamp":%q,"totalCostUSD":2.25}`, t2.UTC().Format(time.RFC3339))
	if err := os.WriteFile(today2, []byte(today2Body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, warns := ParseClaudeDirSince(context.Background(), root, todayStart, pricing.NewDefault())
	if len(warns) != 0 {
		t.Fatalf("expected 0 warnings (old corrupt file should be skipped by mtime pre-filter), got %v", warns)
	}

	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions from today, got %d: %+v", len(sessions), sessions)
	}

	if sessions[0].ID != "today-2" || sessions[1].ID != "today-1" {
		t.Fatalf("expected newest-first [today-2, today-1], got [%s, %s]", sessions[0].ID, sessions[1].ID)
	}
}

func TestFindClaudeTranscript(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	projA := filepath.Join(root, "proj-a")
	projB := filepath.Join(root, "proj-b")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(projB, "abc-123.jsonl")
	if err := os.WriteFile(target, []byte(`{"type":"cost-state","sessionId":"abc-123","totalCostUSD":0.1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := FindClaudeTranscript(root, "abc-123")
	if err != nil {
		t.Fatalf("FindClaudeTranscript error: %v", err)
	}

	if got != target {
		t.Fatalf("got %q, want %q", got, target)
	}

	if _, err := FindClaudeTranscript(root, "missing-id"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing session, got %v", err)
	}

	for _, bad := range []string{"", ".", "..", "../escape", "dir/sess", `dir\sess`, "bad\x00id"} {
		if _, err := FindClaudeTranscript(root, bad); err == nil {
			t.Fatalf("expected invalid session id %q to be rejected", bad)
		}
	}
}

func TestParseClaudeFileResumedSessionPostCostStateDelta(t *testing.T) {
	t.Parallel()

	calc := pricing.NewDefault()
	tmp := t.TempDir()

	// Resumed live session: earlier exit wrote cost-state ($1.00), then resumed turns added new assistant usage.
	resumedPath := filepath.Join(tmp, "resumed-live.jsonl")
	resumedBody := strings.Join([]string{
		`{"type":"assistant","sessionId":"resumed-1","cwd":"/work/app","timestamp":"2026-12-13T09:00:00Z","message":{"id":"m1","model":"claude-sonnet-4-5","usage":{"input_tokens":50000,"output_tokens":2000}}}`,
		`{"type":"cost-state","sessionId":"resumed-1","totalCostUSD":1.00,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":50000,"outputTokens":2000,"costUSD":1.00}}}`,
		`{"type":"assistant","sessionId":"resumed-1","cwd":"/work/app","timestamp":"2026-12-13T10:00:00Z","message":{"id":"m2","model":"claude-sonnet-4-5","usage":{"input_tokens":100000,"output_tokens":5000}}}`,
		`{"type":"assistant","sessionId":"resumed-1","cwd":"/work/app","timestamp":"2026-12-13T10:00:02Z","message":{"id":"m2","model":"claude-sonnet-4-5","usage":{"input_tokens":100000,"output_tokens":10000}}}`,
	}, "\n")
	if err := os.WriteFile(resumedPath, []byte(resumedBody+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, _, err := ParseClaudeFile(context.Background(), resumedPath, calc)
	if err != nil {
		t.Fatalf("ParseClaudeFile resumed error: %v", err)
	}

	expectedDelta, _ := calc.Estimate("claude-sonnet-4-5", model.TokenUsage{Input: 100000, Output: 10000})
	if expectedDelta <= 0 {
		t.Fatalf("expected positive pricing estimate for claude-sonnet-4-5, got %v", expectedDelta)
	}

	wantCost := 1.00 + expectedDelta
	if diff := got.CostUSD - wantCost; diff < -1e-9 || diff > 1e-9 {
		t.Fatalf("resumed cost = %.6f, want %.6f (base 1.00 + post-cost-state delta %.6f)", got.CostUSD, wantCost, expectedDelta)
	}

	if got.Tokens.Input != 150000 || got.Tokens.Output != 12000 {
		t.Fatalf("resumed tokens mismatch: got %+v, want input=150000 output=12000", got.Tokens)
	}

	if got.TurnCount != 2 {
		t.Fatalf("resumed turn count = %d, want 2", got.TurnCount)
	}

	if got.CostSource != "estimated" {
		t.Fatalf("resumed cost source = %q, want estimated", got.CostSource)
	}

	// Once a second cost-state snapshot is flushed at exit, it supersedes earlier turns with zero double-counting.
	closedPath := filepath.Join(tmp, "resumed-closed.jsonl")
	closedBody := resumedBody + "\n" + `{"type":"cost-state","sessionId":"resumed-1","totalCostUSD":1.55,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":150000,"outputTokens":12000,"costUSD":1.55}}}` + "\n"
	if err := os.WriteFile(closedPath, []byte(closedBody), 0o600); err != nil {
		t.Fatal(err)
	}

	gotClosed, _, err := ParseClaudeFile(context.Background(), closedPath, calc)
	if err != nil {
		t.Fatalf("ParseClaudeFile closed error: %v", err)
	}

	if gotClosed.CostUSD != 1.55 || gotClosed.CostSource != "reported" {
		t.Fatalf("closed resumed session = (%.4f, %q), want (1.55, reported)", gotClosed.CostUSD, gotClosed.CostSource)
	}

	if gotClosed.Tokens.Input != 150000 || gotClosed.Tokens.Output != 12000 {
		t.Fatalf("closed resumed tokens mismatch: %+v", gotClosed.Tokens)
	}
}

func BenchmarkParseClaudeFile(b *testing.B) {
	tmp := b.TempDir()
	path := filepath.Join(tmp, "bench-session.jsonl")

	var sb strings.Builder
	for i := range 200 {
		fmt.Fprintf(&sb, `{"type":"user","sessionId":"bench-1","cwd":"/work/app","gitBranch":"main","timestamp":"2026-12-13T10:%02d:%02dZ","message":{"content":[{"type":"text","text":"implement step %d with details"}]}}`+"\n", (i/60)%60, i%60, i)
		fmt.Fprintf(&sb, `{"type":"assistant","sessionId":"bench-1","cwd":"/work/app","gitBranch":"main","timestamp":"2026-12-13T10:%02d:%02dZ","message":{"id":"m-%d","model":"claude-sonnet-4-5","content":[{"type":"text","text":"working on step %d"}],"usage":{"input_tokens":5000,"output_tokens":400,"cache_read_input_tokens":30000,"cache_creation_input_tokens":500}}}`+"\n", (i/60)%60, i%60, i, i)
		fmt.Fprintf(&sb, `{"type":"user","sessionId":"bench-1","timestamp":"2026-12-13T10:%02d:%02dZ","message":{"content":[{"type":"tool_result","is_error":%t,"content":"ok"}]}}`+"\n", (i/60)%60, i%60, i%25 == 0)
	}

	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}

	calc := pricing.NewDefault()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		sess, _, err := ParseClaudeFile(ctx, path, calc)
		if err != nil {
			b.Fatal(err)
		}

		if sess.TurnCount != 200 {
			b.Fatalf("expected 200 turns, got %d", sess.TurnCount)
		}
	}
}
