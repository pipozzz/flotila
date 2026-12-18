// Pending approvals the user can see: the nav badge and the banners on app
// and database pages. Loaded with the fleet and after decisions.
import { api } from './api.js'

export const approvals = $state({ pending: 0, list: [] })

export async function loadApprovals() {
  try {
    approvals.list = await api.approvals({ status: 'pending' })
    approvals.pending = approvals.list.length
  } catch {}
}

// pendingFor: the waiting changes of one app or database.
export const pendingFor = (id) => approvals.list.filter((a) => a.target === id)
