// Pinned and recently opened items. Pins are kept per user on the server
// (GET/PUT /api/me/prefs, flotila/user-prefs/<user>), so they follow the
// user across browsers; recents stay in this browser's localStorage (they
// change on every page, not worth a write each). The sidebar's Pinned and
// Recent sections and the command palette read both from here.
import { api } from './api.js'
import { href } from './router.svelte.js'
import { toast } from './toast.svelte.js'

export const pins = $state({ items: [], version: 0, available: false, loaded: false, max: 50 })

let loadedFor = ''
export async function loadPins(user) {
  if (user && user === loadedFor && pins.loaded) return
  loadedFor = user ?? ''
  try {
    const r = await api.prefs()
    pins.items = r.pins ?? []
    pins.version = r.version ?? 0
    pins.available = r.available !== false
    pins.max = r.limits?.pins ?? 50
  } catch {
    pins.available = false
  } finally {
    pins.loaded = true
  }
}

export const isPinned = (type, id) => pins.items.some((p) => p.type === type && p.id === id)

// Pin or unpin one item: the new list is sent with the version read; when
// someone (another tab) changed it meanwhile, read again and retry once.
export async function togglePin(item) {
  const { type, id, title } = item
  const on = !isPinned(type, id)
  for (let attempt = 0; attempt < 2; attempt++) {
    const base = pins.items.filter((p) => !(p.type === type && p.id === id))
    const next = on ? [...base, { type, id, title: title ?? '' }] : base
    if (on && next.length > pins.max) { toast(`At most ${pins.max} pins: unpin something first`, 'bad'); return false }
    try {
      const r = await api.putPrefs({ version: pins.version, pins: next.map(({ type, id, title }) => ({ type, id, title })) })
      pins.items = r.pins ?? []
      pins.version = r.version ?? 0
      toast(on ? `Pinned ${title || id}` : `Unpinned ${title || id}`)
      return true
    } catch (e) {
      if (e.status === 409 && attempt === 0) { loadedFor = ''; await loadPins(); continue }
      toast(e.message, 'bad')
      return false
    }
  }
  return false
}

// Recently opened items, newest first: { type, id, title, subtitle, url }.
const RECENT = 'flotila-recent'
export const RECENT_MAX = 8
const readRecent = () => {
  try {
    const v = JSON.parse(localStorage.getItem(RECENT) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => x && typeof x.type === 'string' && typeof x.id === 'string' && typeof x.url === 'string' && x.url.startsWith('#/')).slice(0, RECENT_MAX) : []
  } catch { return [] }
}
export const recents = $state({ items: readRecent() })
export function reloadRecent() { recents.items = readRecent() }
export function remember(r) {
  const { type, id, title, subtitle, url } = r
  if (!type || !id || !url) return
  if (recents.items[0]?.type === type && recents.items[0]?.id === id && recents.items[0]?.title === title) return
  recents.items = [{ type, id, title, subtitle, url }, ...recents.items.filter((x) => !(x.type === type && x.id === id))].slice(0, RECENT_MAX)
  try { localStorage.setItem(RECENT, JSON.stringify(recents.items)) } catch {}
}
export function forgetRecent() {
  recents.items = []
  try { localStorage.removeItem(RECENT) } catch {}
}

// The page a pinned item opens, its label and icon.
const icons = { app: 'box', database: 'db', project: 'grid', environment: 'layers', dashboard: 'chart', log_search: 'logs' }
export const pinIcon = (type) => icons[type] ?? 'pin'
export function pinUrl(p, envOf) {
  const [a, b] = p.id.split('/')
  switch (p.type) {
    case 'app': return href.app(p.id)
    case 'database': return href.db(p.id)
    case 'project': return href.env(p.id, envOf?.(p.id) ?? 'prod')
    case 'environment': return href.env(a, b)
    case 'dashboard': return href.dashboards(a, b)
    case 'log_search': return href.logs({ saved: p.id })
  }
  return href.overview()
}
// label: [title, subtitle]. Apps and databases read <name> and
// <project>/<environment> from their ID.
export function pinLabel(p) {
  const parts = p.id.split('--')
  switch (p.type) {
    case 'app': case 'database':
      return parts.length === 3 ? [p.title || parts[2], `${parts[0]}/${parts[1]}`] : [p.title || p.id, p.project ?? '']
    case 'environment': { const [a, b] = p.id.split('/'); return [p.title || b, a] }
    case 'dashboard': return [p.title || p.id.split('/')[1], p.id.split('/')[0]]
    case 'log_search': return [p.title || 'Saved search', p.project ? `shared · ${p.project}` : 'logs']
  }
  return [p.title || p.id, '']
}
