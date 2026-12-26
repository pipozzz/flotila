// Deploy markers on the time charts (GET /api/{apps,dbs}/{id}/markers):
// what changed an app or a database inside a chart's window. One switch
// for every chart, remembered in localStorage; the markers of one window
// are fetched once and shared by the charts that show it.
import { api } from './api.js'

const KEY = 'flotila.chartMarkers'

function stored() {
  try { return localStorage.getItem(KEY) !== 'off' } catch { return true }
}

export const markerPrefs = $state({ on: stored() })

export function setMarkersOn(on) {
  markerPrefs.on = on
  try { localStorage.setItem(KEY, on ? 'on' : 'off') } catch { /* private mode */ }
}

// kind → label and colour (tone: a CSS variable). Grey for what changes
// the instances but not the code, accent for new code or settings,
// warning for going back, red for failures.
export const markerKinds = {
  deploy: { label: 'Deploy', color: 'var(--accent)' },
  rollback: { label: 'Rollback', color: 'var(--warn)' },
  failed: { label: 'Deploy failed', color: 'var(--bad)' },
  restart: { label: 'Restart', color: 'var(--muted)' },
  scale: { label: 'Scale', color: 'var(--muted)' },
  pause: { label: 'Paused', color: 'var(--muted)' },
  resume: { label: 'Resumed', color: 'var(--muted)' },
  sleep: { label: 'Slept', color: 'var(--muted)' },
  wake: { label: 'Woke', color: 'var(--muted)' },
  change: { label: 'Changed', color: 'var(--accent)' },
  update: { label: 'Minor update', color: 'var(--accent)' },
  refresh: { label: 'Refreshed', color: 'var(--accent)' },
  restore: { label: 'Restored', color: 'var(--warn)' },
  failover: { label: 'Failover', color: 'var(--warn)' },
  import: { label: 'Imported', color: 'var(--warn)' },
  anomaly: { label: 'Backup anomaly', color: 'var(--bad)' },
  backup_failed: { label: 'Backup failed', color: 'var(--bad)' },
}
export const markerStyle = (kind) => markerKinds[kind] ?? { label: kind, color: 'var(--muted)' }

// One answer per window for 30 s (the charts of a page ask together).
const cache = new Map()
function fetchMarkers(kind, id, start, end) {
  const from = Math.floor(start / 60) * 60, to = Math.ceil(end / 60) * 60
  const key = `${kind}/${id}/${from}/${to}`
  const hit = cache.get(key)
  if (hit && Date.now() - hit.at < 30000) return hit.p
  const p = api.chartMarkers(kind, id, from, to).then((r) => (r.markers ?? []).map((m) => ({ ...m, t: Date.parse(m.time) / 1000 })))
  p.catch(() => cache.delete(key))
  cache.set(key, { at: Date.now(), p })
  for (const [k, v] of cache) if (Date.now() - v.at > 120000) cache.delete(k)
  return p
}

// chartMarkers(() => ({ kind, id, start, end }) | null) keeps .list the
// markers of that window (unix seconds in .t) while the switch is on.
// Call it while a component initialises.
export function chartMarkers(params) {
  const st = $state({ list: [], error: '' })
  $effect(() => {
    const p = params()
    if (!markerPrefs.on || !p?.id || !(p.end > p.start)) { st.list = []; return }
    let alive = true
    fetchMarkers(p.kind, p.id, p.start, p.end)
      .then((l) => { if (alive) { st.list = l; st.error = '' } })
      .catch((e) => { if (alive) { st.list = []; st.error = e.message } })
    return () => { alive = false }
  })
  return { get list() { return st.list }, get error() { return st.error } }
}

// shortImage: the tag (or digest) of an image reference.
export function shortImage(img = '') {
  const at = img.indexOf('@')
  if (at >= 0) return img.slice(at + 1, at + 20)
  const i = img.lastIndexOf(':')
  return i > img.lastIndexOf('/') ? img.slice(i + 1) : img.split('/').pop()
}
