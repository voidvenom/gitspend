# `gitspend` 14-Day Launch Playbook

**Goal:** Validate demand with developers, ship clean public releases across Hacker News, Reddit, and X, and convert early power users and freelancers into Pro licenses (`$29` one-time).
**Positioning source:** [`.agents/product-marketing.md`](../.agents/product-marketing.md)
**Pricing & checkout spec:** [`docs/PRICING.md`](PRICING.md)

---

## 1. Readiness Gate (SLC Check)

Before announcing publicly, confirm the build clears the Simple, Lovable, Complete bar:

- [ ] **Binary & release artifacts:** `CGO_ENABLED=0` GoReleaser archives (`linux`, `darwin`, `windows` for `amd64`/`arm64`) + `checksums.txt` live on GitHub Releases.
- [ ] **All 5 smoke paths green:** `scan`, `repos`, `waste`, `pr --markdown`, `tui`, `serve`, `export`, `guard`, and `license status` tested on fresh local logs and synthetic fixtures.
- [ ] **Static landing page & checkout live:** `web-landing/index.html` deployed on Cloudflare Pages (`gitspend.dev`) with working MoR checkout URL (Polar.sh / Lemon Squeezy) and `/v1/waitlist` target.
- [ ] **Oracle 1 GB VPS license API healthy:** `/healthz` returns `200 OK`, `/v1/webhooks/mor` verified in MoR sandbox mode, swapfile + R2 backup active.
- [ ] **Privacy & leak audit complete:** Zero private repository names, client paths, or tokens appear in README screenshots, demo GIFs, blog charts, or launch posts.
- [ ] **Support & rollback ready:** Dedicated support email (`support@gitspend.dev` or GitHub Issues template) monitored; previous binary release tagged as rollback target.

---

## 2. Channel Strategy (ORB Framework)

| Layer | Channels | Role |
| :--- | :--- | :--- |
| **Owned** | `gitspend.dev` (Cloudflare Pages), GitHub Repo (`README.md`), Empirical Blog Post, Team Sync Waitlist (`/v1/waitlist`) | Long-term home where every post points; captures CLI installs, Pro purchases, and Team Sync emails |
| **Rented** | Hacker News (`Show HN`), `r/ClaudeAI`, `r/golang`, `r/selfhosted`, X | High-intent initial distribution bursts; every post links back to GitHub or the empirical blog post |
| **Borrowed** | Go Weekly / Console.dev / Changelog / Indie AI coding newsletters | Post-launch week 2 outreach once GitHub stars and HN discussion establish social proof |

---

## 3. 14-Day Execution Calendar

| Day | Focus | Concrete Actions | Success Signal |
| :--- | :--- | :--- | :--- |
| **Day 1** | Build & Privacy Audit | Run full test suite (`make check`, `make lint`), verify `CGO_ENABLED=0` builds, audit all files for zero leaked local paths. | 0 lint/test failures |
| **Day 2** | Demo Assets & Fixtures | Build an isolated synthetic `$HOME` fixture (`acme/payments-api`, `acme/checkout-worker`) and record the 30-second terminal GIF (`vhs`) + crisp TUI/Web UI screenshots. | Clean <4 MB GIF + 3 screenshots |
| **Day 3** | Infra & Checkout Dry Run | Deploy `web-landing/index.html` to Cloudflare Pages. Test Polar.sh / Lemon Squeezy `$29` test checkout -> Oracle VPS webhook -> save signed `gs1.<payload>.<sig>` token -> verify `gitspend license status`. | End-to-end test purchase passes |
| **Day 4** | Soft Alpha (5–10 Devs) | Send binary to 5–10 dev friends using Claude Code / Codex CLI. Ask them to paste their anonymized `WasteRatio` and fix any parser path edge cases on macOS/Linux/Windows. | 5+ external runs, parser bugs fixed |
| **Day 5** | Tag `v0.1.0` & Blog | Tag `v0.1.0` via GoReleaser, publish empirical blog post (*"We analyzed 147 real coding-agent sessions: 26.9% of spend went to zero-diff spins and loops"*), verify all links load fast on mobile & desktop. | Release + blog live |
| **Day 6** | **Primary Drop: Show HN + X** | Post `Show HN` at **14:00 UTC** (09:00 US ET, Tue–Thu window). Post founder first comment immediately. Publish X launch thread 30 minutes later linking the blog post & GitHub. Stay online 6 hours answering every comment. | Sustained front-page discussion |
| **Day 7** | **`r/ClaudeAI` Drop** | Post empirical breakdown + CLI check-in on `r/ClaudeAI` (lead with the 26.9% waste data and invite users to test their own `~/.claude` logs). | Organic user waste % replies |
| **Day 8** | **`r/golang` Drop** | Share Go engineering post on `r/golang` covering `CGO_ENABLED=0`, `modernc.org/sqlite` read-only mode, `zstd` streaming, `ReadBytes('\n')` vs `bufio.Scanner`, and Bubble Tea. | Code/architecture feedback |
| **Day 9** | **`r/selfhosted` Drop** | Post privacy-first localhost tool breakdown on `r/selfhosted` (`127.0.0.1` bind, zero cloud proxy, metadata-only design). | Self-hoster adoption |
| **Day 10** | Fast-Follow Patch (`v0.1.1`) | Fix top parser requests, Windows/macOS path edge cases, or model pricing additions surfaced from HN & Reddit threads. Ship `v0.1.1` release. | Shipped < 72h after feedback |
| **Day 11** | PR Workflow & Pro Demo | Publish short clip showing `gitspend pr --markdown` in a GitHub PR + `gitspend export --format html` PDF invoice sheet + `gitspend guard` exit code `2` hook. | Pro feature clicks |
| **Day 12** | Newsletter & Curated Outreach | Submit to *Go Weekly*, *Console.dev*, *TLDR Dev*, and *Hacker News* follow-ups with real `v0.1.1` improvements and launch numbers. | 2+ newsletter submissions |
| **Day 13** | Conversion & Pricing Audit | Review Cloudflare Pages analytics, checkout drop-offs, and common user questions. Update FAQ in `README.md` and `web-landing/index.html`. | Friction points logged |
| **Day 14** | Launch Retrospective | Log real metrics (stars, installs, Pro licenses sold, top objections) into `.agents/product-marketing.md` `Learnings` table. Plan Week 3 Homebrew/Scoop/AUR packaging. | `Learnings` updated |

---

## 4. Copy-Ready Launch Drafts (Zero AI Slop)

> **Rule before posting:** Verify every link works, keep tone matter-of-fact, and never exaggerate numbers. All stats below match the live-verified 1,541-model catalog benchmark (`147 sessions / $355.78 spend / $95.81 waste = 26.9%`).

### A. Show HN

**Title options (pick one, <= 80 chars):**
1. `Show HN: Gitspend – Git-aware AI coding spend and loop-waste analyzer (Go)` *(74 chars — recommended)*
2. `Show HN: Gitspend – Attribute Claude/Codex spend to Git PRs and loop waste` *(74 chars)*

**First comment (post immediately after submitting):**
> Hey HN, I built `gitspend` because token counters like `ccusage` told me I spent ~$355 last month, while leaving me completely blind to which Git repository, branch, or stuck loop actually burned it.
>
> It is a single pure-Go (`CGO_ENABLED=0`) binary that reads local logs from Claude Code (`~/.claude/projects/*/*.jsonl`), Codex CLI (`.jsonl` and `.jsonl.zst`), OpenCode (read-only `opencode.db`), and Gemini CLI (`~/.gemini/tmp/*/chats/*.json`).
>
> A few design choices I spent time getting right:
>
> 1. **Metadata-only, zero prompt retention:** Parsers read timestamps, working directories, branch names, model IDs, token counts, diff line counts, and tool-error counts. Prompt bodies and source files are discarded on read. The optional web UI (`gitspend serve`) binds only to `127.0.0.1` with strict CSP headers.
> 2. **Deduplicating messy agent logs:** Claude Code streams multiple chunks per `message.id`, and Codex emits cumulative `total_token_usage` snapshots where `input_tokens` already includes `cached_input_tokens`. `gitspend` deduplicates by `message.id` (preferring `cost-state` when present) and subtracts cached reads from Codex inputs so cached tokens are never double-billed.
> 3. **Verified catalog pricing with zero guesses:** Embeds 1,541 model rates synced from LiteLLM and OpenRouter (`gitspend pricing sync` refreshes `~/.config/gitspend/catalog.json`, `~/.config/gitspend/pricing.json` overrides). Unknown models such as `codex-auto-review` report honestly as `unknown` (`$0.00`) in `Unpriced Models` instead of guessing fallback rates.
> 4. **Buffered streaming I/O + deterministic waste rules:** Uses `bufio.Reader` with a 32 MiB bounded line guard instead of 64 KB `bufio.Scanner`, maps commits/branches to `$/100 LOC`, and flags tool-error streaks, zero-diff spins, low cache hits, and repeated context compactions.
>
> Running it across 147 recent sessions on my machine (1.81s total scan time) showed **26.9% of spend ($95.81 of $355.78)** went to zero-diff spins and loops, even with a 97.1% prompt-cache hit rate.
>
> The core CLI, Bubble Tea TUI, PR markdown attribution (`gitspend pr --markdown`), and local web dashboard are MIT-licensed. There is an optional `$29` one-time Pro tier for branded client invoice exports (`gitspend export` to CSV/Markdown/print-ready HTML->PDF) and automated budget guard hooks (`gitspend guard`, exits `2` on threshold breach).
>
> Repo: https://github.com/voidvenom/gitspend
>
> Curious how other heavy Claude Code / Codex users track per-repo spend, and happy to hear bug reports on log format edge cases across OSes.

---

### B. Reddit — `r/ClaudeAI`

**Title:**
`I scanned 147 real Claude Code & Codex sessions locally: 26.9% of spend went to zero-diff spins and error loops`

**Body:**
> I kept hitting usage walls and high API totals without knowing whether the tokens went into shipped features or stuck agent loops. Token counters gave me daily totals, so I wrote a small local CLI in Go (`gitspend`) to tie local agent logs back to Git repos, branches, and actual lines changed (`$/100 LOC`), priced against 1,541 verified LiteLLM and OpenRouter models.
>
> Running it across 147 recent sessions (Claude Code + Codex CLI + OpenCode, $355.78 total spend) surfaced a pattern I did not expect:
>
> My prompt-cache hit rate was 97.1%, so cache misses were not the leak. Almost three-quarters of the $95.81 waste came from **zero-diff spins**: 7 sessions burned $69.60 across 8+ turns each and ended with `0` lines added or removed, plus $13.29 in compaction churn and $12.91 across 3 tool-error loops.
>
> What `gitspend` checks locally (all metadata-only, zero prompts stored or uploaded):
> - `gitspend scan --days 30` — spend, waste ratio, cache hit rate, and `$/100 LOC` across Claude Code, Codex CLI (`.jsonl` & `.jsonl.zst`), OpenCode, and Gemini CLI
> - `gitspend waste` — flags tool-error streaks, zero-diff spins, cache-miss tax, and compaction churn with the exact branch and model
> - `gitspend pr --markdown` — attributes local sessions to your current Git branch for a PR summary
> - `gitspend tui` / `gitspend serve` — interactive terminal UI and `127.0.0.1`-only dashboard
>
> Core CLI/TUI/Web UI is open source under MIT: https://github.com/voidvenom/gitspend
>
> If you run it on your last 30 days, I would love to hear what your waste percentage looks like and whether zero-diff spins or error loops are your bigger leak.

---

### C. Reddit — `r/golang`

**Title:**
`gitspend: Pure-Go (CGO_ENABLED=0) Git-aware cost and runaway-loop analyzer for AI coding agents`

**Body:**
> I built `gitspend`, a single static Go binary (`CGO_ENABLED=0`) that parses local session logs from Claude Code, Codex CLI, OpenCode, and Gemini CLI, correlates them with Git commit windows (`$/100 LOC`), and flags runaway error loops or zero-diff spins.
>
> A few Go implementation notes that might be useful if you parse large local tool logs:
> - **Pure Go across all formats:** Uses `modernc.org/sqlite` (strict `?mode=ro&_pragma=busy_timeout(2000)` with `SetMaxOpenConns(1)`) for OpenCode's SQLite DB and `klauspost/compress/zstd` for compressed Codex `.jsonl.zst` archives, keeping cross-compilation (`linux/darwin/windows`, `amd64/arm64`) at `CGO_ENABLED=0`.
> - **Multi-MB JSONL lines + live pricing catalog:** Readers guard up to 32 MiB per JSONL line (and 512 MiB zstd decompression bounds) instead of relying on 64 KB `bufio.Scanner`. Embeds 1,541 verified LiteLLM + OpenRouter model prices via `//go:embed catalog.json` (`gitspend pricing sync/show/list`), and leaves unpriced identifiers as `unknown` (`$0`) instead of guessing fallback rates.
> - **Safe Git subprocesses:** Branch names are validated against leading `-` flags and passed after `--` when running `git diff`/`git log` attribution across worktrees.
> - **TUI + embedded UI:** 4-tab `charmbracelet/bubbletea` TUI plus a `go:embed` dashboard strictly bound to `127.0.0.1` with explicit server timeouts and strict CSP headers.
> - **Exit-code policy hook:** `gitspend guard` returns deterministic exit code `2` on budget/waste breaches for CI or agent pre/post hooks.
>
> Repo (MIT core): https://github.com/voidvenom/gitspend
>
> Would appreciate feedback from fellow Go devs on the parser concurrency structure, `gitattr` edge cases, or Cobra CLI ergonomics.

---

### D. Reddit — `r/selfhosted`

**Title:**
`gitspend: 100% local, metadata-only AI coding agent cost & runaway-loop dashboard (single Go binary, 127.0.0.1 only)`

**Body:**
> Most LLM cost dashboards ask you to point your coding tools at a cloud proxy or upload session telemetry. If you work on private client codebases, routing prompts through a third-party gateway is a non-starter.
>
> I wrote `gitspend` (`github.com/voidvenom/gitspend`) to inspect local AI coding agent spend strictly on your own disk:
> - **Zero network calls, zero proxy:** Reads existing local logs from Claude Code (`~/.claude`), Codex CLI (`~/.codex`), OpenCode (`opencode.db` opened read-only), and Gemini CLI (`~/.gemini`).
> - **Metadata-only invariant:** Parsers extract timestamps, repo paths, branch names, model IDs, numeric token counts, diff line counts, and tool-error streaks. Raw prompts, file contents, and API keys are never stored or rendered.
> - **Localhost web UI (`gitspend serve`):** Single pure-Go binary with an embedded zero-CDN dashboard bound strictly to `127.0.0.1:7420` (no external fonts, trackers, or analytics scripts).
> - **Git & waste correlation:** Maps spend to specific Git repositories and branches (`$/100 LOC`) and catches runaway tool-error loops and zero-diff spins.
>
> Core CLI, TUI, and local web dashboard are MIT-licensed. (There is an optional Pro layer for agency client billing exports and CI budget-guard hooks.)
>
> Repo: https://github.com/voidvenom/gitspend

---

### E. X Launch Thread (5 Posts)

**Post 1 (Hook + GIF/Screenshot):**
> Token counters told me I spent ~$355 on coding agents in 30 days. They did not tell me which branch burned it, or how much vanished into stuck loops.
>
> So I built `gitspend`, a single Go binary that maps Claude Code, Codex, OpenCode, and Gemini logs to Git diffs (`$/100 LOC`) and loop waste.
>
> [Attach 30s terminal GIF]

**Post 2 (Empirical Data):**
> I scanned 147 real coding-agent sessions on my machine before shipping v0.1 (using 1,541 verified LiteLLM/OpenRouter model rates).
>
> 26.9% of total spend ($95.81 of $355.78) went to zero-diff spins, compaction churn, and tool error loops.
>
> The surprise: my prompt-cache hit rate was 97.1%. Caching was fine. Almost 73% of waste ($69.60) came from 7 sessions burning tokens with 0 lines changed.

**Post 3 (How Git Attribution Works):**
> Raw token spend means very little without code output.
>
> `gitspend pr --markdown` correlates local session timestamps and working trees to your PR branch and outputs cost per 100 changed lines (`$/100 LOC`), model mix, and any flagged error loops in one Markdown table.

**Post 4 (Privacy & Zero-Bloat Tech Stack):**
> No Node runtime, no Docker, no cloud proxy intercepting your prompts.
>
> `gitspend` is pure Go (`CGO_ENABLED=0`), reads only structural metadata (timestamps, paths, token counts, diff sizes, error counts), opens OpenCode SQLite read-only, and binds `gitspend serve` strictly to `127.0.0.1`.

**Post 5 (CTA + MIT / Pro):**
> The CLI, Bubble Tea TUI, PR attribution, waste detector, and local web dashboard are MIT-licensed and free.
>
> If you bill clients or want automated CI/hook budget stops (`gitspend guard`), Pro adds CSV/HTML/PDF invoice exports and exit-code `2` budget gates for $29 one-time.
>
> Code & releases: https://github.com/voidvenom/gitspend

---

## 5. Empirical Blog Post Outline

**Title:** *"We analyzed 147 real coding-agent sessions: 26.9% of spend went to zero-diff spins and loops"*
**Privacy rule:** Publish **strictly anonymized aggregate statistics**. Never include real repository names, client names, branch names, file paths, or prompt text.

### Outline
1. **The Blind Spot in Daily Token Counters**
   - Why knowing "you spent $18 today" fails once you run Claude Code, Codex CLI, and OpenCode across dozens of repositories.
   - The real engineering question: what did each feature branch cost per 100 changed lines (`$/100 LOC`), and how much money evaporated without shipping code?
2. **Dataset & Methodology (Anonymized Multi-Agent Corpus)**
   - **30-day verified corpus:** 147 local sessions across 38 repositories and 81 branches, scanned in `1.81s` and priced against 1,541 live-verified LiteLLM + OpenRouter model entries (`codex-auto-review` excluded honestly as unpriced).
   - Total API-equivalent spend: **$355.78**
   - Total estimated waste: **$95.81 (26.9%)**
   - Productive spend: **$259.97 (73.1%)**
   - Net code output: **+49,641 / -7,473 lines** (`57,114` changed lines, **$0.62 per 100 LOC** blended)
   - Agent split: Claude Code (`69` sessions, `$232.20` spend, `$29.99` waste, `697.8M` tokens, `+20490/-1047` LOC), Codex CLI (`73` sessions, `$123.58` spend, `$65.82` waste, `640.0M` tokens, `+29151/-6426` LOC), OpenCode (`5` sessions, `$0.00` spend, `83.4M` tokens)
   - Prompt cache hit rate: **97.1%** (`1.37B` cache-read tokens vs `20.6M` uncached input tokens out of `1.42B` total tokens)
3. **Finding 1: Prompt Caching Was Not the Problem — Zero-Diff Spins Were**
   - Conventional wisdom blames low cache-hit rates for cost spikes. At 97.1% cache hit rate, caching worked cleanly.
   - **72.6% of all wasted dollars ($69.60 of $95.81, or 19.6% of total spend)** came from just **7 high-cost zero-diff spins**—sessions costing $1.50+ across 8+ turns that finished with `0` lines added or removed (research rabbit holes, stuck debugging without edits, or discarded branches).
4. **Finding 2: Tool Error Loops and Compaction Churn Compound Quietly**
   - **Compaction / Abort Churn:** 1 session wasted **$13.29** (3.7% of total spend) hitting repeated context compactions and aborted turns, forcing the model to re-ingest large context repeatedly.
   - **Tool Error Loops:** 3 sessions burned **$12.91** (3.6% of total spend) repeating failing shell/test commands consecutively (`MaxErrorStreak >= 4` / `ToolErrorCount >= 8`).
5. **Finding 3: Three Accounting Bugs We Hit Parsing Real Agent Logs**
   - **Claude Code streaming chunk duplication:** Streaming `assistant` JSONL entries repeat usage fields on partial updates; summing raw lines inflates spend by 2x–4x unless deduplicated by `message.id` (or read from `cost-state`).
   - **Codex CLI cumulative snapshots + cached token double-billing:** Codex writes running totals per turn (`total_token_usage`) where `cached_input_tokens` sits *inside* `input_tokens`; you have to take `max` and subtract cached reads before applying input pricing.
   - **Guessed model pricing vs `unknown`:** Falling back to broad family guesses (`codex` rate for `codex-auto-review`) fabricates spend; `gitspend` matches exact verified keys and reports unpriced identifiers explicitly in `Unpriced Models`.
6. **Practical Playbook to Cut Waste Under 10%**
   - **The 3-strike rule:** Interrupt after 3 consecutive test/build tool failures (`error_loop`), inspect stderr manually, and give a narrower command.
   - **Scope sessions to milestones:** Reset context before a second compaction (`compaction_churn`) rather than dragging a 90-minute session across unrelated tasks.
   - **Gate PRs and hooks automatically:** Review `gitspend pr --markdown` on expensive branches and run `gitspend guard --max-session 10 --max-waste-pct 30` in local hooks or CI.
7. **Run It on Your Own Machine (MIT)**
   - Single binary install, 3-second local scan, zero prompt upload.

---

## 6. 30-Second Terminal Demo GIF Script (`vhs`)

> **Important before recording:** Never run against your real `$HOME` containing private client repos. Create a clean temporary `$HOME` fixture (`~/.claude/projects/payments-api/...`, `~/.codex/sessions/...`) referencing public/synthetic repos (`acme/payments-api`, `acme/checkout-worker`, `acme/cli-runner`).

### Pacing & Shot List (Total: 30 seconds)
- **00s – 05s:** Run `gitspend scan --days 30` -> viewer immediately sees total spend (`$355.78`), `26.9%` waste ratio, `$0.62/100 LOC`, and agent/repo breakdown.
- **05s – 12s:** Run `gitspend waste --days 30` -> highlights `[HIGH] High-Cost Zero-Diff Spin` and `[MEDIUM] Tool Error Loop` with actionable tips.
- **12s – 20s:** Run `gitspend pr --dir ~/demo/payments-api --markdown` -> shows crisp GitHub PR attribution table (`$/100 LOC`, model mix, waste alert).
- **20s – 30s:** Launch `gitspend tui --days 30` -> press `2` (Repos), `3` (Waste), `/` to filter, `Enter` on a flagged session to reveal signal tips, `q` to exit cleanly.

### Ready-to-Run `demo.tape` (`charmbracelet/vhs`)

```tape
Output docs/demo.gif
Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 14
Set Width 1200
Set Height 720
Set Padding 20
Set Theme "TokyoNight"
Set TypingSpeed 40ms

# Assume HOME points to sanitized demo fixture directory before running vhs
Type "gitspend scan --days 30"
Enter
Sleep 4.5s

Type "clear"
Enter
Sleep 0.3s

Type "gitspend waste --days 30"
Enter
Sleep 5.5s

Type "clear"
Enter
Sleep 0.3s

Type "gitspend pr --dir ~/demo/payments-api --markdown"
Enter
Sleep 6.5s

Type "gitspend tui --days 30"
Enter
Sleep 2.5s
Type "2"
Sleep 2.5s
Type "3"
Sleep 2.5s
Enter
Sleep 2.5s
Type "q"
Sleep 1s
```

**Fallback without `vhs`:** Record with `asciinema rec demo.cast --cols 115 --rows 32` inside the sanitized `$HOME` fixture and render with `agg --font-size 14 --fps-cap 24 demo.cast docs/demo.gif`.
