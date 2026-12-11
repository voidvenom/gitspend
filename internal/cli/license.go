package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/license"
)

func newLicenseCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "license",
		GroupID: groupPro,
		Short:   "Inspect offline Pro/Team license status and entitlements",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps)
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show current local license tier, source, and unlocked capabilities",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps)
		},
	}

	cmd.AddCommand(statusCmd)
	return cmd
}

func runLicenseStatus(cmd *cobra.Command, flags commonFlags, deps cliDeps) error {
	status := license.Load(deps.licenseOpts)
	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), status)
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), license.FormatStatusText(status))
	return err
}
