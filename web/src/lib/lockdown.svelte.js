// Lockdown mode (GET /api/hardening/lockdown): whether changes are
// stopped while admins investigate. Read on sign-in, every 30 s, and
// again whenever a request is refused with code lockdown.
import { api, setLockdownHandler } from './api.js'

export const lockdown = $state({ info: null })

let timer
export async function loadLockdown() {
  clearTimeout(timer)
  try { lockdown.info = await api.lockdown() } catch {
    // An older control plane without the route, or signed out: no banner.
  }
  timer = setTimeout(loadLockdown, 30000)
  return lockdown.info
}

export function stopLockdown() { clearTimeout(timer); lockdown.info = null }

setLockdownHandler(() => loadLockdown())
