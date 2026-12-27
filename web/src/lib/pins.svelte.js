// Pinned and recently opened items. Pins are kept per user on the server
// (GET/PUT /api/me/prefs, flotila/user-prefs/<user>), so they follow the
// user across browsers; recents stay in this browser's localStorage (they
// change on every page, not worth a write each). The sidebar's Pinned and
// Recent sections and the command palette read both from here.
import { api } from './api.js'
import { href } from './router.svelte.js'
import { toast } from './toast.svelte.js'
import { adoptAppearance, onAppearanceChange } from './theme.svelte.js'
import { adoptDesktop } from './desktopnotify.svelte.js'

// views: saved views of the app lists (#752, lib/listviews.js), in the
// same record; without a user account (the install token) in localStorage.
export const pins = $state({ items: [], views: [], version: 0, available: false, loaded: false, max: 50, maxViews: 20 })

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
    pins.maxViews = r.limits?.views ?? 20
    pins.views = pins.available ? (r.views ?? []) : localViews()
    if (pins.available) adoptAppearance(r.appearance)
    adoptDesktop(pins.available ? r.desktop : null)
  } catch {
    pins.available = false
    pins.views = localViews()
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
      pins.views = r.views ?? pins.views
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

// saveViews stores the whole list of saved views (version-checked like
// the pins: a 409 reads again and retries once with the same change, made
// by change(current views) → next views). Returns true when stored.
const LOCAL_VIEWS = 'flotila-list-views'
function localViews() {
  try {
    const v = JSON.parse(localStorage.getItem(LOCAL_VIEWS) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => x && typeof x.id === 'string' && typeof x.name === 'string').slice(0, 20) : []
  } catch { return [] }
}
export async function saveViews(change) {
  if (!pins.available) {
    const next = change(pins.views)
    if (next.length > pins.maxViews) { toast(`At most ${pins.maxViews} saved views`, 'bad'); return false }
    pins.views = next
    try { localStorage.setItem(LOCAL_VIEWS, JSON.stringify(next)) } catch {}
    return true
  }
  for (let attempt = 0; attempt < 2; attempt++) {
    const next = change(pins.views)
    if (next.length > pins.maxViews) { toast(`At most ${pins.maxViews} saved views: delete one first`, 'bad'); return false }
    try {
      const r = await api.putPrefs({ version: pins.version, views: next })
      pins.items = r.pins ?? []
      pins.views = r.views ?? []
      pins.version = r.version ?? 0
      return true
    } catch (e) {
      if (e.status === 409 && attempt === 0) { loadedFor = ''; await loadPins(); continue }
      toast(e.message, 'bad')
      return false
    }
  }
  return false
}

// The appearance (#758) in the same record, written without a version
// (the server retries a concurrent write); only for a user account, the
// install token keeps it in this browser.
onAppearanceChange(async (a) => {
  if (!pins.available) return
  try {
    const r = await api.putPrefs({ appearance: a })
    pins.version = r.version ?? pins.version
  } catch (e) { toast(`Appearance not saved: ${e.message}`, 'bad') }
})

// Recently opened items, newest first: { type, id, title, subtitle, url }.
const RECENT = 'flotila-recent'
export const RECENT_MAX = 8
const readRecent = () => {
  try {
    const v = JSON.parse(localStorage.getItem(RECENT) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => x && typeof x.type === 'string' && typeof x.id === 'string' && typeof x.url === 'string' && x.url.startsWith('#/')).slice(0, RECENT_MAX)
      .map((x) => (x.type === 'database' ? { ...x, type: 'addon' } : x)) : [] // kept before the rename (#902)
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
const icons = { app: 'box', addon: 'db', project: 'grid', environment: 'layers', dashboard: 'chart', log_search: 'logs' }
export const pinIcon = (type) => icons[type] ?? 'pin'
export function pinUrl(p, envOf) {
  const [a, b] = p.id.split('/')
  switch (p.type) {
    case 'app': return href.app(p.id)
    case 'addon': return href.db(p.id)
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
    case 'app': case 'addon':
      return parts.length === 3 ? [p.title || parts[2], `${parts[0]}/${parts[1]}`] : [p.title || p.id, p.project ?? '']
    case 'environment': { const [a, b] = p.id.split('/'); return [p.title || b, a] }
    case 'dashboard': return [p.title || p.id.split('/')[1], p.id.split('/')[0]]
    case 'log_search': return [p.title || 'Saved search', p.project ? `shared · ${p.project}` : 'logs']
  }
  return [p.title || p.id, '']
}
