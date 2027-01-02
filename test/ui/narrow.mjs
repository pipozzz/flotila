#!/usr/bin/env node
// Narrow screens: the UI on its demo data (?mock) at phone widths in
// headless Chrome. Each page is loaded at 360 px (or --width) and fails the
// run when the document scrolls sideways: something wider than the screen
// that is not inside its own horizontally scrolling box (a table wrapper,
// a code block, a tab bar). The offending elements are named so the fix is
// easy to find. So does a control or a table column cut off where nothing
// scrolls, and a table cell squeezed into a few letters a line. The app and database pages are checked with each of their
// tabs, and the main dialogs must fill the screen.
//
//   (cd web && npm ci && npm run build) && node test/ui/narrow.mjs
//   node test/ui/narrow.mjs --width 430          # another width
//   node test/ui/narrow.mjs app logs             # pages whose name has these words
//   node test/ui/narrow.mjs --targets            # also list touch targets under 44 px (no failure)
//   node test/ui/narrow.mjs --shots DIR          # also save a full-page screenshot of each
//   node test/ui/narrow.mjs --list               # the pages, nothing checked
//
// Node 22+, no npm packages. CHROME overrides the browser binary (see
// test/ui/first-run.mjs for a wrapper that runs the chromedp/headless-shell
// image).
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'

const { values: opt, positionals: only } = parseArgs({ allowPositionals: true, options: {
  width: { type: 'string', default: '360' }, targets: { type: 'boolean' }, list: { type: 'boolean' }, shots: { type: 'string' },
  help: { type: 'boolean', short: 'h' },
} })
if (opt.help) {
  console.log('usage: node test/ui/narrow.mjs [--width 360-430] [--targets] [--shots DIR] [--list] [PAGE...]')
  process.exit(0)
}
const WIDTH = Number(opt.width), HEIGHT = 844

const app = 'shop--production--web', db = 'shop--production--main'
// tabs: the page's tabs (main [role=tablist] links) are checked too.
const pages = [
  { name: 'overview', route: '#/' },
  { name: 'project', route: '#/p/shop' },
  { name: 'project-settings', route: '#/p/shop/settings' },
  { name: 'environment', route: '#/p/shop/production' },
  { name: 'environment-list', route: '#/p/shop/production?view=list&cols=type,status,instances,labels,cpu,cost,deployed&group=status&scope=project' },
  { name: 'app', route: `#/apps/${app}`, tabs: true },
  { name: 'app-config', route: `#/apps/${app}/config` },
  { name: 'app-diagnose', route: '#/apps/analytics--production--plausible/diagnose' },
  { name: 'app-form', route: `#/apps/${app}/edit` },
  { name: 'app-new', route: '#/p/shop/production/new' },
  { name: 'database', route: `#/addons/${db}`, tabs: true },
  { name: 'database-settings', route: `#/addons/${db}/settings` },
  { name: 'database-form', route: `#/addons/${db}/edit` },
  { name: 'templates', route: '#/templates' },
  { name: 'logs', route: '#/logs' },
  { name: 'edge', route: '#/edge' },
  { name: 'storage', route: '#/storage' },
  { name: 'events', route: '#/events' },
  { name: 'uptime', route: '#/uptime' },
  { name: 'incidents', route: '#/incidents' },
  { name: 'incident', route: '#/incidents/shop--inc-7f3a91c2' },
  { name: 'oncall', route: '#/oncall' },
  { name: 'approvals', route: '#/approvals' },
  { name: 'security', route: '#/security' },
  { name: 'inbox', route: '#/inbox' },
  { name: 'account', route: '#/account' },
  { name: 'users', route: '#/users' },
  { name: 'users-security', route: '#/users/security' },
  { name: 'cluster', route: '#/cluster' },
  { name: 'components', route: '#/components' },
  { name: 'watch-new', route: '#/watches/new' },
  { name: 'rollout-new', route: '#/rollouts/new' },
  { name: 'autoscaling', route: '#/autoscaling' },
  { name: 'autoscaling-new', route: '#/autoscaling/new' },
  { name: 'notifications', route: '#/notifications' },
  { name: 'dashboards', route: '#/dashboards/shop' },
  { name: 'import', route: '#/import' },
]
// Dialogs that must fill the screen: the page and the button that opens it
// (text or aria-label prefix; menu: the "⋯" menu holding it).
const dialogs = [
  { name: 'new project', page: 'overview', open: 'New project' },
  { name: 'app clone', page: 'app', menu: 'More actions', open: 'Clone…' },
  { name: 'db delete', page: 'database-settings', open: 'Delete' },
  { name: 'add node', page: 'cluster', open: 'Add node' },
  { name: 'build registry', page: 'components', open: 'Storage and login' },
  { name: 'env rotate', page: 'app-config', open: 'Rotate ' },
]
if (opt.list) {
  for (const p of pages) console.log(p.name.padEnd(20), p.route, p.tabs ? '(+ tabs)' : '')
  for (const d of dialogs) console.log(`dialog: ${d.name} on ${d.page}`)
  process.exit(0)
}
const wanted = (name) => !only.length || only.some((w) => name.includes(w))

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
await new Promise((r) => server.listen(0, '127.0.0.1', r))
const origin = `http://127.0.0.1:${server.address().port}`

const chrome = process.env.CHROME || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); server.close(); process.exit(2) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-narrow-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', (d) => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', (c) => reject(new Error(`chrome exited (${c}): ${chromeLog.slice(-500)}`)))
})
const ws = new WebSocket(wsURL)
await new Promise((r) => ws.addEventListener('open', r, { once: true }))
let seq = 0
const waiting = new Map()
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && waiting.has(m.id)) { const { resolve, reject } = waiting.get(m.id); waiting.delete(m.id); m.error ? reject(new Error(m.error.message)) : resolve(m.result) }
})
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq; waiting.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params, sessionId }))
})
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const q = JSON.stringify

// In the page: what sticks out on the right, outermost first.
const probe = `(() => {
  const W = document.documentElement.clientWidth
  const describe = (el) => {
    let s = el.tagName.toLowerCase()
    if (el.id) s += '#' + el.id
    const cls = typeof el.className === 'string' ? el.className.trim().split(/\\s+/).slice(0, 4).join('.') : ''
    if (cls) s += '.' + cls
    const t = (el.getAttribute('aria-label') || el.textContent || '').trim().replace(/\\s+/g, ' ').slice(0, 50)
    return t ? s + ' "' + t + '"' : s
  }
  // Scrolls (or clips) sideways on its own: what is inside does not widen the page.
  // An absolutely positioned element is clipped only by boxes from its
  // containing block outwards, a fixed one by none.
  const contains = (el) => {
    let pos = getComputedStyle(el).position
    for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
      const st = getComputedStyle(p)
      const cb = pos !== 'absolute' || st.position !== 'static' || st.transform !== 'none'
      const o = st.overflowX
      if (cb && (o === 'auto' || o === 'scroll' || o === 'hidden' || o === 'clip')) return true
      if (cb) pos = st.position
    }
    return false
  }
  const bad = []
  for (const el of document.body.querySelectorAll('*')) {
    const st = getComputedStyle(el)
    if (st.display === 'none' || st.visibility === 'hidden' || st.position === 'fixed') continue
    const r = el.getBoundingClientRect()
    if (!r.width || r.right <= W + 1) continue
    if (contains(el)) continue
    if (bad.some((b) => b.contains(el))) continue
    bad.push(el)
  }
  // The innermost box that sticks out, usually the cause (a long word, a
  // fixed width, a grid track sized to its content).
  const inner = (el) => {
    for (;;) {
      const next = [...el.children].find((c) => c.getBoundingClientRect().right > W + 1)
      if (!next) return el
      el = next
    }
  }
  // Text that runs out of its box (a word longer than a flex item that may
  // shrink to nothing) has no element of its own: the innermost box whose
  // content does.
  if (!bad.length) {
    for (const el of document.body.querySelectorAll('*')) {
      const st = getComputedStyle(el)
      if (st.overflowX !== 'visible' || st.position === 'fixed' || !el.getBoundingClientRect().width) continue
      if (el.getBoundingClientRect().left + el.scrollWidth <= W + 1 || contains(el)) continue
      if ([...el.children].some((c) => c.getBoundingClientRect().left + c.scrollWidth > W + 1)) continue
      bad.push(el)
      if (bad.length >= 5) break
    }
  }
  const where = (el) => describe(el) + ' (right ' + Math.round(el.getBoundingClientRect().right) + ')'
  return { scroll: document.documentElement.scrollWidth, width: W,
    bad: bad.slice(0, 5).map((el) => { const i = inner(el); return where(el) + (i !== el ? ' ← ' + where(i) : '') }) }
})()`

// Text squeezed into a sliver beside buttons or columns: 40 characters or
// more in six lines or more of under 150 px. Its row should wrap instead
// (class "row-text" on the text beside buttons).
const slivers = `(() => {
  const out = []
  for (const el of document.querySelectorAll('main *')) {
    const text = [...el.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join('').trim()
    if (text.length < 40) continue
    const r = el.getBoundingClientRect(), lh = parseFloat(getComputedStyle(el).lineHeight) || 18
    if (r.width && r.width < 150 && r.height >= 6 * lh - 1) out.push(Math.round(r.width) + ' px: "' + text.slice(0, 50) + '…"')
  }
  return out
})()`

// Cut off: a control or a table column past the edge of a box that hides
// what does not fit (overflow hidden) with no scrolling box in between:
// nobody can reach it. Then table cells squeezed so much that their words
// break into letters. Visually hidden elements are left out.
const cutOff = `(() => {
  const out = new Set()
  const name = (el) => (el.getAttribute('aria-label') || el.textContent || el.tagName).trim().replace(/\\s+/g, ' ').slice(0, 30)
  for (const el of document.querySelectorAll('main button, main a[href], main input, main select, main th, main td')) {
    const r = el.getBoundingClientRect()
    if (r.width < 2 || r.height < 2 || el.closest('.sr-only')) continue
    for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
      const st = getComputedStyle(p), o = st.overflowX
      if (o === 'auto' || o === 'scroll') break
      if ((o === 'hidden' || o === 'clip') && st.textOverflow !== 'ellipsis' && r.right > p.getBoundingClientRect().right + 4) { out.add('cut off: ' + el.tagName.toLowerCase() + ' "' + name(el) + '"'); break }
    }
  }
  for (const el of document.querySelectorAll('main td, main td *')) {
    for (const n of el.childNodes) {
      const text = n.nodeType === 3 ? n.textContent.trim() : ''
      if (text.length < 4) continue
      const range = document.createRange(); range.selectNodeContents(n)
      const lines = new Set([...range.getClientRects()].map((x) => Math.round(x.top))).size
      if (lines >= 3 && text.length / lines < 4) out.add('squeezed cell: "' + text.slice(0, 30) + '" in ' + lines + ' lines')
    }
  }
  return [...out]
})()`

// Touch targets: visible controls smaller than 44 × 44 px (inline links in
// running text are exempt, as WCAG 2.5.5 allows).
const targets = `(() => {
  const out = []
  for (const el of document.querySelectorAll('main a[href], main button, main [role=tab], main select, main input[type=checkbox], main input[type=radio], header button, header a[href]')) {
    const r = el.getBoundingClientRect()
    if (!r.width || !r.height) continue
    if (el.tagName === 'A' && getComputedStyle(el).display === 'inline' && el.closest('p')) continue
    if (r.width < 44 || r.height < 44) out.push((el.getAttribute('aria-label') || el.textContent || el.tagName).trim().replace(/\\s+/g, ' ').slice(0, 30) + ' ' + Math.round(r.width) + '×' + Math.round(r.height))
  }
  return out
})()`

const { browserContextId } = await send('Target.createBrowserContext', { disposeOnDetach: true })
const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId })
const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
const s = (m, p) => send(m, p, sessionId)
await s('Page.enable')
await s('Runtime.enable')
await s('Emulation.setDeviceMetricsOverride', { width: WIDTH, height: HEIGHT, deviceScaleFactor: 1, mobile: true })
await s('Emulation.setTouchEmulationEnabled', { enabled: true })
await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] })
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
// Settled: the DOM unchanged for 300 ms (the demo answers after a short delay).
const settle = async () => {
  await js(`window.__n = 0; window.__mo?.disconnect(); window.__mo = new MutationObserver(() => window.__n++); window.__mo.observe(document, { subtree: true, childList: true, attributes: true, characterData: true })`)
  const deadline = Date.now() + 8000
  let last = -1, since = Date.now()
  while (Date.now() < deadline) {
    await sleep(100)
    const n = await js('window.__n')
    if (n !== last) { last = n; since = Date.now() } else if (Date.now() - since >= 300) return
  }
}

let failures = 0, checked = 0
const fail = (name, msg) => { failures++; console.log(`FAIL ${name}: ${msg}`) }
try {
  await s('Page.navigate', { url: `${origin}/?mock#/` })
  await until('sign-in form', `!!document.querySelector('#u')`)
  await js(`(() => {
    const set = (sel, v) => { const el = document.querySelector(sel); el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })) }
    set('#u', 'admin'); set('#p', 'demo')
    document.querySelector('#u').form.requestSubmit()
  })()`)
  await until('sign-in', `!document.querySelector('#u')`)
  await settle()

  const queue = [...pages]
  const done = new Set()
  while (queue.length) {
    const pg = queue.shift()
    if (done.has(pg.route)) continue
    done.add(pg.route)
    if (!wanted(pg.name) && !pg.tabs) continue
    await js(`location.hash = ${q(pg.route)}`)
    await settle()
    await js('window.scrollTo(0, 0)')
    if (pg.tabs) {
      const tabs = await js(`[...document.querySelectorAll('main [role=tablist] a[role=tab]')].map((a) => a.getAttribute('href'))`)
      for (const h of tabs) if (!done.has(h)) queue.unshift({ name: `${pg.base ?? pg.name}-${h.split('/').pop()}`, base: pg.base ?? pg.name, route: h, tabs: true })
      if (!wanted(pg.name)) continue
    }
    checked++
    const r = await js(probe)
    if (r.scroll > r.width + 1 || r.bad.length) {
      fail(pg.name, `page ${r.scroll} px wide at ${r.width}: ${r.bad.join('; ') || '(no element found)'}`)
    } else {
      const thin = [...await js(slivers), ...await js(cutOff)]
      if (thin.length) fail(pg.name, `squeezed or cut off: ${thin.slice(0, 6).join('; ')}`)
      else console.log(`ok   ${pg.name}`)
    }
    if (opt.shots) {
      mkdirSync(opt.shots, { recursive: true })
      const { data } = await s('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true })
      writeFileSync(join(opt.shots, `${pg.name}.png`), Buffer.from(data, 'base64'))
    }
    if (opt.targets) {
      const small = await js(targets)
      if (small.length) console.log(`     small targets (${small.length}): ${small.slice(0, 8).join(', ')}`)
    }
  }

  for (const d of dialogs) {
    if (!wanted(d.page) && !wanted(d.name)) continue
    const pg = pages.find((p) => p.name === d.page)
    await js(`location.hash = ${q(pg.route)}`)
    await settle()
    const find = (label) => `[...document.querySelectorAll('button,a,[role=menuitem]')].find((b) => { const t = (b.getAttribute('aria-label') || b.textContent || '').trim(); return t === ${q(label)} || t.startsWith(${q(label)}) })`
    if (d.menu) { await js(`${find(d.menu)}?.click()`); await settle() }
    const opened = await js(`(() => { const b = ${find(d.open)}; if (!b) return false; b.click(); return true })()`)
    if (!opened) { fail(`dialog ${d.name}`, `no "${d.open}" button on ${d.page}`); continue }
    await settle()
    checked++
    const r = await js(`(() => {
      const dl = document.querySelector('dialog[open],[role=dialog][aria-modal=true]')
      if (!dl) return null
      const b = dl.getBoundingClientRect(), W = document.documentElement.clientWidth, H = innerHeight
      return { w: Math.round(b.width), h: Math.round(b.height), left: Math.round(b.left), W, H }
    })()`)
    if (!r) fail(`dialog ${d.name}`, 'did not open')
    else if (r.w < r.W - 1 || r.left > 1) fail(`dialog ${d.name}`, `${r.w} px wide at ${r.W}: dialogs fill narrow screens`)
    else console.log(`ok   dialog ${d.name}`)
    await js(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); document.querySelector('dialog[open]')?.close()`)
    await settle()
  }
} finally {
  ws.close(); server.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise((r) => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}
console.log(`${checked} checked at ${WIDTH} px: ${failures} failing`)
process.exit(failures ? 1 : 0)
