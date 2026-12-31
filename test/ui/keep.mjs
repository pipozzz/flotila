#!/usr/bin/env node
// Forms keep what is typed while the page polls. The fleet and most pages
// are read again every few seconds; an effect that fills a form from them
// empties it under the user's hands (lib/follow.svelte.js is the way to do
// it). This opens the forms on the demo data (?mock) in headless Chrome
// with the polling sped up, turns switches on, types into every field and
// fails when a value changes by itself.
//
//   (cd web && npm ci && npm run build) && node test/ui/keep.mjs
//   node test/ui/keep.mjs check settings         # forms whose name has these words
//
// Node 22+, no npm packages. CHROME overrides the browser binary.
import { spawn } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'


const only = process.argv.slice(2)
const web = '#/apps/sites--production--acme'
const settings = (x) => ({ name: `settings-${x}`, route: `#/p/shop/settings/${x}?all` })
// open: the button that opens the dialog (menu: inside the "⋯" menu).
const forms = [
  { name: 'check', route: '#/uptime', open: 'New check' },
  { name: 'status page', route: '#/uptime', open: 'New status page' },
  { name: 'check edit', route: '#/uptime', follow: '#/uptime/', open: 'Edit' },
  { name: 'on-call schedule', route: '#/oncall', open: 'New schedule' },
  { name: 'escalation policy', route: '#/oncall', open: 'New policy' },
  { name: 'clone', route: web, menu: 'More actions', open: 'Clone…' },
  { name: 'save as template', route: web, menu: 'More actions', open: 'Save as template' },
  { name: 'cloud account', route: '#/autoscaling', open: 'Add account' },
  { name: 'new project', route: '#/', open: 'New project' },
  { name: 'app form', route: web + '/edit' },
  { name: 'new app', route: '#/p/shop/staging/new' },
  { name: 'add-on form', route: '#/addons/shop--production--main/edit' },
  { name: 'app env', route: web + '/config' },
  { name: 'account', route: '#/account' },
  { name: 'users-security', route: '#/users/security' },
  { name: 'edge', route: '#/edge' },
  { name: 'channel', route: '#/notifications', open: 'Add channel' },
  { name: 'alert rule', route: '#/notifications', open: 'Add rule' },
  ...['general', 'env', 'safety', 'previews', 'cost', 'notify', 'danger'].map(settings),
]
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
const profile = mkdtempSync(join(tmpdir(), 'flotila-keep-'))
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


// In the page: turn the switches on, type into every field, remember it.
const fill = `(() => {
  const root = document.querySelector('dialog[open]') ?? document.querySelector('main')
  const visible = (el) => el.getClientRects().length && !el.disabled && !el.readOnly
  window.__kept = []
  let n = 0
  for (const el of root.querySelectorAll('input:not([type]),input[type=text],input[type=number],input[type=password],input[type=url],input[type=email],textarea')) {
    if (!visible(el) || el.getAttribute('role') === 'combobox') continue
    const v = el.type === 'number' ? String(Number(el.value || el.min || 1) + 1) : 'typed-' + ++n
    el.value = v
    el.dispatchEvent(new Event('input', { bubbles: true }))
    const label = el.labels?.[0]?.textContent.trim().replace(/\\s+/g, ' ').slice(0, 40)
    window.__kept.push([el, null, label || el.getAttribute('aria-label') || el.placeholder || el.id || el.type])
  }
  return window.__kept.length
})()`
const switches = `(() => {
  const root = document.querySelector('dialog[open]') ?? document.querySelector('main')
  for (const b of root.querySelectorAll('[role=switch][aria-checked=false]')) if (!b.disabled) b.click()
})()`
const remember = `window.__kept = window.__kept.filter(([el]) => el.isConnected); window.__kept.forEach((k) => (k[1] = k[0].value))`
const changed = `window.__kept.filter(([el, v]) => !el.isConnected || el.value !== v).map(([el, v, l]) => l + (el.isConnected ? ': ' + v + ' became ' + (el.value || 'empty') : ': gone'))`

const { browserContextId } = await send('Target.createBrowserContext', { disposeOnDetach: true })
const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId, width: 1440, height: 1200 })
const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
const s = (m, p) => send(m, p, sessionId)
await s('Page.enable')
await s('Runtime.enable')
await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] })
// Every 5 s or slower becomes every 400 ms.
await s('Page.addScriptToEvaluateOnNewDocument', { source: 'const every = window.setInterval; window.setInterval = (f, ms, ...a) => every(f, ms >= 5000 ? 400 : ms, ...a)' })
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
  await sleep(1500)

  const find = (label) => `[...document.querySelectorAll('button,a,[role=menuitem]')].find((b) => { const t = (b.getAttribute('aria-label') || b.textContent || '').trim(); return t === ${q(label)} || t.startsWith(${q(label)}) })`
  for (const f of forms) {
    if (!wanted(f.name)) continue
    // Drafts of the form before must not come back.
    await js(`localStorage.clear(); sessionStorage.clear(); location.hash = '#/events'`)
    await sleep(300)
    await js(`[...document.querySelectorAll('dialog[open] button')].find((b) => b.textContent.trim() === 'Leave')?.click()`) // unsaved changes
    await sleep(300)
    await js(`location.hash = ${q(f.route)}`)
    await sleep(1200)
    if (f.follow) { await js(`document.querySelector('main a[href^=${q(f.follow)}]')?.click()`); await sleep(1000) }
    if (f.menu) { await js(`${find(f.menu)}?.click()`); await sleep(300) }
    if (f.open) {
      const opened = await js(`(() => { const b = ${find(f.open)}; if (!b) return false; b.click(); return true })()`)
      await sleep(500)
      if (!opened || !(await js(`!!document.querySelector('dialog[open]')`))) { fail(f.name, `"${f.open}" opened no dialog`); continue }
    }
    await js(switches)
    await sleep(300)
    const n = await js(fill)
    await sleep(200)
    await js(remember) // what the form made of it
    await sleep(1500)
    checked++
    const bad = await js(changed)
    if (bad.length) fail(f.name, bad.join('; '))
    else if (!n) fail(f.name, 'no field found')
    else console.log(`ok   ${f.name} (${n} fields)`)
    await js(`document.querySelector('dialog[open]')?.close()`)
  }
} finally {
  ws.close(); server.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise((r) => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}
console.log(`${checked} forms checked: ${failures} failing`)
process.exit(failures ? 1 : 0)
