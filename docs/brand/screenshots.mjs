#!/usr/bin/env node
// Screenshots of the UI on its demo data (?mock) for the docs home page:
// docs/public/screenshots/<name>-<light|dark>.webp, 1440×900 CSS px at 2×.
// With --showcase, the shots of the features page (docs/features.md):
// docs/public/screenshots/features/<name>-<light|dark>.webp, 1280 px wide
// at 1×, cropped to one card when the entry names one.
//
//   (cd web && npm ci && npm run build) && node docs/brand/screenshots.mjs
//   node docs/brand/screenshots.mjs --showcase [names]
//
// Serves internal/server/ui/dist itself and drives headless Chrome over the
// DevTools protocol (Node 22+ for the global WebSocket; no npm packages).
// CHROME overrides the browser binary. Pass page names to shoot only those.
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const dist = join(here, '../../internal/server/ui/dist')
const out = join(here, '../public/screenshots')

// name → hash route; wait for the text, then settle (ms, default 1.2 s).
const pages = [
  { name: 'environment', route: '#/p/shop/production', text: 'web' },
  { name: 'overview', route: '#/', text: 'shop' },
  // Metrics poll every 3 s: wait for the sparklines to fill.
  { name: 'app', route: '#/apps/shop--production--web', text: 'shop.example.com', settle: 45000 },
  { name: 'database', route: '#/addons/shop--production--main', text: 'postgres', settle: 30000 },
  { name: 'templates', route: '#/templates', text: 'WordPress', from: 'h1', h: 800 },
]
// The features page. card: the heading of the card to crop to (its
// closest .card or section); crop: a CSS selector instead; click: texts of
// buttons, tabs or links to click first, in order ('css:<selector>' for one
// without text); height: the viewport
// height for a full-page shot (default 800); from: a selector or heading
// text to crop from, the main column's width and h (default 640) tall;
// maxHeight caps a card crop (default 1100); width: the viewport width
// (default 1280); type: [selector, value] pairs to fill in before clicking.
const showcase = [
  { name: 'builds', route: '#/apps/shop--production--web/builds', text: 'Push #8', from: '[role=tablist]', h: 600 },
  { name: 'canary', route: '#/apps/shop--production--web', text: 'waits for promotion', from: 'h1', h: 520, settle: 4000 },
  { name: 'deploys', route: '#/apps/shop--production--web/deploys', text: 'shop:1.14.2', click: ['#3'], from: '[role=tablist]', h: 560 },
  { name: 'pipeline', route: '#/p/shop/settings/safety/pipeline', text: 'Release pipeline', card: 'Release pipeline', width: 1680, maxHeight: 900, settle: 2500 },
  { name: 'approvals', route: '#/approvals', text: 'Approve', from: 'h1', h: 620 },
  { name: 'insights', route: '#/addons/shop--production--main/insights', text: 'Largest tables', from: '[role=tablist]', h: 600 },
  { name: 'console', route: '#/addons/shop--production--main/console', text: 'SQL console', type: [['#main textarea', 'SELECT id, email, created_at FROM users ORDER BY id DESC LIMIT 20;']], click: ['Run'], from: '[role=tablist]', h: 640, settle: 2500 },
  { name: 'schema', route: '#/addons/shop--production--main/schema', text: 'billing.invoices', click: ['billing.invoices'], from: '[role=tablist]', h: 640 },
  { name: 'backups', route: '#/addons/shop--production--main/backups', text: 'Backup history', from: '[role=tablist]', h: 640 },
  { name: 'edge', route: '#/edge', text: 'Certificates', from: 'h1', h: 680 },
  { name: 'edge-routes', route: '#/edge', text: 'Certificates', card: 'Routes', maxHeight: 700 },
  { name: 'domains', route: '#/p/shop/settings/domains', text: 'Domains', card: 'Domains', width: 1680, maxHeight: 700, settle: 2500 },
  { name: 'logs', route: '#/logs', text: 'Saved searches', from: 'h1', h: 640 },
  { name: 'traces', route: '#/traces', text: 'Root span', click: ['css:#main tbody a'], from: 'h1', h: 420 },
  { name: 'profiles', route: '#/apps/shop--production--web/profiles', text: 'Flame graph', from: '[role=tablist]', h: 640, settle: 3000 },
  { name: 'traffic', route: '#/apps/shop--production--web/traffic', text: 'Requests by status class', from: '[role=tablist]', h: 640, settle: 3000 },
  { name: 'dashboards', route: '#/dashboards/shop', text: 'Check checkout', click: ['Production overview'], from: 'h1', h: 700, settle: 3000 },
  { name: 'errors', route: '#/apps/shop--production--web/errors', text: 'TypeError', from: '[role=tablist]', h: 300 },
  { name: 'incidents', route: '#/incidents', text: 'Response times', from: 'h1', h: 640 },
  { name: 'oncall', route: '#/oncall', text: 'Schedules', from: 'h1', h: 820 },
  { name: 'uptime', route: '#/uptime', text: 'storefront', from: 'h1', h: 540 },
  { name: 'status-page', route: '#/uptime/pages/shop', text: 'Shop status', from: 'Incidents', h: 680 },
  { name: 'diagnose', route: '#/apps/shop--production--web/diagnose', text: 'Nothing wrong found', from: '[role=tablist]', h: 640 },
  { name: 'security', route: '#/security', text: 'Worst: critical', from: 'h1', h: 640 },
  { name: 'security-checklist', route: '#/apps/shop--production--web/security', text: 'Security checklist', card: 'Security checklist', maxHeight: 640 },
  { name: 'access-review', route: '#/p/shop/settings/safety/access-review', text: 'Access review', card: 'Access review', width: 1680, maxHeight: 700, settle: 2500 },
  { name: 'users', route: '#/users', text: 'Invites', from: 'h1', h: 560 },
  { name: 'events', route: '#/events', text: 'Chain intact', from: 'h1', h: 640 },
  { name: 'show-as-code', route: '#/apps/shop--production--web', text: 'shop.example.com', click: ['css:#main button[aria-label^="More actions"]', 'Show as code'], crop: 'dialog[open]', settle: 2500 },
  { name: 'plan', route: '#/plan', text: 'Plan from file', type: [['#main textarea', 'project: shop\nenvironments:\n  production:\n    apps:\n      web:\n        image: ghcr.io/acme/shop:1.15.0\n']], click: ['Plan'], from: 'h1', h: 680, settle: 2500 },
  { name: 'cluster', route: '#/cluster', text: 'Health', from: 'h1', h: 640 },
  { name: 'capacity', route: '#/cluster', text: 'Health', click: ['css:#pool-workers summary'], card: 'Node pools', maxHeight: 560, settle: 3000 },
  { name: 'autoscaling', route: '#/autoscaling', text: 'Cloud accounts', from: 'h1', h: 560 },
  { name: 'costs', route: '#/p/shop/settings/cost/costs', text: 'Cost estimate', card: 'Cost estimate', width: 1680, maxHeight: 250, settle: 2500 },
]
const args = process.argv.slice(2)
const isShowcase = args.includes('--showcase')
const only = args.filter(a => a !== '--showcase')
const width = isShowcase ? 1280 : 1440, height = isShowcase ? 800 : 900, scale = isShowcase ? 1 : 2
const shots = isShowcase ? showcase : pages
const outDir = isShowcase ? join(out, 'features') : out

if (!existsSync(join(dist, 'index.html'))) {
  console.error('no UI build: run (cd web && npm ci && npm run build) first')
  process.exit(1)
}

const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.json': 'application/json', '.png': 'image/png' }
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
  let file = join(dist, path)
  if (!existsSync(file) || path === '/') file = join(dist, 'index.html')
  res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream' })
  res.end(readFileSync(file))
})
await new Promise(r => server.listen(0, '127.0.0.1', r))
const base = `http://127.0.0.1:${server.address().port}/?mock`

const chrome = process.env.CHROME || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(existsSync)
if (!chrome) { console.error('Chrome or Chromium not found (set CHROME)'); process.exit(1) }
const profile = mkdtempSync(join(tmpdir(), 'flotila-shots-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--hide-scrollbars', '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] })
const wsURL = await new Promise((resolve, reject) => {
  let buf = ''
  proc.stderr.on('data', d => { buf += d; const m = buf.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', c => reject(new Error(`chrome exited (${c})`)))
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

mkdirSync(outDir, { recursive: true })
try {
  for (const theme of (process.env.THEMES ?? 'light,dark').split(',')) {
    const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
    const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
    const s = (m, p) => send(m, p, sessionId)
    await s('Page.enable')
    await s('Runtime.enable')
    await s('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile: false })
    await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: theme }, { name: 'prefers-reduced-motion', value: 'reduce' }] })
    await s('Page.addScriptToEvaluateOnNewDocument', { source: `try { localStorage.setItem('theme', '${theme}') } catch {}` })
    // Crops scroll the page: keep the sticky header from covering them.
    if (isShowcase) await s('Page.addScriptToEvaluateOnNewDocument', { source: `addEventListener('DOMContentLoaded', () => {
      const st = document.createElement('style'); st.textContent = 'header.sticky { position: static !important }'; document.head.append(st) })` })
    const js = async expr => (await s('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })).result.value
    const until = async (what, expr) => {
      const deadline = Date.now() + 10000
      while (!(await js(expr))) {
        if (Date.now() > deadline) throw new Error(`${what}: timed out`)
        await sleep(100)
      }
    }
    // The demo opens on the sign-in screen and lets any name in; the hash
    // routes below then change pages without reloading (the mock keeps state).
    await s('Page.navigate', { url: base + '#/' })
    await until('sign-in form', `!!document.querySelector('#u')`)
    await js(`(() => {
      const set = (sel, v) => { const el = document.querySelector(sel); el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })) }
      set('#u', 'admin'); set('#p', 'demo')
      document.querySelector('#u').form.requestSubmit()
    })()`)
    await until('sign-in', `!document.querySelector('#u')`)
    for (const p of shots) {
      if (only.length && !only.includes(p.name)) continue
      const w = p.width ?? width
      await s('Emulation.setDeviceMetricsOverride', { width: w, height: p.height ?? height, deviceScaleFactor: scale, mobile: false })
      await js(`location.hash = ${JSON.stringify(p.route)}; window.scrollTo(0, 0)`)
      try {
        await until(p.name, `document.body.innerText.toLowerCase().includes(${JSON.stringify(p.text.toLowerCase())})`)
        for (const [sel, value] of p.type ?? []) {
          await sleep(600)
          await until(`${p.name}: type into ${sel}`, `(() => {
            const el = document.querySelector(${JSON.stringify(sel)})
            if (!el) return false
            el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true
          })()`)
        }
        for (const c of p.click ?? []) {
          await sleep(600)
          await until(`${p.name}: click ${c}`, `(() => {
            const want = ${JSON.stringify(c)}
            if (want.startsWith('css:')) { const el = document.querySelector(want.slice(4)); if (!el) return false; el.click(); return true }
            const el = [...document.querySelectorAll('button, a, [role=tab], [role=menuitem], summary')].find(e => e.innerText?.trim() === want)
              ?? [...document.querySelectorAll('button, a, [role=tab], [role=menuitem], summary')].find(e => e.innerText?.trim().startsWith(want))
            if (!el) return false
            el.click(); return true
          })()`)
        }
      } catch (e) { console.error(e.message); continue }
      await sleep(p.settle ?? 1500)
      let clip
      if (p.from) {
        // From an element (a selector, or a heading's text) down, the width
        // of the main column, p.h tall.
        const box = await js(`(() => {
          const want = ${JSON.stringify(p.from)}
          let el = null
          try { el = document.querySelector(want) } catch {}
          el ??= [...document.querySelectorAll('h1, h2, h3, h4')].find(h => h.innerText.trim() === want)
          if (!el) return null
          const main = document.querySelector('#main'), cs = getComputedStyle(main)
          el.scrollIntoView({ block: 'start' })
          const r = el.getBoundingClientRect(), m = main.getBoundingClientRect()
          return { x: m.left + parseFloat(cs.paddingLeft) + scrollX, w: m.width - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight), y: r.top + scrollY }
        })()`)
        if (!box) { console.error(`${p.name}: no ${p.from}`); continue }
        await sleep(400)
        clip = { x: box.x - 12, y: Math.max(0, box.y - 12), width: box.w + 24, height: p.h ?? 640, scale: 1 }
      } else if (p.card || p.crop) {
        const box = await js(`(() => {
          let el
          if (${JSON.stringify(p.crop ?? '')}) el = document.querySelector(${JSON.stringify(p.crop ?? '')})
          else {
            const h = [...document.querySelectorAll('h1, h2, h3, h4')].find(h => h.innerText.trim() === ${JSON.stringify(p.card ?? '')})
              ?? [...document.querySelectorAll('h1, h2, h3, h4')].find(h => h.innerText.trim().startsWith(${JSON.stringify(p.card ?? '')}))
            el = h?.closest('.card, section, [role=dialog]')
          }
          if (!el) return null
          el.scrollIntoView({ block: 'start' })
          const r = el.getBoundingClientRect()
          return { x: r.left + scrollX, y: r.top + scrollY, w: r.width, h: r.height }
        })()`)
        if (!box) { console.error(`${p.name}: no ${p.card ?? p.crop}`); continue }
        await sleep(400)
        const pad = 16
        clip = { x: Math.max(0, box.x - pad), y: Math.max(0, box.y - pad), width: Math.min(w, box.w + 2 * pad), height: Math.min(p.maxHeight ?? 1100, box.h + 2 * pad), scale: 1 }
      }
      const { data } = await s('Page.captureScreenshot', { format: 'webp', quality: isShowcase ? 72 : 90, ...(clip ? { clip, captureBeyondViewport: true } : {}) })
      const file = join(outDir, `${p.name}-${theme}.webp`)
      writeFileSync(file, Buffer.from(data, 'base64'))
      console.log('wrote', file.replace(join(here, '../..') + '/', ''))
    }
    await send('Target.closeTarget', { targetId })
  }
} finally {
  ws.close(); server.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise(r => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}
