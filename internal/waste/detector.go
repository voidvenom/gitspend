// Package waste detects runaway tool-error loops, zero-diff spins, and cache-miss waste.
package waste

import (
	"fmt"
	"math"
	"strconv"

	"github.com/voidvenom/gitspend/internal/model"
)

const (
	sevMedium = "medium"
	sevHigh   = "high"
)

// Analyze inspects a slice of sessions, attaching WasteSignals and EstimatedWasteUSD to each.
func Analyze(sessions []model.Session) {
	for i := range sessions {
		AnalyzeSession(&sessions[i])
	}
}

// AnalyzeSession runs deterministic runaway-loop and inefficiency heuristics on a single session.
func AnalyzeSession(s *model.Session) {
	if s == nil {
		return
	}

	s.WasteSignals = nil
	s.EstimatedWasteUSD = 0

	in := *s
	if math.IsNaN(in.CostUSD) || math.IsInf(in.CostUSD, 0) {
		in.CostUSD = 0
	}

	if in.CostUSD <= 0 && in.Tokens.Total() == 0 {
		return
	}

	var signals []model.WasteSignal

	if sig, ok := detectErrorLoop(&in); ok {
		signals = append(signals, sig)
	}

	if sig, ok := detectZeroDiffSpin(&in); ok {
		signals = append(signals, sig)
	}

	if sig, ok := detectCacheMissTax(&in); ok {
		signals = append(signals, sig)
	}

	if sig, ok := detectCompactionChurn(&in); ok {
		signals = append(signals, sig)
	}

	if len(signals) == 0 {
		return
	}

	capped, totalWaste := capWasteSignals(signals, in.CostUSD)
	s.WasteSignals = capped
	s.EstimatedWasteUSD = totalWaste
}

func detectErrorLoop(s *model.Session) (model.WasteSignal, bool) {
	if s.MaxErrorStreak < 4 && s.ToolErrorCount < 8 {
		return model.WasteSignal{}, false
	}

	sev := sevMedium
	if s.MaxErrorStreak >= 6 || s.ToolErrorCount >= 15 {
		sev = sevHigh
	}

	turns := max(1, s.TurnCount, s.ToolErrorCount+1)
	ratio := float64(s.ToolErrorCount) / float64(turns)
	ratio = min(0.65, max(0.15, ratio))

	wasteUSD := max(0.0, s.CostUSD) * ratio

	return model.WasteSignal{
		Kind:              "error_loop",
		Severity:          sev,
		Title:             "Tool Error Loop",
		Detail:            fmt.Sprintf("%d tool errors (max streak: %d consecutive failures)", s.ToolErrorCount, s.MaxErrorStreak),
		EstimatedWasteUSD: roundCents(wasteUSD),
		Tip:               "Break out after 3 failed retries, inspect test/build output manually, or provide a tighter repro command.",
	}, true
}

func detectZeroDiffSpin(s *model.Session) (model.WasteSignal, bool) {
	if s.CostUSD < 1.50 || s.TotalLinesChanged() != 0 || s.TurnCount < 8 {
		return model.WasteSignal{}, false
	}

	sev := sevMedium
	if s.CostUSD >= 5.00 {
		sev = sevHigh
	}

	wasteUSD := s.CostUSD * 0.70

	return model.WasteSignal{
		Kind:              "zero_diff_burn",
		Severity:          sev,
		Title:             "High-Cost Zero-Diff Spin",
		Detail:            fmt.Sprintf("$%.2f spent across %d turns with 0 lines added/removed", s.CostUSD, s.TurnCount),
		EstimatedWasteUSD: roundCents(wasteUSD),
		Tip:               "Point the agent directly to target files/symbols or start a fresh session instead of letting it wander without edits.",
	}, true
}

func detectCacheMissTax(s *model.Session) (model.WasteSignal, bool) {
	totalIn := s.Tokens.Input + s.Tokens.CacheRead
	hitRatio := s.Tokens.CacheHitRatio()
	if totalIn < 200_000 || hitRatio >= 0.35 || s.CostUSD < 0.50 {
		return model.WasteSignal{}, false
	}

	sev := sevMedium
	if s.CostUSD >= 3.00 && hitRatio < 0.15 {
		sev = sevHigh
	}

	gap := max(0.10, 0.75-hitRatio)
	wasteUSD := s.CostUSD * math.Min(0.60, gap*0.75)

	return model.WasteSignal{
		Kind:              "low_cache_hit",
		Severity:          sev,
		Title:             "Cache Miss Tax",
		Detail:            fmt.Sprintf("%.1f%% cache hit rate over %s input tokens", hitRatio*100, formatShortInt(totalIn)),
		EstimatedWasteUSD: roundCents(wasteUSD),
		Tip:               "Avoid changing system/tool definitions mid-session or letting sessions sit past prompt-cache TTL before long continuations.",
	}, true
}

func detectCompactionChurn(s *model.Session) (model.WasteSignal, bool) {
	if s.CompactionCount < 2 && s.AbortedCount < 2 {
		return model.WasteSignal{}, false
	}

	sev := sevMedium
	if s.CompactionCount >= 4 || s.AbortedCount >= 4 {
		sev = sevHigh
	}

	ratio := math.Min(0.45, 0.12*float64(s.CompactionCount)+0.10*float64(s.AbortedCount))
	wasteUSD := max(0.0, s.CostUSD) * ratio

	return model.WasteSignal{
		Kind:              "compaction_churn",
		Severity:          sev,
		Title:             "Compaction / Abort Churn",
		Detail:            fmt.Sprintf("%d context compactions, %d aborted turns", s.CompactionCount, s.AbortedCount),
		EstimatedWasteUSD: roundCents(wasteUSD),
		Tip:               "Split large tasks into scoped sub-sessions per milestone instead of pushing a single session past compaction limits.",
	}, true
}

func capWasteSignals(signals []model.WasteSignal, costUSD float64) ([]model.WasteSignal, float64) {
	maxWaste := max(0.0, costUSD)

	var totalWaste float64
	for _, sig := range signals {
		totalWaste += sig.EstimatedWasteUSD
	}

	if totalWaste <= maxWaste {
		return signals, roundCents(totalWaste)
	}

	// Scale individual signal estimates proportionally so they sum cleanly to <= CostUSD.
	if totalWaste > 0 && maxWaste > 0 {
		scale := maxWaste / totalWaste
		for i := range signals {
			signals[i].EstimatedWasteUSD = roundCents(signals[i].EstimatedWasteUSD * scale)
		}
	} else {
		for i := range signals {
			signals[i].EstimatedWasteUSD = 0
		}
	}

	return signals, roundCents(maxWaste)
}

func roundCents(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func formatShortInt(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}
