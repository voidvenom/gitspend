// Package parser discovers and parses local coding-agent session logs into normalized metadata.
package parser

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/pricing"
)

const (
	maxLineBytes       = 32 * 1024 * 1024 // 32 MiB max single JSONL record
	readBufferSize     = 128 * 1024
	maxPoolWorkers     = 16
	costSourceReported = "reported"
	modelUnknown       = "unknown"
)

// Options configures where and how agent session logs are discovered.
type Options struct {
	Since      time.Time
	Agents     []string
	ClaudeDir  string
	CodexDir   string
	OpenCodeDB string
	GeminiDir  string
	Calc       *pricing.Calculator
}

// DefaultOptions resolves standard local log locations under os.UserHomeDir().
func DefaultOptions() Options {
	home, _ := os.UserHomeDir()
	return Options{
		ClaudeDir:  filepath.Join(home, ".claude", "projects"),
		CodexDir:   filepath.Join(home, ".codex", "sessions"),
		OpenCodeDB: filepath.Join(home, ".local", "share", "opencode", "opencode.db"),
		GeminiDir:  filepath.Join(home, ".gemini", "tmp"),
		Calc:       pricing.NewDefault(),
	}
}

func (o Options) withDefaults() Options {
	def := DefaultOptions()
	if o.ClaudeDir == "" {
		o.ClaudeDir = def.ClaudeDir
	}

	if o.CodexDir == "" {
		o.CodexDir = def.CodexDir
	}

	if o.OpenCodeDB == "" {
		o.OpenCodeDB = def.OpenCodeDB
	}

	if o.GeminiDir == "" {
		o.GeminiDir = def.GeminiDir
	}

	if o.Calc == nil {
		o.Calc = def.Calc
	}

	return o
}

func (o Options) wantsAgent(agent model.AgentType) bool {
	if len(o.Agents) == 0 {
		return true
	}

	for _, a := range o.Agents {
		norm := strings.ToLower(strings.TrimSpace(a))
		if norm == "" || norm == "all" || norm == string(agent) {
			return true
		}
	}

	return false
}

// DiscoverAll scans all enabled coding agent log stores concurrently and returns
// normalized sessions sorted newest-first along with non-fatal warnings.
func DiscoverAll(ctx context.Context, opts Options) ([]model.Session, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("discover sessions: %w", err)
	}

	opts = opts.withDefaults()

	type result struct {
		sessions []model.Session
		warnings []string
	}

	tasks := make([]func(context.Context) result, 0, 4)

	if opts.wantsAgent(model.AgentClaude) {
		tasks = append(tasks, func(c context.Context) result {
			s, w := parseClaudeDir(c, opts.ClaudeDir, opts.Since, opts.Calc)
			return result{sessions: s, warnings: w}
		})
	}

	if opts.wantsAgent(model.AgentCodex) {
		tasks = append(tasks, func(c context.Context) result {
			s, w := parseCodexDir(c, opts.CodexDir, opts.Since, opts.Calc)
			return result{sessions: s, warnings: w}
		})
	}

	if opts.wantsAgent(model.AgentOpenCode) {
		tasks = append(tasks, func(c context.Context) result {
			s, w := parseOpenCodeDB(c, opts.OpenCodeDB, opts.Since, opts.Calc)
			return result{sessions: s, warnings: w}
		})
	}

	if opts.wantsAgent(model.AgentGemini) {
		tasks = append(tasks, func(c context.Context) result {
			s, w := parseGeminiDir(c, opts.GeminiDir, opts.Since, opts.Calc)
			return result{sessions: s, warnings: w}
		})
	}

	results := make([]result, len(tasks))

	var wg sync.WaitGroup
	for i, fn := range tasks {
		wg.Go(func() {
			results[i] = fn(ctx)
		})
	}

	wg.Wait()

	var sessions []model.Session
	var warnings []string

	for _, r := range results {
		sessions = append(sessions, r.sessions...)
		warnings = append(warnings, r.warnings...)
	}

	if err := ctx.Err(); err != nil {
		return nil, warnings, fmt.Errorf("discover sessions: %w", err)
	}

	sessions = filterSessionsSince(sessions, opts.Since)

	sort.Slice(sessions, func(i, j int) bool {
		return compareSessionsNewest(sessions[i], sessions[j])
	})

	return sessions, warnings, nil
}

func compareSessionsNewest(a, b model.Session) bool {
	ti := sessionSortTime(a)
	tj := sessionSortTime(b)
	if !ti.Equal(tj) {
		return ti.After(tj)
	}

	if a.CostUSD != b.CostUSD {
		return a.CostUSD > b.CostUSD
	}

	if a.Agent != b.Agent {
		return a.Agent < b.Agent
	}

	if a.ID != b.ID {
		return a.ID < b.ID
	}

	return a.SourcePath < b.SourcePath
}

func filterSessionsSince(sessions []model.Session, since time.Time) []model.Session {
	if since.IsZero() {
		return sessions
	}

	filtered := sessions[:0]
	for _, s := range sessions {
		ref := sessionSortTime(s)
		if ref.IsZero() || !ref.Before(since) {
			filtered = append(filtered, s)
		}
	}

	return filtered
}

func sessionSortTime(s model.Session) time.Time {
	if !s.EndTime.IsZero() {
		return s.EndTime
	}

	return s.StartTime
}

// readLines streams newline-delimited records without fixed bufio.Scanner token limits,
// safely skipping single lines larger than maxLineBytes to prevent unbounded memory growth.
func readLines(r io.Reader, fn func([]byte) error) error {
	return readLinesWithLimit(r, maxLineBytes, fn)
}

func readLinesWithLimit(r io.Reader, maxBytes int, fn func([]byte) error) error {
	if maxBytes <= 0 {
		maxBytes = maxLineBytes
	}

	br := bufio.NewReaderSize(r, readBufferSize)

	var accum []byte

	oversized := false

	for {
		frag, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !oversized {
				if len(accum)+len(frag) > maxBytes {
					oversized = true
					accum = nil
				} else {
					accum = append(accum, frag...)
				}
			}

			continue
		}

		if oversized {
			oversized = false
			accum = accum[:0]

			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}

				return fmt.Errorf("read line: %w", err)
			}

			continue
		}

		line := collectBoundedLine(&accum, frag, maxBytes)
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			if cbErr := fn(trimmed); cbErr != nil {
				return cbErr
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return fmt.Errorf("read line: %w", err)
		}
	}
}

func collectBoundedLine(accum *[]byte, frag []byte, maxBytes int) []byte {
	if len(*accum) > 0 {
		var line []byte
		if len(*accum)+len(frag) <= maxBytes {
			*accum = append(*accum, frag...)
			line = *accum
		}

		*accum = (*accum)[:0]

		return line
	}

	if len(frag) > maxBytes {
		return nil
	}

	return frag
}

// runWorkerPool executes parseFile across paths using bounded concurrency and clean context cancellation.
func runWorkerPool[T any](
	ctx context.Context,
	paths []string,
	parseFile func(context.Context, string) (T, string, error),
) ([]T, []string) {
	if ctx == nil {
		ctx = context.Background()
	}

	if len(paths) == 0 || ctx.Err() != nil {
		return nil, nil
	}

	workers := min(max(runtime.NumCPU(), 2), maxPoolWorkers, len(paths))
	jobs := make(chan string, workers)

	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(jobs)

		for _, p := range paths {
			select {
			case jobs <- p:
			case <-ctx.Done():
				return
			}
		}
	})

	var mu sync.Mutex
	var out []T
	var warnings []string

	for range workers {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case p, ok := <-jobs:
					if !ok {
						return
					}

					if ctx.Err() != nil {
						return
					}

					val, warn, err := parseFile(ctx, p)
					if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
						return
					}

					mu.Lock()
					if warn != "" {
						warnings = append(warnings, warn)
					}
					if err == nil {
						out = append(out, val)
					}
					mu.Unlock()
				}
			}
		})
	}

	wg.Wait()

	return out, warnings
}

// openRegularFileNoFollow inspects path with Lstat before opening so symlinks, FIFOs,
// and device nodes cannot be followed or block indefinitely in open(2).
func openRegularFileNoFollow(cleanPath string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, nil, err
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("refusing to open symlink")
	}

	if !linfo.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file")
	}

	f, err := os.Open(cleanPath) //nolint:gosec // G304: caller-validated local log path verified via Lstat + SameFile
	if err != nil {
		return nil, nil, err
	}

	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}

	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errors.New("file changed or is not a regular file")
	}

	return f, finfo, nil
}

func parseFlexibleTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}

	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}

	return time.Time{}
}
