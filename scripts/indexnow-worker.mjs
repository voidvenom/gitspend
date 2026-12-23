// JavaScript, indexnow-worker.mjs, Cloudflare Workers. Static assets are served first.
// Only the digest belongs in the public repo. The key is an Actions secret.
const proof = 'c3bbc73e71053ed61bb085087a1a882ad66ffbcb0201d5a0e89ad223da8b8b53';

export default {
  async fetch(request, env) {
    const match = /^\/([a-f0-9]{32})\.txt$/.exec(new URL(request.url).pathname);
    if (match && (request.method === 'GET' || request.method === 'HEAD')) {
      const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(match[1]));
      const hex = Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('');
      if (hex === proof) {
        return new Response(request.method === 'HEAD' ? null : match[1], { headers: {
          'Content-Type': 'text/plain; charset=utf-8',
          'Cache-Control': 'no-store',
          'X-Content-Type-Options': 'nosniff',
          'X-Robots-Tag': 'noindex',
        } });
      }
    }
    return env.ASSETS.fetch(request);
  },
};
