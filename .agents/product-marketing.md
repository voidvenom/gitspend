# Product Marketing Context

**Document version:** v2
**Last updated:** 2026-12-11

## Product Overview
**One-liner:** Git-aware AI coding agent cost, PR diff attribution (`$/100 LOC`), and runaway-loop waste analyzer in a single pure-Go binary.
**What it does:** `diffcost` scans local session logs from Claude Code, Codex CLI (`.jsonl` and `.jsonl.zst`), OpenCode (read-only SQLite), and Gemini CLI on your machine. It correlates spend with Git repositories, branches, commits, and line diffs (`$/100 LOC`, `$/commit`), and flags wasted dollars burned in tool-error loops, high-cost zero-diff spins, prompt-cache misses, and compaction churn.
**Product category:** Local Developer FinOps / AI Coding Agent Cost & Efficiency CLI
**Product type:** Open-core developer CLI, TUI, and local web dashboard (MIT core CLI; paid Pro desktop/CI license & Team Sync SaaS)
**Business model:** Open-core indie software. MIT-licensed CLI core is free forever. Pro ($29 one-time or $9/mo) unlocks branded client/invoice exports (`diffcost export`), automated budget/runaway-loop guard hooks (`diffcost guard`), and model efficiency reporting. Team Sync ($29–$49/mo per team, Phase 2) aggregates anonymized numeric-only metrics across teams with Slack/Telegram alerts.

## Target Audience
**Target companies:** Freelance software engineers, boutique dev agencies billing clients, and small-to-mid-sized engineering teams (2–30 devs) heavily using terminal coding agents.
**Decision-makers:** Individual staff/senior engineers, technical founders, freelance consultants, and engineering leads / CTOs at small shops.
**Primary use case:** Understanding which repository or pull request is burning AI coding budget, catching silent runaway loops before an API bill spikes, and generating defensible client billing breakdowns.
**Jobs to be done:**
- Prove where AI coding spend went by mapping tokens to shipped Git repos, branches, and PR diffs (`$/100 LOC`).
- Spot and stop runaway coding-agent failure loops and zero-diff spins before they burn $5–$20 per session.
- Pass through or justify AI agent spend to clients with clean, audit-ready CSV/HTML/PDF cost reports.
- Compare real cost efficiency (`$/100 LOC` and cache hit rate) across Claude Code, Codex CLI, OpenCode, and Gemini CLI on real codebases.
**Use cases:**
- Solo developer reviewing the last 30 days across all 4 coding agents in `diffcost tui` or `diffcost serve`.
- Freelancer or agency exporting a monthly client invoice breakdown (`diffcost export --format html --client ... --markup ...`) to save as PDF.
- Engineer attaching `diffcost pr --markdown` to a pull request to track AI cost per 100 changed lines.
- Developer wiring `diffcost guard --max-daily 25 --max-waste-pct 30` into agent hooks or CI to halt spend spikes automatically.

## Personas
| Persona | Cares about | Challenge | Value we promise |
|---------|-------------|-----------|------------------|
| **Power-User Solo Dev** (User & Buyer) | Not wasting $100+/mo on silent loops and bad prompt caching | `ccusage` says "$380 this month" with no clue which repo burned it or why | Shows exact repo/branch spend, flags zero-diff spins and error loops, compares Claude vs Codex vs Gemini |
| **Freelance Dev / Agency Owner** (Buyer) | Passing AI coding costs to clients without leaking source code | Clients question vague "AI tooling" line items; raw logs contain sensitive client repo paths and prompts | Exports clean, metadata-only client billing sheets (CSV/Markdown/print-ready HTML/PDF) with optional markup |
| **Tech Lead / Small-Team CTO** (Champion & Financial Buyer) | Preventing runaway loop bills across 5–25 devs without SaaS security review | Cloud LLM proxies force prompt routing through third-party servers and require SOC 2 reviews | Zero-proxy, `127.0.0.1`-only local inspection; PR attribution (`$/100 LOC`) and exit-code `2` budget guards in CI/hooks |

## Problems & Pain Points
**Core problem:** Coding-agent costs feel unpredictable because existing counters measure raw token volume instead of engineering output or failure waste.
**Why alternatives fall short:**
- Basic token counters (`ccusage`, `phuryn/claude-usage`) tell you total daily dollars for one tool, leaving you blind to which branch or PR drove the spend and whether the agent actually wrote code or spun in an error loop.
- Cloud LLM proxies and enterprise FinOps tools (Helicone, Langfuse, Datadog LLM Observability) require routing sensitive source code and prompts through external servers or SDK wrappers, which developers refuse to install on local coding CLIs.
- Provider billing dashboards show aggregate monthly invoices days after the fact, with zero breakdown by Git repo, branch, or coding agent.
**What it costs them:** In our live-verified 147-session multi-agent benchmark (using 1,541 verified LiteLLM + OpenRouter model prices, zero guessed rates), **26.9% of spend ($95.81 of $355.78)** went to zero-diff spins ($69.60 across 7 sessions), compaction churn ($13.29), and tool error loops ($12.91), before counting unbilled freelance token spend.
**Emotional tension:** Frustration when a $15 session ends with `0` lines committed after 30 turns of fighting a failing test, plus anxiety about opening Anthropic/OpenAI billing at month-end or justifying AI tooling expenses to a client.

## Competitive Landscape
**Direct:** `ccusage` (19.8k GitHub stars) and `phuryn/claude-usage` — popular token/cost counters. They fall short because they focus on raw daily/session token totals (primarily Claude Code), without Git repo/branch/PR diff attribution (`$/100 LOC`), multi-agent coverage across Codex `.jsonl.zst` + OpenCode SQLite + Gemini CLI, or runaway-loop waste detection.
**Secondary:** Cloud LLM gateways and observability platforms (Helicone, Langfuse, Braintrust, Datadog) — fall short because they act as hosted proxies/telemetry pipelines that intercept prompts, require account setup, and cannot retroactively analyze existing local `~/.claude`, `~/.codex`, `~/.local/share/opencode`, and `~/.gemini` logs.
**Indirect:** Provider web billing consoles (`console.anthropic.com`, `platform.openai.com`) and manual spreadsheets — fall short because they mix all projects into a single invoice line, update on a delay, and never correlate tokens to Git diffs.

## Differentiation
**Key differentiators:**
- **Git & PR Diff Attribution (`$/100 LOC`):** Maps session timestamps and working directories directly to Git repositories, branches, commit windows, and PR diffs (`diffcost pr --markdown`).
- **Deterministic Runaway-Loop & Waste Engine:** Quantifies four concrete failure modes locally—`Tool Error Loop` (`error_loop`), `High-Cost Zero-Diff Spin` (`zero_diff_burn`), `Cache Miss Tax` (`low_cache_hit`), and `Compaction / Abort Churn` (`compaction_churn`)—with actionable remediation tips.
- **4-Agent Unified Coverage in Pure Go:** Single `CGO_ENABLED=0` static binary covering Claude Code, Codex CLI (`.jsonl` + `.jsonl.zst`), OpenCode (read-only SQLite), and Gemini CLI.
- **Strict Metadata-Only Privacy Architecture:** Never stores, prints, or transmits raw prompt bodies, source code, or API keys; local web UI binds strictly to `127.0.0.1`.
**How we do it differently:** Instead of inserting an invasive network proxy between your CLI and the LLM provider, `diffcost` reads the local session logs your coding agents already write, deduplicates streaming chunks accurately (preferring `cost-state` snapshots and subtracting cached reads from Codex cumulative counters), and cross-references local Git history.
**Why that's better:** Developers get instant answers across weeks of existing history in under 3 seconds (`./diffcost scan --days 30`) with zero configuration, zero runtime dependencies, and zero risk of leaking proprietary code.
**Why customers choose us:** They move from "I spent $18 today" to "Branch `feat/checkout` cost $4.10 per 100 LOC on Opus, while a single stuck Codex session burned $12.40 with zero diff lines—and here is the PDF client invoice + guard hook to stop it next time."

## Objections
| Objection | Response |
|-----------|----------|
| "I already use `ccusage` or Anthropic's billing page." | Token counters tell you total daily spend. `diffcost` tells you which Git repo, branch, and PR burned it (`$/100 LOC`), compares Claude Code + Codex + OpenCode + Gemini side by side, and flags zero-diff spins and error loops automatically. |
| "I don't want another tool reading my proprietary prompts or code." | `diffcost` is metadata-only by construction: parsers discard prompt text and file contents, `opencode.db` opens read-only, the binary runs offline with zero telemetry, and `diffcost serve` binds only to `127.0.0.1`. You can audit the entire Go codebase under MIT. |
| "I pay a flat $20–$200/mo subscription (Claude Max / ChatGPT Pro), not API tokens." | `diffcost` still tracks API-equivalent spend per repo, cache efficiency, and runaway loops so you know which tasks blow through rate limits, which agent wastes your quota on zero-diff retries, and what each project would cost if billed to a client or moved to API keys. |
| "Why pay $29 for Pro if the CLI is MIT?" | Everything a developer needs for local inspection (`scan`, `repos`, `waste`, `pr`, `tui`, `serve`) is free forever under MIT. Pro pays for itself on a single saved runaway loop or one billed client invoice via branded CSV/HTML/PDF client reports and automated `diffcost guard` budget hooks. |

**Anti-persona:**
- Enterprise platform teams demanding centralized prompt-text archiving, PII redaction proxies, or SOC 2 Type II SaaS monitoring across 500+ seats on day one.
- Casual single-chat web UI users (`claude.ai` / `chatgpt.com` browser-only) who never run local terminal coding agents or Git repositories.

## Switching Dynamics
**Push:** Opening a $300+ monthly API/coding-agent bill with no idea which repo or branch caused it; watching an agent burn 30 turns failing tests with zero shipped diff; hitting subscription rate limits mid-sprint; clients pushing back on unitemized "AI development" charges.
**Pull:** Running one static binary and seeing per-repo `$/100 LOC`, agent-by-agent comparison, and an exact dollar figure on wasted error loops in < 3 seconds, plus 1-command client invoice exports and budget guard hooks.
**Habit:** Running `ccusage` in a terminal alias, checking provider web consoles at the end of the month, or guessing project AI costs when invoicing clients.
**Anxiety:** Worrying that a local cost analyzer will exfiltrate prompts/secrets, slow down their machine with Node/Python dependencies, or miscount cached tokens (double-counting Codex or Claude streaming chunks).

## Customer Language
**How they describe the problem:**
- "Claude burned $14 while stuck fixing the same failing import loop."
- "I have no idea how much this feature branch actually cost across Claude Code and Codex."
- "I'm burning through my Max quota / API credits and half of it is context compaction or zero-diff wandering."
- "How do I bill a client fairly for AI token usage without sending them raw chat logs?"
**How they describe us:**
- "ccusage, but Git-aware and catches runaway loops."
- "Shows $/100 LOC and how much money an agent wasted spinning."
- "Single Go binary, zero cloud, works on Claude Code, Codex, OpenCode, and Gemini logs."
**Words to use:** Git-aware, $/100 LOC, zero-diff spin, tool error loop, cache-miss tax, compaction churn, metadata-only, pure Go (`CGO_ENABLED=0`), single binary, audit-ready, runaway loop.
**Words to avoid:** AI-powered FinOps platform, holistic observability, next-gen developer intelligence, seamless telemetry, unlock insights, game-changer, enterprise-grade.
**Glossary:**
| Term | Meaning |
|------|---------|
| `$/100 LOC` | Total attributed AI spend divided by `(lines_added + lines_removed) / 100` for a repo, branch, or PR |
| `Zero-Diff Spin` | A high-cost session ($1.50+, 8+ turns) that ends with `0` lines added or removed (`zero_diff_burn`) |
| `Tool Error Loop` | Consecutive or high-volume tool execution failures (`MaxErrorStreak >= 4` or `ToolErrorCount >= 8`) burning tokens without progress |
| `Cache Miss Tax` | Low prompt-cache hit ratio (`< 35%` over `200K+` input tokens), inflating input token cost (`low_cache_hit`) |
| `Compaction Churn` | Repeated context compactions or aborted turns (`>= 2`) causing redundant context re-ingestion (`compaction_churn`) |

## Brand Values
Each value: a short sayable phrase, one sentence of meaning, and what it costs us.

**1. Your prompts never leave your disk.**
We read only structural metadata (timestamps, paths, branch names, model IDs, numeric token counts, diff line counts, and error counts) and keep every scan on `127.0.0.1`.
*Costs us:* We cannot offer hosted prompt replay, server-side LLM quality grading, or cloud log search.

**2. Measure shipped diffs, not raw token vanity.**
A coding agent's real cost is dollars per 100 changed lines (`$/100 LOC`) and dollars lost in stuck loops, never a raw daily token counter.
*Costs us:* Complex Git commit-window attribution across worktrees and branches instead of a quick one-file JSON sum.

**3. One static Go binary, zero runtime tax.**
You download one `CGO_ENABLED=0` executable and run it against existing local logs without installing Node, Python, Docker, or a background daemon.
*Costs us:* We build pure-Go parsers, TUI widgets, SQLite readers, and HTML/SVG dashboards by hand instead of wrapping heavy JS or Python ecosystems.

**4. Useful for free, paid when it makes or saves you real money.**
Core local attribution, waste detection, TUI, and web UI stay MIT-licensed forever; Pro charges only for client billing exports, automated CI/hook guards, and commercial team sync.
*Costs us:* Solo developers who only want local terminal visibility never have to pay us a cent.

**Where each one is enforced:**
1. Privacy & metadata-only invariant: `internal/model/types.go` (`Session` struct comments and fields), `internal/parser/*.go`, `internal/web/server.go` (`127.0.0.1` bind + strict CSP headers), `AGENTS.md`.
2. Git & PR attribution + waste math: `internal/gitattr/gitattr.go`, `internal/waste/detector.go`, `internal/report/report.go`.
3. Pure-Go zero-runtime constraint: `go.mod`, `Makefile` (`CGO_ENABLED=0`), `.goreleaser.yaml`.
4. MIT open-core boundary: `LICENSE` (MIT), `docs/PRICING.md`, `internal/license/`.

## Brand Voice
| Attribute | Means | Doesn't mean | Example line |
|-----------|-------|--------------|--------------|
| **Engineer-to-engineer** | Concrete numbers, file paths, flags, and tradeoffs stated plainly | Jargon-heavy or cold | "`diffcost` reads local logs, ties spend to Git branches (`$/100 LOC`), and flags zero-diff spins." |
| **Blunt about waste** | Calls out stuck loops, cache misses, and token burn in exact USD | Preachy about how devs prompt | "7 sessions spent $69.60 across 8+ turns each with 0 lines changed." |
| **Privacy-literal** | Names the exact files read and fields discarded | Vague "enterprise security" claims | "Opens `opencode.db` read-only and never stores prompt text or source bodies." |
| **Restrained on hype** | Lets terminal output, PR markdown, and real benchmark data sell the tool | Superlatives, exclamation marks, or SaaS slogans | "Single `CGO_ENABLED=0` binary. Scans 147 sessions in 1.81 seconds." |

**Tone by context:**
- Support: Direct diagnostics, exact CLI flags, and honest edge-case limits (e.g. Claude `cost-state` vs Codex cumulative `total_token_usage`).
- Launch: Empirical data first ("We scanned 147 real coding-agent sessions..."), zero puffery, plain explanation of MIT vs Pro.
- Errors: State what failed, which file or Git command caused it, and the exact flag or fix.
- Sales: Show the math—one prevented $15 runaway loop or one billed client invoice covers the $29 Pro license.
- Social: Short observations with real terminal screenshots, exact `$` figures, and zero hashtags/emoji clutter.

**Terms we own:** `$/100 LOC`, `Zero-Diff Spin`, `Tool Error Loop`, `Cache Miss Tax`, `Compaction Churn`, `Metadata-Only`.
**Never use (and why):** "All-in-one platform" (hides that we are a focused CLI/TUI/local dashboard); "AI-powered" (we are deterministic Go parsers and rules—zero LLM calls); "Seamless" / "Revolutionary" / "Unlock" (marketing slop engineers ignore immediately); "Observability suite" (sounds like a heavy SaaS proxy).

## Proof Points
**Metrics:**
- Live-verified 30-day multi-agent benchmark (147 local sessions across Claude Code, Codex CLI, OpenCode; 38 repos, 81 branches; priced against 1,541 verified LiteLLM + OpenRouter models with zero guessed fallback rates): **$355.78 total spend**, **$95.81 estimated waste (26.9%)**, **57,114 lines changed (`+49,641 / -7,473`)**, **$0.62/100 LOC**, **97.1% cache hit rate** (1.37B cache-read / 1.42B total tokens).
- Waste composition (10 flagged sessions): **Zero-diff spins ($69.60 across 7 sessions, 19.6% of spend)**, **compaction churn ($13.29, 3.7%)**, and **tool error loops ($12.91 across 3 sessions, 3.6%)**; productive spend totaled **$259.97 (73.1%)**.
- Agent split: Claude Code (69 sessions, $232.20 spend, $29.99 waste, 697.8M tokens), Codex CLI (73 sessions, $123.58 spend, $65.82 waste, 640.0M tokens), OpenCode (5 sessions, $0.00 spend, 83.4M tokens).
- Scans 147 sessions across multi-MB `.jsonl`, `.jsonl.zst`, and SQLite logs in **`1.81s`** locally, and reports unpriced models (`codex-auto-review`) honestly as `unknown`.
**Customers:** `[NEED: early-adopter user logos and named customer stories post-launch]`
**Testimonials:** `[NEED: real developer quotes from Show HN / beta testers post-launch]`
**Value themes:**
| Theme | Proof |
|-------|-------|
| Catch silent runaway waste | 26.9% ($95.81 / $355.78) of real coding-agent spend flagged across zero-diff spins ($69.60), compaction churn ($13.29), and tool error loops ($12.91) |
| Prove shipping efficiency | Exact `$/100 LOC` ($0.62/100 LOC aggregate) and branch-level attribution across 38 repos and 81 branches |
| Multi-agent + verified pure-Go speed | Unified Claude Code + Codex CLI + OpenCode + Gemini CLI in `1.81s` using 1,541 live-verified LiteLLM/OpenRouter model rates |

## Goals
**Business goal:** Convert open-source CLI/TUI adopters into Pro indie/agency buyers ($29 one-time or $9/mo) to hit initial commercial validation ($500–$1,500 first-month Pro revenue) on $0/mo infrastructure (Cloudflare Pages + Oracle 1 GB Free Tier VPS), then layer Team Sync ($29–$49/mo) on Hetzner (~€4–€5/mo).
**Conversion action:** Run `diffcost` locally (install / build from GitHub), inspect personal waste score, then purchase a Pro license via Merchant of Record checkout (Polar.sh / Lemon Squeezy) to unlock branded client billing exports (`diffcost export`) and automated runaway-loop guard hooks (`diffcost guard`).
**Current metrics:** Pre-launch v0.1; 0 external paying customers yet; live-verified empirical dataset established (147 sessions / $355.78 spend / 26.9% waste).

## Learnings
*Decisions and tested lessons. Newest first. Keep it to about 20 active entries.*
| Date | Learning | Evidence | Applies to | Status |
|------|----------|----------|------------|--------|
| 2026-12-11 | Even at 97.1% prompt-cache hit rates, zero-diff spins and error loops still drive 26.9% of spend | Live-verified 147-session multi-agent local scan ($95.81 / $355.78 waste; $69.60 zero-diff burn; 1,541 verified models) | Launch narrative, Landing Hero, HN post | active |

## Changelog
*Newest first. One line per revision: what changed and why.*
- v2 (2026-12-11) — Replaced pre-sync guessed pricing metrics with live-verified LiteLLM/OpenRouter catalog metrics (147 sessions, $355.78 spend, $95.81 / 26.9% waste, $0.62/100 LOC, 1.81s scan).
- v1 (2026-12-11) — Initial context derived from `diffcost` codebase, architecture/roadmap docs, and anonymized aggregate local benchmarks.
