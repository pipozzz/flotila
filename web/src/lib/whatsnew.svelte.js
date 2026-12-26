// What's new (#795): the embedded changelog's releases since the user's
// seen_version (GET /api/system/whats-new), opened once after an upgrade;
// closing it stores this release as seen (PUT /api/me/prefs). The update
// check's result (GET /api/system/update) for the sidebar and the System
// page. In ?mock the dialog stays closed unless the address has &whatsnew.
import { api, isMock } from './api.js'

export const whatsNew = $state({ open: false, data: null, loading: false, error: null, update: null })

let checked = false

// checkWhatsNew: once per page load after sign-in.
export async function checkWhatsNew() {
  if (checked) return
  checked = true
  try {
    const d = await api.whatsNew()
    if (d.show && (!isMock || new URLSearchParams(location.search).has('whatsnew'))) {
      whatsNew.data = d
      whatsNew.open = true
    } else if (!d.seen && /^\d+\.\d+\.\d+$/.test(d.version ?? '')) {
      // Never saw one: start from this release, so the next upgrade shows.
      api.putPrefs({ seen_version: d.version }).catch(() => {})
    }
  } catch { /* the dialog is a courtesy */ }
}

// showWhatsNew: the Help menu (command palette) and the System page; with
// since, the releases after it (else this release's notes).
export async function showWhatsNew(since) {
  whatsNew.loading = true
  whatsNew.error = null
  whatsNew.open = true
  try {
    whatsNew.data = await api.whatsNew(since)
  } catch (e) { whatsNew.error = e } finally { whatsNew.loading = false }
}

export function closeWhatsNew() {
  const v = whatsNew.data?.version
  whatsNew.open = false
  if (v && /^\d+\.\d+\.\d+$/.test(v) && whatsNew.data?.seen !== v) api.putPrefs({ seen_version: v }).catch(() => {})
}

// loadUpdate: the update check's result (admins see it in the sidebar).
export async function loadUpdate() {
  try { whatsNew.update = await api.updateCheck() } catch { /* not shown */ }
  return whatsNew.update
}
