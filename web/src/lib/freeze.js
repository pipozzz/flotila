// Deploy freeze windows: how the UI describes them.

const days = { 0: 'Sun', 1: 'Mon', 2: 'Tue', 3: 'Wed', 4: 'Thu', 5: 'Fri', 6: 'Sat', 7: 'Sun' }

export function untilText(t) {
  const d = new Date(t)
  const sameDay = d.toDateString() === new Date().toDateString()
  return sameDay ? d.toLocaleTimeString('en', { timeStyle: 'short' }) : d.toLocaleString('en', { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

// "Fri 16:00" for the cron shapes people use, "cron …" otherwise (also
// environment schedules).
export function cronText(cron) {
  const m = cron.trim().match(/^(\d{1,2}) (\d{1,2}) \* \* ([0-7](?:[,-][0-7])*|\*)$/)
  if (!m) return `cron ${cron}`
  const at = `${m[2].padStart(2, '0')}:${m[1].padStart(2, '0')}`
  const dow = m[3] === '*' ? 'Every day' : m[3].replace(/[0-7]/g, (x) => days[x]).replace(/,/g, ', ').replace(/-/g, '–')
  return `${dow} ${at}`
}

// "Fri 16:00 for 64h" for the cron shapes people use, the cron otherwise.
export function recurringText(f) {
  return `${cronText(f.cron)} for ${f.duration}${f.time_zone ? ` (${f.time_zone})` : ' (UTC)'}`
}

export function windowText(f) {
  if (f.cron) return recurringText(f)
  const o = { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }
  return `${new Date(f.from).toLocaleString('en', o)} – ${new Date(f.until).toLocaleString('en', o)}`
}

export const durationRe = /^(\d+h)?(\d+m)?$/
