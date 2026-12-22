package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/guard"
	"github.com/voidvenom/gitspend/internal/hook"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

// Public key for synthetic, pre-signed test vectors only.
var fixturePublicKey = []byte{85, 160, 128, 232, 228, 204, 146, 161, 108, 184, 226, 234, 124, 207, 120, 85, 62, 89, 146, 155, 16, 198, 37, 145, 145, 101, 156, 248, 179, 73, 116, 106}

func cliTestFixture() (model.ScanSummary, []model.Session) {
	ts := time.Date(2026, 6, 15, 10, 0, 0, 0, time.Local)
	sessions := []model.Session{
		{
			ID:                "sess-cli-1",
			Agent:             model.AgentClaude,
			RepoName:          "gitspend",
			GitBranch:         "main",
			PrimaryModel:      "claude-sonnet-4-6",
			StartTime:         ts.Add(-15 * time.Minute),
			EndTime:           ts,
			DurationMs:        900_000,
			Tokens:            model.TokenUsage{Input: 2000, Output: 1000, CacheRead: 8000},
			CostUSD:           12.50,
			CostSource:        "reported",
			LinesAdded:        150,
			LinesRemoved:      30,
			Commits:           2,
			TurnCount:         8,
			ToolErrorCount:    7,
			EstimatedWasteUSD: 3.50,
			WasteSignals: []model.WasteSignal{
				{Kind: "error_loop", Severity: "medium", Title: "Tool Error Loop", Detail: "7 tool errors", EstimatedWasteUSD: 3.50, Tip: "Stop after 3 retries"},
			},
		},
	}

	sum := model.ScanSummary{
		GeneratedAt:       ts.UTC(),
		Days:              30,
		SessionCount:      1,
		TotalCostUSD:      12.50,
		EstimatedWasteUSD: 3.50,
		WasteRatio:        0.28,
		CacheHitRatio:     0.80,
		TotalTokens:       sessions[0].Tokens,
		TotalLinesAdded:   150,
		TotalLinesRemoved: 30,
		CostPer100LOC:     6.94,
		Agents: []model.AgentSummary{
			{Agent: model.AgentClaude, Sessions: 1, Tokens: sessions[0].Tokens, CostUSD: 12.50, EstimatedWasteUSD: 3.50, LinesAdded: 150, LinesRemoved: 30},
		},
		Repos: []model.RepoSummary{
			{RepoName: "gitspend", Sessions: 1, TopAgent: model.AgentClaude, CostUSD: 12.50, EstimatedWasteUSD: 3.50, LinesAdded: 150, LinesRemoved: 30},
		},
		Branches: []model.BranchSummary{
			{RepoName: "gitspend", Branch: "main", Sessions: 1, TopAgent: model.AgentClaude, CostUSD: 12.50, EstimatedWasteUSD: 3.50, LinesAdded: 150, LinesRemoved: 30},
		},
		Daily: []model.DailyPoint{
			{Date: ts.Format("2006-01-02"), Sessions: 1, CostUSD: 12.50, EstimatedWasteUSD: 3.50, LinesChanged: 180},
		},
		TopWasteSessions: sessions,
	}

	return sum, sessions
}

func testDeps(sum model.ScanSummary, sessions []model.Session) cliDeps {
	return cliDeps{
		collect: func(_ context.Context, flags commonFlags) (model.ScanSummary, []model.Session, error) {
			if flags.repo == "" {
				return sum, sessions, nil
			}

			q := strings.ToLower(flags.repo)
			var filtered []model.Session
			for _, s := range sessions {
				if strings.Contains(strings.ToLower(s.RepoName), q) {
					filtered = append(filtered, s)
				}
			}

			if len(filtered) == 0 {
				return model.ScanSummary{Days: flags.days}, nil, nil
			}

			return sum, filtered, nil
		},
		analyzePR: func(_ context.Context, _, base string, _ []model.Session) (model.PRReport, error) {
			return model.PRReport{
				RepoName:     "gitspend",
				BaseBranch:   base,
				HeadBranch:   "feat/hardening",
				SessionCount: 1,
				TotalCostUSD: 12.50,
				LinesAdded:   150,
				LinesRemoved: 30,
			}, nil
		},
		runTUI:         func(_ model.ScanSummary, _ []model.Session) error { return nil },
		runServe:       func(_ context.Context, _ model.ScanSummary, _ []model.Session, _ int, _ bool) error { return nil },
		newPricingCalc: pricing.NewDefault,
		syncPricing: func(_ context.Context, _ string) (pricing.Catalog, error) {
			return pricing.Catalog{}, errors.New("unexpected network sync in test")
		},
		licenseOpts: license.Options{
			DisableEnv:  true,
			DisableFile: true,
		},
		requirePro: false,
		applyNoCol: func() {},
	}
}

func TestDefaultProEnforcement(t *testing.T) {
	t.Parallel()

	deps := defaultDeps()
	deps.licenseOpts.DisableEnv = true
	deps.licenseOpts.DisableFile = true
	if !deps.requirePro || !deps.licenseOpts.RequirePro {
		t.Fatal("production commands and license status must enforce Pro by default")
	}

	for _, args := range [][]string{
		{"export", "--format", "csv"},
		{"guard", "--max-daily", "10"},
		{"hook", "install", "--agent", "claude", "--max-session", "10"},
	} {
		stdout, _, err := runCLI(deps, args...)
		if ExitCode(err) != ExitLicenseRequired || stdout != "" {
			t.Errorf("%s without a license returned exit %d and %d stdout bytes", args[0], ExitCode(err), len(stdout))
		}
	}
}

func runCLI(deps cliDeps, args ...string) (string, string, error) {
	return runCLIContext(context.Background(), deps, args...)
}

func runCLIWithStdin(deps cliDeps, stdin string, args ...string) (string, string, error) {
	var outBuf, errBuf bytes.Buffer
	cmd := newRootCmd(deps)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(context.Background())
	return outBuf.String(), errBuf.String(), err
}

func runCLIContext(ctx context.Context, deps cliDeps, args ...string) (string, string, error) {
	var outBuf, errBuf bytes.Buffer
	cmd := newRootCmd(deps)
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(ctx)
	return outBuf.String(), errBuf.String(), err
}

func TestCoreSubcommandsAndRootSettings(t *testing.T) {
	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)

	root := newRootCmd(deps)
	if !root.SilenceUsage || !root.SilenceErrors {
		t.Fatalf("expected SilenceUsage and SilenceErrors to be true on rootCmd")
	}

	tests := []struct {
		name     string
		args     []string
		wantOut  []string
		wantErr  bool
		exitCode int
	}{
		{
			name:    "scan text",
			args:    []string{"scan"},
			wantOut: []string{"Total Spend", "$12.50", "gitspend"},
		},
		{
			name:    "scan json",
			args:    []string{"scan", "--json"},
			wantOut: []string{`"total_cost_usd": 12.5`},
		},
		{
			name:    "repos text",
			args:    []string{"repos"},
			wantOut: []string{"gitspend", "main"},
		},
		{
			name:    "waste text",
			args:    []string{"waste"},
			wantOut: []string{"Tool Error Loop", "$3.50"},
		},
		{
			name:    "pr markdown",
			args:    []string{"pr", "--base", "main", "--markdown"},
			wantOut: []string{"### `gitspend` AI Spend & Efficiency", "feat/hardening"},
		},
		{
			name:    "version command",
			args:    []string{"version"},
			wantOut: []string{"gitspend", "commit"},
		},
		{
			name:     "invalid days flag",
			args:     []string{"scan", "--days", "-1"},
			wantErr:  true,
			exitCode: 1,
		},
		{
			name:     "invalid agent flag",
			args:     []string{"scan", "--agent", "unknown-bot"},
			wantErr:  true,
			exitCode: 1,
		},
		{
			name:     "invalid serve port",
			args:     []string{"serve", "--port", "70000"},
			wantErr:  true,
			exitCode: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, err := runCLI(deps, tt.args...)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr && ExitCode(err) != tt.exitCode {
				t.Errorf("ExitCode(err) = %d, want %d", ExitCode(err), tt.exitCode)
			}

			for _, want := range tt.wantOut {
				if !strings.Contains(out, want) {
					t.Errorf("stdout missing %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestNoColorAndServeSignalCancellation(t *testing.T) {
	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)

	noColorApplied := false
	deps.applyNoCol = func() {
		noColorApplied = true
	}

	if _, _, err := runCLI(deps, "scan", "--no-color"); err != nil {
		t.Fatalf("scan --no-color failed: %v", err)
	}

	if !noColorApplied {
		t.Error("expected --no-color to invoke applyNoCol hook")
	}

	ctx, cancel := context.WithCancel(context.Background())
	var ctxCanceled bool
	deps.runServe = func(srvCtx context.Context, _ model.ScanSummary, _ []model.Session, port int, _ bool) error {
		if port != 17420 {
			return errors.New("unexpected port")
		}

		cancel()
		<-srvCtx.Done()
		ctxCanceled = true

		return nil
	}

	_, errOut, err := runCLIContext(ctx, deps, "serve", "--port", "17420")
	if err != nil {
		t.Fatalf("serve failed: %v", err)
	}

	if !ctxCanceled {
		t.Error("expected serve handler context to cancel cleanly")
	}

	if !strings.Contains(errOut, "127.0.0.1:17420") {
		t.Errorf("expected startup banner on stderr, got %q", errOut)
	}
}

func newTestEd25519LicenseOpts(t *testing.T, tok string) license.Options {
	t.Helper()

	verifier, err := license.NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	return license.Options{
		EnvKey:      tok,
		Verifier:    verifier,
		DisableFile: true,
	}
}

func TestExportCommandLicensingAndOutputSafety(t *testing.T) {
	sum, sessions := cliTestFixture()

	t.Run("mvp mode prints soft notice on stderr for pro client export", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		out, errOut, err := runCLI(deps, "export", "--format", "csv", "--client", "Acme", "--markup", "15")
		if err != nil {
			t.Fatalf("export failed: %v", err)
		}

		if !strings.Contains(out, "Acme") || !strings.Contains(out, "14.38") {
			t.Errorf("unexpected csv stdout:\n%s", out)
		}

		if !strings.Contains(errOut, "Pro preview active") {
			t.Errorf("expected soft notice on stderr, got %q", errOut)
		}
	})

	t.Run("requirePro blocks unlicensed csv, markdown, and html exports with exit 3 and unlocks with signed ed25519 token", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		deps.requirePro = true

		for _, format := range []string{"csv", "markdown", "html"} {
			out, _, err := runCLI(deps, "export", "--format", format)
			if !errors.Is(err, license.ErrProRequired) {
				t.Fatalf("format %s: expected ErrProRequired, got %v", format, err)
			}

			if ExitCode(err) != ExitLicenseRequired {
				t.Errorf("format %s: ExitCode = %d, want %d", format, ExitCode(err), ExitLicenseRequired)
			}

			if out != "" {
				t.Errorf("format %s: unlicensed export must not write to stdout, got %q", format, out)
			}

			if !strings.Contains(err.Error(), "--format html --preview") {
				t.Errorf("format %s: expected contextual preview hint in error %q", format, err.Error())
			}
		}

		deps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX3Byb18xIiwidGllciI6InBybyJ9.wpA8JD5zkox_BL58-iG0FqewOJTSCzhrtJ9NrU8EVblajmBujBot1hRslWFf4H80XIvjPfAt4ipm_mYukOvbCg")

		csvOut, _, csvErr := runCLI(deps, "export", "--format", "csv")
		if csvErr != nil || !strings.Contains(csvOut, "sess-cli-1") {
			t.Fatalf("licensed csv export = (%q, %v)", csvOut, csvErr)
		}

		mdOut, _, mdErr := runCLI(deps, "export", "--format", "markdown")
		if mdErr != nil || !strings.Contains(mdOut, "sess-cli-1") {
			t.Fatalf("licensed markdown export = (%q, %v)", mdOut, mdErr)
		}

		outFile := filepath.Join(t.TempDir(), "invoice.html")
		out, errOut, err := runCLI(deps, "export", "--format", "html", "--client", "Acme", "--output", outFile)
		if err != nil {
			t.Fatalf("licensed export failed: %v", err)
		}

		if out != "" {
			t.Errorf("expected empty stdout when --output is set, got %q", out)
		}

		if !strings.Contains(errOut, "exported html report") {
			t.Errorf("expected confirmation on stderr, got %q", errOut)
		}

		written, readErr := os.ReadFile(outFile)
		if readErr != nil {
			t.Fatalf("reading exported file: %v", readErr)
		}

		if !strings.Contains(string(written), "@media print") || !strings.Contains(string(written), "Acme") {
			t.Errorf("exported html missing expected invoice content")
		}
		if bytes.Contains(written, []byte("UNLICENSED PREVIEW")) {
			t.Error("licensed HTML report contains a preview watermark")
		}
	})

	t.Run("invalid license leaves an existing report untouched", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		deps.requirePro = true
		deps.licenseOpts = license.Options{EnvKey: "invalid-test-token", DisableFile: true, MachineID: "test-device"}

		path := filepath.Join(t.TempDir(), "report.html")
		const original = "previous report"
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}

		out, _, err := runCLI(deps, "export", "--format", "html", "--output", path)
		if ExitCode(err) != ExitLicenseRequired || !errors.Is(err, license.ErrProRequired) {
			t.Fatalf("invalid license returned exit %d, want %d", ExitCode(err), ExitLicenseRequired)
		}
		if out != "" || !strings.Contains(err.Error(), license.ErrInvalidToken.Error()) {
			t.Error("expected an invalid token diagnostic and no report on stdout")
		}

		written, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(written) != original {
			t.Error("rejected export modified the existing report")
		}
	})

	t.Run("unsafe output paths rejected", func(t *testing.T) {
		deps := testDeps(sum, sessions)

		for _, badPath := range []string{"../escape.csv", "a/../../escape.csv", "/etc/gitspend-test.csv", t.TempDir()} {
			_, _, err := runCLI(deps, "export", "--output", badPath)
			if err == nil {
				t.Errorf("expected error for unsafe output path %q", badPath)
			}
		}

		tmpDir := t.TempDir()
		target := filepath.Join(tmpDir, "real.csv")
		link := filepath.Join(tmpDir, "link.csv")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}

		if _, _, err := runCLI(deps, "export", "--output", link); err == nil {
			t.Errorf("expected error writing through symlink %q", link)
		}
	})

	t.Run("html preview works unlicensed while csv and markdown preview are rejected", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		deps.requirePro = true

		// Free HTML preview renders real metadata with prominent watermark and exits 0.
		out, errOut, err := runCLI(deps, "export", "--format", "html", "--preview", "--client", "Acme", "--issuer", "Studio Dev")
		if err != nil {
			t.Fatalf("html preview failed: %v", err)
		}

		if ExitCode(err) != ExitSuccess {
			t.Errorf("ExitCode = %d, want 0", ExitCode(err))
		}

		if errOut != "" {
			t.Errorf("html preview should not emit stderr noise, got %q", errOut)
		}

		for _, want := range []string{"PREVIEW", "UNLICENSED PREVIEW", "Acme", "Studio Dev", "sess-cli-1"} {
			if !strings.Contains(out, want) {
				t.Errorf("html preview output missing %q", want)
			}
		}

		// CSV and Markdown (and default format) must reject --preview.
		for _, args := range [][]string{
			{"export", "--preview"},
			{"export", "--format", "csv", "--preview"},
			{"export", "--format", "markdown", "--preview"},
		} {
			pOut, _, pErr := runCLI(deps, args...)
			if pErr == nil {
				t.Errorf("%v: expected error rejecting --preview", args)
				continue
			}

			if ExitCode(pErr) != ExitOperationalError {
				t.Errorf("%v: ExitCode = %d, want %d (err=%v)", args, ExitCode(pErr), ExitOperationalError, pErr)
			}

			if pOut != "" {
				t.Errorf("%v: rejected preview must not write stdout, got %q", args, pOut)
			}
		}
	})

	t.Run("free HTML preview saved to a file keeps the watermark", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		deps.requirePro = true
		path := filepath.Join(t.TempDir(), "preview.html")

		out, stderr, err := runCLI(deps, "export", "--format", "html", "--preview", "--output", path)
		if err != nil {
			t.Fatal(err)
		}
		if out != "" || !strings.Contains(stderr, "exported html preview") {
			t.Error("expected only a preview confirmation on stderr")
		}

		written, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"sess-cli-1", "PREVIEW — NOT FOR CLIENT BILLING", `class="preview-watermark"`, "@media print"} {
			if !bytes.Contains(written, []byte(marker)) {
				t.Errorf("saved preview missing %q", marker)
			}
		}
	})

	t.Run("export v2 date range filters sessions, spans beyond 30 days, and rejects --days conflicts", func(t *testing.T) {
		oldDay := time.Date(2025, 11, 10, 15, 0, 0, 0, time.Local)
		inRangeDay := time.Date(2026, 2, 14, 18, 30, 0, 0, time.Local)
		afterDay := time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local)

		multiSessions := []model.Session{
			{
				ID:           "sess-old",
				Agent:        model.AgentClaude,
				RepoName:     "client-api",
				GitBranch:    "main",
				PrimaryModel: "claude-sonnet-4-6",
				EndTime:      oldDay,
				CostUSD:      50.00,
			},
			{
				ID:           "sess-feb",
				Agent:        model.AgentClaude,
				RepoName:     "client-api",
				GitBranch:    "feat/billing",
				PrimaryModel: "claude-sonnet-4-6",
				EndTime:      inRangeDay,
				CostUSD:      20.00,
			},
			{
				ID:           "sess-mar",
				Agent:        model.AgentCodex,
				RepoName:     "client-api",
				GitBranch:    "feat/next",
				PrimaryModel: "gpt-5",
				EndTime:      afterDay,
				CostUSD:      30.00,
			},
		}

		var seenDays int
		var seenSince time.Time
		deps := testDeps(sum, multiSessions)
		deps.requirePro = true
		deps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2V4cG9ydF92MiIsInRpZXIiOiJwcm8ifQ.Ef7Xfal0fL5miSQPtxie5ZZZ6PavV2BH26jzeygjr4desKs5Um5NG2PldpwoFqh2qYRvly_1_HwSngz8JktDAA")
		deps.collect = func(_ context.Context, f commonFlags) (model.ScanSummary, []model.Session, error) {
			seenDays = f.days
			seenSince = f.since
			return model.ScanSummary{GeneratedAt: time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC)}, multiSessions, nil
		}

		// Explicit --days combined with --from or --to must fail in either flag position.
		for _, conflictArgs := range [][]string{
			{"export", "--days", "7", "--from", "2026-02-01"},
			{"--days", "30", "export", "--to", "2026-02-28"},
			{"export", "--days", "0", "--from", "2026-02-01", "--to", "2026-02-28"},
		} {
			if _, _, cErr := runCLI(deps, conflictArgs...); cErr == nil || !strings.Contains(cErr.Error(), "cannot combine --days") {
				t.Errorf("%v: expected --days/--from/--to conflict error, got %v", conflictArgs, cErr)
			}
		}

		// Inverted or malformed dates rejected with exit 1.
		for _, badRangeArgs := range [][]string{
			{"export", "--from", "2026-02-28", "--to", "2026-02-01"},
			{"export", "--from", "2026/02/01"},
			{"export", "--to", "2026-02-30"},
		} {
			_, _, bErr := runCLI(deps, badRangeArgs...)
			if bErr == nil || ExitCode(bErr) != ExitOperationalError {
				t.Errorf("%v: expected exit 1 date error, got %v", badRangeArgs, bErr)
			}
		}

		// Valid --from/--to collects without 30-day truncation (days=0), filters accurately, and emits billing metadata.
		mdOut, _, err := runCLI(
			deps,
			"export",
			"--format", "markdown",
			"--from", "2026-02-01",
			"--to", "2026-02-28",
			"--client", "Acme Corp",
			"--project", "API Rewrite",
			"--issuer", "Northwind Consulting",
			"--invoice-id", "INV-2026-042",
			"--markup", "10",
		)
		if err != nil {
			t.Fatalf("export v2 markdown failed: %v", err)
		}

		if seenDays != 0 {
			t.Errorf("expected collect days=0 when --from/--to used without explicit --days, got %d", seenDays)
		}

		wantStart := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local)
		if !seenSince.Equal(wantStart) {
			t.Errorf("expected collect since=%v, got %v", wantStart, seenSince)
		}

		for _, want := range []string{"Acme Corp", "API Rewrite", "Northwind Consulting", "INV-2026-042", "2026-02-01 to 2026-02-28", "sess-feb", "$20.00", "$22.00"} {
			if !strings.Contains(mdOut, want) {
				t.Errorf("export v2 markdown missing %q:\n%s", want, mdOut)
			}
		}

		for _, excluded := range []string{"sess-old", "sess-mar", "$50.00", "$30.00"} {
			if strings.Contains(mdOut, excluded) {
				t.Errorf("export v2 markdown leaked out-of-range session %q:\n%s", excluded, mdOut)
			}
		}
	})
}

func TestGuardCommandExitCodesAndJSON(t *testing.T) {
	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)

	t.Run("passes with exit 0", func(t *testing.T) {
		out, _, err := runCLI(deps, "guard", "--max-daily", "100", "--max-session", "50")
		if err != nil {
			t.Fatalf("expected pass, got err=%v", err)
		}

		if ExitCode(err) != 0 {
			t.Errorf("ExitCode = %d, want 0", ExitCode(err))
		}

		if !strings.Contains(out, "PASS") {
			t.Errorf("expected PASS output, got:\n%s", out)
		}
	})

	t.Run("violation returns exit code 2 with JSON payload", func(t *testing.T) {
		out, _, err := runCLI(deps, "guard", "--max-daily", "5", "--max-errors", "3", "--json")
		if err == nil {
			t.Fatal("expected policy violation error")
		}

		if ExitCode(err) != guard.ExitViolation {
			t.Fatalf("ExitCode = %d, want %d (err=%v)", ExitCode(err), guard.ExitViolation, err)
		}

		var res guard.Result
		if uErr := json.Unmarshal([]byte(out), &res); uErr != nil {
			t.Fatalf("parsing guard JSON: %v\n%s", uErr, out)
		}

		if res.Passed || res.ExitCode != guard.ExitViolation || len(res.Violations) != 2 {
			t.Fatalf("unexpected guard result: %+v", res)
		}
	})

	t.Run("invalid threshold returns exit code 1", func(t *testing.T) {
		_, _, err := runCLI(deps, "guard", "--max-session", "-1")
		if err == nil {
			t.Fatal("expected invalid threshold error")
		}

		if ExitCode(err) != guard.ExitError {
			t.Errorf("ExitCode = %d, want %d", ExitCode(err), guard.ExitError)
		}
	})

	t.Run("requirePro blocks unlicensed guard enforcement with exit 3 while dry-run preview exits 0", func(t *testing.T) {
		enforcedDeps := testDeps(sum, sessions)
		enforcedDeps.requirePro = true

		// Unlicensed enforcement rejected with ExitLicenseRequired (3), NOT exit 2.
		out, _, err := runCLI(enforcedDeps, "guard", "--max-daily", "5", "--max-errors", "3")
		if !errors.Is(err, license.ErrProRequired) {
			t.Fatalf("expected ErrProRequired, got %v", err)
		}

		if ExitCode(err) != ExitLicenseRequired {
			t.Fatalf("ExitCode = %d, want %d (must not return policy exit 2)", ExitCode(err), ExitLicenseRequired)
		}

		if out != "" {
			t.Errorf("unlicensed guard must not write to stdout, got %q", out)
		}

		if !strings.Contains(err.Error(), "--dry-run") {
			t.Errorf("expected contextual --dry-run hint in error %q", err.Error())
		}

		// Unlicensed --dry-run succeeds with exit 0 and displays breaches clearly.
		dryOut, dryErrOut, dryErr := runCLI(enforcedDeps, "guard", "--dry-run", "--max-daily", "5", "--max-errors", "3")
		if dryErr != nil {
			t.Fatalf("dry-run must exit 0 even when limits would be breached, got %v", dryErr)
		}

		if ExitCode(dryErr) != ExitSuccess {
			t.Errorf("dry-run ExitCode = %d, want 0", ExitCode(dryErr))
		}

		if dryErrOut != "" {
			t.Errorf("dry-run should not emit Pro upgrade spam on stderr, got %q", dryErrOut)
		}

		for _, want := range []string{guard.DryRunNotice, "WOULD FAIL", "max_daily", "max_errors"} {
			if !strings.Contains(dryOut, want) {
				t.Errorf("dry-run output missing %q:\n%s", want, dryOut)
			}
		}

		// Dry-run JSON reflects dry_run=true, passed=false, exit_code=0.
		dryJSON, _, dryJSONErr := runCLI(enforcedDeps, "guard", "--dry-run", "--max-daily", "5", "--json")
		if dryJSONErr != nil {
			t.Fatalf("dry-run json failed: %v", dryJSONErr)
		}

		var dryRes guard.Result
		if uErr := json.Unmarshal([]byte(dryJSON), &dryRes); uErr != nil {
			t.Fatalf("unmarshal dry-run json: %v\n%s", uErr, dryJSON)
		}

		if !dryRes.DryRun || dryRes.Passed || dryRes.ExitCode != ExitSuccess || len(dryRes.Violations) != 1 {
			t.Fatalf("unexpected dry-run json result: %+v", dryRes)
		}

		// Invalid flags in --dry-run still fail with exit 1.
		_, _, badDryErr := runCLI(enforcedDeps, "guard", "--dry-run", "--max-session", "-1")
		if ExitCode(badDryErr) != ExitOperationalError {
			t.Errorf("invalid dry-run flag ExitCode = %d, want %d", ExitCode(badDryErr), ExitOperationalError)
		}

		// Valid offline Ed25519 Pro license unlocks enforcement (0 on pass, 2 on breach).
		enforcedDeps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2d1YXJkX3BybyIsInRpZXIiOiJwcm8ifQ.xY8L9NYIz3VuxHuC8TkJ3tq5kQZz9Hd1v9zWnxnKFtyZw_iT2UjnyEX3JbvZYXPV2_I4dwNK_fAJbHTV2I6nCw")

		passOut, _, passErr := runCLI(enforcedDeps, "guard", "--max-daily", "100")
		if passErr != nil || ExitCode(passErr) != ExitSuccess || !strings.Contains(passOut, "PASS") {
			t.Fatalf("licensed guard pass = (%q, %v)", passOut, passErr)
		}

		failOut, _, failErr := runCLI(enforcedDeps, "guard", "--max-daily", "5")
		if failErr == nil || ExitCode(failErr) != ExitPolicyViolation || !strings.Contains(failOut, "FAIL") {
			t.Fatalf("licensed guard violation = (%q, code=%d, err=%v)", failOut, ExitCode(failErr), failErr)
		}

		// Expired Pro license returns ExitLicenseRequired (3), not exit 2.
		now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		expiredOpts := newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2d1YXJkX2V4cCIsInRpZXIiOiJwcm8iLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xM1QxMTowMDowMFoifQ.aJLDvbIXSF_UXTn4HshEIKW3cjgFcNe_qPHkVT3ZxWRKdtNtNY9fXL55JKEFVqdDe0nKsx1Z1CSOszdgSchHCw")
		expiredOpts.Now = func() time.Time { return now }
		enforcedDeps.licenseOpts = expiredOpts

		expOut, _, expErr := runCLI(enforcedDeps, "guard", "--max-daily", "5")
		if ExitCode(expErr) != ExitLicenseRequired || !errors.Is(expErr, license.ErrProRequired) {
			t.Fatalf("expired guard err = (code=%d, err=%v), want exit 3 ErrProRequired", ExitCode(expErr), expErr)
		}

		if expOut != "" || !strings.Contains(expErr.Error(), license.ErrExpired.Error()) {
			t.Errorf("expired guard stdout=%q err=%v", expOut, expErr)
		}
	})

	t.Run("free commands stay unrestricted when requirePro is enabled", func(t *testing.T) {
		enforcedDeps := testDeps(sum, sessions)
		enforcedDeps.requirePro = true

		for _, args := range [][]string{
			{"scan"},
			{"repos"},
			{"waste"},
			{"pr", "--base", "main"},
			{"tui"},
			{"serve", "--port", "17421"},
			{"pricing", "show", "claude-opus-5-5"},
			{"version"},
			{"license", "status"},
		} {
			if _, _, err := runCLI(enforcedDeps, args...); err != nil {
				t.Errorf("free command %v failed when requirePro=true: %v", args, err)
			}
		}
	})
}

func TestLicenseAndCompletionCommands(t *testing.T) {
	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)

	out, _, err := runCLI(deps, "license", "status", "--json")
	if err != nil {
		t.Fatalf("license status failed: %v", err)
	}

	var status license.Status
	if uErr := json.Unmarshal([]byte(out), &status); uErr != nil {
		t.Fatalf("unmarshaling license status: %v", uErr)
	}

	if status.Tier != license.TierFree || status.Active {
		t.Errorf("unexpected license status: %+v", status)
	}

	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		compOut, _, compErr := runCLI(deps, "completion", shell)
		if compErr != nil {
			t.Fatalf("completion %s failed: %v", shell, compErr)
		}

		if len(compOut) == 0 {
			t.Errorf("completion %s produced empty output", shell)
		}
	}

	if _, _, badErr := runCLI(deps, "completion", "tcsh"); badErr == nil {
		t.Error("expected error for unsupported shell completion")
	}
}

func TestLicenseActivateAndDeactivateCommands(t *testing.T) {
	sum, sessions := cliTestFixture()

	verifier, err := license.NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}

	const validTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2FjdF8wMSIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJkKioqQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6ImZpeHR1cmUtZGV2aWNlIn0.K3Wtzu5plXBJAVgAEFmcNyBNwVbjmTrY6VkoKqVyoNkikPyO0RQK2FQYwcvwxf3BaOEKArMYYlw5izCFpkOCAw"

	const otherMachineTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX290aGVyXzAzIiwidGllciI6InBybyIsImhvbGRlciI6Im8qKipAZXhhbXBsZS5jb20iLCJtYWNoaW5lX2lkIjoib3RoZXItbWFjaGluZS1maW5nZXJwcmludC05OTk5In0.ROT10c2JUAX5xvP38B5EujdO6ReVRLFFFwQcjFbQv34u66PAeFlW7yANdlgjxU1No_MQLHyZBg9NJ42MzgMCDw"

	const untrustedTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2JhZF8wMiIsInRpZXIiOiJwcm8ifQ.tAkBNxrWxh0Ou4hBYNZy0jSHkXmwJsAOdA0e2PN3G3duFK4s50JYo_ESIqg-WQQp8QEfk7Ac2yd9asPUpjzICQ"

	t.Run("activate verifies ed25519 token, saves license, updates status, and deactivates", func(t *testing.T) {
		var seenAct activateRequest
		var seenDeact deactivateRequest

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			raw, readErr := io.ReadAll(r.Body)
			if readErr != nil {
				t.Fatalf("read request body: %v", readErr)
			}

			switch r.URL.Path {
			case "/v1/licenses/activate":
				if uErr := json.Unmarshal(raw, &seenAct); uErr != nil {
					t.Fatalf("unmarshal activate req: %v", uErr)
				}

				_ = json.NewEncoder(w).Encode(activateAPIResponse{
					Key:             validTok,
					Algorithm:       "ed25519",
					Tier:            "pro",
					Billing:         "one_time",
					ActivationsUsed: 1,
					MaxActivations:  5,
				})
			case "/v1/licenses/deactivate":
				if uErr := json.Unmarshal(raw, &seenDeact); uErr != nil {
					t.Fatalf("unmarshal deactivate req: %v", uErr)
				}

				_ = json.NewEncoder(w).Encode(deactivateAPIResponse{
					Status:          "ok",
					Deactivated:     true,
					ActivationsUsed: 0,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "gitspend", "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			MachineID:  "fixture-device",
			ConfigPath: cfgPath,
			Verifier:   verifier,
			DisableEnv: true,
		}

		out, _, actErr := runCLI(deps, "license", "activate", "GSP-PRO-AAAA-BBBB-CCCC", "--api", srv.URL, "--label", "dev-linux", "--json")
		if actErr != nil {
			t.Fatalf("license activate failed: %v", actErr)
		}

		if seenAct.LicenseKey != "GSP-PRO-AAAA-BBBB-CCCC" || seenAct.MachineLabel != "dev-linux" || seenAct.MachineID != "fixture-device" {
			t.Fatalf("unexpected activate payload: %+v", seenAct)
		}

		var actOut activateCLIOutput
		if uErr := json.Unmarshal([]byte(out), &actOut); uErr != nil {
			t.Fatalf("unmarshal activate json: %v\n%s", uErr, out)
		}

		if !actOut.Activated || actOut.Tier != "pro" || actOut.ActivationsUsed != 1 || actOut.MaxActivations != 5 {
			t.Fatalf("unexpected activate output: %+v", actOut)
		}

		statusOut, _, stErr := runCLI(deps, "license", "status", "--json")
		if stErr != nil {
			t.Fatalf("license status failed: %v", stErr)
		}

		var status license.Status
		if uErr := json.Unmarshal([]byte(statusOut), &status); uErr != nil {
			t.Fatalf("unmarshal status json: %v", uErr)
		}

		if !status.Active || !status.DeviceBound || status.Tier != license.TierPro || status.LicenseID != "lic_act_01" {
			t.Fatalf("expected active device-bound pro status after activation, got: %+v", status)
		}

		statusText, _, stTextErr := runCLI(deps, "license", "status")
		if stTextErr != nil {
			t.Fatalf("license status text failed: %v", stTextErr)
		}

		if !strings.Contains(statusText, "Device Bound:  yes") {
			t.Errorf("expected Device Bound:  yes in status text:\n%s", statusText)
		}

		lf, found, readErr := license.ReadFile(cfgPath)
		if readErr != nil || !found {
			t.Fatalf("ReadFile(%s) = (%v, %v)", cfgPath, found, readErr)
		}

		if lf.LicenseKey != "" {
			t.Fatalf("license.json must NOT persist master license_key, got %q", lf.LicenseKey)
		}

		t.Setenv(EnvAPIURL, srv.URL)
		deactOut, _, deactErr := runCLI(deps, "license", "deactivate")
		if deactErr != nil {
			t.Fatalf("license deactivate failed: %v", deactErr)
		}

		if seenDeact.Token != validTok || seenDeact.LicenseKey != "" || seenDeact.MachineID != "fixture-device" {
			t.Fatalf("unexpected token-authenticated deactivate payload: %+v", seenDeact)
		}

		if !strings.Contains(deactOut, "deactivated") {
			t.Errorf("unexpected deactivate output: %q", deactOut)
		}

		if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("expected license file %s to be removed, stat err=%v", cfgPath, statErr)
		}
	})

	t.Run("rejects token bound to a different machine without saving file", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(activateAPIResponse{
				Key:       otherMachineTok,
				Algorithm: "ed25519",
				Tier:      "pro",
			})
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			MachineID:  "fixture-device",
			ConfigPath: cfgPath,
			Verifier:   verifier,
			DisableEnv: true,
		}

		_, _, actErr := runCLI(deps, "license", "activate", "GSP-PRO-OTHER-MAC", "--api", srv.URL)
		if actErr == nil || !strings.Contains(actErr.Error(), license.ErrMachineMismatch.Error()) {
			t.Fatalf("expected machine mismatch error, got: %v", actErr)
		}

		if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("mismatched-machine license must NOT be saved to %s (stat err=%v)", cfgPath, statErr)
		}
	})

	t.Run("rejects untrusted token signature without saving file", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(activateAPIResponse{
				Key:       untrustedTok,
				Algorithm: "ed25519",
				Tier:      "pro",
			})
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			MachineID:  "fixture-device",
			ConfigPath: cfgPath,
			Verifier:   verifier,
			DisableEnv: true,
		}

		_, _, actErr := runCLI(deps, "license", "activate", "GSP-PRO-BAD-SIG", "--api", srv.URL)
		if actErr == nil || !strings.Contains(actErr.Error(), "verification") {
			t.Fatalf("expected verification error, got: %v", actErr)
		}

		if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("untrusted license must NOT be saved to %s (stat err=%v)", cfgPath, statErr)
		}
	})

	t.Run("surfaces 409 activation limit and rejects remote http", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(apiErrorResponse{Error: "max activations (5) reached"})
		}))
		defer srv.Close()

		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			MachineID:   "fixture-device",
			ConfigPath:  filepath.Join(t.TempDir(), "license.json"),
			Verifier:    verifier,
			DisableEnv:  true,
			DisableFile: true,
		}

		_, _, conflictErr := runCLI(deps, "license", "activate", "GSP-PRO-FULL", "--api", srv.URL)
		if conflictErr == nil || !strings.Contains(conflictErr.Error(), "activation limit reached") {
			t.Fatalf("expected 409 activation limit message, got: %v", conflictErr)
		}

		_, _, tlsErr := runCLI(deps, "license", "activate", "GSP-PRO-TEST", "--api", "http://api.example.com")
		if tlsErr == nil || !strings.Contains(tlsErr.Error(), "non-TLS") {
			t.Fatalf("expected non-TLS error for remote http URL, got: %v", tlsErr)
		}

		_, _, credErr := runCLI(deps, "license", "activate", "GSP-PRO-TEST", "--api", "https://user:pass@api.example.com")
		if credErr == nil || !strings.Contains(credErr.Error(), "invalid license API URL") {
			t.Fatalf("expected credentialed URL rejection, got: %v", credErr)
		}
	})

	t.Run("supports --key-stdin and GITSPEND_ACTIVATION_KEY and rejects HTTP redirects", func(t *testing.T) {
		var seenAct activateRequest
		var seenDeact deactivateRequest
		var redirectTargetHits atomic.Int32

		redirTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirectTargetHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer redirTarget.Close()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			switch r.URL.Path {
			case "/redir/v1/licenses/activate":
				http.Redirect(w, r, redirTarget.URL, http.StatusTemporaryRedirect)
			case "/v1/licenses/activate":
				_ = json.Unmarshal(raw, &seenAct)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(activateAPIResponse{Key: validTok, Algorithm: "ed25519", Tier: "pro", ActivationsUsed: 1, MaxActivations: 5})
			case "/v1/licenses/deactivate":
				_ = json.Unmarshal(raw, &seenDeact)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(deactivateAPIResponse{Status: "ok", Deactivated: true, ActivationsUsed: 0})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{MachineID: "fixture-device", ConfigPath: cfgPath, Verifier: verifier, DisableEnv: true}

		if _, _, err := runCLIWithStdin(deps, "GSP-PRO-STDIN-0001\n", "license", "activate", "--key-stdin", "--api", srv.URL); err != nil {
			t.Fatalf("activate --key-stdin failed: %v", err)
		}
		if seenAct.LicenseKey != "GSP-PRO-STDIN-0001" {
			t.Fatalf("expected stdin key, got %q", seenAct.LicenseKey)
		}

		lf, found, err := license.ReadFile(cfgPath)
		if err != nil || !found || lf.LicenseKey != "" {
			t.Fatalf("expected saved license.json without license_key, got (%+v, %v, %v)", lf, found, err)
		}

		if _, _, err := runCLIWithStdin(deps, "GSP-PRO-STDIN-0001\n", "license", "deactivate", "--key-stdin", "--api", srv.URL); err != nil {
			t.Fatalf("deactivate --key-stdin failed: %v", err)
		}
		if seenDeact.LicenseKey != "GSP-PRO-STDIN-0001" {
			t.Fatalf("expected deactivate stdin key, got %q", seenDeact.LicenseKey)
		}

		t.Setenv(EnvActivationKey, "GSP-PRO-ENV-0002")
		if _, _, err := runCLIWithStdin(deps, "", "license", "activate", "--api", srv.URL); err != nil {
			t.Fatalf("activate via %s failed: %v", EnvActivationKey, err)
		}
		if seenAct.LicenseKey != "GSP-PRO-ENV-0002" {
			t.Fatalf("expected env activation key, got %q", seenAct.LicenseKey)
		}

		if _, _, err := runCLIWithStdin(deps, "GSP-PRO-REDIR-0003\n", "license", "activate", "--key-stdin", "--api", srv.URL+"/redir"); err == nil {
			t.Fatal("expected HTTP redirect error during activate")
		}
		if redirectTargetHits.Load() != 0 {
			t.Fatalf("redirect target received %d requests, want 0", redirectTargetHits.Load())
		}
	})
}

func TestPricingCommandsOfflineEmbeddedCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)

	t.Run("pricing show verified embedded model", func(t *testing.T) {
		out, _, err := runCLI(deps, "pricing", "show", "claude-opus-5-5", "--json")
		if err != nil {
			t.Fatalf("pricing show failed: %v", err)
		}

		var got pricingShowOutput
		if uErr := json.Unmarshal([]byte(out), &got); uErr != nil {
			t.Fatalf("unmarshaling pricing show json: %v\n%s", uErr, out)
		}

		if !got.Found || got.MatchedKey != "claude-opus-5-5" || got.Rate.InputPer1M != 4 || got.Rate.OutputPer1M != 20 {
			t.Fatalf("unexpected pricing show result: %+v", got)
		}
	})

	t.Run("pricing show unknown model reports unknown honestly", func(t *testing.T) {
		out, _, err := runCLI(deps, "pricing", "show", "codex-auto-review")
		if err != nil {
			t.Fatalf("pricing show unknown failed: %v", err)
		}

		if !strings.Contains(out, "Source:       unknown") || !strings.Contains(out, "Matched Key:  (none)") {
			t.Errorf("expected unknown rate output, got:\n%s", out)
		}
	})

	t.Run("pricing list filters and limits embedded catalog", func(t *testing.T) {
		out, _, err := runCLI(deps, "pricing", "list", "--query", "claude-sonnet-5-5", "--limit", "5", "--json")
		if err != nil {
			t.Fatalf("pricing list failed: %v", err)
		}

		var got pricingListOutput
		if uErr := json.Unmarshal([]byte(out), &got); uErr != nil {
			t.Fatalf("unmarshaling pricing list json: %v\n%s", uErr, out)
		}

		if got.Metadata.LoadedFrom != "embedded" || got.Metadata.ModelCount < 100 || got.Returned == 0 {
			t.Fatalf("unexpected pricing list metadata/count: %+v", got)
		}

		textOut, _, textErr := runCLI(deps, "pricing", "list", "--query", "gpt-6", "--limit", "3")
		if textErr != nil {
			t.Fatalf("pricing list text failed: %v", textErr)
		}

		if !strings.Contains(textOut, "gitspend Pricing Catalog (embedded)") {
			t.Errorf("expected catalog header in text output:\n%s", textOut)
		}

		if _, _, badLimitErr := runCLI(deps, "pricing", "list", "--limit", "-1"); badLimitErr == nil {
			t.Error("expected error for negative --limit")
		}
	})

	t.Run("pricing sync enforces path safety and outputs summary", func(t *testing.T) {
		syncDeps := testDeps(sum, sessions)
		calledOut := ""
		syncDeps.syncPricing = func(_ context.Context, outPath string) (pricing.Catalog, error) {
			calledOut = outPath
			return pricing.Catalog{
				SchemaVersion: 1,
				SyncedAt:      "2026-12-11T15:55:00Z",
				Sources:       []string{pricing.DefaultLiteLLMURL, pricing.DefaultOpenRouterURL},
				Models:        map[string]pricing.CatalogEntry{"claude-opus-5-5": {InputPer1M: 4, OutputPer1M: 20, Source: pricing.SourceLiteLLM}},
			}, nil
		}

		if _, _, err := runCLI(syncDeps, "pricing", "sync", "--out", "../escape.json"); err == nil {
			t.Fatal("expected traversal rejection for --out ../escape.json")
		}

		target := filepath.Join(t.TempDir(), "catalog.json")
		out, _, err := runCLI(syncDeps, "pricing", "sync", "--out", target, "--json")
		if err != nil {
			t.Fatalf("pricing sync failed: %v", err)
		}

		if calledOut != target {
			t.Errorf("syncPricing got outPath=%q, want %q", calledOut, target)
		}

		var got pricingSyncOutput
		if uErr := json.Unmarshal([]byte(out), &got); uErr != nil {
			t.Fatalf("unmarshaling sync json: %v\n%s", uErr, out)
		}

		if got.ModelCount != 1 || got.OutPath != target {
			t.Errorf("unexpected sync output: %+v", got)
		}
	})
}

// TEST-ONLY, NON-PRODUCTION golden constants for CLI legacy MachineID & deactivation tests.
// Never use these test values in production builds or real user licenses.
const (
	goldenTestOnlyCLISeedPubB64 = "fi0lMgIF8uvw8kNqmWY+8jih+Ogqg2onuuNz8jnO9+k="
	goldenCLILegacyMacID        = "7a83483e0a223c68558684cc2d7bd73b3a11def9b2a4e540219b3fb7b25945d9"
	goldenCLIUpgradedMacID      = "2e80984230bde05af12a37c5326650e79252b390f697b698a25c0fb81f711433"
	goldenCLILegacyMacToken     = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19sZWdhY3kiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoibWFjQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6IjdhODM0ODNlMGEyMjNjNjg1NTg2ODRjYzJkN2JkNzNiM2ExMWRlZjliMmE0ZTU0MDIxOWIzZmI3YjI1OTQ1ZDkiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTExVDEyOjAwOjAwWiJ9.smUmpX9s3IHSVzMuaKaXugPdO0jeOxu5IJ34fNZUJB1fpOdK6DMC5sdfndfZGYC6WhdKFjsPifsfkEUSHu3ICw"
	goldenCLIUpgradedMacToken   = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY191cGdyYWRlIiwidGllciI6InBybyIsImhvbGRlciI6Im0qKipAZXhhbXBsZS5jb20iLCJtYWNoaW5lX2lkIjoiMmU4MDk4NDIzMGJkZTA1YWYxMmEzN2M1MzI2NjUwZTc5MjUyYjM5MGY2OTdiNjk4YTI1YzBmYjgxZjcxMTQzMyIsImlzc3VlZF9hdCI6IjIwMjYtMTItMTFUMTI6MDA6MDBaIn0.mrqCMVkxMHe2tp7MSiYPayJc-Qifx1b_kLRxb4DCi6JeQWCqOW8bA-E1L-hyRjlYnLCoNYeh_aXauTiRcgT7Aw"
)

func TestLicenseCLILegacyMachineIDAndDeactivatedFalse(t *testing.T) {
	sum, sessions := cliTestFixture()

	pub, err := base64.StdEncoding.DecodeString(goldenTestOnlyCLISeedPubB64)
	if err != nil {
		t.Fatal(err)
	}

	verifier, err := license.NewEd25519Verifier(pub)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("sends legacy_machine_id on activate and deactivate when distinct", func(t *testing.T) {
		var seenAct activateRequest
		var seenDeact deactivateRequest

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			raw, readErr := io.ReadAll(r.Body)
			if readErr != nil {
				t.Fatalf("read body: %v", readErr)
			}

			switch r.URL.Path {
			case "/v1/licenses/activate":
				if uErr := json.Unmarshal(raw, &seenAct); uErr != nil {
					t.Fatalf("unmarshal activate: %v", uErr)
				}

				_ = json.NewEncoder(w).Encode(activateAPIResponse{
					Key:             goldenCLIUpgradedMacToken,
					Algorithm:       "ed25519",
					Tier:            "pro",
					ActivationsUsed: 1,
					MaxActivations:  1,
				})
			case "/v1/licenses/deactivate":
				if uErr := json.Unmarshal(raw, &seenDeact); uErr != nil {
					t.Fatalf("unmarshal deactivate: %v", uErr)
				}

				_ = json.NewEncoder(w).Encode(deactivateAPIResponse{
					Status:          "ok",
					Deactivated:     true,
					ActivationsUsed: 0,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			ConfigPath:      cfgPath,
			MachineID:       goldenCLIUpgradedMacID,
			LegacyMachineID: goldenCLILegacyMacID,
			Verifier:        verifier,
			DisableEnv:      true,
		}

		if _, _, err := runCLIWithStdin(deps, "GSP-PRO-UPGRADE-1\n", "license", "activate", "--key-stdin", "--api", srv.URL); err != nil {
			t.Fatalf("activate failed: %v", err)
		}

		if seenAct.MachineID != goldenCLIUpgradedMacID || seenAct.LegacyMachineID != goldenCLILegacyMacID {
			t.Fatalf("activate payload = %+v, want machine_id=%s legacy_machine_id=%s", seenAct, goldenCLIUpgradedMacID, goldenCLILegacyMacID)
		}

		if _, _, err := runCLI(deps, "license", "deactivate", "--api", srv.URL); err != nil {
			t.Fatalf("deactivate failed: %v", err)
		}

		if seenDeact.MachineID != goldenCLIUpgradedMacID || seenDeact.LegacyMachineID != goldenCLILegacyMacID || seenDeact.Token != goldenCLIUpgradedMacToken {
			t.Fatalf("deactivate payload = %+v, want machine_id=%s legacy_machine_id=%s", seenDeact, goldenCLIUpgradedMacID, goldenCLILegacyMacID)
		}
	})

	t.Run("deactivated=false returns error and preserves local license.json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(deactivateAPIResponse{
				Status:          "ok",
				Deactivated:     false,
				ActivationsUsed: 2,
			})
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		if err := license.SaveFile(cfgPath, license.File{Key: goldenCLIUpgradedMacToken, Algorithm: "ed25519"}); err != nil {
			t.Fatalf("SaveFile: %v", err)
		}

		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			ConfigPath:      cfgPath,
			MachineID:       goldenCLIUpgradedMacID,
			LegacyMachineID: goldenCLILegacyMacID,
			Verifier:        verifier,
			DisableEnv:      true,
		}

		out, _, err := runCLI(deps, "license", "deactivate", "--api", srv.URL)
		if err == nil {
			t.Fatalf("expected error when server returns deactivated=false (stdout=%q)", out)
		}

		if out != "" {
			t.Errorf("expected empty stdout on deactivated=false failure, got %q", out)
		}

		msg := err.Error()
		for _, want := range []string{"no active server slot matched", "kept local license file", "--key-stdin", "support@gitspend.dev"} {
			if !strings.Contains(msg, want) {
				t.Errorf("deactivated=false error missing %q: %q", want, msg)
			}
		}

		lf, found, readErr := license.ReadFile(cfgPath)
		if readErr != nil || !found || lf.Key != goldenCLIUpgradedMacToken {
			t.Fatalf("expected local license.json to be preserved intact, got (%+v, %v, %v)", lf, found, readErr)
		}
	})

	t.Run("offline status and deactivate accept frozen golden legacy token on upgraded machine", func(t *testing.T) {
		var seenDeact deactivateRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &seenDeact)
			_ = json.NewEncoder(w).Encode(deactivateAPIResponse{
				Status:          "ok",
				Deactivated:     true,
				ActivationsUsed: 0,
			})
		}))
		defer srv.Close()

		cfgPath := filepath.Join(t.TempDir(), "license.json")
		if err := license.SaveFile(cfgPath, license.File{Key: goldenCLILegacyMacToken, Algorithm: "ed25519"}); err != nil {
			t.Fatalf("SaveFile: %v", err)
		}

		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			ConfigPath:      cfgPath,
			MachineID:       goldenCLIUpgradedMacID,
			LegacyMachineID: goldenCLILegacyMacID,
			Verifier:        verifier,
			Now:             func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) },
			DisableEnv:      true,
		}

		statusOut, _, stErr := runCLI(deps, "license", "status", "--json")
		if stErr != nil {
			t.Fatalf("license status failed on golden legacy token: %v", stErr)
		}

		var st license.Status
		if uErr := json.Unmarshal([]byte(statusOut), &st); uErr != nil {
			t.Fatalf("unmarshal status: %v", uErr)
		}

		if !st.Active || !st.DeviceBound || st.LicenseID != "lic_mac_legacy" {
			t.Fatalf("expected upgraded CLI to accept golden legacy token offline, got: %+v", st)
		}

		if _, _, deErr := runCLI(deps, "license", "deactivate", "--api", srv.URL); deErr != nil {
			t.Fatalf("deactivate with golden legacy token failed: %v", deErr)
		}

		if seenDeact.Token != goldenCLILegacyMacToken || seenDeact.MachineID != goldenCLIUpgradedMacID || seenDeact.LegacyMachineID != goldenCLILegacyMacID {
			t.Fatalf("unexpected legacy deactivate payload: %+v", seenDeact)
		}
	})
}

func TestLicenseURLRedactionInErrorsAndHTTPClient(t *testing.T) {
	const (
		passMarker  = "SECRET_PASS_MARKER"
		queryMarker = "SECRET_QUERY_MARKER"
	)

	t.Run("redactURLForError unit cases", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantContain []string
			wantAbsent  []string
		}{
			{
				name:        "clean URL preserved without redacted marker",
				raw:         "https://api.example.com:8443/v1/licenses",
				wantContain: []string{"https://api.example.com:8443/v1/licenses"},
				wantAbsent:  []string{"[redacted]"},
			},
			{
				name:        "userinfo and query redacted while host kept",
				raw:         "https://user:" + passMarker + "@api.example.com:8443/base?token=" + queryMarker + "#frag",
				wantContain: []string{"https://api.example.com:8443/base", "[redacted]"},
				wantAbsent:  []string{passMarker, queryMarker, "user:", "#frag"},
			},
			{
				name:        "unparseable URL returns malformed placeholder without secrets",
				raw:         "https://user:" + passMarker,
				wantContain: []string{"(malformed URL)"},
				wantAbsent:  []string{passMarker},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := redactURLForError(tc.raw)
				for _, want := range tc.wantContain {
					if !strings.Contains(got, want) {
						t.Errorf("redactURLForError(%q) = %q, missing %q", tc.raw, got, want)
					}
				}

				for _, bad := range tc.wantAbsent {
					if strings.Contains(got, bad) {
						t.Errorf("redactURLForError(%q) = %q, leaked %q", tc.raw, got, bad)
					}
				}
			})
		}
	})

	t.Run("CLI errors never leak userinfo or query markers while keeping safe host", func(t *testing.T) {
		sum, sessions := cliTestFixture()
		deps := testDeps(sum, sessions)

		badURLs := []struct {
			raw      string
			wantHost string
		}{
			{
				raw:      "https://user:" + passMarker + "@api.example.com/v1?token=" + queryMarker,
				wantHost: "api.example.com",
			},
			{
				raw:      "http://api.example.com/v1?token=" + queryMarker,
				wantHost: "api.example.com",
			},
			{
				raw:      "https://api.example.com:8443/base?secret=" + queryMarker + "#frag",
				wantHost: "api.example.com:8443",
			},
			{
				raw:      "https://user:" + passMarker,
				wantHost: "(malformed URL)",
			},
		}

		for _, tc := range badURLs {
			out, errOut, err := runCLIWithStdin(deps, "GSP-PRO-TEST-KEY\n", "license", "activate", "--key-stdin", "--api", tc.raw)
			if err == nil {
				t.Fatalf("expected error for --api %q", tc.raw)
			}

			combined := out + "\n" + errOut + "\n" + err.Error()
			if strings.Contains(combined, passMarker) || strings.Contains(combined, queryMarker) {
				t.Fatalf("CLI leaked secret marker for URL %q in output/error: %q", tc.raw, combined)
			}

			if !strings.Contains(err.Error(), tc.wantHost) {
				t.Errorf("expected safe host %q in error %q", tc.wantHost, err.Error())
			}
		}
	})

	t.Run("postLicenseJSON sanitizes *url.Error on dial failure, parse error, and redirect target", func(t *testing.T) {
		// 1. Dial error against closed localhost port with embedded userinfo & query secrets.
		var lc net.ListenConfig
		ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		var resp activateAPIResponse
		dialErr := postLicenseJSON(
			t.Context(),
			"http://user:"+passMarker+"@"+closedAddr+"/v1/licenses/activate?api_key="+queryMarker,
			activateRequest{LicenseKey: "GSP-PRO-DIAL"},
			&resp,
		)
		if dialErr == nil {
			t.Fatal("expected dial error against closed localhost port")
		}

		if strings.Contains(dialErr.Error(), passMarker) || strings.Contains(dialErr.Error(), queryMarker) {
			t.Fatalf("postLicenseJSON dial error leaked secret marker: %q", dialErr.Error())
		}

		if !strings.Contains(dialErr.Error(), closedAddr) || !strings.Contains(dialErr.Error(), "[redacted]") {
			t.Errorf("expected safe host %s and [redacted] in dial error, got: %q", closedAddr, dialErr.Error())
		}

		// 2. Parse error in NewRequestWithContext must not echo secret.
		parseErr := postLicenseJSON(t.Context(), "https://user:"+passMarker, activateRequest{}, &resp)
		if parseErr == nil {
			t.Fatal("expected parse error for malformed endpoint")
		}

		if strings.Contains(parseErr.Error(), passMarker) {
			t.Fatalf("postLicenseJSON parse error leaked secret marker: %q", parseErr.Error())
		}

		// 3. Redirect target containing userinfo + query secrets must be redacted end-to-end through CLI.
		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://user:"+passMarker+"@redir.example.com/hook?token="+queryMarker, http.StatusTemporaryRedirect)
		}))
		defer redirSrv.Close()

		sum, sessions := cliTestFixture()
		deps := testDeps(sum, sessions)

		out, errOut, redirErr := runCLIWithStdin(deps, "GSP-PRO-REDIR-SEC\n", "license", "activate", "--key-stdin", "--api", redirSrv.URL)
		if redirErr == nil {
			t.Fatal("expected redirect error")
		}

		combined := out + "\n" + errOut + "\n" + redirErr.Error()
		if strings.Contains(combined, passMarker) || strings.Contains(combined, queryMarker) {
			t.Fatalf("redirect error leaked secret marker: %q", combined)
		}

		if !strings.Contains(redirErr.Error(), "redir.example.com") || !strings.Contains(redirErr.Error(), "[redacted]") {
			t.Errorf("expected safe redirect host and [redacted] in error, got: %q", redirErr.Error())
		}
	})
}

func TestLicenseTTYHelpersAndPipeSeparation(t *testing.T) {
	// Non-TTY pipe *os.File must NOT be classified as a terminal.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer func() {
		_ = pr.Close()
		_ = pw.Close()
	}()

	if isTerminalFile(pr) {
		t.Fatal("os.Pipe read end must not be detected as terminal")
	}

	if isTerminalFile(nil) {
		t.Fatal("nil file must not be detected as terminal")
	}

	if _, ok := interactiveFile(pr); ok {
		t.Fatal("interactiveFile(pipe) must be false")
	}

	// readInteractiveKeyLine handles CRLF, EOF, empty input, and enforces maxActivationKeyBytes.
	if key, err := readInteractiveKeyLine(strings.NewReader("  GSP-PRO-TTY-1234 \r\nignored")); err != nil || key != "GSP-PRO-TTY-1234" {
		t.Fatalf("readInteractiveKeyLine CRLF = (%q, %v), want GSP-PRO-TTY-1234", key, err)
	}

	if key, err := readInteractiveKeyLine(strings.NewReader("GSP-PRO-EOF-ONLY")); err != nil || key != "GSP-PRO-EOF-ONLY" {
		t.Fatalf("readInteractiveKeyLine EOF = (%q, %v), want GSP-PRO-EOF-ONLY", key, err)
	}

	if _, err := readInteractiveKeyLine(strings.NewReader("\n")); err == nil {
		t.Fatal("expected error for empty interactive line")
	}

	oversized := strings.Repeat("A", maxActivationKeyBytes+10) + "\n"
	if _, err := readInteractiveKeyLine(strings.NewReader(oversized)); err == nil {
		t.Fatal("expected error for oversized interactive key")
	}
}

func TestInteractiveKeyFailClosedAndRestoreErrors(t *testing.T) {
	t.Run("unsupported echo fails closed without printing prompt or reading stdin", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer func() {
			_ = pr.Close()
			_ = pw.Close()
		}()

		const untouchedSecret = "GSP-PRO-SHOULD-NOT-BE-READ\n"
		if _, wErr := io.WriteString(pw, untouchedSecret); wErr != nil {
			t.Fatalf("write pipe: %v", wErr)
		}
		_ = pw.Close()

		var errOut bytes.Buffer
		readerDone := make(chan struct{})
		disableUnsupported := func(*os.File) (func() error, error) {
			return nil, errEchoUnsupported
		}

		key, keyErr := readInteractiveKeyWith(t.Context(), pr, &errOut, disableUnsupported, readerDone)
		if key != "" || !errors.Is(keyErr, errEchoUnsupported) {
			t.Fatalf("readInteractiveKeyWith = (%q, %v), want empty key and errEchoUnsupported", key, keyErr)
		}

		msg := keyErr.Error()
		if !strings.Contains(msg, "--key-stdin") || !strings.Contains(msg, EnvActivationKey) {
			t.Fatalf("expected --key-stdin and %s guidance in error, got: %q", EnvActivationKey, msg)
		}

		if errOut.Len() != 0 {
			t.Fatalf("expected no prompt or warning output before failing closed, got: %q", errOut.String())
		}

		if strings.Contains(msg, "SHOULD-NOT-BE-READ") {
			t.Fatalf("secret appeared in error: %q", msg)
		}

		// Pipe must remain completely unread.
		remaining, rErr := io.ReadAll(pr)
		if rErr != nil {
			t.Fatalf("read remaining pipe: %v", rErr)
		}

		if string(remaining) != untouchedSecret {
			t.Fatalf("stdin was unexpectedly read when echo masking was unsupported: got %q, want %q", string(remaining), untouchedSecret)
		}
	})

	t.Run("normal read surfaces restore error without returning or leaking key", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer func() {
			_ = pr.Close()
			_ = pw.Close()
		}()

		const secretKey = "GSP-PRO-SECRET-RESTORE-FAIL"
		if _, wErr := io.WriteString(pw, secretKey+"\n"); wErr != nil {
			t.Fatalf("write pipe: %v", wErr)
		}
		_ = pw.Close()

		errSimulatedRestore := errors.New("simulated termios restore EIO")
		var errOut bytes.Buffer
		readerDone := make(chan struct{})

		key, keyErr := readInteractiveKeyWith(t.Context(), pr, &errOut, func(*os.File) (func() error, error) {
			return func() error { return errSimulatedRestore }, nil
		}, readerDone)

		if key != "" {
			t.Fatalf("expected empty key when echo restore fails, got %q", key)
		}

		if !errors.Is(keyErr, errSimulatedRestore) || !strings.Contains(keyErr.Error(), "restoring terminal echo") {
			t.Fatalf("expected wrapped restore error, got: %v", keyErr)
		}

		if strings.Contains(keyErr.Error(), secretKey) || strings.Contains(errOut.String(), secretKey) {
			t.Fatalf("secret key leaked in restore error (%q) or stderr (%q)", keyErr.Error(), errOut.String())
		}

		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reader goroutine to finish")
		}
	})

	t.Run("EOF preserves both read error and restore error via errors.Join", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer func() {
			_ = pr.Close()
			_ = pw.Close()
		}()
		_ = pw.Close()

		errSimulatedRestore := errors.New("simulated EOF restore error")
		var errOut bytes.Buffer
		readerDone := make(chan struct{})

		key, keyErr := readInteractiveKeyWith(t.Context(), pr, &errOut, func(*os.File) (func() error, error) {
			return func() error { return errSimulatedRestore }, nil
		}, readerDone)

		if key != "" || keyErr == nil {
			t.Fatalf("expected empty key and joined error, got (%q, %v)", key, keyErr)
		}

		if !errors.Is(keyErr, errSimulatedRestore) {
			t.Fatalf("expected errors.Is(err, errSimulatedRestore) to hold, got: %v", keyErr)
		}

		if !strings.Contains(keyErr.Error(), "reading license key") || !strings.Contains(keyErr.Error(), "restoring terminal echo") {
			t.Fatalf("expected both read failure and restore failure in joined error, got: %v", keyErr)
		}

		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EOF reader goroutine")
		}
	})

	t.Run("context cancel preserves context.Canceled and restore error without leaking goroutine", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer func() {
			_ = pr.Close()
			_ = pw.Close()
		}()

		errSimulatedRestore := errors.New("simulated cancel restore error")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var errOut syncPromptCapture
		errOut.promptReady = make(chan struct{})
		readerDone := make(chan struct{})

		type result struct {
			key string
			err error
		}
		done := make(chan result, 1)

		go func() {
			key, kErr := readInteractiveKeyWith(ctx, pr, &errOut, func(*os.File) (func() error, error) {
				return func() error { return errSimulatedRestore }, nil
			}, readerDone)
			done <- result{key: key, err: kErr}
		}()

		select {
		case <-errOut.promptReady:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for prompt before cancel")
		}

		cancel()

		var res result
		select {
		case res = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for readInteractiveKeyWith cancel return")
		}

		if res.key != "" || !errors.Is(res.err, context.Canceled) || !errors.Is(res.err, errSimulatedRestore) {
			t.Fatalf("expected both context.Canceled and errSimulatedRestore, got (%q, %v)", res.key, res.err)
		}

		_ = pw.Close()
		select {
		case <-readerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for canceled reader goroutine exit")
		}
	})
}

type syncPromptCapture struct {
	mu          sync.Mutex
	buf         bytes.Buffer
	promptReady chan struct{}
	once        sync.Once
}

func (s *syncPromptCapture) Write(p []byte) (int, error) {
	s.mu.Lock()
	n, err := s.buf.Write(p)
	ready := bytes.Contains(s.buf.Bytes(), []byte("License key: "))
	s.mu.Unlock()

	if ready {
		s.once.Do(func() { close(s.promptReady) })
	}

	return n, err
}

func (s *syncPromptCapture) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.buf.String()
}

func writeTestClaudeTranscript(t *testing.T, path, sessionID, cwd string, inputTokens, outputTokens int64, toolErrors int, ts time.Time) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"assistant","sessionId":%q,"cwd":%q,"gitBranch":"main","timestamp":%q,"message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":%d,"output_tokens":%d}}}`+"\n",
		sessionID, cwd, ts.UTC().Format(time.RFC3339), inputTokens, outputTokens)

	for i := range toolErrors {
		fmt.Fprintf(&b, `{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"content":[{"type":"tool_result","is_error":true,"content":"REDACTED_TEST_ONLY"}]}}`+"\n",
			sessionID, cwd, ts.Add(time.Duration(i+1)*time.Second).UTC().Format(time.RFC3339))
	}

	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("WriteFile transcript: %v", err)
	}
}

func TestHookCommandsLifecycleLicensingAndRun(t *testing.T) {
	sum, sessions := cliTestFixture()

	t.Run("unlicensed hook install rejected with exit 3 while status and uninstall stay free", func(t *testing.T) {
		settingsPath := filepath.Join(t.TempDir(), "settings.json")
		deps := testDeps(sum, sessions)
		deps.requirePro = true

		// Unsupported agents fail cleanly with exit 1 before license check.
		for _, badAgent := range []string{"codex", "opencode", "gemini", "cursor"} {
			out, _, err := runCLI(deps, "hook", "install", "--agent", badAgent, "--max-daily", "15", "--settings", settingsPath)
			if !errors.Is(err, hook.ErrUnsupportedAgent) || ExitCode(err) != ExitOperationalError {
				t.Errorf("agent %s: err=%v code=%d, want ErrUnsupportedAgent exit 1", badAgent, err, ExitCode(err))
			}

			if out != "" {
				t.Errorf("agent %s: unexpected stdout %q", badAgent, out)
			}
		}

		// Unlicensed Claude hook install rejected with exit 3, empty stdout, and settings untouched.
		out, _, err := runCLI(deps, "hook", "install", "--agent", "claude", "--max-daily", "15", "--settings", settingsPath)
		if !errors.Is(err, license.ErrProRequired) || ExitCode(err) != ExitLicenseRequired {
			t.Fatalf("unlicensed hook install = (code=%d, err=%v), want exit 3 ErrProRequired", ExitCode(err), err)
		}

		if out != "" {
			t.Errorf("unlicensed hook install must not write stdout, got %q", out)
		}

		if !strings.Contains(err.Error(), "hook status") || !strings.Contains(err.Error(), "hook uninstall") {
			t.Errorf("expected contextual hook status/uninstall hint in error %q", err.Error())
		}

		if _, statErr := os.Stat(settingsPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("unlicensed hook install must not create %s", settingsPath)
		}

		// Free hook status works unlicensed.
		stOut, _, stErr := runCLI(deps, "hook", "status", "--agent", "claude", "--settings", settingsPath)
		if stErr != nil || !strings.Contains(stOut, "not installed") {
			t.Fatalf("unlicensed hook status = (%q, %v)", stOut, stErr)
		}

		// Free hook uninstall works unlicensed.
		unOut, _, unErr := runCLI(deps, "hook", "uninstall", "--agent", "claude", "--settings", settingsPath)
		if unErr != nil || !strings.Contains(unOut, "nothing to remove") {
			t.Fatalf("unlicensed hook uninstall = (%q, %v)", unOut, unErr)
		}
	})

	t.Run("licensed install is idempotent, preserves unrelated hooks and keys, and free uninstall removes only gitspend", func(t *testing.T) {
		settingsPath := filepath.Join(t.TempDir(), "settings.json")
		initial := `{
  "theme": "dark",
  "customNested": {"keep": true, "count": 42},
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "echo other-guard"}
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {"type": "command", "command": "echo post-hook"}
        ]
      }
    ]
  }
}`
		if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}

		deps := testDeps(sum, sessions)
		deps.requirePro = true
		deps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2hvb2tfcHJvIiwidGllciI6InBybyJ9.31bV73vMAWk_x9bD6AaOCvK-tcL1rWVbYwgcvQettXsjA4elt4Zjg6pgZWWl_CMVZqNkDgN1L2GNYQdZDX8OBg")

		// First install succeeds and reports limits + exact verified behavior.
		inst1, _, err := runCLI(deps, "hook", "install", "--agent", "claude", "--max-daily", "20", "--max-session", "5", "--repo", "gitspend", "--settings", settingsPath)
		if err != nil {
			t.Fatalf("hook install #1 failed: %v", err)
		}

		for _, want := range []string{"installed", "max-session=$5.00", "max-daily=$20.00", "repo=gitspend", "PreToolUse", "does not kill the Claude CLI process"} {
			if !strings.Contains(inst1, want) {
				t.Errorf("hook install output missing %q:\n%s", want, inst1)
			}
		}

		// Second install updates in place without duplicating entries.
		inst2, _, err := runCLI(deps, "hook", "install", "--agent", "claude", "--max-daily", "35", "--max-errors", "4", "--settings", settingsPath, "--json")
		if err != nil {
			t.Fatalf("hook install #2 failed: %v", err)
		}

		var instRes hook.InstallResult
		if uErr := json.Unmarshal([]byte(inst2), &instRes); uErr != nil {
			t.Fatalf("unmarshal install json: %v\n%s", uErr, inst2)
		}

		if !instRes.UpdatedExisting || instRes.Policy.MaxDailyUSD != 35 || instRes.Policy.MaxErrors != 4 {
			t.Fatalf("unexpected updated install result: %+v", instRes)
		}

		// Inspect status WITHOUT Pro license (drop license, keep requirePro=true).
		unlicensedDeps := testDeps(sum, sessions)
		unlicensedDeps.requirePro = true

		stJSON, _, stErr := runCLI(unlicensedDeps, "hook", "status", "--agent", "claude", "--settings", settingsPath, "--json")
		if stErr != nil {
			t.Fatalf("free hook status failed: %v", stErr)
		}

		var stRes hook.StatusResult
		if uErr := json.Unmarshal([]byte(stJSON), &stRes); uErr != nil {
			t.Fatalf("unmarshal status json: %v\n%s", uErr, stJSON)
		}

		if !stRes.Installed || stRes.EntryCount != 1 || stRes.Policy.MaxDailyUSD != 35 || stRes.Policy.MaxErrors != 4 {
			t.Fatalf("unexpected status result: %+v", stRes)
		}

		// Free uninstall removes ONLY gitspend entries, preserving unrelated hooks & unknown keys.
		unJSON, _, unErr := runCLI(unlicensedDeps, "hook", "uninstall", "--agent", "claude", "--settings", settingsPath, "--json")
		if unErr != nil {
			t.Fatalf("free hook uninstall failed: %v", unErr)
		}

		var unRes hook.UninstallResult
		if uErr := json.Unmarshal([]byte(unJSON), &unRes); uErr != nil {
			t.Fatalf("unmarshal uninstall json: %v\n%s", uErr, unJSON)
		}

		if unRes.Removed != 1 || !unRes.Modified {
			t.Fatalf("unexpected uninstall result: %+v", unRes)
		}

		afterRaw, readErr := os.ReadFile(settingsPath)
		if readErr != nil {
			t.Fatal(readErr)
		}

		afterStr := string(afterRaw)
		for _, kept := range []string{`"theme": "dark"`, `"customNested"`, `echo other-guard`, `echo post-hook`} {
			if !strings.Contains(afterStr, kept) {
				t.Errorf("settings.json lost preserved content %q:\n%s", kept, afterStr)
			}
		}

		if strings.Contains(afterStr, "gitspend") {
			t.Errorf("settings.json still contains gitspend entry after uninstall:\n%s", afterStr)
		}
	})

	t.Run("corrupt settings.json fails cleanly without modifying bytes", func(t *testing.T) {
		settingsPath := filepath.Join(t.TempDir(), "settings.json")
		corruptBytes := []byte(`{"hooks": [broken-json`)
		if err := os.WriteFile(settingsPath, corruptBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		deps := testDeps(sum, sessions)
		deps.requirePro = true
		deps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2hvb2tfY29ycnVwdCIsInRpZXIiOiJwcm8ifQ.i21sNGtrHFaKITI2mnuSOhQ0YuKE-BiePjniVOZu4B-I_5RwFQiMbL_ZiE-ATXEKtdYRethh506NI4dlVUVXAw")

		for _, args := range [][]string{
			{"hook", "install", "--agent", "claude", "--max-daily", "10", "--settings", settingsPath},
			{"hook", "status", "--agent", "claude", "--settings", settingsPath},
			{"hook", "uninstall", "--agent", "claude", "--settings", settingsPath},
		} {
			if _, _, err := runCLI(deps, args...); !errors.Is(err, hook.ErrMalformedSettings) || ExitCode(err) != ExitOperationalError {
				t.Errorf("%v: err=%v code=%d, want ErrMalformedSettings exit 1", args, err, ExitCode(err))
			}
		}

		gotBytes, readErr := os.ReadFile(settingsPath)
		if readErr != nil {
			t.Fatal(readErr)
		}

		if !bytes.Equal(gotBytes, corruptBytes) {
			t.Fatalf("corrupt settings.json was modified: got %q, want %q", gotBytes, corruptBytes)
		}
	})

	t.Run("hook run obeys Claude Code PreToolUse contract across allow, breach, corrupt log, Stop, and unlicensed", func(t *testing.T) {
		tmpDir := t.TempDir()
		claudeDir := filepath.Join(tmpDir, ".claude", "projects")
		now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.Local)

		// Cheap session (~$0.03, 1 error) vs expensive session (~$9.00, 6 errors).
		okTranscript := filepath.Join(claudeDir, "proj-a", "sess-ok.jsonl")
		writeTestClaudeTranscript(t, okTranscript, "sess-ok", "/work/gitspend", 2000, 1000, 1, now)

		breachTranscript := filepath.Join(claudeDir, "proj-a", "sess-breach.jsonl")
		writeTestClaudeTranscript(t, breachTranscript, "sess-breach", "/work/gitspend", 1_000_000, 400_000, 6, now)

		corruptTranscript := filepath.Join(claudeDir, "proj-a", "sess-corrupt.jsonl")
		if err := os.WriteFile(corruptTranscript, []byte("not-json-at-all\n{broken\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		baseDeps := testDeps(sum, sessions)
		baseDeps.requirePro = true
		baseDeps.hookClaudeDir = claudeDir
		baseDeps.hookHomeDir = tmpDir
		baseDeps.hookNow = func() time.Time { return now }

		licensedDeps := baseDeps
		licensedDeps.licenseOpts = newTestEd25519LicenseOpts(t, "gs1.eyJsaWNlbnNlX2lkIjoibGljX2hvb2tfcnVuIiwidGllciI6InBybyJ9.Nf-unqSgAv6wIZoahpBEtdK-JlcCmEWvO0yPKn3oW8Z6C_y135ebVOVkxDDBbREOs_3ITo5v3QrWjNOunkiuAA")

		const secretInputSentinel = "SECRET_PROMPT_OR_TOOL_INPUT_MUST_NOT_LEAK"

		// 1. Normal PreToolUse allow -> empty stdout, exit 0.
		okPayload := `{"session_id":"sess-ok","transcript_path":` + mustJSONString(t, okTranscript) + `,"cwd":"/work/gitspend","permission_mode":"default","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + secretInputSentinel + `"}}`
		out, errOut, err := runCLIWithStdin(licensedDeps, okPayload, "hook", "run", "--agent", "claude", "--max-session", "5", "--max-errors", "4")
		if err != nil || ExitCode(err) != ExitSuccess || out != "" || errOut != "" {
			t.Fatalf("allow case = (out=%q, errOut=%q, err=%v), want empty stdout and exit 0", out, errOut, err)
		}

		// 2. Breach PreToolUse -> single deny+stop JSON on stdout, exit 0, zero secret leakage.
		breachPayload := `{"session_id":"sess-breach","transcript_path":` + mustJSONString(t, breachTranscript) + `,"cwd":"/work/gitspend","permission_mode":"default","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + secretInputSentinel + `"}}`
		bOut, bErrOut, bErr := runCLIWithStdin(licensedDeps, breachPayload, "hook", "run", "--agent", "claude", "--max-session", "5", "--max-errors", "4")
		if bErr != nil || ExitCode(bErr) != ExitSuccess || bErrOut != "" {
			t.Fatalf("breach case = (errOut=%q, err=%v), want exit 0 with stdout JSON", bErrOut, bErr)
		}

		if strings.Contains(bOut, secretInputSentinel) {
			t.Fatalf("hook breach output leaked tool_input sentinel: %q", bOut)
		}

		var resp hook.Response
		if uErr := json.Unmarshal([]byte(bOut), &resp); uErr != nil {
			t.Fatalf("parsing PreToolUse breach JSON: %v\n%s", uErr, bOut)
		}

		if resp.Continue || resp.StopReason == "" || resp.HookSpecificOutput == nil ||
			resp.HookSpecificOutput.HookEventName != hook.EventPreToolUse ||
			resp.HookSpecificOutput.PermissionDecision != "deny" ||
			resp.HookSpecificOutput.PermissionDecisionReason == "" {
			t.Fatalf("unexpected Claude Code PreToolUse response: %+v", resp)
		}

		// 3. Corrupt transcript -> empty stdout, exit 1 (operational error, NEVER fake breach!).
		corruptPayload := `{"session_id":"sess-corrupt","transcript_path":` + mustJSONString(t, corruptTranscript) + `,"cwd":"/work/gitspend","hook_event_name":"PreToolUse","tool_name":"Read"}`
		cOut, _, cErr := runCLIWithStdin(licensedDeps, corruptPayload, "hook", "run", "--agent", "claude", "--max-session", "5")
		if cErr == nil || ExitCode(cErr) != ExitOperationalError || cOut != "" {
			t.Fatalf("corrupt transcript = (out=%q, code=%d, err=%v), want empty stdout and exit 1", cOut, ExitCode(cErr), cErr)
		}

		// 4. Unlicensed hook run -> empty stdout, exit 3 (ExitLicenseRequired), ErrProRequired.
		uOut, _, uErr := runCLIWithStdin(baseDeps, okPayload, "hook", "run", "--agent", "claude", "--max-session", "5")
		if !errors.Is(uErr, license.ErrProRequired) || ExitCode(uErr) != ExitLicenseRequired || uOut != "" {
			t.Fatalf("unlicensed hook run = (out=%q, code=%d, err=%v), want empty stdout and exit 3", uOut, ExitCode(uErr), uErr)
		}

		// 5. Stop event -> always pass cleanly (empty stdout, exit 0), never block Stop!
		stopPayload := `{"session_id":"sess-breach","transcript_path":` + mustJSONString(t, breachTranscript) + `,"cwd":"/work/gitspend","hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"` + secretInputSentinel + `"}`
		sOut, _, sErr := runCLIWithStdin(licensedDeps, stopPayload, "hook", "run", "--agent", "claude", "--max-session", "1")
		if sErr != nil || ExitCode(sErr) != ExitSuccess || sOut != "" {
			t.Fatalf("Stop event = (out=%q, err=%v), want empty stdout and exit 0", sOut, sErr)
		}

		// 6. Round-trip: exact command written by `hook install` parses cleanly in Cobra and blocks on --max-daily + --repo breach.
		settingsPath := filepath.Join(tmpDir, "roundtrip-settings.json")
		instJSON, _, instErr := runCLI(licensedDeps, "hook", "install", "--agent", "claude", "--max-daily", "5", "--max-session", "20", "--max-errors", "20", "--repo", "gitspend", "--settings", settingsPath, "--json")
		if instErr != nil {
			t.Fatalf("roundtrip hook install failed: %v", instErr)
		}

		var instRes hook.InstallResult
		if err := json.Unmarshal([]byte(instJSON), &instRes); err != nil {
			t.Fatalf("unmarshal roundtrip install: %v", err)
		}

		cmdParts := strings.Fields(instRes.Command)
		if len(cmdParts) < 4 || cmdParts[0] != "gitspend" {
			t.Fatalf("unexpected installed hook command: %q", instRes.Command)
		}

		rtOut, _, rtErr := runCLIWithStdin(licensedDeps, breachPayload, cmdParts[1:]...)
		if rtErr != nil || ExitCode(rtErr) != ExitSuccess {
			t.Fatalf("roundtrip hook run failed: err=%v out=%q", rtErr, rtOut)
		}

		var rtResp hook.Response
		if err := json.Unmarshal([]byte(rtOut), &rtResp); err != nil {
			t.Fatalf("unmarshal roundtrip hook run response: %v\n%s", err, rtOut)
		}

		if rtResp.Continue || rtResp.HookSpecificOutput == nil || rtResp.HookSpecificOutput.PermissionDecision != "deny" || !strings.Contains(rtResp.StopReason, "daily spend") {
			t.Fatalf("expected daily spend deny+stop from installed command %q, got %+v", instRes.Command, rtResp)
		}
	})
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	return string(raw)
}

func TestCLIUXGuardsAndEarlyPRValidation(t *testing.T) {
	t.Parallel()

	sum, sessions := cliTestFixture()

	t.Run("guard without any limit fails with exit 1 before license check", func(t *testing.T) {
		t.Parallel()

		deps := testDeps(sum, sessions)
		deps.requirePro = true
		_, _, err := runCLI(deps, "guard")
		if err == nil || ExitCode(err) != ExitOperationalError {
			t.Fatalf("guard with no limits = (code=%d, err=%v), want exit 1", ExitCode(err), err)
		}
	})

	t.Run("tui rejects non-TTY before collecting sessions", func(t *testing.T) {
		t.Parallel()

		collected := false
		deps := testDeps(sum, sessions)
		deps.checkTUITTY = true
		deps.collect = func(context.Context, commonFlags) (model.ScanSummary, []model.Session, error) {
			collected = true
			return sum, sessions, nil
		}

		_, _, err := runCLI(deps, "tui")
		if err == nil || collected || !strings.Contains(err.Error(), "requires a terminal") {
			t.Fatalf("tui non-TTY = (err=%v, collected=%v), want terminal error without collect", err, collected)
		}
	})

	t.Run("pr rejects --repo and validates target before collect", func(t *testing.T) {
		t.Parallel()

		collected := false
		deps := testDeps(sum, sessions)
		deps.collect = func(context.Context, commonFlags) (model.ScanSummary, []model.Session, error) {
			collected = true
			return sum, sessions, nil
		}

		if _, _, err := runCLI(deps, "pr", "--repo", "foo"); err == nil || collected {
			t.Fatalf("pr --repo = (err=%v, collected=%v), want error without collect", err, collected)
		}

		deps.validatePR = func(context.Context, string, string) error {
			return errors.New("not a git repository")
		}
		if _, _, err := runCLI(deps, "pr"); err == nil || collected {
			t.Fatalf("pr invalid target = (err=%v, collected=%v), want error without collect", err, collected)
		}
	})

	t.Run("serve does not print listening banner when bind fails", func(t *testing.T) {
		t.Parallel()

		deps := testDeps(sum, sessions)
		deps.runServe = func(context.Context, model.ScanSummary, []model.Session, int, bool) error {
			return errors.New("address already in use")
		}

		_, errOut, err := runCLI(deps, "serve", "--port", "17421")
		if err == nil || strings.Contains(errOut, "listening on") {
			t.Fatalf("expected bind failure without listening banner, err=%v stderr=%q", err, errOut)
		}
	})

	t.Run("export non-USD includes display-label-only disclaimer", func(t *testing.T) {
		t.Parallel()

		deps := testDeps(sum, sessions)
		out, _, err := runCLI(deps, "export", "--format", "html", "--preview", "--currency", "EUR")
		if err != nil || !strings.Contains(out, "no FX conversion from USD") {
			t.Fatalf("expected non-USD FX disclaimer, err=%v", err)
		}
	})

	t.Run("export rejects symlink parent targeting /etc", func(t *testing.T) {
		t.Parallel()

		if _, statErr := os.Stat("/etc"); statErr != nil {
			t.Skip("/etc not present")
		}

		link := filepath.Join(t.TempDir(), "link_etc")
		if err := os.Symlink("/etc", link); err != nil {
			t.Fatal(err)
		}

		if err := validateOutputPath(filepath.Join(link, "gitspend-should-not-write")); err == nil || !strings.Contains(err.Error(), "system directory") {
			t.Fatalf("expected system directory rejection for symlink parent, got %v", err)
		}
	})

	t.Run("activate uses verified claims instead of spoofed API metadata", func(t *testing.T) {
		t.Parallel()

		verifier, err := license.NewEd25519Verifier(fixturePublicKey)
		if err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		exp := now.Add(24 * time.Hour)
		const tok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3Nwb29mIiwidGllciI6InBybyIsIm1hY2hpbmVfaWQiOiJtLXNwb29mIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNlQxMTo1OTowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xN1QxMjowMDowMFoifQ.5IiVhnLmqX9qEeCsYnwqihlB2j9ujYMi-by7V1bHRZtawU9z6grGU5i7-pWjkn7eb7869WovaxXtTTUyzEXaDw"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(activateAPIResponse{
				Key:             tok,
				Algorithm:       "none",
				Tier:            "team",
				ExpiresAt:       "",
				ActivationsUsed: 1,
				MaxActivations:  1,
			})
		}))
		defer srv.Close()

		cfg := filepath.Join(t.TempDir(), "license.json")
		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{
			ConfigPath: cfg,
			MachineID:  "m-spoof",
			Now:        func() time.Time { return now },
			Verifier:   verifier,
			DisableEnv: true,
		}

		out, _, actErr := runCLIWithStdin(deps, "GSP-PRO-1\n", "license", "activate", "--key-stdin", "--api", srv.URL, "--json")
		if actErr != nil {
			t.Fatal(actErr)
		}

		var res activateCLIOutput
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}

		if res.Tier != "pro" || res.ExpiresAt != exp.Format(time.RFC3339) {
			t.Fatalf("activate trusted spoofed API response: %+v", res)
		}

		lf, found, readErr := license.ReadFile(cfg)
		if readErr != nil || !found || lf.Algorithm != "ed25519" {
			t.Fatalf("saved license trusted spoofed algorithm: %+v (err=%v)", lf, readErr)
		}
	})

	t.Run("deactivate removes local file when activations_used is 0 or --local is set", func(t *testing.T) {
		t.Parallel()

		verifier, err := license.NewEd25519Verifier(fixturePublicKey)
		if err != nil {
			t.Fatal(err)
		}

		const tok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2RlYWN0IiwidGllciI6InBybyJ9.G09hbQ11jtex3Oc5JKHknH7OZ9sczKjLXCCkY9hgn6-j_9kePYOCUpA0xgUtnxFDH90UspVaCSlt2PrjOGV7Dg"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(deactivateAPIResponse{Status: "ok", Deactivated: false, ActivationsUsed: 0})
		}))
		defer srv.Close()

		cfg := filepath.Join(t.TempDir(), "license.json")
		if err := license.SaveFile(cfg, license.File{Key: tok, Algorithm: "ed25519"}); err != nil {
			t.Fatal(err)
		}

		deps := testDeps(sum, sessions)
		deps.licenseOpts = license.Options{ConfigPath: cfg, MachineID: "m-1", Verifier: verifier, DisableEnv: true}
		if _, _, err := runCLI(deps, "license", "deactivate", "--api", srv.URL); err != nil {
			t.Fatalf("deactivate with 0 used failed: %v", err)
		}

		if _, statErr := os.Stat(cfg); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected license.json removed when activations_used=0, err=%v", statErr)
		}

		// Also verify --local removes file when server is unreachable.
		if err := license.SaveFile(cfg, license.File{Key: tok, Algorithm: "ed25519"}); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if _, _, err := runCLI(deps, "license", "deactivate", "--api", srv.URL, "--local"); err != nil {
			t.Fatalf("deactivate --local failed: %v", err)
		}

		if _, statErr := os.Stat(cfg); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected license.json removed with --local, err=%v", statErr)
		}
	})

	t.Run("HTTP validator distinguishes plain-text 404 from JSON 404 and handles revoked 403", func(t *testing.T) {
		t.Parallel()

		if _, err := decodeValidateHTTPResponse(http.StatusNotFound, "text/plain; charset=utf-8", []byte("404 page not found\n")); !errors.Is(err, license.ErrValidationUnsupported) {
			t.Fatalf("plain-text 404 err = %v, want ErrValidationUnsupported", err)
		}

		resp404, err := decodeValidateHTTPResponse(http.StatusNotFound, "application/json", []byte(`{"error":"license not found"}`))
		if err != nil || resp404.Valid || resp404.Status != "not_found" {
			t.Fatalf("json 404 = (%+v, %v), want invalid not_found", resp404, err)
		}

		resp403, err := decodeValidateHTTPResponse(http.StatusForbidden, "application/json", []byte(`{"error":"license has been revoked"}`))
		if err != nil || resp403.Valid || !strings.Contains(resp403.Error, "revoked") {
			t.Fatalf("json 403 = (%+v, %v), want invalid revoked", resp403, err)
		}
	})
}
