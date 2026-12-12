package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/guard"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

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
		runServe:       func(_ context.Context, _ model.ScanSummary, _ []model.Session, _ int) error { return nil },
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

func runCLI(deps cliDeps, args ...string) (string, string, error) {
	return runCLIContext(context.Background(), deps, args...)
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
	deps.runServe = func(srvCtx context.Context, _ model.ScanSummary, _ []model.Session, port int) error {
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

func TestExportCommandLicensingAndOutputSafety(t *testing.T) {
	sum, sessions := cliTestFixture()

	t.Run("mvp mode prints soft notice on stderr for pro client export", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		out, errOut, err := runCLI(deps, "export", "--format", "csv", "--client", "Acme", "--markup", "15")
		if err != nil {
			t.Fatalf("export failed: %v", err)
		}

		if !strings.Contains(out, "Acme") || !strings.Contains(out, "14.3750") {
			t.Errorf("unexpected csv stdout:\n%s", out)
		}

		if !strings.Contains(errOut, "Pro preview active") {
			t.Errorf("expected soft notice on stderr, got %q", errOut)
		}
	})

	t.Run("requirePro blocks unlicensed html export and unlocks with signed token", func(t *testing.T) {
		deps := testDeps(sum, sessions)
		deps.requirePro = true

		_, _, err := runCLI(deps, "export", "--format", "html")
		if !errors.Is(err, license.ErrProRequired) {
			t.Fatalf("expected ErrProRequired, got %v", err)
		}

		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			t.Fatal(genErr)
		}

		verifier, vErr := license.NewEd25519Verifier(pub)
		if vErr != nil {
			t.Fatal(vErr)
		}

		tok, tokErr := license.EncodeEd25519Token(license.Claims{
			LicenseID: "lic_pro_1",
			Tier:      license.TierPro,
		}, priv)
		if tokErr != nil {
			t.Fatal(tokErr)
		}

		deps.licenseOpts = license.Options{
			EnvKey:      tok,
			Verifier:    verifier,
			DisableFile: true,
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

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	verifier, err := license.NewEd25519Verifier(pub)
	if err != nil {
		t.Fatal(err)
	}

	validTok, err := license.EncodeEd25519Token(license.Claims{
		LicenseID: "lic_act_01",
		Tier:      license.TierPro,
		Holder:    "d***@example.com",
		MachineID: license.MachineID(),
		IssuedAt:  time.Now().UTC(),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}

	otherMachineTok, err := license.EncodeEd25519Token(license.Claims{
		LicenseID: "lic_other_03",
		Tier:      license.TierPro,
		Holder:    "o***@example.com",
		MachineID: "other-machine-fingerprint-9999",
		IssuedAt:  time.Now().UTC(),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}

	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	untrustedTok, err := license.EncodeEd25519Token(license.Claims{
		LicenseID: "lic_bad_02",
		Tier:      license.TierPro,
	}, wrongPriv)
	if err != nil {
		t.Fatal(err)
	}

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
			ConfigPath: cfgPath,
			Verifier:   verifier,
			DisableEnv: true,
		}

		out, _, actErr := runCLI(deps, "license", "activate", "GSP-PRO-AAAA-BBBB-CCCC", "--api", srv.URL, "--label", "dev-linux", "--json")
		if actErr != nil {
			t.Fatalf("license activate failed: %v", actErr)
		}

		if seenAct.LicenseKey != "GSP-PRO-AAAA-BBBB-CCCC" || seenAct.MachineLabel != "dev-linux" || seenAct.MachineID != license.MachineID() {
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

		t.Setenv(EnvAPIURL, srv.URL)
		deactOut, _, deactErr := runCLI(deps, "license", "deactivate")
		if deactErr != nil {
			t.Fatalf("license deactivate failed: %v", deactErr)
		}

		if seenDeact.LicenseKey != "GSP-PRO-AAAA-BBBB-CCCC" || seenDeact.MachineID != license.MachineID() {
			t.Fatalf("unexpected deactivate payload: %+v", seenDeact)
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
