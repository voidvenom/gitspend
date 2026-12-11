# Deploying `web-landing/` on Cloudflare Workers Static Assets ($0/mo)

`web-landing/` is a standalone zero-build static site served by Cloudflare Workers Static Assets via [`wrangler.jsonc`](../wrangler.jsonc), including `index.html`, `404.html`, `og-image.png`, `robots.txt`, `sitemap.xml`, and `_headers`.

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

## 3. Optional: Wire the Step 3 Waitlist Endpoint

When your 1 GB Oracle VPS API is deployed in Step 3:
1. Open `web-landing/index.html` and set `data-api-endpoint` on `#team-waitlist-form`:
   ```html
   <form class="waitlist-form" id="team-waitlist-form" ... data-api-endpoint="https://api.yourdomain.com/v1/waitlist">
   ```
2. Ensure the API allows CORS requests from `https://gitspend.atakankaracad.workers.dev` (and your custom domain if attached).
3. Push to `main` — Cloudflare Workers Builds will redeploy automatically.
