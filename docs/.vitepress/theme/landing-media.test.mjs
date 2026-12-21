import { test } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync } from 'node:fs'
import { MEDIA, mediaFor } from './landing-media.js'
import { LOCALES } from './i18n/locales.js'
import en from './i18n/en.js'

for (const code of Object.keys(LOCALES)) {
  // mediaFor refuses a video with a string missing in this language.
  test(`${code} gets its own featured videos, fully translated`, () => {
    const { videos, chapters } = mediaFor(code)
    assert.deepEqual(videos.map((v) => v.id), code === 'es' ? ['B_eux-GzC8c', 'BspV5IgnWWM'] : ['B_eux-GzC8c'])
    assert.equal(chapters.length, code === 'es' ? 0 : 5)
  })
}

test('a chapter links to its second of the video', () => {
  assert.equal(mediaFor('en').chapters[0].url, 'https://www.youtube.com/watch?v=B_eux-GzC8c&t=91s')
})

test('a video with a translation missing is refused, naming what to add', () => {
  const videos = [{ ...MEDIA.videos[0], subtitle: { en: 'x' } }]
  assert.throws(() => mediaFor('ro', { videos, covered: [], written: [] }), /B_eux-GzC8c has no ro subtitle/)
})

test('the list is newest first wherever an entry was added, dated in the page language', () => {
  const entry = (date) => ({ date, title: date })
  const { written } = mediaFor('ro', { videos: MEDIA.videos, covered: [], written: [entry('2026-08-18'), entry('2026-12-17')] })
  assert.deepEqual(written.map((w) => w.day), ['17 dec. 2026', '18 aug. 2026'])
})

test('each entry has what its row shows', () => {
  for (const w of MEDIA.written) {
    assert.ok(w.title && w.author && w.type in en.written.types, w.title)
    assert.match(w.date, /^\d{4}-\d\d-\d\d$/, w.title)
    assert.match(w.url, /^https:\/\//, w.title)
  }
  for (const v of MEDIA.videos) assert.ok(existsSync(new URL(`../../public/assets/${v.poster}.webp`, import.meta.url)), v.poster)
})

test('each outlet in the strip links to something the page lists', () => {
  const listed = [...MEDIA.written.map((w) => w.url), ...MEDIA.videos.map((v) => `https://www.youtube.com/watch?v=${v.id}`)]
  assert.ok(MEDIA.covered.length)
  for (const c of MEDIA.covered) {
    assert.ok(listed.includes(c.url), c.name)
    assert.ok(existsSync(new URL(`../../public/assets/press/${c.logo}`, import.meta.url)), c.logo)
  }
})
