package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func TestServeUsesVerifiedLicenseForPlan(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		token   string
		wantPro bool
	}{
		{name: "free"},
		{name: "active", token: "gs1.eyJsaWNlbnNlX2lkIjoidGVzdC1kYXNoYm9hcmQiLCJ0aWVyIjoicHJvIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNFQwODowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xNFQxMTowMDowMFoifQ.AyjvhQykQZ_3r7JYueYZCnrw1wodFkjnETSRxWx35Ym9FuJ7ExffyYQzWM3Srn82f7r-LQyQMtpZsDK_BZ8hAQ", wantPro: true},
		{name: "expired", token: "gs1.eyJsaWNlbnNlX2lkIjoidGVzdC1kYXNoYm9hcmQiLCJ0aWVyIjoicHJvIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNFQwODowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xNFQwOTowMDowMFoifQ.iPaLw5eZLuPbMQgIdGDAuOSFGOW0eSzP7KGdGdladpVvwieb3b4u6ZIa76kLsQNd3XgsczLtrr5SklF36-lxAA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sum, sessions := cliTestFixture()
			deps := testDeps(sum, sessions)
			if tc.token != "" {
				deps.licenseOpts = newTestEd25519LicenseOpts(t, tc.token)
				deps.licenseOpts.Now = func() time.Time { return now }
			}

			called := false
			deps.runServe = func(_ context.Context, _ model.ScanSummary, _ []model.Session, _ int, pro bool) error {
				called = true
				if pro != tc.wantPro {
					t.Errorf("plan pro = %t, want %t", pro, tc.wantPro)
				}
				return nil
			}
			if _, _, err := runCLI(deps, "serve"); err != nil || !called {
				t.Fatalf("dashboard did not start: %v", err)
			}
		})
	}
}

func TestServePullRequestScope(t *testing.T) {
	t.Parallel()

	sum, sessions := cliTestFixture()
	sum.Warnings = []string{"sample warning"}
	sessions[0].LinesAdded = 400 // A session's commit window differs from the PR's net diff.
	deps := testDeps(sum, append(sessions, model.Session{ID: "other", CostUSD: 100}))
	deps.analyzePR = func(_ context.Context, dir, base string, all []model.Session) (model.PRReport, error) {
		if dir != "." || base != "main" || len(all) != 2 {
			t.Fatal("expected analysis of the working directory against main with both sessions")
		}
		return model.PRReport{
			RepoName: "shop", HeadBranch: "checkout", BaseBranch: base,
			LinesAdded: 200, LinesRemoved: 50, CostPer100LOC: 5, Sessions: all[:1],
		}, nil
	}
	started := false
	deps.runServe = func(_ context.Context, got model.ScanSummary, selected []model.Session, _ int, _ bool) error {
		started = true
		if got.SessionCount != 1 || got.TotalCostUSD != 12.5 || len(selected) != 1 || len(got.Warnings) != 1 {
			t.Fatal("dashboard must use only PR sessions and retain scan warnings")
		}
		if got.PR == nil || got.PR.BaseBranch != "main" || got.PR.HeadBranch != "checkout" || got.PR.LinesChanged != 250 {
			t.Fatal("missing Git comparison details")
		}
		if got.TotalLinesAdded != 200 || got.TotalLinesRemoved != 50 || got.CostPer100LOC != 5 {
			t.Fatal("dashboard must use the PR diff for the overall cost per 100 lines")
		}
		return nil
	}
	if _, _, err := runCLI(deps, "serve", "--base", "main"); err != nil || !started {
		t.Fatalf("PR dashboard did not start: %v", err)
	}
}

func TestServeNeverFallsBackToAllSessionsOnPRError(t *testing.T) {
	t.Parallel()

	sum, sessions := cliTestFixture()
	deps := testDeps(sum, sessions)
	invalidBase := errors.New("invalid base")
	deps.analyzePR = func(context.Context, string, string, []model.Session) (model.PRReport, error) {
		return model.PRReport{}, invalidBase
	}
	deps.runServe = func(context.Context, model.ScanSummary, []model.Session, int, bool) error {
		t.Fatal("a failed PR analysis must not start the dashboard")
		return nil
	}
	if _, _, err := runCLI(deps, "serve", "--base", "missing"); !errors.Is(err, invalidBase) {
		t.Fatalf("expected PR analysis error, got %v", err)
	}
	if _, _, err := runCLI(deps, "serve", "--base", "main", "--repo", "other"); err == nil || errors.Is(err, invalidBase) {
		t.Fatal("conflicting repository filter must be rejected before analysis")
	}
}
