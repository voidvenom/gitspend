package parser

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

func TestClaudeParserDedupCostStateAndErrorStreak(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "proj-a")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Session 1: has cost-state + streaming assistant + error streak of 4 + malformed JSON line
	s1 := strings.Join([]string{
		`{"type":"ai-title","sessionId":"sess-1","aiTitle":"Fix parser"}`,
		`{corrupt-json-line`,
		`{"type":"assistant","sessionId":"sess-1","cwd":"/tmp/myrepo","gitBranch":"feat/cost","timestamp":"2026-12-10T10:00:00Z","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":1000,"output_tokens":50,"cache_read_input_tokens":5000,"cache_creation_input_tokens":200}}}`,
		`{"type":"assistant","sessionId":"sess-1","cwd":"/tmp/myrepo","gitBranch":"feat/cost","timestamp":"2026-12-10T10:00:02Z","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":1000,"output_tokens":250,"cache_read_input_tokens":5000,"cache_creation_input_tokens":200}}}`,
		`{"type":"user","sessionId":"sess-1","timestamp":"2026-12-10T10:01:00Z","message":{"content":[{"type":"tool_result","is_error":true},{"type":"tool_result","is_error":true}]}}`,
		`{"type":"user","sessionId":"sess-1","timestamp":"2026-12-10T10:01:10Z","message":{"content":[{"type":"tool_result","is_error":true},{"type":"tool_result","is_error":true}]}}`,
		`{"type":"user","sessionId":"sess-1","timestamp":"2026-12-10T10:01:20Z","message":{"content":[{"type":"tool_result","is_error":false}]}}`,
		`{"type":"cost-state","sessionId":"sess-1","totalCostUSD":1.25,"totalLinesAdded":40,"totalLinesRemoved":10,"totalDuration":12000,"modelUsage":{"claude-sonnet-5-5":{"inputTokens":2000,"outputTokens":400,"cacheReadInputTokens":8000,"cacheCreationInputTokens":500,"costUSD":1.25}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(projDir, "sess-1.jsonl"), []byte(s1), 0o600); err != nil {
		t.Fatal(err)
	}

	// Session 2: no cost-state -> deduplicate streaming message m2 + unknown model check
	s2 := strings.Join([]string{
		`{"type":"assistant","sessionId":"sess-2","cwd":"/tmp/other","gitBranch":"main","timestamp":"2026-12-10T12:00:00Z","message":{"id":"m2","model":"claude-sonnet-5-5","usage":{"input_tokens":100000,"output_tokens":1000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"assistant","sessionId":"sess-2","cwd":"/tmp/other","gitBranch":"main","timestamp":"2026-12-10T12:00:05Z","message":{"id":"m2","model":"claude-sonnet-5-5","usage":{"input_tokens":100000,"output_tokens":10000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(projDir, "sess-2.jsonl"), []byte(s2), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, warns := parseClaudeDir(context.Background(), tmp, time.Time{}, pricing.NewDefault())
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %v", warns)
	}

	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(sessions))
	}

	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}

	got1 := byID["sess-1"]
	if got1.CostUSD != 1.25 || got1.CostSource != "reported" {
		t.Fatalf("sess-1 cost mismatch: %v %q", got1.CostUSD, got1.CostSource)
	}

	if got1.LinesAdded != 40 || got1.LinesRemoved != 10 {
		t.Fatalf("sess-1 lines mismatch: +%d/-%d", got1.LinesAdded, got1.LinesRemoved)
	}

	if got1.ToolErrorCount != 4 || got1.MaxErrorStreak != 4 {
		t.Fatalf("sess-1 error counts mismatch: err=%d streak=%d", got1.ToolErrorCount, got1.MaxErrorStreak)
	}

	rawSess1, err := json.Marshal(got1)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(rawSess1, []byte("Fix parser")) || bytes.Contains(rawSess1, []byte(`"title"`)) {
		t.Fatalf("privacy violation: ai-title leaked into Session JSON: %s", string(rawSess1))
	}

	got2 := byID["sess-2"]
	if got2.TurnCount != 1 {
		t.Fatalf("expected sess-2 dedup turn count=1, got %d", got2.TurnCount)
	}

	if got2.Tokens.Input != 100000 || got2.Tokens.Output != 10000 {
		t.Fatalf("sess-2 dedup token mismatch: %+v", got2.Tokens)
	}
}

func TestReadLinesMultiMBAndBoundedOversizedLine(t *testing.T) {
	t.Parallel()

	t.Run("handles >1MB single JSONL line cleanly", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		projDir := filepath.Join(tmp, "proj-big")
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}

		// >1.5 MB content payload inside a single JSONL line (would fail bufio.Scanner default 64KB/1MB limits).
		bigBlob := strings.Repeat("x", 1_600_000)
		content := strings.Join([]string{
			`{"type":"user","sessionId":"big-1","timestamp":"2026-12-10T10:00:00Z","message":{"content":[{"type":"text","text":"` + bigBlob + `"}]}}`,
			`{"type":"assistant","sessionId":"big-1","timestamp":"2026-12-10T10:00:05Z","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":50000,"output_tokens":1000}}}`,
		}, "\n")

		if err := os.WriteFile(filepath.Join(projDir, "big-1.jsonl"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		sessions, warns := parseClaudeDir(context.Background(), tmp, time.Time{}, pricing.NewDefault())
		if len(warns) != 0 {
			t.Fatalf("unexpected warnings: %v", warns)
		}

		if len(sessions) != 1 || sessions[0].ID != "big-1" || sessions[0].Tokens.Input != 50000 {
			t.Fatalf("unexpected sessions from >1MB JSONL: %+v", sessions)
		}
	})

	t.Run("skips single line exceeding limit and continues", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name     string
			limit    int
			oversize int
		}{
			{name: "smaller than readBufferSize", limit: 1024, oversize: 4096},
			{name: "larger than readBufferSize", limit: 200 * 1024, oversize: 450 * 1024},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				payload := "first\n" + strings.Repeat("A", tt.oversize) + "\nlast\n" + strings.Repeat("B", tt.oversize)

				var got []string
				err := readLinesWithLimit(strings.NewReader(payload), tt.limit, func(b []byte) error {
					got = append(got, string(b))
					return nil
				})
				if err != nil {
					t.Fatalf("readLinesWithLimit error: %v", err)
				}

				if len(got) != 2 || got[0] != "first" || got[1] != "last" {
					t.Fatalf("got lines %v, want [first last]", got)
				}
			})
		}
	})

	t.Run("default 32MB limit skips >32MB streaming line without OOM", func(t *testing.T) {
		t.Parallel()

		r := io.MultiReader(
			strings.NewReader("before\n"),
			&repeatByteReader{b: 'Z', remaining: maxLineBytes + 64*1024},
			strings.NewReader("\nafter"),
		)

		var got []string
		if err := readLines(r, func(b []byte) error {
			got = append(got, string(b))
			return nil
		}); err != nil {
			t.Fatalf("readLines error: %v", err)
		}

		if len(got) != 2 || got[0] != "before" || got[1] != "after" {
			t.Fatalf("got %v, want [before after]", got)
		}
	})
}

type repeatByteReader struct {
	b         byte
	remaining int
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}

	n := min(len(p), r.remaining)
	for i := range n {
		p[i] = r.b
	}

	r.remaining -= n

	return n, nil
}

func TestCodexParserJSONLAndZstdCumulative(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	calc := pricing.NewDefault()

	lines := strings.Join([]string{
		`{"type":"session_meta","timestamp":"2026-12-10T09:00:00Z","payload":{"id":"cdx-1","cwd":"/tmp/myproj","git":{"branch":"feat/zstd","commit_hash":"abc123","repository_url":"https://github.com/acme/myproj.git"}}}`,
		`{"type":"turn_context","timestamp":"2026-12-10T09:00:01Z","payload":{"model":"gpt-6-sol","cwd":"/tmp/myproj"}}`,
		`not valid json`,
		`{"type":"event_msg","timestamp":"2026-12-10T09:00:10Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100000,"cached_input_tokens":80000,"cache_write_input_tokens":0,"output_tokens":2000,"reasoning_output_tokens":500,"total_tokens":102000}}}}`,
		`{"type":"event_msg","timestamp":"2026-12-10T09:00:20Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":250000,"cached_input_tokens":200000,"cache_write_input_tokens":0,"output_tokens":5000,"reasoning_output_tokens":1200,"total_tokens":255000}}}}`,
		`{"type":"response_item","timestamp":"2026-12-10T09:00:25Z","payload":{"type":"custom_tool_call_output","output":"Exit code: 1\nbuild failed"}}`,
		`{"type":"event_msg","timestamp":"2026-12-10T09:00:30Z","payload":{"type":"compaction"}}`,
		`{"type":"event_msg","timestamp":"2026-12-10T09:00:35Z","payload":{"type":"turn_aborted"}}`,
	}, "\n")

	if err := os.WriteFile(filepath.Join(tmp, "plain.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	zstPath := filepath.Join(tmp, "compressed.jsonl.zst")

	zf, err := os.Create(zstPath)
	if err != nil {
		t.Fatal(err)
	}

	zw, err := zstd.NewWriter(zf)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := zw.Write([]byte(lines)); err != nil {
		t.Fatal(err)
	}

	_ = zw.Close()
	_ = zf.Close()

	sessions, warns := parseCodexDir(context.Background(), tmp, time.Time{}, calc)
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %v", warns)
	}

	if len(sessions) != 2 {
		t.Fatalf("expected 2 parsed codex sessions, got %d", len(sessions))
	}

	for _, s := range sessions {
		if s.Tokens.Input != 50000 || s.Tokens.CacheRead != 200000 || s.Tokens.Output != 5000 {
			t.Fatalf("codex cumulative token mismatch (possible double counting): %+v", s.Tokens)
		}

		if s.GitBranch != "feat/zstd" || s.RepoName != "myproj" {
			t.Fatalf("codex git meta mismatch: branch=%q repo=%q", s.GitBranch, s.RepoName)
		}

		if s.ToolErrorCount != 1 || s.CompactionCount != 1 || s.AbortedCount != 1 {
			t.Fatalf("codex signal counters mismatch: err=%d comp=%d abort=%d", s.ToolErrorCount, s.CompactionCount, s.AbortedCount)
		}

		if s.CostUSD <= 0 {
			t.Fatalf("expected positive estimated cost, got %v", s.CostUSD)
		}
	}
}

func TestOpenCodeSQLiteParserAndAllowlist(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "opencode.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}

	schema := `
	CREATE TABLE session_v2 (
		id TEXT PRIMARY KEY,
		directory TEXT,
		title TEXT,
		summary_additions INTEGER,
		summary_deletions INTEGER,
		summary_files INTEGER,
		cost REAL,
		tokens_input INTEGER,
		tokens_output INTEGER,
		tokens_reasoning INTEGER,
		tokens_cache_read INTEGER,
		tokens_cache_write INTEGER,
		model TEXT,
		time_created INTEGER,
		time_updated INTEGER
	);
	CREATE TABLE session_message (
		id TEXT PRIMARY KEY,
		session_id TEXT
	);`
	if _, err := db.ExecContext(t.Context(), schema); err != nil {
		t.Fatal(err)
	}

	nowMs := time.Now().UnixMilli()
	_, err = db.ExecContext(t.Context(), `INSERT INTO session_v2 VALUES
		('ses-oc-1', '/tmp/app', 'Build feature', 120, 30, 4, 0.0, 100000, 5000, 2000, 400000, 0, '{"id":"nararoute/cx/gpt-5.6-sol","providerID":"openai"}', ?, ?),
		('ses-oc-free', '/tmp/app', 'Free run', 10, 2, 1, 0.0, 50000, 1000, 0, 0, 0, '{"id":"deepseek-v4.1-flash-free","providerID":"opencode"}', ?, ?)`,
		nowMs-60000, nowMs, nowMs-30000, nowMs)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = db.ExecContext(t.Context(), `INSERT INTO session_message VALUES ('m1', 'ses-oc-1'), ('m2', 'ses-oc-1'), ('m3', 'ses-oc-free')`)
	_ = db.Close()

	sessions, warns := parseOpenCodeDB(context.Background(), dbPath, time.Time{}, pricing.NewDefault())
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %v", warns)
	}

	if len(sessions) != 2 {
		t.Fatalf("expected 2 opencode sessions, got %d", len(sessions))
	}

	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}

	s1 := byID["ses-oc-1"]
	if s1.PrimaryModel != "nararoute/cx/gpt-5.6-sol" || s1.TurnCount != 2 || s1.LinesAdded != 120 {
		t.Fatalf("opencode paid session mismatch: %+v", s1)
	}

	if s1.CostUSD <= 0 || s1.CostSource != "estimated" {
		t.Fatalf("expected estimated cost > 0, got %v %q", s1.CostUSD, s1.CostSource)
	}

	s2 := byID["ses-oc-free"]
	if s2.CostUSD != 0 || s2.CostSource != "free" {
		t.Fatalf("expected free/$0 for free model, got %v %q", s2.CostUSD, s2.CostSource)
	}

	// Verify SQL table allowlists reject arbitrary/injected table names.
	roDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = roDB.Close()
	}()

	if _, err := tableColumns(context.Background(), roDB, "session_v2; DROP TABLE session_v2"); err == nil {
		t.Fatal("expected tableColumns to reject non-allowlisted table")
	}

	if err := loadOpenCodeTurnCounts(context.Background(), roDB, "users", map[string]int{}); err == nil {
		t.Fatal("expected loadOpenCodeTurnCounts to reject non-allowlisted table")
	}

	if _, err := buildOpenCodeSessionQuery("sqlite_master", map[string]bool{}); err == nil {
		t.Fatal("expected buildOpenCodeSessionQuery to reject non-allowlisted table")
	}
}

func TestOpenCodeLegacySessionAndPartialColumns(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "legacy-opencode.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// Legacy "session" table missing summary_additions/deletions/files, tokens_reasoning, tokens_cache_write, directory.
	schema := `
	CREATE TABLE session (
		id TEXT PRIMARY KEY,
		path TEXT,
		title TEXT,
		cost REAL,
		tokens_input INTEGER,
		tokens_output INTEGER,
		tokens_cache_read INTEGER,
		model TEXT,
		time_created INTEGER,
		time_updated INTEGER
	);
	CREATE TABLE message (
		id TEXT PRIMARY KEY,
		session_id TEXT,
		body TEXT
	);`
	if _, err := db.ExecContext(t.Context(), schema); err != nil {
		t.Fatal(err)
	}

	nowSec := time.Now().Unix()
	_, err = db.ExecContext(t.Context(), `INSERT INTO session VALUES
		('legacy-1', '/tmp/legacy-repo', 'Legacy run', 0.42, 10000, 500, 2000, 'claude-sonnet-5', ?, ?)`,
		nowSec-120, nowSec)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = db.ExecContext(t.Context(), `INSERT INTO message VALUES ('m1', 'legacy-1', 'RAW_SECRET_PROMPT'), ('m2', 'legacy-1', 'RAW_SECRET_REPLY')`)
	_ = db.Close()

	sessions, warns := parseOpenCodeDB(context.Background(), dbPath, time.Time{}, pricing.NewDefault())
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %v", warns)
	}

	if len(sessions) != 1 {
		t.Fatalf("expected 1 legacy opencode session, got %d", len(sessions))
	}

	got := sessions[0]
	if got.ID != "legacy-1" || got.CWD != "/tmp/legacy-repo" || got.TurnCount != 2 || got.CostUSD != 0.42 {
		t.Fatalf("unexpected legacy opencode session: %+v", got)
	}
}

func TestGeminiParserAndUnknownModel(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	chatsDir := filepath.Join(tmp, "proj-hash", "chats")
	if err := os.MkdirAll(chatsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	valid := `{
		"sessionId": "gem-1",
		"cwd": "/tmp/gemrepo",
		"startTime": "2026-12-10T08:00:00Z",
		"lastUpdated": "2026-12-10T08:05:00Z",
		"messages": [
			{
				"id": "g1",
				"type": "gemini",
				"model": "unknown-custom-gemini-99",
				"timestamp": "2026-12-10T08:02:00Z",
				"tokens": {"input": 10000, "output": 500, "cached": 4000, "thoughts": 100}
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(chatsDir, "gem-1.json"), []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(chatsDir, "bad.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, warns := parseGeminiDir(context.Background(), tmp, time.Time{}, pricing.NewDefault())
	if len(warns) != 1 {
		t.Fatalf("expected 1 warning for corrupt json, got %v", warns)
	}

	if len(sessions) != 1 {
		t.Fatalf("expected 1 valid gemini session, got %d", len(sessions))
	}

	if sessions[0].CostUSD != 0 || sessions[0].CostSource != "unknown" {
		t.Fatalf("expected zero cost with unknown source, got %v %q", sessions[0].CostUSD, sessions[0].CostSource)
	}

	if sessions[0].Tokens.Input != 6000 || sessions[0].Tokens.CacheRead != 4000 {
		t.Fatalf("gemini non-cached token math mismatch: %+v", sessions[0].Tokens)
	}
}

func TestPrivacyInvariantNoRawPromptsOrBodiesStored(t *testing.T) {
	t.Parallel()

	const (
		secretPrompt = "SUPER_SECRET_USER_PROMPT_DO_NOT_LEAK"
		secretOutput = "RAW_SOURCE_CODE_AND_API_KEY_12345"
	)

	tmp := t.TempDir()
	claudeDir := filepath.Join(tmp, "claude", "p1")
	codexDir := filepath.Join(tmp, "codex")
	geminiDir := filepath.Join(tmp, "gemini", "h1", "chats")

	for _, d := range []string{claudeDir, codexDir, geminiDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	claudeLog := strings.Join([]string{
		`{"type":"ai-title","sessionId":"c-priv","aiTitle":"` + secretPrompt + `"}`,
		`{"type":"user","sessionId":"c-priv","timestamp":"2026-12-10T10:00:00Z","message":{"content":[{"type":"text","text":"` + secretPrompt + `"},{"type":"tool_result","is_error":true,"content":"` + secretOutput + `"}]}}`,
		`{"type":"assistant","sessionId":"c-priv","timestamp":"2026-12-10T10:00:01Z","message":{"id":"m1","model":"claude-sonnet-5","content":[{"type":"text","text":"` + secretOutput + `"}],"usage":{"input_tokens":100,"output_tokens":50}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(claudeDir, "c-priv.jsonl"), []byte(claudeLog), 0o600); err != nil {
		t.Fatal(err)
	}

	codexLog := strings.Join([]string{
		`{"type":"session_meta","timestamp":"2026-12-10T10:00:00Z","payload":{"id":"x-priv"}}`,
		`{"type":"response_item","timestamp":"2026-12-10T10:00:01Z","payload":{"type":"function_call_output","output":"Exit code: 1\n` + secretOutput + `"}}`,
		`{"type":"event_msg","timestamp":"2026-12-10T10:00:02Z","payload":{"type":"user_message","message":"` + secretPrompt + `"}}`,
		`{"type":"event_msg","timestamp":"2026-12-10T10:00:03Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codexDir, "x-priv.jsonl"), []byte(codexLog), 0o600); err != nil {
		t.Fatal(err)
	}

	geminiLog := `{"sessionId":"g-priv","messages":[{"id":"1","model":"gemini-2.5-pro","content":"` + secretPrompt + `","tokens":{"input":100,"output":20}}]}`
	if err := os.WriteFile(filepath.Join(geminiDir, "g-priv.json"), []byte(geminiLog), 0o600); err != nil {
		t.Fatal(err)
	}

	ocDBPath := filepath.Join(tmp, "opencode.db")
	ocDB, err := sql.Open("sqlite", ocDBPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = ocDB.ExecContext(t.Context(), `
		CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT, title TEXT, cost REAL, tokens_input INTEGER, tokens_output INTEGER, model TEXT);
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, prompt TEXT, body TEXT);
		INSERT INTO session_v2 VALUES ('oc-priv', '/tmp/oc', '`+secretPrompt+`', 0.10, 100, 20, 'claude-sonnet-5');
		INSERT INTO message VALUES ('m1', 'oc-priv', '`+secretPrompt+`', '`+secretOutput+`');
	`)
	if err != nil {
		t.Fatal(err)
	}

	_ = ocDB.Close()

	sessions, _, err := DiscoverAll(context.Background(), Options{
		ClaudeDir:  filepath.Join(tmp, "claude"),
		CodexDir:   codexDir,
		OpenCodeDB: ocDBPath,
		GeminiDir:  filepath.Join(tmp, "gemini"),
		Calc:       pricing.NewDefault(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(sessions) != 4 {
		t.Fatalf("expected 4 sessions, got %d", len(sessions))
	}

	raw, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(raw, []byte(secretPrompt)) || bytes.Contains(raw, []byte(secretOutput)) || bytes.Contains(raw, []byte(`"title"`)) {
		t.Fatalf("privacy violation: raw prompt or output leaked into Session JSON: %s", string(raw))
	}
}

func TestOpenCodeSQLiteReadOnlyDSNEncoding(t *testing.T) {
	t.Parallel()

	rawPath := filepath.Join("/tmp/dir?a=1#frag%20", "opencode?mode=rwc#.db")
	dsn := sqliteReadOnlyDSN(rawPath)
	if !strings.HasSuffix(dsn, "?mode=ro&_pragma=busy_timeout(2000)") {
		t.Fatalf("DSN missing mode=ro suffix: %q", dsn)
	}

	pathPart := strings.TrimPrefix(strings.TrimSuffix(dsn, "?mode=ro&_pragma=busy_timeout(2000)"), "file:")
	if strings.ContainsAny(pathPart, "?#") || !strings.Contains(pathPart, "%2520") {
		t.Fatalf("DSN path part did not encode special chars properly: %q", pathPart)
	}

	tmp := t.TempDir()
	plainPath := filepath.Join(tmp, "plain.db")
	dbPath := filepath.Join(tmp, "opencode?mode=rwc#.db")

	db, err := sql.Open("sqlite", plainPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.ExecContext(t.Context(), `
		CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT, cost REAL, tokens_input INTEGER, tokens_output INTEGER, model TEXT);
		INSERT INTO session_v2 VALUES ('oc-dsn', '/tmp/repo', 0.25, 200, 40, 'claude-sonnet-5');
	`)
	if err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	if err := os.Rename(plainPath, dbPath); err != nil {
		t.Fatal(err)
	}

	sessions, warns := parseOpenCodeDB(context.Background(), dbPath, time.Time{}, pricing.NewDefault())
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings opening special-char SQLite path: %v", warns)
	}

	if len(sessions) != 1 || sessions[0].ID != "oc-dsn" {
		t.Fatalf("expected session oc-dsn, got %+v", sessions)
	}
}

func TestWorkerPoolContextCancellationNoLeaks(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())

	paths := make([]string, 50)
	for i := range paths {
		paths[i] = "file"
	}

	var count atomic.Int32
	_, _ = runWorkerPool(ctx, paths, func(_ context.Context, _ string) (int, string, error) {
		if count.Add(1) >= 3 {
			cancel()
		}

		return 1, "", nil
	})

	// Allow scheduler to settle briefly and confirm no leaked pool goroutines remain.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			break
		}

		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}

	if _, _, err := DiscoverAll(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from DiscoverAll on canceled ctx, got %v", err)
	}
}

func TestParserBoundaryAndStartTimeFixes(t *testing.T) {
	t.Parallel()

	t.Run("limitedStreamReader allows exact limit and rejects limit+1", func(t *testing.T) {
		t.Parallel()

		exact := &limitedStreamReader{r: strings.NewReader("0123456789"), limit: 10}
		got, err := io.ReadAll(exact)
		if err != nil || string(got) != "0123456789" {
			t.Fatalf("exact limit read = (%q, %v), want (0123456789, nil)", got, err)
		}

		over := &limitedStreamReader{r: strings.NewReader("0123456789X"), limit: 10}
		if _, err := io.ReadAll(over); !errors.Is(err, errDecompressedSizeExceeded) {
			t.Fatalf("over limit read err = %v, want errDecompressedSizeExceeded", err)
		}
	})

	t.Run("claude cost-state startTime populates StartTime before modTime fallback", func(t *testing.T) {
		t.Parallel()

		startMs := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC).UnixMilli()
		path := filepath.Join(t.TempDir(), "cs.jsonl")
		line := `{"type":"cost-state","sessionId":"s-cs","startTime":` + strings.TrimSpace(string(mustMarshalInt(startMs))) + `,"totalCostUSD":1.25,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":100,"outputTokens":50,"costUSD":1.25}}}` + "\n"
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}

		sess, _, err := ParseClaudeFile(t.Context(), path, pricing.NewFromMap(nil))
		if err != nil {
			t.Fatal(err)
		}

		if sess.StartTime.UnixMilli() != startMs {
			t.Fatalf("StartTime = %v, want %d ms", sess.StartTime, startMs)
		}
	})

	t.Run("codex and gemini reject non-regular files", func(t *testing.T) {
		t.Parallel()

		dirAsCodex := filepath.Join(t.TempDir(), "fake.jsonl")
		if err := os.Mkdir(dirAsCodex, 0o700); err != nil {
			t.Fatal(err)
		}

		if _, _, err := parseCodexFile(t.Context(), dirAsCodex, pricing.NewFromMap(nil)); err == nil {
			t.Fatal("expected parseCodexFile to reject directory")
		}

		dirAsGemini := filepath.Join(t.TempDir(), "fake.json")
		if err := os.Mkdir(dirAsGemini, 0o700); err != nil {
			t.Fatal(err)
		}

		if _, err := readGeminiBounded(dirAsGemini, 1024); err == nil {
			t.Fatal("expected readGeminiBounded to reject directory")
		}
	})

	t.Run("opencode ignores NULL session_id and clamps infinite cost", func(t *testing.T) {
		t.Parallel()

		dbPath := filepath.Join(t.TempDir(), "oc.db")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()

		stmts := []string{
			`CREATE TABLE session_v2 (id TEXT, directory TEXT, cost REAL, tokens_input INT, tokens_output INT, model TEXT, time_created INT, time_updated INT)`,
			`CREATE TABLE session_message (session_id TEXT)`,
			`INSERT INTO session_message VALUES (NULL), ('oc-1'), ('oc-1')`,
			`INSERT INTO session_v2 VALUES ('oc-1', '/tmp/proj', 1e999, 1000, 500, 'claude-sonnet-4-5', 1777626000000, 1777626060000)`,
		}
		for _, q := range stmts {
			if _, err := db.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}

		calc := pricing.NewFromMap(map[string]pricing.Rate{
			"claude-sonnet-4-5": {InputPer1M: 3, OutputPer1M: 15},
		})
		sessions, warns := parseOpenCodeDB(t.Context(), dbPath, time.Time{}, calc)
		if len(warns) != 0 || len(sessions) != 1 {
			t.Fatalf("got %d sessions, warns=%v", len(sessions), warns)
		}

		if sessions[0].TurnCount != 2 || sessions[0].CostUSD <= 0 || sessions[0].CostUSD > 1 {
			t.Fatalf("unexpected opencode session: turns=%d cost=%v", sessions[0].TurnCount, sessions[0].CostUSD)
		}
	})
}

func mustMarshalInt(v int64) []byte {
	b, _ := json.Marshal(v)
	return b
}
