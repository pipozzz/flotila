// The installable UI (#833): the manifest, the icons, the service worker's
// rules (web/sw.js, run in a fake worker scope) and the built dist/sw.js
// when there is a build.
//
//   node --test test/ui/pwa.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'
import { installHint } from '../../web/src/lib/pwa.js'

const web = fileURLToPath(new URL('../../web/', import.meta.url))
const dist = fileURLToPath(new URL('../../internal/server/ui/dist/', import.meta.url))
const ORIGIN = 'https://flotila.example.com'

// pngSize reads a PNG's width and height from its IHDR chunk.
function pngSize(file) {
  const b = readFileSync(file)
  assert.equal(b.toString('latin1', 1, 4), 'PNG', file + ': not a PNG')
  return `${b.readUInt32BE(16)}x${b.readUInt32BE(20)}`
}

test('manifest: valid, installable, icons of the stated sizes', () => {
  const m = JSON.parse(readFileSync(web + 'public/manifest.webmanifest', 'utf8'))
  assert.equal(m.name, 'flotila')
  assert.ok(m.short_name)
  assert.equal(m.display, 'standalone')
  assert.equal(m.scope, '/')
  assert.ok(m.start_url.startsWith('/'), 'start_url inside the scope')
  assert.match(m.theme_color, /^#[0-9a-f]{6}$/)
  assert.match(m.background_color, /^#[0-9a-f]{6}$/)
  const pngs = m.icons.filter((i) => i.type === 'image/png')
  for (const i of pngs) assert.equal(pngSize(web + 'public' + i.src), i.sizes, i.src)
  assert.ok(pngs.some((i) => i.sizes === '192x192' && i.purpose.includes('any')), 'a 192 px icon')
  assert.ok(pngs.some((i) => i.sizes === '512x512' && i.purpose.includes('any')), 'a 512 px icon')
  assert.ok(pngs.some((i) => i.purpose.includes('maskable')), 'a maskable icon')
  for (const i of m.icons) assert.ok(existsSync(web + 'public' + i.src), i.src)
  for (const s of m.shortcuts ?? []) assert.match(s.url, /^\/#\//)
  assert.equal(pngSize(web + 'public/icons/apple-touch-icon.png'), '180x180')
})

test('index.html links the manifest and the touch icon', () => {
  const html = readFileSync(web + 'index.html', 'utf8')
  assert.match(html, /<link rel="manifest" href="\/manifest.webmanifest"/)
  assert.match(html, /<link rel="apple-touch-icon" href="\/icons\/apple-touch-icon.png"/)
  assert.match(html, /theme-color[^>]+prefers-color-scheme: dark/)
})

test('offline page: no script (the CSP), a way back', () => {
  const html = readFileSync(web + 'public/offline.html', 'utf8')
  assert.doesNotMatch(html, /<script|\son[a-z]+=/i)
  assert.match(html, /href="\/"/)
})

// worker runs a service worker's source in a fake scope and returns its
// listeners, route() and what the cache holds.
function worker(src, build) {
  const listeners = {}, store = new Map(), deleted = []
  const cache = {
    addAll: async (reqs) => { for (const r of reqs) store.set(new URL(r.url, ORIGIN).pathname, r) },
    match: async (p) => (store.has(p) ? { cached: p } : undefined),
  }
  const ctx = {
    FLOTILA_BUILD: build,
    location: new URL(ORIGIN + '/sw.js'),
    addEventListener: (k, f) => { listeners[k] = f },
    caches: { open: async () => cache, keys: async () => ['flotila-shell-old', 'other', 'flotila-shell-' + (build?.version ?? 'dev')], delete: async (k) => deleted.push(k) },
    clients: { claim: async () => {} },
    skipWaiting: () => { ctx.skipped = true },
    fetch: async () => { throw new TypeError('offline') },
    Request: class { constructor(url, init) { this.url = url; Object.assign(this, init) } },
    Response: { error: () => ({ error: true }) },
    URL, Set, Promise,
  }
  ctx.self = ctx
  vm.createContext(ctx)
  vm.runInContext(src, ctx)
  return { ctx, listeners, store, deleted }
}

const req = (path, { method = 'GET', mode = 'cors', auth = '', origin = ORIGIN } = {}) =>
  ({ url: origin + path, method, mode, headers: { get: (h) => (h === 'authorization' ? auth || null : null) } })

const build = { version: 'abc123', assets: ['/assets/index-1.js', '/assets/index-2.css'] }

test('sw: only the shell and navigations to / are handled', () => {
  const { ctx } = worker(readFileSync(web + 'sw.js', 'utf8'), build)
  const r = (...a) => ctx.route(req(...a))
  assert.equal(r('/assets/index-1.js'), 'shell')
  assert.equal(r('/offline.html'), 'shell')
  assert.equal(r('/manifest.webmanifest'), 'shell')
  assert.equal(r('/', { mode: 'navigate' }), 'page')
  assert.equal(r('/?mock', { mode: 'navigate' }), 'page')
  assert.equal(r('/index.html', { mode: 'navigate' }), 'page')
  for (const p of ['/api/me', '/api/events?after=1', '/ws/exec', '/hooks/deploy/x', '/status/shop', '/badge/x.svg',
    '/dl/dump/x', '/_flotila/auth/check', '/legacy/', '/metrics', '/ping/x', '/ack/x', '/invite/x', '/wake/_domain/x',
    '/oncall/ical/x.ics', '/assets/not-in-the-build.js', '/assets/index-1.js?x=1', '/', '/index.html', '/sw.js']) {
    assert.equal(r(p), '', p)
  }
  for (const p of ['/status/shop', '/legacy/', '/invite/x', '/api/me', '/_flotila/auth/check']) assert.equal(r(p, { mode: 'navigate' }), '', 'navigate ' + p)
  assert.equal(r('/assets/index-1.js', { method: 'POST' }), '')
  assert.equal(r('/assets/index-1.js', { auth: 'Bearer x' }), '', 'credentials in a header')
  assert.equal(r('/assets/index-1.js', { origin: 'https://evil.example' }), '', 'other origin')
  assert.equal(r('/', { mode: 'navigate', origin: 'https://evil.example' }), '')
})

test('sw: install caches the shell without cookies, activate drops old caches', async () => {
  const { listeners, store, deleted } = worker(readFileSync(web + 'sw.js', 'utf8'), build)
  let p
  listeners.install({ waitUntil: (x) => { p = x } })
  await p
  assert.ok(store.has('/assets/index-1.js') && store.has('/offline.html'))
  for (const r of store.values()) assert.equal(r.credentials, 'omit')
  assert.ok(![...store.keys()].some((k) => k.startsWith('/api') || k === '/' || k === '/index.html'))
  listeners.activate({ waitUntil: (x) => { p = x } })
  await p
  assert.deepEqual(deleted, ['flotila-shell-old'])
})

test('sw: offline navigation gets the offline page, other requests untouched', async () => {
  const { listeners, store, ctx } = worker(readFileSync(web + 'sw.js', 'utf8'), build)
  store.set('/offline.html', {})
  let resp = null
  listeners.fetch({ request: req('/', { mode: 'navigate' }), respondWith: (x) => { resp = x } })
  assert.deepEqual(await resp, { cached: '/offline.html' })
  resp = null
  listeners.fetch({ request: req('/api/me'), respondWith: (x) => { resp = x } })
  assert.equal(resp, null, 'no respondWith for the API')
  listeners.message({ data: { type: 'skip-waiting' } })
  assert.equal(ctx.skipped, true)
})

test('built sw.js lists files of the build', { skip: !existsSync(dist + 'sw.js') && 'no web build' }, () => {
  const src = readFileSync(dist + 'sw.js', 'utf8')
  const m = src.match(/^self\.FLOTILA_BUILD = (.+)$/m)
  assert.ok(m, 'the build line')
  const b = JSON.parse(m[1])
  assert.match(b.version, /^[0-9a-f]{12}$/)
  assert.ok(b.assets.length > 0)
  for (const a of b.assets) assert.ok(existsSync(dist + a.slice(1)), a + ' exists')
  assert.ok(!b.assets.some((a) => /\/mock-/.test(a)), 'the mock is not cached')
  for (const f of ['offline.html', 'manifest.webmanifest', 'icons/icon-192.png']) assert.ok(existsSync(dist + f), f)
  const { ctx } = worker(src, undefined)
  assert.equal(ctx.route(req(b.assets[0])), 'shell')
})

test('install hint', () => {
  assert.equal(installHint({ standalone: true, prompt: true }), 'installed')
  assert.equal(installHint({ prompt: true }), 'prompt')
  assert.equal(installHint({ secure: false }), 'insecure')
  assert.equal(installHint({ ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148 Safari/604.1' }), 'ios')
  assert.equal(installHint({ ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1' }), 'ios')
  assert.equal(installHint({ ua: 'Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0' }), 'menu')
})
