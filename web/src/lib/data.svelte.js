// Fleet-wide state: who I am, projects, apps, databases. Refreshed every
// 10 s while the tab is visible, so status dots stay live without a reload.
import { api, setUnauthorizedHandler } from './api.js'

export const session = $state({ me: null, checked: false })
export const fleet = $state({ projects: [], apps: [], dbs: [], loaded: false, error: null, updated: 0 })

setUnauthorizedHandler(() => { session.me = null })

export async function checkSession() {
  try { session.me = await api.me() } catch { session.me = null }
  session.checked = true
}

export async function refresh() {
  try {
    const [projects, apps, dbs] = await Promise.all([api.projects(), api.apps(), api.dbs()])
    Object.assign(fleet, { projects, apps, dbs, loaded: true, error: null, updated: Date.now() })
  } catch (e) {
    fleet.error = e.message
  }
}

let timer
export function startPolling() {
  stopPolling()
  refresh()
  timer = setInterval(() => { if (!document.hidden) refresh() }, 10000)
}
export function stopPolling() { clearInterval(timer) }

export const can = {
  deploy: () => ['deployer', 'admin'].includes(session.me?.role),
  admin: () => session.me?.role === 'admin',
}
