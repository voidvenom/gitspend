package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/pricing"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	defaultPricingListLimit = 50
	sourceUnknown           = "unknown"
)

type pricingSyncOutput struct {
	OutPath       string   `json:"out_path"`
	SchemaVersion int      `json:"schema_version"`
	SyncedAt      string   `json:"synced_at"`
	Sources       []string `json:"sources"`
	ModelCount    int      `json:"model_count"`
}

type pricingShowOutput struct {
	Query      string       `json:"query"`
	Found      bool         `json:"found"`
	MatchedKey string       `json:"matched_key,omitempty"`
	Source     string       `json:"source"`
	Rate       pricing.Rate `json:"rate"`
}

type pricingListOutput struct {
	Metadata      pricing.CatalogMetadata `json:"metadata"`
	TotalMatching int                     `json:"total_matching"`
	Returned      int                     `json:"returned"`
	Models        []pricing.CatalogModel  `json:"models"`
}

func newPricingCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "pricing",
		GroupID: groupUtility,
		Short:   "Inspect or sync verified model pricing catalogs (LiteLLM + OpenRouter)",
		Long:    "Inspect rates in the embedded/cached pricing catalog, look up individual model pricing resolution, or sync fresh rates from LiteLLM and OpenRouter.",
	}

	cmd.AddCommand(
		newPricingSyncCmd(flags, deps),
		newPricingShowCmd(flags, deps),
		newPricingListCmd(flags, deps),
	)

	return cmd
}

func newPricingSyncCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var outPath string

	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Download fresh model prices from LiteLLM and OpenRouter",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target := strings.TrimSpace(outPath)
			if target != "" {
				if err := validatePricingOutPath(target); err != nil {
					return err
				}
			}

			cat, err := deps.syncPricing(cmd.Context(), target)
			if err != nil {
				return err
			}

			if target == "" {
				target = pricing.DefaultCachePath()
			}

			res := pricingSyncOutput{
				OutPath:       target,
				SchemaVersion: cat.SchemaVersion,
				SyncedAt:      cat.SyncedAt,
				Sources:       append([]string(nil), cat.Sources...),
				ModelCount:    len(cat.Models),
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}

			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"Synced %d models to %s\nSynced At: %s\nSources:   %s\n",
				res.ModelCount, sanitize.Terminal(res.OutPath), sanitize.Terminal(res.SyncedAt), strings.Join(res.Sources, ", "))
			return err
		},
	}

	cmd.Flags().StringVar(&outPath, "out", "", "Destination catalog JSON path (defaults to ~/.config/gitspend/catalog.json)")
	return cmd
}

func newPricingShowCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "show <model>",
		Short: "Resolve and display verified per-1M token rates for a model identifier",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			query := strings.TrimSpace(args[0])
			if query == "" {
				return errors.New("model name cannot be empty")
			}

			calc := deps.newPricingCalc()
			match, ok := calc.Lookup(query)

			out := pricingShowOutput{
				Query:      query,
				Found:      ok,
				MatchedKey: match.MatchedKey,
				Source:     match.Source,
				Rate:       match.Rate,
			}
			if !ok {
				out.Source = sourceUnknown
				out.MatchedKey = ""
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), out)
			}

			matchedLabel := out.MatchedKey
			if matchedLabel == "" {
				matchedLabel = "(none)"
			}

			_, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Model Query:  %s\nMatched Key:  %s\nSource:       %s\nInput / 1M:   %s\nOutput / 1M:  %s\nCache Read:   %s\nCache Write:  %s\n",
				sanitize.Terminal(out.Query),
				sanitize.Terminal(matchedLabel),
				sanitize.Terminal(out.Source),
				formatRateUSD(out.Rate.InputPer1M),
				formatRateUSD(out.Rate.OutputPer1M),
				formatRateUSD(out.Rate.CacheReadPer1M),
				formatRateUSD(out.Rate.CacheWritePer1M),
			)
			return err
		},
	}
}

func newPricingListCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		query string
		limit int
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List catalog metadata and matching verified model rates",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 0 {
				return fmt.Errorf("invalid --limit %d: must be >= 0", limit)
			}

			calc := deps.newPricingCalc()
			info := calc.CatalogInfo()
			all := calc.ListModels(query)
			totalMatching := len(all)

			shown := all
			if limit > 0 && len(shown) > limit {
				shown = shown[:limit]
			}

			if flags.asJSON {
				return printJSON(cmd.OutOrStdout(), pricingListOutput{
					Metadata:      info,
					TotalMatching: totalMatching,
					Returned:      len(shown),
					Models:        shown,
				})
			}

			return writePricingListText(cmd, info, shown, totalMatching, query)
		},
	}

	cmd.Flags().StringVar(&query, "query", "", "Filter model IDs by case-insensitive substring")
	cmd.Flags().IntVar(&limit, "limit", defaultPricingListLimit, "Maximum models to display (0 = all matching)")

	return cmd
}

func writePricingListText(cmd *cobra.Command, info pricing.CatalogMetadata, shown []pricing.CatalogModel, totalMatching int, query string) error {
	var b strings.Builder

	fmt.Fprintf(&b, "gitspend Pricing Catalog (%s)\n", sanitize.Terminal(info.LoadedFrom))
	b.WriteString("====================================\n")
	fmt.Fprintf(&b, "Synced At:  %s\n", sanitize.Terminal(fallbackValue(info.SyncedAt, "unknown")))
	fmt.Fprintf(&b, "Models:     %d (overrides: %d)\n", info.ModelCount, info.OverrideCount)
	if len(info.Sources) > 0 {
		sources := make([]string, 0, len(info.Sources))
		for _, src := range info.Sources {
			sources = append(sources, sanitize.Terminal(src))
		}
		fmt.Fprintf(&b, "Sources:    %s\n", strings.Join(sources, ", "))
	}

	if info.CachePath != "" {
		fmt.Fprintf(&b, "Cache Path: %s\n", sanitize.Terminal(info.CachePath))
	}

	if strings.TrimSpace(query) != "" {
		fmt.Fprintf(&b, "Filter:     %q (%d matching)\n", sanitize.Terminal(query), totalMatching)
	}

	b.WriteString("\n")
	if len(shown) == 0 {
		b.WriteString("No matching models found.\n")
		_, err := fmt.Fprint(cmd.OutOrStdout(), b.String())
		return err
	}

	fmt.Fprintf(&b, "%-42s %-11s %11s %11s %11s %11s\n",
		"MODEL", "SOURCE", "INPUT/1M", "OUTPUT/1M", "CACHE_RD", "CACHE_WR")
	for _, m := range shown {
		fmt.Fprintf(&b, "%-42s %-11s %11s %11s %11s %11s\n",
			truncateMiddle(m.ID, 42),
			sanitize.Terminal(m.Source),
			formatRateUSD(m.Rate.InputPer1M),
			formatRateUSD(m.Rate.OutputPer1M),
			formatRateUSD(m.Rate.CacheReadPer1M),
			formatRateUSD(m.Rate.CacheWritePer1M),
		)
	}

	if len(shown) < totalMatching {
		fmt.Fprintf(&b, "\nShowing %d of %d matching models (use --limit 0 to show all).\n", len(shown), totalMatching)
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), b.String())
	return err
}

func validatePricingOutPath(outPath string) error {
	if err := validateOutputPath(outPath); err != nil {
		return err
	}

	cleaned := filepath.Clean(outPath)
	if filepath.IsAbs(cleaned) {
		return nil
	}

	// Verify relative path components inside cwd do not traverse via symlinks without creating dirs yet.
	root, err := os.OpenRoot(".")
	if err != nil {
		return fmt.Errorf("opening working directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	parts := strings.Split(cleaned, string(filepath.Separator))
	prefix := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}

		if prefix == "" {
			prefix = part
		} else {
			prefix = filepath.Join(prefix, part)
		}

		info, statErr := root.Lstat(prefix)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				break
			}

			return fmt.Errorf("unsafe relative output path %q: %w", outPath, statErr)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink %q", outPath)
		}
	}

	return nil
}

func formatRateUSD(v float64) string {
	if v <= 0 {
		return "$0.00"
	}

	if v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}

	return fmt.Sprintf("$%.2f", v)
}

func fallbackValue(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}

	return v
}

func truncateMiddle(s string, maxLen int) string {
	s = sanitize.Terminal(s)
	r := []rune(s)
	if len(r) <= maxLen || maxLen <= 3 {
		return s
	}

	return string(r[:maxLen-1]) + "…"
}
