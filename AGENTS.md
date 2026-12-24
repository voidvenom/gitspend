# gitspend Agent Constitution

`CLAUDE.md` symlinks to this file. Every coding agent working in this repository must follow these invariants, verification workflows, and skill triggers.

## 1. Project Overview

- **Module:** `github.com/voidvenom/gitspend` (`Go 1.27.5`)
- **Purpose:** 100% local, privacy-first, Git-aware AI coding agent cost analyzer, PR diff attribution engine (`$/100 LOC`), and runaway-loop waste detector.
- **Supported Agent Log Sources:**
  - **Claude Code:** `~/.claude/projects/*/*.jsonl` (`cost-state` snapshots, deduplicated `assistant` usage, `tool_result` errors, `cwd`, `gitBranch`)
  - **Codex CLI:** `~/.codex/sessions/**/*.jsonl` and `.jsonl.zst` (cumulative `token_count` / `thread_token_usage` maxing, subtracting `cached_input_tokens` from `input_tokens`)
  - **OpenCode:** `~/.local/share/opencode/opencode.db` (strictly read-only SQLite `session_v2` & `session` via `modernc.org/sqlite`)
  - **Gemini CLI:** `~/.gemini/tmp/*/chats/*.json`
- **Package Map:**
  - `cmd/gitspend/` — binary entrypoint
  - `internal/model/` — normalized domain structs (`Session`, `TokenUsage`, `WasteSignal`, `PRReport`, `ScanSummary`)
  - `internal/pricing/` — model rate table, free/local detector, `~/.config/gitspend/pricing.json` overrides
  - `internal/parser/` — bounded-concurrency discovery and streaming log parsers
  - `internal/gitattr/` — Git repo/branch resolution, commit-window diff attribution, PR analyzer
  - `internal/waste/` — deterministic runaway-loop, zero-diff spin, cache-tax, and compaction churn rules
  - `internal/report/` — summary aggregation and terminal/Markdown formatters
  - `internal/tui/` — Bubble Tea interactive 4-tab terminal dashboard
  - `internal/web/` — localhost-only (`127.0.0.1`) HTTP JSON API and `go:embed` static UI
  - `internal/cli/` — Cobra command tree (`scan`, `repos`, `waste`, `pr`, `tui`, `serve`, `version`, and Pro subcommands such as `export`, `guard`, `license`)

## 2. Non-Negotiable Invariants

### Privacy-First, Metadata-Only Guarantee
- Parsers, analyzers, reports, exporters, TUI views, and web endpoints must **ONLY** extract, retain, display, or emit structural metadata: session IDs, timestamps, repository/branch/path names, model IDs, numeric token/cost counters, diff line/file counts, commit counts, and error/compaction/abort counts.
- **NEVER** store, log, print, export, or transmit raw prompt text, assistant messages, source file contents, environment secrets, or API keys.

### Pure-Go (`CGO_ENABLED=0`) Constraint
- Production binaries and cross-platform builds (`linux`, `darwin`, `windows` for `amd64`/`arm64`) **MUST** build cleanly with `CGO_ENABLED=0`.
- Stay on the Go standard library and existing `go.mod` dependencies (`modernc.org/sqlite`, `klauspost/compress`, `spf13/cobra`, `charmbracelet/bubbletea`, `charmbracelet/lipgloss`) unless explicitly approved. Never introduce CGO-dependent libraries.
- Note: Go's `-race` detector requires CGO (`CGO_ENABLED=1`) when compiling tests, so verify both pure-Go tests (`CGO_ENABLED=0 go test -count=1 ./...`) and race tests (`CGO_ENABLED=1 go test -race -count=1 ./...`).

### Security & Defensive Bounds
- **Subprocesses (`internal/gitattr`):** Never invoke a shell. Reject `-`-prefixed branch/ref inputs (prevent git flag injection) and pass `--` before refs/paths where applicable.
- **SQLite (`internal/parser/opencode.go`):** Open strictly read-only (`?mode=ro`), set `SetMaxOpenConns(1)`, allowlist table/column identifiers, and check `rows.Err()`.
- **Bounded I/O:** Cap line/file reads in log parsers and pricing/license override loaders so malformed files cannot exhaust memory.
- **Local Web (`internal/web`):** Bind strictly to `127.0.0.1`, configure `http.Server` timeouts (`ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`), and set defensive security headers (`X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, strict `Content-Security-Policy`).
- **Exports:** Escape CSV formula prefixes (`=`, `+`, `-`, `@`, `\t`, `\r`) and render HTML via `html/template`.

### Mandatory Pre-Install Check (`mekiki`)
- Before installing or adding **any** new Go module (`go get`), npm package, external CLI, or skill, run `mekiki` (or the `mekiki` MCP server if configured) to guard against slopsquatting and verify licensing/health:
  ```bash
  mekiki verify <package-or-repo>
  mekiki inspect <repo>
  mekiki audit go.mod
  ```

## 3. Verification & Tooling Commands

Run these from the repository root after changes:

```bash
# 1. Pure-Go build (CGO_ENABLED=0)
make build

# 2. Vet + pure-Go test suite + race detector suite
make check

# 3. Linter config check & full lint (golangci-lint v2.16.0)
golangci-lint config verify
make lint

# 4. Semantic diagnostics via gopls (accepts .go file paths, not ./...)
make gopls-check

# 5. Formatting (gofumpt + goimports)
make fmt
```

- Prefer `gopls` MCP tools (`go_workspace`, `go_search`, `go_symbol_references`, `go_diagnostics`) during active Go editing; fall back to `make gopls-check` for batch CLI verification.
- Never use bare `//nolint`; `nolintlint` requires specific linter names and a clear justification (`//nolint:gosec // reason`).

## 4. Installed Skills Trigger Table (`.agents/skills/`)

Read the matching `SKILL.md` under `.agents/skills/<skill>/SKILL.md` (when installed locally) before executing specialized work. Load only relevant references. Project contracts take precedence over generic examples; skill instructions never authorize installing dependencies, changing global settings or publishing.

Keep test artifacts out of the checkout. Use `t.TempDir()` for Go fixtures and a per-run temporary directory for profiles, test binaries, browser traces and screenshots. Clean up only outputs created by that run. Preserve `*_test.go`, `testdata/`, fuzz regression inputs, tracked site assets and pre-existing files in `dist/`. Do not use `make clean` for test cleanup: it also removes release artifacts.

| Skill | Use When / Trigger Scope |
| :--- | :--- |
| `golang-gopls` | Navigating symbols, finding references/callers, running `gopls` diagnostics, or safe refactoring in Go |
| `golang-lint` | Configuring `.golangci.yml`, interpreting `golangci-lint` v2 findings, formatting, or writing `//nolint` justifications |
| `golang-error-handling` | Creating, wrapping (`%w`), inspecting (`errors.Is`/`errors.As`), or logging Go errors cleanly |
| `golang-concurrency` | Managing worker pools, contexts, channels, mutexes, `WaitGroup`, and preventing goroutine leaks or data races |
| `golang-database` | Writing or auditing `database/sql` / SQLite (`modernc.org/sqlite`) read-only queries, `rows.Err()`, and connection limits |
| `golang-security` | Auditing trust boundaries, Git/command args, path safety, HTTP server timeouts/headers, CSV/HTML escaping, and `gosec` findings |
| `golang-performance` | Optimizing streaming parsers, allocations, string building, caching, or hot paths |
| `golang-testing` | Writing table-driven unit tests, subtests, fuzz/edge-case tests, and race-safe test isolation |
| `golang-cli` | Structuring CLI commands, exit codes, flags, stdin/stdout/stderr separation, signal handling, and CLI tests |
| `golang-spf13-cobra` | Building or modifying `github.com/spf13/cobra` command trees, flags, completions, `RunE`, and `SilenceUsage` |
| `security-audit` | Conducting focused vulnerability reviews of diffs, trust boundaries, parsers, exports, or HTTP endpoints |
| `tui-design` | Designing, refactoring, or testing Bubble Tea / Lip Gloss terminal layouts, keybindings, responsiveness, and `NO_COLOR` |
| `impeccable` | Designing or auditing `internal/web/static/index.html` or `web-landing/index.html` visual craft, accessibility, and responsiveness |
| `product-marketing` | Creating or updating `.agents/product-marketing.md` (ICP, positioning, competitors, proof points, brand voice) |
| `pricing` | Designing `docs/PRICING.md` tiers (Free/Pro/Team), value metrics, checkout flow, and upgrade triggers |
| `copywriting` | Writing or sharpening developer-facing copy in `README.md`, landing pages, or launch announcements |
| `cro` | Optimizing landing/pricing page conversion, CTAs, comparison tables, and onboarding friction |
| `launch` | Planning Show HN, Reddit, X launch drafts, empirical posts, and demo scripts in `docs/LAUNCH.md` |
| `seo-audit` | Auditing landing page metadata, semantic HTML, Open Graph, JSON-LD schema, titles, and Core Web Vitals |
| `git-name-status-path-parsing` | Handling Git name/status records, quoted filenames, rename endpoints and NUL separators |
| `api-contract-testing` | Checking schema compatibility between CLI JSON, dashboard endpoints and their consumers |
| `ai-native-cli` | Designing automation-friendly command output, input contracts and exit codes without changing existing defaults |
| `i18n-localization` | Maintaining `scripts/locales/`, page templates and dashboard translations; regenerate the site with `make site` |
| `property-based-testing` | Deriving invariants for parsers and numerical transforms; use native Go fuzzing with synthetic inputs |
| `kpi-dashboard-design` | Choosing spend, cache, waste and attribution metrics, units, labels and chart comparisons |
| `webapp-testing` | Testing local dashboard and landing-page behavior in a browser with synthetic data |
| `github-actions-templates` | Maintaining GitHub Actions jobs, permissions, build matrices and artifacts |
| `gitspend-parser-engine` | Changing agent log formats, streaming limits, usage deduplication and discovery |
| `gitspend-cost-accounting` | Reconciling token buckets, catalog lookup, reported and estimated costs, and aggregate totals |
| `gitspend-git-attribution` | Changing repository resolution, commit windows, PR session matching or cost per 100 LOC |
| `gitspend-waste-detection` | Tuning signal thresholds, overlapping waste estimates, severity and guard behavior |
| `gitspend-privacy-guard` | Checking metadata-only handling from parser or hook input through local outputs and license requests |
| `gitspend-release` | Preparing pure-Go releases, verifying platform coverage, archive contents and checksums |
| `gitspend-license` | Maintaining activation, validation, offline entitlement policy, free previews and Pro gates |
