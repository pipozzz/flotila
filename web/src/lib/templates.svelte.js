// App templates: the list (cached for this tab), their YAML source and the
// note shown on the new app after a deploy.
import { api } from './api.js'
import { toYAML } from './yaml.js'
import { dbKind } from './format.js'

export const tpl = $state({ list: null, error: null })
export async function loadTemplates(force = false) {
  if (tpl.list && !force) return tpl.list
  try { tpl.list = await api.templates(); tpl.error = null } catch (e) { tpl.error = e }
  return tpl.list
}

// What the badge on a card says: built-in, custom or the registry's name.
export const sourceLabel = (t) => (t.source === 'builtin' || (!t.source && t.builtin) ? 'built-in' : !t.source || t.source === 'custom' ? 'custom' : t.source)
// The ID to deploy by ("name" or "registry:name"); older servers had only names.
export const refOf = (t) => t.ref || t.name
// Templates offered for use: a built-in one a registry replaces is hidden.
export const usable = (list) => (list ?? []).filter((t) => !t.shadowed_by)

// The templates every word of q is found in (title, name, description, image,
// add-ons), those whose title or name starts with q first.
const plain = (s) => (s ?? '').normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()
export function searchTemplates(list, q) {
  q = plain(q).trim()
  if (!q) return list
  const words = q.split(/\s+/)
  const starts = (t) => plain(t.title).startsWith(q) || plain(t.name).startsWith(q)
  return list.filter((t) => {
    const text = plain([t.title, t.name, t.description, ...Object.values(t.apps ?? {}).map((a) => a.image),
      ...Object.values(t.addons ?? {}).flatMap((d) => [d.kind, dbKind[d.kind]?.label])].join(' '))
    return words.every((w) => text.includes(w))
  }).sort((a, b) => starts(b) - starts(a))
}

// Stars of the templates' projects: 950, 4.7k, 216k.
export const stars = (n) => (n < 1000 ? String(n) : n < 99950 ? (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k' : Math.round(n / 1000) + 'k')
// Where a repository lives: GitHub, or the host's name.
export function repoHost(u) {
  try { const h = new URL(u).hostname; return { 'github.com': 'GitHub', 'gitlab.com': 'GitLab', 'codeberg.org': 'Codeberg' }[h] ?? h } catch { return 'Repository' }
}
// By stars the known ones come first; the rest keep the server's order.
export const byStars = (list) => list.toSorted((a, b) => (b.upstream?.stars ?? 0) - (a.upstream?.stars ?? 0))
export const byTitle = (list) => list.toSorted((a, b) => a.title.localeCompare(b.title, 'en', { sensitivity: 'base' }))

// GET returns the parsed template, not its source: rebuild YAML in the
// order a person would write it.
export function templateYAML(t) {
  const o = {}
  for (const k of ['name', 'title', 'version', 'description', 'notes', 'params', 'addons', 'apps']) {
    if (t[k] !== undefined && t[k] !== '' && !(Array.isArray(t[k]) && !t[k].length)) o[k] = t[k]
  }
  return toYAML(o)
}

export const exampleTemplate = `name: whoami
title: Whoami
description: Test service
notes: "Open https://\${domain} to see the request echoed."
params:
  - {name: domain, title: Domain, required: true}
  - {name: version, default: v1.11}
  - {name: token, secret: true}   # generated when empty, never shown
apps:
  "\${name}":
    image: "traefik/whoami:\${version}"
    env: {TOKEN: "\${token}"}
    services: [{name: web, port: 80, domains: ["\${domain}"]}]
`

// Top-level "name:" of a YAML or JSON source, for the PUT URL.
export function sourceName(src) {
  try { const j = JSON.parse(src); if (typeof j?.name === 'string') return j.name } catch {}
  return src.match(/^name:\s*["']?([^"'\s#]+)/m)?.[1] ?? ''
}

// The deploy's notes travel to the app page (one read).
const NOTE = 'flotila-template-note'
export function setNote(appId, notes) { try { notes && sessionStorage.setItem(NOTE, JSON.stringify({ appId, notes })) } catch {} }
export function takeNote(appId) {
  try {
    const n = JSON.parse(sessionStorage.getItem(NOTE) ?? 'null')
    if (n?.appId !== appId) return ''
    sessionStorage.removeItem(NOTE)
    return n.notes
  } catch { return '' }
}

// Text → [{text}|{url}] so notes can link their URLs.
export const linkify = (s) => (s ?? '').split(/(https?:\/\/[^\s"'<>]+[^\s"'<>.,;:!?)])/).map((x, i) => (i % 2 ? { url: x } : { text: x }))

// Brand hues (oklch) of the built-in templates, so a monogram reads as the
// product (Grafana orange, Nextcloud blue); other names hash to a hue.
const brandHue = {
  ghost: 265, wordpress: 240, n8n: 15, plausible: 280, umami: 300, 'uptime-kuma': 150,
  metabase: 250, gitea: 140, listmonk: 230, outline: 275, directus: 295,
  grafana: 55, vaultwarden: 255, nextcloud: 235, mattermost: 262, pocketbase: 200, forgejo: 45,
  paperless: 145, nocodb: 268, baserow: 250, docmost: 205, immich: 330, 'actual-budget': 300,
  hello: 185, // flotila's own demo: the UI's sea-glass accent
}

// Monogram colour per template name.
export function tint(name) {
  if (brandHue[name] != null) return `oklch(0.62 0.14 ${brandHue[name]})`
  let h = 0
  for (const c of name) h = (h * 31 + c.charCodeAt(0)) % 360
  return `oklch(0.62 0.14 ${h})`
}
