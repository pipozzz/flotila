// The in-app inbox (GET /api/me/inbox): the header's bell and #/inbox
// share one copy. Checked every 30 s while the tab is visible (there is no
// event stream to follow), never with a sound.
import { api } from './api.js'
import { eventLabel, eventTone, eventIcon } from './events.js'

export const inbox = $state({ items: [], unread: 0, next: 0, loaded: false, error: null, available: true })

let timer = null
export async function loadInbox() {
  try {
    const r = await api.inbox()
    inbox.items = r.items ?? []
    inbox.unread = r.unread ?? 0
    inbox.next = r.next ?? 0
    inbox.available = r.available !== false
    inbox.error = null
  } catch (e) {
    inbox.error = e
  } finally {
    inbox.loaded = true
  }
}

// More: older events after the last page.
export async function loadOlder() {
  if (!inbox.next) return
  const r = await api.inbox({ cursor: inbox.next })
  inbox.items = [...inbox.items, ...(r.items ?? []).filter((it) => !inbox.items.some((x) => x.id === it.id))]
  inbox.next = r.next ?? 0
  inbox.unread = r.unread ?? inbox.unread
}

export function startInbox() {
  if (timer) return
  loadInbox()
  timer = setInterval(() => { if (!document.hidden) loadInbox() }, 30000)
}
export function stopInbox() {
  clearInterval(timer)
  timer = null
}

export async function markRead(ids) {
  ids = ids.filter((id) => inbox.items.some((it) => it.id === id && !it.read))
  if (!ids.length) return
  for (const it of inbox.items) if (ids.includes(it.id)) it.read = true
  inbox.unread = Math.max(0, inbox.unread - ids.length)
  try { inbox.unread = (await api.inboxRead({ ids })).unread } catch {}
}

export async function markAllRead() {
  for (const it of inbox.items) it.read = true
  inbox.unread = 0
  try { inbox.unread = (await api.inboxRead({ all: true })).unread } catch (e) { await loadInbox(); throw e }
}

// How an item reads: what waits gets its own words; events read like the
// event log's.
const waitingKinds = {
  approval_waiting: { label: 'Approval waits for you', icon: 'check', tone: 'text-info bg-info/10' },
  access_waiting: { label: 'Access request waits for you', icon: 'key', tone: 'text-info bg-info/10' },
  admin_approval_waiting: { label: 'Admin action waits for you', icon: 'check', tone: 'text-info bg-info/10' },
  incident_paged: { label: 'Incident paged you', icon: 'alert', tone: 'text-bad bg-bad/10' },
}
export const itemLabel = (it) => waitingKinds[it.kind]?.label ?? eventLabel(it.kind)
export const itemIcon = (it) => waitingKinds[it.kind]?.icon ?? eventIcon(it.kind)
export const itemTone = (it) => waitingKinds[it.kind]?.tone ?? eventTone(it.kind, it)
// The object's short name: the last part of an app or database ID.
export const itemName = (it) => (it.name ?? '').split('--').filter(Boolean).join('/')

// Day groups, newest first: Today, Yesterday, then the date.
export function byDay(items) {
  const groups = []
  const today = new Date(); today.setHours(0, 0, 0, 0)
  for (const it of items) {
    const d = new Date(it.time); d.setHours(0, 0, 0, 0)
    const days = Math.round((today - d) / 864e5)
    const label = it.waiting ? 'Waiting for you' : days <= 0 ? 'Today' : days === 1 ? 'Yesterday'
      : d.toLocaleDateString('en', { weekday: 'long', month: 'short', day: 'numeric', ...(d.getFullYear() !== today.getFullYear() ? { year: 'numeric' } : {}) })
    const g = groups.at(-1)
    if (g?.label === label) g.items.push(it)
    else groups.push({ label, items: [it] })
  }
  return groups
}
