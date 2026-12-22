package model

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTokenUsageCacheHitRatio(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		usage TokenUsage
		want  float64
	}{
		{
			name:  "zero tokens",
			usage: TokenUsage{},
			want:  0,
		},
		{
			name:  "negative cache read",
			usage: TokenUsage{Input: 100, CacheRead: -10},
			want:  0,
		},
		{
			name:  "negative input clamped",
			usage: TokenUsage{Input: -50, CacheRead: 100, CacheWrite: 0},
			want:  1.0,
		},
		{
			name:  "standard 80 percent hit rate",
			usage: TokenUsage{Input: 100, CacheRead: 800, CacheWrite: 100},
			want:  0.8,
		},
		{
			name:  "all cached",
			usage: TokenUsage{CacheRead: 500},
			want:  1.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.usage.CacheHitRatio()
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("CacheHitRatio() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTokenUsageTotalAndAdd(t *testing.T) {
	t.Parallel()

	var u TokenUsage
	u.Add(TokenUsage{Input: 10, Output: 20, CacheRead: 30, CacheWrite: 40, Reasoning: 50})
	u.Add(TokenUsage{Input: 5, Output: 10})

	if got := u.Total(); got != 165 {
		t.Fatalf("Total() = %d, want 165", got)
	}
}

func TestSessionTotalLinesChangedAndPrivacyInvariant(t *testing.T) {
	t.Parallel()

	s := Session{
		ID:           "s-1",
		Agent:        AgentClaude,
		LinesAdded:   42,
		LinesRemoved: 18,
		StartTime:    time.Unix(1700000000, 0).UTC(),
		EndTime:      time.Unix(1700000060, 0).UTC(),
	}
	if got := s.TotalLinesChanged(); got != 60 {
		t.Fatalf("TotalLinesChanged() = %d, want 60", got)
	}

	// Verify Session struct never stores raw prompt, message, or file body fields.
	forbidden := []string{"prompt", "messages", "content", "body", "sourcecode", "diffbody", "secret"}
	rt := reflect.TypeOf(s)

	for field := range rt.Fields() {
		name := strings.ToLower(field.Name)
		for _, bad := range forbidden {
			if strings.Contains(name, bad) {
				t.Fatalf("Session field %q violates metadata-only privacy invariant", field.Name)
			}
		}
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json.Marshal(Session): %v", err)
	}

	var roundTrip Session
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal(Session): %v", err)
	}

	if roundTrip.ID != s.ID || roundTrip.TotalLinesChanged() != 60 {
		t.Fatalf("unexpected round-trip session: %+v", roundTrip)
	}
}
