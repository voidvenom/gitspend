package hook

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

	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/pricing"
)

// Public key for synthetic, pre-signed test vectors only.
var fixturePublicKey = []byte{85, 160, 128, 232, 228, 204, 146, 161, 108, 184, 226, 234, 124, 207, 120, 85, 62, 89, 146, 155, 16, 198, 37, 145, 145, 101, 156, 248, 179, 73, 116, 106}

func fixtureLicense(t *testing.T, token string) (string, license.Verifier) {
	t.Helper()

	verifier, err := license.NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	return token, verifier
}

func makePreToolUsePayload(t *testing.T, sessionID, transcriptPath, cwd string) string {
	t.Helper()

	raw, err := json.Marshal(map[string]any{
		"session_id":      sessionID,
		"transcript_path": transcriptPath,
		"cwd":             cwd,
		"permission_mode": "default",
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_use_id":     "toolu_01ABC",
		"tool_input": map[string]any{
			"command": "echo SUPER_SECRET_TOOL_INPUT_999",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func writeClaudeTranscript(t *testing.T, path, sessionID, cwd string, ts time.Time, costUSD float64, toolErrors int) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, `{"type":"user","sessionId":%q,"cwd":%q,"gitBranch":"feat/guard","timestamp":%q,"message":{"content":[{"type":"text","text":"SECRET_PROMPT_TEXT_123"}]}}`+"\n",
		sessionID, cwd, ts.UTC().Format(time.RFC3339))

	for i := range toolErrors {
		fmt.Fprintf(&sb, `{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"content":[{"type":"tool_result","is_error":true,"content":"SECRET_ERR_%d"}]}}`+"\n",
			sessionID, cwd, ts.Add(time.Duration(i+1)*time.Second).UTC().Format(time.RFC3339), i)
	}

	if costUSD > 0 {
		fmt.Fprintf(&sb, `{"type":"cost-state","sessionId":%q,"cwd":%q,"timestamp":%q,"totalCostUSD":%.4f,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":50000,"outputTokens":4000,"costUSD":%.4f}}}`+"\n",
			sessionID, cwd, ts.Add(time.Duration(toolErrors+2)*time.Second).UTC().Format(time.RFC3339), costUSD, costUSD)
	}

	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunOfficialPayloadsAllowAndBreaches(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tsToday := todayStart.Add(30 * time.Minute)
	calc := pricing.NewDefault()

	token, verifier := fixtureLicense(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljLWhvb2stdGVzdCIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJUZXN0IFVzZXIiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDExOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE3VDEyOjAwOjAwWiJ9.JTqdP4bG0uAM2ltgC4HaCq4doC3YsjT_F9A8g7oVgUqhI-7CuR3vRiiMHVACL4u9ItCdJY6oUhVAIbs-Lq1vDg")

	licOpts := license.Options{
		EnvKey:      token,
		Verifier:    verifier,
		DisableFile: true,
		Now:         func() time.Time { return now },
	}

	t.Run("normal allow under all limits", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		claudeDir := filepath.Join(tmp, "claude", "projects")
		transcript := filepath.Join(claudeDir, "proj-a", "sess-ok.jsonl")
		writeClaudeTranscript(t, transcript, "sess-ok", "/work/myrepo", tsToday, 1.25, 2)

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-ok", transcript, "/work/myrepo")),
			&stdout, &stderr,
			RunOptions{
				Agent:       "claude",
				Policy:      Policy{MaxSessionUSD: 5, MaxDailyUSD: 20, MaxErrors: 5},
				ClaudeDir:   claudeDir,
				Calc:        calc,
				LicenseOpts: licOpts,
				RequirePro:  true,
				Now:         func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeAllow || res.ExitCode != ExitPass || res.Err != nil {
			t.Fatalf("unexpected allow result: %+v (stderr=%q)", res, stderr.String())
		}

		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("expected empty stdout & stderr on allow; stdout=%q stderr=%q", stdout.String(), stderr.String())
		}

		if res.SessionCostUSD != 1.25 || res.DailyCostUSD != 1.25 || res.SessionErrors != 2 {
			t.Fatalf("unexpected observed metrics: %+v", res)
		}
	})

	t.Run("session spend breach emits exact Claude PreToolUse deny+stop JSON", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		claudeDir := filepath.Join(tmp, "claude", "projects")
		transcript := filepath.Join(claudeDir, "proj-a", "sess-over.jsonl")
		writeClaudeTranscript(t, transcript, "sess-over", "/work/myrepo", tsToday, 6.40, 1)

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-over", transcript, "/work/myrepo")),
			&stdout, &stderr,
			RunOptions{
				Agent:       "claude",
				Policy:      Policy{MaxSessionUSD: 5},
				ClaudeDir:   claudeDir,
				Calc:        calc,
				LicenseOpts: licOpts,
				RequirePro:  true,
				Now:         func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || res.ExitCode != ExitPass || res.Err != nil {
			t.Fatalf("expected OutcomeBlocked + exit 0, got %+v (stderr=%q)", res, stderr.String())
		}

		if res.DailyScanRan {
			t.Fatal("single-session check should NOT scan claudeDir when --max-daily is disabled")
		}

		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr on JSON hook decision, got %q", stderr.String())
		}

		var got Response
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\nraw: %s", err, stdout.String())
		}

		if got.Continue {
			t.Fatalf("expected continue=false, got true: %s", stdout.String())
		}

		if !strings.HasPrefix(got.StopReason, "gitspend guard:") || !strings.Contains(got.StopReason, "$6.40") {
			t.Fatalf("unexpected stopReason: %q", got.StopReason)
		}

		if got.HookSpecificOutput == nil ||
			got.HookSpecificOutput.HookEventName != EventPreToolUse ||
			got.HookSpecificOutput.PermissionDecision != "deny" ||
			got.HookSpecificOutput.PermissionDecisionReason != got.StopReason {
			t.Fatalf("unexpected hookSpecificOutput: %+v", got.HookSpecificOutput)
		}

		// Privacy check: raw prompts, tool_input, tool stderr must NEVER appear in stdout/stderr/result.
		resJSON, _ := json.Marshal(res)
		combined := stdout.String() + stderr.String() + string(resJSON)
		for _, secret := range []string{"SUPER_SECRET_TOOL_INPUT_999", "SECRET_PROMPT_TEXT_123", "SECRET_ERR_0"} {
			if strings.Contains(combined, secret) {
				t.Fatalf("privacy violation: %q leaked into hook output/result", secret)
			}
		}
	})

	t.Run("resumed live session post-cost-state assistant spend triggers max-session breach", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		transcript := filepath.Join(tmp, "resumed.jsonl")
		body := strings.Join([]string{
			`{"type":"cost-state","sessionId":"sess-resumed","cwd":"/work/app","timestamp":"` + tsToday.UTC().Format(time.RFC3339) + `","totalCostUSD":4.80,"modelUsage":{"claude-sonnet-4-5":{"inputTokens":50000,"outputTokens":2000,"costUSD":4.80}}}`,
			`{"type":"assistant","sessionId":"sess-resumed","cwd":"/work/app","timestamp":"` + tsToday.Add(time.Minute).UTC().Format(time.RFC3339) + `","message":{"id":"m-new","model":"claude-sonnet-4-5","usage":{"input_tokens":100000,"output_tokens":10000}}}`,
		}, "\n")
		if err := os.WriteFile(transcript, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-resumed", transcript, "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:       "claude",
				Policy:      Policy{MaxSessionUSD: 5.00},
				ClaudeDir:   tmp,
				Calc:        calc,
				LicenseOpts: licOpts,
				RequirePro:  true,
				Now:         func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || len(res.Violations) != 1 || res.Violations[0].Rule != RuleMaxSession {
			t.Fatalf("expected resumed session post-cost-state delta to breach $5.00 limit, got %+v", res)
		}

		if res.SessionCostUSD <= 5.00 {
			t.Fatalf("expected SessionCostUSD > 5.00, got %.4f", res.SessionCostUSD)
		}
	})

	t.Run("tool error count breach", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		transcript := filepath.Join(tmp, "errs.jsonl")
		writeClaudeTranscript(t, transcript, "sess-errs", "/work/app", tsToday, 0.50, 7)

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-errs", transcript, "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:       "claude",
				Policy:      Policy{MaxErrors: 5},
				ClaudeDir:   tmp,
				Calc:        calc,
				LicenseOpts: licOpts,
				RequirePro:  true,
				Now:         func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || len(res.Violations) != 1 || res.Violations[0].Rule != RuleMaxErrors {
			t.Fatalf("expected RuleMaxErrors breach, got %+v", res)
		}

		if res.Response == nil || res.Response.Continue || res.Response.HookSpecificOutput.PermissionDecision != "deny" {
			t.Fatalf("expected deny+stop JSON response, got %+v", res.Response)
		}
	})

	t.Run("daily budget aggregates today Claude sessions without double-counting or mixing yesterday/other agents", func(t *testing.T) {
		t.Parallel()

		tmp := t.TempDir()
		claudeDir := filepath.Join(tmp, "claude", "projects")
		// Sibling fake Codex log with huge spend: must NEVER be touched by Claude hook!
		codexDir := filepath.Join(tmp, "codex", "sessions")
		if err := os.MkdirAll(codexDir, 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(codexDir, "huge.jsonl"), []byte(`{"type":"event_msg","payload":{"type":"token_count"}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Yesterday's Claude session ($50): must NOT count toward today.
		yesterday := todayStart.Add(-4 * time.Hour)
		oldPath := filepath.Join(claudeDir, "proj-a", "old.jsonl")
		writeClaudeTranscript(t, oldPath, "old", "/work/app", yesterday, 50.00, 0)
		if err := os.Chtimes(oldPath, yesterday, yesterday); err != nil {
			t.Fatal(err)
		}

		// Today's earlier Claude session ($3.50) + active session ($2.25) = $5.75 > $5.00.
		otherToday := filepath.Join(claudeDir, "proj-a", "other-today.jsonl")
		writeClaudeTranscript(t, otherToday, "other-today", "/work/app", tsToday.Add(-10*time.Minute), 3.50, 0)

		activePath := filepath.Join(claudeDir, "proj-a", "active-today.jsonl")
		writeClaudeTranscript(t, activePath, "active-today", "/work/app", tsToday, 2.25, 0)

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "active-today", activePath, "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:       "claude",
				Policy:      Policy{MaxDailyUSD: 5.00},
				ClaudeDir:   claudeDir,
				Calc:        calc,
				LicenseOpts: licOpts,
				RequirePro:  true,
				Now:         func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || !res.DailyScanRan {
			t.Fatalf("expected daily budget breach, got %+v", res)
		}

		if res.DailyCostUSD != 5.75 {
			t.Fatalf("DailyCostUSD = %.4f, want 5.75 (no double-count of active session and no yesterday spend)", res.DailyCostUSD)
		}

		if len(res.Violations) != 1 || res.Violations[0].Rule != RuleMaxDaily {
			t.Fatalf("unexpected violations: %+v", res.Violations)
		}
	})
}

func TestRunTildeExpansionAndSessionIDLookup(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tsToday := todayStart.Add(15 * time.Minute)
	calc := pricing.NewDefault()

	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude", "projects")
	transcript := filepath.Join(claudeDir, "proj-x", "sess-tilde-42.jsonl")
	writeClaudeTranscript(t, transcript, "sess-tilde-42", "/work/app", tsToday, 8.00, 0)

	t.Run("expands leading ~/ in transcript_path safely", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-tilde-42", "~/.claude/projects/proj-x/sess-tilde-42.jsonl", "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:      "claude",
				Policy:     Policy{MaxSessionUSD: 5.00},
				ClaudeDir:  claudeDir,
				HomeDir:    home,
				Calc:       calc,
				RequirePro: false,
				Now:        func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || res.SessionCostUSD != 8.00 {
			t.Fatalf("expected tilde transcript to breach $5 limit, got %+v (stderr=%q)", res, stderr.String())
		}
	})

	t.Run("falls back to session_id lookup when transcript_path is omitted", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(makePreToolUsePayload(t, "sess-tilde-42", "", "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:      "claude",
				Policy:     Policy{MaxSessionUSD: 5.00},
				ClaudeDir:  claudeDir,
				HomeDir:    home,
				Calc:       calc,
				RequirePro: false,
				Now:        func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || res.SessionCostUSD != 8.00 {
			t.Fatalf("expected session_id lookup to breach $5 limit, got %+v (stderr=%q)", res, stderr.String())
		}
	})
}

func TestRunRepoScopingIsolation(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tsToday := todayStart.Add(20 * time.Minute)
	calc := pricing.NewDefault()

	claudeDir := filepath.Join(t.TempDir(), "claude", "projects")

	// client-b spent $50 today; client-a spent $2 earlier + $1.50 active = $3.50 total.
	clientBPath := filepath.Join(claudeDir, "client-b", "cb-1.jsonl")
	writeClaudeTranscript(t, clientBPath, "cb-1", "/work/client-b", tsToday, 50.00, 12)

	clientAPrev := filepath.Join(claudeDir, "client-a", "ca-1.jsonl")
	writeClaudeTranscript(t, clientAPrev, "ca-1", "/work/client-a", tsToday.Add(-5*time.Minute), 2.00, 0)

	clientAActive := filepath.Join(claudeDir, "client-a", "ca-2.jsonl")
	writeClaudeTranscript(t, clientAActive, "ca-2", "/work/client-a", tsToday, 1.50, 0)

	// 1. Out-of-scope repo (client-b) is NEVER blocked by client-a's hook policy.
	var out1, err1 bytes.Buffer
	res1 := Run(context.Background(),
		strings.NewReader(makePreToolUsePayload(t, "cb-1", clientBPath, "/work/client-b")),
		&out1, &err1,
		RunOptions{
			Agent:      "claude",
			Policy:     Policy{MaxSessionUSD: 5, MaxDailyUSD: 5, MaxErrors: 3, Repo: "client-a"},
			ClaudeDir:  claudeDir,
			Calc:       calc,
			RequirePro: false,
			Now:        func() time.Time { return now },
		},
	)
	if res1.Outcome != OutcomeAllow || out1.Len() != 0 || res1.DailyScanRan {
		t.Fatalf("expected out-of-scope repo to short-circuit allow, got %+v", res1)
	}

	// 2. In-scope repo (client-a) sums ONLY client-a ($3.50 <= $5.00), NOT client-b ($50.00)!
	var out2, err2 bytes.Buffer
	res2 := Run(context.Background(),
		strings.NewReader(makePreToolUsePayload(t, "ca-2", clientAActive, "/work/client-a")),
		&out2, &err2,
		RunOptions{
			Agent:      "claude",
			Policy:     Policy{MaxDailyUSD: 5.00, Repo: "client-a"},
			ClaudeDir:  claudeDir,
			Calc:       calc,
			RequirePro: false,
			Now:        func() time.Time { return now },
		},
	)
	if res2.Outcome != OutcomeAllow || res2.DailyCostUSD != 3.50 {
		t.Fatalf("expected client-a daily spend=3.50 (allowed), got %+v", res2)
	}

	// 3. Lowering client-a daily cap to $3.00 triggers repo-scoped daily breach ($3.50 > $3.00).
	var out3, err3 bytes.Buffer
	res3 := Run(context.Background(),
		strings.NewReader(makePreToolUsePayload(t, "ca-2", clientAActive, "/work/client-a")),
		&out3, &err3,
		RunOptions{
			Agent:      "claude",
			Policy:     Policy{MaxDailyUSD: 3.00, Repo: "client-a"},
			ClaudeDir:  claudeDir,
			Calc:       calc,
			RequirePro: false,
			Now:        func() time.Time { return now },
		},
	)
	if res3.Outcome != OutcomeBlocked || res3.DailyCostUSD != 3.50 || !strings.Contains(out3.String(), "client-a") {
		t.Fatalf("expected repo-scoped breach for client-a, got %+v stdout=%q", res3, out3.String())
	}
}

func TestRunStopEventNeverBlocksAndNeverLeaksAssistantMessage(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)
	transcript := filepath.Join(t.TempDir(), "sess-stop.jsonl")
	writeClaudeTranscript(t, transcript, "sess-stop", "/work/app", now, 99.00, 25)

	for _, stopActive := range []bool{false, true} {
		payload, err := json.Marshal(map[string]any{
			"session_id":             "sess-stop",
			"transcript_path":        transcript,
			"cwd":                    "/work/app",
			"hook_event_name":        "Stop",
			"stop_hook_active":       stopActive,
			"last_assistant_message": "CONFIDENTIAL_FINAL_ASSISTANT_TEXT",
		})
		if err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			bytes.NewReader(payload),
			&stdout, &stderr,
			RunOptions{
				Agent:      "claude",
				Policy:     Policy{MaxSessionUSD: 1, MaxErrors: 1},
				RequirePro: false,
			},
		)

		if res.Outcome != OutcomeAllow || res.ExitCode != ExitPass || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("Stop (active=%t) must never block or output JSON: res=%+v out=%q err=%q", stopActive, res, stdout.String(), stderr.String())
		}

		resJSON, _ := json.Marshal(res)
		if strings.Contains(string(resJSON), "CONFIDENTIAL_FINAL_ASSISTANT_TEXT") {
			t.Fatal("privacy violation: last_assistant_message leaked into RunResult")
		}
	}
}

func TestRunCorruptMissingAndOperationalErrors(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	corruptPath := filepath.Join(tmp, "corrupt.jsonl")
	if err := os.WriteFile(corruptPath, []byte("{{{not-valid-jsonl\nstill-broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		agent   string
		payload string
	}{
		{
			name:    "corrupt transcript log",
			agent:   "claude",
			payload: makePreToolUsePayload(t, "s-corrupt", corruptPath, "/work/app"),
		},
		{
			name:    "missing transcript log",
			agent:   "claude",
			payload: makePreToolUsePayload(t, "s-missing", filepath.Join(tmp, "does-not-exist.jsonl"), "/work/app"),
		},
		{
			name:    "missing transcript_path and session_id",
			agent:   "claude",
			payload: `{"hook_event_name":"PreToolUse","cwd":"/work/app"}`,
		},
		{
			name:    "malformed stdin json",
			agent:   "claude",
			payload: `{bad-stdin`,
		},
		{
			name:    "empty stdin",
			agent:   "claude",
			payload: ``,
		},
		{
			name:    "unsupported agent",
			agent:   "codex",
			payload: makePreToolUsePayload(t, "s1", corruptPath, "/work/app"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			res := Run(context.Background(),
				strings.NewReader(tc.payload),
				&stdout, &stderr,
				RunOptions{
					Agent:      tc.agent,
					Policy:     Policy{MaxSessionUSD: 5},
					ClaudeDir:  tmp,
					RequirePro: false,
				},
			)

			if res.Outcome != OutcomeOperationalError || res.ExitCode != ExitOperationalError || res.Err == nil {
				t.Fatalf("expected OutcomeOperationalError + exit 1, got %+v", res)
			}

			// CRITICAL Claude Code contract: NEVER emit hook JSON on stdout for exit 1!
			if stdout.Len() != 0 {
				t.Fatalf("expected EMPTY stdout on operational error, got %q", stdout.String())
			}

			if stderr.Len() == 0 {
				t.Fatal("expected clear diagnostic on stderr for operational error")
			}
		})
	}
}

func TestRunLicenseEnforcementWithEd25519(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	licTmp := t.TempDir()
	transcript := filepath.Join(licTmp, "sess-lic.jsonl")
	writeClaudeTranscript(t, transcript, "sess-lic", "/work/app", now, 9.00, 0)
	payload := makePreToolUsePayload(t, "sess-lic", transcript, "/work/app")

	validToken, verifier := fixtureLicense(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljLXZhbGlkLXBybyIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJQcm8gRGV2IiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNlQxMTowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xN1QxMjowMDowMFoifQ.oE2ImtLuH5sBCVgKQLFksHxAB30Y29ykvAt2PSiaateg8_4a3KZUADl-Ph1M2KzsaVOoIAcEwxk2KZV8Ap15Cw")

	expiredToken, expiredVerifier := fixtureLicense(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljLWV4cGlyZWQiLCJ0aWVyIjoicHJvIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNFQxMjowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xNlQxMTowMDowMFoifQ.D7tZTo9FRmAYn0R1FKfQ0_2N8MC_S6TLW9C-KePvHYXbsXAZ3stvgqxNvmluzreqTfZ9Xer3gY_Sx9LN0uXzCw")

	boundToken, boundVerifier := fixtureLicense(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljLWJvdW5kIiwidGllciI6InBybyIsIm1hY2hpbmVfaWQiOiJvdGhlci1tYWNoaW5lLWZpbmdlcnByaW50IiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNlQxMTowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xN1QxMjowMDowMFoifQ.qtxEg40oYZjt1TIXEJxwjQRM5bIS29Ev9gtZUNfZ6-ViEUahEXDT0Ap4Hcku2XtBip3TPsQFw3gt-a-gKWNUCw")

	failCases := []struct {
		name        string
		licOpts     license.Options
		wantContain string
		forbidLeak  string
	}{
		{
			name: "missing license",
			licOpts: license.Options{
				DisableEnv:  true,
				DisableFile: true,
				Verifier:    verifier,
				Now:         func() time.Time { return now },
			},
			wantContain: "pro license required",
		},
		{
			name: "invalid tampered license token",
			licOpts: license.Options{
				EnvKey:      validToken + "TAMPERED",
				DisableFile: true,
				Verifier:    verifier,
				Now:         func() time.Time { return now },
			},
			wantContain: "pro license required",
			forbidLeak:  validToken,
		},
		{
			name: "expired Ed25519 license",
			licOpts: license.Options{
				EnvKey:      expiredToken,
				DisableFile: true,
				Verifier:    expiredVerifier,
				Now:         func() time.Time { return now },
			},
			wantContain: "expired",
			forbidLeak:  expiredToken,
		},
		{
			name: "wrong machine Ed25519 license",
			licOpts: license.Options{
				EnvKey:      boundToken,
				MachineID:   "this-machine-fingerprint",
				DisableFile: true,
				Verifier:    boundVerifier,
				Now:         func() time.Time { return now },
			},
			wantContain: "different machine",
			forbidLeak:  boundToken,
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			res := Run(context.Background(),
				strings.NewReader(payload),
				&stdout, &stderr,
				RunOptions{
					Agent:       "claude",
					Policy:      Policy{MaxSessionUSD: 5},
					LicenseOpts: tc.licOpts,
					RequirePro:  true,
					Now:         func() time.Time { return now },
				},
			)

			if res.Outcome != OutcomeLicenseError || res.ExitCode != ExitLicenseRequired {
				t.Fatalf("expected OutcomeLicenseError + exit %d, got %+v", ExitLicenseRequired, res)
			}

			if !errors.Is(res.Err, license.ErrProRequired) {
				t.Fatalf("expected error wrapping license.ErrProRequired, got %v", res.Err)
			}

			// CRITICAL: empty stdout so Claude Code never treats a license error as a budget block!
			if stdout.Len() != 0 {
				t.Fatalf("expected EMPTY stdout on license error, got %q", stdout.String())
			}

			if !strings.Contains(strings.ToLower(stderr.String()), tc.wantContain) {
				t.Fatalf("stderr %q missing expected %q", stderr.String(), tc.wantContain)
			}

			if tc.forbidLeak != "" && strings.Contains(stderr.String(), tc.forbidLeak) {
				t.Fatal("security violation: raw license token leaked to stderr")
			}
		})
	}

	t.Run("valid offline Ed25519 Pro license unlocks enforcement", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		res := Run(context.Background(),
			strings.NewReader(payload),
			&stdout, &stderr,
			RunOptions{
				Agent:     "claude",
				Policy:    Policy{MaxSessionUSD: 5},
				ClaudeDir: licTmp,
				LicenseOpts: license.Options{
					EnvKey:      validToken,
					DisableFile: true,
					Verifier:    verifier,
					Now:         func() time.Time { return now },
				},
				RequirePro: true,
				Now:        func() time.Time { return now },
			},
		)

		if res.Outcome != OutcomeBlocked || res.ExitCode != ExitPass || stdout.Len() == 0 {
			t.Fatalf("expected valid Pro license to unlock enforcement and block $9 > $5, got %+v stderr=%q", res, stderr.String())
		}
	})
}

func TestRunHotPathDoesNotScanUnrelatedSessions(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)
	tmp := t.TempDir()
	claudeDir := filepath.Join(tmp, "claude", "projects")
	projDir := filepath.Join(claudeDir, "proj-busy")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Populate 50 unrelated corrupt transcripts in the same directory; single-session mode must not touch them.
	for i := range 50 {
		p := filepath.Join(projDir, fmt.Sprintf("unrelated-%02d.jsonl", i))
		if err := os.WriteFile(p, []byte("{{{corrupt-unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	activePath := filepath.Join(projDir, "active-hot.jsonl")
	writeClaudeTranscript(t, activePath, "active-hot", "/work/app", now, 1.10, 0)

	payload := makePreToolUsePayload(t, "active-hot", activePath, "/work/app")
	calc := pricing.NewDefault()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	res := Run(context.Background(),
		strings.NewReader(payload),
		&stdout, &stderr,
		RunOptions{
			Agent:      "claude",
			Policy:     Policy{MaxSessionUSD: 5, MaxErrors: 10},
			ClaudeDir:  claudeDir,
			Calc:       calc,
			RequirePro: false,
			Now:        func() time.Time { return now },
		},
	)
	elapsed := time.Since(start)

	if res.Outcome != OutcomeAllow || res.DailyScanRan || res.Err != nil {
		t.Fatalf("expected fast single-session allow without dir scan, got %+v", res)
	}

	if elapsed > 250*time.Millisecond {
		t.Fatalf("hot path took too long: %v", elapsed)
	}
}

func BenchmarkRunPreToolUseHotPath(b *testing.B) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	tmp := b.TempDir()
	transcript := filepath.Join(tmp, "bench-active.jsonl")

	var sb strings.Builder
	for i := range 100 {
		fmt.Fprintf(&sb, `{"type":"assistant","sessionId":"bench-hot","cwd":"/work/app","timestamp":"%s","message":{"id":"m-%d","model":"claude-sonnet-4-5","usage":{"input_tokens":4000,"output_tokens":300,"cache_read_input_tokens":20000,"cache_creation_input_tokens":200}}}`+"\n",
			now.Add(time.Duration(i)*time.Second).UTC().Format(time.RFC3339), i)
	}

	if err := os.WriteFile(transcript, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}

	const token = "gs1.eyJsaWNlbnNlX2lkIjoiYmVuY2gtbGljIiwidGllciI6InBybyIsImlzc3VlZF9hdCI6IjIwMjYtMTItMTZUMTE6MDA6MDBaIiwiZXhwaXJlc19hdCI6IjIwMjYtMTItMTdUMTI6MDA6MDBaIn0.do3B-UQ7qn3ir21N8bBwnVuZUrG7Rb0-jQ_t5FDAlG6GhVfiP5rugWHmifXu2pF5s3xvOamNi2m7OWquraOUDQ"

	verifier, err := license.NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		b.Fatal(err)
	}

	payloadBytes, err := json.Marshal(map[string]any{
		"session_id":      "bench-hot",
		"transcript_path": transcript,
		"cwd":             "/work/app",
		"permission_mode": "default",
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_use_id":     "toolu_bench",
	})
	if err != nil {
		b.Fatal(err)
	}

	opts := RunOptions{
		Agent:     "claude",
		Policy:    Policy{MaxSessionUSD: 50, MaxErrors: 10},
		ClaudeDir: tmp,
		Calc:      pricing.NewDefault(),
		LicenseOpts: license.Options{
			EnvKey:      token,
			DisableFile: true,
			Verifier:    verifier,
			Now:         func() time.Time { return now },
		},
		RequirePro: true,
		Now:        func() time.Time { return now },
	}

	ctx := context.Background()
	var stdout, stderr bytes.Buffer

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		stdout.Reset()
		stderr.Reset()

		res := Run(ctx, bytes.NewReader(payloadBytes), &stdout, &stderr, opts)
		if res.Outcome != OutcomeAllow {
			b.Fatalf("unexpected outcome: %+v", res)
		}
	}
}

func TestHookTranscriptConfinementAndPolicyMetachars(t *testing.T) {
	t.Parallel()

	claudeDir := filepath.Join(t.TempDir(), "projects")
	projDir := filepath.Join(claudeDir, "p1")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkInside := filepath.Join(projDir, "link.jsonl")
	if err := os.Symlink(outside, linkInside); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"outside claudeDir", outside},
		{"symlink inside claudeDir", linkInside},
		{"non-jsonl inside claudeDir", filepath.Join(projDir, "notes.txt")},
	} {
		var stdout, stderr bytes.Buffer
		res := Run(t.Context(),
			strings.NewReader(makePreToolUsePayload(t, "s1", tc.path, "/work/app")),
			&stdout, &stderr,
			RunOptions{
				Agent:      "claude",
				Policy:     Policy{MaxSessionUSD: 1},
				ClaudeDir:  claudeDir,
				RequirePro: false,
			},
		)
		if res.Outcome != OutcomeOperationalError || res.ExitCode != ExitOperationalError {
			t.Fatalf("%s: got outcome=%s exit=%d, want operational_error (1)", tc.name, res.Outcome, res.ExitCode)
		}
	}

	for _, badRepo := range []string{"foo{a,b}", "bar[0]"} {
		if err := (Policy{MaxSessionUSD: 1, Repo: badRepo}).Validate(); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("repo %q expected ErrInvalidPolicy, got %v", badRepo, err)
		}
	}

	for _, badBin := range []string{"/usr/bin/gitspend*", "/tmp/a[0]", "/tmp/{x}"} {
		if _, err := validateBinaryPath(badBin); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("binary %q expected ErrInvalidPolicy, got %v", badBin, err)
		}
	}
}
