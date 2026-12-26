// Announcements (GET /api/announcements, #794): banners admins publish
// ("cluster maintenance Saturday 22:00"), shown on every page while they
// are active. Read on sign-in and every 60 s; a dismissal is remembered
// in the user's preferences on the server (every browser and the CLI).
import { api } from './api.js'

export const announcements = $state({ list: [] })

let timer
let gen = 0 // bumped by stop: a read in flight then changes nothing
export async function loadAnnouncements() {
  clearTimeout(timer)
  const g = ++gen
  let list
  try { list = await api.announcements() } catch {
    // An older control plane without the route, or signed out: no banners.
  }
  if (g !== gen) return announcements.list
  if (list) announcements.list = list
  timer = setTimeout(loadAnnouncements, 60000)
  return announcements.list
}

export function stopAnnouncements() { gen++; clearTimeout(timer); announcements.list = [] }

// dismiss hides one at once and tells the server; a failure brings it back.
export async function dismissAnnouncement(id) {
  const before = announcements.list
  announcements.list = before.filter((a) => a.id !== id)
  try { await api.dismissAnnouncement(id) } catch (e) { announcements.list = before; throw e }
}

// Tailwind classes per level.
export const levelTone = {
  info: { box: 'border-info/30 bg-info/10', text: 'text-info', icon: 'info' },
  warning: { box: 'border-warn/30 bg-warn/10', text: 'text-warn', icon: 'alert' },
  critical: { box: 'border-bad/40 bg-bad/15', text: 'text-bad', icon: 'alert' },
}
