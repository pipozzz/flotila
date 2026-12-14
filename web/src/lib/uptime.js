// Uptime checks and status pages: labels, tones and formatting.
export const checkStatus = {
  up: { label: 'Up', dot: 'bg-ok', text: 'text-ok' },
  down: { label: 'Down', dot: 'bg-bad', text: 'text-bad' },
  paused: { label: 'Paused', dot: 'bg-line-strong', text: 'text-faint' },
  pending: { label: 'Not run yet', dot: 'bg-line-strong', text: 'text-muted' },
}

export const incidentStatuses = ['investigating', 'identified', 'monitoring', 'resolved']
export const impacts = [
  { value: 'minor', title: 'Minor', sub: 'Some users or features affected' },
  { value: 'major', title: 'Major', sub: 'The service is down for most users' },
  { value: 'maintenance', title: 'Maintenance', sub: 'Planned work' },
]
export const impactTone = { minor: 'text-warn', major: 'text-bad', maintenance: 'text-info' }

export const cap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s)

// Percent with two decimals, "—" without data.
export const fmtUptime = (v) => (v === undefined || v === null ? '—' : `${v >= 99.995 && v < 100 ? '99.99' : v.toFixed(2)}%`)

export const fmtMs = (v) => (v === undefined || v === null ? '—' : v >= 1000 ? `${(v / 1000).toFixed(2)} s` : `${Math.round(v)} ms`)

// Tone of a day's uptime (the status page uses the same steps).
export const dayTone = (v) => (v === undefined || v === null ? 'bg-surface-3' : v >= 99.9 ? 'bg-ok' : v >= 99 ? 'bg-warn' : 'bg-bad')

// The last n days (oldest first) from a check's daily buckets.
export function lastDays(days = [], n = 90) {
  const by = new Map(days.map((d) => [d.start.slice(0, 10), d]))
  const out = []
  const today = new Date()
  for (let i = n - 1; i >= 0; i--) {
    const d = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() - i))
    const key = d.toISOString().slice(0, 10)
    const b = by.get(key)
    out.push({ date: key, uptime: b && b.total ? (100 * b.up) / b.total : null, total: b?.total ?? 0 })
  }
  return out
}

export const every = (s) => (s % 3600 === 0 ? `every ${s / 3600} h` : s % 60 === 0 ? `every ${s / 60} min` : `every ${s} s`)
