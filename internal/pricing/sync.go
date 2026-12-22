package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLiteLLMURL is the primary model pricing JSON feed maintained by BerriAI/litellm.
	DefaultLiteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	// DefaultOpenRouterURL is the secondary model pricing API feed used to fill models absent from LiteLLM.
	DefaultOpenRouterURL = "https://openrouter.ai/api/v1/models"

	// SourceLiteLLM identifies pricing entries sourced from the LiteLLM catalog.
	SourceLiteLLM = "litellm"
	// SourceOpenRouter identifies pricing entries sourced from the OpenRouter catalog.
	SourceOpenRouter = "openrouter"

	catalogSchemaVersion   = 1
	maxCatalogSourceBytes  = 30 * 1024 * 1024 // 30 MiB per feed
	defaultSyncHTTPTimeout = 20 * time.Second
)

var (
	// ErrCatalogTooLarge indicates a fetched catalog feed exceeds maxCatalogSourceBytes.
	ErrCatalogTooLarge = errors.New("pricing catalog feed exceeds size limit")
	// ErrInvalidCatalog indicates an unusable or empty catalog payload.
	ErrInvalidCatalog = errors.New("invalid pricing catalog")
)

// Catalog holds a normalized snapshot of verified per-1M token model prices.
type Catalog struct {
	SchemaVersion int                     `json:"schema_version"`
	SyncedAt      string                  `json:"synced_at"`
	Sources       []string                `json:"sources"`
	Models        map[string]CatalogEntry `json:"models"`
}

// CatalogEntry stores USD per 1M token pricing and source provenance for one model.
type CatalogEntry struct {
	InputPer1M      float64 `json:"input_per_1m"`
	OutputPer1M     float64 `json:"output_per_1m"`
	CacheReadPer1M  float64 `json:"cache_read_per_1m,omitempty"`
	CacheWritePer1M float64 `json:"cache_write_per_1m,omitempty"`
	Source          string  `json:"source"`
}

// SyncOptions configures remote catalog URLs and the HTTP client for SyncCatalog.
type SyncOptions struct {
	LiteLLMURL    string
	OpenRouterURL string
	Client        *http.Client
}

type litellmModelEntry struct {
	Mode                        string  `json:"mode"`
	Provider                    string  `json:"litellm_provider"`
	InputCostPerToken           float64 `json:"input_cost_per_token"`
	OutputCostPerToken          float64 `json:"output_cost_per_token"`
	CacheReadInputTokenCost     float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost float64 `json:"cache_creation_input_token_cost"`
}

type openRouterResponse struct {
	Data []openRouterModel `json:"data"`
}

type openRouterModel struct {
	ID      string            `json:"id"`
	Pricing openRouterPricing `json:"pricing"`
}

type openRouterPricing struct {
	Prompt          flexFloat `json:"prompt"`
	Completion      flexFloat `json:"completion"`
	InputCacheRead  flexFloat `json:"input_cache_read"`
	InputCacheWrite flexFloat `json:"input_cache_write"`
}

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = 0
		return nil
	}

	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("unmarshal quoted float: %w", err)
		}

		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}

		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return fmt.Errorf("parse float %q: %w", s, err)
		}

		*f = flexFloat(v)

		return nil
	}

	var v float64
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("unmarshal float: %w", err)
	}

	*f = flexFloat(v)

	return nil
}

// SyncCatalog fetches live model pricing from LiteLLM (primary) and OpenRouter (supplemental)
// and normalizes them into a verified Catalog.
func SyncCatalog(ctx context.Context, opts SyncOptions) (Catalog, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	llURL := strings.TrimSpace(opts.LiteLLMURL)
	if llURL == "" {
		llURL = DefaultLiteLLMURL
	}

	orURL := strings.TrimSpace(opts.OpenRouterURL)
	if orURL == "" {
		orURL = DefaultOpenRouterURL
	}

	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: defaultSyncHTTPTimeout}
	}

	models := make(map[string]CatalogEntry)

	var sources []string

	llBody, err := fetchBoundedJSON(ctx, client, llURL)
	if err != nil {
		return Catalog{}, fmt.Errorf("fetch litellm catalog: %w", err)
	}

	if err := mergeLiteLLMCatalog(llBody, models); err != nil {
		return Catalog{}, fmt.Errorf("parse litellm catalog: %w", err)
	}

	sources = append(sources, llURL)

	orBody, err := fetchBoundedJSON(ctx, client, orURL)
	if err != nil {
		return Catalog{}, fmt.Errorf("fetch openrouter catalog: %w", err)
	}

	if err := mergeOpenRouterCatalog(orBody, models); err != nil {
		return Catalog{}, fmt.Errorf("parse openrouter catalog: %w", err)
	}

	sources = append(sources, orURL)

	if len(models) == 0 {
		return Catalog{}, fmt.Errorf("%w: no valid models collected", ErrInvalidCatalog)
	}

	return Catalog{
		SchemaVersion: catalogSchemaVersion,
		SyncedAt:      time.Now().UTC().Format(time.RFC3339),
		Sources:       sources,
		Models:        models,
	}, nil
}

// SyncAndSave fetches a live Catalog and atomically writes it to outPath
// (defaulting to DefaultCachePath when outPath is empty).
func SyncAndSave(ctx context.Context, outPath string) (Catalog, error) {
	if strings.TrimSpace(outPath) == "" {
		outPath = DefaultCachePath()
		if outPath == "" {
			return Catalog{}, errors.New("cannot resolve user home directory for catalog cache")
		}
	}

	cat, err := SyncCatalog(ctx, SyncOptions{})
	if err != nil {
		return Catalog{}, err
	}

	if err := WriteCatalogAtomic(outPath, cat); err != nil {
		return Catalog{}, fmt.Errorf("write catalog: %w", err)
	}

	return cat, nil
}

// WriteCatalogAtomic writes cat cleanly via temp file, fsync, and atomic rename.
func WriteCatalogAtomic(path string, cat Catalog) error {
	cleanPath := filepath.Clean(path)
	dir := filepath.Dir(cleanPath)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create catalog directory %s: %w", dir, err)
	}

	if info, err := os.Lstat(cleanPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to replace symlink %s", cleanPath)
	}

	data, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal catalog: %w", err)
	}

	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".catalog-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp catalog in %s: %w", dir, err)
	}

	tmpName := tmp.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp catalog: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp catalog: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp catalog: %w", err)
	}

	if err := os.Rename(tmpName, cleanPath); err != nil {
		return fmt.Errorf("rename temp catalog to %s: %w", cleanPath, err)
	}

	cleanup = false

	return nil
}

func fetchBoundedJSON(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("User-Agent", "gitspend/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http get: %w", err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogSourceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if len(data) > maxCatalogSourceBytes {
		return nil, fmt.Errorf("%w (> %d bytes)", ErrCatalogTooLarge, maxCatalogSourceBytes)
	}

	return data, nil
}

var litellmBlockedSubstrings = []string{
	":batch",
	":extended",
	":tee",
	"bedrock/",
	"bedrock_mantle/",
	"vertex_ai/",
	"azure/",
	"sagemaker/",
	"ft:",
	"audio",
	"image",
	"embedding",
	"rerank",
	"tts",
	"whisper",
	"moderation",
}

var litellmDirectVendorPrefixes = []string{
	"anthropic/",
	"openai/",
	"google/",
	"gemini/",
	"deepseek/",
	"xai/",
	"mistral/",
	"qwen/",
	"dashscope/",
	"moonshot/",
	"minimax/",
	"zai/",
	"zhipu/",
}

func mergeLiteLLMCatalog(raw []byte, dst map[string]CatalogEntry) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return fmt.Errorf("unmarshal litellm root map: %w", err)
	}

	keys := make([]string, 0, len(rawMap))
	for k := range rawMap {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	type candidate struct {
		tail     string
		priority int
		fullKey  string
		entry    CatalogEntry
	}

	var candidates []candidate

	for _, k := range keys {
		if k == "sample_spec" {
			continue
		}

		var item litellmModelEntry
		if err := json.Unmarshal(rawMap[k], &item); err != nil {
			continue
		}

		if !isEligibleLiteLLMEntry(k, item) {
			continue
		}

		norm := strings.ToLower(strings.TrimSpace(k))
		entry := CatalogEntry{
			InputPer1M:      roundPer1M(item.InputCostPerToken * 1_000_000),
			OutputPer1M:     roundPer1M(item.OutputCostPerToken * 1_000_000),
			CacheReadPer1M:  roundPer1M(max(0.0, item.CacheReadInputTokenCost) * 1_000_000),
			CacheWritePer1M: roundPer1M(max(0.0, item.CacheCreationInputTokenCost) * 1_000_000),
			Source:          SourceLiteLLM,
		}

		if !strings.Contains(norm, "/") {
			dst[norm] = entry
			continue
		}

		tail := norm[strings.LastIndex(norm, "/")+1:]
		if tail == "" {
			continue
		}

		prio := 2
		for _, vp := range litellmDirectVendorPrefixes {
			if strings.HasPrefix(norm, vp) {
				prio = 1
				break
			}
		}

		candidates = append(candidates, candidate{
			tail:     tail,
			priority: prio,
			fullKey:  norm,
			entry:    entry,
		})
	}

	// Sort slashed candidates deterministically: canonical vendor prefixes before resellers, then key.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}

		return candidates[i].fullKey < candidates[j].fullKey
	})

	for _, c := range candidates {
		if _, exists := dst[c.tail]; exists {
			continue
		}

		dst[c.tail] = c.entry
	}

	return nil
}

func isEligibleLiteLLMEntry(rawKey string, item litellmModelEntry) bool {
	kl := strings.ToLower(strings.TrimSpace(rawKey))
	if kl == "" {
		return false
	}

	for _, bad := range litellmBlockedSubstrings {
		if strings.Contains(kl, bad) {
			return false
		}
	}

	prov := strings.ToLower(strings.TrimSpace(item.Provider))
	if strings.Contains(prov, "bedrock") ||
		strings.Contains(prov, "vertex") ||
		strings.HasPrefix(prov, "azure") ||
		strings.Contains(prov, "sagemaker") {
		return false
	}

	mode := strings.ToLower(strings.TrimSpace(item.Mode))
	switch mode {
	case "", "chat", "responses", "completion":
	default:
		return false
	}

	if item.InputCostPerToken <= 0 || item.OutputCostPerToken <= 0 {
		return false
	}

	if math.IsNaN(item.InputCostPerToken) || math.IsInf(item.InputCostPerToken, 0) ||
		math.IsNaN(item.OutputCostPerToken) || math.IsInf(item.OutputCostPerToken, 0) {
		return false
	}

	return true
}

var openRouterBlockedSuffixes = []string{
	":batch",
	":extended",
	":tee",
	":nitro",
	":floor",
	":online",
	":free",
}

func mergeOpenRouterCatalog(raw []byte, dst map[string]CatalogEntry) error {
	var resp openRouterResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("unmarshal openrouter payload: %w", err)
	}

	sort.Slice(resp.Data, func(i, j int) bool {
		return resp.Data[i].ID < resp.Data[j].ID
	})

	for _, m := range resp.Data {
		kl := strings.ToLower(strings.TrimSpace(m.ID))
		if kl == "" {
			continue
		}

		skip := false

		for _, bad := range openRouterBlockedSuffixes {
			if strings.Contains(kl, bad) {
				skip = true
				break
			}
		}

		if skip {
			continue
		}

		tail := kl
		if idx := strings.LastIndex(kl, "/"); idx >= 0 && idx+1 < len(kl) {
			tail = kl[idx+1:]
		}

		if tail == "" {
			continue
		}

		if _, exists := dst[tail]; exists {
			continue
		}

		inCost := float64(m.Pricing.Prompt)
		outCost := float64(m.Pricing.Completion)

		if inCost <= 0 || outCost <= 0 || math.IsNaN(inCost) || math.IsInf(inCost, 0) || math.IsNaN(outCost) || math.IsInf(outCost, 0) {
			continue
		}

		dst[tail] = CatalogEntry{
			InputPer1M:      roundPer1M(inCost * 1_000_000),
			OutputPer1M:     roundPer1M(outCost * 1_000_000),
			CacheReadPer1M:  roundPer1M(max(0.0, float64(m.Pricing.InputCacheRead)) * 1_000_000),
			CacheWritePer1M: roundPer1M(max(0.0, float64(m.Pricing.InputCacheWrite)) * 1_000_000),
			Source:          SourceOpenRouter,
		}
	}

	return nil
}

func roundPer1M(v float64) float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}

	return math.Round(v*1_000_000) / 1_000_000
}
