// Projects as code: the file being planned survives a reload of this tab.
const KEY = 'flotila-plan-file'
export const getDraft = () => { try { return sessionStorage.getItem(KEY) ?? '' } catch { return '' } }
// plan: another page prepared the file, so the plan page plans it at once.
let now = false
export const setDraft = (t, plan = false) => { if (plan) now = true; try { t ? sessionStorage.setItem(KEY, t) : sessionStorage.removeItem(KEY) } catch {} }
export const planNow = () => { const v = now; now = false; return v }

// The ${NAME} a file asks values for ($${ is a literal ${), as yamlx.Fill
// reads them; null when it has neither. domain: every use is a domain, where
// "auto" is a name under the apps domain.
export function fileVars(text) {
  const out = new Map()
  let any = false
  for (const line of text.split('\n')) {
    if (/^\s*#/.test(line)) continue
    for (const m of line.matchAll(/\$\$\{|\$\{([A-Za-z_]\w*)\}/g)) {
      any = true
      if (!m[1]) continue
      const domain = (/\bdomains:/.test(line) || /^\s*-\s*["']?\$\{\w+\}["']?\s*$/.test(line)) && /DOMAIN|HOST/i.test(m[1]) && (out.get(m[1])?.domain ?? true)
      out.set(m[1], { name: m[1], domain, secret: /pass|secret|token|key|credential/i.test(m[1]) })
    }
  }
  return any ? [...out.values()] : null
}

// Terraform-style look of a plan's change.
export const actionLook = {
  create: { sym: '+', tone: 'text-ok', label: 'create' },
  update: { sym: '~', tone: 'text-warn', label: 'update' },
  delete: { sym: '-', tone: 'text-bad', label: 'delete' },
}

// "+2 to create, ~1 to update, -0 to delete" parts with counts.
export function counts(changes = []) {
  const n = { create: 0, update: 0, delete: 0 }
  for (const c of changes) n[c.action] = (n[c.action] ?? 0) + 1
  return n
}

// Changes only an admin may apply (the server refuses them otherwise).
export const needsAdmin = (c) => c.kind === 'project' || (c.kind === 'addon' && c.action === 'delete')
