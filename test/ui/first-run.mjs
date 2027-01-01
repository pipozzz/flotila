#!/usr/bin/env node
// The first 15 minutes of a new user, walked in headless Chrome: sign in
// with the install token, the Setup page (admin account with two-factor
// sign-in, then the first app: a project, the apps domain set inline, an
// app from a template), a domain, the production checklist (backup
// repository, the build registry installed inline), a postgres database
// linked to the app from its form, a redis database added from the app
// form, an app from a repository in the short form, its size and one env variable changed in place, a backup now, a restore
// drill and the demo app's template. Buttons and fields are found by their visible text and
// labels, so the wording is checked too.
//
//   (cd web && npm ci && npm run build) && node test/ui/first-run.mjs
//   node test/ui/first-run.mjs --screens /tmp/shots     # a PNG per step
//   node test/ui/first-run.mjs --url https://admin.example.com --token T
//
// Without --url it serves internal/server/ui/dist itself and walks the
// demo of a fresh cluster (?mock&fresh). With --url it walks a real
// control plane that has no users yet (a fresh single.sh node); --token is
// the install token (or FLOTILA_TOKEN). Exit 1 with the step's name on a
// console error or uncaught exception, a failed request (4xx/5xx to the
// API or the demo, a missing asset), text that does not appear in time,
// or visible text with undefined, null, NaN, [object Object] or ${.
//
// Node 22+ (global WebSocket), no npm packages. CHROME overrides the
// browser binary. Without a local Chrome, a wrapper that runs the
// chromedp/headless-shell image works (host network, so the DevTools
// port and the page server stay on 127.0.0.1; the image's own entrypoint,
// which forwards 0.0.0.0:9222, is skipped):
//
//   #!/bin/sh
//   dir=$(printf '%s\n' "$@" | sed -n 's/^--user-data-dir=//p')
//   name=flotila-first-run-$$
//   trap 'docker rm -f "$name" >/dev/null 2>&1' EXIT INT TERM
//   docker run --rm --init --name "$name" --network host --user "$(id -u):$(id -g)" \
//     -e HOME=/tmp --shm-size=512m -v "$dir:$dir" --entrypoint /headless-shell/headless-shell \
//     chromedp/headless-shell:160.0.8195.45 --no-sandbox "$@" &
//   wait $!
//
//   CHROME=./chrome-docker node test/ui/first-run.mjs
import { spawn } from 'node:child_process'
import { createHmac } from 'node:crypto'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { cspHeaders, cspWatch } from './csp.mjs'
import { parseArgs } from 'node:util'

const { values: opt } = parseArgs({ options: {
  url: { type: 'string' }, token: { type: 'string' }, screens: { type: 'string' },
  timeout: { type: 'string', default: '10' }, help: { type: 'boolean', short: 'h' },
} })
if (opt.help) {
  console.log('usage: node test/ui/first-run.mjs [--screens DIR] [--url URL --token TOKEN] [--timeout SECONDS]')
  process.exit(0)
}
const here = dirname(fileURLToPath(import.meta.url))
const dist = join(here, '../../internal/server/ui/dist')
const real = !!opt.url
const installToken = opt.token || process.env.FLOTILA_TOKEN || (real ? '' : 'install-token-of-the-demo')
if (real && !installToken) { console.error('--url needs the install token: --token or FLOTILA_TOKEN'); process.exit(2) }
const timeout = Number(opt.timeout) * 1000
// Backups and drills: seconds in the demo, minutes on a real node.
const slow = real ? 15 * 60000 : 60000
const screens = opt.screens ? resolve(opt.screens) : ''
if (screens) mkdirSync(screens, { recursive: true })
// Names of what the walk creates; a run against a real node needs a fresh
// cluster (or other names: FIRST_RUN_SUFFIX).
const sfx = process.env.FIRST_RUN_SUFFIX ?? ''
const names = { admin: 'ada' + sfx, project: 'demo' + sfx, app: 'status', db: 'main', apps: process.env.FIRST_RUN_APPS_DOMAIN || 'apps.example.com' }
// Own domains of the app: one label under the apps domain on a real node
// (its wildcard DNS record covers them, so they get certificates).
const own = (label) => real ? `${label}${sfx}.${names.apps}` : `${label}.example.com`
const domains = { app: own(names.app), www: own('www-' + names.app) }
const password = 'correct-horse-battery-staple'

let base, server
if (real) {
  base = opt.url.replace(/\/+$/, '') + '/'
} else {
  if (!existsSync(join(dist, 'index.html'))) {
    console.error('no UI build: run (cd web && npm ci && npm run build) first')
    process.exit(2)
  }
  const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
    '.woff2': 'font/woff2', '.json': 'application/json', '.png': 'image/png', '.ico': 'image/x-icon', '.webmanifest': 'application/manifest+json' }
  // Like the control plane: files from dist, index.html for "/", 404 for
  // anything else that is missing (so a dead asset link fails the walk).
  server = createServer((req, res) => {
    const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
    const file = path === '/' ? join(dist, 'index.html') : join(dist, path)
    if (!file.startsWith(dist) || !existsSync(file)) { res.writeHead(404); res.end('not found'); return }
    res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream', ...cspHeaders })
    res.end(readFileSync(file))
  })
  await new Promise(r => server.listen(0, '127.0.0.1', r))
  base = `http://127.0.0.1:${server.address().port}/?mock&fresh`
}

const chrome = process.env.CHROME || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); server?.close(); process.exit(2) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-first-run-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--hide-scrollbars', '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', d => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', c => reject(new Error(`chrome exited (${c}): ${chromeLog.slice(-500)}`)))
})

// Minimal CDP client.
const ws = new WebSocket(wsURL)
await new Promise(r => ws.addEventListener('open', r, { once: true }))
let seq = 0
const waiting = new Map(), listeners = []
ws.addEventListener('message', e => {
  const m = JSON.parse(e.data)
  if (m.id && waiting.has(m.id)) { const { resolve, reject } = waiting.get(m.id); waiting.delete(m.id); m.error ? reject(new Error(m.error.message)) : resolve(m.result) }
  else listeners.forEach(f => f(m))
})
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq; waiting.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params, sessionId }))
})
const sleep = ms => new Promise(r => setTimeout(r, ms))
// The code an authenticator app shows for a base32 key (RFC 6238, SHA-1).
function totp(secret, at = Date.now()) {
  let bits = ''
  for (const c of secret.replace(/=+$/, '')) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')
  const key = Buffer.from(bits.match(/.{8}/g).map(b => parseInt(b, 2)))
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(Math.floor(at / 30000)))
  const h = createHmac('sha1', key).update(msg).digest()
  const o = h[19] & 15
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0')
}

const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
const s = (m, p) => send(m, p, sessionId)

// ---- what fails the walk ----
// problems: found while a step runs; the step fails with them.
const problems = []
const origin = new URL(base).origin
// Answers that are part of the story: the sign-in screen asks who is
// signed in (401) before anyone is, and a fresh cluster runs no central
// logs or tracing (503).
const expected = (method, path, status) =>
  (status === 401 && /^\/api\/me$/.test(path) && !signedIn) ||
  (status === 404 && /\/template-update$/.test(path)) || // the mock keeps no template record
  (status === 503 && /^\/api\/(logs|traces)(\/|$|\?)/.test(path))
let signedIn = false
const apiCalls = []
listeners.push(m => {
  if (m.sessionId !== sessionId) return
  const p = m.params
  switch (m.method) {
    case 'Runtime.consoleAPICalled':
      if (p.type === 'error' || p.type === 'assert') problems.push(`console.${p.type}: ${p.args.map(a => a.value ?? a.description ?? a.type).join(' ')}`)
      else if (p.type === 'debug' && p.args[0]?.value === '__flotilaMockCall') {
        const [, method, path, status, msg] = p.args.map(a => a.value)
        apiCalls.push(`${method} ${path} ${status}`)
        if (status >= 400 && !expected(method, new URL(path, 'http://x').pathname, status)) problems.push(`demo answered ${status} to ${method} ${path}: ${msg}`)
      }
      break
    case 'Runtime.exceptionThrown':
      problems.push(`uncaught: ${p.exceptionDetails.exception?.description ?? p.exceptionDetails.text}`)
      break
    case 'Log.entryAdded':
      if (p.entry.level === 'error' && !(p.entry.source === 'network' && real)) problems.push(`browser: ${p.entry.text}${p.entry.url ? ` (${p.entry.url})` : ''}`)
      break
    case 'Network.responseReceived': {
      const u = new URL(p.response.url)
      if (u.origin !== origin) break
      const path = u.pathname + u.search
      if (u.pathname.startsWith('/api/')) apiCalls.push(`${p.type} ${path} ${p.response.status}`)
      if (p.response.status >= 400 && !expected('', u.pathname, p.response.status)) problems.push(`${p.response.status} for ${path}`)
      break
    }
    case 'Network.loadingFailed':
      if (!p.canceled) problems.push(`request failed: ${p.errorText} (${p.type})`)
      break
  }
})

await s('Page.enable')
await s('Runtime.enable')
await s('Log.enable')
await s('Network.enable')
await s('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] })
// The demo's answers, reported through console.debug (see api.js).
await s('Page.addScriptToEvaluateOnNewDocument', { source: cspWatch }) // a CSP violation is a problem
await s('Page.addScriptToEvaluateOnNewDocument', { source: `globalThis.__flotilaMockCall = (...a) => console.debug('__flotilaMockCall', ...a)` })

const js = async (expr) => {
  const r = await s('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text)
  return r.result.value
}
// The page helpers: visible elements by their text or label.
const helpers = `(() => {
  if (window.__fr) return
  const norm = (t) => (t ?? '').replace(/\\s+/g, ' ').trim()
  const visible = (el) => {
    if (!el.isConnected) return false
    const r = el.getBoundingClientRect()
    if (!r.width || !r.height) return false
    const cs = getComputedStyle(el)
    return cs.visibility !== 'hidden' && cs.display !== 'none' && !el.closest('[inert],[aria-hidden="true"]')
  }
  // Inside an open dialog when there is one (the rest is inert).
  const root = () => [...document.querySelectorAll('dialog[open]')].at(-1) ?? document
  // Roughly the accessible name: the text without aria-hidden parts, or
  // aria-label, or title.
  const own = (el) => { const c = el.cloneNode(true); c.querySelectorAll('[aria-hidden="true"],svg').forEach((x) => x.remove()); return norm(c.textContent) }
  const names = (el) => [own(el), norm(el.getAttribute('aria-label')), norm(el.getAttribute('title'))]
  const clickable = 'button, a[href], [role=button], [role=tab], [role=menuitem], [role=option], summary, label, input[type=checkbox], input[type=radio]'
  window.__fr = {
    norm, visible, root,
    // The clickable element whose text (or aria-label, title) is exactly
    // the text; else one that starts with it. within: text of a section
    // (card, li, form, dialog) the element must be in.
    find(text, within) {
      let scope = root()
      if (within) {
        const heads = [...scope.querySelectorAll('h1,h2,h3,h4,legend,[class*=label]')].filter((h) => visible(h) && norm(h.innerText).startsWith(within))
        const box = heads.map((h) => h.closest('section,li,form,fieldset,dialog,.card')).find(Boolean)
        if (!box) return { error: 'no section "' + within + '"' }
        scope = box
      }
      const all = [...scope.querySelectorAll(clickable)].filter(visible)
      const el = all.find((e) => names(e).includes(text)) ?? all.find((e) => names(e).some((n) => n.startsWith(text)))
      return el ? { el } : { error: 'no button or link "' + text + '"' + (within ? ' in "' + within + '"' : '') }
    },
    // The form control labelled text (a <label for>, a wrapping label,
    // aria-label or placeholder).
    field(text, within) {
      let scope = root()
      if (within) scope = __fr.find(within).el?.closest('section,form,li,.card') ?? scope
      for (const l of scope.querySelectorAll('label')) {
        const own = norm([...l.childNodes].filter((n) => n.nodeType === 3 || (n.nodeType === 1 && !n.matches('input,select,textarea,span.text-faint'))).map((n) => n.textContent).join(' '))
        if (own !== text && !own.startsWith(text + ' ')) continue
        const el = l.htmlFor ? document.getElementById(l.htmlFor) : l.querySelector('input,select,textarea')
        if (el && visible(el)) return { el }
      }
      const el = [...scope.querySelectorAll('input,select,textarea')].filter(visible).find((e) => norm(e.getAttribute('aria-label')) === text || norm(e.placeholder) === text)
      return el ? { el } : { error: 'no field "' + text + '"' }
    },
    // Visible text with leaked placeholders (outside code and inputs).
    leaks() {
      const bad = /\\bundefined\\b|\\bnull\\b|\\bNaN\\b|\\[object Object\\]|\\$\\{(?!\\{)/
      const out = []
      const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
      for (let n; (n = w.nextNode());) {
        if (!bad.test(n.textContent)) continue
        const el = n.parentElement
        if (!el || el.closest('pre,code,textarea,script,style,.xterm') || !visible(el)) continue
        out.push(norm(el.innerText).slice(0, 120))
      }
      for (const el of document.querySelectorAll('[title],[aria-label],[placeholder]')) {
        for (const a of ['title', 'aria-label', 'placeholder']) {
          const v = el.getAttribute(a)
          if (v && bad.test(v) && visible(el)) out.push(a + '="' + v.slice(0, 120) + '"')
        }
      }
      return out
    },
  }
})()`
const page = async (expr) => js(`${helpers}; ${expr}`)

// The centre of the element the finder returns, after scrolling it into
// view; fails when something else covers it (a dialog that did not close).
async function locate(finder, what) {
  const r = await page(`(() => {
    const f = ${finder}
    if (f.error) return f
    f.el.scrollIntoView({ block: 'center' })
    const b = f.el.getBoundingClientRect()
    const x = b.left + b.width / 2, y = b.top + b.height / 2
    const top = document.elementFromPoint(x, y)
    if (top && top !== f.el && !f.el.contains(top) && !top.contains(f.el) && !(f.el.labels && [...f.el.labels].includes(top)))
      return { error: '${what.replace(/'/g, "\\'")} is covered by <' + top.tagName.toLowerCase() + '> "' + __fr.norm(top.innerText).slice(0, 60) + '"' }
    if (f.el.disabled || f.el.getAttribute('aria-disabled') === 'true') return { error: '${what.replace(/'/g, "\\'")} is disabled' + (f.el.title ? ': ' + f.el.title : '') }
    return { x, y }
  })()`)
  return r
}
// Retries until the element shows up (pages load, dialogs animate).
async function retry(fn, what) {
  const deadline = Date.now() + timeout
  let last
  for (;;) {
    last = await fn()
    if (!last?.error) return last
    if (Date.now() > deadline) throw new Error(`${what}: ${last.error}`)
    await sleep(100)
  }
}
async function mouse(x, y) {
  await s('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await s('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await s('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}
const q = JSON.stringify
async function click(text, { within } = {}) {
  const at = await retry(() => locate(`__fr.find(${q(text)}, ${q(within ?? '')})`, `"${text}"`), `click "${text}"`)
  await mouse(at.x, at.y)
  await sleep(150)
}
// Types like a user: click into the field, select what is there, type.
async function fill(label, value, { within } = {}) {
  const at = await retry(() => locate(`__fr.field(${q(label)}, ${q(within ?? '')})`, `field "${label}"`), `fill "${label}"`)
  await mouse(at.x, at.y)
  await page(`(() => { const e = document.activeElement; if (e && e.select) e.select() })()`)
  await s('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Delete', code: 'Delete', windowsVirtualKeyCode: 46 })
  await s('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Delete', code: 'Delete', windowsVirtualKeyCode: 46 })
  if (value) await s('Input.insertText', { text: value })
  const got = await page(`document.activeElement?.value`)
  if (got !== value) throw new Error(`field "${label}" holds ${q(got)} after typing ${q(value)} (focus lost?)`)
}
async function pick(label, value) {
  await retry(() => page(`(() => { const f = __fr.field(${q(label)}); if (f.error) return f
    const o = [...f.el.options].find((o) => o.value === ${q(value)} || __fr.norm(o.text) === ${q(value)})
    if (!o) return { error: 'no option "' + ${q(value)} + '" in ' + [...f.el.options].map((o) => o.text).join(', ') }
    f.el.value = o.value; f.el.dispatchEvent(new Event('change', { bubbles: true })); return {} })()`), `pick "${value}" in "${label}"`)
}
async function key(k) {
  const code = { Enter: 13, Escape: 27, Tab: 9 }[k]
  await s('Input.dispatchKeyEvent', { type: 'keyDown', key: k, code: k, windowsVirtualKeyCode: code, ...(k === 'Enter' ? { text: '\r' } : {}) })
  await s('Input.dispatchKeyEvent', { type: 'keyUp', key: k, code: k, windowsVirtualKeyCode: code })
}
// Waits for the text (a string or a RegExp) somewhere visible on the page.
const matcher = (text) => text instanceof RegExp ? `${text}.test(__fr.norm(e.innerText))` : `__fr.norm(e.innerText).includes(${q(text)})`
async function see(text, ms = timeout) {
  const deadline = Date.now() + ms
  while (!(await page(`[...document.querySelectorAll('body *')].some((e) => e.childElementCount < 50 && __fr.visible(e) && ${matcher(text)})`))) {
    if (Date.now() > deadline) throw new Error(`"${text}" did not appear within ${ms / 1000} s`)
    await sleep(100)
  }
}
async function gone(text, ms = timeout) {
  const deadline = Date.now() + ms
  while (await page(`[...document.querySelectorAll('body *')].some((e) => e.childElementCount < 50 && __fr.visible(e) && __fr.norm(e.innerText).includes(${q(text)}))`)) {
    if (Date.now() > deadline) throw new Error(`"${text}" still there after ${ms / 1000} s`)
    await sleep(100)
  }
}
async function noDialog() {
  const deadline = Date.now() + timeout
  while (await page(`!!document.querySelector('dialog[open]')`)) {
    if (Date.now() > deadline) throw new Error(`the dialog "${await page(`__fr.norm(document.querySelector('dialog[open] h2')?.innerText)`)}" did not close`)
    await sleep(100)
  }
}
const route = async (hash) => page(`location.hash = ${q(hash)}`)
// Focus on an element with the text (keyboard users go on
// from there, not from the top of the page).
async function focusOn(text) {
  const deadline = Date.now() + 2000
  let got
  while (!(got = await page(`__fr.norm(document.activeElement?.innerText ?? '')`)).includes(text)) {
    if (Date.now() > deadline) throw new Error(`focus is on ${q(got.slice(0, 60) || 'nothing')}, not on "${text}"`)
    await sleep(100)
  }
}
// The name of the focused element, for steps that expect focus somewhere.
const focused = () => page(`(() => { const e = document.activeElement; return e && e !== document.body ? (e.id || e.tagName.toLowerCase()) : '' })()`)

// ---- the walk ----
let n = 0
const started = Date.now()
async function step(name, fn) {
  n++
  const t0 = Date.now()
  problems.length = 0
  let err
  try { await fn() } catch (e) { err = e }
  await sleep(250) // late console errors and answers of this step
  const leaks = await page('__fr.leaks()').catch(() => [])
  if (leaks.length) problems.push(`leaked placeholder in visible text: ${leaks.slice(0, 3).join(' | ')}`)
  if (problems.length) err = new Error([err?.message, ...problems.slice(0, 5)].filter(Boolean).join('\n    '))
  // A PNG per step with --screens; a failed step's always.
  const file = screens ? join(screens, `${String(n).padStart(2, '0')}-${name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')}.png`)
    : err ? join(tmpdir(), 'flotila-first-run-failed.png') : ''
  if (file) {
    const { data } = await s('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
    writeFileSync(file, Buffer.from(data, 'base64'))
  }
  const secs = ((Date.now() - t0) / 1000).toFixed(1).padStart(5)
  if (err) {
    console.log(`FAIL ${String(n).padStart(2)} ${name} (${secs} s)\n    ${err.message}${file ? `\n    screenshot: ${file}` : ''}`)
    const url = await page('location.href').catch(() => '?')
    console.log(`    at ${url}\n    last API calls: ${apiCalls.slice(-5).join(', ') || 'none'}`)
    // What the page says is wrong (field errors, alerts, toasts).
    const said = await page(`[...document.querySelectorAll('[role=alert],[role=status],.text-bad')].filter((e) => e.childElementCount < 3 && __fr.norm(e.innerText)).map((e) => __fr.norm(e.innerText).slice(0, 160))`).catch(() => [])
    if (said.length) console.log(`    the page says: ${[...new Set(said)].slice(0, 6).join(' | ')}`)
    throw Object.assign(err, { reported: true })
  }
  console.log(`ok   ${String(n).padStart(2)} ${name} (${secs} s)`)
}

let failed = false
try {
  if (!real) await step('The link bootstrap.sh prints opens the first admin account', async () => {
    await s('Page.navigate', { url: base + '#/invite/' + 'a'.repeat(43) })
    await see('Create your admin account')
    await see('The first account of this cluster.')
    await see('Password again')
    await s('Page.navigate', { url: 'about:blank' })
  })

  await step('Sign-in screen offers the install token', async () => {
    await s('Page.navigate', { url: base + '#/' })
    await see('Welcome aboard')
    await see('No users yet')
    await see('sudo cat /etc/flotila/flotila-token')
  })

  await step('Sign in with the install token', async () => {
    if (await focused() !== 't') throw new Error(`the install token field is not focused (focus: ${await focused() || 'none'})`)
    await fill('Install token', installToken)
    signedIn = true
    await click('Sign in and set up')
    await see('Set up flotila')
    await see(real ? /^[0-3] of 6 done or skipped$/ : '0 of 6 done or skipped')
    await see('Get started')
    await see('Make it production-ready')
  })

  await step('Create the admin account', async () => {
    await click('Create the admin account and sign in')
    await see('2-31 lowercase letters, digits and dashes.')
    await fill('Username', names.admin)
    await fill('Password', password)
    await fill('Password again', password + 'x')
    await click('Create the admin account and sign in')
    await see('The passwords differ.')
    await fill('Password again', password)
    await click('Create the admin account and sign in')
    await see(`Signed in as ${names.admin}`)
    await see('Protect the account with a second factor')
  })

  await step('Turn on two-factor sign-in', async () => {
    await click('Set up', { within: 'Two-factor sign-in' })
    await see('Scan this with your authenticator app')
    const secret = await page(`__fr.norm(document.querySelector('dialog[open] code')?.innerText).replace(/ /g, '')`)
    if (!/^[A-Z2-7]{16,}$/.test(secret)) throw new Error(`no key to type in shown (got ${q(secret)})`)
    await fill('Code', totp(secret))
    await click('Turn on')
    await see('Recovery codes')
    await see('they are not shown again')
    await click('I saved them')
    await noDialog()
    // Keyboard users go on from the card, not from the top of the page.
    await sleep(150)
    if (!(await focused())) throw new Error('focus is on the page body after the dialog closed')
    await see('A code from your authenticator app is needed after your password.')
  })

  await step('Start the first app: a project and the apps domain', async () => {
    await click('Next step')
    await see('A ready-made app from a template')
    await focusOn('Deploy your first app')
    await fill('Project', names.project)
    await see('production')
    await fill('Environments', 'staging')
    await key('Enter')
    if (!real || !(await page(`document.body.innerText.includes(${q('It gets an address under *.' + names.apps)})`))) { // not set by bootstrap.sh --apps-domain
      await see('No apps domain yet')
      await click('Set the apps domain')
      await fill('Apps domain', names.apps)
      await click('Save')
      await see(`Apps domain: ${names.apps}`)
    }
    await see(`It gets an address under *.${names.apps}`)
    await click('Pick a template')
    await see('New from template')
    await see(`Project ${names.project} created`)
  })

  await step('Deploy Uptime Kuma from a template', async () => {
    await click('Uptime Kuma')
    await see('New Uptime Kuma')
    await see(`into ${names.project}/production`)
    await fill('Instance name', names.app)
    // The apps domain fills in the domain; an own one replaces it.
    const auto = `${names.app}-production-${names.project}.${names.apps}`
    await retry(async () => (await page(`document.getElementById('tp-p-domain')?.value`)) === auto ? {} : { error: 'no domain under the apps domain filled in' }, 'the generated domain')
    await see('Under the cluster\'s apps domain: works at once')
    await fill('Domain', domains.app)
    await click('Preview')
    await see('Secrets left empty get a new random value')
    await click('Deploy', { within: 'Preview' })
    await see(`Uptime Kuma ${names.app} is deploying`)
    await see(`Open https://${domains.app} to create the admin account.`)
  })

  await step('Add a second domain', async () => {
    await click('More actions')
    await click('Edit settings')
    await see('Review and deploy')
    await fill('Domains', domains.www)
    await key('Enter')
    await click('Review and deploy')
    await see('Review changes')
    await see('services[web].domains')
    await click('Save and deploy', { within: 'Review changes' })
    await see('Saved, deploying…')
    await see(domains.www)
  })

  await step('The production checklist on the overview', async () => {
    await route('#/')
    await see('Make it production-ready')
    await click('Continue')
    await see('Where database and volume backups')
    await see(`${names.project}/production/${names.app}`)
  })

  await step('Set up the backup repository', async () => {
    await click('Set up the backup repository')
    await see('Use storage at another provider than the servers')
    await fill('Repository', process.env.FIRST_RUN_REPO || 's3:https://s3.example.com/flotila-backups')
    if (!process.env.FIRST_RUN_REPO?.startsWith('rest:')) {
      await fill('S3 access key', process.env.FIRST_RUN_REPO_KEY || 'AKIAEXAMPLE')
      await fill('S3 secret key', process.env.FIRST_RUN_REPO_SECRET || 'example-secret-key')
    }
    await click('Save and test')
    await see('Store the repository password')
    await click('I have stored the password')
    await click('Done')
    await noDialog()
    await see(/^(Created and opened|Opened)\b/, 30000)
  })

  await step('Skip the notification channel', async () => {
    await click('Next step')
    await see('Where failed deploys, failed backups and alerts are sent')
    await click('Skip for now')
    if (real) return // bootstrap.sh installed the registry: nothing left
    await see('Where images built from git repositories')
    await focusOn('Build registry')
  })

  await step('Install the build registry in place', async () => {
    // A real node has bootstrap.sh's registry already: nothing left.
    if (!real) await installRegistry()
    await see('flotila is set up.')
    await click('Go to the overview')
    await gone('Make it production-ready')
  })
  async function installRegistry() {
    await retry(async () => {
      const v = await page(`document.getElementById('ir-domain')?.value`)
      return v === `registry.${names.apps}` ? {} : { error: `the registry domain field holds ${q(v)}, not one under the apps domain` }
    }, 'the registry domain')
    await see('Under the apps domain: its DNS record covers it.')
    await click('Install the build registry')
    await see('Wait until it runs')
    await see(`Build registry running at registry.${names.apps}`, 30000)
  }

  await step('Create a postgres database with backups and drills, linked to the app', async () => {
    await click('production')
    await click('More actions')
    await click('New add-on')
    await click('PostgreSQL')
    await fill('Name', names.db)
    if (!(await page(`__fr.find('Back up').el?.getAttribute('aria-checked') === 'true'`))) await click('Back up')
    await click('Restore drill')
    await see('Drill schedule')
    await click(names.app, { within: 'Link to apps' })
    await click('Create database')
    await see('Creating database…')
    await see(`Linked to ${names.app}, deploying`)
    await see('PostgreSQL 17')
    await retry(() => page(`__fr.find(${q(names.app)}, 'Linked apps')`), 'the app under Linked apps')
  })

  await step('Add a redis database from the app form', async () => {
    await click('production')
    await click(names.app)
    await see('DATABASE_URL')
    await click('More actions')
    await click('Edit settings')
    await click('New add-on')
    await pick('Engine', 'Redis')
    await fill('Database name', 'cache')
    await click('Save and deploy')
    await see('Created cache; saving the app…')
    await see('Saved, deploying…')
    await see('REDIS_URL')
  })

  await step('Change the size in place', async () => {
    await click('Change the size of')
    await click('m')
    await click('Save and deploy')
    await see('New size of web: deploying')
    await noDialog()
    await see('500 MHz')
  })

  await step('Change one variable on the Settings tab', async () => {
    await click('Settings')
    await click('Add variable')
    await fill('Name', 'FEATURE_FLAG', { within: 'Add and deploy' })
    await fill('Value', 'on')
    await click('Add and deploy')
    await see('Added FEATURE_FLAG on the app: deploying')
    await see('FEATURE_FLAG')
  })

  await step('Back up the database now', async () => {
    await click('production')
    await click(names.db)
    await see('Linked apps')
    await click('Link an app')
    await see('Every app of this environment is linked already.')
    await click('Cancel')
    await noDialog()
    await click('Back up now')
    await see('Backup started')
  })

  await step('Run a restore drill', async () => {
    await click('Backups')
    // A drill restores the newest snapshot: wait for the backup to finish.
    await see('latest', slow)
    await see('Restore drills')
    await see('No drill has run yet.')
    await click('Run drill now')
    await see('Drill started')
    await see('Restored', slow)
    await see('Check: ')
  })

  // The short form reads the repository: a made-up one in the demo.
  if (!opt.url) await step('A new app from a repository, in the short form', async () => {
    await route(`#/p/${names.project}/production/new`)
    await click('Git repository')
    await fill('Repository', 'https://github.com/other/storefront')
    await see('From the repository:')
    await see('Address: ' + names.project + '--production--storefront')
    await see('port 3000')
    await click('Add the database')
    await see('Show all settings')
    await click('Create and deploy')
    await see('Builds')
  })

  await step('The demo app in the template gallery', async () => {
    await route('#/templates')
    await see('flotila hello (demo)')
    await route(`#/p/${names.project}/production/template/hello`)
    await see('New flotila hello (demo)')
    await see('Git ref')
  })
} catch (e) {
  failed = true
  if (!e.reported) console.log(`FAIL ${e.stack}`)
} finally {
  ws.close(); server?.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise(r => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}
if (failed) process.exit(1)
console.log(`first run walked in ${((Date.now() - started) / 1000).toFixed(1)} s`)
