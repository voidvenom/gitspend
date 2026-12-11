# Deploying `web-landing/` on Cloudflare Workers Static Assets ($0/mo)

`web-landing/` is a standalone zero-build static site served by Cloudflare Workers Static Assets via [`wrangler.jsonc`](../wrangler.jsonc), including `index.html`, `404.html`, `favicon.ico`, `og-image.png`, `robots.txt`, `sitemap.xml`, and `_headers`.

## 1. Connect GitHub Repo in Cloudflare Dashboard

1. Open **Cloudflare Dashboard** → **Workers & Pages** → **+ Create application** → **From Git repository** → **Continue with GitHub**.
2. Authorize GitHub and select **`voidvenom/gitspend`**.
3. Configure application settings:
   - **Project name:** `gitspend` *(gives you `https://gitspend.atakankaracad.workers.dev/`)*
   - **Build command:** *(leave empty)*
   - **Deploy command:** `npx wrangler deploy`
   - **Preview command:** `npx wrangler preview`
   - **Enable Preview builds:** On
   - **Protect with Cloudflare Access:** Off *(public site)*
4. Click **Deploy**. Every future push to `main` automatically deploys to `https://gitspend.atakankaracad.workers.dev/`.

## 2. Optional: Attach a Custom Domain Later (e.g. `gitspend.dev`)

1. Open your Worker in **Workers & Pages** → **Settings** → **Domains & Routes** → **Add** → **Custom domain**.
2. Enter your domain and let Cloudflare configure DNS automatically.
3. Follow the full 5-step cutover checklist in [`deploy/oracle-vps/DOMAIN_CUTOVER.md`](../deploy/oracle-vps/DOMAIN_CUTOVER.md) to migrate `web-landing/index.html`, `robots.txt`, `sitemap.xml`, Caddy, `GITSPEND_ALLOWED_ORIGINS`, `internal/cli/license.go`, and Polar checkout/webhook URLs cleanly.

## 3. Team Sync Waitlist Endpoint (`#team-waitlist-form`)

`#team-waitlist-form` in `web-landing/index.html` is wired via `data-api-endpoint` to the Oracle 1 GB VPS `/v1/waitlist` endpoint (`gitspend-api`) and includes a hidden `#waitlist-website` honeypot field:

### Live API behavior (`data-api-endpoint` configured)
- On load, when `data-api-endpoint` is non-empty, the page hides `#waitlist-disclosure` automatically.
- Submitting sends a direct `POST` request (`Content-Type: application/json`) with `{"email": "...", "team_size": "...", "website": "..."}` to the configured HTTPS API endpoint (`web-landing/_headers` permits `connect-src 'self' https:`).
- Ensure the VPS API's `GITSPEND_ALLOWED_ORIGINS` includes `https://gitspend.atakankaracad.workers.dev` (and your custom domain when attached).
- For custom-domain cutover later, swap `data-api-endpoint` to `https://api.gitspend.dev/v1/waitlist` per [`deploy/oracle-vps/DOMAIN_CUTOVER.md`](../deploy/oracle-vps/DOMAIN_CUTOVER.md) and push to `main`.

### Fallback privacy behavior (if `data-api-endpoint=""` is cleared)
- `#waitlist-email` omits a `name` attribute, so even without JavaScript a fallback `GET` submit cannot append email addresses to URL query strings.
- `#waitlist-disclosure` becomes visible upfront and the JS submit handler builds a pre-filled `github.com/voidvenom/gitspend/issues/new` draft carrying **team size only** (zero email address in URL or draft body).
