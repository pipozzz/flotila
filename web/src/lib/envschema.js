// Env schema per app (#872): an app's env_schema as editable rows and
// back. A row: {key, type, required, enum (comma separated), pattern,
// description}.
export const schemaTypes = ['string', 'int', 'bool', 'url', 'email', 'enum', 'regexp']

export function schemaRows(schema) {
  return Object.entries(schema ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, k]) => ({
      key,
      type: k?.type || 'string',
      required: !!k?.required,
      enum: (k?.enum ?? []).join(', '),
      pattern: k?.pattern ?? '',
      description: k?.description ?? '',
    }))
}

export function schemaFromRows(rows) {
  const out = {}
  for (const r of rows ?? []) {
    const key = (r.key ?? '').trim()
    if (!key) continue
    const k = {}
    if (r.required) k.required = true
    if (r.type && r.type !== 'string') k.type = r.type
    if (r.type === 'enum') k.enum = r.enum.split(',').map((s) => s.trim()).filter(Boolean)
    if (r.type === 'regexp' && r.pattern) k.pattern = r.pattern
    if (r.description?.trim()) k.description = r.description.trim()
    out[key] = k
  }
  return out
}
