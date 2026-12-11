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
3. Update `canonical`, `og:url`, `og:image`, `twitter:image`, and JSON-LD `url` in `web-landing/index.html`, plus `robots.txt` and `sitemap.xml`, to your custom domain.

## 3. Optional: Wire the Step 3 Waitlist Endpoint (`#team-waitlist-form`)

### Privacy behavior before `data-api-endpoint` is configured
While `data-api-endpoint=""` is empty on `#team-waitlist-form` in `web-landing/index.html`:
- `#waitlist-email` intentionally omits a `name` attribute, so even without JavaScript the fallback `GET` form cannot leak the email address into query parameters.
- `#waitlist-disclosure` tells visitors upfront that the private waitlist API is still in setup and that submitting creates a public GitHub issue draft containing **team size only**.
- On submit, the client-side script validates the email locally, keeps it out of the generated `github.com/voidvenom/gitspend/issues/new` URL and issue body, and renders a link carrying only the selected team-size tier.

### Privacy & API behavior after setting `data-api-endpoint`
When your 1 GB Oracle VPS API is deployed in Step 3:
1. Open `web-landing/index.html` and set `data-api-endpoint` on `#team-waitlist-form`:
   ```html
   <form class="waitlist-form" id="team-waitlist-form" method="get" action="https://github.com/voidvenom/gitspend/issues/new" data-api-endpoint="https://api.yourdomain.com/v1/waitlist">
   ```
   When `data-api-endpoint` is non-empty, the page automatically hides `#waitlist-disclosure` and sends a direct `POST` request (`Content-Type: application/json` with `{"email": "...", "team_size": "..."}`) to your private endpoint instead of preparing a GitHub issue draft.
2. Ensure the API responds with CORS headers allowing `https://gitspend.atakankaracad.workers.dev` (and your custom domain if attached) for `POST` and `OPTIONS` (`Content-Type: application/json`). `web-landing/_headers` already permits `connect-src 'self' https:`.
3. Push to `main` — Cloudflare Workers Builds will redeploy automatically.
