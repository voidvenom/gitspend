package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	maxSettingsBytes = 4 * 1024 * 1024 // 4 MiB bounded settings.json read
	defaultFileMode  = os.FileMode(0o600)
)

// InstallOptions configures installing or updating the Claude Code PreToolUse hook.
type InstallOptions struct {
	Agent        string
	SettingsPath string
	BinaryPath   string
	TimeoutSec   int
	Policy       Policy
}

// InstallResult describes the installed Claude Code hook policy and exact intervention behavior.
type InstallResult struct {
	Agent                string `json:"agent"`
	SettingsPath         string `json:"settings_path"`
	Event                string `json:"event"`
	Matcher              string `json:"matcher"`
	Command              string `json:"command"`
	TimeoutSec           int    `json:"timeout_sec"`
	UpdatedExisting      bool   `json:"updated_existing"`
	DuplicatesCollapsed  int    `json:"duplicates_collapsed,omitempty"`
	Policy               Policy `json:"policy"`
	InterventionBehavior string `json:"intervention_behavior"`
}

// StatusOptions configures inspecting Claude Code hook installation status.
type StatusOptions struct {
	Agent        string
	SettingsPath string
}

// StatusResult reports the current Claude Code hook state without requiring a Pro license.
type StatusResult struct {
	Agent                string   `json:"agent"`
	Installed            bool     `json:"installed"`
	SettingsExists       bool     `json:"settings_exists"`
	SettingsPath         string   `json:"settings_path"`
	Events               []string `json:"events,omitempty"`
	EntryCount           int      `json:"entry_count"`
	Command              string   `json:"command,omitempty"`
	TimeoutSec           int      `json:"timeout_sec,omitempty"`
	Policy               Policy   `json:"policy"`
	InterventionBehavior string   `json:"intervention_behavior"`
}

// UninstallOptions configures removing gitspend-managed hooks from Claude Code settings.
type UninstallOptions struct {
	Agent        string
	SettingsPath string
}

// UninstallResult summarizes what Uninstall removed from Claude Code settings.
type UninstallResult struct {
	Agent        string `json:"agent"`
	SettingsPath string `json:"settings_path"`
	Removed      int    `json:"removed"`
	Modified     bool   `json:"modified"`
}

type hookCommandEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

type matcherBlock struct {
	Matcher string             `json:"matcher"`
	Hooks   []hookCommandEntry `json:"hooks"`
}

// Install idempotently writes or updates the gitspend Claude Code PreToolUse guard hook
// inside ~/.claude/settings.json while preserving all unrelated hooks and JSON keys.
func Install(opts InstallOptions) (InstallResult, error) {
	agent, err := ValidateAgent(opts.Agent)
	if err != nil {
		return InstallResult{}, err
	}

	if err := opts.Policy.Validate(); err != nil {
		return InstallResult{}, err
	}

	binPath, err := validateBinaryPath(opts.BinaryPath)
	if err != nil {
		return InstallResult{}, err
	}

	timeout := opts.TimeoutSec
	if timeout == 0 {
		timeout = DefaultTimeoutSec
	} else if timeout < 0 {
		return InstallResult{}, fmt.Errorf("%w: timeout must be >= 0, got %d", ErrInvalidPolicy, timeout)
	}

	settingsPath, err := resolveSettingsPath(opts.SettingsPath)
	if err != nil {
		return InstallResult{}, err
	}

	top, mode, _, err := readSettingsJSON(settingsPath)
	if err != nil {
		return InstallResult{}, err
	}

	hooksMap, err := decodeObjectField(top, "hooks")
	if err != nil {
		return InstallResult{}, err
	}

	preToolEntries, err := decodeArrayField(hooksMap, EventPreToolUse)
	if err != nil {
		return InstallResult{}, err
	}

	cmdStr := buildHookCommand(binPath, agent, opts.Policy)
	newEntryRaw, err := json.Marshal(hookCommandEntry{
		Type:    "command",
		Command: cmdStr,
		Timeout: timeout,
	})
	if err != nil {
		return InstallResult{}, fmt.Errorf("marshaling hook entry: %w", err)
	}

	updatedEntries, updatedExisting, collapsed, err := upsertPreToolUseEntries(preToolEntries, newEntryRaw, cmdStr, timeout)
	if err != nil {
		return InstallResult{}, err
	}

	preToolRaw, err := json.Marshal(updatedEntries)
	if err != nil {
		return InstallResult{}, fmt.Errorf("marshaling %s hooks: %w", EventPreToolUse, err)
	}

	hooksMap[EventPreToolUse] = preToolRaw

	hooksRaw, err := json.Marshal(hooksMap)
	if err != nil {
		return InstallResult{}, fmt.Errorf("marshaling hooks object: %w", err)
	}

	top["hooks"] = hooksRaw

	if err := writeSettingsAtomic(settingsPath, top, mode); err != nil {
		return InstallResult{}, err
	}

	return InstallResult{
		Agent:                agent,
		SettingsPath:         settingsPath,
		Event:                EventPreToolUse,
		Matcher:              DefaultMatcher,
		Command:              cmdStr,
		TimeoutSec:           timeout,
		UpdatedExisting:      updatedExisting,
		DuplicatesCollapsed:  collapsed,
		Policy:               cleanPolicy(opts.Policy),
		InterventionBehavior: InterventionBehaviorSummary,
	}, nil
}

// Status inspects Claude Code settings for gitspend-managed hooks without requiring a Pro license.
func Status(opts StatusOptions) (StatusResult, error) {
	agent, err := ValidateAgent(opts.Agent)
	if err != nil {
		return StatusResult{}, err
	}

	settingsPath, err := resolveSettingsPath(opts.SettingsPath)
	if err != nil {
		return StatusResult{}, err
	}

	res := StatusResult{
		Agent:                agent,
		SettingsPath:         settingsPath,
		InterventionBehavior: InterventionBehaviorSummary,
	}

	top, _, exists, err := readSettingsJSON(settingsPath)
	if err != nil {
		return StatusResult{}, err
	}

	res.SettingsExists = exists
	if !exists {
		return res, nil
	}

	hooksMap, err := decodeObjectField(top, "hooks")
	if err != nil {
		return StatusResult{}, err
	}

	eventNames := sortedKeys(hooksMap)
	for _, ev := range eventNames {
		found, err := inspectEventHooks(hooksMap, ev)
		if err != nil {
			return StatusResult{}, err
		}

		if len(found) == 0 {
			continue
		}

		res.Events = append(res.Events, ev)
		res.EntryCount += len(found)

		if !res.Installed {
			res.Installed = true
			res.Command = found[0].command
			res.TimeoutSec = found[0].timeout
			res.Policy = found[0].policy
		}
	}

	return res, nil
}

// Uninstall removes ONLY gitspend-managed hook entries from Claude Code settings
// without requiring a Pro license, preserving all other hooks and settings verbatim.
func Uninstall(opts UninstallOptions) (UninstallResult, error) {
	agent, err := ValidateAgent(opts.Agent)
	if err != nil {
		return UninstallResult{}, err
	}

	settingsPath, err := resolveSettingsPath(opts.SettingsPath)
	if err != nil {
		return UninstallResult{}, err
	}

	top, mode, exists, err := readSettingsJSON(settingsPath)
	if err != nil {
		return UninstallResult{}, err
	}

	res := UninstallResult{
		Agent:        agent,
		SettingsPath: settingsPath,
	}

	if !exists {
		return res, nil
	}

	if _, hasHooks := top["hooks"]; !hasHooks {
		return res, nil
	}

	hooksMap, err := decodeObjectField(top, "hooks")
	if err != nil {
		return UninstallResult{}, err
	}

	totalRemoved := 0
	for _, ev := range sortedKeys(hooksMap) {
		removed, err := removeGitspendFromEvent(hooksMap, ev)
		if err != nil {
			return UninstallResult{}, err
		}

		totalRemoved += removed
	}

	if totalRemoved == 0 {
		return res, nil
	}

	if len(hooksMap) == 0 {
		delete(top, "hooks")
	} else {
		hooksRaw, err := json.Marshal(hooksMap)
		if err != nil {
			return UninstallResult{}, fmt.Errorf("marshaling hooks object: %w", err)
		}

		top["hooks"] = hooksRaw
	}

	if err := writeSettingsAtomic(settingsPath, top, mode); err != nil {
		return UninstallResult{}, err
	}

	res.Removed = totalRemoved
	res.Modified = true

	return res, nil
}

type matchedHookInfo struct {
	command string
	timeout int
	policy  Policy
}

func upsertPreToolUseEntries(
	existing []json.RawMessage,
	newEntryRaw json.RawMessage,
	cmdStr string,
	timeout int,
) ([]json.RawMessage, bool, int, error) {
	out := make([]json.RawMessage, 0, len(existing)+1)
	updatedExisting := false
	collapsed := 0

	for _, rawBlock := range existing {
		blockObj, err := unmarshalJSONObject(rawBlock, EventPreToolUse+" entry")
		if err != nil {
			return nil, false, 0, err
		}

		blockHooks, err := decodeArrayField(blockObj, "hooks")
		if err != nil {
			return nil, false, 0, err
		}

		newBlockHooks := make([]json.RawMessage, 0, len(blockHooks))
		blockTouched := false
		blockHasOtherHooks := false
		blockHoldsUpdated := false

		for _, rawHook := range blockHooks {
			if _, isOurs := inspectGitspendEntry(rawHook); !isOurs {
				newBlockHooks = append(newBlockHooks, rawHook)
				blockHasOtherHooks = true
				continue
			}

			blockTouched = true
			if !updatedExisting {
				newBlockHooks = append(newBlockHooks, newEntryRaw)
				updatedExisting = true
				blockHoldsUpdated = true
			} else {
				collapsed++
			}
		}

		if !blockTouched {
			out = append(out, rawBlock)
			continue
		}

		if len(newBlockHooks) == 0 {
			continue
		}

		if blockHoldsUpdated && !blockHasOtherHooks {
			matcherRaw, _ := json.Marshal(DefaultMatcher)
			blockObj["matcher"] = matcherRaw
		}

		hooksArrRaw, err := json.Marshal(newBlockHooks)
		if err != nil {
			return nil, false, 0, fmt.Errorf("marshaling matcher hooks: %w", err)
		}

		blockObj["hooks"] = hooksArrRaw

		rewritten, err := json.Marshal(blockObj)
		if err != nil {
			return nil, false, 0, fmt.Errorf("marshaling matcher block: %w", err)
		}

		out = append(out, rewritten)
	}

	if !updatedExisting {
		freshRaw, err := json.Marshal(matcherBlock{
			Matcher: DefaultMatcher,
			Hooks: []hookCommandEntry{
				{
					Type:    "command",
					Command: cmdStr,
					Timeout: timeout,
				},
			},
		})
		if err != nil {
			return nil, false, 0, fmt.Errorf("marshaling new matcher block: %w", err)
		}

		out = append(out, freshRaw)
	}

	return out, updatedExisting, collapsed, nil
}

func inspectEventHooks(hooksMap map[string]json.RawMessage, event string) ([]matchedHookInfo, error) {
	if event != EventPreToolUse && !isJSONArray(hooksMap[event]) {
		return nil, nil
	}

	blocks, err := decodeArrayField(hooksMap, event)
	if err != nil {
		return nil, err
	}

	var matched []matchedHookInfo
	for _, rawBlock := range blocks {
		blockObj, err := unmarshalJSONObject(rawBlock, event+" entry")
		if err != nil {
			return nil, err
		}

		entries, err := decodeArrayField(blockObj, "hooks")
		if err != nil {
			return nil, err
		}

		for _, rawEntry := range entries {
			if info, ok := inspectGitspendEntry(rawEntry); ok {
				matched = append(matched, info)
			}
		}
	}

	return matched, nil
}

func removeGitspendFromEvent(hooksMap map[string]json.RawMessage, event string) (int, error) {
	if event != EventPreToolUse && !isJSONArray(hooksMap[event]) {
		return 0, nil
	}

	blocks, err := decodeArrayField(hooksMap, event)
	if err != nil {
		return 0, err
	}

	out := make([]json.RawMessage, 0, len(blocks))
	removed := 0

	for _, rawBlock := range blocks {
		blockObj, err := unmarshalJSONObject(rawBlock, event+" entry")
		if err != nil {
			return 0, err
		}

		entries, err := decodeArrayField(blockObj, "hooks")
		if err != nil {
			return 0, err
		}

		kept := make([]json.RawMessage, 0, len(entries))
		blockRemoved := 0

		for _, rawEntry := range entries {
			if _, ok := inspectGitspendEntry(rawEntry); ok {
				blockRemoved++
				continue
			}

			kept = append(kept, rawEntry)
		}

		if blockRemoved == 0 {
			out = append(out, rawBlock)
			continue
		}

		removed += blockRemoved
		if len(kept) == 0 {
			continue
		}

		keptRaw, err := json.Marshal(kept)
		if err != nil {
			return 0, fmt.Errorf("marshaling remaining hooks: %w", err)
		}

		blockObj["hooks"] = keptRaw

		rewritten, err := json.Marshal(blockObj)
		if err != nil {
			return 0, fmt.Errorf("marshaling remaining matcher block: %w", err)
		}

		out = append(out, rewritten)
	}

	if removed == 0 {
		return 0, nil
	}

	if len(out) == 0 {
		delete(hooksMap, event)
		return removed, nil
	}

	eventRaw, err := json.Marshal(out)
	if err != nil {
		return 0, fmt.Errorf("marshaling remaining %s hooks: %w", event, err)
	}

	hooksMap[event] = eventRaw

	return removed, nil
}

func inspectGitspendEntry(raw json.RawMessage) (matchedHookInfo, bool) {
	var entry hookCommandEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return matchedHookInfo{}, false
	}

	if entry.Type != "command" || strings.TrimSpace(entry.Command) == "" {
		return matchedHookInfo{}, false
	}

	policy, ok := parseGitspendHookCommand(entry.Command)
	if !ok {
		return matchedHookInfo{}, false
	}

	return matchedHookInfo{
		command: entry.Command,
		timeout: entry.Timeout,
		policy:  policy,
	}, true
}

func buildHookCommand(binPath, agent string, policy Policy) string {
	parts := make([]string, 0, 12)
	parts = append(parts, formatCommandToken(binPath), "hook", "run", "--agent", agent)

	if policy.MaxSessionUSD > 0 {
		parts = append(parts, "--max-session", formatFloatFlag(policy.MaxSessionUSD))
	}

	if policy.MaxDailyUSD > 0 {
		parts = append(parts, "--max-daily", formatFloatFlag(policy.MaxDailyUSD))
	}

	if policy.MaxErrors > 0 {
		parts = append(parts, "--max-errors", strconv.Itoa(policy.MaxErrors))
	}

	if repo := strings.TrimSpace(policy.Repo); repo != "" {
		parts = append(parts, "--repo", repo)
	}

	return strings.Join(parts, " ")
}

func formatCommandToken(tok string) string {
	if !strings.ContainsAny(tok, " \t") {
		return tok
	}

	if runtime.GOOS == "windows" {
		return `"` + tok + `"`
	}

	return "'" + tok + "'"
}

func parseGitspendHookCommand(cmd string) (Policy, bool) {
	tokens, ok := splitCommandTokens(cmd)
	if !ok || len(tokens) < 3 {
		return Policy{}, false
	}

	base := strings.ToLower(filepath.Base(strings.ReplaceAll(tokens[0], `\`, "/")))
	if base != "gitspend" && base != "gitspend.exe" {
		return Policy{}, false
	}

	if tokens[1] != "hook" || tokens[2] != "run" {
		return Policy{}, false
	}

	var policy Policy
	agentFound := ""

	for i := 3; i < len(tokens); i++ {
		flag, val, consumed := readFlagValue(tokens, i)
		if applyHookCommandFlag(flag, val, &policy, &agentFound) {
			i += consumed
		}
	}

	if agentFound != "" && agentFound != AgentClaude {
		return Policy{}, false
	}

	return policy, true
}

func applyHookCommandFlag(flag, val string, policy *Policy, agentFound *string) bool {
	switch flag {
	case "--agent":
		*agentFound = strings.ToLower(strings.TrimSpace(val))
		return true
	case "--max-session":
		if v, err := strconv.ParseFloat(val, 64); err == nil && isFiniteNonNegFloat(v) {
			policy.MaxSessionUSD = v
		}

		return true
	case "--max-daily":
		if v, err := strconv.ParseFloat(val, 64); err == nil && isFiniteNonNegFloat(v) {
			policy.MaxDailyUSD = v
		}

		return true
	case "--max-errors":
		if v, err := strconv.Atoi(val); err == nil && v >= 0 {
			policy.MaxErrors = v
		}

		return true
	case "--repo":
		policy.Repo = strings.TrimSpace(val)
		return true
	default:
		return false
	}
}

func isFiniteNonNegFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func readFlagValue(tokens []string, idx int) (flag, val string, extra int) {
	tok := tokens[idx]
	if name, after, hasEq := strings.Cut(tok, "="); hasEq {
		return name, after, 0
	}

	if idx+1 < len(tokens) {
		return tok, tokens[idx+1], 1
	}

	return tok, "", 0
}

func splitCommandTokens(s string) ([]string, bool) {
	var (
		tokens []string
		cur    strings.Builder
		quote  rune
		inTok  bool
	)

	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inTok = true
		case r == ' ' || r == '\t':
			if inTok {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}

	if quote != 0 {
		return nil, false
	}

	if inTok {
		tokens = append(tokens, cur.String())
	}

	return tokens, true
}

func resolveSettingsPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultClaudeSettingsPath()
	}

	expanded, err := expandTilde(trimmed, "")
	if err != nil {
		return "", err
	}

	clean := filepath.Clean(expanded)
	if clean == "" || clean == "." {
		return "", errors.New("settings path cannot be empty")
	}

	return clean, nil
}

func readSettingsJSON(path string) (map[string]json.RawMessage, os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]json.RawMessage), defaultFileMode, false, nil
		}

		return nil, 0, false, fmt.Errorf("inspecting settings.json: %w", err)
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return nil, 0, false, fmt.Errorf("%w: refusing to operate on symlink %s", ErrSymlinkSettings, sanitize.Terminal(path))
	}

	if !info.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%w: %s is not a regular file", ErrSymlinkSettings, sanitize.Terminal(path))
	}

	f, err := os.Open(path) //nolint:gosec // G304: caller-configured local Claude settings path validated by Lstat
	if err != nil {
		return nil, 0, false, fmt.Errorf("opening settings.json: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	raw, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil {
		return nil, 0, false, fmt.Errorf("reading settings.json: %w", err)
	}

	if len(raw) > maxSettingsBytes {
		return nil, 0, false, fmt.Errorf("%w: file exceeds %d byte limit", ErrMalformedSettings, maxSettingsBytes)
	}

	top, err := unmarshalJSONObject(raw, "top-level settings")
	if err != nil {
		return nil, 0, false, err
	}

	mode := info.Mode().Perm()
	if mode == 0 {
		mode = defaultFileMode
	}

	return top, mode, true, nil
}

func writeSettingsAtomic(path string, top map[string]json.RawMessage, mode os.FileMode) error {
	cleanPath := filepath.Clean(path)
	dir := filepath.Dir(cleanPath)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating settings directory: %w", err)
	}

	if info, err := os.Lstat(cleanPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: refusing to replace symlink %s", ErrSymlinkSettings, sanitize.Terminal(cleanPath))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("checking settings path before write: %w", err)
	}

	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling settings.json: %w", err)
	}

	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".settings-*.json.tmp")
	if err != nil {
		return fmt.Errorf("creating temp settings file: %w", err)
	}

	tmpName := tmp.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("setting temp settings permissions: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing temp settings file: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing temp settings file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temp settings file: %w", err)
	}

	if err := os.Rename(tmpName, cleanPath); err != nil {
		return fmt.Errorf("replacing settings.json: %w", err)
	}

	cleanup = false

	return nil
}

func unmarshalJSONObject(raw []byte, label string) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: %s must be a JSON object", ErrMalformedSettings, label)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, fmt.Errorf("%w: invalid %s JSON: %w", ErrMalformedSettings, label, err)
	}

	if obj == nil {
		return nil, fmt.Errorf("%w: %s must be a JSON object", ErrMalformedSettings, label)
	}

	return obj, nil
}

func decodeObjectField(parent map[string]json.RawMessage, key string) (map[string]json.RawMessage, error) {
	raw, exists := parent[key]
	if !exists {
		return make(map[string]json.RawMessage), nil
	}

	return unmarshalJSONObject(raw, fmt.Sprintf("%q field", key))
}

func decodeArrayField(parent map[string]json.RawMessage, key string) ([]json.RawMessage, error) {
	raw, exists := parent[key]
	if !exists {
		return nil, nil
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("%w: %q field must be a JSON array", ErrMalformedSettings, key)
	}

	var arr []json.RawMessage
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		return nil, fmt.Errorf("%w: invalid %q array: %w", ErrMalformedSettings, key, err)
	}

	return arr, nil
}

func isJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '['
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

func cleanPolicy(p Policy) Policy {
	p.Repo = strings.TrimSpace(p.Repo)
	return p
}

// FormatInstallText renders a concise, metadata-only summary of the installed Claude Code hook.
func FormatInstallText(res InstallResult) string {
	var b strings.Builder

	action := "installed"
	if res.UpdatedExisting {
		action = "updated"
	}

	fmt.Fprintf(&b, "gitspend Claude Code guard hook %s.\n", action)
	fmt.Fprintf(&b, "Settings:  %s\n", sanitize.Terminal(res.SettingsPath))
	fmt.Fprintf(&b, "Event:     %s (matcher: %s, timeout: %ds)\n", sanitize.Terminal(res.Event), sanitize.Terminal(res.Matcher), res.TimeoutSec)
	fmt.Fprintf(&b, "Limits:    %s\n", res.Policy.FormatLimits())
	if res.DuplicatesCollapsed > 0 {
		fmt.Fprintf(&b, "Cleaned:   collapsed %d duplicate gitspend hook entry(s)\n", res.DuplicatesCollapsed)
	}

	fmt.Fprintf(&b, "Behavior:  %s\n", res.InterventionBehavior)

	return b.String()
}

// FormatStatusText renders a concise terminal report of the Claude Code hook installation status.
func FormatStatusText(res StatusResult) string {
	var b strings.Builder

	state := "not installed"
	if res.Installed {
		state = "installed"
	}

	fmt.Fprintf(&b, "gitspend Claude Code hook status: %s\n", state)
	fmt.Fprintf(&b, "Settings:  %s", sanitize.Terminal(res.SettingsPath))
	if !res.SettingsExists {
		b.WriteString(" (not found)")
	}

	b.WriteByte('\n')

	if res.Installed {
		fmt.Fprintf(&b, "Events:    %s (%d entry)\n", sanitize.Terminal(strings.Join(res.Events, ", ")), res.EntryCount)
		fmt.Fprintf(&b, "Limits:    %s\n", res.Policy.FormatLimits())
		if res.TimeoutSec > 0 {
			fmt.Fprintf(&b, "Timeout:   %ds\n", res.TimeoutSec)
		}

		fmt.Fprintf(&b, "Behavior:  %s\n", res.InterventionBehavior)
	}

	return b.String()
}

// FormatUninstallText renders a concise terminal summary of hook removal.
func FormatUninstallText(res UninstallResult) string {
	if res.Removed == 0 {
		return fmt.Sprintf("gitspend Claude Code guard hook: nothing to remove in %s\n", sanitize.Terminal(res.SettingsPath))
	}

	return fmt.Sprintf("gitspend Claude Code guard hook uninstalled (%d entry(s) removed from %s; all other hooks and settings preserved).\n",
		res.Removed, sanitize.Terminal(res.SettingsPath))
}
