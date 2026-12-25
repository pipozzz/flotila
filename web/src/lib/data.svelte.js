// Fleet-wide state: who I am, projects, apps, databases. Refreshed every
// 10 s while the tab is visible, so status dots stay live without a reload.
import { api, setUnauthorizedHandler, setHeldHandler, setAdminHeldHandler, setTwoFactorHandler } from './api.js'
import { loadApprovals } from './approvals.svelte.js'
import { toast } from './toast.svelte.js'

export const session = $state({ me: null, checked: false })
export const fleet = $state({ projects: [], apps: [], dbs: [], loaded: false, error: null, updated: 0 })

setUnauthorizedHandler(() => { session.me = null })
// 403 2fa_required: the two-factor policy now limits this session; re-read
// who I am so the UI shows the setup page (once, not per failed call).
setTwoFactorHandler(() => { if (session.me && session.me.two_factor?.status !== 'blocked') checkSession() })
// A change held in a protected environment: say so, and show it as pending.
setHeldHandler((a) => { toast(`Waits for an approval: ${a.summary}`, 'info', 6000); loadApprovals() })
// A dangerous admin action under the two-person rule: another admin approves it.
setAdminHeldHandler((a) => { toast(`Waits for another admin: ${a.summary}`, 'info', 8000) })

export async function checkSession() {
  try { session.me = await api.me() } catch { session.me = null }
  session.checked = true
}

export async function refresh() {
  try {
    const [projects, apps, dbs] = await Promise.all([api.projects(), api.apps(), api.dbs()])
    Object.assign(fleet, { projects, apps, dbs, loaded: true, error: null, updated: Date.now() })
    loadApprovals()
  } catch (e) {
    // The error itself (status, message) for the shell's error state.
    fleet.error = e
  }
}

let timer
export function startPolling() {
  stopPolling()
  refresh()
  timer = setInterval(() => { if (!document.hidden) refresh() }, 10000)
}
export function stopPolling() { clearInterval(timer) }

const rank = { viewer: 1, deployer: 2, admin: 3 }

// roleIn: my role in a project (a project name or an app/database id
// "project--env--name"); without one, my account-wide role. Bindings of
// mine and of my teams raise it per project (me.project_roles).
export function roleIn(target) {
  const me = session.me
  if (!me) return ''
  if (!target) return me.role
  const project = target.split('--')[0]
  const own = me.projects?.length ? '' : me.role
  const bound = me.project_roles?.[project] ?? ''
  return (rank[bound] ?? 0) > (rank[own] ?? 0) ? bound : own
}

export const can = {
  deploy: (target) => ['deployer', 'admin'].includes(roleIn(target)),
  // deployAny: deployer in at least one project (fleet-wide pages:
  // rollouts, watches, checks, status pages, templates, apply; the server
  // checks each project).
  deployAny: () => ['deployer', 'admin'].includes(session.me?.role) ||
    Object.values(session.me?.project_roles ?? {}).some((r) => r === 'deployer' || r === 'admin'),
  admin: (target) => roleIn(target) === 'admin',
}

// inEnv: the apps and databases of one environment, from an index built
// once per fleet refresh (#550): pages that show many environments would
// otherwise filter the whole fleet for each one.
let envIndex = { apps: null, dbs: null, map: new Map() }
const noneInEnv = Object.freeze({ apps: [], dbs: [] })
export function inEnv(project, env) {
  const apps = fleet.apps, dbs = fleet.dbs
  if (envIndex.apps !== apps || envIndex.dbs !== dbs) {
    const map = new Map()
    const at = (p, e) => {
      const k = `${p}\u0000${e}`
      let v = map.get(k)
      if (!v) map.set(k, (v = { apps: [], dbs: [] }))
      return v
    }
    for (const a of apps) at(a.project, a.environment).apps.push(a)
    for (const d of dbs) at(d.project, d.environment).dbs.push(d)
    envIndex = { apps, dbs, map }
  }
  return envIndex.map.get(`${project}\u0000${env}`) ?? noneInEnv
}
