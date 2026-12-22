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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	headRef           = "HEAD"
	gitCmdTimeout     = 2 * time.Second
	gitBatchTimeout   = 5 * time.Second
	maxGitBatchWorker = 4
)

// ErrInvalidGitRef indicates a ref is unsafe or cannot be resolved to a commit.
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

type commitStat struct {
	ts      time.Time
	files   int
	added   int
	removed int
}

type windowBatchKey struct {
	repoRoot string
	branch   string
}

type pendingWindow struct {
	index    int
	cacheKey string
	after    time.Time
	before   time.Time
}

type windowBatch struct {
	key      windowBatchKey
	minAfter time.Time
	maxBef   time.Time
	items    []pendingWindow
	commits  []commitStat
}

// Attributor enriches coding-agent sessions with Git repository, branch, and diff metrics.
type Attributor struct {
	mu          sync.Mutex
	cwdCache    map[string]repoMeta
	branchCache map[string]bool
	windowCache map[string]windowStat
}

// New creates a cached Git Attributor.
func New() *Attributor {
	return &Attributor{
		cwdCache:    make(map[string]repoMeta),
		branchCache: make(map[string]bool),
		windowCache: make(map[string]windowStat),
	}
}

// EnrichSessions resolves repo names, roots, branches, and commit-window diff stats.
func (a *Attributor) EnrichSessions(ctx context.Context, sessions []model.Session) {
	if ctx == nil {
		ctx = context.Background()
	}

	a.ResolveRepos(ctx, sessions)
	a.PopulateDiffStats(ctx, sessions)
}

// ResolveRepos populates RepoRoot, RepoName, and GitBranch from session CWDs without running git log.
func (a *Attributor) ResolveRepos(ctx context.Context, sessions []model.Session) {
	if ctx == nil {
		ctx = context.Background()
	}

	for i := range sessions {
		if ctx.Err() != nil {
			return
		}

		a.resolveSessionRepo(ctx, &sessions[i])
	}
}

func (a *Attributor) resolveSessionRepo(ctx context.Context, s *model.Session) {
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
}

// PopulateDiffStats batches commit-window git log queries per (repoRoot, branch) for sessions
// that lack inline line-change counts and have resolved RepoRoot and StartTime values.
func (a *Attributor) PopulateDiffStats(ctx context.Context, sessions []model.Session) {
	if ctx == nil {
		ctx = context.Background()
	}

	batchesByKey := make(map[windowBatchKey]*windowBatch)
	var batches []*windowBatch

	for i := range sessions {
		if ctx.Err() != nil {
			return
		}

		s := &sessions[i]
		if s.LinesAdded != 0 || s.LinesRemoved != 0 || s.RepoRoot == "" || s.StartTime.IsZero() {
			continue
		}

		after, before := sessionWindowBounds(s.StartTime, s.EndTime)
		branch := a.resolveExistingBranch(ctx, s.RepoRoot, s.GitBranch)
		cacheKey := fmt.Sprintf("%s|%s|%d|%d", s.RepoRoot, branch, after.Unix(), before.Unix())

		a.mu.Lock()
		cached, ok := a.windowCache[cacheKey]
		a.mu.Unlock()
		if ok {
			applyWindowStat(s, cached)
			continue
		}

		bk := windowBatchKey{repoRoot: s.RepoRoot, branch: branch}
		b, exists := batchesByKey[bk]
		if !exists {
			b = &windowBatch{key: bk, minAfter: after, maxBef: before}
			batchesByKey[bk] = b
			batches = append(batches, b)
		} else {
			if after.Before(b.minAfter) {
				b.minAfter = after
			}

			if before.After(b.maxBef) {
				b.maxBef = before
			}
		}

		b.items = append(b.items, pendingWindow{index: i, cacheKey: cacheKey, after: after, before: before})
	}

	a.fetchWindowBatches(ctx, batches)
	if ctx.Err() != nil {
		return
	}

	for _, b := range batches {
		for _, item := range b.items {
			ws := sumCommitsInWindow(b.commits, item.after, item.before)

			a.mu.Lock()
			a.windowCache[item.cacheKey] = ws
			a.mu.Unlock()

			applyWindowStat(&sessions[item.index], ws)
		}
	}
}

func (a *Attributor) fetchWindowBatches(ctx context.Context, batches []*windowBatch) {
	if len(batches) == 0 || ctx.Err() != nil {
		return
	}

	if len(batches) == 1 {
		b := batches[0]
		b.commits = queryCommitRange(ctx, b.key.repoRoot, b.key.branch, b.minAfter, b.maxBef)
		return
	}

	sem := make(chan struct{}, min(len(batches), maxGitBatchWorker))
	var wg sync.WaitGroup

	for _, b := range batches {
		if ctx.Err() != nil {
			break
		}

		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			b.commits = queryCommitRange(ctx, b.key.repoRoot, b.key.branch, b.minAfter, b.maxBef)
		})
	}

	wg.Wait()
}

func sessionWindowBounds(start, end time.Time) (after, before time.Time) {
	if end.IsZero() || end.Before(start) {
		end = start
	}

	after = start.Add(-2 * time.Minute).UTC().Truncate(time.Minute)
	before = end.Add(5 * time.Minute).UTC().Truncate(time.Minute)

	return after, before
}

func applyWindowStat(s *model.Session, ws windowStat) {
	if ws.commits <= 0 {
		return
	}

	s.Commits = ws.commits
	s.LinesAdded = ws.added
	s.LinesRemoved = ws.removed
	if s.FilesChanged == 0 {
		s.FilesChanged = ws.files
	}
}

func (a *Attributor) resolveExistingBranch(ctx context.Context, repoRoot, branch string) string {
	if !isValidGitRef(branch) || branch == "(unknown)" || branch == headRef {
		return ""
	}

	cacheKey := repoRoot + "\x00" + branch

	a.mu.Lock()
	exists, cached := a.branchCache[cacheKey]
	a.mu.Unlock()
	if cached {
		if exists {
			return branch
		}

		return ""
	}

	_, ok := runGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "--end-of-options", branch)

	a.mu.Lock()
	a.branchCache[cacheKey] = ok
	a.mu.Unlock()

	if ok {
		return branch
	}

	return ""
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

func queryCommitRange(ctx context.Context, repoRoot, branch string, minAfter, maxBefore time.Time) []commitStat {
	args := []string{
		"log",
		"--after=" + minAfter.Add(-time.Second).Format(time.RFC3339),
		"--before=" + maxBefore.Add(time.Second).Format(time.RFC3339),
		"--shortstat",
		"--format=COMMIT:%H|%ct",
	}
	if branch != "" {
		args = append(args, "--end-of-options", branch, "--")
	}

	out, ok := runGitWithTimeout(ctx, gitBatchTimeout, repoRoot, args...)
	if !ok || out == "" {
		return nil
	}

	return parseCommitShortstatLog(out)
}

func parseCommitShortstatLog(out string) []commitStat {
	var commits []commitStat

	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if rest, ok := strings.CutPrefix(line, "COMMIT:"); ok {
			_, tsStr, hasSep := strings.Cut(rest, "|")
			if !hasSep {
				continue
			}

			sec, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
			if err != nil {
				continue
			}

			commits = append(commits, commitStat{ts: time.Unix(sec, 0).UTC()})
			continue
		}

		if len(commits) == 0 {
			continue
		}

		files, added, removed := parseShortstatLine(line)
		last := &commits[len(commits)-1]
		last.files += files
		last.added += added
		last.removed += removed
	}

	return commits
}

func sumCommitsInWindow(commits []commitStat, after, before time.Time) windowStat {
	var ws windowStat

	for _, c := range commits {
		if c.ts.Before(after) || c.ts.After(before) {
			continue
		}

		ws.commits++
		ws.files += c.files
		ws.added += c.added
		ws.removed += c.removed
	}

	return ws
}

var (
	filesChangedRe = regexp.MustCompile(`(\d+)\s+files?\s+changed`)
	insertionsRe   = regexp.MustCompile(`(\d+)\s+insertions?\(\+\)`)
	deletionsRe    = regexp.MustCompile(`(\d+)\s+deletions?\(-\)`)
)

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
	return sanitize.RepoNameFromURL(remote)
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

// ValidatePRTarget verifies that dir sits inside a Git repository and that any explicit baseBranch resolves to a commit.
func (a *Attributor) ValidatePRTarget(ctx context.Context, dir, baseBranch string) error {
	_, _, _, err := resolvePRTarget(ctx, dir, baseBranch)
	return err
}

func resolvePRTarget(ctx context.Context, dir, baseBranch string) (repoRoot, headBranch, resolvedBase string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if baseBranch != "" && !isValidGitRef(baseBranch) {
		return "", "", "", fmt.Errorf("base branch %q: %w", baseBranch, ErrInvalidGitRef)
	}

	if dir == "" {
		dir = "."
	}

	absDir, absErr := filepath.Abs(dir)
	if absErr != nil {
		return "", "", "", fmt.Errorf("resolve directory %q: %w", dir, absErr)
	}

	top, ok := runGit(ctx, absDir, "rev-parse", "--show-toplevel")
	if !ok || top == "" {
		return "", "", "", fmt.Errorf("not a git repository: %s", absDir)
	}

	repoRoot = filepath.Clean(top)

	headBranch, ok = runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", headRef)
	if !ok || headBranch == "" || !isValidGitRef(headBranch) {
		headBranch = headRef
	}

	resolvedBase = baseBranch
	if resolvedBase == "" {
		resolvedBase = detectBaseBranch(ctx, repoRoot, headBranch)
	} else if _, ok := runGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "--end-of-options", resolvedBase+"^{commit}"); !ok {
		return "", "", "", fmt.Errorf("cannot resolve base branch %q to a local commit: %w", resolvedBase, ErrInvalidGitRef)
	}

	return repoRoot, headBranch, resolvedBase, nil
}

// AnalyzePR attributes local coding-agent sessions to a Git branch / PR diff against baseBranch.
func (a *Attributor) AnalyzePR(ctx context.Context, dir, baseBranch string, sessions []model.Session) (model.PRReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	repoRoot, headBranch, resolvedBase, err := resolvePRTarget(ctx, dir, baseBranch)
	if err != nil {
		return model.PRReport{}, err
	}

	repoName := a.resolveRepoName(ctx, repoRoot)
	stats := collectPRGitStats(ctx, repoRoot, resolvedBase, headBranch)

	return buildPRReport(repoName, repoRoot, resolvedBase, headBranch, stats, sessions), nil
}

func collectPRGitStats(ctx context.Context, repoRoot, baseBranch, headBranch string) prGitStats {
	stats := prGitStats{
		commitHashes: make(map[string]bool),
	}

	if baseBranch != "" {
		if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--no-ext-diff", "--no-textconv", "--end-of-options", baseBranch+"...HEAD", "--"); ok {
			stats.filesChanged, stats.linesAdded, stats.linesRemoved = parseShortstatLine(diffOut)
		} else if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--no-ext-diff", "--no-textconv", "--end-of-options", baseBranch+"..HEAD", "--"); ok {
			stats.filesChanged, stats.linesAdded, stats.linesRemoved = parseShortstatLine(diffOut)
		}

		if logOut, ok := runGit(ctx, repoRoot, "log", "--format=%H|%ct", "--end-of-options", baseBranch+"..HEAD", "--"); ok && logOut != "" {
			stats.commitsInPR += parsePRLogLines(logOut, stats.commitHashes, &stats.minCommitTime, &stats.maxCommitTime)
		}
	}

	// If head == base (e.g., direct commits on main), look at recent commits + working tree diff.
	if stats.commitsInPR == 0 && (baseBranch == "" || baseBranch == headBranch) {
		if diffOut, ok := runGit(ctx, repoRoot, "diff", "--shortstat", "--no-ext-diff", "--no-textconv", "--end-of-options", headRef, "--"); ok {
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

	sort.Slice(rep.Models, func(i, j int) bool {
		if rep.Models[i].CostUSD != rep.Models[j].CostUSD {
			return rep.Models[i].CostUSD > rep.Models[j].CostUSD
		}

		if rep.Models[i].Tokens.Total() != rep.Models[j].Tokens.Total() {
			return rep.Models[i].Tokens.Total() > rep.Models[j].Tokens.Total()
		}

		return rep.Models[i].Model < rep.Models[j].Model
	})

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
	return runGitWithTimeout(ctx, gitCmdTimeout, dir, args...)
}

func runGitWithTimeout(ctx context.Context, timeout time.Duration, dir string, args ...string) (string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+10)
	fullArgs = append(fullArgs,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "diff.external=",
		"-c", "core.pager=cat",
		"-C", dir,
	)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(cctx, "git", fullArgs...) //nolint:gosec // G204: fixed git binary with hooks/fsmonitor/ext-diff disabled, validated refs, and --end-of-options/-- separators
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")

	var stdout, stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", false
	}

	return strings.TrimSpace(stdout.String()), true
}
