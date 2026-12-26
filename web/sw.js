// flotila's service worker (#833): the UI installable as an app and an
// offline page when the network is down.
//
// The build (vite.config.js, plugin flotila-sw) writes this file to dist/sw.js
// with one line in front: self.FLOTILA_BUILD = {version, assets}, the hashed
// files of that build under /assets/. A new release has a new version, so
// the browser installs a new worker and the page offers "Reload to update"
// (web/src/lib/pwa.svelte.js).
//
// Rules (test/ui/pwa.test.mjs checks them on this file):
//   - only same-origin GETs without an Authorization header;
//   - the shell: the build's hashed assets and a few static files, exact
//     paths only, cache first (they never change under one name);
//   - navigations to / (the UI uses #/ routes): always the network, the
//     offline page when it fails; the page itself is never stored;
//   - everything else (/api/, /ws, /hooks/, /status/, /badge/, /dl/,
//     /_flotila/, /legacy/, ...) is not touched: no respondWith, the
//     browser fetches it as if there were no worker.
const BUILD = self.FLOTILA_BUILD || { version: 'dev', assets: [] }
const CACHE = 'flotila-shell-' + BUILD.version
const OFFLINE = '/offline.html'
const STATIC = [OFFLINE, '/favicon.svg', '/theme.js', '/manifest.webmanifest',
  '/icons/icon-192.png', '/icons/icon-512.png', '/icons/icon-maskable-512.png', '/icons/apple-touch-icon.png']
const SHELL = new Set([...STATIC, ...BUILD.assets.filter((p) => typeof p === 'string' && p.startsWith('/assets/'))])

// route: 'shell' (from the cache), 'page' (network, offline page on
// failure) or '' (not handled).
function route(req) {
  if (req.method !== 'GET') return ''
  let url
  try { url = new URL(req.url) } catch { return '' }
  if (url.origin !== self.location.origin) return ''
  if (req.headers.get('authorization')) return ''
  if (req.mode === 'navigate') return url.pathname === '/' || url.pathname === '/index.html' ? 'page' : ''
  if (url.search) return ''
  return SHELL.has(url.pathname) ? 'shell' : ''
}

self.addEventListener('install', (e) => {
  // Without cookies: the shell is public, nothing personal is stored.
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll([...SHELL].map((p) => new Request(p, { cache: 'reload', credentials: 'omit' })))))
})

self.addEventListener('activate', (e) => {
  e.waitUntil(caches.keys()
    .then((keys) => Promise.all(keys.filter((k) => k.startsWith('flotila-shell-') && k !== CACHE).map((k) => caches.delete(k))))
    .then(() => self.clients.claim()))
})

// The page asks for the new worker to take over after the user chose
// "Reload to update".
self.addEventListener('message', (e) => {
  if (e.data && e.data.type === 'skip-waiting') self.skipWaiting()
})

self.addEventListener('fetch', (e) => {
  const kind = route(e.request)
  if (kind === 'shell') {
    const path = new URL(e.request.url).pathname
    e.respondWith(caches.open(CACHE).then((c) => c.match(path).then((hit) => hit || fetch(e.request))))
  } else if (kind === 'page') {
    e.respondWith(fetch(e.request).catch(() => caches.open(CACHE).then((c) => c.match(OFFLINE)).then((r) => r || Response.error())))
  }
})
