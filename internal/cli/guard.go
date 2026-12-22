package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/guard"
	"github.com/voidvenom/gitspend/internal/license"
)

func newGuardCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		maxSessionUSD float64
		maxDailyUSD   float64
		maxWastePct   float64
		maxErrors     int
		dryRun        bool
	)

	cmd := &cobra.Command{
		Use:     "guard",
		GroupID: groupPro,
		Short:   "Evaluate budget and runaway-loop guardrails for CI or agent hooks (Pro; --dry-run free)",
		Long: "Evaluates local AI sessions against spend, daily budget, waste percentage, and tool-error thresholds.\n\n" +
			"Exit codes:\n" +
			"  0  All thresholds passed (or --dry-run preview completed)\n" +
			"  1  Operational, flag-validation, or log-parsing error\n" +
			"  2  Policy limit breached (Pro enforcement mode only)\n" +
			"  3  Pro license required or invalid",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := guard.Options{
				MaxSessionUSD: maxSessionUSD,
				MaxDailyUSD:   maxDailyUSD,
				MaxWastePct:   maxWastePct,
				MaxErrors:     maxErrors,
				Repo:          flags.repo,
				DryRun:        dryRun,
			}

			if err := opts.Validate(); err != nil {
				return err
			}

			if !opts.HasAnyLimit() {
				return fmt.Errorf("%w: at least one limit (--max-session, --max-daily, --max-waste-pct, or --max-errors) must be > 0", guard.ErrInvalidThreshold)
			}

			if !dryRun {
				status := license.LoadWithContext(cmd.Context(), deps.licenseOpts)
				dec := license.Check(status, license.FeatureGuard, deps.requirePro)
				if dec.UpgradeErr != nil {
					return &ExitError{
						Code: ExitLicenseRequired,
						Err:  dec.UpgradeErr,
					}
				}

				if dec.Notice != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), dec.Notice)
				}
			}

			sum, sessions, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			res, err := guard.Evaluate(sum, sessions, opts)
			if err != nil {
				return err
			}

			if flags.asJSON {
				if err := printJSON(cmd.OutOrStdout(), res); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprint(cmd.OutOrStdout(), guard.FormatText(res)); err != nil {
					return err
				}
			}

			if !dryRun && !res.Passed {
				return &ExitError{
					Code: ExitPolicyViolation,
					Err:  fmt.Errorf("guard check failed: %d policy violation(s)", len(res.Violations)),
				}
			}

			return nil
		},
	}

	cmd.Flags().Float64Var(&maxSessionUSD, "max-session", 0, "Maximum USD spend allowed per session (0 = disabled)")
	cmd.Flags().Float64Var(&maxDailyUSD, "max-daily", 0, "Maximum USD spend allowed per calendar day (0 = disabled)")
	cmd.Flags().Float64Var(&maxWastePct, "max-waste-pct", 0, "Maximum estimated waste percentage allowed (0 = disabled)")
	cmd.Flags().IntVar(&maxErrors, "max-errors", 0, "Maximum tool errors allowed in any single session (0 = disabled)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview which limits would be breached without enforcing (free; always exits 0 on evaluation)")

	return cmd
}
