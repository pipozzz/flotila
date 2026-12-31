// The sidebar's sections (App.svelte) and the command palette's "Go to"
// pages (CommandPalette.svelte) from one list. A page of a feature that is
// not set up or has nothing in it yet (GET /api/system "features":
// rollouts, watches, on-call, incidents) stays out of the sidebar, unless
// it is the page open now, but the palette always lists it. Sections
// collapse; which ones are collapsed is kept per browser.
import { href } from './router.svelte.js'
import { sys } from './system.svelte.js'
import { approvals } from './approvals.svelte.js'
import { session, can } from './data.svelte.js'
import { setup, setupOpen } from './setup.svelte.js'

// it: id, title (sidebar), find (palette title), icon, to(), match(route),
// feature (a key of features), empty (the feature is "something exists",
// e.g. a rollout: "none yet" rather than "not set up"), admin,
// badge() → { n, title, tone }.
export const navSections = [
  { id: 'deliver', title: 'Deliver', items: [
    { id: 'rollouts', title: 'Rollouts', icon: 'rollout', feature: 'rollouts', empty: true, to: () => href.rollouts(), match: (c) => c.name.startsWith('rollout') },
    { id: 'watches', title: 'Watches', find: 'Image watches', icon: 'eye', feature: 'watches', empty: true, to: () => href.watches(), match: (c) => c.name.startsWith('watch') },
    { id: 'approvals', title: 'Approvals', icon: 'stamp', feature: 'approvals', to: () => href.approvals(), match: (c) => c.name === 'approvals',
      badge: () => approvals.pending ? { n: approvals.pending, title: `${approvals.pending} waiting`, tone: 'info' } : null },
    { id: 'templates', title: 'Templates', icon: 'template', to: () => href.templates(), match: (c) => c.name === 'templates' || c.name === 'tplDeploy' },
  ] },
  { id: 'observe', title: 'Observe', items: [
    { id: 'logs', title: 'Logs', find: 'Central logs', icon: 'logs', feature: 'logs', to: () => href.logs(), match: (c) => c.name === 'logs' },
    { id: 'traces', title: 'Traces', icon: 'trace', feature: 'traces', to: () => href.traces(), match: (c) => c.name === 'traces' },
    { id: 'uptime', title: 'Uptime', find: 'Uptime checks and status pages', icon: 'activity', to: () => href.uptime(), match: (c) => ['uptime', 'check', 'statusPage'].includes(c.name) },
    { id: 'events', title: 'Events', find: 'Events: deploys, builds, alerts, changes', icon: 'list', to: () => href.events(), match: (c) => c.name === 'events' },
  ] },
  { id: 'respond', title: 'Respond', items: [
    { id: 'incidents', title: 'Incidents', icon: 'siren', feature: 'incidents', empty: true, to: () => href.incidents(), match: (c) => c.name === 'incidents' || c.name === 'incident' },
    { id: 'oncall', title: 'On-call', find: 'On-call schedules and escalation', icon: 'calendar', feature: 'oncall', empty: true, to: () => href.oncall(), match: (c) => c.name === 'oncall' },
    { id: 'security', title: 'Security', find: 'Security: image vulnerabilities, recordings', icon: 'shieldCheck', to: () => href.security(), match: (c) => c.name === 'security' },
    { id: 'access', title: 'Access', find: 'Access requests', icon: 'key', feature: 'access', to: () => href.access(), match: (c) => c.name === 'access',
      badge: () => session.me?.elevations?.length ? { n: session.me.elevations.length, title: 'elevated access in force', tone: 'ok' } : null },
  ] },
  { id: 'admin', title: 'Admin', admin: true, items: [
    { id: 'setup', title: 'Setup', find: 'Setup: first-run checklist', icon: 'rocket', quiet: true, shown: () => setupOpen(), to: () => href.setup(), match: (c) => c.name === 'setup',
      badge: () => setupOpen() ? { n: `${setup.status.done}/${setup.status.total}`, title: 'setup steps done or skipped', tone: 'info' } : null },
    { id: 'users', title: 'Users', find: 'Users and teams', icon: 'users', to: () => href.users(), match: (c) => c.name === 'users' },
    { id: 'notifications', title: 'Notifications', icon: 'send', to: () => href.notifications(), match: (c) => c.name === 'notifications' },
    { id: 'cluster', title: 'Cluster', find: 'Cluster: nodes and servers', icon: 'server', to: () => href.cluster(), match: (c) => c.name === 'cluster' },
    { id: 'edge', title: 'Edge', find: 'Edge: nodes, certificates, routes, CrowdSec', icon: 'globe', to: () => href.edge(), match: (c) => c.name === 'edge' },
    { id: 'storage', title: 'Shared storage', find: 'Shared storage: volumes not tied to a node', icon: 'layers', to: () => href.storage(), match: (c) => c.name === 'storage' },
    { id: 'components', title: 'Components', find: 'Components: edge, logs, tracing, autoscaler, registry, snapshots', icon: 'box', to: () => href.components(), match: (c) => c.name === 'components' },
    { id: 'autoscaling', title: 'Autoscaling', find: 'Cluster autoscaling', icon: 'scale', feature: 'autoscaling', to: () => href.groups(), match: (c) => c.name.startsWith('group') },
    { id: 'system', title: 'System', find: 'System: release, schema, backups', icon: 'info', to: () => href.system(), match: (c) => c.name === 'system' },
  ] },
]

// allowed: the caller's role may open the page (as before: admin pages
// for admins only).
export const allowed = (sec, it) => !(sec.admin || it.admin) || can.admin()

// setUp: the page's feature is set up (or nothing says it is not). Pages
// with something waiting (an approval, an elevation) count as set up.
// shown(): a page only in the sidebar while it has something to do (Setup);
// quiet ones are left out of the "more pages" count.
export function setUp(it) {
  if (it.shown) return it.shown()
  if (!it.feature) return true
  if (sys.info?.features?.[it.feature] !== false) return true
  return !!it.badge?.()
}

// sectionOf: the section of the page open now.
export const sectionOf = (cur) => navSections.find((s) => s.items.some((it) => it.match(cur)))?.id

// Collapsed sections ("projects" too), per browser.
const KEY = 'flotila-nav-collapsed'
export function loadCollapsed() {
  try { const v = JSON.parse(localStorage.getItem(KEY) ?? '[]'); return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : [] } catch { return [] }
}
export function saveCollapsed(list) {
  try { localStorage.setItem(KEY, JSON.stringify(list)) } catch {}
}

// "Show N more pages": pages not set up or empty in the sidebar too, per browser.
const ALL_KEY = 'flotila-nav-all'
export function loadShowAll() {
  try { return localStorage.getItem(ALL_KEY) === '1' } catch { return false }
}
export function saveShowAll(on) {
  try { on ? localStorage.setItem(ALL_KEY, '1') : localStorage.removeItem(ALL_KEY) } catch {}
}
