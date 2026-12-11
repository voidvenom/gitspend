package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/export"
	"github.com/voidvenom/gitspend/internal/license"
)

func newExportCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		formatStr    string
		clientName   string
		projectName  string
		currency     string
		markupPct    float64
		includeWaste bool
		outputPath   string
	)

	cmd := &cobra.Command{
		Use:     "export",
		GroupID: groupPro,
		Short:   "Export billable client/team reports (CSV, Markdown, print-ready HTML invoice)",
		Long:    "Generates strictly metadata-only client or team AI spend statements in csv, markdown, or standalone print-ready HTML format.",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := export.ParseFormat(formatStr)
			if err != nil {
				return err
			}

			writeToFile := outputPath != "" && outputPath != "-"
			if writeToFile {
				if err := validateOutputPath(outputPath); err != nil {
					return err
				}
			}

			feat := exportFeatureFor(format, clientName, projectName, markupPct)
			status := license.Load(deps.licenseOpts)
			dec := license.Check(status, feat, deps.requirePro)
			if dec.UpgradeErr != nil {
				return dec.UpgradeErr
			}

			if dec.Notice != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), dec.Notice)
			}

			sum, sessions, err := deps.collect(cmd.Context(), *flags)
			if err != nil {
				return err
			}

			data, err := export.Render(sum, sessions, export.Options{
				Format:        format,
				ClientName:    clientName,
				ProjectName:   projectName,
				Currency:      currency,
				MarkupPercent: markupPct,
				IncludeWaste:  includeWaste,
			})
			if err != nil {
				return err
			}

			if !writeToFile {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}

			if err := writeOutputFileSafe(outputPath, data); err != nil {
				return err
			}

			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "exported %s report (%d bytes) to %s\n", format, len(data), outputPath)
			return nil
		},
	}

	cmd.Flags().StringVar(&formatStr, "format", string(export.FormatCSV), "Output format: csv|markdown|html")
	cmd.Flags().StringVar(&clientName, "client", "", "Client or billing entity name (Pro)")
	cmd.Flags().StringVar(&projectName, "project", "", "Project or engagement label (Pro)")
	cmd.Flags().StringVar(&currency, "currency", "USD", "Currency code for display (default USD)")
	cmd.Flags().Float64Var(&markupPct, "markup", 0, "Optional agency pass-through markup percentage (Pro)")
	cmd.Flags().BoolVar(&includeWaste, "include-waste", false, "Include runaway loop waste estimates and signal tags")
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Write output to file path instead of stdout")

	_ = cmd.RegisterFlagCompletionFunc("format", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{
			"csv\tSpreadsheet-safe CSV line items",
			"markdown\tGitHub-flavored Markdown billing summary",
			"html\tPrint/PDF-ready standalone HTML invoice",
		}, cobra.ShellCompDirectiveNoFileComp
	})

	return cmd
}

func exportFeatureFor(format export.Format, client, project string, markup float64) license.Feature {
	if format == export.FormatHTML {
		return license.FeatureExportHTML
	}

	if strings.TrimSpace(client) != "" || strings.TrimSpace(project) != "" || markup > 0 {
		return license.FeatureExportClient
	}

	return license.FeatureExportBasic
}

func validateOutputPath(outPath string) error {
	if strings.TrimSpace(outPath) == "" {
		return errors.New("output path cannot be empty whitespace")
	}

	for i := range len(outPath) {
		if outPath[i] < 0x20 {
			return errors.New("output path contains invalid control characters")
		}
	}

	cleaned := filepath.Clean(outPath)
	if cleaned == "." || cleaned == ".." || cleaned == string(filepath.Separator) {
		return fmt.Errorf("invalid output path %q", outPath)
	}

	if strings.HasSuffix(outPath, string(filepath.Separator)) || strings.HasSuffix(outPath, "/") {
		return fmt.Errorf("output path %q must name a file, not a directory", outPath)
	}

	if !filepath.IsAbs(cleaned) && !filepath.IsLocal(cleaned) {
		return fmt.Errorf("unsafe output path %q: relative path traverses outside working directory", outPath)
	}

	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return fmt.Errorf("resolving output path: %w", err)
	}

	for _, blocked := range []string{"/etc", "/proc", "/sys", "/dev"} {
		if absPath == blocked || strings.HasPrefix(absPath, blocked+string(filepath.Separator)) {
			return fmt.Errorf("unsafe output path %q: system directory is not writable", outPath)
		}
	}

	if info, err := os.Lstat(absPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("output path %q is a directory", outPath)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink %q", outPath)
		}
	}

	return nil
}

func writeOutputFileSafe(outPath string, data []byte) error {
	if err := validateOutputPath(outPath); err != nil {
		return err
	}

	cleaned := filepath.Clean(outPath)

	var (
		rootDir string
		relName string
	)

	if filepath.IsAbs(cleaned) {
		rootDir = filepath.Dir(cleaned)
		relName = filepath.Base(cleaned)
		if err := os.MkdirAll(rootDir, 0o750); err != nil {
			return fmt.Errorf("creating output directory: %w", err)
		}
	} else {
		rootDir = "."
		relName = cleaned
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("opening output directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	if !filepath.IsAbs(cleaned) {
		if dir := filepath.Dir(relName); dir != "." && dir != "" {
			if err := root.MkdirAll(dir, 0o750); err != nil {
				return fmt.Errorf("creating output directory: %w", err)
			}
		}
	}

	if info, statErr := root.Lstat(relName); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %q", outPath)
	}

	f, err := root.OpenFile(relName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("opening output file: %w", err)
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing output file: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("closing output file: %w", err)
	}

	return nil
}
