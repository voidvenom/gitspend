// Package gitattr resolves Git repositories, branches, and commit-window diff metrics.
package gitattr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/voidvenom/diffcost/internal/model"
)

const headRef = "HEAD"

// ErrInvalidGitRef indicates a branch or ref name failed safety validation.
var ErrInvalidGitRef = errors.New("invalid git reference")

type repoMeta struct {
	root     string
	name     string
	branch   string
	isGitDir bool
}

type windowStat struct {
	commits int
	files   int
	added   int
	removed int
}

type prGitStats struct {
	commitsInPR   int
	filesChanged  int
	linesAdded    int
	linesRemoved  int
	minCommitTime time.Time
	maxCommitTime time.Time
	commitHashes  map[string]bool
}

// Attributor enriches coding-agent sessions with Git repository, branch, and diff metrics.
type Attributor struct {
	mu          sync.Mutex
	cwdCache    map[string]repoMeta
	windowCache map[string]windowStat
}

// New creates a cached Git Attributor.
func New() *Attributor {
	return &Attributor{
		cwdCache:    make(map[string]repoMeta),
		windowCache: make(map[string]windowStat),
	}
}

// EnrichSessions resolves repo names, roots, branches, and commit-window diff stats.
func (a *Attributor) EnrichSessions(ctx context.Context, sessions []model.Session) {
	if ctx == nil {
		ctx = context.Background()
	}

	for i := range sessions {
		if ctx.Err() != nil {
			return
		}

		a.enrichOne(ctx, &sessions[i])
	}
}

func (a *Attributor) enrichOne(ctx context.Context, s *model.Session) {
	if s.CWD != "" {
		meta := a.resolveCWD(ctx, s.CWD)
		if meta.root != "" {
			s.RepoRoot = meta.root
		}

		switch {
		case meta.isGitDir && meta.name != "":
			s.RepoName = meta.name
		case s.RepoName == "" && meta.name != "":
			s.RepoName = meta.name
		}

		if s.GitBranch == "" && meta.branch != "" {
			s.GitBranch = meta.branch
		}
	}

	if s.RepoName == "" {
		if s.CWD != "" {
			s.RepoName = InferRepoNameFromPath(s.CWD)
		} else {
			s.RepoName = "unattributed"
		}
	}

	if s.GitBranch == "" {
		s.GitBranch = "(unknown)"
	}

	if s.LinesAdded == 0 && s.LinesRemoved == 0 && s.RepoRoot != "" && !s.StartTime.IsZero() {
		end := s.EndTime
		if end.IsZero() {
			end = s.StartTime
		}

		ws := a.queryWindowStat(ctx, s.RepoRoot, s.GitBranch, s.StartTime, end)
		if ws.commits > 0 {
			s.Commits = ws.commits
			s.LinesAdded = ws.added
			s.LinesRemoved = ws.removed
			if s.FilesChanged == 0 {
				s.FilesChanged = ws.files
			}
		}
	}
}

func (a *Attributor) resolveCWD(ctx context.Context, cwd string) repoMeta {
	clean := filepath.Clean(cwd)

	a.mu.Lock()
	if cached, ok := a.cwdCache[clean]; ok {
		a.mu.Unlock()
		return cached
	}
	a.mu.Unlock()

	meta := repoMeta{}

	info, err := os.Stat(clean)
	if err == nil && info.IsDir() {
		if top, ok := runGit(ctx, clean, "rev-parse", "--show-toplevel"); ok && top != "" {
			meta.root = filepath.Clean(top)
			meta.isGitDir = true

			if br, ok := runGit(ctx, clean, "rev-parse", "--abbrev-ref", headRef); ok && br != "" && br != headRef && isValidGitRef(br) {
				meta.branch = br
			}

			meta.name = a.resolveRepoName(ctx, meta.root)
		}
	}

	if meta.name == "" {
		meta.name = InferRepoNameFromPath(clean)
	}

	a.mu.Lock()
	a.cwdCache[clean] = meta
	a.mu.Unlock()

	return meta
}

func (a *Attributor) resolveRepoName(ctx context.Context, repoRoot string) string {
	// Prefer git common dir so worktrees share the parent repository name.
	if commonDir, ok := runGit(ctx, repoRoot, "rev-parse", "--path-format=absolute", "--git-common-dir"); ok && commonDir != "" {
		commonDir = filepath.Clean(commonDir)
		if filepath.Base(commonDir) == ".git" {
			return filepath.Base(filepath.Dir(commonDir))
		}
	}

	if remote, ok := runGit(ctx, repoRoot, "remote", "get-url", "origin"); ok && remote != "" {
		if name := repoNameFromRemote(remote); name != "" {
			return name
		}
	}

	return filepath.Base(repoRoot)
}

func (a *Attributor) queryWindowStat(ctx context.Context, repoRoot, branch string, start, end time.Time) windowStat {
	after := start.Add(-2 * time.Minute).UTC().Truncate(time.Minute)
	before := end.Add(5 * time.Minute).UTC().Truncate(time.Minute)
	key := fmt.Sprintf("%s|%s|%d|%d", repoRoot, branch, after.Unix(), before.Unix())

	a.mu.Lock()
	if cached, ok := a.windowCache[key]; ok {
		a.mu.Unlock()
		return cached
	}
	a.mu.Unlock()

	args := []string{
		"log",
		"--after=" + after.Format(time.RFC3339),
		"--before=" + before.Format(time.RFC3339),
		"--shortstat",
		"--format=COMMIT:%H",
	}

	if isValidGitRef(branch) && branch != "(unknown)" && branch != headRef {
		if _, ok := runGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "--end-of-options", branch); ok {
			args = append(args, "--end-of-options", branch, "--")
		}
	}

	out, ok := runGit(ctx, repoRoot, args...)

	var ws windowStat
	if ok && out != "" {
		ws = parseShortstatLog(out)
	}

	a.mu.Lock()
	a.windowCache[key] = ws
	a.mu.Unlock()

	return ws
}

var (
	filesChangedRe = regexp.MustCompile(`(\d+)\s+files?\s+changed`)
	insertionsRe   = regexp.MustCompile(`(\d+)\s+insertions?\(\+\)`)
	deletionsRe    = regexp.MustCompile(`(\d+)\s+deletions?\(-\)`)
)

func parseShortstatLog(out string) windowStat {
	var ws windowStat

	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "COMMIT:") {
			ws.commits++
			continue
		}

		files, added, removed := parseShortstatLine(line)
		ws.files += files
		ws.added += added
		ws.removed += removed
	}

	return ws
}

func parseShortstatLine(out string) (files, added, removed int) {
	if m := filesChangedRe.FindStringSubmatch(out); len(m) == 2 {
		files, _ = strconv.Atoi(m[1])
	}

	if m := insertionsRe.FindStringSubmatch(out); len(m) == 2 {
		added, _ = strconv.Atoi(m[1])
	}

	if m := deletionsRe.FindStringSubmatch(out); len(m) == 2 {
		removed, _ = strconv.Atoi(m[1])
	}

	return files, added, removed
}

// InferRepoNameFromPath extracts a clean repository name even if the CWD worktree was deleted.
func InferRepoNameFromPath(p string) string {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
	if clean == "" || clean == "." || clean == "/" {
		return "unattributed"
	}

	// Recognize common orchestrator worktree layouts: .../.ao/data/worktrees/<repo>/<worktree>
	for _, marker := range []string{"/.ao/data/worktrees/", "/.worktrees/", "/worktrees/"} {
		if _, rest, ok := strings.Cut(clean, marker); ok {
			parts := strings.Split(strings.Trim(rest, "/"), "/")
			if len(parts) >= 1 && parts[0] != "" {
				return parts[0]
			}
		}
	}

	base := filepath.Base(clean)
	if base == "" || base == "." || base == "/" {
		return "unattributed"
	}

	return base
}

func repoNameFromRemote(remote string) string {
	s := strings.TrimSpace(remote)
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimRight(s, "/")

	if idx := strings.LastIndexAny(s, "/:"); idx >= 0 && idx+1 < len(s) {
		return s[idx+1:]
	}

	return ""
}

// isValidGitRef rejects branch/ref arguments that could trigger git flag injection
// or contain malformed git ref sequences.
func isValidGitRef(ref string) bool {
	if ref == "" || ref == "." || ref == "@" {
		return false
	}

	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") {
		return false
	}

	if strings.Contains(ref, "//") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return false
	}

	for _, r := range ref {
		if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return false
		}

		if strings.ContainsRune(`\?*[:"`, r) {
			return false
		}
	}

	return true
}

// AnalyzePR attributes local coding-agent sessions to a Git branch / PR diff against baseBranch.
func (a *Attributor) AnalyzePR(ctx context.Context, dir, baseBranch string, sessions []model.Session) (model.PRReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if baseBranch != "" && !isValidGitRef(baseBranch) {
		return model.PRReport{}, fmt.Errorf("base branch %q: %w", baseBranch, ErrInvalidGitRef)
	}

	if dir == "" {
		dir = "."
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return model.PRReport{}, fmt.Errorf("resolve directory %q: %w", dir, err)
	}

	repoRoot, ok := runGit(ctx, absDir, "rev-parse", "--show-toplevel")
	if !ok || repoRoot == "" {
		return model.PRReport{}, fmt.Errorf("not a git repository: %s", absDir)
	}

	repoRoot = filepath.Clean(repoRoot)
	repoName := a.resolveRepoName(ctx, repoRoot)

	headBranch, ok := runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", headRef)
	if !ok || headBranch == "" || !isValidGitRef(headBranch) {
		headBranch = headRef
	}

	if baseBranch == "" {
		baseBranch = detectBaseBranch(ctx, repoRoot, headBranch)
	}

	stats := collectPRGitStats(ctx, repoRoot, baseBranch, headBranch)

	return buildPRReport(repoName, repoRoot, baseBranch, headBranch, stats, sessions), nil
}

func collectPRGitStats(ctx context.Context, repoRoot, baseBranch, headBranch string) prGitStats {
	stats := prGitStats{
		commitHashes: make(map[string]bool),
	}

	if baseBranch != "" {
		if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--end-of-options", baseBranch+"...HEAD", "--"); ok {
			stats.filesChanged, stats.linesAdded, stats.linesRemoved = parseShortstatLine(diffOut)
		} else if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--end-of-options", baseBranch+"..HEAD", "--"); ok {
			stats.filesChanged, stats.linesAdded, stats.linesRemoved = parseShortstatLine(diffOut)
		}

		if logOut, ok := runGit(ctx, repoRoot, "log", "--format=%H|%ct", "--end-of-options", baseBranch+"..HEAD", "--"); ok && logOut != "" {
			stats.commitsInPR += parsePRLogLines(logOut, stats.commitHashes, &stats.minCommitTime, &stats.maxCommitTime)
		}
	}

	// If head == base (e.g., direct commits on main), look at recent commits + working tree diff.
	if stats.commitsInPR == 0 && (baseBranch == "" || baseBranch == headBranch) {
		if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--end-of-options", headRef, "--"); ok {
			stats.filesChanged, stats.linesAdded, stats.linesRemoved = parseShortstatLine(diffOut)
		}

		if logOut, ok := runGit(ctx, repoRoot, "log", "-n", "10", "--format=%H|%ct", "--end-of-options", headRef, "--"); ok && logOut != "" {
			parsePRLogLines(logOut, stats.commitHashes, &stats.minCommitTime, &stats.maxCommitTime)
		}
	}

	return stats
}

func parsePRLogLines(logOut string, commitHashes map[string]bool, minTime, maxTime *time.Time) int {
	commits := 0

	for line := range strings.SplitSeq(logOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			continue
		}

		commitHashes[parts[0]] = true
		commits++

		if sec, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			t := time.Unix(sec, 0)
			if minTime.IsZero() || t.Before(*minTime) {
				*minTime = t
			}

			if maxTime.IsZero() || t.After(*maxTime) {
				*maxTime = t
			}
		}
	}

	return commits
}

func buildPRReport(repoName, repoRoot, baseBranch, headBranch string, stats prGitStats, sessions []model.Session) model.PRReport {
	rep := model.PRReport{
		RepoName:     repoName,
		RepoRoot:     repoRoot,
		BaseBranch:   baseBranch,
		HeadBranch:   headBranch,
		CommitsInPR:  stats.commitsInPR,
		FilesChanged: stats.filesChanged,
		LinesAdded:   stats.linesAdded,
		LinesRemoved: stats.linesRemoved,
	}

	modelTotals := make(map[string]*model.ModelBreakdown)

	var totalTokens model.TokenUsage

	var matched []model.Session

	for _, s := range sessions {
		if !sessionBelongsToRepo(s, repoRoot, repoName) {
			continue
		}

		if !sessionMatchesPR(s, baseBranch, headBranch, stats) {
			continue
		}

		matched = append(matched, s)
		rep.TotalCostUSD += s.CostUSD
		rep.EstimatedWasteUSD += s.EstimatedWasteUSD
		totalTokens.Add(s.Tokens)
		rep.WasteSignals = append(rep.WasteSignals, s.WasteSignals...)

		for _, mb := range s.Models {
			cur, ok := modelTotals[mb.Model]
			if !ok {
				copyMB := mb
				modelTotals[mb.Model] = &copyMB
			} else {
				cur.Tokens.Add(mb.Tokens)
				cur.CostUSD += mb.CostUSD
			}
		}
	}

	rep.Sessions = matched
	rep.SessionCount = len(matched)
	rep.CacheHitRatio = totalTokens.CacheHitRatio()

	totalLOC := rep.LinesAdded + rep.LinesRemoved
	if totalLOC == 0 {
		for _, s := range matched {
			rep.LinesAdded += s.LinesAdded
			rep.LinesRemoved += s.LinesRemoved
		}

		totalLOC = rep.LinesAdded + rep.LinesRemoved
	}

	if totalLOC > 0 {
		rep.CostPer100LOC = (rep.TotalCostUSD / float64(totalLOC)) * 100.0
	}

	if rep.CommitsInPR > 0 {
		rep.CostPerCommit = rep.TotalCostUSD / float64(rep.CommitsInPR)
	}

	for _, mb := range modelTotals {
		rep.Models = append(rep.Models, *mb)
	}

	return rep
}

func sessionMatchesPR(s model.Session, baseBranch, headBranch string, stats prGitStats) bool {
	if headBranch != "" && headBranch != headRef && s.GitBranch == headBranch && headBranch != baseBranch {
		return true
	}

	if s.GitCommit != "" && stats.commitHashes[s.GitCommit] {
		return true
	}

	if !stats.minCommitTime.IsZero() && !s.EndTime.IsZero() {
		winStart := stats.minCommitTime.Add(-45 * time.Minute)
		winEnd := stats.maxCommitTime.Add(15 * time.Minute)

		sStart := s.StartTime
		if sStart.IsZero() {
			sStart = s.EndTime
		}

		if !s.EndTime.Before(winStart) && !sStart.After(winEnd) {
			return true
		}
	}

	// Fallback when user is on base branch and checking current branch work.
	if headBranch == baseBranch && s.GitBranch == headBranch && !s.EndTime.IsZero() {
		if time.Since(s.EndTime) <= 48*time.Hour {
			return true
		}
	}

	return false
}

func sessionBelongsToRepo(s model.Session, repoRoot, repoName string) bool {
	if s.RepoRoot != "" && filepath.Clean(s.RepoRoot) == repoRoot {
		return true
	}

	if s.CWD != "" {
		cleanCWD := filepath.Clean(s.CWD)
		if cleanCWD == repoRoot || strings.HasPrefix(cleanCWD, repoRoot+string(os.PathSeparator)) {
			return true
		}
	}

	if repoName != "" && strings.EqualFold(s.RepoName, repoName) {
		return true
	}

	return false
}

func detectBaseBranch(ctx context.Context, repoRoot, headBranch string) string {
	candidates := []string{"main", "master", "origin/main", "origin/master"}
	for _, c := range candidates {
		if c == headBranch {
			continue
		}

		if _, ok := runGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "--end-of-options", c); ok {
			return c
		}
	}

	return headBranch
}

func runGit(ctx context.Context, dir string, args ...string) (string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}

	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(cctx, "git", fullArgs...) //nolint:gosec // G204: fixed git binary with validated refs and --end-of-options/-- separators
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")

	var stdout, stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", false
	}

	return strings.TrimSpace(stdout.String()), true
}
