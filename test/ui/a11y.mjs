#!/usr/bin/env node
// Accessibility checks of the UI on its demo data (?mock), in headless
// Chrome: every page of the sidebar (web/src/lib/nav.js, the projects'
// environments and dashboards), the app and database pages with each of
// their tabs, the app and database forms, project settings, the account
// page and Setup (?mock&fresh), in the light and the dark theme and in
// their high-contrast variants (hc-light, hc-dark: Account → Appearance →
// High contrast, #758), where text must reach WCAG AAA.
//
//   (cd web && npm ci && npm run build) && node test/ui/a11y.mjs
//   node test/ui/a11y.mjs --theme dark          # one theme (light, dark, hc-light, hc-dark)
//   node test/ui/a11y.mjs users app             # pages whose name has these words
//   node test/ui/a11y.mjs --no-keyboard         # static checks only (faster)
//   node test/ui/a11y.mjs --list                # the pages, nothing checked
//
// Static checks on each page (a script injected into the page plus the
// accessibility tree from DevTools' Accessibility.getFullAXTree):
//   name         a control (button, link, field, tab, switch, ...) or an
//                image without an accessible name: icon-only buttons need
//                aria-label, fields a <label> or aria-label
//   image-alt    <img> without alt
//   duplicate-id the same id twice in the document
//   landmark     no <main>, no <h1>, or more than one <main>
//   aria-ref     aria-labelledby/-describedby/-controls naming no element
//   role         role=tab outside a tablist or without aria-selected, a
//                tablist without tabs, a menu without items, aria-haspopup
//                without aria-expanded, a disclosure button (a chevron,
//                "Show …"/"Hide …") without aria-expanded
//   click-only   an element with a click handler (Svelte's delegated
//                handlers) that the keyboard cannot reach or press
//   live-region  no aria-live region for toasts
//   contrast     text under WCAG AA (4.5:1, 3:1 from 24px or bold 18.66px;
//                AAA in the high-contrast themes: 7:1, 4.5:1 for large text),
//                computed from the text's colour and the backgrounds
//                composited behind it (opacity included; disabled
//                controls and text on images or gradients skipped)
// Keyboard checks (light theme; --no-keyboard skips them):
//   tab-order    a visible, enabled, tabbable control Tab never reaches
//   focus-offscreen Tab moves focus to something off screen (at 390 px
//                too: the overview, the app page and form, the menu)
//   focus-visible a control whose look does not change when focused from
//                the keyboard (outline, box-shadow, border, background)
//   dialog-*     the main dialogs: focus moves in on open (dialog-focus),
//                Tab and Shift+Tab stay inside (dialog-trap), Escape closes
//                (dialog-escape), focus returns to the opener or, when it
//                is gone, to an element on the page, never to <body>
//                (dialog-return); their content gets the static checks too
//   menu-*       the headers' "⋯" menus (ActionMenu.svelte): Enter on the
//                button moves focus to the first item (menu-focus), ArrowDown
//                and End move it (menu-arrows), Escape closes the menu and
//                focus returns to the button (menu-escape)
//
// Exit 1 on a violation not in the allow-list test/ui/a11y-allow.json:
// [{ "rule": "contrast", "page": "edge", "match": "text of the element",
//    "reason": "why it is fine" }]; page is optional (a substring of the
// page's name), match a substring of the reported element; every entry
// needs a reason, and entries that match nothing are reported as stale.
//
// Node 22+, no npm packages. CHROME overrides the browser binary (see
// test/ui/first-run.mjs for a wrapper that runs the chromedp/headless-shell
// image).
import { spawn } from 'node:child_process'
import { createHmac } from 'node:crypto'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'
import { cspHeaders, cspWatch } from './csp.mjs'
import { parseArgs } from 'node:util'

const { values: opt, positionals: only } = parseArgs({ allowPositionals: true, options: {
  theme: { type: 'string' }, 'no-keyboard': { type: 'boolean' }, list: { type: 'boolean' },
  all: { type: 'boolean' }, help: { type: 'boolean', short: 'h' },
} })
if (opt.help) {
  console.log('usage: node test/ui/a11y.mjs [--theme light|dark|hc-light|hc-dark] [--no-keyboard] [--all] [--list] [PAGE...]\n  --all  print every occurrence, not the first 3 per violation')
  process.exit(0)
}
const here = dirname(fileURLToPath(import.meta.url))
const dist = join(here, '../../internal/server/ui/dist')
const allowFile = join(here, 'a11y-allow.json')
if (!existsSync(join(dist, 'index.html'))) {
  console.error('no UI build: run (cd web && npm ci && npm run build) first')
  process.exit(2)
}
const allow = existsSync(allowFile) ? JSON.parse(readFileSync(allowFile, 'utf8')) : []
for (const a of allow) {
  if (!a.rule || !a.reason || typeof a.reason !== 'string' || a.reason.length < 10) {
    console.error(`a11y-allow.json: every entry needs a rule and a reason: ${JSON.stringify(a)}`)
    process.exit(2)
  }
}

// ---- the page server and the browser (as in first-run.mjs) ----
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.json': 'application/json', '.png': 'image/png', '.ico': 'image/x-icon', '.webmanifest': 'application/manifest+json' }
const server = createServer((req, res) => {
  const path = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^(\.\.[/\\])+/, '')
  const file = path === '/' ? join(dist, 'index.html') : join(dist, path)
  if (!file.startsWith(dist) || !existsSync(file)) { res.writeHead(404); res.end('not found'); return }
  res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream', ...cspHeaders })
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
const profile = mkdtempSync(join(tmpdir(), 'flotila-a11y-'))
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
  '--hide-scrollbars', '--no-first-run', '--no-default-browser-check', '--force-color-profile=srgb', 'about:blank'],
{ stdio: ['ignore', 'ignore', 'pipe'] })
let chromeLog = ''
const wsURL = await new Promise((resolve, reject) => {
  proc.stderr.on('data', (d) => { chromeLog += d; const m = chromeLog.match(/DevTools listening on (ws:\S+)/); if (m) resolve(m[1]) })
  proc.on('exit', (c) => reject(new Error(`chrome exited (${c}): ${chromeLog.slice(-500)}`)))
})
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
const q = JSON.stringify

// The code an authenticator app shows for a base32 key (RFC 6238, SHA-1).
function totp(secret, at = Date.now()) {
  let bits = ''
  for (const c of secret.replace(/=+$/, '')) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)))
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(Math.floor(at / 30000)))
  const h = createHmac('sha1', key).update(msg).digest()
  const o = h[19] & 15
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0')
}

// ---- the script injected into the page ----
// window.__a11y: describe(el), audit(root) → [{rule, el, detail}],
// tabbables(), focusStyle(el).
const injected = `(() => {
  if (window.__a11y) return
  let changed = 0
  new MutationObserver(() => changed++).observe(document, { subtree: true, childList: true, attributes: true, characterData: true })
  const norm = (t) => (t ?? '').replace(/\\s+/g, ' ').trim()
  // Svelte 5 keeps an element's delegated handlers (click, keydown, ...)
  // under a symbol named "events".
  const events = (e) => { const k = Object.getOwnPropertySymbols(e).find((x) => x.description === 'events'); return k ? e[k] : null }
  const visible = (el) => {
    if (!el?.isConnected) return false
    const r = el.getBoundingClientRect()
    if (r.width < 1 || r.height < 1) return false
    const cs = getComputedStyle(el)
    if (cs.visibility === 'hidden' || cs.display === 'none') return false
    if (el.closest('[inert],[aria-hidden="true"],[hidden]')) return false
    // Clipped away (sr-only) counts as not visible for contrast, visible
    // for names.
    return true
  }
  const srOnly = (el) => { for (let e = el; e && e !== document.body; e = e.parentElement) { const cs = getComputedStyle(e); if (cs.position === 'absolute' && (cs.clip === 'rect(0px, 0px, 0px, 0px)' || cs.clipPath === 'inset(50%)') && e.getBoundingClientRect().width <= 1) return true } return false }
  const describe = (el) => {
    if (!el || el.nodeType !== 1) return String(el)
    let s = el.tagName.toLowerCase()
    if (el.id) s += '#' + el.id
    const role = el.getAttribute('role'); if (role) s += '[role=' + role + ']'
    const type = el.getAttribute('type'); if (type && el.tagName === 'INPUT') s += '[type=' + type + ']'
    const name = el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('placeholder') || el.getAttribute('name')
    const text = norm(el.innerText ?? el.textContent).slice(0, 50)
    if (text) s += ' "' + text + '"'
    else if (name) s += ' (' + name.slice(0, 50) + ')'
    else {
      const icon = el.querySelector('svg[data-icon]')?.getAttribute('data-icon')
      if (icon) s += ' {icon ' + icon + '}'
    }
    // Where: the nearest heading of the section, so a report can be found.
    const box = el.closest('section,form,dialog,li,.card,aside,header,nav')
    const head = box && norm(box.querySelector('h1,h2,h3,h4,legend,.label')?.innerText).slice(0, 40)
    if (head) s += ' in "' + head + '"'
    return s
  }

  // Colours: any CSS colour to [r,g,b,a] through a canvas.
  const cv = document.createElement('canvas'); cv.width = cv.height = 1
  const cx = cv.getContext('2d', { willReadFrequently: true })
  const cache = new Map()
  const rgba = (c) => {
    if (cache.has(c)) return cache.get(c)
    let out
    const m = /^rgba?\\(([\\d.]+),? ([\\d.]+),? ([\\d.]+)(?:,? \\/? ?([\\d.]+))?\\)$/.exec(c)
    if (m) out = [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : +m[4]]
    else {
      cx.clearRect(0, 0, 1, 1); cx.fillStyle = '#000'; cx.fillStyle = c; cx.fillRect(0, 0, 1, 1)
      const d = cx.getImageData(0, 0, 1, 1).data
      out = [d[0], d[1], d[2], d[3] / 255]
    }
    cache.set(c, out)
    return out
  }
  const over = (top, under) => { const a = top[3]; return [0, 1, 2].map((i) => top[i] * a + under[i] * (1 - a)).concat(1) }
  const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }; return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]) }
  const ratio = (a, b) => { const x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05) }
  const hex = (c) => '#' + c.slice(0, 3).map((v) => Math.round(v).toString(16).padStart(2, '0')).join('')
  // The background behind el: backgrounds of el and its ancestors,
  // composited; null when an image or gradient is in the way.
  const backdrop = (el) => {
    const layers = []
    for (let e = el; e; e = e.parentElement) {
      const cs = getComputedStyle(e)
      if (cs.backgroundImage && cs.backgroundImage !== 'none') return null
      const c = rgba(cs.backgroundColor)
      if (c[3] > 0) layers.push(c)
      if (c[3] >= 1) break
      if (e.tagName === 'DIALOG' && e.open) { layers.push(rgba(getComputedStyle(e).backgroundColor)); break }
    }
    let bg = [255, 255, 255, 1]
    for (const c of layers.reverse()) bg = over(c, bg)
    return bg
  }
  const opacity = (el) => { let o = 1; for (let e = el; e; e = e.parentElement) o *= +getComputedStyle(e).opacity; return o }

  const naming = 'button,a[href],input,select,textarea,[role=button],[role=link],[role=tab],[role=switch],[role=checkbox],[role=menuitem],[role=option],[role=combobox],[role=textbox],summary'
  const native = 'a[href],button,input,select,textarea,summary,label,option,details,[contenteditable=""],[contenteditable=true]'
  const tabbableSel = 'a[href],button,input:not([type=hidden]),select,textarea,summary,[tabindex],[contenteditable=""],[contenteditable=true],iframe'
  const tabbables = (root = document) => [...root.querySelectorAll(tabbableSel)].filter((e) => {
    if (e.disabled || e.closest('fieldset:disabled') || e.tabIndex < 0) return false
    if (e.closest('.xterm')) return false
    if (!visible(e)) return false
    if (e.tagName === 'SUMMARY' && e.parentElement?.tagName !== 'DETAILS') return false
    // inside a closed <details>, only its summary
    const d = e.closest('details:not([open])'); if (d && e !== d.querySelector('summary')) return false
    return true
  })
  const focusStyle = (el) => {
    const cs = getComputedStyle(el)
    const parts = [cs.outlineStyle === 'none' ? 'none' : cs.outlineStyle + ' ' + cs.outlineWidth + ' ' + cs.outlineColor, cs.boxShadow, cs.borderColor, cs.backgroundColor, cs.textDecorationLine, cs.color]
    // A field inside a styled box (a search with an icon) shows focus on the box.
    const p = el.parentElement
    if (p) { const ps = getComputedStyle(p); parts.push(ps.boxShadow, ps.borderColor, ps.outlineStyle) }
    return parts.join('|')
  }

  function audit(root = document) {
    const out = []
    const add = (rule, el, detail) => out.push({ rule, el: describe(el), detail })
    const scope = root === document ? document.body : root
    // image-alt
    for (const img of scope.querySelectorAll('img:not([alt])')) if (visible(img)) add('image-alt', img, img.getAttribute('src')?.slice(0, 60))
    // duplicate-id
    if (root === document) {
      const seen = new Map()
      for (const e of document.querySelectorAll('[id]')) seen.set(e.id, (seen.get(e.id) ?? 0) + 1)
      for (const [id, n] of seen) if (n > 1 && id) add('duplicate-id', document.getElementById(id), id + ' ×' + n)
      // landmark
      const mains = document.querySelectorAll('main,[role=main]')
      if (!mains.length) add('landmark', document.body, 'no <main>')
      if (mains.length > 1) add('landmark', mains[1], 'more than one <main>')
      if (![...document.querySelectorAll('h1')].some((h) => visible(h) || srOnly(h))) add('landmark', document.body, 'no <h1>')
      if (!document.querySelector('[aria-live]:not([aria-live=off]),[role=status],[role=alert],[role=log]')) add('live-region', document.body, 'no aria-live region (toasts)')
    }
    // aria-ref
    for (const e of scope.querySelectorAll('[aria-labelledby],[aria-describedby],[aria-controls]')) {
      for (const a of ['aria-labelledby', 'aria-describedby', 'aria-controls']) {
        // A collapsed disclosure or listbox may control what is not rendered.
        if (a === 'aria-controls' && e.getAttribute('aria-expanded') === 'false') continue
        for (const id of (e.getAttribute(a) ?? '').split(/\\s+/).filter(Boolean)) if (!document.getElementById(id)) add('aria-ref', e, a + '=' + id)
      }
    }
    // role
    for (const t of scope.querySelectorAll('[role=tab]')) {
      if (!visible(t)) continue
      if (!t.closest('[role=tablist]')) add('role', t, 'tab outside a tablist')
      if (!t.hasAttribute('aria-selected')) add('role', t, 'tab without aria-selected')
    }
    for (const l of scope.querySelectorAll('[role=tablist]')) if (visible(l) && !l.querySelector('[role=tab]')) add('role', l, 'tablist without tabs')
    for (const m of scope.querySelectorAll('[role=menu]')) if (visible(m) && !m.querySelector('[role=menuitem],[role=menuitemcheckbox],[role=menuitemradio]')) add('role', m, 'menu without items')
    for (const b of scope.querySelectorAll('[aria-haspopup]:not([aria-haspopup=false])')) if (visible(b) && !b.hasAttribute('aria-expanded') && b.getAttribute('role') !== 'combobox' && b.tagName !== 'INPUT') add('role', b, 'aria-haspopup without aria-expanded')
    for (const b of scope.querySelectorAll('button')) {
      if (!visible(b) || b.hasAttribute('aria-expanded') || b.hasAttribute('aria-haspopup') || b.closest('[role=tablist]')) continue
      const icons = [...b.querySelectorAll('svg[data-icon]')].map((s) => s.getAttribute('data-icon'))
      if (icons.includes('down') || (icons.includes('chevron') && !norm(b.innerText).match(/^(next|continue|more|older|newer|open)\\b/i))) add('role', b, 'disclosure (chevron) without aria-expanded')
      // "Show the example", "Hide past": a toggle ("Show 11 more" only adds rows).
      else if (/^(show|hide)\\b/i.test(norm(b.innerText)) && !/\\b(more|all)\\b/i.test(norm(b.innerText)) && !b.hasAttribute('aria-pressed')) add('role', b, 'show/hide toggle without aria-expanded')
    }
    // click-only
    for (const e of scope.querySelectorAll('*')) {
      const ev = events(e)
      if (!ev?.click || e.matches(native) || e.closest('label') || e.tagName === 'DIALOG' || !visible(e)) continue
      const role = e.getAttribute('role')
      const interactive = role && /^(button|link|tab|menuitem|option|switch|checkbox|radio|row|gridcell|treeitem)$/.test(role)
      // A handler that only stops a click inside from reaching the parent
      // (a dialog's backdrop) is no control.
      if (!interactive && /stopPropagation\\(\\)\\s*\\}?$/.test(String(ev.click).trim())) continue
      if (e.querySelector(native) && !interactive && norm(e.innerText).length > 80) continue // a row with real controls inside
      // Options of a listbox a combobox drives (aria-activedescendant) or
      // that takes focus itself are picked with the arrow keys.
      const lb = role === 'option' && e.closest('[role=listbox]')
      if (lb && (lb.tabIndex >= 0 || (lb.id && document.querySelector('[aria-controls="' + lb.id + '"]')))) continue
      if (!interactive || e.tabIndex < 0) add('click-only', e, interactive ? 'not focusable' : 'click handler on a <' + e.tagName.toLowerCase() + '> without a role and tabindex')
      else if (!ev.keydown && !ev.keyup && !e.onkeydown && !['option', 'row', 'gridcell', 'treeitem'].includes(role)) add('click-only', e, 'role=' + role + ' without a key handler')
    }
    // contrast
    const w = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT)
    const done = new Set()
    for (let n; (n = w.nextNode());) {
      if (!n.textContent.trim()) continue
      const el = n.parentElement
      if (!el || done.has(el)) continue
      done.add(el)
      // Text inside role=img is the picture's (the image has a name).
      if (el.closest('script,style,noscript,option,.xterm,canvas,[role=img]')) continue
      if (!visible(el) || srOnly(el)) continue
      if (el.closest(':disabled,[aria-disabled=true],fieldset:disabled')) continue
      const cs = getComputedStyle(el)
      const inSvg = el instanceof SVGElement
      let fg = rgba(inSvg ? cs.fill : cs.color)
      const bg = backdrop(inSvg ? el.closest('svg')?.parentElement ?? el : el)
      if (!bg) continue
      fg = over([fg[0], fg[1], fg[2], fg[3] * opacity(el)], bg)
      const size = parseFloat(cs.fontSize), weight = +cs.fontWeight
      const large = size >= 24 || (size >= 18.66 && weight >= 700)
      const need = globalThis.__a11yAAA ? (large ? 4.5 : 7) : (large ? 3 : 4.5)
      const r = ratio(fg, bg)
      if (r < need - 0.005) add('contrast', el, r.toFixed(2) + ':1 < ' + need + ' (' + hex(fg) + ' on ' + hex(bg) + ', ' + size + 'px)')
    }
    return out
  }
  window.__a11y = { describe, audit, tabbables, focusStyle, visible, norm, changed: () => changed }
})()`

// Open dialogs: native modal ones and the command palette's own.
const DIALOG = 'dialog[open],[role=dialog][aria-modal=true]'

// ---- pages ----
const app = 'shop--production--web', db = 'shop--production--main'
// Pages found in the sidebar are added at run time; these are the rest.
const fixed = [
  { name: 'users-security', route: '#/users/security' },
  { name: 'overview', route: '#/' },
  { name: 'account', route: '#/account' },
  { name: 'inbox', route: '#/inbox' },
  { name: 'cli-auth', route: '#/cli-auth?code=BCDF-GHJK' },
  { name: 'deploy-repo', route: '#/new?repo=https%3A%2F%2Fgithub.com%2Facme%2Fshop-config' },
  { name: 'project-settings', route: '#/p/shop/settings' },
  ...['general', 'domains', 'env', 'safety', 'previews', 'cost', 'notify', 'integrations', 'danger'].map((x) => ({ name: `project-settings-${x}`, route: `#/p/shop/settings/${x}?all` })),
  { name: 'environment-list', route: '#/p/shop/production?view=list&cols=type,status,instances,labels,cpu,cost,deployed&group=status&scope=project' },
  { name: 'app', route: `#/apps/${app}`, tabs: true },
  { name: 'app-diagnose', route: '#/apps/analytics--production--plausible/diagnose' },
  { name: 'app-form', route: `#/apps/${app}/edit` },
  { name: 'app-new', route: '#/p/shop/production/new' },
  { name: 'database', route: `#/addons/${db}`, tabs: true },
  { name: 'database-form', route: `#/addons/${db}/edit` },
  { name: 'dashboards', route: '#/dashboards/shop' },
  { name: 'tv', route: '#/tv/shop/overview' },
]
// The main dialogs: the page, how to open it, and an action before Escape.
// open: the text (or aria-label) of the button that opens it; key: a
// keyboard shortcut that opens it instead (focus on the page's heading);
// menu: the aria-label prefix of the "⋯" menu that holds that button.
const dialogs = [
  { name: 'command palette', page: 'overview', open: 'Search…' },
  { name: 'inbox', page: 'overview', open: 'Inbox' },
  { name: 'keyboard shortcuts', page: 'overview', key: '?' },
  { name: 'page actions', page: 'app', key: '.' },
  { name: 'new project', page: 'overview', open: 'New project' },
  { name: 'save list view', page: 'environment-list', open: 'Save view…' },
  { name: 'add user', page: 'users', open: 'Add user' },
  { name: 'add node', page: 'cluster', open: 'Add node' },
  { name: 'add storage server', page: 'storage', open: 'Add server' },
  { name: 'build registry', page: 'components', open: 'Storage and login' },
  { name: 'app delete', page: 'app-config', open: 'Delete' },
  { name: 'app clone', page: 'app', menu: 'More actions', open: 'Clone…' },
  { name: 'db move', page: 'database', menu: 'More actions', open: 'Move…' },
  { name: 'db delete', page: 'database-settings', open: 'Delete' },
  { name: 'token revoke', page: 'account', open: 'Revoke' },
  { name: 'app pause', page: 'app', menu: 'More actions', open: 'Pause…' },
  { name: 'two-factor', page: 'account', open: 'Set up', twoFactor: true },
  { name: "what's new", page: 'system', open: "What's new" },
]

// The "⋯" menus: the page and the aria-label prefix of the menu button.
const menus = [
  { page: 'app', label: 'More actions' },
  { page: 'database', label: 'More actions' },
  { page: 'environment', label: 'More actions' },
]

const violations = [] // {rule, page, theme, el, detail}
const report = (page, theme, v) => violations.push({ ...v, page, theme })
let pagesChecked = 0

async function session(theme, fresh) {
  const { browserContextId } = await send('Target.createBrowserContext', { disposeOnDetach: true })
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId })
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
  const s = (m, p) => send(m, p, sessionId)
  const errors = []
  let inflight = 0
  const on = (m) => {
    if (m.sessionId !== sessionId) return
    if (m.method === 'Network.requestWillBeSent') inflight++
    else if (m.method === 'Network.loadingFinished' || m.method === 'Network.loadingFailed') inflight = Math.max(0, inflight - 1)
    else if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text)
  }
  listeners.add(on)
  await s('Page.enable'); await s('Runtime.enable'); await s('Network.enable'); await s('DOM.enable'); await s('Accessibility.enable')
  await s('Emulation.setFocusEmulationEnabled', { enabled: true })
  await s('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
  // hc-light/hc-dark: the theme with high contrast (prefers-contrast: more
  // and the stored choice), checked against AAA.
  const hc = theme.startsWith('hc-'), base = theme.replace(/^hc-/, '')
  await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: base }, { name: 'prefers-reduced-motion', value: 'reduce' }, { name: 'prefers-contrast', value: hc ? 'more' : 'no-preference' }] })
  await s('Page.addScriptToEvaluateOnNewDocument', { source: `try { globalThis.__a11yAAA = ${hc}; localStorage.setItem('theme', '${base}'); ${hc ? "localStorage.setItem('contrast', 'high');" : ''} ${fresh ? "sessionStorage.setItem('flotila-token', 'install-token-of-the-demo')" : ''} } catch {}` })
  await s('Page.addScriptToEvaluateOnNewDocument', { source: injected })
  await s('Page.addScriptToEvaluateOnNewDocument', { source: cspWatch }) // a CSP violation is an error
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
  // Settled: no request in flight and no DOM change for 300 ms (at most 6 s:
  // some pages poll).
  const settle = async () => {
    const deadline = Date.now() + 6000
    let last = -1, since = Date.now()
    while (Date.now() < deadline) {
      const c = await js('window.__a11y ? __a11y.changed() : -1')
      if (c !== last || inflight) { last = c; since = Date.now() }
      else if (Date.now() - since >= 300) return
      await sleep(50)
    }
  }
  const key = async (k, mods = 0) => {
    const code = { Tab: 9, Escape: 27, Enter: 13 }[k]
    await s('Input.dispatchKeyEvent', { type: 'keyDown', key: k, code: k, windowsVirtualKeyCode: code, modifiers: mods, ...(k === 'Enter' ? { text: '\r' } : {}) })
    await s('Input.dispatchKeyEvent', { type: 'keyUp', key: k, code: k, windowsVirtualKeyCode: code, modifiers: mods })
  }
  const close = async () => {
    listeners.delete(on)
    await send('Target.closeTarget', { targetId }).catch(() => {})
    await send('Target.disposeBrowserContext', { browserContextId }).catch(() => {})
  }
  const url = `${origin}/?mock${fresh ? '&fresh' : ''}`
  // The demo's session lives in the page: a reload signs out.
  const start = async () => {
    await s('Page.navigate', { url: 'about:blank' })
    if (fresh) {
      await s('Page.navigate', { url: url + '#/setup' })
    } else {
      await s('Page.navigate', { url: url + '#/' })
      await until('sign-in form', `!!document.querySelector('#u')`)
      await js(`(() => {
        const set = (sel, v) => { const el = document.querySelector(sel); el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })) }
        set('#u', 'admin'); set('#p', 'demo')
        document.querySelector('#u').form.requestSubmit()
      })()`)
      await until('sign-in', `!document.querySelector('#u') && !!document.querySelector('main')`)
    }
    await settle()
  }
  await start()
  return { s, js, until, settle, key, close, errors, start }
}

// Controls without a name, from the accessibility tree.
const needsName = new Set(['button', 'link', 'textbox', 'searchbox', 'combobox', 'listbox', 'checkbox', 'radio', 'switch',
  'slider', 'spinbutton', 'tab', 'menuitem', 'menuitemcheckbox', 'menuitemradio', 'image', 'img', 'dialog', 'treeitem'])
async function unnamed(p, within) {
  const { nodes } = await p.s('Accessibility.getFullAXTree')
  const out = []
  for (const n of nodes) {
    if (n.ignored || !needsName.has(n.role?.value) || n.name?.value?.trim() || !n.backendDOMNodeId) continue
    const { object } = await p.s('DOM.resolveNode', { backendNodeId: n.backendDOMNodeId }).catch(() => ({}))
    if (!object?.objectId) continue
    const r = await p.s('Runtime.callFunctionOn', { objectId: object.objectId, returnByValue: true,
      functionDeclaration: `function (within) {
        if (within && !this.closest(within)) return null
        if (!__a11y.visible(this) && !(this.tagName === 'INPUT' && ['checkbox', 'radio'].includes(this.type) && this.labels?.length)) return null
        return __a11y.describe(this)
      }`, arguments: [{ value: within ?? null }] })
    await p.s('Runtime.releaseObject', { objectId: object.objectId }).catch(() => {})
    if (r.result?.value) out.push({ rule: 'name', el: r.result.value, detail: `${n.role.value} without an accessible name` })
  }
  return out
}

async function checkStatic(p, page, theme, within) {
  const found = await p.js(`__a11y.audit(${within ? `document.querySelector(${q(within)})` : 'document'})`)
  found.push(...await unnamed(p, within))
  for (const v of found) report(page, theme, v)
}

// Tab through the page from the top: every tabbable control is reached,
// and each shows that it has focus.
async function checkKeyboard(p, page, theme) {
  const before = await p.js(`(() => {
    document.activeElement?.blur?.()
    window.__a11yAll = __a11y.tabbables()
    window.__a11yAll.forEach((e) => { e.__a11yStyle = __a11y.focusStyle(e) })
    const s = document.createElement('span'); s.tabIndex = 0; s.id = '__a11y-start'
    s.style.cssText = 'position:fixed;top:0;left:0;width:1px;height:1px'
    document.body.prepend(s); s.focus()
    return window.__a11yAll.length
  })()`)
  // Date and time fields take a Tab per part: the same element again
  // right after itself is not a loop.
  const limit = before * 2 + 40
  for (let i = 0; i < limit; i++) {
    await p.key('Tab')
    const r = await p.js(`(() => {
      const e = document.activeElement
      if (!e || e === document.body || e.id === '__a11y-start') return 'end'
      const prev = window.__a11yPrev; window.__a11yPrev = e
      if (e.__a11yReached) return e === prev ? 'same' : 'again'
      e.__a11yReached = true
      // Focus on something off screen (a closed off-canvas menu).
      const box = e.getBoundingClientRect()
      if (box.right <= 0 || box.left >= innerWidth) return { off: __a11y.describe(e) }
      // The look with focus from the keyboard against the look without.
      if (e.__a11yStyle !== undefined && e.__a11yStyle === __a11y.focusStyle(e) && !e.closest('.xterm')) return { bad: __a11y.describe(e) }
      return 'ok'
    })()`)
    if (r === 'end') break
    if (r?.bad) report(page, theme, { rule: 'focus-visible', el: r.bad, detail: 'no visible change on keyboard focus' })
    if (r?.off) report(page, theme, { rule: 'focus-offscreen', el: r.off, detail: 'Tab moves focus to something off screen' })
    if (r === 'again') break
  }
  const missed = await p.js(`(() => {
    document.getElementById('__a11y-start')?.remove()
    const out = []
    const groups = new Set()
    for (const e of window.__a11yAll) {
      if (!e.isConnected || e.__a11yReached) continue
      // One radio of a group is in the tab order.
      if (e.type === 'radio' && e.name) { const k = e.form?.id + '/' + e.name; if (groups.has(k)) continue; groups.add(k); if ([...document.querySelectorAll('input[type=radio][name="' + e.name + '"]')].some((x) => x.__a11yReached)) continue }
      out.push(__a11y.describe(e))
    }
    for (const e of document.querySelectorAll('*')) delete e.__a11yReached
    return out
  })()`)
  for (const el of missed) report(page, theme, { rule: 'tab-order', el, detail: 'Tab never reaches it' })
}

// A dialog: opened from a button by its text, focus inside, Tab and
// Shift+Tab stay inside, Escape closes, focus returns.
async function checkDialog(p, d, theme) {
  const page = `${d.page} › dialog ${d.name}`
  if (d.menu) {
    // Open the menu first; the menu button is the opener focus returns to.
    const ok = await p.js(`(() => {
      const b = [...document.querySelectorAll('button[aria-haspopup=menu]')].find((e) => __a11y.visible(e) && (e.getAttribute('aria-label') ?? '').startsWith(${q(d.menu)}))
      if (!b) return false
      b.setAttribute('data-a11y-menu-opener', '')
      b.focus()
      return true
    })()`)
    if (!ok) { report(page, theme, { rule: 'dialog-setup', el: d.menu, detail: 'the menu button was not found (update the dialogs list in a11y.mjs)' }); return }
    await p.key('Enter')
    try { await p.until('menu open', `!!document.querySelector('[role=menu]')`, 3000) } catch { report(page, theme, { rule: 'dialog-setup', el: d.menu, detail: 'Enter opened no menu' }); return }
  }
  const opened = d.key ? await p.js(`(() => {
    const h = document.querySelector('main h1')
    if (!h) return null
    h.tabIndex = -1; h.focus()
    return 'the key ' + ${q(d.key)}
  })()`) : await p.js(`(() => {
    const want = ${q(d.open)}
    const all = [...document.querySelectorAll(${q(d.menu ? '[role=menu] [role=menuitem]' : 'button,a[href],[role=button]')})].filter(__a11y.visible)
    const label = (e) => [__a11y.norm(e.innerText), __a11y.norm(e.getAttribute('aria-label'))]
    const el = all.find((e) => label(e).includes(want)) ?? all.find((e) => label(e).some((t) => t.startsWith(want)))
    if (!el) return null
    const menuBtn = document.querySelector('[data-a11y-menu-opener]')
    menuBtn?.removeAttribute('data-a11y-menu-opener')
    ;(menuBtn ?? el).setAttribute('data-a11y-opener', '')
    el.scrollIntoView({ block: 'center' })
    el.focus()
    return __a11y.describe(el)
  })()`)
  if (!opened) { report(page, theme, { rule: 'dialog-setup', el: d.open ?? d.key, detail: 'the button that opens it was not found (update the dialogs list in a11y.mjs)' }); return }
  await p.key(d.key ?? 'Enter')
  try { await p.until('dialog open', `!!document.querySelector(${q(DIALOG)})`, 4000) } catch {
    report(page, theme, { rule: 'dialog-setup', el: opened, detail: 'Enter on it opened no dialog' }); return
  }
  await p.settle()
  const inside = `(() => { const d = [...document.querySelectorAll(${q(DIALOG)})].at(-1); return !!d && d.contains(document.activeElement) && document.activeElement !== d })()`
  if (!(await p.js(inside))) report(page, theme, { rule: 'dialog-focus', el: opened, detail: 'focus did not move into the dialog' })
  await p.js(`[...document.querySelectorAll(${q(DIALOG)})].at(-1).setAttribute('data-a11y-dialog', '')`)
  await checkStatic(p, page, theme, '[data-a11y-dialog]')
  const n = await p.js(`__a11y.tabbables(document.querySelector('[data-a11y-dialog]')).length`)
  for (const mods of [0, 8]) {
    for (let i = 0; i < n + 2; i++) {
      await p.key('Tab', mods)
      if (!(await p.js(inside))) {
        report(page, theme, { rule: 'dialog-trap', el: opened, detail: `${mods ? 'Shift+Tab' : 'Tab'} left the dialog for ${await p.js('__a11y.describe(document.activeElement)')}` })
        break
      }
    }
  }
  if (d.twoFactor) {
    // Turn two-factor sign-in on: the opener is replaced on the page.
    const secret = await p.js(`__a11y.norm(document.querySelector('dialog[open] code')?.innerText).replace(/ /g, '')`)
    if (/^[A-Z2-7]{16,}$/.test(secret ?? '')) {
      await p.js(`(() => { const i = [...document.querySelectorAll('dialog[open] input')].find(__a11y.visible); i.focus(); i.value = ${q(totp(secret))}; i.dispatchEvent(new Event('input', { bubbles: true })) })()`)
      await p.key('Enter')
      await p.settle()
      await checkStatic(p, page + ' (recovery codes)', theme, '[data-a11y-dialog]')
    } else report(page, theme, { rule: 'dialog-setup', el: opened, detail: 'no key shown' })
  }
  await p.key('Escape')
  try { await p.until('dialog closed', `!document.querySelector(${q(DIALOG)})`, 3000) } catch {
    report(page, theme, { rule: 'dialog-escape', el: opened, detail: 'Escape did not close it' })
    await p.js(`document.querySelectorAll('dialog[open]').forEach((d) => d.close())`)
    // A dialog left open would make the rest of the run fail: start over.
    await p.start()
    return
  }
  await p.settle()
  const back = await p.js(`(() => {
    const e = document.activeElement, opener = document.querySelector('[data-a11y-opener]')
    opener?.removeAttribute('data-a11y-opener')
    if (opener && e === opener) return 'ok'
    if (!e || e === document.body) return 'body'
    if (opener) return 'elsewhere: ' + __a11y.describe(e) + (opener.isConnected ? ' (the opener is still there)' : '')
    return 'ok'
  })()`)
  if (back !== 'ok') report(page, theme, { rule: 'dialog-return', el: opened, detail: `focus after closing: ${back}` })
}

// A "⋯" menu: Enter opens it on the first item, ArrowDown/End move,
// Escape closes it and focus returns to the button.
async function checkMenu(p, m, theme) {
  const page = `${m.page} › menu`
  const el = await p.js(`(() => {
    const b = [...document.querySelectorAll('button[aria-haspopup=menu]')].find((e) => __a11y.visible(e) && (e.getAttribute('aria-label') ?? '').startsWith(${q(m.label)}))
    if (!b) return null
    b.setAttribute('data-a11y-menu', '')
    b.focus()
    return __a11y.describe(b)
  })()`)
  if (!el) { report(page, theme, { rule: 'menu-setup', el: m.label, detail: 'no menu button (update the menus list in a11y.mjs)' }); return }
  await p.key('Enter')
  await sleep(150)
  const items = `[...document.querySelectorAll('[role=menu] [role=menuitem]')]`
  if (await p.js(`document.querySelector('[data-a11y-menu]').getAttribute('aria-expanded') !== 'true'`)) report(page, theme, { rule: 'menu-focus', el, detail: 'aria-expanded is not true while open' })
  if (!(await p.js(`${items}[0] === document.activeElement`))) report(page, theme, { rule: 'menu-focus', el, detail: 'focus is not on the first item' })
  else {
    await checkStatic(p, page, theme, '[role=menu]')
    await p.key('ArrowDown')
    if (!(await p.js(`${items}.indexOf(document.activeElement) === 1 || ${items}.length < 2`))) report(page, theme, { rule: 'menu-arrows', el, detail: 'ArrowDown did not move to the second item' })
    await p.key('End')
    if (!(await p.js(`${items}.filter((e) => !e.hasAttribute('aria-disabled')).at(-1) === document.activeElement`))) report(page, theme, { rule: 'menu-arrows', el, detail: 'End did not move to the last item' })
  }
  await p.key('Escape')
  await sleep(150)
  const back = await p.js(`(() => { const b = document.querySelector('[data-a11y-menu]'); b?.removeAttribute('data-a11y-menu'); return document.querySelector('[role=menu]') ? 'still open' : document.activeElement === b ? 'ok' : __a11y.describe(document.activeElement) })()`)
  if (back !== 'ok') report(page, theme, { rule: 'menu-escape', el, detail: `after Escape: ${back}` })
}

const allThemes = ['light', 'dark', 'hc-light', 'hc-dark']
if (opt.theme && !allThemes.includes(opt.theme)) { console.error(`--theme: one of ${allThemes.join(', ')}`); process.exit(2) }
const themes = (opt.theme ? [opt.theme] : allThemes)
const wanted = (name) => !only.length || only.some((w) => name.includes(w))
const started = Date.now()
let failedToRun = false
try {
  for (const theme of themes) {
    const p = await session(theme, false)
    // The sidebar's pages, then the fixed ones; tabs found on their pages.
    const nav = await p.js(`[...document.querySelectorAll('aside nav a[href^="#/"]')].map((a) => a.getAttribute('href'))`)
    const pages = [...fixed]
    for (const h of nav) {
      const name = h.replace(/^#\//, '').replace(/[/?=&]+/g, '-') || 'overview'
      if (!pages.some((x) => x.route === h)) pages.push({ name, route: h })
    }
    if (opt.list && theme === themes[0]) {
      for (const pg of pages) console.log(pg.name.padEnd(28), pg.route, pg.tabs ? '(+ tabs)' : '')
      console.log('setup'.padEnd(28), '#/setup (?mock&fresh)')
      for (const d of dialogs) console.log(`dialog: ${d.name} on ${d.page}`)
      await p.close()
      break
    }
    const queue = [...pages]
    const seen = new Set() // tabs lead to their pages, those back to the tabs
    while (queue.length) {
      const pg = queue.shift()
      seen.add(pg.route)
      if (!wanted(pg.name) && !pg.tabs) continue
      await p.js(`location.hash = ${q(pg.route)}`)
      await p.settle()
      await p.js('window.scrollTo(0, 0)')
      if (pg.tabs) {
        const tabs = await p.js(`[...document.querySelectorAll('main [role=tablist] a[role=tab]')].map((a) => a.getAttribute('href'))`)
        for (const h of tabs) if (!seen.has(h) && !queue.some((x) => x.route === h)) queue.unshift({ name: `${pg.base ?? pg.name}-${h.split('/').pop()}`, base: pg.base ?? pg.name, route: h, tabs: true })
        if (!wanted(pg.name)) continue
      }
      pagesChecked++
      await checkStatic(p, pg.name, theme)
      if (theme === 'light' && !opt['no-keyboard']) {
        await checkKeyboard(p, pg.name, theme)
        for (const m of menus.filter((m) => m.page === pg.name || (m.page === 'environment' && pg.name === 'p-shop-production'))) {
          await p.js(`location.hash = ${q(pg.route)}`)
          await p.settle()
          await checkMenu(p, m, theme)
        }
        for (const d of dialogs.filter((d) => d.page === pg.name)) {
          await p.js(`location.hash = ${q(pg.route)}`)
          await p.settle()
          await checkDialog(p, d, theme)
        }
      }
      if (p.errors.length) { report(pg.name, theme, { rule: 'error', el: 'page', detail: p.errors.join('; ').slice(0, 200) }); p.errors.length = 0 }
      process.stdout.write('.')
    }
    // Narrow (390 px): the off-canvas menu is out of the tab order until
    // opened; opening moves focus in, Escape closes it and returns focus.
    if (theme === 'light' && !opt['no-keyboard'] && wanted('narrow')) {
      await p.s('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: false })
      for (const pg of fixed.filter((x) => ['overview', 'app', 'app-form'].includes(x.name))) {
        await p.js(`location.hash = ${q(pg.route)}`)
        await p.settle()
        pagesChecked++
        await checkKeyboard(p, `narrow ${pg.name}`, theme)
      }
      const page = 'narrow menu'
      await p.js(`document.querySelector('[aria-label="Open menu"]').focus()`)
      await p.key('Enter')
      await sleep(300)
      if (!(await p.js(`!!document.activeElement?.closest('aside')`))) report(page, theme, { rule: 'dialog-focus', el: 'button (Open menu)', detail: 'focus did not move into the menu' })
      await p.key('Escape')
      await sleep(300)
      if (await p.js(`document.activeElement?.getAttribute('aria-label') !== 'Open menu'`)) report(page, theme, { rule: 'dialog-return', el: 'button (Open menu)', detail: `focus after Escape: ${await p.js('__a11y.describe(document.activeElement)')}` })
      await p.s('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
    }
    await p.close()
    if (opt.list) break
    if (wanted('setup')) {
      const f = await session(theme, true)
      pagesChecked++
      await checkStatic(f, 'setup', theme)
      if (theme === 'light' && !opt['no-keyboard']) await checkKeyboard(f, 'setup', theme)
      await f.close()
    }
  }
} catch (e) {
  failedToRun = true
  console.error(`\n${e.stack}`)
} finally {
  ws.close(); server.close()
  if (proc.exitCode === null) { proc.kill(); await new Promise((r) => proc.once('exit', r)) }
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
}
if (opt.list) process.exit(0)
process.stdout.write('\n')

// ---- the report: one line per distinct violation, with its pages ----
const used = new Set()
const allowed = (v) => {
  const i = allow.findIndex((a) => a.rule === v.rule && (!a.page || v.page.includes(a.page)) && (!a.match || v.el.includes(a.match) || (v.detail ?? '').includes(a.match)))
  if (i >= 0) used.add(i)
  return i >= 0
}
const groups = new Map()
let skipped = 0
for (const v of violations) {
  if (allowed(v)) { skipped++; continue }
  const k = `${v.rule}\u0000${v.el}\u0000${v.rule === 'contrast' ? v.detail : v.detail}`
  const g = groups.get(k) ?? { ...v, where: new Set() }
  g.where.add(`${v.page}${themes.length > 1 ? ` (${v.theme})` : ''}`)
  groups.set(k, g)
}
const byRule = new Map()
for (const g of groups.values()) byRule.set(g.rule, [...(byRule.get(g.rule) ?? []), g])
for (const [rule, list] of [...byRule].sort()) {
  console.log(`\n${rule}: ${list.length}`)
  for (const g of list) {
    const where = [...g.where]
    console.log(`  ${g.el}${g.detail ? `: ${g.detail}` : ''}\n      on ${where.slice(0, opt.all ? Infinity : 3).join(', ')}${where.length > 3 && !opt.all ? ` and ${where.length - 3} more` : ''}`)
  }
}
const stale = only.length || opt.theme || opt['no-keyboard'] ? [] : allow.filter((_, i) => !used.has(i))
for (const a of stale) console.log(`stale allow-list entry (matches nothing): ${JSON.stringify(a)}`)
const secs = ((Date.now() - started) / 1000).toFixed(0)
console.log(`\n${pagesChecked} page checks in ${secs} s: ${groups.size} violations${skipped ? `, ${skipped} allowed by a11y-allow.json` : ''}`)
process.exit(failedToRun || groups.size || stale.length ? 1 : 0)
