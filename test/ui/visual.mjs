#!/usr/bin/env node
// Visual regression of the UI on its demo data (?mock): a fixed set of
// pages × light/dark × 1440 and 390 px wide (and a few pages in the
// high-contrast themes hc-light/hc-dark at 1440, #758), compared pixel by pixel with
// the baselines committed in test/ui/visual/baseline/. A page whose share
// of changed pixels is over its threshold fails the run (exit 1); the
// report (diff images, expected and actual) is written to the out dir.
//
//   (cd web && npm ci && npm run build) && node test/ui/visual.mjs
//   (cd web && npm run visual)                  # the same
//   node test/ui/visual.mjs --update            # rewrite changed baselines
//   node test/ui/visual.mjs app database        # only these pages
//   node test/ui/visual.mjs --theme dark --width 390
//   node test/ui/visual.mjs --theme hc-dark      # the high-contrast shots
//
// Deterministic by construction, not by loose thresholds: every shot gets
// its own browser context (no storage carried over) and an injected script
// freezes the clock (Date at FROZEN, the time zone UTC, locale en-US),
// seeds Math.random, never fires setInterval or a setTimeout of 1 s or
// more (polling, mock progressions, toasts going away), and switches off
// animations, transitions and the caret. A shot is taken once the page is
// quiet: no short timer pending, no request in flight, no DOM change and
// the fonts loaded, for QUIET ms in a row.
//
// Baselines depend on the browser's text rendering: make them with the
// same Chrome the checks run with. The reference is the chromedp/
// headless-shell image (see test/ui/first-run.mjs for the wrapper that runs
// it as CHROME). Node 22+, no npm packages.
import { spawn } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'
import { decode, diff, encode } from './png.mjs'

const { values: opt, positionals: only } = parseArgs({ allowPositionals: true, options: {
  update: { type: 'boolean' }, out: { type: 'string' }, theme: { type: 'string' }, width: { type: 'string' },
  jobs: { type: 'string', default: '4' }, tolerance: { type: 'string', default: '16' },
  list: { type: 'boolean' }, help: { type: 'boolean', short: 'h' },
} })
if (opt.help) {
  console.log(`usage: node test/ui/visual.mjs [--update] [--out DIR] [--theme light|dark|hc-light|hc-dark] [--width 1440|390]
                            [--jobs N] [--tolerance 0-255] [--list] [PAGE...]`)
  process.exit(0)
}

// The pages: name, hash route, fresh (the first-run demo, ?mock&fresh),
// threshold (share of changed pixels in %, default 0.1), scroll (a
// selector scrolled to the top before the shot), click (a selector
// clicked before the shot: a panel open), narrowDark (dark
// at 390 px too; the other pages are narrow in light only, which keeps the
// baselines under about 10 MB: dark mode is the same layout in other tokens),
// hc (also in hc-light and hc-dark at 1440 px).
const pages = [
  { name: 'overview', route: '#/', narrowDark: true, hc: true },
  { name: 'environment', route: '#/p/shop/production', narrowDark: true, hc: true },
  { name: 'environment-list', route: '#/p/shop/production?view=list&cols=type,status,instances,labels,cpu,cost,deployed&group=status&scope=project' },
  { name: 'app', route: '#/apps/shop--production--web', narrowDark: true, hc: true },
  { name: 'app-metrics', route: '#/apps/shop--production--web/metrics' },
  { name: 'app-diagnose', route: '#/apps/analytics--production--plausible/diagnose' },
  { name: 'app-form', route: '#/apps/shop--production--web/edit', narrowDark: true },
  { name: 'app-new', route: '#/p/shop/production/new' },
  { name: 'database', route: '#/addons/shop--production--main', narrowDark: true },
  { name: 'rollouts', route: '#/rollouts' },
  { name: 'watches', route: '#/watches' },
  { name: 'approvals', route: '#/approvals' },
  { name: 'templates', route: '#/templates' },
  { name: 'deploy-repo', route: '#/new?repo=https%3A%2F%2Fgithub.com%2Facme%2Fshop' },
  { name: 'template-deploy', route: '#/p/shop/staging/template/actual-budget' },
  { name: 'logs', route: '#/logs' },
  { name: 'logs-context', route: '#/logs?at=2026-12-01T09:49:59.000Z&ctx=5', click: '[aria-busy] button[aria-expanded]', scroll: '#log-at' },
  { name: 'traces', route: '#/traces' },
  { name: 'uptime', route: '#/uptime' },
  { name: 'events', route: '#/events' },
  { name: 'incidents', route: '#/incidents' },
  { name: 'oncall', route: '#/oncall' },
  { name: 'security', route: '#/security' },
  { name: 'access', route: '#/access' },
  { name: 'access-review', route: '#/p/shop/settings/safety/access-review', scroll: '#ps-access-review' },
  { name: 'env-matrix', route: '#/p/shop/settings/env/env-matrix?app=web', scroll: '#ps-env-matrix' },
  { name: 'inbox', route: '#/inbox', narrowDark: true },
  { name: 'inbox-panel', route: '#/', click: 'button[aria-label^="Inbox"]', narrowDark: true },
  { name: 'users', route: '#/users' },
  { name: 'users-security', route: '#/users/security' },
  { name: 'notifications', route: '#/notifications' },
  { name: 'cluster', route: '#/cluster' },
  { name: 'cluster-capacity', route: '#/cluster', click: '#pool-workers summary', scroll: '#h-capacity' },
  { name: 'cluster-rebalance', route: '#/cluster', click: '#rebalance' },
  { name: 'edge', route: '#/edge' },
  { name: 'storage', route: '#/storage' },
  { name: 'storage-add', route: '#/storage', click: '#add-server' },
  { name: 'components', route: '#/components' },
  { name: 'autoscaling', route: '#/autoscaling' },
  { name: 'autoscaling-group', route: '#/autoscaling/workers' },
  { name: 'system', route: '#/system' },
  { name: 'tv', route: '#/tv/shop/overview' },
  { name: 'setup', route: '#/setup', fresh: true, narrowDark: true },
]
const themes = ['light', 'dark', 'hc-light', 'hc-dark']
const widths = { 1440: 900, 390: 844 } // width → viewport height
const FROZEN = Date.parse('2026-12-01T10:00:00Z')
const QUIET = 400
const THRESHOLD = 0.1

const here = dirname(fileURLToPath(import.meta.url))
const dist = join(here, '../../internal/server/ui/dist')
const baseDir = join(here, 'visual/baseline')
const outDir = resolve(opt.out ?? join(here, 'visual/out'))
const tolerance = Number(opt.tolerance)

const shots = []
for (const p of pages) {
  if (only.length && !only.includes(p.name)) continue
  for (const width of Object.keys(widths).map(Number)) {
    if (opt.width && Number(opt.width) !== width) continue
    for (const theme of themes) {
      if (opt.theme && opt.theme !== theme) continue
      if (width < 1000 && theme === 'dark' && !p.narrowDark) continue
      if (theme.startsWith('hc-') && (!p.hc || width < 1000)) continue
      shots.push({ ...p, theme, width, height: widths[width], file: `${p.name}-${theme}-${width}.png` })
    }
  }
}
if (opt.list) { for (const s of shots) console.log(s.file, s.route); process.exit(0) }
const unknown = only.filter((n) => !pages.some((p) => p.name === n))
if (unknown.length) { console.error(`unknown page: ${unknown.join(', ')} (--list shows them)`); process.exit(2) }
if (!shots.length) { console.error('nothing to shoot'); process.exit(2) }
if (!existsSync(join(dist, 'index.html'))) {
  console.error('no UI build: run (cd web && npm ci && npm run build) first')
  process.exit(2)
}

// The page server: files from dist, index.html for "/", 404 otherwise.
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.json': 'application/json', '.png': 'image/png', '.ico': 'image/x-icon', '.webmanifest': 'application/manifest+json' }
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
  const file = path === '/' ? join(dist, 'index.html') : join(dist, path)
  if (!file.startsWith(dist) || !existsSync(file)) { res.writeHead(404); res.end('not found'); return }
  res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream' })
  res.end(readFileSync(file))
})
await new Promise((r) => server.listen(0, '127.0.0.1', r))
const origin = `http://127.0.0.1:${server.address().port}`

const chrome = process.env.CHROME || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); server.close(); process.exit(2) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-visual-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--hide-scrollbars', '--no-first-run', '--no-default-browser-check', '--font-render-hinting=none',
  '--disable-lcd-text', '--force-color-profile=srgb', '--disable-renderer-backgrounding',
  '--disable-background-timer-throttling', '--disable-backgrounding-occluded-windows',
  // Rasterize the same way each time (no partial tiles, one thread).
  '--disable-partial-raster', '--num-raster-threads=1', '--disable-skia-runtime-opts', 'about:blank'],
{ stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', (d) => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', (c) => reject(new Error(`chrome exited (${c}): ${chromeLog.slice(-500)}`)))
})

// Minimal CDP client.
const ws = new WebSocket(wsURL)
await new Promise((r) => ws.addEventListener('open', r, { once: true }))
let seq = 0
const waiting = new Map(), listeners = new Set()
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && waiting.has(m.id)) { const { resolve, reject } = waiting.get(m.id); waiting.delete(m.id); m.error ? reject(new Error(m.error.message)) : resolve(m.result) }
  else listeners.forEach((f) => f(m))
})
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq; waiting.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params, sessionId }))
})
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// Runs in every document before the app: the frozen world.
const injected = (theme, fresh) => `(() => {
  const T = ${FROZEN}, R = Date
  function D(...a) {
    if (!new.target) return new R(T).toString()
    return a.length ? new R(...a) : new R(T)
  }
  D.prototype = R.prototype
  D.now = () => T; D.parse = R.parse; D.UTC = R.UTC
  globalThis.Date = D
  // mulberry32, the same sequence in every document.
  let s = 0x9e3779b9
  Math.random = () => {
    s = (s + 0x6d2b79f5) | 0
    let t = Math.imul(s ^ (s >>> 15), 1 | s)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
  // Timers: short ones run (the demo's latency, debounces) and are
  // counted; long ones and intervals never fire (polling, toasts).
  const st = setTimeout, ct = clearTimeout
  const live = new Set()
  let fake = 1e9
  const vis = globalThis.__visual = { live, changed: 0 }
  globalThis.setTimeout = function (fn, ms, ...a) {
    if ((Number(ms) || 0) >= 1000) return ++fake
    const id = st(() => { live.delete(id); vis.changed++; if (typeof fn === 'function') fn(...a) }, ms)
    live.add(id)
    return id
  }
  globalThis.clearTimeout = (id) => { live.delete(id); ct(id) }
  globalThis.setInterval = () => ++fake
  globalThis.clearInterval = () => {}
  new MutationObserver(() => vis.changed++).observe(document, { subtree: true, childList: true, attributes: true, characterData: true })
  try {
    localStorage.setItem('theme', '${theme.replace(/^hc-/, '')}')
    ${theme.startsWith('hc-') ? "localStorage.setItem('contrast', 'high')" : ''}
    ${fresh ? "sessionStorage.setItem('flotila-token', 'install-token-of-the-demo')" : ''}
  } catch {}
  const css = '*, *::before, *::after { animation: none !important; transition: none !important; caret-color: transparent !important; scroll-behavior: auto !important }'
  const add = () => { const st = document.createElement('style'); st.textContent = css; document.head.appendChild(st) }
  document.head ? add() : document.addEventListener('DOMContentLoaded', add, { once: true })
})()`

async function shoot(shot) {
  const { browserContextId } = await send('Target.createBrowserContext', { disposeOnDetach: true })
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId })
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
  const s = (m, p) => send(m, p, sessionId)
  let inflight = 0
  const errors = []
  const on = (m) => {
    if (m.sessionId !== sessionId) return
    if (m.method === 'Network.requestWillBeSent') inflight++
    else if (m.method === 'Network.loadingFinished' || m.method === 'Network.loadingFailed') inflight = Math.max(0, inflight - 1)
    else if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text)
  }
  listeners.add(on)
  try {
    await s('Page.enable')
    await s('Runtime.enable')
    await s('Network.enable')
    await s('Emulation.setFocusEmulationEnabled', { enabled: true })
    await s('Emulation.setDeviceMetricsOverride', { width: shot.width, height: shot.height, deviceScaleFactor: 1, mobile: false })
    await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: shot.theme.replace(/^hc-/, '') }, { name: 'prefers-reduced-motion', value: 'reduce' }] })
    await s('Emulation.setTimezoneOverride', { timezoneId: 'UTC' })
    await s('Emulation.setLocaleOverride', { locale: 'en-US' })
    await s('Page.addScriptToEvaluateOnNewDocument', { source: injected(shot.theme, shot.fresh) })
    const js = async (expr) => {
      const r = await s('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text)
      return r.result.value
    }
    const until = async (what, expr, ms = 15000) => {
      const deadline = Date.now() + ms
      while (!(await js(expr))) {
        if (Date.now() > deadline) throw new Error(`${what}: timed out`)
        await sleep(50)
      }
    }
    // Quiet for QUIET ms: no short timer, no request, no DOM change, fonts in.
    const quiet = async () => {
      const deadline = Date.now() + 20000
      let since = 0, last = -1
      for (;;) {
        const st = await js(`(async () => {
          await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
          return { live: __visual.live.size, changed: __visual.changed, fonts: document.fonts.status }
        })()`)
        const calm = st.live === 0 && inflight === 0 && st.fonts === 'loaded' && st.changed === last
        last = st.changed
        if (!calm) since = 0
        else if (!since) since = Date.now()
        else if (Date.now() - since >= QUIET) return
        if (Date.now() > deadline) throw new Error(`page did not settle (timers ${st.live}, requests ${inflight}, fonts ${st.fonts})`)
        await sleep(50)
      }
    }
    const url = `${origin}/?mock${shot.fresh ? '&fresh' : ''}`
    if (shot.fresh) {
      // Signed in with the install token (set by the injected script).
      await s('Page.navigate', { url: url + shot.route })
    } else {
      // The demo opens on the sign-in screen and lets any name in; then the
      // route changes without a reload, as a user would go.
      await s('Page.navigate', { url: url + '#/' })
      await until('sign-in form', `!!document.querySelector('#u')`)
      await js(`(() => {
        const set = (sel, v) => { const el = document.querySelector(sel); el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })) }
        set('#u', 'admin'); set('#p', 'demo')
        document.querySelector('#u').form.requestSubmit()
      })()`)
      await until('sign-in', `!document.querySelector('#u')`)
      await quiet()
      await js(`location.hash = ${JSON.stringify(shot.route)}`)
    }
    await quiet()
    await js(`(() => { document.activeElement?.blur?.(); window.scrollTo(0, 0) })()`)
    if (shot.scroll) await js(`document.querySelector(${JSON.stringify(shot.scroll)})?.scrollIntoView({ block: 'start' })`)
    if (shot.click) {
      await js(`document.querySelector(${JSON.stringify(shot.click)})?.click()`)
      await quiet()
      await js(`document.activeElement?.blur?.()`)
    }
    await quiet()
    if (errors.length) throw new Error(`uncaught: ${errors[0].split('\n')[0]}`)
    const { data } = await s('Page.captureScreenshot', { format: 'png' })
    return decode(Buffer.from(data, 'base64'))
  } finally {
    listeners.delete(on)
    await send('Target.closeTarget', { targetId }).catch(() => {})
    await send('Target.disposeBrowserContext', { browserContextId }).catch(() => {})
  }
}

const started = Date.now()
rmSync(outDir, { recursive: true, force: true })
mkdirSync(outDir, { recursive: true })
mkdirSync(baseDir, { recursive: true })
const results = []
let next = 0
async function worker() {
  while (next < shots.length) {
    const shot = shots[next++]
    const r = { shot, status: 'ok', changed: 0, total: 0 }
    results.push(r)
    try {
      const actual = await shoot(shot)
      const basePath = join(baseDir, shot.file)
      const threshold = shot.threshold ?? THRESHOLD
      if (!existsSync(basePath)) {
        r.status = opt.update ? 'written' : 'missing'
        if (opt.update) writeFileSync(basePath, encode(actual))
        else writeFileSync(join(outDir, shot.file.replace(/\.png$/, '.actual.png')), encode(actual))
      } else {
        const expected = decode(readFileSync(basePath))
        const exact = diff(expected, actual, 0)
        const d = diff(expected, actual, tolerance)
        r.changed = d.changed; r.total = d.total; r.exact = exact.changed
        if (opt.update) {
          if (exact.changed) { writeFileSync(basePath, encode(actual)); r.status = 'written' }
        } else if (d.changed / d.total * 100 > threshold) r.status = 'failed'
        else if (d.changed) r.status = 'changed'
        if (!opt.update && exact.changed) {
          const stem = join(outDir, shot.file.replace(/\.png$/, ''))
          copyFileSync(basePath, stem + '.expected.png')
          writeFileSync(stem + '.actual.png', encode(actual))
          writeFileSync(stem + '.diff.png', encode((d.changed ? d : exact).image))
        }
      }
    } catch (e) {
      r.status = 'error'; r.error = e.message
    }
    const pct = r.total ? ` ${(r.changed / r.total * 100).toFixed(3)}%` : ''
    const within = r.exact && !r.changed ? ` (${r.exact} px within the tolerance)` : ''
    console.log(`${r.status.padEnd(7)} ${shot.file}${pct}${within}${r.error ? ` ${r.error}` : ''}`)
  }
}
try {
  await Promise.all(Array.from({ length: Math.max(1, Number(opt.jobs) || 1) }, worker))
} finally {
  ws.close(); server.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise((r) => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}

// The report: the shots with any change beyond the tolerance, worst first.
results.sort((a, b) => shots.indexOf(a.shot) - shots.indexOf(b.shot))
const esc = (t) => String(t).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c])
const shown = results.filter((r) => r.status !== 'ok' && r.status !== 'written')
  .sort((a, b) => (b.changed / (b.total || 1)) - (a.changed / (a.total || 1)))
const img = (f, label) => existsSync(join(outDir, f)) ? `<figure><figcaption>${label}</figcaption><a href="${esc(f)}"><img src="${esc(f)}" loading="lazy"></a></figure>` : ''
const html = `<!doctype html><meta charset="utf-8"><title>flotila visual regression</title>
<style>body{font:14px system-ui,sans-serif;margin:24px;color:#222}h2{font-size:15px;margin:28px 0 8px}
.failed,.error,.missing{color:#b00020}.changed{color:#8a6100}.row{display:flex;gap:12px;align-items:flex-start}
figure{margin:0;flex:1;min-width:0}figcaption{font-size:12px;color:#666;margin-bottom:4px}img{max-width:100%;border:1px solid #ddd}</style>
<h1>Visual regression</h1>
<p>${results.length} shots, ${results.filter((r) => r.status === 'failed' || r.status === 'error' || r.status === 'missing').length} failing,
${results.filter((r) => r.status === 'changed').length} changed under their threshold (tolerance ${tolerance}/255 per channel).</p>
${shown.map((r) => `<h2 class="${r.status}">${esc(r.shot.file)}: ${r.status}${r.total ? `, ${r.changed} of ${r.total} pixels (${(r.changed / r.total * 100).toFixed(3)}%, threshold ${r.shot.threshold ?? THRESHOLD}%)` : ''}${r.error ? `: ${esc(r.error)}` : ''}</h2>
<div class="row">${img(r.shot.file.replace(/\.png$/, '.expected.png'), 'baseline')}${img(r.shot.file.replace(/\.png$/, '.actual.png'), 'now')}${img(r.shot.file.replace(/\.png$/, '.diff.png'), 'diff')}</div>`).join('\n')}`
writeFileSync(join(outDir, 'index.html'), html)

const stale = only.length || opt.theme || opt.width ? [] : readdirSync(baseDir).filter((f) => f.endsWith('.png') && !shots.some((s) => s.file === f))
if (stale.length) console.log(`baselines of no page (remove them): ${stale.join(', ')}`)
const bad = results.filter((r) => ['failed', 'error', 'missing'].includes(r.status))
const secs = ((Date.now() - started) / 1000).toFixed(0)
if (opt.update) {
  const errs = results.filter((r) => r.status === 'error')
  console.log(`${results.filter((r) => r.status === 'written').length} baselines written of ${results.length} shots in ${secs} s`)
  process.exit(errs.length ? 1 : 0)
}
console.log(`${results.length} shots in ${secs} s: ${bad.length} failing; report: ${relative(process.cwd(), join(outDir, 'index.html')) || join(outDir, 'index.html')}`)
if (bad.some((r) => r.status === 'missing')) console.log('missing baselines: run with --update to write them')
process.exit(bad.length ? 1 : 0)
