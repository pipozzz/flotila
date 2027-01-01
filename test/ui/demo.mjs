#!/usr/bin/env node
// The public demo (https://flotila.dev/demo/) as the docs site serves it:
// web/dist-site under /demo/ of a static server. In headless Chrome: the
// main pages open signed in with the banner and without an error, nothing
// is requested outside /demo/, a connection is refused by the page's
// policy, links that lead nowhere say so, and the empty cluster starts at the sign-in.
//
//   (cd web && npm ci && npm run demo-site) && node test/ui/demo.mjs
//   node test/ui/demo.mjs --shots DIR        # also save screenshots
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

const { values: opt } = parseArgs({ options: { shots: { type: 'string' } } })
const dist = join(dirname(fileURLToPath(import.meta.url)), '../../web/dist-site')
if (!existsSync(join(dist, 'index.html'))) {
  console.error('no demo build: run (cd web && npm ci && npm run demo-site) first')
  process.exit(2)
}
if (opt.shots) mkdirSync(opt.shots, { recursive: true })
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.png': 'image/png' }
const outside = []
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname))
  const file = path === '/demo/' ? join(dist, 'index.html') : join(dist, path.replace(/^\/demo\//, ''))
  if (!path.startsWith('/demo/') || !file.startsWith(dist) || !existsSync(file)) { outside.push(path); res.writeHead(404); res.end('not found'); return }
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
const profile = mkdtempSync(join(tmpdir(), 'flotila-demo-'))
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
const failures = []
const check = (ok, what) => { console.log(`${ok ? 'ok  ' : 'FAIL'}  ${what}`); if (!ok) failures.push(what) }
const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
const cmd = (m, p) => send(m, p, sessionId)
const errors = [], external = []
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.sessionId !== sessionId) return
  if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text)
  if (m.method === 'Log.entryAdded' && m.params.entry.level === 'error') errors.push(m.params.entry.text)
  if (m.method === 'Network.requestWillBeSent' && !/^(data|blob):/.test(m.params.request.url) && !m.params.request.url.startsWith(origin + '/demo/')) external.push(m.params.request.url)
})
for (const d of ['Page', 'Runtime', 'Log', 'Network']) await cmd(`${d}.enable`)
const js = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text)
  return r.result.value
}
const until = async (expression, ms = 10000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (await js(`!!(${expression})`).catch(() => false)) return true
  return false
}
const open = async (url) => { await cmd('Page.navigate', { url: 'about:blank' }); await cmd('Page.navigate', { url: origin + url }) }
const size = (width) => cmd('Emulation.setDeviceMetricsOverride', { width, height: 900, deviceScaleFactor: 1, mobile: width < 768 })
const shot = async (name) => { if (opt.shots) writeFileSync(join(opt.shots, name + '.png'), Buffer.from((await cmd('Page.captureScreenshot')).data, 'base64')) }
const bar = `document.querySelector('[aria-label="About this demo"]')`
const ready = `${bar} && document.querySelector('main h1') && !document.querySelector('main [aria-busy=true]')`

try {
  for (const width of [1440, 390]) {
    await size(width)
    for (const [name, route] of [['overview', '#/'], ['environment', '#/p/shop/production'], ['app', '#/apps/shop--production--web'],
      ['database', '#/addons/shop--production--main'], ['templates', '#/templates'], ['cluster', '#/cluster'], ['edge', '#/edge'], ['uptime', '#/uptime']]) {
      await open('/demo/' + route)
      const opened = await until(ready)
      check(opened, `${name} at ${width} px opens with the banner`)
      if (!opened) throw new Error(`stopped there: ${[...new Set(errors)].slice(0, 5).join(' | ') || await js('document.body.innerText.slice(0, 300)')}`)
      await sleep(400)
      check(await js('document.documentElement.scrollWidth <= innerWidth'), `${name} at ${width} px does not scroll sideways`)
      await shot(`${name}-${width}`)
    }
  }
  await size(1440)
  await open('/demo/#/tv/shop/overview')
  check(await until(`${bar} && document.querySelector('main') && ${bar}.getBoundingClientRect().bottom <= document.querySelector('main').getBoundingClientRect().top + 1 && ${bar}.getBoundingClientRect().top === 0`), 'TV mode starts below the banner')
  await sleep(400)
  await shot('tv')
  check(!errors.length, `no errors on the pages${errors.length ? ': ' + [...new Set(errors)].slice(0, 5).join(' | ') : ''}`)

  // Clicked as a link of the page would be.
  const link = (href) => `{ const a = document.createElement('a'); a.href = ${q(href)}; document.body.append(a); a.click(); a.remove() }`
  for (const [href, says] of [['/status/shop', 'comes from the control plane'], ['https://shop.example.com/', 'made-up address']]) {
    await js(link(href))
    check(await until(`document.body.innerText.includes(${q(says)})`, 3000) && await js(`location.pathname === '/demo/'`), `a link to ${href} says why it does not open`)
  }

  await js(`location.hash = '#/p/shop/production'`)
  await until(ready)
  errors.length = 0
  check(await js(`fetch(${q(origin + '/demo/theme.js')}).then(() => false, () => true)`), 'a request from the page is refused')
  check(await js(`fetch('https://flotila.dev/').then(() => false, () => true)`), 'a request to another site is refused')
  await sleep(200)
  errors.length = 0

  await size(1440)
  await open('/demo/?fresh')
  check(await until(`${bar} && document.querySelector('input')`), 'the empty cluster starts at the sign-in')
  await shot('fresh')
  await js(`[...document.querySelectorAll('a')].find((a) => a.textContent === 'Back to the sample cluster').click()`)
  check(await until(`location.search === '' && ${ready}`), 'and leads back to the sample cluster')
  check(!errors.length, `no errors there${errors.length ? ': ' + [...new Set(errors)].slice(0, 5).join(' | ') : ''}`)
  check(!outside.length, `nothing missing on the site${outside.length ? ': ' + [...new Set(outside)].join(', ') : ''}`)
  check(!external.length, `nothing requested elsewhere${external.length ? ': ' + [...new Set(external)].slice(0, 5).join(', ') : ''}`)
} catch (e) { failures.push(e.message); console.error(e) } finally {
  await send('Browser.close').catch(() => {})
  await Promise.race([new Promise((r) => proc.once('exit', r)), sleep(3000)])
  server.close()
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 })
}
console.log(failures.length ? `${failures.length} failed` : 'the demo works')
process.exit(failures.length ? 1 : 0)
