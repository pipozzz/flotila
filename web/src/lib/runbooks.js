// Runbooks of alert rules (#757): a rule's runbook is an http(s) URL or
// "notes" / "notes#<heading>" (the firing app's or database's notes).
// The server checks the same; links come back resolved: http(s) or a #/
// address of the UI (notes without a public URL).

export const NOTES_RE = /^notes(#[a-z0-9][a-z0-9-]{0,79})?$/

// runbookError is why a rule's runbook is refused ('' = fine). scoped:
// the kind is about apps and databases (only those have notes).
export function runbookError(v, scoped) {
  v = (v ?? '').trim()
  if (!v) return ''
  if (v.length > 300) return 'At most 300 characters.'
  if (v === 'notes' || v.startsWith('notes#')) {
    if (!NOTES_RE.test(v)) return 'notes#<heading>: the heading\'s anchor, lowercase letters, digits and dashes.'
    return scoped ? '' : 'Node and cluster alerts have no notes: use a URL.'
  }
  if (/[\s\u0000-\u001f\u007f]/.test(v)) return 'An http(s) URL without spaces.'
  try {
    const u = new URL(v)
    if ((u.protocol === 'http:' || u.protocol === 'https:') && u.host && !u.username && !u.password) return ''
  } catch { /* below */ }
  return 'An http(s) URL, or notes / notes#<heading>.'
}

// runbookHref is a link safe to put in an href: http(s) or a #/ address
// of the UI, else '' (never javascript: or data:).
export function runbookHref(v) {
  if (typeof v !== 'string' || !v) return ''
  if (v.startsWith('#/')) return v
  try {
    const u = new URL(v)
    return u.protocol === 'http:' || u.protocol === 'https:' ? u.href : ''
  } catch { return '' }
}

// headingSlug is a notes heading's anchor (Markdown.svelte gives headings
// id="note-<slug>"; a rule's runbook "notes#<slug>" points at it).
export function headingSlug(text) {
  return (text ?? '').toLowerCase().normalize('NFKD').replace(/[̀-ͯ]/g, '')
    .replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 80).replace(/-+$/, '')
}
