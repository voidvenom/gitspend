# gitspend Product, Monetization & Infrastructure Roadmap

## Week 1 — Core MVP & Public Validation (Days 1–7)
- [x] **Step 1 (Core MVP)**: Multi-agent parsers (Claude Code, Codex `.jsonl`/`.jsonl.zst`, OpenCode SQLite, Gemini CLI), Git branch/PR attribution, Runaway Loop & Waste Detector, CLI (`scan`, `repos`, `waste`, `pr`), Bubble Tea TUI (`tui`), and embedded Web UI (`serve`).
- [ ] **Polish & Benchmarks**: Test across diverse real-world developer setups, verify edge-case pricing tables, generate clean terminal demo GIFs.
- [ ] **Launch & Validate**: Post to Show HN, `r/ClaudeAI`, `r/golang`, `r/LocalLLaMA`, and X with real data findings (*"I scanned N real coding-agent sessions: X% of spend went to runaway loops and cache misses"*).

## Week 2 — Pro Layer & License Infrastructure (Days 8–14)
- **Free (MIT Core)**: Unlimited local scanning, Git/PR attribution, waste detection, TUI, and local web UI.
- **Pro ($29 one-time or $9/mo)**:
  - Branded PDF/CSV client & invoice cost reports (for freelancers & agencies).
  - GitHub Action PR cost & efficiency check (`gitspend pr --markdown` + budget gate).
  - Model efficiency leaderboard per repo (*Claude vs Codex vs Gemini cost per 100 LOC*).
  - Pre-burn budget guard hooks (stop/warn on runaway loops).
- **Payments**: Merchant of Record (Polar.sh / Lemon Squeezy / Paddle) for global USD checkout & tax handling.
- **Landing & Docs**: Cloudflare Pages (free global CDN).

## Week 3 — Distribution & Data-Driven Growth (Days 15–21)
- Automated cross-platform releases via GoReleaser (`curl | sh`, Homebrew tap, Scoop, AUR).
- Automated release checksums and reproducible builds.
- Publish empirical engineering posts derived from anonymized local benchmarks.

## Week 4+ — Team Sync SaaS ($29–$49/mo per team)
- Opt-in encrypted numeric-only telemetry push (repo hash, branch, cost, waste, LOC — **zero source code or prompt text**) to a central team dashboard.
- Per-project monthly budgets, Slack/Telegram anomaly alerts, and weekly engineering cost digests.

---

## VPS & Hosting Blueprint

### Phase 1: MVP & Early Pro Sales (0 – 5,000 users) — **$0/mo**
Runs comfortably on the existing **1 GB RAM Oracle Cloud Free Tier** VM because all log parsing, Git analysis, and TUI/Web rendering happen locally on the user's machine.
- **Stack**: Single Go license/webhook binary + SQLite (WAL mode) + Caddy (auto HTTPS). **No Docker, no Postgres, no Redis** (~40–70 MB idle RAM).
- **Hardening checklist**:
  1. Add a 2 GB swapfile (`fallocate -l 2G /swapfile`) so OS updates never trigger OOM.
  2. Schedule daily SQLite `.backup` snapshots to Cloudflare R2 (10 GB free tier) or Litestream replication.
  3. Serve binaries via GitHub Releases and marketing site via Cloudflare Pages.

### Phase 2: Team Sync & Commercial Scale ($300+ MRR) — **~€4–€6/mo**
Upgrade to a dedicated EU VPS when onboarding paying team accounts:
- **Specs**: 2 vCPU, 4 GB RAM, 40 GB NVMe SSD, 20 TB bandwidth (e.g., Hetzner `CAX11` or `CX22`, Germany/Finland).
- **Stack**: Go API + SQLite/PostgreSQL + Caddy + automated off-site backups. Handles 500+ active engineering teams with minimal resource overhead.
