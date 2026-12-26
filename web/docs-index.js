// The docs index for the UI (#798), built at UI build time from
// docs/guide and docs/reference: per page its path, title, first sentence
// and headings with their anchors. vite.config.js serves it as the virtual
// module `virtual:docs-index` (a chunk the command palette loads when it
// first opens) and checks every place of web/src/lib/help.js against it,
// so a renamed docs heading fails the UI build. Without docs/ (a build of
// web/ alone) the index is empty and nothing is checked.
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'

// Heading anchors the way VitePress makes them (@mdit-vue/shared slugify).
const rControl = /[\u0000-\u001f]/g
const rSpecial = /[\s~`!@#$%^&*()\-_+=[\]{}|\\;:"'“”‘’<>,.?/]+/g
const rCombining = /[̀-ͯ]/g
export function slugify(str) {
  return str
    .normalize('NFKD')
    .replace(rCombining, '')
    .replace(rControl, '')
    .replace(rSpecial, '-')
    .replace(/-{2,}/g, '-')
    .replace(/^-+|-+$/g, '')
    .replace(/^(\d)/, '_$1')
    .toLowerCase()
}

// Heading text as VitePress shows it: inline Markdown dropped.
// Code spans are kept aside while emphasis is dropped (client_auth_mode
// keeps its underscores), entities decoded.
function plain(s) {
  const code = []
  return s
    .replace(/`([^`]*)`/g, (_, c) => `\u0000${code.push(c) - 1}\u0000`)
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/[*_]{1,2}([^*_]+)[*_]{1,2}/g, '$1')
    .replace(/<[^>]+>/g, '')
    .replace(/\u0000(\d+)\u0000/g, (_, i) => code[i])
    .replace(/&(lt|gt|quot|#39|amp);/g, (_, e) => ({ lt: '<', gt: '>', quot: '"', '#39': "'", amp: '&' })[e])
    .trim()
}

// One page: its title (the h1), headings h2/h3 with anchors (a custom
// `{#id}` wins; repeated slugs get -1, -2 like markdown-it-anchor) and
// the first sentence of the first paragraph.
export function parsePage(md) {
  const lines = md.replace(/^---\n[\s\S]*?\n---\n/, '').split('\n')
  let title = '', first = '', fence = false, para = []
  const heads = [], seen = new Map()
  const anchor = (text) => {
    const m = text.match(/\s*\{#([^}]+)\}\s*$/)
    if (m) return [plain(text.slice(0, m.index)), m[1]]
    const t = plain(text)
    let s = slugify(t)
    const n = seen.get(s) ?? 0
    seen.set(s, n + 1)
    if (n) s = `${s}-${n}`
    return [t, s]
  }
  for (const line of lines) {
    if (/^\s*(```|~~~)/.test(line)) { fence = !fence; continue }
    if (fence) continue
    const h = line.match(/^(#{1,6})\s+(.*)$/)
    if (h) {
      if (para.length && !first) first = para.join(' ')
      para = []
      const [text, id] = anchor(h[2])
      if (h[1].length === 1) { if (!title) title = text }
      else heads.push({ level: h[1].length, text, id })
      continue
    }
    if (first) continue
    if (!line.trim()) { if (para.length) { first = para.join(' '); para = [] } continue }
    if (title && !/^\s*([|<:>!-]|\d+\.)/.test(line)) para.push(line.trim())
  }
  if (!first && para.length) first = para.join(' ')
  return { title, heads, first: sentence(plain(first)) }
}

function sentence(s) {
  const m = s.match(/^.*?[.!?](?=\s|$)/)
  const out = (m ? m[0] : s).replace(/\s+/g, ' ')
  return out.length > 200 ? out.slice(0, 197) + '…' : out
}

// The index: [{ p: 'guide/placement', t, s, h: [[id, text], …] }] with h2
// and h3 only (deeper ones are details), sorted by path.
export function buildIndex(docsDir) {
  const out = []
  for (const dir of ['guide', 'reference']) {
    const d = join(docsDir, dir)
    if (!existsSync(d)) continue
    for (const f of readdirSync(d).filter((f) => f.endsWith('.md')).sort()) {
      const page = parsePage(readPage(join(d, f)))
      const name = f.slice(0, -3)
      out.push({ p: `${dir}/${name}`, t: page.title || name[0].toUpperCase() + name.slice(1).replaceAll('-', ' '), s: page.first, h: page.heads.filter((x) => x.level <= 3).map((x) => [x.id, x.text]) })
    }
  }
  return out
}

// A page's Markdown with VitePress's `<!--@include: path-->` inlined
// (reference/design.md is DESIGN.md).
function readPage(file) {
  return readFileSync(file, 'utf8').replace(/<!--\s*@include:\s*([^\s]+?)\s*-->/g, (all, inc) => {
    const f = resolve(dirname(file), inc)
    return existsSync(f) ? readFileSync(f, 'utf8') : all
  })
}

// Every anchor of every page (all levels), for checking help.js.
export function anchors(docsDir) {
  const out = new Map()
  for (const dir of ['guide', 'reference']) {
    const d = join(docsDir, dir)
    if (!existsSync(d)) continue
    for (const f of readdirSync(d).filter((f) => f.endsWith('.md')))
      out.set(`${dir}/${f.slice(0, -3)}`, new Set(parsePage(readPage(join(d, f))).heads.map((x) => x.id)))
  }
  return out
}

// Problems of a help table ({ key: { topic, doc: 'guide/page#anchor' } })
// against the docs: unknown pages and anchors.
export function checkHelp(table, docsDir) {
  const all = anchors(docsDir)
  const bad = []
  for (const [key, { topic, doc }] of Object.entries(table)) {
    if (!topic) bad.push(`${key}: no topic`)
    const [page, hash] = String(doc).split('#')
    const heads = all.get(page)
    if (!heads) bad.push(`${key}: no docs page ${page}`)
    else if (hash && !heads.has(hash)) bad.push(`${key}: no heading #${hash} in docs/${page}.md`)
  }
  return bad
}

// Keys the Svelte files name literally (<HelpLink key="…"> and a
// FormGroup's help="…") that the table lacks: a typo would draw no link.
// The two keys made from data are checked too: svc.<group> of the app
// form's svcGroups and import.<source> of the import page's SOURCES.
export function unknownKeys(table, srcDir) {
  const bad = []
  const derived = [
    ['routes/AppForm.svelte', /const svcGroups = \[([\s\S]*?)\n {2}\]/, /\{ key: '([\w-]+)'/g, 'svc.'],
    ['routes/ImportCompose.svelte', /const SOURCES = \[([\s\S]*?)\n {2}\]/, /\{ id: '([\w-]+)'/g, 'import.'],
  ]
  for (const [file, block, item, prefix] of derived) {
    const f = join(srcDir, file)
    if (!existsSync(f)) continue
    const b = readFileSync(f, 'utf8').match(block)
    if (!b) { bad.push(`${file}: list of help keys not found`); continue }
    for (const m of b[1].matchAll(item)) if (!table[prefix + m[1]]) bad.push(`${file}: unknown help key ${prefix + m[1]}`)
  }
  const walk = (d) => {
    for (const e of readdirSync(d, { withFileTypes: true })) {
      const f = join(d, e.name)
      if (e.isDirectory()) walk(f)
      else if (e.name.endsWith('.svelte'))
        for (const m of readFileSync(f, 'utf8').matchAll(/<(?:HelpLink|FormGroup)\b[^>]*?\b(?:key|help)="([^"{}]+)"/g))
          if (!table[m[1]]) bad.push(`${f.slice(srcDir.length + 1)}: unknown help key ${m[1]}`)
    }
  }
  walk(srcDir)
  return bad
}
