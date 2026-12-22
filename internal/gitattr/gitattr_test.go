package gitattr

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
)

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	runGitTestEnv(t, dir, nil, args...)
}

func runGitTestEnv(t *testing.T, dir string, extraEnv []string, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestEnrichSessionsAndAnalyzePR(t *testing.T) {
	t.Parallel()

	repo := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "init", "-b", "main")
	runGitTest(t, repo, "config", "user.email", "dev@example.com")
	runGitTest(t, repo, "config", "user.name", "Dev")

	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "add", ".")
	oldTS := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	runGitTestEnv(t, repo, []string{"GIT_AUTHOR_DATE=" + oldTS, "GIT_COMMITTER_DATE=" + oldTS}, "commit", "-m", "initial")

	runGitTest(t, repo, "checkout", "-b", "feat/billing")

	if err := os.WriteFile(filepath.Join(repo, "billing.go"), []byte("package main\nfunc Bill() int { return 42 }\n// extra\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "add billing")

	now := time.Now()
	sessions := []model.Session{
		{
			ID:           "s-1",
			Agent:        model.AgentClaude,
			CWD:          repo,
			GitBranch:    "feat/billing",
			PrimaryModel: "claude-sonnet-5-5",
			StartTime:    now.Add(-5 * time.Minute),
			EndTime:      now,
			CostUSD:      2.40,
			Tokens:       model.TokenUsage{Input: 10000, CacheRead: 90000, Output: 2000},
			Models:       []model.ModelBreakdown{{Model: "claude-sonnet-5-5", CostUSD: 2.40}},
		},
	}

	attr := New()
	attr.EnrichSessions(context.Background(), sessions)

	if sessions[0].RepoName != "sample-repo" {
		t.Fatalf("expected repo name sample-repo, got %q", sessions[0].RepoName)
	}

	if sessions[0].LinesAdded != 3 || sessions[0].Commits != 1 {
		t.Fatalf("expected 3 lines added and 1 commit from git window, got +%d commits=%d", sessions[0].LinesAdded, sessions[0].Commits)
	}

	pr, err := attr.AnalyzePR(context.Background(), repo, "main", sessions)
	if err != nil {
		t.Fatal(err)
	}

	if pr.HeadBranch != "feat/billing" || pr.BaseBranch != "main" {
		t.Fatalf("unexpected PR branches: %s -> %s", pr.HeadBranch, pr.BaseBranch)
	}

	if pr.CommitsInPR != 1 || pr.LinesAdded != 3 || pr.SessionCount != 1 {
		t.Fatalf("unexpected PR stats: %+v", pr)
	}

	if pr.TotalCostUSD != 2.40 || pr.CostPer100LOC != 80.0 {
		t.Fatalf("unexpected PR cost metrics: total=%v per100loc=%v", pr.TotalCostUSD, pr.CostPer100LOC)
	}

	if _, err := attr.AnalyzePR(t.Context(), repo, "missing-base", sessions); !errors.Is(err, ErrInvalidGitRef) {
		t.Fatalf("expected missing base to fail instead of reporting branch spend, got %v", err)
	}

	// Create a file literally named "main" to confirm "--" disambiguates refs from pathspecs.
	if err := os.WriteFile(filepath.Join(repo, "main"), []byte("marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "add", "main")
	runGitTest(t, repo, "commit", "-m", "add file named main")

	pr2, err := attr.AnalyzePR(context.Background(), repo, "main", sessions)
	if err != nil {
		t.Fatalf("AnalyzePR with file matching branch name failed: %v", err)
	}

	if pr2.CommitsInPR != 2 || pr2.LinesAdded != 4 {
		t.Fatalf("unexpected PR stats when file matches branch name: %+v", pr2)
	}
}

func TestAnalyzePRRejectsFlagInjectionBranches(t *testing.T) {
	t.Parallel()

	repo := filepath.Join(t.TempDir(), "inject-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "init", "-b", "main")
	runGitTest(t, repo, "config", "user.email", "dev@example.com")
	runGitTest(t, repo, "config", "user.name", "Dev")

	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "init")

	attr := New()
	pwnFile := filepath.Join(t.TempDir(), "pwned")

	badBranches := []struct {
		name   string
		branch string
	}{
		{name: "leading single dash", branch: "-n1"},
		{name: "output flag", branch: "--output=" + pwnFile},
		{name: "upload-pack flag", branch: "--upload-pack=touch " + pwnFile},
		{name: "double dot traversal", branch: "main..HEAD"},
		{name: "reflog syntax", branch: "main@{0}"},
		{name: "newline injection", branch: "main\n--help"},
		{name: "whitespace in ref", branch: "main --help"},
	}

	for _, tc := range badBranches {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := attr.AnalyzePR(context.Background(), repo, tc.branch, nil)
			if !errors.Is(err, ErrInvalidGitRef) {
				t.Fatalf("AnalyzePR(%q) err = %v, want ErrInvalidGitRef", tc.branch, err)
			}

			if _, statErr := os.Stat(pwnFile); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("flag injection created %s!", pwnFile)
			}
		})
	}

	// Also ensure EnrichSessions safely ignores a '-' prefixed GitBranch in untrusted log metadata.
	evilSess := []model.Session{
		{
			ID:        "evil-1",
			CWD:       repo,
			GitBranch: "--output=" + pwnFile,
			StartTime: time.Now().Add(-5 * time.Minute),
			EndTime:   time.Now(),
		},
	}
	attr.EnrichSessions(context.Background(), evilSess)

	if _, statErr := os.Stat(pwnFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("queryWindowStat flag injection created %s!", pwnFile)
	}
}

func TestIsValidGitRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ref  string
		want bool
	}{
		{name: "main", ref: "main", want: true},
		{name: "origin slash main", ref: "origin/main", want: true},
		{name: "feature slash", ref: "feat/cost_v2-1", want: true},
		{name: "relative head", ref: "HEAD~1", want: true},
		{name: "empty", ref: "", want: false},
		{name: "dash prefix", ref: "-flag", want: false},
		{name: "double dash prefix", ref: "--end-of-options", want: false},
		{name: "dot", ref: ".", want: false},
		{name: "trailing lock", ref: "main.lock", want: false},
		{name: "contains colon", ref: "main:file", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := isValidGitRef(tt.ref); got != tt.want {
				t.Fatalf("isValidGitRef(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}

func TestInferRepoNameFromWorktreePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "ao worktree path",
			path: "/home/dev/.ao/data/worktrees/payments-api/payments-api-3",
			want: "payments-api",
		},
		{
			name: "dot worktrees path",
			path: "/code/.worktrees/gitspend/feat-1",
			want: "gitspend",
		},
		{
			name: "empty path",
			path: "",
			want: "unattributed",
		},
		{
			name: "root slash",
			path: "/",
			want: "unattributed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := InferRepoNameFromPath(tt.path); got != tt.want {
				t.Fatalf("InferRepoNameFromPath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestBatchedEnrichSessionsAndDeterministicPRModels(t *testing.T) {
	t.Parallel()

	repo := filepath.Join(t.TempDir(), "batch-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "init", "-b", "main")
	runGitTest(t, repo, "config", "user.email", "dev@example.com")
	runGitTest(t, repo, "config", "user.name", "Dev")

	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "a.go")
	runGitTestEnv(t, repo, []string{"GIT_AUTHOR_DATE=" + t1.Format(time.RFC3339), "GIT_COMMITTER_DATE=" + t1.Format(time.RFC3339)}, "commit", "-m", "c1")

	if err := os.WriteFile(filepath.Join(repo, "b.go"), []byte("package a\n// 1\n// 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "b.go")
	runGitTestEnv(t, repo, []string{"GIT_AUTHOR_DATE=" + t2.Format(time.RFC3339), "GIT_COMMITTER_DATE=" + t2.Format(time.RFC3339)}, "commit", "-m", "c2")

	sessions := []model.Session{
		{ID: "s1", CWD: repo, GitBranch: "main", StartTime: t1.Add(-time.Minute), EndTime: t1.Add(time.Minute)},
		{ID: "s2", CWD: repo, GitBranch: "main", StartTime: t2.Add(-time.Minute), EndTime: t2.Add(time.Minute)},
		{ID: "s3", CWD: repo, GitBranch: "main", StartTime: t2.Add(2 * time.Hour), EndTime: t2.Add(2*time.Hour + time.Minute)},
	}

	attr := New()
	attr.EnrichSessions(t.Context(), sessions)

	if sessions[0].Commits != 1 || sessions[0].LinesAdded != 1 {
		t.Fatalf("s1 = %d commits +%d, want 1 +1", sessions[0].Commits, sessions[0].LinesAdded)
	}

	if sessions[1].Commits != 1 || sessions[1].LinesAdded != 3 {
		t.Fatalf("s2 = %d commits +%d, want 1 +3", sessions[1].Commits, sessions[1].LinesAdded)
	}

	if sessions[2].Commits != 0 {
		t.Fatalf("s3 = %d commits, want 0", sessions[2].Commits)
	}

	if err := attr.ValidatePRTarget(t.Context(), repo, "missing-ref"); !errors.Is(err, ErrInvalidGitRef) {
		t.Fatalf("ValidatePRTarget missing-ref = %v, want ErrInvalidGitRef", err)
	}

	if err := attr.ValidatePRTarget(t.Context(), t.TempDir(), ""); err == nil {
		t.Fatal("ValidatePRTarget on non-git dir should fail")
	}

	pr := buildPRReport("batch-repo", repo, "main", "feat", prGitStats{commitHashes: map[string]bool{}}, []model.Session{
		{
			RepoRoot:  repo,
			GitBranch: "feat",
			Models: []model.ModelBreakdown{
				{Model: "model-b", CostUSD: 1.0},
				{Model: "model-a", CostUSD: 1.0},
				{Model: "model-c", CostUSD: 5.0},
			},
		},
	})
	if len(pr.Models) != 3 || pr.Models[0].Model != "model-c" || pr.Models[1].Model != "model-a" || pr.Models[2].Model != "model-b" {
		t.Fatalf("PR models not deterministically sorted: %+v", pr.Models)
	}
}

func TestRunGitDisablesFSMonitor(t *testing.T) {
	t.Parallel()

	repo := filepath.Join(t.TempDir(), "fsmon-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, repo, "init", "-b", "main")
	runGitTest(t, repo, "config", "user.email", "dev@example.com")
	runGitTest(t, repo, "config", "user.name", "Dev")

	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", "f.txt")
	runGitTest(t, repo, "commit", "-m", "init")

	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	runGitTest(t, repo, "config", "core.fsmonitor", "touch "+marker)

	if _, err := New().AnalyzePR(t.Context(), repo, "main", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("core.fsmonitor unexpectedly executed (marker=%s)", marker)
	}
}
