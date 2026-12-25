// Form drafts (#733): the plain part, without Svelte, so node can test it
// (test/ui/drafts.test.mjs). A draft is a form's state kept in
// localStorage while it is edited, keyed by form + record id, with the
// record's ETag when the form was filled: a draft of an older ETag means
// the record changed since. Secret values never reach a draft: each form
// leaves them out of its snapshot and scrub() drops what is still named
// like one. Drafts expire after a week.

export const PREFIX = 'flotila.draft:'
export const TTL = 7 * 24 * 3600 * 1000
export const MAX_BYTES = 256 * 1024

export const draftKey = (form, id) => PREFIX + form + ':' + (id || 'new')

// Property names whose values are secrets wherever they appear.
const secretNames = /^(password|passwd|token|secret_key|private_key|api_key|client_secret|access_token|value_secret)$/i

// scrub returns a deep copy of plain data without secret-named properties.
export function scrub(v) {
  if (Array.isArray(v)) return v.map(scrub)
  if (v && typeof v === 'object') {
    const o = {}
    for (const [k, x] of Object.entries(v)) if (!secretNames.test(k) && x !== undefined && typeof x !== 'function') o[k] = scrub(x)
    return o
  }
  return v
}

// The storage may be missing or throw (private mode, blocked site data).
function get(store, key) { try { return store?.getItem(key) ?? null } catch { return null } }
function set(store, key, val) { if (!store) return false; try { store.setItem(key, val); return true } catch { return false } }
function del(store, key) { try { store?.removeItem(key) } catch { /* nothing to do */ } }

// saveDraft stores data (scrubbed) under key; false when it is too large
// or the storage refuses it.
export function saveDraft(store, key, { data, etag = '', now = Date.now() }) {
  const s = JSON.stringify({ v: 1, at: now, etag, data: scrub(data) })
  if (s.length > MAX_BYTES) { del(store, key); return false }
  return set(store, key, s)
}

// loadDraft returns {at, etag, data} or null (none, unreadable, expired:
// an expired or broken one is removed).
export function loadDraft(store, key, now = Date.now()) {
  const s = get(store, key)
  if (!s) return null
  try {
    const d = JSON.parse(s)
    if (d?.v !== 1 || typeof d.at !== 'number' || !d.data || typeof d.data !== 'object') throw new Error('bad draft')
    if (now - d.at > TTL || d.at > now + 60000) { del(store, key); return null }
    return { at: d.at, etag: d.etag ?? '', data: d.data }
  } catch { del(store, key); return null }
}

export const clearDraft = (store, key) => del(store, key)

// pruneDrafts removes every expired or broken draft.
export function pruneDrafts(store, now = Date.now()) {
  let keys = []
  try { for (let i = 0; i < store.length; i++) keys.push(store.key(i)) } catch { keys = [] }
  for (const k of keys) if (k?.startsWith(PREFIX)) loadDraft(store, k, now)
}

// isStale: the draft was saved against another version of the record.
export const isStale = (draft, etag) => !!(draft?.etag && etag && draft.etag !== etag)

// The same data, compared as JSON of the scrubbed form (what a draft keeps).
export const same = (a, b) => JSON.stringify(scrub(a)) === JSON.stringify(scrub(b))

// ago: "just now", "5 min ago", "3 h ago", "2 days ago".
export function ago(at, now = Date.now()) {
  const s = Math.max(0, Math.round((now - at) / 1000))
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  const d = Math.floor(s / 86400)
  return d === 1 ? 'a day ago' : `${d} days ago`
}

// samePage: the hash's path (without ?query) is the same, so moving
// between them stays in the form (?section= of the app form).
export const samePage = (a, b) => (a || '#/').split('?')[0] === (b || '#/').split('?')[0]

// maxKey: the largest numeric `key` anywhere in the data (the keys of the
// forms' {#each} rows), so rows added after a restore do not repeat one.
export function maxKey(v) {
  let m = 0
  const walk = (x) => {
    if (Array.isArray(x)) x.forEach(walk)
    else if (x && typeof x === 'object') for (const [k, y] of Object.entries(x)) { if (k === 'key' && typeof y === 'number') m = Math.max(m, y); else walk(y) }
  }
  walk(v)
  return m
}

// fingerprint: a short hash of a string (FNV-1a), the stand-in for an
// ETag of records the API gives none for: the form as it was filled.
export function fingerprint(s) {
  let h = 0x811c9dc5
  for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 0x01000193) }
  return 'f' + (h >>> 0).toString(36)
}
