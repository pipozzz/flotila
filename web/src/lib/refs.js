// References in env values and config files (#648): what an environment
// offers (GET /api/projects/{p}/references, names only), the picker's
// entries and the check of references typed by hand, with the messages the
// save would give (server/envgroups.go).
import { api } from './api.js'

const cache = new Map() // project/env -> {at, promise}

export function loadRefs(project, environment) {
  if (!project || !environment) return Promise.resolve(null)
  const key = `${project}/${environment}`
  const hit = cache.get(key)
  if (hit && Date.now() - hit.at < 30_000) return hit.promise
  const promise = api.references(project, environment).catch((e) => { cache.delete(key); throw e })
  cache.set(key, { at: Date.now(), promise })
  return promise
}

const ref = (name, key, svc) => `\${{${name}.${svc ? `${svc}.` : ''}${key}}}`

// refEntries lists what may be inserted, grouped: {group, ref, label, note}.
export function refEntries(refs, { self = '', where = 'env' } = {}) {
  if (!refs) return []
  const out = []
  for (const a of refs.apps ?? []) {
    const group = a.name === self ? `${a.name} (this app)` : a.name
    for (const k of a.env_keys ?? []) out.push({ group, ref: ref(a.name, k), label: k, note: 'its env value, resolved before the deploy' })
    for (const k of a.keys ?? []) out.push({ group, ref: ref(a.name, k), label: k, note: k === 'URL' ? 'https:// and its first domain' : 'its first domain' })
    const def = (a.services ?? []).find((s) => s.default)
    if (def) {
      for (const k of refs.address_keys ?? []) {
        if (!(a.env_keys ?? []).includes(k)) out.push({ group, ref: ref(a.name, k), label: k, note: `address of service ${def.name} (port ${def.port}), rendered on the node` })
      }
    }
    for (const s of a.services ?? []) {
      // Extra ports come as "<service>--<port name>" (app.ExtraPort).
      const [sv, xp] = s.name.split('--')
      const what = xp ? `extra port ${xp} of service ${sv}` : `service ${s.name}`
      for (const k of refs.address_keys ?? []) out.push({ group, ref: ref(a.name, k, s.name), label: `${s.name}.${k}`, note: `address of ${what} (port ${s.port}), rendered on the node` })
    }
  }
  for (const d of refs.databases ?? []) {
    const group = `${d.name} (${d.kind})`
    for (const k of d.keys ?? []) out.push({ group, ref: ref(d.name, k), label: k, note: where === 'file' ? 'a link to the database, written into the file' : 'a link to the database: the whole value of a variable' })
  }
  for (const st of refs.secret_stores ?? []) {
    out.push({ group: `Secret store ${st.name}`, ref: `\${{secret:${st.name}:path/to/secret#key}}`, label: `secret:${st.name}:…`, note: `a value from ${st.kind}: replace the path and key`, template: true })
  }
  return out
}

const envRefRe = /\$\{\{\s*([a-z][a-z0-9-]*)(?:\.([a-z][a-z0-9-]*))?\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g
const secretRefRe = /\$\{\{\s*secret:([a-z][a-z0-9-]*):([^#{}]+)#([^{}]+?)\s*\}\}/g

// refProblems: the references in value that cannot resolve, each with the
// save's message. self: the app being edited (its name may not exist yet);
// where: 'env' or 'file'. Unknown when refs is null: no problems.
export function refProblems(value, refs, { self = '', where = 'env' } = {}) {
  if (!refs || !value || !value.includes('${{')) return []
  const out = []
  const env = refs.environment
  const addr = refs.address_keys ?? ['HOST', 'HOSTPORT', 'INTERNAL_URL', 'PORT']
  for (const m of value.matchAll(secretRefRe)) {
    if (!(refs.secret_stores ?? []).some((s) => s.name === m[1])) out.push(`no secret store "${m[1]}" in project ${refs.project}`)
  }
  for (const m of value.matchAll(envRefRe)) {
    const [whole, name, svc, key] = m
    const at = svc ? `${name}.${svc}.${key}` : `${name}.${key}`
    const a = (refs.apps ?? []).find((x) => x.name === name)
    if (!a) {
      if (name === self) continue // a new app: not stored yet
      const d = (refs.databases ?? []).find((x) => x.name === name)
      if (d && !svc) {
        if (!d.keys.includes(key)) out.push(`database "${name}" has no ${key} (it has ${d.keys.join(', ')})`)
        else if (where === 'env' && value.trim() !== whole) out.push(`\${{${at}}}: a database reference must be the whole value (KEY=\${{${name}.URL}})`)
        continue
      }
      out.push(svc ? `\${{${at}}}: no app "${name}" in ${refs.project}/${env}` : `\${{${at}}}: no app or database "${name}" in ${refs.project}/${env}`)
      continue
    }
    if (svc) {
      const s = (a.services ?? []).find((x) => x.name === svc)
      if (!addr.includes(key)) out.push(`\${{${at}}}: a service's address has ${addr.join(', ')}`)
      else if (!s) out.push(`\${{${at}}}: app "${name}" has no service "${svc}" with a port`)
      continue
    }
    if ((a.env_keys ?? []).includes(key) || (a.keys ?? []).includes(key)) continue
    if (addr.includes(key)) {
      if (!(a.services ?? []).length) out.push(`\${{${at}}}: app "${name}" has no service with a port`)
      continue
    }
    if (name === self) continue // a key added in this form
    out.push(`\${{${at}}}: app "${name}" has no env ${key} (nor URL, DOMAIN, ${addr.join(', ')})`)
  }
  return out
}

// insertAt puts text into the input or textarea el at its cursor (or over
// the selection) and returns the new value; the caller stores it.
export function insertAt(el, text) {
  const v = el?.value ?? ''
  const a = el?.selectionStart ?? v.length, b = el?.selectionEnd ?? a
  const next = v.slice(0, a) + text + v.slice(b)
  queueMicrotask(() => { if (el) { el.focus(); el.setSelectionRange(a + text.length, a + text.length) } })
  return next
}
