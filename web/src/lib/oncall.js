// On-call helpers shared by the page and its forms.

export const weekdays = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']

// An ISO time as a datetime-local value (browser time) and back.
export function toLocalInput(iso) {
  const d = iso ? new Date(iso) : new Date()
  if (isNaN(d)) return ''
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}
export const fromLocalInput = (v) => (v ? new Date(v).toISOString() : '')

// "Mon 12 Dec 09:00" in the browser's time.
export const when = (t) => new Date(t).toLocaleString('en', { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false })

export const browserZone = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' } catch { return 'UTC' } }

// "schedule shop/primary", "user ben", "channel ops".
export const targetLabel = (t) => `${t.type} ${t.type === 'schedule' ? t.name.replace('--', '/') : t.name}`

// One line per level: "1. schedule shop/primary", "after 5 min: user ben".
export const levelLines = (p) => (p.levels ?? []).map((l, i) =>
  `${i + 1}. ${i ? `after ${l.delay_minutes} min: ` : ''}${(l.targets ?? []).map(targetLabel).join(', ')}`)
