// Package model defines normalized domain structures for coding-agent sessions,
// token usage, waste signals, and aggregated cost reports.
package model

import "time"

// AgentType identifies the coding agent that produced a session log.
type AgentType string

// Supported coding agent identifiers.
const (
	AgentClaude   AgentType = "claude"
	AgentCodex    AgentType = "codex"
	AgentOpenCode AgentType = "opencode"
	AgentGemini   AgentType = "gemini"
)

// AllAgents lists all supported coding agent identifiers.
var AllAgents = []AgentType{
	AgentClaude,
	AgentCodex,
	AgentOpenCode,
	AgentGemini,
}

// TokenUsage holds normalized token counters for a session or model.
// Input represents non-cached input tokens.
type TokenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning,omitempty"`
}

// Total returns the total token count across all categories.
func (u TokenUsage) Total() int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite + u.Reasoning
}

// Add accumulates another TokenUsage into u.
func (u *TokenUsage) Add(other TokenUsage) {
	u.Input += other.Input
	u.Output += other.Output
	u.CacheRead += other.CacheRead
	u.CacheWrite += other.CacheWrite
	u.Reasoning += other.Reasoning
}

// CacheHitRatio returns CacheRead / (Input + CacheRead + CacheWrite) in [0, 1].
func (u TokenUsage) CacheHitRatio() float64 {
	if u.CacheRead <= 0 {
		return 0
	}

	denom := max(u.Input, 0) + u.CacheRead + max(u.CacheWrite, 0)
	if denom <= 0 {
		return 0
	}

	ratio := float64(u.CacheRead) / float64(denom)
	if ratio > 1 {
		return 1
	}

	return ratio
}

// ModelBreakdown attributes tokens and spend to a specific model within a session.
type ModelBreakdown struct {
	Model      string     `json:"model"`
	Tokens     TokenUsage `json:"tokens"`
	CostUSD    float64    `json:"cost_usd"`
	CostSource string     `json:"cost_source,omitempty"`
}

// WasteSignal describes a detected inefficiency or runaway loop in a session.
type WasteSignal struct {
	Kind              string  `json:"kind"`
	Severity          string  `json:"severity"` // "high" | "medium" | "low"
	Title             string  `json:"title"`
	Detail            string  `json:"detail"`
	EstimatedWasteUSD float64 `json:"estimated_waste_usd"`
	Tip               string  `json:"tip"`
}

// Session represents a single normalized coding-agent session.
// Only structural metadata, token/cost metrics, and diff/error counters are stored.
type Session struct {
	ID                string           `json:"id"`
	Agent             AgentType        `json:"agent"`
	SourcePath        string           `json:"source_path"`
	CWD               string           `json:"cwd"`
	RepoRoot          string           `json:"repo_root,omitempty"`
	RepoName          string           `json:"repo_name,omitempty"`
	GitBranch         string           `json:"git_branch,omitempty"`
	GitCommit         string           `json:"git_commit,omitempty"`
	StartTime         time.Time        `json:"start_time"`
	EndTime           time.Time        `json:"end_time"`
	DurationMs        int64            `json:"duration_ms"`
	Models            []ModelBreakdown `json:"models,omitempty"`
	PrimaryModel      string           `json:"primary_model,omitempty"`
	Tokens            TokenUsage       `json:"tokens"`
	CostUSD           float64          `json:"cost_usd"`
	CostSource        string           `json:"cost_source"` // "reported" | "estimated" | "free" | "unknown"
	LinesAdded        int              `json:"lines_added"`
	LinesRemoved      int              `json:"lines_removed"`
	FilesChanged      int              `json:"files_changed"`
	Commits           int              `json:"commits"`
	TurnCount         int              `json:"turn_count"`
	ToolErrorCount    int              `json:"tool_error_count"`
	MaxErrorStreak    int              `json:"max_error_streak"`
	CompactionCount   int              `json:"compaction_count"`
	AbortedCount      int              `json:"aborted_count"`
	WasteSignals      []WasteSignal    `json:"waste_signals,omitempty"`
	EstimatedWasteUSD float64          `json:"estimated_waste_usd"`
}

// TotalLinesChanged returns added + removed lines attributed to the session.
func (s Session) TotalLinesChanged() int {
	return s.LinesAdded + s.LinesRemoved
}

// AgentSummary aggregates metrics per coding agent.
type AgentSummary struct {
	Agent             AgentType  `json:"agent"`
	Sessions          int        `json:"sessions"`
	Tokens            TokenUsage `json:"tokens"`
	CostUSD           float64    `json:"cost_usd"`
	EstimatedWasteUSD float64    `json:"estimated_waste_usd"`
	LinesAdded        int        `json:"lines_added"`
	LinesRemoved      int        `json:"lines_removed"`
}

// BranchSummary aggregates metrics for a specific repo + branch combination.
type BranchSummary struct {
	RepoName          string    `json:"repo_name"`
	RepoRoot          string    `json:"repo_root,omitempty"`
	Branch            string    `json:"branch"`
	Sessions          int       `json:"sessions"`
	CostUSD           float64   `json:"cost_usd"`
	EstimatedWasteUSD float64   `json:"estimated_waste_usd"`
	LinesAdded        int       `json:"lines_added"`
	LinesRemoved      int       `json:"lines_removed"`
	Commits           int       `json:"commits"`
	CostPer100LOC     float64   `json:"cost_per_100_loc"`
	TopAgent          AgentType `json:"top_agent"`
	LastActive        time.Time `json:"last_active"`
}

// RepoSummary aggregates metrics for a repository across its branches.
type RepoSummary struct {
	RepoName          string          `json:"repo_name"`
	RepoRoot          string          `json:"repo_root,omitempty"`
	Sessions          int             `json:"sessions"`
	CostUSD           float64         `json:"cost_usd"`
	EstimatedWasteUSD float64         `json:"estimated_waste_usd"`
	LinesAdded        int             `json:"lines_added"`
	LinesRemoved      int             `json:"lines_removed"`
	Commits           int             `json:"commits"`
	CostPer100LOC     float64         `json:"cost_per_100_loc"`
	CacheHitRatio     float64         `json:"cache_hit_ratio"`
	TopAgent          AgentType       `json:"top_agent"`
	Branches          []BranchSummary `json:"branches,omitempty"`
	LastActive        time.Time       `json:"last_active"`
}

// DailyPoint represents daily spend and waste for charts.
type DailyPoint struct {
	Date              string  `json:"date"` // YYYY-MM-DD
	Sessions          int     `json:"sessions"`
	CostUSD           float64 `json:"cost_usd"`
	EstimatedWasteUSD float64 `json:"estimated_waste_usd"`
	LinesChanged      int     `json:"lines_changed"`
}

// PRScope identifies a Git comparison selected at dashboard startup.
type PRScope struct {
	RepoName     string `json:"repo_name"`
	HeadBranch   string `json:"head_branch"`
	BaseBranch   string `json:"base_branch"`
	LinesChanged int    `json:"lines_changed"`
}

// ScanSummary holds the top-level aggregated report across discovered sessions.
type ScanSummary struct {
	PR                *PRScope        `json:"pr,omitempty"`
	GeneratedAt       time.Time       `json:"generated_at"`
	Since             time.Time       `json:"since"`
	Days              int             `json:"days"`
	SessionCount      int             `json:"session_count"`
	TotalCostUSD      float64         `json:"total_cost_usd"`
	EstimatedWasteUSD float64         `json:"estimated_waste_usd"`
	WasteRatio        float64         `json:"waste_ratio"`
	CacheHitRatio     float64         `json:"cache_hit_ratio"`
	TotalTokens       TokenUsage      `json:"total_tokens"`
	TotalLinesAdded   int             `json:"total_lines_added"`
	TotalLinesRemoved int             `json:"total_lines_removed"`
	CostPer100LOC     float64         `json:"cost_per_100_loc"`
	Agents            []AgentSummary  `json:"agents"`
	Repos             []RepoSummary   `json:"repos"`
	Branches          []BranchSummary `json:"branches"`
	Daily             []DailyPoint    `json:"daily"`
	TopWasteSessions  []Session       `json:"top_waste_sessions"`
	UnpricedModels    []string        `json:"unpriced_models,omitempty"`
	Warnings          []string        `json:"warnings,omitempty"`
}

// PRReport summarizes AI spend and diff efficiency for a Git branch / PR.
type PRReport struct {
	RepoName          string           `json:"repo_name"`
	RepoRoot          string           `json:"repo_root"`
	BaseBranch        string           `json:"base_branch"`
	HeadBranch        string           `json:"head_branch"`
	CommitsInPR       int              `json:"commits_in_pr"`
	FilesChanged      int              `json:"files_changed"`
	LinesAdded        int              `json:"lines_added"`
	LinesRemoved      int              `json:"lines_removed"`
	SessionCount      int              `json:"session_count"`
	TotalCostUSD      float64          `json:"total_cost_usd"`
	EstimatedWasteUSD float64          `json:"estimated_waste_usd"`
	CostPer100LOC     float64          `json:"cost_per_100_loc"`
	CostPerCommit     float64          `json:"cost_per_commit"`
	CacheHitRatio     float64          `json:"cache_hit_ratio"`
	Models            []ModelBreakdown `json:"models,omitempty"`
	Sessions          []Session        `json:"sessions,omitempty"`
	WasteSignals      []WasteSignal    `json:"waste_signals,omitempty"`
}
