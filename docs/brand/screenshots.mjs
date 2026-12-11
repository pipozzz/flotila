#!/usr/bin/env node
// Screenshots of the UI on its demo data (?mock) for the docs home page:
// docs/public/screenshots/<name>-<light|dark>.webp, 1440×900 CSS px at 2×.
//
//   (cd web && npm ci && npm run build) && node docs/brand/screenshots.mjs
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
  { name: 'database', route: '#/dbs/shop--production--main', text: 'postgres', settle: 30000 },
  { name: 'templates', route: '#/templates', text: 'WordPress' },
]
const only = process.argv.slice(2)
const width = 1440, height = 900, scale = 2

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

mkdirSync(out, { recursive: true })
try {
  for (const theme of ['light', 'dark']) {
    const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
    const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
    const s = (m, p) => send(m, p, sessionId)
    await s('Page.enable')
    await s('Runtime.enable')
    await s('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile: false })
    await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: theme }, { name: 'prefers-reduced-motion', value: 'reduce' }] })
    await s('Page.addScriptToEvaluateOnNewDocument', { source: `try { localStorage.setItem('theme', '${theme}') } catch {}` })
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
    for (const p of pages) {
      if (only.length && !only.includes(p.name)) continue
      await js(`location.hash = ${JSON.stringify(p.route)}; window.scrollTo(0, 0)`)
      await until(p.name, `document.body.innerText.toLowerCase().includes(${JSON.stringify(p.text.toLowerCase())})`)
      await sleep(p.settle ?? 1200)
      const { data } = await s('Page.captureScreenshot', { format: 'webp', quality: 90 })
      const file = join(out, `${p.name}-${theme}.webp`)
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
