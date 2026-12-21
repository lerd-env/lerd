// Build-time only: config.ts hands each landing page its own videos and the coverage lists from landing-media.json.
import { readFileSync } from 'node:fs'

export const MEDIA = JSON.parse(readFileSync(new URL('./landing-media.json', import.meta.url), 'utf8'))

const seconds = (at) => at.split(':').reduce((total, n) => total * 60 + Number(n), 0)

export function mediaFor(locale, { videos, covered, written } = MEDIA) {
  const own = videos.filter((v) => v.featured.includes(locale))
  const shown = own.length ? own : videos.filter((v) => v.featured.includes('default'))
  // One of the videos on a page carries the words above them all.
  const head = shown.find((v) => v.heading[locale]) ?? shown[0]
  const say = (text, video, what) => {
    if (!text[locale]) throw new Error(`landing-media.json: video ${video.id} has no ${locale} ${what}`)
    return text[locale]
  }
  // Chapters fill the half a second video would take.
  const chapters = shown.length > 1 ? [] : shown[0].chapters.map((c) => ({
    at: c.at, title: say(c.title, shown[0], `title for ${c.at}`), url: `https://www.youtube.com/watch?v=${shown[0].id}&t=${seconds(c.at)}s`,
  }))
  // Formatted here, not in the browser, whose own language data could word a date differently from the built page.
  const day = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeZone: 'UTC' })
  return {
    heading: say(head.heading, head, 'heading'), subtitle: say(head.subtitle, head, 'subtitle'), chapters,
    videos: shown.map(({ id, title, channel, length, poster }) => ({ id, title, channel, length, poster })),
    covered,
    written: [...written].sort((a, b) => b.date.localeCompare(a.date)).map((w) => ({ ...w, day: day.format(new Date(w.date)) })),
  }
}
