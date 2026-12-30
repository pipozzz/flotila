// List views of the app lists (#752): which columns show, the sort, the
// grouping, the scope (this environment or every environment of the
// project) and a filter, carried in the address
// (#/p/<p>/<e>?view=list&cols=…&sort=-cpu&group=label:tier&scope=project&q=…)
// and saved per user in GET/PUT /api/me/prefs "views". The server checks a
// saved view against the same column keys (listViewColumns in
// internal/server/userprefs.go).
import { appHealth, dbHealth, dbKind } from './format.js'

// key, header, sortable, what it needs beyond the app list: usage (GET
// /api/usage) or costs (GET /api/projects/{p}/costs), read only while
// such a column shows.
export const COLUMNS = [
  { key: 'type', label: 'Type' },
  { key: 'status', label: 'Status' },
  { key: 'instances', label: 'Instances' },
  { key: 'domains', label: 'Domains / node' },
  { key: 'labels', label: 'Labels' },
  { key: 'image', label: 'Image / commit' },
  { key: 'cpu', label: 'CPU', needs: 'usage', title: 'CPU used now / reserved (MHz)' },
  { key: 'memory', label: 'Memory', needs: 'usage', title: 'Memory used now / reserved' },
  { key: 'cost', label: 'Cost / month', needs: 'costs', title: 'Estimated monthly cost of what it reserves' },
  { key: 'deployed', label: 'Last deploy' },
  { key: 'environment', label: 'Environment' },
]
export const COLUMN_KEYS = COLUMNS.map((c) => c.key)
export const DEFAULT_COLUMNS = ['type', 'status', 'instances', 'domains']
const LABEL_KEY = /^[a-z0-9][a-z0-9._/-]{0,62}$/

export const blankView = () => ({ columns: [...DEFAULT_COLUMNS], sort: '', desc: false, group: '', scope: '', filter: '' })

// fromQuery: a view from the address's query (an object of strings).
// Unknown values fall back to the defaults.
export function fromQuery(q = {}) {
  const v = blankView()
  if (typeof q.cols === 'string') v.columns = [...new Set(q.cols.split(',').filter((c) => COLUMN_KEYS.includes(c)))]
  if (typeof q.sort === 'string') {
    const desc = q.sort.startsWith('-'), k = q.sort.replace(/^-/, '')
    if (k === 'name' || COLUMN_KEYS.includes(k)) { v.sort = k === 'name' ? '' : k; v.desc = desc }
  }
  if (validGroup(q.group)) v.group = q.group
  if (q.scope === 'project') v.scope = 'project'
  if (typeof q.q === 'string') v.filter = q.q.slice(0, 100)
  return v
}

export const validGroup = (g) => g === 'status' || g === 'environment' || (typeof g === 'string' && g.startsWith('label:') && LABEL_KEY.test(g.slice(6)))

// toQuery: the query parameters of a view, defaults left out. saved: the
// saved view's ID it was opened from.
export function toQuery(v, saved = '') {
  const q = {}
  if (v.columns.join(',') !== DEFAULT_COLUMNS.join(',')) q.cols = v.columns.join(',')
  if (v.sort || v.desc) q.sort = (v.desc ? '-' : '') + (v.sort || 'name')
  if (v.group) q.group = v.group
  if (v.scope) q.scope = v.scope
  if (v.filter) q.q = v.filter
  if (saved) q.saved = saved
  return q
}

export const sameView = (a, b) => JSON.stringify(toQuery(a)) === JSON.stringify(toQuery(b))

// A view as saved: { id, name, columns, sort, desc, group, scope, filter }.
export function toSaved(v, id, name) {
  return { id, name, columns: [...v.columns], sort: v.sort, desc: v.desc, group: v.group, scope: v.scope, filter: v.filter }
}
export function fromSaved(s) {
  return fromQuery(toQuery({ ...blankView(), ...s, columns: s.columns ?? [] }))
}
// viewId: a short slug of a name, unique among taken.
export function viewId(name, taken = []) {
  const base = name.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32) || 'view'
  let id = base, n = 2
  while (taken.includes(id)) id = `${base}-${n++}`
  return id
}

// A row of the list: an app or a database with what the columns show.
// usage: rows of GET /api/usage; costs: items of the costs report.
export function rowsOf(apps, dbs, usage, costs) {
  const use = {}
  for (const u of usage ?? []) {
    const r = (use[u.id] ??= { cpu: null, cpuRes: 0, mem: null, memRes: 0 })
    if (u.cpu != null) r.cpu = (r.cpu ?? 0) + u.cpu
    if (u.memory_mb != null) r.mem = (r.mem ?? 0) + u.memory_mb
    r.cpuRes += u.cpu_reserved ?? 0
    r.memRes += u.memory_reserved_mb ?? 0
  }
  const cost = Object.fromEntries((costs ?? []).map((c) => [c.id, c.cost?.total ?? null]))
  const out = []
  for (const a of apps) {
    const h = appHealth(a)
    out.push({
      kind: 'app', id: a.id, name: a.name, app: a, health: h, environment: a.environment, project: a.project,
      type: `app · ${a.services.length} ${a.services.length === 1 ? 'service' : 'services'}`,
      running: a.services.reduce((n, s) => n + s.running, 0), count: a.services.reduce((n, s) => n + s.count, 0),
      domains: a.domains ?? [], labels: a.labels ?? {}, image: a.image || (a.builds ? 'awaiting build' : ''),
      use: use[a.id], cost: a.id in cost ? cost[a.id] : undefined, deployed: a.deployed_at ?? '',
    })
  }
  for (const d of dbs) {
    out.push({
      kind: 'db', id: d.id, name: d.name, db: d, health: dbHealth(d), environment: d.environment, project: d.project,
      type: `${dbKind[d.kind]?.label ?? d.kind} ${d.version ?? ''}`.trim(), running: d.running, count: 1 + (d.replicas ?? 0),
      domains: d.node ? [d.node] : [], labels: {}, image: '', use: use[d.id], cost: d.id in cost ? cost[d.id] : undefined, deployed: '',
    })
  }
  return out
}

// filterRows: rows whose name, domains, image, environment, type or a label
// (key=value) contains every word of text.
export function filterRows(rows, text) {
  const words = (text ?? '').toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.length) return rows
  return rows.filter((r) => {
    const hay = [r.name, r.environment, r.type, r.image, r.health, ...r.domains, ...Object.entries(r.labels).map(([k, v]) => `${k}=${v}`)].join(' ').toLowerCase()
    return words.every((w) => hay.includes(w))
  })
}

// The worst first when sorted by status.
const healthRank = { down: 0, degraded: 1, deploying: 2, updating: 2, building: 3, restoring: 4, healthy: 5, asleep: 6, paused: 7, stopped: 8 }
function sortValue(r, key) {
  switch (key) {
    case 'type': return r.type
    case 'status': return healthRank[r.health] ?? 9
    case 'instances': return r.count
    case 'domains': return r.domains[0] ?? null
    case 'labels': return Object.entries(r.labels).map(([k, v]) => `${k}=${v}`).sort().join(',') || null
    case 'image': return r.image || null
    case 'cpu': return r.use?.cpu ?? null
    case 'memory': return r.use?.mem ?? null
    case 'cost': return r.cost ?? null
    case 'deployed': return r.deployed || null
    case 'environment': return r.environment
  }
  return r.name
}
// sortRows: apps before databases, by the key (empty values last either
// way), then by name.
export function sortRows(rows, key, desc) {
  const byName = (a, b) => a.name.localeCompare(b.name) || a.environment.localeCompare(b.environment)
  return [...rows].sort((a, b) => {
    if (a.kind !== b.kind) return a.kind === 'app' ? -1 : 1
    if (!key) return desc ? byName(b, a) : byName(a, b)
    const x = sortValue(a, key), y = sortValue(b, key)
    if (x == null || y == null) return x == null && y == null ? byName(a, b) : x == null ? 1 : -1
    const c = typeof x === 'number' ? x - y : String(x).localeCompare(String(y))
    return (desc ? -c : c) || byName(a, b)
  })
}

// groupRows: [{ key, label, rows }] in a stable order; one group without a
// label when group is empty.
export function groupRows(rows, group, envOrder = []) {
  if (!group) return [{ key: '', label: '', rows }]
  const keyOf = (r) => {
    if (group === 'status') return r.health
    if (group === 'environment') return r.environment
    return r.labels[group.slice(6)] ?? ''
  }
  const m = new Map()
  for (const r of rows) {
    const k = keyOf(r)
    if (!m.has(k)) m.set(k, [])
    m.get(k).push(r)
  }
  const keys = [...m.keys()]
  if (group === 'status') keys.sort((a, b) => (healthRank[a] ?? 9) - (healthRank[b] ?? 9))
  else if (group === 'environment') keys.sort((a, b) => ((envOrder.indexOf(a) + 1 || 99) - (envOrder.indexOf(b) + 1 || 99)) || a.localeCompare(b))
  else keys.sort((a, b) => (a === '') - (b === '') || a.localeCompare(b))
  return keys.map((k) => ({ key: k, label: k || (group.startsWith('label:') ? `no ${group.slice(6)}` : '—'), rows: m.get(k) }))
}

// labelKeys: the label keys of the apps, for the grouping menu.
export const labelKeys = (apps) => [...new Set(apps.flatMap((a) => Object.keys(a.labels ?? {})))].sort()
