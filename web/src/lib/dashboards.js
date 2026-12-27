// Project dashboards: panel kinds, their charts and the grid layout (12
// columns, rows of a fixed height). Panels name what they show by
// environment and name; the server builds every query.

export const COLS = 12
export const ROW_H = 60 // px per grid row
export const GAP = 12 // px between cells
export const MAX_H = 12
export const MAX_PANELS = 50

export const kinds = [
  { key: 'app_metric', label: 'App metrics', icon: 'chart', help: "A chart of an app's metrics history (CPU, memory, requests, latency…).", size: [6, 4] },
  { key: 'addon_metric', label: 'Database metrics', icon: 'db', help: "CPU, memory or restarts of a database.", size: [6, 4] },
  { key: 'custom_metric', label: 'Custom metric chart', icon: 'chart', help: "A saved chart of an app's own metrics (its Metrics tab).", size: [6, 4] },
  { key: 'check', label: 'Uptime check', icon: 'globe', help: 'Status, uptime and response time of an uptime check of the project.', size: [4, 4] },
  { key: 'slo', label: 'SLO', icon: 'shield', help: "Error budget and burn rate of a web service's objectives.", size: [4, 4] },
  { key: 'log_count', label: 'Log count', icon: 'logs', help: 'Log lines of a shared saved search, or of an environment, app, level and text, over time.', size: [6, 3] },
  { key: 'usage', label: 'Live usage', icon: 'cpu', help: 'Every service and database now: instances, CPU and memory.', size: [12, 5] },
  { key: 'node_metric', label: 'Node metrics', icon: 'layers', help: "The cluster's nodes or the edge. Shown to admins only.", size: [6, 4], admin: true },
]
export const kindOf = (k) => kinds.find((x) => x.key === k) ?? { key: k, label: k, icon: 'chart', size: [6, 4] }

export const appCharts = [
  ['cpu', 'CPU (of reserved)'], ['memory', 'Memory'], ['instances', 'Running instances'], ['restarts', 'Restarts'],
  ['requests', 'Requests'], ['errors', 'Server errors (5xx)'], ['latency', 'Latency (p95)'], ['traffic_out', 'Traffic out'], ['traffic_in', 'Traffic in'],
]
export const edgeChartKeys = ['requests', 'errors', 'latency', 'traffic_out', 'traffic_in']
export const dbCharts = [['cpu', 'CPU (of reserved)'], ['memory', 'Memory'], ['restarts', 'Restarts']]
export const nodeCharts = [['node_cpu', 'Node CPU'], ['node_memory', 'Node memory'], ['node_disk', 'Node disk'], ['edge_requests', 'Edge requests'], ['edge_traffic', 'Edge traffic']]
const chartLabel = (list, k) => list.find(([x]) => x === k)?.[1] ?? k

// The title a panel shows when it has none of its own.
export function panelTitle(p, data) {
  if (p.title) return p.title
  const where = (n) => (p.environment ? `${p.environment}/${n}` : n)
  switch (p.kind) {
    case 'app_metric': return `${where(p.app)}${p.service ? ` · ${p.service}` : ''} · ${chartLabel(appCharts, p.chart)}`
    case 'addon_metric': return `${where(p.addon)} · ${chartLabel(dbCharts, p.chart)}`
    case 'custom_metric': return `${where(p.app)} · ${data?.chart?.title ?? 'saved chart'}`
    case 'node_metric': return chartLabel(nodeCharts, p.chart)
    case 'check': return `Check ${p.check}`
    case 'slo': return `SLO ${where(p.app)} · ${p.service}`
    case 'log_count': return p.search ? 'Log lines of a saved search' : `Log lines${p.log?.level ? ` (${p.log.level}+)` : ''}${p.app ? ` · ${where(p.app)}` : p.environment ? ` · ${p.environment}` : ''}${p.log?.q ? ` “${p.log.q}”` : ''}`
    case 'usage': return `Live usage${p.environment ? ` · ${p.environment}` : ''}`
    default: return p.kind
  }
}

// What a panel shows (not where): a changed one loads only once saved.
export const panelSpec = ({ x, y, w, h, title, ...rest }) => JSON.stringify(rest)

const overlaps = (a, b) => a.id !== b.id && a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h

// compact: vertical gravity. The panel `fixed` (being dragged) keeps its
// place; the others keep their order, float up into free space and move
// down out of its way. Returns new objects; the input is not changed.
export function compact(panels, fixed = null) {
  const out = []
  const pin = fixed ? panels.find((p) => p.id === fixed) : null
  if (pin) out.push({ ...pin, x: clamp(pin.x, 0, COLS - pin.w), y: Math.max(0, pin.y) })
  const rest = panels.filter((p) => p !== pin).sort((a, b) => a.y - b.y || a.x - b.x)
  for (const p of rest) {
    const q = { ...p, w: clamp(p.w, 2, COLS), x: clamp(p.x, 0, COLS - clamp(p.w, 2, COLS)), y: Math.max(0, p.y) }
    while (q.y > 0 && !out.some((o) => overlaps({ ...q, y: q.y - 1 }, o))) q.y--
    while (out.some((o) => overlaps(q, o))) q.y++
    out.push(q)
  }
  // Back in the panels' order (the order of the saved list stays stable).
  return panels.map((p) => out.find((o) => o.id === p.id))
}

// The first free place for a new panel of w x h: the lowest row where it
// fits, left first.
export function freeSpot(panels, w, h) {
  for (let y = 0; y < 1000; y++) {
    for (let x = 0; x + w <= COLS; x++) {
      const c = { id: '__new', x, y, w, h }
      if (!panels.some((p) => overlaps(c, p))) return { x, y }
    }
  }
  return { x: 0, y: panels.reduce((m, p) => Math.max(m, p.y + p.h), 0) }
}

export const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v))

export const newPanelId = () => Array.from(crypto.getRandomValues(new Uint8Array(4)), (b) => b.toString(16).padStart(2, '0')).join('')

// A dashboard ID from its title: lowercase letters, digits and dashes.
export const slug = (t) => t.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40).replace(/-+$/, '')
export const idRe = /^[a-z0-9][a-z0-9-]{0,39}$/

// Panel loads share a small pool: a dashboard of 50 panels must not take
// every connection the browser has to the API (the rest of the UI waits
// on them) nor send 50 metrics queries at once. A load aborted while it
// waits leaves the queue without being sent.
const POOL = 4
let running = 0
const waiting = []
export function pooled(fn, signal) {
  return new Promise((resolve, reject) => {
    const start = () => {
      if (signal?.aborted) {
        reject(new DOMException('Aborted', 'AbortError'))
        // Its slot goes to the next one waiting (else the pool shrinks).
        if (running < POOL) waiting.shift()?.()
        return
      }
      running++
      Promise.resolve().then(fn).then(resolve, reject).finally(() => {
        running--
        waiting.shift()?.()
      })
    }
    if (running < POOL) start()
    else waiting.push(start)
  })
}
