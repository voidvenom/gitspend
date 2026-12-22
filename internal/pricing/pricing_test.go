package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voidvenom/gitspend/internal/model"
)

func TestEmbeddedCatalogRealRatesAndZeroGuess(t *testing.T) {
	t.Parallel()

	calc, err := NewFromFile("")
	if err != nil {
		t.Fatalf("NewFromFile(\"\"): %v", err)
	}

	info := calc.CatalogInfo()
	if info.ModelCount < 1000 || info.LoadedFrom != "embedded" {
		t.Fatalf("unexpected embedded CatalogInfo: %+v", info)
	}

	tests := []struct {
		name     string
		model    string
		usage    model.TokenUsage
		wantSrc  string
		wantCost float64
		wantKey  string
	}{
		{
			name:     "claude-opus-5-5 live rate ($4/$20, cr $0.20, cw $5)",
			model:    "claude-opus-5-5",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000, CacheRead: 1_000_000, CacheWrite: 100_000},
			wantSrc:  "estimated",
			wantCost: 4.0 + 2.0 + 0.20 + 0.50,
			wantKey:  "claude-opus-5-5",
		},
		{
			name:     "claude-sonnet-5-5 live rate ($2/$10, cr $0.10)",
			model:    "claude-sonnet-5-5",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000, CacheRead: 2_000_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 1.0 + 0.20,
			wantKey:  "claude-sonnet-5-5",
		},
		{
			name:     "claude-haiku-5-5 live rate ($0.10/$0.50)",
			model:    "claude-haiku-5-5",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 1_000_000},
			wantSrc:  "estimated",
			wantCost: 0.60,
			wantKey:  "claude-haiku-5-5",
		},
		{
			name:     "claude-fable-5-2 live rate ($8/$40)",
			model:    "claude-fable-5-2",
			usage:    model.TokenUsage{Input: 500_000, Output: 250_000},
			wantSrc:  "estimated",
			wantCost: 4.0 + 10.0,
			wantKey:  "claude-fable-5-2",
		},
		{
			name:     "gpt-6-astra live rate ($10/$50)",
			model:    "gpt-6-astra",
			usage:    model.TokenUsage{Input: 100_000, Output: 100_000},
			wantSrc:  "estimated",
			wantCost: 1.0 + 5.0,
			wantKey:  "gpt-6-astra",
		},
		{
			name:     "gpt-6.1-sol live rate ($2/$10)",
			model:    "gpt-6.1-sol",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 500_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 5.0,
			wantKey:  "gpt-6.1-sol",
		},
		{
			name:     "gpt-5.6-sol live rate ($5/$30)",
			model:    "gpt-5.6-sol",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000},
			wantSrc:  "estimated",
			wantCost: 5.0 + 3.0,
			wantKey:  "gpt-5.6-sol",
		},
		{
			name:     "gemini-3.8-flash live rate ($0.75/$3.75)",
			model:    "gemini-3.8-flash",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 1_000_000},
			wantSrc:  "estimated",
			wantCost: 4.50,
			wantKey:  "gemini-3.8-flash",
		},
		{
			name:     "routed provider prefix and [1m] suffix",
			model:    "nararoute/cx/gpt-6-sol[1m]",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000, CacheRead: 1_000_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 1.0 + 0.20,
			wantKey:  "gpt-6-sol",
		},
		{
			name:     "effort suffix stripped after exact miss",
			model:    "custom_abc123/gpt-6.1-sol-xhigh",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 1.0,
			wantKey:  "gpt-6.1-sol",
		},
		{
			name:     "routed dot version claude-sonnet-5.5 resolves to live $2/$10 rate",
			model:    "tokenrouter/claude-web/claude-sonnet-5.5",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 1.0,
			wantKey:  "claude-sonnet-5.5",
		},
		{
			name:     "date suffix stripped when missing exact date key",
			model:    "claude-sonnet-5-5-20260401",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 100_000},
			wantSrc:  "estimated",
			wantCost: 2.0 + 1.0,
			wantKey:  "claude-sonnet-5-5",
		},
		{
			name:     "codex-auto-review has no public catalog entry -> unknown $0 (never guessed)",
			model:    "codex-auto-review",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 500_000},
			wantSrc:  "unknown",
			wantCost: 0,
		},
		{
			name:     "unknown model returns zero",
			model:    "mystery-model-999",
			usage:    model.TokenUsage{Input: 1_000_000, Output: 500_000},
			wantSrc:  "unknown",
			wantCost: 0,
		},
		{
			name:     "empty model returns zero unknown",
			model:    "",
			usage:    model.TokenUsage{Input: 1000},
			wantSrc:  "unknown",
			wantCost: 0,
		},
		{
			name:     "negative tokens clamped to zero",
			model:    "claude-sonnet-5-5",
			usage:    model.TokenUsage{Input: -500_000, Output: -100, CacheRead: -200, CacheWrite: -50},
			wantSrc:  "estimated",
			wantCost: 0,
			wantKey:  "claude-sonnet-5-5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cost, src := calc.Estimate(tt.model, tt.usage)
			if src != tt.wantSrc {
				t.Fatalf("Estimate(%q) src = %q, want %q", tt.model, src, tt.wantSrc)
			}

			if math.Abs(cost-tt.wantCost) > 1e-6 {
				t.Fatalf("Estimate(%q) cost = %v, want %v", tt.model, cost, tt.wantCost)
			}

			if tt.wantKey != "" {
				m, ok := calc.Lookup(tt.model)
				if !ok || m.MatchedKey != tt.wantKey {
					t.Fatalf("Lookup(%q) = (%+v, %v), want MatchedKey=%q", tt.model, m, ok, tt.wantKey)
				}
			}
		})
	}
}

func TestFreeAndLocalModelsReturnZero(t *testing.T) {
	t.Parallel()

	calc, err := NewFromFile("")
	if err != nil {
		t.Fatal(err)
	}

	freeNames := []string{
		"deepseek-v4.1-flash-free",
		"qwen3-coder-uncensored",
		"x-preview-f-free",
		"ollama/llama4",
		"local/qwen3-32b",
		"my-model:free",
		"<synthetic>",
	}

	u := model.TokenUsage{Input: 500_000, Output: 50_000}
	for _, name := range freeNames {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cost, src := calc.Estimate(name, u)
			if src != "free" || cost != 0 {
				t.Fatalf("expected free/$0 for %q, got src=%q cost=%v", name, src, cost)
			}

			if _, ok := calc.LookupRate(name); ok {
				t.Fatalf("expected LookupRate(%q) to return ok=false for free model", name)
			}
		})
	}
}

func TestNilCalculatorIsSafe(t *testing.T) {
	t.Parallel()

	var calc *Calculator

	cost, src := calc.Estimate("claude-sonnet-5-5", model.TokenUsage{Input: 1000})
	if cost != 0 || src != "unknown" {
		t.Fatalf("nil Calculator Estimate = (%v, %q), want (0, unknown)", cost, src)
	}

	cost, src = calc.Estimate("ollama/llama4", model.TokenUsage{Input: 1000})
	if cost != 0 || src != "free" {
		t.Fatalf("nil Calculator Estimate free = (%v, %q), want (0, free)", cost, src)
	}

	if models := calc.ListModels(""); models != nil {
		t.Fatalf("expected nil ListModels on nil Calculator, got %+v", models)
	}
}

func TestNewDefaultPriorityOrder(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	cfgDir := filepath.Join(tmpHome, ".config", "gitspend")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Embedded only -> source litellm, loaded_from embedded
	calc1 := NewDefault()
	if info := calc1.CatalogInfo(); info.LoadedFrom != "embedded" {
		t.Fatalf("expected embedded, got %+v", info)
	}

	// 2. User cache catalog.json overrides embedded
	cacheCat := Catalog{
		SchemaVersion: 1,
		SyncedAt:      "2026-12-11T10:00:00Z",
		Sources:       []string{"https://example.test/ll"},
		Models: map[string]CatalogEntry{
			"claude-sonnet-5-5": {InputPer1M: 9.0, OutputPer1M: 18.0, Source: SourceLiteLLM},
			"cache-only-model":  {InputPer1M: 1.5, OutputPer1M: 3.0, Source: SourceOpenRouter},
		},
	}
	if err := WriteCatalogAtomic(DefaultCachePath(), cacheCat); err != nil {
		t.Fatal(err)
	}

	calc2 := NewDefault()
	if info := calc2.CatalogInfo(); info.LoadedFrom != "cache" || info.ModelCount != 2 {
		t.Fatalf("expected cache with 2 models, got %+v", info)
	}

	m2, ok := calc2.Lookup("claude-sonnet-5-5")
	if !ok || m2.Rate.InputPer1M != 9.0 {
		t.Fatalf("expected cache rate 9.0, got (%+v, %v)", m2, ok)
	}

	// 3. User pricing.json overrides cache + embedded with source="override"
	overrideJSON := `{"claude-sonnet-5-5": {"input_per_1m": 42.0, "output_per_1m": 84.0}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "pricing.json"), []byte(overrideJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	calc3 := NewDefault()

	m3, ok := calc3.Lookup("claude-sonnet-5-5")
	if !ok || m3.Source != SourceOverride || m3.Rate.InputPer1M != 42.0 {
		t.Fatalf("expected override rate 42.0, got (%+v, %v)", m3, ok)
	}

	if listed := calc3.ListModels("cache-only"); len(listed) != 1 || listed[0].ID != "cache-only-model" {
		t.Fatalf("unexpected ListModels result: %+v", listed)
	}
}

func TestSyncCatalogWithHTTPTest(t *testing.T) {
	t.Parallel()

	llPayload := `{
		"sample_spec": {"mode": "chat", "input_cost_per_token": 1.0, "output_cost_per_token": 1.0},
		"claude-sonnet-5-5": {"mode": "chat", "litellm_provider": "anthropic", "input_cost_per_token": 0.000002, "output_cost_per_token": 0.00001, "cache_read_input_token_cost": 0.0000001, "cache_creation_input_token_cost": 0.0000025},
		"kyma/claude-sonnet-5-5": {"mode": "chat", "litellm_provider": "kyma", "input_cost_per_token": 0.000009, "output_cost_per_token": 0.00009},
		"us.anthropic.claude-opus-5-5": {"mode": "chat", "litellm_provider": "bedrock_converse", "input_cost_per_token": 0.0000044, "output_cost_per_token": 0.000022},
		"anthropic/claude-3-7-sonnet": {"mode": "chat", "litellm_provider": "anthropic", "input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015},
		"claude-sonnet-5-5:batch": {"mode": "chat", "input_cost_per_token": 0.000001, "output_cost_per_token": 0.000005},
		"bedrock/anthropic.claude-v2": {"mode": "chat", "input_cost_per_token": 0.000008, "output_cost_per_token": 0.000024},
		"text-embedding-3-large": {"mode": "embedding", "input_cost_per_token": 0.00000013, "output_cost_per_token": 0.00000013},
		"whisper-1": {"mode": "audio_transcription", "input_cost_per_token": 0.000001, "output_cost_per_token": 0.000001}
	}`

	orPayload := `{
		"data": [
			{"id": "anthropic/claude-sonnet-5-5", "pricing": {"prompt": "0.000099", "completion": "0.000199"}},
			{"id": "qwen/qwen3-coder", "pricing": {"prompt": "0.0000003", "completion": "0.0000012", "input_cache_read": "0.00000003"}},
			{"id": "qwen/qwen3-coder:free", "pricing": {"prompt": "0", "completion": "0"}},
			{"id": "openai/gpt-5:nitro", "pricing": {"prompt": "0.000005", "completion": "0.00002"}},
			{"id": "openai/gpt-5:batch", "pricing": {"prompt": "0.000001", "completion": "0.000005"}}
		]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/litellm.json":
			_, _ = w.Write([]byte(llPayload))
		case "/openrouter.json":
			_, _ = w.Write([]byte(orPayload))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cat, err := SyncCatalog(context.Background(), SyncOptions{
		LiteLLMURL:    srv.URL + "/litellm.json",
		OpenRouterURL: srv.URL + "/openrouter.json",
		Client:        srv.Client(),
	})
	if err != nil {
		t.Fatalf("SyncCatalog error: %v", err)
	}

	if cat.SchemaVersion != 1 || len(cat.Sources) != 2 {
		t.Fatalf("unexpected catalog header: %+v", cat)
	}

	// Top-level claude-sonnet-5-5 wins over kyma/ and OpenRouter override.
	s55, ok := cat.Models["claude-sonnet-5-5"]
	if !ok || s55.Source != SourceLiteLLM || s55.InputPer1M != 2.0 || s55.OutputPer1M != 10.0 {
		t.Fatalf("unexpected claude-sonnet-5-5 entry: (%+v, %v)", s55, ok)
	}

	// Canonical slashed LiteLLM entry strips prefix when no slashless entry exists.
	if c37, ok := cat.Models["claude-3-7-sonnet"]; !ok || c37.Source != SourceLiteLLM || c37.InputPer1M != 3.0 {
		t.Fatalf("unexpected claude-3-7-sonnet entry: (%+v, %v)", c37, ok)
	}

	// Missing from LiteLLM -> filled from OpenRouter.
	qwen, ok := cat.Models["qwen3-coder"]
	if !ok || qwen.Source != SourceOpenRouter || qwen.InputPer1M != 0.3 || qwen.OutputPer1M != 1.2 {
		t.Fatalf("unexpected qwen3-coder entry: (%+v, %v)", qwen, ok)
	}

	// Blocked entries must never enter catalog.
	for _, blocked := range []string{"sample_spec", "claude-opus-5-5", "claude-sonnet-5-5:batch", "anthropic.claude-v2", "text-embedding-3-large", "whisper-1", "qwen3-coder:free", "gpt-5:nitro", "gpt-5:batch"} {
		if _, exists := cat.Models[blocked]; exists {
			t.Fatalf("blocked key %q unexpectedly present in catalog", blocked)
		}
	}

	// Atomic write round-trip check.
	outPath := filepath.Join(t.TempDir(), "sub", "catalog.json")
	if err := WriteCatalogAtomic(outPath, cat); err != nil {
		t.Fatalf("WriteCatalogAtomic: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}

	var decoded Catalog
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal written catalog: %v", err)
	}

	if len(decoded.Models) != len(cat.Models) {
		t.Fatalf("written catalog count=%d, want %d", len(decoded.Models), len(cat.Models))
	}
}

func TestNewFromMapAndDefaultRates(t *testing.T) {
	t.Parallel()

	calc := NewFromMap(map[string]Rate{
		"Custom-Model":      {InputPer1M: 4, OutputPer1M: 8},
		"claude-sonnet-5-5": {InputPer1M: 2, OutputPer1M: 10},
		"claude-opus-4.6":   {InputPer1M: 5, OutputPer1M: 25},
		"":                  {InputPer1M: 99, OutputPer1M: 99},
	})

	cost, src := calc.Estimate("custom-model", model.TokenUsage{Input: 500_000, Output: 250_000})
	if src != "estimated" || cost != 4.0 {
		t.Fatalf("NewFromMap Estimate = (%v, %q), want (4.0, estimated)", cost, src)
	}

	// Bidirectional dot <-> dash version swap when exact misses.
	if m, ok := calc.Lookup("claude-sonnet-5.5"); !ok || m.MatchedKey != "claude-sonnet-5-5" {
		t.Fatalf("expected dot->dash swap match claude-sonnet-5-5, got (%+v, %v)", m, ok)
	}

	if m, ok := calc.Lookup("claude-opus-4-6-20260101"); !ok || m.MatchedKey != "claude-opus-4.6" {
		t.Fatalf("expected date+dash->dot swap match claude-opus-4.6, got (%+v, %v)", m, ok)
	}

	// Zero-guess check: prefix must not match unrelated model.
	cost, src = calc.Estimate("custom-model-review", model.TokenUsage{Input: 500_000})
	if src != "unknown" || cost != 0 {
		t.Fatalf("expected unknown/0 for unmapped variant, got (%v, %q)", cost, src)
	}

	def := DefaultRates()
	if len(def) < 1000 {
		t.Fatalf("DefaultRates() returned only %d entries", len(def))
	}
}

func TestPricingOverrideFile(t *testing.T) {
	t.Parallel()

	t.Run("valid override", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, "pricing.json")
		payload := `{"custom-fast-v2": {"input_per_1m": 10.0, "output_per_1m": 20.0, "cache_read_per_1m": 1.0, "cache_write_per_1m": 2.0}}`

		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}

		calc, err := NewFromFile(path)
		if err != nil {
			t.Fatal(err)
		}

		cost, src := calc.Estimate("custom-fast-v2", model.TokenUsage{Input: 500_000, Output: 250_000})
		if src != "estimated" {
			t.Fatalf("expected estimated, got %q", src)
		}

		if cost != 10.0 {
			t.Fatalf("expected 10.0, got %v", cost)
		}
	})

	t.Run("rejects oversized override file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, "huge.json")
		huge := `{"x":` + strings.Repeat(" ", maxOverrideFileBytes+16) + `{}}`

		if err := os.WriteFile(path, []byte(huge), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := NewFromFile(path)
		if !errors.Is(err, ErrOverrideTooLarge) {
			t.Fatalf("expected ErrOverrideTooLarge, got %v", err)
		}
	})

	t.Run("rejects negative rate", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, "neg.json")
		payload := `{"bad-model": {"input_per_1m": -1.0, "output_per_1m": 5.0}}`

		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := NewFromFile(path)
		if !errors.Is(err, ErrInvalidRate) {
			t.Fatalf("expected ErrInvalidRate, got %v", err)
		}
	})

	t.Run("rejects malformed json", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, "bad.json")

		if err := os.WriteFile(path, []byte("{not valid json"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := NewFromFile(path); err == nil {
			t.Fatal("expected parse error for malformed JSON")
		}
	})

	t.Run("missing file returns wrapped os error", func(t *testing.T) {
		t.Parallel()

		_, err := NewFromFile(filepath.Join(t.TempDir(), "does-not-exist.json"))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist, got %v", err)
		}
	})

	t.Run("rejects symlink override file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.json")
		if err := os.WriteFile(realFile, []byte(`{"m":{"input_per_1m":1,"output_per_1m":2}}`), 0o600); err != nil {
			t.Fatal(err)
		}

		link := filepath.Join(dir, "pricing.json")
		if err := os.Symlink(realFile, link); err != nil {
			t.Fatal(err)
		}

		if _, err := NewFromFile(link); err == nil {
			t.Fatal("expected NewFromFile to reject symlink")
		}
	})
}
