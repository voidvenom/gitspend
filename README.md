# gitspend

[gitspend](https://gitspend.dev/) estimates AI coding costs by Git branch and pull request. It reads local Claude Code, Codex CLI, OpenCode and Gemini CLI logs to show cost per 100 changed lines and flag expensive retries.

[Install Core](#install) · [Watch the 30-second example](web-landing/gitspend-demo.mp4) · [Compare plans](#free-mit-vs-pro-vs-team-sync)

**Free Core** runs offline without an account. It uses reported costs where available and estimates API-equivalent spend from token usage otherwise. On a flat-rate plan, that estimate is not your subscription bill.

**Pro** exports client statements and enforces budget checks on up to five machines for **$29 once or $9 per month**.

| Example with $20 of estimated AI spend in one day | Free Core | Pro |
|---|---|---|
| 250 lines changed in one PR | $8 per 100 changed lines | Same PR analysis |
| Client statement with 10% markup | Watermarked $22 HTML preview | $22 final statement in HTML, CSV or Markdown |
| $15 daily limit | Dry run flags the $5 overage | CI exits with code 2 |

`export` and `guard` use their own filters. They don't inherit the sessions matched by `pr`.

---

## Why `gitspend`?

Daily token counters tell you *"you spent $18 today"*. They cannot tell you:

- **Which Git repository, branch, or PR** actually burned that budget (`$/100 LOC`, `$/commit`).
- **Which sessions to investigate.** In a [30-day analysis of 147 sessions](https://gitspend.dev/#benchmark), gitspend flagged **26.9% of spend ($95.81 of $355.78)** as potential waste. Seven sessions with no recorded changes accounted for $69.60 of that estimate. Review and research sessions can trigger the same rule.
- **How the four agents compare** across your repositories, including which models lack a price.

```text
$ gitspend scan --days 30
gitspend — Git-Aware AI Coding Spend & Waste Report (last 30 days)
====================================================================
Total Spend:      $355.78        Est. Waste:    $95.81 (26.9%)
Sessions:         147            Cache Hit:     97.1%
Lines Changed:    +49641/-7473   Cost/100 LOC:  $0.62
Tokens:           1.42B total (20.6M in / 7.9M out / 1.37B cache-read)

By Agent
--------
AGENT       SESSIONS      SPEND      WASTE       TOKENS      LINES +/-
claude            69    $232.20     $29.99       697.8M   +20490/-1047
codex             73    $123.58     $65.82       640.0M   +29151/-6426
opencode           5      $0.00      $0.00        83.4M               -

Top Repositories (illustrative repo names)
----------------
REPO                       SESS      SPEND      WASTE     LINES +/-  $/100LOC TOP AGENT
acme/payments-api            42    $138.40     $38.10  +18420/-3110     $0.64    claude
acme/checkout-worker         31     $89.20     $32.45   +9810/-1920     $0.76     codex
acme/cli-runner              19     $48.60      $3.90   +8400/-1140     $0.51    claude

Unpriced Models ($0 / unknown)
------------------------------
  codex-auto-review
  Tip: run `gitspend pricing sync` or add rates to ~/.config/gitspend/pricing.json
```

---

## Supported Agents & Log Accuracy

| Agent | Local Log Path | How `gitspend` Reads It |
| :--- | :--- | :--- |
| **Claude Code** | `~/.claude/projects/*/*.jsonl` | Prefers authoritative `cost-state` snapshots (adding incremental post-`cost-state` assistant deltas on resumed sessions); deduplicates streaming `assistant` rows by `message.id` |
| **Codex CLI** | `~/.codex/sessions/**/*.jsonl` & `.jsonl.zst` | Uses `max` of cumulative `total_token_usage` and subtracts `cached_input_tokens` from `input_tokens` so cached reads are never double-billed |
| **OpenCode** | `~/.local/share/opencode/opencode.db` | Pure-Go read-only SQLite (`?mode=ro&_pragma=busy_timeout(2000)`), merging `session_v2` and `session` without duplicates |
| **Gemini CLI** | `~/.gemini/tmp/*/chats/*.json` | Extracts session token counters, model IDs, and error/turn metadata |

---

## Privacy Guarantee

- Core scans process logs locally and keep only metadata. They don't save or upload prompts, assistant messages, source code or API keys.
- Review detailed reports before sharing. They can include session IDs, local paths, repository and branch names, model IDs, timestamps, usage and error counts.
- `pricing sync` downloads public rates. Pro activation sends your key, device identifiers, device label and CLI version. With an active certificate, Pro commands, `license status` and `serve` can send the certificate, device identifiers and a nonce for validation. These requests exclude session logs and spend reports.
- `gitspend serve` binds exclusively to `127.0.0.1` with strict `Content-Security-Policy`, `X-Frame-Options: DENY`, and `X-Content-Type-Options: nosniff` headers and zero external CDN calls.
- OpenCode databases open strictly read-only.

---

## Install

Install on the machine where you use a [supported agent](#supported-agents--log-accuracy). Git must be on your `PATH` for branch and PR attribution.

**Prebuilt binary (no Go required):** Download the [v0.4.1 archive and checksums.txt](https://github.com/voidvenom/gitspend/releases/tag/v0.4.1) for your OS and CPU (`amd64` or `arm64`). Choose `linux` or `darwin` (macOS) for `.tar.gz`, or `windows` for `.zip`. Compare the archive's SHA-256 with `checksums.txt`, then extract the executable to a directory on your `PATH`.

**With Go 1.27.5+:**

```bash
go install github.com/voidvenom/gitspend/cmd/gitspend@v0.4.1
```

If your shell can't find `gitspend`, add the directory from `go env GOBIN` to `PATH`. If it's empty, use the `bin` directory under `go env GOPATH`.

### First scan

```bash
gitspend version
gitspend scan --days 30
```

Check the session count, estimated spend and unpriced models. If no sessions appear, try `gitspend scan --days 0` for all history and check the log paths above.

From a feature branch, compare your committed changes with a local base ref (replace `main` if needed):

```bash
gitspend pr --base main --markdown
```

This prints Markdown locally. It doesn't post to GitHub.

### Build from source (Go 1.27.5+, Git and Make)

```bash
git clone --depth 1 https://github.com/voidvenom/gitspend.git
cd gitspend
make build
./gitspend scan --days 30
```

This builds the default branch with `CGO_ENABLED=0`. Use `./gitspend` instead of `gitspend` in the examples below to run that build.

---

## CLI Reference

Common filters: `--days <n>` (`30` default, `0` = all history), `--agent <all|claude|codex|opencode|gemini>` (comma-separated) and `--repo <substring>`. Both `pr` and `serve --base` select the repository directly and reject `--repo`. Use `--json` for machine-readable reports or `--no-color` to disable ANSI colors (also respects `NO_COLOR`).

### `scan` — Executive Spend & Waste Summary

```bash
gitspend scan --days 30
gitspend scan --agent claude,codex --repo payments --json
```

Run `gitspend scan --days 30 --totals-json` for [seven numeric fields](docs/ARCHITECTURE.md#local-scan-totals-version-1). This local view omits repository names, file paths and session IDs. The detailed `--json` view can include all three.

### `repos` — Per-Repo & Per-Branch Attribution (`$/100 LOC`)

```bash
gitspend repos --days 30
```

### `waste` — Runaway Loops, Zero-Diff Spins & Cache-Miss Tax

Flags four deterministic inefficiency patterns with severity (`HIGH` / `MEDIUM`) and actionable tips:

1. **Tool Error Loop (`error_loop`)** — `MaxErrorStreak >= 4` or `ToolErrorCount >= 8`
2. **High-Cost Zero-Diff Spin (`zero_diff_burn`)** — `$1.50+` spend across `8+` turns with `0` lines added or removed
3. **Cache Miss Tax (`low_cache_hit`)** — `< 35%` prompt cache hit rate, at least 200,000 input and cache-read tokens combined, and at least $0.50 in spend
4. **Compaction / Abort Churn (`compaction_churn`)** — `2+` context compactions or aborted turns

```bash
gitspend waste --days 30
```

### `pr` — Pull Request & Branch Cost Attribution

Matches sessions in the target repository by branch, commit or overlap with the commit time window. Concurrent work can affect the estimate. Changed lines count additions plus deletions. If the Git diff reports zero lines, gitspend uses matched sessions' line counts instead.

```bash
gitspend pr --dir . --base main --markdown
```

### `tui` — Interactive Terminal Dashboard

Launches a 4-tab Bubble Tea dashboard (`Overview`, `Repos`, `Waste`, `Sessions`) with inline sparkbars, live `/` filtering, `Enter` signal inspection, `?` help overlay, and automatic `NO_COLOR` / narrow-terminal adaptation.

```bash
gitspend tui --days 30
```

### `serve` — Localhost Web Dashboard (`127.0.0.1`)

Starts an embedded, zero-CDN web dashboard bound strictly to localhost (`http://127.0.0.1:7420`).

```bash
gitspend serve --port 7420 --days 30
```

Run `gitspend serve --base main` from a feature branch to apply the same Git comparison as `gitspend pr --base main`. The dashboard uses only matching sessions. Preview the statement, try a budget and review estimated waste locally. Without `--base`, use the repository and branch selector for a branch estimate. The budget field simulates a limit and leaves CI settings unchanged.

### `export` — Client-Ready AI Spend Statements (Pro; free HTML `--preview`)

Generates strictly metadata-only client AI spend statements in `csv` (formula-injection safe), `markdown`, or standalone print-ready `html` (Save as PDF via browser print — not a tax-compliant invoicing system and not direct PDF generation). Totals and repository breakdowns are cent-rounded once so HTML, Markdown, and CSV reconcile identically.

- **Free HTML preview:** `--format html --preview` works without a Pro license on your real local metadata, rendering a prominent `PREVIEW — NOT FOR CLIENT BILLING` banner and watermark (on-screen and `@media print`). `--preview` is rejected for `csv` and `markdown`.
- **Final exports (Pro):** Unwatermarked `html`, `csv`, and `markdown` require a Pro license. The command exits with code **`3`** if the license is missing or invalid.
- **Date range vs `--days`:** `--from YYYY-MM-DD` and `--to YYYY-MM-DD` filter inclusive local calendar days (DST-safe) across full history and cannot be combined with an explicit `--days` flag.

```bash
# Free watermarked HTML preview (no Pro license required)
gitspend export --format html --preview --from 2026-06-01 --to 2026-06-30 \
  --issuer "Acme Studio" --client "Northwind" --invoice-id "STMT-2026-06" -o preview.html

# Pro CSV or Markdown client spend statement
gitspend export --format csv --from 2026-06-01 --to 2026-06-30 -o monthly-spend.csv

# Pro print-ready HTML client spend statement (Save as PDF from browser)
gitspend export --format html --from 2026-06-01 --to 2026-06-30 \
  --issuer "Acme Studio" --client "Northwind" --project "Checkout API" \
  --invoice-id "STMT-2026-06" --currency USD --markup 15 --include-waste -o northwind-statement.html
```

Flags: `--format csv|markdown|html`, `--from YYYY-MM-DD`, `--to YYYY-MM-DD`, `--client`, `--project`, `--issuer`, `--invoice-id`, `--currency` (default `USD`), `--markup` (0–1000%), `--include-waste`, `--preview` (`--format html` only), `-o` / `--output`, plus persistent `--repo`, `--agent`, `--days` (when `--from`/`--to` are omitted).

### `guard` — Budget & Runaway-Loop Gate for CI (Pro; free `--dry-run`)

Evaluates local sessions against spend, daily budget, waste percentage, and tool-error thresholds with deterministic process exit codes:

| Exit Code | Meaning |
| :---: | :--- |
| **`0`** | All configured thresholds passed (or `--dry-run` preview completed) |
| **`2`** | Policy limit breached (Pro enforcement mode only) |
| **`3`** | Pro license required, expired, revoked, deactivated, invalid, or machine-mismatched |
| **`1`** | Operational, flag-validation, or log-parsing error |

- **Free `--dry-run` preview:** Evaluates your real local logs and prints which limits would be breached (`DRY-RUN PREVIEW`), always exiting **`0`** on evaluation (`1` on invalid flags) so it cannot substitute for Pro enforcement in CI.
- **GitHub Actions:** The [workflow template](examples/github-actions/gitspend-guard.yml) pins each Linux archive's SHA-256. Update both digests when changing the version. Configure `GITSPEND_LICENSE_KEY` as described below. Certificate validation can contact the license service, including in CI.
- **Check the session count:** A fresh runner has none of your laptop's logs. Run the agent earlier in the same job or provide logs under `$HOME` on a trusted runner. The CLI can pass with zero matching sessions; the example workflow treats this as a configuration error. Never publish raw logs as CI artifacts.

```bash
# Free threshold preview (always exits 0 on evaluation)
gitspend guard --dry-run --max-daily 25 --max-session 10 --max-waste-pct 25 --max-errors 10 --repo payments-api

# Pro enforcement (exits 2 on policy breach, 3 on license error, 1 on operational error)
gitspend guard --max-daily 25 --max-session 10 --max-waste-pct 25 --max-errors 10 --repo payments-api
```

Flags: `--max-session <usd>`, `--max-daily <usd>`, `--max-waste-pct <pct>`, `--max-errors <int>`, `--dry-run`, plus persistent `--repo`, `--agent`, `--days`, `--json`, `--no-color`.

### `hook` — Claude Code `PreToolUse` Guard Hook (`install`/`run` Pro; `status`/`uninstall` free)

Installs, inspects, removes, and runs a Claude Code `PreToolUse` budget and tool-error guard hook in `~/.claude/settings.json`. **Currently supports Claude Code (`--agent claude`) only** — Codex CLI, OpenCode, and Gemini CLI hooks are not supported.

```bash
# Pro: install or update the Claude Code PreToolUse hook idempotently (preserves all other hooks/settings)
gitspend hook install --agent claude --max-session 10 --max-daily 25 --max-errors 10

# Free: inspect current hook installation and active limits
gitspend hook status --agent claude --json

# Free: remove only gitspend-managed entries from settings.json
gitspend hook uninstall --agent claude
```

(`gitspend hook run --agent claude ...` is invoked automatically by Claude Code on `PreToolUse` events; you do not need to run it manually.)

**Verified Claude Code hook behavior & documented limits:**
- **Event & intervention:** Registers on `PreToolUse` (`matcher: "*"`, default `timeout: 10`s) — never `Stop`. On policy breach, emits Claude Code's structured JSON (`continue: false` + `stopReason` and `hookSpecificOutput.permissionDecision: "deny"`) on `stdout` and exits `0`, which **denies the pending tool call and stops Claude's current turn**.
- **Does not kill the CLI process:** Interactive Claude Code sessions remain open for your next prompt.
- **Subagent & turn scope:** Inside a subagent, stops only that subagent (not the parent session). Fires only on tool calls — does not intercept pure text-only turns, `EndConversation`, `@`-file-mentions, or skill-injected shell commands.
- **Transcript flush timing:** Claude Code writes transcripts asynchronously and writes `cost-state` only on exit/resume boundaries, while `tool_result` errors appear after tool completion. Active-session spend is therefore estimated from incremental `assistant` token usage (plus post-`cost-state` deltas on resumed sessions) and error counts reflect previously completed tool calls.
- **Clean error separation & privacy:** Missing/invalid licenses exit `3` (empty `stdout`, `stderr` diagnostic) and corrupt/missing transcripts exit `1` (empty `stdout`, `stderr` diagnostic) — never misreported as a budget breach. Corrupt `settings.json` fails cleanly without modifying the file. Raw `tool_input`, `tool_response`, and `last_assistant_message` are never read, stored, or emitted.

### `pricing` — Catalog & Model Rate Lookup

[Weekly pricing builds](https://github.com/voidvenom/gitspend/actions/workflows/pricing.yml) fetch LiteLLM and OpenRouter, check the calculator rates and run tests against the new snapshot. The `pricing-candidate` artifact contains `catalog.json` and a list of added, changed and removed models. Review removals before replacing the embedded snapshot. These builds do not change installed copies or publish a CLI release.

The v0.4.1 binary includes **1,545 model rates** from LiteLLM (1,435) and OpenRouter (110). If gitspend has neither a reported cost nor a matching rate, it counts $0 for that usage. Check `Unpriced Models` before relying on a total. Unknown prices can understate spend.

A sync replaces the local snapshot; it does not merge missing models from the binary. Entries in `~/.config/gitspend/pricing.json` override both catalogs. The v0.4.1 binary includes Sonnet 5.6 and Opus 5.6 rates; check the matched source with `gitspend pricing show claude-sonnet-5-6`.

```bash
# Refresh your local snapshot when needed. Scans never download rates.
gitspend pricing sync

# Inspect exact per-1M rates and catalog source for a model identifier
gitspend pricing show claude-opus-5-5
gitspend pricing show codex-auto-review

# Browse catalog metadata and filter verified models
gitspend pricing list --query claude-sonnet-5 --limit 50
```

### `license` & `completion`

Polar automatically issues one `GSP-PRO` key after payment and sends a confirmation email. Sign in to the [Polar customer portal](https://polar.sh/voidvenom/portal) with the email you used at checkout to find your key.

[Install v0.4.1](#install) and run `gitspend version` to check which binary is on your `PATH`. Activate Pro online on each machine (up to five). Run the command below, then paste the key at the hidden prompt and press Enter.

```bash
gitspend license activate
```

Run `gitspend license status` to verify activation. The CLI saves a device-bound Ed25519 certificate in `~/.config/gitspend/license.json` by default. Short-lived certificates (72 hours or less) and certificates marked `require_online` need online validation. Other valid certificates can work offline when the server is unreachable. After a monthly renewal, run `gitspend license activate` again on the same machine to refresh the certificate without using another slot.

For automation, pipe your key from a secret manager to `gitspend license activate --key-stdin`. The CLI reads one line ending in a newline or EOF. Keep the key out of command arguments and shell history. If your secret manager mounts the key as a file, redirect that file to stdin.

```bash
gitspend license activate --key-stdin < /run/secrets/gitspend_activation_key
```

In CI, `GITSPEND_LICENSE_KEY` expects a **signed certificate token**, not the Polar activation key. It takes precedence over the local file. A device-bound token must match the runner's `machine_id`. For ephemeral runners, check with support about an unbound CI token.

Before retiring a device, run `gitspend license deactivate` to release its activation slot.

For billing or activation help, email [support@gitspend.dev](mailto:support@gitspend.dev).

```bash
# Generate shell completions
gitspend completion zsh > "${fpath[1]}/_gitspend"
gitspend version
```

---

## Custom Model Pricing Overrides

Create `~/.config/gitspend/pricing.json` to add unpriced models or override built-in per-1M-token USD rates (takes highest priority over synced and embedded catalogs):

```json
{
  "my-custom-model": {
    "input_per_1m": 2.50,
    "output_per_1m": 10.00,
    "cache_read_per_1m": 0.25,
    "cache_write_per_1m": 3.125
  }
}
```

---

## Free (MIT) vs Pro vs Team Sync

| Capability | Core (Free · MIT) | Pro ($29 one-time or $9/mo) | Team Sync (planned, not available) |
| :--- | :---: | :---: | :---: |
| 4-agent local scanning (`scan`, `repos`, `waste`, `pr`) | Yes | Yes | Yes |
| Interactive Bubble Tea TUI (`tui`) & localhost web UI (`serve`) | Yes | Yes | Yes |
| Custom `pricing.json`, `pricing sync/show/list`, & `--json` output | Yes | Yes | Yes |
| Free previews & inspection (`guard --dry-run`, watermarked HTML `export --format html --preview`, `hook status`/`uninstall`) | Yes | Yes | Yes |
| Final client-ready AI spend statements (`export` CSV, Markdown, print-ready HTML with `--from`/`--to`, `--issuer`, `--invoice-id`, `--client`, `--markup`) | — | Yes | Yes |
| Enforced `guard` policy gate (`exit 2`), GitHub Actions workflow template (`examples/github-actions/gitspend-guard.yml`), & Claude Code `PreToolUse` hook (`hook install --agent claude`) | — | Yes | Yes |
| Device activation (up to 5 machines) | — | Yes | Yes |
| Opt-in metadata sync, repo budget caps & Slack/Telegram alerts | — | — | Planned |

The one-time license includes 12 months of v1.x updates. Monthly subscriptions can be canceled in the [Polar customer portal](https://polar.sh/voidvenom/portal).

> [Compare plans](https://gitspend.dev/#pricing) or [activate a purchase](https://gitspend.dev/#checkout-pro). Try the free previews first. [Sales are final once a key is issued](https://gitspend.dev/#faq).

---

## Documentation

- [Architecture & Package Layout](docs/ARCHITECTURE.md)
- [GitHub Actions budget check](examples/github-actions/gitspend-guard.yml)
- [License and installation FAQ](https://gitspend.dev/#faq)
- [Report a bug](https://github.com/voidvenom/gitspend/issues) with your OS, `gitspend version` and a minimal example using invented data. Leave out logs, detailed reports and license keys.
- Support (billing or activation): [support@gitspend.dev](mailto:support@gitspend.dev)

## Development

```bash
make check        # CGO_ENABLED=0 vet + test, plus race detector tests
make lint         # golangci-lint run ./...
make gopls-check  # gopls diagnostics across all packages
make sync-pricing # Refresh embedded internal/pricing/catalog.json from LiteLLM + OpenRouter
```

## License

MIT — see [LICENSE](LICENSE).
