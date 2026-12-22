package waste

import (
	"math"
	"testing"

	"github.com/voidvenom/gitspend/internal/model"
)

func TestAnalyzeSessionHeuristicsAndCap(t *testing.T) {
	t.Parallel()

	s := model.Session{
		ID:              "w1",
		CostUSD:         6.00,
		TurnCount:       14,
		ToolErrorCount:  12,
		MaxErrorStreak:  6,
		CompactionCount: 3,
		AbortedCount:    2,
		Tokens: model.TokenUsage{
			Input:     450_000,
			CacheRead: 50_000, // 10% cache hit
			Output:    12_000,
		},
	}

	AnalyzeSession(&s)

	if len(s.WasteSignals) != 4 {
		t.Fatalf("expected all 4 waste signals to trigger, got %d (%+v)", len(s.WasteSignals), s.WasteSignals)
	}

	if s.EstimatedWasteUSD <= 0 || s.EstimatedWasteUSD > s.CostUSD {
		t.Fatalf("expected 0 < waste <= CostUSD ($6.00), got %v", s.EstimatedWasteUSD)
	}

	var sumSignals float64
	for _, sig := range s.WasteSignals {
		sumSignals += sig.EstimatedWasteUSD
	}

	if sumSignals > s.CostUSD+0.01 {
		t.Fatalf("sum of individual signals (%v) exceeded session CostUSD (%v)", sumSignals, s.CostUSD)
	}
}

func TestAnalyzeSessionEdgeCases(t *testing.T) {
	t.Parallel()

	AnalyzeSession(nil) // should not panic

	tests := []struct {
		name         string
		session      model.Session
		wantKinds    []string
		wantMaxWaste float64
		wantZero     bool
	}{
		{
			name:     "empty session",
			session:  model.Session{ID: "empty"},
			wantZero: true,
		},
		{
			name: "clean session",
			session: model.Session{
				ID:             "clean-1",
				CostUSD:        1.20,
				TurnCount:      6,
				LinesAdded:     85,
				LinesRemoved:   12,
				ToolErrorCount: 1,
				MaxErrorStreak: 1,
				Tokens: model.TokenUsage{
					Input:     40_000,
					CacheRead: 360_000,
					Output:    3_500,
				},
			},
			wantZero: true,
		},
		{
			name: "free model error loop has zero waste usd",
			session: model.Session{
				ID:             "free-loop",
				CostUSD:        0,
				TurnCount:      5,
				ToolErrorCount: 4,
				MaxErrorStreak: 4,
				Tokens:         model.TokenUsage{Input: 1000, Output: 500},
			},
			wantKinds:    []string{"error_loop"},
			wantMaxWaste: 0,
		},
		{
			name: "zero diff spin medium",
			session: model.Session{
				ID:        "spin-med",
				CostUSD:   2.00,
				TurnCount: 10,
			},
			wantKinds:    []string{"zero_diff_burn"},
			wantMaxWaste: 2.00,
		},
		{
			name: "negative cost clamped to zero waste",
			session: model.Session{
				ID:             "neg-cost",
				CostUSD:        -5.00,
				TurnCount:      10,
				ToolErrorCount: 9,
				MaxErrorStreak: 5,
				Tokens:         model.TokenUsage{Input: 100},
			},
			wantKinds:    []string{"error_loop"},
			wantMaxWaste: 0,
		},
		{
			name: "nan cost and negative error count stay finite",
			session: model.Session{
				ID:             "nan-cost",
				CostUSD:        math.NaN(),
				ToolErrorCount: -1,
				MaxErrorStreak: 4,
				Tokens:         model.TokenUsage{Input: 100},
			},
			wantKinds:    []string{"error_loop"},
			wantMaxWaste: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sessions := []model.Session{tt.session}
			Analyze(sessions)
			s := sessions[0]

			if tt.wantZero {
				if len(s.WasteSignals) != 0 || s.EstimatedWasteUSD != 0 {
					t.Fatalf("expected clean session with 0 signals, got %+v (waste=%v)", s.WasteSignals, s.EstimatedWasteUSD)
				}

				return
			}

			if len(s.WasteSignals) != len(tt.wantKinds) {
				t.Fatalf("got %d signals (%+v), want %v", len(s.WasteSignals), s.WasteSignals, tt.wantKinds)
			}

			for i, kind := range tt.wantKinds {
				if s.WasteSignals[i].Kind != kind {
					t.Fatalf("signal[%d].Kind = %q, want %q", i, s.WasteSignals[i].Kind, kind)
				}
			}

			if s.EstimatedWasteUSD < 0 || s.EstimatedWasteUSD > tt.wantMaxWaste || math.IsNaN(s.EstimatedWasteUSD) {
				t.Fatalf("EstimatedWasteUSD = %v, want in [0, %v]", s.EstimatedWasteUSD, tt.wantMaxWaste)
			}
		})
	}
}
