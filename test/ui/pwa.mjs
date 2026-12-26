// The installable UI in headless Chrome (#833): the built UI served like
// the control plane does (its CSP, /sw.js with Service-Worker-Allowed), the
// service worker registers and controls the page, the shell comes from its
// cache, a new release offers "Reload to update" and takes over on the
// click, and with the control plane gone the offline page shows.
// The rules themselves: test/ui/pwa.test.mjs.
//
//   (cd web && npm run build)
//   node test/ui/pwa.mjs                 # CHROME=/path/to/chrome if not found
import { createServer } from 'node:http'
import { readFileSync, existsSync, mkdtempSync, rmSync } from 'node:fs'
import { join, extname, normalize, dirname } from 'node:path'
import { spawn } from 'node:child_process'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { uiCSP, cspWatch } from './csp.mjs'

const dist = join(dirname(fileURLToPath(import.meta.url)), '../../internal/server/ui/dist')
if (!existsSync(join(dist, 'sw.js'))) { console.error('no UI build: run (cd web && npm ci && npm run build) first'); process.exit(2) }
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.png': 'image/png', '.webmanifest': 'application/manifest+json' }

let release = '' // appended to sw.js: a new release's worker
const seen = []
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
  seen.push(path)
  if (path.startsWith('/api/')) { res.writeHead(401, { 'content-type': 'application/json' }); res.end('{"error":"sign in"}'); return }
  const file = path === '/' ? join(dist, 'index.html') : join(dist, path)
  if (!file.startsWith(dist) || !existsSync(file)) { res.writeHead(404); res.end(); return }
  const h = { 'content-type': types[extname(file)] ?? 'application/octet-stream', 'content-security-policy': uiCSP, 'cache-control': 'no-cache' }
  if (path === '/sw.js') h['service-worker-allowed'] = '/'
  res.writeHead(200, h)
  res.end(path === '/sw.js' ? readFileSync(file, 'utf8') + release : readFileSync(file))
})
await new Promise((r) => server.listen(0, '127.0.0.1', r))
const origin = `http://127.0.0.1:${server.address().port}`

const chrome = process.env.CHROME || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); server.close(); process.exit(2) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-pwa-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', (d) => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', (c) => reject(new Error(`chrome exited (${c})`)))
})
const ws = new WebSocket(wsURL)
await new Promise((r) => ws.addEventListener('open', r, { once: true }))
let seq = 0
const waiting = new Map(), errors = []
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && waiting.has(m.id)) { const { resolve, reject } = waiting.get(m.id); waiting.delete(m.id); m.error ? reject(new Error(m.error.message)) : resolve(m.result) }
  if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text)
})
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq; waiting.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params, sessionId }))
})
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

let failed = 0
const check = (ok, what) => { console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`); if (!ok) failed++ }

try {
  const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
  const { sessionId: s } = await send('Target.attachToTarget', { targetId, flatten: true })
  await send('Runtime.enable', {}, s)
  await send('Page.enable', {}, s)
  await send('Page.addScriptToEvaluateOnNewDocument', { source: cspWatch }, s)
  const ev = async (expression) => (await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }, s)).result.value
  const until = async (expr, ms = 10000) => { for (let t = 0; t < ms; t += 200) { if (await ev(expr)) return true; await sleep(200) } return false }

  await send('Page.navigate', { url: origin + '/#/' }, s)
  check(await until(`navigator.serviceWorker.getRegistration().then((r) => r?.active?.state === 'activated')`), 'the service worker registers and activates')
  check(await ev(`navigator.serviceWorker.getRegistration().then((r) => r.scope)`) === origin + '/', 'its scope is /')
  check(await ev(`caches.keys().then((ks) => ks.length === 1 && ks[0].startsWith('flotila-shell-'))`), 'one shell cache')
  const cached = await ev(`caches.open('x').then(() => caches.keys()).then(async (ks) => (await (await caches.open(ks[0])).keys()).map((r) => new URL(r.url).pathname))`)
  check(cached.includes('/offline.html') && cached.some((p) => p.startsWith('/assets/')) && !cached.some((p) => p.startsWith('/api') || p === '/'), `the cache holds the shell only (${cached.length} files)`)
  check(await ev(`fetch('/manifest.webmanifest').then((r) => r.json()).then((m) => m.display === 'standalone')`), 'the manifest loads')

  await send('Page.reload', {}, s)
  await until(`!!navigator.serviceWorker.controller`)
  seen.length = 0
  await send('Page.reload', {}, s)
  await until(`document.readyState === 'complete'`)
  await sleep(500)
  check(await ev(`!!navigator.serviceWorker.controller`), 'the worker controls the page')
  check(!seen.some((p) => p.startsWith('/assets/')), 'assets come from the cache')
  check(seen.includes('/'), 'the page itself from the network')

  // A new release: a worker that differs, found by an update check.
  release = '\n// next release\n'
  await ev(`window.__before = 1; navigator.serviceWorker.getRegistration().then((r) => r.update())`)
  check(await until(`document.body.innerText.includes('Reload to update')`), 'a new release offers "Reload to update"')
  await ev(`[...document.querySelectorAll('button')].find((b) => b.textContent.includes('Reload to update')).click()`)
  check(await until(`!window.__before && document.readyState === 'complete'`), 'the click reloads the page under the new worker')

  // The control plane is gone: the offline page.
  server.closeAllConnections()
  await new Promise((r) => server.close(r))
  await send('Page.reload', {}, s)
  check(await until(`document.title === 'flotila: offline'`), 'offline: the offline page shows')
  check(errors.length === 0, 'no errors or CSP violations' + (errors.length ? ': ' + errors.join('; ') : ''))
} catch (e) {
  console.error(e); failed++
} finally {
  proc.kill()
  server.close()
  try { rmSync(profile, { recursive: true, force: true }) } catch {}
}
console.log(failed ? `${failed} failed` : 'all passed')
process.exit(failed ? 1 : 0)
