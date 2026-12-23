// Linking a database to apps from the database's side (#603): the API has
// no route of its own for it; each app gets one PATCH of its "databases"
// list through the normal gated route (roles, approvals, freezes,
// policies, audit), checked with If-Match against the app read just before.
import { api } from './api.js'
import { dbKind } from './format.js'

const envName = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/

// The variable a new link of database db (its name and kind) gets in an
// app whose links are taken: the kind's (DATABASE_URL, REDIS_URL, …), or
// the database's name in front of it when another link already uses it.
export function linkEnv(db, taken = []) {
  const env = dbKind[db.kind]?.env ?? 'DATABASE_URL'
  if (!taken.includes(env)) return env
  const pre = String(db.name ?? '').toUpperCase().replace(/[^A-Z0-9_]/g, '_').replace(/^([0-9])/, '_$1')
  return `${pre}_${env}`.slice(0, 64)
}

export const validEnv = (v) => envName.test(v)

// linkToApps links database db ({id, name, kind}) to each app of picks
// ([{app, env}]), one app after another. A result per app: status linked,
// pending (waits for an approval in a protected environment), already
// (the app has the link) or failed with the server's message.
export async function linkToApps(db, picks) {
  const out = []
  for (const p of picks) {
    try {
      const { app, etag } = await api.app(p.app)
      const all = app.databases ?? []
      const cur = all.map(({ name, kind, ...l }) => l) // name and kind are filled in by the platform
      if (cur.some((l) => l.db === db.id && !l.replica)) { out.push({ app: p.app, status: 'already' }); continue }
      // The kind's default (or nothing) moves aside when another link has it.
      const taken = all.map((l) => l.env || dbKind[l.kind]?.env).filter(Boolean)
      const want = (p.env ?? '').trim()
      const env = !want || (want === (dbKind[db.kind]?.env ?? 'DATABASE_URL') && taken.includes(want)) ? linkEnv(db, taken) : want
      const r = await api.patchApp(p.app, { databases: [...cur, { db: db.id, env }] }, etag || undefined)
      out.push({ app: p.app, env, status: r?.approval ? 'pending' : 'linked' })
    } catch (e) {
      out.push({ app: p.app, status: 'failed', error: e.conflict ? 'the app changed while linking; try again' : e.message })
    }
  }
  return out
}

// One line for a toast: "Linked to web, worker. api: <error>".
export function linkSummary(results, short = (id) => id.split('--').pop()) {
  const by = (s) => results.filter((r) => r.status === s).map((r) => short(r.app))
  const parts = []
  if (by('linked').length) parts.push(`Linked to ${by('linked').join(', ')}, deploying`)
  if (by('pending').length) parts.push(`waiting for approval: ${by('pending').join(', ')}`)
  if (by('already').length) parts.push(`already linked: ${by('already').join(', ')}`)
  return parts.join('; ')
}
