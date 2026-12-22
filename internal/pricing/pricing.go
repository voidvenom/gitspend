// Package pricing estimates USD costs from verified model pricing catalogs and user overrides.
package pricing

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/voidvenom/gitspend/internal/model"
)

//go:embed catalog.json
var embeddedCatalogJSON []byte

const (
	// SourceFree identifies zero-cost local or free-tier models.
	SourceFree = "free"
	// SourceOverride identifies rates loaded from a user pricing override file.
	SourceOverride = "override"
	// SourceCustom identifies rates supplied programmatically via NewFromMap.
	SourceCustom = "custom"

	maxOverrideFileBytes = 1 << 20  // 1 MiB
	maxCatalogFileBytes  = 32 << 20 // 32 MiB
)

var (
	// ErrOverrideTooLarge indicates a pricing override file exceeds maxOverrideFileBytes.
	ErrOverrideTooLarge = errors.New("pricing override file exceeds maximum size")
	// ErrInvalidRate indicates a pricing override contains a negative token rate.
	ErrInvalidRate = errors.New("pricing rate cannot be negative")
)

// Rate defines USD cost per 1 million tokens for each token bucket.
type Rate struct {
	InputPer1M      float64 `json:"input_per_1m"`
	OutputPer1M     float64 `json:"output_per_1m"`
	CacheReadPer1M  float64 `json:"cache_read_per_1m"`
	CacheWritePer1M float64 `json:"cache_write_per_1m"`
}

func (e CatalogEntry) rate() Rate {
	return Rate{
		InputPer1M:      e.InputPer1M,
		OutputPer1M:     e.OutputPer1M,
		CacheReadPer1M:  e.CacheReadPer1M,
		CacheWritePer1M: e.CacheWritePer1M,
	}
}

// MatchResult describes how a model identifier resolved against pricing catalogs.
type MatchResult struct {
	MatchedKey string `json:"matched_key"`
	Rate       Rate   `json:"rate"`
	Source     string `json:"source"`
}

// CatalogMetadata summarizes the loaded pricing catalog provenance and counts.
type CatalogMetadata struct {
	SchemaVersion int      `json:"schema_version"`
	SyncedAt      string   `json:"synced_at"`
	Sources       []string `json:"sources"`
	ModelCount    int      `json:"model_count"`
	OverrideCount int      `json:"override_count,omitempty"`
	LoadedFrom    string   `json:"loaded_from"` // "embedded" | "cache" | "custom"
	CachePath     string   `json:"cache_path,omitempty"`
}

// CatalogModel represents a single catalog entry returned by ListModels.
type CatalogModel struct {
	ID     string `json:"id"`
	Rate   Rate   `json:"rate"`
	Source string `json:"source"`
}

// Calculator estimates USD costs from model identifiers and token counts.
type Calculator struct {
	entries map[string]CatalogEntry
	meta    CatalogMetadata
}

// DefaultCachePath returns the default user-level synced catalog path (~/.config/gitspend/catalog.json).
func DefaultCachePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}

	return filepath.Join(home, ".config", "gitspend", "catalog.json")
}

func defaultOverridePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}

	return filepath.Join(home, ".config", "gitspend", "pricing.json")
}

// DefaultRates returns a copy of the embedded verified model rate table (USD per 1M tokens).
func DefaultRates() map[string]Rate {
	cat, err := loadEmbeddedCatalog()
	if err != nil {
		return map[string]Rate{}
	}

	out := make(map[string]Rate, len(cat.Models))
	for k, e := range cat.Models {
		out[k] = e.rate()
	}

	return out
}

// NewDefault creates a Calculator loaded in priority order:
// 1. ~/.config/gitspend/pricing.json (source = "override")
// 2. ~/.config/gitspend/catalog.json if present and valid
// 3. Embedded catalog.json.
func NewDefault() *Calculator {
	entries := make(map[string]CatalogEntry)
	cachePath := DefaultCachePath()
	meta := CatalogMetadata{
		SchemaVersion: catalogSchemaVersion,
		LoadedFrom:    "embedded",
		CachePath:     cachePath,
	}

	if emb, err := loadEmbeddedCatalog(); err == nil {
		for k, e := range emb.Models {
			norm := strings.ToLower(strings.TrimSpace(k))
			if norm != "" {
				entries[norm] = e
			}
		}

		meta.SchemaVersion = emb.SchemaVersion
		meta.SyncedAt = emb.SyncedAt
		meta.Sources = append([]string(nil), emb.Sources...)
	}

	if cachePath != "" {
		if cached, err := loadCatalogFile(cachePath); err == nil && len(cached.Models) > 0 {
			entries = make(map[string]CatalogEntry, len(cached.Models))
			for k, e := range cached.Models {
				norm := strings.ToLower(strings.TrimSpace(k))
				if norm != "" {
					entries[norm] = e
				}
			}

			meta.SchemaVersion = cached.SchemaVersion
			meta.SyncedAt = cached.SyncedAt
			meta.Sources = append([]string(nil), cached.Sources...)
			meta.LoadedFrom = "cache"
		}
	}

	if overridePath := defaultOverridePath(); overridePath != "" {
		overrides := make(map[string]Rate)
		if err := loadOverrides(overridePath, overrides); err == nil {
			meta.OverrideCount = applyOverrideRates(entries, overrides)
		}
	}

	meta.ModelCount = len(entries)

	return &Calculator{
		entries: entries,
		meta:    meta,
	}
}

// NewFromFile creates a Calculator using the embedded catalog merged with an explicit JSON override file.
func NewFromFile(path string) (*Calculator, error) {
	entries := make(map[string]CatalogEntry)
	meta := CatalogMetadata{
		SchemaVersion: catalogSchemaVersion,
		LoadedFrom:    "embedded",
		CachePath:     DefaultCachePath(),
	}

	if emb, err := loadEmbeddedCatalog(); err == nil {
		for k, e := range emb.Models {
			norm := strings.ToLower(strings.TrimSpace(k))
			if norm != "" {
				entries[norm] = e
			}
		}

		meta.SchemaVersion = emb.SchemaVersion
		meta.SyncedAt = emb.SyncedAt
		meta.Sources = append([]string(nil), emb.Sources...)
	}

	if path != "" {
		overrides := make(map[string]Rate)
		if err := loadOverrides(path, overrides); err != nil {
			return nil, fmt.Errorf("load pricing overrides: %w", err)
		}

		meta.OverrideCount = applyOverrideRates(entries, overrides)
	}

	meta.ModelCount = len(entries)

	return &Calculator{
		entries: entries,
		meta:    meta,
	}, nil
}

// NewFromMap builds a Calculator from a model->Rate map.
func NewFromMap(rates map[string]Rate) *Calculator {
	entries := make(map[string]CatalogEntry, len(rates))
	for key, rate := range rates {
		norm := strings.ToLower(strings.TrimSpace(key))
		if norm == "" {
			continue
		}

		entries[norm] = CatalogEntry{
			InputPer1M:      rate.InputPer1M,
			OutputPer1M:     rate.OutputPer1M,
			CacheReadPer1M:  rate.CacheReadPer1M,
			CacheWritePer1M: rate.CacheWritePer1M,
			Source:          SourceCustom,
		}
	}

	return &Calculator{
		entries: entries,
		meta: CatalogMetadata{
			SchemaVersion: catalogSchemaVersion,
			ModelCount:    len(entries),
			LoadedFrom:    SourceCustom,
		},
	}
}

func applyOverrideRates(dst map[string]CatalogEntry, overrides map[string]Rate) int {
	applied := 0
	for k, v := range overrides {
		norm := strings.ToLower(strings.TrimSpace(k))
		if norm == "" {
			continue
		}

		dst[norm] = CatalogEntry{
			InputPer1M:      v.InputPer1M,
			OutputPer1M:     v.OutputPer1M,
			CacheReadPer1M:  v.CacheReadPer1M,
			CacheWritePer1M: v.CacheWritePer1M,
			Source:          SourceOverride,
		}
		applied++
	}

	return applied
}

func loadEmbeddedCatalog() (Catalog, error) {
	var cat Catalog
	if err := json.Unmarshal(embeddedCatalogJSON, &cat); err != nil {
		return Catalog{}, fmt.Errorf("parse embedded catalog: %w", err)
	}

	return cat, nil
}

func loadCatalogFile(path string) (Catalog, error) {
	data, err := readBoundedFile(path, maxCatalogFileBytes, ErrCatalogTooLarge)
	if err != nil {
		return Catalog{}, err
	}

	var cat Catalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return Catalog{}, fmt.Errorf("parse catalog %s: %w", filepath.Clean(path), err)
	}

	for k, e := range cat.Models {
		if !isValidRate(e.rate()) {
			delete(cat.Models, k)
		}
	}

	return cat, nil
}

func isValidRate(r Rate) bool {
	return isFiniteNonNeg(r.InputPer1M) &&
		isFiniteNonNeg(r.OutputPer1M) &&
		isFiniteNonNeg(r.CacheReadPer1M) &&
		isFiniteNonNeg(r.CacheWritePer1M)
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func clampRate(v float64) float64 {
	if !isFiniteNonNeg(v) {
		return 0
	}

	return v
}

func loadOverrides(path string, dst map[string]Rate) error {
	cleanPath := filepath.Clean(path)

	data, err := readBoundedFile(cleanPath, maxOverrideFileBytes, ErrOverrideTooLarge)
	if err != nil {
		return err
	}

	var custom map[string]Rate
	if err := json.Unmarshal(data, &custom); err != nil {
		return fmt.Errorf("parse %s: %w", cleanPath, err)
	}

	for k, v := range custom {
		norm := strings.ToLower(strings.TrimSpace(k))
		if norm == "" {
			continue
		}

		if !isValidRate(v) {
			return fmt.Errorf("model %q: %w", norm, ErrInvalidRate)
		}

		dst[norm] = v
	}

	return nil
}

func readBoundedFile(path string, maxBytes int64, tooLargeErr error) ([]byte, error) {
	cleanPath := filepath.Clean(path)

	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", cleanPath, err)
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to open symlink %s", cleanPath)
	}

	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", cleanPath)
	}

	if linfo.Size() > maxBytes {
		return nil, fmt.Errorf("%s (%d bytes > %d): %w", cleanPath, linfo.Size(), maxBytes, tooLargeErr)
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", cleanPath, err)
	}

	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", cleanPath, err)
	}

	if !info.Mode().IsRegular() || !os.SameFile(linfo, info) {
		return nil, fmt.Errorf("%s changed or is not a regular file", cleanPath)
	}

	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%s (%d bytes > %d): %w", cleanPath, info.Size(), maxBytes, tooLargeErr)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", cleanPath, err)
	}

	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s (> %d bytes): %w", cleanPath, maxBytes, tooLargeErr)
	}

	return data, nil
}

// CatalogInfo returns metadata describing the active pricing catalog in c.
func (c *Calculator) CatalogInfo() CatalogMetadata {
	if c == nil {
		return CatalogMetadata{CachePath: DefaultCachePath()}
	}

	meta := c.meta
	meta.Sources = append([]string(nil), c.meta.Sources...)

	return meta
}

// ListModels returns sorted catalog entries optionally filtered by case-insensitive substring query.
func (c *Calculator) ListModels(query string) []CatalogModel {
	if c == nil || len(c.entries) == 0 {
		return nil
	}

	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]CatalogModel, 0, len(c.entries))

	for id, e := range c.entries {
		if q != "" && !strings.Contains(id, q) {
			continue
		}

		out = append(out, CatalogModel{
			ID:     id,
			Rate:   e.rate(),
			Source: e.Source,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})

	return out
}

// IsFreeModel reports whether the model identifier represents a local or zero-cost model.
func IsFreeModel(modelName string) bool {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if s == "" {
		return false
	}

	freeMarkers := []string{
		"-free",
		":free",
		"(free)",
		"ollama",
		"uncensored",
		"local/",
		"<synthetic>",
	}
	for _, m := range freeMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}

	return false
}

// NormalizeModel strips provider routing prefixes and bracket suffixes (e.g. "[1m]").
func NormalizeModel(modelName string) string {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}

	if idx := strings.Index(s, "["); idx >= 0 {
		s = s[:idx]
	}

	return strings.TrimSpace(s)
}

var (
	effortSuffixes = []string{"-xhigh", "-high", "-medium", "-low", "-minimal", "-thinking"}
	digitDashDigit = regexp.MustCompile(`(\d)-(\d)`)
	digitDotDigit  = regexp.MustCompile(`(\d)\.(\d)`)
	trailingDateRe = regexp.MustCompile(`-\d{8}$`)
)

// Lookup resolves a model identifier using strict priority order with zero broad prefix guessing:
// 1. Free/local model markers -> source "free"
// 2. Exact lowercase raw key, then normalized tail (without provider prefix / "[1m]")
// 3. Effort/variant suffix stripping (-xhigh, -high, -medium, -low, -minimal, -thinking)
// 4. Dot/dash version swaps (e.g. 5.5 <-> 5-5) and trailing -YYYYMMDD stripping.
func (c *Calculator) Lookup(modelName string) (MatchResult, bool) {
	if IsFreeModel(modelName) {
		return MatchResult{
			MatchedKey: strings.ToLower(strings.TrimSpace(modelName)),
			Source:     SourceFree,
		}, true
	}

	if c == nil || len(c.entries) == 0 {
		return MatchResult{}, false
	}

	raw := strings.ToLower(strings.TrimSpace(modelName))
	if raw == "" {
		return MatchResult{}, false
	}

	if e, ok := c.entries[raw]; ok {
		return MatchResult{MatchedKey: raw, Rate: e.rate(), Source: e.Source}, true
	}

	tail := NormalizeModel(raw)
	if tail == "" {
		return MatchResult{}, false
	}

	if e, ok := c.entries[tail]; ok {
		return MatchResult{MatchedKey: tail, Rate: e.rate(), Source: e.Source}, true
	}

	stripped := stripEffortSuffixes(tail)
	if stripped != tail {
		if e, ok := c.entries[stripped]; ok {
			return MatchResult{MatchedKey: stripped, Rate: e.rate(), Source: e.Source}, true
		}
	}

	for _, base := range uniqueStrings(tail, stripped) {
		for _, cand := range versionAndDateCandidates(base) {
			if e, ok := c.entries[cand]; ok {
				return MatchResult{MatchedKey: cand, Rate: e.rate(), Source: e.Source}, true
			}
		}
	}

	return MatchResult{}, false
}

func stripEffortSuffixes(s string) string {
	cur := s
	for range 3 {
		changed := false
		for _, suf := range effortSuffixes {
			if strings.HasSuffix(cur, suf) && len(cur) > len(suf) {
				cur = strings.TrimSuffix(cur, suf)
				changed = true
				break
			}
		}

		if !changed {
			break
		}
	}

	return cur
}

func versionAndDateCandidates(base string) []string {
	var candidates []string

	noDate := trailingDateRe.ReplaceAllString(base, "")
	if noDate != base && noDate != "" {
		candidates = append(candidates, noDate)
	}

	for _, form := range uniqueStrings(base, noDate) {
		if form == "" {
			continue
		}

		dashed := digitDotDigit.ReplaceAllString(form, "${1}-${2}")
		if dashed != form {
			candidates = append(candidates, dashed)
		}

		dotted := digitDashDigit.ReplaceAllString(form, "${1}.${2}")
		if dotted != form {
			candidates = append(candidates, dotted)
		}
	}

	return candidates
}

func uniqueStrings(vals ...string) []string {
	out := make([]string, 0, len(vals))
	seen := make(map[string]bool, len(vals))

	for _, v := range vals {
		if v == "" || seen[v] {
			continue
		}

		seen[v] = true
		out = append(out, v)
	}

	return out
}

// LookupRate finds the matching pricing rate for a model identifier.
func (c *Calculator) LookupRate(modelName string) (Rate, bool) {
	m, ok := c.Lookup(modelName)
	if !ok || m.Source == SourceFree {
		return Rate{}, false
	}

	return m.Rate, true
}

// Estimate computes estimated USD cost and returns (costUSD, source) where source is
// "free", "estimated", or "unknown".
func (c *Calculator) Estimate(modelName string, u model.TokenUsage) (float64, string) {
	m, ok := c.Lookup(modelName)
	if !ok {
		return 0, "unknown"
	}

	if m.Source == SourceFree {
		return 0, SourceFree
	}

	inTokens := clampNonNegative(u.Input)
	outTokens := clampNonNegative(u.Output)
	cacheRead := clampNonNegative(u.CacheRead)
	cacheWrite := clampNonNegative(u.CacheWrite)

	cost := (float64(inTokens)*clampRate(m.Rate.InputPer1M) +
		float64(outTokens)*clampRate(m.Rate.OutputPer1M) +
		float64(cacheRead)*clampRate(m.Rate.CacheReadPer1M) +
		float64(cacheWrite)*clampRate(m.Rate.CacheWritePer1M)) / 1_000_000.0
	if !isFiniteNonNeg(cost) {
		return 0, "estimated"
	}

	return cost, "estimated"
}

func clampNonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}

	return v
}
