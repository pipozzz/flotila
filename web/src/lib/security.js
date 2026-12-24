// The security checklist (#678): how statuses and grades look, and the
// merge of several one-click patches into one PATCH body.

export const statusIcon = { pass: 'check', warn: 'alert', fail: 'x' }
export const statusTone = { pass: 'text-ok', warn: 'text-warn', fail: 'text-bad' }

export const gradeTone = (g) => (g === 'A' ? 'bg-ok/10 text-ok' : g === 'B' ? 'bg-info/10 text-info' : g === 'C' ? 'bg-warn/10 text-warn' : 'bg-bad/10 text-bad')

// mergePatch merges src into dst, objects recursively (RFC 7396 bodies).
export function mergePatch(dst, src) {
  for (const [k, v] of Object.entries(src ?? {})) {
    if (v && typeof v === 'object' && !Array.isArray(v)) {
      if (!dst[k] || typeof dst[k] !== 'object' || Array.isArray(dst[k])) dst[k] = {}
      mergePatch(dst[k], v)
    } else dst[k] = v
  }
  return dst
}
