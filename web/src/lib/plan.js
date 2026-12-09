// Projects as code: the file being planned survives a reload of this tab.
const KEY = 'flotila-plan-file'
export const getDraft = () => { try { return sessionStorage.getItem(KEY) ?? '' } catch { return '' } }
export const setDraft = (t) => { try { t ? sessionStorage.setItem(KEY, t) : sessionStorage.removeItem(KEY) } catch {} }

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
export const needsAdmin = (c) => c.kind === 'project' || (c.kind === 'database' && c.action === 'delete')
