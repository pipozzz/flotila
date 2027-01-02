// Thin client over the flotila API. Same-origin: the HttpOnly session cookie
// from POST /api/login travels automatically. An API token (or the install
// token) is the alternative: kept in sessionStorage, so only for this tab, and
// sent as a Bearer header. A 401 anywhere sends the UI back to the login
// screen (see data.svelte.js).

import { noteTrace } from './tracelinks.js'
export const isMock = import.meta.env.VITE_MOCK === '1' || new URLSearchParams(location.search).has('mock')

export class HttpError extends Error {
  constructor(status, message, body) { super(message); this.status = status; this.body = body }
}

let token = ''
try { token = sessionStorage.getItem('flotila-token') || '' } catch {}
export const apiToken = () => token
export function setToken(t) {
  token = t
  try { t ? sessionStorage.setItem('flotila-token', t) : sessionStorage.removeItem('flotila-token') } catch {}
}

// The reason a root token restricted to break-glass use must give
// (X-Flotila-Break-Glass), kept with the token for this tab.
let breakGlass = ''
try { breakGlass = sessionStorage.getItem('flotila-break-glass') || '' } catch {}
export const apiBreakGlass = () => breakGlass
export function setBreakGlass(r) {
  breakGlass = r
  try { r ? sessionStorage.setItem('flotila-break-glass', r) : sessionStorage.removeItem('flotila-break-glass') } catch {}
}

const b64url = (s) => btoa(String.fromCharCode(...new TextEncoder().encode(s))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')

// A websocket's subprotocols: browsers cannot set headers on one, so the
// token, a break-glass reason and a session's reason (base64url) travel
// as subprotocols.
export function wsProtocols(reason = '') {
  const p = ['flotila']
  if (token) p.push(`bearer.${token}`)
  if (token && breakGlass) p.push(`breakglass.${b64url(breakGlass)}`)
  if (reason) p.push(`reason.${b64url(reason)}`)
  return p
}

let onUnauthorized = () => {}
export const setUnauthorizedHandler = (fn) => (onUnauthorized = fn)
let onReadOnly = () => {}
export const setReadOnlyHandler = (fn) => (onReadOnly = fn)
// A request refused by a lockdown (code lockdown): the banner reads it again.
let onLockdown = () => {}
export const setLockdownHandler = (fn) => (onLockdown = fn)

// 503 "read-only: …": the platform is being upgraded (or this replica is
// older than the data). Reads work; writes come back later. Not a mistake
// in the form, so the message says so, and the banner takes the reason.
function readOnlyError(msg, after, data) {
  onReadOnly(msg.replace(/^read-only: /, ''), after)
  return Object.assign(new HttpError(503, `Flotila is read-only right now (see the banner at the top), so this was not saved. Try again in about ${after} s.`, data), { readOnly: true, retryAfter: after })
}

// Deploy freeze override (an admin's explicit choice on the freeze
// banner): while on, writes carry ?override_freeze=true, which the
// server accepts from project admins and records in the audit log.
let overrideFreeze = false
export const setFreezeOverride = (on) => (overrideFreeze = on)
export const freezeOverridden = () => overrideFreeze

// text: body is a string sent as is (YAML), not JSON. blob: body is a
// File or Blob sent as is (uploads). ifMatch: the record's ETag from its
// GET; a 412 (somebody saved it meanwhile) throws with .conflict.
async function req(method, path, body, opts = {}) {
  try { return await send(method, path, body, opts) } catch (e) {
    // 403 reauth_required: a sensitive action of a session that has not
    // confirmed who it is lately. The dialog asks (password and code, a
    // passkey or single sign-on); confirmed, the request goes again once.
    if (e.status === 403 && e.body?.code === 'reauth_required' && !opts.retried) {
      if (await askReauth(e.body)) return req(method, path, body, { ...opts, retried: true })
      throw Object.assign(new HttpError(403, 'Not done: this needs you to confirm who you are first (password, passkey or single sign-on).', e.body), { reauth: true })
    }
    throw e
  }
}

// The reauth dialog (ReauthDialog.svelte) answers whether the user
// confirmed; requests that meet reauth_required meanwhile share one ask.
let onReauth = async () => false
let asking = null
export const setReauthHandler = (fn) => (onReauth = fn)
function askReauth(info) {
  asking ??= Promise.resolve(onReauth(info)).catch(() => false).finally(() => { asking = null })
  return asking
}

async function send(method, path, body, { raw = false, signal, text = false, blob = false, ifMatch, reason } = {}) {
  if (overrideFreeze && method !== 'GET') path += `${path.includes('?') ? '&' : '?'}override_freeze=true`
  if (isMock) {
    // test/ui/first-run.mjs watches the demo's answers here, as it watches
    // the network against a real server.
    const seen = globalThis.__flotilaMockCall
    try { const out = await (await import('./mock.js')).handle(method, path, body, { raw, signal, token, ifMatch, breakGlass, reason }); seen?.(method, path, 200); return out }
    catch (e) {
      seen?.(method, path, e.status ?? 0, e.message)
      noteTrace(e.message, e.trace)
      if (e.status === 503 && /^read-only: /.test(e.message)) throw readOnlyError(e.message, 30, e.body)
      if (e.status === 412) e.conflict = { etag: e.body?.etag ?? '' }
      throw e
    }
  }
  const headers = body !== undefined ? { 'Content-Type': blob ? (body.type || 'application/octet-stream') : text ? 'application/yaml' : 'application/json' } : {}
  const sent = token
  if (token) headers.Authorization = `Bearer ${token}`
  if (token && breakGlass) headers['X-Flotila-Break-Glass'] = breakGlass
  if (ifMatch) headers['If-Match'] = ifMatch
  // A session's reason (exec, files, console writes): base64url, as
  // fetch sends header values in Latin-1 only.
  if (reason) headers['X-Flotila-Reason-Base64'] = b64url(reason)
  const r = await fetch(path, { method, signal, headers, body: body === undefined ? undefined : text || blob ? body : JSON.stringify(body) })
  // A 401 for a token this tab has since dropped (the first-run setup
  // swaps the install token for the new admin's session; a poll still in
  // flight with the token can meet break-glass mode) signs nobody out.
  if (r.status === 401 && !path.startsWith('/api/login') && !path.startsWith('/api/me/reauth') && (!sent || sent === token)) { setToken(''); setBreakGlass(''); onUnauthorized() }
  if (!r.ok) {
    let msg = r.statusText, data
    try { data = await r.json(); msg = data.error ?? msg } catch {}
    // An admin's failed request names its trace (the control plane's own).
    const trace = r.headers.get('X-Flotila-Trace') ?? ''
    noteTrace(msg, trace)
    if (r.status === 503 && /^read-only: /.test(msg)) throw readOnlyError(msg, +r.headers.get('Retry-After') || 30, data)
    if (r.status === 403 && data?.code === '2fa_required') onTwoFactor()
    if (data?.code === 'lockdown') onLockdown()
    if (r.status === 412) throw Object.assign(new HttpError(412, msg, data), { conflict: { etag: data?.etag ?? r.headers.get('ETag') ?? '' } })
    throw Object.assign(new HttpError(r.status, msg, data), trace ? { trace } : {})
  }
  if (raw) return r
  const answer = await r.text() // a 204, and a 202 for what goes on by itself, may have none
  if (!answer) return null
  const data = JSON.parse(answer)
  if (r.status === 202 && data?.approval) throw heldError(data)
  if (r.status === 202 && data?.admin_approval) throw adminHeldError(data)
  return data
}

// 202 under the two-person rule: another admin approves (Users page).
function adminHeldError(data) {
  onAdminHeld(data.admin_approval)
  return Object.assign(new HttpError(202, `${data.message}. It runs when another admin approves it (Users).`, data), { held: data.admin_approval })
}
let onAdminHeld = () => {}
export const setAdminHeldHandler = (fn) => (onAdminHeld = fn)

// 202 with an approval: a protected environment; nothing changed yet. An
// error, so forms stay open, with .held for who wants to tell it apart.
function heldError(data) {
  onHeld(data.approval)
  return Object.assign(new HttpError(202, `${data.message}. It is applied when an approver accepts it (Approvals).`, data), { held: data.approval })
}
let onHeld = () => {}
// 403 2fa_required: the two-factor policy limits the session to enrolling.
let onTwoFactor = () => {}
export const setTwoFactorHandler = (fn) => (onTwoFactor = fn)
export const setHeldHandler = (fn) => (onHeld = fn)

const enc = encodeURIComponent
// The instance (and task) a logs, exec or file copy call reads.
const inst = (alloc, task) => `alloc=${enc(alloc)}${task && task !== 'app' ? `&task=${enc(task)}` : ''}`

const delQuery = (purge, final, dry) => {
  const q = [purge && 'purge_data=true', final && 'purge=true', dry && 'dry_run=true'].filter(Boolean).join('&')
  return q ? `?${q}` : ''
}

export const api = {
  me: () => req('GET', '/api/me'),
  // Step-up re-authentication: the window, the session's last
  // confirmation and how to confirm; confirm with {password, code} or
  // {passkey}.
  reauthStatus: () => req('GET', '/api/me/reauth'),
  reauth: (body) => req('POST', '/api/me/reauth', body),
  reauthPasskeyOptions: () => req('POST', '/api/me/reauth/passkey/options'),
  // Build, data schema, read-only reason, migrations, backups (admin).
  system: () => req('GET', '/api/system'),
  // The embedded changelog: releases after ?since= or the caller's seen_version.
  whatsNew: (since) => req('GET', `/api/system/whats-new${since ? `?since=${enc(since)}` : ''}`),
  // The daily update check (GitHub releases): a newer release and its Breaking / action needed.
  updateCheck: () => req('GET', '/api/system/update'),
  putUpdateCheck: (enabled) => req('PUT', '/api/system/update', { enabled }),
  checkUpdateNow: () => req('POST', '/api/system/update/check'),
  // An image's config from its registry: ports, volumes, user, health and hints for the app form.
  inspectImage: (image, project) => req('GET', `/api/images/inspect?image=${enc(image)}${project ? `&project=${enc(project)}` : ''}`),
  // The API's OpenAPI 3.1 description, saved as a file (fetched into a
  // blob, so a bearer token or the mock works too).
  downloadOpenAPI: async () => {
    const href = URL.createObjectURL(await (await req('GET', '/api/openapi.json', undefined, { raw: true })).blob())
    Object.assign(document.createElement('a'), { href, download: 'flotila-openapi.json' }).click()
    setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  restoreSystem: (backup) => req('POST', '/api/system/restore', { backup }),
  // code: the 2FA code, after a 401 with totp_required.
  login: (username, password, code) => { setToken(''); return req('POST', '/api/login', code ? { username, password, code } : { username, password }) },
  // Sign-in buttons: [{name, title, kind}]. The button itself is a plain link
  // to /api/sso/<name>/login (the provider redirects back to the server).
  sso: () => req('GET', '/api/sso'),
  // Checks the token against /api/me before keeping it. reason: the
  // break-glass reason a restricted root token needs (401 with code
  // break_glass_required without one).
  tokenLogin: async (t, reason = '') => {
    setToken(t); setBreakGlass(reason)
    try { return await req('GET', '/api/me') } catch (e) { setToken(''); setBreakGlass(''); throw e }
  },
  // No sign-in: {no_users} (only the install token signs in yet).
  loginHint: () => req('GET', '/api/login/hint'),
  // First-run setup (admin): {steps:[{id,title,state,detail,skipped}], done, total, complete, dismissed, no_users}.
  setup: () => req('GET', '/api/setup'),
  // changes: {steps: {<id>: 'skipped'|'todo'}} and/or {dismissed: bool}.
  patchSetup: (changes) => req('PATCH', '/api/setup', changes),
  // The first admin account (409 when the name is taken).
  setupAdmin: (username, password) => req('POST', '/api/setup/admin', { username, password }),
  logout: () => { setToken(''); setBreakGlass(''); return req('POST', '/api/logout') },

  projects: () => req('GET', '/api/projects'),
  // One project as in the list, with its "etag" (for putProject's ifMatch).
  project: (name) => req('GET', `/api/projects/${enc(name)}`),
  apps: () => req('GET', '/api/apps'),
  // Global search (command palette): typed results the caller can see.
  search: (q, limit) => req('GET', `/api/search?q=${enc(q)}${limit ? `&limit=${limit}` : ''}`),
  dbs: () => req('GET', '/api/addons'),

  // app: { app, env_keys, service_env_keys: { service: [keys] } } (never values).
  app: (id) => req('GET', `/api/apps/${enc(id)}`),
  db: (id) => req('GET', `/api/addons/${enc(id)}`),
  dbCredentials: (id) => req('GET', `/api/addons/${enc(id)}/credentials`),
  dbUsers: (id) => req('GET', `/api/addons/${enc(id)}/users`),
  // Databases inside an add-on that app links made (a link's database).
  dbDatabases: (id) => req('GET', `/api/addons/${enc(id)}/databases`),
  deleteDbDatabase: (id, name) => req('DELETE', `/api/addons/${enc(id)}/databases/${enc(name)}`),
  createDbUser: (id, body) => req('POST', `/api/addons/${enc(id)}/users`, body),
  rotateDbUser: (id, user) => req('POST', `/api/addons/${enc(id)}/users/${enc(user)}/rotate`),
  deleteDbUser: (id, user) => req('DELETE', `/api/addons/${enc(id)}/users/${enc(user)}`),

  // kind: "apps" | "addons"
  status: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/status`),
  metrics: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/metrics`),
  // Charts over a range (1h 6h 24h 7d 15d); kind "cluster" for the nodes.
  // Deploy markers in a chart's window (kind: apps | addons; unix seconds).
  chartMarkers: (kind, id, from, to) => req('GET', `/api/${kind}/${enc(id)}/markers?from=${from}&to=${to}`),
  metricsHistory: (kind, id, range) => req('GET', kind === 'cluster' ? `/api/cluster/metrics?range=${range}` : kind === 'storage' ? `/api/shared-storage/metrics?range=${range}` : `/api/${kind}/${enc(id)}/metrics/history?range=${range}`),
  // Custom app metrics (a service's "metrics" endpoint): names and targets,
  // a metric's labels, one query as a chart, the saved charts with data.
  // q: { metric, func, quantile, window_seconds, service, by, labels: {k: v} }
  appMetricNames: (id) => req('GET', `/api/apps/${enc(id)}/metrics/custom/names`),
  appMetricLabels: (id, metric) => req('GET', `/api/apps/${enc(id)}/metrics/custom/labels?metric=${enc(metric)}`),
  appMetricQuery: (id, q, range, unit = '') => {
    const p = new URLSearchParams({ range, metric: q.metric, func: q.func })
    for (const k of ['quantile', 'window_seconds', 'service', 'by']) if (q[k]) p.set(k, q[k])
    for (const [k, v] of Object.entries(q.labels ?? {})) p.append('label', `${k}=${v}`)
    if (unit) p.set('unit', unit)
    return req('GET', `/api/apps/${enc(id)}/metrics/custom/query?${p}`)
  },
  appMetricCharts: (id, range) => req('GET', `/api/apps/${enc(id)}/metrics/custom?range=${range}`),
  putAppMetricCharts: (id, charts) => req('PUT', `/api/apps/${enc(id)}/metrics/custom/charts`, { charts }),
  // Live count and recent events of autoscaled services (Nomad Autoscaler).
  appScaling: (id) => req('GET', `/api/apps/${enc(id)}/scaling`),
  // task: a sidecar, init or post_stop task of the instance's service
  // (the app's own task without one).
  logs: (kind, id, alloc, { follow = true, tail = 32768, signal, task } = {}) =>
    req('GET', `/api/${kind}/${enc(id)}/logs?${inst(alloc, task)}&tail=${tail}&follow=${follow}`, undefined, { raw: true, signal }),

  // Cron entries with next and recent runs; a run's log: logs with ?run=.
  cron: (id) => req('GET', `/api/apps/${enc(id)}/cron`),
  runCron: (id, name) => req('POST', `/api/apps/${enc(id)}/cron/${enc(name)}/run`),
  // An entry's runs of the last 30 days (exit code, log tail) and stats.
  cronHistory: (id, name, { limit = 150, status } = {}) =>
    req('GET', `/api/apps/${enc(id)}/cron/${enc(name)}/runs?limit=${limit}${status ? `&status=${enc(status)}` : ''}`),
  cronLogs: (id, run, alloc, { follow = false, signal } = {}) =>
    req('GET', `/api/apps/${enc(id)}/logs?run=${enc(run)}&alloc=${enc(alloc)}&tail=262144&follow=${follow}`, undefined, { raw: true, signal }),

  // The release command's latest run; its log: logs with ?release=true.
  release: (id) => req('GET', `/api/apps/${enc(id)}/release`),
  retryRelease: (id) => req('POST', `/api/apps/${enc(id)}/release`),
  // Image scanning: the app's image result; ask for a rescan (deployer).
  appScan: (id) => req('GET', `/api/apps/${enc(id)}/scan`),
  appSecurity: (id) => req('GET', `/api/apps/${enc(id)}/security`),
  dismissSecretLeaks: (id) => req('DELETE', `/api/apps/${enc(id)}/security/secret-leaks`),
  projectSecurity: (name, env) => req('GET', `/api/projects/${enc(name)}/security` + (env ? `?environment=${enc(env)}` : '')),
  scanApp: (id) => req('POST', `/api/apps/${enc(id)}/scan`),
  // Volume sizes (measured every hour): { volumes: [{name, service, volume, member, node, bytes, growth_per_day, measured, error, history}], last_run, every_seconds }
  appVolumes: (id) => req('GET', `/api/apps/${enc(id)}/volumes`),
  // An app's build images in the build registry: kept (newest, in use) or not.
  appImages: (id) => req('GET', `/api/apps/${enc(id)}/images`),
  baseImages: (id) => req('GET', `/api/apps/${enc(id)}/base-images`),
  secretScans: (id, build) => req('GET', `/api/apps/${enc(id)}/secret-scans${build ? `?build=${enc(build)}` : ''}`),
  deployKey: (id) => req('GET', `/api/apps/${enc(id)}/deploy-key`),
  deployKeyAction: (id, action) => req('POST', `/api/apps/${enc(id)}/deploy-key`, { action }),
  deployKeyBranches: (id) => req('GET', `/api/apps/${enc(id)}/deploy-key/branches`),
  checkBaseImages: (id) => req('POST', `/api/apps/${enc(id)}/base-images/check`),
  deleteAppImage: (id, tag) => req('DELETE', `/api/apps/${enc(id)}/images/${enc(tag)}`),
  dbVolumes: (id) => req('GET', `/api/addons/${enc(id)}/volumes`),
  // Admin: every volume, the nodes' disks, the last run; measure now.
  volumes: () => req('GET', '/api/volumes'),
  measureVolumes: () => req('POST', '/api/volumes/measure'),
  // SBOM of the app's image (from the scan): packages, CycloneDX download,
  // and apps whose images have a package (q = name or name@version).
  appPackages: (id, q = '') => req('GET', `/api/apps/${enc(id)}/packages${q ? `?q=${encodeURIComponent(q)}` : ''}`),
  sbomURL: (id, build = '') => `/api/apps/${enc(id)}${build ? `/builds/${enc(build)}` : ''}/sbom`,
  searchPackages: (q) => req('GET', `/api/scans/packages?q=${encodeURIComponent(q)}`),
  appLicenses: (id) => req('GET', `/api/apps/${enc(id)}/licenses`),
  licensesCSVURL: (id) => `/api/apps/${enc(id)}/licenses?format=csv`,
  scanLicenses: () => req('GET', '/api/scans/licenses'),
  // Every app's scan summary (project-scoped); settings (admin writes).
  scans: () => req('GET', '/api/scans'),
  scanning: () => req('GET', '/api/scanning'),
  putScanning: (body) => req('PUT', '/api/scanning', body),
  releaseLogs: (id, alloc, { follow = false, signal } = {}) =>
    req('GET', `/api/apps/${enc(id)}/logs?release=true&alloc=${enc(alloc)}&tail=262144&follow=${follow}`, undefined, { raw: true, signal }),

  // One-off runs (flotila run); output: logs with ?run=<job>, an
  // interactive one through exec with ?run=<job>.
  runs: (id) => req('GET', `/api/apps/${enc(id)}/runs`),
  startRun: (id, body) => req('POST', `/api/apps/${enc(id)}/runs`, body),
  run: (id, run) => req('GET', `/api/apps/${enc(id)}/runs/${enc(run)}`),
  stopRun: (id, run) => req('DELETE', `/api/apps/${enc(id)}/runs/${enc(run)}`),
  runLogs: (id, job, { follow = false, signal } = {}) =>
    req('GET', `/api/apps/${enc(id)}/logs?run=${enc(job)}&tail=262144&follow=${follow}`, undefined, { raw: true, signal }),

  builds: (id) => req('GET', `/api/apps/${enc(id)}/builds`),
  build: (id, ref, noCache) => req('POST', `/api/apps/${enc(id)}/build`, { ...(ref ? { ref } : {}), ...(noCache ? { no_cache: true } : {}) }),
  buildProvenance: (id, build) => req('GET', `/api/apps/${enc(id)}/builds/${enc(build)}/provenance`),
  // Why a failed build failed: {kind, summary, hint, docs, lines}.
  buildExplain: (id, build) => req('GET', `/api/apps/${enc(id)}/builds/${enc(build)}/explain`),
  buildLogs: (id, build, signal) => req('GET', `/api/apps/${enc(id)}/builds/${enc(build)}/logs`, undefined, { raw: true, signal }),
  deploy: (id, build) => req('POST', `/api/apps/${enc(id)}/builds/${enc(build)}/deploy`),
  // Deploy history: what each deploy changed, and a diff of any two
  // (from, to: sequence numbers; omitted = the latest and the one before).
  appDeploys: (id) => req('GET', `/api/apps/${enc(id)}/deploys`),
  // The app's timeline, newest first: params { before, limit, kinds: "deploy,env" }.
  appActivity: (id, params = {}) => { const q = new URLSearchParams(Object.entries(params).filter(([, v]) => v)); return req('GET', `/api/apps/${enc(id)}/activity${q.size ? '?' + q : ''}`) },
  // Error groups from central logs (status open | resolved | ignored | all),
  // one group with its latest occurrence, resolve | ignore | reopen.
  appErrors: (id, status = 'open') => req('GET', `/api/apps/${enc(id)}/errors?status=${enc(status)}`),
  appError: (id, group) => req('GET', `/api/apps/${enc(id)}/errors/${enc(group)}`),
  appErrorAction: (id, group, action) => req('POST', `/api/apps/${enc(id)}/errors/${enc(group)}`, { action }),
  // Why the latest deploy (or job version) failed or is stuck: {version,
  // status, kind, service, reason, hint, logs}; kind empty when all is well.
  appProgress: (id) => req('GET', `/api/apps/${enc(id)}/progress`),
  todo: (refresh) => req('GET', '/api/todo' + (refresh ? '?refresh=true' : '')),
  appDiagnose: (id) => req('GET', `/api/apps/${enc(id)}/diagnose`),
  explain: (id, version) => req('GET', `/api/apps/${enc(id)}/explain${version !== undefined ? `?version=${version}` : ''}`),
  // Traffic through the edge from its access log: range 1h|6h|24h|7d.
  traffic: (id, range, service) => req('GET', `/api/apps/${enc(id)}/traffic?range=${range}${service ? `&service=${enc(service)}` : ''}`),
  projectTraffic: (p, range) => req('GET', `/api/projects/${enc(p)}/traffic?range=${range}`),
  deployDiff: (id, from, to) => {
    const q = new URLSearchParams()
    if (from != null && from !== '') q.set('from', from)
    if (to != null && to !== '') q.set('to', to)
    return req('GET', `/api/apps/${enc(id)}/deploys/diff${q.size ? '?' + q : ''}`)
  },
  // Release notes of one deploy: generated from commits and settings, or the deployers' own Markdown.
  releaseNotes: (id, seq) => req('GET', `/api/apps/${enc(id)}/deploys/${seq}/notes`),
  putReleaseNotes: (id, seq, text) => req('PUT', `/api/apps/${enc(id)}/deploys/${seq}/notes`, { text }),
  approvalDiff: (id) => req('GET', `/api/approvals/${enc(id)}/diff`),

  // Create or update. A new ID is <project>--<environment>--<name>.
  // etag: the "etag" of the GET the form was filled from (If-Match);
  // without it the save overwrites whatever is stored.
  putApp: (id, body, etag) => req('PUT', `/api/apps/${enc(id)}`, body, { ifMatch: etag }),
  // A dry run of the same PUT or PATCH: { changes, env {added, changed,
  // removed}, impact {kind, summary, services}, warnings, approval, freeze };
  // nothing is stored. Refused like the save would be (422, 412, ...).
  reviewApp: (id, body, etag, method = 'PUT') => req(method, `/api/apps/${enc(id)}?dry_run=true`, body, { ifMatch: etag }),
  putDB: (id, body, etag) => req('PUT', `/api/addons/${enc(id)}`, body, { ifMatch: etag }),
  previewData: (id, kind = 'addons') => req('GET', `/api/${kind}/${enc(id)}/preview-data`),
  // Replicas (postgres, mysql, mariadb): each member's role and lag,
  // promote one, copy a replica's data again.
  dbMembers: (id) => req('GET', `/api/addons/${enc(id)}/members`),
  dbHealth: (id) => req('GET', `/api/addons/${enc(id)}/health`),
  // Backups at a glance (no restic): { kind, supported, schedule, retention, copy, pitr, repository, last: {job, status, time}, last_success, running, next, stale }
  dbBackupStatus: (id) => req('GET', `/api/addons/${enc(id)}/backups/status`),
  // S3 storage browser (s3 services): buckets, one folder level of
  // objects, totals under a prefix, upload, delete (a key or a prefix).
  s3Buckets: (id) => req('GET', `/api/addons/${enc(id)}/buckets`),
  s3Objects: (id, bucket, prefix = '', token = '') => req('GET', `/api/addons/${enc(id)}/objects?bucket=${enc(bucket)}&prefix=${enc(prefix)}${token ? `&token=${enc(token)}` : ''}`),
  s3Usage: (id, bucket, prefix = '') => req('GET', `/api/addons/${enc(id)}/objects/usage?bucket=${enc(bucket)}&prefix=${enc(prefix)}`),
  s3Put: (id, bucket, key, file) => req('PUT', `/api/addons/${enc(id)}/object?bucket=${enc(bucket)}&key=${enc(key)}`, file, { blob: true }),
  s3Delete: (id, bucket, { key, prefix }) => req('DELETE', `/api/addons/${enc(id)}/object?bucket=${enc(bucket)}&${key ? `key=${enc(key)}` : `prefix=${enc(prefix)}`}`),
  // Files of a running instance (flotila cp): what a path is, the path as a
  // tar download, a tar (lib/tar.js) extracted into a directory.
  // reason: why (a project may require one; SessionGate.svelte).
  fileStat: (kind, id, alloc, path, task, reason) => req('GET', `/api/${kind}/${enc(id)}/files/stat?${inst(alloc, task)}&path=${enc(path)}`, undefined, { reason }),
  downloadFiles: async (kind, id, alloc, path, task, reason) => {
    const url = `/api/${kind}/${enc(id)}/files?${inst(alloc, task)}&path=${enc(path)}`
    let href = url
    if (token || isMock || reason) href = URL.createObjectURL(await (await req('GET', url, undefined, { raw: true, reason })).blob())
    Object.assign(document.createElement('a'), { href, download: `${path.split('/').filter(Boolean).pop() || 'root'}.tar` }).click()
    if (href !== url) setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  uploadFiles: (kind, id, alloc, dir, tar, task, reason) => req('PUT', `/api/${kind}/${enc(id)}/files?${inst(alloc, task)}&path=${enc(dir)}`, tar, { blob: true, reason }),
  // What a session (terminal, files, proxy, console writes) needs there:
  // a reason, an approved grant; the caller's grant or open request.
  sessionAccess: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/session-access`),
  // A download: a plain link with the session cookie; with a bearer token
  // (or the mock) fetched into a blob first.
  s3Download: async (id, bucket, key) => {
    const path = `/api/addons/${enc(id)}/object?bucket=${enc(bucket)}&key=${enc(key)}`
    let href = path
    if (token || isMock) href = URL.createObjectURL(await (await req('GET', path, undefined, { raw: true })).blob())
    Object.assign(document.createElement('a'), { href, download: key.split('/').pop() }).click()
    if (href !== path) setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  // Insights (postgres, mysql/mariadb, redis, mongodb): query statistics, tables, indexes, connections.
  // database: one inside the add-on; '' its main one.
  dbInsights: (id, database) => req('GET', `/api/addons/${enc(id)}/insights${database ? '?database=' + enc(database) : ''}`),
  dbIndexAdvice: (id, database) => req('GET', `/api/addons/${enc(id)}/insights/indexes/advice${database ? '?database=' + enc(database) : ''}`),
  dbCreateIndex: (id, s, reason, database) => req('POST', `/api/addons/${enc(id)}/insights/indexes/advice/create`, { schema: s.schema, table: s.table, columns: s.columns, ...(database ? { database } : {}) }, { reason }),
  resetInsights: (id) => req('POST', `/api/addons/${enc(id)}/insights/reset`),
  // Redis: the biggest keys of a database number, a sample within a time budget.
  redisKeys: (id, db = 0) => req('GET', `/api/addons/${enc(id)}/insights/keys?db=${db}`),
  // Redis key browser: a page of keys by a SCAN pattern, one key's preview,
  // and (admins) expire / persist / delete; keys by key_hex (exact bytes).
  redisBrowse: (id, { db = 0, pattern = '', cursor = '0', count = 100 } = {}) =>
    req('GET', `/api/addons/${enc(id)}/insights/keys/browse?${new URLSearchParams({ db, pattern, cursor, count })}`),
  redisKey: (id, db, keyHex) => req('GET', `/api/addons/${enc(id)}/insights/key?${new URLSearchParams({ db, key_hex: keyHex })}`),
  redisKeyAction: (id, body) => req('POST', `/api/addons/${enc(id)}/insights/key`, body),
  // Schema browser: schemas and a page of tables (filter by schema and a
  // name substring), and one table's columns, indexes and foreign keys.
  dbSchema: (id, { schema = '', q = '', limit = 200, offset = 0, database = '' } = {}) =>
    req('GET', `/api/addons/${enc(id)}/schema?${new URLSearchParams({ schema, q, limit, offset, ...(database && { database }) })}`),
  dbSchemaTable: (id, schema, name, database = '') => req('GET', `/api/addons/${enc(id)}/schema/table?${new URLSearchParams({ schema, name, ...(database && { database }) })}`),
  // SQL console: a read-only query (or a write, admins) in the primary.
  dbQuery: (id, body, reason) => req('POST', `/api/addons/${enc(id)}/query`, body, { reason }),
  // Saved queries: own, the project's shared ones and the built-in library.
  dbQueries: (id) => req('GET', `/api/addons/${enc(id)}/queries`).then((r) => r.queries),
  saveDbQuery: (id, body) => req('POST', `/api/addons/${enc(id)}/queries`, body),
  deleteDbQuery: (id, qid) => req('DELETE', `/api/addons/${enc(id)}/queries/${enc(qid)}`),
  stopConnection: (id, pid, action) => req('POST', `/api/addons/${enc(id)}/connections/${pid}/${action}`),
  // Postgres maintenance: dead rows, bloat estimates, XID age, runs; VACUUM/ANALYZE/REINDEX in the background.
  dbMaintenance: (id) => req('GET', `/api/addons/${enc(id)}/maintenance`),
  runMaintenance: (id, body) => req('POST', `/api/addons/${enc(id)}/maintenance`, body),
  // Postgres extensions: the pg_extensions list, installed ones with versions; drop one left installed (admin).
  // Configuration parameters: a kind's allow list; a database's values with the running server's.
  dbParamDefs: (kind) => req('GET', `/api/addon-params/${enc(kind)}`),
  dbParams: (id) => req('GET', `/api/addons/${enc(id)}/params`),
  dbExtensions: (id) => req('GET', `/api/addons/${enc(id)}/extensions`),
  dropDbExtension: (id, name) => req('DELETE', `/api/addons/${enc(id)}/extensions/${enc(name)}`),
  // Sleeping services: put one to sleep now, wake one (or all).
  sleepApp: (id, service) => req('POST', `/api/apps/${enc(id)}/sleep`, { service }),
  wakeApp: (id, service) => req('POST', `/api/apps/${enc(id)}/wake`, service ? { service } : {}),
  // Pause (every service to 0, the edge's maintenance page) and resume.
  pauseApp: (id, suspendCron) => req('POST', `/api/apps/${enc(id)}/pause`, suspendCron ? { suspend_cron: true } : {}),
  resumeApp: (id) => req('POST', `/api/apps/${enc(id)}/resume`, {}),
  // Move a service's volumes: {service, to: shared|node, empty?, replace?} → the app's volume_move.
  moveVolumes: (id, body) => req('POST', `/api/apps/${enc(id)}/volumes/move`, body),
  // Restart in place: every running instance's tasks restart (no new job version).
  restartApp: (id) => req('POST', `/api/apps/${enc(id)}/restart`, {}),
  // One action on up to 50 apps, each through its own route (bulk.go):
  // {ids, action: redeploy|restart|pause|resume|scale|env_set|env_unset, counts, env, keys, suspend_cron}.
  bulkApps: (body) => req('POST', '/api/apps/bulk', body),
  promoteDB: (id, member) => req('POST', `/api/addons/${enc(id)}/promote`, { member }),
  moveDB: (id, to) => req('POST', `/api/addons/${enc(id)}/move`, to), // {pool} | {node, member?} | {} (continue)
  resyncDB: (id, member) => req('POST', `/api/addons/${enc(id)}/resync`, { member }),
  // purge: also the volumes; final: skip the project's trash (admin).
  deleteApp: (id, purge, final) => req('DELETE', `/api/apps/${enc(id)}${delQuery(purge, final)}`),
  deleteDB: (id, purge, final) => req('DELETE', `/api/addons/${enc(id)}${delQuery(purge, final)}`),
  // What a delete would break (#828): {dry_run, kind, id, refused, trash, dependents: [{kind, id, detail}], contents, destroyed, kept, cost, confirm, approval, freeze}; deletes nothing.
  deleteAppImpact: (id, purge, final) => req('DELETE', `/api/apps/${enc(id)}${delQuery(purge, final, true)}`),
  deleteDBImpact: (id, purge, final) => req('DELETE', `/api/addons/${enc(id)}${delQuery(purge, final, true)}`),
  deleteEnvImpact: (project, env, purge) => req('DELETE', `/api/projects/${enc(project)}/environments/${enc(env)}${delQuery(purge, false, true)}`),
  deleteProjectImpact: (name) => req('DELETE', `/api/projects/${enc(name)}?dry_run=true`),
  // The project's trash: {trash_days, items: [{id, kind, environment, name, deleted, deleted_by, expires, status, image, domains, addon_kind, version}]}.
  trash: (project) => req('GET', `/api/projects/${enc(project)}/trash`),
  restoreTrash: (project, id) => req('POST', `/api/projects/${enc(project)}/trash/${enc(id)}/restore`),
  purgeTrash: (project, id, data) => req('DELETE', `/api/projects/${enc(project)}/trash/${enc(id)}${data ? '?purge_data=true' : ''}`),

  // Backups. from = another database of the same kind whose snapshots to list.
  backups: (kind, id, from, repo) => req('GET', `/api/${kind}/${enc(id)}/backups${repo ? '?repo=' + enc(repo) : from && from !== id ? '?from=' + enc(from) : ''}`),
  // The second backup repository (admin): GET never returns the secrets.
  backupRepository: () => req('GET', '/api/backups/repository'),
  putBackupRepository: (body) => req('PUT', '/api/backups/repository', body),
  testBackupRepository: (init = false) => req('POST', '/api/backups/repository/test', { init }),
  backupCopy: () => req('GET', '/api/backups/copy'),
  putBackupCopy: (body) => req('PUT', '/api/backups/copy', body),
  // Backup repositories (admin): [{id: primary|copy, configured, repository, check: {enabled, schedule, read_data_percent, registered, running, next, runs}, rotation}].
  backupRepos: () => req('GET', '/api/backups/repositories'),
  putRepoCheck: (repo, body) => req('PUT', `/api/backups/repositories/${enc(repo)}/check`, body),
  runRepoCheck: (repo) => req('POST', `/api/backups/repositories/${enc(repo)}/check`),
  // → {rotation, password}: the new password, shown once.
  rotateRepoKey: (repo, password) => req('POST', `/api/backups/repositories/${enc(repo)}/rotate-key`, password ? { password } : {}),
  // only (databases): { tables, target: 'rename'|'original', replace, from } restores just those tables.
  restore: (kind, id, snapshot, node, repo, service, maskFrom, only, skipBackup) => req('POST', `/api/${kind}/${enc(id)}/restore`, { snapshot, node: node || '', ...(repo ? { repo } : {}), ...(service ? { service } : {}), ...(maskFrom ? { mask: true, from: maskFrom } : {}), ...(skipBackup ? { skip_backup: true } : {}), ...(only ? { tables: only.tables, target: only.target, replace: !!only.replace, ...(only.database ? { database: only.database } : {}), ...(only.from && only.from !== id ? { from: only.from } : {}) } : {}) }),
  // The tables a snapshot's dump holds (postgres schema.table), read by a short job.
  backupTables: (id, snapshot, from, repo, database) => req('GET', `/api/addons/${enc(id)}/backups/${enc(snapshot)}/tables?${new URLSearchParams({ ...(repo ? { repo } : from && from !== id ? { from } : {}), ...(database ? { database } : {}) })}`),
  restoreStatus: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/restore`),
  // Run a database's backup job now.
  backupNow: (id, kind = 'addons', pin) => req('POST', `/api/${kind}/${enc(id)}/backups`, pin ? { pin: true, note: pin.note || '' } : undefined),
  // Pinned backups: retention keeps a pinned snapshot. pins = recorded
  // pins, pinned backups still running and the project's limit.
  backupPins: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/backups/pins`),
  backupStats: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/backups/stats`),
  pinBackup: (kind, id, snapshot, note, repo) => req('POST', `/api/${kind}/${enc(id)}/backups/${enc(snapshot)}/pin`, { note: note || '', repo: repo || '' }),
  unpinBackup: (kind, id, snapshot, repo) => req('DELETE', `/api/${kind}/${enc(id)}/backups/${enc(snapshot)}/pin${repo ? '?repo=' + enc(repo) : ''}`),
  // Restore drills (backup.drill): recorded runs, start one now.
  drills: (id) => req('GET', `/api/addons/${enc(id)}/drills`),
  runDrill: (id) => req('POST', `/api/addons/${enc(id)}/drills`),
  appDrills: (id) => req('GET', `/api/apps/${enc(id)}/drills`),
  runAppDrill: (id) => req('POST', `/api/apps/${enc(id)}/drills`),
  // Refresh from another database (refresh): setting, runs, start one now (admin).
  dbRefresh: (id) => req('GET', `/api/addons/${enc(id)}/refresh`),
  runDbRefresh: (id) => req('POST', `/api/addons/${enc(id)}/refresh`, {}),
  // Imports from an external database by URL (admin): runs, start, cancel.
  dbImport: (id) => req('GET', `/api/addons/${enc(id)}/import`),
  startDbImport: (id, url, skipBackup, database) => req('POST', `/api/addons/${enc(id)}/import`, { url, skip_backup: !!skipBackup, ...(database ? { database } : {}) }),
  cancelDbImport: (id) => req('DELETE', `/api/addons/${enc(id)}/import`),
  // Minor version updates (updates): newest tag of the series (check: look
  // in the registry now), runs; start one now (deployer).
  dbUpdate: (id, check) => req('GET', `/api/addons/${enc(id)}/update${check ? '?check=true' : ''}`),
  runDbUpdate: (id, version) => req('POST', `/api/addons/${enc(id)}/update`, version ? { version } : {}),
  // Dumps: a logical dump of the live database or a backup, downloaded
  // through a short-lived link (url without signing in).
  dumps: (id) => req('GET', `/api/addons/${enc(id)}/dumps`),
  createDump: (id, snapshot, masked, database) => req('POST', `/api/addons/${enc(id)}/dumps`, { snapshot: snapshot || '', ...(database ? { database } : {}), ...(masked === undefined ? {} : { masked }) }),
  dumpLink: (id, dump) => req('POST', `/api/addons/${enc(id)}/dumps/${enc(dump)}/link`),
  deleteDump: (id, dump) => req('DELETE', `/api/addons/${enc(id)}/dumps/${enc(dump)}`),
  // Password rotation (rotate): state and recent runs, rotate now.
  rotation: (id) => req('GET', `/api/addons/${enc(id)}/rotation`),
  rotate: (id) => req('POST', `/api/addons/${enc(id)}/rotate`),
  // Point-in-time recovery (postgres with backup.pitr): the window, a
  // restore into a new database, its progress, and moving apps over.
  pitrWindow: (id) => req('GET', `/api/addons/${enc(id)}/pitr`),
  pitr: (id, name, targetTime) => req('POST', `/api/addons/${enc(id)}/pitr`, targetTime ? { name, target_time: targetTime } : { name }),
  dbOrigin: (id) => req('GET', `/api/addons/${enc(id)}/origin`),
  switchDB: (id, from) => req('POST', `/api/addons/${enc(id)}/switch`, { from }),
  upgradeDB: (id, body) => req('POST', `/api/addons/${enc(id)}/upgrade`, body),
  dbUpgrade: (id) => req('GET', `/api/addons/${enc(id)}/upgrade`),

  // Notifications (admin): { channels:[{name,kind,target,events,projects}], events:[…] }
  notifications: () => req('GET', '/api/notifications'),
  putChannel: (name, body) => req('PUT', `/api/notifications/${enc(name)}`, body),
  deleteChannel: (name) => req('DELETE', `/api/notifications/${enc(name)}`),
  testChannel: (name) => req('POST', `/api/notifications/${enc(name)}/test`),
  previewNotifyTemplate: (name, body) => req('POST', `/api/notifications/${enc(name)}/preview`, body),
  // Canary / blue-green: the version waiting for promotion, promote, abort,
  // its live share of the traffic.
  verification: (id) => req('GET', `/api/apps/${enc(id)}/verification`),
  canary: (id) => req('GET', `/api/apps/${enc(id)}/canary`),
  promoteCanary: (id) => req('POST', `/api/apps/${enc(id)}/canary/promote`),
  abortCanary: (id) => req('POST', `/api/apps/${enc(id)}/canary/abort`),
  canaryWeight: (id, service, weight) => req('PUT', `/api/apps/${enc(id)}/canary/weight`, { service, weight }),
  // Central logs: params = URLSearchParams of the filters (see docs/reference/api.md)
  logsStatus: () => req('GET', '/api/logs/status'),
  searchLogs: (params) => req('GET', `/api/logs?${params}`),
  tailLogs: (params, signal) => req('GET', `/api/logs/tail?${params}`, undefined, { raw: true, signal }),
  // Saved log searches: the caller's own and the shared ones of their
  // projects; a saved search becomes a log_match alert rule (admin).
  logSearches: (project = '') => req('GET', `/api/logs/searches${project ? `?project=${enc(project)}` : ''}`).then((r) => r.searches),
  saveLogSearch: (body) => req('POST', '/api/logs/searches', body),
  deleteLogSearch: (id) => req('DELETE', `/api/logs/searches/${enc(id)}`),
  logSearchAlert: (id, body) => req('POST', `/api/logs/searches/${enc(id)}/alert`, body),
  // Traces: params = URLSearchParams of the filters; one trace by ID
  // (start: its summary's start narrows the search).
  tracesStatus: () => req('GET', '/api/traces/status'),
  searchTraces: (params) => req('GET', `/api/traces?${params}`),
  trace: (id, start) => req('GET', `/api/traces/${enc(id)}${start ? `?start=${enc(start)}` : ''}`),
  // Continuous profiling (Pyroscope through the control plane): params are
  // URLSearchParams (service, type, range or from/to, left_/right_ windows).
  profilesStatus: () => req('GET', '/api/profiles/status'),
  profileTypes: (id, params) => req('GET', `/api/apps/${enc(id)}/profiles/types?${params}`),
  profile: (id, params) => req('GET', `/api/apps/${enc(id)}/profiles?${params}`),
  profileDiff: (id, params) => req('GET', `/api/apps/${enc(id)}/profiles/diff?${params}`),
  // Alert rules (admin): { kinds, rules, firing, pending, silences }
  alerts: () => req('GET', '/api/alerts'),
  alertHistory: () => req('GET', '/api/alerts/history'),
  putAlertRule: (name, body) => req('PUT', `/api/alerts/rules/${enc(name)}`, body),
  deleteAlertRule: (name) => req('DELETE', `/api/alerts/rules/${enc(name)}`),
  addSilence: (body) => req('POST', '/api/alerts/silences', body),
  deleteSilence: (id) => req('DELETE', `/api/alerts/silences/${enc(id)}`),

  // Projects (admin to change)
  putProject: (name, body, etag) => req('PUT', `/api/projects/${enc(name)}`, body, { ifMatch: etag }),
  // Image signature policy: what a deploy of an image would find.
  verifySignature: (name, image) => req('POST', `/api/projects/${enc(name)}/signatures/verify`, { image }),
  trustRoot: (refresh) => req('GET', `/api/signatures/trust-root${refresh ? '?refresh=true' : ''}`),
  // Node pools with their ready nodes (placement pickers).
  pools: () => req('GET', '/api/pools'),
  rebalance: () => req('GET', '/api/cluster/rebalance'),
  startRebalance: (moves) => req('POST', '/api/cluster/rebalance', { moves }),
  stopRebalance: () => req('DELETE', '/api/cluster/rebalance'),
  putScheduler: (algorithm) => req('PUT', '/api/cluster/scheduler', { algorithm }),
  buildSettings: () => req('GET', '/api/cluster/builds'),
  putBuildSettings: (body) => req('PUT', '/api/cluster/builds', body), // {pool, max_running}
  putDatabasePool: (pool) => req('PUT', '/api/cluster/database-pool', { pool }),
  deleteProject: (name) => req('DELETE', `/api/projects/${enc(name)}`),
  // Archiving a project (archive.go): {project, archived|null, unarchived, preview (not archived: what an archive stops)}.
  archive: (project) => req('GET', `/api/projects/${enc(project)}/archive`),
  archiveProject: (project, body) => req('POST', `/api/projects/${enc(project)}/archive`, body),
  unarchiveProject: (project) => req('POST', `/api/projects/${enc(project)}/unarchive`, {}),
  // Quota and usage: { quota (cpu, memory_mb, apps, addons, volumes, volume_gb), reserved (+ volume_bytes measured),
  // environments: {env: {reserved, running}}, running, running_error, volumes }
  projectUsage: (name) => req('GET', `/api/projects/${enc(name)}/usage`),
  // Live usage per service and database (flotila top): { at, rows: [{kind, id, project, environment, name, service,
  // addon_kind, status, running, desired, cpu, cpu_reserved, memory_mb, memory_reserved_mb, memory_max_mb, restarts}], metrics_error }
  // Project dashboards (viewer reads, deployer saves): the list, one with its panels'
  // problems, create/replace (version: the one read, 0 = create only; 409 when it
  // moved on), delete, and one panel's data over a range.
  dashboards: (project) => req('GET', `/api/projects/${enc(project)}/dashboards`),
  dashboard: (project, id) => req('GET', `/api/projects/${enc(project)}/dashboards/${enc(id)}`),
  putDashboard: (project, id, body) => req('PUT', `/api/projects/${enc(project)}/dashboards/${enc(id)}`, body),
  deleteDashboard: (project, id) => req('DELETE', `/api/projects/${enc(project)}/dashboards/${enc(id)}`),
  dashboardPanel: (project, id, panel, range, signal) => req('GET', `/api/projects/${enc(project)}/dashboards/${enc(id)}/panels/${enc(panel)}?range=${enc(range)}`, undefined, { signal }),
  usage: (project, environment) => req('GET', `/api/usage?${new URLSearchParams(Object.entries({ project, environment }).filter(([, v]) => v))}`),
  globalPolicies: () => req('GET', '/api/policies'),
  putGlobalPolicies: (policies) => req('PUT', '/api/policies', { policies }),
  policyViolations: (name) => req('GET', `/api/projects/${enc(name)}/policies/violations`),
  projectCosts: (name) => req('GET', `/api/projects/${enc(name)}/costs`),
  costAnomalies: (name) => req('GET', `/api/projects/${enc(name)}/cost-anomalies`),
  // Monthly cost reports (project admins): months per project, one month
  // as JSON, the running month generated now, a CSV download of either.
  costReports: (project = '') => req('GET', `/api/costs/reports${project ? `?project=${enc(project)}` : ''}`),
  costReport: (project, month) => req('GET', `/api/projects/${enc(project)}/cost-reports/${enc(month)}`),
  generateCostReport: (project) => req('POST', `/api/projects/${enc(project)}/cost-reports`),
  // month '' = the running month generated now (POST).
  downloadCostReport: async (project, month) => {
    const path = month ? `/api/projects/${enc(project)}/cost-reports/${enc(month)}?format=csv` : `/api/projects/${enc(project)}/cost-reports?format=csv`
    let href = path
    if (!month || token || isMock) href = URL.createObjectURL(await (await req(month ? 'GET' : 'POST', path, undefined, { raw: true })).blob())
    Object.assign(document.createElement('a'), { href, download: `cost-${project}-${month || new Date().toISOString().slice(0, 7)}.csv` }).click()
    if (href !== path) setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  // Digest: {report, title, text, html, digest, last_sent, last_error}; send now (admin of the project).
  projectDigest: (name, period) => req('GET', `/api/projects/${enc(name)}/digest` + (period ? `?period=${period}` : '')),
  sendDigest: (name) => req('POST', `/api/projects/${enc(name)}/digest/send`),
  projectDORA: (name, days = 30) => req('GET', `/api/projects/${enc(name)}/dora?days=${days}`),
  recordings: (project = '') => req('GET', `/api/recordings${project ? `?project=${enc(project)}` : ''}`),
  recording: (id) => req('GET', `/api/recordings/${enc(id)}`, undefined, { raw: true }).then((r) => r.text()),
  recordingSettings: () => req('GET', '/api/recordings/settings'),
  anomalies: (open = false) => req('GET', `/api/security/anomalies${open ? '?open=true' : ''}`),
  ackAnomaly: (id, undo = false) => req('POST', `/api/security/anomalies/${enc(id)}/ack`, undo ? { undo: true } : {}),
  anomalyPolicy: () => req('GET', '/api/security/anomalies/policy'),
  putAnomalyPolicy: (body) => req('PUT', '/api/security/anomalies/policy', body),
  jobDrift: () => req('GET', '/api/job-drift'),
  restoreJobDrift: (id) => req('POST', `/api/job-drift/${enc(id)}/restore`, {}),
  acceptJobDrift: (id) => req('POST', `/api/job-drift/${enc(id)}/accept`, {}),
  respondAnomaly: (id, body) => req('POST', `/api/security/anomalies/${enc(id)}/respond`, body),
  undoAnomalyAction: (id, n) => req('POST', `/api/security/anomalies/${enc(id)}/actions/${n}/undo`, {}),
  addressBlocks: () => req('GET', '/api/security/blocks'),
  addAddressBlock: (body) => req('POST', '/api/security/blocks', body),
  removeAddressBlock: (id) => req('DELETE', `/api/security/blocks/${enc(id)}`),
  putRecordingSettings: (body) => req('PUT', '/api/recordings/settings', body),
  serviceMap: (name, environment, range = '1h') => req('GET', `/api/projects/${enc(name)}/map?environment=${enc(environment)}&range=${enc(range)}`),
  pricing: () => req('GET', '/api/pricing'),
  putPricing: (p) => req('PUT', '/api/pricing', p),
  deletePricing: () => req('DELETE', '/api/pricing'),
  // Size presets: { presets: [{name, cpu, memory_mb, memory_max_mb, monthly, fits}], currency, defaults, memory_oversubscription, quota, used, record (admins) }
  sizePresets: (project = '') => req('GET', `/api/size-presets${project ? `?project=${enc(project)}` : ''}`),
  putSizePresets: (rec) => req('PUT', '/api/size-presets', rec),
  deleteSizePresets: () => req('DELETE', '/api/size-presets'),
  projectRightsizing: (name, range = '7d') => req('GET', `/api/projects/${enc(name)}/rightsizing?range=${range}`),
  appRightsizing: (id, range = '7d') => req('GET', `/api/apps/${enc(id)}/rightsizing?range=${range}`),
  envGroups: (project) => req('GET', `/api/projects/${enc(project)}/env-groups`),
  references: (project, environment) => req('GET', `/api/projects/${enc(project)}/references?environment=${enc(environment)}`),
  // Environment schedules: pause and resume a whole environment on cron;
  // an override applies pause or resume now, until the next entry.
  envSchedules: (project) => req('GET', `/api/projects/${enc(project)}/env-schedules`),
  putEnvSchedule: (project, env, body) => req('PUT', `/api/projects/${enc(project)}/environments/${enc(env)}/schedule`, body),
  deleteEnvSchedule: (project, env) => req('DELETE', `/api/projects/${enc(project)}/environments/${enc(env)}/schedule`),
  overrideEnvSchedule: (project, env, action) => req('POST', `/api/projects/${enc(project)}/environments/${enc(env)}/schedule/override`, { action }),
  putEnvGroup: (project, name, env, body) => req('PUT', `/api/projects/${enc(project)}/env-groups/${enc(name)}${env ? `?environment=${enc(env)}` : ''}`, body),
  deleteEnvGroup: (project, name, env) => req('DELETE', `/api/projects/${enc(project)}/env-groups/${enc(name)}${env ? `?environment=${enc(env)}` : ''}`),
  // .env import: the preview parses and compares by key name (never values)
  // against target {app} or {project, environment, group}; the import is
  // one PATCH env_import (merge; remove_missing also drops keys it lacks).
  previewDotenv: (text, t = {}) => req('POST', `/api/import/dotenv?${new URLSearchParams(Object.entries(t).filter(([, v]) => v)).toString()}`, text, { text: true }),
  // service: into that service's own env (over the app's).
  importAppEnv: (id, text, removeMissing, service) => req('PATCH', `/api/apps/${enc(id)}`, { env_import: { dotenv: text, remove_missing: !!removeMissing, ...(service ? { service } : {}) } }),
  importGroupEnv: (project, name, env, text, removeMissing) => req('PATCH', `/api/projects/${enc(project)}/env-groups/${enc(name)}${env ? `?environment=${enc(env)}` : ''}`, { env_import: { dotenv: text, remove_missing: !!removeMissing } }),
  // Secret stores: views carry auth and used_by, never credentials. PUT
  // without credentials keeps the stored ones. Test: { ok, error?, found? }.
  secretStores: (project) => req('GET', `/api/projects/${enc(project)}/secret-stores`),
  putSecretStore: (project, name, body) => req('PUT', `/api/projects/${enc(project)}/secret-stores/${enc(name)}`, body),
  deleteSecretStore: (project, name) => req('DELETE', `/api/projects/${enc(project)}/secret-stores/${enc(name)}`),
  testSecretStore: (project, name, body) => req('POST', `/api/projects/${enc(project)}/secret-stores/${enc(name)}/test`, body),
  logDrains: (project) => req('GET', `/api/projects/${enc(project)}/log-drains`),
  putLogDrain: (project, name, body) => req('PUT', `/api/projects/${enc(project)}/log-drains/${enc(name)}`, body),
  deleteLogDrain: (project, name) => req('DELETE', `/api/projects/${enc(project)}/log-drains/${enc(name)}`),
  testLogDrain: (project, name) => req('POST', `/api/projects/${enc(project)}/log-drains/${enc(name)}/test`),
  logExclusions: (project) => req('GET', `/api/projects/${enc(project)}/log-exclusions`),
  putLogExclusions: (project, exclude, extra) => req('PUT', `/api/projects/${enc(project)}/log-exclusions`, { exclude, ...extra }),
  previewLogExclusion: (project, rule) => req('POST', `/api/projects/${enc(project)}/log-exclusions/preview`, rule),
  // opts: { ttl: '8h' (removed when it runs out), data: 'previews' or a list like previews.data }
  copyEnv: (project, name, from, opts = {}) => req('POST', `/api/projects/${enc(project)}/environments`, { name, from, ...opts }),
  // ttl: expire this long from now; '' keeps the environment for good.
  envTTL: (project, env, ttl) => req('PATCH', `/api/projects/${enc(project)}/environments/${enc(env)}`, { ttl }),
  // Two environments side by side (apps and databases by name; env keys
  // only as equal or different) and promoting apps from one to the other:
  // body { from, to, apps?, image?, resources?, env?: 'keys'|'values', dry_run? }.
  compareEnvs: (project, from, to) => req('GET', `/api/projects/${enc(project)}/compare?from=${enc(from)}&to=${enc(to)}`),
  promote: (project, body) => req('POST', `/api/projects/${enc(project)}/promote`, body),
  // Env matrix: one app's env keys across environments (no values); copy a key's value on the server.
  envMatrix: (project, app) => req('GET', `/api/projects/${enc(project)}/env-matrix?app=${enc(app)}`),
  envMatrixCopy: (project, body) => req('POST', `/api/projects/${enc(project)}/env-matrix/copy`, body),
  // Release pipeline: each app in each stage and its move to the next.
  pipeline: (project) => req('GET', `/api/projects/${enc(project)}/pipeline`),
  deleteEnv: (project, env, purge) => req('DELETE', `/api/projects/${enc(project)}/environments/${enc(env)}${purge ? '?purge_data=true' : ''}`),

  // Projects as code. Export: YAML text (or JSON with format "json"). Plan and
  // apply take the file as is; apply runs only the plan it names (409 if the
  // state changed since) and stops at the first failing change (422, same shape).
  asCode: (body) => req('POST', '/api/as-code', body), // a form's record as flotila.yaml, CLI, curl, Terraform
  exportProject: (p, format) => req('GET', `/api/projects/${enc(p)}/export${format === 'json' ? '?format=json' : ''}`, undefined, { raw: true }).then((r) => r.text()),
  // vars: the values of the file's ${NAME}; null for a file without any.
  plan: (file, prune, vars = null) => req('POST', `/api/plan${prune ? '?prune=true' : ''}`, vars ? { file, vars } : file, { text: !vars }),
  apply: (file, planId, prune, vars = null) => req('POST', `/api/apply?plan=${enc(planId)}${prune ? '&prune=true' : ''}`, vars ? { file, vars } : file, { text: !vars }),
  // docker-compose file → { yaml: flotila.yaml, warnings: [...] }. Changes nothing.
  // files: {path: text} of the local files the compose file references (env_file, configs, secrets).
  // The deploy button: {repo, ref, path, github, git, project, environment} → what the repository needs (changes nothing).
  detectRepo: (params) => req('GET', `/api/detect?${new URLSearchParams(params)}`),
  importCompose: (src, project, env, files, sizePresets = false) => req('POST', `/api/import/compose?project=${enc(project)}&environment=${enc(env)}${sizePresets ? '&size_presets=true' : ''}`,
    files && Object.keys(files).length ? { compose: src, files } : src, { text: !(files && Object.keys(files).length) }),
  // A docker run command → the compose import's answer. Changes nothing.
  importDockerRun: (command, project, env, files) => req('POST', `/api/import/docker-run?project=${enc(project)}&environment=${enc(env)}`,
    files && Object.keys(files).length ? { command, files } : command, { text: !(files && Object.keys(files).length) }),
  // Heroku's Procfile + app.json → { project, yaml, warnings }. Changes nothing.
  importHeroku: (procfile, appJson, project, env, repo = '') => req('POST', `/api/import/heroku?project=${enc(project)}&environment=${enc(env)}&repo=${enc(repo)}`, { procfile, app_json: appJson }),
  // A Render Blueprint (render.yaml) → { project, yaml, warnings }. Changes nothing.
  importRender: (src, project, env, repo = '') => req('POST', `/api/import/render?project=${enc(project)}&environment=${enc(env)}&repo=${enc(repo)}`, src, { text: true }),
  // Kubernetes manifests (YAML documents) → { project, yaml, warnings }. Changes nothing.
  importKubernetes: (src, project, env) => req('POST', `/api/import/kubernetes?project=${enc(project)}&environment=${enc(env)}`, src, { text: true }),

  // Cloud accounts (admin): provider API tokens autoscaling groups use.
  clouds: () => req('GET', '/api/clouds'),
  cloud: (n) => req('GET', `/api/clouds/${enc(n)}`),
  putCloud: (n, body) => req('PUT', `/api/clouds/${enc(n)}`, body),
  deleteCloud: (n) => req('DELETE', `/api/clouds/${enc(n)}`),
  cloudOptions: (n) => req('GET', `/api/clouds/${enc(n)}/options`),
  // Cluster autoscaling groups (admin): node pools kept between min and max.
  groups: () => req('GET', '/api/autoscaling'),
  group: (n) => req('GET', `/api/autoscaling/${enc(n)}`),
  putGroup: (n, body) => req('PUT', `/api/autoscaling/${enc(n)}`, body),
  deleteGroup: (n) => req('DELETE', `/api/autoscaling/${enc(n)}`),
  checkGroup: (n, dry) => req('POST', `/api/autoscaling/${enc(n)}/check${dry ? '?dry_run=true' : ''}`),
  // The MCP endpoint's tools for this user (what an AI agent with the same
  // role would get).
  mcpTools: async () => (await req('POST', '/api/mcp', { jsonrpc: '2.0', id: 1, method: 'tools/list' })).result.tools,
  // The event log (deploys, builds, rollouts, alerts, API writes). params:
  // { after | before, limit, type, project }; answers { events, next }.
  // Changes waiting in protected environments. params: { status, project,
  // target }; approve applies the change as it was asked for.
  approvals: (params = {}) => req('GET', '/api/approvals' + (Object.keys(params).length ? '?' + new URLSearchParams(params) : '')),
  // force: apply a stale change (its target changed since it was asked for).
  approve: (id, comment, force) => req('POST', `/api/approvals/${enc(id)}/approve`, { comment, ...(force ? { force } : {}) }),
  rejectApproval: (id, comment) => req('POST', `/api/approvals/${enc(id)}/reject`, { comment }),
  // Just-in-time access: requests (mine and those I decide), ask, decide.
  access: () => req('GET', '/api/access'),
  requestAccess: (body) => req('POST', '/api/access', body),
  accessAction: (id, action, note) => req('POST', `/api/access/${enc(id)}/${action}`, note ? { note } : {}),
  // Service level objectives: an app's (budget, burn, history), every one's.
  appSLO: (id) => req('GET', `/api/apps/${enc(id)}/slo`),
  slos: (project) => req('GET', '/api/slos' + (project ? `?project=${encodeURIComponent(project)}` : '')),
  events: (params = {}) => req('GET', '/api/events' + (Object.keys(params).length ? '?' + new URLSearchParams(params) : '')),
  // The hash chain of the event log (admin): check it, export it as JSON lines.
  verifyEvents: () => req('GET', '/api/events/verify'),
  auditSinks: () => req('GET', '/api/audit-stream'),
  putAuditSink: (name, body) => req('PUT', `/api/audit-stream/sinks/${enc(name)}`, body),
  deleteAuditSink: (name) => req('DELETE', `/api/audit-stream/sinks/${enc(name)}`),
  testAuditSink: (name) => req('POST', `/api/audit-stream/sinks/${enc(name)}/test`),
  exportEvents: () => req('GET', '/api/events/export', undefined, { raw: true }).then((r) => r.text()),
  // Signed outgoing webhooks of a project (admin). The secret comes back
  // only from a create or rotate_secret.
  webhooks: (p) => req('GET', `/api/projects/${enc(p)}/webhooks`),
  webhook: (p, n) => req('GET', `/api/projects/${enc(p)}/webhooks/${enc(n)}`),
  putWebhook: (p, n, body) => req('PUT', `/api/projects/${enc(p)}/webhooks/${enc(n)}`, body),
  deleteWebhook: (p, n) => req('DELETE', `/api/projects/${enc(p)}/webhooks/${enc(n)}`),
  testWebhook: (p, n) => req('POST', `/api/projects/${enc(p)}/webhooks/${enc(n)}/test`),
  // Uptime checks and public status pages.
  checks: () => req('GET', '/api/checks'),
  check: (id) => req('GET', `/api/checks/${enc(id)}`),
  putCheck: (id, body, rotateToken) => req('PUT', `/api/checks/${enc(id)}${rotateToken ? '?rotate_token=true' : ''}`, body),
  deleteCheck: (id) => req('DELETE', `/api/checks/${enc(id)}`),
  runCheck: (id) => req('POST', `/api/checks/${enc(id)}/run`),
  statusPages: () => req('GET', '/api/status-pages'),
  statusPage: (n) => req('GET', `/api/status-pages/${enc(n)}`),
  putStatusPage: (n, body) => req('PUT', `/api/status-pages/${enc(n)}`, body),
  deleteStatusPage: (n) => req('DELETE', `/api/status-pages/${enc(n)}`),
  createIncident: (n, body) => req('POST', `/api/status-pages/${enc(n)}/incidents`, body),
  updateIncident: (n, id, body) => req('POST', `/api/status-pages/${enc(n)}/incidents/${enc(id)}`, body),
  // Masking rules' dry run: {db, checks:[{table,column,rule,rows,warning}]}.
  checkMasking: (id, body) => req('POST', `/api/addons/${enc(id)}/masking/check`, body ?? {}),
  // Temporary database credentials: creating answers {credential, password, connection} once.
  tempCredentials: (id) => req('GET', `/api/addons/${enc(id)}/temp-credentials`),
  createTempCredential: (id, body) => req('POST', `/api/addons/${enc(id)}/temp-credentials`, body, { reason: body?.reason }),
  revokeTempCredential: (id, user) => req('DELETE', `/api/addons/${enc(id)}/temp-credentials/${enc(user)}`),
  // Deploy hooks of an app: creating one answers its token and url once.
  deployHooks: (id) => req('GET', `/api/apps/${enc(id)}/hooks`),
  createDeployHook: (id, body) => req('POST', `/api/apps/${enc(id)}/hooks`, body),
  deleteDeployHook: (id, name) => req('DELETE', `/api/apps/${enc(id)}/hooks/${enc(name)}`),
  scheduledDeploys: (id) => req('GET', `/api/apps/${enc(id)}/scheduled`),
  scheduleDeploy: (id, body) => req('POST', `/api/apps/${enc(id)}/scheduled`, body),
  cancelScheduledDeploy: (id, sid) => req('DELETE', `/api/apps/${enc(id)}/scheduled/${enc(sid)}`),
  patchDeployHook: (id, name, body) => req('PATCH', `/api/apps/${enc(id)}/hooks/${enc(name)}`, body),
  deleteIncident: (n, id) => req('DELETE', `/api/status-pages/${enc(n)}/incidents/${enc(id)}`),
  // Subscribers: [{id,kind:email|webhook,email,url,confirmed,created,by}]; adding a webhook answers its secret once.
  statusSubscribers: (n) => req('GET', `/api/status-pages/${enc(n)}/subscribers`),
  addStatusSubscriber: (n, body) => req('POST', `/api/status-pages/${enc(n)}/subscribers`, body),
  deleteStatusSubscriber: (n, id) => req('DELETE', `/api/status-pages/${enc(n)}/subscribers/${enc(id)}`),
  createMaintenance: (n, body) => req('POST', `/api/status-pages/${enc(n)}/maintenance`, body),
  deleteMaintenance: (n, id) => req('DELETE', `/api/status-pages/${enc(n)}/maintenance/${enc(id)}`),
  // A private page's feed token: {token, urls: {"feed.atom", "feed.rss", "status.json", "embed", "badge.svg"}}; rotate makes a new one.
  statusFeedToken: (n) => req('GET', `/api/status-pages/${enc(n)}/feed-token`),
  rotateStatusFeedToken: (n) => req('POST', `/api/status-pages/${enc(n)}/feed-token`),
  // Image watches: look for newer tags of labelled apps, notify or roll out.
  watches: () => req('GET', '/api/watches'),
  watch: (n) => req('GET', `/api/watches/${enc(n)}`),
  putWatch: (n, body) => req('PUT', `/api/watches/${enc(n)}`, body),
  deleteWatch: (n) => req('DELETE', `/api/watches/${enc(n)}`),
  checkWatch: (n, { dry = false, retry = false } = {}) =>
    req('POST', `/api/watches/${enc(n)}/check${dry ? '?dry_run=true' : retry ? '?retry=true' : ''}`),

  // Templates: an app with its databases in one step. deploy body:
  // {project, environment, name, params, dry_run} → {plan:{changes}, notes};
  // 409 if a name is taken, 422 with per-change done/error if it failed.
  templates: () => req('GET', '/api/templates'),
  template: (n) => req('GET', `/api/templates/${enc(n)}`),
  putTemplate: (n, src) => req('PUT', `/api/templates/${enc(n)}`, src, { text: true }),
  deleteTemplate: (n) => req('DELETE', `/api/templates/${enc(n)}`),
  deployTemplate: (n, body) => req('POST', `/api/templates/${enc(n)}/deploy`, body),
  // An app (with its linked databases) as a template: {name, title,
  // description, env: {KEY: input|secret|omit}, include_values, save,
  // replace} → {name, yaml, inputs, notes, saved}.
  appTemplate: (id, body) => req('POST', `/api/apps/${enc(id)}/template`, body),
  templateUpdate: (id) => req('GET', `/api/apps/${enc(id)}/template-update`),
  applyTemplateUpdate: (id, body, overrideFreeze = false) => req('POST', `/api/apps/${enc(id)}/template-update${overrideFreeze ? '?override_freeze=true' : ''}`, body),
  templateUpdates: () => req('GET', '/api/template-updates'),
  // Clone an app into another environment or project: { app, status, links, env_keys, env_values, dropped, approval? }.
  cloneApp: (id, body) => req('POST', `/api/apps/${enc(id)}/clone`, body),
  // Template registries (index.json at a URL, cached in Nomad Variables);
  // their templates are "registry:name". Refresh: 502 with {error, registry}.
  templateRegistries: () => req('GET', '/api/template-registries'),
  putTemplateRegistry: (n, body) => req('PUT', `/api/template-registries/${enc(n)}`, body),
  deleteTemplateRegistry: (n) => req('DELETE', `/api/template-registries/${enc(n)}`),
  refreshTemplateRegistry: (n) => req('POST', `/api/template-registries/${enc(n)}/refresh`),

  // Partial update: {"services":{"web":{"count":3}}} merges per service.
  patchApp: (id, body, etag) => req('PATCH', `/api/apps/${enc(id)}`, body, { ifMatch: etag }),
  // Undo the app's last change: GET what it would do {available, code, reason, action, reverts, changes, etag};
  // POST it with the ETag seen after the change (412 when it changed since).
  undoPlan: (id) => req('GET', `/api/apps/${enc(id)}/undo`),
  undoApp: (id, etag) => req('POST', `/api/apps/${enc(id)}/undo`, etag ? { etag } : {}),
  // Env history: versions with key names (never values); restore = PATCH env_restore.
  envHistory: (id) => req('GET', `/api/apps/${enc(id)}/env/history`),
  // Notes of an app or a database (kind 'apps' | 'addons'): Markdown, previous versions kept.
  notes: (kind, id) => req('GET', `/api/${kind}/${enc(id)}/notes`),
  // {text, version?} → the note (409 when someone else saved after version)
  putNotes: (kind, id, body) => req('PUT', `/api/${kind}/${enc(id)}/notes`, body),
  noteVersion: (kind, id, v) => req('GET', `/api/${kind}/${enc(id)}/notes/versions/${v}`),
  // Stale secrets: when each env key last changed (names, never values).
  envAges: (id) => req('GET', `/api/apps/${enc(id)}/env/ages`),
  // New generated values for env keys (#792): {keys, service?, format?}; never returned.
  rotateEnv: (id, body) => req('POST', `/api/apps/${enc(id)}/env/rotate`, body),
  rotateGroupEnv: (project, name, env, body) => req('POST', `/api/projects/${enc(project)}/env-groups/${enc(name)}/rotate${env ? `?environment=${enc(env)}` : ''}`, body),
  // Idle apps: {project, days, notify, traffic, metrics, currency, apps: [{id, status, signals, reasons, monthly_cost, suggestions, ...}], idle, unknown, idle_cost}.
  idleApps: (name, days) => req('GET', `/api/projects/${enc(name)}/idle` + (days ? `?days=${days}` : '')),
  // Access review (admin of the project): rows with flags and revoke actions; attest; reminder interval.
  accessReview: (name) => req('GET', `/api/projects/${enc(name)}/access-review`),
  attestAccessReview: (name, note) => req('POST', `/api/projects/${enc(name)}/access-review/attest`, { note }),
  accessReviewSettings: (name, everyDays) => req('PUT', `/api/projects/${enc(name)}/access-review/settings`, { every_days: everyDays }),
  downloadAccessReview: async (name) => {
    const href = URL.createObjectURL(await (await req('GET', `/api/projects/${enc(name)}/access-review?format=csv`, undefined, { raw: true })).blob())
    Object.assign(document.createElement('a'), { href, download: `${name}-access-review.csv` }).click()
    setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  // A row's revoke action as the server described it (an existing route).
  accessRevoke: (a) => req(a.method, a.path, a.body),
  secretRotations: (name) => req('GET', `/api/projects/${enc(name)}/secret-rotations`),
  staleSecrets: (name, all) => req('GET', `/api/projects/${enc(name)}/stale-secrets` + (all ? '?all=true' : '')),
  restoreEnv: (id, version) => req('PATCH', `/api/apps/${enc(id)}`, { env_restore: version }),
  // CI trust rules (keyless deploys from GitHub Actions / GitLab CI).
  ciTrust: (project) => req('GET', `/api/projects/${enc(project)}/ci-trust`),
  putCITrust: (project, name, body) => req('PUT', `/api/projects/${enc(project)}/ci-trust/${enc(name)}`, body),
  deleteCITrust: (project, name) => req('DELETE', `/api/projects/${enc(project)}/ci-trust/${enc(name)}`),
  // Status badges (admin): [{id, kind, target, metric, label, value, color}]; create returns the URL once.
  badges: (project) => req('GET', `/api/projects/${enc(project)}/badges`),
  createBadge: (project, body) => req('POST', `/api/projects/${enc(project)}/badges`, body),
  deleteBadge: (project, id) => req('DELETE', `/api/projects/${enc(project)}/badges/${enc(id)}`),
  // Share links: a frozen, masked snapshot of logs, a trace, a deploy diff or an error group
  // behind /s/<token> (shown once). {shares, public_allowed}.
  createShare: (body) => req('POST', '/api/shares', body),
  myShares: () => req('GET', '/api/shares'),
  projectShares: (project) => req('GET', `/api/projects/${enc(project)}/shares`),
  deleteShare: (id) => req('DELETE', `/api/shares/${enc(id)}`),
  // Uploaded TLS certificates (admin of the project): facts only, never the key.
  certificates: (project) => req('GET', `/api/projects/${enc(project)}/certificates`),
  uploadCertificate: (project, body) => req('POST', `/api/projects/${enc(project)}/certificates`, body),
  deleteCertificate: (project, id) => req('DELETE', `/api/projects/${enc(project)}/certificates/${enc(id)}`),
  // The project's logins in the managed build registry (no passwords);
  // rotate: new passwords for both (project admin).
  projectRegistry: (project) => req('GET', `/api/projects/${enc(project)}/registry`),
  rotateProjectRegistry: (project) => req('POST', `/api/projects/${enc(project)}/registry/rotate`),
  domainClaims: (project) => req('GET', `/api/projects/${enc(project)}/domains`),
  addDomainClaim: (project, domain) => req('POST', `/api/projects/${enc(project)}/domains`, { domain }),
  verifyDomainClaim: (project, domain) => req('POST', `/api/projects/${enc(project)}/domains/${enc(domain)}/verify`),
  deleteDomainClaim: (project, domain) => req('DELETE', `/api/projects/${enc(project)}/domains/${enc(domain)}`),
  // Managed DNS records of the project's app domains: {manage, available, unavailable, provider, provider_name, targets, checked, error, names: [{name, apps, managed, status, reason, message, zone, addresses, foreign, checked, changed}]}.
  managedDNS: (project) => req('GET', `/api/projects/${enc(project)}/dns`),
  putManagedDNS: (project, b) => req('PUT', `/api/projects/${enc(project)}/dns`, b),
  syncManagedDNS: (project) => req('POST', `/api/projects/${enc(project)}/dns/sync`),
  domainExpiry: () => req('GET', '/api/domains/expiry'),
  projectDomainExpiry: (project) => req('GET', `/api/projects/${enc(project)}/domains/expiry`),
  refreshDomainExpiry: (project, b) => req('POST', project ? `/api/projects/${enc(project)}/domains/expiry/refresh` : '/api/domains/expiry/refresh', b),
  putDomainExpirySettings: (b) => req('PUT', '/api/domains/expiry/settings', b),
  domainSettings: () => req('GET', '/api/domain-settings'),
  // The cluster's apps domain (admin): {domain, since, by, wildcard, example, edge_dns: {configured, wildcard}, dns: {name, addresses, edge_ips, status, finding, checked}}.
  appsDomain: () => req('GET', '/api/cluster/apps-domain'),
  putAppsDomain: (b) => req('PUT', '/api/cluster/apps-domain', b),
  // The name an app's service gets under the apps domain ({domain: ''} when there is none).
  suggestDomain: (project, environment, name, service = 'web') => req('GET', `/api/projects/${enc(project)}/apps-domain?${new URLSearchParams({ environment, name, service })}`),
  putDomainSettings: (b) => req('PUT', '/api/domain-settings', b),
  // Rollouts: one merge patch across every app a label selector matches.
  rollouts: () => req('GET', '/api/rollouts'),
  rollout: (id) => req('GET', `/api/rollouts/${enc(id)}`),
  createRollout: (body) => req('POST', '/api/rollouts', body),
  rolloutAction: (id, action) => req('POST', `/api/rollouts/${enc(id)}/${action}`),

  // Accounts. Tokens live under /api/me/tokens (own) or /api/users/<name>/tokens (admin).
  changePassword: (current, next) => req('PUT', '/api/me/password', { current, new: next }),
  tokens: (base) => req('GET', base),
  // opts: { projects, role, allow_ips, scopes } limit the token (empty = the user's access;
  // scopes: read, deploy, env, logs, exec, addons, admin);
  // expires_in ("90d", "12h") or expires_at set its expiry.
  createToken: (base, name, opts = {}) => req('POST', base, { name, ...opts }),
  revokeToken: (base, id) => req('DELETE', `${base}/${enc(id)}`),
  // A token's IP allowlist (CIDRs; [] = anywhere).
  setTokenAllowIPs: (base, id, allowIPs) => req('PATCH', `${base}/${enc(id)}`, { allow_ips: allowIPs }),
  // Narrow a token's scopes and/or projects ({scopes, projects}; null keeps one).
  narrowToken: (base, id, { scopes, projects }) => req('PATCH', `${base}/${enc(id)}`, { ...(scopes ? { scopes } : {}), ...(projects ? { projects } : {}) }),
  tokenUsage: (id) => req('GET', `/api/tokens/${enc(id)}/usage`),
  // The cluster's maximum token lifetime ({ max_days }, 0 = none; admin to
  // change) and every user's tokens idle for days (admin).
  tokenSettings: () => req('GET', '/api/tokens/settings'),
  putTokenSettings: (maxDays) => req('PUT', '/api/tokens/settings', { max_days: maxDays }),
  unusedTokens: (days = 30) => req('GET', `/api/tokens/unused?days=${days}`),
  users: () => req('GET', '/api/users'),
  // On-call: schedules, escalation policies, incidents, settings, and
  // the caller's own contact methods.
  oncallSchedules: () => req('GET', '/api/oncall/schedules'),
  oncallSchedule: (id, days = 14) => req('GET', `/api/oncall/schedules/${enc(id)}?days=${days}`),
  putSchedule: (id, body) => req('PUT', `/api/oncall/schedules/${enc(id)}`, body),
  deleteSchedule: (id) => req('DELETE', `/api/oncall/schedules/${enc(id)}`),
  putOverrides: (id, overrides) => req('PUT', `/api/oncall/schedules/${enc(id)}/overrides`, { overrides }),
  // The schedule's shifts (past week, next 90 days) as an .ics file,
  // fetched into a blob so a bearer token or the mock works too.
  downloadScheduleCalendar: async (id) => {
    const href = URL.createObjectURL(await (await req('GET', `/api/oncall/schedules/${enc(id)}/calendar.ics`, undefined, { raw: true })).blob())
    Object.assign(document.createElement('a'), { href, download: `oncall-${id}.ics` }).click()
    setTimeout(() => URL.revokeObjectURL(href), 30000)
  },
  oncallPolicies: () => req('GET', '/api/oncall/policies'),
  putPolicy: (id, body) => req('PUT', `/api/oncall/policies/${enc(id)}`, body),
  deletePolicy: (id) => req('DELETE', `/api/oncall/policies/${enc(id)}`),
  oncallIncidents: (all = false) => req('GET', `/api/oncall/incidents${all ? '?all=true' : ''}`),
  oncallIncident: (id) => req('GET', `/api/oncall/incidents/${enc(id)}`),
  ackIncident: (id) => req('POST', `/api/oncall/incidents/${enc(id)}/ack`),
  resolveIncident: (id) => req('POST', `/api/oncall/incidents/${enc(id)}/resolve`),
  // Incidents with filters: {project, state (open|unacknowledged|acknowledged|resolved|all),
  // days, limit, offset}; empty values are left out.
  incidents: (q = {}) => {
    const qs = new URLSearchParams(Object.entries(q).filter(([, v]) => v !== '' && v != null)).toString()
    return req('GET', `/api/oncall/incidents${qs ? '?' + qs : ''}`)
  },
  // {days, projects: [{project, incidents, acknowledged, resolved, open, mtta_s, mttr_s}]}
  incidentStats: (days = 30, project = '') => req('GET', `/api/oncall/incidents/stats?days=${days}${project ? `&project=${enc(project)}` : ''}`),
  addIncidentNote: (id, text) => req('POST', `/api/oncall/incidents/${enc(id)}/notes`, { text }),
  // Comment threads (kind deploy|build|approval|incident; id deploy <app>:<seq>, build <app>:<build>).
  comments: (kind, id) => req('GET', `/api/comments/${kind}/${enc(id)}`),
  addComment: (kind, id, text) => req('POST', `/api/comments/${kind}/${enc(id)}`, { text }),
  editComment: (kind, id, n, text) => req('PATCH', `/api/comments/${kind}/${enc(id)}/${n}`, { text }),
  deleteComment: (kind, id, n) => req('DELETE', `/api/comments/${kind}/${enc(id)}/${n}`),
  // Postmortem: {summary, impact, root_cause (Markdown), action_items: [{text, owner, done}],
  // status (draft|published), author, updated, published: {page, incident, update, by}}.
  postmortem: (id) => req('GET', `/api/oncall/incidents/${enc(id)}/postmortem`),
  putPostmortem: (id, body) => req('PUT', `/api/oncall/incidents/${enc(id)}/postmortem`, body),
  deletePostmortem: (id) => req('DELETE', `/api/oncall/incidents/${enc(id)}/postmortem`),
  // {page, incident ('' = new, with title, impact), message} → {postmortem, status_incident}
  publishPostmortem: (id, body) => req('POST', `/api/oncall/incidents/${enc(id)}/postmortem/publish`, body),
  // Inbound alert endpoints: [{id, project, name, format, policy, last_used, last_status, recent}];
  // a PUT that creates one returns {endpoint, token, url} (the URL once).
  inboundEndpoints: () => req('GET', '/api/oncall/inbound'),
  putInboundEndpoint: (id, body) => req('PUT', `/api/oncall/inbound/${enc(id)}`, body),
  deleteInboundEndpoint: (id) => req('DELETE', `/api/oncall/inbound/${enc(id)}`),
  oncallSettings: () => req('GET', '/api/oncall/settings'),
  putOncallSettings: (body) => req('PUT', '/api/oncall/settings', body),
  myContacts: () => req('GET', '/api/me/contacts'),
  putMyContacts: (list) => req('PUT', '/api/me/contacts', list),
  testMyContacts: () => req('POST', '/api/me/contacts/test'),
  // The caller's on-call calendar feed: {enabled, created}; POST makes
  // (or replaces) it → {url} shown once; DELETE turns it off.
  myCalendarFeed: () => req('GET', '/api/me/oncall/calendar'),
  createMyCalendarFeed: () => req('POST', '/api/me/oncall/calendar'),
  deleteMyCalendarFeed: () => req('DELETE', '/api/me/oncall/calendar'),
  // The caller's Slack links {links: [{id, team, slack_user, slack_name, via,
  // linked}], channels: [names with buttons]}; a one-time link code typed
  // into Slack as /flotila link CODE; unlinking one.
  mySlack: () => req('GET', '/api/me/slack'),
  createSlackCode: () => req('POST', '/api/me/slack/code'),
  deleteSlackLink: (id) => req('DELETE', `/api/me/slack/links/${encodeURIComponent(id)}`),
  // Personal notifications (own only): {subscriptions: [{project ('*' = all),
  // events, only_mine, via: ['email' | 'contacts' | 'contact-<n>']}],
  // quiet: {from, to, time_zone}}; the GET adds events, contacts (kinds), email.
  myNotifications: () => req('GET', '/api/me/notifications'),
  inbox: (q = {}) => req('GET', '/api/me/inbox' + (Object.keys(q).length ? '?' + new URLSearchParams(q) : '')),
  inboxRead: (body) => req('POST', '/api/me/inbox/read', body),
  prefs: () => req('GET', '/api/me/prefs'),
  putPrefs: (body) => req('PUT', '/api/me/prefs', body),
  putMyNotifications: (body) => req('PUT', '/api/me/notifications', body),
  // Omitted fields keep their value; projects [] = every project.
  putUser: (name, body) => req('PUT', `/api/users/${enc(name)}`, body),
  deleteUser: (name) => req('DELETE', `/api/users/${enc(name)}`),
  resetTotp: (name) => req('DELETE', `/api/users/${enc(name)}/totp`),
  resetPasskeys: (name) => req('DELETE', `/api/users/${enc(name)}/passkeys`),
  // Browser sessions: own under /api/me/sessions, a user's (admin) under
  // /api/users/<name>/sessions. Revoking all also signs out sessions
  // without a record; others=true keeps the caller's own.
  sessions: (base) => req('GET', base),                            // [{id, created, last_seen, expires, ends, ip, user_agent, method, current}]
  revokeSession: (base, id) => req('DELETE', `${base}/${enc(id)}`),
  revokeSessions: (base, others = false) => req('DELETE', others ? `${base}?others=true` : base),
  // The cluster's session policy { idle_minutes, max_hours } (0 = none; admin to change).
  sessionPolicy: () => req('GET', '/api/sessions/policy'),
  putSessionPolicy: (body) => req('PUT', '/api/sessions/policy', body),
  // API rate limits (admin): { limits, defaults, custom, recent } with requests a
  // minute per class read/write/exec/auth (0 = none); PUT { class: n | null }
  // (null or left out = the default). Counted per replica.
  rateLimits: () => req('GET', '/api/rate-limits'),
  putRateLimits: (body) => req('PUT', '/api/rate-limits', body),
  // Root token mode and the admin allowlist (admin). A 409 with code
  // admin_lockout: the list leaves out the caller; again with confirm.
  hardening: () => req('GET', '/api/hardening'),
  putHardening: (body) => req('PUT', '/api/hardening', body),
  lockdown: () => req('GET', '/api/hardening/lockdown'),
  lockdownOn: (body) => req('POST', '/api/hardening/lockdown', body),
  lockdownOff: () => req('DELETE', '/api/hardening/lockdown'),
  // Announcements (#794): the banners shown to the caller now (all: also
  // dismissed ones; for cluster admins every record), the public ones of the
  // sign-in page, and the admins' create/delete.
  announcements: (all = false) => req('GET', `/api/announcements${all ? '?all=true' : ''}`),
  publicAnnouncements: () => req('GET', '/api/announcements/public'),
  createAnnouncement: (body) => req('POST', '/api/announcements', body),
  deleteAnnouncement: (id) => req('DELETE', `/api/announcements/${enc(id)}`),
  dismissAnnouncement: (id) => req('POST', `/api/announcements/${enc(id)}/dismiss`),
  // The cluster's two-factor policy { enabled, roles ([] = everyone), grace_days,
  // exempt_sso, since } (admin to change). A session past it without a second
  // factor gets 403 {code: '2fa_required'} outside enrolling.
  twoFactorPolicy: () => req('GET', '/api/two-factor/policy'),
  passwordPolicy: () => req('GET', '/api/password-policy'),
  putPasswordPolicy: (body) => req('PUT', '/api/password-policy', body),
  putTwoFactorPolicy: (body) => req('PUT', '/api/two-factor/policy', body),
  adminApproval: () => req('GET', '/api/admin-approval'),
  putAdminApproval: (body) => req('PUT', '/api/admin-approval', body),
  adminApprovals: (status = '') => req('GET', `/api/admin-approvals${status ? `?status=${encodeURIComponent(status)}` : ''}`),
  approveAdminApproval: (id, comment = '') => req('POST', `/api/admin-approvals/${encodeURIComponent(id)}/approve`, { comment }),
  rejectAdminApproval: (id, comment = '') => req('POST', `/api/admin-approvals/${encodeURIComponent(id)}/reject`, { comment }),
  // The dormant accounts and unused tokens policy (admin): { users_days,
  // tokens_days, warn_days, include_managed, exempt_users, exempt_tokens,
  // checked, actions }; the preview with the form's values changed.
  dormancyPolicy: () => req('GET', '/api/dormancy/policy'),
  putDormancyPolicy: (body) => req('PUT', '/api/dormancy/policy', body),
  dormancyPreview: (q = {}) => req('GET', `/api/dormancy/preview?${new URLSearchParams(Object.entries(q).map(([k, v]) => [k, String(v)]))}`),
  // Sign-in history (90 days, newest first): own /api/me/signins, a
  // user's (admin) /api/users/<name>/signins.
  signIns: (base) => req('GET', base),                             // [{time, ip, agent, method, result, reason, new_device}]
  // Teams: members and their roles in projects (bindings).
  teams: () => req('GET', '/api/teams'),
  putTeam: (name, body) => req('PUT', `/api/teams/${enc(name)}`, body),
  deleteTeam: (name) => req('DELETE', `/api/teams/${enc(name)}`),
  // Invites (admin): single-use links to make an account; the token is
  // shown once. The invitee's page reads and accepts one without sign-in.
  invites: () => req('GET', '/api/invites'),
  createInvite: (body) => req('POST', '/api/invites', body),
  revokeInvite: (id) => req('DELETE', `/api/invites/${enc(id)}`),
  invite: (token) => req('GET', `/api/invites/${enc(token)}`),
  // Browser login of the CLI (flotila login): the request a code names,
  // approved (mints the CLI's API token) or denied by the signed-in user.
  cliAuth: (code) => req('GET', `/api/cli-auth/${enc(code)}`),
  approveCliAuth: (code, body) => req('POST', `/api/cli-auth/${enc(code)}/approve`, body ?? {}),
  denyCliAuth: (code) => req('POST', `/api/cli-auth/${enc(code)}/deny`),
  acceptInvite: (token, body) => { setToken(''); return req('POST', `/api/invites/${enc(token)}/accept`, body) },

  // Two-factor sign-in (own account, password session only).
  totp: () => req('GET', '/api/me/totp'),                       // {enabled, recovery_left, has_password}
  totpSetup: () => req('POST', '/api/me/totp'),                 // {secret, url}
  totpConfirm: (code) => req('POST', '/api/me/totp/confirm', { code }), // {recovery_codes}
  totpRecovery: (code) => req('POST', '/api/me/totp/recovery', { code }),
  totpDisable: (code) => req('DELETE', '/api/me/totp', { code }),

  // Passkeys (own account, browser session only). Registration and sign-in
  // are two steps: options for the browser (with a signed state), then its
  // answer (see lib/webauthn.js).
  passkeys: () => req('GET', '/api/me/passkeys'),                // [{id, name, synced, created, last_used}]
  passkeyOptions: () => req('POST', '/api/me/passkeys/options'), // {state, options}
  addPasskey: (body) => req('POST', '/api/me/passkeys', body),   // body: state, name, password?, credential fields
  renamePasskey: (id, name) => req('PATCH', `/api/me/passkeys/${enc(id)}`, { name }),
  deletePasskey: (id) => req('DELETE', `/api/me/passkeys/${enc(id)}`),
  passkeyLoginOptions: () => req('POST', '/api/login/passkey/options'),
  passkeyLogin: (body) => { setToken(''); return req('POST', '/api/login/passkey', body) },

  // Single sign-on providers (admin). client_secret is write-only (has_secret).
  ssoProviders: () => req('GET', '/api/sso/providers'),
  putSsoProvider: (name, body) => req('PUT', `/api/sso/providers/${enc(name)}`, body),
  deleteSsoProvider: (name) => req('DELETE', `/api/sso/providers/${enc(name)}`),
  // [{user, key, groups, at, teams, bindings}]: each linked user's groups at
  // their last sign-in through the provider and what its mappings gave (admin).
  ssoProviderGroups: (name) => req('GET', `/api/sso/providers/${enc(name)}/groups`),
  // SCIM: { token, url } (the token is shown once); DELETE turns it off.
  enableScim: (name) => req('POST', `/api/sso/providers/${enc(name)}/scim`),
  disableScim: (name) => req('DELETE', `/api/sso/providers/${enc(name)}/scim`),
  registries: () => req('GET', '/api/registries'),
  // Shared storage (admin): {configured, managed, status, problems, installed, members, nodes, volumes, backup}.
  // A server's answer has the command to run on it; force: although the data may lose its last copy.
  sharedStorage: () => req('GET', '/api/shared-storage'),
  putSharedStorage: (body) => req('PUT', '/api/shared-storage', body),
  deleteSharedStorage: (force) => req('DELETE', `/api/shared-storage${force ? '?force=true' : ''}`),
  addStorageServer: (body) => req('POST', '/api/shared-storage/servers', body), // {address} or {cloud, location, type}
  // What a cloud account has for one: {provider, network, locations, location, types, ssh_keys}.
  storageCloud: (name) => req('GET', `/api/shared-storage/clouds/${enc(name)}`),
  removeStorageServer: (name, force) => req('DELETE', `/api/shared-storage/servers/${enc(name)}${force ? '?force=true' : ''}`),
  makeStoragePrimary: (name) => req('POST', `/api/shared-storage/servers/${enc(name)}/primary`),
  updateStorageServers: () => req('POST', '/api/shared-storage/update'), // their packages, one server at a time
  backupSharedStorage: () => req('POST', '/api/shared-storage/backup'),
  // The metadata from its backup: time (ISO) or '' for the latest state.
  restoreStorageMetadata: (time) => req('POST', '/api/shared-storage/restore', { time }),
  // Delete a shared volume no app has: its files go an hour later.
  copySharedStorage: () => req('POST', '/api/shared-storage/copy'),
  restoreSharedStorage: () => req('POST', '/api/shared-storage/copy/restore'),
  deleteSharedVolume: (name) => req('DELETE', `/api/shared-storage/volumes/${enc(name)}`),
  detachSharedVolume: (name, node) => req('POST', `/api/shared-storage/volumes/${enc(name)}/detach${node ? `?node=${enc(node)}` : ''}`),
  // The edge (admin): nodes, settings, routes, certificates (checked from
  // outside; cached 2 min unless refresh).
  edge: () => req('GET', '/api/edge'),
  edgeRoutes: () => req('GET', '/api/edge/routes'),
  edgeCertificates: (refresh) => req('GET', `/api/edge/certificates${refresh ? '?refresh=true' : ''}`),
  edgeWAF: (domain) => req('GET', `/api/edge/waf${domain ? `?domain=${encodeURIComponent(domain)}` : ''}`),
  putEdgeSettings: (body) => req('PUT', '/api/edge/settings', body),
  // Edge DNS (admin): A records of the healthy edge nodes.
  edgeDNS: () => req('GET', '/api/edge/dns'),
  edgePages: () => req('GET', '/api/edge/pages'),
  putEdgePages: (body) => req('PUT', '/api/edge/pages', body),
  putEdgeDNS: (body) => req('PUT', '/api/edge/dns', body),
  deleteEdgeDNS: () => req('DELETE', '/api/edge/dns'),
  syncEdgeDNS: () => req('POST', '/api/edge/dns/sync'),
  crowdsec: () => req('GET', '/api/crowdsec'),
  putCrowdSec: (body) => req('PUT', '/api/crowdsec', body),
  crowdsecDecisions: () => req('GET', '/api/crowdsec/decisions'),
  crowdsecBan: (body) => req('POST', '/api/crowdsec/decisions', body),
  crowdsecUnblock: (id) => req('DELETE', `/api/crowdsec/decisions/${id}`),
  crowdsecAlerts: (since = '24h') => req('GET', `/api/crowdsec/alerts?since=${since}`),
  // Platform components (admin): flotila's own jobs; remove optional ones.
  components: () => req('GET', '/api/components'),
  deleteComponent: (key) => req('DELETE', `/api/components/${enc(key)}`),
  // Install or change one from its job file: the form, a plan, then PUT.
  componentInstall: (key) => req('GET', `/api/components/${enc(key)}/install`),
  planComponent: (key, variables) => req('POST', `/api/components/${enc(key)}/plan`, { variables }),
  putComponent: (key, variables) => req('PUT', `/api/components/${enc(key)}`, { variables }),
  // The managed build registry: domain, storage (write-only keys), login.
  registrySettings: () => req('GET', '/api/registry'),
  putRegistrySettings: (body) => req('PUT', '/api/registry', body),
  testRegistryStorage: (body) => req('POST', '/api/registry/test', body),
  // Build image retention: the cluster default of keep_images, off, the last run.
  imageRetention: () => req('GET', '/api/registry/retention'),
  putImageRetention: (body) => req('PUT', '/api/registry/retention', body),
  runImageRetention: () => req('POST', '/api/registry/retention/run'),
  // Platform jobs (backups, drills, WAL) re-rendered after an upgrade: the last run, Re-render now.
  rerender: () => req('GET', '/api/system/rerender'),
  runRerender: () => req('POST', '/api/system/rerender'),
  // Cluster (admin): nodes, servers, drain, join commands.
  cluster: () => req('GET', '/api/cluster'),
  // Capacity per pool: reserved/free, largest free node, 30-day trend, forecast.
  capacity: () => req('GET', '/api/cluster/capacity'),
  // Capacity check of an app spec before saving (nothing stored).
  fitApp: (id, spec) => req('POST', `/api/apps/${encodeURIComponent(id)}/fit`, spec),
  // This replica's own numbers (admin): request rate, errors, routes, loops and leases.
  controlPlane: () => req('GET', '/api/cluster/control-plane'),
  // Platform health checks (admin): {checked, status, counts, checks:[{id, category, title, status, finding, hint, docs, items}]}.
  healthChecks: (refresh) => req('GET', '/api/health/checks' + (refresh ? '?refresh=true' : '')),
  joinCommand: (body) => req('POST', '/api/cluster/join', body),
  drainNode: (id, deadline) => req('POST', `/api/cluster/nodes/${enc(id)}/drain`, { deadline_seconds: deadline }),
  undrainNode: (id) => req('DELETE', `/api/cluster/nodes/${enc(id)}/drain`),
  nodeEligibility: (id, eligible) => req('PUT', `/api/cluster/nodes/${enc(id)}/eligibility`, { eligible }),
  // force: with the machine flotila made for it, although volumes are on it.
  removeNode: (id, force) => req('DELETE', `/api/cluster/nodes/${enc(id)}${force ? '?force=true' : ''}`),
  // A client node in a cloud account: {cloud, location, type, pool, edge} → its machine {name, ...}.
  nodeCloud: (name) => req('GET', `/api/cluster/clouds/${enc(name)}`),
  createNode: (body) => req('POST', '/api/cluster/nodes', body),
  removeMachine: (name) => req('DELETE', `/api/cluster/machines/${enc(name)}`), // one that never joined
  // A node's meta: { meta, entries: [{ key, value, source: config|api, overrides, removed, reserved }] };
  // change: { set: {k: v}, unset: [k], confirm } (confirm: reserved flotila_*/connect.* keys).
  nodeMeta: (id) => req('GET', `/api/cluster/nodes/${enc(id)}/meta`),
  patchNodeMeta: (id, body) => req('PATCH', `/api/cluster/nodes/${enc(id)}/meta`, body),
  // Scheduled node maintenance: windows (scheduled, active, ended, cancelled, failed).
  nodeMaintenance: () => req('GET', '/api/cluster/maintenance'),
  addNodeMaintenance: (id, body) => req('POST', `/api/cluster/nodes/${enc(id)}/maintenance`, body),
  endNodeMaintenance: (id) => req('POST', `/api/cluster/maintenance/${enc(id)}/end`),
  deleteNodeMaintenance: (id) => req('DELETE', `/api/cluster/maintenance/${enc(id)}`),
  clusterUpgrade: () => req('GET', '/api/cluster/upgrade'),
  networkIsolation: () => req('GET', '/api/cluster/network-isolation'),
  putNetworkIsolation: (body) => req('PUT', '/api/cluster/network-isolation', body),
  startUpgrade: (body) => req('POST', '/api/cluster/upgrade', body),
  cancelUpgrade: () => req('POST', '/api/cluster/upgrade/cancel'),
  resumeUpgrade: () => req('POST', '/api/cluster/upgrade/resume'),
  // GitHub App connections.
  githubApps: () => req('GET', '/api/github/apps'),
  createGitHubApp: (body) => req('POST', '/api/github/apps', body),
  deleteGitHubApp: (name) => req('DELETE', `/api/github/apps/${enc(name)}`),
  githubRepos: (name) => req('GET', `/api/github/apps/${enc(name)}/repos`),
  githubBranches: (name, repo) => req('GET', `/api/github/apps/${enc(name)}/branches?repo=${encodeURIComponent(repo)}`),
  // Git connections: GitLab or Gitea/Forgejo with an access token.
  gitConnections: () => req('GET', '/api/git/connections'),
  gitConnection: (name) => req('GET', `/api/git/connections/${enc(name)}`),
  putGitConnection: (name, body) => req('PUT', `/api/git/connections/${enc(name)}`, body),
  deleteGitConnection: (name) => req('DELETE', `/api/git/connections/${enc(name)}`),
  gitRepos: (name) => req('GET', `/api/git/connections/${enc(name)}/repos`),
  gitBranches: (name, repo) => req('GET', `/api/git/connections/${enc(name)}/branches?repo=${encodeURIComponent(repo)}`),
  // GitOps: the project follows a flotila.yaml in git.
  gitops: (project) => req('GET', `/api/projects/${enc(project)}/gitops`),
  putGitops: (project, body) => req('PUT', `/api/projects/${enc(project)}/gitops`, body),
  deleteGitops: (project) => req('DELETE', `/api/projects/${enc(project)}/gitops`),
  sealKey: () => req('GET', '/api/seal/key'),
  seal: (body) => req('POST', '/api/seal', body),
  rotateSealKey: () => req('POST', '/api/seal/key/rotate'),
  deleteSealKey: (id) => req('DELETE', `/api/seal/keys/${enc(id)}`),
  syncGitops: (project, apply) => req('POST', `/api/projects/${enc(project)}/gitops/sync${apply ? '?apply=true' : ''}`),
  putRegistry: (host, body) => req('PUT', `/api/registries/${enc(host)}`, body),
  deleteRegistry: (host) => req('DELETE', `/api/registries/${enc(host)}`),
}

// Reads a text/plain streaming response line by line.
export async function streamLines(res, onLines) {
  const reader = res.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  for (;;) {
    const { value, done } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    const parts = buf.split('\n')
    buf = parts.pop()
    if (parts.length) onLines(parts)
  }
  if (buf) onLines([buf])
}
