// Asks every address in landing-media.json whether it still answers 200: npm run check:links
// Run by hand after adding an entry, not in CI, where another site's bad day would block a release.
import { MEDIA } from '../.vitepress/theme/landing-media.js'

const urls = new Set([...MEDIA.written.map((w) => w.url), ...MEDIA.videos.map((v) => `https://www.youtube.com/watch?v=${v.id}`)])

// YouTube answers 200 for a video that is gone; only its oEmbed address tells them apart.
const target = (url) => (/youtube\.com|youtu\.be/.test(url) ? `https://www.youtube.com/oembed?format=json&url=${encodeURIComponent(url)}` : url)

const results = await Promise.all([...urls].map(async (url) => {
  try {
    const res = await fetch(target(url), { headers: { 'User-Agent': 'lerd-link-check' }, signal: AbortSignal.timeout(30000) })
    return [res.status, url]
  } catch (e) {
    return [e.cause?.code ?? e.name, url]
  }
}))
// A 403 is a site that turns scripts away, which says nothing about the page, so it asks for a look instead of failing.
for (const [status, url] of results) console.log(status, url, status === 403 ? '(refuses scripts, open it in a browser)' : '')
process.exit(results.every(([status]) => status === 200 || status === 403) ? 0 : 1)
