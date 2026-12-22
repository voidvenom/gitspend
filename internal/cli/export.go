package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/export"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/report"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

type exportFlags struct {
	formatStr    string
	clientName   string
	projectName  string
	issuer       string
	invoiceID    string
	fromDate     string
	toDate       string
	currency     string
	markupPct    float64
	includeWaste bool
	preview      bool
	outputPath   string
}

func newExportCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var ef exportFlags

	cmd := &cobra.Command{
		Use:     "export",
		GroupID: groupPro,
		Short:   "Export metadata-only client AI spend statements (CSV, Markdown, print-ready HTML; --preview free for HTML)",
		Long: "Generates strictly metadata-only client or team AI spend statements in csv, markdown, or standalone print-ready HTML format (save to PDF via browser print).\n\n" +
			"Final CSV, Markdown, and HTML exports require a Pro license (exits 3 without a license). " +
			"Use --format html --preview to generate a free watermarked HTML preview from your real local metadata.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runExport(cmd, *flags, ef, deps)
		},
	}

	cmd.Flags().StringVar(&ef.formatStr, "format", string(export.FormatCSV), "Output format: csv|markdown|html")
	cmd.Flags().StringVar(&ef.fromDate, "from", "", "Start calendar date inclusive (YYYY-MM-DD, local time; mutually exclusive with --days)")
	cmd.Flags().StringVar(&ef.toDate, "to", "", "End calendar date inclusive (YYYY-MM-DD, local time; mutually exclusive with --days)")
	cmd.Flags().StringVar(&ef.clientName, "client", "", "Client or billing entity name (Pro)")
	cmd.Flags().StringVar(&ef.projectName, "project", "", "Project or engagement label (Pro)")
	cmd.Flags().StringVar(&ef.issuer, "issuer", "", "Issuing studio, agency, or consultant name (Pro)")
	cmd.Flags().StringVar(&ef.invoiceID, "invoice-id", "", "Custom statement or invoice reference ID (Pro)")
	cmd.Flags().StringVar(&ef.currency, "currency", "USD", "Currency display label only; no FX conversion from USD")
	cmd.Flags().Float64Var(&ef.markupPct, "markup", 0, "Optional agency pass-through markup percentage (Pro)")
	cmd.Flags().BoolVar(&ef.includeWaste, "include-waste", false, "Include runaway loop waste estimates and signal tags")
	cmd.Flags().BoolVar(&ef.preview, "preview", false, "Generate watermarked HTML preview without a Pro license (--format html only)")
	cmd.Flags().StringVarP(&ef.outputPath, "output", "o", "", "Write output to file path instead of stdout")

	_ = cmd.RegisterFlagCompletionFunc("format", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{
			"csv\tSpreadsheet-safe CSV statement rows",
			"markdown\tGitHub-flavored Markdown spend statement",
			"html\tPrint-ready standalone HTML spend statement (save to PDF via browser print)",
		}, cobra.ShellCompDirectiveNoFileComp
	})

	return cmd
}

type resolvedExportRequest struct {
	format       export.Format
	dateRange    export.DateRange
	hasDateRange bool
	writeToFile  bool
}

func resolveExportRequest(cmd *cobra.Command, ef exportFlags) (resolvedExportRequest, error) {
	format, err := export.ParseFormat(ef.formatStr)
	if err != nil {
		return resolvedExportRequest{}, err
	}

	if ef.preview && format != export.FormatHTML {
		return resolvedExportRequest{}, fmt.Errorf("%w: --preview is only supported with --format html (CSV and Markdown require a Pro license)", export.ErrInvalidOptions)
	}

	hasDateRange := strings.TrimSpace(ef.fromDate) != "" || strings.TrimSpace(ef.toDate) != ""
	if hasDateRange && cmd.Flags().Changed("days") {
		return resolvedExportRequest{}, errors.New("cannot combine --days with --from or --to (use either --days or an explicit YYYY-MM-DD date range)")
	}

	var dateRange export.DateRange
	if hasDateRange {
		dateRange, err = export.ParseDateRange(ef.fromDate, ef.toDate, nil)
		if err != nil {
			return resolvedExportRequest{}, err
		}
	}

	writeToFile := ef.outputPath != "" && ef.outputPath != "-"
	if writeToFile {
		if err := validateOutputPath(ef.outputPath); err != nil {
			return resolvedExportRequest{}, err
		}
	}

	return resolvedExportRequest{
		format:       format,
		dateRange:    dateRange,
		hasDateRange: hasDateRange,
		writeToFile:  writeToFile,
	}, nil
}

func enforceExportLicense(cmd *cobra.Command, format export.Format, ef exportFlags, deps cliDeps) error {
	if ef.preview {
		return nil
	}

	feat := exportFeatureFor(format, ef.clientName, ef.projectName, ef.issuer, ef.invoiceID, ef.markupPct)
	status := license.LoadWithContext(cmd.Context(), deps.licenseOpts)
	dec := license.Check(status, feat, deps.requirePro)
	if dec.UpgradeErr != nil {
		return &ExitError{
			Code: ExitLicenseRequired,
			Err:  dec.UpgradeErr,
		}
	}

	if dec.Notice != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), dec.Notice)
	}

	return nil
}

func runExport(cmd *cobra.Command, flags commonFlags, ef exportFlags, deps cliDeps) error {
	req, err := resolveExportRequest(cmd, ef)
	if err != nil {
		return err
	}

	if err := enforceExportLicense(cmd, req.format, ef, deps); err != nil {
		return err
	}

	collectFlags := flags
	if req.hasDateRange {
		collectFlags.days = 0
		collectFlags.since = req.dateRange.Start
	}

	sum, sessions, err := deps.collect(cmd.Context(), collectFlags)
	if err != nil {
		return err
	}

	if req.hasDateRange {
		sessions = export.FilterSessionsByDateRange(sessions, req.dateRange)
		genAt := sum.GeneratedAt
		sum = report.BuildSummary(sessions, 0, req.dateRange.Start, sum.Warnings)
		if !genAt.IsZero() {
			sum.GeneratedAt = genAt
		}
	}

	data, err := export.Render(sum, sessions, export.Options{
		Format:        req.format,
		ClientName:    ef.clientName,
		ProjectName:   ef.projectName,
		Issuer:        ef.issuer,
		InvoiceID:     ef.invoiceID,
		DateFrom:      req.dateRange.From,
		DateTo:        req.dateRange.To,
		Currency:      ef.currency,
		MarkupPercent: ef.markupPct,
		IncludeWaste:  ef.includeWaste,
		Preview:       ef.preview,
	})
	if err != nil {
		return err
	}

	if !req.writeToFile {
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}

	if err := writeOutputFileSafe(ef.outputPath, data); err != nil {
		return err
	}

	kind := "report"
	if ef.preview {
		kind = "preview"
	}

	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "exported %s %s (%d bytes) to %s\n", req.format, kind, len(data), sanitize.Terminal(ef.outputPath))
	return nil
}

func exportFeatureFor(format export.Format, client, project, issuer, invoiceID string, markup float64) license.Feature {
	if format == export.FormatHTML {
		return license.FeatureExportHTML
	}

	if strings.TrimSpace(client) != "" ||
		strings.TrimSpace(project) != "" ||
		strings.TrimSpace(issuer) != "" ||
		strings.TrimSpace(invoiceID) != "" ||
		markup > 0 {
		return license.FeatureExportClient
	}

	return license.FeatureExportBasic
}

func validateOutputPath(outPath string) error {
	if strings.TrimSpace(outPath) == "" {
		return errors.New("output path cannot be empty whitespace")
	}

	for i := range len(outPath) {
		if outPath[i] < 0x20 || outPath[i] == 0x7f {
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

	if err := rejectBlockedSystemDir(absPath, outPath); err != nil {
		return err
	}

	if info, err := os.Lstat(absPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("output path %q is a directory", sanitize.Terminal(outPath))
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink %q", sanitize.Terminal(outPath))
		}
	}

	realParent, err := resolveDeepestExistingDir(filepath.Dir(absPath))
	if err != nil {
		return fmt.Errorf("unsafe output path %q: %w", sanitize.Terminal(outPath), err)
	}

	if err := rejectBlockedSystemDir(filepath.Join(realParent, filepath.Base(absPath)), outPath); err != nil {
		return err
	}

	return nil
}

func rejectBlockedSystemDir(candidate, origPath string) error {
	for _, blocked := range []string{"/etc", "/proc", "/sys", "/dev"} {
		if candidate == blocked || strings.HasPrefix(candidate, blocked+string(filepath.Separator)) {
			return fmt.Errorf("unsafe output path %q: system directory is not writable", sanitize.Terminal(origPath))
		}
	}

	return nil
}

func resolveDeepestExistingDir(dir string) (string, error) {
	cur := filepath.Clean(dir)
	var suffix []string

	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", fmt.Errorf("cannot resolve parent symlink: %w", evalErr)
			}

			parts := make([]string, 0, 1+len(suffix))
			parts = append(parts, resolved)
			for _, seg := range slices.Backward(suffix) {
				parts = append(parts, seg)
			}

			return filepath.Join(parts...), nil
		}

		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspecting parent directory: %w", err)
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(dir), nil
		}

		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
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

		realRoot, evalErr := filepath.EvalSymlinks(rootDir)
		if evalErr != nil {
			return fmt.Errorf("resolving output directory: %w", evalErr)
		}

		if err := rejectBlockedSystemDir(filepath.Join(realRoot, relName), outPath); err != nil {
			return err
		}

		rootDir = realRoot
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
		return fmt.Errorf("refusing to overwrite symlink %q", sanitize.Terminal(outPath))
	}

	if err := writeFileAtomicInRoot(root, relName, data); err != nil {
		return err
	}

	return nil
}

func writeFileAtomicInRoot(root *os.Root, relName string, data []byte) error {
	var randBuf [8]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return fmt.Errorf("generating temp file name: %w", err)
	}

	dir := filepath.Dir(relName)
	base := ".gitspend-export-" + hex.EncodeToString(randBuf[:]) + ".tmp"
	tmpRel := base
	if dir != "." && dir != "" {
		tmpRel = filepath.Join(dir, base)
	}

	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating temp output file: %w", err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpRel)
		}
	}()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing output file: %w", err)
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("syncing output file: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("closing output file: %w", err)
	}

	if info, statErr := root.Lstat(relName); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %q", sanitize.Terminal(relName))
	}

	if err := root.Rename(tmpRel, relName); err != nil {
		return fmt.Errorf("replacing output file: %w", err)
	}

	cleanup = false

	return nil
}
