// First-run setup progress (GET /api/setup, admins): the Setup page, the
// Overview's checklist and the sidebar's Setup entry (shown until every
// step is done or skipped, or the checklist was dismissed) read it here.
import { api } from './api.js'

export const setup = $state({ status: null, error: '' })

export async function loadSetup() {
  try { setup.status = await api.setup(); setup.error = '' } catch (e) { setup.error = e.message }
  return setup.status
}

// open: setup still has something to show.
export const setupOpen = () => !!setup.status && !setup.status.complete && !setup.status.dismissed

export async function patchSetup(changes) {
  setup.status = await api.patchSetup(changes)
  return setup.status
}
