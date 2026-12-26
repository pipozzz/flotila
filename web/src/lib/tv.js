// TV mode of project dashboards (#873): pure helpers, tested by
// test/ui/tv.test.mjs. The page is routes/Tv.svelte.

// parseEvery: "30s", "2m" or bare seconds → milliseconds, 10 s to 1 h;
// anything else is the default, 30 s.
export function parseEvery(s) {
  const m = /^(\d{1,4})(s|m)?$/.exec(String(s ?? '').trim())
  if (!m) return 30000
  const ms = Number(m[1]) * (m[2] === 'm' ? 60000 : 1000)
  return Math.min(3600000, Math.max(10000, ms))
}

// tvSequence: the dashboards to show in turn: the one in the address
// first, then those of ?rotate= (once each, in order).
export function tvSequence(id, rotate = []) {
  const out = []
  for (const d of [id, ...rotate]) if (d && !out.includes(d)) out.push(d)
  return out
}

// firingAlerts: a project's alerts firing now, worked out from its event
// log (GET /api/events?type=alerts, newest first), which every viewer of
// the project may read: the newest event per alert (its condition key
// `alert`; older events without one: type, name and rule) decides, firing
// unless it says resolved; silenced ones are left out. Oldest first.
export function firingAlerts(events) {
  const seen = new Set(), out = []
  for (const e of events ?? []) {
    if (!e.rule || e.type?.startsWith('incident_')) continue
    const k = e.alert || `${e.type}|${e.name ?? ''}|${e.rule}`
    if (seen.has(k)) continue
    seen.add(k)
    if (!e.resolved && !e.silenced) out.push({ key: k, kind: e.type, rule: e.rule, name: e.name ?? '', detail: e.detail ?? '', since: e.time })
  }
  return out.sort((a, b) => String(a.since).localeCompare(String(b.since)))
}

// nextShown: the index after i in seq that is not missing (i itself when
// every other one is).
export function nextShown(seq, i, missing = {}) {
  for (let n = 1; n <= seq.length; n++) {
    const j = (i + n) % seq.length
    if (!missing[seq[j]]) return j
  }
  return i
}

// shortName: an app or database ID <project>--<env>--<name> as env/name.
export function shortName(id) {
  const p = String(id ?? '').split('--')
  return p.length === 3 ? `${p[1]}/${p[2]}` : String(id ?? '')
}

// firingFor: how long since t, short: "4 min", "3 h", "2 d".
export function firingFor(t, now = Date.now()) {
  const s = Math.max(0, (now - new Date(t).getTime()) / 1000)
  if (!t || isNaN(s)) return ''
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`
  if (s < 86400) return `${Math.round(s / 3600)} h`
  return `${Math.round(s / 86400)} d`
}
