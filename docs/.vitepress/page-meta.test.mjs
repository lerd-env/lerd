import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const DOCS_DIR = fileURLToPath(new URL('..', import.meta.url))
const SECTIONS = ['.', 'getting-started', 'usage', 'features', 'reference', 'contributing']
// The landing page is covered by its translations, the changelog by config.ts.
const SET_ELSEWHERE = ['./index.md', './changelog.md']

const pages = SECTIONS.flatMap((dir) =>
  readdirSync(`${DOCS_DIR}/${dir}`).filter((f) => f.endsWith('.md')).map((f) => `${dir}/${f}`),
).filter((p) => !SET_ELSEWHERE.includes(p))

function field(page, name) {
  const frontmatter = readFileSync(`${DOCS_DIR}/${page}`, 'utf8').match(/^---\n([\s\S]*?)\n---\n/)?.[1] ?? ''
  return frontmatter.match(new RegExp(`^${name}:\\s*(.+)$`, 'm'))?.[1].replace(/^(['"])(.*)\1$/, '$2').trim()
}
const description = (page) => field(page, 'description')

// Without one a page falls back to the site-wide text, which search engines report as a duplicate.
test('every docs page has its own meta description', () => {
  assert.deepEqual(pages.filter((p) => !description(p)), [])
})

test('no two docs pages share a meta description', () => {
  const all = pages.map(description).filter(Boolean)
  assert.deepEqual(all.filter((d, i) => all.indexOf(d) !== i), [])
})

// The heading is the fallback, and one like "DNS" is too short for a search result. The site adds " | Lerd".
test('every docs page has a title long enough for search results', () => {
  assert.deepEqual(pages.filter((p) => (field(p, 'title') ?? '').length < 16), [])
})
