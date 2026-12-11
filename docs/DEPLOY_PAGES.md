# Deploying `web-landing/` on Cloudflare Pages ($0/mo)

`web-landing/` is a standalone zero-build static site containing `index.html`, `404.html`, `og-image.png`, `robots.txt`, `sitemap.xml`, and Cloudflare Pages `_headers`.

## 1. Connect GitHub Repo in Cloudflare Dashboard

1. Open **Cloudflare Dashboard** → **Workers & Pages** → **Create** → **Pages** → **Connect to Git**.
2. Authorize GitHub and select **`voidvenom/diffcost`**.
3. Configure build settings:
   - **Project name:** `diffcost` *(gives you `https://diffcost.pages.dev`)*
   - **Production branch:** `main`
   - **Framework preset:** `None`
   - **Build command:** *(leave empty)*
   - **Build output directory:** `web-landing`
   - **Root directory:** *(leave empty)*
4. Click **Save and Deploy**. Every future push to `main` automatically updates `https://diffcost.pages.dev`.

## 2. Optional: Attach a Custom Domain Later (e.g. `diffcost.dev`)

1. Open your Pages project → **Custom domains** → **Set up a custom domain**.
2. Enter your domain and let Cloudflare add the CNAME record automatically.
3. Update `canonical`, `og:url`, `og:image`, `twitter:image`, and JSON-LD `url` in `web-landing/index.html`, plus `robots.txt` and `sitemap.xml`, to your custom domain.

## 3. Optional: Wire the Step 3 Waitlist Endpoint

When your 1 GB Oracle VPS API is deployed in Step 3:
1. Open `web-landing/index.html` and set `data-api-endpoint` on `#team-waitlist-form`:
   ```html
   <form class="waitlist-form" id="team-waitlist-form" ... data-api-endpoint="https://api.yourdomain.com/v1/waitlist">
   ```
2. Ensure the API allows CORS requests from `https://diffcost.pages.dev` (and your custom domain if attached).
3. Push to `main` — Cloudflare Pages will redeploy automatically.
