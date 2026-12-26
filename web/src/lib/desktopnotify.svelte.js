// Desktop notifications (#800): the browser's Notification API (no push
// service: only while a flotila tab is open) for what the signed-in user
// started: builds, deploys, runs started here, and approvals asked of
// them. The opt-in is the user's preference (GET/PUT /api/me/prefs
// "desktop"); the permission is the browser's, asked only from a click.
//
// One tab leads (the Web Locks API, else a lease in localStorage) and
// polls every 15 s, also while hidden (that is when it matters): the
// event log after a cursor (GET /api/events?after=, the user's own build
// and deploy events), the inbox's waiting approvals, and the watches
// (the "Notify me when done" toggle, runs started here). Tabs share the
// cursor, the watches and a log of what was shown in localStorage and
// nudge the leader over a BroadcastChannel. The rules are in
// desktopnotify.js. In ?mock it starts only with ?mock&notify, which also
// makes the mock API add events of yours.
import { api } from './api.js'
import {
  EVENT_TYPES, notificationFor, approvalNotification, deployWatchResult, runWatchResult, liveWatches, watchId,
  wasSent, markSent, mayLead, LEASE_MS, permissionState, kindOn,
} from './desktopnotify.js'

const POLL_MS = 15000
// A cursor older than this starts again at the newest event. Generous: a
// hidden leader's timers may run once a minute (browser throttling).
const CURSOR_STALE_MS = 15 * 60e3
const K = {
  cursor: 'flotila.notify.cursor', // { user, seq, at }
  sent: 'flotila.notify.sent', // + ':<user>'
  watches: 'flotila.notify.watches', // + ':<user>'
  approvals: 'flotila.notify.approvals', // { user, ids: [] } seen waiting approvals
  lease: 'flotila.notify.lease',
}
// Watches and the sent log belong to the signed-in user: another account
// in this browser neither sees nor resolves them.
const kWatches = () => `${K.watches}:${user}`
const kSent = () => `${K.sent}:${user}`
const isMock = typeof location !== 'undefined' && new URLSearchParams(location.search).has('mock')
const mockOn = typeof location !== 'undefined' && new URLSearchParams(location.search).has('notify')

export const desktop = $state({
  permission: permissionState(typeof window !== 'undefined' ? window : null),
  prefs: null, // { enabled, off: [] } from the user's preferences
  watches: [], // this browser's watches, for the toggles
  leader: false,
  running: false, // started for a user account (the toggles need it)
})

const read = (k, d) => { try { return JSON.parse(localStorage.getItem(k) ?? 'null') ?? d } catch { return d } }
const write = (k, v) => { try { localStorage.setItem(k, JSON.stringify(v)) } catch { /* private mode */ } }

// Not Math.random: the visual tests seed it, and a module-level draw would
// shift every number the mock makes after it.
const tab = typeof crypto !== 'undefined' && crypto.getRandomValues ? Array.from(crypto.getRandomValues(new Uint32Array(2)), (n) => n.toString(36)).join('') : String(Date.now())
let user = ''
let timer = null
let channel = null
let releaseLock = null
let leaseTimer = null
let busy = false
let gen = 0 // a new start (or stop) ends what an older one began

// adoptDesktop: the preference as read with the rest of the user's prefs.
export function adoptDesktop(d) {
  desktop.prefs = d ? { enabled: !!d.enabled, off: [...(d.off ?? [])] } : { enabled: false, off: [] }
}

function refreshPermission() {
  desktop.permission = permissionState(typeof window !== 'undefined' ? window : null)
}

function refreshWatches() {
  const now = Date.now()
  const live = user ? liveWatches(read(kWatches(), []), now) : []
  desktop.watches = live
  return live
}

// ---- starting and leading ----

// startDesktop runs for a signed-in user with an account. Never in ?mock
// unless ?notify asks for it (headless tests must not see prompts).
export function startDesktop(name) {
  if (!name || (isMock && !mockOn) || typeof window === 'undefined') return
  if (user === name && (timer || channel)) return
  stopDesktop()
  user = name
  gen++
  refreshPermission()
  refreshWatches()
  if (typeof BroadcastChannel !== 'undefined') {
    channel = new BroadcastChannel('flotila-notify')
    channel.onmessage = (m) => {
      if (m.data?.type === 'nudge') { refreshWatches(); if (desktop.leader) poll() }
      if (m.data?.type === 'prefs' && m.data.prefs) adoptDesktop(m.data.prefs)
    }
  }
  window.addEventListener('storage', onStorage)
  desktop.running = true
  lead()
}

export function stopDesktop() {
  gen++
  term++
  clearTimeout(timer); timer = null
  clearInterval(leaseTimer); leaseTimer = null
  releaseLock?.(); releaseLock = null
  channel?.close(); channel = null
  if (typeof window !== 'undefined') window.removeEventListener('storage', onStorage)
  if (desktop.leader && read(K.lease, null)?.tab === tab) { try { localStorage.removeItem(K.lease) } catch {} }
  desktop.leader = false
  desktop.running = false
  user = ''
  desktop.watches = []
}

function onStorage(e) {
  if (user && e.key === kWatches()) refreshWatches()
}

function lead() {
  const mine = gen
  if (navigator.locks?.request) {
    // Held until this tab closes or stops: the next tab in line takes over.
    navigator.locks.request('flotila-notify-leader', () => new Promise((resolve) => {
      if (gen !== mine) return resolve()
      releaseLock = resolve
      becomeLeader()
    })).catch(() => {})
    return
  }
  const tryLease = () => {
    const now = Date.now()
    if (mayLead(read(K.lease, null), tab, now)) {
      write(K.lease, { tab, until: now + LEASE_MS })
      if (!desktop.leader) becomeLeader()
    } else if (desktop.leader) {
      desktop.leader = false
      term++
      clearTimeout(timer); timer = null
    }
  }
  tryLease()
  leaseTimer = setInterval(tryLease, LEASE_MS / 3)
  window.addEventListener('pagehide', () => { if (read(K.lease, null)?.tab === tab) try { localStorage.removeItem(K.lease) } catch {} }, { once: true })
}

// One loop per leadership: losing it (or a stop/start) ends the old loop
// even while its round is still waiting for an answer.
let term = 0
function becomeLeader() {
  desktop.leader = true
  const mine = ++term
  const alive = () => mine === term && desktop.leader
  const loop = async () => {
    await poll(alive)
    if (alive()) { clearTimeout(timer); timer = setTimeout(loop, POLL_MS) }
  }
  loop()
}

// ---- one round (the leader) ----

function anythingToDo(watches) {
  const p = desktop.prefs
  return desktop.permission === 'granted' && (p?.enabled || watches.length > 0)
}

// poll: one round; alive() says whether this round's leadership (and
// user) still holds after each answer, else it stops without showing.
async function poll(alive = () => desktop.leader) {
  if (busy || !user) return
  busy = true
  const who = user
  const ok = () => alive() && user === who
  try {
    refreshPermission()
    const watches = refreshWatches()
    if (!anythingToDo(watches)) return
    if (desktop.prefs?.enabled) {
      await pollEvents(ok)
      if (ok() && kindOn(desktop.prefs, 'approval')) await pollApprovals(ok)
    }
    if (ok()) await pollWatches(watches, ok)
  } catch { /* the next round tries again */ } finally {
    busy = false
  }
}

async function pollEvents(ok) {
  const now = Date.now()
  const cur = read(K.cursor, null)
  // Only while a tab is open: a cursor of another user or one left long
  // ago starts again at the newest event (nothing from back then pops up).
  if (!cur || cur.user !== user || now - (cur.at ?? 0) > CURSOR_STALE_MS) {
    const r = await api.events({ limit: '1' })
    if (ok()) write(K.cursor, { user, seq: r.latest ?? r.events?.[0]?.seq ?? 0, at: now })
    return
  }
  const r = await api.events({ after: String(cur.seq), type: EVENT_TYPES.join(','), limit: '100' })
  if (!ok()) return
  for (const e of r.events ?? []) show(notificationFor(e, user, desktop.prefs))
  write(K.cursor, { user, seq: Math.max(cur.seq, r.next ?? 0, ...(r.events ?? []).map((e) => e.seq)), at: now })
}

async function pollApprovals(ok) {
  const r = await api.inbox({ limit: '20' })
  if (!ok()) return
  const waiting = (r.items ?? []).filter((it) => it.waiting && it.kind === 'approval_waiting')
  const seen = read(K.approvals, null)
  const ids = waiting.map((it) => it.id)
  if (seen?.user === user) {
    for (const it of waiting) if (!seen.ids.includes(it.id)) show(approvalNotification(it, desktop.prefs))
  }
  write(K.approvals, { user, ids })
}

async function pollWatches(watches, ok) {
  let left = [...watches]
  for (const w of watches) {
    try {
      const n = w.kind === 'run' ? runWatchResult(w, await api.run(w.app, w.key)) : deployWatchResult(w, await api.appProgress(w.app))
      if (!ok()) return
      if (!n) continue
      left = left.filter((x) => watchId(x) !== watchId(w))
      show(n)
    } catch (e) {
      if (e?.status === 404) left = left.filter((x) => watchId(x) !== watchId(w))
    }
  }
  if (left.length !== watches.length) {
    // Watches added meanwhile (another tab) stay.
    const added = liveWatches(read(kWatches(), []), Date.now()).filter((x) => !watches.some((w) => watchId(w) === watchId(x)))
    write(kWatches(), [...left, ...added])
    refreshWatches()
    channel?.postMessage({ type: 'nudge' })
  }
}

function show(n) {
  if (!n || desktop.permission !== 'granted') return
  const now = Date.now()
  let log = read(kSent(), {})
  // n.key: this news exactly; n.mark/n.skipIf: an event and a watch of the
  // same deploy (desktopnotify.js).
  if (wasSent(log, n.key, now) || (n.skipIf && wasSent(log, n.skipIf, now))) return
  log = markSent(log, n.key, now)
  if (n.mark) log = markSent(log, n.mark, now)
  write(kSent(), log)
  try {
    const note = new Notification(n.title, { body: n.body, tag: n.tag, icon: '/favicon.svg' })
    note.onclick = () => {
      window.focus()
      if (n.link) location.hash = n.link.replace(/^#/, '')
      note.close()
    }
  } catch { /* some browsers allow notifications only from a service worker */ }
}

// ---- what the UI calls ----

// requestPermission asks the browser; call it only from a click.
export async function requestPermission() {
  if (desktop.permission === 'unsupported') return 'unsupported'
  try {
    // Old Safari answers through a callback only (r undefined).
    const r = await Notification.requestPermission()
    desktop.permission = r ?? Notification.permission
  } catch {
    refreshPermission()
  }
  return desktop.permission
}

// savePrefs stores the opt-in with the user's preferences and tells the
// other tabs.
export async function savePrefs(next) {
  const r = await api.putPrefs({ desktop: next })
  adoptDesktop(r.desktop)
  channel?.postMessage({ type: 'prefs', prefs: desktop.prefs })
  channel?.postMessage({ type: 'nudge' })
  if (desktop.leader) poll()
  return r
}

export function testNotification() {
  if (desktop.permission !== 'granted') return false
  try {
    new Notification('flotila notifications are on', { body: 'This is how a finished build or deploy will look.', tag: 'flotila-test', icon: '/favicon.svg' })
    return true
  } catch { return false }
}

export const watching = (kind, app) => desktop.watches.some((w) => w.kind === kind && w.app === app)

// watch adds a watch (from a click: asks for the permission first when
// needed). Returns false when the browser does not allow notifications.
export async function watch(kind, app, key) {
  if (!user) return false
  if (desktop.permission === 'default') await requestPermission()
  if (desktop.permission !== 'granted') return false
  const now = Date.now()
  const list = liveWatches(read(kWatches(), []), now).filter((w) => !(w.kind === kind && w.app === app && (kind === 'deploy' || w.key === key)))
  list.push({ kind, app, key, at: now })
  write(kWatches(), list)
  refreshWatches()
  channel?.postMessage({ type: 'nudge' })
  if (desktop.leader) setTimeout(poll, 1000)
  return true
}

export function unwatch(kind, app) {
  if (!user) return
  write(kWatches(), liveWatches(read(kWatches(), []), Date.now()).filter((w) => !(w.kind === kind && w.app === app)))
  refreshWatches()
  channel?.postMessage({ type: 'nudge' })
}

// watchRun: a run started in this browser tells when it ends, if the user
// keeps runs on.
export function watchRun(app, run) {
  if (!kindOn(desktop.prefs, 'run') || desktop.permission !== 'granted' || !run) return
  watch('run', app, run)
}
