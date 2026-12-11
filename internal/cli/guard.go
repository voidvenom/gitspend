package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/voidvenom/diffcost/internal/guard"
)

func newGuardCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		maxSessionUSD float64
		maxDailyUSD   float64
		maxWastePct   float64
		maxErrors     int
	)

	cmd := &cobra.Command{
		Use:     "guard",
		GroupID: groupPro,
		Short:   "Evaluate budget and runaway-loop guardrails for CI or agent hooks (exit 2 on violation)",
		Long:    "Evaluates local AI sessions against spend, daily budget, waste percentage, and tool-error thresholds. Exits 0 when within limits, 2 on policy violation, and 1 on runtime errors.",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := guard.Options{
				MaxSessionUSD: maxSessionUSD,
				MaxDailyUSD:   maxDailyUSD,
				MaxWastePct:   maxWastePct,
				MaxErrors:     maxErrors,
				Repo:          flags.repo,
			}

			if err := opts.Validate(); err != nil {
				return err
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

			if !res.Passed {
				return &ExitError{
					Code: guard.ExitViolation,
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

	return cmd
}
