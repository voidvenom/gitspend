# Zero-Downtime Domain Cutover Checklist (`*.sslip.io` -> `gitspend.dev` & `api.gitspend.dev`)

Use this 5-step checklist when switching from the initial `*.sslip.io` / `*.workers.dev` URLs to your custom domain without breaking active CLI activations or Polar webhook deliveries.

## 1. Configure DNS Records
1. In Cloudflare DNS for `gitspend.dev`, add an **A record** for `api.gitspend.dev` pointing to `YOUR_VPS_IP` (**DNS only / grey cloud** first so Caddy issues Let's Encrypt TLS directly, or Full Strict if proxying).
2. In **Cloudflare Dashboard → Workers & Pages → `gitspend` → Settings → Domains & Routes**, add `gitspend.dev` (and optional `www.gitspend.dev` redirect) as a Custom Domain.
3. Wait until `dig +short api.gitspend.dev` resolves to `YOUR_VPS_IP`.

## 2. Add Custom Domain Block in Caddy & Reload
Keep the old `api.<your-ip>.sslip.io` block active temporarily alongside `api.gitspend.dev` during the transition so older binaries (`v0.2.0`) continue working until users upgrade:
1. Update `/etc/caddy/Caddyfile` to serve both `api.gitspend.dev` and the legacy `sslip.io` hostname using the same `@public_api` block from [`Caddyfile.example`](Caddyfile.example).
2. Validate and reload with zero downtime:
   ```bash
   sudo caddy validate --config /etc/caddy/Caddyfile
   sudo systemctl reload caddy
   ```
3. Verify HTTPS & health check: `curl -fsS https://api.gitspend.dev/healthz`.

## 3. Update Allowed CORS Origins on the VPS
1. Edit `/etc/gitspend-api/env` and ensure `GITSPEND_ALLOWED_ORIGINS` includes both the legacy Workers URL and the new custom domain:
   ```bash
   GITSPEND_ALLOWED_ORIGINS=https://gitspend.dev,https://gitspend.atakankaracad.workers.dev
   ```
2. Restart the API unit (`~1s` restart):
   ```bash
   sudo systemctl restart gitspend-api
   ```

## 4. Update Landing Site, SEO Files, and CLI Default Endpoint
1. In [`web-landing/index.html`](../../web-landing/index.html):
   - Update `data-api-endpoint` on `#team-waitlist-form` to `https://api.gitspend.dev/v1/waitlist`.
   - Update `<link rel="canonical">`, `og:url`, `og:image`, `twitter:image`, and JSON-LD `url` to `https://gitspend.dev/`.
2. Update `web-landing/robots.txt` and `web-landing/sitemap.xml` to reference `https://gitspend.dev/`.
3. In [`internal/cli/license.go`](../../internal/cli/license.go), update `DefaultAPIBaseURL` to `"https://api.gitspend.dev"` and tag the next CLI release (`v0.2.1` / `v0.3.0`). Ensure the upgraded `gitspend-api` binary is already deployed and passing `/healthz` before tagging/publishing a CLI release that introduces `legacy_machine_id` (see [`docs/PRICING.md`](../../docs/PRICING.md) §5 Rollout Order).

## 5. Update Polar.sh Checkout & Webhook URLs + Verify
1. In **Polar.sh Dashboard → Settings → Webhooks**, update the delivery URL to `https://api.gitspend.dev/v1/webhooks/polar` (keep the same signing secret or roll cleanly) and send a test ping (`202 Accepted`).
2. In **Polar.sh Dashboard → Products** (`$29` one-time & `$9/mo`), update Success / Return URLs to `https://gitspend.dev/#checkout-pro`.
3. Smoke-test end-to-end: submit the Team Sync waitlist on `https://gitspend.dev` (`200 OK`), run `curl -fsS https://api.gitspend.dev/healthz`, and test `gitspend license activate` against `https://api.gitspend.dev`.
