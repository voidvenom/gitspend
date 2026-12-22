# gitspend Architecture

## Design Principles

1. **Pure Go (`CGO_ENABLED=0`)**: Single cross-compiled binary for Linux, macOS, and Windows (`amd64` / `arm64`) using `modernc.org/sqlite` and `klauspost/compress/zstd`.
2. **Metadata-Only / Privacy-First**: Parsers extract only structural metadata (timestamps, paths, branch names, model IDs, numeric token/cost counters, diff line counts, and boolean/exit-code error indicators). Raw prompt text, file contents, and credentials are never retained.
3. **Resilient Streaming I/O**: JSONL readers use buffered `ReadSlice('\n')` to assemble long lines in bounded chunks. Lines over the size limit are skipped without aborting the scan.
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

## Local scan totals (version 1)

Run `gitspend scan --days 30 --totals-json` to write one JSON object to stdout.
The scan uses the usual local filters and sends no data to a service.
`--totals-json` takes precedence over `--json` on `scan`. Using `--json` alone
produces a detailed report that can include paths, repository names and session IDs.

```json
{
  "schema_version": 1,
  "days": 30,
  "session_count": 2,
  "total_cost_usd": 20.125,
  "estimated_waste_usd": 3.5,
  "unpriced_model_count": 1,
  "warning_count": 1
}
```

All seven numeric fields are required. The version, lookback window and counts
are integers. Zero days selects all history. USD values preserve the local scan's
precision. Estimated waste is part of the spend estimate. Do not add it to the
total or treat it as guaranteed savings. Unpriced models and scanner warnings
can indicate incomplete totals. Review the detailed report locally in that case.

Readers should reject documents larger than 1 KiB, unknown versions, extra or
duplicate fields, negative values and trailing data. The output excludes free
text and identifiers. Spend figures can still be sensitive. A summary represents
one filtered scan and carries no identity or time boundaries for deduplication.

## License checks

Core scans and free previews do not contact the licensing service. Pro commands,
license status and the dashboard may send the certificate and device identifiers
for verification. No prompts, source code or scan results are included.

Trials and online-only licenses require connectivity. Other valid certificates
can work offline. A confirmed revocation, deactivation, expiration or missing
license removes the saved certificate. Commands requiring Pro then exit with code 3.
