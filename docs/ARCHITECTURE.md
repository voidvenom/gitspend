# gitspend Architecture

## Design Principles

1. **Pure Go (`CGO_ENABLED=0`)**: Single cross-compiled binary for Linux, macOS, and Windows (`amd64` / `arm64`) using `modernc.org/sqlite` and `klauspost/compress/zstd`.
2. **Metadata-Only / Privacy-First**: Parsers extract only structural metadata (timestamps, paths, branch names, model IDs, numeric token/cost counters, diff line counts, and boolean/exit-code error indicators). Raw prompt text, file contents, and credentials are never retained.
3. **Resilient Streaming I/O**: JSONL readers use buffered `ReadBytes('\n')` instead of fixed-size `bufio.Scanner` tokens, safely handling multi-megabyte log lines without aborting.
4. **Accurate Cost Accounting**:
   - **Claude Code**: Prefers authoritative `cost-state` snapshots when available; otherwise deduplicates streaming `assistant` chunks by `message.id` (fallback `requestId`, `uuid`).
   - **Codex CLI**: Takes the `max` of cumulative `total_token_usage` / `thread_token_usage` rather than summing snapshots, and subtracts `cached_input_tokens` from `input_tokens` so cached reads are not double-billed at full input price.
   - **OpenCode**: Opens `opencode.db` strictly read-only (`?mode=ro&_pragma=busy_timeout(2000)`), merging `session_v2` and `session` tables without duplicating session IDs.

## Package Layout

```text
cmd/gitspend/              # Binary entrypoint
internal/
  model/                   # Core domain structs (Session, TokenUsage, WasteSignal, PRReport, ScanSummary)
  pricing/                 # Model rate table, free/local detector, ~/.config/gitspend/pricing.json overrides
  parser/                  # Bounded-concurrency multi-agent discovery & streaming log parsers
  gitattr/                 # Repo/branch resolution, commit-window diff attribution, PR analyzer
  waste/                   # Deterministic runaway-loop, zero-diff burn, cache-tax, compaction churn rules
  report/                  # Summary aggregation + terminal & Markdown formatters
  tui/                     # Bubble Tea interactive 4-tab terminal dashboard
  web/                     # Localhost-only (127.0.0.1) HTTP JSON API + go:embed static UI
  export/                  # Metadata-only CSV, Markdown and HTML reports
  guard/                   # Spend, waste and error threshold checks
  hook/                    # Claude Code budget hooks and settings management
  license/                 # Device-bound certificate verification and feature entitlements
  cli/                     # Cobra commands, online activation and deactivation
```
