// License rules of guardrail policies (internal/app/license.go): SPDX
// identifiers, and a small evaluator of license expressions for the mock.

// An SPDX identifier (or LicenseRef-…) with an optional "+", or unknown.
export const spdxRe = /^[A-Za-z0-9][A-Za-z0-9.-]{0,79}\+?$/
const ops = new Set(['AND', 'OR', 'WITH'])
export const validLicenseID = (id) => spdxRe.test(id) && !ops.has(id.toUpperCase())

// canonID: the spellings SPDX defines as the same license (like
// canonLicenseID): case, "X+" = "X-or-later", bare GNU ids = "-only".
export function canonID(id) {
  const l = id.toLowerCase()
  if (l.endsWith('+')) return `${l.slice(0, -1)}-or-later`
  return /^(a|l)?gpl-[0-9]\.[0-9]$|^gfdl-1\.[0-9]$/.test(l) ? `${l}-only` : l
}

// How a package's verdict looks: an icon and a word, never colour alone.
export const statusLook = {
  denied: { icon: 'x', word: 'Denied', cls: 'text-bad' },
  warned: { icon: 'alert', word: 'Warned', cls: 'text-warn' },
  allowed: { icon: 'check', word: 'Allowed', cls: 'text-ok' },
}

// splitLicenses: "MIT, Apache-2.0 BSD-3-Clause" → identifiers.
export const splitLicenses = (text) => (text ?? '').split(/[\s,]+/).filter(Boolean)

// licenseErrors: what is wrong with a list typed in (one message or '').
export function licenseErrors(ids) {
  const bad = ids.filter((x) => !validLicenseID(x))
  if (bad.length) return `Not SPDX identifiers: ${bad.slice(0, 3).join(', ')}${bad.length > 3 ? '…' : ''}`
  if (ids.length > 100) return 'At most 100 identifiers.'
  const seen = new Set()
  for (const x of ids) { if (seen.has(canonID(x))) return `${x} twice.`; seen.add(canonID(x)) }
  return ''
}

// allows: does a license rule ({allow, deny}) pass a package's licenses?
export function allows(rule, licenses) {
  const ok = (id) => {
    const l = canonID(id)
    if ((rule.deny ?? []).some((d) => canonID(d) === l)) return false
    return !rule.allow?.length || rule.allow.some((a) => canonID(a) === l)
  }
  if (!licenses?.length) return ok('unknown')
  return licenses.every((expr) => {
    const v = evalExpr(expr, ok)
    return v === null ? ok('unknown') : v
  })
}

// evalExpr: true/false, or null when expr is not an SPDX expression.
function evalExpr(expr, ok) {
  const toks = expr.replace(/[()]/g, ' $& ').trim().split(/\s+/)
  let i = 0
  const atom = () => {
    const t = toks[i++]
    if (t === '(') { const v = or(); if (toks[i++] !== ')') throw 0; return v }
    if (!t || t === ')' || ops.has(t.toUpperCase()) || !spdxRe.test(t)) throw 0
    if (toks[i]?.toUpperCase() === 'WITH') { i++; if (!toks[i] || !spdxRe.test(toks[i])) throw 0; i++ }
    return ok(t)
  }
  const chain = (op, next) => () => { let v = next(); while (toks[i]?.toUpperCase() === op) { i++; const w = next(); v = op === 'AND' ? v && w : v || w } return v }
  const and = chain('AND', atom)
  const or = chain('OR', and)
  try { const v = or(); return i === toks.length ? v : null } catch { return null }
}
