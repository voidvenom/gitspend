# `gitspend` Pricing, Packaging & License Infrastructure Blueprint

**Status:** Pre-launch v1 specification
**Last updated:** 2026-12-11
**Positioning dependency:** [`.agents/product-marketing.md`](../.agents/product-marketing.md)

---

## 1. Pricing Strategy & Packaging Overview

`gitspend` uses an **open-core** model built around a strict trust boundary: everything needed to inspect local logs stays free under MIT forever, while paid tiers monetize **billable client output, automated CI/hook enforcement, and team-wide numeric sync**.

| Tier | Price | Target Buyer | Core Boundary |
| :--- | :--- | :--- | :--- |
| **Core (MIT)** | **$0** forever | Individual developers, OSS contributors | 100% local visibility (`scan`, `repos`, `waste`, `pr`, `tui`, `serve`, `--json`, `pricing.json` overrides) |
| **Pro** *(Recommended)* | **$29 one-time** *(or $9/mo)* | Freelancers, agency devs, power users | Client/invoice exports (`gitspend export` CSV/Markdown/print-ready HTML→PDF with `--client` & `--markup`), automated budget & loop guards (`gitspend guard`), GitHub Action PR budget templates |
| **Team Sync** *(Phase 2)* | **$29/mo** *(up to 5 seats)* · **$49/mo** *(up to 15 seats)* | Small-to-mid engineering teams (3–30 devs) | Encrypted metadata-only telemetry sync, central repo/branch dashboard, Slack/Telegram runaway-loop alerts, weekly digests |

### Good-Better-Best Tier Mapping

```text
+---------------------------+---------------------------------+-----------------------------------+
| Core (Free · MIT)         | Pro ($29 one-time or $9/mo)     | Team Sync ($29-$49/mo per team)   |
+---------------------------+---------------------------------+-----------------------------------+
| 4-agent log parsing       | Everything in Core, plus:       | Everything in Pro for seats, plus:|
| Git repo/branch $/100 LOC | Branded CSV/MD/HTML->PDF export | Encrypted numeric-only team sync  |
| PR attribution (--md)     | Client name, currency & markup  | Per-repo monthly budget caps      |
| 4-rule waste detector     | Exit-code 2 guard hooks & CI    | Slack & Telegram loop alerts      |
| Bubble Tea TUI (4 tabs)   | Cross-repo model efficiency     | Weekly engineering cost digest    |
| Localhost web UI (:7420)  | Offline Ed25519 license key     | Team-wide model $/100 LOC rollups |
| Custom pricing.json       | 12 mo updates (one-time v1.x)   | Priority support                  |
+---------------------------+---------------------------------+-----------------------------------+
```

---

## 2. Value Metric & Price-Point Rationale

### Why not charge per token or % of AI spend?
1. **Misaligned incentives:** A percentage of AI spend feels like a tax on developers who already resent surprise Anthropic/OpenAI bills.
2. **Privacy violation on Core/Pro:** Metering individual users' token volumes remotely would require phoning home with usage telemetry, contradicting `gitspend`'s zero-telemetry local guarantee.

### Why this value metric works
- **Core → Pro (Workflow & Automation Gate):** Free users get full diagnostic truth (`scan`, `repos`, `waste`, `pr`, `tui`, `serve`). Buyers pay when `gitspend` either **makes them money** (pass-through client billing sheets with `--client` / `--markup`) or **saves them money automatically** (`gitspend guard` blocking runaway loops in hooks/CI with deterministic exit code `2`).
- **Pro → Team Sync (Shared Visibility Tier):** On a team, value scales with shared accountability across developers and repositories, so flat team bands (`$29/mo` up to 5 seats; `$49/mo` up to 15 seats; `+$5/seat` beyond 15) avoid punishing individual repo count or branch count.

### Value-to-Price Ratio (Target >= 10:1)
In our live-verified 30-day multi-agent dataset (147 sessions across 38 repos, `$355.78` total API-equivalent spend using 1,541 verified LiteLLM + OpenRouter model prices):
- **26.9% (`$95.81`)** was lost to zero-diff spins (`$69.60`), compaction churn (`$13.29`), and tool error loops (`$12.91`).
- Catching **two zero-diff spins** or billing **one freelance sprint** recovers `$30–$100+` immediately.
- Against a **$29 one-time** Pro license, saving even `$30/mo` yields a **>12:1 annual value-to-price ratio**.

### Pricing Experiment Note: `$29 one-time` vs `$9/mo`
- **Primary anchor (`$29 one-time`):** Solo developers strongly prefer one-time licenses for local CLI binaries over yet another `$9/mo` SaaS subscription. A one-time v1.x license (with 12 months of updates and up to 3–5 developer machines) maximizes day-one impulse conversions on Hacker News and Reddit.
- **Avoiding the `$9/mo` trap:** Low monthly SaaS tiers (`$9/mo`) attract higher churn and billing-support overhead relative to net payout after MoR fees. Keep `$29 one-time` as the default highlighted option on the landing page, offer `$9/mo` only if teams/agencies specifically ask for opex/monthly billing, and test raising the one-time anchor to **`$39` or `$49`** once initial conversion rate stabilizes above 3–4% of CLI installs.
- **AI-Agent & Human Readability:** All tier prices, seat caps, and included capabilities are rendered as plain semantic HTML text and `Product`/`Offer` JSON-LD on the landing page—no "Contact us" walls and no JS-only pricing modals.

---

## 3. Upgrade Triggers & Paywall Ethics

### Non-hostile open-core boundaries
- **Never cripple Core:** Never limit lookback `--days`, repo count, session count, or agent parsers in the MIT binary. Developers distrust "trialware" CLI tools that truncate their own local logs.
- **Natural workflow triggers:**
  1. **Client Billing Trigger (`gitspend export`):** Running `gitspend export --client "Acme Corp" --markup 15 --format html` in unlicensed mode prints a concise notice to `stderr` (and includes a subtle footer note or skips commercial options once `RequirePro` is enforced at launch), prompting the freelancer right when they need a clean client-facing invoice sheet.
  2. **Automation & CI Trigger (`gitspend guard`):** Interactive developers inspect `gitspend waste` manually; once they wire `gitspend guard --max-daily 25 --max-waste-pct 30` into a Claude Code hook or GitHub Action, they are automating team/project cost protection—a clear Pro boundary.
  3. **Team Visibility Trigger (`gitspend pr --markdown`):** When a PR comment sparks "what did our team spend across this repo all sprint?", link directly to the Team Sync waitlist/upgrade page.

---

## 4. Merchant of Record & Global USD Checkout (Turkey Solo Indie Setup)

Because Stripe does not natively support direct payouts to Turkish bank accounts without an external US/EU corporate entity, `gitspend` uses a **Merchant of Record (MoR)** so global buyers pay in USD/EUR/GBP while the MoR handles VAT/GST/sales tax compliance, chargebacks, and global invoicing.

### MoR Shortlist & Selection Criteria

| Provider | Standard Fee | Why it fits | Watch-out to verify pre-launch |
| :--- | :--- | :--- | :--- |
| **Polar.sh** *(Primary choice)* | **4% + $0.40** | Built for open-source/indie dev tools, fast developer API, native license keys & GitHub sponsor ergonomics; officially supports payouts to **Türkiye** via Stripe Connect Express | Verify live payout onboarding in the Polar dashboard before flipping live mode |
| **Lemon Squeezy** *(Backup)* | **5% + $0.50** | Mature license-key API, supports global tax + Turkey payouts, very quick checkout overlay | Slightly higher fee; Stripe-acquired roadmap changes |
| **Paddle** *(B2B backup)* | **5% + $0.50** | Best B2B procurement/VAT invoices for Team Sync customers | Stricter initial domain & product verification review (requires live landing page + Terms/Privacy/Refund pages) |

### End-to-End Checkout & Activation Flow

1. Visitor clicks **Buy Pro — $29** on Cloudflare Pages (`gitspend.dev`, static HTML).
2. MoR hosted checkout modal/page collects payment (card, Apple Pay, PayPal) and handles regional VAT/GST.
3. MoR fires an HMAC-SHA256 signed `order.created` / `license.issued` webhook to our Oracle Free Tier VPS (`https://api.gitspend.dev/v1/webhooks/mor`).
4. The Go license service verifies the webhook signature, records the order idempotently in SQLite, signs an **offline Ed25519 license payload**, and returns/emails the license key to the buyer.
5. Buyer configures the signed offline key on their machine:
   ```bash
   # Save to ~/.config/gitspend/license.json (mode 0600), or export in CI:
   export GITSPEND_LICENSE_KEY="gs1.<payload>.<sig>"
   gitspend license status
   ```
6. `gitspend` verifies the **Ed25519 `gs1.<payload>.<sig>` token locally using the public key embedded in `internal/license/`**—zero network calls required on subsequent CLI runs (`export`, `guard`, `license status`).

### Refund & Abuse-Prevention Policy

- **No blanket 14-day no-questions-asked refund guarantee:** Because `gitspend` ships offline Ed25519 digital license keys (`gs1.<payload>.<sig>`) that work without server phone-home, a blanket self-serve refund window exposes keys to key-grabbing abuse and creates manual solo-developer support overhead.
- **Unlimited MIT Core as pre-purchase evaluation:** Every buyer can run the full MIT Core (`scan`, `repos`, `waste`, `pr`, `tui`, `serve`) on their own local logs free of charge and without limits before purchasing Pro.
- **Final sale once key is issued (exceptions handled case-by-case):** Digital Pro keys are final once issued. Duplicate charges, verified billing errors, or MoR-initiated fraud/dispute refunds (per Polar.sh buyer terms) are resolved case-by-case and immediately trigger license revocation (`revoked_at`) via the `order.refunded` webhook.

---

## 5. License-Key & Webhook API Spec (Oracle 1 GB Free Tier VPS — `$0/mo`)

Everything in Core/Pro executes on the developer's machine, so the Phase 1 server handles **only** license issuance, machine activation, Team Sync waitlist signups, and health checks.

### Host Sizing & Stack Budget
- **Hardware:** Existing Oracle Cloud Free Tier ARM/x86 VM (1 GB RAM, 1–2 OCPU).
- **Runtime:** Single pure-Go binary (`gitspend-api`, `~15–25 MB` RSS) + embedded SQLite (`WAL` mode) + Caddy reverse proxy (`auto HTTPS`, `~25–40 MB` RSS). **Total idle footprint: ~45–65 MB RAM.** No Docker, no Postgres, no Redis.
- **OS Hardening:**
  1. `fallocate -l 2G /swapfile && chmod 600 /swapfile && mkswap /swapfile && swapon /swapfile` (prevents `apt` / `unattended-upgrades` OOM).
  2. `systemd` service with `MemoryMax=512M`, `Restart=always`, dedicated unprivileged `gitspend` system user.
  3. UFW allowing only `22/tcp` (key-only SSH), `80/tcp`, and `443/tcp`.
  4. Hourly/daily `sqlite3 /var/lib/gitspend/licenses.db ".backup /tmp/licenses.bak"` encrypted & synced to Cloudflare R2 (10 GB free tier).

### API Endpoints

#### `GET /healthz`
- Runs `SELECT 1` + `PRAGMA quick_check` against SQLite.
- Returns `200 OK`: `{"status":"ok","db":"ok","version":"..."}`.

#### `POST /v1/webhooks/mor`
- **Auth:** Verifies MoR HMAC-SHA256 signature header (`Webhook-Signature` / `X-Signature`) with constant-time `hmac.Equal`.
- **Idempotency:** Inserts `event_id` into `webhook_events(event_id TEXT PRIMARY KEY, received_at TEXT)`. Duplicate deliveries return `200 OK` without re-issuing.
- **Action:** Inserts license record (`license_id`, `email_hash`, `tier`, `max_activations=5`, `expires_at` NULL for one-time or ISO8601 for subscription), mints signed Ed25519 offline token for refunds/revocations tracking.
- **Dispute / chargeback / billing-error revocation:** `order.refunded` (issued only for duplicate charges, verified billing errors, or MoR-initiated fraud/dispute resolution—not self-serve 14-day refunds) or `subscription.cancelled` sets `revoked_at` in SQLite so revoked keys are blocked from new activations and added to an optional CRL feed.

#### `POST /v1/licenses/activate`
- **Request:**
  ```json
  {
    "license_key": "GSP-PRO-XXXX-XXXX-XXXX",
    "machine_id": "<sha256-of-hostname-and-os-machine-id>",
    "cli_version": "0.2.0"
  }
  ```
- **Rate limit:** Token bucket per IP (e.g., 10 req/min) to prevent brute-force key guessing.
- **Validation:** Checks license exists, is unrevoked, and `COUNT(activations) < max_activations` (idempotent if `machine_id` already activated).
- **Response (`200 OK`):** Signed offline `gs1.<payload>.<sig>` certificate written to `~/.config/gitspend/license.json`:
  ```json
  {
    "key": "gs1.<base64url-claims>.<base64url-ed25519-sig>",
    "algorithm": "ed25519"
  }
  ```
  *(Decoded `Claims` JSON payload contains `license_id`, `tier`, `holder`, `issued_at`, `expires_at`, and `features` matching `internal/license/license.go`.)*
- **Error codes:** `400` malformed JSON, `403` revoked/expired key, `404` unknown key, `409` activation limit reached (`5/5` machines — include self-serve deactivate instructions), `429` rate limited.

#### `POST /v1/licenses/deactivate`
- Frees a slot when a developer retires a laptop or rotates a CI runner (`license_key` + `machine_id`).

#### `POST /v1/waitlist` *(Team Sync pre-launch capture)*
- Validates email format + honeypot field, rate-limits (5 req/min/IP), inserts `(email, team_size, created_at)` into SQLite `waitlist` table.

### Offline Verification Contract in `gitspend` CLI
1. Check `GITSPEND_LICENSE_KEY` environment variable first (for CI/GitHub Actions), then `~/.config/gitspend/license.json`.
2. Verify Ed25519 signature against the compiled-in public key in `internal/license/`.
3. If `expires_at != null` (monthly subscription), check local clock + 14-day grace window before prompting refresh.
4. **No phone-home on normal CLI runs:** `scan`, `repos`, `waste`, `pr`, `tui`, `serve`, `export`, and `guard` work completely offline in air-gapped or restrictive corporate environments.

---

## 6. Phase 2 Scaling Path (`$300+` MRR)

When Team Sync (`$29–$49/mo`) opens:
1. Provision a Hetzner EU VPS (`CAX11` or `CX22`, 2 vCPU, 4 GB RAM, 40 GB NVMe, `~€4–€5/mo`).
2. Keep the license API and Team Sync telemetry collector in the same Go binary + SQLite WAL (or PostgreSQL if write concurrency exceeds single-node WAL).
3. **Team Sync privacy invariant:** Clients push only `sha256(repo_remote)`, `branch`, `agent`, `model`, `cost_usd`, `estimated_waste_usd`, `lines_added`, `lines_removed`, and timestamp buckets—**never** prompts, file paths, or code diffs.
