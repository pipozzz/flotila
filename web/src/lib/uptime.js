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

// Status page branding (server/statusbrand.go).
export const brandImageMax = 48 * 1024 // base64 characters of an upload
export const brandTypes = ['image/png', 'image/jpeg', 'image/webp', 'image/svg+xml']
export const brandThemes = ['auto', 'light', 'dark']
const brandImageForm = (im) => ({ mode: !im ? 'none' : im.url ? 'url' : 'upload', url: im?.url ?? '', data: '', hash: im?.hash ?? '', type: im?.type ?? '', size: im?.size ?? 0 })
// brandingForm: the form state of a page's branding.
export const brandingForm = (b) => ({ logo: brandImageForm(b?.logo), favicon: brandImageForm(b?.favicon), accent: b?.accent ?? '', theme: b?.theme || 'auto',
  links: (b?.links ?? []).map((l) => ({ ...l })), footer: b?.footer ?? '' })
const brandImageBody = (im) => im.mode === 'url' && im.url.trim() ? { url: im.url.trim() }
  : im.mode === 'upload' && im.data ? { data: im.data } : im.mode === 'upload' && im.hash ? { hash: im.hash } : undefined
// brandingBody: what a PUT sends (undefined: the default look).
export function brandingBody(f) {
  const b = { logo: brandImageBody(f.logo), favicon: brandImageBody(f.favicon), accent: f.accent.trim() || undefined, theme: f.theme === 'auto' ? undefined : f.theme,
    links: f.links.filter((l) => l.label.trim() || l.url.trim()).map((l) => ({ label: l.label.trim(), url: l.url.trim() })), footer: f.footer.trim() || undefined }
  if (!b.links.length) delete b.links
  return Object.values(b).some((x) => x !== undefined) ? b : undefined
}
