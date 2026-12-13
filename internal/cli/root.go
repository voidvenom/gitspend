// Package cli implements the gitspend Cobra command tree, exit codes, and runtime options.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/gitattr"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/parser"
	"github.com/voidvenom/gitspend/internal/pricing"
	"github.com/voidvenom/gitspend/internal/report"
	"github.com/voidvenom/gitspend/internal/tui"
	"github.com/voidvenom/gitspend/internal/waste"
	"github.com/voidvenom/gitspend/internal/web"
)

var (
	// Version is the semantic version injected via ldflags at build time.
	Version = "0.3.0"
	// Commit is the git commit SHA injected via ldflags at build time.
	Commit = "none"
	// Date is the UTC build timestamp injected via ldflags at build time.
	Date = "unknown"
)

type commonFlags struct {
	days    int
	since   time.Time
	agent   string
	repo    string
	asJSON  bool
	noColor bool
}

const (
	groupAnalysis = "analysis"
	groupPro      = "pro"
	groupUtility  = "utility"
)

type (
	summaryCollector func(ctx context.Context, flags commonFlags) (model.ScanSummary, []model.Session, error)
	prAnalyzer       func(ctx context.Context, dir, baseBranch string, sessions []model.Session) (model.PRReport, error)
	tuiRunner        func(sum model.ScanSummary, sessions []model.Session) error
	serveRunner      func(ctx context.Context, sum model.ScanSummary, sessions []model.Session, port int) error
	pricingCalcFn    func() *pricing.Calculator
	pricingSyncFn    func(ctx context.Context, outPath string) (pricing.Catalog, error)
)

type cliDeps struct {
	collect        summaryCollector
	analyzePR      prAnalyzer
	runTUI         tuiRunner
	runServe       serveRunner
	newPricingCalc pricingCalcFn
	syncPricing    pricingSyncFn
	licenseOpts    license.Options
	requirePro     bool
	applyNoCol     func()
	hookBinary     string
	hookClaudeDir  string
	hookHomeDir    string
	hookNow        func() time.Time
}

func defaultDeps() cliDeps {
	return cliDeps{
		collect: collectSummary,
		analyzePR: func(ctx context.Context, dir, baseBranch string, sessions []model.Session) (model.PRReport, error) {
			return gitattr.New().AnalyzePR(ctx, dir, baseBranch, sessions)
		},
		runTUI:         tui.Run,
		runServe:       serveDashboard,
		newPricingCalc: pricing.NewDefault,
		syncPricing:    pricing.SyncAndSave,
		licenseOpts:    license.DefaultOptions(),
		requirePro:     license.RequirePro,
		applyNoCol: func() {
			if os.Getenv("NO_COLOR") == "" {
				_ = os.Setenv("NO_COLOR", "1")
			}
		},
	}
}

// Execute runs the gitspend CLI root command with OS interrupt/SIGTERM cancellation.
func Execute() error {
	return ExecuteContext(context.Background())
}

// ExecuteContext runs the gitspend CLI root command with signal-aware cancellation derived from ctx.
func ExecuteContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return newRootCmd(defaultDeps()).ExecuteContext(sigCtx)
}

func newRootCmd(deps cliDeps) *cobra.Command {
	flags := &commonFlags{
		days:  30,
		agent: "all",
	}

	root := &cobra.Command{
		Use:           "gitspend",
		Short:         "Git-aware AI coding agent cost, diff attribution, and runaway-loop analyzer",
		Long:          "gitspend parses local Claude Code, Codex CLI, OpenCode, and Gemini CLI logs (metadata-only) to attribute spend to Git repos/branches/PRs and detect runaway waste loops.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			if err := validateCommonFlags(*flags); err != nil {
				return err
			}

			if flags.noColor && deps.applyNoCol != nil {
				deps.applyNoCol()
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runScan(cmd, *flags, deps)
		},
	}

	root.PersistentFlags().IntVar(&flags.days, "days", 30, "Lookback window in days (0 = all history)")
	root.PersistentFlags().StringVar(&flags.agent, "agent", "all", "Agent filter: all|claude|codex|opencode|gemini (comma-separated)")
	root.PersistentFlags().StringVar(&flags.repo, "repo", "", "Filter results to repositories matching substring")
	root.PersistentFlags().BoolVar(&flags.asJSON, "json", false, "Output machine-readable JSON")
	root.PersistentFlags().BoolVar(&flags.noColor, "no-color", false, "Disable ANSI color output (also honors NO_COLOR)")

	_ = root.RegisterFlagCompletionFunc("agent", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{
			"all\tInclude all supported coding agents",
			"claude\tClaude Code sessions",
			"codex\tOpenAI Codex CLI sessions",
			"opencode\tOpenCode SQLite sessions",
			"gemini\tGemini CLI sessions",
		}, cobra.ShellCompDirectiveNoFileComp
	})

	root.AddGroup(
		&cobra.Group{ID: groupAnalysis, Title: "Analysis & Dashboards:"},
		&cobra.Group{ID: groupPro, Title: "Billing, Guard & Licensing:"},
		&cobra.Group{ID: groupUtility, Title: "Utilities:"},
	)

	root.AddCommand(
		newScanCmd(flags, deps),
		newReposCmd(flags, deps),
		newWasteCmd(flags, deps),
		newPRCmd(flags, deps),
		newTUICmd(flags, deps),
		newServeCmd(flags, deps),
		newExportCmd(flags, deps),
		newGuardCmd(flags, deps),
		newHookCmd(flags, deps),
		newLicenseCmd(flags, deps),
		newPricingCmd(flags, deps),
		newCompletionCmd(),
		newVersionCmd(),
	)

	return root
}

func validateCommonFlags(flags commonFlags) error {
	if flags.days < 0 {
		return fmt.Errorf("invalid --days value %d: must be >= 0", flags.days)
	}

	for part := range strings.SplitSeq(flags.agent, ",") {
		norm := strings.ToLower(strings.TrimSpace(part))
		if norm == "" {
			continue
		}

		switch norm {
		case "all", string(model.AgentClaude), string(model.AgentCodex), string(model.AgentOpenCode), string(model.AgentGemini):
		default:
			return fmt.Errorf("unsupported --agent %q (valid: all, claude, codex, opencode, gemini)", part)
		}
	}

	return nil
}

func newScanCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	return &cobra.Command{
		Use:     "scan",
		GroupID: groupAnalysis,
		Short:   "Show executive AI coding spend, repo attribution, and waste summary",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runScan(cmd, *flags, deps)
		},
	}
}

func newReposCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	return &cobra.Command{
		Use:     "repos",
		GroupID: groupAnalysis,
		Short:   "Show per-repository and per-branch cost and $/100 LOC breakdown",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sum, _, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), map[string]any{
					"repos":    sum.Repos,
					"branches": sum.Branches,
				})
			}

			_, err = fmt.Fprint(cmd.OutOrStdout(), report.FormatReposText(sum))
			return err
		},
	}
}

func newWasteCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	return &cobra.Command{
		Use:     "waste",
		GroupID: groupAnalysis,
		Short:   "Detect runaway tool-error loops, zero-diff spins, and cache-miss waste",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sum, _, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), sum.TopWasteSessions)
			}

			_, err = fmt.Fprint(cmd.OutOrStdout(), report.FormatWasteText(sum))
			return err
		},
	}
}

func newPRCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var baseBranch string
	var dir string
	var asMarkdown bool

	cmd := &cobra.Command{
		Use:     "pr",
		GroupID: groupAnalysis,
		Short:   "Attribute local AI coding sessions to the current Git branch or PR",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := *flags
			f.repo = "" // AnalyzePR matches the target repository directly.
			_, sessions, err := deps.collect(cmd.Context(), f)
			if err != nil {
				return err
			}

			pr, err := deps.analyzePR(cmd.Context(), dir, baseBranch, sessions)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), pr)
			}

			if asMarkdown {
				_, err = fmt.Fprint(cmd.OutOrStdout(), report.FormatPRMarkdown(pr))
				return err
			}

			_, err = fmt.Fprint(cmd.OutOrStdout(), report.FormatPRText(pr))
			return err
		},
	}

	cmd.Flags().StringVar(&baseBranch, "base", "", "Base branch to diff against (auto-detects main/master if omitted)")
	cmd.Flags().StringVar(&dir, "dir", ".", "Path inside the target Git repository")
	cmd.Flags().BoolVar(&asMarkdown, "markdown", false, "Format output as a GitHub PR Markdown comment")

	return cmd
}

func newTUICmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	return &cobra.Command{
		Use:     "tui",
		GroupID: groupAnalysis,
		Short:   "Launch the interactive terminal UI dashboard",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sum, sessions, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			return deps.runTUI(sum, sessions)
		},
	}
}

func newServeCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var port int

	cmd := &cobra.Command{
		Use:     "serve",
		GroupID: groupAnalysis,
		Short:   "Start the localhost-only embedded web dashboard",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if port < 1 || port > 65535 {
				return fmt.Errorf("invalid --port %d: must be between 1 and 65535", port)
			}

			sum, sessions, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "gitspend dashboard listening on http://127.0.0.1:%d (%d sessions, %s total spend)\n",
				port, sum.SessionCount, report.FormatUSD(sum.TotalCostUSD))

			return deps.runServe(ctx, sum, sessions, port)
		},
	}

	cmd.Flags().IntVar(&port, "port", 7420, "Localhost HTTP port to bind")
	return cmd
}

type contextCapableServer interface {
	Serve(ctx context.Context, port int) error
}

func serveDashboard(ctx context.Context, sum model.ScanSummary, sessions []model.Session, port int) error {
	srv := web.NewServer(sum, sessions)
	if cs, ok := any(srv).(contextCapableServer); ok {
		return cs.Serve(ctx, port)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(port)
	}()

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}

		return nil
	}
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		GroupID: groupUtility,
		Short:   "Print build version metadata",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "gitspend %s (commit %s, built %s)\n", Version, Commit, Date)
			return err
		},
	}
}

func runScan(cmd *cobra.Command, flags commonFlags, deps cliDeps) error {
	sum, _, err := deps.collect(cmd.Context(), flags)
	if err != nil {
		return err
	}

	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), sum)
	}

	_, err = fmt.Fprint(cmd.OutOrStdout(), report.FormatScanText(sum))
	return err
}

func collectSummary(ctx context.Context, flags commonFlags) (model.ScanSummary, []model.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return model.ScanSummary{}, nil, err
	}

	var since time.Time
	if !flags.since.IsZero() {
		since = flags.since
	} else if flags.days > 0 {
		since = time.Now().AddDate(0, 0, -flags.days)
	}

	var agents []string
	for part := range strings.SplitSeq(flags.agent, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			agents = append(agents, part)
		}
	}

	opts := parser.DefaultOptions()
	opts.Since = since
	opts.Agents = agents

	sessions, warnings, err := parser.DiscoverAll(ctx, opts)
	if err != nil {
		return model.ScanSummary{}, nil, err
	}

	if err := ctx.Err(); err != nil {
		return model.ScanSummary{}, nil, err
	}

	attr := gitattr.New()
	attr.EnrichSessions(ctx, sessions)

	if err := ctx.Err(); err != nil {
		return model.ScanSummary{}, nil, err
	}

	if flags.repo != "" {
		q := strings.ToLower(strings.TrimSpace(flags.repo))
		filtered := make([]model.Session, 0, len(sessions))
		for _, s := range sessions {
			if strings.Contains(strings.ToLower(s.RepoName), q) || strings.Contains(strings.ToLower(s.CWD), q) {
				filtered = append(filtered, s)
			}
		}

		sessions = filtered
	}

	waste.Analyze(sessions)
	sum := report.BuildSummary(sessions, flags.days, since, warnings)

	return sum, sessions, nil
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")

	return enc.Encode(v)
}
