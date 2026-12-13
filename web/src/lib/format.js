// Health of an app or database, derived from the Nomad job status and the
// running/desired instance counts. One vocabulary for the whole UI.
export function health(status, running, count) {
  if (status === 'awaiting build') return 'building'
  if (status === 'restoring') return 'restoring' // a point-in-time restore fills the volume
  if (status === 'failed') return 'down'
  if (status === 'pending') return 'deploying'
  if (status === 'dead' || status === 'missing') return 'stopped'
  if (count > 0 && running === 0) return 'down'
  if (running < count) return 'degraded'
  return 'healthy'
}

export const healthLabel = {
  healthy: 'Running', degraded: 'Degraded', down: 'Down', deploying: 'Deploying',
  building: 'Awaiting build', stopped: 'Stopped', restoring: 'Restoring',
}

export const healthTone = {
  healthy: 'ok', degraded: 'warn', down: 'bad', deploying: 'info', building: 'info', stopped: 'muted', restoring: 'info',
}

export function appHealth(a) {
  const count = a.services.reduce((n, s) => n + s.count, 0)
  const running = a.services.reduce((n, s) => n + s.running, 0)
  return health(a.status, running, count)
}

export const dbHealth = (d) => health(d.status, d.running, 1)

export function bytes(n) {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)))
  return `${(n / 1024 ** i).toFixed(i > 1 ? 1 : 0)} ${u[i]}`
}

export const pct = (v, max) => (max ? Math.min(100, (v / max) * 100) : 0)

export const dbKind = {
  postgres: { label: 'PostgreSQL', short: 'PG', color: '#336791' },
  mysql: { label: 'MySQL', short: 'My', color: '#00758f' },
  mariadb: { label: 'MariaDB', short: 'Ma', color: '#a46b42' },
  mongodb: { label: 'MongoDB', short: 'Mg', color: '#13aa52' },
  libsql: { label: 'libSQL', short: 'Ls', color: '#1a9e84' },
  redis: { label: 'Redis', short: 'Rd', color: '#d82c20' },
}

export function splitId(id) {
  const p = id.split('--')
  return p.length === 3 ? { project: p[0], environment: p[1], name: p[2] } : { project: 'default', environment: 'production', name: id }
}

// "today", "yesterday", "5 days ago", then a plain date.
export function since(t) {
  const d = new Date(t)
  if (isNaN(d)) return ''
  const days = Math.floor((Date.now() - d.getTime()) / 864e5)
  if (days < 1) return 'today'
  if (days < 2) return 'yesterday'
  if (days < 30) return `${days} days ago`
  return d.toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' })
}

// "just now", "5 min ago", "3 h ago", then since().
export function ago(t) {
  const d = new Date(t)
  if (!t || isNaN(d)) return ''
  const s = (Date.now() - d.getTime()) / 1000
  if (s < 45) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return since(t)
}
// Seconds between two timestamps as "1m 12s".
export function took(a, b) {
  const s = Math.max(0, Math.round((new Date(b || Date.now()) - new Date(a)) / 1000))
  if (!a || isNaN(s)) return ''
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`
}
