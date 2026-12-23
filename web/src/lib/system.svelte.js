// Build version, data schema and read-only state (GET /api/system). While
// the platform is read-only (an upgrade in progress, or data newer than
// this replica), it is checked every 15 s until writes work again.
import { api, setReadOnlyHandler } from './api.js'

export const sys = $state({ info: null, readOnly: '', retryAt: 0, error: null })

let timer
export async function loadSystem() {
  try {
    const info = await api.system()
    sys.info = info
    sys.error = null
    setReadOnly(info.read_only ?? '')
  } catch (e) { sys.error = e }
  return sys.info
}

function setReadOnly(reason, retryAfter = 15) {
  sys.readOnly = reason
  clearTimeout(timer)
  if (reason) {
    sys.retryAt = Date.now() + Math.max(5, retryAfter) * 1000
    timer = setTimeout(loadSystem, Math.min(Math.max(5, retryAfter), 15) * 1000)
  } else sys.retryAt = 0
}

// A write answered 503 "read-only: …": show the banner and poll.
setReadOnlyHandler((reason, retryAfter) => setReadOnly(reason, retryAfter))

// "20261210T084948-v2" → { at: Date, schema: 2 }
export function parseBackup(name) {
  const m = name.match(/^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})-v(\d+)$/)
  if (!m) return { at: null, schema: null }
  return { at: new Date(Date.UTC(+m[1], m[2] - 1, +m[3], +m[4], +m[5], +m[6])), schema: +m[7] }
}
