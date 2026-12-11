# diffcost

**Git-aware AI coding agent spend, PR diff attribution (`$/100 LOC`), and runaway-loop waste analyzer.**

Single pure-Go (`CGO_ENABLED=0`) static binary. Runs 100% locally on existing session logs with zero cloud proxies and zero prompt or source-code retention.

---

## Why `diffcost`?

Daily token counters tell you *"you spent $18 today"*. They cannot tell you:

- **Which Git repository, branch, or PR** actually burned that budget (`$/100 LOC`, `$/commit`).
- **How much spend vanished into stuck loops**: across 147 real local coding-agent sessions we analyzed, **26.9% of total spend ($95.81 of $355.78)** went to zero-diff spins ($69.60 across 7 sessions), compaction churn ($13.29), and tool error loops ($12.91), even with a 97.1% prompt-cache hit rate.
- **How Claude Code, Codex CLI, OpenCode, and Gemini CLI compare** side by side across your repositories, priced against **1,541 live-verified LiteLLM (1,431) + OpenRouter (110) models** with zero guessed fallback rates.

```text
$ diffcost scan --days 30
diffcost — Git-Aware AI Coding Spend & Waste Report (last 30 days)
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
  Tip: run `diffcost pricing sync` or add rates to ~/.config/diffcost/pricing.json
```

---

## Supported Agents & Log Accuracy

| Agent | Local Log Path | How `diffcost` Reads It |
| :--- | :--- | :--- |
| **Claude Code** | `~/.claude/projects/*/*.jsonl` | Prefers authoritative `cost-state` snapshots; deduplicates streaming `assistant` rows by `message.id` |
| **Codex CLI** | `~/.codex/sessions/**/*.jsonl` & `.jsonl.zst` | Uses `max` of cumulative `total_token_usage` and subtracts `cached_input_tokens` from `input_tokens` so cached reads are never double-billed |
| **OpenCode** | `~/.local/share/opencode/opencode.db` | Pure-Go read-only SQLite (`?mode=ro&_pragma=busy_timeout(2000)`), merging `session_v2` and `session` without duplicates |
| **Gemini CLI** | `~/.gemini/tmp/*/chats/*.json` | Extracts session token counters, model IDs, and error/turn metadata |

---

## Privacy Guarantee

`diffcost` is **metadata-only by construction**:

- Parsers read only timestamps, working directories, branch names, model IDs, numeric token/cost counters, diff line counts, and tool-error counts.
- Raw prompt text, assistant responses, source file contents, and API keys are never stored, printed, or transmitted.
- `diffcost serve` binds exclusively to `127.0.0.1` with strict `Content-Security-Policy`, `X-Frame-Options: DENY`, and `X-Content-Type-Options: nosniff` headers and zero external CDN calls.
- OpenCode databases open strictly read-only.

---

## Install

### Option 1: Install via Go (1.27+)

```bash
go install github.com/voidvenom/diffcost/cmd/diffcost@latest
```

### Option 2: Build from Source (`CGO_ENABLED=0`)

```bash
git clone https://github.com/voidvenom/diffcost.git
cd diffcost
make build
./diffcost scan --days 30
```

### Option 3: Prebuilt Static Binaries

Download single-file `CGO_ENABLED=0` archives (`linux`, `darwin`, `windows` for `amd64` / `arm64`) with `checksums.txt` from [GitHub Releases](https://github.com/voidvenom/diffcost/releases).

---

## CLI Reference

All analysis commands accept persistent filter flags:
`--days <n>` (`30` default, `0` = all history) · `--agent <all|claude|codex|opencode|gemini>` (comma-separated) · `--repo <substring>` · `--json` · `--no-color` (also respects `NO_COLOR`).

### `scan` — Executive Spend & Waste Summary

```bash
diffcost scan --days 30
diffcost scan --agent claude,codex --repo payments --json
```

### `repos` — Per-Repo & Per-Branch Attribution (`$/100 LOC`)

```bash
diffcost repos --days 30
```

### `waste` — Runaway Loops, Zero-Diff Spins & Cache-Miss Tax

Flags four deterministic inefficiency patterns with severity (`HIGH` / `MEDIUM`) and actionable tips:

1. **Tool Error Loop (`error_loop`)** — `MaxErrorStreak >= 4` or `ToolErrorCount >= 8`
2. **High-Cost Zero-Diff Spin (`zero_diff_burn`)** — `$1.50+` spend across `8+` turns with `0` lines added or removed
3. **Cache Miss Tax (`low_cache_hit`)** — `< 35%` prompt cache hit rate over `200K+` input tokens
4. **Compaction / Abort Churn (`compaction_churn`)** — `2+` context compactions or aborted turns

```bash
diffcost waste --days 30
```

### `pr` — Pull Request & Branch Cost Attribution

Correlates local sessions with the target Git branch diff and prints either a terminal summary or a paste-ready GitHub PR Markdown comment.

```bash
diffcost pr --dir /path/to/repo --base main --markdown
```

### `tui` — Interactive Terminal Dashboard

Launches a 4-tab Bubble Tea dashboard (`Overview`, `Repos`, `Waste`, `Sessions`) with inline sparkbars, live `/` filtering, `Enter` signal inspection, `?` help overlay, and automatic `NO_COLOR` / narrow-terminal adaptation.

```bash
diffcost tui --days 30
```

### `serve` — Localhost Web Dashboard (`127.0.0.1`)

Starts an embedded, zero-CDN web dashboard bound strictly to localhost (`http://127.0.0.1:7420`).

```bash
diffcost serve --port 7420 --days 30
```

### `export` — Client & Team Billing Statements

Generates strictly metadata-only spend statements in `csv` (formula-injection safe), `markdown`, or standalone print/PDF-ready `html` (`Print -> Save as PDF`).

```bash
# Basic CSV or Markdown export
diffcost export --format csv --days 30 -o monthly-spend.csv

# Branded client billing HTML statement (save as PDF from browser)
diffcost export --format html --client "Acme Corp" --project "Checkout API" \
  --currency USD --markup 15 --include-waste -o acme-invoice.html
```

Flags: `--format csv|markdown|html`, `--client`, `--project`, `--currency` (default `USD`), `--markup` (0–1000%), `--include-waste`, `-o` / `--output`.

### `guard` — Budget & Runaway-Loop Gate for CI / Agent Hooks

Evaluates local sessions against spend, waste, and error thresholds. Exits **`0`** on pass, **`2`** on policy violation, and **`1`** on runtime error—ready for CI checks or Claude Code / Codex hooks.

```bash
diffcost guard --max-daily 25 --max-session 10 --max-waste-pct 25 --max-errors 10 --repo payments-api
```

Flags: `--max-session <usd>`, `--max-daily <usd>`, `--max-waste-pct <pct>`, `--max-errors <int>`, plus persistent `--repo`, `--agent`, `--days`, `--json`.

### `pricing` — Live Verified Catalog & Model Rate Lookup

`diffcost` embeds **1,541 live-verified model rates** synced from LiteLLM (`1,431` models) and OpenRouter (`110` additional models). Models without a verified public rate (such as `codex-auto-review`) are never guessed—they report `$0.00` (`unknown`) under `Unpriced Models` in `scan` output.

Lookup precedence: `~/.config/diffcost/pricing.json` (`override`) → `~/.config/diffcost/catalog.json` (user synced cache) → embedded `catalog.json`.

```bash
# Refresh ~/.config/diffcost/catalog.json from live LiteLLM + OpenRouter feeds
diffcost pricing sync [--out <path>] [--json]

# Inspect exact per-1M rates and catalog source for a model identifier
diffcost pricing show claude-opus-5-5
diffcost pricing show codex-auto-review

# Browse catalog metadata and filter verified models
diffcost pricing list --query claude-sonnet-5 --limit 50
```

### `license` & `completion`

```bash
# Inspect local offline Ed25519 license state (reads DIFFCOST_LICENSE_KEY or ~/.config/diffcost/license.json)
diffcost license status

# Generate shell completions
diffcost completion zsh > "${fpath[1]}/_diffcost"
diffcost version
```

---

## Custom Model Pricing Overrides

Create `~/.config/diffcost/pricing.json` to add unpriced models or override built-in per-1M-token USD rates (takes highest priority over synced and embedded catalogs):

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

| Capability | Core (Free · MIT) | Pro ($29 one-time or $9/mo) | Team Sync ($29–$49/mo per team) |
| :--- | :---: | :---: | :---: |
| 4-agent local scanning (`scan`, `repos`, `waste`, `pr`) | Yes | Yes | Yes |
| Interactive Bubble Tea TUI (`tui`) & localhost web UI (`serve`) | Yes | Yes | Yes |
| Custom `pricing.json` & `--json` output | Yes | Yes | Yes |
| Basic CSV / Markdown export & local `guard` evaluation | Yes | Yes | Yes |
| Branded client HTML/PDF invoices (`--client`, `--project`, `--markup`) | — | Yes | Yes |
| Commercial CI / GitHub Action guard templates & offline Ed25519 key | — | Yes | Yes |
| Encrypted numeric-only team sync, repo budget caps & Slack/Telegram alerts | — | — | Phase 2 |

> See [docs/PRICING.md](docs/PRICING.md) for packaging rationale and offline Ed25519 licensing details.

---

## Documentation

- [Architecture & Package Layout](docs/ARCHITECTURE.md)
- [Pricing, Packaging & VPS License Spec](docs/PRICING.md)
- [14-Day Launch Playbook](docs/LAUNCH.md)
- [4-Week Product Roadmap](docs/ROADMAP.md)

## Development

```bash
make check        # CGO_ENABLED=0 vet + test, plus race detector tests
make lint         # golangci-lint run ./...
make gopls-check  # gopls diagnostics across all packages
make sync-pricing # Refresh embedded internal/pricing/catalog.json from LiteLLM + OpenRouter
```

## License

MIT — see [LICENSE](LICENSE).
