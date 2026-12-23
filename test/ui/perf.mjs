#!/usr/bin/env node
// UI performance with a large fleet (#550): headless Chrome walks the demo
// with ?mock&large (30 projects, ~300 apps, 100 databases, 10k events)
// and prints, per page, the time until the page settles (the last DOM
// change before 600 ms of quiet), the API calls it made (counted through
// the demo's __flotilaMockCall hook) and the long tasks (> 50 ms) on the
// main thread.
//
//   (cd web && npm ci && npm run build) && node test/ui/perf.mjs
//   node test/ui/perf.mjs --small          # plain ?mock, for comparison
//   node test/ui/perf.mjs --json out.json  # the numbers as JSON too
//
// "Time to content" includes the demo's simulated latency (180 ms per
// call), so a page that waits for a chain of calls is slower than one
// that sends them all at once. Node 22+, no npm packages; CHROME as in
// test/ui/first-run.mjs (a local Chrome or the headless-shell wrapper).
import { spawn } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'

const { values: opt } = parseArgs({ options: {
  small: { type: 'boolean' }, json: { type: 'string' }, runs: { type: 'string', default: '1' }, help: { type: 'boolean', short: 'h' },
} })
if (opt.help) {
  console.log('usage: node test/ui/perf.mjs [--small] [--json FILE] [--runs N]')
  process.exit(0)
}
const here = dirname(fileURLToPath(import.meta.url))
const dist = join(here, '../../internal/server/ui/dist')
if (!existsSync(join(dist, 'index.html'))) {
  console.error('no UI build: run (cd web && npm ci && npm run build) first')
  process.exit(2)
}
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.json': 'application/json', '.png': 'image/png', '.ico': 'image/x-icon', '.webmanifest': 'application/manifest+json' }
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
  const file = path === '/' ? join(dist, 'index.html') : join(dist, path)
  if (!file.startsWith(dist) || !existsSync(file)) { res.writeHead(404); res.end('not found'); return }
  res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream' })
  res.end(readFileSync(file))
})
await new Promise(r => server.listen(0, '127.0.0.1', r))
const base = `http://127.0.0.1:${server.address().port}/?mock${opt.small ? '' : '&large'}`

const chrome = process.env.CHROME || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); server.close(); process.exit(2) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-perf-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--hide-scrollbars', '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', d => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', c => reject(new Error(`chrome exited (${c}): ${chromeLog.slice(-500)}`)))
})
const ws = new WebSocket(wsURL)
await new Promise(r => ws.addEventListener('open', r, { once: true }))
let seq = 0
const waiting = new Map()
const errors = []
let current = 'sign-in'
ws.addEventListener('message', e => {
  const m = JSON.parse(e.data)
  if (m.id && waiting.has(m.id)) { const { resolve, reject } = waiting.get(m.id); waiting.delete(m.id); m.error ? reject(new Error(m.error.message)) : resolve(m.result) }
  else if (m.method === 'Runtime.exceptionThrown') errors.push(current + ': ' + (m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text))
})
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq; waiting.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params, sessionId }))
})
const sleep = ms => new Promise(r => setTimeout(r, ms))
function done(code) {
  try { proc.kill() } catch {}
  server.close()
  rmSync(profile, { recursive: true, force: true })
  process.exit(code)
}

const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
const s = (m, p) => send(m, p, sessionId)
await s('Page.enable')
await s('Runtime.enable')
await s('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] })
// Counters in the page: API calls (the demo's hook), long tasks, the last
// DOM change.
await s('Page.addScriptToEvaluateOnNewDocument', { source: `
  window.__perf = { calls: [], long: [], last: 0, debug: ${process.env.PERF_DEBUG ? '[]' : 'null'} }
  globalThis.__flotilaMockCall = (method, path) => __perf.calls.push({ t: performance.now(), call: method + ' ' + path })
  new PerformanceObserver((l) => { for (const e of l.getEntries()) __perf.long.push({ t: e.startTime, d: e.duration }) }).observe({ type: 'longtask', buffered: true })
  // The header's "updated 3s ago" ticks every second: not the page.
  new MutationObserver((ms) => {
    const el = (m) => m.target.nodeType === 3 ? m.target.parentElement : m.target
    ms = ms.filter((m) => !el(m)?.closest?.('[aria-live="off"]'))
    if (!ms.length) return
    __perf.last = performance.now()
    if (__perf.debug) for (const m of ms) __perf.debug.push(Math.round(performance.now()) + ' ' + el(m)?.outerHTML?.slice(0, 140))
  }).observe(document, { subtree: true, childList: true, characterData: true, attributes: true })
` })
const js = async (expr) => {
  const r = await s('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text)
  return r.result.value
}

// settle: waits until nothing changed in the DOM for 600 ms (at most 15 s
// after start) and reports what happened since start.
async function settle(start) {
  return js(`new Promise((resolve) => {
    const t0 = ${start}
    const tick = () => {
      const now = performance.now()
      if ((now - Math.max(__perf.last, t0) > 600) || now - t0 > 15000) {
        const end = Math.max(__perf.last, t0)
        const calls = __perf.calls.filter((c) => c.t >= t0)
        const long = __perf.long.filter((l) => l.t >= t0)
        resolve({ ms: Math.round(end - t0), calls: calls.length, distinct: new Set(calls.map((c) => c.call.split('?')[0])).size,
          long: long.length, longMs: Math.round(long.reduce((n, l) => n + l.d, 0)), maxLong: Math.round(Math.max(0, ...long.map((l) => l.d))),
          sample: calls.map((c) => c.call) })
      } else setTimeout(tick, 50)
    }
    tick()
  })`)
}
// go: a page by its hash; ready (a JS expression) must turn true before the
// page counts as loaded (so a quiet moment before its data does not end it).
async function go(hash, ready = 'true') {
  await js(`location.hash = '#/plan'`)
  await sleep(800)
  const start = await js(`performance.now()`)
  await js(`location.hash = ${JSON.stringify(hash)}`)
  await js(`new Promise((r) => { const t = performance.now(); const f = () => ((${ready}) || performance.now() - t > 15000) ? r() : setTimeout(f, 20); f() })`)
  const r = await settle(start)
  if (process.env.PERF_DEBUG) console.log(hash, [...new Set(await js(`__perf.debug.splice(0).slice(-300)`))].slice(-8).join('\n  '))
  return r
}

await s('Page.navigate', { url: base })
await js(`new Promise((r) => { const f = () => document.querySelector('#u') ? r() : setTimeout(f, 50); f() })`)
await js(`(() => {
  const set = (id, v) => { const e = document.getElementById(id); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(e, v); e.dispatchEvent(new Event('input', { bubbles: true })) }
  set('u', 'peter'); set('p', 'demo-password')
  document.getElementById('u').form.requestSubmit()
})()`)
const first = await js(`performance.now()`)
await js(`new Promise((r) => { const f = () => document.querySelector('#h-projects') ? r() : setTimeout(f, 50); f() })`)
const signIn = await settle(first)

const count = (sel, n = 1) => `document.querySelectorAll(${JSON.stringify(sel)}).length >= ${n}`
const text = (t) => `document.body.innerText.includes(${JSON.stringify(t)})`
const project = opt.small ? 'sites' : 'atlas'
const pages = [
  ['Overview', '#/', count('#h-projects ~ div article')],
  ['Project settings (shop)', '#/p/shop/settings', text('Environments')],
  [`Project settings (${project})`, `#/p/${project}/settings`, text('Environments')],
  [`Environment map (${project}/production)`, `#/p/${project}/production`, `${text('production')} && (localStorage.setItem('envView', 'canvas'), true)`],
  [`Environment list (${project}/production)`, `#/p/${project}/production`, 'true', `localStorage.setItem('envView', 'list')`],
  ['Events', '#/events', count('ol[aria-label^="Events"][aria-busy="false"] li')],
  ['Logs', '#/logs', text('Logs')],
  ['Security (scans + licenses)', '#/security', count('#h-lics') + ' && ' + count('tbody tr', 2)],
]
const results = []
for (let run = 0; run < Number(opt.runs); run++) {
  for (const [name, hash, ready, before] of pages) {
    current = name
    if (before) await js(before)
    else if (name.startsWith('Environment map')) await js(`localStorage.setItem('envView', 'canvas')`)
    const r = await go(hash, ready)
    r.rows = await js(`document.querySelectorAll('tr, li, article').length`)
    results.push({ name, ...r })
  }
  current = 'command palette'
  // The command palette: open with Ctrl+K, type "web" a key at a time.
  await js(`location.hash = '#/'`)
  await sleep(800)
  const start = await js(`performance.now()`)
  await s('Input.dispatchKeyEvent', { type: 'keyDown', key: 'k', code: 'KeyK', windowsVirtualKeyCode: 75, modifiers: 2 })
  await s('Input.dispatchKeyEvent', { type: 'keyUp', key: 'k', code: 'KeyK', windowsVirtualKeyCode: 75, modifiers: 2 })
  await sleep(100)
  for (const ch of 'web') { await s('Input.insertText', { text: ch }); await sleep(60) }
  const pal = await settle(start)
  results.push({ name: 'Command palette ("web")', ...pal, rows: await js(`document.querySelectorAll('[role=option]').length`) })
  await s('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  current = 'licenses filter'
  // Filtering the licenses table: type "gpl" into its filter.
  await go('#/security', count('#h-lics') + ' && ' + count('tbody tr', 2))
  const fstart = await js(`performance.now()`)
  await js(`document.querySelector('input[aria-label="Filter apps by name or license"]').focus()`)
  for (const ch of 'mit') { await s('Input.insertText', { text: ch }); await sleep(40) }
  results.push({ name: 'Licenses filter (typing "mit")', ...await settle(fstart), rows: await js(`document.querySelectorAll('tbody tr').length`) })
}
results.unshift({ name: 'Sign-in to Overview', ...signIn, rows: 0 })

const pad = (s, n) => String(s).padEnd(n)
console.log(`${opt.small ? '?mock' : '?mock&large'}`)
console.log(pad('page', 44) + pad('settled ms', 12) + pad('API calls', 11) + pad('long tasks', 12) + pad('long ms', 9) + pad('max long', 10) + 'rows')
for (const r of results) console.log(pad(r.name, 44) + pad(r.ms, 12) + pad(`${r.calls} (${r.distinct})`, 11) + pad(r.long, 12) + pad(r.longMs, 9) + pad(r.maxLong, 10) + r.rows)
if (process.env.PERF_CALLS) for (const r of results) console.log(r.name, r.sample.join('\n  '))
if (opt.json) writeFileSync(opt.json, JSON.stringify(results.map(({ sample, ...r }) => r), null, 2))
if (errors.length) { console.error('uncaught:', errors.map((e) => e.split('\n')[0]).join('\n')); done(1) }
done(0)
