package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidateAgentRejectsUnsupported(t *testing.T) {
	t.Parallel()

	for _, okAgent := range []string{"claude", "CLAUDE", "  Claude "} {
		got, err := ValidateAgent(okAgent)
		if err != nil {
			t.Fatalf("ValidateAgent(%q) unexpected error: %v", okAgent, err)
		}

		if got != AgentClaude {
			t.Fatalf("ValidateAgent(%q) = %q, want %q", okAgent, got, AgentClaude)
		}
	}

	for _, bad := range []string{"", " ", "codex", "opencode", "gemini", "all", "cursor"} {
		if _, err := ValidateAgent(bad); !errors.Is(err, ErrUnsupportedAgent) {
			t.Fatalf("ValidateAgent(%q) = %v, want ErrUnsupportedAgent", bad, err)
		}
	}
}

func TestPolicyValidation(t *testing.T) {
	t.Parallel()

	valid := Policy{MaxSessionUSD: 5, MaxDailyUSD: 25.5, MaxErrors: 8, Repo: "acme/api-v2"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid policy failed: %v", err)
	}

	invalid := []Policy{
		{}, // no limits enabled
		{MaxSessionUSD: -1},
		{MaxDailyUSD: math.NaN()},
		{MaxSessionUSD: math.Inf(1)},
		{MaxErrors: -1},
		{MaxSessionUSD: 5, Repo: "-flag"},
		{MaxSessionUSD: 5, Repo: "repo;rm -rf /"},
		{MaxSessionUSD: 5, Repo: "repo with space"},
		{MaxSessionUSD: 5, Repo: "repo$(whoami)"},
		{MaxSessionUSD: 5, Repo: "repo|cat"},
	}

	for i, p := range invalid {
		if err := p.Validate(); !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("case %d (%+v): got err=%v, want ErrInvalidPolicy", i, p, err)
		}
	}
}

func TestInstallIdempotentPreservesOtherHooksAndUnknownKeys(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")

	initial := `{
  "model": "claude-sonnet-4-5",
  "permissions": {
    "allow": ["Bash(go test:*)"],
    "deny": ["Read(.env)"]
  },
  "customNested": {
    "flag": true,
    "nums": [1, 2, 3],
    "empty": null
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "customMatcherMeta": "keep-me",
        "hooks": [
          {
            "type": "command",
            "command": "/usr/local/bin/my-linter.sh --strict",
            "timeout": 30
          },
          {
            "type": "command",
            "command": "echo gitspend"
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "/usr/local/bin/notify.sh"
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o640); err != nil {
		t.Fatal(err)
	}

	// The process umask can strip group permissions from a newly created file.
	before, statErr := os.Stat(settingsPath)
	if statErr != nil {
		t.Fatal(statErr)
	}

	// First install
	res1, err := Install(InstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
		Policy: Policy{
			MaxSessionUSD: 5,
			MaxDailyUSD:   20,
			MaxErrors:     8,
			Repo:          "gitspend",
		},
	})
	if err != nil {
		t.Fatalf("first Install error: %v", err)
	}

	if res1.UpdatedExisting {
		t.Fatal("expected first Install UpdatedExisting=false")
	}

	if res1.Event != EventPreToolUse || res1.Matcher != DefaultMatcher || res1.TimeoutSec != DefaultTimeoutSec {
		t.Fatalf("unexpected InstallResult metadata: %+v", res1)
	}

	if !strings.Contains(res1.InterventionBehavior, "PreToolUse") || !strings.Contains(res1.InterventionBehavior, "does not kill") {
		t.Fatalf("expected honest intervention behavior summary, got %q", res1.InterventionBehavior)
	}

	// Verify existing file mode preserved (on non-Windows).
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(settingsPath)
		if statErr != nil {
			t.Fatal(statErr)
		}

		if got, want := info.Mode().Perm(), before.Mode().Perm(); got != want {
			t.Fatalf("file mode = %o, want original %o", got, want)
		}
	}

	// Second install with updated limits -> idempotent single entry, no duplicates.
	res2, err := Install(InstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
		TimeoutSec:   15,
		Policy: Policy{
			MaxSessionUSD: 12.5,
			MaxDailyUSD:   45,
		},
	})
	if err != nil {
		t.Fatalf("second Install error: %v", err)
	}

	if !res2.UpdatedExisting {
		t.Fatal("expected second Install UpdatedExisting=true")
	}

	if res2.DuplicatesCollapsed != 0 {
		t.Fatalf("expected 0 duplicates collapsed, got %d", res2.DuplicatesCollapsed)
	}

	// Status inspects updated settings without requiring any license.
	st, err := Status(StatusOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
	})
	if err != nil {
		t.Fatalf("Status error: %v", err)
	}

	if !st.Installed || !st.SettingsExists || st.EntryCount != 1 {
		t.Fatalf("unexpected Status: %+v", st)
	}

	if len(st.Events) != 1 || st.Events[0] != EventPreToolUse {
		t.Fatalf("unexpected Status events: %v", st.Events)
	}

	if st.Policy.MaxSessionUSD != 12.5 || st.Policy.MaxDailyUSD != 45 || st.Policy.MaxErrors != 0 || st.Policy.Repo != "" {
		t.Fatalf("Status policy mismatch: %+v", st.Policy)
	}

	if st.TimeoutSec != 15 {
		t.Fatalf("Status timeout = %d, want 15", st.TimeoutSec)
	}

	// Verify unknown keys and other hooks survived intact.
	afterInstallRaw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, mustKeep := range []string{
		`"claude-sonnet-4-5"`,
		`"Bash(go test:*)"`,
		`"customNested"`,
		`"keep-me"`,
		`/usr/local/bin/my-linter.sh --strict`,
		`echo gitspend`,
		`"PostToolUse"`,
		`/usr/local/bin/notify.sh`,
	} {
		if !bytes.Contains(afterInstallRaw, []byte(mustKeep)) {
			t.Fatalf("settings.json lost preserved content %q:\n%s", mustKeep, string(afterInstallRaw))
		}
	}

	// Uninstall removes ONLY gitspend's entry, preserving everything else.
	unres, err := Uninstall(UninstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
	})
	if err != nil {
		t.Fatalf("Uninstall error: %v", err)
	}

	if unres.Removed != 1 || !unres.Modified {
		t.Fatalf("unexpected UninstallResult: %+v", unres)
	}

	afterUninstallRaw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(afterUninstallRaw, []byte("gitspend hook run")) {
		t.Fatalf("gitspend hook command still present after Uninstall:\n%s", string(afterUninstallRaw))
	}

	for _, mustKeep := range []string{
		`"claude-sonnet-4-5"`,
		`"customNested"`,
		`"keep-me"`,
		`/usr/local/bin/my-linter.sh --strict`,
		`echo gitspend`,
		`"PostToolUse"`,
		`/usr/local/bin/notify.sh`,
	} {
		if !bytes.Contains(afterUninstallRaw, []byte(mustKeep)) {
			t.Fatalf("Uninstall clobbered preserved content %q:\n%s", mustKeep, string(afterUninstallRaw))
		}
	}

	// Second uninstall is a clean no-op.
	unres2, err := Uninstall(UninstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
	})
	if err != nil {
		t.Fatalf("second Uninstall error: %v", err)
	}

	if unres2.Removed != 0 || unres2.Modified {
		t.Fatalf("expected no-op second Uninstall, got %+v", unres2)
	}
}

func TestInstallCreatesNewFileAndCleanUninstall(t *testing.T) {
	t.Parallel()

	settingsPath := filepath.Join(t.TempDir(), "nested", ".claude", "settings.json")

	// Status & Uninstall on missing file do not create it.
	st, err := Status(StatusOptions{Agent: "claude", SettingsPath: settingsPath})
	if err != nil {
		t.Fatalf("Status on missing file error: %v", err)
	}

	if st.Installed || st.SettingsExists {
		t.Fatalf("expected not installed & not exists, got %+v", st)
	}

	unres, err := Uninstall(UninstallOptions{Agent: "claude", SettingsPath: settingsPath})
	if err != nil {
		t.Fatalf("Uninstall on missing file error: %v", err)
	}

	if unres.Removed != 0 || unres.Modified {
		t.Fatalf("expected no-op Uninstall on missing file, got %+v", unres)
	}

	if _, statErr := os.Stat(settingsPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Uninstall created missing file unexpectedly: %v", statErr)
	}

	// Install creates file with 0600 permissions.
	if _, err := Install(InstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
		Policy:       Policy{MaxSessionUSD: 3},
	}); err != nil {
		t.Fatalf("Install error: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(settingsPath)
		if statErr != nil {
			t.Fatal(statErr)
		}

		if info.Mode().Perm() != 0o600 {
			t.Fatalf("new settings.json mode = %o, want 0600", info.Mode().Perm())
		}
	}

	// Uninstall cleans up empty PreToolUse & empty hooks cleanly.
	unres, err = Uninstall(UninstallOptions{Agent: "claude", SettingsPath: settingsPath})
	if err != nil {
		t.Fatalf("Uninstall error: %v", err)
	}

	if unres.Removed != 1 || !unres.Modified {
		t.Fatalf("unexpected UninstallResult: %+v", unres)
	}

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("post-uninstall JSON invalid: %v", err)
	}

	if _, hasHooks := top["hooks"]; hasHooks {
		t.Fatalf("expected empty hooks object removed, got: %s", string(raw))
	}
}

func TestInstallCollapsesDuplicatesAndPreservesSharedMatcherBlock(t *testing.T) {
	t.Parallel()

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	raw := `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash|Write",
        "hooks": [
          {"type": "command", "command": "/opt/other-guard.sh"},
          {"type": "command", "command": "/usr/local/bin/gitspend hook run --agent claude --max-session 2", "timeout": 10}
        ]
      },
      {
        "matcher": "*",
        "hooks": [
          {"type": "command", "command": "gitspend hook run --agent claude --max-daily 9", "timeout": 10}
        ]
      }
    ]
  }
}`
	if err := os.WriteFile(settingsPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Install(InstallOptions{
		Agent:        "claude",
		SettingsPath: settingsPath,
		Policy:       Policy{MaxSessionUSD: 7},
	})
	if err != nil {
		t.Fatalf("Install error: %v", err)
	}

	if !res.UpdatedExisting || res.DuplicatesCollapsed != 1 {
		t.Fatalf("expected UpdatedExisting=true, DuplicatesCollapsed=1; got %+v", res)
	}

	st, err := Status(StatusOptions{Agent: "claude", SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}

	if st.EntryCount != 1 || st.Policy.MaxSessionUSD != 7 {
		t.Fatalf("expected single updated entry with max-session=7, got %+v", st)
	}

	// Uninstall removes gitspend from the shared block while keeping other-guard.sh and its matcher.
	unres, err := Uninstall(UninstallOptions{Agent: "claude", SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}

	if unres.Removed != 1 {
		t.Fatalf("expected 1 removed, got %d", unres.Removed)
	}

	after, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Contains(after, []byte("/opt/other-guard.sh")) || !bytes.Contains(after, []byte("Bash|Write")) {
		t.Fatalf("shared matcher block lost sibling hook:\n%s", string(after))
	}

	if bytes.Contains(after, []byte("gitspend hook run")) {
		t.Fatalf("gitspend entry remained after uninstall:\n%s", string(after))
	}
}

func TestCorruptSettingsFailsWithoutModifyingFile(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{name: "broken json", body: `{"hooks": {broken`},
		{name: "empty file", body: ``},
		{name: "json array", body: `[1, 2, 3]`},
		{name: "json null", body: `null`},
		{name: "hooks not object", body: `{"hooks": "nope"}`},
		{name: "hooks null", body: `{"hooks": null}`},
		{name: "PreToolUse not array", body: `{"hooks": {"PreToolUse": "bad"}}`},
		{name: "matcher hooks not array", body: `{"hooks": {"PreToolUse": [{"matcher": "*", "hooks": 42}]}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := filepath.Join(t.TempDir(), "settings.json")
			orig := []byte(tc.body)
			if err := os.WriteFile(p, orig, 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := Install(InstallOptions{Agent: "claude", SettingsPath: p, Policy: Policy{MaxSessionUSD: 5}}); !errors.Is(err, ErrMalformedSettings) {
				t.Fatalf("Install error = %v, want ErrMalformedSettings", err)
			}

			if _, err := Status(StatusOptions{Agent: "claude", SettingsPath: p}); !errors.Is(err, ErrMalformedSettings) {
				t.Fatalf("Status error = %v, want ErrMalformedSettings", err)
			}

			if _, err := Uninstall(UninstallOptions{Agent: "claude", SettingsPath: p}); !errors.Is(err, ErrMalformedSettings) {
				t.Fatalf("Uninstall error = %v, want ErrMalformedSettings", err)
			}

			got, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, orig) {
				t.Fatalf("corrupt settings.json was modified! got %q, want %q", string(got), string(orig))
			}
		})
	}
}

func TestSymlinkSettingsRefused(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}

	tmp := t.TempDir()
	realFile := filepath.Join(tmp, "target.json")
	orig := []byte(`{"keep": true}` + "\n")
	if err := os.WriteFile(realFile, orig, 0o600); err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(tmp, "settings.json")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(InstallOptions{Agent: "claude", SettingsPath: linkPath, Policy: Policy{MaxSessionUSD: 5}}); !errors.Is(err, ErrSymlinkSettings) {
		t.Fatalf("Install on symlink = %v, want ErrSymlinkSettings", err)
	}

	if _, err := Status(StatusOptions{Agent: "claude", SettingsPath: linkPath}); !errors.Is(err, ErrSymlinkSettings) {
		t.Fatalf("Status on symlink = %v, want ErrSymlinkSettings", err)
	}

	if _, err := Uninstall(UninstallOptions{Agent: "claude", SettingsPath: linkPath}); !errors.Is(err, ErrSymlinkSettings) {
		t.Fatalf("Uninstall on symlink = %v, want ErrSymlinkSettings", err)
	}

	after, err := os.ReadFile(realFile)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(after, orig) {
		t.Fatalf("symlink target was modified: got %q, want %q", string(after), string(orig))
	}
}

func TestFormatHelpers(t *testing.T) {
	t.Parallel()

	inst := FormatInstallText(InstallResult{
		Agent:                AgentClaude,
		SettingsPath:         "/home/user/.claude/settings.json",
		Event:                EventPreToolUse,
		Matcher:              DefaultMatcher,
		TimeoutSec:           DefaultTimeoutSec,
		Policy:               Policy{MaxSessionUSD: 5, MaxDailyUSD: 20, MaxErrors: 6, Repo: "myrepo"},
		InterventionBehavior: InterventionBehaviorSummary,
	})
	for _, want := range []string{"installed", "PreToolUse", "max-session=$5.00", "max-daily=$20.00", "max-errors=6", "repo=myrepo", "does not kill"} {
		if !strings.Contains(inst, want) {
			t.Fatalf("FormatInstallText missing %q:\n%s", want, inst)
		}
	}

	st := FormatStatusText(StatusResult{
		Agent:                AgentClaude,
		Installed:            true,
		SettingsExists:       true,
		SettingsPath:         "/home/user/.claude/settings.json",
		Events:               []string{EventPreToolUse},
		EntryCount:           1,
		TimeoutSec:           10,
		Policy:               Policy{MaxSessionUSD: 5},
		InterventionBehavior: InterventionBehaviorSummary,
	})
	if !strings.Contains(st, "installed") || !strings.Contains(st, "max-session=$5.00") {
		t.Fatalf("FormatStatusText unexpected:\n%s", st)
	}

	un := FormatUninstallText(UninstallResult{Agent: AgentClaude, SettingsPath: "/tmp/settings.json", Removed: 1, Modified: true})
	if !strings.Contains(un, "uninstalled") || !strings.Contains(un, "preserved") {
		t.Fatalf("FormatUninstallText unexpected:\n%s", un)
	}
}
