import { before, beforeEach, test } from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import vue from '@vitejs/plugin-vue'
import { JSDOM } from 'jsdom'
import { VIDEOS } from './landing-data.js'
import en from './i18n/en.js'

// VitePress and its data loaders only run inside a site build, so the page is
// bundled with stand-ins for them and mounted for real.
const page = fileURLToPath(new URL('./components/LandingPage.vue', import.meta.url))
const MODULES = {
  entry: `import { createApp } from 'vue'; import Page from ${JSON.stringify(page)}; createApp(Page).mount('#app')`,
  vitepress: `import { ref } from 'vue'
    const data = { isDark: ref(true), frontmatter: ref({ t: window.copy }), lang: ref(window.lang), page: ref({ relativePath: 'index.md' }) }
    export const useData = () => data
    export const withBase = (p) => p`,
  'stars.data': 'export const data = { stars: 1 }',
  'store.data': 'export const data = { frameworks: 1, services: 1, plugins: 1, builtin: [] }',
}
const modules = {
  name: 'modules', enforce: 'pre',
  resolveId(id) {
    const name = Object.keys(MODULES).find((m) => id === m || id.endsWith(`/${m}`))
    return name && `\0${name}`
  },
  load: (id) => MODULES[id.slice(1)],
}

let code
before(async () => {
  const { output } = await build({
    configFile: false, publicDir: false, logLevel: 'error', plugins: [modules, vue()],
    build: { write: false, minify: false, rollupOptions: { input: 'entry', output: { format: 'iife' } } },
  })
  code = output.find((o) => o.type === 'chunk').code
})

let window, document, animations, reduced
const tick = () => new Promise((r) => setTimeout(r))
const player = () => document.querySelector('.player')
const thumbs = () => [...document.querySelectorAll('#video button')]
async function open(i = 0) { thumbs()[i].focus(); thumbs()[i].click(); await tick() }
async function finishAnimations() { for (const a of animations.splice(0)) a.onfinish?.(); await tick() }
function mount(lang) {
  ({ window } = new JSDOM('<div id="app"></div>', { runScripts: 'outside-only', pretendToBeVisual: true }))
  document = window.document
  animations = []
  Object.assign(window, {
    copy: en, lang,
    matchMedia: () => ({ matches: reduced, addEventListener() {}, removeEventListener() {} }),
    IntersectionObserver: class { observe() {} disconnect() {} },
  })
  window.Element.prototype.animate = () => { const a = {}; animations.push(a); return a }
  window.eval(code)
}
beforeEach(() => { reduced = false; mount('en-US') })

test('nothing from YouTube is on the page until a video is played', async () => {
  assert.doesNotMatch(document.body.innerHTML, /youtube|ytimg/)
  await open()
  assert.match(player().querySelector('iframe').src, new RegExp(`^https://www\\.youtube-nocookie\\.com/embed/${VIDEOS[0].id}\\?`))
  assert.equal(document.activeElement.className, 'player-x')
  assert.equal(document.documentElement.style.overflow, 'hidden')
})

const CLOSERS = {
  'the close button': () => document.querySelector('.player-x').click(),
  Escape: () => document.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape' })),
  'a click outside': () => document.querySelector('.player-bg').click(),
}
for (const [name, close] of Object.entries(CLOSERS)) {
  test(`${name} stops the video at once and gives the page back`, async () => {
    await open()
    await finishAnimations()
    close()
    await tick()
    assert.equal(document.querySelector('iframe'), null, 'the video plays on while the player shrinks')
    await finishAnimations()
    assert.equal(player(), null)
    assert.equal(document.activeElement, thumbs()[0])
    assert.equal(document.documentElement.style.overflow, '')
  })
}

test('a visitor who asked for less motion gets no zoom', async () => {
  reduced = true
  await open()
  assert.equal(animations.length, 0)
  document.querySelector('.player-x').click()
  await tick()
  assert.equal(player(), null)
})

test('a video in one language shows on that page only', async () => {
  assert.equal(thumbs().length, VIDEOS.filter((v) => !v.lang).length)
  mount('es')
  assert.equal(thumbs().length, VIDEOS.filter((v) => !v.lang || v.lang === 'es').length)
  await open(1)
  assert.match(player().querySelector('iframe').src, new RegExp(VIDEOS[1].id))
})
