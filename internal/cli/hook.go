package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/hook"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/pricing"
)

func newHookCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var hookAgent string

	cmd := &cobra.Command{
		Use:     "hook",
		GroupID: groupPro,
		Short:   "Manage Claude Code PreToolUse budget guard hooks (install/run Pro; status/uninstall free)",
		Long: "Install, inspect, remove, and run gitspend's Claude Code PreToolUse budget guard hook in ~/.claude/settings.json.\n\n" +
			"Currently supports Claude Code (--agent claude) only.\n" +
			"  - hook install / hook run: require a Pro license (exit 3 without a valid license)\n" +
			"  - hook status / hook uninstall: free (work without a Pro license)\n\n" +
			"Verified intervention behavior:\n  " + hook.InterventionBehaviorSummary,
	}

	cmd.PersistentFlags().StringVar(&hookAgent, "agent", hook.AgentClaude, "Target coding agent (supported: claude)")
	_ = cmd.RegisterFlagCompletionFunc("agent", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{
			"claude\tClaude Code PreToolUse budget guard hook",
		}, cobra.ShellCompDirectiveNoFileComp
	})

	cmd.AddCommand(
		newHookInstallCmd(flags, &hookAgent, deps),
		newHookStatusCmd(flags, &hookAgent),
		newHookUninstallCmd(flags, &hookAgent),
		newHookRunCmd(flags, &hookAgent, deps),
	)

	return cmd
}

func resolveHookAgent(cmd *cobra.Command, hookAgent, rootAgent string) string {
	if !cmd.Flags().Changed("agent") && cmd.Root() != nil && cmd.Root().PersistentFlags().Changed("agent") {
		return rootAgent
	}

	return hookAgent
}

func newHookInstallCmd(flags *commonFlags, hookAgent *string, deps cliDeps) *cobra.Command {
	var (
		maxSessionUSD float64
		maxDailyUSD   float64
		maxErrors     int
		settingsPath  string
		timeoutSec    int
	)

	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install or update the Claude Code PreToolUse guard hook in settings.json (Pro)",
		Long: "Idempotently installs or updates gitspend's Claude Code PreToolUse guard hook in ~/.claude/settings.json while preserving all unrelated hooks and settings.\n\n" +
			"Requires a Pro license (exits 3 without a valid license) and at least one limit (--max-session, --max-daily, or --max-errors).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			agent, err := hook.ValidateAgent(resolveHookAgent(cmd, *hookAgent, flags.agent))
			if err != nil {
				return err
			}

			policy := hook.Policy{
				MaxSessionUSD: maxSessionUSD,
				MaxDailyUSD:   maxDailyUSD,
				MaxErrors:     maxErrors,
				Repo:          flags.repo,
			}
			if err := policy.Validate(); err != nil {
				return err
			}

			if timeoutSec < 0 {
				return fmt.Errorf("%w: timeout must be >= 0, got %d", hook.ErrInvalidPolicy, timeoutSec)
			}

			status := license.LoadWithContext(cmd.Context(), deps.licenseOpts)
			dec := license.Check(status, license.FeatureHook, deps.requirePro)
			if dec.UpgradeErr != nil {
				return &ExitError{
					Code: ExitLicenseRequired,
					Err:  dec.UpgradeErr,
				}
			}

			if dec.Notice != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), dec.Notice)
			}

			res, err := hook.Install(hook.InstallOptions{
				Agent:        agent,
				SettingsPath: settingsPath,
				BinaryPath:   deps.hookBinary,
				TimeoutSec:   timeoutSec,
				Policy:       policy,
			})
			if err != nil {
				return err
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}

			_, err = fmt.Fprint(cmd.OutOrStdout(), hook.FormatInstallText(res))
			return err
		},
	}

	cmd.Flags().Float64Var(&maxSessionUSD, "max-session", 0, "Maximum USD spend allowed in the active Claude session (0 = disabled)")
	cmd.Flags().Float64Var(&maxDailyUSD, "max-daily", 0, "Maximum USD spend allowed across today's Claude sessions (0 = disabled)")
	cmd.Flags().IntVar(&maxErrors, "max-errors", 0, "Maximum tool errors allowed in the active Claude session (0 = disabled)")
	cmd.Flags().StringVar(&settingsPath, "settings", "", "Path to Claude Code settings.json (defaults to ~/.claude/settings.json)")
	cmd.Flags().IntVar(&timeoutSec, "timeout", hook.DefaultTimeoutSec, "Hook execution timeout in seconds")

	return cmd
}

func newHookSettingsCmd[T any](
	use, short, long string,
	flags *commonFlags,
	hookAgent *string,
	run func(agent, settingsPath string) (T, error),
	formatText func(T) string,
) *cobra.Command {
	var settingsPath string

	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := run(resolveHookAgent(cmd, *hookAgent, flags.agent), settingsPath)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}

			_, err = fmt.Fprint(cmd.OutOrStdout(), formatText(res))
			return err
		},
	}

	cmd.Flags().StringVar(&settingsPath, "settings", "", "Path to Claude Code settings.json (defaults to ~/.claude/settings.json)")

	return cmd
}

func newHookStatusCmd(flags *commonFlags, hookAgent *string) *cobra.Command {
	return newHookSettingsCmd(
		"status",
		"Inspect Claude Code guard hook installation and active limits (free)",
		"Inspects ~/.claude/settings.json (or --settings) for gitspend-managed Claude Code hooks without requiring a Pro license.",
		flags,
		hookAgent,
		func(agent, settingsPath string) (hook.StatusResult, error) {
			return hook.Status(hook.StatusOptions{
				Agent:        agent,
				SettingsPath: settingsPath,
			})
		},
		hook.FormatStatusText,
	)
}

func newHookUninstallCmd(flags *commonFlags, hookAgent *string) *cobra.Command {
	return newHookSettingsCmd(
		"uninstall",
		"Remove only gitspend guard hook entries from Claude Code settings.json (free)",
		"Removes only gitspend-managed hook entries from ~/.claude/settings.json (or --settings) without requiring a Pro license, preserving all unrelated hooks and settings verbatim.",
		flags,
		hookAgent,
		func(agent, settingsPath string) (hook.UninstallResult, error) {
			return hook.Uninstall(hook.UninstallOptions{
				Agent:        agent,
				SettingsPath: settingsPath,
			})
		},
		hook.FormatUninstallText,
	)
}

func newHookRunCmd(flags *commonFlags, hookAgent *string, deps cliDeps) *cobra.Command {
	var (
		maxSessionUSD float64
		maxDailyUSD   float64
		maxErrors     int
	)

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Execute the Claude Code PreToolUse budget guard against a stdin hook payload (Pro)",
		Long: "Invoked by Claude Code on PreToolUse tool calls; reads the metadata-only hook JSON payload from stdin.\n\n" +
			"Contract:\n" +
			"  - Within limits: empty stdout, exit 0\n" +
			"  - Limit breached on PreToolUse: single deny+stop JSON object on stdout, exit 0\n" +
			"  - License missing/invalid: empty stdout, diagnostic on stderr, exit 3\n" +
			"  - Operational/parse/missing-transcript error: empty stdout, diagnostic on stderr, exit 1",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var calc *pricing.Calculator
			if deps.newPricingCalc != nil {
				calc = deps.newPricingCalc()
			}

			// Pass stderr=nil so cmd/gitspend main prints returned ExitError once without duplicating stderr lines.
			res := hook.Run(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), nil, hook.RunOptions{
				Agent: resolveHookAgent(cmd, *hookAgent, flags.agent),
				Policy: hook.Policy{
					MaxSessionUSD: maxSessionUSD,
					MaxDailyUSD:   maxDailyUSD,
					MaxErrors:     maxErrors,
					Repo:          flags.repo,
				},
				ClaudeDir:   deps.hookClaudeDir,
				HomeDir:     deps.hookHomeDir,
				Calc:        calc,
				LicenseOpts: deps.licenseOpts,
				RequirePro:  deps.requirePro,
				Now:         deps.hookNow,
			})

			if res.Err != nil {
				return &ExitError{
					Code: res.ExitCode,
					Err:  res.Err,
				}
			}

			if res.ExitCode != ExitSuccess {
				return &ExitError{
					Code: res.ExitCode,
					Err:  fmt.Errorf("gitspend hook failed (%s)", res.Outcome),
				}
			}

			return nil
		},
	}

	cmd.Flags().Float64Var(&maxSessionUSD, "max-session", 0, "Maximum USD spend allowed in the active Claude session (0 = disabled)")
	cmd.Flags().Float64Var(&maxDailyUSD, "max-daily", 0, "Maximum USD spend allowed across today's Claude sessions (0 = disabled)")
	cmd.Flags().IntVar(&maxErrors, "max-errors", 0, "Maximum tool errors allowed in the active Claude session (0 = disabled)")

	return cmd
}
