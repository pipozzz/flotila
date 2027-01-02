// Demo fixtures, shaped exactly like the real responses (see docs/reference/api.md).
// Used with ?mock or a VITE_MOCK=1 build; never in a normal build path.
import { isDemo } from './demo.js'
import { toYAML } from "./yaml.js"
import { allows, validLicenseID } from "./licenses.js"
import { strength } from "./password.js"
import builtinTemplates from "./mock-templates.json"
const me = { name: 'peter', role: 'admin', via: 'session' }
// Volumes on shared storage, and moves there and back (6 s of copying).
const volumesOn = { 'blog--production--ghost': 'shared' }, volumeMoves = {}

// '8h', '3d' as ms (ephemeral environments).
const mockTTL = (t) => parseInt(t) * (t.endsWith('d') ? 864e5 : t.endsWith('m') ? 6e4 : 36e5)

const projects = [
  { name: 'shop', secrets: { max_age_days: 90, auto_rotate: [{ patterns: ['*_TOKEN', '*_API_KEY', 'SECRET_KEY_BASE'], every_days: 30, environments: ['production'] }] }, pipeline: { stages: [{ environment: 'staging', soak: '2h', max_burn_rate: 2 }, { environment: 'production' }] }, description: 'Storefront, API and background jobs', environments: ['production', 'staging', 'preview', 'pr-412', 'br-feature-checkout'], previews: { from: 'staging', domain: 'preview.shop.example.com', max: 5, data: [{ addon: 'main', mode: 'backup', max_age: '2d' }], branches: ['feature/*', '!feature/wip-*'], max_branches: 3 },
    branch_previews: { 'br-feature-checkout': { branch: 'feature/checkout', repo: 'https://github.com/acme/shop', created: new Date(Date.now() - 26 * 3600e3).toISOString() } }, protected: [{ environment: 'production', approvers: 'release', required: 2 }],
    policies: [{ name: 'production', environments: ['production'], min_instances: 2, verify: true, backups: true }, { name: 'small', mode: 'warn', max_memory_mb: 1024 }, { name: 'no-copyleft', environments: ['production'], licenses: { deny: ['GPL-3.0-only', 'AGPL-3.0-only'] } }, { name: 'known-licenses', mode: 'warn', licenses: { deny: ['unknown'] } }],
    freezes: [{ environments: ['production'], cron: '0 16 * * 5', duration: '64h', time_zone: 'Europe/Bratislava', reason: 'weekend' }, { from: '2026-12-23T00:00:00Z', until: '2027-01-02T00:00:00Z', reason: 'holidays' }], quota: { cpu: 12000, memory_mb: 16384, apps: 10, addons: 4 },
    access: { max_hours: 8, approvers: 'release', break_glass: true },
    budget: { monthly: 1200, environments: { production: 1000 }, basis: 'reserved', thresholds: [80, 100] },
    ephemeral: { preview: { from: 'staging', created_by: 'peter', created: new Date(Date.now() - 3 * 3600e3).toISOString(), expires: new Date(Date.now() + 5 * 3600e3).toISOString(), status: 'active' } },
    apps: { production: 3, staging: 2, preview: 1, 'br-feature-checkout': 1 }, addons: { production: 2, staging: 1, 'pr-412': 1 } },
  { name: 'blog', description: 'Company blog on Ghost', environments: ['production'], apps: { production: 1 }, addons: { production: 1 },
    freezes: [{ from: new Date(Date.now() - 2 * 3600e3).toISOString(), until: new Date(Date.now() + 30 * 3600e3).toISOString(), reason: 'launch week: content only' }] },
  { name: 'analytics', description: 'Self-hosted Plausible', environments: ['production', 'staging'],
    apps: { production: 1, staging: 0 }, addons: { production: 2 } },
  { name: 'sites', description: 'Client sites on Ghost', environments: ['production', 'staging'],
    apps: { production: 4, staging: 1 }, addons: { production: 1, staging: 1 } },
  { name: 'default', description: 'Apps from before projects', environments: ['production'], apps: {}, addons: {} },
]

const svc = (name, port, count, running, extra = {}) => ({ name, port, count, running, ...extra })
const apps = [
  { id: 'shop--production--web', name: 'web', project: 'shop', environment: 'production', image: 'ghcr.io/acme/shop:1.14.2', env_groups: ['mail', 'stripe'],
    domains: ['shop.example.com', 'www.shop.example.com'], status: 'running',
    services: [svc('web', 8080, 3, 3, { autoscale: { min: 2, max: 8, cpu_percent: 70, requests_per_second: 50, cooldown_seconds: 120 } }), svc('worker', 0, 2, 2, { autoscale: { min: 1, max: 10, cooldown_seconds: 120, metric: { target: 100, queue: { addon: 'cache', name: 'queue:default' } } } }), svc('mqtt', 1883, 1, 1, { tcp_port: 10883, allow_ips: ['198.51.100.0/24'] }), svc('turn', 3478, 1, 1, { tcp_port: 10478, udp_port: 10479 })] },
  { id: 'shop--production--api', name: 'api', project: 'shop', environment: 'production', image: 'ghcr.io/acme/shop-api:2.3.0',
    domains: ['api.shop.example.com'], status: 'running', services: [svc('api', 3000, 2, 1)] },
  { id: 'shop--production--cron', name: 'cron', project: 'shop', environment: 'production', image: 'ghcr.io/acme/shop:1.14.2',
    domains: [], status: 'running', services: [svc('scheduler', 0, 1, 1)] },
  { id: 'shop--staging--web', name: 'web', project: 'shop', environment: 'staging', image: 'ghcr.io/acme/shop:1.15.0-rc1',
    domains: ['staging.shop.example.com'], status: 'running', services: [svc('web', 8080, 1, 1), svc('worker', 0, 1, 1)] },
  { id: 'shop--staging--api', name: 'api', project: 'shop', environment: 'staging', image: '',
    domains: ['api.staging.shop.example.com'], status: 'awaiting build', services: [svc('api', 3000, 1, 0)] },
  { id: 'shop--preview--web', name: 'web', project: 'shop', environment: 'preview', image: 'ghcr.io/acme/shop:pr-412',
    domains: ['pr-412.shop.example.com'], status: 'running', services: [svc('web', 8080, 0, 0, { sleeping: true, sleep_after: '30m' })] },
  { id: 'shop--br-feature-checkout--web', name: 'web', project: 'shop', environment: 'br-feature-checkout', image: 'registry.flotila.internal/shop--br-feature-checkout--web:9f3c2a1',
    domains: ['br-feature-checkout-web.preview.shop.example.com'], status: 'running', services: [svc('web', 8080, 0, 0, { sleeping: true, sleep_after: '30m' })] },
  { id: 'blog--production--ghost', name: 'ghost', project: 'blog', environment: 'production', image: 'ghost:6-alpine',
    domains: ['blog.example.com'], status: 'running', services: [svc('ghost', 2368, 1, 1)] },
  { id: 'analytics--production--plausible', name: 'plausible', project: 'analytics', environment: 'production',
    image: 'ghcr.io/plausible/community-edition:v3', domains: ['stats.example.com'], status: 'dead',
    services: [svc('plausible', 8000, 1, 0)] },
  ...['acme', 'bistro', 'studio', 'clinic'].map((n, i) => ({
    id: `sites--production--${n}`, name: n, project: 'sites', environment: 'production', image: 'ghost:5.116',
    domains: [`${n}.example.com`], status: 'running', services: [svc('ghost', 2368, 1, 1)],
    labels: { template: 'ghost', client: n, ...(i < 2 ? { tier: 'pro' } : {}) } })),
  { id: 'sites--staging--acme', name: 'acme', project: 'sites', environment: 'staging', image: 'ghost:5.116',
    domains: ['acme.staging.example.com'], status: 'running', services: [svc('ghost', 2368, 0, 0)], labels: { template: 'ghost', client: 'acme' },
    // Paused (pause.go): scaled to 0 until resumed, the counts kept.
    paused: new Date(Date.now() - 26 * 3600e3).toISOString(), paused_by: 'eva', paused_counts: { ghost: 1 } },
]
for (const a of apps) if (a.project === 'shop') Object.assign(a, { labels: { team: 'storefront' }, builds: true })
// source.from_app: the cron app deploys the web app's builds (a follower).
Object.assign(apps.find((a) => a.id === 'shop--production--cron'), { builds: undefined, from_app: 'shop--production--web' })
apps.find((a) => a.id === 'blog--production--ghost').labels = { template: 'ghost' }

const dbs = [
  { id: 'shop--production--main', name: 'main', kind: 'postgres', version: '17.2', updates: { minor: 'apply', window: { cron: '0 3 * * 0', duration: '2h', time_zone: 'Europe/Bratislava' } }, pg_extensions: ['pg_trgm', 'uuid-ossp', 'citext'], params: { max_connections: '200', work_mem: '16MB', statement_timeout: '30s' }, status: 'running', running: 2, node: 'node-2', backup: true, project: 'shop', environment: 'production', replicas: 1, pooler: true, insights: true, maintenance: { schedule: '0 3 * * 0' }, masking: [{ table: 'users', column: 'email', rule: 'email' }, { table: 'users', column: 'phone', rule: 'phone' }, { table: 'audit_log', rule: 'truncate' }] },
  { id: 'shop--production--cache', name: 'cache', kind: 'redis', version: '8', status: 'running', running: 1, node: 'node-1', backup: false, project: 'shop', environment: 'production' },
  { id: 'shop--pr-412--main', name: 'main', kind: 'postgres', version: '17', status: 'running', running: 1, node: 'node-1', backup: false, project: 'shop', environment: 'pr-412' },
  { id: 'shop--staging--main', name: 'main', kind: 'postgres', version: '17', status: 'running', running: 1, node: 'node-3', backup: false, project: 'shop', environment: 'staging', refresh: { from: 'shop--production--main', schedule: '0 4 * * 1', mask: true, stop_apps: true } },
  { id: 'blog--production--sessions', name: 'sessions', kind: 'valkey', version: '9.2-alpine', status: 'running', running: 1, node: 'node-2', backup: true, project: 'blog', environment: 'production', redis: { maxmemory: '200mb', maxmemory_policy: 'allkeys-lru' }, params: { 'notify-keyspace-events': 'Ex' } },
  { id: 'blog--production--db', name: 'db', kind: 'mysql', version: '8.4', status: 'running', running: 2, node: 'node-3', backup: true, project: 'blog', environment: 'production', replicas: 1 },
  { id: 'analytics--production--events', name: 'events', kind: 'postgres', version: '16', extensions: ['vector'], pg_extensions: ['vector', 'pg_trgm'], status: 'running', running: 1, node: 'node-1', backup: true, project: 'analytics', environment: 'production' },
  { id: 'sites--production--mysql', name: 'mysql', kind: 'mysql', version: '8.4', status: 'running', running: 1, node: 'node-1', backup: true, project: 'sites', environment: 'production' },
  { id: 'sites--staging--mysql', name: 'mysql', kind: 'mysql', version: '8.4', status: 'running', running: 1, node: 'node-2', backup: true, project: 'sites', environment: 'staging' },
  { id: 'sites--production--forum', name: 'forum', kind: 'mariadb', version: '11.4', status: 'running', running: 1, node: 'node-2', backup: true, project: 'sites', environment: 'production' },
  { id: 'analytics--production--docs', name: 'docs', kind: 'mongodb', version: '8.2', status: 'running', running: 1, node: 'node-3', backup: true, project: 'analytics', environment: 'production', profile: { slowms: 100 } },
  { id: 'shop--staging--edge', name: 'edge', kind: 'libsql', version: 'v0.24.33', status: 'running', running: 1, node: 'node-1', backup: false, project: 'shop', environment: 'staging' },
  { id: 'analytics--production--clickhouse', name: 'cache', kind: 'redis', version: '7', status: 'pending', running: 0, node: '', backup: false, project: 'analytics', environment: 'production' },
  { id: 'analytics--production--olap', name: 'olap', kind: 'clickhouse', version: '26.8-alpine', status: 'running', running: 1, node: 'node-2', backup: false, project: 'analytics', environment: 'production' },
  { id: 'shop--production--uploads', name: 'uploads', kind: 's3', version: 'v2.6.0', status: 'running', running: 1, node: 'node-3', backup: false, project: 'shop', environment: 'production' },
  { id: 'shop--production--search', name: 'search', kind: 'meilisearch', version: 'v1.60', status: 'running', running: 1, node: 'node-1', backup: false, project: 'shop', environment: 'production' },
  { id: 'shop--production--events', name: 'events', kind: 'nats', version: '2.15-alpine', status: 'running', running: 1, node: 'node-2', backup: false, project: 'shop', environment: 'production' },
  { id: 'shop--production--jobs', name: 'jobs', kind: 'rabbitmq', version: '4.4-management-alpine', status: 'running', running: 1, node: 'node-3', backup: true, project: 'shop', environment: 'production' },
  { id: 'shop--production--vectors', name: 'vectors', kind: 'qdrant', version: 'v1.21.0', status: 'running', running: 1, node: 'node-1', backup: true, project: 'shop', environment: 'production' },
  { id: 'shop--production--stream', name: 'stream', kind: 'redpanda', version: 'v26.2.8', status: 'running', running: 1, node: 'node-2', backup: false, project: 'shop', environment: 'production' },
  { id: 'shop--staging--stream', name: 'stream', kind: 'redpanda', version: 'v26.2.8', status: 'running', running: 1, node: 'node-1', backup: false, project: 'shop', environment: 'staging' },
]

const links = {
  'shop--production--web': [['shop--production--main', 'DATABASE_URL', { role: 'owner' }], ['shop--production--cache', 'REDIS_URL']],
  'shop--production--api': [['shop--production--main', 'DATABASE_URL', { role: 'readwrite' }], ['shop--production--cache', 'REDIS_URL']],
  'shop--production--cron': [['shop--production--main', 'DATABASE_URL', { role: 'readonly' }]],
  'shop--staging--web': [['shop--staging--main', 'DATABASE_URL']],
  'shop--staging--api': [['shop--staging--main', 'DATABASE_URL']],
  'blog--production--ghost': [['blog--production--db', 'DATABASE_URL']],
  'sites--production--acme': [['sites--production--mysql', 'DATABASE_URL']],
  'sites--production--bistro': [['sites--production--mysql', 'DATABASE_URL']],
  'sites--production--studio': [['sites--production--mysql', 'DATABASE_URL', { role: 'owner', database: 'studio' }]],
  'sites--production--clinic': [['sites--production--mysql', 'DATABASE_URL']],
  'sites--staging--acme': [['sites--staging--mysql', 'DATABASE_URL']],
  'analytics--production--plausible': [['analytics--production--events', 'DATABASE_URL'], ['analytics--production--clickhouse', 'REDIS_URL']],
}

const defs = {} // apps saved through the form: the definition as sent
const envKeys = {}
// A service's own env (over the app's): keys per app and service, values never returned.
const svcEnvKeys = { 'shop--production--web': { worker: ['QUEUE', 'WORKER_TOKEN'] } }
const mockSvcEnv = {} // id -> service -> { key: value } as "stored" for the .env preview
const svcEnvVals = (id, svc) => ((mockSvcEnv[id] ??= {})[svc] ??= Object.fromEntries((svcEnvKeys[id]?.[svc] ?? []).map((k) => [k, `stored-${k}`])))
// setSvcEnv: a service's env patch (null removes a key) or, with replace, its whole env.
function setSvcEnv(id, svc, env, replace) {
  const vals = svcEnvVals(id, svc)
  const before = Object.keys(vals).map((k) => `${svc}:${k}`)
  if (replace) for (const k of Object.keys(vals)) if (!(k in env)) delete vals[k]
  for (const [k, v] of Object.entries(env ?? {})) v === null ? delete vals[k] : (vals[k] = v)
  const keys = Object.keys(vals).sort()
  ;(svcEnvKeys[id] ??= {})[svc] = keys
  if (!keys.length) delete svcEnvKeys[id][svc]
  const appKeys = envKeys[id] ?? (defs[id] || apps.some((a) => a.id === id) ? appDetail(id).env_keys ?? [] : [])
  noteEnv(id, [...appKeys, ...before], [...appKeys, ...keys.map((k) => `${svc}:${k}`)], Object.keys(env ?? {}).map((k) => `${svc}:${k}`))
}
const svcEnvFlat = (id) => Object.entries(svcEnvKeys[id] ?? {}).flatMap(([svc, ks]) => ks.map((k) => `${svc}:${k}`))

// Env history per app (keys only; values never leave the server).
const envHist = {}
const hoursBack = (h) => new Date(Date.now() - h * 3600e3).toISOString()
function envHistory(id) {
  if (!envHist[id]) {
    envHist[id] = defs[id] ? [] : [
      { version: 3, time: hoursBack(20), by: 'eva', added: ['SMTP_URL'], changed: ['SECRET_KEY_BASE'], keys: ['APP_ENV', 'SECRET_KEY_BASE', 'SENTRY_DSN', 'SMTP_URL'] },
      { version: 2, time: hoursBack(24 * 6), by: 'peter (token)', added: ['SENTRY_DSN'], keys: ['APP_ENV', 'SECRET_KEY_BASE', 'SENTRY_DSN'] },
      { version: 1, time: hoursBack(24 * 40), by: 'peter', added: ['APP_ENV', 'SECRET_KEY_BASE'], keys: ['APP_ENV', 'SECRET_KEY_BASE'] },
    ]
  }
  return envHist[id]
}
function noteEnv(id, before, after, changed = [], restored) {
  const added = after.filter((k) => !before.includes(k)), removed = before.filter((k) => !after.includes(k))
  changed = changed.filter((k) => before.includes(k) && after.includes(k))
  if (!added.length && !removed.length && !changed.length) return
  const h = envHistory(id)
  h.unshift({ version: (h[0]?.version ?? 0) + 1, time: new Date().toISOString(), by: me.name, ...(added.length ? { added } : {}), ...(changed.length ? { changed } : {}),
    ...(removed.length ? { removed } : {}), ...(restored ? { restored } : {}), keys: [...after].sort() })
}

// Stale secrets: when each env key last changed (from the history above;
// keys older than it get a made-up age, marked estimated), and which ones
// the project's secrets policy counts as stale. Names only.
const secretPats = (pol) => (pol?.patterns?.length ? pol.patterns : ['*_KEY', '*_SECRET', '*_TOKEN', '*PASSWORD*'])
const isSecret = (pol, k) => secretPats(pol).some((pat) => new RegExp('^' + pat.toUpperCase().replace(/\*/g, '.*').replace(/\?/g, '.') + '$').test(k.toUpperCase()))
const fakeDays = (k) => 60 + [...k].reduce((a, c) => a + c.charCodeAt(0), 0) % 240
function mockKeyAges(pol, keys, hist = []) {
  return [...keys].sort().map((k) => {
    const v = hist.find((x) => x.added?.includes(k) || x.changed?.includes(k))
    const changed = v ? v.time : hoursBack(24 * fakeDays(k))
    const age_days = Math.floor((Date.now() - Date.parse(changed)) / 86400e3)
    const secret = isSecret(pol, k.split(':').pop()) // a service's key: "<service>:<KEY>"
    return { key: k, changed, age_days, ...(v ? {} : { estimated: true }), secret, stale: !!(secret && pol?.max_age_days && age_days >= pol.max_age_days) }
  })
}
// Scheduled rotation (secretrotations.go): each key a project's
// secrets.auto_rotate rule covers, with its next rotation or why it is
// skipped (a provider's key without a format). Names and times only.
function mockRotationPlan(pr, only) {
  const pol = pr.secrets
  const out = []
  if (!pol?.auto_rotate?.length) return out
  const ids = [...apps.map((x) => x.id), ...Object.keys(defs)].filter((id, i, l) => id.startsWith(pr.name + '--') && l.indexOf(id) === i && (!only || id === only)).sort()
  for (const id of ids) {
    const [, env, name] = id.split('--')
    for (const k of mockKeyAges(pol, [...(envKeys[id] ?? appDetail(id).env_keys ?? []), ...svcEnvFlat(id)], envHistory(id))) {
      const bare = k.key.split(':').pop()
      const rule = pol.auto_rotate.findIndex((r) => (!r.environments?.length || r.environments.includes(env)) && isSecret({ patterns: r.patterns?.length ? r.patterns : secretPats(pol) }, bare))
      if (rule < 0) continue
      const r = pol.auto_rotate[rule]
      const skip = /PAYMENTS|STRIPE/.test(bare) && !r.format ? 'it looks like a Stripe secret key issued by its provider: rotate it there, or give a format' : ''
      const next = new Date(Math.max(Date.parse(k.changed) + r.every_days * 864e5, Date.now() + 3 * 3600e3)).toISOString()
      out.push({ app: id, environment: env, name, key: k.key, rule, every_days: r.every_days, ...(r.format ? { format: r.format } : {}), changed: k.changed,
        ...(k.estimated ? { estimated: true } : {}), ...(skip ? { skip } : { next }), due: false })
    }
  }
  return out
}
const withRotation = (keys, plan) => keys.map((k) => {
  const it = plan.find((x) => x.key === k.key)
  return it ? { ...k, auto_rotate: true, ...(it.next ? { next_rotation: it.next } : {}), ...(it.skip ? { rotate_skip: it.skip } : {}) } : k
})

// Idle apps (GET /api/projects/{p}/idle): no requests but bots, no
// deploy and low CPU over the window; analytics has no central logs, so
// its app is unknown rather than idle.
const idleMock = {
  'sites--production--studio': { requests: 0, bots: 212, deployed: 63, cpu: 1.4, cost: 4.62, since: 9 },
  'sites--production--clinic': { requests: 0, bots: 0, deployed: 41, cpu: 0.8, cost: 4.62, since: 2 },
  'shop--staging--api': { requests: 0, bots: 3, deployed: null, cpu: null, cost: 0.31 },
  'sites--production--acme': { requests: 18342, deployed: 20, cpu: 22 },
  'sites--production--bistro': { requests: 912, deployed: 35, cpu: 6 },
  'sites--staging--acme': { requests: 0, deployed: 30, cpu: null, cost: 0.2 }, // paused: volumes only
  'analytics--production--plausible': { requests: 0, deployed: 50, cpu: 1.1, cost: 6.1 },
}
function mockIdle(pr, days) {
  const window = pr.idle_days === 0 || pr.idle_days == null ? 14 : pr.idle_days
  days = days || window
  const noLogs = pr.name === 'analytics'
  const sig = (state, detail) => ({ state, detail })
  const list = apps.filter((a) => a.project === pr.name).map((a) => {
    const x = idleMock[a.id] ?? { requests: 400 + (a.name.length * 977) % 9000, deployed: 1 + (a.name.length * 3) % 6, cpu: 35 + a.name.length * 4, cost: 9.8 }
    const domains = a.domains ?? []
    const traffic = !domains.length ? sig('none', 'no domains: requests are not counted')
      : noLogs ? sig('unknown', 'central logs are not running: install them on the Components page')
        : x.requests > 0 ? sig('active', `${x.requests} requests in ${days} days`)
          : sig('idle', x.bots ? `no requests but ${x.bots} from bots in the 7 days the central logs keep` : 'no requests in the 7 days the central logs keep')
    const deploys = x.deployed == null ? sig('idle', 'never deployed') : x.deployed < days ? sig('active', `deployed ${x.deployed} days ago`) : sig('idle', `last deployed ${x.deployed} days ago`)
    const cpu = x.cpu == null ? sig('idle', `no instance ran in ${days} days`) : x.cpu > 10 ? sig('active', `CPU ${x.cpu} MHz at the 95th percentile`) : sig('idle', `CPU ${x.cpu.toFixed(1)} MHz at the 95th percentile (at most 10 MHz counts as idle)`)
    const all = [traffic, deploys, cpu]
    let status = all.some((y) => y.state === 'active') ? 'active' : all.some((y) => y.state === 'unknown') ? 'unknown' : 'idle'
    if (a.paused) status = 'paused'
    const running = a.services.reduce((n, v) => n + (v.running ?? 0), 0)
    const out = { id: a.id, environment: a.environment, name: a.name, status, signals: { traffic, deploys, cpu }, domains, instances: running,
      ...(domains.length && !noLogs ? { requests: x.requests ?? 0, bots: x.bots ?? 0 } : {}),
      ...(x.deployed != null ? { last_deploy: new Date(Date.now() - x.deployed * 864e5).toISOString() } : {}),
      ...(x.cpu != null ? { cpu_p95_mhz: x.cpu } : {}),
      ...(pricing ? { monthly_cost: { cpu: (x.cost ?? 9.8) * 0.6, memory: (x.cost ?? 9.8) * 0.38, volumes: (x.cost ?? 9.8) * 0.02, total: x.cost ?? 9.8 } } : {}) }
    if (status === 'idle') {
      out.reasons = all.filter((y) => y.state === 'idle').map((y) => y.detail)
      out.suggestions = [...(domains.length && !a.services.some((v) => v.sleep_after) ? ['sleep_after'] : []), 'pause', 'delete']
      if (x.since) out.idle_since = new Date(Date.now() - x.since * 864e5).toISOString()
    }
    return out
  })
  const order = { idle: 0, unknown: 1, paused: 2, active: 3 }
  list.sort((a, b) => order[a.status] - order[b.status] || (b.monthly_cost?.total ?? 0) - (a.monthly_cost?.total ?? 0) || a.id.localeCompare(b.id))
  const idle = list.filter((a) => a.status === 'idle')
  return { project: pr.name, days, from: new Date(Date.now() - days * 864e5).toISOString(), notify: pr.idle_days !== 0,
    traffic: noLogs ? { available: false, reason: 'central logs are not running: install them on the Components page' } : { available: true, covered_days: 7 },
    metrics: { available: true, covered_days: 15 },
    ...(pricing ? { currency: pricing.currency, idle_cost: Math.round(idle.reduce((n, a) => n + (a.monthly_cost?.total ?? 0), 0) * 100) / 100 } : {}),
    apps: list, idle: idle.length, unknown: list.filter((a) => a.status === 'unknown').length }
}

// Security checklist (server/security.go, app/security.go): the same
// checks over the mock app; the image's user is made up from its name.
const secGrade = (n) => (n >= 90 ? 'A' : n >= 75 ? 'B' : n >= 60 ? 'C' : n >= 40 ? 'D' : 'F')
// Keys an app printed (server/masksecrets.go), newest first.
const secretLeaks = {
  'shop--production--api': [{ key: 'STRIPE_SECRET_KEY', source: 'logs', first_seen: new Date(Date.now() - 3 * 864e5).toISOString(), last_seen: new Date(Date.now() - 2 * 3600e3).toISOString(), days: 3 }],
}
function mockSecurity(a) {
  const ck = (id, title, status, detail, fix, patch) => ({ id, title, status, ...(detail ? { detail } : {}), ...(fix && status !== 'pass' ? { fix } : {}), ...(patch && status !== 'pass' ? { patch } : {}) })
  const img = a.image ?? ''
  const imgUser = img.includes('pr-') ? undefined : /acme|ghost|umami|plausible/.test(img) ? (img.includes('ghost') ? 'node' : '1000') : ''
  const root = (u) => ['', 'root', '0'].includes((u ?? '').split(':')[0].trim())
  const scan = img ? scanResultMock(img) : null
  const checks = [
    img.includes('@sha256:') ? ck('image_pinned', 'Image pinned by digest or signed', 'pass', 'pinned by digest')
      : ck('image_pinned', 'Image pinned by digest or signed', 'warn', img ? 'a tag can move to other content' : 'no image yet', 'Deploy the image by digest (image@sha256:…), or require signed images in the project\'s settings (Signatures).'),
    !img ? ck('image_scanned', 'Image scanned, no critical or high vulnerabilities', 'warn', 'no image yet')
      : !scan ? ck('image_scanned', 'Image scanned, no critical or high vulnerabilities', 'warn', scanSettingsMock.enabled ? 'not scanned yet' : 'image scanning is off', 'Scan the image now (Security tab).')
        : scan.error ? ck('image_scanned', 'Image scanned, no critical or high vulnerabilities', 'warn', 'the last scan failed', 'Scan the image again (Security tab).')
          : scan.counts.CRITICAL || scan.counts.HIGH ? ck('image_scanned', 'Image scanned, no critical or high vulnerabilities', 'fail', `${scan.counts.CRITICAL} critical, ${scan.counts.HIGH} high`, 'Update the base image or the vulnerable packages and deploy the new image.')
            : ck('image_scanned', 'Image scanned, no critical or high vulnerabilities', 'pass', 'no critical or high vulnerabilities'),
  ]
  const services = (a.services ?? []).map((sv) => {
    const c = sv.container ?? {}
    const sp = (v) => ({ services: { [sv.name]: v } })
    const userFix = 'Set the service\'s container user (container.user) to a non-root uid the image supports, e.g. 1000:1000, or build the image with a USER line.'
    const list = [
      c.user ? ck('non_root', 'Runs as a non-root user', root(c.user) ? 'fail' : 'pass', root(c.user) ? 'container.user is root' : `container.user ${c.user}`, userFix)
        : imgUser === undefined ? ck('non_root', 'Runs as a non-root user', 'warn', 'unknown: the image\'s config could not be read (image not found in its registry)', userFix)
          : root(imgUser) ? ck('non_root', 'Runs as a non-root user', 'fail', 'the image runs as root and the service sets no user', userFix)
            : ck('non_root', 'Runs as a non-root user', 'pass', `the image's user ${imgUser}`),
      ck('read_only', 'Read-only root filesystem', c.read_only ? 'pass' : 'warn', c.read_only ? '' : 'the root filesystem is writable', 'Turn on container.read_only after checking where the app writes: volumes, config files and tmpfs mounts stay writable, /tmp gets a tmpfs.'),
      ck('no_new_privileges', 'No new privileges', c.no_new_privileges ? 'pass' : 'warn', c.no_new_privileges ? '' : 'the process may gain privileges through setuid binaries', 'Turn on container.no_new_privileges (safe for nearly every app).', sp({ container: { no_new_privileges: true } })),
      ck('cap_drop', 'Capabilities dropped', c.cap_drop?.includes('ALL') ? 'pass' : 'warn', c.cap_drop?.includes('ALL') ? '' : c.cap_drop?.length ? `drops ${c.cap_drop.join(', ')}, keeps Docker's other defaults` : 'keeps Docker\'s default capabilities', 'Set container.cap_drop to [ALL] when the app needs no capability (binding a port below 1024 needs NET_BIND_SERVICE; a non-root app rarely needs any).'),
      ck('secret_files', 'No secrets in plain config files', 'pass'),
    ]
    if (sv.domains?.length) list.push(sv.headers?.security
      ? ck('edge_headers', 'HTTPS with security headers', 'pass', 'HTTPS only (the edge redirects http) with HSTS, nosniff, Referrer-Policy, X-Frame-Options')
      : ck('edge_headers', 'HTTPS with security headers', 'warn', 'HTTPS only, but no security headers preset (HSTS, nosniff, Referrer-Policy, X-Frame-Options)', 'Turn on the security headers preset (headers.security): each header is set only when the app sends none.', sp({ headers: { security: {} } })))
    return { service: sv.name, checks: list }
  })
  const leaks = secretLeaks[a.id] ?? []
  checks.push(leaks.length
    ? ck('secret_output', 'Output prints no secrets', 'fail', `printed the value of ${leaks.map((l) => l.key).join(', ')} (last ${new Date(leaks[0].last_seen).toISOString().slice(0, 16).replace('T', ' ')} UTC); flotila masks it, log drains and the app's own files do not`, 'Stop printing these values (a startup banner, debug logging of the env or of URLs with passwords), then rotate them if the output reached anyone; dismiss the finding afterwards.')
    : logMaskSecrets[a.project] === false ? ck('secret_output', 'Output prints no secrets', 'warn', 'masking of secret values in the output is off for this project (logs.mask_secrets: false)', 'Turn masking back on in the project\'s log settings (Logs page, Exclusion filters card).')
      : ck('secret_output', 'Output prints no secrets', 'pass', 'no secret value seen in the output in the last 30 days'))
  if (a.source) {
    const sm = a.source.secret_scan?.mode || 'warn'
    checks.push(sm === 'off' ? ck('secret_scan', 'Repository scanned, no committed secrets', 'warn', 'secret scanning of builds is off', 'Set source.secret_scan to warn or block (app settings, Source) and build again.')
      : ck('secret_scan', 'Repository scanned, no committed secrets', 'pass', 'build 7: no secrets found'))
  }
  const all = [...checks, ...services.flatMap((x) => x.checks)]
  const n = (st) => all.filter((c) => c.status === st).length
  const score = all.length ? Math.round(100 * (n('pass') + n('warn') / 2) / all.length) : 100
  return { app: a.id, project: a.project, environment: a.environment, name: a.name, score, grade: secGrade(score), checks, services,
    pass: n('pass'), warn: n('warn'), fail: n('fail'), fixes: all.filter((c) => c.patch).length, ...(leaks.length ? { secret_leaks: structuredClone(leaks) } : {}) }
}

function mockStaleSecrets(pr, all) {
  const pol = pr.secrets
  const keep = (ks) => ks.filter((k) => k.secret && (all || k.stale))
  const out = { project: pr.name, configured: !!pol?.max_age_days, ...(pol?.max_age_days ? { max_age_days: pol.max_age_days } : {}), patterns: secretPats(pol), stale: 0, apps: [], groups: [] }
  for (const a of [...apps.map((x) => x.id), ...Object.keys(defs)].filter((id, i, l) => id.startsWith(pr.name + '--') && l.indexOf(id) === i).sort()) {
    const keys = keep(mockKeyAges(pol, [...(envKeys[a] ?? appDetail(a).env_keys ?? []), ...svcEnvFlat(a)], envHistory(a)))
    if (keys.length) out.apps.push({ id: a, environment: a.split('--')[1], name: a.split('--')[2], keys: withRotation(keys, mockRotationPlan(pr, a)) })
  }
  for (const g of envGroups.filter((x) => x.project === pr.name)) {
    const keys = keep(mockKeyAges(pol, Object.keys(g.env)))
    if (keys.length) out.groups.push({ ...(g.environment ? { environment: g.environment } : {}), name: g.name, keys })
  }
  out.stale = [...out.apps, ...out.groups].reduce((n, o) => n + o.keys.filter((k) => k.stale).length, 0)
  return out
}

// Env matrix (envmatrix.go): one app's keys across environments; equal
// values share a class, values never returned. Copy runs the PATCH per app.
const mockAppExists = (id) => !!defs[id] || apps.some((a) => a.id === id)
function mockMatrixApps(pr, name) {
  const out = {}
  for (const e of pr.environments) if (mockAppExists(`${pr.name}--${e}--${name}`)) out[e] = appDetail(`${pr.name}--${e}--${name}`)
  return out
}
function mockEnvMatrix(pr, name) {
  const found = mockMatrixApps(pr, name)
  if (!name || !Object.keys(found).length) fail(404, `project ${pr.name} has no app "${name}" in any environment`)
  const secret = (k) => isSecret(pr.secrets, k)
  const vals = {} // key -> env -> { cell, value }
  const put = (k, e, v) => ((vals[k] ??= {})[e] = v)
  for (const [e, d] of Object.entries(found)) {
    const id = d.app.id ?? `${pr.name}--${e}--${name}`
    const fromGroup = {}
    for (const g of d.app.env_groups ?? apps.find((x) => x.id === id)?.env_groups ?? []) {
      const grp = envGroups.find((x) => x.project === pr.name && x.name === g && x.environment === e) ?? envGroups.find((x) => x.project === pr.name && x.name === g && !x.environment)
      for (const [k, v] of Object.entries(grp?.env ?? {})) { fromGroup[k] = g; put(k, e, { cell: { source: 'group', group: g }, value: `${grp.environment ?? ''}/${v}` }) }
    }
    const env = mockAppEnv(id)
    for (const k of envKeys[id] ?? d.env_keys ?? []) {
      let v = env[k] ?? `stored-${k}`
      if (v === `stored-${k}` && (secret(k) || k === 'LOG_LEVEL')) v += e === 'production' ? '-prod' : '-other' // secrets differ per environment
      put(k, e, { cell: { source: 'app', ...(fromGroup[k] ? { group: fromGroup[k], overrides: true } : {}) }, value: v })
    }
    for (const l of d.app.addons ?? []) if (l.env && !(envKeys[id] ?? d.env_keys ?? []).includes(l.env)) put(l.env, e, { cell: { source: 'link', addon: l.name } })
    for (const [svc, ks] of Object.entries(svcEnvKeys[id] ?? {})) for (const k of ks) put(`${svc}:${k}`, e, { cell: { source: 'service' }, value: svcEnvVals(id, svc)[k] })
  }
  const order = (k) => (k.includes(':') ? k : ':' + k)
  const keys = Object.keys(vals).sort((a, b) => order(a).localeCompare(order(b))).map((key) => {
    const [svc, k] = key.includes(':') ? key.split(':') : ['', key]
    const row = { key, name: k, ...(svc ? { service: svc } : {}), secret: secret(k), same: true, cells: {} }
    const classes = new Map(), by = {}
    for (const e of pr.environments) {
      const d = found[e], v = vals[key][e]
      if (!d) { row.cells[e] = { state: 'no_app' }; continue }
      if (svc && !(d.app.services ?? []).some((x) => x.name === svc)) { row.cells[e] = { state: 'no_service' }; continue }
      if (!v) { row.cells[e] = { state: 'missing' }; row.same = false; continue }
      const c = { state: 'set', ...v.cell }
      if (v.value !== undefined) {
        if (v.value === '') c.state = 'empty'
        if (String(v.value).includes('${{')) { c.ref = true; if (String(v.value).includes('${{secret:')) row.secret = true }
        if (!classes.has(v.value)) classes.set(v.value, classes.size + 1)
        c.class = classes.get(v.value)
        ;(by[c.class] ??= []).push(e)
      }
      row.cells[e] = c
    }
    if (classes.size > 1) row.same = false
    for (const [e, c] of Object.entries(row.cells)) if (c.class) { const o = by[c.class].filter((x) => x !== e); if (o.length) c.same_as = o }
    return row
  })
  const environments = pr.environments.map((e) => {
    const x = { name: e, set: 0, missing: 0, ...(pr.protected?.some((p) => p.environment === e) ? { protected: true } : {}) }
    if (found[e]) {
      x.app = `${pr.name}--${e}--${name}`
      for (const r of keys) { const st = r.cells[e].state; if (st === 'set' || st === 'empty') x.set++; else if (st === 'missing') x.missing++ }
    }
    return x
  })
  return { project: pr.name, app: name, environments, keys }
}
function mockEnvMatrixCopy(pr, b) {
  const [svc, k] = (b.key ?? '').includes(':') ? b.key.split(':') : ['', b.key ?? '']
  if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(k)) fail(422, `key "${b.key}": an env key name, or <service>:KEY`)
  if (!pr.environments.includes(b.from)) fail(422, `from: an environment of project ${pr.name}`)
  for (const e of b.to ?? []) {
    if (e === b.from) fail(422, 'to: the environments to copy to, not the source')
    if (!pr.environments.includes(e)) fail(422, `to: project ${pr.name} has no environment "${e}"`)
  }
  const found = mockMatrixApps(pr, b.app)
  if (!Object.keys(found).length) fail(404, `project ${pr.name} has no app "${b.app}" in any environment`)
  const src = `${pr.name}--${b.from}--${b.app}`
  if (!found[b.from]) fail(422, `no app ${b.app} in ${b.from}`)
  const prot = (e) => pr.protected?.some((p) => p.environment === e)
  if (prot(b.from) && me.role !== 'admin') fail(403, `${b.from} is a protected environment: copying a value out of it needs the project's admin`)
  const value = svc ? svcEnvVals(src, svc)[k] : (envKeys[src] ?? found[b.from].env_keys ?? []).includes(k) ? mockAppEnv(src)[k] ?? `stored-${k}` : undefined
  if (value === undefined) fail(422, `${src} has no env key ${k} of its own (an env group's or a link's keys are not copied)`)
  const targets = b.to?.length ? b.to : pr.environments.filter((e) => e !== b.from && found[e])
  const results = targets.map((e) => {
    const id = `${pr.name}--${e}--${b.app}`
    if (!found[e]) return { environment: e, status: 'skipped', error: `no app ${b.app} in ${e}` }
    if (svc && !(found[e].app.services ?? []).some((x) => x.name === svc)) return { environment: e, app: id, status: 'skipped', error: `the app has no service ${svc}` }
    const cur = svc ? svcEnvVals(id, svc)[k] : (envKeys[id] ?? found[e].env_keys ?? []).includes(k) ? mockAppEnv(id)[k] : undefined
    if (cur === value) return { environment: e, app: id, status: 'unchanged' }
    if (b.dry_run) return { environment: e, app: id, status: 'planned' }
    if (prot(e) && me.role !== 'admin') return { environment: e, app: id, status: 'pending approval', approval: 'a-matrix' }
    patchApp(id, svc ? { services: { [svc]: { env: { [k]: value } } } } : { env: { [k]: value } })
    return { environment: e, app: id, status: 'copied' }
  })
  return { project: pr.name, app: b.app, key: b.key, from: b.from, dry_run: !!b.dry_run, results }
}

function putApp(id, b) {
  if ((b.services ?? []).some((x) => x.verify)) verifyStarted[id] = { at: Date.now(), version: (verifyStarted[id]?.version ?? 6) + 1, fail: (b.services ?? []).some((x) => x.verify?.body === 'fail') }
  const [project, environment, name] = id.split('--')
  const prev = defs[id] ?? (apps.some((a) => a.id === id) ? appDetail(id).app : null)
  // memory_max_mb (memory oversubscription): at least the reservation, refused while Nomad has it off.
  for (const sv of b.services ?? []) {
    if (!sv.memory_max_mb) continue
    if (sv.memory_max_mb < (sv.memory_mb ?? 256) || sv.memory_max_mb > 65536) fail(422, `service ${sv.name}: memory_max_mb (${sv.memory_max_mb}) must be at least memory_mb (${sv.memory_mb ?? 256})`)
    const was = prev?.services?.find((x) => x.name === sv.name)?.memory_max_mb ?? 0
    if (!mockOversub && sv.memory_max_mb > was) fail(422, `service ${sv.name}: memory_max_mb needs memory oversubscription in Nomad's scheduler configuration, which is off; an operator turns it on with: ${oversubHint}`)
  }
  // shutdown (app/shutdown.go): timeout 1s-30m, delay 0-5m, one of the signals; "quit" is stored as SIGQUIT.
  const mockDur = (v) => (/^(\d+(\.\d+)?(h|m|s|ms))+$/.test(v) ? [...v.matchAll(/(\d+(?:\.\d+)?)(h|ms|m|s)/g)].reduce((t, x) => t + +x[1] * { h: 3600, m: 60, s: 1, ms: 0.001 }[x[2]], 0) : NaN)
  for (const sv of b.services ?? []) {
    const sd = sv.shutdown
    if (!sd) continue
    if (sd.signal) sd.signal = (sd.signal.toUpperCase().startsWith('SIG') ? '' : 'SIG') + sd.signal.toUpperCase()
    if (sd.timeout && !(mockDur(sd.timeout) >= 1 && mockDur(sd.timeout) <= 1800)) fail(422, `service ${sv.name}: shutdown: timeout: a duration from 1s to 30m, like 30s`)
    if (sd.delay && !(mockDur(sd.delay) >= 0 && mockDur(sd.delay) <= 300)) fail(422, `service ${sv.name}: shutdown: delay: a duration from 0s to 5m, like 5s`)
    if (sd.signal && !['SIGTERM', 'SIGINT', 'SIGQUIT', 'SIGHUP', 'SIGUSR1', 'SIGUSR2', 'SIGWINCH'].includes(sd.signal)) fail(422, `service ${sv.name}: shutdown: signal: one of SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2, SIGWINCH`)
  }
  // container (app/container.go): never root, at most 4 tmpfs mounts, IP addresses in extra_hosts.
  for (const sv of b.services ?? []) {
    for (const c of [sv.container, ...(sv.sidecars ?? []).map((x) => x.container)]) {
      if (!c) continue
      const u = (c.user ?? '').split(':')[0]
      if (u === 'root' || /^0+$/.test(u)) fail(422, `service ${sv.name}: container: user: not root (an image that runs as root does so without user)`)
      if ((c.tmpfs ?? []).length > 4) fail(422, `service ${sv.name}: container: tmpfs: at most 4`)
      for (const h of c.extra_hosts ?? []) if (!/^[^:=]+[:=][0-9a-f.:]+$/i.test(h)) fail(422, `service ${sv.name}: container: extra_hosts "${h}": name:ip with an IP address (names are not resolved)`)
      for (const k of c.cap_drop ?? []) if (!['ALL', 'AUDIT_WRITE', 'CHOWN', 'DAC_OVERRIDE', 'FOWNER', 'FSETID', 'KILL', 'MKNOD', 'NET_BIND_SERVICE', 'NET_RAW', 'SETFCAP', 'SETGID', 'SETPCAP', 'SETUID', 'SYS_CHROOT'].includes(String(k).toUpperCase().replace(/^CAP_/, ''))) fail(422, `service ${sv.name}: container: cap_drop "${k}": ALL or one of Docker's default capabilities`)
      if (c.ulimits) c.ulimits = Object.fromEntries(Object.entries(c.ulimits).map(([k, v]) => [k, String(v).includes(':') ? v : `${v}:${v}`]))
      if (c.extra_hosts) c.extra_hosts = c.extra_hosts.map((h) => h.replace('=', ':'))
    }
  }
  // mode global (app/global.go): one instance per node; every service of the app in one mode.
  {
    const svs = b.services ?? []
    for (const sv of svs) {
      if (sv.mode && !['replicated', 'global'].includes(sv.mode)) fail(422, `service ${sv.name}: mode must be replicated or global`)
      if (sv.mode === 'replicated') delete sv.mode
      if (sv.mode !== 'global') continue
      if (sv.count > 1) fail(422, `service ${sv.name}: count: not with mode global (one instance runs on every eligible node)`)
      for (const [k, on] of [['autoscale', sv.autoscale], ['schedule', sv.schedule?.length], ['sleep_after', sv.sleep_after], ['verify', sv.verify], ['volumes', sv.volumes?.length],
        ['deploy.strategy', ['canary', 'blue_green'].includes(sv.deploy?.strategy)], ['placement.prefer', sv.placement?.prefer], ['placement.spread', sv.placement?.spread]]) {
        if (on) fail(422, `service ${sv.name}: ${k}: not with mode global`)
      }
    }
    if (svs.some((sv) => sv.mode === 'global') && !svs.every((sv) => sv.mode === 'global')) fail(422, 'mode: the services of an app run either all global or all replicated (an app is one Nomad job); put the global service in an app of its own')
  }
  // Volumes (app/volumestorage.go): one instance, unless on shared storage and allowed.
  for (const sv of b.services ?? []) {
    const sharedVols = sv.volumes?.[0]?.storage === 'shared'
    if (sv.concurrent_volumes && !sharedVols) fail(422, `service ${sv.name}: concurrent_volumes: only for volumes on shared storage (storage: shared)`)
    if (sv.volumes?.length && sv.count > 1 && !sv.concurrent_volumes) fail(422, `service ${sv.name}: a service with volumes runs as one instance (one writer): set instances to 1, or put its volumes on shared storage and set concurrent_volumes`)
  }
  // gpu / disk_mb (app/gpu.go): a new or changed GPU request needs a ready node with enough healthy GPUs.
  for (const sv of b.services ?? []) {
    if (sv.disk_mb && (sv.disk_mb < 10 || sv.disk_mb > 1048576)) fail(422, `service ${sv.name}: disk_mb: 0 (Nomad's default of 300) or 10-1048576`)
    const g = sv.gpu
    if (!g) continue
    if (!(g.count >= 1 && g.count <= 8)) fail(422, `service ${sv.name}: gpu: count 1-8`)
    const was = prev?.services?.find((x) => x.name === sv.name)?.gpu
    if (was && was.count === g.count && (was.vendor ?? '') === (g.vendor ?? '') && (was.model ?? '') === (g.model ?? '')) continue
    const fits = cluster.nodes.some((n) => n.status === 'ready' && (n.devices ?? []).some((d) => d.type === 'gpu' && (!g.vendor || d.vendor === g.vendor) &&
      (!g.model || d.model.toLowerCase().includes(g.model.toLowerCase())) && d.healthy >= g.count))
    if (!fits) {
      const have = cluster.nodes.filter((n) => n.status === 'ready').flatMap((n) => (n.devices ?? []).map((d) => `${n.name}: ${d.count} ${d.vendor}/${d.type} ${d.model}`)).join('; ') || 'none'
      fail(422, `service ${sv.name}: gpu: no ready node has ${g.count} ${g.vendor ? g.vendor + '/' : ''}gpu${g.model ? ` (model ${g.model})` : ''} healthy (GPUs of the ready nodes: ${have}); install a GPU device plugin on the GPU nodes (for NVIDIA: nomad-device-nvidia with the NVIDIA container toolkit) and check the node's devices on the Cluster page`)
    }
  }
  const def = { ...(prev ?? {}), ...b, id, name: prev?.name ?? b.name ?? name, project: prev?.project ?? project, environment: prev?.environment ?? environment }
  if (!('addons' in b) && prev) def.addons = prev.addons
  def.addons = (def.addons ?? []).map((l) => { const d = dbs.find((x) => x.id === l.addon); return { ...l, name: d?.name, kind: d?.kind } })
  if (b.env) {
    const before = envKeys[id] ?? (prev ? appDetail(id).env_keys : [])
    envKeys[id] = Object.keys(b.env).sort()
    noteEnv(id, before, envKeys[id], Object.keys(b.env))
  }
  delete def.env
  // A service's env: stored apart (keys only come back); left out keeps it.
  for (const v of b.services ?? []) if (v.env) setSvcEnv(id, v.name, v.env, true)
  def.services = (def.services ?? []).map(({ env, ...v }) => v)
  // Config files: a hash of the content; a secret one's content is never returned.
  const fakeHash = (t) => 'sha256:' + [...t].reduce((h, c) => (h * 31 + c.charCodeAt(0)) >>> 0, 7).toString(16).padStart(16, '0').slice(-16)
  def.services = (def.services ?? []).map((v) => {
    if (!v.files) return v
    const before = prev?.services?.find((x) => x.name === v.name)?.files ?? []
    return { ...v, files: v.files.map((f) => {
      const hash = f.content === undefined ? before.find((x) => x.path === f.path)?.content_sha256 : fakeHash(f.content)
      return { ...f, content_sha256: hash, ...(f.secret ? { content: undefined } : {}) }
    }) }
  })
  // A follower (source.from_app): a git app of the project, not itself a follower.
  const from = b.source?.from_app ? apps.find((a) => a.id === b.source.from_app) : null
  if (b.source?.from_app && (!from || !from.builds || from.project !== project)) fail(422, `source.from_app ${b.source.from_app}: not a git app of project ${project}`)
  if (b.source) def.image = from ? (prev?.source?.from_app === from.id ? prev.image : from.image) : prev?.image ?? ''
  defs[id] = def
  links[id] = def.addons.map((l) => [l.addon, l.env, { pooled: l.pooled, replica: l.replica, role: l.role, database: l.database }])
  const sum = {
    id, name: def.name, project: def.project, environment: def.environment, image: def.image ?? '',
    labels: def.labels && Object.keys(def.labels).length ? def.labels : undefined,
    domains: def.services.flatMap((v) => v.domains ?? []), status: b.source && !prev?.image ? 'awaiting build' : 'pending',
    services: def.services.map((v) => ({ name: v.name, port: v.port ?? 0, count: v.count ?? 2, running: 0 })),
    ...(from ? { from_app: from.id } : b.source ? { builds: true } : {}),
  }
  if (from && !def.image) sum.status = 'awaiting build'
  const i = apps.findIndex((a) => a.id === id)
  if (i >= 0) apps[i] = sum; else apps.push(sum)
  // Pretend the rollout finishes a few seconds later.
  setTimeout(() => { if (sum.status === 'pending') sum.status = 'running'; sum.services.forEach((v) => (v.running = v.count)) }, 4000)
  if (b.source?.upload && !prev?.image) return { app: id, waiting: 'upload' }
  if (!prev && /^(ssh:\/\/|[^@/:]+@[^/:]+:)/.test(b.source?.repo ?? '')) return { app: id, waiting: 'deploy_key', public_key: `ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMk7pQ2xVb9TfW3eRuY1oLs4aD8hGj6nCz05yHf flotila-${id}` }
  if (from) return def.image ? { app: id } : { app: id, waiting: 'build', from_app: from.id }
  return b.source ? { build_id: '1' } : { app: id }
}

// Clone an app (POST /api/apps/{id}/clone): the spec into another
// environment or project as a new app; domains only when given (their edge
// settings go otherwise), env values and secret files for project admins,
// links by database name in the target environment.
function cloneAppMock(id, b = {}) {
  const d = appDetail(id), a = d.app
  const project = b.project || a.project, environment = b.environment || a.environment, name = b.name || a.name
  const p = projects.find((x) => x.name === project)
  if (!p) fail(404, `project ${project} not found`)
  if (!p.environments.includes(environment)) fail(422, `project ${project} has no environment "${environment}"`)
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name) || name.length > 30) fail(422, `app name "${name}": lowercase letters, digits and single dashes, at most 30 characters`)
  const to = `${project}--${environment}--${name}`
  if (to === id) fail(422, 'the clone needs another name, environment or project')
  if (apps.some((x) => x.id === to) || defs[to]) fail(409, `app ${to} exists`)
  const admin = me.role === 'admin'
  if (b.env_values && !admin) fail(403, "env values and secret files are copied only for the source project's admins; leave env_values out to get the keys")
  const values = b.env_values ?? admin
  const dropped = [], links = []
  if (a.backup) dropped.push('backup')
  const edge = ['path', 'sleep_after', 'redirect_from', 'basic_auth', 'allow_ips', 'maintenance', 'error_pages', 'slo', 'sign_in', 'cors', 'redirects', 'rewrites', 'rate_limit', 'waf', 'headers', 'limits', 'cache', 'client_auth']
  const services = a.services.map((sv) => {
    const o = structuredClone(sv)
    const given = b.domains?.[sv.name] ?? []
    if (given.length) o.domains = given
    else {
      delete o.domains
      for (const k of edge) if (o[k] && !(k === 'allow_ips' && (o.tcp_port || o.udp_port))) { dropped.push(`service ${sv.name}: ${k}`); delete o[k] }
      if (o.autoscale?.requests_per_second) { dropped.push(`service ${sv.name}: autoscale.requests_per_second`); o.autoscale = { ...o.autoscale, requests_per_second: undefined } }
    }
    if (o.tcp_port) o.tcp_port = 10950
    if (o.udp_port) o.udp_port = 10951
    if (o.files && !values) {
      for (const f of o.files.filter((f) => f.secret)) dropped.push(`service ${sv.name}: file ${f.path} (secret)`)
      o.files = o.files.filter((f) => !f.secret)
    }
    return o
  })
  const addons = []
  for (const l of a.addons ?? []) {
    const target = `${project}--${environment}--${l.name}`
    if (dbs.some((x) => x.id === target)) { addons.push({ ...l, addon: target }); links.push({ from: l.addon, to: target, env: l.env, status: 'linked' }) }
    else links.push({ from: l.addon, env: l.env, status: 'dropped' })
  }
  const keys = [...d.env_keys].sort()
  const spec = { image: a.image, source: a.source, labels: a.labels, release: a.release, services, addons,
    cron: b.suspend_cron ? a.cron?.map((c) => ({ ...c, suspended: true })) : a.cron, env: Object.fromEntries(keys.map((k) => [k, ''])) }
  const out = putApp(to, spec)
  if (p.protected?.some((x) => x.environment === environment) && !admin) return { app: to, source: id, status: 'pending approval', approval: 'a-clone', links, env_keys: keys, env_values: values, dropped }
  return { app: to, source: id, status: 'created', ...(out.build_id ? { build_id: out.build_id } : {}), links, env_keys: keys, env_values: values, dropped }
}

// .env import (internal/dotenv, simplified): entries, errors by line, duplicates.
// Values the mock "stores" per app, so the preview can tell changed from
// unchanged (the real server compares with the stored env).
const appEnvVals = {}
const mockAppEnv = (id) => (appEnvVals[id] ??= Object.fromEntries((envKeys[id] ?? appDetail(id).env_keys ?? []).map((k) => [k, `stored-${k}`])))
function parseDotenvMock(text) {
  const lines = String(text ?? '').replace(/^\uFEFF/, '').replace(/\r\n/g, '\n').split('\n')
  const entries = [], errors = [], seen = {}
  for (let i = 0; i < lines.length; i++) {
    let line = lines[i].replace(/^[ \t]+/, '')
    if (!line || line[0] === '#') continue
    line = line.replace(/^export[ \t]+/, '')
    const eq = line.indexOf('=')
    if (eq < 0) { errors.push({ line: i + 1, error: 'expected KEY=value' }); continue }
    const key = line.slice(0, eq).trimEnd()
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(key)) { errors.push({ line: i + 1, error: 'invalid variable name: letters, digits and _, not starting with a digit, at most 64' }); continue }
    let v = line.slice(eq + 1).replace(/^[ \t]+/, ''), start = i
    const q = v[0]
    if (q === '"' || q === "'") {
      v = v.slice(1)
      while (!v.includes(q) && i + 1 < lines.length) v += '\n' + lines[++i]
      if (!v.includes(q)) { errors.push({ line: start + 1, error: `the ${q === '"' ? 'double' : 'single'} quote is never closed` }); i = start; continue }
      v = v.slice(0, v.indexOf(q))
      if (q === '"') v = v.replace(/\\([ntr"\\$])/g, (_, c) => ({ n: '\n', t: '\t', r: '\r' })[c] ?? c)
    } else v = v.replace(/(^|[ \t])#.*$/, '').trimEnd()
    entries.push({ key, value: v, line: start + 1 });
    (seen[key] ??= []).push(start + 1)
  }
  const duplicates = Object.entries(seen).filter(([, ls]) => ls.length > 1).map(([key, ls]) => ({ key, lines: ls }))
  return { entries, errors, duplicates }
}
function envImportPatch(imp, cur) {
  const r = parseDotenvMock(imp.dotenv)
  if (r.errors.length) fail(422, `the .env file has errors: ${r.errors.slice(0, 3).map((e) => `line ${e.line}: ${e.error}`).join('; ')}`)
  const env = Object.fromEntries(r.entries.map((e) => [e.key, e.value]))
  if (!Object.keys(env).length) fail(422, 'env_import: the .env file sets no variables')
  const out = {}
  for (const [k, v] of Object.entries(env)) if (cur[k] !== v) out[k] = v
  if (imp.remove_missing) for (const k of Object.keys(cur)) if (!(k in env)) out[k] = null
  return out
}
function dotenvPreviewMock(text, url) {
  const r = parseDotenvMock(text)
  let cur = null
  const appId = url.searchParams.get('app'), group = url.searchParams.get('group')
  if (appId) {
    if (!apps.some((a) => a.id === appId)) fail(404, `app "${appId}" not found`)
    const svc = url.searchParams.get('service')
    cur = svc ? svcEnvVals(appId, svc) : mockAppEnv(appId)
  }
  else if (group) cur = envGroups.find((g) => g.project === url.searchParams.get('project') && g.name === group && (g.environment ?? '') === (url.searchParams.get('environment') ?? ''))?.env ?? {}
  const last = {}
  r.entries.forEach((e, i) => (last[e.key] = i))
  const env = Object.fromEntries(r.entries.map((e) => [e.key, e.value]))
  const keys = r.entries.filter((e, i) => last[e.key] === i).map((e) => ({ key: e.key, line: e.line,
    ...(cur ? { status: !(e.key in cur) ? 'added' : cur[e.key] === env[e.key] ? 'unchanged' : 'changed' } : {}) }))
  return { keys, errors: r.errors, duplicates: r.duplicates, ...(cur ? { missing: Object.keys(cur).filter((k) => !(k in env)).sort() } : {}) }
}

// A dry run of a save (?dry_run=true): what it would change, stored nowhere.
function dryRunAppMock(method, id, b) {
  const known = apps.some((a) => a.id === id) || defs[id]
  const cur = known ? structuredClone(defs[id] ?? appDetail(id).app) : {}
  const was = known ? (envKeys[id] ?? appDetail(id).env_keys ?? []) : []
  let next = { ...cur, ...(b ?? {}) }, env = { added: [], changed: [], removed: [] }
  if (method === 'PATCH') {
    next = structuredClone(cur)
    for (const [k, v] of Object.entries(b ?? {})) {
      if (k === 'services') next.services = (cur.services ?? []).map((s) => ({ ...s, ...(v?.[s.name] ?? {}) }))
      else if (k !== 'env') v === null ? delete next[k] : (next[k] = v)
    }
  }
  const sent = b?.env
  if (sent) for (const [k, v] of Object.entries(sent)) {
    if (v === null) { if (was.includes(k)) env.removed.push(k) } else env[was.includes(k) ? 'changed' : 'added'].push(k)
  }
  if (method === 'PUT' && sent) env.removed.push(...was.filter((k) => !(k in sent)))
  const flat = (o, pre = '', out = {}) => {
    for (const [k, v] of Object.entries(o ?? {})) {
      if (k === 'env' || k === 'env_keys' || k === 'id') continue
      const path = pre ? `${pre}.${k}` : k
      if (Array.isArray(v) && v.every((x) => x && typeof x === 'object' && x.name)) for (const x of v) flat(x, `${path}[${x.name}]`, out)
      else if (v && typeof v === 'object' && !Array.isArray(v)) flat(v, path, out)
      else if (v !== '' && v !== null && v !== undefined && v !== false && v !== 0 && !(Array.isArray(v) && !v.length)) out[path] = typeof v === 'string' ? v : JSON.stringify(v)
    }
    return out
  }
  const of = flat(cur), nf = flat(next), changes = []
  for (const k of [...new Set([...Object.keys(of), ...Object.keys(nf)])].sort()) {
    if (k.endsWith('.name') || k === 'name' || k === 'project' || k === 'environment') continue
    if (!(k in of)) changes.push({ path: k, kind: 'added', to: nf[k] })
    else if (!(k in nf)) changes.push({ path: k, kind: 'removed', from: of[k] })
    else if (of[k] !== nf[k]) changes.push({ path: k, kind: 'changed', from: of[k], to: nf[k] })
  }
  const restarts = env.added.length + env.changed.length + env.removed.length > 0 || changes.some((c) => /^image$|\.(cpu|memory_mb|port|command|entrypoint)$/.test(c.path))
  const scaled = changes.filter((c) => /\.count$/.test(c.path))
  const svcs = (next.services ?? []).map((s) => s.name)
  const impact = !known ? { kind: 'create', summary: `the first deploy: ${(next.services ?? []).reduce((n, s) => n + (s.count ?? 1), 0)} instance(s) start` }
    : restarts ? { kind: 'restart', summary: `instances restart: ${svcs.join(', ')}` }
    : scaled.length ? { kind: 'in_place', summary: `instances start or stop: ${scaled.map((c) => `${c.path.slice(9, -7)} ${c.from} → ${c.to}`).join(', ')}` }
    : { kind: 'none', summary: 'no instance restarts: the running job stays as it is' }
  const [project, environment] = id.split('--')
  const pr = projects.find((x) => x.name === project)
  const prot = pr?.protected?.find((x) => x.environment === environment)
  const out = { dry_run: true, app: id, new: !known, changes, env, impact, warnings: [], unchanged: known && !changes.length && !(env.added.length + env.changed.length + env.removed.length) }
  if (prot && me.role !== 'admin') out.approval = { environment, required: prot.required || 1, message: `environment ${environment} is protected: the change waits for ${prot.required || 1} approval(s)` }
  const f = freezeState(pr, environment, Date.now()).cur
  if (f) out.freeze = { message: `environment ${environment} of ${project} is frozen until ${new Date(f.until).toISOString().slice(0, 16).replace('T', ' ')} UTC${f.reason ? ` (${f.reason})` : ''}`, until: f.until, blocks: !(prot && me.role !== 'admin') }
  return out
}

// JSON merge patch, as PATCH /api/apps/{id}: services by name, env and labels
// by key, null deletes, anything else replaces.
function patchApp(id, patch) {
  const cur = appDetail(id).app
  const next = structuredClone(cur)
  if (patch?.env_import?.service) {
    const svc = patch.env_import.service
    if (!cur.services.some((x) => x.name === svc)) fail(422, `env_import: app ${cur.name} has no service "${svc}"`)
    patch = { ...patch, services: { [svc]: { env: envImportPatch(patch.env_import, svcEnvVals(id, svc)) } } }
    delete patch.env_import
  } else if (patch?.env_import) patch = { ...patch, env: envImportPatch(patch.env_import, mockAppEnv(id)) }
  if (patch?.env_restore !== undefined) {
    const v = envHistory(id).find((x) => x.version === patch.env_restore) ?? fail(422, `env_restore: no version ${patch.env_restore} in the env history`)
    const before = envKeys[id] ?? appDetail(id).env_keys
    envKeys[id] = [...v.keys]
    noteEnv(id, before, v.keys, v.keys, v.version)
    return { changed: true, res: { app: id } }
  }
  for (const [k, v] of Object.entries(patch ?? {})) {
    if (k === 'services') {
      for (const [n, sp] of Object.entries(v ?? {})) if (sp?.env) setSvcEnv(id, n, sp.env, false)
      next.services = cur.services.map((s) => {
        const { env, ...sp } = v?.[s.name] ?? {}
        // container and headers merge like the server's merge patch (the security checklist's fixes)
        for (const k of ['container', 'headers']) if (sp[k] && s[k]) sp[k] = { ...s[k], ...sp[k] }
        return { ...s, ...sp }
      })
    }
    else if (k === 'env_import') continue
    else if (k === 'env') {
      for (const [ek, ev] of Object.entries(v ?? {})) ev === null ? delete mockAppEnv(id)[ek] : (mockAppEnv(id)[ek] = ev)
      const before = envKeys[id] ?? appDetail(id).env_keys
      const keys = new Set(before)
      for (const [ek, ev] of Object.entries(v ?? {})) ev === null ? keys.delete(ek) : keys.add(ek)
      envKeys[id] = [...keys].sort()
      noteEnv(id, before, envKeys[id], Object.keys(v ?? {}))
    } else if (k === 'labels') next.labels = Object.fromEntries(Object.entries({ ...(cur.labels ?? {}), ...v }).filter(([, x]) => x !== null))
    else if (v === null) delete next[k]
    else next[k] = v
  }
  const changed = JSON.stringify(next) !== JSON.stringify(cur) || 'env' in (patch ?? {}) || Object.values(patch?.services ?? {}).some((x) => x?.env)
  return { changed, res: changed ? putApp(id, next) : { app: id } }
}

// Bulk actions (bulk.go): each app through its own route; a deployer's
// PATCH in a protected environment waits for an approval.
async function bulkMock(b) {
  const ids = [...new Set((b?.ids ?? []).map((x) => x.trim()).filter(Boolean))]
  if (!ids.length) fail(422, 'ids: at least one app')
  if (ids.length > 50) fail(422, 'ids: at most 50 apps at once')
  const actions = ['redeploy', 'restart', 'pause', 'resume', 'scale', 'env_set', 'env_unset']
  if (!actions.includes(b.action)) fail(422, `action: one of ${actions.join(', ')}`)
  if (b.action === 'scale' && !Object.keys(b.counts ?? {}).length) fail(422, 'counts: instances per service name')
  if (b.action === 'env_set' && !Object.keys(b.env ?? {}).length) fail(422, 'env: the keys and values to set')
  if (b.action === 'env_unset' && !(b.keys ?? []).length) fail(422, 'keys: the env keys to remove')
  const one = async (id) => {
    const a = apps.find((x) => x.id === id)
    if (!a) return { id, status: 'failed', code: 404, error: 'no such app' }
    const held = projects.find((x) => x.name === a.project)?.protected?.some((x) => x.environment === a.environment) && me.role !== 'admin'
    let patch
    if (b.action === 'redeploy') patch = { restarted: new Date().toISOString() }
    else if (b.action === 'scale') {
      const svcs = Object.fromEntries(a.services.filter((v) => v.name in b.counts && b.counts[v.name] !== v.count).map((v) => [v.name, { count: b.counts[v.name] }]))
      if (!Object.keys(svcs).length) return { id, status: 'skipped', code: 200, error: a.services.some((v) => v.name in b.counts) ? 'the counts are already these' : 'no service of these names' }
      patch = { services: svcs }
    } else if (b.action === 'env_set') patch = { env: b.env }
    else if (b.action === 'env_unset') {
      const env = Object.fromEntries(b.keys.filter((k) => k in mockAppEnv(id)).map((k) => [k, null]))
      if (!Object.keys(env).length) return { id, status: 'skipped', code: 200, error: 'none of these keys is set' }
      patch = { env }
    }
    try {
      if (patch) {
        if (held) return { id, status: 'pending approval', code: 202, approval: `a-bulk-${id.split('--').pop()}` }
        patchApp(id, patch)
        if (b.action === 'scale') for (const v of a.services) if (v.name in b.counts) { v.count = b.counts[v.name]; v.running = Math.min(v.running, v.count); setTimeout(() => (v.running = v.count), 2500) }
      } else await handle('POST', `/api/apps/${encodeURIComponent(id)}/${b.action}`, b.action === 'pause' && b.suspend_cron ? { suspend_cron: true } : {})
      return { id, status: 'done', code: 200 }
    } catch (x) {
      return { id, status: x.status === 409 && b.action !== 'restart' ? 'skipped' : 'failed', code: x.status ?? 500, error: x.message }
    }
  }
  const results = []
  for (const id of ids) results.push(await one(id))
  const summary = { done: 0, 'pending approval': 0, skipped: 0, failed: 0 }
  for (const r of results) summary[r.status]++
  return { action: b.action, results, summary }
}

// Rollouts: a timer walks running rollouts batch by batch, a few seconds per step.
const rollouts = []
let rolloutSeq = 0
const pub = ({ _wait, _step, ...r }) => r
const matches = (sel, a) => Object.entries(sel?.labels ?? {}).every(([k, v]) => (a.labels ?? {})[k] === v)
  && (!sel?.project || a.project === sel.project) && (!sel?.environment || a.environment === sel.environment)
function planTargets(b) {
  const hit = apps.filter((a) => matches(b.selector, a) && (!b.selector?.apps || b.selector.apps.includes(a.id)) && (!b.selector?.project || a.project === b.selector.project) && (!b.selector?.environment || a.environment === b.selector.environment))
    .sort((x, y) => (x.environment === 'production') - (y.environment === 'production') || x.id.localeCompare(y.id))
  const first = Math.max(1, b.first_batch ?? 1), size = Math.max(1, b.batch_size ?? 1)
  return hit.map((a, i) => ({ id: a.id, batch: i < first ? 0 : 1 + Math.floor((i - first) / size) }))
}
function startRollout(b) {
  if (!Object.keys(b?.patch ?? {}).length) fail(422, 'patch: nothing to change')
  for (const k of ['backup', 'id', 'name', 'project', 'environment']) if (k in b.patch) fail(422, `patch: ${k} cannot be changed by a rollout`)
  const targets = planTargets(b)
  if (!targets.length) fail(422, 'no apps match the selector')
  // Check the patch against each app, as the server does.
  for (const t of targets) {
    const have = appDetail(t.id).app.services.map((s) => s.name)
    const miss = Object.keys(b.patch.services ?? {}).find((s) => !have.includes(s))
    if (miss) t.error = `no service "${miss}"`
    else if (rollouts.some((r) => ['running', 'paused'].includes(r.status) && r.targets.some((x) => x.id === t.id))) t.error = 'already in an unfinished rollout'
  }
  const bad = targets.filter((t) => t.error)
  if (bad.length && !b.dry_run) fail(422, `${bad.length} of ${targets.length} apps cannot take this change`, { error: `${bad.length} of ${targets.length} apps cannot take this change`, targets })
  if (b.dry_run) return { targets }
  const masked = structuredClone(b.patch)
  if (masked.env) for (const k in masked.env) if (masked.env[k] !== null) masked.env[k] = '***'
  const now = new Date().toISOString()
  const r = {
    id: `r${String(++rolloutSeq).padStart(4, '0')}`, created: now, created_by: me.name, status: 'running', message: '',
    selector: b.selector, patch: masked, batch_size: b.batch_size ?? 1, first_batch: b.first_batch ?? 1,
    wait_seconds: b.wait_seconds ?? 0, backup: !!b.backup, updated: now, _patch: b.patch,
    targets: targets.map((t) => ({ ...t, status: 'pending', error: '', started: '', finished: '' })),
  }
  rollouts.unshift(r)
  return structuredClone(pub(r))
}
function stepRollouts() {
  const now = Date.now()
  for (const r of rollouts) {
    if (r.status !== 'running' || (r._wait && r._wait > now)) continue
    const iso = new Date().toISOString()
    const open = r.targets.filter((t) => !['healthy', 'unchanged', 'failed'].includes(t.status))
    const batch = Math.min(...open.map((t) => t.batch))
    for (const t of r.targets.filter((x) => x.batch === batch)) {
      if (t.status === 'pending') {
        t.started = iso
        if (r.backup) {
          const missing = (links[t.id] ?? []).map(([db]) => dbs.find((d) => d.id === db)).find((d) => d && !d.backup)
          if (missing) { t.status = 'failed'; t.error = `database ${missing.name} has no backup schedule`; t.finished = iso; continue }
          t.status = 'backing_up'
        } else t.status = 'deploying'
      } else if (t.status === 'backing_up') t.status = 'deploying'
      else if (t.status === 'deploying') {
        if (String(r._patch.image ?? '').includes('broken')) { t.status = 'failed'; t.error = 'deployment failed: Failed due to progress deadline (previous config put back)'; t.finished = iso; continue }
        const { changed } = patchApp(t.id, r._patch)
        t.status = changed ? 'healthy' : 'unchanged'; t.finished = iso
      }
    }
    r.updated = iso
    const failed = r.targets.find((t) => t.status === 'failed')
    if (failed) { r.status = 'failed'; r.message = `${failed.id}: ${failed.error}`; continue }
    const left = r.targets.filter((t) => !['healthy', 'unchanged'].includes(t.status))
    if (!left.length) { r.status = 'succeeded'; r.message = ''; continue }
    if (!left.some((t) => t.batch === batch)) {
      r._wait = now + Math.min(r.wait_seconds, 6) * 1000 // the demo waits at most 6 s
      r.message = r.wait_seconds ? `batch ${batch + 1} healthy; waiting ${r.wait_seconds}s before batch ${batch + 2}` : ''
    } else r.message = ''
  }
}
setInterval(stepRollouts, 1500)
// One finished rollout, so the list is not empty.
{
  const r = startRollout({ selector: { labels: { template: 'ghost' }, project: 'sites' }, patch: { image: 'ghost:5.116' }, batch_size: 2, first_batch: 1, wait_seconds: 60, backup: true })
  const x = rollouts[0], t0 = Date.now() - 86400e3
  x.created = new Date(t0).toISOString(); x.updated = new Date(t0 + 9 * 60e3).toISOString(); x.status = 'succeeded'; x.created_by = 'marta'
  x.targets.forEach((t, i) => { t.status = 'healthy'; t.started = new Date(t0 + i * 120e3).toISOString(); t.finished = new Date(t0 + i * 120e3 + 70e3).toISOString() })
  void r
}

// Replicas (postgres, mysql, mariadb): the primary member per database (a
// promote changes it).
const primaries = { 'shop--production--main': 0 }
const replicasOf = (d) => d?.replicas ?? 0

// SQL console: a few canned results; writes only when asked for.
// Saved queries of the console: one shared query, one of the user's own,
// and a built-in library per kind (a short one; the server's has more).
const sqlLibrary = {
  postgres: [
    { id: 'builtin-largest-tables', name: 'Largest tables', description: 'Tables and materialized views by total size (table, TOAST and indexes) with the planner\'s row estimate.', sql: 'SELECT n.nspname AS schema, c.relname AS "table", pg_size_pretty(pg_total_relation_size(c.oid)) AS total\nFROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace\nWHERE c.relkind IN (\'r\', \'m\', \'p\')\nORDER BY pg_total_relation_size(c.oid) DESC\nLIMIT :limit', params: [{ name: 'limit', type: 'int', default: '20', help: 'rows to show' }] },
    { id: 'builtin-blocking-locks', name: 'Blocking locks', description: 'Sessions waiting for a lock and the sessions holding it.', sql: 'SELECT blocked.pid AS blocked_pid, blocking.pid AS blocking_pid FROM pg_stat_activity blocked JOIN LATERAL unnest(pg_blocking_pids(blocked.pid)) AS b(pid) ON true JOIN pg_stat_activity blocking ON blocking.pid = b.pid' },
    { id: 'builtin-slow-queries', name: 'Slow queries', description: 'Statements by total execution time from pg_stat_statements.', sql: 'SELECT round(total_exec_time::numeric, 1) AS total_ms, calls, left(query, 300) AS query FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT :limit', params: [{ name: 'limit', type: 'int', default: '20', help: 'rows to show' }] },
    { id: 'builtin-replication-status', name: 'Replication status', description: 'Replicas streaming from the primary and how far behind they replay.', sql: 'SELECT application_name, client_addr, state, sync_state, replay_lag FROM pg_stat_replication' },
    { id: 'builtin-index-usage', name: 'Index usage', description: 'Indexes by how often they were scanned, least used first.', sql: 'SELECT relname AS "table", indexrelname AS index, idx_scan AS scans FROM pg_stat_user_indexes ORDER BY idx_scan LIMIT :limit', params: [{ name: 'limit', type: 'int', default: '20', help: 'rows to show' }] },
  ],
  mysql: [
    { id: 'builtin-largest-tables', name: 'Largest tables', description: 'Tables of this database by data and index size.', sql: 'SELECT TABLE_NAME AS `table`, TABLE_ROWS AS rows_estimate FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() ORDER BY DATA_LENGTH + INDEX_LENGTH DESC LIMIT :limit', params: [{ name: 'limit', type: 'int', default: '20' }] },
    { id: 'builtin-replication-status', name: 'Replication position', description: 'The primary\'s GTID position.', sql: 'SELECT @@server_id AS server_id, @@gtid_executed AS gtid_executed' },
  ],
  redis: [
    { id: 'builtin-memory', name: 'Memory', description: 'Used and peak memory, maxmemory and its policy.', sql: 'INFO memory' },
    { id: 'builtin-replication-status', name: 'Replication status', description: 'Role, connected replicas and their offsets.', sql: 'INFO replication' },
    { id: 'builtin-key-ttl', name: 'TTL of a key', description: 'Seconds until the key expires.', sql: 'TTL :key', params: [{ name: 'key', type: 'string', help: 'the key' }] },
  ],
}
let sqlQueries = [
  { id: 'q1a2b3', name: 'Orders of a customer', description: 'The newest orders of one customer.', sql: 'SELECT id, total, status, created_at FROM orders\nWHERE customer_id = :customer\nORDER BY id DESC LIMIT 50', params: [{ name: 'customer', type: 'int' }], kind: 'postgres', shared: true, project: 'shop', owner: 'ana', by: 'ana', created: '2026-12-20T09:00:00Z' },
  { id: 'q4c5d6', name: 'Signups today', sql: "SELECT count(*) FROM users WHERE created_at > now() - interval '1 day'", kind: 'postgres', addon: 'shop--production--main', owner: 'me', by: 'me', created: '2026-12-21T10:00:00Z' },
]
function savedQueriesFor(d) {
  const kind = d?.kind ?? 'postgres'
  const fits = (q) => q.kind === kind && (!q.shared || q.project === d.project) && (!q.addon || q.addon === d.id)
  const byName = (a, b) => a.name.localeCompare(b.name)
  const lib = (sqlLibrary[kind] ?? sqlLibrary[kind === 'mariadb' ? 'mysql' : kind === 'valkey' ? 'redis' : ''] ?? []).map((q) => ({ ...structuredClone(q), kind, builtin: true }))
  return [
    ...sqlQueries.filter((q) => fits(q) && !q.shared).sort(byName).map((q) => ({ ...structuredClone(q), can_delete: true })),
    ...sqlQueries.filter((q) => fits(q) && q.shared).sort(byName).map((q) => ({ ...structuredClone(q), can_delete: true })),
    ...lib,
  ]
}
function savedQueriesMock(method, id, qid, body) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'not found')
  if (method === 'GET' && !qid) return { queries: savedQueriesFor(d) }
  if (method === 'POST' && !qid) {
    const name = (body.name ?? '').trim()
    if (!name || name.length > 60) fail(422, 'name: 1 to 60 characters')
    if (!(body.sql ?? '').trim()) fail(422, 'sql: a statement of at most 16 KiB')
    const used = [...(body.sql ?? '').matchAll(/(^|[^\w:]):([A-Za-z_]\w*)/g)].map((m) => m[2])
    for (const u of used) if (!(body.params ?? []).some((p) => p.name === u)) fail(422, `sql: :${u} is not a declared parameter`)
    const q = { name, description: body.description ?? '', sql: body.sql.trim(), write: !!body.write, params: body.params ?? [], kind: d.kind, addon: body.scope === 'kind' ? '' : d.id, shared: !!body.shared, project: body.shared ? d.project : '', owner: 'me', by: 'me', created: new Date().toISOString() }
    const i = sqlQueries.findIndex((x) => x.name.toLowerCase() === name.toLowerCase() && !!x.shared === q.shared && x.kind === q.kind && (x.addon ?? '') === q.addon)
    if (i >= 0) { q.id = sqlQueries[i].id; sqlQueries[i] = q } else { q.id = Math.random().toString(16).slice(2, 14); sqlQueries.push(q) }
    return { ...structuredClone(q), can_delete: true }
  }
  if (method === 'DELETE' && qid) {
    if (qid.startsWith('builtin-')) fail(422, 'built-in queries cannot be deleted')
    const n = sqlQueries.length
    sqlQueries = sqlQueries.filter((x) => x.id !== qid)
    if (sqlQueries.length === n) fail(404, 'no such saved query')
    return null
  }
}

function mockQuery(id, { sql = '', write = false, explain = '', saved = '', params = {} }) {
  const d = dbs.find((x) => x.id === id)
  if (saved) {
    const q = savedQueriesFor(d).find((x) => x.id === saved || x.name.toLowerCase() === saved.toLowerCase())
    if (!q) fail(422, `no saved query "${saved}" for this database`)
    for (const p of q.params ?? []) {
      const v = params[p.name] ?? p.default
      if (v === undefined || v === '') fail(422, `params: ${p.name} needs a value (${p.type})`)
      if (p.type === 'int' && !/^-?\d+$/.test(String(v).trim())) fail(422, `params: ${p.name}: not an integer`)
    }
    if (q.builtin && q.id === 'builtin-largest-tables') return { columns: ['schema', 'table', 'total'], rows: [['public', 'orders', '412 MB'], ['public', 'order_items', '198 MB'], ['public', 'users', '36 MB']], ms: 11, write: false }
    sql = 'SELECT 1'
    write = !!q.write && !q.builtin
  }
  const q = sql.trim()
  if (!q) fail(400, 'sql is required')
  if (explain) return mockExplain(d, q, write, explain)
  if (d?.kind === 'redis' || d?.kind === 'valkey') {
    const cmd = q.split(/\s+/)[0].toUpperCase()
    if (!write && !['GET', 'HGETALL', 'KEYS', 'SCAN', 'TTL', 'INFO', 'DBSIZE', 'TYPE', 'EXISTS'].includes(cmd)) fail(422, `${cmd} is not a read-only command; tick "Allow writes" (admins)`)
    return { columns: ['value'], rows: [['"cart:42"'], ['"session:9f1c"']], ms: 2, write }
  }
  if (!write && /^\s*(insert|update|delete|drop|alter|create|truncate)\b/i.test(q)) {
    fail(422, d?.kind === 'postgres' ? 'ERROR:  permission denied for table users' : 'ERROR 1142 (42000): command denied to user \'flotila_console\'@\'localhost\'')
  }
  if (write) return { columns: [], rows: [], message: 'UPDATE 1', ms: 14, write }
  return {
    columns: ['id', 'email', 'created_at'],
    rows: [['42', 'ada@example.com', '2026-12-18 09:12:44'], ['41', 'grace@example.com', '2026-12-17 16:03:10'], ['40', 'linus@example.com', '2026-12-16 11:47:52']],
    ms: 7, write,
  }
}

// EXPLAIN in the console: a join of orders and customers, sorted; postgres
// shapes for postgres, MySQL-family ones otherwise. Analyze adds actuals:
// the orders scan reads 100k rows for 4210 and its estimate misses.
function mockExplain(d, q, write, explain) {
  const kind = d?.kind ?? 'postgres'
  if (kind === 'redis' || kind === 'valkey') fail(422, `explain is for postgres, mysql and mariadb, not ${kind}`)
  if (explain === 'analyze' && kind === 'mysql') fail(422, 'explain analyze is for postgres and mariadb; mysql: plan')
  if (/;\s*\S/.test(q.replace(/;\s*$/, ''))) fail(422, 'explain takes one statement')
  if (/^\s*explain\b/i.test(q)) fail(422, 'give the statement without EXPLAIN: the console adds it')
  const writes = !/^\s*(select|with|values|table|\()/i.test(q)
  if (explain === 'analyze' && writes && !write) fail(403, 'explain analyze runs the statement, and this one writes: it needs write mode (the project\'s admin), and is rolled back')
  const an = explain === 'analyze'
  const node = (o, a) => (an ? { ...o, ...a } : o)
  const pg = kind === 'postgres'
  const scan = node({ id: 2, type: pg ? 'Seq Scan' : 'Full table scan', relation: 'orders', rows: pg ? 100 : 98712, cost: pg ? 2097 : 9588.18, self: an ? 36.2 : 2097, share: an ? 86.4 : 92.4, hot: true,
    details: pg ? { Alias: 'o', Filter: "(status = 'open'::text)", 'Startup Cost': 0, 'Plan Width': 20, ...(an ? { 'Rows Removed by Filter': 95790 } : {}) } : { access_type: 'ALL', attached_condition: "(`shop`.`o`.`status` = 'open')", possible_keys: ['customer_id'], filtered: '10.00' } },
  { actual_rows: 4210, actual_ms: 36.2, loops: 1 })
  const lookup = node({ id: pg ? 4 : 3, type: pg ? 'Index Scan' : 'Unique index lookup', relation: 'customers', index: pg ? 'customers_pkey' : 'PRIMARY', rows: 1, cost: pg ? 18 : 3455.09, self: an ? 0.2 : 18, share: an ? 0.5 : 0.8,
    details: pg ? { Alias: 'c', 'Scan Direction': 'Forward' } : { access_type: 'eq_ref', ref: ['shop.o.customer_id'], used_key_parts: ['id'] } },
  { actual_rows: 1, actual_ms: 0.2, loops: 4210 })
  const plan = pg
    ? node({ id: 0, type: 'Sort', rows: 100, cost: 2155.68, self: an ? 2.4 : 3.6, share: an ? 5.7 : 0.2, details: { 'Sort Key': ['o.created_at DESC'], ...(an ? { 'Sort Method': 'external merge', 'Sort Space Used': 4096 } : {}) },
      children: [node({ id: 1, type: 'Hash Join', rows: 100, cost: 2152.1, self: an ? 2.3 : 37.1, share: an ? 5.4 : 1.6, details: { 'Join Type': 'Inner', 'Hash Cond': '(o.customer_id = c.id)' },
        children: [scan, node({ id: 3, type: 'Hash', rows: 1000, cost: 18, self: 0, share: 0, children: [lookup] }, { actual_rows: 1000, actual_ms: 0.35, loops: 1 })] }, { actual_rows: 4210, actual_ms: 38.9, loops: 1 })] },
      { actual_rows: 4210, actual_ms: 41.3, loops: 1 })
    : node({ id: 0, type: 'Query block #1', cost: 10587.32, self: 0, share: 0, details: { select_id: 1 },
      children: [{ id: 1, type: kind === 'mariadb' ? 'Filesort' : 'Sort', self: 0, share: 0, details: { using_filesort: true, using_temporary_table: true },
        children: [{ id: 2, type: 'Nested loop', self: 0, share: 0, children: [{ ...scan, id: 3 }, { ...lookup, id: 4 }] }] }] }, { actual_ms: 41.3 })
  const hints = []
  if (an || !pg) hints.push({ kind: 'seq_scan', node: pg ? 2 : 3, message: `${pg ? 'Seq Scan' : 'Full table scan'} on orders reads about 100k rows to filter them (status = 'open'): an index on the filtered columns may help.` })
  if (an) hints.push({ kind: 'estimate', node: pg ? 2 : 3, message: `${pg ? 'Seq Scan' : 'Full table scan'} on orders: estimated ${pg ? 100 : '99k'} rows, got 4210: the statistics may be stale (ANALYZE the table) or the conditions correlated.` })
  if (pg && an) hints.push({ kind: 'disk_sort', node: 0, message: 'The sort spilled to disk (external merge): more work_mem or fewer rows to sort would keep it in memory.' })
  if (!pg) hints.push({ kind: 'filesort', node: 1, message: 'Sorts with a filesort: an index in the ORDER BY / GROUP BY order would avoid it.' }, { kind: 'temporary', node: 1, message: 'Uses a temporary table (GROUP BY, DISTINCT or UNION on columns without a fitting index).' })
  const raw = pg ? [{ Plan: { 'Node Type': 'Sort', 'Total Cost': 2155.68, 'Plan Rows': 100, Plans: ['…'] }, ...(an ? { 'Planning Time': 0.31, 'Execution Time': 41.9 } : {}) }]
    : { query_block: { select_id: 1, cost_info: { query_cost: '10587.32' }, ordering_operation: { using_filesort: true, nested_loop: ['…'] } } }
  return { explain, kind, plan, hints, unit: an ? 'ms' : 'cost', ...(an ? { planning_ms: pg ? 0.31 : 0.14, execution_ms: pg ? 41.9 : 41.3 } : {}), raw, ms: an ? 58 : 9, write }
}

// S3 storage browser: the objects of each mock s3 service, in memory.
const s3Store = {}
function s3Objs(id) {
  return (s3Store[id] ??= {
    'avatars/ada.png': { size: 48213, modified: '2026-12-18T09:12:44Z' },
    'avatars/grace.png': { size: 51802, modified: '2026-12-17T16:03:10Z' },
    'exports/2026-12/orders.csv': { size: 1843222, modified: '2026-12-19T02:00:05Z' },
    'exports/2026-12/customers.csv': { size: 392117, modified: '2026-12-19T02:00:07Z' },
    'robots.txt': { size: 24, modified: '2026-11-02T11:47:52Z' },
  })
}
function mockS3(id, q) {
  const d = dbs.find((x) => x.id === id) ?? fail(404, 'not found')
  if (d.kind !== 's3') fail(422, `the storage browser is for s3 services, not ${d.kind}`)
  const bucket = q.get('bucket') || d.name
  if (bucket !== d.name) fail(404, 's3: NoSuchBucket: Bucket not found')
  const objs = s3Objs(id)
  return { d, bucket, objs }
}

// Redis insights: INFO, clients and the slow log of a cache.
const redisKilled = new Set()
function mockRedisInsights(id, kind = 'redis') {
  const t = (s) => new Date(Date.now() - s * 1000).toISOString()
  const clients = [
    { id: 18, addr: '10.0.2.14:51022', name: 'web', user: 'default', age_s: 86400, idle_s: 0, db: 0, cmd: 'get', flags: 'N', mem_bytes: 22400 },
    { id: 21, addr: '10.0.2.15:40110', name: 'worker', user: 'default', age_s: 7200, idle_s: 3, db: 0, cmd: 'blpop', flags: 'b', mem_bytes: 20500 },
    { id: 34, addr: '10.0.2.14:51388', user: 'default', age_s: 600, idle_s: 412, db: 1, cmd: 'hgetall', flags: 'N', mem_bytes: 18900 },
  ].filter((c) => !redisKilled.has(`${id}/${c.id}`))
  return { kind, data: {
    version: kind === 'valkey' ? '9.2.2' : '8.0.2', uptime_s: 1209600, role: 'master',
    memory: { used: 188e6, peak: 201e6, rss: 231e6, fragmentation: 1.23, maxmemory: 200 * 2 ** 20, policy: 'allkeys-lru' },
    stats: { ops_per_sec: 1840, commands: 912338411, hits: 80211933, misses: 9120044, hit_rate: 80211933 / (80211933 + 9120044), evicted: 120433, expired: 3304912,
      connected_clients: clients.length, blocked_clients: 1, max_clients: 10000, connections_received: 4410, connections_rejected: 0 },
    persistence: { aof: true, aof_status: 'ok', aof_rewriting: false, rdb_status: 'ok', rdb_saving: false, last_save: t(1800), changes_since_save: 9120, loading: false },
    keyspace: [{ db: 0, keys: 412009, expires: 398112, avg_ttl_ms: 3412000 }, { db: 1, keys: 1204, expires: 0, avg_ttl_ms: 0 }],
    clients,
    slowlog: [
      { id: 88, time: t(240), duration_us: 41230, command: ['KEYS', 'session:*'], client: '10.0.2.14:51388', name: '' },
      { id: 87, time: t(3600), duration_us: 18200, command: ['HGETALL', 'catalog:all'], client: '10.0.2.15:40110', name: 'worker' },
      { id: 86, time: t(7400), duration_us: 11050, command: ['ZRANGE', 'leaderboard', '0', '-1', 'WITHSCORES'], client: '10.0.2.14:51022', name: 'web' },
    ],
  } }
}
function mockRedisKeys(db) {
  const keys = db === 1
    ? [{ key: 'config:flags', type: 'hash', bytes: 9120, ttl_ms: -1 }]
    : [
      { key: 'catalog:all', type: 'hash', bytes: 14.2e6, ttl_ms: -1 },
      { key: 'leaderboard', type: 'zset', bytes: 6.1e6, ttl_ms: -1 },
      { key: 'queue:emails', type: 'list', bytes: 2.4e6, ttl_ms: -1 },
      { key: 'session:9f1c2a', type: 'string', bytes: 81920, ttl_ms: 1630000 },
      { key: 'rate:10.0.2.14', type: 'zset', bytes: 40960, ttl_ms: 52000 },
    ]
  return { db, keys, scanned: db === 1 ? 1204 : 20000, total: db === 1 ? 1204 : 412009, sampled: db !== 1, ms: db === 1 ? 84 : 2011 }
}

// Redis key browser: a small key space per database of each cache, a
// glob pattern, pages of 25, previews and admin writes.
const redisStores = {}
function redisStore(id, db) {
  const st = (redisStores[`${id}/${db}`] ??= new Map())
  if (st.size || st.seeded) return st
  st.seeded = true
  const hex = (t) => [...new TextEncoder().encode(t)].map((b) => b.toString(16).padStart(2, '0')).join('')
  const put = (key, type, value, ttl_ms = -1, extra = {}) => st.set(extra.key_hex ?? hex(key), { key, key_hex: extra.key_hex ?? hex(key), type, value, ttl_ms, ...extra })
  if (db === 1) { put('config:flags', 'hash', [['dark_mode', 'on'], ['beta_checkout', 'off']]); return st }
  for (let i = 1; i <= 60; i++) put(`session:${(0x9f1c2a + i * 7919).toString(16)}`, 'string', JSON.stringify({ user: 1000 + i, cart: i % 4, csrf: 'b1946ac92492d2347c6235b4d2611184' }), 1630000 - i * 9000)
  for (let i = 1; i <= 12; i++) put(`user:${i}:profile`, 'hash', [['name', ['Jana', 'Peter', 'Eva', 'Marek'][i % 4] + ' ' + i], ['plan', i % 3 ? 'free' : 'pro'], ['created', '2026-11-0' + (i % 9 + 1)]])
  put('catalog:all', 'hash', Array.from({ length: 50 }, (_, i) => [`sku-${1000 + i}`, JSON.stringify({ price: 9.9 + i, stock: 40 - i })]), -1, { length: 18234 })
  put('leaderboard', 'zset', Array.from({ length: 10 }, (_, i) => [`player-${i + 1}`, String(9800 - i * 431)]), -1, { length: 41210 })
  put('queue:emails', 'list', ['{"to":"ann@example.com","template":"welcome"}', '{"to":"bob@example.com","template":"receipt"}', '{"to":"eva@example.com","template":"reset"}'], -1, { length: 2311 })
  put('online', 'set', ['user:3', 'user:7', 'user:12'])
  put('events', 'stream', [['1766300000000-0', [['type', 'signup'], ['user', '12']]], ['1766300004211-0', [['type', 'order'], ['user', '7'], ['total', '42.90']]]], -1, { length: 88120 })
  put('rate:10.0.2.14', 'zset', [['1766300100', '1766300100'], ['1766300101', '1766300101']], 52000)
  put('greeting', 'string', 'Ahoj, svet!')
  put('report:latest', 'string', 'x'.repeat(1024), -1, { length: 48211 })
  put('img\\xff\\xd8', 'string', '\\xff\\xd8\\xff\\xe0\\x00\\x10JFIF', -1, { key_hex: '696d67ffd8', binary: true, vbinary: true })
  return st
}
function mockRedisBrowse(id, q) {
  const db = +(q.get('db') ?? 0), pattern = q.get('pattern') || '*', from = +(q.get('cursor') ?? 0)
  const re = new RegExp('^' + pattern.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.') + '$')
  const all = [...redisStore(id, db).values()]
  const page = []
  let i = from
  for (; i < all.length && page.length < 25; i++) if (re.test(all[i].key)) page.push(all[i])
  const next = i >= all.length ? '0' : String(i)
  const size = (k) => (k.type === 'string' ? (k.length ?? k.value.length) + 56 : (k.length ?? k.value.length) * 72 + 96)
  return { db, pattern, cursor: next, ms: 6 + page.length,
    keys: page.map((k) => ({ key: k.key, key_hex: k.key_hex, ...(k.binary ? { binary: true } : {}), type: k.type, ttl_ms: k.ttl_ms, bytes: size(k) })) }
}
// Schema browser: a shop-like schema (postgres: public and billing, with
// views and a partitioned table; mysql/mariadb: their one database) and
// 260 audit_NNN tables so the list pages.
const schemaCol = (name, type, o = {}) => ({ name, type, nullable: !o.nn, default: o.def ?? null, primary: !!o.pk, ...(o.extra ? { extra: o.extra } : {}), ...(o.comment ? { comment: o.comment } : {}) })
function schemaMockTables(d) {
  const pg = d.kind === 'postgres'
  const ns = pg ? 'public' : d.name
  const id = pg ? schemaCol('id', 'bigint', { nn: true, pk: true, extra: 'identity by default' }) : schemaCol('id', 'bigint', { nn: true, pk: true, extra: 'auto_increment' })
  const ts = pg ? 'timestamp with time zone' : 'datetime'
  const now = pg ? 'now()' : 'CURRENT_TIMESTAMP'
  const t = [
    { schema: ns, name: 'customers', kind: 'table', rows: 48210, bytes: 14.2e6, comment: 'One row per signed-up customer',
      columns: [id, schemaCol('email', pg ? 'text' : 'varchar(255)', { nn: true }), schemaCol('name', pg ? 'text' : 'varchar(120)'), schemaCol('phone', pg ? 'text' : 'varchar(40)'),
        schemaCol('created_at', ts, { nn: true, def: now })],
      indexes: [{ name: pg ? 'customers_pkey' : 'PRIMARY', columns: ['id'], unique: true, primary: true, method: pg ? 'btree' : 'BTREE', bytes: 1.1e6 },
        { name: pg ? 'customers_email_key' : 'email', columns: ['email'], unique: true, primary: false, method: pg ? 'btree' : 'BTREE', bytes: 2.4e6 }],
      foreign_keys: [], checks: [] },
    { schema: ns, name: 'orders', kind: 'table', rows: 312904, bytes: 96.4e6,
      columns: [id, schemaCol('customer_id', 'bigint', { nn: true }), schemaCol('status', pg ? 'text' : "enum('new','paid','shipped','cancelled')", { nn: true, def: pg ? "'new'::text" : "'new'" }),
        schemaCol('total_cents', 'integer', { nn: true }), schemaCol('note', pg ? 'text' : 'varchar(500)', { comment: 'Free text from checkout' }), schemaCol('created_at', ts, { nn: true, def: now })],
      indexes: [{ name: pg ? 'orders_pkey' : 'PRIMARY', columns: ['id'], unique: true, primary: true, method: pg ? 'btree' : 'BTREE', bytes: 7.0e6 },
        { name: 'orders_customer_idx', columns: ['customer_id', 'created_at'], unique: false, primary: false, method: pg ? 'btree' : 'BTREE', bytes: 11.3e6 },
        ...(pg ? [{ name: 'orders_open_idx', columns: ['created_at'], unique: false, primary: false, method: 'btree', where: "status = 'new'::text", bytes: 180e3 }] : [])],
      foreign_keys: [{ name: 'orders_customer_id_fkey', columns: ['customer_id'], ref_schema: ns, ref_table: 'customers', ref_columns: ['id'], on_update: 'NO ACTION', on_delete: 'CASCADE' }],
      checks: pg ? [{ name: 'orders_total_cents_check', definition: 'CHECK (total_cents >= 0)' }] : [] },
    { schema: ns, name: 'order_items', kind: 'table', rows: 801377, bytes: 121.8e6,
      columns: [schemaCol('order_id', 'bigint', { nn: true, pk: true }), schemaCol('line', 'smallint', { nn: true, pk: true }), schemaCol('sku', pg ? 'text' : 'varchar(64)', { nn: true }),
        schemaCol('quantity', 'integer', { nn: true, def: '1' }), schemaCol('price_cents', 'integer', { nn: true })],
      indexes: [{ name: pg ? 'order_items_pkey' : 'PRIMARY', columns: ['order_id', 'line'], unique: true, primary: true, method: pg ? 'btree' : 'BTREE', bytes: 18.2e6 }],
      foreign_keys: [{ name: 'order_items_order_id_fkey', columns: ['order_id'], ref_schema: ns, ref_table: 'orders', ref_columns: ['id'], on_update: 'NO ACTION', on_delete: 'CASCADE' }],
      checks: [] },
    { schema: ns, name: 'open_orders', kind: 'view', rows: -1, bytes: 0,
      columns: [schemaCol('id', 'bigint'), schemaCol('email', 'text'), schemaCol('total_cents', 'integer'), schemaCol('created_at', ts)],
      indexes: [], foreign_keys: [], checks: [],
      definition: ` SELECT o.id,\n    c.email,\n    o.total_cents,\n    o.created_at\n   FROM orders o\n     JOIN customers c ON c.id = o.customer_id\n  WHERE o.status = 'new'::text;` },
  ]
  if (pg) {
    t.push({ schema: 'billing', name: 'invoices', kind: 'partitioned table', rows: 92011, bytes: 31.5e6,
      columns: [id, schemaCol('order_id', 'bigint', { nn: true }), schemaCol('issued_on', 'date', { nn: true }), schemaCol('pdf_url', 'text')],
      indexes: [{ name: 'invoices_pkey', columns: ['id', 'issued_on'], unique: true, primary: true, method: 'btree', bytes: 0 }],
      foreign_keys: [{ name: 'invoices_order_id_fkey', columns: ['order_id'], ref_schema: 'public', ref_table: 'orders', ref_columns: ['id'], on_update: 'NO ACTION', on_delete: 'RESTRICT' }], checks: [] })
    t.push({ schema: 'billing', name: 'monthly_revenue', kind: 'materialized view', rows: 36, bytes: 16384,
      columns: [schemaCol('month', ts), schemaCol('revenue_cents', 'bigint')], indexes: [], foreign_keys: [], checks: [],
      definition: " SELECT date_trunc('month'::text, created_at) AS month,\n    sum(total_cents) AS revenue_cents\n   FROM orders\n  GROUP BY (date_trunc('month'::text, created_at));" })
  }
  for (let i = 1; i <= 260; i++) {
    const n = `audit_${String(i).padStart(3, '0')}`
    t.push({ schema: ns, name: n, kind: 'table', rows: 1000 + i * 37, bytes: 81920 + i * 4096, columns: [id, schemaCol('at', ts, { nn: true }), schemaCol('who', 'text'), schemaCol('what', pg ? 'jsonb' : 'json')],
      indexes: [{ name: pg ? `${n}_pkey` : 'PRIMARY', columns: ['id'], unique: true, primary: true, method: pg ? 'btree' : 'BTREE', bytes: 16384 }], foreign_keys: [], checks: [] })
  }
  if (!pg) for (const x of t) x.engine = x.kind === 'view' ? '' : 'InnoDB'
  return t
}
// A database inside the add-on: a small one of its own.
function innerMockTables(d, name) {
  if (!name || name === d.name) return schemaMockTables(d)
  const col = (name, type, primary) => ({ name, type, nullable: !primary, default: null, ...(primary && { primary }) })
  return ['posts', 'comments', 'authors'].map((t, i) => ({ schema: d.kind === 'postgres' ? 'public' : name, name: t, kind: 'table', rows: 140 * (i + 1), bytes: 9e5 / (i + 1),
    columns: [col('id', 'bigint', true), col(t === 'authors' ? 'name' : 'body', 'text')],
    indexes: [{ name: `${t}_pkey`, columns: ['id'], unique: true, primary: true, method: 'btree', bytes: 32768 }], foreign_keys: [], checks: [] }))
}
function mockSchema(id, q) {
  const d = dbs.find((x) => x.id === id) ?? fail(404, 'not found')
  if (!['postgres', 'mysql', 'mariadb'].includes(d.kind)) fail(422, `the schema browser is for postgres, mysql and mariadb, not ${d.kind}`)
  const all = innerMockTables(d, q.get('database'))
  const schema = q.get('schema') ?? '', text = (q.get('q') ?? '').toLowerCase()
  const limit = +(q.get('limit') ?? 200), offset = +(q.get('offset') ?? 0)
  const hit = all.filter((t) => (!schema || t.schema === schema) && t.name.toLowerCase().includes(text)).sort((a, b) => a.schema.localeCompare(b.schema) || a.name.localeCompare(b.name))
  const counts = {}
  for (const t of all) { const c = (counts[t.schema] ??= { name: t.schema, tables: 0, views: 0 }); if (t.kind.includes('view')) c.views++; else c.tables++ }
  const page = hit.slice(offset, offset + limit).map(({ schema, name, kind, rows, bytes, engine, comment }) => ({ schema, name, kind, rows, bytes, ...(engine ? { engine } : {}), ...(comment ? { comment } : {}) }))
  return { kind: d.kind, database: q.get('database') || d.name, schemas: Object.values(counts).sort((a, b) => a.name.localeCompare(b.name)),
    tables: page, total: hit.length, offset, limit, truncated: offset + page.length < hit.length, ...(schema ? { schema } : {}), ...(text ? { q: text } : {}) }
}
function mockSchemaTable(id, q) {
  const d = dbs.find((x) => x.id === id) ?? fail(404, 'not found')
  const all = innerMockTables(d, q.get('database'))
  const schema = q.get('schema') || (d.kind === 'postgres' ? 'public' : q.get('database') || d.name), name = q.get('name') ?? ''
  const t = all.find((x) => x.schema === schema && x.name === name) ?? fail(404, `no table or view "${name}"`)
  const referenced_by = all.flatMap((o) => o.foreign_keys.filter((f) => f.ref_schema === t.schema && f.ref_table === t.name).map((f) => ({ ...f, schema: o.schema, table: o.name })))
  return structuredClone({ ...t, columns: t.columns.map((c, i) => ({ position: i + 1, ...c })), referenced_by })
}
function mockRedisKey(id, method, q, body) {
  const db = method === 'GET' ? +(q.get('db') ?? 0) : body?.db ?? 0
  const st = redisStore(id, db), kh = method === 'GET' ? q.get('key_hex') : body?.key_hex
  const k = st.get(kh)
  if (!k) fail(404, `no key in db ${db}`)
  if (method === 'POST') {
    if (body.action === 'expire') { if (!(body.ttl_s >= 1)) fail(422, 'ttl_s: 1-315360000 seconds'); k.ttl_ms = body.ttl_s * 1000 }
    else if (body.action === 'persist') k.ttl_ms = -1
    else if (body.action === 'delete') st.delete(kh)
    else fail(422, 'action: expire, persist or delete')
    return { db, key: k.key, key_hex: kh, action: body.action, changed: true }
  }
  const b = (t, bin) => ({ text: t.length > 1024 ? t.slice(0, 1024) : t, size: t.length, ...(t.length > 1024 ? { truncated: true } : {}), ...(bin ? { binary: true } : {}) })
  const len = k.length ?? (k.type === 'string' ? k.value.length : k.value.length)
  const base = { db, key: k.key, key_hex: kh, ...(k.binary ? { binary: true } : {}), type: k.type, ttl_ms: k.ttl_ms, length: len, items: [] }
  if (k.type === 'string') return { ...base, bytes: len + 56, value: { ...b(k.value, k.vbinary), size: len, ...(len > k.value.length ? { truncated: true } : {}) }, more: false }
  const items = k.value.slice(0, 50).map((v) => k.type === 'hash' ? { field: b(v[0]), value: b(v[1]) }
    : k.type === 'zset' ? { value: b(v[0]), score: v[1] }
    : k.type === 'stream' ? { id: v[0], fields: v[1].map(([f, x]) => ({ field: b(f), value: b(x) })) }
    : { value: b(v) })
  return { ...base, bytes: len * 72 + 96, items, more: len > items.length }
}

// Postgres maintenance: dead rows, bloat estimates, XID age and runs; a
// started run finishes about 8 seconds later.
const maintRuns = {}
function mockMaintenance(id, method, body) {
  const st = (maintRuns[id] ??= { running: null, runs: id === 'shop--production--main' ? [
    { id: 'a1', action: 'vacuum', by: 'schedule', status: 'succeeded', started: hoursAgo(80), finished: hoursAgo(79.9), seconds: 312.4 },
    { id: 'a2', action: 'reindex', target: 'public.orders_created_at_idx', by: 'admin', status: 'failed', started: hoursAgo(120), finished: hoursAgo(119.99), seconds: 14.2,
      error: 'ERROR:  could not create unique index "orders_created_at_idx_ccnew"\nDETAIL:  Key (created_at)=(2026-12-01 10:00:00+00) is duplicated.' },
    { id: 'a3', action: 'vacuum', by: 'schedule', status: 'succeeded', started: hoursAgo(248), finished: hoursAgo(247.9), seconds: 288.0 },
  ] : [] })
  const d = dbs.find((x) => x.id === id)
  if (method === 'POST') {
    if (st.running) fail(409, 'a maintenance run of this database is in progress; wait for it to finish')
    const target = body.table || body.index ? `${body.schema || 'public'}.${body.table || body.index}` : ''
    st.running = { id: Math.random().toString(16).slice(2, 14), action: body.action, ...(target ? { target } : {}), by: 'admin', status: 'running', started: new Date().toISOString() }
    return structuredClone(st.running)
  }
  if (st.running && Date.now() - Date.parse(st.running.started) > 8000) {
    const finished = new Date().toISOString()
    st.runs.unshift({ ...st.running, status: 'succeeded', finished, seconds: (Date.parse(finished) - Date.parse(st.running.started)) / 1000 })
    st.running = null
  }
  const ts = (h) => (h == null ? null : hoursAgo(h))
  const tbl = (name, live, dead, vac, avac, an, aan, bytes, bloat, xid, extra = {}) => ({ schema: 'public', name, live_tuples: live, dead_tuples: dead,
    dead_pct: live + dead ? +((100 * dead) / (live + dead)).toFixed(1) : null, modified_since_analyze: Math.round(dead * 0.6),
    last_vacuum: ts(vac), last_autovacuum: ts(avac), last_analyze: ts(an), last_autoanalyze: ts(aan), vacuum_count: vac == null ? 0 : 2, autovacuum_count: avac == null ? 0 : 41,
    analyze_count: an == null ? 0 : 1, autoanalyze_count: aan == null ? 0 : 37, xid_age: xid, autovacuum: true, bytes,
    bloat_bytes: bloat == null ? null : Math.round(bytes * bloat / 100), bloat_pct: bloat, ...extra })
  const big = id === 'shop--production--main'
  const data = d?.status === 'stopped' ? null : {
    xid_age: big ? 612_000_000 : 48_000_000, xid_percent: big ? 28.5 : 2.24, mxid_age: 1200, freeze_max_age: 200_000_000, autovacuum: true,
    tables: big ? [
      tbl('events', 8_210_000, 2_940_000, null, 30, null, 6, 2_400_000_000, 31.4, 598_000_000),
      tbl('carts', 120_455, 61_200, 70, 2, null, 2, 96_000_000, 44.8, 41_000_000),
      tbl('orders', 911_700, 12_800, 80, 9, 80, 9, 412_000_000, 8.2, 120_000_000),
      tbl('products', 4_212, 3, 80, 200, 80, 200, 2_400_000, 1.1, 77_000_000),
      tbl('audit_log', 1_400_000, 0, null, null, null, null, 380_000_000, null, 612_000_000, { autovacuum: false }),
    ] : [tbl('items', 1200, 40, null, 5, null, 5, 245_760, 4.2, 48_000_000)],
    indexes: big ? [
      { schema: 'public', table: 'events', name: 'events_kind_at_idx', method: 'btree', unique: false, primary: false, valid: true, scans: 2210, bytes: 820_000_000, bloat_bytes: 431_000_000, bloat_pct: 52.6 },
      { schema: 'public', table: 'carts', name: 'carts_pkey', method: 'btree', unique: true, primary: true, valid: true, scans: 120455, bytes: 6_100_000, bloat_bytes: 2_200_000, bloat_pct: 36.1 },
      { schema: 'public', table: 'orders', name: 'orders_created_at_idx', method: 'btree', unique: false, primary: false, valid: true, scans: 18234, bytes: 42_000_000, bloat_bytes: 3_100_000, bloat_pct: 7.4 },
      { schema: 'public', table: 'orders', name: 'orders_created_at_idx_ccnew', method: 'btree', unique: false, primary: false, valid: false, scans: 0, bytes: 39_000_000, bloat_bytes: 0, bloat_pct: 0 },
      { schema: 'public', table: 'products', name: 'products_search_idx', method: 'gin', unique: false, primary: false, valid: true, scans: 912, bytes: 18_000_000, bloat_bytes: null, bloat_pct: null },
    ] : [{ schema: 'public', table: 'items', name: 'items_pkey', method: 'btree', unique: true, primary: true, valid: true, scans: 400, bytes: 49_152, bloat_bytes: 0, bloat_pct: 0 }],
    running: st.running ? [{ pid: 4242, command: st.running.action === 'reindex' ? 'reindex concurrently' : 'vacuum', relation: st.running.target || 'events', phase: st.running.action === 'reindex' ? 'building index' : 'scanning heap',
      blocks_total: 292_000, blocks_done: Math.min(292_000, Math.round((Date.now() - Date.parse(st.running.started)) / 8000 * 292_000)), started: st.running.started }] : [],
  }
  return { kind: 'postgres', ...(d?.maintenance ? { schedule: d.maintenance.schedule, next: new Date(Date.now() + 3 * 864e5).toISOString() } : {}),
    running: structuredClone(st.running), runs: structuredClone(st.runs), warn_percent: 50, fail_percent: 75, data, ...(data ? {} : { error: 'the database is not running' }) }
}

// Postgres index advice: two suggestions for the shop's main database.
// Created ones drop out; the events index "builds" past the request once.
const mockIndexesMade = new Map()
function mockCreateIndex(id, body) {
  if (me.role !== 'admin') fail(403, "needs the project's admin")
  const s = mockIndexAdvice(id, true).suggestions.find((x) => x.schema === body?.schema && x.table === body?.table && x.columns.join() === (body?.columns ?? []).join())
  if (!s) fail(422, `table ${body?.schema}.${body?.table} not found`)
  const index = s.statement.split(' ')[6]
  const key = id + '/' + index
  const seen = mockIndexesMade.get(key)
  if (seen) return { statement: s.statement, index, status: 'exists', ms: 0 }
  mockIndexesMade.set(key, true)
  if (s.table === 'events') return { statement: s.statement, index, status: 'running', ms: 30000, message: 'still building after 30s: the build goes on in the database; see its connections in the insights, and Check again once it is done' }
  return { statement: s.statement, index, status: 'created', ms: 4210 }
}
function mockIndexAdvice(id, all = false) {
  const d = dbs.find((x) => x.id === id.replace(/\/$/, '')) // a trailing /: one inside the add-on
  if (d?.status === 'stopped') fail(409, 'the database is not running')
  const big = id === 'shop--production--main'
  const q = (id, query, calls, total_ms) => ({ id, query, calls, total_ms })
  return { kind: 'postgres', statements: true, generic_plans: true, explained: big ? 14 : 3, failed: big ? 1 : 0,
    suggestions: big ? [
      { schema: 'public', table: 'orders', columns: ['customer_id', 'status'], statement: 'CREATE INDEX CONCURRENTLY IF NOT EXISTS orders_customer_id_status_idx ON public.orders (customer_id, status);',
        reason: 'Sequential scan of orders (about 911700 rows) filtering by equality on customer_id, status; about 14 rows match. The table had 48210 sequential scans reading 43951236000 rows since the table statistics were last reset.',
        rows: 911_700, seq_scans: 48_210, total_ms: 1_284_400,
        queries: [q('-812734', 'SELECT id, total, created_at FROM orders WHERE customer_id = $1 AND status = $2 ORDER BY created_at DESC LIMIT $3', 48_100, 1_270_100), q('39911', 'SELECT count(*) FROM orders WHERE customer_id = $1 AND status = $2', 110, 14_300)] },
      { schema: 'public', table: 'events', columns: ['kind', 'created_at'], statement: 'CREATE INDEX CONCURRENTLY IF NOT EXISTS events_kind_created_at_idx ON public.events (kind, created_at);',
        reason: 'Sequential scan of events (about 8210000 rows) filtering by equality on kind, then a range on created_at; about 1731 rows match. The table had 312 sequential scans reading 2561520000 rows since the table statistics were last reset.',
        rows: 8_210_000, seq_scans: 312, total_ms: 402_900,
        queries: [q('77120', 'SELECT count(*) FROM events WHERE created_at >= $1 AND kind = ANY($2)', 290, 402_900)] },
    ].filter((x) => all || !mockIndexesMade.has(id + '/' + x.statement.split(' ')[6])) : [],
    tables: big ? [
      { schema: 'public', name: 'orders', rows: 911_700, seq_scans: 48_210, seq_rows: 43_951_236_000, index_scans: 18_234 },
      { schema: 'public', name: 'events', rows: 8_210_000, seq_scans: 312, seq_rows: 2_561_520_000, index_scans: 2_210 },
      { schema: 'public', name: 'audit_log', rows: 1_400_000, seq_scans: 4, seq_rows: 5_600_000, index_scans: 0 },
    ] : [] }
}

// MySQL/MariaDB insights: performance_schema on for mysql, off for the
// mariadb (forum) database (tables, redundant indexes and connections only).
function mockMyInsights(id, kind) {
  const on = kind === 'mysql'
  const ago = (s) => new Date(Date.now() - s * 1e3).toISOString()
  const q = (id, query, calls, mean, rows, examined, errors = 0) => ({ id, query, calls, mean_ms: mean, total_ms: +(calls * mean).toFixed(3), rows, rows_examined: examined, errors, last_seen: ago(30) })
  const qs = on ? [
    q('6f1c0a', 'SELECT `p` . * FROM `wp_posts` `p` WHERE `p` . `post_status` = ? ORDER BY `p` . `post_date` DESC LIMIT ?', 48211, 3.8, 482110, 9200000),
    q('a91e22', 'SELECT `option_value` FROM `wp_options` WHERE `option_name` = ? LIMIT ?', 1204411, 0.06, 1204411, 1204411),
    q('c03b7d', 'SELECT COUNT ( * ) FROM `wp_comments` WHERE `comment_content` LIKE ?', 312, 911.2, 312, 41000000),
    q('d47f90', 'UPDATE `wp_options` SET `option_value` = ? WHERE `option_name` = ?', 9122, 1.2, 0, 9122, 3),
  ] : []
  const by = (k) => [...qs].sort((a, b) => b[k] - a[k])
  return { kind, enabled: on, performance_schema: on, statements: on, data: {
    version: on ? '8.4.3' : '11.4.4-MariaDB-ubu2404',
    ...(on ? { slowest: by('mean_ms'), frequent: by('calls'), heaviest: by('total_ms'), stats_since: ago(2 * 86400) } : { slowest: null, frequent: null, heaviest: null }),
    tables: [
      { name: 'wp_comments', engine: 'InnoDB', rows: 410000, table_bytes: 2.9e8, index_bytes: 6.1e7, total_bytes: 3.51e8 },
      { name: 'wp_posts', engine: 'InnoDB', rows: 92000, table_bytes: 1.4e8, index_bytes: 2.2e7, total_bytes: 1.62e8 },
      { name: 'wp_options', engine: 'InnoDB', rows: 1800, table_bytes: 4.2e6, index_bytes: 2e5, total_bytes: 4.4e6 },
    ],
    unused_indexes: on ? [{ table: 'wp_comments', name: 'comment_author_email', columns: ['comment_author_email(10)'] }] : null,
    redundant_indexes: [{ table: 'wp_posts', name: 'post_name_idx', columns: ['post_name(191)'], by: 'post_name', by_columns: ['post_name(191)', 'post_type'], drop: 'ALTER TABLE `wp_posts` DROP INDEX `post_name_idx`' }],
    connections: [
      { pid: 8812, user: 'app', client: '10.0.2.14:41822', database: 'db', command: 'Query', time_s: 4, state: 'Sending data', query: "SELECT COUNT(*) FROM wp_comments WHERE comment_content LIKE '%casino%'" },
      { pid: 8820, user: 'app', client: '10.0.2.15:39110', database: 'db', command: 'Sleep', time_s: 312 },
    ],
  } }
}

// MongoDB insights: serverStatus, collections, a profiler with slow
// operations (when the database has a profile) and two client operations.
function mockMongoInsights(id) {
  const d = dbs.find((x) => x.id === id)
  const on = !!d?.profile
  const ago = (s) => new Date(Date.now() - s * 1e3).toISOString()
  const ix = (name, keys, bytes, ops) => ({ name, keys: JSON.stringify(keys), bytes, ops, since: ago(9 * 86400) })
  return { kind: 'mongodb', enabled: on, ...(on ? { slowms: d.profile.slowms } : {}), data: {
    version: '8.2.1', uptime_s: 9 * 86400 + 3600,
    connections: { current: 14, available: 838846, total_created: 2211, active: 3 },
    opcounters: { insert: 4810221, query: 9120334, update: 1203380, delete: 22011, getmore: 81022, command: 30440112 },
    memory: { resident_mb: 612, virtual_mb: 3120 },
    cache: { bytes: 3.1e8, max_bytes: 4.6e8, dirty_bytes: 2.2e6, read_bytes: 9.8e9, written_bytes: 4.1e9 },
    profile_level: on ? 1 : 0, slowms: on ? d.profile.slowms : 100,
    databases: [{ name: 'admin', size_bytes: 40960, empty: false, system: true }, { name: 'config', size_bytes: 73728, empty: false, system: true }, { name: 'docs', size_bytes: 1.21e9, empty: false, system: false }, { name: 'local', size_bytes: 73728, empty: false, system: true }],
    collections: [
      { database: 'docs', name: 'events', count: 8120330, size_bytes: 2.9e9, storage_bytes: 8.1e8, index_bytes: 2.6e8, avg_obj_bytes: 357, capped: false,
        indexes: [ix('_id_', { _id: 1 }, 1.1e8, 1203), ix('site_1_ts_-1', { site: 1, ts: -1 }, 1.2e8, 9120211), ix('session_1', { session: 1 }, 3e7, 0)] },
      { database: 'docs', name: 'sessions', count: 412003, size_bytes: 1.6e8, storage_bytes: 5.2e7, index_bytes: 1.9e7, avg_obj_bytes: 388, capped: false,
        indexes: [ix('_id_', { _id: 1 }, 9e6, 401223), ix('expires_1', { expires: 1 }, 1e7, 81022)] },
      { database: 'docs', name: 'sites', count: 42, size_bytes: 21000, storage_bytes: 36864, index_bytes: 36864, avg_obj_bytes: 500, capped: false, indexes: [ix('_id_', { _id: 1 }, 36864, 9120)] },
    ],
    operations: [
      { opid: 81522, client: '10.0.3.21:51344', app: 'umami', user: 'app', ns: 'docs.events', op: 'command', secs_running: 4, micros_running: 4211000, waiting_for_lock: false, plan: 'COLLSCAN', command: '{"aggregate":"events","pipeline":[{"$match":{"referrer":{"$regex":"news"}}},{"$group":{"_id":"$path","n":{"$sum":1}}}]}' },
      { opid: 81530, client: '10.0.3.22:40122', app: 'umami', user: 'app', ns: 'docs.sessions', op: 'update', secs_running: 0, micros_running: 1800, waiting_for_lock: true, command: '{"q":{"_id":"s_91c2"},"u":{"$set":{"seen":1}}}' },
    ],
    slow: on ? [
      { ts: ago(120), database: 'docs', ns: 'docs.events', op: 'command', millis: 2840, docs_examined: 8120330, keys_examined: 0, returned: 12, plan: 'COLLSCAN', app: 'umami', client: '10.0.3.21', command: '{"aggregate":"events","pipeline":[{"$match":{"referrer":{"$regex":"news"}}}]}' },
      { ts: ago(900), database: 'docs', ns: 'docs.events', op: 'query', millis: 412, docs_examined: 18022, keys_examined: 18022, returned: 500, plan: 'IXSCAN { site: 1, ts: -1 }', app: 'umami', client: '10.0.3.22', command: '{"find":"events","filter":{"site":"a1"},"sort":{"ts":-1},"limit":500}' },
      { ts: ago(3600), database: 'docs', ns: 'docs.sessions', op: 'remove', millis: 180, docs_examined: 4022, keys_examined: 4022, returned: 0, plan: 'IXSCAN { expires: 1 }', command: '{"q":{"expires":{"$lt":{"$date":"2026-12-21T05:00:00Z"}}},"limit":0}' },
    ] : [],
  } }
}

// Postgres insights: statistics on for shop--production--main only.
// RabbitMQ insights: the management API's overview, node and queues.
function mockRabbitInsights(id) {
  const q = (name, type, ready, unacked, consumers, pub, del, extra = {}) => ({ name, type, durable: true, state: 'running', messages: ready + unacked, ready, unacked, consumers,
    memory_bytes: 40960 + ready * 900, publish_rate: pub, deliver_rate: del, ack_rate: del, ...extra })
  const queues = [
    q('emails', 'quorum', 1240, 32, 0, 18.4, 0),
    q('orders.created', 'quorum', 12, 8, 4, 42.7, 41.9),
    q('invoices', 'classic', 3, 0, 2, 1.2, 1.2),
    q('webhooks.retry', 'classic', 0, 0, 1, 0, 0, { idle_since: new Date(Date.now() - 3600e3).toISOString() }),
    q('amq.gen-Xk2', 'classic', 0, 0, 1, 0, 0, { durable: false, auto_delete: true }),
  ]
  const sum = (k) => queues.reduce((a, x) => a + x[k], 0)
  return { kind: 'rabbitmq', data: {
    version: '4.4.2', erlang: '28.1', uptime_s: 412300, vhost: id.split('--').pop(),
    totals: { messages: sum('messages'), ready: sum('ready'), unacked: sum('unacked'), queues: queues.length, exchanges: 9, consumers: sum('consumers'), connections: 6, channels: 11 },
    rates: { publish: 62.3, deliver: 43.1, ack: 43.1 },
    memory: { used: 148e6, limit: 214e6, alarm: false }, disk: { free: 31.4e9, limit: 50e6, alarm: false },
    queues, queue_count: queues.length,
  } }
}

// Qdrant insights: collections with points, vectors and sizes.
function mockQdrantInsights() {
  const c = (name, points, indexed, segments, vectors, disk, ram, extra = {}) => ({ name, status: 'green', optimizer: 'ok', points, indexed_vectors: indexed, segments, vectors, disk_bytes: disk, ram_bytes: ram, ...extra })
  const collections = [
    c('products', 184220, 184220, 6, [{ name: 'image', size: 512, distance: 'Cosine', on_disk: true }, { name: 'text', size: 384, distance: 'Cosine' }], 1.42e9, 318e6, { aliases: ['products-live'] }),
    c('support-docs', 41877, 40000, 4, [{ size: 1536, distance: 'Cosine' }], 298e6, 262e6, { status: 'yellow' }),
    c('faq', 312, 0, 2, [{ size: 768, distance: 'Dot' }], 2.1e6, 1.4e6),
  ]
  return { kind: 'qdrant', data: { version: '1.21.0', collections, collection_count: collections.length, sizes: true } }
}

// Redpanda insights: topics with messages and retention, consumer groups
// with lag (the staging one is empty: a new broker).
function mockRedpandaInsights(id) {
  if (id !== 'shop--production--stream') {
    return { kind: 'redpanda', data: { version: 'v26.2.8', alive: true, disk_free: 41.2e9, disk_total: 80e9, data_bytes: 3.1e6, topics: [], topic_count: 0, partitions: 0, messages: 0, groups: [], group_count: 0, total_lag: 0 } }
  }
  const week = 604800000
  const topics = [
    { name: 'orders.created', partitions: 6, replicas: 1, messages: 1284331, cleanup_policy: 'delete', retention_ms: week, retention_bytes: -1 },
    { name: 'payments.events', partitions: 3, replicas: 1, messages: 402118, cleanup_policy: 'delete', retention_ms: 30 * 86400000, retention_bytes: 5368709120 },
    { name: 'inventory.snapshot', partitions: 1, replicas: 1, messages: 18220, cleanup_policy: 'compact', retention_ms: -1, retention_bytes: -1 },
    { name: 'emails.outbox-with-a-rather-long-name-for-the-retry-queue', partitions: 1, replicas: 1, messages: 0, cleanup_policy: 'delete', retention_ms: 86400000, retention_bytes: -1 },
  ]
  const groups = [
    { name: 'billing-worker', state: 'Stable', members: 3, lag: 1842, topics: [{ topic: 'orders.created', partitions: 6, lag: 1730 }, { topic: 'payments.events', partitions: 3, lag: 112 }] },
    { name: 'search-indexer', state: 'PreparingRebalance', members: 1, lag: 220, topics: [{ topic: 'inventory.snapshot', partitions: 1, lag: 220 }] },
    { name: 'analytics-backfill', state: 'Empty', members: 0, lag: 0, topics: [{ topic: 'orders.created', partitions: 6, lag: 0 }] },
  ]
  return { kind: 'redpanda', data: {
    version: 'v26.2.8', alive: true, disk_free: 52.4e9, disk_total: 80e9, data_bytes: 9.8e9,
    topics, topic_count: topics.length, partitions: 11, messages: 1704669,
    groups, group_count: groups.length, total_lag: 2062,
  } }
}

function mockInsights(id, database) {
  if (database) { // one inside the add-on: a small one
    const d = dbs.find((x) => x.id === id), main = mockInsights(id)
    const t = innerMockTables(d, database).map((x) => ({ schema: x.schema, name: x.name, rows: x.rows, total_bytes: x.bytes, table_bytes: x.bytes, index_bytes: 32768, seq_scans: 4, index_scans: 900 }))
    const few = (l) => (l ?? []).slice(1, 2)
    return { ...main, data: { ...main.data, slowest: few(main.data.slowest), frequent: few(main.data.frequent), heaviest: few(main.data.heaviest), tables: t, indexes: [], unused: [], redundant: [] } }
  }
  const kind = dbs.find((x) => x.id === id)?.kind
  if (kind === 'redis' || kind === 'valkey') return mockRedisInsights(id, kind)
  if (kind === 'mysql' || kind === 'mariadb') return mockMyInsights(id, kind)
  if (kind === 'mongodb') return mockMongoInsights(id)
  if (kind === 'rabbitmq') return mockRabbitInsights(id)
  if (kind === 'qdrant') return mockQdrantInsights()
  if (kind === 'redpanda') return mockRedpandaInsights(id)
  const on = id === 'shop--production--main'
  const q = (id, query, calls, mean, rows) => ({ id, query, calls, mean_ms: mean, total_ms: +(calls * mean).toFixed(2), rows })
  const qs = on ? [
    q('1', 'SELECT o.*, c.email FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.created_at > $1 ORDER BY o.created_at DESC LIMIT $2', 18234, 42.7, 911700),
    q('2', 'SELECT * FROM products WHERE id = $1', 912033, 0.08, 912033),
    q('3', 'UPDATE carts SET items = $1, updated_at = now() WHERE id = $2', 120455, 1.9, 120455),
    q('4', 'SELECT count(*) FROM events WHERE kind = $1 AND at > $2', 2210, 812.4, 2210),
  ] : []
  const by = (k) => [...qs].sort((a, b) => b[k] - a[k])
  return { enabled: on, statements: on, data: {
    slowest: by('mean_ms'), frequent: by('calls'), heaviest: by('total_ms'),
    tables: [
      { schema: 'public', name: 'events', total_bytes: 2.1e9, table_bytes: 1.6e9, index_bytes: 5e8, rows: 18400000, seq_scans: 41, index_scans: 9120 },
      { schema: 'public', name: 'orders', total_bytes: 3.4e8, table_bytes: 2.2e8, index_bytes: 1.2e8, rows: 920000, seq_scans: 3, index_scans: 18234 },
      { schema: 'public', name: 'products', total_bytes: 4.2e7, table_bytes: 3e7, index_bytes: 1.2e7, rows: 12000, seq_scans: 0, index_scans: 912033 },
    ],
    indexes: [
      { schema: 'public', table: 'events', name: 'events_payload_idx', bytes: 3.1e8, scans: 0, unique: false, primary: false },
      { schema: 'public', table: 'orders', name: 'orders_pkey', bytes: 2.1e7, scans: 18234, unique: true, primary: true },
      { schema: 'public', table: 'orders', name: 'orders_note_idx', bytes: 9.4e6, scans: 0, unique: false, primary: false },
    ],
    connections: [
      { pid: 4121, user: 'app', database: 'main', application: 'web', client: '10.0.2.14', state: 'active', query: 'SELECT count(*) FROM events WHERE kind = $1 AND at > $2', started: new Date(Date.now() - 36e5).toISOString(), query_start: new Date(Date.now() - 4e3).toISOString(), wait: 'IO' },
      { pid: 4133, user: 'app', database: 'main', application: 'worker', client: '10.0.2.15', state: 'idle in transaction', query: 'UPDATE carts SET items = $1, updated_at = now() WHERE id = $2', started: new Date(Date.now() - 72e5).toISOString(), query_start: new Date(Date.now() - 9e4).toISOString() },
      { pid: 4150, user: 'app', database: 'main', application: 'web', client: '10.0.2.14', state: 'idle', query: 'SELECT * FROM products WHERE id = $1', started: new Date(Date.now() - 6e5).toISOString() },
    ],
    stats_since: new Date(Date.now() - 3 * 864e5).toISOString(),
  } }
}

function dbMembers(id) {
  const d = dbs.find((x) => x.id === id)
  const n = replicasOf(d)
  if (!n) fail(422, 'the database has no replicas')
  const primary = primaries[id] ?? 0
  return { primary, ...(d.kind === 'mongodb' ? {} : { address: `${id}.service.consul:11010` }), members: Array.from({ length: n + 1 }, (_, i) => ({
    member: i, group: i ? `db-${i}` : 'db', primary: i === primary, role: i === primary ? 'primary' : 'replica',
    node: `node-${((i + 1) % 3) + 1}`, alloc: (0x5e1a0b2c + i * 0x1111).toString(16), status: 'running',
    ...(i === primary ? {} : { streaming: true, ...(d.kind === 'postgres' ? { lag_bytes: i * 4096 } : {}), lag_seconds: d.kind === 'postgres' ? 0.4 + i : i - 1 }),
  })) }
}

// GET /api/addons/{id}/health: the latest measurement, thresholds, alerts.
function mockDbHealth(id) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, `database ${id} not found`)
  if (!['postgres', 'mysql', 'mariadb'].includes(d.kind)) fail(422, 'health measurements are for postgres, mysql and mariadb databases')
  const ago = (s) => new Date(Date.now() - s * 1000).toISOString()
  const thresholds = Object.fromEntries(['db_connections', 'db_long_transaction', 'db_replication_lag'].map((k) => {
    const def = alertKinds.find((x) => x.kind === k)
    return [k, { rule: k, threshold: def.default_threshold, for_seconds: def.default_for_seconds }]
  }))
  const base = { addon: id, kind: d.kind, checked: ago(25), measured: ago(25), every_seconds: 60, thresholds, alerts: [], max_connections: d.kind === 'postgres' ? +(d.params?.max_connections ?? 100) : 151 }
  const replicas = replicasOf(d) ? Array.from({ length: replicasOf(d) }, (_, i) => ({ member: i + 1, group: `db-${i + 1}`, streaming: true, lag_seconds: d.kind === 'postgres' ? 0.4 : 0, ...(d.kind === 'postgres' ? { lag_bytes: 0 } : {}) })) : undefined
  switch (id) {
    case 'shop--production--main': // busy: connections and an idle transaction over their thresholds
      return { ...base, connections: 172, replicas,
        longest: { pid: 48213, user: 'app', database: 'main', state: 'idle in transaction', seconds: 2840, query: "UPDATE orders SET status = 'shipped', shipped_at = now() WHERE id = $1" },
        alerts: [
          { kind: 'db_long_transaction', rule: 'db_long_transaction', state: 'firing', since: ago(1040), detail: 'the oldest open transaction (session 48213 of user app, idle in transaction) has run for 47 min (alert at 30 min); it holds locks and keeps old row versions from being cleaned up: cancel or terminate it under the database\'s Insights → Connections' },
          { kind: 'db_connections', rule: 'db_connections', state: 'pending', since: ago(140) },
        ] }
    case 'blog--production--db': // a replica falling behind
      return { ...base, connections: 23, replicas: [{ member: 1, group: 'db-1', streaming: true, lag_seconds: 95 }],
        longest: { pid: 311, user: 'app', database: 'db', state: 'Query', seconds: 4, query: 'SELECT COUNT(*) FROM posts WHERE status = ?' },
        alerts: [{ kind: 'db_replication_lag', rule: 'db_replication_lag', state: 'firing', since: ago(300), detail: 'replica db-1 is 95 s behind the primary (alert at 60 s); reads from blog--production--db--ro may be stale and a failover would lose the difference: see the database\'s Replicas card (resync it if it stopped)' }] }
    case 'sites--staging--mysql': // not measured yet
      return { addon: id, kind: d.kind, checked: ago(10), error: 'the database is not running', every_seconds: 60, thresholds, alerts: [], connections: 0, max_connections: 0 }
    case 'sites--production--forum': // the last try failed: the values are older
      return { ...base, checked: ago(20), measured: ago(140), error: 'mariadb: exec: context deadline exceeded', connections: 41, longest: null }
    default:
      return { ...base, connections: 6 + (id.length % 9), replicas, longest: null }
  }
}

function promoteDB(id, member) {
  const { primary, members } = dbMembers(id)
  if (member == null || member < 0 || member >= members.length) fail(422, `member ${member} does not exist (0-${members.length - 1})`)
  if (member === primary) fail(409, `member ${member} is the primary already`)
  primaries[id] = member
  return { primary: member, previous: primary }
}

// POST /api/addons/{id}/move: a few steps, then the node changed.
const dbMoves = {}
function moveDbMock(id, to) {
  const d = dbs.find((x) => x.id === id) ?? fail(404, `database ${id} not found`)
  const st = (dbMoves[id] ??= { runs: [] })
  if (st.at) fail(409, 'the database is moving already')
  if (to.node && to.node === d.node) fail(409, `the database is on node ${to.node} already`)
  st.at = Date.now()
  st.move = { id: 'mv' + st.at, to, by: 'admin', status: 'waiting', nodes: {}, started: new Date().toISOString(), ...(replicasOf(d) ? {} : { temp: 1 }) }
  return { addon: id, move: structuredClone(st.move) }
}
function dbMoveState(id) {
  const st = dbMoves[id]
  if (!st) return {}
  if (st.at) {
    const s = (Date.now() - st.at) / 1000
    const steps = [[3, 'waiting', 'waiting for the database to be healthy'], [8, 'backing_up', 'backup before the move'], [14, 'moving', 'db-1 starts and copies the data'],
      [18, 'moving', 'db-1 takes over as the primary'], [26, 'moving', 'db starts and copies the data'], [30, 'finishing', 'removing the temporary replica']]
    const now = steps.find(([t]) => s < t)
    if (now) Object.assign(st.move, { status: now[1], reason: now[2] })
    else {
      const { id: mid, to, by, started } = st.move
      st.runs.push({ id: mid, to, by, started, status: 'succeeded', finished: new Date().toISOString() })
      const d = dbs.find((x) => x.id === id)
      if (to.node && d) d.node = to.node
      st.at = st.move = undefined
    }
  }
  return { ...(st.move ? { move: structuredClone(st.move) } : {}), ...(st.runs.length ? { moves: structuredClone(st.runs) } : {}) }
}

function putDB(id, b) {
  const [project, environment, name] = id.split('--')
  const i = dbs.findIndex((d) => d.id === id)
  const prev = dbs[i]
  const ext0 = prev?._def?.extensions ?? prev?.extensions ?? []
  const ext = b.extensions ?? ext0
  if (b.extensions && b.kind !== 'postgres') fail(422, `extension "${b.extensions[0]}": not available for ${b.kind}`)
  const gone = ext0.find((e) => !ext.includes(e))
  if (gone) fail(422, `extension "${gone}" cannot be removed (tables may use it)`)
  if (ext.length > 1) fail(422, `extensions: ${ext.join(' and ')} cannot be combined yet (each runs its own image); pick one`)
  for (const e of ext) if (!['vector', 'postgis', 'timescaledb'].includes(e)) fail(422, `extension "${e}": not available for postgres (available: vector, postgis, timescaledb)`)
  for (const e of b.pg_extensions ?? []) {
    if (b.kind !== 'postgres') fail(422, 'pg_extensions: only for postgres')
    if (!pgContrib.includes(e) && !ext.includes(e)) fail(422, `pg_extensions: "${e}" is not available (available: ${[...pgContrib, ...ext].sort().join(', ')})`)
  }
  // Taken off the list: left installed (never dropped on a save).
  for (const e of prev?.pg_extensions ?? []) if (b.pg_extensions && !b.pg_extensions.includes(e) && pgContrib.includes(e)) (pgExtLeft[id] ??= []).includes(e) || pgExtLeft[id].push(e)
  if (b.replicas && !['postgres', 'mysql', 'mariadb', 'mongodb'].includes(b.kind)) fail(422, 'replicas: only for postgres, mysql, mariadb, mongodb')
  if (b.kind === 'mongodb' && b.replicas && b.replicas !== 2) fail(422, 'replicas: MongoDB needs 2 (three servers): it takes a majority to elect a primary, and one of two servers is none')
  if (b.kind === 'mongodb' && b.failover) fail(422, 'failover: not for mongodb: with replicas its servers elect a new primary by themselves')
  if (b.failover && !b.replicas) fail(422, 'failover: needs replicas (postgres, mysql, mariadb with replicas >= 1)')
  if (b.pooler && b.kind !== 'postgres') fail(422, 'pooler: only for postgres')
  if (prev?.pooler && !b.pooler) {
    const users = Object.entries(links).filter(([, ls]) => ls.some(([db, , o]) => db === id && o?.pooled)).map(([a]) => a)
    if (users.length) fail(409, `apps link through the pooler: ${users.join(', ')}`)
  }
  if ((primaries[id] ?? 0) > (b.replicas ?? 0)) fail(422, `primary: member ${primaries[id]} does not exist (replicas: ${b.replicas ?? 0}); promote another member before removing replicas`)
  const d = { ...(prev ?? { id, name, project, environment, kind: b.kind, status: 'pending', running: 0, node: '' }),
    version: b.version ?? prev?.version ?? { postgres: '17-alpine', mysql: '8.4', mariadb: '11.4', mongodb: '8.2', libsql: 'v0.24.33', redis: '7.4-alpine', valkey: '9.2-alpine', clickhouse: '26.8-alpine', s3: 'v2.6.0', meilisearch: 'v1.60', nats: '2.15-alpine', rabbitmq: '4.4-management-alpine', qdrant: 'v1.21.0', redpanda: 'v26.2.8' }[b.kind], backup: !!b.backup,
    replicas: b.replicas || undefined, pooler: !!b.pooler || undefined, profile: b.kind === 'mongodb' ? b.profile : undefined,
    pg_extensions: b.pg_extensions ?? prev?.pg_extensions, params: mockCheckParams(b.kind, b.params), refresh: mockCheckRefresh(id, b), updates: mockCheckUpdates(b),
    _def: { memory_mb: b.memory_mb, backup: b.backup, extensions: ext.length ? ext : undefined, pooler: b.pooler && { mode: 'transaction', pool_size: 20, max_clients: 1000, ...b.pooler }, failover: b.failover && { after_seconds: 60, ...b.failover }, rotate: b.rotate } }
  if (i >= 0) dbs[i] = d; else dbs.push(d)
  setTimeout(() => { d.status = 'running'; d.running = 1 + (b.replicas ?? 0); d.node ||= 'node-2' }, 3000)
  if (b.backup && !sysState.backup_repository) return { addon: id, warnings: ['backups: no backup repository is configured, so the scheduled backups fail until an admin sets one (System page, PUT /api/backups/repository)'] }
  return null
}

// Configuration parameters: a short allow list per kind (the API has
// more), the managed ones, and the running values of a database.
const P = (name, type, help, o = {}) => ({ name, type, help, min: 0, max: 0, ...o })
const paramDefs = {
  postgres: [P('max_connections', 'int', 'Concurrent connections (default 100).', { min: 20, max: 10000 }), P('shared_buffers', 'bytes', "Postgres's buffer cache (default 128MB).", { unit: '8kB', min: 16, max: 2147483647, memory: true }),
    P('work_mem', 'bytes', 'Memory per sort or hash before it spills to disk (default 4MB).', { unit: 'kB', min: 64, max: 2147483647 }), P('maintenance_work_mem', 'bytes', 'Memory for VACUUM, CREATE INDEX and similar (default 64MB).', { unit: 'kB', min: 1024, max: 2147483647 }),
    P('statement_timeout', 'duration', 'Cancels statements running longer (default 0: none).', { unit: 'ms', max: 2147483647 }), P('idle_in_transaction_session_timeout', 'duration', 'Ends sessions idle inside a transaction for longer (default 0: none).', { unit: 'ms', max: 2147483647 }),
    P('log_min_duration_statement', 'duration', 'Logs statements running at least this long (default -1: off).', { unit: 'ms', min: -1, max: 2147483647 }), P('log_statement', 'enum', 'Which statements are logged (default none).', { values: ['none', 'ddl', 'mod', 'all'] }),
    P('random_page_cost', 'float', "The planner's cost of a random page read (default 4; 1.1 suits SSDs).", { max: 1000 }), P('jit', 'bool', 'JIT compilation of expensive queries (default on).')],
  mysql: [P('max_connections', 'int', 'Concurrent client connections (default 151).', { min: 10, max: 100000 }), P('innodb_buffer_pool_size', 'bytes', "InnoDB's cache of data and indexes (default 128M).", { unit: 'B', min: 5242880, max: 1125899906842624, memory: true }),
    P('wait_timeout', 'int', 'Seconds before an idle connection is closed (default 28800).', { unit: 's', min: 1, max: 31536000 }), P('long_query_time', 'float', 'Statements slower than this go to the slow query log (default 10).', { unit: 's', max: 31536000 }),
    P('slow_query_log', 'bool', "The slow query log, in the server's output (default OFF)."), P('transaction_isolation', 'enum', 'The default isolation level (default REPEATABLE-READ).', { values: ['REPEATABLE-READ', 'READ-COMMITTED', 'READ-UNCOMMITTED', 'SERIALIZABLE'] })],
  mongodb: [P('wiredTigerCacheSizeGB', 'float', "WiredTiger's cache (default half of memory less 1 GB, at least 256 MB).", { unit: 'GB', min: 0.25, max: 10000, memory: true }), P('maxConns', 'int', 'Concurrent connections.', { min: 10, max: 1000000 }),
    P('transactionLifetimeLimitSeconds', 'int', 'Transactions running longer are aborted (default 60).', { unit: 's', min: 1, max: 2147483647, set_parameter: true }), P('notablescan', 'bool', 'Refuses queries that need a collection scan (default false).', { set_parameter: true })],
  redis: [P('maxclients', 'int', 'Concurrent clients (default 10000).', { min: 1, max: 1000000 }), P('timeout', 'int', 'Closes clients idle this long (default 0: never).', { unit: 's', max: 2147483647 }),
    P('appendfsync', 'enum', 'When the append-only file is flushed (default everysec).', { values: ['everysec', 'always', 'no'] }), P('lazyfree-lazy-user-del', 'bool', 'Makes DEL behave like UNLINK.'),
    P('notify-keyspace-events', 'chars', 'Keyspace notifications: event classes as letters (KEg$lshzxetmdnA), e.g. Ex for expired keys (default: none).')],
}
paramDefs.mariadb = paramDefs.mysql
paramDefs.valkey = paramDefs.redis
const paramManaged = {
  postgres: [['shared_preload_libraries', 'set by flotila from insights and the extension'], ['track_io_timing', 'set by flotila with insights'], ['wal_level', 'managed by flotila (replicas, point-in-time recovery)']],
  mysql: [['performance_schema', 'use insights'], ['gtid_mode', 'managed by flotila (replicas)']],
  mongodb: [['slowms', 'use profile.slowms']],
  redis: [['maxmemory', 'use redis.maxmemory'], ['maxmemory-policy', 'use redis.maxmemory_policy'], ['requirepass', "managed by flotila (the database's password)"]],
}
paramManaged.mariadb = paramManaged.mysql
paramManaged.valkey = paramManaged.redis
function mockParamDefs(kind) {
  if (!paramDefs[kind]) fail(404, `no params for ${kind}`)
  return { kind, params: paramDefs[kind], managed: paramManaged[kind].map(([name, reason]) => ({ name, reason })) }
}
function mockCheckParams(kind, params) {
  const out = {}
  for (const [k, v] of Object.entries(params ?? {})) {
    if (!String(v).trim()) continue
    if (!paramDefs[kind]) fail(422, `params: not available for ${kind} (postgres, mysql, mariadb, mongodb, redis and valkey)`)
    const m = paramManaged[kind].find(([n]) => n === k)
    if (m) fail(422, `params.${k}: ${m[1]}`)
    const d = paramDefs[kind].find((p) => p.name === k)
    if (!d) fail(422, `params.${k}: not on the allow list for ${kind} (GET /api/addons/{id}/params lists it)`)
    if ((d.type === 'int' || d.type === 'float') && !(+v >= d.min && +v <= d.max)) fail(422, `params.${k}: ${v} is out of range (${d.min} to ${d.max}${d.unit ? ' ' + d.unit : ''})`)
    if (d.type === 'enum' && !d.values.includes(v)) fail(422, `params.${k}: one of ${d.values.join(', ')}`)
    out[k] = String(v).trim()
  }
  return Object.keys(out).length ? out : undefined
}
const paramRunning = { max_connections: '100', shared_buffers: '128MB', work_mem: '4MB', maintenance_work_mem: '64MB', statement_timeout: '0', idle_in_transaction_session_timeout: '0', log_min_duration_statement: '-1', log_statement: 'none', random_page_cost: '4', jit: 'on',
  shared_preload_libraries: 'pg_stat_statements', track_io_timing: 'on', wal_level: 'replica', innodb_buffer_pool_size: '134217728', wait_timeout: '28800', long_query_time: '10.000000', slow_query_log: 'OFF', transaction_isolation: 'REPEATABLE-READ', performance_schema: 'ON', gtid_mode: 'OFF',
  wiredTigerCacheSizeGB: '0.25', maxConns: '838860', transactionLifetimeLimitSeconds: '60', notablescan: 'false', maxclients: '10000', timeout: '0', appendfsync: 'everysec', 'lazyfree-lazy-user-del': 'no', 'notify-keyspace-events': '', maxmemory: '209715200', 'maxmemory-policy': 'allkeys-lru' }
function mockDbParams(id) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'not found')
  if (!paramDefs[d.kind]) fail(422, 'params are for postgres, mysql, mariadb, mongodb, redis and valkey databases')
  const running = d.status === 'running'
  const cur = (n) => (running ? d.params?.[n] ?? paramRunning[n] : undefined)
  return { addon: id, kind: d.kind, params: paramDefs[d.kind].map((p) => ({ ...p, value: d.params?.[p.name], current: cur(p.name) })),
    managed: paramManaged[d.kind].filter(([n]) => n in paramRunning).map(([name, reason]) => ({ name, reason, current: cur(name) })), ...(running ? {} : { live_error: 'the database is not running' }) }
}

// Postgres extensions (pg_extensions): the list, what is installed (the
// list plus a few left over), drops of ones off the list.
const pgContrib = ['btree_gin', 'btree_gist', 'citext', 'fuzzystrmatch', 'hstore', 'intarray', 'ltree', 'pg_stat_statements', 'pg_trgm', 'pgcrypto', 'tablefunc', 'unaccent', 'uuid-ossp']
const pgExtInfo = { btree_gin: ['1.3', 'support for indexing common datatypes in GIN'], btree_gist: ['1.7', 'support for indexing common datatypes in GiST'], citext: ['1.6', 'data type for case-insensitive character strings'],
  fuzzystrmatch: ['1.2', 'determine similarities and distance between strings'], hstore: ['1.8', 'data type for storing sets of (key, value) pairs'], intarray: ['1.5', 'functions, operators, and index support for 1-D arrays of integers'],
  ltree: ['1.3', 'data type for hierarchical tree-like structures'], pg_stat_statements: ['1.11', 'track planning and execution statistics of all SQL statements executed'], pg_trgm: ['1.6', 'text similarity measurement and index searching based on trigrams'],
  pgcrypto: ['1.3', 'cryptographic functions'], tablefunc: ['1.0', 'functions that manipulate whole tables, including crosstab'], unaccent: ['1.1', 'text search dictionary that removes accents'],
  'uuid-ossp': ['1.1', 'generate universally unique identifiers (UUIDs)'], vector: ['0.8.1', 'vector data type and ivfflat and hnsw access methods'], plpgsql: ['1.0', 'PL/pgSQL procedural language'] }
const pgExtLeft = { 'shop--production--main': ['hstore'] } // installed earlier, taken off the list
function mockPgExtensions(id, method, name) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'not found')
  if (d.kind !== 'postgres') fail(422, 'extensions are for postgres databases')
  const wanted = d.pg_extensions ?? []
  const image = d._def?.extensions ?? d.extensions ?? []
  const allowed = [...pgContrib, ...image.filter((e) => !pgContrib.includes(e))].sort()
  const insights = d.insights || id === 'shop--production--main'
  const left = (pgExtLeft[id] ??= [])
  if (method === 'DELETE') {
    if (!pgContrib.includes(name)) fail(422, `extension "${name}": only extensions of the allow list (${pgContrib.join(', ')}) can be dropped here`)
    if (wanted.includes(name)) fail(409, `extension "${name}" is in the database's pg_extensions: take it off the list first`)
    if (name === 'citext' && id === 'shop--production--main') fail(409, 'objects use citext: ERROR:  cannot drop extension citext because other objects depend on it\nDETAIL:  column email of table customers depends on type citext')
    pgExtLeft[id] = left.filter((e) => e !== name)
    return { addon: id, dropped: name }
  }
  const pending = d.status === 'running' ? [] : wanted
  const installed = new Set(d.status === 'running' ? ['plpgsql', ...wanted, ...left, ...image, ...(insights ? ['pg_stat_statements'] : [])] : [])
  const names = [...new Set([...allowed, ...installed])].sort()
  const extensions = d.status === 'running' ? names.map((n) => {
    const [ver, comment] = pgExtInfo[n] ?? ['1.0', '']
    const inst = installed.has(n)
    const droppable = inst && pgContrib.includes(n) && !wanted.includes(n) && !(n === 'pg_stat_statements' && insights)
    return { name: n, default_version: ver, ...(inst ? { installed_version: ver } : {}), comment, available: true, allowed: allowed.includes(n), wanted: wanted.includes(n), ...(droppable ? { left: true, droppable: true } : {}) }
  }) : null
  return { addon: id, wanted, allowed, pending, ...(d.status === 'running' ? { tried: hoursAgo(30) } : {}), extensions, ...(extensions ? {} : { live_error: 'the database is not running' }) }
}

// Point-in-time recovery: the window of a database with backup.pitr, and a
// restore into a new database that becomes ready after a few seconds.
function pitr(id, method, b) {
  const src = dbs.find((x) => x.id === id)
  if (id !== 'shop--production--main') fail(422, 'point-in-time recovery is off for this database (backup.pitr)')
  const now = Date.now(), from = new Date(now - 7 * 864e5 + 3 * 36e5).toISOString(), to = new Date(now - 90e3).toISOString()
  if (method === 'GET') return { from, to, base_backups: 7, wal_at: new Date(now - 30e3).toISOString() }
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(b.name ?? '') || b.name.length > 30) fail(422, `name: database name "${b.name ?? ''}": lowercase letters, digits and single dashes, at most 30 characters`)
  const nid = `${src.project}--${src.environment}--${b.name}`
  if (dbs.some((d) => d.id === nid) || apps.some((a) => a.id === nid)) fail(409, `a database named "${b.name}" exists in this environment`)
  if (b.target_time && (b.target_time < from || b.target_time > to)) fail(422, `target_time: the archive covers ${from.slice(0, 19)}Z to ${to.slice(0, 19)}Z`)
  const origin = { addon: id, name: src.name, time: b.target_time, base: 'b7c41e09d2f35a8e', restore_id: now.toString(36), status: 'restoring', created: new Date(now).toISOString() }
  const d = { id: nid, name: b.name, project: src.project, environment: src.environment, kind: 'postgres', version: src.version, status: 'restoring', running: 0, node: 'node-1', backup: true, origin }
  dbs.push(d)
  setTimeout(() => { origin.status = 'ready'; d.status = 'pending' }, 6000)
  setTimeout(() => { d.status = 'running'; d.running = 1 }, 9000)
  return { addon: nid, restore_id: origin.restore_id, base: origin.base, target_time: b.target_time ?? '0001-01-01T00:00:00Z' }
}

// Refresh from another database: shop--staging--main is refreshed every
// Monday from production (masked, apps paused), with a few recorded runs;
// one started now walks through its stages in a few seconds.
const refreshRuns = {}
const refreshRunning = {}
function mockCheckRefresh(id, b) {
  const r = b.refresh
  if (!r) return undefined
  const [project, environment] = id.split('--')
  const src = dbs.find((d) => d.id === r.from)
  if (r.from === id) fail(422, 'refresh.from: another database than this one')
  if (!src) fail(422, `refresh.from: no database ${r.from}`)
  if (src.project !== project) fail(422, `refresh.from: ${r.from} is not in project ${project}`)
  if (src.kind !== b.kind) fail(422, `refresh.from: ${r.from} is ${src.kind}, this database ${b.kind}`)
  if (!src.backup) fail(422, `refresh.from: ${r.from} has no backup schedule; a refresh restores its latest backup`)
  if (r.mask && !src.masking?.length) fail(422, `refresh.mask: ${r.from} has no masking rules`)
  if (environment === 'production' && project === 'shop') fail(422, `refresh: environment ${environment} of project ${project} is protected; a refresh would replace its data`)
  return { ...r }
}
// Minor version updates: shop--production--main (17.2) has 17.4 waiting
// for its Sunday window and two recorded updates; blog's mysql 8.4 floats.
// An update started now walks through its stages in a few seconds.
const mockPgTags = ['17.0', '17.1', '17.2', '17.3', '17.4', '18.0', '17.4-alpine']
const updateRuns = {}
const updateRunning = {}
function mockCheckUpdates(b) {
  const u = b.updates
  if (!u || !u.minor || u.minor === 'off') return undefined
  if (!['notify', 'apply'].includes(u.minor)) fail(422, `updates.minor "${u.minor}": off, notify or apply`)
  if (u.minor === 'apply' && !u.window) fail(422, 'updates.window: apply needs a maintenance window, e.g. {"cron":"0 3 * * 0","duration":"2h"}')
  if (b.kind === 'postgres' && b.extensions?.length) fail(422, `updates: the database runs the ${b.extensions[0]} extension's image, which follows the Postgres major on its own`)
  return structuredClone(u)
}
function mockUpdateTarget(d) {
  if (d.kind === 'postgres' && d.extensions?.length) return { unsupported: `the database runs the ${d.extensions[0]} extension's image, which follows the Postgres major on its own` }
  const keep = ['postgres', 'redis', 'valkey'].includes(d.kind) ? 1 : 2
  const m = String(d.version).match(/^(v?)([0-9]+(?:\.[0-9]+)*)(.*)$/)
  if (!m) return { detail: `the tag ${d.version} is not a version number` }
  const nums = m[2].split('.').map(Number)
  if (nums.length <= keep) return { detail: `the tag ${d.version} follows its series already (pulled again when the database restarts); pin a full version such as ${m[1]}${[...nums, 1].join('.')}${m[3]} to update it here` }
  const tags = d.kind === 'postgres' ? mockPgTags : []
  let best = nums
  for (const t of tags) {
    const x = t.match(/^(v?)([0-9]+(?:\.[0-9]+)*)(.*)$/)
    if (!x || x[1] !== m[1] || x[3] !== m[3]) continue
    const n = x[2].split('.').map(Number)
    if (n.length !== nums.length || n.slice(0, keep).join('.') !== nums.slice(0, keep).join('.')) continue
    for (let i = 0; i < n.length; i++) if (n[i] !== best[i]) { if (n[i] > best[i]) best = n; break }
  }
  return { available: best === nums ? undefined : m[1] + best.join('.') + m[3] }
}
function dbUpdate(id, method, query) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'no such database')
  const now = Date.now()
  if (!updateRuns[id]) {
    const run = (days, from, to, status, extra) => ({ id: (0x5e10 + days).toString(16), from, to, by: 'window', status, backup: id + '-backup',
      started: new Date(now - days * 864e5).toISOString(), finished: new Date(now - days * 864e5 + 254e3).toISOString(), seconds: 254, ...extra })
    updateRuns[id] = id === 'shop--production--main'
      ? [run(6, '17.1', '17.2', 'succeeded'), run(34, '17.1', '17.2', 'failed', { by: 'peter', reverted: true, reason: 'the deployment of the replicas with 17.2 failed (Nomad reverted it); the database runs 17.1 again' }), run(41, '17.0', '17.1', 'succeeded')]
      : []
  }
  const tg = mockUpdateTarget(d)
  const checked = new Date(now - (query?.check ? 0 : 2 * 36e5)).toISOString()
  if (method === 'POST') {
    if (updateRunning[id]) fail(409, 'an update of this database is running')
    if (tg.unsupported) fail(422, tg.unsupported)
    if (!tg.available) fail(409, tg.detail ?? `no newer tag of the series than ${d.version}`)
    const r = { id: now.toString(16), from: d.version, to: tg.available, by: me.name, status: 'waiting', reason: 'waiting for the database to be healthy', started: new Date(now).toISOString() }
    updateRunning[id] = r
    setTimeout(() => Object.assign(r, { status: 'backing_up', backup: id + '-backup', reason: 'waiting for the pre-update backup' }), 2000)
    setTimeout(() => Object.assign(r, { status: d.replicas ? 'replicas' : 'updating', reason: 'waiting for the deployment of job version 12' }), 5000)
    if (d.replicas) setTimeout(() => Object.assign(r, { status: 'updating', reason: 'waiting for the deployment of job version 13' }), 7500)
    setTimeout(() => {
      const t = Date.now()
      updateRuns[id].unshift({ ...r, status: 'succeeded', reason: undefined, finished: new Date(t).toISOString(), seconds: Math.round((t - now) / 1000) })
      d.version = r.to
      delete updateRunning[id]
    }, 10000)
    return { addon: id, running: r }
  }
  const u = d.updates
  const sunday = () => { const t = new Date(now); t.setUTCDate(t.getUTCDate() + ((7 - t.getUTCDay()) % 7 || 7)); t.setUTCHours(2, 0, 0, 0); return t.toISOString() }
  return { updates: u ?? null, mode: u?.minor ?? 'off', version: d.version, series: ['postgres', 'redis', 'valkey'].includes(d.kind) ? 1 : 2, unsupported: tg.unsupported,
    checked: u || query?.check ? checked : undefined, available: tg.available, found: tg.available ? new Date(now - 3 * 864e5).toISOString() : undefined, detail: tg.detail,
    next_window: u?.window ? { start: sunday(), until: new Date(Date.parse(sunday()) + 2 * 36e5).toISOString() } : undefined,
    running: updateRunning[id], runs: updateRuns[id] }
}

// GET /api/addons/{id}/backups/status (#708): the backup job's newest runs
// without restic; sessions' newest run failed, the staging mysql has had
// no success for days, the rest ran at 03:00 UTC.
function mockBackupStatus(id) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, `database ${id} not found`)
  const b = d._def ? d._def.backup : d.backup ? { schedule: '0 3 * * *', keep_daily: 7, keep_weekly: id === 'shop--production--main' ? 4 : undefined, keep_monthly: id === 'shop--production--main' ? 12 : undefined } : undefined
  const v = { kind: d.kind, supported: !['meilisearch', 'nats', 'redpanda'].includes(d.kind), repository: !!sysState.backup_repository }
  if (!v.supported || !b?.schedule) return v
  const day = 864e5, now = Date.now()
  const at3 = (n) => { const t = new Date(now); t.setUTCHours(3, 0, 0, 0); if (t.getTime() > now) t.setUTCDate(t.getUTCDate() - 1); return new Date(t.getTime() - n * day + 4 * 60e3).toISOString() }
  const next = new Date(Date.parse(at3(0)) - 4 * 60e3 + day).toISOString()
  const job = (n) => `flotila-backup-${id}/periodic-${Math.floor(Date.parse(at3(n)) / 1000)}`
  Object.assign(v, { schedule: b.schedule, next, copy: id === 'shop--production--main' || undefined, pitr: id === 'shop--production--main' || undefined,
    retention: { daily: b.keep_daily || undefined, weekly: b.keep_weekly || undefined, monthly: b.keep_monthly || undefined } })
  if (!v.repository) return { ...v, stale: true }
  if (id === 'blog--production--sessions') return { ...v, last: { job: job(0), status: 'failed', time: at3(0) }, last_success: at3(1) }
  if (id === 'sites--staging--mysql') return { ...v, last: { job: job(0), status: 'failed', time: at3(0) }, last_success: at3(4), stale: true }
  return { ...v, last: { job: job(0), status: 'succeeded', time: at3(0) }, last_success: at3(0) }
}

// GET /api/{addons,apps}/{id}/backups/stats (#825): 30 daily runs; the
// blog's database shrank by two thirds last night (a backup anomaly), the
// staging main database was refreshed five days ago, sessions failed once.
function mockBackupStats(kind, id) {
  const day = 864e5, now = Date.now()
  const at3 = (n) => { const t = new Date(now); t.setUTCHours(3, 0, 0, 0); if (t.getTime() > now) t.setUTCDate(t.getUTCDate() - 1); return new Date(t.getTime() - n * day).toISOString() }
  const base = kind === 'apps' ? 340 * 2 ** 20 : id.includes('main') ? 1.6 * 2 ** 30 : 220 * 2 ** 20
  const runs = []
  for (let n = 29; n >= 0; n--) {
    const wobble = 1 + 0.015 * Math.sin(n * 1.7) + (29 - n) * 0.004
    const r = { job: `flotila-backup-${id}/periodic-${Math.floor(Date.parse(at3(n)) / 1000)}`, at: at3(n), status: 'succeeded', seconds: Math.round(84 + 9 * Math.cos(n)), size: Math.round(base * wobble), added: Math.round(base * 0.012 * wobble), files: kind === 'apps' ? 4812 + 30 - n : 1, stats: true }
    if (id === 'blog--production--sessions' && n === 0) Object.assign(r, { status: 'failed', size: undefined, added: undefined, files: undefined, stats: undefined, seconds: 12 })
    if (id === 'blog--production--db' && n === 0) Object.assign(r, { size: Math.round(base * 0.31), added: 4096, seconds: 41 })
    runs.push(r)
  }
  const th = { shrink_percent: 50, slow_factor: 3, failures: 3 }
  const findings = id === 'blog--production--db'
    ? [{ kind: 'shrink', job: runs.at(-1).job, message: `the backup of ${runs.at(-1).at.slice(0, 16).replace('T', ' ')} UTC is 72.1 MiB, 69% smaller than the median 231.4 MiB of the 7 before it (threshold 50%)` }]
    : []
  const reset = id === 'shop--staging--main' ? { reset: new Date(Date.parse(at3(5)) + 6 * 36e5).toISOString(), reset_reason: 'refresh' } : {}
  return { runs, thresholds: th, findings, ...reset }
}

function dbRefresh(id, method) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'no such database')
  const now = Date.now()
  const protectedEnv = d.project === 'shop' && d.environment === 'production'
  if (!refreshRuns[id]) {
    const run = (days, status, extra) => ({ id: (0x7a10 + days).toString(16), source: 'shop--production--main', by: 'schedule', mask: true, stop_apps: true, status,
      snapshot: (0x4b2c9e1 + days).toString(16), snapshot_time: new Date(now - days * 864e5 - 3 * 36e5).toISOString(), restore_id: 'r' + days, restored: 'succeeded',
      masked: 3, paused: ['shop--staging--web'], started: new Date(now - days * 864e5).toISOString(), finished: new Date(now - days * 864e5 + 312e3).toISOString(), seconds: 312, ...extra })
    refreshRuns[id] = id === 'shop--staging--main'
      ? [run(1, 'succeeded'), run(8, 'failed', { by: 'peter', masked: 0, restored: 'failed', reason: 'the restore failed (the database\'s Backups tab has its log)' }), run(15, 'succeeded')]
      : []
  }
  if (method === 'POST') {
    if (!d.refresh) fail(422, 'the database has no refresh (set refresh.from in its settings)')
    if (protectedEnv) fail(422, `refresh: environment ${d.environment} of project ${d.project} is protected; a refresh would replace its data`)
    if (refreshRunning[id]) fail(409, 'a refresh of this database is running')
    const r = { id: now.toString(16), source: d.refresh.from, by: me.name, mask: !!d.refresh.mask, stop_apps: !!d.refresh.stop_apps, status: 'waiting', reason: 'waiting for the database to be healthy', started: new Date(now).toISOString() }
    refreshRunning[id] = r
    setTimeout(() => Object.assign(r, { status: 'restoring', reason: undefined, snapshot: '9e1f0c2a', snapshot_time: new Date(now - 5 * 36e5).toISOString(), restore_id: 'r' + now, paused: r.stop_apps ? Object.entries(links).filter(([, ls]) => ls.some(([db]) => db === id)).map(([a]) => a) : undefined }), 2500)
    setTimeout(() => Object.assign(r, r.mask ? { status: 'masking', restored: 'succeeded' } : {}), 6000)
    setTimeout(() => {
      const t = Date.now()
      refreshRuns[id].unshift({ ...r, status: 'succeeded', reason: undefined, masked: r.mask ? (dbs.find((x) => x.id === r.source)?.masking?.length ?? 0) : undefined, finished: new Date(t).toISOString(), seconds: Math.round((t - now) / 1000) })
      delete refreshRunning[id]
    }, 9000)
    return { addon: id, running: r }
  }
  const next = d.refresh?.schedule ? (() => { const t = new Date(now); t.setUTCDate(t.getUTCDate() + ((8 - t.getUTCDay()) % 7 || 7)); t.setUTCHours(4, 0, 0, 0); return t.toISOString() })() : undefined
  return { refresh: d.refresh ?? null, next, protected: protectedEnv || undefined, running: refreshRunning[id], runs: refreshRuns[id] }
}

// Imports from an external database: shop--staging--main has two past
// imports (one with a table whose count differs, one failed on the
// password); a started one goes backing_up → waiting → importing →
// succeeded, or fails for a URL with "fail" in it.
const importKinds = ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey']
const importSchemes = { postgres: ['postgres', 'postgresql'], mysql: ['mysql', 'mariadb'], mariadb: ['mysql', 'mariadb'], mongodb: ['mongodb', 'mongodb+srv'], redis: ['redis', 'rediss', 'valkey', 'valkeys'], valkey: ['redis', 'rediss', 'valkey', 'valkeys'] }
const importRuns = {}
const importRunning = {}
const importTimers = {}
function dbImport(id, method, body) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'no such database')
  const now = Date.now()
  if (!importRuns[id]) {
    const tables = [['public.customers', 1204, 1204], ['public.orders', 18234, 18234], ['public.order_items', 52310, 52310], ['public.products', 412, 412], ['public.sessions', 9120, 9187], ['public.schema_migrations', 57, 57]]
      .map(([name, source, target]) => ({ name, source, target }))
    importRuns[id] = id === 'shop--staging--main' ? [
      { id: 'b71c2e', source: 'postgres://shop:***@old-db.example.com:5432/shop?sslmode=require', by: 'peter', status: 'succeeded', backup: 'flotila-backup-' + id,
        reason: '1 of 6 tables have other row counts than the source had (did the source change during the dump?)', tables, mismatched: 1,
        log: 'flotila: dumping the source into shop--staging--main\n-rw-r--r-- 1 root root 48213004 dump.pgc\nflotila: the source has 6 tables\nflotila: loading into shop--staging--main\nflotila: loaded',
        started: new Date(now - 12 * 864e5).toISOString(), finished: new Date(now - 12 * 864e5 + 431e3).toISOString(), seconds: 431 },
      { id: 'a03f91', source: 'postgres://shop:***@old-db.example.com:5432/shop', by: 'peter', status: 'failed',
        reason: 'dumping the source failed: pg_dump: error: connection to server at "old-db.example.com" (203.0.113.7), port 5432 failed: FATAL:  password authentication failed for user "shop"',
        log: 'flotila: dumping the source into shop--staging--main\npg_dump: error: connection to server at "old-db.example.com" (203.0.113.7), port 5432 failed: FATAL:  password authentication failed for user "shop"',
        started: new Date(now - 12 * 864e5 - 36e5).toISOString(), finished: new Date(now - 12 * 864e5 - 36e5 + 4e3).toISOString(), seconds: 4 },
    ] : []
  }
  const supported = importKinds.includes(d.kind)
  if (method === 'POST') {
    if (!supported) fail(422, `import is for ${importKinds.join(', ')} databases, not ${d.kind}`)
    const raw = String(body?.url ?? '').trim()
    if (!raw) fail(422, "url: the external database's URL is required")
    const m = raw.match(/^([a-z+]+):\/\/(?:([^:@]*)(?::(.*))?@)?([^/?@]+)(?:\/([^?]*))?(?:\?(.*))?$/i)
    if (!m || !importSchemes[d.kind].includes(m[1].toLowerCase())) fail(422, `url: want ${importSchemes[d.kind][0]}://user:password@host:port/database`)
    if (!['redis', 'valkey'].includes(d.kind) && (!m[2] || !m[5])) fail(422, `url: a user and a database are required (${importSchemes[d.kind][0]}://user:password@host/database)`)
    if (importRunning[id]) fail(409, 'an import into this database is running')
    const source = `${m[1].toLowerCase()}://${m[2] ? m[2] + (m[3] ? ':***' : '') + '@' : m[3] ? ':***@' : ''}${m[4]}${m[5] ? '/' + m[5] : ['redis', 'valkey'].includes(d.kind) ? '/0' : ''}${m[6] ? '?' + m[6] : ''}`
    const backup = d.backup && !body?.skip_backup
    const r = { id: now.toString(16).slice(-6), source, database: body?.database || undefined, by: me.name, status: backup ? 'backing_up' : 'waiting', backup: backup ? 'flotila-backup-' + id : undefined,
      reason: backup ? 'waiting for the pre-import backup' : 'waiting for the database to be healthy', started: new Date(now).toISOString() }
    importRunning[id] = r
    const sql = ['postgres', 'mysql', 'mariadb'].includes(d.kind)
    const end = (status, reason, extra = {}) => {
      if (importRunning[id] !== r) return
      const t = Date.now()
      importRuns[id].unshift({ ...r, status, reason, ...extra, finished: new Date(t).toISOString(), seconds: Math.round((t - now) / 1000) })
      delete importRunning[id]
    }
    importTimers[id] = [
      setTimeout(() => Object.assign(r, { status: 'waiting', reason: 'waiting for the database to be healthy' }), backup ? 3000 : 0),
      setTimeout(() => Object.assign(r, { status: 'importing', reason: undefined, log: `flotila: dumping the source into ${id}` }), backup ? 5000 : 2000),
      setTimeout(() => Object.assign(r, { log: r.log + (sql ? '\nflotila: the source has 3 tables\nflotila: loading into ' + id : '\nflotila: loading into ' + id) }), backup ? 7000 : 4000),
      setTimeout(() => raw.includes('fail')
        ? end('failed', 'dumping the source failed: could not connect: connection refused', { log: r.log + '\nerror: could not connect: connection refused' })
        : end('succeeded', undefined, { log: r.log + '\nflotila: loaded', ...(sql ? { tables: [{ name: 'users', source: 210, target: 210 }, { name: 'posts', source: 1893, target: 1893 }, { name: 'comments', source: 7720, target: 7720 }] } : {}) }), backup ? 10000 : 7000),
    ]
    return { addon: id, running: r }
  }
  if (method === 'DELETE') {
    const r = importRunning[id]
    if (!r) fail(409, 'no import of this database is running')
    for (const t of importTimers[id] ?? []) clearTimeout(t)
    const t = Date.now()
    const run = { ...r, status: 'cancelled', reason: 'cancelled by ' + me.name, finished: new Date(t).toISOString(), seconds: Math.round((t - Date.parse(r.started)) / 1000) }
    importRuns[id].unshift(run)
    delete importRunning[id]
    return { addon: id, run }
  }
  return { supported, kind: d.kind, backups: !!d.backup, running: importRunning[id], runs: importRuns[id] }
}

// Restore drills: shop--production--main has a weekly drill with a few
// recorded runs (one failed); a started drill succeeds after a few seconds.
const drillChecks = { postgres: "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')", mysql: 'SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE()', mariadb: 'SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE()', mongodb: 'db.getCollectionNames().length', libsql: "SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'libsql_%'", redis: 'DBSIZE', valkey: 'DBSIZE', clickhouse: 'SELECT count() FROM system.tables WHERE database = currentDatabase()', s3: '' }
const drillRuns = {}
const drillRunning = {}
function drillState(id) {
  const d = dbs.find((x) => x.id === id)
  const def = d._def ? d._def.backup?.drill : id === 'shop--production--main' ? { schedule: '0 5 * * 0' } : undefined
  if (!drillRuns[id]) {
    const now = Date.now(), run = (daysAgo, status, extra) => ({ job: `flotila-drill-${id}/periodic-${now - daysAgo * 864e5}`, status, snapshot: (0x5f3a9c1 + daysAgo).toString(16), taken: new Date(now - daysAgo * 864e5 - 2 * 36e5).toISOString(), started: new Date(now - daysAgo * 864e5).toISOString(), finished: new Date(now - daysAgo * 864e5 + 74e3).toISOString(), ...extra })
    drillRuns[id] = def && id === 'shop--production--main'
      ? [run(2, 'succeeded', { check: '23' }), run(9, 'succeeded', { check: '23' }), run(16, 'failed', { snapshot: undefined, taken: undefined, error: 'Fatal: unable to open repository at s3:https://s3.example.com/backups: 403 Forbidden' }), run(23, 'succeeded', { check: '22' })]
      : []
  }
  return { d, def }
}
function drills(id, method) {
  const { d, def } = drillState(id)
  if (method === 'POST') {
    if (!def) fail(422, 'the database has no restore drill schedule (backup.drill)')
    drillRunning[id] = true
    setTimeout(() => {
      const now = Date.now()
      drillRuns[id].unshift({ job: `flotila-drill-${id}/periodic-force-${now}`, status: 'succeeded', snapshot: '9e1f0c2a', taken: new Date(now - 5 * 36e5).toISOString(), started: new Date(now - 7e3).toISOString(), finished: new Date(now).toISOString(), check: '23' })
      drillRunning[id] = false
    }, 7000)
    return { eval_id: 'e' + Date.now().toString(36) }
  }
  return { schedule: def?.schedule, check: def?.check || drillChecks[d.kind], running: !!drillRunning[id], runs: drillRuns[id] }
}

// Volume restore drills of an app (backup.drill on kind volumes): the
// ghost app has a weekly drill with a few runs; a started one passes.
const appDrillRuns = {}
const appDrillRunning = {}
function appDrills(id, method) {
  const b = appDetail(id).app.backup
  const def = b?.kind === 'volumes' ? b.drill : undefined
  const now = Date.now()
  const run = (ago, status, extra) => ({ job: `flotila-voldrill-${id}/periodic-${now - ago}`, status, snapshot: 'web: ' + (0x7a1c3e0 + ago % 97).toString(16), taken: new Date(now - ago - 2 * 36e5).toISOString(), started: new Date(now - ago).toISOString(), finished: new Date(now - ago + 41e3).toISOString(), ...extra })
  appDrillRuns[id] ??= def ? [run(3 * 864e5, 'succeeded', { check: 'web: 1284 of 1283 files, 418230911 of 418230911 bytes restored' }), run(10 * 864e5, 'succeeded', { check: 'web: 1270 of 1269 files, 411002341 of 411002341 bytes restored' })] : []
  if (method === 'POST') {
    if (!def) fail(422, 'the app has no restore drill schedule (backup.drill on volume backups)')
    appDrillRunning[id] = true
    setTimeout(() => { appDrillRuns[id].unshift(run(7e3, 'succeeded', { check: 'web: 1290 of 1289 files, 418511200 of 418511200 bytes restored' })); appDrillRunning[id] = false }, 7000)
    return { eval_id: 'e' + now.toString(36) }
  }
  return { schedule: def?.schedule, check: "restic restore succeeds; restored files and bytes within 50% of the snapshot's", running: !!appDrillRunning[id], runs: appDrillRuns[id] }
}

// Dumps: shop--production--main has one ready dump and masking rules
// (dumps are masked by default); a new one is ready after a few seconds,
// the link is a data: URL with a few bytes. The list is newest first.
const dumpLists = {}
function dumps(id, method, rest, body) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'no such database')
  const now = Date.now()
  dumpLists[id] ??= id === 'shop--production--main'
    ? [{ id: 'dump-20261219-1012-a3f0', source: 'live', status: 'ready', masked: true, file: 'dump.pgc', size: 48213077, by: 'peter', created: new Date(now - 25 * 60e3).toISOString(), expires: new Date(now + 35 * 60e3).toISOString() }]
    : []
  const list = dumpLists[id]
  if (!rest && method === 'POST') {
    if (list.some((x) => x.status === 'running')) fail(409, 'a dump is still running')
    if (body?.snapshot && !d._def?.backup && id !== 'shop--production--main') fail(422, 'the database has no backups')
    const rules = !!d.masking?.length
    const masked = body?.masked ?? rules
    if (masked && !rules) fail(422, 'the database has no masking rules (set masking in its settings)')
    if (!masked && rules && me.role !== 'admin') fail(403, "the database has masking rules: an unmasked dump needs the project's admin")
    list.forEach((x) => { if (x.status === 'ready') x.status = 'expired' })
    const n = { id: `dump-${new Date(now).toISOString().slice(0, 16).replace(/\D/g, '')}-${Math.random().toString(16).slice(2, 6)}`, source: body?.snapshot || 'live', status: 'running', ...(masked ? { masked: true } : {}), file: 'dump.gz', by: me.name, created: new Date(now).toISOString() }
    list.unshift(n)
    setTimeout(() => { n.status = 'ready'; n.size = 31457280; n.ready = new Date().toISOString(); n.expires = new Date(Date.now() + 36e5).toISOString() }, 5000)
    return n
  }
  if (!rest) {
    const rules = !!d.masking?.length
    return { dumps: structuredClone(list), supported: ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey', 'libsql'].includes(d.kind), backups: !!d.backup, masking: rules, can_unmask: rules && me.role === 'admin' }
  }
  const [dumpID, link] = rest.split('/')
  const i = list.findIndex((x) => x.id === dumpID)
  if (i < 0) fail(404, 'no such dump')
  if (method === 'DELETE') { list.splice(i, 1); return null }
  if (link === 'link') {
    if (list[i].status !== 'ready') fail(409, `the dump is ${list[i].status}`)
    return { url: 'data:application/gzip;base64,H4sIAAAAAAAAAwMAAAAAAAAAAAA=', file: `${id.replaceAll('--', '-')}${list[i].masked ? '-masked' : ''}.gz`, size: list[i].size, expires: new Date(now + 15 * 60e3).toISOString() }
  }
  fail(404, 'not found')
}

// Password rotation (rotate): state per database, a run in the mock
// finishes at once (redis and mysql keep the old password for a grace period).
const rotations = {
  'shop--production--cache': { status: 'idle', last: new Date(Date.now() - 12 * 86400e3).toISOString(),
    runs: [{ time: new Date(Date.now() - 12 * 86400e3).toISOString(), by: 'schedule', ok: true }, { time: new Date(Date.now() - 42 * 86400e3).toISOString(), by: 'peter', ok: true }] },
}
function rotation(id, method) {
  const d = dbs.find((x) => x.id === id)
  if (!d) fail(404, 'not found')
  const def = d._def ? d._def.rotate : id === 'shop--production--cache' ? { every: '30d' } : undefined
  const r = (rotations[id] ??= { status: 'idle', runs: [] })
  if (method === 'POST') {
    if (!['postgres', 'mysql', 'mariadb', 'redis', 'valkey'].includes(d.kind)) fail(422, `${d.kind} databases cannot rotate their password`)
    if (!def) fail(422, 'password rotation is off for this database: set rotate in its settings first')
    if (r.status !== 'idle') fail(409, 'a rotation of this database is in progress; try again in a few minutes')
    const now = new Date()
    r.last = now.toISOString()
    r.runs.unshift({ time: r.last, by: 'you', ok: true })
    if (d.kind === 'redis' || d.kind === 'valkey' || d.kind === 'mysql') {
      r.status = 'grace'; r.grace_until = new Date(+now + 5 * 60e3).toISOString()
      setTimeout(() => { r.status = 'idle'; delete r.grace_until }, 20000)
    }
  }
  const days = def?.every?.endsWith('d') ? parseInt(def.every) : 0
  return { enabled: !!def, every: def?.every, status: r.status, grace_until: r.grace_until, last: r.last,
    next: days && r.last ? new Date(+new Date(r.last) + days * 86400e3).toISOString() : undefined, runs: r.runs }
}

function switchDB(to, from) {
  const a = dbs.find((x) => x.id === to), b = dbs.find((x) => x.id === from)
  if (!b || a.id === b.id || a.project !== b.project || a.environment !== b.environment || a.kind !== b.kind) fail(422, 'from: another database of the same kind in the same environment')
  if (a.origin && a.origin.status !== 'ready') fail(409, `the database is a point-in-time restore that is ${a.origin.status}`)
  const moved = []
  for (const [app, ls] of Object.entries(links)) for (const l of ls) if (l[0] === from) { l[0] = to; moved.push(app) }
  return { apps: [...new Set(moved)].sort(), groups: [], skipped_groups: [] }
}

// Client certificate CAs (client_auth): the PEM as stored and its facts.
const mockClientCA = '-----BEGIN CERTIFICATE-----\nMIIBkTCCATegAwIBAgIIGPOI0Ac2aNowCgYIKoZIzj0EAwIwHjEcMBoGA1UEAxMT\nQWNtZSBQYXJ0bmVycyBSb290MB4XDTI2MDEwNTEwMDAwMFoXDTI4MDEwNTEwMDAw\nMFowHjEcMBoGA1UEAxMTQWNtZSBQYXJ0bmVycyBSb290MFkwEwYHKoZIzj0CAQYI\n-----END CERTIFICATE-----\n-----BEGIN CERTIFICATE-----\nMIIBjTCCATOgAwIBAgIIGPOI0Ac2aNswCgYIKoZIzj0EAwIwGjEYMBYGA1UEAxMP\nQWNtZSBMZWdhY3kgQ0EwHhcNMjQwMTEwMDkwMDAwWhcNMjcwMTEwMDkwMDAwWjAa\n-----END CERTIFICATE-----\n'
function mockClientCAFacts() {
  const day = 86400e3
  return [
    { subject: 'CN=Acme Partners Root,O=Acme', issuer: 'CN=Acme Partners Root,O=Acme', not_before: '2026-01-05T10:00:00Z', not_after: '2028-01-05T10:00:00Z', fingerprint: '4f1c2a9b7e30d5c86a1b9e2f70c4d3a85e6f1b2c3d4e5f60718293a4b5c6d7e8', self_signed: true, days_left: Math.floor((Date.parse('2028-01-05T10:00:00Z') - Date.now()) / day) },
    { subject: 'CN=Acme Legacy CA,O=Acme', issuer: 'CN=Acme Legacy CA,O=Acme', not_before: '2024-01-10T09:00:00Z', not_after: new Date(Date.now() + 9 * day).toISOString(), fingerprint: '9a8b7c6d5e4f30211f2e3d4c5b6a79880a1b2c3d4e5f6071829304a5b6c7d8e9', self_signed: true, days_left: 9 },
  ]
}

function moveVolumesMock(id, body) {
  const a = appDetail(id).app, sv = a.services.find((x) => x.name === body.service)
  if (!sv?.volumes?.length) fail(422, `service ${body.service} has no volumes of its own`)
  if ((sv.volumes[0].storage === 'shared' ? 'shared' : 'node') === body.to) fail(409, `the volumes of service ${body.service} are already there`)
  volumeMoves[id] = { service: body.service, to: body.to, id: 'm1', status: body.empty ? 'done' : 'copying', started: new Date().toISOString(), by: me.name }
  if (body.empty) volumesOn[id] = body.to
  return { volume_move: volumeMoves[id] }
}
function volumeMoveOf(id) {
  const m = volumeMoves[id]
  if (m?.status === 'copying' && Date.now() - new Date(m.started) > 6000) {
    Object.assign(m, { status: 'done', finished: new Date().toISOString() })
    volumesOn[id] = m.to
  }
  return m
}

function appDetail(id) {
  const moved = volumeMoveOf(id)
  if (defs[id]) return { app: structuredClone(defs[id]), env_keys: envKeys[id] ?? [], service_env_keys: structuredClone(svcEnvKeys[id] ?? {}), webhook_url_path: `/hooks/${id}` }
  const s = apps.find((a) => a.id === id)
  if (!s) throw Object.assign(new Error('not found'), { status: 404 })
  return {
    app: {
      id: s.id, name: s.name, project: s.project, environment: s.environment, image: s.image, labels: s.labels,
      source: s.name === 'api' || s.project === 'shop' ? { repo: `https://github.com/acme/${s.project}-${s.name}`, ref: 'main', builder: 'auto', ...(s.name === 'api' ? { watch_paths: ['services/api/**', 'libs/**', '!**/*.md'] } : {}) } : undefined,
      source: s.from_app ? { from_app: s.from_app } : s.id === 'shop--staging--api' ? { repo: 'git@bitbucket.org:acme/shop-api.git', ref: 'main', builder: 'auto' } : s.name === 'api' || s.project === 'shop' ? { repo: `https://github.com/acme/${s.project}-${s.name}`, ref: 'main', builder: 'auto', ...(s.name === 'api' ? { build_args: { NODE_VERSION: '22', APP_VERSION: '2.4.1' }, build_secrets: ['SENTRY_DSN'], platforms: ['linux/amd64', 'linux/arm64'] } : {}) } : undefined,
      addons: (links[id] ?? []).map(([db, env, o]) => { const d = dbs.find((x) => x.id === db); return { addon: db, env, name: d.name, kind: d.kind, ...(o?.pooled ? { pooled: true } : {}), ...(o?.replica ? { replica: true } : {}), ...(o?.role ? { role: o.role } : {}), ...(o?.database ? { database: o.database } : {}) } }),
      services: s.services.map((v) => ({
        name: v.name, port: v.port || undefined, count: v.count, domains: v.port && !v.tcp_port && !v.udp_port ? s.domains : undefined,
        cpu: 500, memory_mb: 512, health_path: v.port && !v.tcp_port && !v.udp_port ? '/healthz' : undefined,
        tcp_port: v.tcp_port, udp_port: v.udp_port, allow_ips: v.allow_ips,
        ...(!v.port && s.environment === 'production' ? { memory_max_mb: 2048 } : {}),
        command: v.port ? undefined : ['bin/worker', '--queue=default'],
        volumes: v.name === 'ghost' ? [{ name: 'content', path: '/var/lib/ghost/content', ...(volumesOn[id] === 'shared' ? { storage: 'shared', size_gb: 20 } : {}) }]
          : id === 'analytics--production--plausible' && v.port ? [{ name: 'data', path: '/var/lib/plausible', ...(volumesOn[id] === 'shared' ? { storage: 'shared' } : {}) }] : undefined,
        autoscale: v.autoscale, sleep_after: v.sleep_after,
        ...(s.id === 'blog--production--ghost' ? { auto_size: { min_memory_mb: 256, max_memory_mb: 2048 } } : {}),
        ...(!v.port && s.environment === 'staging' ? { schedule: [{ cron: '0 20 * * 1-5', count: 0 }, { cron: '0 7 * * 1-5', count: 1 }], schedule_time_zone: 'Europe/Bratislava' } : {}),
        ...(v.port && s.id === 'shop--production--web' ? { deploy: { strategy: 'canary', weight: 10, auto_promote_seconds: 900 }, rate_limit: { requests: 100, per: '1m', paths: ['/api/*', '/login'] }, waf: { mode: 'block', exclude: [920350] },
          headers: { set: { 'Cache-Control': 'public, max-age=300', 'Content-Security-Policy': "default-src 'self'; img-src * data:" }, remove: ['Server', 'X-Powered-By'], security: { include_subdomains: true } },
          cors: { origins: ['https://shop.example.com', 'https://*.partners.example.com'], headers: ['Content-Type', 'Authorization'], expose: ['X-Request-Id'], credentials: true, max_age: 3600 },
          limits: { max_body: '25MB', read_timeout: '2m' }, cache: { enabled: true, ttl: '10m', exclude: ['/cart/*', '/account/*'] },
          redirects: [{ from: '/blog/*', to: 'https://blog.example.com/{path}', code: 301 }, { from: '/sale', to: '/collections/winter', code: 302 }],
          rewrites: [{ from: '/v1/*', to: '/api/v1/{path}' }] } : {}),
        ...(!v.port && s.id === 'shop--production--web' ? { depends_on: [{ service: 'web' }, { addon: 'main' }, { addon: 'cache', condition: 'started' }] } : {}),
        ...(v.port && s.id === 'shop--production--api' ? { verify: { path: '/healthz', body: '"db":"ok"', for: '2m', every: '10s', failures: 3, alerts: { window: '15m' } }, slo: { window: '28d', availability: 99.95 } } : {}),
        // Client certificates: partners call the API with certificates of two CAs.
        ...(v.port && s.id === 'shop--production--api' ? { client_auth: { mode: 'require', ca: mockClientCA }, geo: { deny: ['BY', 'RU'] } } : {}),
        ...(v.port && s.id === 'analytics--production--plausible' ? { sign_in: { teams: ['marketing'] } } : {}),
        ...(v.port && s.id === 'shop--production--web' ? { slo: { availability: 99.9, latency: { percentile: 95, ms: 500 } } } : {}),
        ...(s.id === 'shop--production--web' && v.name === 'web' ? { metrics: {} } : {}),
        ...(s.id === 'shop--production--web' && v.name === 'web' ? { files: [
          { path: '/etc/nginx/conf.d/default.conf', content: 'server {\n  listen 8080;\n  location /api/ { proxy_pass ${{api.URL}}; }\n  location / { root /srv/www; try_files $uri /index.html; }\n}\n', content_sha256: 'sha256:3f1c9a0d2b7e4c51' },
          { path: '/run/config/stripe.json', mode: '0600', secret: true, content_sha256: 'sha256:9b2e61f0c4d8a7e3' },
        ] } : {}),
        ...(s.id === 'shop--production--web' && v.name === 'worker' ? { metrics: { port: 9394, interval: '15s' } } : {}),
        ...(s.id === 'shop--production--web' && v.name === 'worker' ? { gpu: { count: 1, vendor: 'nvidia', model: 'L4' }, disk_mb: 8192 } : {}),
        // Container options: the api renders PDFs with headless Chrome (a bigger /dev/shm, init, uid 1000), hardened.
        ...(s.id === 'shop--production--api' && v.port ? { container: { user: '1000:1000', init: true, shm_size_mb: 1024,
          tmpfs: [{ path: '/tmp/chrome', size_mb: 256 }], ulimits: { nofile: '65536:65536' }, extra_hosts: ['ledger.internal:10.20.0.15'],
          read_only: true, cap_drop: ['ALL'], no_new_privileges: true } } : {}),
        // A start script over several lines, with both kinds of quotes.
        ...(s.id === 'analytics--production--plausible' ? { command: ['sh', '-c', 'set -e\nusers=$(psql "$DATABASE_URL" -tAc \'select count(*) from users\')\nif [ "$users" = 0 ]; then\n  /entrypoint.sh db createdb\nfi\nexec /entrypoint.sh run'] } : {}),
        // Graceful shutdown: nginx drains on SIGQUIT, the worker finishes its job.
        ...(s.id === 'shop--production--web' ? { shutdown: v.name === 'worker' ? { timeout: '2m' } : { delay: '5s', signal: 'SIGQUIT', timeout: '30s' } } : {}),
        ...(s.id === 'shop--production--web' && v.name === 'worker' ? { health: { type: 'command', command: ['bin/worker', 'ping'], interval: '30s', timeout: '5s', failures: 3, grace: '1m' } } : {}),
        ...(v.port && s.id === 'shop--production--api' ? { sidecars: [
          { name: 'migrate', image: 'ghcr.io/acme/shop-api:2.14.0', command: ['bin/migrate', 'up'], lifecycle: 'init', inherit_env: true, cpu: 200, memory_mb: 256 },
          { name: 'otel', image: 'otel/opentelemetry-collector-contrib:0.115.0', env: { OTEL_LOG_LEVEL: 'warn' }, cpu: 100, memory_mb: 128 },
        ] } : {}),
        ...(v.port && s.id === 'shop--production--api' ? { health_path: '/ready', health: { path: '/ready', headers: { 'X-Health-Token': 'internal' }, interval: '15s', failures: 5 } } : {}),
        ...(v.port && s.id === 'shop--staging--api' ? { domains: ['staging.shop.example.com'], path: '/api', strip_prefix: true } : {}),
        ...(v.port && s.id === 'shop--staging--web' ? { redirect_from: ['www.staging.shop.example.com'], allow_ips: ['203.0.113.0/24', '198.51.100.7/32'],
          basic_auth: [{ user: 'qa', password_hash: '$2a$10$7EqJtq98hPqEX7fNZaFWoO5hJzRb1YfAqGg0X9Bf6bq7GZ3b2Yb5a' }],
          maintenance: { enabled: true, message: 'Staging is being reset. Back in about 10 minutes.', allow_ips: ['203.0.113.0/24'] },
          error_pages: { 503: 'Staging is starting up. Try again in a minute.' } } : {}),
      })),
      backup: s.name === 'ghost' ? { kind: 'volumes', schedule: '0 4 * * *', keep_daily: 14, drill: { schedule: '0 5 * * 0' } } : undefined,
      paused: s.paused ? { at: s.paused, by: s.paused_by, ...(s.paused_origin ? { origin: s.paused_origin } : {}), ...(s.paused_cron?.length ? { cron: s.paused_cron } : {}) } : undefined,
      paused_counts: s.paused ? s.paused_counts : undefined,
      volume_move: moved && { ...moved },
      sleeping: s.services.some((v) => v.sleeping) ? Object.fromEntries(s.services.filter((v) => v.sleeping).map((v) => [v.name, v.slept ?? new Date(Date.now() - 47 * 60e3).toISOString()])) : undefined,
      scheduled: s.environment === 'staging' && s.services.some((v) => !v.port) ? Object.fromEntries(s.services.filter((v) => !v.port).map((v) => [v.name, { cron: '0 7 * * 1-5', count: 1, since: new Date(Date.now() - 3 * 3600e3).toISOString() }])) : undefined,
      release: s.id === 'shop--production--web' ? ['bin/rails', 'db:migrate'] : undefined,
      released: s.id === 'shop--production--web' ? s.image : undefined,
      cron: s.id === 'shop--production--web' ? [
        { name: 'cleanup', schedule: '*/15 * * * *', command: ['bin/rails', 'sessions:cleanup'], cpu: 200, memory_mb: 256, max_duration: '1m', grace: '5m' },
        { name: 'invoices', schedule: '0 6 * * 1', time_zone: 'Europe/Bratislava', command: ['bin/rails', 'invoices:send'], cpu: 500, memory_mb: 512, grace: '30m' },
        { name: 'ledger', schedule: '', command: ['bin/rails', 'ledger:post'], cpu: 200, memory_mb: 256, after: [{ entry: 'invoices', on: 'success' }] },
        { name: 'reindex', schedule: '0 2 * * *', command: ['bin/rails', 'search:reindex'], cpu: 1000, memory_mb: 1024, suspended: true },
      ] : undefined,
      ...(s.id === 'shop--staging--web' ? { env_schema: {
        STRIPE_SECRET_KEY: { required: true, description: 'Stripe secret key (Dashboard → Developers → API keys)' },
        APP_ENV: { required: true, type: 'enum', enum: ['production', 'staging'] },
        WEB_CONCURRENCY: { type: 'int' },
      } } : {}),
    },
    env_keys: envKeys[id] ?? ['APP_ENV', 'PAYMENTS_API_KEY', 'SECRET_KEY_BASE', 'SENTRY_DSN', 'SMTP_URL'],
    service_env_keys: structuredClone(svcEnvKeys[id] ?? {}),
    webhook_url_path: `/hooks/${id}`,
    ...(s.id === 'shop--production--api' ? { client_cas: { [s.services.find((v) => v.port)?.name ?? 'web']: mockClientCAFacts() } } : {}),
    // Env schema (#872): staging misses the Stripe key, the worker has a bad WEB_CONCURRENCY.
    ...(s.id === 'shop--staging--web' ? { env_schema_problems: [
      { key: 'STRIPE_SECRET_KEY', problem: 'missing', description: 'Stripe secret key (Dashboard → Developers → API keys)' },
      { key: 'WEB_CONCURRENCY', problem: 'invalid', detail: 'not an integer (in service worker)' },
    ] } : {}),
    ...(s.environment === 'staging' && s.services.some((v) => !v.port) ? { schedule_next: Object.fromEntries(s.services.filter((v) => !v.port).map((v) => [v.name, { cron: '0 20 * * 1-5', count: 0, since: new Date(Date.now() + 8 * 3600e3).toISOString() }])) } : {}),
    ...(s.name === 'api' || s.project === 'shop' ? { webhook_secret: 'whsec_demo_9f2c41ab77' } : {}),
  }
}

// ---- canary: shop production web holds version 42 for promotion ----
const canaries = { 'shop--production--web': { version: 42, healthy: new Date(Date.now() - 3 * 60e3), weight: 10 } }
// Deploy verification: a save of an app with verify starts one that
// waits 5 s for the deployment, checks for 20 s and passes (or, with
// verify body "fail", is rolled back after three rounds); other verifying
// apps show a pass from 20 minutes ago.
const verifyStarted = {}
function verificationMock(id) {
  const a = appDetail(id).app
  const svcs = (a.services ?? []).filter((x) => x.verify)
  if (!svcs.length) fail(404, 'no verification: no service of this app has verify, or it was not deployed since')
  const st = verifyStarted[id] ?? { at: Date.now() - 20 * 60e3 - 25e3, version: 6 }
  const t = (Date.now() - st.at) / 1000, iso = (sec) => new Date(st.at + sec * 1000).toISOString()
  const rounds = Math.max(0, Math.min(Math.floor((t - 5) / 5) + 1, st.fail ? 3 : 5))
  const v = { app: id, project: a.project, version: st.version, started: iso(0), services: [] }
  if (t < 5) return { ...v, status: 'waiting', services: svcs.map((x) => ({ name: x.name, rounds: 0, failed: 0, failed_total: 0, instances: 0, last_ok: false })) }
  v.since = iso(5)
  // verify.alerts (#864): the alert window per service.
  const watch = (x) => {
    const w = x.verify.alerts?.window ?? '10m'
    return x.verify.alerts ? { alerts: w, alerts_until: new Date(st.at + 5000 + parseInt(w) * (w.endsWith('h') ? 3600e3 : 60e3)).toISOString() } : {}
  }
  v.services = svcs.map((x) => ({ requests: !!x.verify.path, ...watch(x), ...(st.fail
    ? { name: x.name, rounds, failed: rounds, failed_total: rounds, instances: x.count ?? 1, last_ok: false, last: `instance 3f2a91c0: status 200, body without "${x.verify.body}"`, at: iso(5 + 5 * rounds) }
    : { name: x.name, rounds, failed: 0, failed_total: 0, instances: x.count ?? 1, last_ok: rounds > 0, last: rounds ? `${x.count ?? 1} instances passed` : undefined, at: iso(5 + 5 * rounds) }) }))
  if (st.fail && rounds >= 3) return { ...v, status: 'rolled_back', reason: `service ${svcs[0].name} failed 3 rounds in a row: ${v.services[0].last}`, finished: iso(20), rolled_back_to: st.version + 1 }
  if (!st.fail && t >= 25) return { ...v, status: 'passed', reason: `checked for ${svcs[0].verify.for ?? '1m'}`, finished: iso(25) }
  return { ...v, status: 'verifying' }
}

// Diagnose (GET /api/apps/{id}/diagnose, #724): plausible is the degraded
// app (its deploy crashed on a missing secret, a crash loop, memory near the
// limit, a firing alert, its domain's DNS elsewhere); the others pass, with
// the checks that apply to them.
function diagnoseMock(id) {
  const a = appDetail(id)?.app ?? fail(404, 'not found')
  const link = (tab) => `#/apps/${id}${tab ? '/' + tab : ''}`
  const doms = a.services.flatMap((s) => s.domains ?? [])
  const total = a.services.reduce((n, s) => n + (s.count ?? 1), 0)
  const checks = id === 'analytics--production--plausible' ? [
    { id: 'state', title: 'State', status: 'ok', finding: 'running normally: not paused, asleep or in maintenance', link: link() },
    { id: 'instances', title: 'Instances', status: 'fail', finding: 'crash loop: plausible keeps restarting', items: ['service plausible: 0 of 1 running, 4 crashes in 15m (last 1m12s ago)'],
      why: 'an instance that exits again and again serves nothing and its restarts delay', action: 'read the last log lines (Logs tab) for the error it exits with; the Last deploy check explains a failed deploy', link: link('logs') },
    { id: 'deploy', title: 'Last deploy', status: 'fail', finding: 'the last deploy (version 3) failed at its rollout step: Failed due to unhealthy allocations; service plausible exited with code 1 (restarted 3 times)',
      why: 'the new version did not replace the old one; Nomad keeps (or rolled back to) the last good version where it can', action: 'set SECRET_KEY_BASE to at least 64 random bytes (Settings → Environment variables)', link: link('deploys'), docs: '/guide/concepts',
      items: ['Loading plausible..', 'Starting dependencies..', '** (RuntimeError) SECRET_KEY_BASE must be at least 64 bytes long'] },
    { id: 'health', title: 'Health checks', status: 'ok', finding: 'every running instance passes its health check', link: link('logs'), docs: '/guide/concepts' },
    { id: 'memory', title: 'Memory', status: 'warn', finding: 'service plausible uses 93% of its 512 MB (memory_mb)', items: ['service plausible uses 93% of its 512 MB (memory_mb)'],
      why: 'above 100% the instance is killed', action: "raise the service's memory before it runs out (the Metrics tab's right-sizing suggests a value)", link: link('metrics'), docs: '/guide/rightsizing',
      fix: { app: id, label: 'Raise the memory of plausible to 768 MB', action: 'patch', patch: { services: { plausible: { memory_mb: 768 } } } } },
    { id: 'cpu', title: 'CPU', status: 'unknown', finding: 'could not check in 8s: a source did not answer', link: link('metrics') },
    { id: 'edge', title: 'Domains at the edge', status: 'warn', finding: 'problems with DNS: stats.example.com',
      items: ['stats.example.com: stats.example.com resolves to 198.51.100.20, not to an edge node (203.0.113.10, 203.0.113.11) (expected behind a CDN or proxy); certificate ok (61 days left); route to service plausible (0 running)'],
      why: 'users reach the app only through a name that resolves to the edge, with a valid certificate and a route to a running instance',
      action: "create an A record for each domain pointing at the edge's public addresses (Edge page), or let flotila manage DNS records (project settings → Domains)", link: '#/edge', docs: '/guide/domains' },
    { id: 'traffic', title: 'Errors and latency', status: 'ok', finding: 'too few requests in the last 5 minutes to judge', link: link('traffic'), docs: '/guide/slo' },
    { id: 'addons', title: 'Linked add-ons', status: 'ok', finding: '2 linked databases running and healthy', items: ['events (postgres): running, 12 of 100 connections', 'clickhouse (clickhouse): running'], docs: '/guide/databases' },
    { id: 'env', title: 'Env references and secrets', status: 'ok', finding: 'no references to resolve', link: link('config'), docs: '/guide/env' },
    { id: 'alerts', title: 'Alerts', status: 'fail', finding: '1 alert firing', items: ['crash_loop firing since ' + new Date(Date.now() - 20 * 60e3).toISOString().slice(0, 16).replace('T', ' ') + ' UTC: service plausible crashed 4 times in 15m, last 1m12s ago; see its logs'],
      why: 'an alert rule saw this condition last long enough to notify', action: 'each alert\'s text says what it measured and its runbook what to do; the checks above usually show the cause', link: '#/notifications', docs: '/guide/notifications',
      links: [{ label: 'Runbook: crash_loop', url: 'https://flotila.dev/guide/runbooks#crash-loop' }] },
    { id: 'image', title: 'Image vulnerabilities', status: 'ok', finding: 'no critical or high vulnerabilities in the last scan', link: link('security'), docs: '/guide/scanning' },
    { id: 'changes', title: 'Freezes and approvals', status: 'ok', finding: 'no freeze in force and no change waiting for approval', docs: '/guide/approvals' },
    { id: 'logs', title: 'Error logs', status: 'warn', finding: '38 error lines in the last 15m', items: ['plausible: ** (RuntimeError) SECRET_KEY_BASE must be at least 64 bytes long', 'plausible: ** (RuntimeError) SECRET_KEY_BASE must be at least 64 bytes long'],
      why: 'error lines often name the cause the other checks only see the effect of', action: 'open the search for the whole lines and their context', link: '#/logs?project=analytics&environment=production&app=plausible&level=error', docs: '/guide/logs' },
  ] : [
    { id: 'state', title: 'State', status: a.paused ? 'warn' : 'ok', finding: a.paused ? 'paused: no instance runs and its domains show the maintenance page' : 'running normally: not paused, asleep or in maintenance', link: link() },
    { id: 'instances', title: 'Instances', status: 'ok', finding: `all ${total} ${total === 1 ? 'instance' : 'instances'} run`, items: a.services.map((s) => `service ${s.name}: ${s.count ?? 1} of ${s.count ?? 1} running`), link: link() },
    { id: 'deploy', title: 'Last deploy', status: 'ok', finding: 'the last deploy (version 6) succeeded 2 days ago', link: link('deploys'), docs: '/guide/concepts' },
    { id: 'health', title: 'Health checks', status: 'ok', finding: 'every running instance passes its health check', link: link('logs'), docs: '/guide/concepts' },
    { id: 'memory', title: 'Memory', status: 'ok', finding: 'no OOM kills in the last hour; the busiest instance uses 41% of its memory', link: link('metrics'), docs: '/guide/rightsizing' },
    { id: 'cpu', title: 'CPU', status: 'ok', finding: 'no throttling; the busiest instance uses 18% of its reserved CPU', link: link('metrics'), docs: '/guide/rightsizing' },
    ...(doms.length ? [
      { id: 'edge', title: 'Domains at the edge', status: 'ok', finding: `${doms.length} ${doms.length === 1 ? 'domain' : 'domains'}: DNS points at the edge, certificates are valid, routes have instances`, items: doms.map((d) => `${d}: DNS ok; certificate ok (61 days left); route ok`), link: '#/edge', docs: '/guide/domains' },
      { id: 'traffic', title: 'Errors and latency', status: 'ok', finding: 'errors and latency under the alert rules\' thresholds', link: link('traffic'), docs: '/guide/slo' },
    ] : []),
    ...(a.addons?.length ? [{ id: 'addons', title: 'Linked add-ons', status: 'ok', finding: `${a.addons.length} linked ${a.addons.length === 1 ? 'database' : 'databases'} running and healthy`, docs: '/guide/databases' }] : []),
    { id: 'env', title: 'Env references and secrets', status: 'ok', finding: 'every reference resolves (env groups, ${{…}} references, external secrets, config files)', link: link('config'), docs: '/guide/env' },
    { id: 'alerts', title: 'Alerts', status: 'ok', finding: 'no alert firing or pending', link: '#/notifications', docs: '/guide/notifications' },
    ...(a.image ? [{ id: 'image', title: 'Image vulnerabilities', status: 'ok', finding: 'no critical or high vulnerabilities in the last scan', link: link('security'), docs: '/guide/scanning' }] : []),
    { id: 'changes', title: 'Freezes and approvals', status: 'ok', finding: 'no freeze in force and no change waiting for approval', docs: '/guide/approvals' },
    { id: 'logs', title: 'Error logs', status: 'ok', finding: 'no error lines in the last 15m', docs: '/guide/logs' },
  ]
  const counts = { ok: 0, warn: 0, fail: 0, unknown: 0 }
  for (const c of checks) counts[c.status]++
  const status = counts.fail ? 'fail' : counts.warn || counts.unknown ? 'warn' : 'ok'
  return { app: id, project: a.project, environment: a.environment, name: a.name, checked: new Date().toISOString(), status, counts, checks }
}

// Deploy progress (GET /api/apps/{id}/progress): a deploy started in the
// mock (a build, a PATCH) runs through its steps in about 40 s; the web
// app of shop/production waits for its canary's promotion, plausible's
// deploy failed (as its explain says); the rest deployed two days ago.
const progressRuns = {}
function noteProgressMock(id, build) {
  const a = appDetail(id)?.app
  if (!a) return
  progressRuns[id] = { at: Date.now(), build: build ? buildsFor(id)[0]?.id : '', release: build && !!a.release?.length, verify: a.services.some((s) => s.verify),
    version: (progressRuns[id]?.version ?? (canaries[id]?.version ?? 6)) + 1 }
}
function progressMock(id) {
  const a = appDetail(id)?.app ?? fail(404, 'not found')
  const iso = (t) => new Date(t).toISOString()
  const services = (healthy) => a.services.map((s) => { const n = s.count ?? 1; return { name: s.name, desired: n, placed: n, healthy: Math.min(n, healthy(n)), unhealthy: 0 } })
  const run = progressRuns[id]
  if (run) {
    const t = (Date.now() - run.at) / 1000, steps = []
    let at = 0, active = false
    const step = (key, secs, live, extra = {}) => {
      const st = { key, status: 'pending', ...extra }
      if (!active && t >= at) {
        st.started = iso(run.at + at * 1000)
        if (t >= at + secs) Object.assign(st, { status: 'done', finished: iso(run.at + (at + secs) * 1000) })
        else Object.assign(st, { status: 'running' }, live((t - at) / secs))
      }
      if (st.status !== 'done') active = true
      steps.push(st)
      at += secs
    }
    const log = ['#1 [internal] load build definition from Dockerfile', '#5 [deps 2/4] RUN npm ci', 'added 812 packages in 21s', '#7 [build 3/4] RUN npm run build', '#9 exporting to image', '#9 pushing layers 3.1s done']
    if (run.build) step('build', 14, (f) => ({ detail: 'building main', logs: log.slice(0, 1 + Math.floor(f * log.length)) }), { build: run.build })
    if (run.release) step('release', 6, () => ({ detail: 'running ' + a.release.join(' ') }))
    step('rollout', 14, (f) => ({ services: services((n) => Math.floor(f * (n + 1))) }))
    const ro = steps.at(-1)
    ro.services ??= services((n) => (ro.status === 'done' ? n : 0))
    if (run.verify) step('verify', 10, () => ({ detail: 'checking the new instances' }))
    const done = !active
    return { status: done ? 'succeeded' : 'running', active: !done, key: 'm' + run.at, version: run.version, image: a.image, started: iso(run.at), ...(done ? { finished: iso(run.at + at * 1000) } : {}), steps }
  }
  if (id === 'analytics--production--plausible') {
    const t = Date.now() - 25 * 60e3
    return { status: 'failed', active: false, key: 'v3', version: 3, image: a.image, started: iso(t), finished: iso(t + 5 * 60e3), explain: explainMock(id, null),
      steps: [{ key: 'rollout', status: 'failed', detail: 'Failed due to unhealthy allocations', started: iso(t), finished: iso(t + 5 * 60e3),
        services: [{ name: 'plausible', desired: 1, placed: 1, healthy: 0, unhealthy: 1 }] }] }
  }
  const c = canaries[id]
  if (c) {
    const start = c.healthy.getTime() - 50e3, b = buildsFor(id).find((x) => x.deployed)
    return { status: 'waiting', active: true, key: 'v' + c.version, version: c.version, image: a.image, started: iso(start - 4 * 60e3),
      steps: [
        ...(b ? [{ key: 'build', status: 'done', build: b.id, detail: b.ref, started: iso(start - 4 * 60e3), finished: iso(start - 90e3) }] : []),
        ...(a.release?.length ? [{ key: 'release', status: 'done', started: iso(start - 80e3), finished: iso(start - 39e3) }] : []),
        { key: 'rollout', status: 'waiting', detail: 'new instances healthy: waiting for promotion', started: iso(start),
          services: a.services.filter((s) => s.deploy?.strategy === 'canary' || s.deploy?.strategy === 'blue_green').map((s) => ({ name: s.name, desired: 1, placed: 1, healthy: 1, unhealthy: 0, canary: true, weight: c.weight ?? s.deploy.weight ?? 10 })) },
        ...(a.services.some((s) => s.verify) ? [{ key: 'verify', status: 'pending' }] : []),
      ] }
  }
  const t = Date.now() - 52 * 3600e3
  return { status: 'succeeded', active: false, key: 'v6', version: 6, image: a.image, started: iso(t), finished: iso(t + 90e3),
    steps: [{ key: 'rollout', status: 'done', started: iso(t), finished: iso(t + 90e3), services: services((n) => n) }] }
}

function canaryMock(method, id, action, body) {
  const a = appDetail(id).app, c = canaries[id]
  const view = () => {
    const cur = canaries[id]
    if (!cur) return { active: false, ready: false, services: [], header: 'X-Flotila-Canary: 1', cookie: 'flotila_canary=1' }
    return { active: true, deployment: 'f1e2d3c4-mock', version: cur.version, status: 'Deployment is running but requires manual promotion', started: new Date(cur.healthy - 50e3).toISOString(), ready: true,
      header: 'X-Flotila-Canary: 1', cookie: 'flotila_canary=1',
      services: a.services.filter((s) => s.deploy?.strategy === 'canary' || s.deploy?.strategy === 'blue_green').map((s) => {
        const n = s.deploy.strategy === 'blue_green' ? s.count : 1, auto = s.deploy.auto_promote_seconds ?? 0
        return { service: s.name, strategy: s.deploy.strategy, weight: cur.weight, desired: n, placed: n, healthy: n, unhealthy: 0, promoted: false,
          healthy_since: cur.healthy.toISOString(), ...(auto ? { auto_promote_seconds: auto, auto_promote_at: new Date(+cur.healthy + auto * 1000).toISOString() } : {}) }
      }) }
  }
  if (method === 'GET') return view()
  if (!c) fail(409, 'no deployment waits for promotion')
  if (action === 'weight') {
    if (!(body.weight >= 0 && body.weight <= 100)) fail(422, 'weight: a percentage, 0-100')
    c.weight = body.weight
    return view()
  }
  delete canaries[id]
  return view()
}

// ---- cron: runs every 15 min / weekly; "Run now" adds a run that ends 6 s later ----
const cronRuns = {}
function cronMock(method, id, name) {
  const a = appDetail(id).app
  const every = { cleanup: 15 * 60e3, invoices: 7 * 864e5, reindex: 864e5 }
  if (method === 'POST') {
    const c = (a.cron ?? []).find((x) => x.name === name) ?? fail(404, 'no such cron entry')
    if (c.suspended) fail(409, 'this cron entry is suspended')
    const run = { id: `${id}--cron-${name}/periodic-${Math.floor(Date.now() / 1000)}`, started: new Date().toISOString(), status: 'running', alloc: hash(name + Date.now()) }
    ;(cronRuns[`${id}/${name}`] ??= []).unshift(run)
    setTimeout(() => Object.assign(run, { status: 'succeeded', finished: new Date().toISOString() }), 6000)
    return { eval_id: hash(run.id) }
  }
  return (a.cron ?? []).map((c) => {
    const step = every[c.name] ?? 36e5
    const base = Math.floor(Date.now() / step) * step
    const past = c.suspended ? [] : c.schedule ? cronPast(id, c.name, base, step, 5) : cronChained(id, a, c, 5)
    return { ...c, job: `${id}--cron-${c.name}`, next: c.suspended || !c.schedule ? undefined : new Date(base + step).toISOString(), runs: [...(cronRuns[`${id}/${c.name}`] ?? []), ...past].slice(0, 10) }
  })
}

// Runs of an entry without a schedule (cron chains): one after each
// upstream run that ended the way its after asks for.
function cronChained(id, a, c, n) {
  const every = { cleanup: 15 * 60e3, invoices: 7 * 864e5, reindex: 864e5 }
  const ok = { success: (r) => r.status === 'succeeded', failure: (r) => r.status !== 'succeeded', always: () => true }
  return (c.after ?? []).flatMap((af) => {
    const step = every[af.entry] ?? 36e5
    return cronPast(id, af.entry, Math.floor(Date.now() / step) * step, step, n).filter((r) => (ok[af.on] ?? ok.success)(r)).map((r, i) => {
      const t = Date.parse(r.finished) + 4e3
      return { id: `${id}--cron-${c.name}/dispatch-${t / 1000}-${hash(r.id).slice(0, 8)}`, started: new Date(t).toISOString(), finished: new Date(t + 12e3 + i * 1e3).toISOString(),
        status: 'succeeded', exit_code: 0, alloc: hash(c.name + t), after: { entry: af.entry, run: r.id }, log: `I, posting the ledger for ${r.id.split('/').pop()}\nI, done` }
    })
  }).sort((x, y) => Date.parse(y.started) - Date.parse(x.started)).slice(0, n)
}

// n past runs of an entry from base back by step: every 7th failed, every
// 11th slow (over the cleanup's max_duration of 1m).
function cronPast(id, name, base, step, n) {
  return Array.from({ length: n }, (_, i) => {
    const t = base - i * step
    const failed = i % 7 === 2, slow = name === 'cleanup' && i % 11 === 5
    const took = failed ? 3e3 : slow ? 94e3 : 41e3
    return { id: `${id}--cron-${name}/periodic-${t / 1000}`, started: new Date(t).toISOString(), finished: new Date(t + took).toISOString(),
      status: failed ? 'failed' : 'succeeded', exit_code: failed ? 1 : 0, alloc: hash(name + t), ...(failed ? { error: 'exit code 1' } : {}),
      log: failed ? `I, [${new Date(t).toISOString()}] Starting ${name}\nE, ActiveRecord::ConnectionTimeoutError: could not obtain a connection from the pool within 5.000 seconds\n  bin/rails:4:in '<main>'`
        : `I, [${new Date(t).toISOString()}] Starting ${name}\nI, processed ${(i * 37) % 900 + 12} records\nI, done in ${took / 1e3}s` }
  })
}

// An entry's history: 30 days, newest first (?limit, ?status).
function cronHistoryMock(id, name, url) {
  const a = appDetail(id).app
  const c = (a.cron ?? []).find((x) => x.name === name) ?? fail(404, 'no such cron entry')
  const step = { cleanup: 15 * 60e3, invoices: 7 * 864e5, reindex: 864e5 }[name] ?? 36e5
  const base = Math.floor(Date.now() / step) * step
  const n = c.suspended ? 4 : Math.min(150, Math.floor(30 * 864e5 / step))
  let runs = [...(cronRuns[`${id}/${name}`] ?? []), ...(c.schedule ? cronPast(id, name, c.suspended ? base - 20 * 864e5 : base, step, n) : cronChained(id, a, c, 30))]
  const fin = runs.filter((r) => r.finished)
  const secs = fin.map((r) => (Date.parse(r.finished) - Date.parse(r.started)) / 1e3)
  const max = c.max_duration ? parseInt(c.max_duration) * (c.max_duration.endsWith('m') ? 60 : c.max_duration.endsWith('h') ? 3600 : 1) : 0
  const stats = { runs: runs.length, succeeded: runs.filter((r) => r.status === 'succeeded').length, failed: runs.filter((r) => r.status === 'failed' || r.status === 'lost').length,
    avg_seconds: secs.length ? secs.reduce((x, y) => x + y, 0) / secs.length : undefined, max_seconds: secs.length ? Math.max(...secs) : undefined,
    slow: max ? secs.filter((x) => x > max).length : undefined }
  const status = url.searchParams.get('status')
  if (status) runs = runs.filter((r) => r.status === status)
  const limit = Number(url.searchParams.get('limit') ?? 50)
  if (!(limit >= 1 && limit <= 150)) fail(400, 'limit: 1-150')
  return { name, since: new Date(Date.now() - 40 * 864e5).toISOString(), max_duration: c.max_duration ?? '', grace: c.grace ?? '', stats, runs: runs.slice(0, limit) }
}

function allocs(id) {
  const s = apps.find((a) => a.id === id)
  if (s) return s.services.flatMap((v) => Array.from({ length: v.count }, (_, i) => ({
    id: hash(id + v.name + i), node: `node-${(i % 3) + 1}`, status: i < v.running ? 'running' : 'pending',
    version: 14, healthy: i < v.running, service: v.name,
    // Sidecar and init tasks (the api's migrate and otel).
    ...(id === 'shop--production--api' && v.port ? { tasks: i < v.running ? { migrate: 'dead', otel: 'running' } : { migrate: 'running', otel: 'pending' } } : {}),
  })))
  const d = dbs.find((x) => x.id === id)
  return [{ id: hash(id), node: d.node || 'node-1', status: d.running ? 'running' : 'pending', version: 3, healthy: !!d.running, service: d.kind }]
}

function hash(s) {
  let h = 2166136261
  for (const c of s) h = Math.imul(h ^ c.charCodeAt(0), 16777619)
  return (h >>> 0).toString(16).padStart(8, '0')
}

// Volume sizes: each app volume (ghost's content) and database data volume
// (and a replica's) with a made-up size, 30 daily points and growth.
const nodeOf = (id) => dbs.find((d) => d.id === id)?.node || ['node-1', 'node-2', 'node-3'][parseInt(hash(id).slice(0, 2), 16) % 3]
function volumeMock(owner, name, extra) {
  const h = parseInt(hash(name).slice(0, 6), 16)
  const base = (0.2 + (h % 900) / 30) * 2 ** 30, grow = ((h >> 4) % 40) * 2 ** 24
  const history = Array.from({ length: 30 }, (_, i) => ({ day: new Date(Date.now() - (29 - i) * 864e5).toISOString().slice(0, 10), bytes: Math.round(base + i * grow) }))
  const bytes = history.at(-1).bytes
  return { name, owner, node: nodeOf(owner), bytes, growth_per_day: Math.round(grow), measured: new Date(Date.now() - 23 * 60e3).toISOString(), history, ...extra }
}
function volumesOfMock(id) {
  const d = dbs.find((x) => x.id === id)
  if (d) return [volumeMock(id, `${id}-data`, { kind: 'addon' }), ...Array.from({ length: d.replicas ?? 0 }, (_, i) => volumeMock(id, `${id}-data-${i + 1}`, { kind: 'addon', member: i + 1 }))]
  const a = apps.find((x) => x.id === id)
  if (!a) return null
  return a.services.filter((v) => v.name === 'ghost').map((v) => volumeMock(id, `${id}.${v.name === 'web' ? '' : v.name + '.'}content-data`, { kind: 'app', service: v.name, volume: 'content', ...(volumesOn[id] === 'shared' ? { shared: true, node: undefined } : {}) }))
}
let volumesMeasuring = false
const volumesRun = () => new Date(Date.now() - 23 * 60e3).toISOString()
function volumesMock(method, p) {
  let m
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/volumes$/))) {
    const vols = volumesOfMock(decodeURIComponent(m[2])) ?? fail(404, 'not found')
    return { volumes: vols, last_run: volumesRun(), every_seconds: 3600 }
  }
  if (p === '/api/volumes/measure') {
    volumesMeasuring = true
    setTimeout(() => (volumesMeasuring = false), 5000)
    return { requested: true, running: false }
  }
  if (p === '/api/volumes') {
    const all = [...apps, ...dbs].flatMap((x) => volumesOfMock(x.id) ?? []).map(({ history, ...v }) => v).sort((a, b) => b.bytes - a.bytes)
    const nodes = ['node-1', 'node-2', 'node-3'].map((n, i) => {
      const mine = all.filter((v) => v.node === n)
      const vb = mine.reduce((t, v) => t + v.bytes, 0), g = mine.reduce((t, v) => t + v.growth_per_day, 0)
      const total = [800, 800, 480][i] * 2 ** 30, free = Math.max(2 ** 30, total - vb - [22, 30, 18][i] * 2 ** 30)
      return { id: `${hash(n)}-0000-4000-8000-${hash(n + 'x')}0000`, name: n, total_bytes: total, free_bytes: free, volumes: mine.length, volume_bytes: vb, growth_per_day: g,
        measured: volumesRun(), ...(g > 0 ? { days_to_full: free / g } : {}) }
    })
    return { volumes: all, nodes, every_seconds: 3600, running: false, requested: volumesMeasuring, last_run: volumesRun() }
  }
  return undefined
}

const builds = {}
function buildsFor(id) {
  id = apps.find((a) => a.id === id)?.from_app ?? id // a follower lists its source's builds
  return (builds[id] ??= [
    { id: '8', ref: '4e1f0c9a2b7d5e3f6a8c1b0d9e2f4a6c8b1d3e5f', image: '', status: 'skipped', deployed: false,
      reason: 'no changed file matches source.watch_paths (2 files changed)', files: ['docs/deploy.md', 'services/web/src/app.ts'] },
    { id: '7', ref: 'main', image: 'ghcr.io/acme/shop:1.14.2', status: 'succeeded', deployed: true, cache: 'registry', provenance: 'signed', secrets: { status: 'clean', findings: 0 } },
    { id: '6', ref: 'upload:9f2c41e07ab3', image: 'ghcr.io/acme/shop:1.14.1', status: 'failed', deployed: false },
    { id: '5', ref: 'v1.14.0', image: 'ghcr.io/acme/shop:1.14.0', status: 'succeeded', deployed: false, cache: 'fresh', provenance: 'unsigned', secrets: { status: 'findings', findings: 2 } },
    { id: '20261230-123732-00816a', ref: 'a51cb62e95c0b5d3c354bf35a29c3ebc01fe67ec', image: 'ghcr.io/acme/shop:1.13.9', status: 'succeeded', deployed: false, provenance: 'unsigned', by: 'alice', started: hAgo(300) },
  ])
}

// Secret scans of a git app's builds (GET /api/apps/{id}/secret-scans):
// build 5 found two credentials (and one on the ignore list), build 7 none.
const secretRules = [['private_key', 'Private key'], ['aws_access_key', 'AWS access key ID'], ['gcp_api_key', 'Google Cloud API key'], ['azure_storage_key', 'Azure storage account key'],
  ['azure_client_secret', 'Azure client secret'], ['github_token', 'GitHub token'], ['github_pat', 'GitHub fine-grained token'], ['gitlab_token', 'GitLab token'], ['slack_token', 'Slack token'],
  ['slack_webhook', 'Slack webhook URL'], ['stripe_key', 'Stripe live key'], ['jwt', 'JSON Web Token'], ['generic_secret', 'High-entropy value assigned to a secret-looking name']]
function secretScansMock(id, build) {
  const a = appDetail(id).app
  if (!a.source) fail(422, `app ${id} is not built by flotila`)
  const src = a.source.from_app ? appDetail(a.source.from_app).app.source : a.source
  const sum = (scope, scanned, total, ignored) => ({ mode: src.secret_scan?.mode || 'warn', scope, scanned, skipped: 1, excluded: 3, total, ignored })
  let scans = [
    { build: '7', ref: 'main', recorded: hAgo(26), status: 'clean', summary: sum('changed', 4, 0, 0), findings: [] },
    { build: '5', ref: 'v1.14.0', recorded: hAgo(120), status: 'findings', summary: sum('all', 412, 3, 0), findings: [
      { file: 'config/production.env', line: 12, rule: 'aws_access_key', hash: '3f2a9c1e0b7d4a55', prefix: 'AKIA' },
      { file: 'scripts/deploy.sh', line: 4, rule: 'github_token', hash: '9b0c7e21d4f8a613', prefix: 'ghp_' },
      { file: 'test/fixtures/jwt.txt', line: 1, rule: 'jwt', hash: 'c41d0e9f7a2b8836', prefix: 'eyJh', ignored: true },
    ] },
  ]
  if (build) {
    scans = scans.filter((s) => s.build === build)
    if (!scans.length) fail(404, `no secret scan of build ${build}`)
  }
  return { app: id, ...(a.source.from_app ? { from: a.source.from_app } : {}), mode: src.secret_scan?.mode || 'warn', ignore: src.secret_scan?.ignore ?? ['test/fixtures/'],
    rules: secretRules.map(([name, title]) => ({ name, title })), scans: structuredClone(scans) }
}

// A build's SLSA provenance (GET /api/apps/{id}/builds/{build}/provenance).
function provenanceMock(id, build) {
  const b = buildsFor(id).find((x) => x.id === build)
  if (!b) throw Object.assign(new Error('build not found'), { status: 404 })
  if (!b.provenance) return { app: id, build, image: b.image, attested: false, signed: false, verified: false }
  const signed = b.provenance === 'signed'
  const digest = 'sha256:9c3f1a07e5b2d4c6a8f0e1d3b5c7a9e2f4b6d8c0a1e3f5b7d9c2e4a6b8d0f1c3'
  const commit = '4e1f0c9a2b7d5e3f6a8c1b0d9e2f4a6c8b1d3e5f'
  const started = new Date(Date.now() - 2 * 3600e3)
  const summary = { subject: b.image.replace(/:[^/:]+$/, ''), digest, builder_id: 'https://flotila.dev/builder', build_type: 'https://flotila.dev/provenance/build/v1', build,
    repository: 'https://github.com/acme/shop', ref: b.ref, commit, builder: 'dockerfile', dockerfile: 'Dockerfile', input_name: 'Dockerfile',
    input_digest: 'sha256:0b7e5c3a1f9d8e6c4a2b0f1e3d5c7a9b8e6d4c2a0f1b3d5e7c9a8b6d4e2f0a1c', build_args: ['NODE_ENV', 'VERSION'], build_secrets: ['NPM_TOKEN'],
    flotila_version: '0.45.0', started: started.toISOString(), finished: new Date(started.getTime() + 94e3).toISOString() }
  const statement = { _type: 'https://in-toto.io/Statement/v1', subject: [{ name: summary.subject, digest: { sha256: digest.slice(7) } }], predicateType: 'https://slsa.dev/provenance/v1',
    predicate: { buildDefinition: { buildType: summary.build_type, externalParameters: { source: { repository: summary.repository, ref: b.ref }, builder: 'dockerfile', dockerfile: 'Dockerfile', buildArgs: summary.build_args, buildSecrets: summary.build_secrets },
      resolvedDependencies: [{ uri: 'git+' + summary.repository + '@' + b.ref, digest: { gitCommit: commit } }, { name: 'Dockerfile', digest: { sha256: summary.input_digest.slice(7) } }] },
    runDetails: { builder: { id: summary.builder_id, version: { flotila: '0.45.0', buildkit: 'v0.18.2' } }, metadata: { invocationId: build, startedOn: summary.started, finishedOn: summary.finished } } } }
  return { app: id, build, image: b.image, digest, attested: true, signed, verified: signed, ...(signed ? { key: 'flotila' } : {}), summary, statement }
}

// Build images (GET /api/apps/{id}/images): 26 builds of a git app, the
// newest 20 kept, two older ones in use (rollback window, a preview).
const buildImages = {}
function imagesFor(id) {
  return (buildImages[id] ??= Array.from({ length: 26 }, (_, i) => {
    const t = new Date(Date.now() - (i * 26 + 3) * 3600e3)
    const tag = t.toISOString().slice(0, 19).replace(/[-:]/g, '').replace('T', '-') + '-' + (0xa1b2c3 + i * 7919).toString(16).slice(-6)
    const use = i === 0 ? ['the image of app ' + id, 'deploy #41 (rollback)', 'running'] : i === 22 ? ['deploy #29 (rollback)'] : i === 24 ? ['the image of app ' + id.replace(/--[^-]+--/, '--pr-412--')] : []
    return { tag, digest: 'sha256:' + (i * 2654435761 >>> 0).toString(16).padStart(8, '0') + 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b8', size: 148e6 + ((i * 7349) % 9000) * 1e4,
      created: t.toISOString(), kept: use.length ? 'in use' : i < 20 ? 'newest' : '', in_use: use.length ? use : undefined,
      ...(i < 6 && id.endsWith('--api') ? { platforms: ['linux/amd64', 'linux/arm64'] } : {}) }
  }))
}
let retention = { keep_images: 0, off: false }
const retentionRun = { last: new Date(Date.now() - 22 * 60e3).toISOString(), apps: 9, deleted: 4, freed: 612e6, total_deleted: 187, registry: 'registry.example.com' }
function imagesMock(method, id, tag, body) {
  const a = appDetail(id).app
  const keep = a.source?.keep_images || retention.keep_images || 20
  const list = imagesFor(id)
  if (method === 'DELETE') {
    const img = list.find((x) => x.tag === tag) ?? fail(404, `no image registry.example.com/${id}:${tag}`)
    if (img.in_use) fail(409, 'in use: ' + img.in_use.join(', '))
    buildImages[id] = list.filter((x) => x !== img)
    return { deleted: tag, digest: img.digest, size: img.size }
  }
  list.forEach((x, i) => { if (!x.in_use) x.kept = i < keep ? 'newest' : '' })
  return { registry: 'registry.example.com', repository: 'registry.example.com/' + id, keep, retention: !retention.off, images: structuredClone(list),
    cache: { tag: 'buildcache', digest: 'sha256:9c1f00d2be7a4410c3d6ae1c0d6b5e98f1a3b0e4c2d1f9e8a7b6c5d4e3f2a1b0', size: 391e6, kept: 'build cache' } }
}
// Base images of a git app's newest build (GET /api/apps/{id}/base-images):
// a two-stage Dockerfile whose runtime image has a newer digest.
function baseImagesMock(method, id) {
  const a = appDetail(id).app
  if (!a.source) fail(422, 'app has no git source')
  const now = Date.now()
  const d = (c) => 'sha256:' + c.repeat(64)
  const checked = new Date(now - (method === 'POST' ? 0 : 2 * 3600e3)).toISOString()
  const bases = [
    { image: 'node:22-alpine', stages: ['build'], digest: d('4'), latest: d('4'), checked, update: false },
    { image: 'gcr.io/distroless/nodejs22-debian12:latest', stages: ['run'], digest: d('7'), latest: d('9'), checked, update: true },
    { image: 'busybox@sha256:' + 'b'.repeat(64), stages: ['copy'], pinned: true, digest: d('b'), update: false },
  ]
  const policy = a.source.from_app ? 'notify' : a.source.base_updates || 'off'
  return { app: id, policy, ...(a.source.from_app ? { from: a.source.from_app } : {}), recorded: true, build: '7', builder: 'dockerfile',
    recorded_at: new Date(now - 26 * 3600e3).toISOString(), bases, updates: 1,
    notes: ['FROM $RUNTIME: $RUNTIME has a variable without a value; not checked'],
    notified_at: new Date(now - 5 * 3600e3).toISOString(), detail: 'newer base image: gcr.io/distroless/nodejs22-debian12:latest (777777777777 → 999999999999)',
    ...(policy === 'off' ? {} : { next_check: new Date(new Date(checked).getTime() + 6 * 3600e3).toISOString() }) }
}
// Git over SSH (#832): GET/POST /api/apps/{id}/deploy-key and its branches.
const deployKeys = {}
function deployKeyMock(method, id, rest, body) {
  const a = appDetail(id).app
  const repo = a.source?.repo ?? ''
  const ssh = /^ssh:\/\//.test(repo) || /^[^@/:]+@[^/:]+:/.test(repo)
  if (!ssh) { if (method === 'POST' || rest) fail(409, "the app's repository is not an SSH address (git@host:org/repo.git)"); return { app: id, repo, ssh: false } }
  const host = repo.startsWith('ssh://') ? repo.slice(6).split('/')[0].replace(/^[^@]*@/, '') : repo.split('@')[1].split(':')[0]
  const k = deployKeys[id] ??= { n: 1, created: new Date(Date.now() - 12 * 864e5).toISOString(), pinned: 'first_fetch', pinFp: 'SHA256:zzaNNjHPwjDIq5KEh0ME3cwV8MeY3kVtnaP1oMqvOxo' }
  const pub = (n) => `ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI${'Mk7pQ2xVb9TfW3eRuY1oLs4aD8hGj6nCz0'.slice(n % 7)}${'q'.repeat(n % 7)}5yHf flotila-${id}`
  if (rest === '/branches') return ['develop', 'feature/checkout', 'main', 'release/2.4']
  if (method === 'POST') {
    if (body?.action === 'pin') { if (k.pinned === 'given') fail(409, 'the host keys come from source.known_hosts: change them there'); k.pinned = 'first_fetch' }
    else if (!body?.action || body.action === 'rotate') { k.n++; k.created = new Date().toISOString() }
    else fail(422, 'action: "rotate" or "pin"')
  }
  return { app: id, repo, ssh: true, user: 'git', host, public_key: pub(k.n), fingerprint: `SHA256:${k.n}Xq4N3vYbY0m4p7TQnVdC1yJ2s8uP5rW6kE9hG0aLfZs`.slice(0, 50), created: k.created,
    pinned: k.pinned, host_keys: [{ hosts: [host], type: 'ssh-ed25519', fingerprint: k.pinFp }] }
}
function retentionMock(method, p, body) {
  if (p.endsWith('/run')) return { ...retentionRun, last: new Date().toISOString(), deleted: 0, freed: 0 }
  if (method === 'PUT') {
    if (body.keep_images < 0 || body.keep_images > 1000) fail(422, 'keep_images: 1 to 1000 (0: the default, 20)')
    retention = { keep_images: body.keep_images || 0, off: !!body.off }
  }
  return { ...retention, default_keep_images: 20, registry: 'registry.example.com', last_run: retentionRun }
}

// Platform jobs re-rendered after the upgrade to the mock's version.
let rerenderRun = { version: 'dev', last: new Date(Date.now() - 3 * 3600e3).toISOString(), jobs: 14, current: 9,
  updated: ['flotila-backup-shop--production--db', 'flotila-backup-shop--production--cache', 'flotila-drill-shop--production--db', 'flotila-backup-shop--staging--db', 'flotila-wal-shop--production--db'],
  skipped: [], failed: [] }
function rerenderMock(method) {
  if (method === 'POST') rerenderRun = { ...rerenderRun, last: new Date().toISOString(), by: 'admin', current: rerenderRun.jobs, updated: [], skipped: [], failed: [] }
  const r = rerenderRun
  return { version: 'dev', done: !r.skipped.length && !r.failed.length, last_run: structuredClone(r) }
}

// Backup repositories: checks and key rotation. The primary's checks pass
// and its key was rotated weeks ago; the copy's newest check failed. A
// rotation started here moves one step on each read.
const checkRuns = (fail) => Array.from({ length: 6 }, (_, i) => ({ job: `flotila-repocheck-x/periodic-${1766300000 - i * 604800}`, status: fail && i === 0 ? 'failed' : 'succeeded', read_data_percent: 5,
  ...(fail && i === 0 ? { error: 'load indexes\ncheck all packs\nread 5% of the data\npack 3f9a1c0e: not referenced in any index\nFatal: repository contains errors' } : {}),
  started: hAgo(i * 168 + 30), finished: hAgo(i * 168 + 29.6) }))
// The primary backup repository (GET/PUT /api/backups/repository). ?nobackups (and
// ?fresh): none set up, so the admin banner, the database form's warning and the setup flow show.
// A repository address with "empty" has no restic repository: the test fails unless
// init is on; one with "fail" cannot be reached.
let backupCopy = { configured: true, repository: 's3:https://s3.eu-central-003.backblazeb2.com/acme-flotila-copy', access_key_id: '0034f1c8a2be5d0000000003', addons: ['shop--production--main'] }
const noBackupsDemo = ['nobackups', 'fresh'].some((k) => new URLSearchParams(location.search).has(k))
let backupRepo = noBackupsDemo ? { configured: false } : {
  configured: true, repository: 's3:https://s3.eu-central-1.amazonaws.com/acme-flotila-backups', access_key_id: 'AKIA4EXAMPLE7Q2D', region: 'eu-central-1', password_set: true, secret_access_key_set: true,
  test: { req: 'r1', status: 'ok', by: 'peter', started: new Date(Date.now() - 3 * 864e5 - 9e3).toISOString(), finished: new Date(Date.now() - 3 * 864e5).toISOString() },
}
function backupRepoView() {
  const t = backupRepo.test
  if (t?.status === 'running' && Date.now() - new Date(t.started) > 4000) {
    const r = backupRepo.repository
    Object.assign(t, { finished: new Date().toISOString(), ...(/fail/.test(r) ? { status: 'failed', error: 'Fatal: unable to open config file: Stat: Get "https://' + r.replace(/^\w+:(https?:\/\/)?/, '') + '/config": dial tcp: lookup failed: no such host' }
      : /empty/.test(r) && !t.init ? { status: 'failed', error: 'Fatal: repository does not exist: unable to open config file\nflotila: there is no restic repository at this address: test again with init to create one' }
      : { status: /empty/.test(r) || t.init && backupRepo.fresh ? 'initialized' : 'ok' }) })
    backupRepo.fresh = false
  }
  const { fresh, ...v } = backupRepo
  return structuredClone({ ...v, snapshots: v.configured && !noBackupsDemo, snapshots_encrypted: v.configured && !noBackupsDemo, backups: dbs.filter((d) => d.backup).length + (apps.length ? 1 : 0) })
}
// Shared storage. ?fresh or ?nostorage: not set up. A new server is waiting,
// starting and running within some seconds.
let shared = ['fresh', 'nostorage'].some((k) => new URLSearchParams(location.search).has(k)) ? null : {
  endpoint: 'https://s3.example.com', region: 'eu-central-1', bucket: 'acme-volumes', last: 2,
  backup: { endpoint: 'https://s3.another.example', region: 'us-east-1', bucket: 'acme-metadata', path: 'flotila-shared-storage', files: true }, copied: Date.now() - 24 * 6e4, backed: Date.now() - 5 * 36e5,
  hosts: [{ name: 'storage-1', address: '10.0.0.31', since: 0 }, { name: 'storage-2', address: '10.0.0.32', since: 0 }],
  volumes: [{ name: 'v3f1c0a9d2b7e4568', label: 'blog--production--ghost.ghost.content-data', app: 'blog--production--ghost', service: 'ghost', volume: 'content', state: 'held', node: 'n1', node_name: 'node-1', holders: [{ node: 'n1', node_name: 'node-1', state: 'held' }], bytes: 1.4e9, limit_bytes: 20 * 2 ** 30 },
    { name: 'v5c2ab7718e90d4f3', label: 'shop--production--web.media-data', app: 'shop--production--web', service: 'web', volume: 'media', state: 'held', node: 'n1', node_name: 'node-1', holders: [{ node: 'n1', node_name: 'node-1', state: 'held' }, { node: 'n2', node_name: 'node-2', state: 'held' }], bytes: 6.2e9 },
    { name: 'v90bb51e2c7a4d813', app: 'shop--staging--old-cms', service: 'web', volume: 'uploads', state: 'idle', bytes: 3.1e8, unused: true }],
}
function sharedRepo() {
  const [, endpoint, bucket] = (backupRepo.repository ?? '').match(/^s3:(https:\/\/[^/]+)\/([^/]+)/) ?? []
  return bucket ? { endpoint, bucket } : { reason: 'the cluster has no backup repository yet (System page)' }
}
// What a cloud account has for a machine flotila makes (storagecloud.go).
function cloudOffer(name, minGB) {
  const a = clouds.find((c) => c.name === name) ?? fail(404, 'no such cloud account')
  if (a.provider === 'digitalocean') return { provider: 'digitalocean', network: 'cluster-fra1', location: 'fra1', locations: [{ name: 'fra1', title: 'Frankfurt 1', nodes: 3 }], ssh_keys: doOptions.ssh_keys.map((k) => k.name),
    types: doOptions.sizes.filter((t) => t.vcpus >= 2 && t.memory >= minGB && t.regions.includes('fra1')).map((t) => ({ name: t.slug, cores: t.vcpus, memory_gb: t.memory, disk_gb: t.disk, prices: { fra1: t.price_monthly }, currency: 'USD' })) }
  return { provider: 'hetzner', network: 'cluster', location: 'nbg1', ssh_keys: cloudOptions.ssh_keys.map((k) => k.name),
    locations: [{ name: 'nbg1', title: 'Nuremberg', nodes: 3 }, { name: 'fsn1', title: 'Falkenstein' }, { name: 'hel1', title: 'Helsinki' }],
    types: cloudOptions.server_types.filter((t) => t.memory >= minGB).map((t) => ({ name: t.name, cores: t.cores, memory_gb: t.memory, disk_gb: t.disk, prices: t.monthly_prices, currency: 'EUR' })).sort((x, y) => x.prices.nbg1 - y.prices.nbg1) }
}
function sharedStorageMock(method, p, body, query) {
  if (me.role !== 'admin') fail(403, 'forbidden')
  const part = p.split('?')[0].split('/').slice(3), force = p.includes('force=true')
  if (method === 'PUT') {
    shared = { last: 0, hosts: [], volumes: [], ...shared, replace: body.replace ?? shared?.replace, endpoint: body.endpoint, region: body.region, bucket: body.bucket, backup: body.backup?.repository ? { repository: true, region: 'eu-central-1', path: 'flotila-shared-storage', ...sharedRepo(), files: body.backup.files !== false } : body.backup ? { region: 'us-east-1', path: 'flotila-shared-storage', endpoint: body.backup.endpoint, bucket: body.backup.bucket, files: body.backup.files } : undefined }
    return sharedStorageMock('GET', '/api/shared-storage')
  }
  if (!shared) { if (method === 'GET') return { configured: false, repository: sharedRepo() }; fail(404, 'shared storage is not set up') }
  const age = (h) => Date.now() - h.since, up = shared.hosts.filter((h) => age(h) > 12000)
  if (part[0] === 'clouds') {
    return cloudOffer(part[1], 4)
  }
  if (part[2] === 'primary') {
    const h = up.find((h) => h.name === part[1]) ?? fail(409, `${part[1]} is not a standby that has every change`)
    shared.hosts = [h, ...shared.hosts.filter((x) => x !== h)]; return null
  }
  if (part[0] === 'servers' && method === 'POST' && body.cloud) {
    const h = { name: `storage-${++shared.last}`, address: `10.0.0.${40 + shared.last}`, since: Date.now(),
      machine: { cloud: body.cloud, provider: clouds.find((c) => c.name === body.cloud)?.provider, id: '58212399', name: `flotila-storage-${shared.last}-1f62`, type: body.type, location: body.location } }
    shared.hosts.push(h)
    return { name: h.name, address: h.address, machine: h.machine }
  }
  if (part[0] === 'servers' && method === 'POST') {
    if (!/^(10|192\.168|172\.(1[6-9]|2\d|3[01]))(\.\d{1,3}){2,3}$/.test(body.address)) fail(422, "address: the server's IPv4 address in the cluster's private network")
    let h = shared.hosts.find((x) => x.address === body.address)
    if (!h) shared.hosts.push(h = { name: `storage-${++shared.last}`, address: body.address, since: Date.now() })
    return { name: h.name, address: h.address, expires: new Date(Date.now() + 864e5).toISOString(),
      command: `curl -fsSL 'https://flotila.dev/storage-server.sh' | sudo sh -s -- \\\n  --join 10.0.0.11 --join-token 'eyJhbGciOiJFUzI1NiJ9.example.example' \\\n  --pin 'sha256//example=' --name ${h.name}` }
  }
  if (part[0] === 'servers' && method === 'DELETE') {
    if (!force && up.length < 2 && up.some((h) => h.name === part[1])) fail(409, `no other database server is known to have all the data: removing ${part[1]} would stop shared storage (?force=true removes it anyway)`)
    shared.hosts = shared.hosts.filter((h) => h.name !== part[1]); return null
  }
  if (part[0] === 'update') {
    if (shared.update?.status === 'running') fail(409, 'the database servers are being updated already')
    const order = [...shared.hosts].reverse(), u = (shared.update = { id: 'u1', by: me.name, at: new Date().toISOString(), status: 'running', now: order[0].name, done: [] })
    const step = () => {
      const h = order.shift(); h.updated = true; u.done.push(h.name); u.now = order[0]?.name
      if (order.length) { shared.hosts = [h, ...shared.hosts.filter((x) => x !== h)]; setTimeout(step, 6000) } else Object.assign(u, { status: 'succeeded', finished: new Date().toISOString() })
    }
    setTimeout(step, 6000); return null
  }
  if (part[0] === 'backup') { setTimeout(() => shared && (shared.backed = Date.now()), 3000); return null }
  if (part[0] === 'restore') {
    if (body.time && new Date(body.time) > new Date()) fail(422, 'time: a moment in the past, like 2026-01-02T15:04:05Z')
    const r = (shared.meta = { from: '1f62a07c', to: body.time || undefined, status: 'running', by: me.name, started: new Date().toISOString() })
    setTimeout(() => Object.assign(r, { status: 'succeeded', finished: new Date().toISOString() }), 8000)
    return null
  }
  if (part[0] === 'copy') {
    if (part[1]) { const r = (shared.restore = { id: 'r1', status: 'running', by: me.name, started: new Date().toISOString() }); setTimeout(() => Object.assign(r, { status: 'succeeded', finished: new Date().toISOString(), files: 418, bytes: 1.71e9 }), 6000) }
    else { shared.copying = true; setTimeout(() => shared && Object.assign(shared, { copying: false, copied: Date.now() }), 6000) }
    return null
  }
  if (part[0] === 'volumes' && method === 'POST') {
    const v = shared.volumes.find((v) => v.name === part[1]), node = query.get('node')
    if (v.holders.length > 1) v.holders = v.holders.filter((h) => h.node !== node)
    else Object.assign(v, { state: 'fencing', holders: v.holders.map((h) => ({ ...h, state: 'fencing' })) })
    return null
  }
  if (method === 'DELETE' && part[0] === 'volumes') { shared.volumes = shared.volumes.map((v) => (v.name === part[1] ? { ...v, state: 'deleting', unused: undefined } : v)); return null }
  if (method === 'DELETE') { if (shared.volumes.length) fail(409, `there are shared volumes (${shared.volumes.length}): delete them first`); shared = null; return null }
  if (!shared.backed && up.length && shared.backup) shared.backed = Date.now()
  const last = shared.backed && shared.backup ? new Date(shared.backed).toISOString() : undefined
  const installed = shared.hosts.map((h) => ({ name: h.name, address: h.address, machine: h.machine, ...(age(h) < 6000 ? { state: h.machine ? 'installing' : 'waiting' }
    : { state: age(h) < 12000 ? 'starting' : 'running', role: h === up[0] ? 'primary' : 'replica', postgres: '17.12', patroni: '5.0.0', updates: h.updated ? 0 : 14, updates_security: h.updated ? 0 : 3, reboot: !h.updated && h.name === 'storage-1', seen: new Date().toISOString(), last_backup: last, disk_free: 61e9, disk_size: 80e9, load: { cpu_percent: h === up[0] ? 9 : 5, memory_free: 2.9e9, memory_size: 4.1e9 } }) }))
  const problems = []
  if (!up.length) problems.push(shared.hosts.length ? 'the metadata database: no primary database server; mounted volumes cannot write until it is back' : 'no database server yet: add two')
  for (const h of installed) if (h.state === 'waiting') problems.push(`database server ${h.name} (${h.address}) is not installed yet: run its command there`)
    else if (h.state === 'installing') problems.push(`database server ${h.name} is being installed`)
  if (shared.hosts.length === 1) problems.push('one database server: losing it stops every shared volume; add a second')
  if (shared.meta?.status === 'running') problems.push('the metadata is being restored from its backup; apps with shared volumes start again when it is done')
  if (!shared.backup) problems.push('the metadata is not backed up: losing the database servers loses every shared volume')
  if (up.length && shared.backup?.files) shared.copied ??= Date.now()
  const done = shared.copied && { id: 'c1', status: 'succeeded', started: new Date(shared.copied - 4e4).toISOString(), finished: new Date(shared.copied).toISOString(), files: shared.volumes.length ? 418 : 0, bytes: shared.volumes.length ? 1.71e9 : 0 }
  const copy = shared.backup?.files ? { bucket: `${shared.backup.bucket}/${shared.backup.path}-files/1f62a07c`, keep_days: 35, running: !!shared.copying, last_run: done, last_ok: done, restore: shared.restore } : undefined
  return structuredClone({ configured: true, managed: true, copy, repository: sharedRepo(), endpoint: shared.endpoint, region: shared.region, bucket: shared.bucket, backup: shared.backup, restore: shared.meta, update: shared.update, replace: shared.replace, volumes: shared.volumes, installed, problems,
    status: !up.length ? 'fail' : problems.length ? 'warn' : 'ok', primary: up[0]?.address,
    members: up.map((h, i) => ({ name: h.name, host: h.address, role: i ? 'sync_standby' : 'leader', state: i ? 'streaming' : 'running', lag: 0 })),
    database_ms: up.length ? 2.4 : undefined, s3_ms: 21,
    nodes: shared.hosts.length ? ['node-1', 'node-2', 'node-3'].map((n, i) => ({ id: 'n' + (i + 1), name: n, status: 'ready', sign_in: true, ready: !!up.length, agent: up.length ? 'running' : 'installing' })) : [] })
}
function backupRepoMock(method, p, body) {
  if (me.role !== 'admin') fail(403, 'forbidden')
  const startTest = (init) => { backupRepo.test = { req: Math.random().toString(16).slice(2, 10), status: 'running', init, by: me.name, started: new Date().toISOString() } }
  if (p === '/api/backups/repository/test' && method === 'POST') {
    if (!backupRepo.configured) fail(409, 'no backup repository is configured (PUT /api/backups/repository)')
    startTest(!!body?.init)
    return { test: structuredClone(backupRepo.test) }
  }
  if (p !== '/api/backups/repository') fail(404, 'not found')
  if (method === 'PUT') {
    const repo = (body.repository ?? '').trim()
    if (!repo) {
      if (backupRepo.configured && backupRepoView().backups) fail(409, `${backupRepoView().backups} database(s) and app(s) back up to it; turn their backups off first, or set another repository`)
      backupRepo = { configured: false }; sysState.backup_repository = false
      return backupRepoView()
    }
    if (!/^(s3|rest):\S{3,}$/.test(repo)) fail(422, 'repository: s3:https://host/bucket/path (S3, Backblaze B2, Cloudflare R2, MinIO) or rest:https://host/path (restic\'s REST server)')
    if (/^s3:(https?:)?(\/\/)?[^/]*\/*$/.test(repo)) fail(422, 'repository: the bucket\'s name is missing: add it after the address, s3:https://host/bucket or s3:https://host/bucket/path')
    const pw = body.generate_password ? Array.from({ length: 80 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('') : ''
    if (!pw && !body.password && !backupRepo.password_set) fail(422, 'password: the repository\'s encryption password (or generate_password)')
    const warnings = backupRepo.configured && repo !== backupRepo.repository ? [`the repository changed: backups made so far stay in ${backupRepo.repository}, and restores read the new one`] : undefined
    const ak = (body.access_key_id ?? '').trim()
    backupRepo = { ...backupRepo, configured: true, fresh: repo !== backupRepo.repository, repository: repo, access_key_id: ak || undefined, region: (body.region ?? '').trim() || undefined,
      password_set: true, secret_access_key_set: !!ak && (!!body.secret_access_key || !!backupRepo.secret_access_key_set) }
    sysState.backup_repository = true
    if (body.test !== false) startTest(!!body.init)
    return { ...backupRepoView(), ...(pw ? { password: pw } : {}), ...(warnings ? { warnings } : {}) }
  }
  return backupRepoView()
}
let backupRepos = null
const backupReposInit = () => ({
  primary: { id: 'primary', configured: true, repository: 's3:https://s3.eu-central-1.amazonaws.com/acme-flotila-backups',
    check: { enabled: true, schedule: '0 4 * * 0', read_data_percent: 5, job: 'flotila-repocheck-primary', registered: true, running: false, next: new Date(Date.now() + 2.5 * 864e5).toISOString(), runs: checkRuns(false) },
    rotation: { id: 'r0', status: 'done', by: 'admin', started: hAgo(960), updated: hAgo(959.9), switched: hAgo(959.95), finished: hAgo(959.9), old_key: '8c1f2a90', new_key: 'd41b7e3c' } },
  copy: { id: 'copy', configured: true, repository: 's3:https://s3.eu-central-003.backblazeb2.com/acme-flotila-copy',
    check: { enabled: true, schedule: '0 5 * * 0', read_data_percent: 10, job: 'flotila-repocheck-copy', registered: true, running: false, next: new Date(Date.now() + 2.6 * 864e5).toISOString(), runs: checkRuns(true) } },
})
const rotationSteps = ['adding', 'storing', 'draining', 'removing', 'done']
function backupReposMock(method, p, body) {
  let m
  backupRepos ??= backupReposInit()
  if (p === '/api/backups/repositories') {
    for (const r of Object.values(backupRepos)) {
      const k = r.rotation
      if (k && rotationSteps.indexOf(k.status) >= 0 && k.status !== 'done') {
        const next = rotationSteps[rotationSteps.indexOf(k.status) + 1]
        r.rotation = { ...k, status: next, updated: new Date().toISOString(), ...(next === 'draining' ? { switched: new Date().toISOString(), waiting: ['flotila-backup-shop--production--db/periodic-1766390400'] } : { waiting: undefined }),
          ...(next === 'storing' ? { old_key: '' + 'd41b7e3c', new_key: '5e0c93ab' } : {}), ...(next === 'done' ? { finished: new Date().toISOString() } : {}) }
      }
      if (r.check.running && Math.random() < 0.5) {
        r.check = { ...r.check, running: false, runs: [{ job: `flotila-repocheck-${r.id}/periodic-${Math.floor(Date.now() / 1000)}`, status: 'succeeded', read_data_percent: r.check.read_data_percent, started: hAgo(0.05), finished: new Date().toISOString() }, ...r.check.runs].slice(0, 20) }
      }
    }
    return structuredClone(Object.values(backupRepos))
  }
  if (!(m = p.match(/^\/api\/backups\/repositories\/([^/]+)\/(check|rotate-key)$/))) return undefined
  const r = backupRepos[m[1]] ?? fail(404, `no repository "${m[1]}" (primary, copy)`)
  if (m[2] === 'check' && method === 'PUT') {
    if (body.schedule !== undefined && body.schedule && body.schedule.trim().split(/\s+/).length !== 5 && !body.schedule.startsWith('@')) fail(422, 'schedule: expected 5 fields')
    if (body.schedule && /^\*\/?\d* \*/.test(body.schedule)) fail(422, 'schedule: at most once an hour (a check reads the repository\'s data)')
    if (body.read_data_percent !== undefined && (body.read_data_percent < 0 || body.read_data_percent > 100)) fail(422, 'read_data_percent: 0 (the structure only) to 100 (every pack file)')
    r.check = { ...r.check, ...(body.enabled !== undefined ? { enabled: body.enabled, registered: body.enabled } : {}), ...(body.schedule !== undefined ? { schedule: body.schedule || '0 4 * * 0' } : {}), ...(body.read_data_percent !== undefined ? { read_data_percent: body.read_data_percent } : {}) }
    return structuredClone(r)
  }
  if (m[2] === 'check') {
    if (!r.check.enabled) fail(409, 'checks of this repository are off: turn them on first')
    r.check = { ...r.check, running: true }
    return { eval_id: 'e-' + Math.floor(Math.random() * 1e6) }
  }
  if (r.rotation && !['done', 'failed'].includes(r.rotation.status)) fail(409, `a key rotation of this repository is in progress (${r.rotation.status})`)
  if (body?.password && body.password.length < 16) fail(422, 'password: 16 to 256 characters on one line (empty: a generated one)')
  const now = new Date().toISOString()
  r.rotation = { id: 'r' + Date.now(), status: 'adding', by: 'admin', started: now, updated: now }
  return { rotation: structuredClone(r.rotation), password: body?.password || Array.from({ length: 40 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('') }
}

// Deploy explanations: plausible crashes on a missing secret; the other
// apps are fine. A version (Deploys tab) explains plausible's deploy 3
// (and 2: a failing command health check).
function explainMock(id, version) {
  appDetail(id) ?? fail(404, 'not found')
  if (id === 'analytics--production--plausible' && version === '2') return { version: 2, status: 'failed', kind: 'health_check', check: 'command', service: 'plausible',
    reason: 'service plausible runs, but its health check (command /bin/sh -c test -f /tmp/ready in task app, timeout 3s) did not pass',
    hint: "the service's health command must exit 0 in the container within the check's timeout (it runs without a shell unless it starts one). A slow start needs a longer start_timeout",
    logs: ['Loading plausible..', 'Waiting for ClickHouse at plausible-events:8123'] }
  if (id !== 'analytics--production--plausible' || (version !== null && version !== '3')) return { version: +(version ?? 1), status: 'successful' }
  return { version: 3, status: 'failed', kind: 'crash', service: 'plausible', reason: 'service plausible exited with code 1 (restarted 3 times)',
    hint: 'the app stopped by itself: its last log lines usually say why (a missing env variable, a database it cannot reach)',
    logs: ['Loading plausible..', 'Starting dependencies..', '** (RuntimeError) SECRET_KEY_BASE must be at least 64 bytes long', '    (plausible 3.0.1) config/runtime.exs:58: (file)', '    (elixir 1.17.3) lib/config.ex:296: Config.__eval__!/3'] }
}
// Traffic from the edge's access log: made up per app from its id, the
// same numbers on every load; apps without a domain have none.
function seeded(str) {
  let h = 2166136261
  for (const c of str) h = Math.imul(h ^ c.charCodeAt(0), 16777619)
  return () => { h = Math.imul(h ^ (h >>> 15), 2246822507); h = Math.imul(h ^ (h >>> 13), 3266489909); return ((h ^= h >>> 16) >>> 0) / 4294967296 }
}
// ---- continuous profiling: flame graphs built from a call tree ----
const profTypes = {
  cpu: { id: 'process_cpu:cpu:nanoseconds:cpu:nanoseconds', name: 'process_cpu', sample_type: 'cpu', unit: 'nanoseconds', period_type: 'cpu' },
  alloc: { id: 'memory:alloc_space:bytes:space:bytes', name: 'memory', sample_type: 'alloc_space', unit: 'bytes', period_type: 'space' },
  objects: { id: 'memory:alloc_objects:count:space:bytes', name: 'memory', sample_type: 'alloc_objects', unit: 'count', period_type: 'space' },
  inuse: { id: 'memory:inuse_space:bytes:space:bytes', name: 'memory', sample_type: 'inuse_space', unit: 'bytes', period_type: 'space' },
  goroutines: { id: 'goroutines:goroutine:count:goroutine:count', name: 'goroutines', sample_type: 'goroutine', unit: 'count', period_type: 'goroutine' },
}
const profApps = { 'shop--production--web': ['cpu', 'alloc', 'objects', 'inuse', 'goroutines'], 'shop--production--api': ['cpu', 'alloc'], 'shop--staging--web': ['cpu'] }
// A Go web service's call tree; weights are self samples. `shift` (the
// comparison window) makes JSON encoding heavier and the cache cheaper.
function profTree(type, rnd, shift) {
  const f = (name, self, ...children) => ({ name, self: Math.round(self * (0.85 + rnd() * 0.3)), children })
  const json = shift ? 2.6 : 1
  const deep = (n) => (n ? f('shop/catalog.(*Tree).walk', 1, deep(n - 1)) : f('shop/catalog.matchFacet', 14))
  const handler = f('net/http.HandlerFunc.ServeHTTP', 0,
    f('shop/web.(*Server).checkout', 3,
      f('shop/db.(*Store).Query', 2, f('database/sql.(*DB).QueryContext', 1, f('github.com/jackc/pgx/v5.(*Conn).Query', 4, f('github.com/jackc/pgx/v5/pgproto3.(*Frontend).Receive', 22), f('net.(*conn).Read', 31)))),
      f('encoding/json.Marshal', 2 * json, f('encoding/json.(*encodeState).marshal', 1, f('encoding/json.structEncoder.encode', 18 * json, f('encoding/json.stringEncoder', 26 * json), f('reflect.Value.Field', 9 * json)))),
      f('shop/pricing.Total', 6, f('math/big.(*Float).Mul', 11))),
    f('shop/web.(*Server).product', 2,
      f('shop/cache.(*LRU).Get', shift ? 4 : 19, f('sync.(*Mutex).Lock', shift ? 2 : 12)),
      f('html/template.(*Template).Execute', 4, f('text/template.(*state).walk', 9, f('text/template.(*state).evalField', 15), f('html/template.htmlEscaper', 12))),
      f('shop/catalog.Search', 3, deep(28))),
    f('shop/web.(*Server).health', 1))
  const tree = f('total', 0,
    f('runtime.goexit', 0,
      f('net/http.(*conn).serve', 4, f('net/http.serverHandler.ServeHTTP', 1, f('github.com/go-chi/chi/v5.(*Mux).ServeHTTP', 2, handler)), f('bufio.(*Reader).ReadLine', 7)),
      f('runtime.gcBgMarkWorker', 2, f('runtime.gcDrain', 6, f('runtime.scanobject', 34), f('runtime.markroot', 9))),
      f('shop/worker.(*Queue).run', 2, f('shop/mail.Send', 3, f('crypto/tls.(*Conn).Write', 13)))),
    f('runtime.mcall', 0, f('runtime.park_m', 1, f('runtime.schedule', 4, f('runtime.findRunnable', 11)))))
  if (type === 'goroutines') { tree.children.splice(1, 1); tree.children[0].children.splice(1, 1) }
  return tree
}
function profTotals(n) { n.total = n.self + n.children.reduce((s, c) => s + profTotals(c), 0); return n.total }
function profileMock(appId, service, type, from, to, shift) {
  const rnd = seeded(`${appId}/${service}/${type}/${shift ? 'r' : 'l'}`)
  const tree = profTree(type, rnd, shift)
  profTotals(tree)
  const unit = profTypes[type].unit
  const scale = (unit === 'nanoseconds' ? 1e7 : unit === 'bytes' ? 524288 : 40) * Math.max(1, (to - from) / 36e5)
  return { tree, scale }
}
// Flatten one tree (single) or two trees merged by path (diff) into levels.
function profLevels(left, right) {
  const names = ['total'], idx = new Map([['total', 0]])
  const name = (s) => { if (!idx.has(s)) { idx.set(s, names.length); names.push(s) } return idx.get(s) }
  const levels = []
  const diff = !!right
  const ends = []
  // rows: [{l, r, x}] per level with absolute x of both sides.
  const visit = (l, r, level, lx, rx) => {
    levels[level] ??= []; ends[level] ??= [0, 0]
    const lt = l ? Math.round(l.total * left.scale) : 0, ls = l ? Math.round(l.self * left.scale) : 0
    const rt = r ? Math.round(r.total * right.scale) : 0, rs = r ? Math.round(r.self * right.scale) : 0
    if (diff) {
      levels[level].push(lx - ends[level][0], lt, ls, rx - ends[level][1], rt, rs, name((l ?? r).name))
      ends[level] = [lx + lt, rx + rt]
    } else {
      levels[level].push(lx - ends[level][0], lt, ls, name(l.name))
      ends[level] = [lx + lt, 0]
    }
    const kids = [...new Set([...(l?.children ?? []).map((c) => c.name), ...(r?.children ?? []).map((c) => c.name)])]
    let cl = lx, cr = rx
    for (const k of kids) {
      const a = l?.children.find((c) => c.name === k), b = r?.children.find((c) => c.name === k)
      visit(a, b, level + 1, cl, cr)
      if (a) cl += Math.round(a.total * left.scale)
      if (b) cr += Math.round(b.total * right.scale)
    }
  }
  visit(left.tree, right?.tree, 0, 0, 0)
  const lt = Math.round(left.tree.total * left.scale), rt = right ? Math.round(right.tree.total * right.scale) : 0
  let maxSelf = 0
  for (const row of levels) for (let i = 0; i < row.length; i += diff ? 7 : 4) maxSelf = Math.max(maxSelf, diff ? row[i + 2] + row[i + 5] : row[i + 2])
  return { names, levels, total: lt + rt, max_self: maxSelf, ...(diff ? { left_ticks: lt, right_ticks: rt } : {}) }
}
function profilesMock(id, sub, q) {
  const a = apps.find((x) => x.id === id) ?? fail(404, `app ${id} not found`)
  let service = q.get('service') || (a.services.length === 1 ? a.services[0].name : '')
  if (!service) fail(422, "service: name one of the app's services")
  if (!a.services.some((s) => s.name === service)) fail(404, `no service "${service}" in this app`)
  const spans = { '15m': 9e5, '1h': 36e5, '6h': 216e5, '24h': 864e5, '7d': 6048e5 }
  const now = Date.now()
  const win = (pre) => {
    if (!q.get(pre + 'from')) { const d = spans[q.get('range') || '1h'] ?? fail(422, 'range: 15m, 1h, 6h, 24h or 7d'); return [now - d, now] }
    return [Date.parse(q.get(pre + 'from')), q.get(pre + 'to') ? Date.parse(q.get(pre + 'to')) : now]
  }
  const keys = profApps[id] ?? (a.project === 'blog' || a.status !== 'running' ? [] : ['cpu'])
  // Only the first service of an app sends profiles in the mock.
  const sent = service === a.services[0].name ? keys : []
  if (sub === '/types') { const [f, t] = win(''); return { service, name: `${id}--${service}`, types: sent.map((k) => profTypes[k]), from: new Date(f).toISOString(), to: new Date(t).toISOString() } }
  const key = Object.keys(profTypes).find((k) => profTypes[k].id === q.get('type')) ?? fail(422, 'type: a profile type ID like process_cpu:cpu:nanoseconds:cpu:nanoseconds (see …/profiles/types)')
  if (sub === '/diff') {
    const [lf, lt] = win('left_'), [rf, rt] = win('right_')
    const g = sent.includes(key) ? profLevels(profileMock(id, service, key, lf, lt, false), profileMock(id, service, key, rf, rt, true)) : { names: [], levels: [], total: 0, max_self: 0 }
    return { service, type: profTypes[key], max_nodes: 8192, left: { from: new Date(lf).toISOString(), to: new Date(lt).toISOString() }, right: { from: new Date(rf).toISOString(), to: new Date(rt).toISOString() }, flamegraph: g }
  }
  const [f, t] = win('')
  const g = sent.includes(key) ? profLevels(profileMock(id, service, key, f, t, false)) : { names: [], levels: [], total: 0, max_self: 0 }
  return { service, type: profTypes[key], from: new Date(f).toISOString(), to: new Date(t).toISOString(), max_nodes: 8192, flamegraph: g }
}
const trafficSpans = { '1h': [3600, 60], '6h': [21600, 300], '24h': [86400, 900], '7d': [604800, 7200] }
function trafficMock(id, range, service) {
  const a = appDetail(id)?.app ?? fail(404, 'not found')
  const [span, step] = trafficSpans[range] ?? fail(400, 'range: one of 1h, 6h, 24h, 7d')
  const domains = (a.services ?? []).filter((s) => !service || s.name === service).flatMap((s) => s.domains ?? [])
  const v = { range, step_seconds: step, domains, available: domains.length > 0, totals: {}, series: [], status: [], paths: [], referrers: [], agents: [], methods: [], clients: [] }
  if (!domains.length) return { ...v, reason: 'the app has no domain: only traffic through the edge is counted' }
  const rnd = seeded(id + (service ?? '')), base = 20 + rnd() * 400, now = Math.floor(Date.now() / 1000 / step) * step
  for (let t = now - span; t <= now; t += step) {
    const day = 0.55 + 0.45 * Math.sin(((t % 86400) / 86400) * 2 * Math.PI - 1.6)
    const n = Math.round(base * (step / 60) * day * (0.85 + rnd() * 0.3))
    const e5 = rnd() < 0.08 ? Math.round(n * 0.04) : Math.round(n * 0.002)
    v.series.push({ time: new Date(t * 1000).toISOString(), '2xx': Math.round(n * 0.86), '3xx': Math.round(n * 0.08), '4xx': Math.round(n * 0.05), '5xx': e5 })
  }
  const sum = (k) => v.series.reduce((x, p) => x + p[k], 0)
  const req = sum('2xx') + sum('3xx') + sum('4xx') + sum('5xx')
  v.totals = { requests: req, status_4xx: sum('4xx'), status_5xx: sum('5xx'), bytes: req * 14200, p50_ms: 38 + rnd() * 30, p95_ms: 180 + rnd() * 250, p99_ms: 600 + rnd() * 900, bots: Math.round(req * 0.18) }
  const split = (keys, shares) => keys.map((key, i) => ({ key, count: Math.round(req * shares[i]) }))
  v.paths = split(['/', '/products/:id', '/api/cart', '/static/app.js', '/api/orders/:id', '/login', '/robots.txt'], [0.22, 0.19, 0.12, 0.1, 0.06, 0.04, 0.01]).map((r, i) => ({ ...r, errors: i === 4 ? sum('5xx') : 0 }))
  v.status = split(['200', '304', '301', '404', '500', '502'], [0.79, 0.07, 0.01, 0.05, 0.002, 0.001])
  v.referrers = split(['google.com', 'news.ycombinator.com', 'github.com', 'duckduckgo.com'], [0.09, 0.02, 0.01, 0.006])
  v.agents = split(['Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15', 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0 Safari/537.36', 'Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)', 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) Mobile/15E148', 'curl/8.11.0'], [0.31, 0.27, 0.12, 0.11, 0.03])
    .map((r) => ({ ...r, bot: /bot|curl/i.test(r.key) }))
  v.methods = split(['GET', 'POST', 'HEAD', 'PUT'], [0.83, 0.14, 0.02, 0.01])
  v.clients = me.role === 'admin' ? split(['203.0.113.24', '198.51.100.7', '192.0.2.181'], [0.04, 0.02, 0.01]) : undefined
  return v
}
function projectTrafficMock(project, range) {
  const list = apps.filter((a) => a.project === project && a.domains?.length)
  if (!list.length) return { range, available: false, reason: 'no app of the project has a domain', apps: [] }
  return { range, available: true, apps: list.map((a) => { const t = trafficMock(a.id, range).totals; return { app: a.id, requests: t.requests, status_5xx: t.status_5xx, p95_ms: t.p95_ms, bytes: t.bytes } }).sort((x, y) => y.requests - x.requests) }
}

// Deploy history (GET /api/apps/{id}/deploys): git apps deployed builds
// 4, 5 and 7 (commits known), image apps three image bumps.
const deploysMock = {}
const mockCommits = [
  { sha: 'a41f0c9e2b7d4e1f8a6c3b5d7e9f0a1b2c3d4e5f', message: 'fix(cart): total for discounted bundles (#412)', author: 'Dana Novak' },
  { sha: 'b7e2d19c4f6a8b0c2d4e6f8a0b1c3d5e7f9a1b3c', message: 'feat(checkout): Apple Pay (#418)', author: 'Marek Hudak' },
  { sha: 'c93a5e7b1d2f4a6c8e0b2d4f6a8c0e1f3a5b7c9d', message: 'chore: bump stripe-go to v82', author: 'Dana Novak' },
]
function deploysFor(id) {
  if (deploysMock[id]) return deploysMock[id]
  const a = appDetail(id)?.app
  const git = !!a?.source
  const img = a?.image ?? 'ghcr.io/acme/app:1.0.0'
  const base = img.replace(/:[^:/]+$/, '')
  const at = (h) => new Date(Date.now() - h * 3600e3).toISOString()
  const list = git ? [
    { seq: 1, time: at(120), job_version: 3, image: base + ':1.13.9', build: '4', commit: mockCommits[0].sha.replace(/^a/, 'f'), changes: null },
    { seq: 2, time: at(52), job_version: 4, image: base + ':1.14.0', build: '5', commit: mockCommits[0].sha, changes: [
      { path: 'image', kind: 'changed', from: base + ':1.13.9', to: base + ':1.14.0' },
      { path: 'env.FEATURE_APPLE_PAY', kind: 'added' },
      { path: 'services[web].memory_mb', kind: 'changed', from: '256', to: '384' }] },
    { seq: 3, time: at(3), job_version: 6, image: img, build: '7', commit: mockCommits[2].sha, changes: [
      { path: 'image', kind: 'changed', from: base + ':1.14.0', to: img },
      { path: 'env.STRIPE_KEY', kind: 'changed' },
      { path: 'services[web].count', kind: 'changed', from: '2', to: '3' }] },
  ] : [
    { seq: 1, time: at(200), job_version: 1, image: base + ':old', changes: null },
    { seq: 2, time: at(80), job_version: 2, image: img, by: 'peter', changes: [
      { path: 'image', kind: 'changed', from: base + ':old', to: img },
      { path: 'env.LOG_LEVEL', kind: 'added' }] },
    { seq: 3, time: at(6), job_version: 3, image: img, by: 'ana', changes: [
      { path: 'services[' + (a?.services?.[0]?.name ?? 'web') + '].cpu', kind: 'changed', from: '100', to: '200' },
      { path: 'env.OLD_FLAG', kind: 'removed' }] },
  ]
  return (deploysMock[id] = list)
}

// Error groups (GET /api/apps/{id}/errors): a Node TypeError that is new,
// a Go panic that came back after a resolve, and an ignored generic line;
// the TypeError also came as an OpenTelemetry exception event.
const errorsMock = {}
function errorsFor(id) {
  if (errorsMock[id]) return errorsMock[id]
  const at = (h) => new Date(Date.now() - h * 3600e3).toISOString()
  const [p, e, n] = id.split('--')
  const hourly = (seed, hot) => Array.from({ length: 168 }, (_, i) => (i > 168 - hot ? Math.round((Math.sin(i * seed) + 1.3) * 3) : 0))
  const logs = (q, svc) => '#/logs?' + new URLSearchParams({ project: p ?? '', environment: e ?? '', app: n ?? id, level: 'error', range: '24h', service: svc, q })
  const list = [
    { id: '3f9c0a1b2c3d4e5f', app: id, service: 'web', type: 'TypeError', title: "TypeError: Cannot read properties of undefined (reading 'id')", culprit: 'getUser', sources: ['logs', 'traces'],
      first_seen: at(5), last_seen: at(0.1), count: 37, hourly: hourly(0.7, 6), status: 'open', new_at: at(5), new: true, first_deploy: { seq: 4, job_version: 12, image: 'ghcr.io/acme/shop:1.4.2' },
      sample: "TypeError: Cannot read properties of undefined (reading 'id')\n    at getUser (/app/src/users.js:12:20)\n    at async /app/src/index.js:30:5",
      sample_time: at(0.1), sample_alloc: '8f2a91c0', sample_trace: '4bf92f3577b34da6a3ce929d0e0e4736', logs_url: logs('TypeError', 'web'), trace_url: '#/traces?trace=4bf92f3577b34da6a3ce929d0e0e4736' },
    { id: '9a1b2c3d4e5f6071', app: id, service: 'worker', type: 'runtime error', title: 'runtime error: invalid memory address or nil pointer dereference', culprit: 'main.(*queue).next', sources: ['logs'],
      first_seen: at(120), last_seen: at(1.5), count: 212, hourly: hourly(0.3, 40), status: 'open', new_at: at(2), new: true, regression: true, regressions: 1,
      first_deploy: { seq: 5, job_version: 14, image: 'ghcr.io/acme/shop:1.5.0' },
      sample: 'panic: runtime error: invalid memory address or nil pointer dereference\n\ngoroutine 7 [running]:\nmain.(*queue).next(0x0)\n\t/app/queue.go:41 +0x1d\nmain.main()\n\t/app/main.go:20 +0x25',
      sample_time: at(1.5), sample_alloc: '1c7d22e4', logs_url: logs('runtime error', 'worker') },
    { id: '5e6f708192a3b4c5', app: id, service: 'web', title: 'ERROR redis: connection pool timeout', sources: ['logs'], first_seen: at(160), last_seen: at(30), count: 9, hourly: hourly(1.1, 3),
      status: 'ignored', status_by: 'peter', status_at: at(29), new_at: at(160), new: false, sample: 'ERROR redis: connection pool timeout', sample_time: at(30), sample_alloc: '8f2a91c0', logs_url: logs('redis', 'web') },
  ]
  return (errorsMock[id] = list)
}
function errorsMockRoute(id, group, method, body, q) {
  const list = errorsFor(id)
  if (!group) {
    const status = q.get('status') || 'open'
    const counts = { open: 0, resolved: 0, ignored: 0 }
    for (const g of list) counts[g.status]++
    return { available: true, max: 50, counts, groups: list.filter((g) => status === 'all' || g.status === status).map(({ sample, ...g }) => structuredClone(g)) }
  }
  const g = list.find((x) => x.id === group)
  if (!g) fail(404, 'no such error group')
  if (method === 'POST') {
    const st = { resolve: 'resolved', ignore: 'ignored', reopen: 'open' }[body?.action]
    if (!st) fail(400, 'action: resolve, ignore or reopen')
    Object.assign(g, { status: st, status_by: 'peter', status_at: new Date().toISOString() })
    if (st !== 'open') g.regression = false
    g.new = st === 'open' && g.new
  }
  return structuredClone(g)
}

// The activity timeline (GET /api/apps/{id}/activity): the mock deploys
// plus a build, env changes, an alert that resolved and a notes edit;
// pages of ?limit= with a numeric cursor.
function activityMock(id, q) {
  const at = (h) => new Date(Date.now() - h * 3600e3).toISOString()
  const link = (tab) => `#/apps/${id}/${tab}`
  const items = deploysFor(id).map((d) => ({
    key: 'd:' + String(d.seq).padStart(6, '0'), time: d.time, kind: 'deploy', group: 'deploy', title: `Deployed (version ${d.job_version})`,
    by: d.by, version: d.job_version, image: d.image, commit: d.commit, link: link('deploys'),
    changes: d.changes?.map((c) => c.path),
  }))
  items.push(
    { key: 'e:1', time: at(2.5), kind: 'alert', group: 'alert', title: 'Alert latency_high resolved', resolved: true },
    { key: 'e:2', time: at(3.2), kind: 'alert', group: 'alert', title: 'Alert latency_high', detail: 'p95 latency 1.4 s over 1 s for 5 min' },
    { key: 'e:3', time: at(4), kind: 'build', group: 'build', title: 'Build succeeded', detail: 'build 7 of main', link: link('builds') },
    { key: 'v:2', time: at(26), kind: 'env', group: 'env', title: 'Env changed (version 2)', by: 'ana', added: ['FEATURE_APPLE_PAY'], changed: ['STRIPE_KEY'], link: link('config') },
    { key: 'e:4', time: at(30), kind: 'notes', group: 'notes', title: 'Notes edited', by: 'peter', link: '#/apps/' + id },
    { key: 'e:5', time: at(54), kind: 'build_failed', group: 'build', title: 'Build failed', detail: 'build 6 of main', link: link('builds') },
    { key: 'e:6', time: at(70), kind: 'scale', group: 'scale', title: 'Scaled (version 3)', by: 'ana', detail: 'web 2 → 3' },
  )
  items.sort((a, b) => b.time.localeCompare(a.time))
  const kinds = (q.get('kinds') || '').split(',').filter(Boolean)
  const all = items.filter((it) => !kinds.length || kinds.includes(it.group))
  const start = Number(q.get('before') || 0)
  const limit = Number(q.get('limit') || 50)
  const page = all.slice(start, start + limit)
  return { items: page, next: start + limit < all.length ? String(start + limit) : undefined,
    groups: ['deploy', 'build', 'env', 'scale', 'restart', 'alert', 'incident', 'approval', 'cron', 'notes', 'other'] }
}
// Deploy markers (GET /api/{apps,dbs}/{id}/markers): the deploy history
// above plus restarts, scaling, a failed deploy, a rollback and a pause
// spread over 15 days, so every range shows a few.
function markersMock(kind, id, q) {
  const now = Date.now() / 1000
  const to = +(q.get('to') || now), from = +(q.get('from') || to - 86400)
  if (!(from < to)) fail(400, 'from must be before to')
  const at = (h) => new Date((now - h * 3600) * 1000).toISOString()
  let list
  if (kind === 'addons') {
    if (!dbs.some((d) => d.id === id || d.name === id)) fail(404, 'not found')
    list = [
      { time: at(0.4), kind: 'change', by: 'peter' },
      { time: at(9), kind: 'update', detail: 'postgres:17.2 → postgres:17.4' },
      { time: at(60), kind: 'restore', by: 'ana' },
      { time: at(150), kind: 'failover', detail: 'member 2 promoted: node n1 down' },
    ]
  } else {
    const ds = deploysFor(id)
    const img = ds.at(-1).image, prevImg = ds.at(-2)?.image ?? img
    list = [
      ...ds.map((d) => ({ time: d.time, kind: 'deploy', by: d.by, version: d.job_version, image: d.image, commit: d.commit })),
      { time: at(0.3), kind: 'restart', by: 'ana' },
      { time: at(0.75), kind: 'scale', version: 9, image: img, detail: 'web 2 → 3', by: 'peter' },
      { time: at(4.5), kind: 'failed', detail: 'version 8 failed its checks and was rolled back (version 7): GET /healthz answered 502' },
      { time: at(4.45), kind: 'rollback', version: 8, image: prevImg },
      { time: at(20), kind: 'restart', version: 5, image: prevImg, by: 'ana' },
      { time: at(100), kind: 'pause', by: 'ana' },
      { time: at(97), kind: 'resume', by: 'ana' },
      { time: at(300), kind: 'scale', detail: 'web 1 → 2', by: 'peter' },
    ]
  }
  const markers = list.map((m) => Object.fromEntries(Object.entries(m).filter(([, v]) => v != null)))
    .filter((m) => { const t = Date.parse(m.time) / 1000; return t >= from && t <= to })
    .sort((a, b) => Date.parse(a.time) - Date.parse(b.time))
  return { from: new Date(from * 1000).toISOString(), to: new Date(to * 1000).toISOString(), markers }
}
// Release notes (GET/PUT /api/apps/{id}/deploys/{seq}/notes): generated
// like the server (conventional commit groups, settings by path, env keys
// by name), own text per deploy kept in memory.
const releaseNotesState = {}
function releaseNotesMock(method, id, seq, body) {
  const ds = deploysFor(id)
  const d = ds.find((x) => x.seq === seq) ?? fail(404, `no deploy ${seq} (the last 30 are kept)`)
  const key = `${id}/${seq}`
  if (method === 'PUT') {
    const text = (body?.text ?? '').replace(/\r\n/g, '\n').trimEnd()
    if (new TextEncoder().encode(text).length > 8 << 10) fail(422, 'text: at most 8 KiB')
    if (text) releaseNotesState[key] = { text, by: me.name, updated: new Date().toISOString() }
    else delete releaseNotesState[key]
  }
  let generated
  if (!d.changes) generated = 'The first deploy recorded: nothing to compare with.\n'
  else {
    const { commits } = deployDiffMock(id, new URLSearchParams({ from: seq - 1, to: seq }))
    const out = []
    if (commits.available && commits.commits.length) {
      const groups = { Features: [], Fixes: [], Other: [] }
      for (const c of [...commits.commits].reverse()) {
        const m = c.message.match(/^([a-zA-Z]+)(?:\(([^()]*)\))?(!)?:\s*(.+)$/)
        const ty = m?.[1].toLowerCase(), g = ty === 'feat' || ty === 'feature' ? 'Features' : ty === 'fix' || ty === 'bugfix' ? 'Fixes' : 'Other'
        const msg = g === 'Other' ? c.message : (m[2] ? `**${m[2]}:** ` : '') + m[4]
        groups[g].push(`- ${msg} (${c.author})`)
      }
      out.push('## Changes\n')
      for (const [g, ls] of Object.entries(groups)) if (ls.length) out.push(`### ${g}\n\n${ls.join('\n')}\n`)
      if (commits.url) out.push(`[All changes](${commits.url})\n`)
    }
    const lines = []
    const env = { changed: [], added: [], removed: [] }
    for (const c of d.changes) {
      if (c.path === 'image') lines.push('New image')
      else if (c.path.startsWith('env.')) env[c.kind].push('`' + c.path.slice(4) + '`')
      else { const m = c.path.match(/^services\[([^\]]+)\]\.(.+)$/); lines.push(m ? `Service \`${m[1]}\`: \`${m[2]}\` ${c.kind}` : `Settings ${c.kind}: \`${c.path}\``) }
    }
    if (env.changed.length) lines.push('Env values changed: ' + env.changed.join(', '))
    if (env.added.length) lines.push('Env keys added: ' + env.added.join(', '))
    if (env.removed.length) lines.push('Env keys removed: ' + env.removed.join(', '))
    if (lines.length) out.push('## Settings\n\n- ' + lines.join('\n- ') + '\n')
    generated = out.join('\n') || 'Nothing changed: the same code and settings.\n'
  }
  const own = releaseNotesState[key]
  return { seq, generated, text: own?.text ?? generated, custom: !!own, ...(own ? { by: own.by, updated: own.updated } : {}) }
}
function deployDiffMock(id, q) {
  const ds = deploysFor(id)
  const last = ds[ds.length - 1].seq
  const to = ds.find((d) => d.seq === +(q.get('to') || last)) ?? fail(404, `no deploy ${q.get('to')}`)
  const from = ds.find((d) => d.seq === +(q.get('from') || to.seq - 1)) ?? fail(404, `no deploy ${q.get('from') || to.seq - 1}`)
  const back = from.seq > to.seq
  const [lo, hi] = back ? [to, from] : [from, to]
  const byPath = new Map()
  for (const d of ds) if (d.seq > lo.seq && d.seq <= hi.seq) for (const c of d.changes ?? []) {
    const prev = byPath.get(c.path)
    byPath.set(c.path, prev ? { ...c, from: prev.from, kind: prev.kind === 'added' ? 'added' : c.kind } : { ...c })
  }
  const changes = [...byPath.values()].map((c) => (back ? { ...c, from: c.to, to: c.from, kind: c.kind === 'added' ? 'removed' : c.kind === 'removed' ? 'added' : c.kind } : c))
    .sort((a, b) => a.path.localeCompare(b.path))
  let commits = { available: false, reason: 'the app is not built from a repository' }
  if (from.commit && to.commit) {
    const i = mockCommits.findIndex((c) => c.sha === lo.commit), j = mockCommits.findIndex((c) => c.sha === hi.commit)
    const list = mockCommits.slice(i + 1, j + 1).map((c, k) => ({ ...c, time: new Date(Date.now() - (60 - k * 20) * 3600e3).toISOString(), url: `https://github.com/acme/shop-web/commit/${c.sha}` }))
    commits = { available: true, back, commits: list, total: list.length, url: `https://github.com/acme/shop-web/compare/${lo.commit.slice(0, 7)}...${hi.commit.slice(0, 7)}` }
  }
  return { from: structuredClone(from), to: structuredClone(to), changes, commits }
}

const t0 = Date.now()
function metrics(id) {
  const t = (Date.now() - t0) / 1000
  return allocs(id).filter((a) => a.status === 'running').map((a, i) => ({
    alloc: a.id, node: a.node,
    cpu_mhz: 120 + 90 * Math.sin(t / 7 + i) + Math.random() * 60, cpu_limit_mhz: 500,
    mem_bytes: (180 + 40 * Math.sin(t / 13 + i) + Math.random() * 8) * 2 ** 20, mem_limit_bytes: 512 * 2 ** 20,
  }))
}

// Right-sizing: made-up usage per service (from its name), sized like
// app.Rightsize on the server.
function rightsize(a, range) {
  const up = (v, to) => Math.ceil(v / to) * to
  const out = (a.services ?? []).map((sv) => {
    const cpu = sv.cpu || 200, mem = sv.memory_mb || 256, h = parseInt(hash(a.id + '/' + sv.name), 16)
    const hours = a.environment.startsWith('pr-') ? 9 : range === '14d' ? 336 : 168
    const cpuP95 = cpu * [0.12, 0.35, 0.6, 1.15][h % 4], memPeak = mem * [0.3, 0.55, 0.8, 0.95][(h >>> 3) % 4], oom = (h >>> 3) % 4 === 3 && h % 3 === 0 ? 2 : 0
    const c = { reserved: cpu, busy: Math.round(cpuP95), peak: Math.round(cpuP95 * 1.6), suggested: cpu, verdict: 'ok' }
    const m = { reserved: mem, busy: Math.round(memPeak * 0.9), peak: Math.round(memPeak), suggested: mem, verdict: 'ok' }
    const mx = sv.memory_max_mb > mem ? sv.memory_max_mb : 0
    if (mx) Object.assign(m, { reserved_max: mx, suggested_max: mx, busy: Math.round(mem * [0.4, 0.7, 1.3][h % 3]), peak: Math.round(mx * [0.3, 0.6, 0.95][(h >>> 2) % 3]) })
    if (hours < 24) {
      c.verdict = m.verdict = 'unknown'
      c.reason = m.reason = `${hours} hours of metrics; at least 24 are needed`
    } else if (mx) {
      // A bursting service: the reservation from typical use, the limit from the peak (app.RightsizeMemoryMax).
      const wantRes = Math.max(up(m.busy * 1.25, 16), 16), wantMax = Math.max(up(m.peak * 1.25, 16), wantRes), why = []
      let under = false, over = false
      if (m.peak > mx * 0.9) { under = true; m.suggested_max = Math.max(wantMax, up(mx * 1.25, 16)); why.push(`peaked at ${m.peak} MB of the ${mx} MB limit`) }
      else if (wantMax < mx * 0.7 && mx - wantMax >= 64) { over = true; m.suggested_max = wantMax; why.push(`peaked at ${m.peak} MB of the ${mx} MB limit`) }
      if (m.busy > mem) { under = true; m.suggested = Math.max(wantRes, up(mem * 1.25, 16)); why.push(`usually uses ${m.busy} MB, above the ${mem} MB reserved`) }
      else if (wantRes < mem * 0.7 && mem - wantRes >= 64) { over = true; m.suggested = wantRes; why.push(`usually uses ${m.busy} MB (95th percentile) of ${mem} MB reserved`) }
      m.suggested = Math.min(m.suggested, m.suggested_max)
      m.verdict = under ? 'under' : over ? 'over' : 'ok'
      if (why.length) m.reason = why.join('; ')
      const want = Math.max(up(cpuP95 * 1.3, 10), 10)
      if (cpuP95 > cpu) Object.assign(c, { verdict: 'under', suggested: Math.max(want, up(cpu * 1.25, 10)), reason: `busy at ${Math.round(cpuP95)} MHz, above the ${cpu} reserved: it lives on what other tasks leave free` })
      else if (want < cpu * 0.7 && cpu - want >= 50) Object.assign(c, { verdict: 'over', suggested: want, reason: `busy at ${Math.round(cpuP95)} MHz (95th percentile) of ${cpu} reserved` })
    } else {
      const want = Math.max(up(cpuP95 * 1.3, 10), 10)
      if (cpuP95 > cpu) Object.assign(c, { verdict: 'under', suggested: Math.max(want, up(cpu * 1.25, 10)), reason: `busy at ${Math.round(cpuP95)} MHz, above the ${cpu} reserved: it lives on what other tasks leave free` })
      else if (want < cpu * 0.7 && cpu - want >= 50) Object.assign(c, { verdict: 'over', suggested: want, reason: `busy at ${Math.round(cpuP95)} MHz (95th percentile) of ${cpu} reserved` })
      const wantMem = Math.max(up(memPeak * 1.25, 16), 16)
      if (oom) Object.assign(m, { verdict: 'under', suggested: Math.max(wantMem, up(mem * 1.5, 16)), reason: `${oom} out-of-memory kills` })
      else if (memPeak > mem * 0.9) Object.assign(m, { verdict: 'under', suggested: Math.max(wantMem, up(mem * 1.25, 16)), reason: `peaked at ${Math.round(memPeak)} MB of ${mem} reserved` })
      else if (wantMem < mem * 0.7 && mem - wantMem >= 64) Object.assign(m, { verdict: 'over', suggested: wantMem, reason: `peaked at ${Math.round(memPeak)} MB of ${mem} reserved` })
    }
    const verdict = c.verdict === 'unknown' ? 'unknown' : c.verdict === 'under' || m.verdict === 'under' ? 'under' : c.verdict === 'over' || m.verdict === 'over' ? 'over' : 'ok'
    const ps = sizeRec?.presets ?? defaultSizes
    const cur = ps.find((x) => x.cpu === cpu && x.memory_mb === mem && Math.max(mx, mem) <= Math.max(x.memory_max_mb || 0, x.memory_mb))
    const near = verdict === 'unknown' ? null : (ps.filter((x) => x.cpu >= c.suggested && x.memory_mb >= m.suggested).sort((x, y) => x.cpu + x.memory_mb - y.cpu - y.memory_mb)[0] ?? ps.at(-1))
    const auto = sv.auto_size && { auto_size: sv.auto_size, auto_state: { last: { at: new Date(Date.now() - 26 * 3600e3).toISOString(), kind: 'raised', from_cpu: cpu, from_memory_mb: Math.max(sv.auto_size.min_memory_mb || 128, Math.round(mem / 1.5)), cpu, memory_mb: mem, reason: 'ran out of memory' } } }
    return { ...auto, app: a.id, service: sv.name, count: sv.count ?? 1, cpu: c, memory: m, oom_kills: oom, throttled: 0, hours, verdict, autoscaled: !!sv.autoscale || undefined, current_preset: cur?.name, preset: near?.name }
  })
  return out
}
function sizeSavings(list) {
  const sv = { cpu: 0, memory_mb: 0 }
  for (const x of list) {
    if (x.verdict !== 'under' && x.verdict !== 'over') continue
    const n = Math.max(x.count, 1)
    sv.cpu += (x.cpu.reserved - x.cpu.suggested) * n
    sv.memory_mb += (x.memory.reserved - x.memory.suggested) * n
  }
  return sv
}

// Metrics history: smooth made-up curves with a daily rhythm.
const histRanges = { '1h': 3600, '6h': 21600, '24h': 86400, '7d': 604800, '15d': 1296000 }
// Project dashboards: shop has an overview (every kind of panel, one of
// them naming an app that was deleted) and an on-call board; the others
// have none (the empty state).
const dashboards = {
  shop: [
    { id: 'overview', title: 'Production overview', description: 'What the on-call person looks at first.', range: '6h', version: 4, updated: new Date(Date.now() - 2 * 86400e3).toISOString(), by: 'jana',
      panels: [
        { id: 'a1', kind: 'app_metric', environment: 'production', app: 'web', chart: 'requests', x: 0, y: 0, w: 6, h: 4 },
        { id: 'a2', kind: 'app_metric', environment: 'production', app: 'web', chart: 'latency', x: 6, y: 0, w: 6, h: 4 },
        { id: 'a3', kind: 'check', check: 'storefront', x: 0, y: 4, w: 4, h: 4 },
        { id: 'a4', kind: 'slo', environment: 'production', app: 'web', service: 'web', x: 4, y: 4, w: 4, h: 4 },
        { id: 'a5', kind: 'log_count', search: 'a1b2c3d4e5f6', title: 'Checkout errors', x: 8, y: 4, w: 4, h: 4 },
        { id: 'a6', kind: 'addon_metric', environment: 'production', addon: 'main', chart: 'memory', x: 0, y: 8, w: 4, h: 4 },
        { id: 'a7', kind: 'custom_metric', environment: 'production', app: 'web', chart: 'c41d9e07', x: 4, y: 8, w: 4, h: 4 },
        { id: 'a8', kind: 'app_metric', environment: 'production', app: 'legacy', chart: 'cpu', x: 8, y: 8, w: 4, h: 4 },
        { id: 'a9', kind: 'usage', environment: 'production', x: 0, y: 12, w: 8, h: 5 },
        { id: 'a10', kind: 'node_metric', chart: 'node_cpu', x: 8, y: 12, w: 4, h: 5 },
      ] },
    { id: 'on-call', title: 'On-call', range: '1h', version: 1, updated: new Date(Date.now() - 6 * 3600e3).toISOString(), by: 'peter',
      panels: [
        { id: 'b1', kind: 'log_count', environment: 'production', log: { level: 'error' }, x: 0, y: 0, w: 8, h: 3 },
        { id: 'b2', kind: 'check', check: 'checkout', x: 8, y: 0, w: 4, h: 3 },
        { id: 'b3', kind: 'app_metric', environment: 'production', app: 'api', chart: 'errors', x: 0, y: 3, w: 12, h: 4 },
      ] },
  ],
}
const dashSummary = (d) => ({ id: d.id, title: d.title, description: d.description, range: d.range, panels: d.panels.length, version: d.version, updated: d.updated, by: d.by })
function dashProblems(project, d) {
  const out = {}
  for (const p of d.panels) {
    if (p.app && !apps.some((a) => a.id === `${project}--${p.environment}--${p.app}`)) out[p.id] = `app ${p.environment}/${p.app} is not in project ${project}`
    if (p.addon && !dbs.some((x) => x.id === `${project}--${p.environment}--${p.addon}`)) out[p.id] = `database ${p.environment}/${p.addon} is not in project ${project}`
    if (p.check && !checksMock.some((c) => c.id === `${project}--${p.check}`)) out[p.id] = `uptime check ${p.check} is not in project ${project}`
  }
  return Object.keys(out).length ? { problems: out } : {}
}
async function dashboardsMock(method, project, id, panel, url, body) {
  if (!projects.some((x) => x.name === project)) fail(404, 'not found')
  const list = (dashboards[project] ??= [])
  if (!id) return { dashboards: list.map(dashSummary).sort((a, b) => a.title.localeCompare(b.title)), max: 20, max_panels: 50 }
  const i = list.findIndex((d) => d.id === id)
  if (method === 'PUT') {
    if (!/^[a-z0-9][a-z0-9-]{0,39}$/.test(id)) fail(422, 'id: lowercase letters, digits and dashes, at most 40 characters')
    const title = (body.title ?? '').trim()
    if (!title || title.length > 80) fail(422, 'title: one line of at most 80 characters')
    if ((body.panels ?? []).length > 50) fail(422, 'at most 50 panels')
    if (i < 0 && list.length >= 20) fail(422, `project ${project} has 20 dashboards, the most it may have`)
    const cur = i >= 0 ? list[i].version : 0
    if (body.version !== undefined && body.version !== cur) fail(409, body.version === 0 ? `dashboard ${id} exists: pick another id or open it` : 'dashboard changed since you read it: reload it and apply your change again')
    for (const [n, p] of (body.panels ?? []).entries()) {
      if (p.app && !apps.some((a) => a.id === `${project}--${p.environment}--${p.app}`) && !(i >= 0 && list[i].panels.some((o) => o.id === p.id && o.app === p.app))) fail(422, `panel ${n + 1}: app ${p.environment}/${p.app} is not in project ${project}`)
    }
    const d = { id, title, description: (body.description ?? '').trim(), range: body.range || '1h', panels: body.panels.map((p) => ({ ...p, id: p.id || Math.random().toString(16).slice(2, 10) })), version: cur + 1, updated: new Date().toISOString(), by: me.name }
    if (i >= 0) list[i] = d; else list.push(d)
    return { ...structuredClone(d), project, ...dashProblems(project, d) }
  }
  if (i < 0) fail(404, 'no such dashboard')
  const d = list[i]
  if (method === 'DELETE') { list.splice(i, 1); return null }
  if (!panel) return { ...structuredClone(d), project, ...dashProblems(project, d) }
  const p = d.panels.find((x) => x.id === panel) ?? fail(404, 'no such panel')
  const why = dashProblems(project, { panels: [p] }).problems?.[p.id]
  if (why) fail(404, why)
  const range = url.searchParams.get('range') || d.range
  const h = (kind, oid) => history(kind, oid, range)
  const one = (hh, key) => { const c = hh.charts.find((x) => x.key === key); return { kind: p.kind, range, start: hh.start, end: hh.end, step: hh.step, chart: c ? { ...c, series: p.service ? c.series.filter((x) => x.name === p.service) : c.series } : undefined } }
  switch (p.kind) {
    case 'app_metric': {
      const aid = `${project}--${p.environment}--${p.app}`, hh = h('apps', aid), out = one(hh, p.chart)
      if (out.chart) return out
      // Edge charts: the mock's history knows the services' domains only from the app's detail.
      const web = (appDetail(aid).app.services ?? []).filter((v) => v.domains?.length && (!p.service || v.name === p.service))
      if (!web.length) return { ...out, chart: { key: p.chart, title: p.chart, series: [], error: 'no such chart for this app: it has no web service with a domain' } }
      const [title, unit, base, amp] = { requests: ['Requests', 'per_second', 40, 25], errors: ['Server errors (5xx)', 'per_second', 0.05, 0.04], latency: ['Latency (p95)', 'seconds', 0.09, 0.04],
        traffic_out: ['Traffic out', 'bytes_per_second', 9e5, 5e5], traffic_in: ['Traffic in', 'bytes_per_second', 4e4, 2e4] }[p.chart]
      const shape = hh.charts[0].series[0].points
      return { ...out, chart: { key: p.chart, title, unit, series: web.map((v, i) => ({ name: v.name, points: shape.map(([t], j) => [t, Math.max(0, base + amp * Math.sin(t / 5400 + i) + amp * 0.3 * Math.sin(j / 3 + i))]) })) } }
    }
    case 'addon_metric': return one(h('addons', `${project}--${p.environment}--${p.addon}`), p.chart)
    case 'node_metric': return one(h('cluster', ''), p.chart)
    case 'custom_metric': {
      const r = customMetrics('GET', `${project}--${p.environment}--${p.app}`, '', url, undefined)
      const c = r.charts.find((x) => x.key === p.chart) ?? fail(404, `app ${p.environment}/${p.app} has no saved chart ${p.chart}`)
      return { kind: p.kind, range, start: r.start, end: r.end, step: r.step, chart: c }
    }
    case 'check': {
      const c = checksMock.find((x) => x.id === `${project}--${p.check}`)
      return { kind: p.kind, range, check: checkView(c, true) }
    }
    case 'slo': {
      const v = sloViews([`${project}--${p.environment}--${p.app}`], true).find((x) => x.service === p.service) ?? fail(404, `service ${p.service} of ${p.environment}/${p.app} has no objectives (slo)`)
      return { kind: p.kind, range, slo: v }
    }
    case 'log_count': {
      const rng = histRanges[range], step = Math.max(60, Math.round(rng / 60 / 60) * 60), end = Math.ceil(Date.now() / 1000 / step) * step, start = end - rng
      const base = p.search ? 3 : p.log?.level === 'error' ? 6 : 40
      const pts = []
      for (let t = start; t < end; t += step) pts.push([t, Math.max(0, Math.round(base * (1 + Math.sin(t / 2400)) + (t % 7 === 0 ? base * 4 : 0) * (Math.sin(t / 333) > 0.6 ? 1 : 0)))])
      return { kind: p.kind, range, start, end, step, total: pts.reduce((n, x) => n + x[1], 0), chart: { key: 'lines', title: 'Log lines', unit: 'count', series: [{ name: 'lines', points: pts }] } }
    }
    case 'usage': return { kind: p.kind, range, usage: await handleInner('GET', `/api/usage?project=${project}${p.environment ? `&environment=${p.environment}` : ''}`, undefined, {}) }
  }
  fail(422, 'unknown panel kind')
}

// Custom app metrics: what shop/production/web exposes, its saved charts.
const customNames = ['http_requests_total', 'http_request_duration_seconds_bucket', 'jobs_enqueued_total', 'jobs_failed_total', 'queue_depth', 'db_pool_in_use']
const customLabels = { http_requests_total: { code: ['200', '302', '404', '500'], method: ['GET', 'POST'] }, http_request_duration_seconds_bucket: { le: ['0.1', '0.5', '1', '+Inf'], route: ['/', '/cart', '/checkout'] },
  jobs_enqueued_total: { queue: ['default', 'mail', 'pdf'] }, jobs_failed_total: { queue: ['default', 'mail', 'pdf'] }, queue_depth: { queue: ['default', 'mail', 'pdf'] }, db_pool_in_use: {} }
const customCharts = { 'shop--production--web': [
  { id: '3f9a01c2', title: 'Requests by status', unit: 'per_second', query: { metric: 'http_requests_total', func: 'rate', by: 'code' } },
  { id: '7b20e4d1', title: 'Checkout latency (p95)', unit: 'seconds', query: { metric: 'http_request_duration_seconds_bucket', func: 'histogram_quantile', quantile: 0.95, labels: { route: '/checkout' } } },
  { id: 'c41d9e07', title: 'Queue depth', unit: 'count', query: { metric: 'queue_depth', func: 'max', service: 'worker', by: 'queue' } },
] }
function customDescribe(q) {
  let d = q.func === 'histogram_quantile' ? `p${q.quantile * 100} of ${q.metric.replace(/_bucket$/, '')}` : `${q.func} of ${q.metric}`
  const parts = [...(q.service ? [`service=${q.service}`] : []), ...Object.entries(q.labels ?? {}).map(([k, v]) => `${k}=${v}`)]
  if (parts.length) d += ` {${parts.join(', ')}}`
  return q.by ? `${d} by ${q.by}` : d
}
function customMetrics(method, id, sub, url, body) {
  const def = appDetail(id).app
  const svcs = def.services.filter((v) => v.metrics).map((v) => v.name)
  if (!svcs.length && sub !== '/charts') return sub === '/names' ? { names: [], targets: [], services: [] } : { saved: [], charts: [], ...history('apps', id, url.searchParams.get('range')), charts: [] }
  const wave = (h, seed, base, amp) => h.charts[0].series[0].points.map(([t], i) => [t, Math.max(0, base + amp * Math.sin(t / 1800 + seed) + amp * 0.3 * Math.sin(i + seed))])
  const chartOf = (key, title, unit, q, h) => {
    const vals = q.by === 'flotila_service' ? svcs : q.by ? (customLabels[q.metric]?.[q.by] ?? ['a', 'b']) : [q.metric]
    const base = q.func === 'histogram_quantile' ? 0.18 : q.func === 'rate' ? 40 : 12
    return { key, title, unit, series: vals.map((v, i) => ({ name: v, points: wave(h, i * 1.7 + key.length, base / (i + 1), base / (3 * (i + 1))) })) }
  }
  if (sub === '/names') return { names: customNames, targets: svcs.flatMap((v, i) => [{ service: v, instance: `10.0.1.${11 + i}:2${4310 + i}`, up: true }, ...(v === 'web' ? [{ service: v, instance: '10.0.1.12:24388', up: true }] : [])]), services: svcs }
  if (sub === '/labels') {
    const m = url.searchParams.get('metric')
    return { metric: m, series: 6, labels: Object.entries(customLabels[m] ?? {}).map(([name, values]) => ({ name, values })) }
  }
  const h = history('apps', id, url.searchParams.get('range'))
  if (sub === '/query') {
    const q = { metric: url.searchParams.get('metric'), func: url.searchParams.get('func'), quantile: +url.searchParams.get('quantile') || undefined, service: url.searchParams.get('service') || undefined,
      by: url.searchParams.get('by') || undefined, labels: Object.fromEntries(url.searchParams.getAll('label').map((l) => l.split('='))) }
    if (!/^[a-zA-Z_:][a-zA-Z0-9_:]*$/.test(q.metric ?? '')) throw Object.assign(new Error('metric: a Prometheus metric name (letters, digits, _ and :)'), { status: 422 })
    if (q.func === 'histogram_quantile' && !q.metric.endsWith('_bucket')) throw Object.assign(new Error('histogram_quantile reads a histogram\'s buckets: a metric named <name>_bucket'), { status: 422 })
    return { ...h, charts: [chartOf('query', customDescribe(q), url.searchParams.get('unit') ?? '', q, h)] }
  }
  if (sub === '/charts' && method === 'PUT') {
    const now = new Date().toISOString()
    customCharts[id] = (body.charts ?? []).map((c) => ({ ...c, id: c.id || Math.random().toString(16).slice(2, 10), title: c.title || customDescribe(c.query), saved: now, by: me.name }))
    return { saved: structuredClone(customCharts[id]) }
  }
  const saved = customCharts[id] ?? []
  return { saved: structuredClone(saved), ...h, charts: saved.map((c) => chartOf(c.id, c.title, c.unit, c.query, h)) }
}

function history(kind, id, range) {
  const rng = histRanges[range] ?? 3600, step = Math.max(15, Math.round(rng / 240)), end = Math.floor(Date.now() / 1000), start = end - rng
  const wave = (seed, base, amp, noise) => {
    const pts = []
    for (let t = start + step; t <= end; t += step) {
      const day = Math.sin(((t / 86400) % 1) * 2 * Math.PI - 2), n = Math.sin(t / 900 + seed * 7) * 0.5 + Math.sin(t / 211 + seed) * 0.3
      pts.push([t, Math.max(0, base + amp * day + noise * n)])
    }
    return pts
  }
  const ch = (key, title, unit, series) => ({ key, title, unit, series: series.map(([name, pts]) => ({ name, points: pts })) })
  let charts
  if (kind === 'cluster') {
    const hosts = cluster.nodes.filter((n) => n.status === 'ready').map((n) => n.name)
    charts = [
      ch('node_cpu', 'CPU', 'percent', hosts.map((h, i) => [h, wave(i, 30 + 8 * i, 15, 8)])),
      ch('node_memory', 'Memory', 'percent', hosts.map((h, i) => [h, wave(i + 3, 55 + 5 * i, 4, 2)])),
      ch('node_disk', 'Disk', 'percent', hosts.map((h, i) => [h, wave(i + 5, 40 + 9 * i, 0.5, 0.3)])),
      ch('edge_requests', 'Edge requests', 'per_second', [['5xx', wave(9, 0.3, 0.2, 0.3)], ['all', wave(8, 120, 80, 30)]]),
      ch('edge_traffic', 'Edge traffic', 'bytes_per_second', [['in', wave(4, 2e5, 1e5, 5e4)], ['out', wave(6, 4e6, 3e6, 1e6)]]),
    ]
  } else if (kind === 'storage') {
    const hosts = (shared?.hosts ?? []).map((h) => h.name)
    charts = [
      ch('storage_latency', 'Response time', 'seconds', [['S3', wave(2, 0.022, 0.004, 0.008)], ['database commit', wave(1, 0.0025, 0.0005, 0.0008)]]),
      ch('storage_bytes', 'Size of the volumes', 'bytes', [['all volumes', wave(3, 7.9e9, 2e7, 1e7)]]),
      ch('storage_lag', 'Standby behind the primary', 'bytes', hosts.slice(1).map((h, i) => [h, wave(i, 0, 0, 0)])),
      ch('storage_cpu', 'CPU of the database servers', 'percent', hosts.map((h, i) => [h, wave(i, 9 - 4 * i, 3, 2)])),
      ch('storage_memory', 'Memory of the database servers', 'percent', hosts.map((h, i) => [h, wave(i + 3, 30 - 3 * i, 1, 0.5)])),
      ch('storage_disk', 'Disk of the database servers', 'percent', hosts.map((h, i) => [h, wave(i + 5, 24, 0.2, 0.1)])),
    ]
  } else {
    const svcs = kind === 'addons' ? [{ name: 'db' }] : (apps.find((a) => a.id === id)?.services ?? [{ name: 'web', domains: ['x'] }])
    const web = svcs.filter((v) => v.domains?.length)
    charts = [
      ch('cpu', 'CPU (of reserved)', 'percent', svcs.map((v, i) => [v.name, wave(i, 25 + 10 * i, 12, 10)])),
      ch('memory', 'Memory', 'bytes', svcs.map((v, i) => [v.name, wave(i + 2, 180e6 + 60e6 * i, 20e6, 10e6)])),
      ...(kind === 'apps' ? [ch('instances', 'Running instances', 'count', svcs.map((v) => [v.name, wave(0, v.count ?? 1, 0, 0)]))] : []),
      ch('restarts', 'Restarts', 'count', svcs.map((v) => [v.name, wave(0, 0, 0, 0)])),
    ]
    if (kind === 'apps' && web.length) charts.push(
      ch('requests', 'Requests', 'per_second', web.map((v, i) => [v.name, wave(i + 7, 40, 30, 10)])),
      ch('errors', 'Server errors (5xx)', 'per_second', web.map((v, i) => [v.name, wave(i + 1, 0.05, 0.04, 0.08)])),
      ch('latency', 'Latency (p95)', 'seconds', web.map((v, i) => [v.name, wave(i + 4, 0.08, 0.03, 0.04)])),
      ch('traffic_out', 'Traffic out', 'bytes_per_second', web.map((v, i) => [v.name, wave(i + 6, 9e5, 6e5, 2e5)])),
      ch('traffic_in', 'Traffic in', 'bytes_per_second', web.map((v, i) => [v.name, wave(i + 3, 4e4, 3e4, 1e4)])),
    )
  }
  return { range, start, end, step, charts }
}

const logLines = [
  'GET /healthz 200 0.4ms', 'GET / 200 18.2ms', 'GET /products/42 200 31.7ms', 'POST /cart 201 44.0ms',
  'GET /api/session 200 6.1ms', 'job ProcessOrder#9142 done in 212ms', 'WARN slow query 412ms: SELECT * FROM orders WHERE …',
  'GET /checkout 200 52.3ms', 'ERROR payment provider timeout after 5000ms (retry 1/3)', 'GET /static/app.css 304 0.2ms',
]
// JSON and logfmt lines as apps write them (the viewers parse them, #746);
// secrets come masked from the server as ••••KEY.
function structuredLine(i, t = Date.now()) {
  const ts = new Date(t).toISOString()
  return [
    JSON.stringify({ time: ts, level: 'info', msg: 'request served', method: 'GET', path: '/products/42', status: 200, duration_ms: 31.7, request_id: 'req-' + (9140 + i % 50) }),
    `time=${ts} level=warn msg="slow query" duration=412ms table=orders rows=1834`,
    JSON.stringify({ time: ts, level: 'error', msg: 'charge failed', error: 'payment provider timeout after 5000ms', attempt: 1 + i % 3, provider: { name: 'stripe', key: '••••STRIPE_KEY' } }),
  ][i % 3]
}
function logStream(signal, follow) {
  let i = 0
  const stamp = () => new Date().toISOString().slice(0, 23).replace('T', ' ')
  const next = () => (i % 4 === 3 ? structuredLine(i++) : `${stamp()} ${logLines[(i++) % logLines.length]}`)
  return new ReadableStream({
    start(ctl) {
      const e = new TextEncoder()
      for (let k = 0; k < 40; k++) ctl.enqueue(e.encode(`${next()}\n`))
      if (!follow) return ctl.close()
      const t = setInterval(() => ctl.enqueue(e.encode(`${next()}\n`)), 700)
      signal?.addEventListener('abort', () => { clearInterval(t); try { ctl.close() } catch {} })
    },
  })
}

// The public demo opens signed in (the empty cluster at the sign-in, as
// after an install); ?mock starts at the sign-in.
let signedIn = isDemo && !new URLSearchParams(location.search).has('fresh')
const channels = [
  { name: 'ops-slack', kind: 'slack', target: 'hooks.slack.com', interactive: true, interaction_path: '/hooks/slack/ops-slack', events: ['deploy_failed', 'build_failed', 'backup_failed', 'approval_requested'], projects: [],
    templates: { default: '{{.Icon}} *{{upper .Kind}}* {{.App}}\n{{.Message}}{{if .Link}}\n<{{.Link}}|Open in flotila>{{end}}', deploy_failed: ':rotating_light: Deploy of *{{.Name}}* failed in {{.Environment}}\n{{trunc 200 .Message}}' } },
  { name: 'shop-telegram', kind: 'telegram', target: 'chat -1001234567890', chat: '-1001234567890', events: ['deploy_failed', 'deploy_succeeded'], projects: ['shop'] },
  { name: 'ops-mail', kind: 'email', target: 'ops@example.com via smtp.example.com', host: 'smtp.example.com', port: 587, tls: 'starttls', user: 'flotila', from: 'flotila@example.com', to: ['ops@example.com'], events: ['backup_failed', 'drill_failed'], projects: [] },
  { name: 'oncall', kind: 'pagerduty', target: 'PagerDuty Events API', events: ['node_down', 'service_down'], projects: [] },
  { name: 'ops-phone', kind: 'pushover', target: 'Pushover user uQiRzp…', user: 'uQiRzpo4DXghDmr9QzzfQu27cmVRsG', retry: 60, expire: 3600, has_token: true, events: ['node_down', 'service_down', 'check_down'], projects: [] },
  { name: 'ops-matrix', kind: 'matrix', target: '!QtykxKocfZaZOUrTwp:matrix.example.org on matrix.example.org', url: 'https://matrix.example.org', chat: '!QtykxKocfZaZOUrTwp:matrix.example.org', has_token: true, events: ['deploy_failed', 'build_failed', 'node_down', 'service_down'], projects: ['shop'] },
  { name: 'ops-genie', kind: 'opsgenie', target: 'Opsgenie Alert API (EU)', region: 'eu', has_token: true, events: ['node_down', 'service_down', 'check_down', 'crash_loop', 'backup_failed'], projects: [] },
  { name: 'homelab', kind: 'gotify', target: '10.0.0.20:8080', url: 'http://10.0.0.20:8080', has_token: true, events: ['backup_failed', 'deploy_failed'], projects: [] },
]
// Message templates: a small stand-in for the server's text/template run
// over sample data (fields, upper/lower/trunc, if ... end), with its refusals.
const tmplFields = ['Kind', 'Severity', 'Project', 'Environment', 'App', 'Name', 'Message', 'Title', 'Text', 'Link', 'Time', 'Resolved', 'Rule', 'Icon']
const previewSent = {}
async function mockTemplatePreview(name, body) {
  const c = channels.find((x) => x.name === name)
  const kind = (!body.send && body.kind) || c?.kind
  if (body.send && !c) fail(404, 'save the channel before sending to it')
  const key = body.event || 'default'
  const ev = key === 'default' ? 'deploy_failed' : key
  const alert = ['node_down', 'service_down', 'crash_loop', 'memory_high', 'disk_high', 'error_rate', 'latency_high', 'check_down', 'cert_expiring'].includes(ev)
  const db = ev.startsWith('db_')
  const d = { Kind: ev, Severity: alert ? (['node_down', 'service_down', 'check_down'].includes(ev) ? 'critical' : 'warning') : ev.endsWith('succeeded') ? 'info' : 'error',
    Project: 'shop', Environment: 'production', App: `shop/production/${db ? 'pg' : 'web'}`, Name: db ? 'pg' : 'web',
    Message: alert ? '2 of 3 instances running for 5 minutes' : 'web: health check failing for 2 minutes (exit code 1)',
    Link: alert ? 'https://flotila.example.com/ack/0123456789abcdef' : 'https://flotila.example.com/#/events?project=shop', Time: new Date().toISOString().slice(0, 19) + 'Z', Resolved: false, Rule: alert ? ev : '' }
  const icon = ev.endsWith('succeeded') ? '✅' : alert ? '🚨' : '❌'
  d.Title = `${icon} flotila: ${ev.replace(/_/g, ' ')}: ${d.App}`
  d.Text = `${d.Title}\n${d.Message}`
  d.Icon = icon
  const src = body.template ?? c?.templates?.[key] ?? c?.templates?.default ?? ''
  if (src.length > 4096) fail(422, 'template: longer than 4096 bytes')
  const esc = (v) => (['slack', 'googlechat'].includes(kind) ? String(v).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;') : String(v))
  let text = d.Text, error = '', templated = false
  if (src.trim()) {
    try {
      const bad = src.match(/\{\{-?\s*(range|define|block|template|call|printf|html|js|urlquery|slice)\b/)
      if (bad) throw new Error(['range', 'define', 'block', 'template'].includes(bad[1]) ? `${bad[1]} is not allowed` : `function "${bad[1]}" is not allowed`)
      const val = (expr) => {
        const parts = expr.trim().split(/\s+/)
        const field = (f) => { if (!f.startsWith('.')) return f.replace(/^"|"$/g, ''); const k = f.slice(1); if (!(k in d)) throw new Error(`line 1: map has no entry for key "${k}"`); return d[k] }
        if (parts[0] === 'upper') return String(field(parts[1])).toUpperCase()
        if (parts[0] === 'lower') return String(field(parts[1])).toLowerCase()
        if (parts[0] === 'trunc') { const s = String(field(parts[2])), n = +parts[1]; return s.length > n ? s.slice(0, n - 1) + '…' : s }
        if (parts[0] === 'date') return d.Time.slice(11, 16)
        return field(parts[0])
      }
      text = src.replace(/\{\{if ([^}]+)\}\}([\s\S]*?)\{\{end\}\}/g, (_, cond, inner) => (val(cond) ? inner : ''))
        .replace(/\{\{-?\s*([^}]*?)\s*-?\}\}/g, (_, expr) => esc(val(expr))).trim()
      if (!text) throw new Error('the output is empty')
      templated = true
    } catch (e) { error = e.message; text = d.Text }
  }
  const [title, ...rest] = text.split('\n')
  if (body.send) {
    if (Date.now() - (previewSent[name] ?? 0) < 10000) fail(429, 'one preview send per channel every 10 seconds')
    previewSent[name] = Date.now()
    await wait(500)
  } else await wait(150)
  return { event: ev, kind, text, title, body: rest.join('\n'), templated, ...(error ? { error } : {}), ...(body.send ? { sent: true } : {}) }
}

// Central logs: lines made up from the apps' services, filtered like the server.
function mockLine(a, t, i) {
  const sv = a.services?.[i % (a.services?.length || 1)]?.name ?? a.name
  const j = (i * 7 + a.name.length) % (logLines.length + 3)
  const msg = j < logLines.length ? logLines[j] : structuredLine(j, t)
  const level = /^ERROR|"level":"error"/.test(msg) ? 'error' : /^WARN|level=warn/.test(msg) ? 'warn' : 'info'
  return { time: new Date(t).toISOString(), message: msg.replace(/^(ERROR|WARN) /, ''), level, stream: level === 'info' ? 'stdout' : 'stderr',
    project: a.project, environment: a.environment, app: a.name, service: sv, task: 'app', job: a.id, namespace: 'default', alloc: 'a1b2c3d4', node: 'fsn1-1',
    ...(sv === 'web' && i % 3 === 0 ? { trace_id: mockTraceId(Math.floor(t / 4000)) } : {}) }
}

// ---- traces: generated from the trace ID, so a list row and its detail agree ----
function mockHex(seed, len) {
  let s = '', x = (seed >>> 0) || 1
  while (s.length < len) { x = (Math.imul(x, 1103515245) + 12345) >>> 0; s += (x >>> 8).toString(16).padStart(6, '0') }
  return s.slice(0, len)
}
const mockTraceId = (n) => mockHex(n * 7919 + 17, 8) + mockHex(n, 24)
function mockTrace(id, startMs) {
  let x = parseInt(id.slice(0, 8), 16) || 1
  const rnd = () => ((x = (Math.imul(x, 1103515245) + 12345) >>> 0) % 10000) / 10000
  const web = apps.filter((a) => a.services?.some((s) => s.name === 'web'))
  const a = web[Math.floor(rnd() * web.length)] ?? apps[0]
  const route = ['GET /api/orders', 'POST /api/checkout', 'GET /products/:id', 'GET /', 'POST /api/login'][Math.floor(rnd() * 5)]
  const fail = rnd() < 0.15
  const res = (name, svc = 'web') => ({ 'service.name': svc === 'web' ? name : `${name}-${svc}`, 'flotila.project': a.project, 'flotila.environment': a.environment, 'flotila.app': name, 'flotila.service': svc, 'deployment.environment.name': a.environment, 'telemetry.sdk.language': 'nodejs' })
  const spans = []
  const add = (name, parent, off, dur, extra = {}) => {
    const s = { span_id: mockHex(x + spans.length * 31, 16), parent_id: parent?.span_id, name, service: res(a.name)['service.name'], kind: 'internal', offset_ms: +off.toFixed(2), duration_ms: +dur.toFixed(2),
      start: new Date(startMs + off).toISOString(), project: a.project, app: a.name, resource: res(a.name), ...extra }
    spans.push(s); return s
  }
  const total = 20 + rnd() * 380
  const root = add(route, null, 0, total, { kind: 'server', attributes: { 'http.request.method': route.split(' ')[0], 'http.route': route.split(' ')[1], 'http.response.status_code': fail ? '500' : '200', 'url.scheme': 'https' }, error: fail, status_message: fail ? 'upstream payments timed out' : undefined })
  const mw = add('middleware - auth', root, 0.4, 1.5 + rnd() * 3)
  add('redis GET session', mw, 0.8, 0.6 + rnd(), { kind: 'client', attributes: { 'db.system': 'redis', 'db.operation': 'GET' } })
  let off = 6
  for (let k = 0, n = 1 + Math.floor(rnd() * 4); k < n; k++) {
    const d = 2 + rnd() * (total / 6)
    add(['SELECT orders', 'SELECT products', 'UPDATE carts', 'INSERT events'][k % 4], root, off, d, { kind: 'client', attributes: { 'db.system': 'postgresql', 'db.statement': 'SELECT * FROM orders WHERE customer_id = $1 LIMIT 50', 'server.address': 'db.internal' } })
    off += d + 1
  }
  if (route.startsWith('POST')) {
    const call = add('POST payments/charge', root, off, Math.min(total - off - 2, 60 + rnd() * 120), { kind: 'client', error: fail, attributes: { 'http.request.method': 'POST', 'url.full': 'http://payments.internal/charge' } })
    const srv = add('POST /charge', call, off + 2, Math.max(call.duration_ms - 4, 1), { kind: 'server', service: res('payments')['service.name'], app: 'payments', resource: res('payments'), error: fail, status_message: fail ? 'context deadline exceeded' : undefined })
    add('stripe.charges.create', srv, off + 5, Math.max(srv.duration_ms - 8, 1), { kind: 'client', service: srv.service, app: 'payments', resource: srv.resource, error: fail })
  }
  return { trace_id: id, start: new Date(startMs).toISOString(), duration_ms: +total.toFixed(2), spans, truncated: false, app: a }
}
// The control plane's own traces (admins): API requests and loop runs with
// their Nomad calls, one every 6 s; IDs start with "f1".
const mockCpTraceId = (n) => 'f1' + mockHex(n * 104729 + 3, 30)
const mockCpFails = (id) => parseInt(id.slice(2, 4), 16) % 6 === 0
function mockCpTrace(id, startMs) {
  let x = parseInt(id.slice(2, 10), 16) || 1
  const rnd = () => ((x = (Math.imul(x, 1103515245) + 12345) >>> 0) % 10000) / 10000
  const fail = mockCpFails(id)
  const res = { 'service.name': 'flotila', 'service.version': '0.55.0', 'service.instance.id': '3f9c1a2b', 'flotila.component': 'control-plane' }
  const spans = []
  const add = (name, parent, off, dur, extra = {}) => {
    const sp = { span_id: mockHex(x + spans.length * 37, 16), parent_id: parent?.span_id, name, service: 'flotila', kind: 'client', offset_ms: +off.toFixed(2), duration_ms: +dur.toFixed(2),
      start: new Date(startMs + off).toISOString(), resource: res, ...extra }
    spans.push(sp); return sp
  }
  const loops = ['rollouts', 'notify', 'uptime', 'reconcile', 'schedules']
  const routes = ['GET /api/apps', 'GET /api/apps/{id}', 'PUT /api/apps/{id}', 'GET /api/projects', 'POST /api/apps/{id}/builds']
  const isLoop = !fail && rnd() < 0.35
  const nomad = isLoop
    ? ['GET /v1/var/flotila/lease/{path}', 'PUT /v1/var/flotila/lease/{path}', 'GET /v1/vars', 'GET /v1/jobs']
    : ['GET /v1/var/flotila/sessions/{path}', 'GET /v1/var/flotila/apps/{path}', 'GET /v1/var/nomad/jobs/{path}', 'GET /v1/job/{id}', 'GET /v1/job/{id}/allocations']
  const total = fail ? 3000 + rnd() * 2000 : 8 + rnd() * 140
  let root
  if (isLoop) {
    const l = loops[Math.floor(rnd() * loops.length)]
    root = add(`loop ${l}`, null, 0, total, { kind: 'internal', attributes: { 'flotila.loop': l, 'flotila.lease': l, 'flotila.leases_held': '1' } })
  } else {
    const r = fail ? 'PUT /api/apps/{id}' : routes[Math.floor(rnd() * routes.length)]
    root = add(r, null, 0, total, { kind: 'server', error: fail, status_message: fail ? 'HTTP 500' : undefined,
      attributes: { 'http.request.method': r.split(' ')[0], 'http.route': r, 'http.response.status_code': fail ? '500' : '200', 'flotila.user_kind': 'session' } })
  }
  let off = 0.5
  for (const [k, n] of nomad.entries()) {
    const d = fail && k === nomad.length - 1 ? total - off - 1 : 0.4 + rnd() * Math.min(total / 8, 12)
    const err = fail && k === nomad.length - 1
    add(`${n.split(' ')[0]} ${n.split(' ')[1]}`, root, off, d, { attributes: { 'http.request.method': n.split(' ')[0], 'url.template': n.split(' ')[1], 'peer.service': 'nomad', 'http.response.status_code': err ? '500' : '200' }, error: err, status_message: err ? 'HTTP 500' : undefined })
    off += d + 0.3
    if (off > total - 2) break
  }
  return { trace_id: id, start: new Date(startMs).toISOString(), duration_ms: +total.toFixed(2), spans, truncated: false }
}
// mockFailTrace: a failed control plane trace to link from ?mock&fail errors.
function mockFailTrace() {
  for (let n = Math.floor(Date.now() / 6000); ; n--) if (mockCpFails(mockCpTraceId(n))) return mockCpTraceId(n)
}
function searchCpTracesMock(q, start, end, limit) {
  const out = []
  for (let n = Math.floor((end - 1) / 6000); n * 6000 > start && out.length < limit && out.length < 400; n--) {
    const t = mockCpTrace(mockCpTraceId(n), n * 6000), r = t.spans[0]
    if (q.get('errors') === 'true' && !t.spans.some((s) => s.error)) continue
    if (q.get('min_ms') && !t.spans.some((s) => s.duration_ms >= +q.get('min_ms'))) continue
    if (q.get('name') && !t.spans.some((s) => s.name.toLowerCase().includes(q.get('name').toLowerCase()))) continue
    out.push({ trace_id: t.trace_id, start: t.start, duration_ms: t.duration_ms, spans: t.spans.length, errors: t.spans.filter((s) => s.error).length, services: 1, root: r.name, root_service: 'flotila' })
  }
  return { traces: out, more: out.length === limit }
}
function searchTracesMock(q) {
  const ranges = { '15m': 900e3, '1h': 3600e3, '6h': 21600e3, '24h': 86400e3, '7d': 604800e3 }
  const end = q.get('before') ? Date.parse(q.get('before')) : Date.now(), start = end - (ranges[q.get('range') ?? '1h'] ?? 3600e3)
  const limit = +(q.get('limit') ?? 50), out = []
  if (q.get('control_plane') === 'true') {
    if (me.role !== 'admin') fail(422, "control_plane: the control plane's traces are for admins")
    return searchCpTracesMock(q, start, end, limit)
  }
  for (let n = Math.floor((end - 1) / 4000); n * 4000 > start && out.length < limit && out.length < 400; n--) {
    const t = mockTrace(mockTraceId(n), n * 4000), a = t.app, r = t.spans[0]
    if ((q.get('project') && a.project !== q.get('project')) || (q.get('environment') && a.environment !== q.get('environment')) || (q.get('app') && a.name !== q.get('app'))) continue
    if (q.get('errors') === 'true' && !t.spans.some((s) => s.error)) continue
    if (q.get('min_ms') && !t.spans.some((s) => s.duration_ms >= +q.get('min_ms'))) continue
    if (q.get('name') && !t.spans.some((s) => s.name.toLowerCase().includes(q.get('name').toLowerCase()))) continue
    out.push({ trace_id: t.trace_id, start: t.start, duration_ms: t.duration_ms, spans: t.spans.length, errors: t.spans.filter((s) => s.error).length,
      services: new Set(t.spans.map((s) => s.service)).size, root: r.name, root_service: r.service, project: a.project, environment: a.environment, app: a.name })
  }
  return { traces: out, more: out.length === limit }
}
function logMatch(e, q) {
  const lv = { error: ['error'], warn: ['warn', 'error'], info: ['info', 'warn', 'error'] }[q.get('level')]
  return (!q.get('project') || e.project === q.get('project')) && (!q.get('environment') || e.environment === q.get('environment')) &&
    (!q.get('app') || e.app === q.get('app')) && (!q.get('service') || e.service === q.get('service')) && (!lv || lv.includes(e.level)) &&
    (!q.get('q') || e.message.toLowerCase().includes(q.get('q').toLowerCase())) && (!q.get('trace') || e.trace_id === q.get('trace'))
}
// Lines sit on a 2.3 s grid, so a line found by one search is found again
// by the context around it (before=/after=, #746).
function searchLogsMock(q) {
  const ranges = { '15m': 900e3, '1h': 3600e3, '6h': 21600e3, '24h': 86400e3, '7d': 604800e3 }
  const d = ranges[q.get('range') ?? '1h'] ?? 3600e3, step = 2300
  const limit = +(q.get('limit') ?? 200), out = [], all = [...apps, ...dbs]
  const line = (k) => mockLine(all[k % all.length], k * step, k)
  if (q.get('after')) {
    const from = Date.parse(q.get('after')), to = Math.min(from + d, Date.now())
    for (let k = Math.ceil(from / step), n = 0; k * step < to && out.length < limit && n < 20000; k++, n++) {
      const e = line(k)
      if (logMatch(e, q)) out.push(e)
    }
    return { entries: out.reverse(), more: out.length === limit }
  }
  const end = q.get('before') ? Date.parse(q.get('before')) : Date.now(), start = end - d
  for (let k = Math.ceil(end / step) - 1, n = 0; k * step > start && out.length < limit && n < 20000; k--, n++) {
    const e = line(k)
    if (logMatch(e, q)) out.push(e)
  }
  return { entries: out, more: out.length === limit }
}
function tailLogsMock(q, signal) {
  let i = 0, timer
  const all = [...apps, ...dbs], enc = new TextEncoder()
  return new Response(new ReadableStream({
    start(c) {
      timer = setInterval(() => {
        const e = mockLine(all[i % all.length], Date.now(), i++)
        if (logMatch(e, q)) c.enqueue(enc.encode(JSON.stringify(e) + '\n'))
      }, 700)
      signal?.addEventListener('abort', () => { clearInterval(timer); try { c.close() } catch {} })
    },
    cancel() { clearInterval(timer) },
  }))
}

// Saved log searches: the user's own and the shared ones of a project.
const logSearches = [
  { id: 'a1b2c3d4e5f6', name: 'Checkout errors', shared: true, owner: 'jana', project: 'shop', environment: 'production', app: 'api', level: 'error', range: '6h', created: new Date(Date.now() - 9 * 86400e3).toISOString(), by: 'jana' },
  { id: 'b2c3d4e5f6a1', name: 'Timeouts anywhere', owner: 'peter', q: 'timeout', range: '24h', created: new Date(Date.now() - 2 * 86400e3).toISOString(), by: 'peter' },
  { id: 'c3d4e5f6a1b2', name: 'Platform warnings', owner: 'peter', scope: 'platform', level: 'warn', created: new Date(Date.now() - 86400e3).toISOString(), by: 'peter' },
]
function logSearchQuery(ls) {
  const q = (v) => JSON.stringify(v)
  const parts = [ls.scope === 'platform' ? 'namespace:="flotila-system"' : ls.scope === 'all' ? '!namespace:="flotila-recordings"' : 'namespace:="default"']
  for (const [k, f] of [['project', 'project'], ['environment', 'environment'], ['app', 'app'], ['service', 'group']]) if (ls[k]) parts.push(`${f}:=${q(ls[k])}`)
  if (ls.trace) parts.push(`trace_id:=${q(ls.trace)}`)
  if (ls.level) parts.push(`level:in(${{ error: ['error'], warn: ['warn', 'error'], info: ['info', 'warn', 'error'] }[ls.level].map(q).join(',')})`)
  if (ls.q) parts.push(`i(${q(ls.q)})`)
  return parts.join(' ')
}
const logSearchView = (ls) => ({ ...structuredClone(ls), query: logSearchQuery(ls) })
function logSearchesMock(method, path, url, body) {
  if (path === '/api/logs/searches' && method === 'GET') {
    const p = url.searchParams.get('project')
    return { searches: logSearches.filter((x) => !p || x.project === p).map(logSearchView).sort((a, b) => a.name.localeCompare(b.name)) }
  }
  if (path === '/api/logs/searches' && method === 'POST') {
    const ls = { ...body, name: (body.name ?? '').trim() }
    if (!ls.name || ls.name.length > 60) fail(422, 'name: 1 to 60 characters')
    if (ls.shared && !ls.project) fail(422, 'a shared search needs its project')
    if (ls.shared && ls.scope && ls.scope !== 'apps') fail(422, "a shared search is about its project's apps (scope apps)")
    if (ls.scope === 'apps') delete ls.scope
    const i = logSearches.findIndex((x) => !!x.shared === !!ls.shared && (!ls.shared || x.project === ls.project) && x.name.toLowerCase() === ls.name.toLowerCase())
    const now = new Date().toISOString()
    if (i >= 0) { logSearches[i] = { ...ls, id: logSearches[i].id, owner: logSearches[i].owner, created: logSearches[i].created, by: me.name }; return logSearchView(logSearches[i]) }
    const n = { ...ls, id: Math.random().toString(16).slice(2, 14), owner: me.name, created: now, by: me.name }
    logSearches.push(n)
    return logSearchView(n)
  }
  let m
  if ((m = path.match(/^\/api\/logs\/searches\/([^/]+)$/)) && method === 'DELETE') {
    const i = logSearches.findIndex((x) => x.id === m[1])
    if (i < 0) fail(404, 'no such saved search')
    logSearches.splice(i, 1)
    return null
  }
  if ((m = path.match(/^\/api\/logs\/searches\/([^/]+)\/alert$/)) && method === 'POST') {
    const ls = logSearches.find((x) => x.id === m[1])
    if (!ls) fail(404, 'no such saved search')
    if (ls.scope) fail(422, 'only searches of apps (scope apps) become alert rules')
    if (!ls.q && !ls.level) fail(422, 'log: a text or a level, or every line would count')
    if (!/^[a-z][a-z0-9_-]{0,39}$/.test(body.name ?? '')) fail(422, 'name: lowercase letters, digits, dashes and underscores, starting with a letter')
    if (alertRules.some((r) => r.name === body.name)) fail(409, `alert rule "${body.name}" exists`)
    const window = body.window_seconds || ({ '15m': 900, '1h': 3600, '6h': 21600, '24h': 86400 }[ls.range] ?? 300)
    const r = { name: body.name, kind: 'log_match', threshold: body.threshold || 1, for_seconds: 0, project: ls.project, environment: ls.environment, app: ls.app,
      log: { text: ls.q, level: ls.level, service: ls.service, window_seconds: window } }
    alertRules.push(r)
    return r
  }
  return undefined
}

// Alerts: kinds and built-in rules as the server has them.
const alertKinds = [
  { kind: 'node_down', title: 'Node down', default_for_seconds: 60, scoped: false, metrics: false, help: 'A node stops responding (not a drained one: that is a planned removal).' },
  { kind: 'service_down', title: 'Service down', default_for_seconds: 180, scoped: true, metrics: false, help: 'A service of an app or database runs fewer instances than it should.' },
  { kind: 'crash_loop', title: 'Crash loop', unit: 'count', default_threshold: 3, default_for_seconds: 0, scoped: true, metrics: false, help: 'Restarts and failed instances of a service in the last 15 minutes.' },
  { kind: 'memory_high', title: 'Memory high', unit: 'percent', default_threshold: 90, default_for_seconds: 300, scoped: true, metrics: true, help: "Memory use of a service's instance, of its reserved memory (above 100% it is killed)." },
  { kind: 'disk_high', title: 'Disk high', unit: 'percent', default_threshold: 90, default_for_seconds: 300, scoped: false, metrics: true, help: 'How full a disk of a node is.' },
  { kind: 'error_rate', title: 'Error rate', unit: 'percent', default_threshold: 5, default_for_seconds: 300, scoped: true, metrics: true, help: "Share of the requests to a service's domains answered with 5xx at the edge, over 5 minutes (at least one request a minute)." },
  { kind: 'latency_high', title: 'Latency high', unit: 'ms', default_threshold: 2000, default_for_seconds: 300, scoped: true, metrics: true, help: '95th percentile response time of a service at the edge, over 5 minutes.' },
  { kind: 'check_down', title: 'Check down', unit: 'count', default_threshold: 2, default_for_seconds: 0, scoped: true, metrics: false, help: "Consecutive failed runs of an uptime check (scope: its project; app is the check's name)." },
  { kind: 'cert_expiring', title: 'Certificate expiring', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: true, metrics: false, help: "A TLS certificate runs out: an https uptime check's within the check's cert_expiry_days (14 by default; once per certificate, resolved when a renewed one is seen; app is the check's name), or an uploaded certificate (the project's Certificates card) within 14 days, which does not renew like the edge's ACME certificates; also once expired." },
  { kind: 'slo_fast_burn', title: 'SLO fast burn', unit: 'burn', default_threshold: 14.4, default_for_seconds: 0, scoped: true, metrics: true, help: 'A service with objectives (slo) uses its error budget this many times as fast as allowed, over both 1 hour and 5 minutes: 14.4 spends 2% of a 30-day budget in an hour.' },
  { kind: 'slo_slow_burn', title: 'SLO slow burn', unit: 'burn', default_threshold: 6, default_for_seconds: 0, scoped: true, metrics: true, help: 'Like the fast burn over 6 hours and 30 minutes: 6 spends 5% of a 30-day budget in 6 hours.' },
  { kind: 'budget', title: 'Cost budget', unit: '', default_threshold: 0, default_for_seconds: 900, scoped: true, metrics: false, help: "A project's or environment's monthly cost forecast reaches a threshold of its budget (the project's budget sets the thresholds, 80% and 100% by default)." },
  { kind: 'cost_anomaly', title: 'Cost anomaly', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: true, metrics: false, help: "The cost of a project, app or database in the last 24 hours is more than 1.5 times the median of the 14 days before and at least the project's costs.anomalies.min_daily more." },
  { kind: 'quota_exceeded', title: 'Quota exceeded', unit: 'percent', default_threshold: 100, default_for_seconds: 0, scoped: true, metrics: false, help: "How full a project's volume size quota (volume_gb) is, of the volumes' sizes measured every hour; at 100% new volumes are refused. A rule at 90 warns before." },
  { kind: 'volume_high', title: 'Volume high', unit: 'GB', default_threshold: 50, default_for_seconds: 0, scoped: true, metrics: false, help: "Size of an app's or database's volume, measured every hour; with growth: what it grew by a day (over up to a week)." },
  { kind: 'db_wraparound', title: 'Transaction ID wraparound', unit: 'percent', default_threshold: 50, default_for_seconds: 0, scoped: true, metrics: false, help: "How far a postgres database's oldest unfrozen transaction ID is on the way to wraparound (2^31 transactions), measured every 10 minutes; postgres stops accepting writes near 100%. VACUUM freezes old rows and brings it down." },
  { kind: 'db_connections', title: 'Database connections', unit: 'percent', default_threshold: 80, default_for_seconds: 300, scoped: true, metrics: false, help: 'Client connections of a postgres, mysql or mariadb database, of its max_connections, measured every minute; at 100% new connections are refused.' },
  { kind: 'db_long_transaction', title: 'Long transaction', unit: 's', default_threshold: 1800, default_for_seconds: 0, scoped: true, metrics: false, help: "Age of the oldest open transaction or running statement of a client in a postgres, mysql or mariadb database (backups' dumps left out), measured every minute; it holds locks and keeps old row versions from being cleaned up." },
  { kind: 'db_replication_lag', title: 'Replication lag', unit: 's', default_threshold: 60, default_for_seconds: 120, scoped: true, metrics: false, help: 'How far a replica of a postgres, mysql or mariadb database with replicas is behind its primary, measured every minute; a replica that stopped replicating is over any threshold.' },
  { kind: 'cron_missed', title: 'Cron run missed', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: true, metrics: false, help: 'A cron entry with a grace started no run within its grace after a scheduled time (suspended entries and paused apps are not judged; resolved by the next run).' },
  { kind: 'backup_anomaly', title: 'Backup anomaly', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: true, metrics: false, help: "A database's or app's newest backup is much smaller (shrink_percent, 50 by default) or slower (slow_factor, 3 times by default) than the median of the 7 before it, or the last backups failed in a row (failures, 3 by default)." },
  { kind: 'cron_slow', title: 'Cron run slow', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: true, metrics: false, help: 'The newest run of a cron entry with a max_duration takes, or took, longer than that (resolved by the next run within it).' },
  { kind: 'backup_check_failed', title: 'Backup repository check failed', unit: '', default_threshold: 0, default_for_seconds: 0, scoped: false, metrics: false, help: 'The newest check of a backup repository (restic check reading a share of the data, weekly by default) failed: backups in it may not restore (resolved by a check that succeeds).' },
  { kind: 'dns_record_failed', title: 'DNS record failed', unit: '', default_threshold: 0, default_for_seconds: 600, scoped: true, metrics: false, help: 'A domain of a project with managed DNS records has A records flotila did not create (it never touches them), or the DNS provider refused a change for longer than the rule\'s time (app is the domain\'s app; resolved when the name is in sync or no longer managed).' },
  { kind: 'capacity_low', title: 'Pool capacity low', unit: 'percent', default_threshold: 85, default_for_seconds: 900, scoped: false, metrics: false, help: "How much of a node pool's CPU or memory (the higher) its instances reserve, of its ready, eligible nodes; new deploys stop fitting near 100%. A pool an autoscaling group can still grow is left out." },
  { kind: 'storage_down', title: 'Shared storage down', default_for_seconds: 60, scoped: false, metrics: false, help: "Apps cannot read or save files in their shared volumes: the metadata database has no primary, the S3 bucket does not answer, or a database server's disk is full." },
  { kind: 'storage_degraded', title: 'Shared storage degraded', default_for_seconds: 300, scoped: false, metrics: false, help: "Shared storage works with less behind it: the standby database is missing, a database server does not report or its disk fills up, a node cannot mount volumes, a volume waits for another node, or the backup or the copy of the files is late." },
  { kind: 'log_match', title: 'Log lines', unit: 'count', default_threshold: 1, default_for_seconds: 0, scoped: true, metrics: false, help: 'Log lines of apps and databases matching the rule\'s text, level and service within its window, in central logs (each rule counts its own lines; no built-in rule).' },
  { kind: 'metric', title: 'App metric', unit: 'value', default_for_seconds: 300, scoped: true, metrics: true, help: "A value of an app's own metrics (a service's metrics endpoint): a metric with a function (rate, avg, sum, max, min, histogram_quantile) over a window, at or above the threshold, or below it (each rule reads its app's series; no built-in rule)." },
]
const alertRules = [
  { name: 'shop-latency', kind: 'latency_high', threshold: 800, for_seconds: 600, project: 'shop', environment: 'production', channels: ['ops-slack'], escalation: 'shop--urgent', runbook: 'notes#when-it-is-slow' },
  { name: 'memory_high', kind: 'memory_high', threshold: 85, for_seconds: 300 },
  { name: 'shop-volume-growth', kind: 'volume_high', threshold: 2, growth: true, for_seconds: 0, project: 'shop' },
  { name: 'shop-queue-backlog', kind: 'metric', threshold: 500, for_seconds: 600, project: 'shop', environment: 'production', app: 'web', metric: { metric: 'queue_depth', func: 'max', service: 'worker', by: 'queue' }, channels: ['ops-slack'] },
  { name: 'shop-payment-errors', kind: 'log_match', threshold: 5, for_seconds: 0, project: 'shop', environment: 'production', app: 'api', log: { text: 'payment declined', level: 'error', window_seconds: 600 }, channels: ['ops-slack'] },
]
// On-call: one schedule and policy in shop, one open incident, the
// signed-in user's contact methods. on_call and shifts are computed like
// the server does (layers, last one wins; overrides first).
const weekStart = (() => { const d = new Date(); d.setUTCHours(9, 0, 0, 0); d.setUTCDate(d.getUTCDate() - ((d.getUTCDay() + 6) % 7)); return d.toISOString() })()
const oncallSchedules = [
  { id: 'shop--primary', project: 'shop', name: 'primary', time_zone: 'Europe/Bratislava',
    layers: [{ name: 'weekly', users: ['peter', 'eva'], start: weekStart, rotation_days: 7 }],
    overrides: [{ user: 'eva', from: new Date(Date.now() + 2 * 86400e3).toISOString(), until: new Date(Date.now() + 2.5 * 86400e3).toISOString(), by: 'peter' }] },
]
const oncallPolicies = [
  { id: 'shop--urgent', project: 'shop', name: 'urgent', repeat: 1, levels: [
    { delay_minutes: 0, targets: [{ type: 'schedule', name: 'shop--primary' }] },
    { delay_minutes: 15, targets: [{ type: 'user', name: 'eva' }, { type: 'channel', name: 'ops-slack' }] },
  ] },
]
const oncallIncidents = [
  { id: 'shop--inc-7f3a91c2', project: 'shop', policy: 'shop--urgent', alert_key: 'latency_high/shop--production--web#shop-latency', rule: 'shop-latency', event: 'latency_high',
    name: 'shop--production--web', detail: 'p95 latency 1240 ms (threshold 800 ms) for 10 min', runbook: '#/apps/shop--production--web?note=when-it-is-slow', started: new Date(Date.now() - 7 * 60e3).toISOString(), level: 0, round: 0,
    next_at: new Date(Date.now() + 8 * 60e3).toISOString(), paged: [{ type: 'user', name: 'peter' }],
    log: [{ time: new Date(Date.now() - 7 * 60e3).toISOString(), kind: 'opened', by: 'rule shop-latency', text: 'opened by rule shop-latency' },
      { time: new Date(Date.now() - 7 * 60e3).toISOString(), kind: 'page', level: 1, target: 'peter', method: 'slack', result: 'sent', text: 'paged user peter' },
      { time: new Date(Date.now() - 7 * 60e3).toISOString(), kind: 'page', level: 1, target: 'peter', method: 'email', result: 'dial tcp: i/o timeout', text: 'paged user peter' },
      { time: new Date(Date.now() - 7 * 60e3).toISOString(), kind: 'page', level: 1, text: 'level 1 paged: peter' }] },
  { id: 'shop--inc-1c09d4e8', project: 'shop', policy: 'shop--urgent', alert_key: 'service_down/shop--production--worker#service_down', rule: 'service_down', event: 'service_down',
    name: 'shop--production--worker', detail: '0 of 2 instances running', runbook: 'https://flotila.dev/guide/runbooks#service-down', started: new Date(Date.now() - 3 * 86400e3).toISOString(), level: 0, round: 0,
    acked: new Date(Date.now() - 3 * 86400e3 + 120e3).toISOString(), acked_by: 'eva', resolved: new Date(Date.now() - 3 * 86400e3 + 900e3).toISOString(), paged: [{ type: 'user', name: 'eva' }],
    postmortem: 'published',
    log: [{ time: new Date(Date.now() - 3 * 86400e3).toISOString(), kind: 'opened', by: 'rule service_down', text: 'opened by rule service_down' },
      { time: new Date(Date.now() - 3 * 86400e3).toISOString(), kind: 'page', level: 1, target: 'eva', method: 'telegram', result: 'sent', text: 'paged user eva' },
      { time: new Date(Date.now() - 3 * 86400e3).toISOString(), kind: 'page', level: 1, text: 'level 1 paged: eva' },
      { time: new Date(Date.now() - 3 * 86400e3 + 120e3).toISOString(), kind: 'ack', by: 'eva', text: 'acknowledged by eva' },
      { time: new Date(Date.now() - 3 * 86400e3 + 300e3).toISOString(), kind: 'note', by: 'eva', text: 'The worker OOMs on the nightly export; raised memory to 512 MB.' },
      { time: new Date(Date.now() - 3 * 86400e3 + 900e3).toISOString(), kind: 'resolved', text: 'resolved: the alert cleared' },
      { time: new Date(Date.now() - 2 * 86400e3).toISOString(), kind: 'postmortem', by: 'peter', text: 'postmortem started (draft)' },
      { time: new Date(Date.now() - 2 * 86400e3 + 3600e3).toISOString(), kind: 'postmortem', by: 'peter', text: 'postmortem published to status page shop' }] },
]
let oncallSettings = { public_url: '' }
// Inbound alert endpoints: an Alertmanager one with two payloads, the
// incident it opened among oncallIncidents.
const amBody = JSON.stringify({ version: '4', status: 'firing', receiver: 'flotila', alerts: [{ status: 'firing', fingerprint: '5e1b0c7d9a2f',
  labels: { alertname: 'PostgresReplicationLag', severity: 'critical', instance: 'pg-2' }, annotations: { summary: 'replica pg-2 is 94 s behind' } }] }, null, 2)
const inboundEndpoints = [
  { id: 'shop--prometheus', project: 'shop', name: 'prometheus', format: 'alertmanager', policy: 'shop--urgent', created: new Date(Date.now() - 20 * 86400e3).toISOString(), by: 'peter',
    last_used: new Date(Date.now() - 25 * 60e3).toISOString(), last_status: 202,
    recent: [
      { time: new Date(Date.now() - 25 * 60e3).toISOString(), alerts: 1, firing: 1, resolved: 0, opened: 1, body: amBody },
      { time: new Date(Date.now() - 2 * 86400e3).toISOString(), alerts: 2, firing: 0, resolved: 2, closed: 2, body: amBody.replaceAll('firing', 'resolved') },
    ] },
]
oncallIncidents.unshift({ id: 'shop--inc-b2d4e6f8', project: 'shop', policy: 'shop--urgent', alert_key: 'inbound:shop--prometheus:5e1b0c7d9a2f', event: 'inbound_alert',
  name: 'PostgresReplicationLag', detail: 'replica pg-2 is 94 s behind\nseverity: critical\nlabels: instance=pg-2\nhttp://prometheus:9090/graph\nfrom shop--prometheus',
  source: 'shop--prometheus', severity: 'critical', url: 'http://prometheus:9090/graph', labels: { alertname: 'PostgresReplicationLag', severity: 'critical', instance: 'pg-2' },
  started: new Date(Date.now() - 25 * 60e3).toISOString(), level: 0, round: 0, acked: new Date(Date.now() - 20 * 60e3).toISOString(), acked_by: 'peter', paged: [{ type: 'user', name: 'peter' }],
  log: [{ time: new Date(Date.now() - 25 * 60e3).toISOString(), kind: 'opened', by: 'shop--prometheus', text: 'opened by shop--prometheus' },
    { time: new Date(Date.now() - 25 * 60e3).toISOString(), kind: 'page', level: 1, target: 'peter', method: 'slack', result: 'sent', text: 'paged user peter' },
    { time: new Date(Date.now() - 25 * 60e3).toISOString(), kind: 'page', level: 1, text: 'level 1 paged: peter' },
    { time: new Date(Date.now() - 22 * 60e3).toISOString(), kind: 'update', by: 'shop--prometheus', text: 'updated by shop--prometheus (severity critical): replica pg-2 is 94 s behind' },
    { time: new Date(Date.now() - 20 * 60e3).toISOString(), kind: 'ack', by: 'peter', text: 'acknowledged by peter' }] })
// Older resolved incidents (the Incidents page: pages, MTTA/MTTR).
for (let i = 0; i < 32; i++) {
  const started = Date.now() - (4 + i * 2.6) * 86400e3, project = i % 3 ? 'shop' : 'blog'
  const ack = (2 + (i * 7) % 11) * 60e3, res = ack + (10 + (i * 13) % 50) * 60e3
  oncallIncidents.push({ id: `${project}--inc-${(0x3a00f0 + i * 7919).toString(16).padStart(8, '0')}`, project, policy: `${project}--urgent`,
    alert_key: `check_down/${project}--api#${i}`, rule: 'check_down', event: 'check_down', name: `${project}--api`, detail: 'HTTP 502 from /healthz for 3 min',
    started: new Date(started).toISOString(), level: 0, round: 0, acked: new Date(started + ack).toISOString(), acked_by: i % 2 ? 'eva' : 'peter',
    resolved: new Date(started + res).toISOString(), paged: [{ type: 'user', name: 'peter' }],
    log: [{ time: new Date(started).toISOString(), kind: 'opened', by: 'rule check_down', text: 'opened by rule check_down' },
      { time: new Date(started + ack).toISOString(), kind: 'ack', by: i % 2 ? 'eva' : 'peter', text: `acknowledged by ${i % 2 ? 'eva' : 'peter'}` },
      { time: new Date(started + res).toISOString(), kind: 'resolved', text: 'resolved: the alert cleared' }] })
}
const postmortems = {
  'shop--inc-1c09d4e8': { incident: 'shop--inc-1c09d4e8', project: 'shop', status: 'published', author: 'peter', updated: new Date(Date.now() - 2 * 86400e3 + 3600e3).toISOString(),
    summary: 'The **worker** ran out of memory during the nightly export and stopped processing orders for 15 minutes.',
    impact: '- About 120 orders waited up to 15 minutes for confirmation emails\n- No orders were lost',
    root_cause: '## What happened\nThe export loads every order of the day into memory. Black Friday tripled the volume; the task hit its `256 MB` limit and was killed.\n\nSee the [memory chart](https://grafana.example.com/d/worker).',
    action_items: [{ text: 'Stream the export instead of loading it whole', owner: 'eva', done: false }, { text: 'Raise the worker memory to 512 MB', owner: 'eva', done: true },
      { text: 'Add a memory_high alert rule with escalation for the worker', owner: 'peter', done: false }],
    published: { page: 'shop', incident: 'f6e5d4c3b2a1', update: new Date(Date.now() - 2 * 86400e3 + 3600e3).toISOString(), by: 'peter' } },
}
// The signed-in user's calendar feed: made ten days ago (its URL is not
// shown again).
let myCalFeed = { enabled: true, created: new Date(Date.now() - 10 * 86400e3).toISOString() }
// A tiny iCalendar writer for the mock's schedule download.
function mockCalendar(name, evs) {
  const t = (x) => new Date(x).toISOString().replace(/[-:]/g, '').replace(/\.\d+/, '')
  const esc = (x) => x.replace(/[\\;,]/g, (c) => '\\' + c).replace(/\n/g, '\\n')
  const lines = ['BEGIN:VCALENDAR', 'VERSION:2.0', 'PRODID:-//flotila//on-call//EN', 'METHOD:PUBLISH', `X-WR-CALNAME:${esc(name)}`]
  evs.forEach((e, i) => lines.push('BEGIN:VEVENT', `UID:mock-${i}-${t(e.start)}@flotila`, `DTSTAMP:${t(Date.now())}`, `DTSTART:${t(e.start)}`, `DTEND:${t(e.end)}`,
    `SUMMARY:${esc(e.summary)}`, `DESCRIPTION:${esc(e.description)}`, 'TRANSP:TRANSPARENT', 'END:VEVENT'))
  return lines.concat('END:VCALENDAR', '').join('\r\n')
}
const mySlackLinks = [{ id: 'T024BE7LD-U012AB3CD', team: 'T024BE7LD', slack_user: 'U012AB3CD', slack_name: 'admin', via: 'code', linked: new Date(Date.now() - 12 * 864e5).toISOString() }]
const myContacts = [{ kind: 'slack', url: 'https://hooks.slack.com/services/T000/B000/XXXX' }, { kind: 'email', to: ['peter@example.com'], via: 'ops-mail' }]
function onCallAt(sc, t) {
  for (const o of [...(sc.overrides ?? [])].reverse()) if (t >= new Date(o.from) && t < new Date(o.until)) return [o.user, 'override']
  for (let i = sc.layers.length - 1; i >= 0; i--) {
    const l = sc.layers[i], st = new Date(l.start)
    if (t < st) continue
    const n = Math.floor((t - st) / ((l.rotation_days || 7) * 86400e3))
    return [l.users[n % l.users.length], l.name || `layer ${i + 1}`]
  }
  return ['', '']
}
function mockShifts(sc, from, to) {
  const out = []
  for (let t = from; t < to; t += 15 * 60e3) {
    const [user, source] = onCallAt(sc, new Date(t)), last = out[out.length - 1]
    if (last && last.user === user && last.source === source) { last.end = new Date(t + 15 * 60e3).toISOString(); continue }
    out.push({ user, source, start: new Date(t).toISOString(), end: new Date(t + 15 * 60e3).toISOString() })
  }
  return out
}
function scheduleView(sc, days = 0) {
  const now = Math.floor(Date.now() / 60e3) * 60e3
  const cur = mockShifts(sc, now, now + 7 * 86400e3)[0]
  return { ...structuredClone(sc), on_call: cur?.user ? cur : undefined, shifts: days ? mockShifts(sc, now, now + days * 86400e3) : undefined,
    used_by: oncallPolicies.filter((p) => p.levels.some((l) => l.targets.some((t) => t.type === 'schedule' && t.name === sc.id))).map((p) => p.id) }
}
const policyView = (p) => ({ ...structuredClone(p), rules: alertRules.filter((r) => r.escalation === p.id).map((r) => r.name),
  endpoints: inboundEndpoints.filter((e) => e.policy === p.id).map((e) => e.id) })
function mockOncall(method, p, url, body, raw) {
  let m
  const segs = (id) => { if (!/^[a-z0-9-]+--[a-z0-9-]+$/.test(id)) fail(422, 'ID: <project>--<name>'); return id.split('--') }
  if ((m = p.match(/^\/api\/oncall\/schedules\/([^/]+)\/calendar\.ics$/))) {
    const sc = oncallSchedules.find((x) => x.id === decodeURIComponent(m[1])) ?? fail(404, 'not found')
    const day = Math.floor(Date.now() / 86400e3) * 86400e3
    const ics = mockCalendar(`On call: ${sc.project}/${sc.name}`, mockShifts(sc, day - 7 * 86400e3, day + 91 * 86400e3).filter((x) => x.user)
      .map((x) => ({ summary: `On call: ${x.user}`, description: `Schedule ${sc.project}/${sc.name}, ${x.source}.`, start: x.start, end: x.end })))
    return raw ? new Response(ics, { headers: { 'Content-Type': 'text/calendar; charset=utf-8' } }) : ics
  }
  if (p === '/api/me/slack') return { links: structuredClone(mySlackLinks), channels: channels.filter((c) => c.interactive).map((c) => c.name) }
  if (p === '/api/me/slack/code' && method === 'POST') {
    const a = 'BCDFGHJKLMNPQRSTVWXZ', pick = () => a[Math.floor(Math.random() * a.length)]
    const code = Array.from({ length: 4 }, pick).join('') + '-' + Array.from({ length: 4 }, pick).join('')
    return { code, expires: new Date(Date.now() + 600e3).toISOString(), command: '/flotila link ' + code }
  }
  if ((m = p.match(/^\/api\/me\/slack\/links\/([^/]+)$/)) && method === 'DELETE') {
    const i = mySlackLinks.findIndex((l) => l.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'no such link')
    mySlackLinks.splice(i, 1)
    return null
  }
  if (p === '/api/me/oncall/calendar') {
    if (method === 'POST') {
      myCalFeed = { enabled: true, created: new Date().toISOString() }
      const tok = 'fcal_' + Array.from({ length: 40 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('')
      return { ...myCalFeed, url: `${oncallSettings.public_url || location.origin}/oncall/ical/${tok}.ics` }
    }
    if (method === 'DELETE') { myCalFeed = { enabled: false }; return null }
    return structuredClone(myCalFeed)
  }
  if (p === '/api/oncall/schedules') return oncallSchedules.map((s) => scheduleView(s))
  if ((m = p.match(/^\/api\/oncall\/schedules\/([^/]+)\/overrides$/))) {
    const sc = oncallSchedules.find((x) => x.id === decodeURIComponent(m[1])) ?? fail(404, 'not found')
    sc.overrides = (body.overrides ?? []).map((o) => ({ ...o, by: o.by ?? me.name }))
    return scheduleView(sc)
  }
  if ((m = p.match(/^\/api\/oncall\/schedules\/([^/]+)$/))) {
    const id = decodeURIComponent(m[1]), i = oncallSchedules.findIndex((x) => x.id === id)
    if (method === 'GET') { if (i < 0) fail(404, 'not found'); return scheduleView(oncallSchedules[i], +(url.searchParams.get('days') || 14)) }
    if (method === 'DELETE') {
      const used = oncallPolicies.find((pl) => pl.levels.some((l) => l.targets.some((t) => t.type === 'schedule' && t.name === id)))
      if (used) fail(409, `escalation policy ${used.id} pages this schedule`)
      if (i >= 0) oncallSchedules.splice(i, 1)
      return null
    }
    const [project, name] = segs(id)
    if (!body.layers?.length) fail(422, 'layers: 1-10')
    const sc = { id, project, name, time_zone: body.time_zone, layers: body.layers.map((l) => ({ ...l, rotation_days: l.rotation_days || 7 })), overrides: body.overrides ?? [] }
    if (i >= 0) oncallSchedules[i] = sc; else oncallSchedules.push(sc)
    return scheduleView(sc)
  }
  if (p === '/api/oncall/policies') return oncallPolicies.map(policyView)
  if ((m = p.match(/^\/api\/oncall\/policies\/([^/]+)$/))) {
    const id = decodeURIComponent(m[1]), i = oncallPolicies.findIndex((x) => x.id === id)
    if (method === 'DELETE') {
      const r = alertRules.find((x) => x.escalation === id)
      if (r) fail(409, `alert rule ${r.name} escalates with this policy`)
      const ep = inboundEndpoints.find((x) => x.policy === id)
      if (ep) fail(409, `alert endpoint ${ep.id} pages this policy`)
      if (i >= 0) oncallPolicies.splice(i, 1)
      return null
    }
    const [project, name] = segs(id)
    if (!body.levels?.length) fail(422, 'levels: 1-10')
    const pol = { id, project, name, repeat: body.repeat ?? 0, levels: body.levels.map((l, j) => ({ ...l, delay_minutes: j ? l.delay_minutes : 0 })) }
    if (i >= 0) oncallPolicies[i] = pol; else oncallPolicies.push(pol)
    return policyView(pol)
  }
  if (p === '/api/oncall/inbound') return structuredClone(inboundEndpoints)
  if ((m = p.match(/^\/api\/oncall\/inbound\/([^/]+)$/))) {
    const id = decodeURIComponent(m[1]), i = inboundEndpoints.findIndex((x) => x.id === id)
    if (method === 'DELETE') { if (i < 0) fail(404, 'not found'); inboundEndpoints.splice(i, 1); return null }
    const [project, name] = segs(id)
    const format = body.format || 'alertmanager'
    if (!['alertmanager', 'grafana', 'generic'].includes(format)) fail(422, 'format: alertmanager, grafana or generic')
    const policy = body.policy?.includes('--') ? body.policy : `${project}--${body.policy}`
    if (!oncallPolicies.some((x) => x.id === policy && x.project === project)) fail(422, `policy "${policy}": an escalation policy of project ${project}`)
    if (i >= 0) { Object.assign(inboundEndpoints[i], { format, policy }); return { endpoint: structuredClone(inboundEndpoints[i]) } }
    const ep = { id, project, name, format, policy, created: new Date().toISOString(), by: me.name }
    inboundEndpoints.push(ep)
    const token = 'fal_' + Array.from({ length: 40 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('')
    return { endpoint: structuredClone(ep), token, url: `/hooks/alerts/${token}` }
  }
  if (p === '/api/oncall/incidents') {
    const q = url.searchParams, state = q.get('state') || (q.get('all') === 'true' ? 'all' : 'open')
    const from = q.get('days') ? Date.now() - +q.get('days') * 86400e3 : 0
    const st = (x) => x.resolved ? 'resolved' : x.acked ? 'acknowledged' : 'unacknowledged'
    const list = oncallIncidents.filter((x) => (!q.get('project') || x.project === q.get('project')) && new Date(x.started) >= from &&
      (state === 'all' || (state === 'open' ? !x.resolved : st(x) === state))).sort((a, b) => new Date(b.started) - new Date(a.started))
    const off = +(q.get('offset') ?? 0), lim = +(q.get('limit') || list.length)
    return structuredClone(list.slice(off, off + lim))
  }
  if (p === '/api/oncall/incidents/stats') {
    const days = +(url.searchParams.get('days') || 30), from = Date.now() - days * 86400e3, by = {}
    for (const x of oncallIncidents) {
      if (new Date(x.started) < from || (url.searchParams.get('project') && x.project !== url.searchParams.get('project'))) continue
      const s = (by[x.project] ??= { project: x.project, incidents: 0, acknowledged: 0, resolved: 0, open: 0, a: 0, r: 0 })
      s.incidents++
      if (x.acked) { s.acknowledged++; s.a += (new Date(x.acked) - new Date(x.started)) / 1000 }
      if (x.resolved) { s.resolved++; s.r += (new Date(x.resolved) - new Date(x.started)) / 1000 } else s.open++
    }
    return { days, projects: Object.values(by).sort((a, b) => a.project.localeCompare(b.project)).map(({ a, r, ...s }) =>
      ({ ...s, mtta_s: s.acknowledged ? Math.round(a / s.acknowledged) : 0, mttr_s: s.resolved ? Math.round(r / s.resolved) : 0 })) }
  }
  if ((m = p.match(/^\/api\/oncall\/incidents\/([^/]+?)\/(notes|postmortem)(\/publish)?$/))) {
    const id = decodeURIComponent(m[1]), inc = oncallIncidents.find((x) => x.id === id) ?? fail(404, 'not found')
    const now = new Date().toISOString()
    if (m[2] === 'notes') {
      const text = (body?.text ?? '').trim()
      if (!text || text.length > 2000) fail(422, 'text: 1 to 2000 characters')
      inc.log.push({ time: now, kind: 'note', by: me.name, text })
      return structuredClone(inc)
    }
    const pm = postmortems[id]
    if (m[3]) {
      if (!pm) fail(404, 'no postmortem yet: write one first')
      const page = statusPagesMock.find((x) => x.name === body.page && x.project === inc.project) ?? fail(422, `page: no status page "${body.page}" in project ${inc.project}`)
      let si = body.incident ? page.incidents.find((x) => x.id === body.incident) ?? fail(422, `incident: no incident "${body.incident}" on status page ${body.page}`) : null
      if (!si) {
        si = { id: Math.random().toString(16).slice(2, 14), title: body.title || inc.name, impact: body.impact || 'minor', status: 'resolved', created: now, resolved: now, updates: [] }
        page.incidents.unshift(si)
      }
      const prev = pm.published?.page === body.page && pm.published?.incident === si.id ? si.updates.find((u) => u.time === pm.published.update) : null
      const upd = prev ?? { time: now, status: si.status, by: me.name }
      upd.message = body.message
      if (!prev) si.updates.unshift(upd)
      Object.assign(pm, { status: 'published', updated: now, published: { page: body.page, incident: si.id, update: upd.time, by: me.name } })
      inc.postmortem = 'published'
      inc.log.push({ time: now, kind: 'postmortem', by: me.name, text: `postmortem published to status page ${body.page}` })
      return { postmortem: structuredClone(pm), status_incident: structuredClone(si) }
    }
    if (method === 'GET') return pm ? structuredClone(pm) : fail(404, 'no postmortem yet')
    if (method === 'DELETE') { delete postmortems[id]; delete inc.postmortem; inc.log.push({ time: now, kind: 'postmortem', by: me.name, text: 'postmortem deleted' }); return null }
    const status = body.status || 'draft'
    if (status === 'published' && !body.summary?.trim()) fail(422, 'summary: required to publish')
    if ((body.action_items ?? []).some((a) => !a.text?.trim())) fail(422, 'action item: text: 1 to 300 characters')
    if (!pm || pm.status !== status) inc.log.push({ time: now, kind: 'postmortem', by: me.name, text: pm ? `postmortem ${status}` : `postmortem started (${status})` })
    postmortems[id] = { incident: id, project: inc.project, summary: body.summary ?? '', impact: body.impact ?? '', root_cause: body.root_cause ?? '',
      action_items: body.action_items ?? [], status, author: me.name, updated: now, published: pm?.published }
    inc.postmortem = status
    return structuredClone(postmortems[id])
  }
  if ((m = p.match(/^\/api\/oncall\/incidents\/([^/]+?)(\/(ack|resolve))?$/))) {
    const inc = oncallIncidents.find((x) => x.id === decodeURIComponent(m[1])) ?? fail(404, 'not found')
    if (!m[3]) return structuredClone(inc)
    const now = new Date().toISOString()
    if (inc.resolved) fail(409, 'the incident is resolved')
    if (m[3] === 'ack') {
      if (inc.acked) fail(409, `already acknowledged by ${inc.acked_by}`)
      Object.assign(inc, { acked: now, acked_by: me.name, next_at: undefined })
      inc.log.push({ time: now, kind: 'ack', by: me.name, text: `acknowledged by ${me.name}` })
    } else {
      Object.assign(inc, { resolved: now, next_at: undefined })
      inc.log.push({ time: now, kind: 'resolved', by: me.name, text: `resolved: by ${me.name}` })
    }
    return structuredClone(inc)
  }
  if (p === '/api/oncall/settings') {
    if (method === 'PUT') oncallSettings = { public_url: (body.public_url ?? '').replace(/\/+$/, '') }
    return { ...oncallSettings, ack_base: oncallSettings.public_url }
  }
  if (p === '/api/me/contacts') {
    if (method === 'PUT') {
      if (body.length > 5) fail(422, 'at most 5 contact methods')
      const old = [...myContacts]
      myContacts.length = 0
      body.forEach((c, i) => myContacts.push({ ...c, url: c.url || (old[i]?.kind === c.kind ? old[i].url : '') }))
    }
    return myContacts.map((c) => c.kind === 'email' ? { kind: c.kind, to: c.to, via: c.via } : c.kind === 'telegram' ? { kind: c.kind, chat: c.chat }
      : c.kind === 'ntfy' ? { kind: c.kind, url: c.url, topic: c.topic } : { kind: c.kind, url_set: !!c.url })
  }
  if (p === '/api/me/contacts/test') return { errors: [] }
  if (p === '/api/me/notifications') {
    if (method === 'PUT') {
      for (const [i, s] of (body.subscriptions ?? []).entries()) {
        if (!s.events?.length) fail(422, `subscription ${i + 1}: events: at least one`)
        for (const v of s.via ?? []) {
          const n = +(v.match(/^contact-(\d+)$/)?.[1] ?? 0)
          if (v !== 'email' && v !== 'contacts' && (n < 1 || n > myContacts.length)) fail(422, `subscription ${i + 1}: via "${v}": you have ${myContacts.length} contact methods`)
        }
      }
      if (body.quiet && body.quiet.from === body.quiet.to) fail(422, 'quiet: from and to as HH:MM, not equal')
      myNotify = { subscriptions: (body.subscriptions ?? []).map((s) => ({ ...s, via: s.via?.length ? s.via : ['email'] })), ...(body.quiet ? { quiet: body.quiet } : {}) }
    }
    return { ...structuredClone(myNotify), events: ['alerts', 'deploy_failed', 'build_failed', 'backup_failed', 'cron_failed', 'release_failed', 'deploy_succeeded', 'build_succeeded', 'rollout_failed', 'update_available', 'vulnerabilities_found', 'approval_requested', 'approval_partial', 'approval_decided', 'deploy_verified', 'access_requested', 'access_decided', 'gitops_failed', 'env_expiring', 'token_expiring', 'token_expired'],
      contacts: myContacts.map((c) => c.kind), email: myContacts.some((c) => c.kind === 'email') }
  }
  return undefined
}
let myNotify = {
  subscriptions: [
    { project: 'shop', events: ['deploy_failed', 'deploy_succeeded'], only_mine: true, via: ['email'] },
    { project: '*', events: ['alerts', 'approval_requested'], via: ['contact-1'] },
  ],
  quiet: { from: '22:00', to: '07:00', time_zone: 'Europe/Bratislava' },
}

const silences = [{ id: 'a1b2c3d4', rule: 'disk_high', until: new Date(Date.now() + 3 * 3600e3).toISOString(), by: 'admin', reason: 'resizing volumes', created: new Date(Date.now() - 600e3).toISOString() }]
const mins = (n) => new Date(Date.now() - n * 60e3).toISOString()
const alertHist = [
  { time: mins(4), key: 'log_match/shop-payment-errors#shop-payment-errors', rule: 'shop-payment-errors', kind: 'log_match', name: 'log rule shop-payment-errors', project: 'shop', detail: '7 log lines containing "payment declined" at level error or worse of shop/api in the last 10m0s (threshold 5); latest:\nshop--production--api/api: payment declined: card_expired (order 88412)' },
  { time: mins(12), key: 'latency_high/shop--production--web/web#shop-latency', rule: 'shop-latency', kind: 'latency_high', name: 'shop--production--web', project: 'shop', detail: 'service web responds in 1240 ms at the 95th percentile at the edge (alert at 800 ms)' },
  { time: mins(95), key: 'crash_loop/shop--staging--worker/worker', rule: 'crash_loop', kind: 'crash_loop', name: 'shop--staging--worker', project: 'shop', resolved: true, detail: 'service worker crashed 4 times in 15m, last 2m ago; see its logs (for 21m)' },
  { time: mins(116), key: 'crash_loop/shop--staging--worker/worker', rule: 'crash_loop', kind: 'crash_loop', name: 'shop--staging--worker', project: 'shop', detail: 'service worker crashed 4 times in 15m, last 2m ago; see its logs' },
  { time: mins(400), key: 'disk_high/fsn1-2/sda1', rule: 'disk_high', kind: 'disk_high', name: 'node fsn1-2', silenced: true, detail: 'disk sda1 on node fsn1-2 is 91% full (alert at 90%)' },
]
function alertsView() {
  const rules = alertKinds.filter((k) => k.kind !== 'log_match' && k.kind !== 'metric' && !alertRules.some((r) => r.name === k.kind)).map((k) => ({ name: k.kind, kind: k.kind, threshold: k.default_threshold, for_seconds: k.default_for_seconds }))
    .concat(alertRules).map((r) => ({ ...r, builtin: r.name === r.kind, modified: r.name === r.kind && alertRules.includes(r), runbook_default: 'https://flotila.dev/guide/runbooks#' + r.kind.replaceAll('_', '-') }))
    .sort((a, b) => a.name.localeCompare(b.name))
  return {
    kinds: alertKinds, rules, silences: silences.filter((m) => new Date(m.until) > Date.now()),
    firing: [{ key: 'latency_high/shop--production--web/web#shop-latency', rule: 'shop-latency', kind: 'latency_high', name: 'shop--production--web', project: 'shop', detail: alertHist[0].detail, since: alertHist[0].time, runbook: '#/apps/shop--production--web?note=when-it-is-slow' }],
    pending: [{ key: 'memory_high/blog--production--ghost/web', rule: 'memory_high', kind: 'memory_high', since: mins(2) }],
  }
}
// env_groups of a project (env '') or an environment as export writes them: values null.
function groupsAsCode(project, env) {
  const gs = envGroups.filter((g) => g.project === project && (g.environment ?? '') === env)
  if (!gs.length) return undefined
  return Object.fromEntries(gs.map((g) => [g.name, { ...(g.description ? { description: g.description } : {}), env: Object.fromEntries(Object.keys(g.env).map((k) => [k, null])) }]))
}
const contentsOf = (project, env) => [...apps, ...dbs].filter((x) => x.project === project && x.environment === env).map((x) => x.id)
// Projects as code. Export mirrors the server's shape; plan compares the file
// with the export line by line (good enough for a demo).
function exportDoc(name, format) {
  const pr = projects.find((x) => x.name === name) ?? fail(404, 'not found')
  const envs = {}
  for (const e of pr.environments.filter((x) => x !== 'preview')) {
    const ad = {}, dd = {}
    for (const a of apps.filter((x) => x.project === name && x.environment === e))
      ad[a.name] = { image: a.image || undefined, ...(a.labels ? { labels: a.labels } : {}), ...(a.env_groups?.length ? { env_groups: a.env_groups } : {}), env: Object.fromEntries((envKeys[a.id] ?? ['SECRET_KEY_BASE']).map((k) => [k, null])),
        services: a.services.map((v) => ({ name: v.name, ...(v.port ? { port: v.port, health_path: '/' } : {}), count: v.count, cpu: 500, memory_mb: 512,
          ...(v.port && a.domains?.length ? { domains: a.domains } : {}) })) }
    for (const d of dbs.filter((x) => x.project === name && x.environment === e))
      dd[d.name] = { kind: d.kind, version: d.version, ...(d.backup ? { backup: { schedule: '0 3 * * *', keep_daily: 14 } } : {}) }
    const eg = groupsAsCode(name, e)
    envs[e] = { ...(eg ? { env_groups: eg } : {}), ...(Object.keys(ad).length ? { apps: ad } : {}), ...(Object.keys(dd).length ? { addons: dd } : {}) }
  }
  const doc = JSON.parse(JSON.stringify({ project: name, description: pr.description || undefined, env_groups: groupsAsCode(name, ''), environments: envs }))
  if (format === 'json') return JSON.stringify(doc, null, 2) + '\n'
  return `# flotila project ${name}: flotila plan / flotila apply.\n# null env values and backup sources keep the current (secret) value.\n` + toYAML(doc)
}
// ---- templates ----
const customTemplates = [{
  name: 'whoami', title: 'Whoami', description: 'Test service that echoes the request.', builtin: false, source: 'custom', ref: 'whoami',
  params: [{ name: 'domain', title: 'Domain', required: true }, { name: 'version', default: 'v1.11' }, { name: 'token', secret: true }],
  apps: { '${name}': { image: 'traefik/whoami:${version}', env: { TOKEN: '${token}' }, services: [{ name: 'web', port: 80, domains: ['${domain}'] }] } },
}]
// A registry with a newer Ghost (it replaces the built-in one) and Gitea.
const templateRegistries = [{
  name: 'official', url: 'https://github.com/example/flotila-templates', ref: 'main', public_key: 'Lr3b0mA1sQ2Jc1x8v6Hk0sRZbq3T0p7m3m4bJt9Yx1o=', refresh_hours: 24,
  revision: 'a3f1c9', signed: true, refreshed_at: new Date(Date.now() - 3 * 3600e3).toISOString(), checked_at: new Date(Date.now() - 3 * 3600e3).toISOString(), templates: 2,
}]
// The demo has no registry to read logos from: a drawn one.
const demoLogo = (d, fill) => `data:image/svg+xml,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="${d}" fill="${fill}"/></svg>`)}`
const registryTemplates = () => templateRegistries.some((r) => r.name === 'official') ? [
  { ...structuredClone(builtinTemplates.find((x) => x.name === 'ghost')), version: '1.1.0', builtin: false, source: 'official', ref: 'official:ghost',
    upstream: { repo: 'https://github.com/TryGhost/Ghost', site: 'https://ghost.org', stars: 56116, license: 'MIT', release: 'v6.85.2', released: '2026-11-27', active: '2026-11-30',
      logo: demoLogo('M3 4h18v4H3zM3 10h10v4H3zM16 10h5v4h-5zM3 16h6v4H3zM12 16h9v4h-9z', '#15171a') } },
  { name: 'gitea', title: 'Gitea', version: '1.0.0', description: 'Self-hosted Git service with a PostgreSQL database backed up daily.', builtin: false, source: 'official', ref: 'official:gitea',
    upstream: { repo: 'https://github.com/go-gitea/gitea', site: 'https://gitea.com', stars: 59946, license: 'MIT', release: 'v1.26.0', released: '2026-11-20', active: '2026-11-30',
      logo: demoLogo('M4 7h13v2h3v6h-3a6 6 0 0 1-6 5H9a5 5 0 0 1-5-5z', '#609926') },
    params: [{ name: 'domain', title: 'Domain', required: true }, { name: 'version', default: '1.22' }],
    addons: { '${name}-db': { kind: 'postgres', backup: { schedule: '0 3 * * *' } } },
    apps: { '${name}': { image: 'gitea/gitea:${version}', addons: [{ addon: '${name}-db' }], services: [{ name: 'web', port: 3000, domains: ['${domain}'] }] } } },
] : []
const allTemplates = () => {
  const reg = registryTemplates()
  const builtin = builtinTemplates.map((x) => ({ ...x, version: '1.0.0', source: 'builtin', ref: x.name, shadowed_by: reg.find((r) => r.name === x.name)?.source }))
  return [...customTemplates, ...reg, ...builtin]
}
function templateRegistriesMock(method, p, body) {
  if (p === '/api/template-registries') return structuredClone(templateRegistries)
  const m = p.match(/^\/api\/template-registries\/([^/]+)(\/refresh)?$/) ?? fail(404, 'not found')
  const name = decodeURIComponent(m[1])
  const i = templateRegistries.findIndex((r) => r.name === name)
  if (method === 'DELETE') { if (i < 0) fail(404, 'no such registry'); templateRegistries.splice(i, 1); return null }
  if (m[2]) {
    if (i < 0) fail(404, 'no such registry')
    Object.assign(templateRegistries[i], { checked_at: new Date().toISOString(), refreshed_at: new Date().toISOString(), error: undefined })
    return structuredClone(templateRegistries[i])
  }
  if (method === 'GET') return structuredClone(templateRegistries[i] ?? fail(404, 'no such registry'))
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, 'registry name: lowercase letters, digits and dashes')
  if (!/^https?:\/\//.test(body?.url ?? '')) fail(422, `url "${body?.url ?? ''}": an http(s) URL`)
  // A demo cannot fetch: a new registry reports what a real one would.
  const r = { name, url: body.url, ref: body.ref || undefined, public_key: body.public_key || undefined, refresh_hours: body.refresh_hours ?? 24,
    checked_at: new Date().toISOString(), templates: 0, error: 'GET ' + body.url.replace(/\/$/, '') + '/index.json: 404 Not Found (the demo has no network)' }
  if (i >= 0) templateRegistries[i] = { ...templateRegistries[i], ...r, error: templateRegistries[i].url === r.url ? undefined : r.error, templates: templateRegistries[i].url === r.url ? templateRegistries[i].templates : 0 }
  else templateRegistries.push(r)
  return structuredClone(templateRegistries.find((x) => x.name === name))
}
// Save an app as a template (POST /api/apps/{id}/template): the app and its
// linked databases with env values as inputs, secret-looking keys generated.
const secretKeyRe = /PASSWORD|PASSWD|PASSPHRASE|SECRET|TOKEN|KEY|PRIVATE|CREDENTIAL|SALT|SIGNING|DSN|(^|_)PASS($|_)|(^|_)AUTH($|_)/
function appTemplateMock(id, b = {}) {
  const d = appDetail(id), a = d.app
  const name = b.name || a.name
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name) || name.length > 30) fail(422, `template name "${name}": lowercase letters, digits and single dashes, at most 30 characters`)
  if (b.include_values && !['admin'].includes(me.role)) fail(403, "include_values: env values are for the project's admins")
  for (const [k, m] of Object.entries(b.env ?? {})) {
    if (!d.env_keys.includes(k)) fail(422, `env ${k}: the app has no such key`)
    if (!['input', 'secret', 'omit'].includes(m)) fail(422, `env ${k}: input, secret or omit`)
  }
  const used = new Set(['name']), inputs = [], notes = []
  const param = (base) => { base = base.toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^_+|_+$/g, ''); let n = base; for (let i = 2; used.has(n); i++) n = `${base}_${i}`; used.add(n); return n }
  const body = a.source ? { source: { ...a.source } } : { image: a.image }
  const labels = { ...(a.labels ?? {}) }; delete labels.template; delete labels['template-version']
  if (Object.keys(labels).length) body.labels = labels
  if (a.release?.length) body.release = a.release
  if (a.cron?.length) body.cron = a.cron
  if (a.backup?.kind === 'volumes') body.backup = a.backup
  const addons = {}, renamed = {}
  const links = (a.addons ?? []).map((l) => {
    const db = dbs.find((x) => x.id === l.addon)
    const n = db.name.startsWith(a.name + '-') ? '${name}' + db.name.slice(a.name.length) : '${name}-' + db.name
    renamed[db.name] = n
    addons[n] = { kind: db.kind, ...(db.version ? { version: db.version } : {}), ...(db.backup ? { backup: typeof db.backup === 'object' ? db.backup : { schedule: '0 3 * * *' } } : {}) }
    return { addon: n, ...(l.env && l.env !== 'DATABASE_URL' && l.env !== 'REDIS_URL' ? { env: l.env } : {}), ...(l.pooled ? { pooled: true } : {}), ...(l.replica ? { replica: true } : {}), ...(l.role ? { role: l.role } : {}), ...(l.database ? { database: l.database } : {}) }
  })
  if (links.length) body.addons = links
  const domain = (dom, title) => { const n = param('domain'); inputs.push({ name: n, title, description: 'was ' + dom, required: true, kind: 'domain', key: dom }); return '${' + n + '}' }
  body.services = a.services.map((sv) => {
    const o = JSON.parse(JSON.stringify(sv))
    if (o.domains) o.domains = o.domains.map((x) => domain(x, 'Domain of ' + sv.name))
    if (o.redirect_from) o.redirect_from = o.redirect_from.map((x) => domain(x, 'Redirect to ' + sv.name + ' from'))
    if (o.tcp_port) { notes.push(`service ${sv.name}: tcp_port ${o.tcp_port} is unique in the cluster: left out`); delete o.tcp_port }
    if (o.udp_port) { notes.push(`service ${sv.name}: udp_port ${o.udp_port} is unique in the cluster: left out`); delete o.udp_port }
    if (o.basic_auth) { notes.push(`service ${sv.name}: basic_auth (password hashes) left out`); delete o.basic_auth }
    delete o.maintenance
    for (const dep of o.depends_on ?? []) if (renamed[dep.addon]) dep.addon = renamed[dep.addon]
    return o
  })
  const env = {}
  for (const k of [...d.env_keys].sort()) {
    const mode = b.env?.[k] || (secretKeyRe.test(k.toUpperCase()) ? 'secret' : 'input')
    if (mode === 'omit') continue
    const n = param(k)
    env[k] = '${' + n + '}'
    inputs.push(mode === 'secret' ? { name: n, title: k, description: 'generated when empty', secret: true, kind: 'secret', key: k }
      : { name: n, title: k, kind: 'env', key: k, has_value: true, ...(b.include_values ? { default: `demo-${k.toLowerCase()}` } : {}) })
  }
  if (Object.keys(env).length) body.env = env
  const params = inputs.map(({ kind, key, has_value, ...q }) => q)
  const t = { name, title: b.title || name, description: b.description || `Made from the app ${a.name}.`, params,
    ...(Object.keys(addons).length ? { addons } : {}), apps: { '${name}': body } }
  let saved = false
  if (b.save) {
    if (builtinTemplates.some((x) => x.name === name)) fail(409, `${name} is a built-in template; pick another name`)
    const i = customTemplates.findIndex((x) => x.name === name)
    if (i >= 0 && !b.replace) fail(409, `a custom template ${name} exists; pick another name or replace it`)
    const t2 = { ...structuredClone(t), builtin: false, source: 'custom', ref: name }
    if (i >= 0) customTemplates[i] = t2; else customTemplates.push(t2)
    saved = true
  }
  return { name, yaml: toYAML(t), inputs, notes, saved }
}
function templatesMock(method, p, body) {
  if (p === '/api/templates') return structuredClone(allTemplates())
  const m = p.match(/^\/api\/templates\/([^/]+)(\/deploy)?$/) ?? fail(404, 'not found')
  const name = decodeURIComponent(m[1])
  const t = allTemplates().find((x) => x.ref === name && !x.shadowed_by) ?? allTemplates().find((x) => x.name === name && !x.shadowed_by)
  if (m[2]) return deployMock(t ?? fail(404, 'no such template'), body)
  if (method === 'GET') return structuredClone(t ?? fail(404, 'no such template'))
  if (method === 'DELETE') {
    const i = customTemplates.findIndex((x) => x.name === name)
    if (i < 0) fail(404, 'no such template')
    customTemplates.splice(i, 1); return null
  }
  // PUT: JSON is taken as is; YAML only for name/title/description (a demo has no YAML parser).
  let doc
  try { doc = JSON.parse(body) } catch {
    const get = (k) => body.match(new RegExp(`^${k}:\\s*"?([^"\\n]*?)"?\\s*$`, 'm'))?.[1]
    doc = { name: get('name'), title: get('title'), description: get('description'),
      apps: /^apps:/m.test(body) ? { '${name}': { image: 'nginx:alpine', services: [{ name: 'web', port: 80 }] } } : undefined }
  }
  if (!doc.name || !/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(doc.name)) fail(422, 'template: lowercase letters, digits and dashes')
  if (doc.name !== name) fail(422, `name in the template (${doc.name}) differs from the URL`)
  if (builtinTemplates.some((x) => x.name === name)) fail(409, `${name} is a built-in template; pick another name`)
  if (!doc.apps || !Object.keys(doc.apps).length) fail(422, 'apps: at least one')
  const t2 = { ...doc, title: doc.title || doc.name, builtin: false, source: 'custom', ref: doc.name }
  const i = customTemplates.findIndex((x) => x.name === name)
  if (i >= 0) customTemplates[i] = t2; else customTemplates.push(t2)
  return structuredClone(t2)
}
function deployMock(t, b) {
  const { project, environment, name, params = {}, dry_run } = b ?? {}
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name ?? '') || name.length > 30) fail(422, `name "${name ?? ''}": lowercase letters, digits and dashes`)
  if (!projects.some((x) => x.name === project)) fail(422, `no project "${project}"`)
  const vals = { name }
  for (const k of Object.keys(params)) if (!t.params?.some((q) => q.name === k)) fail(422, `unknown param "${k}"`)
  for (const q of t.params ?? []) {
    const v = params[q.name] || q.default || (q.secret ? Array.from({ length: 64 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('') : '')
    if (!v && q.required) fail(422, `param ${q.name} is required`)
    vals[q.name] = v
  }
  const fill = (x) => JSON.parse(JSON.stringify(x ?? {}).replace(/\$\{([a-z_][a-z0-9_]*)\}/g, (_, k) => vals[k] ?? ''))
  const D = fill(t.addons), A = fill(t.apps)
  const id = (n) => `${project}--${environment}--${n}`
  const taken = [...Object.keys(A), ...Object.keys(D)].filter((n) => apps.some((a) => a.id === id(n)) || dbs.some((d) => d.id === id(n)))
  if (taken.length) fail(409, `already in ${project}/${environment}: ${taken.sort().join(', ')}; pick another name`)
  const changes = [...Object.keys(D).map((n) => ({ kind: 'addon', id: id(n), action: 'create' })),
    ...Object.keys(A).map((n) => ({ kind: 'app', id: id(n), action: 'create' }))]
  const notes = (t.notes ?? '').replace(/\$\{([a-z_][a-z0-9_]*)\}/g, (_, k) => vals[k] ?? '')
  if (!dry_run) {
    for (const [n, d] of Object.entries(D)) putDB(id(n), d)
    for (const [n, a] of Object.entries(A)) {
      putApp(id(n), { ...a, name: n, labels: { template: t.name, ...(a.labels ?? {}) }, addons: (a.addons ?? []).map((l) => ({ ...l, addon: id(l.addon) })) })
    }
    changes.forEach((c) => (c.done = true))
  }
  return { plan: { project, changes }, notes, template: { ref: t.ref, source: t.source, version: t.version } }
}

let dbPoolMock = 'default'
let buildSettingsMock = { pool: 'default', max_running: 0, running: 1, waiting: 0 }

// ---- cluster autoscaling ----
const minsAgo = (n) => new Date(Date.now() - n * 6e4).toISOString()
const groups = [{
  name: 'workers', enabled: true, node_pool: 'default', cloud: 'production',
  hetzner: { server_types: ['cpx32', 'cpx42'], location: 'nbg1', image: 'ubuntu-24.04', network: '4711', firewalls: ['91'], ssh_keys: ['ops'] },
  min: 0, max: 3, desired: 1, scale_up_cpu: 80, scale_up_memory: 75, scale_down_cpu: 25, scale_down_memory: 25,
  cooldown_seconds: 300, drain_deadline_seconds: 600, last_scale: minsAgo(42),
  status: { checked: minsAgo(0.3), ready: 4, made: 1, joining: 0, cpu_percent: 63.4, memory_percent: 58.1, blocked_evals: 0,
    decision: 'none: at desired 1 (CPU 63%, memory 58%)',
    nodes: [
      { name: 'fl-1', node_id: 'a1', status: 'ready', allocs: 9 },
      { name: 'fl-2', node_id: 'a2', status: 'ready', allocs: 8 },
      { name: 'fl-3', node_id: 'a3', status: 'ready', allocs: 7 },
      { name: 'workers-3f2a1c', node_id: 'b1', server_id: '58212345', server_type: 'cpx32', status: 'ready', allocs: 6, volumes: 1 },
    ] },
  events: [
    { time: minsAgo(42), type: 'scale_up', message: 'server workers-3f2a1c created (0 server(s) of the group, desired 1 (CPU 84%, memory 61%, 0 blocked))' },
    { time: minsAgo(190), type: 'removed', message: 'server workers-91bd07 deleted' },
    { time: minsAgo(201), type: 'scale_down', message: 'draining workers-91bd07 (1 server(s) of the group, desired 0 (CPU 21%, memory 18%))' },
    { time: minsAgo(2900), type: 'config', message: 'enabled by peter: 0–3 servers, desired 0' },
  ],
}, {
  name: 'batch', enabled: true, node_pool: 'batch', cloud: 'do-fra',
  hetzner: { server_types: null, location: '', image: '', network: '' },
  digitalocean: { sizes: ['c-4', 's-4vcpu-8gb'], region: 'fra1', image: 'ubuntu-24-04-x64', vpc: '5a4e1b2c-7d1f-4a3e-9c55-0e2a9f6b1c01', tags: ['nodes-fw'], ssh_keys: ['512189'] },
  min: 0, max: 4, desired: 2, scale_up_cpu: 80, scale_up_memory: 75, scale_down_cpu: 25, scale_down_memory: 25,
  cooldown_seconds: 300, drain_deadline_seconds: 600, last_scale: minsAgo(6),
  status: { checked: minsAgo(0.2), ready: 1, made: 1, joining: 1, cpu_percent: 86.2, memory_percent: 64.9, blocked_evals: 2,
    decision: 'none: waiting for 1 server(s) to join',
    nodes: [
      { name: 'batch-7c41e0', node_id: 'c1', server_id: '412867301', server_type: 'c-4', status: 'ready', allocs: 11 },
      { name: 'batch-d29b3f', server_id: '412871155', server_type: 's-4vcpu-8gb', status: 'joining', allocs: 0 },
    ] },
  events: [
    { time: minsAgo(6), type: 'scale_up', message: 'server batch-d29b3f created (1 server(s) of the group, desired 2 (CPU 86%, memory 65%, 2 blocked))' },
    { time: minsAgo(7), type: 'error', message: 'adding a node: c-4: digitalocean: Size c-4 is not available in this region. (422 unprocessable_entity)' },
    { time: minsAgo(95), type: 'scale_up', message: 'server batch-7c41e0 created (0 server(s) of the group, desired 1 (CPU 0%, memory 0%, 3 blocked))' },
    { time: minsAgo(1500), type: 'config', message: 'enabled by eva: 0–4 servers, desired 0' },
  ],
}]
const clouds = [
  { name: 'do-fra', provider: 'digitalocean', token_set: true, created: minsAgo(1600), created_by: 'eva' },
  { name: 'production', provider: 'hetzner', token_set: true, created: minsAgo(4000), created_by: 'peter' },
]
const doAll = ['ams3', 'fra1', 'lon1', 'nyc3']
const doOptions = {
  provider: 'digitalocean',
  regions: [
    { slug: 'ams3', name: 'Amsterdam 3', available: true },
    { slug: 'fra1', name: 'Frankfurt 1', available: true },
    { slug: 'lon1', name: 'London 1', available: true },
    { slug: 'nyc3', name: 'New York 3', available: true },
    { slug: 'sfo1', name: 'San Francisco 1', available: false },
  ],
  sizes: [
    { slug: 's-1vcpu-1gb', description: 'Basic', vcpus: 1, memory: 1, disk: 25, price_monthly: 6, regions: doAll, available: true },
    { slug: 's-2vcpu-4gb', description: 'Basic', vcpus: 2, memory: 4, disk: 80, price_monthly: 24, regions: doAll, available: true },
    { slug: 's-4vcpu-8gb', description: 'Basic', vcpus: 4, memory: 8, disk: 160, price_monthly: 48, regions: doAll, available: true },
    { slug: 'c-4', description: 'CPU-Optimized', vcpus: 4, memory: 8, disk: 50, price_monthly: 84, regions: ['ams3', 'fra1', 'nyc3'], available: true },
    { slug: 'g-4vcpu-16gb', description: 'General Purpose', vcpus: 4, memory: 16, disk: 50, price_monthly: 126, regions: ['fra1', 'nyc3'], available: true },
    { slug: 'so1_5-2vcpu-16gb', description: 'Storage-Optimized', vcpus: 2, memory: 16, disk: 450, price_monthly: 163, regions: ['nyc3'], available: true },
  ],
  images: [
    { slug: 'debian-12-x64', name: '12 x64', distribution: 'Debian', regions: doAll },
    { slug: 'ubuntu-22-04-x64', name: '22.04 (LTS) x64', distribution: 'Ubuntu', regions: doAll },
    { slug: 'ubuntu-24-04-x64', name: '24.04 (LTS) x64', distribution: 'Ubuntu', regions: doAll },
  ],
  vpcs: [
    { id: '5a4e1b2c-7d1f-4a3e-9c55-0e2a9f6b1c01', name: 'cluster-fra1', region: 'fra1', ip_range: '10.114.0.0/20' },
    { id: '8f0c2d61-3b7a-4c9e-a1d4-6e5f7a8b9c02', name: 'default-ams3', region: 'ams3', ip_range: '10.110.0.0/20', default: true },
  ],
  ssh_keys: [{ id: '512189', name: 'ops', fingerprint: '3b:16:bf:e4:8b:00:8b:b8:59:8c:a9:d3:f0:19:45:fa' }, { id: '512190', name: 'eva', fingerprint: '9a:41:0c:2e:51:7d:aa:13:66:f0:0b:c4:28:93:de:71' }],
  tags: ['monitoring', 'nodes-fw'],
}
const prices = (v, locs = ['fsn1', 'nbg1', 'hel1']) => Object.fromEntries(locs.map((l) => [l, v]))
const cloudOptions = {
  locations: [
    { name: 'ash', city: 'Ashburn, VA', country: 'US', network_zone: 'us-east' },
    { name: 'fsn1', city: 'Falkenstein', country: 'DE', network_zone: 'eu-central' },
    { name: 'hel1', city: 'Helsinki', country: 'FI', network_zone: 'eu-central' },
    { name: 'nbg1', city: 'Nuremberg', country: 'DE', network_zone: 'eu-central' },
  ],
  server_types: [
    { name: 'cpx22', cores: 2, memory: 4, disk: 80, cpu_type: 'shared', architecture: 'x86', monthly_prices: prices(8.49, ['fsn1', 'nbg1', 'hel1', 'ash']) },
    { name: 'cpx32', cores: 4, memory: 8, disk: 160, cpu_type: 'shared', architecture: 'x86', monthly_prices: prices(15.49, ['fsn1', 'nbg1', 'hel1', 'ash']) },
    { name: 'cax21', cores: 4, memory: 8, disk: 80, cpu_type: 'shared', architecture: 'arm', monthly_prices: prices(7.79) },
    { name: 'ccx23', cores: 4, memory: 16, disk: 160, cpu_type: 'dedicated', architecture: 'x86', monthly_prices: prices(31.49) },
    { name: 'cpx42', cores: 8, memory: 16, disk: 320, cpu_type: 'shared', architecture: 'x86', monthly_prices: prices(28.49) },
    { name: 'cpx52', cores: 12, memory: 24, disk: 480, cpu_type: 'shared', architecture: 'x86', monthly_prices: prices(41.99) },
  ],
  images: [
    { name: 'debian-12', description: 'Debian 12', architectures: ['arm', 'x86'] },
    { name: 'debian-13', description: 'Debian 13', architectures: ['arm', 'x86'] },
    { name: 'ubuntu-22.04', description: 'Ubuntu 22.04', architectures: ['arm', 'x86'] },
    { name: 'ubuntu-24.04', description: 'Ubuntu 24.04', architectures: ['arm', 'x86'] },
  ],
  networks: [{ id: '4711', name: 'cluster', ip_range: '10.0.0.0/16', network_zones: ['eu-central'] }],
  firewalls: [{ id: '91', name: 'flotila-nodes' }, { id: '92', name: 'ssh-office' }],
  ssh_keys: [{ id: '7', name: 'ops' }, { id: '8', name: 'peter' }],
}
function cloudsMock(method, p, body) {
  if (p === '/api/clouds') return structuredClone(clouds)
  const m = p.match(/^\/api\/clouds\/([^/]+)(\/options)?$/) ?? fail(404, 'not found')
  const name = decodeURIComponent(m[1])
  const i = clouds.findIndex((c) => c.name === name)
  if (m[2]) return i < 0 ? fail(404, 'not found') : structuredClone(clouds[i].provider === 'digitalocean' ? doOptions : cloudOptions)
  if (method === 'GET') return structuredClone(clouds[i] ?? fail(404, 'not found'))
  if (method === 'DELETE') {
    if (groups.some((g) => g.cloud === name)) fail(409, `autoscaling group ${groups.find((g) => g.cloud === name).name} uses this account`)
    clouds.splice(i, 1); return null
  }
  const provider = body.provider || 'hetzner'
  const pname = provider === 'digitalocean' ? 'DigitalOcean' : 'Hetzner Cloud'
  if (!['hetzner', 'digitalocean'].includes(provider)) fail(422, 'provider: hetzner or digitalocean')
  if (i >= 0 && clouds[i].provider !== provider) fail(422, 'provider: cannot change; make a new account')
  if (!body.token && i < 0) fail(422, provider === 'digitalocean' ? 'token: a DigitalOcean personal access token (read & write, or the droplet, VPC, SSH key, tag, region, size and image scopes)' : 'token: a Hetzner Cloud API token (read & write)')
  if (body.token === 'bad') fail(422, `token: ${pname} did not accept it (unable to authenticate)`)
  const c = i >= 0 ? { ...clouds[i], updated: new Date().toISOString() } : { name, provider, token_set: true, created: new Date().toISOString(), created_by: 'peter' }
  if (i >= 0) clouds[i] = c; else clouds.push(c)
  return structuredClone(c)
}
function groupsMock(method, p, body, url) {
  if (p.startsWith('/api/clouds')) return cloudsMock(method, p, body)
  if (p === '/api/autoscaling') return structuredClone(groups)
  const m = p.match(/^\/api\/autoscaling\/([^/]+)(\/check)?$/) ?? fail(404, 'not found')
  const name = decodeURIComponent(m[1])
  const i = groups.findIndex((g) => g.name === name)
  if (m[2]) { if (i < 0) fail(404, 'not found'); groups[i].status.checked = new Date().toISOString(); return structuredClone(groups[i]) }
  if (method === 'GET') return structuredClone(groups[i] ?? fail(404, 'not found'))
  if (method === 'DELETE') {
    if (i < 0) fail(404, 'not found')
    if (groups[i].status.nodes.some((n) => n.server_id)) fail(409, 'the group still has servers: set min and max to 0 and wait until they are removed')
    groups.splice(i, 1); return null
  }
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, `autoscaling group name "${name}": lowercase letters, digits and single dashes`)
  const old = groups[i]
  const acct = clouds.find((c) => c.name === body.cloud) ?? fail(422, `cloud: no cloud account "${body.cloud}" (add one first)`)
  if (acct.provider !== (body.digitalocean ? 'digitalocean' : 'hetzner')) fail(422, `cloud: ${acct.name} is a ${acct.provider} account`)
  if (body.digitalocean) {
    const d = body.digitalocean
    const v = doOptions.vpcs.find((x) => x.id === d.vpc)
    if (v && v.region !== d.region) fail(422, `digitalocean.vpc: ${v.name} is in ${v.region}, not in ${d.region}`)
    for (const t of d.tags ?? []) if (/^flotila/i.test(t)) fail(422, `digitalocean.tags: "${t}": tags starting with flotila are flotila's own`)
    body = { ...body, hetzner: { server_types: null, location: '', image: '', network: '' }, digitalocean: { ...d, image: d.image || 'ubuntu-24-04-x64' } }
  }
  const g = { ...body, name, desired: body.desired ?? old?.desired ?? body.min,
    status: old?.status ?? { ready: 0, joining: 0, cpu_percent: 0, memory_percent: 0, nodes: [], decision: '' },
    events: [{ time: new Date().toISOString(), type: 'config', message: `${body.enabled ? 'enabled' : 'disabled'} by peter: ${body.min}–${body.max} servers, desired ${body.desired ?? body.min}` }, ...(old?.events ?? [])] }
  if (i >= 0) groups[i] = g; else groups.push(g)
  return structuredClone(g)
}

// ---- image watches ----
const hoursAgo = (n) => new Date(Date.now() - n * 36e5).toISOString()
const watches = [
  { name: 'ghost-sites', selector: { labels: { template: 'ghost' }, project: 'sites' }, policy: 'minor', action: 'rollout',
    rollout: { batch_size: 2, first_batch: 1, wait_seconds: 300, backup: true }, every_minutes: 360, created_by: 'peter', last_check: hoursAgo(2) },
  { name: 'storefront', selector: { labels: { team: 'storefront' } }, policy: 'patch', action: 'notify',
    rollout: { backup: false }, every_minutes: 1440, created_by: 'eva', last_check: hoursAgo(9),
    last_error: 'ghcr.io/acme/shop-api: 401 Unauthorized (private repository; only public registries and flotila\'s own)' },
]
function checkMock(w, { act = false, retry = false } = {}) {
  const now = new Date().toISOString()
  const sel = w.selector ?? {}
  const prev = Object.fromEntries((w.apps ?? []).map((a) => [a.id, a]))
  const out = []
  for (const a of apps) {
    if (!matches(sel, a) || (sel.project && a.project !== sel.project) || (sel.environment && a.environment !== sel.environment)) continue
    const r = { id: a.id, image: a.image, status: 'current' }
    const tag = a.image.split(':')[1]
    if (a.project === 'shop' && a.name === 'api') Object.assign(r, { status: 'skipped', detail: 'built from git' })
    else if (!tag || tag === 'latest') Object.assign(r, { status: 'skipped', detail: 'no tag (latest or digest): pin a version to watch it' })
    else if (a.image.startsWith('ghost:5.116')) {
      const p = prev[a.id]
      Object.assign(r, { newest: w.policy === 'patch' ? '5.116.2' : w.policy === 'minor' ? '5.120' : '6.4', status: 'update', found: p?.found ?? now })
      if (p?.rollout && p.newest === r.newest && !(retry && p.status === 'failed')) Object.assign(r, { rollout: p.rollout, status: p.status, detail: p.detail })
      else if (w.action === 'rollout') r.detail = act ? '' : 'would roll out'
    }
    out.push(r)
  }
  if (act && w.action === 'rollout') {
    const ids = out.filter((r) => r.status === 'update').map((r) => r.id)
    if (ids.length) {
      const ro = startRollout({ selector: { ...sel, apps: ids }, patch: { image: 'ghost:' + out.find((r) => r.id === ids[0]).newest },
        batch_size: w.rollout?.batch_size || 2, first_batch: w.rollout?.first_batch || 1, wait_seconds: w.rollout?.wait_seconds ?? 60, backup: !!w.rollout?.backup })
      for (const r of out) if (ids.includes(r.id)) Object.assign(r, { status: 'rollout', rollout: ro.id, detail: `rollout ${ro.id} started` })
    }
  }
  return { ...w, apps: out, last_check: now }
}
// First results: one app's rollout failed earlier.
for (const w of watches) { Object.assign(w, checkMock(w), { last_check: w.last_check }); for (const a of w.apps) if (a.detail === 'would roll out') delete a.detail }
{ const f = watches[0].apps.find((a) => a.id === 'sites--production--clinic'); if (f) Object.assign(f, { status: 'failed', rollout: 'r-0412', detail: 'rollout r-0412 failed; not retried for 5.120 (check with retry=true to try again)' }) }
function watchesMock(method, p, body, url) {
  if (p === '/api/watches') return structuredClone(watches)
  const m = p.match(/^\/api\/watches\/([^/]+)(\/check)?$/) ?? fail(404, 'not found')
  const name = decodeURIComponent(m[1])
  const i = watches.findIndex((w) => w.name === name)
  if (m[2]) {
    if (i < 0) fail(404, 'not found')
    const dry = url.searchParams.get('dry_run') === 'true'
    const r = checkMock(watches[i], { act: !dry, retry: url.searchParams.get('retry') === 'true' })
    if (!dry) watches[i] = r
    return structuredClone(r)
  }
  if (method === 'GET') return structuredClone(watches[i] ?? fail(404, 'not found'))
  if (method === 'DELETE') { if (i < 0) fail(404, 'not found'); watches.splice(i, 1); return null }
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, `watch "${name}": lowercase letters, digits and dashes`)
  if (!Object.keys(body?.selector?.labels ?? {}).length) fail(422, 'selector.labels: at least one label')
  const e = body.every_minutes || 360
  if (e < 15 || e > 10080) fail(422, 'every_minutes: 15 to 10080')
  const w = { ...body, name, policy: body.policy || 'minor', action: body.action || 'notify', every_minutes: e, created_by: me.name,
    last_check: watches[i]?.last_check, apps: watches[i]?.apps }
  if (i >= 0) watches[i] = w; else watches.push(w)
  return structuredClone(w)
}

// ---- system: version, schema, upgrade backups ----
// ?readonly in the URL starts the demo in the middle of an upgrade.
const sysAgo = (n) => new Date(Date.now() - n * 864e5).toISOString()
// ?nooversub: the cluster's Nomad has memory oversubscription off (memory_max_mb refused).
const mockOversub = !new URLSearchParams(location.search).has('nooversub')
const oversubHint = 'nomad operator scheduler set-config -memory-oversubscription=true'
// ?mock&fresh: a cluster just installed (see the end of this file); the
// optional parts are not set up, so the sidebar leaves their pages out.
const freshMock = typeof location !== 'undefined' && new URLSearchParams(location.search).has('fresh')
const sysState = {
  version: 'dev', schema: 2, stored_schema: 2, memory_oversubscription: mockOversub,
  cli: { min: 'v0.55.0', recommended: 'v0.55.0' },
  backup_repository: !noBackupsDemo,
  features: Object.fromEntries(['logs', 'traces', 'autoscaling', 'approvals', 'access', 'builds', 'shared_storage', 'rollouts', 'watches', 'oncall', 'incidents'].map((k) => [k, !freshMock])),
  read_only: new URLSearchParams(location.search).has('readonly') ? 'a migration to schema v3 is running' : '',
  history: [
    { from: 0, to: 1, at: sysAgo(41), by: 'v0.7.0', backup: '20261029T101500-v0', note: 'register projects of apps and databases from before projects' },
    { from: 1, to: 2, at: sysAgo(6), by: 'v0.9.0', backup: '20261204T081210-v1', note: 'store app and database specs in their current form' },
    { from: 2, to: 2, at: sysAgo(2), by: 'v0.9.0', backup: '20261208T151002-v2', note: 'restored by peter' },
  ],
  backups: ['20261029T101500-v0', '20261204T081210-v1', '20261208T151002-v2'],
}
// The demo's upgrade finishes after 45 s.
if (sysState.read_only) setTimeout(() => {
  sysState.history.push({ from: 2, to: 3, at: new Date().toISOString(), by: 'v1.0.0', backup: '20261210T090000-v2', note: 'keep watch results per tag' })
  sysState.backups.push('20261210T090000-v2')
  Object.assign(sysState, { version: 'v1.0.0', schema: 3, stored_schema: 3, read_only: '' })
}, 45000)
function systemMock(method, p, body) {
  let m
  if (p === '/api/policies') {
    if (method === 'PUT') { mockCheckPolicies(body.policies, null); globalPolicies = body.policies ?? [] }
    return { policies: structuredClone(globalPolicies) }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/policies\/violations$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1]))
    if (!pr) fail(404, 'project not found')
    const ps = mockPoliciesFor(pr)
    const findings = []
    const add = (kind, x, deny, warn) => { if (deny.length || warn.length) findings.push({ kind, id: x.id, environment: x.environment, ...(deny.length ? { deny } : {}), ...(warn.length ? { warn } : {}) }) }
    for (const a of apps.filter((x) => x.project === pr.name)) {
      const deny = [], warn = []
      for (const po of ps.filter((po) => !po.environments?.length || po.environments.includes(a.environment))) {
        const out = po.mode === 'warn' ? warn : deny
        for (const sv of a.services) {
          if (po.min_instances && sv.port && (sv.autoscale?.min ?? sv.count) < po.min_instances) out.push(`${po.name}: service ${sv.name}: ${sv.autoscale?.min ?? sv.count} instances, at least ${po.min_instances}`)
          if (po.max_memory_mb && sv.memory_mb > po.max_memory_mb) out.push(`${po.name}: service ${sv.name}: ${sv.memory_mb} MB memory, at most ${po.max_memory_mb}`)
          if (po.max_memory_max_mb && Math.max(sv.memory_max_mb ?? 0, sv.memory_mb) > po.max_memory_max_mb) out.push(`${po.name}: service ${sv.name}: may use ${Math.max(sv.memory_max_mb ?? 0, sv.memory_mb)} MB memory (memory_max_mb), at most ${po.max_memory_max_mb}`)
          if (po.verify && a.domains?.length && sv.port && !sv.verify) out.push(`${po.name}: service ${sv.name}: set verify (deploy verification)`)
          if (po.node_pools) for (const pool of mockPools(sv.placement)) if (!mockPoolOK(po.node_pools, pool)) out.push(`${po.name}: service ${sv.name}: runs in node pool ${pool}, allowed: ${po.node_pools.join(', ')}`)
          const c = sv.container ?? {}
          if (po.container?.read_only && !c.read_only) out.push(`${po.name}: service ${sv.name}: set container.read_only (a read-only root filesystem)`)
          if (po.container?.no_new_privileges && !c.no_new_privileges) out.push(`${po.name}: service ${sv.name}: set container.no_new_privileges`)
          if (po.container?.cap_drop_all && !(c.cap_drop ?? []).includes('ALL')) out.push(`${po.name}: service ${sv.name}: set container.cap_drop to ["ALL"]`)
          if (po.container?.non_root && !c.user && a.image) out.push(`${po.name}: service ${sv.name}: image ${a.image} runs as root; set container.user to a non-root user (uid:gid)`)
        }
        if (po.no_latest && !a.source && /:latest$|^[^:]+$/.test(a.image ?? '')) out.push(`${po.name}: image ${a.image}: give a version tag, not latest`)
      }
      if (a.image) { const v = licenseMock(a, ps); deny.push(...(v.deny ?? [])); warn.push(...(v.warn ?? [])) }
      add('app', a, deny, warn)
    }
    for (const d of dbs.filter((x) => x.project === pr.name)) {
      const deny = []
      for (const po of ps.filter((po) => po.mode !== 'warn' && (!po.environments?.length || po.environments.includes(d.environment)))) {
        if (po.backups && !d.backup && d.kind !== 'redis') deny.push(`${po.name}: set a backup schedule`)
        if (po.node_pools) for (const pool of mockPools(d.placement)) if (!mockPoolOK(po.node_pools, pool)) deny.push(`${po.name}: runs in node pool ${pool}, allowed: ${po.node_pools.join(', ')}`)
      }
      add('addon', d, deny, [])
    }
    findings.sort((a, b) => (!!b.deny - !!a.deny) || a.id.localeCompare(b.id))
    return { policies: ps.length, findings }
  }
  if (p === '/api/system') {
    const { read_only, ...rest } = sysState
    return structuredClone({ ...rest, apps_domain: appsDomainMock?.domain ?? '', ...(read_only ? { read_only, migrating_to: 3 } : {}), ...(me.role === 'admin' ? {} : { backups: undefined }),
      features: { ...rest.features, autoscaling: me.role === 'admin' && rest.features.autoscaling, builds: !!(regMock.address || regMock.domain) } })
  }
  const b = body?.backup ?? fail(400, 'body: {"backup": "<name from GET /api/system>"}')
  if (!sysState.backups.includes(b)) fail(404, 'not found')
  const v = +b.split('-v')[1]
  if (v !== sysState.schema) fail(409, `backup ${b} is schema v${v}; restore it with a flotila that knows v${v} (this one knows v${sysState.schema})`)
  if (sysState.read_only) fail(409, 'a migration to v3 is running')
  sysState.history.push({ from: sysState.stored_schema, to: v, at: new Date().toISOString(), by: sysState.version, backup: b, note: `restored by ${me.name}` })
  return { restored: 57, schema: v, kept: ['flotila/apps/sites--production--studio', 'flotila/rollouts/r-0451'] }
}
// Writes while read-only, as the server: 503 (plan, logout, restore and dry runs pass).
function readOnlyGate(method, p, url, body) {
  if (!sysState.read_only || method === 'GET') return
  if (['/api/plan', '/api/logout', '/api/login', '/api/system/restore', '/api/import/compose', '/api/import/docker-run', '/api/import/heroku', '/api/import/render', '/api/import/kubernetes', '/api/import/dotenv', '/api/seal', '/api/as-code'].includes(p) || url.searchParams.get('dry_run') === 'true' || body?.dry_run) return
  fail(503, 'read-only: ' + sysState.read_only)
}
export const mockSystem = sysState

// Show as code (POST /api/as-code), as the server renders it: secrets as
// ${NAME} (file), <set me> (curl) and sensitive variables (Terraform).
function asCodeMock(body) {
  const { kind, id = '' } = body ?? {}
  let spec = body?.spec
  const SET = '<set me>'
  const isRef = (v) => /^\$\{\{[^{}]+\}\}$/.test(v ?? '')
  const yq = (s) => (/^[\w./@-]+$/.test(s) && !/^(true|false|null|yes|no|~|\d.*)$/i.test(s) ? s : JSON.stringify(s))
  const yaml = (v, ind = '') => {
    if (v === null) return 'null'
    if (Array.isArray(v)) return v.length ? v.map((e) => `\n${ind}- ${yaml(e, ind + '  ').replace(/^\n\s*/, '')}`).join('') : '[]'
    if (typeof v === 'object') { const ks = Object.keys(v).sort(); return ks.length ? ks.map((k) => `\n${ind}${yq(k)}: ${yaml(v[k], ind + '  ')}`.replace(/: \n/, ':\n')).join('') : '{}' }
    return typeof v === 'string' ? yq(v) : String(v)
  }
  const hs = (s) => JSON.stringify(s).replace(/([$%])\{/g, '$1$1{')
  const hcl = (v, ind = '  ') => {
    if (v && typeof v === 'object' && v.raw) return v.raw
    if (v === null) return 'null'
    if (Array.isArray(v)) return v.some((e) => e && typeof e === 'object') ? `[\n${v.map((e) => `${ind}  ${hcl(e, ind + '  ')},`).join('\n')}\n${ind}]` : `[${v.map((e) => hcl(e, ind)).join(', ')}]`
    if (typeof v === 'object') { const ks = Object.keys(v).sort(); const w = Math.max(0, ...ks.map((k) => k.length)); return ks.length ? `{\n${ks.map((k) => `${ind}  ${k.padEnd(w)} = ${hcl(v[k], ind + '  ')}`).join('\n')}\n${ind}}` : '{}' }
    return typeof v === 'string' ? hs(v) : String(v)
  }
  const tf = (type, name, attrs, vars = []) => vars.map((n) => `variable "${n}" {\n  type      = string\n  sensitive = true\n}\n\n`).join('') +
    `resource "${type}" "${name.replace(/\W/g, '_')}" {\n${(() => { const ks = Object.keys(attrs); const w = Math.max(...ks.map((k) => k.length)); return ks.map((k) => `  ${k.padEnd(w)} = ${hcl(attrs[k])}`).join('\n') })()}\n}\n`
  const curl = (path, b) => `curl -fsS -X PUT "$FLOTILA_URL${path}" \\\n  -H "Authorization: Bearer $FLOTILA_TOKEN" \\\n  -H 'Content-Type: application/json' \\\n  --data-binary @- <<'EOF'\n${JSON.stringify(b, null, 2)}\nEOF\n`
  const file = (doc) => `# flotila.yaml: flotila plan / flotila apply (or paste it into a project's file).${yaml(doc)}\n`
  const cli = (project, names, saved) => `${saved ? `# The whole project as a file:\nflotila export ${project} -o flotila.yaml\n\n` : ''}# Save the flotila.yaml tab as flotila.yaml, then:\n${names.length ? '# the file reads ${NAME} from the environment:\n' + names.map((n) => `export ${n}='${SET}'`).join('\n') + '\n' : ''}flotila plan -f flotila.yaml\nflotila apply -f flotila.yaml\n`
  const split = (s) => s.split('--')
  const proj = (name) => { const pr = projects.find((x) => x.name === name); return { project: name, ...(pr?.description ? { description: pr.description } : {}) } }
  if (kind === 'app' || kind === 'addon') {
    const saved = !spec
    const rec = (kind === 'app' ? apps : dbs).find((x) => x.id === id)
    if (saved && !rec) fail(404, 'not found')
    const [project, environment, name] = split(id)
    if (!name) fail(422, 'id: <project>--<environment>--<name>')
    if (kind === 'addon') {
      spec ??= { kind: rec.kind, version: rec.version, ...(rec.backup ? { backup: rec.backup } : {}), ...(rec.pg_extensions ? { pg_extensions: rec.pg_extensions } : {}) }
      const entry = Object.fromEntries(Object.entries(spec).filter(([k, v]) => !['project', 'environment', 'name', 'insights', 'masking', 'placement'].includes(k) && v !== '' && v != null))
      return { kind, yaml: file({ ...proj(project), environments: { [environment]: { addons: { [name]: entry } } } }), cli: cli(project, [], saved),
        curl: curl(`/api/addons/${id}`, { ...entry, project, environment, name }), terraform: tf('flotila_addon', name, { project, environment, name, ...entry }),
        notes: ["The database's password is generated by flotila and never part of its description (flotila addon connect, or a link's DATABASE_URL)."] }
    }
    spec ??= { image: rec.image, env: Object.fromEntries((appDetail(id)?.env_keys ?? ['DATABASE_URL']).map((k) => [k, ''])), env_groups: rec.env_groups,
      services: rec.services.map((s) => ({ name: s.name, ...(s.port ? { port: s.port } : {}), count: s.count, ...(s.domains?.length ? { domains: s.domains } : {}) })) }
    const env = spec.env ?? {}, secrets = Object.keys(env).filter((k) => !isRef(env[k])).sort()
    const fill = (to) => Object.fromEntries(Object.entries(env).map(([k, v]) => [k, isRef(v) ? v : to(k)]))
    const entry = Object.fromEntries(Object.entries(spec).filter(([k, v]) => !['project', 'environment', 'name', 'env'].includes(k) && v != null && !(Array.isArray(v) && !v.length)))
    if (entry.source) delete entry.source.token
    const links = (entry.addons ?? []).map((l) => ({ ...l, addon: split(l.addon).pop() }))
    const withEnv = (e, ls) => ({ ...entry, ...(Object.keys(env).length ? { env: e } : {}), ...(ls.length ? { addons: ls } : {}) })
    const tfEnv = fill((k) => ({ raw: `var.${k.toLowerCase()}` }))
    return { kind, secrets, cli_only: !saved && secrets.length > 0,
      yaml: file({ ...proj(project), environments: { [environment]: { apps: { [name]: withEnv(fill((k) => (saved ? null : '${' + k + '}')), links) } } } }),
      cli: cli(project, saved ? [] : secrets, saved) + (saved && secrets.length ? `\n# Saved env values are never shown (null in the file keeps them); change one with:\n${secrets.map((k) => `flotila env set -a ${project}/${environment}/${name} ${k}='${SET}'`).join('\n')}\n` : ''),
      curl: curl(`/api/apps/${id}`, { ...withEnv(fill(() => SET), entry.addons ?? []), project, environment, name }),
      terraform: tf('flotila_app', name, { project, environment, name, ...withEnv(tfEnv, entry.addons ?? []) }, secrets.map((k) => k.toLowerCase())) }
  }
  if (kind === 'project') {
    const pr = spec ?? projects.find((x) => x.name === id)
    if (!pr) fail(404, 'not found')
    const envs = (pr.environments ?? ['production']).filter((e) => !/^(pr-|br-)/.test(e))
    const fields = { ...(pr.description ? { description: pr.description } : {}) }
    return { kind, yaml: file({ project: id, ...fields, environments: Object.fromEntries(envs.map((e) => [e, {}])) }), cli: cli(id, [], !spec),
      curl: curl(`/api/projects/${id}`, { description: pr.description ?? '', environments: envs }), terraform: tf('flotila_project', id, { name: id, ...fields, environments: envs }),
      notes: ['flotila apply adds environments and never removes one; apps, databases and env groups the file leaves out are kept unless you pass -prune.'] }
  }
  if (kind === 'env_group') {
    const parts = id.split('/'), [project, environment, name] = parts.length === 3 ? parts : [parts[0], '', parts[1]]
    if (!project || !name) fail(422, 'id: <project>/<name> or <project>/<environment>/<name>')
    const env = spec?.env ?? {}, secrets = Object.keys(env).filter((k) => !isRef(env[k])).sort()
    const kept = Object.values(env).some((v) => v === null)
    const g = { ...(spec?.description ? { description: spec.description } : {}), ...(Object.keys(env).length ? { env: Object.fromEntries(Object.entries(env).map(([k, v]) => [k, v === null ? null : isRef(v) ? v : '${' + k + '}'])) } : {}) }
    const doc = environment ? { ...proj(project), environments: { [environment]: { env_groups: { [name]: g } } } } : { ...proj(project), env_groups: { [name]: g }, environments: {} }
    return { kind, secrets, cli_only: !kept && secrets.length > 0, yaml: file(doc), cli: cli(project, kept ? [] : secrets, false),
      curl: curl(`/api/projects/${project}/env-groups/${name}${environment ? `?environment=${environment}` : ''}`, { description: spec?.description ?? '', ...(kept ? {} : { env: Object.fromEntries(Object.entries(env).map(([k, v]) => [k, isRef(v) ? v : SET])) }) }),
      terraform: tf('flotila_env_group', environment ? `${name}_${environment}` : name, { project, ...(environment ? { environment } : {}), name, ...(spec?.description ? { description: spec.description } : {}), ...(secrets.length ? { env: Object.fromEntries(secrets.map((k) => [k, { raw: `var.${k.toLowerCase()}` }])) } : {}) }, secrets.map((k) => k.toLowerCase())) }
  }
  if (kind === 'alert_rule' || kind === 'check') {
    if (!spec) fail(422, `${kind}: give the form's spec`)
    if (!id || (kind === 'check' && !id.includes('--'))) fail(422, kind === 'check' ? 'id: <project>--<name>' : "id: the rule's name")
    const b = JSON.parse(JSON.stringify(spec))
    for (const st of b.steps ?? []) { if (st.body_secret) delete st.body; for (const h of st.headers ?? []) if (h.secret || /^(authorization|cookie|x-api-key)$/i.test(h.name)) delete h.value }
    const [project, name] = split(id)
    const of = kind === 'check' ? project : b.project
    const { project: _p, name: _n, ...entry } = b
    const list = (key, n) => ({ yaml: file({ ...proj(of), environments: { production: {} }, [key]: { [n]: entry } }), cli: cli(of, [], false) })
    if (kind === 'check') return { kind, curl: curl(`/api/checks/${id}`, { ...b, project, name }), ...list('checks', name) }
    return { kind, curl: curl(`/api/alerts/rules/${id}`, b), ...(of ? list('alerts', id) : { notes: ["flotila.yaml holds a project's own rules; the built-in ones and rules for every project are set here or with the API."] }) }
  }
  fail(422, 'kind: app, database, project, env_group, alert_rule or check')
}
// docker-compose import: a rough line-based reading (services, image, first
// port, Traefik Host rule); the server's converter does much more.
// GET /api/detect: a made-up repository by its name (…-config has a
// project file, …-static a Vite site, others Node with Postgres).
function detectMock(url) {
  const q = url.searchParams
  const raw = (q.get('repo') ?? '').trim().replace(/^git@([^:]+):/, 'https://$1/').replace(/\.git$/, '').replace(/\/$/, '')
  if (!/^https:\/\/[A-Za-z0-9.-]+(:\d+)?\/[A-Za-z0-9._~/-]+$/.test(raw)) fail(422, 'repo: an https URL of a git repository (or git@host:owner/name)')
  if (raw.includes('private')) fail(404, 'github: Not Found (404) (a private repository needs a GitHub App or git connection that can see it)')
  const dir = (q.get('path') ?? '').replace(/^\/+|\/+$/g, '')
  const base = (dir || raw).split('/').at(-1).toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 30) || 'app'
  const ref = q.get('ref') || 'main'
  const at = (f) => (dir ? `${dir}/${f}` : f)
  const isStatic = raw.endsWith('-static'), isConfig = raw.endsWith('-config')
  const stack = isStatic ? { kind: 'static', port: 8080, builder: 'static', static: { command: 'npm ci && npm run build', dir: 'dist', spa: true } }
    : { kind: 'node', port: 3000, builder: 'auto', db: 'postgres', db_why: 'DATABASE_URL in .env.example' }
  const src = { repo: raw, ref, builder: stack.builder, ...(dir ? { context: dir } : {}), ...(stack.static ? { static: stack.static } : {}) }
  const out = {
    repo: raw, ref, ...(dir ? { path: dir } : {}), via: raw.startsWith('https://github.com/acme/') ? 'github' : 'public',
    ...(raw.startsWith('https://github.com/acme/') ? { connection: 'acme' } : {}), name: /^[a-z]/.test(base) ? base : `app-${base}`, stack,
    files: isStatic ? [at('package.json')] : [at('.env.example'), at('package.json')],
    ...(stack.db ? { database: { kind: 'postgres', why: stack.db_why, env_var: 'DATABASE_URL' } } : {}),
    app: { source: src, services: [{ name: 'web', port: stack.port }] },
  }
  if (out.via === 'github') src.github = 'acme'
  if (isConfig) {
    const project = q.get('project') || base, env = q.get('environment') || 'production'
    out.files.unshift(at('flotila.yaml'))
    out.config = { path: at('flotila.yaml'), kind: 'project', file: `project: ${project}\nenvironments:\n  ${env}:\n    apps:\n      web:\n        source:\n          repo: ${raw}\n        services:\n          - name: web\n            port: 3000\n` }
  }
  return out
}

function importMock(body, url) {
  const given = typeof body === 'object' && body ? body.files ?? {} : {}
  const src = typeof body === 'object' && body ? body.compose : body
  if (typeof src !== 'string' || !/^services:/m.test(src)) fail(400, 'no services: not a compose file?')
  // Local files it references: env_file entries and file: sources.
  const refs = new Map()
  const clean = (p) => p.replace(/^\.\//, '')
  for (const m of src.matchAll(/^\s+env_file:\s*\[?\s*["']?([^"'\]\s]+)/gm)) refs.set(clean(m[1]), 'env_file')
  for (const m of src.matchAll(/^\s+file:\s*["']?([^"'\s]+)/gm)) refs.set(clean(m[1]), /\bsecret|token|key|pass/i.test(m[1]) ? 'secret' : 'config')
  const files = [...refs].map(([path, kind]) => ({ path, kind, required: true, provided: given[path] !== undefined }))
  const project = url.searchParams.get('project'), env = url.searchParams.get('environment') || 'production'
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(project ?? '')) fail(400, `project name "${project ?? ''}": lowercase letters, digits and single dashes, at most 30 characters`)
  const svcs = {}
  let cur = null, inServices = false
  for (const line of src.split('\n')) {
    if (/^\S/.test(line)) { inServices = /^services:/.test(line); cur = null; continue }
    if (!inServices) continue
    const s = line.match(/^ {2}([\w.-]+):\s*$/)
    if (s) { cur = svcs[s[1]] = { ports: [] }; continue }
    if (!cur) continue
    const img = line.match(/^\s+image:\s*["']?([^"'\s]+)/)
    if (img) cur.image = img[1]
    const port = line.match(/^\s+(?:ports:\s*\[\s*|-\s*)["']?(?:[\d.]+:)?(?:\d+:)?(\d+)["']?/)
    if (port && /ports|^\s+-/.test(line) && !cur.image?.startsWith('${')) cur.ports.push(+port[1])
    const host = line.match(/Host\(`([^`]+)`\)/)
    if (host) cur.domain = host[1]
  }
  const warnings = ['demo: this is a simplified conversion; the real one also links env variables to databases, keeps commands, volumes and resources']
  const apps = {}, databases = {}
  for (const [n, s] of Object.entries(svcs)) {
    const base = (s.image ?? '').split('/').pop().split(':')[0]
    const kind = { postgres: 'postgres', postgis: 'postgres', mysql: 'mysql', mariadb: 'mysql', redis: 'redis', valkey: 'valkey' }[base]
    if (kind) { databases[n] = { kind }; warnings.push(`${n}: data in its volumes is not migrated: the flotila database starts empty`); continue }
    if (!s.image) warnings.push(`${n}: build cannot be converted: set image or source`)
    const port = s.ports.find((p) => ![22, 443, 5432, 3306, 6379].includes(p))
    if (port && !s.domain) warnings.push(`${n}: no domain: add domains to the service to reach it`)
    apps[n] = { image: s.image ?? '', ...(Object.keys(databases).length ? { addons: Object.keys(databases).map((db) => ({ addon: db })) } : {}),
      services: [{ name: port ? 'web' : n, ...(port ? { port } : {}), ...(port && s.domain ? { domains: [s.domain] } : {}) }] }
  }
  const doc = { environments: { [env]: { ...(Object.keys(apps).length ? { apps } : {}), ...(Object.keys(databases).length ? { addons: databases } : {}) } }, project }
  for (const f of files) if (!f.provided) warnings.push(`${f.kind === 'env_file' ? 'env_file' : f.kind} ${f.path} not read: upload it below`)
  return { project, yaml: `# flotila project ${project}, converted from docker-compose: read the warnings,\n# then flotila plan / flotila apply.\n` + toYAML(doc), warnings, files }
}

// Heroku import: Procfile lines become services (release the release
// command), app.json's name the project, heroku-postgresql/redis add-ons
// linked databases. Simplified: the server also reads env, formation and
// buildpacks.
function importHerokuMock(body, url) {
  const procfile = body?.procfile ?? '', aj = body?.app_json ?? ''
  if (!procfile.trim() && !aj.trim()) fail(400, 'give a Procfile, an app.json or both')
  let j = {}
  if (aj.trim()) { try { j = JSON.parse(aj) } catch (e) { fail(400, 'app.json: ' + e.message) } }
  const project = url.searchParams.get('project') || String(j.name ?? '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(project)) fail(400, project ? `project name "${project}": lowercase letters, digits and single dashes, at most 30 characters` : 'project: give one (app.json has no name)')
  const env = url.searchParams.get('environment') || 'production'
  const repo = j.repository || url.searchParams.get('repo') || '${GIT_REPO}'
  const warnings = ['demo: a simplified conversion; the real one also converts env, formation sizes and buildpacks']
  const services = [], app = { source: { repo, builder: 'railpack' } }
  for (const line of procfile.split('\n')) {
    const m = line.match(/^([\w-]+)\s*:\s*(.+)$/)
    if (!m) continue
    const cmd = /[$&|;<>'"]/.test(m[2]) ? ['sh', '-c', m[2].trim()] : m[2].trim().split(/\s+/)
    if (m[1] === 'release') { app.release = cmd; continue }
    services.push({ name: m[1] === 'web' ? 'web' : m[1].toLowerCase(), command: cmd, ...(m[1] === 'web' ? { port: 5000 } : {}) })
  }
  if (!services.length) { services.push({ name: 'web', port: 5000 }); warnings.push('Procfile: no Procfile: one web service with the start command Railpack detects') }
  if (services.some((x) => x.port)) warnings.push(`${project}: no domain: add domains to the web service to reach it`)
  const databases = {}
  for (const a of j.addons ?? []) {
    const plan = typeof a === 'string' ? a : a.plan ?? ''
    const kind = { 'heroku-postgresql': 'postgres', 'heroku-redis': 'redis' }[plan.split(':')[0]]
    if (!kind) { warnings.push(`app.json: add-on ${plan} has no flotila equivalent: set the env it provided (its URL, keys) by hand`); continue }
    const n = kind === 'postgres' ? 'db' : 'redis'
    databases[n] = { kind }
    ;(app.addons ??= []).push({ addon: n, env: kind === 'postgres' ? 'DATABASE_URL' : 'REDIS_URL' })
  }
  if (repo === '${GIT_REPO}') warnings.push('no repository named: source.repo is ${GIT_REPO} (the https URL of the code)')
  app.services = services
  const doc = { environments: { [env]: { apps: { [project]: app }, ...(Object.keys(databases).length ? { addons: databases } : {}) } }, project }
  return { project, yaml: `# flotila project ${project}, converted from Heroku: read the warnings,\n# then flotila plan / flotila apply.\n` + toYAML(doc), warnings }
}
// Render import: "- type: …" / "name:" lines become apps, databases
// postgres. Simplified: the server reads the whole Blueprint.
function importRenderMock(src, url) {
  if (typeof src !== 'string' || !/^(services|databases|projects):/m.test(src)) fail(400, 'no services or databases: not a render.yaml?')
  const project = url.searchParams.get('project')
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(project ?? '')) fail(400, project ? `project name "${project}": lowercase letters, digits and single dashes, at most 30 characters` : 'project: give one (a render.yaml has no name)')
  const env = url.searchParams.get('environment') || 'production'
  const apps = {}, databases = {}, warnings = ['demo: a simplified conversion; the real one also converts env vars, links, disks, plans and cron jobs']
  let section = '', cur = null
  for (const line of src.split('\n')) {
    if (/^\S/.test(line)) { section = line.replace(/:.*/, ''); cur = null; continue }
    if (/^\s*-\s*type:/.test(line)) cur = { type: line.split(':')[1].trim() }
    const nm = line.match(/^\s*-?\s*name:\s*["']?([\w-]+)/)
    if (nm && section === 'databases' && /^\s*-/.test(line)) { databases[nm[1]] = { kind: 'postgres' }; warnings.push(`${nm[1]}: data is not migrated: pg_dump the Render database and restore it into the new one`) }
    if (nm && section === 'services' && cur && !cur.name) {
      cur.name = nm[1]
      if (cur.type === 'cron') { warnings.push(`${nm[1]}: cron job: a cron entry`); continue }
      apps[nm[1]] = { source: { repo: url.searchParams.get('repo') || '${GIT_REPO}', builder: 'railpack' },
        services: [cur.type === 'worker' ? { name: 'worker' } : { name: 'web', port: 10000 }] }
      if (cur.type === 'web') warnings.push(`${nm[1]}: no domain: add domains to the web service to reach it`)
    }
  }
  const doc = { environments: { [env]: { ...(Object.keys(apps).length ? { apps } : {}), ...(Object.keys(databases).length ? { addons: databases } : {}) } }, project }
  return { project, yaml: `# flotila project ${project}, converted from a Render Blueprint: read the warnings,\n# then flotila plan / flotila apply.\n` + toYAML(doc), warnings }
}

// Kubernetes import: Deployments and StatefulSets by name and image;
// postgres/mysql/redis images databases. Simplified: the server reads
// Services, Ingresses, ConfigMaps, Secrets, probes and the rest.
function importKubernetesMock(src, url) {
  if (typeof src !== 'string' || !/^kind:/m.test(src)) fail(400, 'no Kubernetes objects (kind, metadata.name) found')
  const ns = src.match(/namespace:\s*["']?([a-z0-9-]+)/)?.[1]
  const project = url.searchParams.get('project') || (ns && ns !== 'default' ? ns : '')
  if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(project)) fail(400, project ? `project name "${project}": lowercase letters, digits and single dashes, at most 30 characters` : 'project: give one (the manifests have no namespace to name it after)')
  const env = url.searchParams.get('environment') || 'production'
  const apps = {}, databases = {}, warnings = ['demo: a simplified conversion; the real one also converts Services, Ingresses, ConfigMaps, Secrets, probes, sidecars and CronJobs']
  for (const doc of src.split(/^---\s*$/m)) {
    const kind = doc.match(/^kind:\s*(\w+)/m)?.[1]
    const name = doc.match(/name:\s*["']?([a-z0-9-]+)/)?.[1]
    const image = doc.match(/image:\s*["']?([^\s"']+)/)?.[1]
    if (!['Deployment', 'StatefulSet', 'DaemonSet'].includes(kind) || !name || !image) continue
    const db = { postgres: 'postgres', mysql: 'mysql', mariadb: 'mariadb', redis: 'redis', mongo: 'mongodb' }[image.split('/').pop().split(':')[0]]
    if (db) { databases[name] = { kind: db }; warnings.push(`${name}: data is not migrated: the flotila ${db} starts empty`); continue }
    apps[name] = { image, services: [{ name: 'web', port: Number(doc.match(/containerPort:\s*(\d+)/)?.[1] ?? 0) || undefined }] }
  }
  const doc = { environments: { [env]: { ...(Object.keys(apps).length ? { apps } : {}), ...(Object.keys(databases).length ? { addons: databases } : {}) } }, project }
  return { project, yaml: `# flotila project ${project}, converted from Kubernetes manifests: read the warnings,\n# then flotila plan / flotila apply.\n` + toYAML(doc), warnings }
}

// One-off runs: a non-interactive one succeeds a few seconds after it starts.
const runsByApp = {}
function runsMock(method, id, run, body) {
  const now = Date.now()
  const list = (runsByApp[id] ??= [
    { id: '5f0e2a91', job: `${id}--run-5f0e2a91`, command: ['bin/rails', 'db:seed'], interactive: false, user: me.name, image: 'ghcr.io/acme/shop:1.14.2',
      status: 'succeeded', exit_code: 0, alloc: '9d3b7c11-0000-4000-8000-000000000000', created: new Date(now - 18 * 6e4).toISOString(),
      started: new Date(now - 18 * 6e4 + 4e3).toISOString(), finished: new Date(now - 18 * 6e4 + 31e3).toISOString(), deadline: new Date(now + 42 * 6e4).toISOString() },
  ])
  for (const r of list) {
    if (r.status === 'running' && !r.interactive && now - Date.parse(r.started) > 4000) Object.assign(r, { status: 'succeeded', exit_code: 0, finished: new Date().toISOString() })
  }
  if (method === 'POST') {
    if (!body?.command?.length || !body.command[0]) fail(422, 'command: at least the program')
    if (list.filter((r) => r.status === 'running').length >= 5) fail(409, '5 runs of this app are active; wait or stop one')
    const rid = Math.random().toString(16).slice(2, 10)
    const r = { id: rid, job: `${id}--run-${rid}`, command: body.command, interactive: !!body.interactive, user: me.name, image: apps.find((a) => a.id === id)?.image ?? '',
      status: 'running', alloc: `${rid}-0000-4000-8000-000000000000`, created: new Date().toISOString(), started: new Date().toISOString(),
      deadline: new Date(now + (body.timeout_seconds || 3600) * 1000).toISOString() }
    list.unshift(r)
    return structuredClone(r)
  }
  if (!run) return structuredClone(list)
  const i = list.findIndex((r) => r.id === run)
  if (i < 0) fail(404, 'no such run')
  if (method === 'DELETE') { list.splice(i, 1); return null }
  return structuredClone(list[i])
}

let planSeq = 0
function planMock(p, file, url) {
  if (file?.file) file = Object.entries(file.vars ?? {}).reduce((t, [k, v]) => t.replaceAll('${' + k + '}', v), file.file)
  if (typeof file !== 'string' || !file.trim()) fail(400, 'parse: empty document')
  const name = file.match(/^project:\s*"?([\w-]+)/m)?.[1] ?? fail(400, 'project: required')
  if (!projects.some((x) => x.name === name)) return { project: name, changes: [{ kind: 'project', id: name, action: 'create' }], plan_id: 'new-' + name }
  const was = new Set(exportDoc(name).split('\n').map((l) => l.trim())), now = file.split('\n').map((l) => l.trim()).filter((l) => l && !l.startsWith('#'))
  const changed = now.filter((l) => !was.has(l))
  const prune = url.searchParams.get('prune') === 'true'
  const first = apps.find((a) => a.project === name)
  const changes = changed.length && first ? [{ kind: 'app', id: first.id, action: 'update', fields: [...new Set(changed.map((l) => l.split(':')[0].replace(/^- /, '')))].slice(0, 4) }] : []
  if (changed.some((l) => /^kind:/.test(l))) changes.unshift({ kind: 'addon', id: `${name}--staging--new`, action: 'create' })
  const notes = [], last = apps.filter((a) => a.project === name).at(-1)
  if (last && last !== first && !file.includes(`${last.name}:`)) {
    if (prune) changes.push({ kind: 'app', id: last.id, action: 'delete' })
    else notes.push(`app ${last.id} is not in the file (kept; --prune deletes it)`)
  }
  const id = 'p' + changes.length + ':' + changed.join('|').length
  const out = { project: name, changes, ...(notes.length ? { notes } : {}), plan_id: id }
  if (p === '/api/plan') return out
  if (url.searchParams.get('plan') !== id || ++planSeq % 4 === 0) fail(409, 'the state changed since the plan; plan again', { error: 'x', plan: { ...out, plan_id: id + 'b' } })
  if (file.includes('broken')) {
    out.changes.forEach((c, i) => { if (i === 0) c.done = true; else if (i === 1) c.error = 'image: pull access denied' })
    if (out.changes.length < 2) out.changes[0].error = 'image: pull access denied', delete out.changes[0].done
    fail(422, 'Unprocessable Entity', out)
  }
  out.changes.forEach((c) => (c.done = true))
  return out
}

const fail = (status, msg, body) => { throw Object.assign(new Error(msg), { status, body }) }
const daysAgo = (n) => new Date(Date.now() - n * 864e5).toISOString()
const users = [
  { name: 'peter', role: 'admin', has_password: true, tokens: 1, created: daysAgo(210), projects: [], totp: false, passkeys: 1, sso: {}, bindings: [] },
  { name: 'eva', role: 'deployer', has_password: true, tokens: 0, created: daysAgo(64), projects: ['shop'], totp: true, passkeys: 2, sso: { google: 'eva@firma.sk' }, bindings: [{ project: 'shop', role: 'admin' }] },
  { name: 'marek', role: 'viewer', has_password: false, tokens: 0, created: daysAgo(12), projects: ['shop', 'blog'], totp: false, sso: { google: 'marek@firma.sk', okta: 'marek@firma.sk' }, bindings: [],
    sso_bindings: [{ project: 'shop', role: 'deployer', provider: 'okta' }] },
  { name: 'tomas', role: 'viewer', has_password: true, tokens: 0, created: daysAgo(30), projects: ['blog'], totp: false, passkeys: 0, sso: {}, bindings: [], weak_password: true },
  { name: 'github-ci', role: 'deployer', has_password: false, tokens: 2, created: daysAgo(150), projects: ['shop'], totp: false, sso: {}, bindings: [] },
]
const teams = [
  { name: 'blog-team', description: 'Editors and developers of the blog', members: ['marek'], bindings: [{ project: 'blog', role: 'deployer' }] },
  { name: 'platform-ops', description: 'Platform Ops', members: ['marek'], bindings: [], scim: 'okta' },
]
const userView = (u) => {
  const v = { ...structuredClone(u), bindings: u.bindings ?? [], teams: teams.filter((t) => t.members.includes(u.name)).map((t) => t.name) }
  const st = twoFactorState(u)
  if (st.status) v.two_factor_policy = st
  return v
}
// The two-factor policy (as twofapolicy.go): deployers and admins, 14 days.
// The password policy and the server's refusals (the local estimate's
// hard failures stand in for internal/auth's rules).
const passwordPolicy = { min_length: 10, check_breached: false }
function mockPassword(pw = '', personal = []) {
  const s = strength(pw ?? '', { min: passwordPolicy.min_length, personal })
  if (!s.ok) fail(422, `password: ${s.reason.replace(/\.$/, '')}`)
}
const twoFactorPolicy = { enabled: true, roles: ['admin', 'deployer'], grace_days: 14, exempt_sso: true, since: new Date(Date.now() - 3 * 864e5).toISOString() }
const rankOf = { viewer: 1, deployer: 2, admin: 3 }
const dormancyPolicy = { users_days: 90, tokens_days: 60, warn_days: 7, include_managed: false, exempt_users: ['breakglass'], exempt_tokens: [],
  checked: new Date(Date.now() - 40 * 60e3).toISOString(),
  actions: [{ time: new Date(Date.now() - 6 * 864e5).toISOString(), kind: 'token', user: 'anna', token: '3f9a1c0b7e', token_name: 'old laptop', idle_days: 61 }] }
function dormancyItems(q) {
  const ud = +(q.get('users_days') ?? dormancyPolicy.users_days), td = +(q.get('tokens_days') ?? dormancyPolicy.tokens_days)
  const w = +(q.get('warn_days') ?? dormancyPolicy.warn_days)
  const at = (d) => new Date(Date.now() + d * 864e5).toISOString()
  const all = [
    { kind: 'user', user: 'jakub', role: 'viewer', idle: 87, status: 'warned', warned: at(-4), due: at(3) },
    { kind: 'user', user: 'breakglass', role: 'admin', idle: 210, status: 'kept', reason: 'exempt' },
    { kind: 'token', user: 'ci', token: '7c2e9b41d0', token_name: 'staging deploy', idle: 58, status: 'warn', due: at(w) },
  ]
  return all.filter((x) => (x.kind === 'user' ? ud > 0 && x.idle >= ud - w : td > 0 && x.idle >= td - w))
    .map(({ idle, ...x }) => ({ ...x, idle_days: idle, last_active: at(-idle) }))
}
function twoFactorState(u) {
  const p = twoFactorPolicy
  if (!p.enabled || u.disabled) return {}
  const top = [u.role, ...(u.bindings ?? []).map((b) => b.role), ...teams.filter((t) => t.members.includes(u.name)).flatMap((t) => t.bindings.map((b) => b.role))]
    .reduce((a, b) => (rankOf[b] > rankOf[a] ? b : a))
  if (p.roles.length && !p.roles.includes(top)) return {}
  const sso = Object.keys(u.sso ?? {}).length > 0
  if (!u.has_password && !sso && !u.passkeys) return {}
  if (p.exempt_sso && !u.has_password && sso) return { status: 'exempt' }
  if (u.totp || u.passkeys) return { status: 'ok' }
  const start = Math.max(new Date(p.since).getTime(), new Date(u.created).getTime())
  const deadline = new Date(start + p.grace_days * 864e5)
  return { status: deadline <= Date.now() ? 'blocked' : 'grace', deadline: deadline.toISOString() }
}
const daysAhead = (n) => new Date(Date.now() + n * 864e5).toISOString()
// Token usage (tokenusage.go): what each token used; the report mirrors
// usageReport (suggestions after 14 days, for tokens at least 14 days old).
const allScopes = ['read', 'deploy', 'env', 'logs', 'exec', 'addons', 'admin']
const tokenUsed = {
  '3f9a1c2e': { first: daysAgo(40), last: daysAgo(36), scopes: ['read', 'logs'], projects: ['shop'] },
  a71be004: { first: daysAgo(150), last: hoursAgo(2), scopes: ['read', 'deploy', 'env'], projects: ['shop'] },
  '0c55d9e1': { first: daysAgo(3), last: hoursAgo(5), scopes: ['read', 'deploy'], projects: ['shop'] },
  'ci:shop/web-main': { first: daysAgo(30), last: hoursAgo(2), scopes: ['read', 'deploy'], projects: ['shop'] },
}
function usageReportMock(key, t, withProjects = true) {
  const u = tokenUsed[key]
  const granted = t.scopes?.length ? t.scopes : allScopes
  const rep = { granted_scopes: t.scopes ?? [], used_scopes: [], granted_projects: t.projects ?? [], first: null, last: null, history_days: 0, scopes: {}, used_count: 0, granted_count: granted.length }
  if (!u) return { ...rep, note: 'not used since usage is recorded' }
  rep.used_count = u.scopes.filter((x) => granted.includes(x)).length
  const span = { first: u.first, last: u.last }
  Object.assign(rep, { first: u.first, last: u.last, history_days: Math.floor((Date.now() - new Date(u.first)) / 864e5),
    used_scopes: allScopes.filter((x) => u.scopes.includes(x)), scopes: Object.fromEntries(u.scopes.map((x) => [x, span])) })
  if (withProjects) Object.assign(rep, { used_projects: [...u.projects].sort(), projects: Object.fromEntries(u.projects.map((x) => [x, span])) })
  if (Date.now() - new Date(t.created) < 14 * 864e5) return { ...rep, note: 'the token is younger than 14 days' }
  if (rep.history_days < 14) return { ...rep, note: 'less than 14 days of recorded use' }
  const have = (rep.granted_scopes.length ? rep.granted_scopes : allScopes).filter((x) => x !== 'read')
  const want = have.filter((x) => u.scopes.includes(x))
  if (want.length < have.length) rep.suggested_scopes = want.length ? want : ['read']
  if (withProjects && !u.elsewhere && u.projects.length && (!rep.granted_projects.length || u.projects.length < rep.granted_projects.length)) rep.suggested_projects = [...u.projects].sort()
  if (!rep.suggested_scopes && !rep.suggested_projects) rep.note = 'it uses everything it has'
  return rep
}
const tokens = {
  peter: [{ id: '3f9a1c2e', name: 'laptop scripts', created: daysAgo(40), last_used: daysAgo(36), expires_at: daysAhead(5) }],
  'github-ci': [{ id: 'a71be004', name: 'GitHub Actions: shop', created: daysAgo(150), last_used: hoursAgo(2), allow_ips: ['203.0.113.0/24', '2001:db8:42::/48'] },
    { id: '0c55d9e1', name: 'GitHub Actions: storefront', created: daysAgo(3), expires_at: daysAhead(87), scopes: ['deploy', 'env'] },
    { id: '9d0e3b77', name: 'old deploy script', created: daysAgo(120), last_used: daysAgo(95), expires_at: daysAgo(4) }],
}
const tokenSettings = { max_days: 90 }
const sessionPolicy = { idle_minutes: 60, max_hours: 0, reauth_minutes: 10 }
// Step-up re-authentication: the demo asks once, for the first token made
// in a browser session (the Account page), so the dialog can be seen.
let reauthAsked = false, reauthAt = new Date().toISOString()
// The two-person rule (/api/admin-approval, /api/admin-approvals).
const adminActions = [
  { name: 'admins', title: "Admin accounts: make, raise, change or remove an admin, another admin's tokens and second factors, admin invites, this setting", always: true },
  { name: 'users', title: 'Delete user accounts' },
  { name: 'projects', title: 'Delete projects and environments' },
  { name: 'purge', title: 'Purge apps and databases (no trash, their data, emptying the trash)' },
  { name: 'security_policies', title: 'Change the two-factor, session and password policies' },
  { name: 'hardening', title: 'Change hardening (root token mode, admin allowlist, outbound requests)' },
  { name: 'backups', title: 'Change the backup repository and rotate its keys' },
]
// Off: the demo has one admin, and turning it on needs two.
const adminRule = { enabled: false, actions: [] }
const adminRequests = []
const adminRuleView = () => {
  const admins = users.filter((u) => u.role === 'admin' && !u.disabled).length
  return { ...structuredClone(adminRule), available: adminActions, admins, suspended: adminRule.enabled && admins < 2, pending: adminRequests.filter((a) => a.status === 'pending').length }
}
// Hardening (/api/hardening): the root token's mode and the admin allowlist.
const hardening = {
  root_token: 'full', admin_allow: ['203.0.113.0/24'], admin_domain: 'admin.example.com', edge_enforces: true,
  your_address: '198.51.100.23', dev: false,
  open_paths: ['/hooks/*', '/ping/*', '/badge/*', '/status/*', '/oncall/ical/*', '/ack/*', '/api/scim/*', '/healthz'],
  outbound_private: ['checks'], outbound_classes: ['webhooks', 'checks', 'contacts', 'gitops', 'log_drains'],
  public_shares: false,
}
const hardeningView = () => {
  const admins = users.filter((u) => u.role === 'admin' && !u.disabled).length
  return { ...structuredClone(hardening), admins, root_token_restricted: hardening.root_token === 'break_glass' && admins > 0 }
}
// Lockdown (/api/hardening/lockdown): off, unless ?mock&lockdown.
const lockdownDemo = typeof location !== 'undefined' && new URLSearchParams(location.search).has('lockdown')
let lockdownRec = lockdownDemo
  ? { on: true, scope: 'cluster', since: new Date(Date.now() - 42 * 60000).toISOString(), by: 'peter', reason: 'INC-42: a deploy token leaked in a CI log', allow_tokens: ['ci:shop/deploy'], revoked_sessions: 6, revoked_tokens: 3 }
  : { on: false, lifted_by: 'peter', lifted_at: new Date(Date.now() - 9 * 86400e3).toISOString() }
const lockdownView = () => {
  const v = structuredClone(lockdownRec)
  v.exempt = me.role === 'admin'
  if (!v.exempt) { delete v.reason; delete v.allow_tokens; delete v.revoked_sessions; delete v.revoked_tokens }
  return v
}
function lockdownMock(method, body) {
  if (method === 'POST') {
    const b = body ?? {}
    const reason = (b.reason ?? '').trim()
    if (reason.length < 3 || reason.length > 500) fail(422, 'reason: 3-500 characters')
    const scope = (b.scope ?? '').trim() || 'cluster'
    if (scope !== 'cluster' && !projects.some((x) => x.name === scope)) fail(422, `scope: "${scope}" is neither cluster nor a project`)
    const allow = [...new Set((b.allow_tokens ?? []).map((t) => t.trim()).filter(Boolean))].sort()
    const bad = allow.find((t) => !/^([a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}\/[a-zA-Z0-9_-]{1,64}|ci:[a-z0-9-]{1,63}\/[a-zA-Z0-9_-]{1,64})$/.test(t))
    if (bad) fail(422, `allow_tokens: "${bad}" is not <user>/<token id> or ci:<project>/<rule>`)
    const first = !lockdownRec.on
    lockdownRec = { ...(first ? { on: true, since: new Date().toISOString(), by: me.name, revoked_sessions: 0, revoked_tokens: 0 } : lockdownRec), reason, scope, allow_tokens: allow }
    if (b.revoke_sessions) lockdownRec.revoked_sessions += 4
    if (b.revoke_tokens) lockdownRec.revoked_tokens += 2
  } else if (method === 'DELETE' && lockdownRec.on) {
    lockdownRec = { on: false, lifted_by: me.name, lifted_at: new Date().toISOString() }
  }
  return lockdownView()
}
// Announcements (/api/announcements, #794): none shown, unless
// ?mock&announce (a banner on every page would change every screenshot);
// the System page's admin list always has an ended and a scheduled one.
const announceDemo = typeof location !== 'undefined' && new URLSearchParams(location.search).has('announce')
const annAt = (h) => new Date(Date.now() + h * 3600e3).toISOString()
let announcementsRec = [
  { id: 'an-sat-maint', title: 'Cluster maintenance Saturday 22:00-23:00 UTC', body: 'Nodes restart **one at a time**. Apps with a single instance may be unreachable for a minute; databases fail over to their replica.\n\n- deploys wait until it is over\n- see the [status page](#/uptime)', level: 'warning', starts: annAt(announceDemo ? -2 : 20), ends: annAt(50), dismissible: true, public: true, by: 'peter', created: annAt(-2) },
  { id: 'an-shop-db', title: 'shop: the orders database moves to a new node tonight', level: 'info', starts: annAt(-1), ends: annAt(announceDemo ? 10 : -0.5), projects: ['shop'], dismissible: false, by: 'peter', created: annAt(-1) },
  { id: 'an-old', title: 'Edge certificates renewed', level: 'info', starts: annAt(-72), ends: annAt(-60), dismissible: true, by: 'peter', created: annAt(-72) },
]
let dismissedAnn = []
const annActive = (a) => Date.parse(a.starts) <= Date.now() && (!a.ends || Date.now() < Date.parse(a.ends))
function announcementsMock(method, p, q, body) {
  const admin = me.role === 'admin'
  if (p === '/api/announcements/public') return announcementsRec.filter((a) => a.public && !a.projects?.length && annActive(a)).map(({ id, title, body, level, starts, ends }) => ({ id, title, body, level, starts, ends }))
  let m
  if ((m = p.match(/^\/api\/announcements\/([^/]+)\/dismiss$/))) {
    const a = announcementsRec.find((x) => x.id === decodeURIComponent(m[1]))
    if (!a) fail(404, 'no announcement')
    if (!a.dismissible) fail(422, 'this announcement cannot be dismissed')
    if (!dismissedAnn.includes(a.id)) dismissedAnn.push(a.id)
    return { id: a.id, dismissed: true }
  }
  if ((m = p.match(/^\/api\/announcements\/([^/]+)$/)) && method === 'DELETE') {
    if (!admin) fail(403, 'announcements: an admin of the whole cluster')
    const i = announcementsRec.findIndex((x) => x.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'no announcement')
    announcementsRec.splice(i, 1); return null
  }
  if (method === 'POST') {
    if (!admin) fail(403, 'announcements: an admin of the whole cluster')
    const b = body ?? {}
    const title = (b.title ?? '').trim()
    if (!title || title.length > 120 || /[\r\n]/.test(title)) fail(422, 'title: one line, 1-120 characters')
    if (b.level && !['info', 'warning', 'critical'].includes(b.level)) fail(422, `level "${b.level}": one of info, warning, critical`)
    const starts = b.starts && Date.parse(b.starts) > Date.now() ? new Date(b.starts).toISOString() : new Date().toISOString()
    if (b.ends && (Date.parse(b.ends) <= Date.parse(starts) || Date.parse(b.ends) <= Date.now())) fail(422, 'ends: after starts and in the future')
    const bad = (b.projects ?? []).find((x) => !projects.some((pr) => pr.name === x))
    if (bad) fail(422, `projects: no project "${bad}"`)
    if (b.public && b.projects?.length) fail(422, 'public: only an announcement for everyone (no projects) is shown on the sign-in page')
    const a = { id: 'an-' + Math.random().toString(16).slice(2, 14), title, body: (b.body ?? '').trim(), level: b.level || 'info', starts, ends: b.ends ? new Date(b.ends).toISOString() : undefined,
      projects: b.projects?.length ? b.projects : undefined, dismissible: b.dismissible !== false, public: !!b.public, by: me.name, created: new Date().toISOString() }
    announcementsRec.push(a)
    return { ...a, active: annActive(a) }
  }
  const all = q.get('all') === 'true'
  const rank = { info: 0, warning: 1, critical: 2 }
  const out = announcementsRec.map((a) => ({ ...structuredClone(a), active: annActive(a), dismissed: a.dismissible && dismissedAnn.includes(a.id) }))
  if (all && admin) return out.sort((a, b) => b.starts.localeCompare(a.starts))
  return out.filter((a) => a.active && (!a.dismissed || all)).sort((a, b) => rank[b.level] - rank[a.level] || b.starts.localeCompare(a.starts))
}
// scopes as the server writes them: known names, once, in this order.
const mockScopeOrder = ['read', 'deploy', 'env', 'logs', 'exec', 'addons', 'admin']
function mockScopes(list) {
  for (const v of list ?? []) if (!mockScopeOrder.includes(v)) fail(422, `scopes: "${v}" is not one of ${mockScopeOrder.join(', ')}`)
  return mockScopeOrder.filter((v) => (list ?? []).includes(v))
}
// API rate limits: requests a minute per class (0 = none; missing = default).
const rateDefaults = { read: 1200, write: 300, exec: 300, auth: 300 }
const rateCustom = { write: 120 }
const rateRecent = [
  { credential: 'token:ci-bot/0c55d9e1', class: 'write', at: hoursAgo(0.05), count: 41 },
  { credential: 'ip:198.51.100.23', class: 'auth', at: hoursAgo(0.3), count: 7 },
]
function rateView() {
  return { limits: { ...rateDefaults, ...rateCustom }, defaults: { ...rateDefaults }, custom: Object.keys(rateCustom), recent: structuredClone(rateRecent) }
}
// allow_ips as the server writes them: CIDRs, sorted, at most 20.
function mockAllowIPs(list = []) {
  const out = []
  for (const v of list.flatMap((x) => String(x).split(/[\s,]+/)).filter(Boolean)) {
    const m = /^([0-9a-f:.]+)(?:\/(\d{1,3}))?$/i.exec(v)
    if (!m || (m[1].includes(':') ? +(m[2] ?? 128) > 128 : !/^\d+\.\d+\.\d+\.\d+$/.test(m[1]) || +(m[2] ?? 32) > 32)) fail(422, `allow_ips: "${v}" is not an IPv4/IPv6 address or CIDR range`)
    out.push(m[2] ? v.toLowerCase() : `${m[1].toLowerCase()}/${m[1].includes(':') ? 128 : 32}`)
  }
  const sorted = [...new Set(out)].sort()
  if (sorted.length > 20) fail(422, 'allow_ips: at most 20 ranges')
  return sorted
}
// Invites: the demo's pending ones; tokens of those made here (any other
// token opens the first one, so #/invite/demo shows the page).
// Browser logins of the CLI: any well-formed code is a pending request
// from a laptop (#/cli-auth?code=BCDF-GHJK).
const cliAuths = {}
function cliAuthMock(method, p, body) {
  const m = p.match(/^\/api\/cli-auth\/([^/]+)(?:\/(approve|deny))?$/)
  if (!m) return undefined
  const code = decodeURIComponent(m[1]).toUpperCase().replace(/[\s-]/g, '')
  if (!/^[BCDFGHJKLMNPQRSTVWXZ]{8}$/.test(code)) fail(404, 'no such CLI login request: check the code')
  const c = code.slice(0, 4) + '-' + code.slice(4)
  const r = (cliAuths[c] ??= { code: c, host: 'ada-laptop.local', name: 'cli@ada-laptop.local', addr: '203.0.113.24', agent: 'Go-http-client on Linux',
    created: new Date(Date.now() - 20e3).toISOString(), expires: new Date(Date.now() + 580e3).toISOString(), status: 'pending' })
  const view = () => ({ ...structuredClone(r), max_days: tokenSettings.max_days, default_days: Math.min(90, tokenSettings.max_days || 90) })
  if (method === 'GET') return view()
  if (r.status !== 'pending') fail(409, `this request was ${r.status} already`)
  if (m[2] === 'deny') { r.status = 'denied'; r.user = me.name; return view() }
  const days = parseInt(body?.expires_in || `${Math.min(90, tokenSettings.max_days || 90)}d`)
  if (tokenSettings.max_days && days > tokenSettings.max_days) fail(422, `the expiry is past the cluster's maximum token lifetime of ${tokenSettings.max_days} days`)
  const list = (tokens[me.name] ??= [])
  list.push({ id: Math.random().toString(16).slice(2, 12), name: r.name, created: new Date().toISOString(), expires_at: daysAhead(days),
    ...(body?.scopes?.length ? { scopes: body.scopes } : {}), ...(body?.projects?.length ? { projects: body.projects } : {}) })
  r.status = 'approved'; r.user = me.name
  return view()
}

const invites = [
  { id: 'a1b2c3d4e5f6', role: 'deployer', projects: ['shop'], bindings: [{ project: 'blog', role: 'viewer' }], teams: ['blog-team'], email: 'jana@firma.sk', require_2fa: true, by: 'peter', created: daysAgo(1), expires: daysAhead(6) },
  { id: '0f9e8d7c6b5a', role: 'viewer', by: 'peter', created: daysAgo(9), expires: daysAgo(2) },
]
const inviteTokens = {}
const inviteView = (i) => ({ ...structuredClone(i), projects: i.projects ?? [], bindings: i.bindings ?? [], teams: i.teams ?? [], email: i.email ?? '', expired: new Date(i.expires) <= Date.now() })
function invitesMock(method, p, body) {
  let m
  if (p === '/api/invites' && method === 'GET') return invites.map(inviteView)
  if (p === '/api/invites' && method === 'POST') {
    if (!['viewer', 'deployer', 'admin'].includes(body?.role)) fail(422, `role "${body?.role ?? ''}": one of admin, deployer, viewer`)
    for (const t of body.teams ?? []) if (!teams.some((x) => x.name === t && !x.scim)) fail(422, `teams: no team "${t}"`)
    const days = parseInt(body.expires_in || '7d')
    const inv = { id: Math.random().toString(16).slice(2, 14).padEnd(12, '0'), role: body.role, projects: body.projects ?? [], bindings: checkBindings(body.bindings ?? []), teams: body.teams ?? [],
      email: (body.email ?? '').trim(), require_2fa: !!body.require_2fa, by: me.name, created: new Date().toISOString(), expires: daysAhead(days) }
    invites.push(inv)
    const token = Array.from({ length: 43 }, () => 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'[Math.floor(Math.random() * 64)]).join('')
    inviteTokens[token] = inv.id
    return { invite: inviteView(inv), token, url: `${location.origin}/invite/${token}`, emailed: inv.email && channels.some((c) => c.kind === 'email') ? channels.find((c) => c.kind === 'email').name : '' }
  }
  if ((m = p.match(/^\/api\/invites\/([^/]+)$/)) && method === 'DELETE') {
    const i = invites.findIndex((x) => x.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'no such invite')
    invites.splice(i, 1); return null
  }
  const inviteOf = (tok) => {
    // A fresh cluster: the link bootstrap.sh printed.
    if (!users.length) return { role: 'admin', first: true, by: 'root', expires: daysAhead(1) }
    const inv = inviteTokens[tok] ? invites.find((x) => x.id === inviteTokens[tok]) : invites.find((x) => new Date(x.expires) > Date.now())
    if (!inv) fail(404, 'this invite does not exist, was used or has expired')
    return inv
  }
  if ((m = p.match(/^\/api\/invites\/([^/]+)$/)) && method === 'GET') {
    const inv = inviteOf(decodeURIComponent(m[1]))
    const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
    return { role: inv.role, projects: inv.projects ?? [], bindings: inv.bindings ?? [], teams: inv.teams ?? [], email: inv.email ?? '', by: inv.by, first: !!inv.first, expires: inv.expires,
      require_2fa: !!inv.require_2fa, password_min_length: passwordPolicy.min_length, sso: ssoProviders.map((x) => ({ name: x.name, title: x.title || x.name, kind: x.kind })),
      ...(inv.require_2fa ? { totp: { secret, url: `otpauth://totp/flotila:new%20user?secret=${secret}&issuer=flotila`, setup: 'demo' } } : {}) }
  }
  if ((m = p.match(/^\/api\/invites\/([^/]+)\/accept$/))) {
    const inv = inviteOf(decodeURIComponent(m[1]))
    if (!/^[a-z][a-z0-9-]{1,30}$/.test(body?.username ?? '')) fail(422, `username "${body?.username ?? ''}": 2-31 lowercase letters, digits, dashes`)
    if (users.some((u) => u.name === body.username)) fail(409, `the username ${body.username} is taken; pick another`)
    mockPassword(body.password, [body.username, inv.email])
    if (inv.require_2fa && !/^\d{6}$/.test(body.totp_code ?? '')) fail(422, 'that code does not match; check the time on your phone and try the next one')
    if (!inv.first) invites.splice(invites.indexOf(inv), 1)
    users.push({ name: body.username, role: inv.role, has_password: true, tokens: 0, created: new Date().toISOString(), projects: inv.projects ?? [], totp: !!inv.require_2fa, sso: {}, bindings: inv.bindings ?? [] })
    for (const t of teams) if (inv.teams?.includes(t.name)) t.members.push(body.username)
    signedIn = true; renameMe(body.username)
    return { me: structuredClone(me), ...(inv.require_2fa ? { recovery_codes: ['k3j9x-p2m4q', 'w8r7t-z5n1c', 'h6d2f-b9v3l', 'q4s8g-m1x7y', 'c5n2w-t8k6p', 'r9j3h-v2d4z', 'f7b1x-l3q8m', 'y2p6c-g9w5n'] } : {}) }
  }
}
// The demo signs in as whoever you type; that user becomes the admin you see.
function renameMe(name) {
  if (!name || !/^[a-z][a-z0-9-]{1,30}$/.test(name) || name === me.name) return
  const u = users.find((x) => x.name === me.name)
  if (users.some((x) => x.name === name)) users.splice(users.findIndex((x) => x.name === name), 1)
  if (u) { tokens[name] = tokens[u.name] ?? []; delete tokens[u.name]; u.name = name }
  me.name = name
}
function checkBindings(bs) {
  const seen = new Set()
  for (const b of bs) {
    if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(b.project ?? '')) fail(422, `bindings: invalid project "${b.project}"`)
    if (!['viewer', 'deployer', 'admin'].includes(b.role)) fail(422, `bindings: role "${b.role}" in ${b.project}: one of admin, deployer, viewer`)
    if (seen.has(b.project)) fail(422, `bindings: project ${b.project} twice`)
    seen.add(b.project)
  }
  return [...bs].sort((a, b) => a.project.localeCompare(b.project))
}
const gitConns = [
  { name: 'gitlab', kind: 'gitlab', url: 'https://gitlab.example.com', login: 'peter', base: 'https://flotila.example.com', created: daysAgo(20), created_by: 'peter',
    hook_url: 'https://flotila.example.com/hooks/git/gitlab', apps: [] },
]
const wait = (ms) => new Promise((r) => setTimeout(r, ms))

const secretStores = [
  { project: 'shop', name: 'vault', kind: 'vault', address: 'https://vault.internal:8200', mount: 'secret', kv_version: 2, refresh_minutes: 15, auth: 'approle' },
]
// Audit log streaming sinks (cluster-wide, admins), with where each one is in the event log.
const agoIso = (s) => new Date(Date.now() - s * 1000).toISOString()
const auditSinks = [
  { name: 'siem', kind: 'syslog', address: 'siem.corp.example.com:6514', transport: 'tls', facility: 'authpriv', types: ['audit'], ca_cert: '-----BEGIN CERTIFICATE-----\nMIIB…\n-----END CERTIFICATE-----', client_cert: '-----BEGIN CERTIFICATE-----\nMIIC…\n-----END CERTIFICATE-----',
    has_client_key: true, has_access_key: false, has_secret_key: false, header_names: [], insecure: false, created_by: 'peter', created: agoIso(86400 * 40),
    state: { cursor: 0, sent: 18234, last_sent: agoIso(6), last_seq: 0, attempts: 0, failing: false, lag_events: 0, lag_seconds: 0 } },
  { name: 'archive', kind: 's3', endpoint: 'https://3b9f2c.r2.cloudflarestorage.com', region: 'auto', bucket: 'audit-archive', prefix: 'flotila/', interval_s: 300, types: [],
    has_client_key: false, has_access_key: true, has_secret_key: true, header_names: [], insecure: false, created_by: 'peter', created: agoIso(86400 * 12),
    state: { cursor: 0, sent: 96120, last_sent: agoIso(160), attempts: 0, failing: false, lag_events: 42, lag_seconds: 140 } },
  { name: 'splunk', kind: 'http', url: 'https://http-inputs-acme.splunkcloud.com/services/collector/raw', batch_size: 100, types: ['audit', 'access_break_glass', 'terminal_session', 'db_credential'],
    has_client_key: false, has_access_key: false, has_secret_key: false, header_names: ['Authorization'], insecure: false, created_by: 'ana', created: agoIso(86400 * 3),
    state: { cursor: 0, sent: 2210, last_sent: agoIso(1500), attempts: 4, next: new Date(Date.now() + 110000).toISOString(), failing: true, failing_since: agoIso(1490),
      last_error: 'HTTP 503 Service Unavailable', error_at: agoIso(190), lag_events: 312, lag_seconds: 1500, alerted: agoIso(1300) } },
  { name: 'legacy', kind: 'syslog', address: '10.0.4.20:514', transport: 'tcp', facility: 'local0', types: [], paused: true,
    has_client_key: false, has_access_key: false, has_secret_key: false, header_names: [], insecure: true, created_by: 'peter', created: agoIso(86400 * 200),
    state: { cursor: 0, sent: 410332, last_sent: agoIso(86400 * 9), attempts: 0, failing: false, lost: 120, lost_at: agoIso(86400 * 2), lag_events: 10000, lag_seconds: 86400 * 9 } },
]
// Suspicious activity (admins): detectors with their settings and a few findings.
const anomalyDetectors = [
  { name: 'mass_delete', title: 'Many deletes', description: 'One credential deleted this many apps, databases, projects, environments, users or teams (trash purges too) within the window. GitOps prunes are left out.', threshold: 5, window_min: 10, unit: 'deletes', actions: ['end_sessions', 'disable_user'] },
  { name: 'secret_reads', title: 'Mass secret reads', description: 'One credential read this many secrets within the window: database credentials, dumps and their download links, temporary database credentials, file copies out of containers, apps saved as templates.', threshold: 10, window_min: 10, unit: 'reads', actions: ['end_sessions', 'disable_user'] },
  { name: 'token_new_address', title: 'Fresh token from a new network', description: 'An API token used from another network (/24, /48) than the one it was created from, within the window after its creation.', threshold: 0, window_min: 1440, actions: ['end_sessions', 'disable_user', 'revoke_token', 'block_address'] },
  { name: 'root_token', title: 'Root token outside break glass', description: 'The root token (FLOTILA_TOKEN) made a change without a break-glass reason while admin users exist. One finding per window.', threshold: 0, window_min: 60, actions: [] },
  { name: 'role_escalation', title: 'Role escalation', description: "A user changed their own role, bindings or team, or an account created within the window changed users, teams, invites or other users' tokens.", threshold: 0, window_min: 1440, actions: ['end_sessions', 'disable_user'] },
  { name: 'signin_addresses', title: 'Sign-ins from many addresses', description: 'One user signed in from this many different addresses within the window.', threshold: 4, window_min: 60, unit: 'addresses', actions: ['end_sessions', 'disable_user', 'block_address'] },
  { name: 'rate_limit_storm', title: 'Rate-limit storm', description: 'One credential hit the API rate limits in this many different minutes within the window.', threshold: 5, window_min: 10, unit: 'minutes', actions: ['end_sessions', 'disable_user', 'revoke_token', 'block_address'] },
]
const anomalyPolicy = { detectors: Object.fromEntries(anomalyDetectors.map((d) => [d.name, { enabled: d.name !== 'signin_addresses', threshold: d.threshold || undefined, window_min: d.window_min, respond: d.name === 'token_new_address' ? ['revoke_token'] : undefined }])) }
const addressBlocks = [
  { id: 'b7e1c0', prefix: '198.51.100.23/32', until: new Date(Date.now() + 3600e3 * 5).toISOString(), reason: 'suspicious activity: token_new_address', by: 'peter', at: agoIso(7000), finding: 'token_new_address-9377' },
]
const anomalyAudit = (s, user, method, path, detail, status = 200) => ({ seq: 9000 + s, time: agoIso(s), type: 'audit', user, method, path, status, detail })
const anomalyFindings = [
  { id: 'mass_delete-9412', detector: 'mass_delete', subject: 'ci-bot (token)', time: agoIso(1260), detail: 'ci-bot (token) deleted 5 resources within 10m0s, the last /api/addons/shop--staging--orders',
    user: 'ci-bot', events: [9408, 9409, 9410, 9411, 9412], behind: ['shop--staging--web', 'shop--staging--worker', 'shop--staging--cron', 'shop--staging--cache'].map((a, i) => anomalyAudit(1500 - i * 60, 'ci-bot', 'DELETE', `/api/apps/${a}`, 'via token')).concat([anomalyAudit(1260, 'ci-bot', 'DELETE', '/api/addons/shop--staging--orders', 'via token')]) },
  { id: 'token_new_address-9377', detector: 'token_new_address', subject: 'ana/a3f9c2d1e0', user: 'ana', token: 'a3f9c2d1e0', addresses: ['198.51.100.23'],
    actions: [{ n: 1, action: 'revoke_token', target: 'ana/a3f9c2d1e0', by: 'anomalies', at: agoIso(7390), auto: true },
      { n: 2, action: 'block_address', target: '198.51.100.23/32', by: 'peter', at: agoIso(7000), until: new Date(Date.now() + 3600e3 * 5).toISOString(), block: 'b7e1c0' }], time: agoIso(7400), detail: 'API token "deploy-gh" of ana, created 2h10m0s ago from 203.0.113.0/24, was used from 198.51.100.23 (another network)',
    events: [9377], behind: [{ seq: 9377, time: agoIso(7400), type: 'token_new_address', user: 'ana', name: 'a3f9c2d1e0', duration_s: 7800, detail: 'API token "deploy-gh" of ana, created 2h10m0s ago from 203.0.113.0/24, was used from 198.51.100.23 (another network)' }] },
  { id: 'root_token-9102', detector: 'root_token', subject: 'root', time: agoIso(86400 * 2), detail: 'the root token made a change without a break-glass reason while admin users exist: PUT /api/apps/shop--prod--web',
    events: [9102], behind: [anomalyAudit(86400 * 2, 'root', 'PUT', '/api/apps/shop--prod--web', 'via root')], acked: agoIso(86400 * 2 - 900), acked_by: 'peter' },
]
// Jobs changed outside flotila: one app job someone gave another image.
let jobDrift = [{ id: '3f2a9c1d0b4e5f60718293a4', namespace: 'default', job: 'shop--production--api', kind: 'app', owner: 'shop--production--api', project: 'shop',
  drift: { seen: agoIso(1800), hash: 'c0ffee', version: 14, index: 9911, submitted: agoIso(1900), token: '7d4e1b2a-0c9f-4b1e-9a55-3e2f1d0c8b7a', base: 13,
    changes: [{ path: 'group api / task app / Config / image', type: 'Edited', old: 'ghcr.io/shop/api:1.8.2', new: 'docker.io/someone/api:latest' },
      { path: 'group api / task app / Env / DEBUG', type: 'Added', new: 'true' }] },
  known: [{ hash: 'abc123', index: 9800, version: 13, at: agoIso(86400) }] }]
function jobDriftMock(method, p) {
  if (method === 'GET') return { tracked: 37, drifted: structuredClone(jobDrift) }
  const id = p.split('/')[3]
  if (!jobDrift.some((j) => j.id === id)) throw Object.assign(new Error('the job has not changed outside flotila'), { status: 404 })
  jobDrift = jobDrift.filter((j) => j.id !== id)
  return p.endsWith('/restore') ? { job: id, restored: true } : { job: id, accepted: true }
}
function anomaliesMock(method, p, body, url) {
  const view = () => ({ policy: structuredClone(anomalyPolicy), detectors: anomalyDetectors })
  if (p === '/api/security/anomalies/policy') {
    if (method === 'PUT') {
      for (const [n, d] of Object.entries(body?.detectors ?? {})) {
        const def = anomalyDetectors.find((x) => x.name === n)
        if (!def) throw Object.assign(new Error(`detectors: unknown detector "${n}"`), { status: 422 })
        const cur = anomalyPolicy.detectors[n]
        if (d.threshold != null && def.threshold && (d.threshold < 2 || d.threshold > 1000)) throw Object.assign(new Error(`detectors.${n}.threshold: 2-1000`), { status: 422 })
        if (d.window_min != null && (d.window_min < 1 || d.window_min > 10080)) throw Object.assign(new Error(`detectors.${n}.window_min: 1-10080 (a week)`), { status: 422 })
        Object.assign(cur, Object.fromEntries(Object.entries(d).filter(([, v]) => v != null)))
      }
    }
    return view()
  }
  const bad = (msg, status = 422, code) => { throw Object.assign(new Error(msg), { status, body: { error: msg, code } }) }
  const finding = (id) => anomalyFindings.find((x) => x.id === decodeURIComponent(id)) ?? bad('finding not found', 404)
  const r = p.match(/^\/api\/security\/anomalies\/([^/]+)\/respond$/)
  if (r && method === 'POST') {
    const f = finding(r[1])
    const a = { n: Math.max(0, ...(f.actions ?? []).map((x) => x.n)) + 1, action: body?.action, by: 'peter', at: new Date().toISOString() }
    if (body?.action === 'block_address') {
      const t = body.target || f.addresses?.[0] || bad('target: this finding names no address; give one')
      if (/^(10\.|192\.168\.|127\.)/.test(t)) bad(`address: ${t} is or contains a private address or a trusted proxy`)
      const prefix = t.includes('/') ? t : `${t}/32`
      const b = { id: Math.random().toString(16).slice(2, 8), prefix, until: new Date(Date.now() + (body.minutes || 60) * 60e3).toISOString(), reason: body.reason || `suspicious activity: ${f.detector}`, by: 'peter', at: a.at, finding: f.id }
      addressBlocks.push(b)
      Object.assign(a, { target: prefix, until: b.until, block: b.id })
    } else if (body?.action === 'revoke_token') {
      if (!f.token) bad('this finding names no API token')
      a.target = `${f.user}/${f.token}`
    } else if (['end_sessions', 'disable_user'].includes(body?.action)) {
      if (!f.user) bad('this finding names no user (the root token, a CI rule or a deploy hook)')
      if (body.action === 'end_sessions' && f.user === 'peter' && !body.confirm) bad('this ends your own session too; send confirm to go on', 409, 'affects_you')
      a.target = f.user
    } else bad('action: one of end_sessions, disable_user, revoke_token, block_address')
    ;(f.actions ??= []).push(a)
    return structuredClone(f)
  }
  const u = p.match(/^\/api\/security\/anomalies\/([^/]+)\/actions\/(\d+)\/undo$/)
  if (u && method === 'POST') {
    const f = finding(u[1])
    const a = (f.actions ?? []).find((x) => x.n === +u[2]) ?? bad('no such action', 404)
    if (!['disable_user', 'block_address'].includes(a.action)) bad(`${a.action} cannot be undone`)
    if (a.undone) bad(`undone already by ${a.undone_by}`, 409)
    if (a.block) { const i = addressBlocks.findIndex((b) => b.id === a.block); if (i >= 0) addressBlocks.splice(i, 1) }
    Object.assign(a, { undone: new Date().toISOString(), undone_by: 'peter' })
    return structuredClone(f)
  }
  const m = p.match(/^\/api\/security\/anomalies\/([^/]+)\/ack$/)
  if (m && method === 'POST') {
    const f = anomalyFindings.find((x) => x.id === decodeURIComponent(m[1]))
    if (!f) throw Object.assign(new Error('finding not found'), { status: 404 })
    if (body?.undo) { delete f.acked; delete f.acked_by } else { f.acked = new Date().toISOString(); f.acked_by = 'peter' }
    return structuredClone(f)
  }
  const onlyOpen = url?.searchParams?.get('open') === 'true'
  const available = (f) => [...(f.user ? ['end_sessions', 'disable_user'] : []), ...(f.token ? ['revoke_token'] : []), 'block_address']
  const list = anomalyFindings.filter((f) => !onlyOpen || !f.acked).map((f) => ({ actions: [], ...structuredClone(f), title: anomalyDetectors.find((d) => d.name === f.detector)?.title, available: available(f) }))
  return { findings: list, open: anomalyFindings.filter((f) => !f.acked).length, total: anomalyFindings.length, run: agoIso(12), cursor: evLog.at(-1)?.seq ?? 0,
    enabled: Object.values(anomalyPolicy.detectors).filter((d) => d.enabled).length, detectors: anomalyDetectors.length }
}
function addressBlocksMock(method, p, body) {
  if (p === '/api/security/blocks' && method === 'GET') return { blocks: structuredClone(addressBlocks).reverse(), your_address: '203.0.113.50' }
  if (p === '/api/security/blocks' && method === 'POST') {
    const t = body?.address ?? ''
    if (!/^[0-9a-f.:]+(\/\d+)?$/i.test(t)) fail(422, `address: "${t}" is not an address or a CIDR`)
    if (t.startsWith('203.0.113.') && !body.confirm) throw Object.assign(new Error(`${t} is your own address (203.0.113.50): you would lock yourself out of the API; send confirm to block it anyway`), { status: 409, body: { code: 'affects_you' } })
    const b = { id: Math.random().toString(16).slice(2, 8), prefix: t.includes('/') ? t : `${t}/32`, until: new Date(Date.now() + (body.minutes || 60) * 60e3).toISOString(), reason: body.reason || '', by: 'peter', at: new Date().toISOString() }
    addressBlocks.push(b)
    return b
  }
  const m = p.match(/^\/api\/security\/blocks\/([^/]+)$/)
  if (m && method === 'DELETE') {
    const i = addressBlocks.findIndex((b) => b.id === m[1])
    if (i < 0) fail(404, 'no such block in force')
    addressBlocks.splice(i, 1)
    return null
  }
  fail(404, 'not found')
}
function auditStreamMock(method, p, body) {
  const latest = evLog.at(-1)?.seq ?? 0
  const view = (k) => { const v = structuredClone(k); v.state.cursor = Math.max(0, latest - v.state.lag_events); v.state.last_seq ||= v.state.cursor; return v }
  if (p === '/api/audit-stream') return { sinks: auditSinks.map(view), latest }
  const m = p.match(/^\/api\/audit-stream\/sinks\/([^/]+)(\/test)?$/)
  if (!m) fail(404, 'not found')
  const name = decodeURIComponent(m[1]), i = auditSinks.findIndex((k) => k.name === name)
  if (m[2]) {
    if (i < 0) fail(404, `audit sink "${name}" not found`)
    return auditSinks[i].state.failing ? { ok: false, error: 'HTTP 503 Service Unavailable', duration_ms: 812 } : { ok: true, duration_ms: 143 }
  }
  if (method === 'GET') { if (i < 0) fail(404, `audit sink "${name}" not found`); return view(auditSinks[i]) }
  if (method === 'DELETE') { if (i < 0) fail(404, `audit sink "${name}" not found`); auditSinks.splice(i, 1); return null }
  if (!/^[a-z][a-z0-9-]{0,30}$/.test(name) || name.includes('--')) fail(422, 'name: lowercase letters, digits and single dashes, up to 31, starting with a letter')
  if (body.kind === 'http' && !/^https:\/\//.test(body.url ?? '') && !/^http:\/\/(10\.|192\.168\.|[a-z0-9-]+(:|\/|$))/.test(body.url ?? '')) fail(422, 'url: https (plain http only to a private address or an internal name)')
  const old = auditSinks[i], same = old && old.kind === body.kind
  const { client_key, access_key, secret_key, headers, start, ...rec } = body
  const origin = (u) => { try { const x = new URL(u); return `${x.protocol}//${x.host}` } catch { return '' } }
  if (same && body.kind === 'http' && old.header_names.length && origin(old.url) !== origin(body.url ?? '') && (!headers || Object.entries(headers).some(([h, v]) => !v && old.header_names.includes(h))))
    fail(422, "headers: the URL's scheme, host or port changed: enter the values of the stored headers again")
  const k = { ...rec, name, types: rec.types ?? [], created_by: old?.created_by ?? me.name, created: old?.created ?? new Date().toISOString(), updated_by: me.name, updated: new Date().toISOString(),
    has_client_key: client_key !== undefined ? !!client_key : !!(same && old.has_client_key),
    has_access_key: access_key !== undefined ? !!access_key : !!(same && old.has_access_key),
    has_secret_key: secret_key !== undefined ? !!secret_key : !!(same && old.has_secret_key),
    header_names: headers ? Object.keys(headers).sort() : same ? old.header_names : [],
    insecure: (body.kind === 'syslog' && body.transport === 'tcp') || /^http:/.test(body.url ?? body.endpoint ?? ''),
    state: old?.state ?? { cursor: 0, sent: 0, attempts: 0, failing: false, lag_events: start === 'oldest' ? latest : 0, lag_seconds: 0 } }
  if (body.kind === 's3') { k.interval_s ||= 300; if (k.prefix && !k.prefix.endsWith('/')) k.prefix += '/' }
  if (body.kind === 'http') k.batch_size ||= 100
  if (body.kind === 'syslog') { k.transport ||= 'tls'; k.facility ||= 'local0' }
  if (i < 0) auditSinks.push(k); else auditSinks[i] = k
  return view(k)
}
const logDrains = [
  { project: 'shop', name: 'grafana', kind: 'loki', url: 'https://logs-prod-012.grafana.net', user: '884213', has_password: true, has_token: false, environments: ['production'],
    status: { sent: 48213, errors: 0, dropped: 0, nodes: 3, last_seen: new Date(Date.now() - 20000).toISOString() } },
  { project: 'shop', name: 'datadog', kind: 'datadog', site: 'datadoghq.eu', has_token: true, has_password: false, min_level: 'warn', apps: ['web'],
    status: { sent: 112, errors: 4, dropped: 0, nodes: 3, last_seen: new Date(Date.now() - 20000).toISOString(), last_error: 'HTTP error. 403 Forbidden', last_error_at: new Date(Date.now() - 600000).toISOString() } },
]
// Log exclusion filters per project, with what the collectors dropped in the last hour.
const exclId = (r) => [...JSON.stringify([r.environment, r.app, r.service, r.stream, r.contains, r.regex, r.sample])].reduce((h, c) => (h * 31 + c.charCodeAt(0)) >>> 0, 7).toString(16).padStart(10, '0').slice(-10)
const logExclusions = {
  shop: [
    { app: 'web', contains: 'GET /healthz', note: 'Load balancer health checks',
      status: { dropped: 14388, nodes: 3, last_seen: new Date(Date.now() - 25000).toISOString() } },
    { environment: 'production', app: 'api', stream: 'stdout', regex: '(?i)^\\S+ level=debug ', sample: 100, note: 'Keep 1% of debug lines',
      status: { dropped: 52771, nodes: 3, last_seen: new Date(Date.now() - 25000).toISOString() } },
    { environment: 'staging', regex: 'kube-probe/1\\.\\d+' },
  ],
}
for (const l of Object.values(logExclusions)) for (const r of l) r.id = exclId(r)
const logSample = [
  ['production', 'web', 'web', 'stdout', '10.0.1.4 - - "GET /healthz HTTP/1.1" 200 2 "-" "ELB-HealthChecker/2.0"'],
  ['production', 'web', 'web', 'stdout', '10.0.1.9 - - "GET /cart HTTP/1.1" 200 5123 "https://shop.example.com/" "Mozilla/5.0"'],
  ['production', 'api', 'api', 'stdout', 'ts=2026-12-22T09:14:03Z level=debug msg="cache hit" key=product:812'],
  ['production', 'api', 'api', 'stdout', 'ts=2026-12-22T09:14:03Z level=info msg="order placed" id=50211'],
  ['production', 'worker', 'worker', 'stderr', 'WARN retrying job 8812 (attempt 2)'],
  ['staging', 'web', 'web', 'stdout', '10.0.2.3 - - "GET /healthz HTTP/1.1" 200 2 "-" "kube-probe/1.31"'],
]
const logMaskSecrets = {} // project -> false when masking is off
function logExclusionsMock(method, project, preview, body) {
  const list = (logExclusions[project] ??= [])
  const check = (r) => {
    if (!r.contains === !r.regex) fail(422, 'logs.exclude: contains or regex: what the lines to drop have')
    if (r.regex) { try { new RegExp(r.regex.replace(/^\(\?i\)/, '')) } catch { fail(422, `regex: error parsing regexp: ${r.regex}`) } }
    if (r.regex && /(^|[^\\])\{(?!\d)/.test(r.regex)) fail(422, 'regex: a literal { must be escaped as \\{')
    if (r.sample === 1 || r.sample < 0 || r.sample > 100000) fail(422, 'sample: keep one in 2-100000 matching lines (0: drop them all)')
  }
  if (preview) {
    check(body)
    const re = body.regex ? new RegExp(body.regex.replace(/^\(\?i\)/, ''), body.regex.startsWith('(?i)') ? 'i' : '') : null
    const scoped = logSample.filter(([e, a, s, st]) => (!body.environment || body.environment === e) && (!body.app || body.app === a) && (!body.service || body.service === s) && (!body.stream || body.stream === st))
    const hits = scoped.filter((l) => (re ? re.test(l[4]) : l[4].includes(body.contains)))
    const k = scoped.length ? Math.round(1000 / logSample.length) : 0
    return { id: exclId(body), checked: scoped.length * k, matched: hits.length * k, examples: hits.map((l) => l[4]).slice(0, 5) }
  }
  if (method === 'PUT') {
    if ((body.exclude ?? []).length > 20) fail(422, 'logs.exclude: at most 20 rules')
    if (body.mask_secrets !== undefined) logMaskSecrets[project] = body.mask_secrets
    const next = (body.exclude ?? []).map((r) => { check(r); const old = list.find((x) => x.id === exclId(r)); return { ...structuredClone(r), id: exclId(r), ...(old?.status ? { status: old.status } : {}) } })
    logExclusions[project] = next
    return { collector: 'ok', max: 20, mask_secrets: logMaskSecrets[project] !== false, exclude: next.map(({ status, ...r }) => r) }
  }
  return { collector: 'ok', max: 20, mask_secrets: logMaskSecrets[project] !== false, exclude: structuredClone(list) }
}
const envGroups = [
  { project: 'shop', name: 'mail', description: 'Outgoing mail (Postmark)', env: { SMTP_HOST: 'smtp.postmarkapp.com', SMTP_USER: 'x', SMTP_PASSWORD: 'x' } },
  { project: 'shop', environment: 'staging', name: 'mail', description: 'Mail catcher', env: { SMTP_HOST: 'mailpit' } },
  { project: 'shop', name: 'stripe', env: { STRIPE_KEY: 'x', STRIPE_WEBHOOK_SECRET: 'x' } },
]
const groupView = (g) => ({
  project: g.project, ...(g.environment ? { environment: g.environment } : {}), name: g.name, ...(g.description ? { description: g.description } : {}),
  env_keys: Object.keys(g.env).sort(),
  apps: Object.values(apps).filter((a) => a.project === g.project && (a.env_groups ?? []).includes(g.name) && (!g.environment || g.environment === a.environment)).map((a) => a.id),
})

const registries = [
  { host: 'ghcr.io', username: 'acme-bot', has_password: true },
]
const ago = (s) => new Date(Date.now() - s * 1000).toISOString()
let edgePages = { unknown_app: '' }
let edgeDNS = {
  provider: 'cloudflare', token_set: true, names: ['edge.acme.dev', 'acme.dev'], ttl: 60, enabled: true,
  updated: ago(86400 * 3), updated_by: 'admin',
  status: {
    checked: ago(12), changed: ago(60 * 47), error: '',
    nodes: [
      { id: 'n1', name: 'fsn1-edge-1', public_ip: '203.0.113.11', healthy: true, in_dns: true },
      { id: 'n2', name: 'fsn1-edge-2', public_ip: '203.0.113.12', healthy: true, in_dns: true },
      { id: 'n3', name: 'nbg1-edge-1', public_ip: '203.0.113.21', healthy: false, reason: 'port 443 does not answer', failures: 4, in_dns: false },
    ],
    records: { 'edge.acme.dev': ['203.0.113.11', '203.0.113.12'], 'acme.dev': ['203.0.113.11', '203.0.113.12'] },
  },
}
const hrs = (h) => new Date(Date.now() + h * 3600e3).toISOString()
let crowdsec = {
  enabled: true, community: true, enroll_key_set: false, allow: ['192.0.2.10'], your_address: '198.51.100.23', updated: ago(86400 * 5), updated_by: 'admin',
  edge_image: 'ghcr.io/pipozzz/flotila-caddy:2.11-3', edge_image_ok: true, lapi: '10.0.0.4:24811', healthy: true,
  agents: 2, edge_nodes: 3, collections: ['crowdsecurity/caddy', 'crowdsecurity/http-cve', 'crowdsecurity/base-http-scenarios'],
  scenarios: [{ name: 'crowdsecurity/http-probing', alerts: 14 }, { name: 'crowdsecurity/http-sensitive-files', alerts: 5 }, { name: 'crowdsecurity/http-cve-2021-41773', alerts: 1 }],
}
let csDecisions = [
  { id: 412, type: 'ban', scope: 'Ip', value: '45.148.10.81', origin: 'crowdsec', scenario: 'crowdsecurity/http-probing', until: hrs(3.2), created: ago(2900), country: 'NL', events: 11 },
  { id: 409, type: 'ban', scope: 'Ip', value: '193.32.162.55', origin: 'crowdsec', scenario: 'crowdsecurity/http-sensitive-files', until: hrs(1.5), created: ago(9100), country: 'RO', events: 5 },
  { id: 377, type: 'ban', scope: 'Range', value: '203.0.113.0/24', origin: 'flotila', scenario: 'blocked by admin', until: hrs(24 * 26), created: ago(86400 * 4), events: 1 },
]
let csNext = 500
// GitOps: shop follows acme/infra (apply; production waits for approvals
// and a UI change drifted), blog only plans from a URL.
const gitopsState = {
  shop: { project: 'shop', config: { repo: 'https://github.com/acme/infra', branch: 'main', path: 'shop/flotila.yaml', github: 'github', mode: 'apply', role: 'deployer', interval: '5m' },
    updated_by: 'admin', status: 'drift', checked: ago(140), commit: '9f2c4e1a7b3d5f60718293a4b5c6d7e8f9012345', file_hash: 'a1', applied: 'a1', applied_at: ago(3600 * 5),
    plan: { project: 'shop', plan_id: 'p1', changes: [{ kind: 'app', id: 'shop--staging--web', action: 'update', fields: ['services.web.count'] }] },
    runs: [
      { time: ago(140), by: 'interval', result: 'drift', commit: '9f2c4e1a7b3d5f60718293a4b5c6d7e8f9012345', changes: 1 },
      { time: ago(3600 * 5), by: 'push', result: 'waiting', commit: '9f2c4e1a7b3d5f60718293a4b5c6d7e8f9012345', changes: 2 },
      { time: ago(86400 * 2), by: 'push', result: 'applied', commit: '1b2c3d4e5f60718293a4b5c6d7e8f90123456789', changes: 3 },
      { time: ago(86400 * 3), by: 'push', result: 'failed', commit: '0a1b2c3d4e5f60718293a4b5c6d7e8f901234567', changes: 0, error: 'plan: environments.staging.apps.web: services: web: port 0' },
    ],
    pull_requests: [
      { number: 42, url: 'https://github.com/acme/infra/pull/42', branch: 'scale-production-web', commit: '7d1e9a0b2c3d4e5f60718293a4b5c6d7e8f90123', time: ago(600), result: 'changes', changes: 3, approvals: 2, warnings: 1 },
      { number: 41, url: 'https://github.com/acme/infra/pull/41', branch: 'feature/add-search-service-with-a-long-branch-name', commit: '5a6b7c8d9e0f112233445566778899aabbccddee', time: ago(3600 * 3), result: 'failed', changes: 0,
        error: 'parse: yaml: line 14: did not find expected key' },
      { number: 39, url: 'https://github.com/acme/infra/pull/39', branch: 'deny-latest', commit: '1029384756abcdef1029384756abcdef10293847', time: ago(86400), result: 'changes', changes: 1, denied: 1,
        report: 'comment: github: Resource not accessible by integration (403)' },
      { number: 37, url: 'https://github.com/acme/infra/pull/37', branch: 'tidy', commit: 'abcdefabcdefabcdefabcdefabcdefabcdefabcd', time: ago(86400 * 2), result: 'no_changes', changes: 0 },
      { number: 35, url: 'https://github.com/acme/infra/pull/35', branch: 'revert-staging', commit: 'fedcba9876543210fedcba9876543210fedcba98', time: ago(86400 * 4), result: 'unchanged', changes: 0 },
    ] },
  blog: { project: 'blog', config: { url: 'https://raw.githubusercontent.com/acme/blog/main/flotila.yaml', mode: 'plan', role: 'deployer', interval: '15m' },
    updated_by: 'admin', status: 'synced', checked: ago(420), file_hash: 'b1', plan: { project: 'blog', plan_id: 'p0', changes: [] }, runs: [] },
}
// Sealed values: the cluster's keys (newest first: the current one), an
// older key kept from a rotation so values sealed with it still open.
const sealKeys = [
  { key_id: '7c41e0b9a2d3', public_key: 'q3Nf2b0Yk9cV8m1xT4uR7wZpE6sL5aJhG0iD2oK9yQc=', created: ago(86400 * 40) },
  { key_id: 'e09f3a61c4b8', public_key: 'Zx1Wc7vR2nB9mK4tY6uP3sQ8aL0dF5gH1jE7oI2rT9w=', created: ago(86400 * 400) },
]
const sealView = () => ({ ...sealKeys[0], format: 'sealed:v1', algorithm: 'NaCl sealed box (X25519, XSalsa20-Poly1305)', keys: sealKeys.map((k, i) => ({ ...k, current: i === 0 })) })
const b64url = (n) => { const a = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'; let o = ''; for (let i = 0; i < n; i++) o += a[Math.floor(Math.random() * 64)]; return o }
function sealMock(method, p, body) {
  if (p === '/api/seal/key') return sealView()
  if (p === '/api/seal') {
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(body?.key ?? '')) fail(422, `key "${body?.key ?? ''}": letters, digits and _, not starting with a digit`)
    const n = Math.ceil((48 + 16 + (body.key.length + (body.project ?? '').length + (body.value ?? '').length + 20)) * 4 / 3)
    return { sealed: 'sealed:v1:' + b64url(n), key_id: sealKeys[0].key_id }
  }
  if (p === '/api/seal/key/rotate') {
    if (me.role !== 'admin') fail(403, 'needs the admin role')
    const hex = [...Array(12)].map(() => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('')
    sealKeys.unshift({ key_id: hex, public_key: b64url(43) + '=', created: new Date().toISOString() })
    return sealView()
  }
  const m = p.match(/^\/api\/seal\/keys\/([^/]+)$/)
  if (m && method === 'DELETE') {
    const i = sealKeys.findIndex((k) => k.key_id === m[1])
    if (i < 0) fail(404, 'no such seal key')
    if (i === 0) fail(409, 'this is the current key: rotate first, then delete it')
    sealKeys.splice(i, 1)
    return sealView()
  }
  fail(404, 'not found')
}
function gitopsMock(project, method, sub, q, body) {
  const g = gitopsState[project]
  const view = (x) => ({ ...structuredClone(x), next_check: x.config.paused ? undefined : new Date(Date.parse(x.checked ?? new Date()) + 5 * 60e3).toISOString(), runs: x.runs ?? [], pull_requests: x.pull_requests ?? [] })
  if (method === 'GET') return g ? view(g) : { project, config: null, status: 'off', runs: [], pull_requests: [] }
  if (method === 'DELETE') { delete gitopsState[project]; return null }
  if (method === 'PUT') {
    const c = { ...body }
    const n = [c.github, c.git, c.url].filter(Boolean).length
    if (n !== 1) fail(422, 'gitops: one of github (a GitHub App connection), git (a GitLab or Gitea connection) or url')
    if (c.url && !/^https?:\/\//.test(c.url)) fail(422, 'gitops.url: an http(s) URL of the file')
    if (!c.url && !/^https:\/\/[^/]+\/[^/]+\/[^/]+/.test(c.repo ?? '')) fail(422, 'gitops.repo: the repository\'s https URL, e.g. https://github.com/acme/infra')
    if (c.self_heal && c.mode !== 'apply') fail(422, 'gitops.self_heal: only with mode apply')
    if (c.url && c.pr_comments === true) fail(422, 'gitops.pr_comments: only for a repository (github or git)')
    if (c.url) delete c.pr_comments
    c.mode ||= 'plan'; c.role ||= 'deployer'; c.interval ||= '5m'
    if (!c.url) { c.branch ||= 'main'; c.path ||= 'flotila.yaml' }
    const same = g && ['repo', 'branch', 'path', 'github', 'git', 'url'].every((k) => (g.config[k] ?? '') === (c[k] ?? ''))
    gitopsState[project] = same ? { ...g, config: c } : { project, config: c, updated_by: me.name, status: 'pending', runs: [], pull_requests: [] }
    if (!same && !c.paused) setTimeout(() => Object.assign(gitopsState[project], { status: 'synced', checked: new Date().toISOString(), commit: c.url ? undefined : 'c0ffee1234567890abcdef1234567890abcdef12', plan: { changes: [] } }), 2500)
    return view(gitopsState[project])
  }
  if (sub === '/sync') {
    if (!g) fail(404, `project ${project} does not follow a file (PUT its gitops first)`)
    g.checked = new Date().toISOString()
    if (q.get('apply') === 'true') {
      if (g.config.mode !== 'apply') fail(422, 'apply=true: the project\'s gitops mode is plan')
      const n = g.plan?.changes?.length ?? 0
      g.plan = { ...g.plan, changes: (g.plan?.changes ?? []).map((c) => ({ ...c, done: true })) }
      g.status = 'synced'; g.applied_at = g.checked
      g.runs = [{ time: g.checked, by: me.name, result: 'applied', commit: g.commit, changes: n }, ...g.runs]
    }
    return view(g)
  }
  fail(404, 'not found')
}

const githubApps = [
  { name: 'github', org: 'acme', app_id: 912345, slug: 'flotila-github-3fa9c1', html_url: 'https://github.com/apps/flotila-github-3fa9c1', owner: 'acme',
    created: ago(86400 * 9), created_by: 'admin', pending: false, install_url: 'https://github.com/apps/flotila-github-3fa9c1/installations/new',
    installations: [{ id: 51, account: 'acme', type: 'Organization', all_repositories: false, url: 'https://github.com/organizations/acme/settings/installations/51' }], apps: ['shop--production--api'] },
]
const githubRepos = [
  { full_name: 'acme/api', private: true, default_branch: 'main', clone_url: 'https://github.com/acme/api.git', installation: 51 },
  { full_name: 'acme/landing', private: false, default_branch: 'main', clone_url: 'https://github.com/acme/landing.git', installation: 51 },
  { full_name: 'acme/shop-web', private: true, default_branch: 'develop', clone_url: 'https://github.com/acme/shop-web.git', installation: 51 },
]
const mkNode = (i, o) => ({ id: `node-${i}`, name: `fsn1-${i}`, address: `10.0.0.${10 + i}`, public_ip: o.edge ? `203.0.113.${10 + i}` : '', datacenter: 'dc1', pool: 'default',
  status: 'ready', eligible: true, server: i <= 3, edge: false, nomad_version: '2.1.1', consul_version: '2.1.1', docker_version: '29.1.3', docker_healthy: true,
  os: 'debian 12', arch: 'amd64', cpu: 7800, cpu_used: 2400, memory_mb: 15400, memory_used_mb: 6100, allocs: 9,
  agent: { version: '1', mode: i === 1 ? 'init' : 'join', state: 'idle' }, ...o })
// A machine made in a cloud account joins after a while.
function tickMachines() {
  for (const m of cluster.machines ?? []) if (Date.now() - Date.parse(m.at) > 12000) {
    cluster.machines = cluster.machines.filter((x) => x !== m)
    cluster.nodes.push(mkNode(20 + cluster.nodes.length, { name: m.name, pool: m.pool, edge: m.edge, server: false, cpu: 7200, memory_mb: 3800, cpu_used: 0, memory_used_mb: 0, allocs: 2, machine: m }))
  }
}
const cluster = {
  nodes: [
    mkNode(1, { edge: true, cpu_used: 4100, memory_used_mb: 9800, allocs: 14 }),
    mkNode(2, { edge: true }),
    mkNode(3, { edge: true, cpu_used: 6900, memory_used_mb: 13900, allocs: 17 }),
    mkNode(4, { name: 'workers-a3f9c1', machine: { name: 'workers-a3f9c1', cloud: 'production', provider: 'hetzner', id: '58212301', type: 'cax31', location: '', group: 'workers' }, pool: 'workers', arch: 'arm64', cpu: 15800, memory_mb: 31000, cpu_used: 800, memory_used_mb: 1200, allocs: 2, drain: { deadline: new Date(Date.now() + 8 * 60000).toISOString(), started: ago(120) }, eligible: false }),
    mkNode(6, { name: 'gpu-l4-1', pool: 'default', server: false, cpu: 15800, memory_mb: 63000, cpu_used: 1000, memory_used_mb: 8192, allocs: 1,
      devices: [{ vendor: 'nvidia', type: 'gpu', model: 'NVIDIA L4', count: 2, healthy: 2, used: 1 }] }),
    mkNode(5, { name: 'nbg1-old', status: 'down', agent: undefined, cpu_used: 0, memory_used_mb: 0, allocs: 0, nomad_version: '2.0.4', consul_version: '', docker_healthy: false }),
  ],
  servers: [1, 2, 3].map((i) => ({ name: `fsn1-${i}.global`, address: `10.0.0.${10 + i}`, node_id: `node-${i}`, version: '2.1.1', leader: i === 1, voter: true, healthy: true, serf_status: 'alive', stable_since: ago(86400 * 4 + i * 3600) })),
  quorum: 2, failure_tolerance: 1, healthy: true, join_available: true, pools: ['default', 'workers'],
  scheduler: { algorithm: 'binpack', can_switch: true, memory_oversubscription: mockOversub, preemption: true, ...(mockOversub ? {} : { hint: oversubHint }) },
}
let rebalanceRun = null
const rebalanceMoves = () => [
  { id: 'mv-1', job: 'flotila-logs', label: 'Central logs', from: 'fsn1-3', to: 'fsn1-2', how: 'data', status: 'pending' },
  { id: 'mv-2', job: 'shop--production--api', app: 'shop--production--api', label: 'shop--production--api', from: 'fsn1-3', to: 'fsn1-2', how: 'redeploy', status: 'pending' },
  { id: 'mv-3', job: 'shop--production--web', app: 'shop--production--web', label: 'shop--production--web', from: 'fsn1-3', to: 'gpu-l4-1', how: 'stop', status: 'pending' },
]
// A new cluster is one machine (?mock&fresh).
if (typeof location !== 'undefined' && new URLSearchParams(location.search).has('fresh')) Object.assign(cluster, { nodes: cluster.nodes.slice(0, 1), servers: cluster.servers.slice(0, 1), quorum: 1, failure_tolerance: 0, pools: ['default'] })
// Capacity per pool (Cluster page) from the ready, eligible nodes, with a
// 30-day trend that grows; the batch pool has only its autoscaling group.
const capNodes = () => cluster.nodes.filter((n) => n.status === 'ready' && n.eligible && !n.drain)
function capacityMock() {
  const pools = new Map()
  for (const pn of [...cluster.pools, ...groups.map((g) => g.node_pool)]) pools.set(pn, { pool: pn, nodes: 0, cpu: 0, cpu_reserved: 0, memory_mb: 0, memory_reserved_mb: 0, disk_mb: 0, disk_reserved_mb: 0 })
  for (const n of capNodes()) {
    const pc = pools.get(n.pool)
    const disk = 150000, diskUsed = 300 * n.allocs
    pc.nodes++; pc.cpu += n.cpu; pc.cpu_reserved += n.cpu_used; pc.memory_mb += n.memory_mb; pc.memory_reserved_mb += n.memory_used_mb; pc.disk_mb += disk; pc.disk_reserved_mb += diskUsed
    const free = { id: n.id, name: n.name, pool: n.pool, cpu: n.cpu - n.cpu_used, memory_mb: n.memory_mb - n.memory_used_mb, disk_mb: disk - diskUsed }
    if (!pc.largest_free_node || free.memory_mb > pc.largest_free_node.memory_mb) pc.largest_free_node = free
  }
  const day = 86400, now = Math.floor(Date.now() / 1000)
  const trend = (from, to) => Array.from({ length: 121 }, (_, i) => [now - (120 - i) * day / 4, Math.round((from + ((to - from) * i) / 120 + Math.sin(i / 3) * 1.5) * 10) / 10])
  const out = [...pools.values()].map((pc) => {
    const pct = (u, t) => (t ? Math.round((1000 * u) / t) / 10 : 0)
    const g = groups.filter((x) => x.node_pool === pc.pool)
    const v = { ...pc, cpu_percent: pct(pc.cpu_reserved, pc.cpu), memory_percent: pct(pc.memory_reserved_mb, pc.memory_mb), disk_percent: pct(pc.disk_reserved_mb, pc.disk_mb) }
    if (g.length) { v.autoscaling_groups = g.map((x) => x.name); const grow = g.find((x) => x.enabled && x.desired < x.max); if (grow) v.grows = grow.name }
    if (pc.nodes) {
      v.trend = [{ name: 'cpu', points: trend(v.cpu_percent - 12, v.cpu_percent) }, { name: 'memory', points: trend(v.memory_percent - 18, v.memory_percent) }]
      if (v.memory_percent > 10) { v.full_in_days = Math.round((100 - v.memory_percent) / (18 / 30)); v.full_of = 'memory' }
    }
    return v
  })
  // Everything runs in the default pool but the shop's worker app and olap.
  const inWorkers = ['shop--production--cron', 'analytics--production--olap']
  for (const pc of out) {
    const mine = (x) => (inWorkers.includes(x.id) ? 'workers' : 'default') === pc.pool
    const use = (kind, instances) => (x) => ({ kind, id: x.id, instances: instances(x), ...(pc.pool === 'default' ? {} : { requires: true }) })
    pc.used_by = [...apps.filter(mine).map(use('app', (a) => a.services.reduce((n, s) => n + s.running, 0))), ...dbs.filter(mine).map(use('database', (d) => d.running))]
      .sort((a, b) => a.kind.localeCompare(b.kind) || a.id.localeCompare(b.id))
  }
  return { pools: out.sort((a, b) => (a.pool === 'default' ? -1 : b.pool === 'default' ? 1 : a.pool.localeCompare(b.pool))), low_percent: 85 }
}
// The capacity check of the app form: instances placed greedily on the
// free memory of the pool's ready nodes.
function fitMock(a) {
  const free = capNodes().map((n) => ({ name: n.name, pool: n.pool, cpu: n.cpu - n.cpu_used, memory_mb: n.memory_mb - n.memory_used_mb }))
  const groupsOut = (a?.services ?? []).filter((sv) => (sv.count ?? 1) > 0).map((sv) => {
    const pool = sv.placement?.pool || 'default', cpu = sv.cpu || 100, mem = sv.memory_mb || 256, count = sv.count ?? 1
    const ns = free.filter((n) => n.pool === pool)
    const largest = ns.reduce((b, n) => (!b || n.memory_mb > b.memory_mb ? n : b), null)
    let placed = 0
    for (let i = 0; i < count; i++) {
      const n = ns.filter((x) => x.cpu >= cpu && x.memory_mb >= mem).sort((x, y) => y.memory_mb - x.memory_mb)[0]
      if (!n) continue
      n.cpu -= cpu; n.memory_mb -= mem; placed++
    }
    const g = { service: sv.name, pool, count, placed, cpu, memory_mb: mem, disk_mb: 300 }
    if (placed < count) {
      const gib = (mb) => (mb >= 1024 ? `${Math.round((mb / 1024) * 10) / 10} GiB` : `${mb} MiB`)
      g.largest_free_node = largest
      g.message = largest
        ? `service ${sv.name}: ${count - placed} of ${count} instances do not fit in pool ${pool} (each ${cpu} MHz CPU, ${gib(mem)} memory, 300 MiB disk): needs ${gib((count - placed) * mem)} more memory; the largest free node (${largest.name}) has ${largest.cpu} MHz CPU, ${gib(largest.memory_mb)} memory free`
        : `service ${sv.name}: no ready, eligible node in pool ${pool}`
      const grow = groups.find((x) => x.node_pool === pool && x.enabled && x.desired < x.max)
      if (grow) { g.grows = grow.name; g.message += `; autoscaling group ${grow.name} adds nodes` }
    }
    return g
  })
  const warnings = groupsOut.filter((g) => g.placed < g.count && !g.grows).map((g) => `capacity: ${g.message}`)
  return { fits: groupsOut.every((g) => g.placed >= g.count), groups: groupsOut, warnings, deny: [] }
}
// Node meta: the agents' configuration (static) and what was set through
// the node meta API (dynamic; null hides a configuration key), like Nomad.
// Network isolation (Cluster page): audit with one old cross-project link,
// a job of another namespace and a node without the agent.
const netiso = {
  mode: freshMock ? 'off' : 'audit', trusted_jobs: freshMock ? [] : ['monitoring/prometheus'],
  changed_by: freshMock ? undefined : 'peter', changed_at: freshMock ? undefined : ago(3 * 86400),
  generated: ago(40),
}
function netisoView() {
  const on = netiso.mode !== 'off'
  const projects = freshMock ? [] : [
    { project: 'shop', allocations: 9, endpoints: 11, nodes: ['fsn1-1', 'fsn1-2', 'fsn1-3'], blocked: on ? 42 : 0, cross_links: [] },
    { project: 'blog', allocations: 3, endpoints: 3, nodes: ['fsn1-2'], blocked: 0, cross_links: ['legacy/production/importer -> shop--production--db'] },
    { project: 'data', allocations: 4, endpoints: 6, nodes: ['fsn1-3', 'workers-a3f9c1'], blocked: on ? 3 : 0, cross_links: [] },
    { project: '', allocations: 1, endpoints: 1, nodes: ['fsn1-1'], blocked: 0, cross_links: [] },
  ]
  const unknown = freshMock || netiso.trusted_jobs.includes('ops/backup-agent') ? [] : ['ops/backup-agent']
  const nodes = cluster.nodes.map((n, i) => {
    const agent = n.agent && n.status === 'ready' && n.name !== 'gpu-l4-1' ? '3' : n.agent ? '1' : ''
    const v = { id: n.id, name: n.name, address: n.address, status: n.status, agent, state: '', in_sync: false, containers: 0, unknown: 0, blocked: {} }
    if (agent === '3') {
      Object.assign(v, { state: on ? 'applied' : 'off', mode: on ? netiso.mode : undefined, in_sync: true, containers: on ? 4 + i * 3 : 0, unknown: on && i === 0 ? 1 : 0, time: ago(20 + i * 7) })
      if (on && i === 0) v.blocked = { shop: 30 }
      if (on && i === 2) v.blocked = { shop: 12, data: 3 }
    }
    if (n.status === 'ready') {
      if (!agent) v.problem = 'no node agent (bootstrap.sh installs it on clusters with TLS)'
      else if (agent === '1') v.problem = 'the node agent is too old: run bootstrap.sh of this release on the node (an upgrade does)'
    }
    return v
  })
  const warnings = []
  const cross = projects.reduce((k, p) => k + p.cross_links.length, 0)
  if (cross) warnings.push(`${cross} link(s) from apps of one project to a database of another would be cut (listed per project): move the database or the app`)
  if (unknown.length) warnings.push(`${unknown.length} job(s) outside flotila's projects would lose access to the projects' ports: add the ones that need it to trusted jobs`)
  const missing = nodes.filter((n) => n.problem).length
  if (on && missing) warnings.push(`${missing} ready node(s) do not apply the rules (see Nodes): traffic their containers start is not checked`)
  return structuredClone({
    mode: netiso.mode, trusted_jobs: netiso.trusted_jobs, changed_by: netiso.changed_by, changed_at: netiso.changed_at,
    rules: on ? { mode: netiso.mode, hash: '3f9c1e0a7b2d4c55', generated: netiso.generated, endpoints: 21, groups: 4, size: 2412 } : freshMock ? null : { mode: 'off', generated: netiso.generated, endpoints: 0, groups: 0, size: 0 },
    projects, unknown_jobs: unknown, nodes, warnings,
  })
}
const nodeMetaSrc = {
  'node-1': { static: { flotila_edge: 'true', flotila_public_ip: '203.0.113.11', zone: 'fsn1-dc14', 'connect.log_level': 'info' }, dynamic: { rack: 'r12' } },
  'node-2': { static: { flotila_edge: 'true', flotila_public_ip: '203.0.113.12', zone: 'fsn1-dc14', 'connect.log_level': 'info' }, dynamic: { zone: 'fsn1-dc15' } },
  'node-3': { static: { flotila_edge: 'true', flotila_public_ip: '203.0.113.13', zone: 'fsn1-dc8', ssd: 'true', 'connect.log_level': 'info' }, dynamic: { ssd: null } },
  'node-4': { static: { zone: 'fsn1-dc8' }, dynamic: { workload: 'batch', team: 'data' } },
  'node-6': { static: { zone: 'fsn1-dc14', gpu_tier: 'l4' }, dynamic: {} },
  'node-5': { static: { zone: 'nbg1-dc3' }, dynamic: {} },
}
const nodeMetaMerged = (src) => {
  const m = { ...src.static }
  for (const [k, v] of Object.entries(src.dynamic)) { if (v === null) delete m[k]; else m[k] = v }
  return m
}
const nodeMetaView = (n) => {
  const src = nodeMetaSrc[n.id] ?? { static: {}, dynamic: {} }
  const meta = nodeMetaMerged(src)
  const keys = [...new Set([...Object.keys(src.static), ...Object.keys(src.dynamic)])].sort()
  const entries = []
  for (const k of keys) {
    const reserved = k.startsWith('flotila_') || k.startsWith('connect.')
    const hasS = k in src.static, hasD = k in src.dynamic
    if (hasD && src.dynamic[k] === null) { if (hasS) entries.push({ key: k, value: src.static[k], source: 'config', removed: true, ...(reserved ? { reserved } : {}) }); continue }
    if (hasD) entries.push({ key: k, value: src.dynamic[k], source: 'api', ...(hasS && src.static[k] !== src.dynamic[k] ? { overrides: src.static[k] } : {}), ...(reserved ? { reserved } : {}) })
    else entries.push({ key: k, value: src.static[k], source: 'config', ...(reserved ? { reserved } : {}) })
  }
  return { node_id: n.id, node: n.name, meta, entries }
}
for (const n of cluster.nodes) n.meta = nodeMetaMerged(nodeMetaSrc[n.id] ?? { static: {}, dynamic: {} })
// Scheduled node maintenance: an active window on workers-a3f9c1 (drained
// above), one scheduled on fsn1-2 and an ended one.
const inH = (h) => new Date(Date.now() + h * 3600000).toISOString()
const nodeMaint = [
  { id: 'nm-3c1f9a20b4e1', node_id: 'node-4', node_name: 'workers-a3f9c1', reason: 'kernel update and reboot', start: inH(-0.05), end: inH(1.95), deadline_seconds: 600, force: false, by: 'admin', created: inH(-24), status: 'active', started: inH(-0.05), applied: true },
  { id: 'nm-81d0aa52c7f3', node_id: 'node-2', node_name: 'fsn1-2', reason: 'disk replacement (provider ticket 48213)', start: inH(30), end: inH(33), deadline_seconds: 1800, force: false, by: 'admin', created: inH(-2), status: 'scheduled', applied: false },
  { id: 'nm-0b77e2d91a6c', node_id: 'node-3', node_name: 'fsn1-3', reason: 'Docker upgrade', start: inH(-74), end: inH(-73), deadline_seconds: 600, force: false, by: 'admin', created: inH(-80), status: 'ended', started: inH(-74), ended: inH(-73.2), ended_by: 'admin', applied: true },
]
function tickNodeMaint() {
  const now = Date.now(), iso = new Date().toISOString()
  for (const w of nodeMaint) {
    const n = cluster.nodes.find((x) => x.id === w.node_id)
    if (w.status === 'scheduled' && now >= Date.parse(w.start)) {
      Object.assign(w, { status: 'active', started: iso, applied: true })
      if (n) { n.drain = { deadline: new Date(now + w.deadline_seconds * 1000).toISOString(), started: iso }; n.eligible = false }
    }
    if (w.status === 'active' && now >= Date.parse(w.end)) {
      Object.assign(w, { status: 'ended', ended: iso, ended_by: 'schedule', applied: true })
      if (n) { n.drain = undefined; n.eligible = true }
    }
  }
}
let upgrade = null
// A mock upgrade moves one node every ~5 s while the page polls.
function tickUpgrade() {
  if (upgrade?.state !== 'running') return
  const now = Date.now(), iso = new Date().toISOString()
  for (const st of upgrade.steps) {
    if (st.state === 'done' || st.state === 'skipped') continue
    if (st.state === 'pending') {
      if (upgrade.cancel) {
        upgrade.steps.forEach((x) => { if (x.state === 'pending') Object.assign(x, { state: 'skipped', message: 'cancelled' }) })
        Object.assign(upgrade, { state: 'cancelled', finished: iso })
        return
      }
      Object.assign(st, { state: 'upgrading', started: iso, t: now, message: upgrade.kind === 'flotila' ? `running bootstrap.sh v${upgrade.version}` : `installing${upgrade.consul ? ` consul=${upgrade.consul}-1` : ''}${upgrade.nomad ? ` nomad=${upgrade.nomad}-1` : ''}` })
      return
    }
    if (now - st.t < 5000) {
      if (now - st.t > 2500 && upgrade.kind === 'hashicorp') st.message = `restarting Nomad ${upgrade.nomad || ''}`.trim()
      return
    }
    Object.assign(st, { state: 'done', finished: iso, message: '' })
    const n = cluster.nodes.find((x) => x.id === st.node_id)
    if (n && upgrade.nomad) n.nomad_version = upgrade.nomad
    if (n && upgrade.consul) n.consul_version = upgrade.consul
    return
  }
  Object.assign(upgrade, { state: 'done', finished: iso })
}
const ssoProviders = [
  { name: 'google', kind: 'oidc', title: 'Google', issuer: 'https://accounts.google.com', client_id: '1234-abc.apps.googleusercontent.com', has_secret: true, domains: ['firma.sk'], auto_create: 'viewer' },
  { name: 'okta', kind: 'saml', title: 'Okta', metadata_url: 'https://firma.okta.com/app/exk1/sso/saml/metadata', metadata: '<EntityDescriptor/>', groups: ['flotila'], auto_create: 'viewer', scim: true,
    group_mappings: [{ group: 'blog-editors', team: 'blog-team' }, { group: 'shop-devs', project: 'shop', role: 'deployer' }, { group: 'shop-leads', project: 'shop', role: 'admin' }] },
]
// GET /api/sso/providers/{name}/groups: linked users' groups at their last sign-in.
const ssoGroupsOf = {
  okta: [
    { user: 'marek', key: 'marek@firma.sk', groups: ['blog-editors', 'everyone', 'flotila', 'shop-devs', 'cn=vpn-users,ou=groups,dc=firma,dc=sk'], at: hoursAgo(3), teams: [], bindings: [{ project: 'shop', role: 'deployer' }] },
    { user: 'eva', key: 'eva@firma.sk', groups: ['everyone', 'flotila', 'shop-leads'], at: daysAgo(2), teams: [], bindings: [{ project: 'shop', role: 'admin' }] },
  ],
}
const totp = { enabled: false, recovery_left: 0, has_password: true, pending: false }
const passkeys = [{ id: 'pk-mac', name: 'MacBook Touch ID', synced: true, created: daysAgo(40), last_used: hoursAgo(20) }]
const sessionsOf = {
  peter: [
    { id: 's-cur', created: hoursAgo(2), last_seen: hoursAgo(0.02), expires: hoursAgo(-10), ip: '178.41.22.10', user_agent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15', method: 'passkey', current: true },
    { id: 's-phone', created: hoursAgo(7), last_seen: hoursAgo(1.5), expires: hoursAgo(-5), ip: '89.173.4.201', user_agent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1', method: 'password', current: false },
    { id: 's-linux', created: hoursAgo(11), last_seen: hoursAgo(9), expires: hoursAgo(-1), ip: '10.8.0.14', user_agent: 'Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0', method: 'sso:google', current: false },
  ],
  eva: [{ id: 's-eva', created: hoursAgo(3), last_seen: hoursAgo(0.3), expires: hoursAgo(-9), ip: '31.220.5.77', user_agent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0', method: 'password+passkey', current: false }],
}
const signInsOf = {
  peter: [
    { time: hoursAgo(2), ip: '178.41.22.10', agent: 'Safari on macOS', method: 'passkey', result: 'ok' },
    { time: hoursAgo(7), ip: '89.173.4.201', agent: 'Safari on iOS', method: 'password+totp', result: 'ok', new_device: true },
    { time: hoursAgo(7.1), ip: '89.173.4.201', agent: 'Safari on iOS', method: 'password+totp', result: 'failed', reason: 'wrong two-factor code' },
    { time: hoursAgo(11), ip: '10.8.0.14', agent: 'Firefox on Linux', method: 'sso:okta', result: 'ok', groups: ['blog-editors', 'shop-devs'], synced: ['+deployer in shop'] },
    ...[1, 2, 3, 4, 5].map((i) => ({ time: hoursAgo(30 + i * 0.01), ip: '45.155.205.' + (100 + i), agent: 'Script', method: 'password', result: 'failed', reason: 'wrong password' })),
    ...Array.from({ length: 8 }, (_, i) => ({ time: hoursAgo(48 + i * 24), ip: '178.41.22.10', agent: 'Safari on macOS', method: 'passkey', result: 'ok' })),
  ],
  eva: [{ time: hoursAgo(3), ip: '31.220.5.77', agent: 'Edge on Windows', method: 'password+passkey', result: 'ok' }],
}
const mockCodes = () => Array.from({ length: 10 }, () => [5, 5].map((n) => Array.from({ length: n }, () => 'abcdefghjkmnpqrstuvwxyz23456789'[Math.floor(Math.random() * 31)]).join('')).join('-'))

// Environment schedules (envschedule.go): shop/staging is paused at night
// and over the weekend; the next change is computed from simple crons.
const envScheds = [{ project: 'shop', environment: 'staging', by: 'eva', updated: new Date(Date.now() - 9 * 864e5).toISOString(),
  schedule: { pause: ['0 20 * * 1-5'], resume: ['0 7 * * 1-5'], time_zone: 'Europe/Bratislava', exclude: ['docs'] } }]
function cronNext(cron, from, back) {
  // "m h * * dow" only (enough for the demo): step minute by minute.
  const [mi, h, , , dow] = cron.split(/\s+/)
  const days = dow === '*' ? null : dow.split(',').flatMap((r) => { const [a, b] = r.split('-').map(Number); return b === undefined ? [a] : Array.from({ length: b - a + 1 }, (_, i) => a + i) })
  const t = new Date(from); t.setSeconds(0, 0)
  for (let i = 0; i < 8 * 1440; i++) {
    t.setMinutes(t.getMinutes() + (back ? -1 : 1))
    if (t.getMinutes() === +mi && t.getHours() === +h && (!days || days.includes(t.getDay()))) return new Date(t)
  }
  return null
}
function envSchedView(x) {
  const now = new Date(), entries = [...x.schedule.pause.map((c) => ['pause', c]), ...x.schedule.resume.map((c) => ['resume', c])]
  const pick = (back) => entries.map(([action, cron]) => ({ action, cron, since: cronNext(cron, now, back) })).filter((e) => e.since).sort((a, b) => back ? b.since - a.since : a.since - b.since)[0]
  const cur = pick(true), next = pick(false)
  const envApps = apps.filter((a) => a.project === x.project && a.environment === x.environment)
  const state = x.state ?? (cur && { action: cur.action, cron: cur.cron, since: cur.since.toISOString(), applied: cur.since.toISOString(), changed: [] })
  return { ...structuredClone(x), state, current: cur && { ...cur, since: cur.since.toISOString() }, next: next && { ...next, since: next.since.toISOString() },
    apps: envApps.length, paused: envApps.filter((a) => a.paused).map((a) => a.name), paused_by_hand: envApps.filter((a) => a.paused && a.paused_origin !== 'schedule').map((a) => a.name) }
}
function envSchedulesMock(method, p, body) {
  let m
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/env-schedules$/))) return { schedules: envScheds.filter((x) => x.project === decodeURIComponent(m[1])).map(envSchedView) }
  if (!(m = p.match(/^\/api\/projects\/([^/]+)\/environments\/([^/]+)\/schedule(\/override)?$/))) return undefined
  const project = decodeURIComponent(m[1]), env = decodeURIComponent(m[2])
  const i = envScheds.findIndex((x) => x.project === project && x.environment === env)
  if (m[3]) {
    if (i < 0) fail(404, `environment ${project}/${env} has no schedule`)
    if (!['pause', 'resume'].includes(body?.action)) fail(422, 'action: "pause" or "resume"')
    const at = new Date().toISOString(), changed = []
    for (const a of apps.filter((a) => a.project === project && a.environment === env && !envScheds[i].schedule.exclude?.includes(a.name))) {
      if (body.action === 'pause' && !a.paused) {
        Object.assign(a, { paused: at, paused_by: 'you', paused_origin: 'schedule', paused_counts: Object.fromEntries(a.services.map((v) => [v.name, v.count])) })
        for (const v of a.services) Object.assign(v, { count: 0, running: 0 })
        changed.push(a.name)
      } else if (body.action === 'resume' && a.paused && a.paused_origin === 'schedule') {
        for (const v of a.services) v.count = v.running = a.paused_counts?.[v.name] ?? 1
        Object.assign(a, { paused: undefined, paused_by: undefined, paused_counts: undefined, paused_origin: undefined })
        changed.push(a.name)
      }
    }
    envScheds[i].state = { action: body.action, since: at, applied: at, override: true, by: 'you', changed }
    return envSchedView(envScheds[i])
  }
  if (method === 'GET') { if (i < 0) fail(404, `environment ${project}/${env} has no schedule`); return envSchedView(envScheds[i]) }
  if (method === 'DELETE') { if (i < 0) fail(404, `environment ${project}/${env} has no schedule`); envScheds.splice(i, 1); return null }
  const bad = [...(body.pause ?? []), ...(body.resume ?? [])].find((c) => c.trim().split(/\s+/).length !== 5)
  if (!body.pause?.length || !body.resume?.length) fail(422, 'schedule: at least one pause and one resume entry')
  if (bad) fail(422, `cron: five fields, e.g. "0 20 * * 1-5" (got "${bad}")`)
  if (projects.find((x) => x.name === project)?.protected?.some((x) => x.environment === env)) fail(422, `environment ${env} is protected: its changes wait for approvals, so it cannot have a schedule`)
  const x = { project, environment: env, by: 'you', updated: new Date().toISOString(), schedule: { pause: body.pause, resume: body.resume, time_zone: body.time_zone, exclude: body.exclude, suspend_cron: body.suspend_cron }, state: envScheds[i]?.state }
  if (i < 0) envScheds.push(x); else envScheds[i] = x
  return envSchedView(x)
}

// ---- ETags (If-Match) ----
// Each app, database and project has a version that moves on every write;
// its ETag is sent with GETs and checked on writes with If-Match. With
// ?mock&conflict in the URL, the first If-Match save of each record finds
// it "changed by somebody else" (the conflict dialog).
const mockVersions = {}
const conflictDemo = typeof location !== 'undefined' && new URLSearchParams(location.search).has('conflict')
const conflictShown = new Set()
const mockETag = (key) => `"mock-${key.replace(/[^a-z0-9]+/gi, '-')}-${mockVersions[key] ?? 1}"`
function etagKey(p) {
  const m = p.match(/^\/api\/(apps|addons|projects)\/([^/]+)$/)
  return m ? `${m[1]}:${decodeURIComponent(m[2])}` : ''
}

// ?mock&fail=<regex>:<status> (repeatable): calls whose path (with its
// query) or "METHOD path" matches answer that status with a body like the
// server's, to see error, no-permission and read-only states, e.g.
// fail=^/api/rollouts:403 or fail=^PATCH /api/apps/:423. Statuses: 403
// (a role; 403s: a token scope), 404, 409, 412, 423, 500, 503 (GETs: no
// Nomad leader; writes: read-only). ?mock&slow=<ms> answers every call
// that much later, to see the loading states.
const demoQuery = typeof location !== 'undefined' ? new URLSearchParams(location.search) : new URLSearchParams()
const failRules = demoQuery.getAll('fail').flatMap((f) => {
  const m = f.match(/^(.*):(\d{3}s?)$/)
  if (!m) return []
  try { return [{ re: new RegExp(m[1]), status: m[2] }] } catch { return [] }
})
const slowMs = Math.min(Math.max(+demoQuery.get('slow') || 0, 0), 60000)
function failAs(method, path, status) {
  const write = method !== 'GET'
  switch (status) {
    case '403': fail(403, `role "viewer" cannot do this (needs ${write ? 'deployer' : 'admin'})`)
    case '403s': fail(403, "the token's scopes (read) do not include " + (write ? 'deploy' : 'logs'))
    case '404': fail(404, 'not found')
    case '409': fail(409, 'another change to it is in progress (rollout 3f2a91c0); try again when it finishes')
    case '412': { const msg = 'app shop--production--web changed since you read it: reload it and apply your change again'; fail(412, msg, { error: msg, code: 'etag_mismatch', etag: '"demo-etag-2"' }) }
    case '423': {
      const until = new Date(Date.now() + 20 * 3600e3)
      fail(423, `environment production of shop is frozen until ${until.toISOString().slice(0, 16).replace('T', ' ')} UTC (holiday freeze): deploys wait for the window to end; an admin of the project can override it`,
        { frozen: { reason: 'holiday freeze', start: new Date(Date.now() - 4 * 3600e3).toISOString(), until: until.toISOString(), environments: ['production'] } })
    }
    case '500': fail(500, 'nomad: Unexpected response code: 500 (rpc error: failed to get conn: dial tcp 10.0.0.12:4647: i/o timeout)')
    case '503': fail(503, write ? 'read-only: a migration to schema v3 is running' : 'Unexpected response code: 500 (No cluster leader)')
    default: fail(+status.slice(0, 3) || 500, `demo failure ${status}`)
  }
}

export async function handle(method, path, body, opts = {}) {
  if (slowMs) await wait(slowMs)
  for (const r of failRules) if (r.re.test(path) || r.re.test(`${method} ${path}`)) {
    await wait(150)
    // An admin's failure names its trace, as X-Flotila-Trace does.
    try { failAs(method, path, r.status) } catch (e) { if (me.role === 'admin' && !freshMock) e.trace = mockFailTrace(); throw e }
  }
  const p = new URL(path, 'http://mock.invalid').pathname
  const key = etagKey(p)
  let m0
  if (method !== 'GET' && key && new URL(path, 'http://mock.invalid').searchParams.get('dry_run') === 'true') {
    // A dry run (review before saving) checks If-Match and changes nothing.
    if (opts.ifMatch && opts.ifMatch !== '*' && opts.ifMatch !== mockETag(key)) fail(412, 'changed since you read it: reload it and apply your change again', { code: 'etag_mismatch', etag: mockETag(key) })
    return handleInner(method, path, body, opts)
  }
  if (method === 'POST' && (m0 = p.match(/^\/api\/apps\/([^/]+)\/volumes\/move$/))) { await wait(180); return moveVolumesMock(decodeURIComponent(m0[1]), body) }
  if ((m0 = p.match(/^\/api\/apps\/([^/]+)\/undo$/))) { await wait(180); return undoMock(method, decodeURIComponent(m0[1]), body) }
  // The last change of each app (undo.go reads it from the deploy records).
  const um = p.match(/^\/api\/apps\/([^/]+?)(\/pause|\/resume)?$/)
  let undoBefore
  if (um && ((method === 'PUT' || method === 'PATCH') && !um[2] || method === 'POST' && um[2]) && apps.some((a) => a.id === decodeURIComponent(um[1])) && !(method === 'PATCH' && body?.restarted)) {
    const id = decodeURIComponent(um[1])
    undoBefore = { id, kind: um[2] ? um[2].slice(1) : 'patch', before: structuredClone(appDetail(id).app) }
  }
  if (p === '/api/projects' && method === 'GET') {
    const out = await handleInner(method, path, body, opts)
    return out.map((pr) => ({ ...pr, etag: mockETag(`projects:${pr.name}`) }))
  }
  if (key && method === 'GET' && key.startsWith('projects:')) {
    const pr = (await handleInner('GET', '/api/projects', undefined, {})).find((x) => x.name === key.slice(9))
    if (!pr) fail(404, 'not found')
    return { ...pr, etag: mockETag(key) }
  }
  if (key && method !== 'GET' && method !== 'POST' && opts.ifMatch) {
    if (conflictDemo && !conflictShown.has(key)) { conflictShown.add(key); mockVersions[key] = (mockVersions[key] ?? 1) + 1 }
    const cur = mockETag(key)
    if (opts.ifMatch !== '*' && opts.ifMatch !== cur) {
      const kind = { apps: 'app', addons: 'add-on', projects: 'project' }[key.split(':')[0]]
      const msg = `${kind} ${key.split(':')[1]} changed since you read it: reload it and apply your change again`
      fail(412, msg, { error: msg, code: 'etag_mismatch', etag: cur })
    }
  }
  const out = await handleInner(method, path, body, opts)
  if (key && method === 'GET' && out && typeof out === 'object' && !Array.isArray(out)) return { ...out, etag: mockETag(key) }
  if (key && (method === 'PUT' || method === 'PATCH' || method === 'DELETE')) mockVersions[key] = (mockVersions[key] ?? 1) + 1
  if (undoBefore && !out?.approval) {
    const k = `apps:${undoBefore.id}`
    if (undoBefore.kind !== 'patch') mockVersions[k] = (mockVersions[k] ?? 1) + 1
    undoLast[undoBefore.id] = { ...undoBefore, at: new Date().toISOString(), etag: mockETag(k) }
    return { ...out, etag: mockETag(k) }
  }
  return out
}

// Undo (undo.go): the change before the app's newest one comes back,
// unless the app changed since (its ETag moved).
const undoLast = {}
function undoDiff(from, to) {
  const out = []
  const show = (v) => (v === undefined ? '' : typeof v === 'string' ? v : JSON.stringify(v))
  for (const k of new Set([...Object.keys(from), ...Object.keys(to)])) {
    if (['id', 'name', 'project', 'environment', 'services', 'paused', 'paused_counts', 'resumed', 'build'].includes(k)) continue
    if (JSON.stringify(from[k]) !== JSON.stringify(to[k])) out.push({ path: k, kind: from[k] === undefined ? 'added' : to[k] === undefined ? 'removed' : 'changed', from: show(from[k]), to: show(to[k]) })
  }
  for (const sv of to.services ?? []) {
    const was = (from.services ?? []).find((x) => x.name === sv.name)
    if (!was) { out.push({ path: `services[${sv.name}]`, kind: 'added' }); continue }
    for (const k of ['count', 'cpu', 'memory_mb', 'domains', 'command']) if (JSON.stringify(was[k]) !== JSON.stringify(sv[k])) out.push({ path: `services[${sv.name}].${k}`, kind: 'changed', from: show(was[k]), to: show(sv[k]) })
  }
  for (const sv of from.services ?? []) if (!(to.services ?? []).some((x) => x.name === sv.name)) out.push({ path: `services[${sv.name}]`, kind: 'removed' })
  return out
}
function undoPlanMock(id) {
  const u = undoLast[id], etag = mockETag(`apps:${id}`), name = id.split('--').pop()
  if (!u) return { available: false, code: 'none', reason: 'nothing to undo: no change of the app was made in this demo yet', changes: [], etag }
  if (u.etag !== etag) return { available: false, code: 'changed_since', reason: `app ${name} changed since its last deploy: open the deploy history to see what changed and roll back from there`, changes: [], etag }
  const cur = appDetail(id).app
  const action = u.kind === 'pause' ? 'resume' : u.kind === 'resume' ? 'pause' : 'patch'
  const changes = action === 'resume' ? [{ path: 'paused', kind: 'removed' }] : action === 'pause' ? [{ path: 'paused', kind: 'added' }] : undoDiff(cur, u.before)
  if (action === 'patch' && !changes.length) return { available: false, code: 'nothing', reason: 'nothing to undo: the last deploy changed no settings', changes: [], etag }
  return { available: true, action, reverts: { seq: 2, time: u.at, by: 'you', image: cur.image }, to: { seq: 1, time: u.at, image: u.before.image }, changes, etag }
}
async function undoMock(method, id, body) {
  if (!apps.some((a) => a.id === id)) fail(404, 'no such app')
  const plan = undoPlanMock(id)
  if (method === 'GET') return plan
  if (body?.etag && body.etag !== plan.etag) { const msg = `app ${id.split('--').pop()} changed since: nothing was undone; open its deploy history to see what changed and roll back from there`; fail(412, msg, { error: msg, code: 'etag_mismatch', etag: plan.etag }) }
  if (!plan.available) fail(409, plan.reason, { error: plan.reason, code: plan.code })
  const u = undoLast[id]
  delete undoLast[id]
  if (plan.action === 'patch') putApp(id, u.before)
  else await handleInner('POST', `/api/apps/${encodeURIComponent(id)}/${plan.action}`, {})
  mockVersions[`apps:${id}`] = (mockVersions[`apps:${id}`] ?? 1) + 1
  return { app: id, action: plan.action, status: 'undone', reverts: plan.reverts, to: plan.to, changes: plan.changes, etag: mockETag(`apps:${id}`) }
}

async function handleInner(method, path, body, { raw, signal, token } = {}) {
  body = body === undefined ? undefined : JSON.parse(JSON.stringify(body)) // as if sent over the wire
  await wait(raw ? 50 : 180)
  const url = new URL(path, 'http://mock.invalid')
  const p = url.pathname
  let m
  // The demo opens on the login screen; any name and password get in.
  // ?fresh: nobody has an account; the install token (anything of 8+
  // characters but an flt_ token) signs in as root.
  if (p === '/api/login/hint') return { no_users: users.length === 0 }
  if (p === '/api/me' && token && freshMock && !token.startsWith('flt_')) {
    if (token.length < 8) throw Object.assign(new Error('unauthorized'), { status: 401 })
    signedIn = true; return { ...structuredClone(me), via: 'root' }
  }
  if (p === '/api/me' && token) {
    if (!/^flt_\w{8,}$/.test(token)) throw Object.assign(new Error('unauthorized'), { status: 401 })
    signedIn = true; return { ...structuredClone(me), via: 'token' }
  }
  if (p.startsWith('/api/me/inbox')) { const r = inboxMock(method, p, body); if (r !== undefined) return r }
  if (p === '/api/me/prefs') return prefsMock(method, body)
  if (p === '/api/me') { if (!signedIn) throw Object.assign(new Error('unauthorized'), { status: 401 }); return structuredClone(me) }
  // A fresh cluster runs neither central logs nor tracing (as the server answers then).
  // An archived project is read-only (archive.go): writes 423 but the
  // unarchive and deletes.
  if (method !== 'GET' && method !== 'DELETE' && !/\/(un)?archive$/.test(p) && url.searchParams.get('dry_run') !== 'true') {
    const am = p.match(/^\/api\/(?:apps|addons)\/([^/]+?)--/) ?? p.match(/^\/api\/projects\/([^/]+)/)
    const ap = am && projects.find((x) => x.name === decodeURIComponent(am[1]))
    if (ap?.archived) fail(423, `project ${ap.name} is archived since ${ap.archived.at.slice(0, 16).replace('T', ' ')} UTC: it is read-only until an admin unarchives it`, { code: 'archived', project: ap.name })
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/(archive|unarchive)$/))) return archiveMock(method, decodeURIComponent(m[1]), m[2], body)
  if (freshMock && (p === '/api/logs' || p === '/api/logs/tail')) fail(503, 'central logs are not running (Components → Central logs)')
  if (freshMock && p.startsWith('/api/traces')) fail(503, 'tracing is not running (job flotila-traces; install it on the Components page)')
  if (p === '/api/login') {
    if (totp.enabled && !body?.code) fail(401, 'enter the code from your authenticator app', { error: 'enter the code from your authenticator app', totp_required: true, ...(passkeys.length ? { passkey: { state: 'demo', options: { challenge: 'AAAA', allowCredentials: [] } } } : {}) })
    signedIn = true; renameMe(body?.username); return structuredClone(me)
  }
  if (p === '/api/login/passkey/options') return { state: 'demo', options: { challenge: 'AAAA', rpId: location.hostname, allowCredentials: [], userVerification: 'required' } }
  if (p === '/api/login/passkey') { signedIn = true; return structuredClone(me) }
  if (p === '/api/logout') { signedIn = false; return null }
  readOnlyGate(method, p, url, typeof body === 'object' ? body : undefined)
  { const v = volumesMock(method, p); if (v !== undefined) return v }
  { const v = notesMock(method, p, body); if (v !== undefined) return v }
  { const v = envSchedulesMock(method, p, body); if (v !== undefined) return v }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/references$/))) {
    const project = decodeURIComponent(m[1]), env = url.searchParams.get('environment') ?? ''
    if (!env) fail(422, 'environment is required: references resolve inside one environment')
    const kindVar = { postgres: 'DATABASE_URL', mysql: 'DATABASE_URL', mariadb: 'DATABASE_URL', mongodb: 'MONGODB_URL', redis: 'REDIS_URL', valkey: 'REDIS_URL', libsql: 'LIBSQL_URL', clickhouse: 'CLICKHOUSE_URL', s3: 'S3_ENDPOINT', meilisearch: 'MEILI_URL', nats: 'NATS_URL', rabbitmq: 'RABBITMQ_URL', qdrant: 'QDRANT_URL', redpanda: 'KAFKA_BROKERS' }
    const group = (n) => envGroups.find((g) => g.project === project && g.name === n && g.environment === env) ?? envGroups.find((g) => g.project === project && g.name === n && !g.environment)
    const byName = (a, b) => a.name.localeCompare(b.name)
    return {
      project, environment: env, address_keys: ['HOST', 'HOSTPORT', 'INTERNAL_URL', 'PORT'],
      apps: apps.filter((a) => a.project === project && a.environment === env).map((a) => {
        const keys = new Set([...(a.env_groups ?? []).flatMap((n) => Object.keys(group(n)?.env ?? {})), ...(envKeys[a.id] ?? ['APP_ENV', 'PAYMENTS_API_KEY', 'SECRET_KEY_BASE', 'SENTRY_DSN', 'SMTP_URL'])])
        const ported = (a.services ?? []).filter((s) => s.port > 0)
        return { name: a.name, env_keys: [...keys].sort(), keys: a.domains?.length ? ['URL', 'DOMAIN'] : [], services: ported.map((s, i) => ({ name: s.name, port: s.port, ...(i ? {} : { default: true }) })) }
      }).sort(byName),
      addons: dbs.filter((d) => d.project === project && d.environment === env).map((d) => ({ name: d.name, kind: d.kind,
        keys: [...new Set(['DATABASE', 'HOST', 'HOSTPORT', 'PASSWORD', 'PORT', 'URL', 'USER', kindVar[d.kind] ?? 'URL'])] })).sort(byName),
      secret_stores: secretStores.filter((s) => s.project === project).map((s) => ({ name: s.name, kind: s.kind })).sort(byName),
    }
  }
  if (method === 'POST' && (m = p.match(/^\/api\/projects\/([^/]+)\/env-groups\/([^/]+)\/rotate$/))) {
    const project = decodeURIComponent(m[1]), name = decodeURIComponent(m[2]), env = url.searchParams.get('environment') ?? ''
    const g = envGroups.find((x) => x.project === project && x.name === name && (x.environment ?? '') === env) ?? fail(404, `env group ${name} not found`)
    const missing = (body?.keys ?? []).filter((k) => !(k in (g.env ?? {})))
    if (missing.length) fail(422, missing.map((k) => `env_rotate: ${k}: not set here`).join('\n'))
    const view = groupView(g)
    return { group: view, rollout: view.apps.length ? 'mock-redeploy' : '' }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/env-groups(?:\/([^/]+))?$/))) {
    const project = decodeURIComponent(m[1]), name = m[2] && decodeURIComponent(m[2]), env = url.searchParams.get('environment') ?? ''
    if (!name) return envGroups.filter((g) => g.project === project).map(groupView)
    const i = envGroups.findIndex((g) => g.project === project && g.name === name && (g.environment ?? '') === env)
    if (method === 'GET') { if (i < 0) fail(404, 'env group not found'); return groupView(envGroups[i]) }
    if (method === 'DELETE') {
      if (i < 0) fail(404, 'env group not found')
      const used = groupView(envGroups[i]).apps
      if (used.length) fail(409, `env group "${name}" is used by ${used.join(', ')}`)
      envGroups.splice(i, 1); return null
    }
    if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, `env group name "${name}": lowercase letters, digits and single dashes`)
    let genv = body.env ?? envGroups[i]?.env ?? {}
    if (method === 'PATCH' && body.env_import) {
      genv = { ...(envGroups[i]?.env ?? {}) }
      for (const [k, v] of Object.entries(envImportPatch(body.env_import, genv))) v === null ? delete genv[k] : (genv[k] = v)
    }
    const g = { project, ...(env ? { environment: env } : {}), name, description: body.description ?? envGroups[i]?.description ?? '', env: genv }
    if (i < 0) envGroups.push(g); else envGroups[i] = g
    const view = groupView(g)
    return { group: view, rollout: i >= 0 && view.apps.length ? 'mock-redeploy' : '' }
  }
  if (p.startsWith('/api/seal')) return sealMock(method, p, body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/gitops(\/sync)?$/))) return gitopsMock(decodeURIComponent(m[1]), method, m[2] ?? '', url.searchParams, body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/log-exclusions(\/preview)?$/))) return logExclusionsMock(method, decodeURIComponent(m[1]), !!m[2], body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/log-drains(?:\/([^/]+))?(\/test)?$/))) {
    const project = decodeURIComponent(m[1]), name = m[2] && decodeURIComponent(m[2])
    if (!name) return { collector: 'ok', drains: structuredClone(logDrains.filter((d) => d.project === project)) }
    const i = logDrains.findIndex((d) => d.project === project && d.name === name)
    if (m[3]) { if (i < 0) fail(404, 'log drain not found'); return logDrains[i].status?.errors ? { ok: false, error: 'http-intake.logs.datadoghq.eu answered 403 Forbidden' } : { ok: true } }
    if (method === 'GET') { if (i < 0) fail(404, 'log drain not found'); return { drain: structuredClone(logDrains[i]) } }
    if (method === 'DELETE') { if (i < 0) fail(404, 'log drain not found'); logDrains.splice(i, 1); return null }
    if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, `log drain name "${name}": lowercase letters, digits and single dashes`)
    const old = logDrains[i]
    const d = { project, name, kind: body.kind, url: body.url || undefined, user: body.user || undefined, site: body.site || undefined, tenant: body.tenant || undefined,
      environments: body.environments?.length ? body.environments : undefined, apps: body.apps?.length ? body.apps : undefined, min_level: body.min_level || undefined, disabled: body.disabled || undefined,
      has_token: body.token !== undefined ? !!body.token : !!old?.has_token, has_password: body.password !== undefined ? !!body.password : !!old?.has_password }
    if (i < 0) logDrains.push(d); else logDrains[i] = d
    return { drain: d, collector: 'ok' }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/secret-stores(?:\/([^/]+))?(\/test)?$/))) {
    const project = decodeURIComponent(m[1]), name = m[2] && decodeURIComponent(m[2])
    const view = (s) => ({ ...s, used_by: Object.values(apps).filter((a) => a.project === project && Object.values(a.env ?? {}).some((v) => String(v).includes(`secret:${s.name}:`))).map((a) => a.id) })
    if (!name) return secretStores.filter((s) => s.project === project).map(view)
    const i = secretStores.findIndex((s) => s.project === project && s.name === name)
    if (m[3]) { if (i < 0) fail(404, 'secret store not found'); return body?.path ? { ok: true, found: !String(body.key).startsWith('x') } : { ok: true } }
    if (method === 'GET') { if (i < 0) fail(404, 'secret store not found'); return view(secretStores[i]) }
    if (method === 'DELETE') {
      if (i < 0) fail(404, 'secret store not found')
      if (view(secretStores[i]).used_by.length) fail(409, `secret store "${name}" is used by ${view(secretStores[i]).used_by.join(', ')}`)
      secretStores.splice(i, 1); return null
    }
    const auth = body.client_id ? 'universal_auth' : body.role_id ? 'approle' : body.token ? 'token' : secretStores[i]?.auth ?? 'none'
    if (auth === 'none') fail(422, 'credentials: required')
    const s = { project, name, kind: body.kind, address: body.address, ...(body.kind === 'vault' ? { mount: body.mount || 'secret', kv_version: body.kv_version || 2, namespace: body.namespace } : {}),
      ...(body.kind === 'infisical' ? { infisical_project: body.infisical_project, infisical_env: body.infisical_env } : {}), refresh_minutes: body.refresh_minutes ?? 0, auth }
    if (i < 0) secretStores.push(s); else secretStores[i] = s
    return { store: view(s), rollout: '' }
  }
  if (p.startsWith('/api/shared-storage/metrics')) return history('storage', '', url.searchParams.get('range'))
  if (p.startsWith('/api/shared-storage')) return sharedStorageMock(method, p, body, url.searchParams)
  if (p.startsWith('/api/backups/repository')) return backupRepoMock(method, p, body)
  if (p.startsWith('/api/backups/repositories')) { const r = backupReposMock(method, p, body); if (r !== undefined) return r }
  if (p === '/api/backups/copy') {
    if (method === 'PUT') {
      if (!body.repository) { backupCopy = { configured: false, addons: [] }; return backupCopy }
      backupCopy = { configured: true, repository: body.repository, access_key_id: body.access_key_id || undefined, region: body.region || undefined, addons: backupCopy.addons ?? [] }
    }
    return structuredClone(backupCopy)
  }
  if (p === '/api/registries') {
    const hosts = Object.values(apps).map((x) => { const f = (x.image ?? '').split('/')[0]; return /[.:]|^localhost$/.test(f) && x.image.includes('/') ? f : 'registry-1.docker.io' })
    return registries.map((r) => ({ ...r, apps: hosts.filter((h) => h === r.host).length }))
  }
  if ((m = p.match(/^\/api\/registries\/([^/]+)$/))) {
    let host = decodeURIComponent(m[1])
    if (host === 'docker.io' || host === 'index.docker.io') host = 'registry-1.docker.io'
    const i = registries.findIndex((x) => x.host === host)
    if (method === 'DELETE') { if (i < 0) fail(404, 'not found'); registries.splice(i, 1); return null }
    if (!/^[a-z0-9.-]+(:\d+)?$/.test(host)) fail(422, `host "${host}": a registry host like ghcr.io or registry.example.com:5000`)
    if (!body.username || (i < 0 && !body.password)) fail(422, 'username and password (or token) are required')
    const rec = { host, username: body.username, has_password: true }
    if (i < 0) registries.push(rec); else registries[i] = rec
    return { ...rec, apps: 0 }
  }
  if (p === '/api/cluster') { tickUpgrade(); tickNodeMaint(); tickMachines(); return structuredClone(cluster) }
  if (p === '/api/cluster/capacity') return capacityMock()
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/fit$/)) && method === 'POST') return fitMock(body)
  if (p === '/api/cluster/maintenance') { tickNodeMaint(); return structuredClone(nodeMaint).sort((a, b) => a.start.localeCompare(b.start)) }
  if ((m = p.match(/^\/api\/cluster\/maintenance\/([^/]+)(\/end)?$/))) {
    const i = nodeMaint.findIndex((w) => w.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'maintenance window not found')
    const w = nodeMaint[i], n = cluster.nodes.find((x) => x.id === w.node_id)
    if (m[2]) {
      if (w.status !== 'active') fail(409, `the window is ${w.status}: only an active one ends (cancel a scheduled one)`)
      Object.assign(w, { status: 'ended', ended: new Date().toISOString(), ended_by: 'admin', applied: true })
      if (n) { n.drain = undefined; n.eligible = true }
      return structuredClone(w)
    }
    if (w.status === 'active') fail(409, 'the window is active: end it first (POST …/end)')
    if (w.status === 'scheduled') { Object.assign(w, { status: 'cancelled', ended: new Date().toISOString(), ended_by: 'admin' }); return structuredClone(w) }
    nodeMaint.splice(i, 1); return null
  }
  if ((m = p.match(/^\/api\/cluster\/nodes\/([^/]+)\/meta$/))) {
    const n = cluster.nodes.find((x) => x.id === decodeURIComponent(m[1]))
    if (!n) fail(404, 'node not found')
    if (method === 'GET') return nodeMetaView(n)
    if (n.status !== 'ready') fail(409, `node ${n.name} is ${n.status}: its meta changes through its own agent, which must be up`)
    const set = body.set ?? {}, unset = body.unset ?? []
    if (!Object.keys(set).length && !unset.length) fail(422, 'nothing to change')
    const src = (nodeMetaSrc[n.id] ??= { static: {}, dynamic: {} })
    const cur = nodeMetaMerged(src)
    for (const [k, v] of Object.entries(set)) {
      if (!/^[a-zA-Z0-9_]{1,64}$/.test(k)) fail(422, `key "${k}": letters, digits and _ (up to 64), so placement.spread and \${meta.${k}} can use it`)
      if (v.length > 512) fail(422, `${k}: the value is longer than 512 bytes`)
    }
    for (const k of unset) if (!(k in cur)) fail(422, `unset ${k}: the node has no such key`)
    const reserved = [...Object.keys(set), ...unset].filter((k) => k.startsWith('flotila_') || k.startsWith('connect.')).sort()
    if (reserved.length && !body.confirm) fail(409, `${reserved.join(', ')}: reserved (the edge, edge DNS or Nomad follow them); send "confirm": true to change them`)
    for (const [k, v] of Object.entries(set)) src.dynamic[k] = v
    for (const k of unset) src.dynamic[k] = null
    n.meta = nodeMetaMerged(src)
    if ('flotila_edge' in set || unset.includes('flotila_edge')) n.edge = n.meta.flotila_edge === 'true'
    return nodeMetaView(n)
  }
  if ((m = p.match(/^\/api\/cluster\/nodes\/([^/]+)\/maintenance$/))) {
    const n = cluster.nodes.find((x) => x.id === decodeURIComponent(m[1]))
    if (!n) fail(404, 'node not found')
    const d = String(body.duration ?? '').match(/^(\d+)(m|h)$/)
    const mins = d ? +d[1] * (d[2] === 'h' ? 60 : 1) : 0
    if (mins < 1 || mins > 168 * 60) fail(422, 'duration: from 1m to 168h, such as 2h or 90m')
    if (n.status === 'down') fail(409, `node ${n.name} is down`)
    const start = body.start && Date.parse(body.start) > Date.now() ? new Date(body.start).toISOString() : new Date().toISOString()
    const end = new Date(Date.parse(start) + mins * 60000).toISOString()
    const clash = nodeMaint.find((w) => w.node_id === n.id && (w.status === 'scheduled' || w.status === 'active') && w.start < end && start < w.end)
    if (clash) fail(409, `it overlaps window ${clash.id} (${clash.start} to ${clash.end})`)
    if (!body.force && !cluster.nodes.some((o) => o.id !== n.id && o.pool === n.pool && o.status === 'ready' && o.eligible && !o.drain)) fail(409, `no other eligible node in pool ${n.pool}: draining ${n.name} would leave its apps nowhere to run (force: drain it anyway)`)
    const w = { id: 'nm-' + Math.random().toString(16).slice(2, 14), node_id: n.id, node_name: n.name, reason: (body.reason ?? '').trim(), start, end, deadline_seconds: body.deadline_seconds ?? 600, force: !!body.force, by: 'admin', created: new Date().toISOString(), status: 'scheduled', applied: false }
    nodeMaint.push(w); tickNodeMaint()
    if (body.announce) announcementsRec.push({ id: 'an-' + w.id, title: `Maintenance of node ${n.name}: ${new Date(start).toUTCString().slice(0, 22)} UTC for ${body.duration}`, body: w.reason, level: 'warning', starts: new Date().toISOString(), ends: end, dismissible: true, source: 'node-maintenance:' + w.id, by: me.name, created: new Date().toISOString() })
    return structuredClone(w)
  }
  if (p === '/api/cluster/control-plane') {
    const loops = ['autoscale-queues', 'autoscaling', 'canary', 'cost-reports', 'db-failover', 'db-maintenance', 'digests', 'edge-dns', 'ephemeral', 'gitops', 'health', 'log-drains', 'metrics-token', 'node-maintenance', 'notify', 'oncall', 'preview-data', 'reconcile', 'rollouts', 'rotations', 'scans', 'scheduled-deploys', 'schedules', 'secret-refresh', 'sleep', 'status-subscriptions', 'temp-credentials', 'template-registries', 'upgrades', 'uptime', 'verify', 'volume-usage', 'watches', 'webhooks', 'audit-stream', 'anomalies']
    const lease = { canary: 'canary', 'cost-reports': 'cost-report', 'db-failover': 'dbfailover', digests: 'digest', health: 'health', oncall: 'oncall', scans: 'scans', 'scheduled-deploys': 'scheduled-deploys', schedules: 'schedule', sleep: 'sleep', uptime: 'uptime', webhooks: 'webhooks', 'volume-usage': 'volumes' }
    const now = Date.now()
    return {
      replica: 'flotila-7f9c4-a1b2c3', version: '0.13.0', started: new Date(now - 3 * 86400e3).toISOString(),
      schema_version: 2, stored_schema_version: 2, read_only: false, goroutines: 184, heap_bytes: 48_300_000,
      requests: 182_431, errors_5xx: 37, errors_4xx: 1_204, request_rate: 4.3 + Math.random(), error_rate: 0, in_flight: 2,
      warnings: 61, errors_logged: 3, events: 2_318, webhook_deliveries: { ok: 412, failed: 6 }, metrics_token: 'stored',
      last_scrape: new Date(now - 12e3).toISOString(),
      routes: [
        { pattern: 'GET /api/apps', requests: 41_220, errors: 0, avg_ms: 38.2 },
        { pattern: 'GET /api/apps/{name}', requests: 30_118, errors: 4, avg_ms: 22.7 },
        { pattern: 'GET /api/events', requests: 18_902, errors: 0, avg_ms: 12.1 },
        { pattern: 'GET /', requests: 12_440, errors: 0, avg_ms: 0.8 },
        { pattern: 'GET /metrics', requests: 17_280, errors: 0, avg_ms: 3.4 },
        { pattern: 'PUT /api/apps/{name}', requests: 312, errors: 21, avg_ms: 412.5 },
      ].sort((a, b) => b.requests - a.requests),
      loops: loops.map((name, i) => ({
        name, runs: 1000 + i * 37, errors: name === 'notify' ? 2 : name === 'edge-dns' ? 5 : 0,
        last_duration_s: name === 'reconcile' ? 1.8 : 0.004 + (i % 5) * 0.03, last_run: new Date(now - ((i * 7) % 60) * 1000).toISOString(),
        running: name === 'reconcile', lease: lease[name], lease_held: !!lease[name] && i % 2 === 0,
      })),
    }
  }
  if (p === '/api/health/checks') {
    const checks = [
      { id: 'raft', category: 'cluster', title: 'Raft quorum', status: 'ok', finding: '3 servers, tolerates 1 failure(s)', docs: '/guide/cluster' },
      { id: 'versions', category: 'cluster', title: 'Nomad and Consul versions', status: 'ok', finding: 'Nomad 1.11.1 (6), Consul 1.21.2 (3)', docs: '/guide/upgrading' },
      { id: 'nodes', category: 'cluster', title: 'Nodes', status: 'ok', finding: '3 node(s) ready', docs: '/guide/cluster' },
      { id: 'disk', category: 'cluster', title: 'Disk and memory', status: 'warn', finding: 'node-3: disk / 88%', items: ['node-3: disk / 88%'], hint: 'free space (docker system prune on the node, old volumes) or add a disk; at 100% databases stop', docs: '/guide/cluster' },
      { id: 'clock', category: 'cluster', title: 'Clocks', status: 'ok', finding: '3 node(s) within 2s of the control plane (largest 40ms on node-2)', docs: '/guide/cluster' },
      { id: 'edge', category: 'edge', title: 'Edge nodes', status: 'ok', finding: '2 edge nodes healthy', docs: '/guide/edge' },
      { id: 'apps_domain', category: 'edge', title: 'Apps domain', status: 'ok', finding: '*.apps.example.com resolves to 203.0.113.11, 203.0.113.12 (the edge)', docs: '/guide/domains#the-apps-domain' },
      { id: 'certificates', category: 'edge', title: 'Certificates', status: 'fail', finding: '1 of 9 certificates need attention', items: ['analytics.example.com: missing (no such host)'], hint: "check the domain's DNS points at the edge; the Edge page shows the ACME error", docs: '/guide/edge' },
      { id: 'backups', category: 'data', title: 'Backups', status: 'warn', finding: '1 database(s) without backups', items: ['shop--staging--cache'], hint: 'set backup.schedule on each database that holds data you need', docs: '/guide/database-backups#backup-retention-and-a-second-repository' },
      { id: 'snapshots', category: 'security', title: 'Raft snapshots', status: 'ok', finding: 'encrypted to age1dw66462s…n8jkg', docs: '/guide/disaster-recovery#the-snapshot-key' },
      { id: 'drills', category: 'data', title: 'Restore drills', status: 'ok', finding: '1 database(s) drilled, the last drills passed', docs: '/guide/database-backups#restore-drills' },
      { id: 'components', category: 'platform', title: 'Components', status: 'warn', finding: 'older than this release: Central logs', items: ['Central logs'], hint: 'update them on the Components page (a plan shows what changes)', docs: '/guide/components' },
      { id: 'registry', category: 'platform', title: 'Build registry', status: 'ok', finding: 'registry.example.com answers (401)', docs: '/guide/builds' },
      { id: 'token', category: 'security', title: 'Control plane token', status: 'ok', finding: 'workload identity (the task\'s own token)', docs: '/guide/install' },
      { id: 'two_factor', category: 'security', title: 'Two-factor sign-in of admins', status: 'warn', finding: '1 of 2 admins sign in with a password alone: ops', items: ['ops'], hint: 'turn on two-factor sign-in (Account page: an authenticator app or a passkey)', docs: '/guide/sign-in' },
      { id: 'host_binds', category: 'security', title: 'Bind mounts of host paths', status: 'ok', finding: 'no job can bind-mount host paths on the 3 nodes', docs: '/guide/hardening#bind-mounts' },
      { id: 'schema', category: 'platform', title: 'Data schema', status: 'ok', finding: 'schema v60, flotila dev, writable', docs: '/guide/upgrading' },
    ]
    // A fresh cluster: one node, no domains, backups and registry not set up.
    if (freshMock) {
      const set = (id, v) => Object.assign(checks.find((c) => c.id === id), { items: undefined, hint: undefined }, v)
      set('raft', { finding: '1 server (no failure tolerated: add two servers for high availability)', status: 'warn', hint: 'join two more servers (bootstrap.sh on two more machines)' })
      set('nodes', { finding: '1 node(s) ready' })
      set('disk', { status: 'ok', finding: 'every node under 80% disk and memory' })
      set('certificates', { status: 'ok', finding: 'no domains yet' })
      set('apps_domain', appsDomainMock ? {} : { finding: 'not set: every web app needs a domain of its own', hint: 'set an apps domain on the Edge page so new apps get a URL at once' })
      set('backups', backupRepo.configured ? { status: 'ok', finding: 'no databases or volumes to back up yet' } : { status: 'fail', finding: 'no backup repository: scheduled backups fail', hint: 'set one up on the Setup or System page' })
      set('drills', { status: 'ok', finding: 'no databases to drill yet' })
      set('components', { status: 'ok', finding: '2 installed, healthy and current' })
      set('registry', regMock.address || regMock.domain ? { finding: `${regMock.address || regMock.domain} answers (401)` } : { finding: 'no build registry (git builds are off)' })
      const admins = users.filter((u) => u.role === 'admin')
      set('two_factor', !admins.length ? { status: 'warn', finding: 'no admin accounts: only the install token signs in', hint: 'create your admin account (Setup page)' }
        : admins.every((u) => u.totp || u.passkeys || (u.name === me.name && (totp.enabled || passkeys.length))) ? { status: 'ok', finding: `all ${admins.length} admin(s) use two-factor sign-in` }
        : { status: 'warn', finding: `${admins.length} admin(s) sign in with a password alone`, hint: 'turn on two-factor sign-in (Account page: an authenticator app or a passkey)' })
    }
    const counts = { ok: 0, warn: 0, fail: 0 }
    for (const c of checks) counts[c.status]++
    return { checked: new Date().toISOString(), status: counts.fail ? 'fail' : counts.warn ? 'warn' : 'ok', counts, checks }
  }
  if (p === '/api/images/inspect') {
    // A few well-known images; anything else is a plain image without facts.
    const image = url.searchParams.get('image') ?? ''
    const base = image.split('@')[0].replace(/:[^/:]*$/, '').split('/').pop()
    if (base === 'missing') throw Object.assign(new Error(`image ${image} not found in its registry`), { status: 404 })
    const known = {
      ghost: { user: 'node', exposed_ports: ['2368/tcp'], volumes: ['/var/lib/ghost/content'], working_dir: '/var/lib/ghost' },
      nginx: { exposed_ports: ['80/tcp'], stop_signal: 'SIGQUIT' },
      'uptime-kuma': { exposed_ports: ['3001/tcp'], volumes: ['/app/data'], healthcheck: { test: ['CMD-SHELL', 'curl -f http://localhost:3001/ || exit 1'], interval: 60 } },
      grafana: { user: '472', exposed_ports: ['3000/tcp'], volumes: ['/var/lib/grafana'] },
    }[base] ?? { user: '1000', exposed_ports: ['8080/tcp'] }
    const hints = { port: 0, volumes: known.volumes ?? [], runs_as_root: false, summary: [] }
    for (const ep of known.exposed_ports ?? []) { const [n, proto] = ep.split('/'); if (proto === 'tcp' && !hints.port) hints.port = +n }
    const user = (known.user ?? '').split(':')[0]
    if (!user || user === 'root' || user === '0') hints.runs_as_root = true
    else if (/^\d+$/.test(user)) hints.uid = +user
    const m = /(?:curl|wget)[^|;&]*?https?:\/\/(?:localhost|127\.0\.0\.1)(?::(\d+))?(\/[^\s'"|;&]*)?/.exec((known.healthcheck?.test ?? []).slice(1).join(' '))
    if (m) { hints.health_path = m[2] || '/'; if (m[1]) hints.health_port = +m[1] }
    if (hints.port) hints.summary.push(`port ${hints.port}`)
    for (const v of hints.volumes) hints.summary.push(`volume ${v}`)
    hints.summary.push(hints.runs_as_root ? 'runs as root' : hints.uid !== undefined ? `runs as uid ${hints.uid}` : `runs as user ${user}`)
    if (hints.health_path) hints.summary.push(`health check ${hints.health_path}`)
    return { image, digest: 'sha256:' + 'ab'.repeat(32), platform: 'linux/amd64', platforms: ['linux/amd64', 'linux/arm64'], size: 52428800, ...known, hints }
  }
  if (p === '/api/pools') {
    const by = { default: { name: 'default', nodes: 0, ready: 0 } }
    for (const n of cluster.nodes) {
      const pl = (by[n.pool] ??= { name: n.pool, nodes: 0, ready: 0 })
      pl.nodes++
      if (n.arch && !(pl.archs ??= []).includes(n.arch)) pl.archs.push(n.arch)
      if (n.status === 'ready' && n.eligible && !n.drain) pl.ready++
    }
    ;(by[dbPoolMock] ??= { name: dbPoolMock, nodes: 0, ready: 0 }).databases = true
    ;(by[buildSettingsMock.pool] ??= { name: buildSettingsMock.pool, nodes: 0, ready: 0 }).builds = true
    return Object.values(by)
  }
  if (p === '/api/cluster/rebalance') {
    if (method === 'POST') {
      if (cluster.scheduler.algorithm !== 'spread') fail(409, 'Nomad fills one node after the other: switch new instances to spread over the nodes first')
      rebalanceRun = { by: me.name, started: new Date().toISOString(), status: 'running', steps: rebalanceMoves() }
      const next = () => {
        const r = rebalanceRun, was = r.steps.find((x) => x.status === 'moving')
        if (was) was.status = 'done'
        const s = r.stopping ? null : r.steps.find((x) => x.status === 'pending')
        if (s) { s.status = 'moving'; setTimeout(next, 5000) } else r.status = r.stopping ? 'stopped' : 'done'
      }
      next()
      return structuredClone(rebalanceRun)
    }
    if (method === 'DELETE') { rebalanceRun.stopping = true; return structuredClone(rebalanceRun) }
    const done = rebalanceRun?.status === 'done'
    const nodes = cluster.nodes.filter((n) => n.status === 'ready' && n.eligible).map((n) => ({ id: n.id, name: n.name, pool: n.pool, now: (n.memory_used_mb / n.memory_mb) * 100 }))
    for (const n of nodes) { n.after = n.name === 'fsn1-3' ? 71 : n.name === 'fsn1-2' ? 52 : n.now; if (done) n.now = n.after }
    return { spread: cluster.scheduler.algorithm === 'spread', nodes, moves: done || nodes.length < 2 ? [] : rebalanceMoves(), notes: [], run: rebalanceRun && structuredClone(rebalanceRun) }
  }
  if (p === '/api/cluster/scheduler') {
    // The agent on the first node applies it within a minute.
    cluster.scheduler.pending = body.algorithm
    setTimeout(() => { cluster.scheduler.algorithm = body.algorithm; delete cluster.scheduler.pending }, 3000)
    return { algorithm: body.algorithm }
  }
  if (p === '/api/cluster/builds') {
    if (method === 'PUT') {
      if (body.max_running != null && !(Number.isInteger(body.max_running) && body.max_running >= 0 && body.max_running <= 100)) fail(422, 'max_running must be 0-100 (0: no limit)')
      buildSettingsMock = { ...buildSettingsMock, ...body, pool: (body.pool ?? buildSettingsMock.pool) || 'default' }
    }
    const pool_ready = buildSettingsMock.pool === 'default' || cluster.nodes.some((n) => n.pool === buildSettingsMock.pool && n.status === 'ready' && n.eligible && !n.drain)
    return { ...buildSettingsMock, pool_ready }
  }
  if (p === '/api/cluster/database-pool') { dbPoolMock = body.pool || 'default'; return { pool: dbPoolMock } }
  if (p === '/api/cluster/upgrade' && method === 'GET') { tickUpgrade(); return { upgrade: structuredClone(upgrade), latest: { nomad: '2.1.2', consul: '2.1.2', flotila: '0.5.0' }, flotila_version: '0.4.0' } }
  if (p === '/api/cluster/upgrade') {
    if (upgrade?.state === 'running') fail(409, 'an upgrade is running: wait for it, or cancel it')
    const live = cluster.nodes.filter((n) => n.status === 'ready')
    const rank = (n) => (body.kind === 'flotila' && n.agent?.mode === 'init' ? 0 : n.server ? (n.id === 'node-1' ? 2 : 1) : 3)
    const at = (n) => body.kind === 'hashicorp' && (!body.nomad || n.nomad_version === body.nomad) && (!body.consul || n.consul_version === body.consul)
    upgrade = { id: 'mock', kind: body.kind, nomad: body.nomad, consul: body.consul, version: body.version, state: 'running', by: 'admin', started: new Date().toISOString(),
      error: 'left out, not ready: nbg1-old',
      steps: live.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name)).map((n) => ({ node_id: n.id, name: n.name, server: n.server, first: n.agent?.mode === 'init',
        state: at(n) ? 'skipped' : 'pending', message: at(n) ? 'already at these versions' : '' })) }
    return upgrade
  }
  if (p === '/api/cluster/network-isolation') {
    if (method === 'PUT') {
      if (body.mode !== undefined && !['off', 'audit', 'enforce'].includes(body.mode)) fail(422, 'mode: "off", "audit" or "enforce"')
      const bad = (body.trusted_jobs ?? []).find((j) => !/^[A-Za-z0-9_.-]{1,64}\/[A-Za-z0-9_.@-]{1,128}\*?$/.test(j.trim()))
      if (bad) fail(422, `trusted_jobs: "${bad}" is not namespace/job (letters, digits, . _ - @, a * at the end for a prefix)`)
      if (body.mode !== undefined) netiso.mode = body.mode
      if (body.trusted_jobs) netiso.trusted_jobs = [...new Set(body.trusted_jobs.map((j) => j.trim()).filter(Boolean))].sort()
      netiso.changed_by = 'admin'; netiso.changed_at = new Date().toISOString(); netiso.generated = new Date().toISOString()
    }
    return netisoView()
  }
  if (p === '/api/cluster/upgrade/cancel') { if (upgrade?.state !== 'running') fail(409, 'no upgrade is running'); upgrade.cancel = true; return upgrade }
  if (p === '/api/cluster/upgrade/resume') { upgrade.state = 'running'; upgrade.steps.forEach((x) => { if (x.state === 'failed') x.state = 'pending' }); return upgrade }
  if ((m = p.match(/^\/api\/cluster\/clouds\/([^/]+)$/))) return cloudOffer(decodeURIComponent(m[1]), 2)
  if (p === '/api/cluster/nodes' && method === 'POST') {
    const mc = { name: `flotila-node-${Math.random().toString(16).slice(2, 8).padEnd(6, '0')}`, cloud: body.cloud, provider: clouds.find((c) => c.name === body.cloud)?.provider, id: '58212401', type: body.type, location: body.location, pool: body.pool || 'default', edge: body.edge, by: 'peter', at: new Date().toISOString(), late: false }
    ;(cluster.machines ??= []).push(mc)
    return mc
  }
  if ((m = p.match(/^\/api\/cluster\/machines\/([^/]+)$/))) { cluster.machines = (cluster.machines ?? []).filter((x) => x.name !== decodeURIComponent(m[1])); return null }
  if (p === '/api/cluster/join') {
    const q = (v) => `'${v}'`
    const args = ['--join 10.0.0.11', `--join-token ${q('eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.eyJhdWQiOiJmbG90aWxhLWpvaW4i….c2lnbmF0dXJl')}`, `--pin ${q('sha256//q1V9w3dkKx0z7mE8n3pXcY4bT2aR6uLsHfJgN5oPiQk=')}`, `--intro-token ${q('eyJhbGciOiJSUzI1NiIsImtpZCI6Im…')}`, '--client']
    if (body.pool && body.pool !== 'default') args.push(`--node-pool ${q(body.pool)}`)
    if (!body.edge) args.push('--no-edge')
    return { command: `curl -fsSL 'https://flotila.dev/v0.4.0/bootstrap.sh' | sudo sh -s -- \\\n  ${args.join(' \\\n  ')}`, pool: body.pool || 'default', edge: !!body.edge, expires: new Date(Date.now() + 86400000).toISOString(), legacy_token: false }
  }
  if ((m = p.match(/^\/api\/cluster\/nodes\/([^/]+)(\/drain|\/eligibility)?$/))) {
    const i = cluster.nodes.findIndex((n) => n.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'node not found')
    const n = cluster.nodes[i]
    if (m[2] === '/drain' && method === 'POST') { n.drain = { deadline: new Date(Date.now() + (body.deadline_seconds || 1) * 1000).toISOString(), started: new Date().toISOString() }; n.eligible = false; return { node: n.name, status: 'draining' } }
    if (m[2] === '/drain') { n.drain = undefined; n.eligible = true; return { node: n.name, status: 'eligible' } }
    if (m[2] === '/eligibility') { n.eligible = body.eligible; return { node: n.name, eligible: n.eligible } }
    if (n.status !== 'down' && !n.machine) fail(409, `node ${n.name} is ${n.status}: drain it, shut the machine down, then remove it once it is down`)
    cluster.nodes.splice(i, 1); return null
  }
  if (p === '/api/git/connections') return structuredClone(gitConns)
  if ((m = p.match(/^\/api\/git\/connections\/([^/]+)\/repos$/))) {
    const c = gitConns.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'git connection not found')
    return ['platform/api', 'platform/web/storefront'].map((f) => ({ full_name: f, private: true, default_branch: 'main', clone_url: `${c.url}/${f}` }))
  }
  if ((m = p.match(/^\/api\/git\/connections\/([^/]+)\/branches$/))) return ['main', 'develop']
  if ((m = p.match(/^\/api\/git\/connections\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    const i = gitConns.findIndex((c) => c.name === name)
    if (method === 'DELETE') {
      if (i < 0) fail(404, 'not found')
      if (gitConns[i].apps.length) fail(409, `used by ${gitConns[i].apps.join(', ')}`)
      gitConns.splice(i, 1); return null
    }
    if (method === 'PUT') {
      if (!/^[a-z][a-z0-9-]{0,30}$/.test(name)) fail(422, 'name: lowercase letters, digits and dashes, e.g. gitlab')
      if (!['gitlab', 'gitea'].includes(body.kind)) fail(422, 'kind: gitlab or gitea (also for Forgejo)')
      if (i < 0 && !body.token) fail(422, 'token: an access token')
      if (body.token === 'bad') fail(422, 'token: git forge: 401 Unauthorized (401)')
      const c = { name, kind: body.kind, url: body.url.replace(/\/+$/, ''), login: 'peter', base: location.origin, created: new Date().toISOString(), created_by: me.name,
        hook_url: `${location.origin}/hooks/git/${name}`, apps: i < 0 ? [] : gitConns[i].apps }
      if (i < 0) gitConns.push(c); else gitConns[i] = c
      return structuredClone(c)
    }
    if (i < 0) fail(404, 'not found')
    return structuredClone(gitConns[i])
  }
  if (p === '/api/github/apps') {
    if (method === 'POST') {
      if (githubApps.some((g) => g.name === body.name && !g.pending)) fail(409, `a GitHub App named ${body.name} is already connected`)
      fail(422, 'the demo cannot create a GitHub App: in a real cluster this opens GitHub with the app manifest')
    }
    return structuredClone(githubApps)
  }
  if ((m = p.match(/^\/api\/github\/apps\/([^/]+)\/repos$/))) return structuredClone(githubRepos)
  if ((m = p.match(/^\/api\/github\/apps\/([^/]+)\/branches$/))) {
    const r = url.searchParams.get('repo')
    return r === 'acme/shop-web' ? ['develop', 'main', 'feat/checkout'] : ['main', 'staging']
  }
  if ((m = p.match(/^\/api\/github\/apps\/([^/]+)$/))) {
    const i = githubApps.findIndex((g) => g.name === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'not found')
    if (method === 'DELETE') {
      if (githubApps[i].apps.length) fail(409, `used by ${githubApps[i].apps.join(', ')}: change their source first`)
      githubApps.splice(i, 1); return null
    }
    return structuredClone(githubApps[i])
  }
  if (p === '/api/crowdsec') {
    if (method === 'PUT') {
      if (body.enroll_key && body.enroll_key !== '-' && !/^[A-Za-z0-9]{10,64}$/.test(body.enroll_key)) fail(422, 'enroll_key: the key from the CrowdSec console (app.crowdsec.net, Security Engines, Enroll)')
      crowdsec = { ...crowdsec, enabled: body.enabled ?? crowdsec.enabled, allow: body.allow ?? crowdsec.allow, community: body.community ?? crowdsec.community, updated: new Date().toISOString(), updated_by: me.name,
        enroll_key_set: body.enroll_key === '-' ? false : body.enroll_key ? true : crowdsec.enroll_key_set }
    }
    return structuredClone(crowdsec)
  }
  if (p === '/api/crowdsec/decisions') {
    if (!crowdsec.enabled) fail(503, 'CrowdSec is off')
    if (method === 'POST') {
      const range = body.value.includes('/')
      csDecisions.unshift({ id: csNext++, type: 'ban', scope: range ? 'Range' : 'Ip', value: body.value, origin: 'flotila', scenario: body.reason || `blocked by ${me.name}`,
        until: new Date(Date.now() + (parseInt(body.duration) || 24) * 3600e3).toISOString(), created: new Date().toISOString(), events: 1 })
      crowdsec.decisions = csDecisions.length
      return null
    }
    crowdsec.decisions = csDecisions.length
    return structuredClone(csDecisions)
  }
  if ((m = p.match(/^\/api\/crowdsec\/decisions\/(\d+)$/))) {
    const i = csDecisions.findIndex((d) => d.id === Number(m[1]))
    if (i < 0) fail(404, 'no such decision (expired or removed)')
    const v = csDecisions[i].value
    csDecisions = csDecisions.filter((d) => d.value !== v); crowdsec.decisions = csDecisions.length
    return null
  }
  if (p === '/api/components' || p.startsWith('/api/components/')) return componentsMock(method, p, body)
  if (p.startsWith('/api/registry/retention')) return retentionMock(method, p, body)
  if (p === '/api/system/rerender') return rerenderMock(method)
  if (p === '/api/registry' || p === '/api/registry/test') return registryMock(method, p, body)
  if (p === '/api/setup' || p === '/api/setup/admin') return setupMock(method, p, body)
  if (p === '/api/scanning' || p.startsWith('/api/scans') || /^\/api\/apps\/[^/]+\/(scan|packages|licenses)$/.test(p)) return scanMock(method, p, body, url)
  if (p === '/api/edge/waf') return wafMock(url.searchParams.get('domain'))
  if (p === '/api/edge' || p === '/api/edge/routes' || p === '/api/edge/certificates' || p === '/api/edge/settings') return edgeMock(method, p, body)
  if (p === '/api/edge/pages') {
    if (method === 'PUT') {
      if (/\{(\$|env\.|file\.)/.test(body.unknown_app ?? '')) fail(422, 'unknown_app: {$…}, {env.…} and {file.…} placeholders are not allowed')
      edgePages.unknown_app = (body.unknown_app ?? '').trim()
    }
    return { ...edgePages }
  }
  if (p === '/api/edge/dns/sync') {
    if (!edgeDNS) fail(404, 'edge DNS is not set up')
    edgeDNS.status.checked = new Date().toISOString()
    return structuredClone(edgeDNS)
  }
  if (p === '/api/edge/dns') {
    if (method === 'DELETE') { if (!edgeDNS) fail(404, 'edge DNS is not set up'); edgeDNS = null; return null }
    if (method === 'PUT') {
      const provider = body.provider || 'cloudflare'
      if (!['cloudflare', 'route53', 'hetzner', 'digitalocean'].includes(provider)) fail(422, 'provider: cloudflare, route53, hetzner or digitalocean')
      if (provider === 'route53' && !body.key_id) fail(422, 'key_id: the AWS access key ID (AKIA…)')
      const same = edgeDNS && (edgeDNS.provider || 'cloudflare') === provider && (edgeDNS.key_id ?? '') === (body.key_id ?? '')
      if (!same && !body.token) fail(422, 'token: the credentials of ' + provider)
      if (body.token === 'wrong') fail(422, 'token: the provider did not accept the credentials (Cloudflare: Authentication error (403))')
      const st = edgeDNS?.status ?? { nodes: [], records: {} }
      edgeDNS = { provider, ...(provider === 'route53' ? { key_id: body.key_id } : {}), token_set: true, names: body.names, ttl: body.ttl || 60, enabled: body.enabled !== false, updated: new Date().toISOString(), updated_by: me.name, status: st }
      return structuredClone(edgeDNS)
    }
    if (!edgeDNS) fail(404, 'edge DNS is not set up')
    return structuredClone(edgeDNS)
  }
  if (p === '/api/sso') return ssoProviders.map((x) => ({ name: x.name, title: x.title || x.name, kind: x.kind }))
  const ssoView = (x) => ({ ...structuredClone(x), callback: `${location.origin}/api/sso/${x.name}/callback`, scim_url: `${location.origin}/api/scim/${x.name}/v2`,
    ...(x.kind === 'saml' ? { entity_id: `${location.origin}/api/sso/${x.name}/metadata` } : {}) })
  if (p === '/api/sso/providers') return ssoProviders.map(ssoView)
  if ((m = p.match(/^\/api\/sso\/providers\/([^/]+)\/groups$/))) {
    const name = decodeURIComponent(m[1])
    if (!ssoProviders.some((x) => x.name === name)) fail(404, 'not found')
    return structuredClone(ssoGroupsOf[name] ?? [])
  }
  if ((m = p.match(/^\/api\/sso\/providers\/([^/]+)\/scim$/))) {
    const x = ssoProviders.find((y) => y.name === decodeURIComponent(m[1]))
    if (!x) fail(404, 'not found')
    x.scim = method === 'POST'
    return method === 'POST' ? { token: 'scim_' + Math.random().toString(36).slice(2), url: ssoView(x).scim_url } : null
  }
  if ((m = p.match(/^\/api\/sso\/providers\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    const i = ssoProviders.findIndex((x) => x.name === name)
    if (method === 'DELETE') { if (i < 0) fail(404, 'not found'); ssoProviders.splice(i, 1); return null }
    if (body.kind === 'oidc' && !/^https:\/\//.test(body.issuer ?? '')) fail(422, 'issuer: an https URL, e.g. https://accounts.google.com')
    if (body.kind !== 'saml' && i < 0 && !body.client_secret) fail(422, 'client_id and client_secret are required')
    if (body.kind === 'saml' && !body.metadata_url && !body.metadata && !ssoProviders[i]?.metadata) fail(422, 'metadata: the identity provider\'s metadata (XML or metadata_url) is required')
    for (const [j, gm] of (body.group_mappings ?? []).entries()) {
      if (gm.team && !teams.some((t) => t.name === gm.team)) fail(422, `group_mappings[${j}].team: no team "${gm.team}"`)
      if (gm.team && teams.find((t) => t.name === gm.team)?.scim) fail(422, `group_mappings[${j}].team: "${gm.team}" is managed by SCIM`)
    }
    body.group_mappings = (body.group_mappings ?? []).map((gm) => Object.fromEntries(Object.entries(gm).filter(([, v]) => v)))
    const rec = { ...(ssoProviders[i] ?? {}), ...body, name, has_secret: body.kind !== 'saml' }
    if (body.kind === 'saml' && body.metadata_url) rec.metadata = '<EntityDescriptor/>'
    delete rec.client_secret
    if (i < 0) ssoProviders.push(rec); else ssoProviders[i] = rec
    return ssoView(rec)
  }
  if (p === '/api/me/totp' && method === 'GET') return { enabled: totp.enabled, recovery_left: totp.recovery_left, has_password: true }
  if (p === '/api/me/totp' && method === 'POST') {
    if (totp.enabled) fail(409, 'two-factor sign-in is already on; turn it off first to use a new device')
    const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
    return { secret, url: `otpauth://totp/flotila:${me.name}?secret=${secret}&issuer=flotila&algorithm=SHA1&digits=6&period=30` }
  }
  if (p === '/api/me/totp/confirm' || p === '/api/me/totp/recovery') {
    if (!/^\d{6}$/.test((body?.code ?? '').trim())) fail(422, 'that code does not match; check the time on your phone and try the next one')
    totp.enabled = true; totp.recovery_left = 10
    users.find((x) => x.name === me.name) && (users.find((x) => x.name === me.name).totp = true)
    return { recovery_codes: mockCodes() }
  }
  if (p === '/api/me/totp' && method === 'DELETE') {
    if (!(body?.code ?? '').trim()) fail(403, 'wrong two-factor code')
    totp.enabled = false; totp.recovery_left = 0
    users.find((x) => x.name === me.name) && (users.find((x) => x.name === me.name).totp = false)
    return null
  }
  if (p === '/api/me/passkeys' && method === 'GET') return structuredClone(passkeys)
  if (p === '/api/me/passkeys/options') return { state: 'demo', options: { challenge: 'AAAA', user: { id: 'AAAA', name: me.name } } }
  if (p === '/api/me/passkeys' && method === 'POST') {
    const pk = { id: body.id, name: body.name || `Passkey ${passkeys.length + 1}`, synced: true, created: new Date().toISOString() }
    passkeys.push(pk); return structuredClone(pk)
  }
  if ((m = p.match(/^\/api\/me\/passkeys\/([^/]+)$/))) {
    const i = passkeys.findIndex((x) => x.id === decodeURIComponent(m[1]))
    if (i < 0) fail(404, 'no such passkey')
    if (method === 'DELETE') { passkeys.splice(i, 1); return null }
    passkeys[i].name = body.name; return structuredClone(passkeys[i])
  }
  if ((m = p.match(/^\/api\/(?:me|users\/([^/]+))\/signins$/))) return structuredClone(signInsOf[m[1] ? decodeURIComponent(m[1]) : me.name] ?? [])
  if ((m = p.match(/^\/api\/(?:me|users\/([^/]+))\/sessions(?:\/([^/]+))?$/))) {
    const who = m[1] ? decodeURIComponent(m[1]) : me.name
    const list = (sessionsOf[who] ??= [])
    if (method === 'GET') {
      const pol = sessionPolicy, at = (t, h) => new Date(new Date(t).getTime() + h * 3600e3)
      return list.map((x) => {
        let ends = new Date(x.expires)
        if (pol.max_hours && at(x.created, pol.max_hours) < ends) ends = at(x.created, pol.max_hours)
        if (pol.idle_minutes && at(x.last_seen, pol.idle_minutes / 60) < ends) ends = at(x.last_seen, pol.idle_minutes / 60)
        return { ...x, ends: ends.toISOString(), current: x.current && who === me.name }
      }).filter((x) => new Date(x.ends) > Date.now())
    }
    if (m[2]) { const i = list.findIndex((x) => x.id === decodeURIComponent(m[2])); if (i < 0) fail(404, 'no such session'); list.splice(i, 1); return null }
    sessionsOf[who] = url.searchParams.get('others') === 'true' ? list.filter((x) => x.current) : []
    return null
  }
  if ((m = p.match(/^\/api\/users\/([^/]+)\/passkeys$/))) {
    const u = users.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such user')
    u.passkeys = 0; if (u.name === me.name) passkeys.length = 0
    return null
  }
  if ((m = p.match(/^\/api\/users\/([^/]+)\/totp$/))) {
    const u = users.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such user')
    u.totp = false; return null
  }
  if (p.startsWith('/api/me/password')) {
    if (!body?.current) fail(403, 'current password is wrong')
    mockPassword(body?.new, [me.name])
    me.weak_password = false
    return null
  }
  if (p === '/api/me/reauth' && method === 'GET') {
    const min = sessionPolicy.reauth_minutes
    return { minutes: min, reauth_at: reauthAt, until: min ? new Date(Date.parse(reauthAt) + min * 60000).toISOString() : undefined, password: true, totp: totp.enabled, passkey: passkeys.length > 0, sso: ssoProviders.slice(0, 1).map((x) => ({ name: x.name, title: x.title || x.name })) }
  }
  if (p === '/api/me/reauth/passkey/options') return { state: 'demo', options: { challenge: 'AAAA', allowCredentials: [] } }
  if (p === '/api/me/reauth' && method === 'POST') {
    if (!body?.passkey) {
      if (!body?.password || body.password === 'wrong') fail(401, 'the password is wrong')
      if (totp.enabled && !body.code) fail(401, 'enter the code from your authenticator app', { error: 'enter the code from your authenticator app', totp_required: true })
    }
    reauthAt = new Date().toISOString()
    return { reauth_at: reauthAt, minutes: sessionPolicy.reauth_minutes }
  }
  if (method === 'POST' && p === '/api/me/tokens' && !token && !reauthAsked && sessionPolicy.reauth_minutes) {
    reauthAsked = true
    fail(403, 'reauth_required', { error: 'reauth_required', code: 'reauth_required', minutes: sessionPolicy.reauth_minutes, message: `confirm who you are to continue: this needs a sign-in or confirmation within the last ${sessionPolicy.reauth_minutes} minutes` })
  }
  if ((m = p.match(/^\/api\/(?:me|users\/([^/]+))\/tokens(?:\/([^/]+))?$/))) {
    const owner = m[1] ? decodeURIComponent(m[1]) : me.name
    const u = users.find((x) => x.name === owner) ?? fail(404, 'no such user')
    const list = (tokens[owner] ??= [])
    if (method === 'GET') return list.map((t) => ({ ...structuredClone(t), usage: usageReportMock(t.id, t) }))
    if (method === 'POST') {
      const name = (body?.name ?? '').trim()
      if (!name || name.length > 60) fail(422, 'name is required (what is this token for?), max 60 characters')
      const life = /^(\d+)d$/.exec(body?.expires_in ?? '')
      if (!life && tokenSettings.max_days) fail(422, `an expiry is required (expires_in, at most ${tokenSettings.max_days}d): the cluster limits tokens to ${tokenSettings.max_days} days`)
      if (life && tokenSettings.max_days && +life[1] > tokenSettings.max_days) fail(422, `the expiry is past the cluster's maximum token lifetime of ${tokenSettings.max_days} days`)
      if (list.length >= 20) fail(422, 'token limit reached (20); revoke one first')
      if (body?.role && !['viewer', 'deployer', 'admin'].includes(body.role)) fail(422, `role "${body.role}": one of admin, deployer, viewer`)
      const allow = mockAllowIPs(body?.allow_ips)
      const scopes = mockScopes(body?.scopes)
      const rec = { id: Math.random().toString(16).slice(2, 10), name, created: new Date().toISOString(),
        ...(body?.projects?.length ? { projects: [...new Set(body.projects)].sort() } : {}), ...(body?.role ? { role: body.role } : {}),
        ...(life ? { expires_at: daysAhead(+life[1]) } : {}), ...(allow.length ? { allow_ips: allow } : {}), ...(scopes.length ? { scopes } : {}) }
      list.push(rec); u.tokens = list.length
      return { ...rec, token: 'flt_' + Array.from({ length: 40 }, () => 'abcdefghijkmnpqrstuvwxyz23456789'[Math.floor(Math.random() * 32)]).join('') }
    }
    if (method === 'PATCH') {
      const t = list.find((x) => x.id === decodeURIComponent(m[2])) ?? fail(404, 'no such token')
      if (body?.scopes || body?.projects) {
        const sc = body.scopes && mockScopes(body.scopes)
        if (sc && !sc.length) fail(422, 'scopes: name at least one (no scopes means every scope: that would widen the token)')
        if (sc?.some((x) => x !== 'read' && t.scopes?.length && !t.scopes.includes(x))) fail(422, 'scopes: a token is only narrowed')
        if (body.projects && !body.projects.length) fail(422, 'projects: name at least one (no projects means all of them: that would widen the token)')
        if (body.projects?.some((x) => t.projects?.length && !t.projects.includes(x))) fail(422, 'projects: a token is only narrowed')
        if (sc) t.scopes = sc
        if (body.projects) t.projects = [...new Set(body.projects)].sort()
      }
      if (body?.allow_ips) {
        const allow = mockAllowIPs(body.allow_ips)
        if (allow.length) t.allow_ips = allow; else delete t.allow_ips
      }
      return structuredClone(t)
    }
    if (method === 'DELETE') {
      const i = list.findIndex((t) => t.id === decodeURIComponent(m[2]))
      if (i < 0) fail(404, 'no such token')
      list.splice(i, 1); u.tokens = list.length
      return null
    }
  }
  if (p === '/api/password-policy') {
    if (method === 'PUT') {
      const n = body?.min_length
      if (!Number.isInteger(n) || n < 10 || n > 64) fail(422, 'min_length: 10-64')
      Object.assign(passwordPolicy, { min_length: n, check_breached: !!body?.check_breached })
    }
    return structuredClone(passwordPolicy)
  }
  if (p === '/api/dormancy/policy') {
    if (method === 'PUT') {
      const days = (v) => Number.isInteger(v) && (v === 0 || (v >= 7 && v <= 3650))
      if (!days(body?.users_days ?? 0) || !days(body?.tokens_days ?? 0)) fail(422, 'users_days/tokens_days: 0 (off) or 7-3650')
      const w = body?.warn_days ?? 7
      if (!Number.isInteger(w) || w < 1 || w > 90) fail(422, 'warn_days: 1-90')
      Object.assign(dormancyPolicy, { users_days: body?.users_days ?? 0, tokens_days: body?.tokens_days ?? 0, warn_days: w,
        include_managed: !!body?.include_managed, exempt_users: body?.exempt_users ?? [], exempt_tokens: body?.exempt_tokens ?? [] })
    }
    return structuredClone(dormancyPolicy)
  }
  if (p === '/api/dormancy/preview') {
    return { policy: structuredClone(dormancyPolicy), items: dormancyItems(url.searchParams) }
  }
  if (p === '/api/two-factor/policy') {
    if (method === 'PUT') {
      const g = body?.grace_days ?? 0
      if (!Number.isInteger(g) || g < 0 || g > 90) fail(422, 'grace_days: 0-90')
      const roles = [...new Set(body?.roles ?? [])].sort()
      if (roles.some((r) => !rankOf[r])) fail(422, 'roles: admin, deployer or viewer')
      const on = !!body?.enabled
      const since = on ? (twoFactorPolicy.enabled && twoFactorPolicy.since) || new Date().toISOString() : undefined
      Object.assign(twoFactorPolicy, { enabled: on, roles, grace_days: g, exempt_sso: !!body?.exempt_sso, since })
      if (!on) delete twoFactorPolicy.since
    }
    return structuredClone(twoFactorPolicy)
  }
  if (p === '/api/rate-limits') {
    if (method === 'PUT') {
      const next = {}
      for (const [k, v] of Object.entries(body ?? {})) {
        if (!(k in rateDefaults)) fail(422, `${k}: not a class (read, write, exec, auth)`)
        if (v === null || v === undefined) continue
        if (!Number.isInteger(v) || (v !== 0 && (v < 10 || v > 100000))) fail(422, `${k}: 0 (no limit) or 10-100000 requests a minute`)
        next[k] = v
      }
      for (const k of Object.keys(rateCustom)) delete rateCustom[k]
      Object.assign(rateCustom, next)
    }
    return rateView()
  }
  if (p === '/api/admin-approval') {
    if (method === 'PUT') {
      const b = body ?? {}
      const bad = (b.actions ?? []).find((a) => !adminActions.some((x) => x.name === a))
      if (bad) fail(422, `actions: "${bad}" is not one of ${adminActions.map((x) => x.name).join(', ')}`)
      if (b.enabled && !adminRule.enabled && adminRuleView().admins < 2) fail(422, `the two-person rule needs at least two enabled admins (there are ${adminRuleView().admins}): add another admin first`)
      if (b.enabled !== undefined) adminRule.enabled = !!b.enabled
      if (b.actions) adminRule.actions = adminActions.filter((x) => !x.always && b.actions.includes(x.name)).map((x) => x.name)
      adminRule.updated_by = 'peter'; adminRule.updated = new Date().toISOString()
    }
    return adminRuleView()
  }
  if (p === '/api/admin-approvals') return structuredClone(adminRequests)
  {
    const m = p.match(/^\/api\/admin-approvals\/([^/]+)(?:\/(approve|reject))?$/)
    if (m) {
      const a = adminRequests.find((x) => x.id === m[1])
      if (!a) fail(404, 'no such request')
      if (method === 'POST') {
        if (a.status !== 'pending') fail(409, `the request is ${a.status}`)
        if (m[2] === 'approve' && a.requested_by === 'peter') fail(403, 'you asked for this: another admin approves it')
        Object.assign(a, { status: m[2] === 'approve' ? 'approved' : 'rejected', decided_by: 'peter', decided: new Date().toISOString(), comment: body?.comment ?? '' })
        if (m[2] === 'approve') { a.code = 200; return { admin_approval: structuredClone(a), result: {} } }
      }
      return structuredClone(a)
    }
  }
  if (p === '/api/hardening/lockdown') return lockdownMock(method, body)
  if (p === '/api/announcements' || p.startsWith('/api/announcements/')) return announcementsMock(method, p, url.searchParams, body)
  if (p === '/api/hardening') {
    if (method === 'PUT') {
      const b = body ?? {}
      if (b.root_token !== undefined && !['full', 'break_glass'].includes(b.root_token)) fail(422, 'root_token: "full" or "break_glass"')
      if (b.root_token === 'break_glass' && !hardeningView().admins) fail(422, 'root_token: break_glass needs an enabled admin user first')
      let allow
      if (b.admin_allow !== undefined) {
        allow = [...new Set(b.admin_allow.flatMap((v) => String(v).split(/[\s,]+/)).filter(Boolean))]
        if (allow.includes('private') && allow.length > 1) fail(422, 'admin_allow: "private" stands alone')
        if (allow.length > 20) fail(422, 'admin_allow: at most 20 ranges')
        const bad = allow.find((v) => v !== 'private' && !/^[0-9a-fA-F:.]+(\/\d{1,3})?$/.test(v))
        if (bad) fail(422, `admin_allow: "${bad}" is not an IPv4/IPv6 address or CIDR range`)
        allow = allow.map((v) => (v === 'private' || v.includes('/') ? v : `${v}/${v.includes(':') ? 128 : 32}`)).sort()
        const me = hardening.your_address
        const inside = !allow.length || allow.some((v) => v === `${me}/32` || (v.endsWith('/24') && me.startsWith(v.split('.').slice(0, 3).join('.') + '.')))
        if (!b.confirm && !inside) fail(409, `admin_allow leaves out your own address (${me}): you would lose the admin UI from here; add it, or send confirm to save anyway (the way back: bootstrap.sh --admin-allow off on the first node)`, { code: 'admin_lockout' })
      }
      if (b.outbound_private !== undefined) {
        const bad = b.outbound_private.find((k) => !hardening.outbound_classes.includes(k))
        if (bad) fail(422, `outbound_private: "${bad}" is not one of ${hardening.outbound_classes.join(', ')}`)
      }
      if (b.root_token !== undefined) hardening.root_token = b.root_token
      if (allow) hardening.admin_allow = allow
      if (b.outbound_private !== undefined) hardening.outbound_private = [...new Set(b.outbound_private)].sort()
      if (b.public_shares !== undefined) hardening.public_shares = !!b.public_shares
    }
    return hardeningView()
  }
  if (p === '/api/sessions/policy') {
    if (method === 'PUT') {
      const idle = body?.idle_minutes ?? 0, max = body?.max_hours ?? 0
      if (!Number.isInteger(idle) || (idle !== 0 && (idle < 15 || idle > 720))) fail(422, 'idle_minutes: 0 (none) or 15-720')
      if (!Number.isInteger(max) || max < 0 || max > 12) fail(422, 'max_hours: 0 (the default 12) or 1-12')
      const re = body?.reauth_minutes ?? sessionPolicy.reauth_minutes
      if (!Number.isInteger(re) || re < 0 || re > 720) fail(422, 'reauth_minutes: 0 (off) or 1-720')
      Object.assign(sessionPolicy, { idle_minutes: idle, max_hours: max, reauth_minutes: re })
    }
    return { ...sessionPolicy }
  }
  if (p === '/api/tokens/settings') {
    if (method === 'PUT') {
      const n = body?.max_days ?? 0
      if (!Number.isInteger(n) || n < 0 || n > 3650) fail(422, 'max_days: 0 (no maximum) to 3650')
      tokenSettings.max_days = n
    }
    return { ...tokenSettings }
  }
  if ((m = p.match(/^\/api\/tokens\/([^/]+)\/usage$/))) {
    const id = decodeURIComponent(m[1])
    for (const [user, list] of Object.entries(tokens)) {
      const t = list.find((x) => x.id === id)
      if (t && (user === me.name || me.role === 'admin')) return { user, token: structuredClone(t), usage: usageReportMock(id, t) }
    }
    fail(404, 'no such token')
  }
  if (p === '/api/tokens/unused') {
    const days = +(url.searchParams.get('days') ?? 30)
    return Object.entries(tokens).flatMap(([user, list]) => list.map((t) => ({ user, ...structuredClone(t) })))
      .map((t) => ({ ...t, idle_days: Math.floor((Date.now() - new Date(t.last_used ?? t.created)) / 864e5), ...(t.expires_at && new Date(t.expires_at) <= Date.now() ? { expired: true } : {}) }))
      .filter((t) => t.idle_days >= days)
  }
  if (p.startsWith('/api/invites')) { const v = invitesMock(method, p, body); if (v !== undefined) return v }
  if (p.startsWith('/api/cli-auth/')) { const v = cliAuthMock(method, p, body); if (v !== undefined) return v }
  if (p === '/api/users') return users.map(userView)
  if (p === '/api/teams') return structuredClone(teams)
  if ((m = p.match(/^\/api\/teams\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    const i = teams.findIndex((t) => t.name === name)
    if (method === 'DELETE') { if (i < 0) fail(404, 'no such team'); teams.splice(i, 1); return null }
    if (!/^[a-z][a-z0-9-]{1,30}$/.test(name)) fail(422, `team "${name}": 2-31 lowercase letters, digits, dashes`)
    for (const mb of body?.members ?? []) if (!users.some((u) => u.name === mb)) fail(422, `members: no user "${mb}"`)
    let t = { name, description: (body?.description ?? '').trim(), members: [...new Set(body?.members ?? [])].sort(), bindings: checkBindings(body?.bindings ?? []) }
    if (teams[i]?.scim) t = { ...teams[i], bindings: t.bindings } // SCIM sets the rest
    if (i < 0) teams.push(t); else teams[i] = t
    return structuredClone(t)
  }
  if ((m = p.match(/^\/api\/users\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    let u = users.find((x) => x.name === name)
    if (method === 'DELETE') {
      if (name === me.name) fail(422, 'you cannot delete yourself')
      if (!u) fail(404, 'no such user')
      users.splice(users.indexOf(u), 1); delete tokens[name]
      for (const t of teams) t.members = t.members.filter((x) => x !== name)
      return null
    }
    if (!/^[a-z][a-z0-9-]{1,30}$/.test(name)) fail(422, `username "${name}": 2-31 lowercase letters, digits, dashes`)
    if (!u) {
      if (!body?.role) fail(422, 'role is required: admin, deployer or viewer')
      u = { name, role: body.role, has_password: false, tokens: 0, created: new Date().toISOString(), projects: [] }
      users.push(u)
    }
    if (body?.role && body.role !== u.role) {
      if (name === me.name) fail(422, 'you cannot change your own role')
      u.role = body.role
    }
    if (body?.password != null) {
      if (body.password) mockPassword(body.password, [name, ...Object.values(u.sso ?? {})])
      u.has_password = !!body.password
      delete u.weak_password
    }
    if (body?.projects) u.projects = body.projects
    if (body?.bindings) u.bindings = checkBindings(body.bindings)
    for (const [k, v] of Object.entries(body?.sso ?? {})) {
      u.sso ??= {}
      if (v) u.sso[k] = v; else delete u.sso[k]
    }
    if (u.role === 'admin' && u.projects.length) fail(422, 'admins are global: remove the projects or pick deployer/viewer')
    return userView(u)
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/export$/))) {
    const t = exportDoc(decodeURIComponent(m[1]), url.searchParams.get('format'))
    return raw ? new Response(t) : t
  }
  if (p === '/api/plan' || p === '/api/apply') return planMock(p, body, url)
  if (p === '/api/openapi.json') {
    const doc = { openapi: '3.1.0', info: { title: 'flotila API', version: 'demo' }, paths: {
      '/api/apps': { get: { operationId: 'listApps', summary: 'List apps', 'x-flotila-role': 'viewer', 'x-flotila-scope': 'read', responses: { 200: { description: 'OK' } } } },
      '/api/apps/{name}': { put: { operationId: 'putApp', summary: 'Put app', 'x-flotila-role': 'deployer', 'x-flotila-scope': 'deploy', 'x-flotila-approval-gate': 'app.put', responses: { 200: { description: 'OK' } } } },
    }, components: { schemas: {}, securitySchemes: { token: { type: 'http', scheme: 'bearer' } } } }
    return raw ? new Response(JSON.stringify(doc, null, 2), { headers: { 'Content-Type': 'application/json' } }) : doc
  }
  if (p === '/api/system/whats-new' || p.startsWith('/api/system/update')) return whatsNewMock(method, p, body, url)
  if (p.startsWith('/api/system')) return systemMock(method, p, body)
  if (p === '/api/detect') return detectMock(url)
  if (p === '/api/import/compose') return importMock(body, url)
  if (p === '/api/import/docker-run') {
    // The image is the first word after the options; a port from -p.
    const cmd = String(typeof body === 'object' ? body.command : body).replace(/\\\n/g, ' ')
    if (!/\b(docker|podman)\s+(container\s+)?run\b/.test(cmd)) throw Object.assign(new Error('not a docker run command: give e.g. docker run -p 8080:80 nginx:1.27'), { status: 400 })
    const words = cmd.trim().split(/\s+/)
    const valued = new Set(['-p', '-e', '-v', '-u', '-w', '-m', '-h', '-l', '--name', '--restart', '--publish', '--env', '--volume', '--tmpfs', '--mount', '--env-file', '--user', '--memory', '--cpus'])
    let i = words.findIndex((w) => w === 'run') + 1, image = ''
    for (; i < words.length; i++) { const w = words[i]; if (!w.startsWith('-')) { image = w; break } if (valued.has(w)) i++ }
    if (!image) throw Object.assign(new Error('no image: the command needs one, e.g. docker run nginx:1.27'), { status: 400 })
    const port = /-p\s+(?:\d+:)?(\d+)/.exec(cmd)?.[1] ?? '8080'
    const name = (/--name[ =](\S+)/.exec(cmd)?.[1] ?? image.split('/').pop().split(':')[0]).toLowerCase()
    const project = url.searchParams.get('project') || name, env = url.searchParams.get('environment') || 'production'
    const warnings = [/--privileged/.test(cmd) && '--privileged dropped: flotila never runs privileged containers', /--network/.test(cmd) && '--network dropped: services reach each other by their addresses (${{app.HOSTPORT}})', `${name}: no domain: add domains to the service to reach it (flotila routes by domain; published host ports do not exist)`].filter(Boolean)
    return { project, yaml: `# flotila project ${project}, converted from docker-compose: read the warnings,\n# then flotila plan / flotila apply.\nenvironments:\n  ${env}:\n    apps:\n      ${name}:\n        image: ${image}\n        services:\n          - name: web\n            port: ${port}\nproject: ${project}\n`, warnings, files: /--env-file/.test(cmd) ? [{ path: '.env', kind: 'env_file', services: [name], required: true, provided: false }] : [] }
  }
  if (p === '/api/import/heroku') return importHerokuMock(body, url)
  if (p === '/api/import/render') return importRenderMock(body, url)
  if (p === '/api/import/kubernetes') return importKubernetesMock(body, url)
  if (p === '/api/import/dotenv') return dotenvPreviewMock(body, url)
  if (p === '/api/as-code' && method === 'POST') return asCodeMock(body)
  if (p.startsWith('/api/templates')) return templatesMock(method, p, body)
  if (p.startsWith('/api/template-registries')) return templateRegistriesMock(method, p, body)
  if (p.startsWith('/api/watches')) return watchesMock(method, p, body, url)
  if (p.startsWith('/api/checks') || p.startsWith('/api/status-pages')) return uptimeMock(method, p, body, url)
  if (p === '/api/mcp') return mcpMock(body)
  if (p === '/api/events' || /^\/api\/projects\/[^/]+\/webhooks/.test(p)) return eventsMock(method, p, body, url)
  if (p.startsWith('/api/audit-stream')) return auditStreamMock(method, p, body)
  if (p.startsWith('/api/security/anomalies')) return anomaliesMock(method, p, body, url)
  if (p.startsWith('/api/job-drift')) return jobDriftMock(method, p)
  if (p.startsWith('/api/security/blocks')) return addressBlocksMock(method, p, body)
  if (p === '/api/events/verify') {
    const first = evLog[0].seq, last = evLog.at(-1).seq
    return { ok: true, from: first, to: last, checked: evLog.length, unchained: 0, head: 'c41f0b7a9e2d58e6a1f3b09d7c25e8a4f6b1d0937e2a5c8f4d6b9e1a3c7f2d05', breaks: [] }
  }
  if (p === '/api/events/export') {
    const text = evLog.map((e, i) => JSON.stringify({ ...e, prev: i ? `h${evLog[i - 1].seq}` : '', hash: `h${e.seq}` })).join('\n') + '\n'
    return raw ? new Response(text) : text
  }
  if (p.startsWith('/api/comments/')) return commentsMock(method, p, body)
  if (p.startsWith('/api/approvals')) return approvalsMock(method, p, body, url)
  if (p === '/api/access' || p.startsWith('/api/access/')) return accessMock(method, p, body)
  const sessM = method === 'GET' && p.match(/^\/api\/(apps|addons)\/([^/]+)\/session-access$/)
  if (sessM) return sessionAccessMock(decodeURIComponent(sessM[2]))
  if (p === '/api/cluster/apps-domain' || /^\/api\/projects\/[^/]+\/apps-domain$/.test(p)) return appsDomainMockRoute(method, p, body, url)
  if (p === '/api/domain-settings') {
    if (method === 'PUT') {
      const free = [...new Set((body.free_suffixes ?? []).map((x) => x.toLowerCase()))].sort()
      if (free.some((x) => !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(x))) fail(422, 'free_suffixes: invalid domain')
      const was = domainSettings.require
      domainSettings = { require: !!body.require, free_suffixes: free, ...(body.require ? { since: was ? domainSettings.since : new Date().toISOString(), by: was ? domainSettings.by : me.name } : {}) }
    }
    return structuredClone(domainSettings)
  }
  if (p === '/api/domains/expiry' || p === '/api/domains/expiry/refresh' || p === '/api/domains/expiry/settings') return domainExpiryMock(method, '', p, body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/domains\/expiry(\/refresh)?$/))) return domainExpiryMock(method, decodeURIComponent(m[1]), p, body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/dns(\/sync)?$/))) return managedDNSMock(method, decodeURIComponent(m[1]), !!m[2], body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/domains(?:\/([^/]+)(\/verify)?)?$/))) {
    const pj = decodeURIComponent(m[1]), list = (domainClaims[pj] ??= [])
    const usedBy = (c) => apps.filter((a) => a.project === pj && a.domains.some((d) => c.status === 'verified' && (c.domain === d || (c.domain.startsWith('*.') && d.endsWith(c.domain.slice(1)))))).map((a) => a.id)
    const view = (c) => ({ ...structuredClone(c), used_by: usedBy(c), ...(c.status !== 'verified' ? { record: { type: 'TXT', name: '_flotila-challenge.' + c.domain.replace(/^\*\./, ''), value: 'flotila-verification=' + c.token } } : {}) })
    if (!m[2] && method === 'GET') return { settings: structuredClone(domainSettings), claims: list.map(view).sort((a, b) => a.domain.localeCompare(b.domain)), unverified_in_use: [] }
    if (!m[2]) {
      const d = (body.domain ?? '').trim().toLowerCase()
      if (!/^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(d)) fail(422, `invalid domain "${body.domain}"`)
      if (list.some((c) => c.domain === d)) fail(409, `${d} is already on this project's list`)
      const c = { domain: d, token: Math.random().toString(16).slice(2).padEnd(32, '7'), status: 'pending', created: new Date().toISOString(), created_by: me.name, tries: 0 }
      list.push(c)
      return view(c)
    }
    const d = decodeURIComponent(m[2]), c = list.find((x) => x.domain === d) ?? fail(404, `no claim on ${d} in this project`)
    if (m[3]) {
      c.checked = new Date().toISOString()
      if (c.status !== 'verified' && c.tries++ === 0) c.error = `no TXT record at _flotila-challenge.${d.replace(/^\*\./, '')} yet`
      else if (c.status !== 'verified') { c.status = 'verified'; c.verified = c.checked; delete c.error }
      return view(c)
    }
    if (domainSettings.require && usedBy(c).length) fail(409, `used by ${usedBy(c).join(', ')}: remove those domains first`)
    domainClaims[pj] = list.filter((x) => x !== c)
    return null
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/registry(\/rotate)?$/))) return registryProjectMock(method, decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/certificates(?:\/([^/]+))?$/))) {
    const pj = decodeURIComponent(m[1]), list = (certsMock[pj] ??= [])
    if (method === 'GET') return list.map(certView)
    if (method === 'DELETE') { certsMock[pj] = list.filter((c) => c.id !== decodeURIComponent(m[2])); return null }
    const blocks = (body.certificate ?? '').match(/-----BEGIN CERTIFICATE-----/g)?.length ?? 0
    if (!blocks) fail(422, 'certificate: no PEM certificate (-----BEGIN CERTIFICATE-----)')
    if (!/-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(body.key ?? '')) fail(422, 'key: no PEM private key (-----BEGIN PRIVATE KEY-----)')
    if (/mismatch/i.test(body.key)) fail(422, 'key: does not match the certificate (the first certificate must be the one for the key)')
    const domains = body.domains?.length ? body.domains.map((d) => d.trim().toLowerCase()) : ['www.example.com']
    const c = { id: Math.random().toString(16).slice(2, 14), project: pj, domains, subject: domains[0], issuer: 'Acme Corp Issuing CA', sans: domains, not_before: new Date().toISOString(),
      not_after: new Date(Date.now() + 365 * 864e5).toISOString(), fingerprint: [...Array(64)].map(() => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join(''), key_type: 'ecdsa-p256', chain: blocks,
      self_signed: blocks === 1, trusted: false, slot: list.length, size: (body.certificate.length + body.key.length), created: new Date().toISOString(), by: me.name }
    list.push(c)
    return certView(c)
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/ci-trust(?:\/([^/]+))?$/))) {
    const pj = decodeURIComponent(m[1]), list = (ciTrust[pj] ??= [])
    if (!m[2]) return list.map((t) => ({ ...structuredClone(t), usage: usageReportMock(`ci:${pj}/${t.name}`, t, false) }))
    const name = decodeURIComponent(m[2])
    if (method === 'DELETE') { ciTrust[pj] = list.filter((t) => t.name !== name); return null }
    const iss = { github: 'https://token.actions.githubusercontent.com', gitlab: 'https://gitlab.com' }[body.issuer] ?? body.issuer
    const allow = mockAllowIPs(body.allow_ips)
    const scopes = mockScopes(body.scopes)
    const old = list.find((x) => x.name === name)
    const t = { name, project: pj, issuer: iss, audience: body.audience || 'flotila', claims: body.claims, role: body.role || 'deployer', ttl_minutes: body.ttl_minutes || 15, ...(allow.length ? { allow_ips: allow } : {}), ...(scopes.length ? { scopes } : {}), created: old?.created ?? new Date().toISOString(), created_by: old?.created_by ?? me.name,
      ...(old?.last_used ? { last_used: old.last_used, last_subject: old.last_subject } : {}) }
    ciTrust[pj] = [...list.filter((x) => x.name !== name), t].sort((a, b) => a.name.localeCompare(b.name))
    return structuredClone(t)
  }
  if (p === '/api/shares' || p.startsWith('/api/shares/')) return sharesMock(method, null, decodeURIComponent(p.slice('/api/shares/'.length)), body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/shares$/))) return sharesMock(method, decodeURIComponent(m[1]), '', body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/badges(?:\/([^/]+))?$/))) return badgesMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), body)
  if (p.startsWith('/api/autoscaling') || p.startsWith('/api/clouds')) return groupsMock(method, p, body, url)
  if ((method === 'PUT' || method === 'PATCH') && (m = p.match(/^\/api\/apps\/([^/]+)$/)) && url.searchParams.get('dry_run') === 'true') return dryRunAppMock(method, decodeURIComponent(m[1]), body)
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)$/)) && method !== 'GET' && !url.searchParams.has('override_freeze')) {
    const [pj, env] = decodeURIComponent(m[2]).split('--')
    const f = freezeState(projects.find((x) => x.name === pj), env, Date.now()).cur
    if (f) fail(423, `environment ${env} of ${pj} is frozen until ${new Date(f.until).toISOString().slice(0, 16).replace('T', ' ')} UTC${f.reason ? ` (${f.reason})` : ''}: deploys wait for the window to end; an admin of the project can override it`, { frozen: f })
  }
  if (p === '/api/projects') return projects.map((pr) => ({ ...structuredClone(pr), ...freezeView(pr),
    apps: Object.fromEntries(pr.environments.map((e) => [e, apps.filter((a) => a.project === pr.name && a.environment === e).length])),
    addons: Object.fromEntries(pr.environments.map((e) => [e, dbs.filter((d) => d.project === pr.name && d.environment === e).length])) }))
  if (method === 'PUT' && (m = p.match(/^\/api\/apps\/([^/]+)$/))) return putApp(decodeURIComponent(m[1]), body)
  if (method === 'PATCH' && (m = p.match(/^\/api\/apps\/([^/]+)$/))) {
    const r = patchApp(decodeURIComponent(m[1]), body)
    if (r.changed) noteProgressMock(decodeURIComponent(m[1]), false)
    return r.res
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/template$/))) return appTemplateMock(decodeURIComponent(m[1]), body)
  if (method === 'POST' && (m = p.match(/^\/api\/apps\/([^/]+)\/clone$/))) return cloneAppMock(decodeURIComponent(m[1]), body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/env\/history$/))) return structuredClone(envHistory(decodeURIComponent(m[1])))
  if (method === 'POST' && (m = p.match(/^\/api\/apps\/([^/]+)\/env\/rotate$/))) {
    // Secret rotation (#792): names only; the new values stay "server side".
    const id = decodeURIComponent(m[1]), svc = body?.service ?? ''
    const have = svc ? (svcEnvKeys[id]?.[svc] ?? []) : (envKeys[id] ?? appDetail(id).env_keys ?? [])
    const keys = body?.keys ?? []
    if (!keys.length) fail(422, 'env_rotate: keys: at least one')
    const missing = keys.filter((k) => !have.includes(k))
    if (missing.length) fail(422, missing.map((k) => `env_rotate: ${k}: not set here`).join('\n'))
    const flat = keys.map((k) => (svc ? `${svc}:${k}` : k)), all = [...(envKeys[id] ?? appDetail(id).env_keys ?? []), ...svcEnvFlat(id)]
    noteEnv(id, all, all, flat)
    envHistory(id)[0].rotated = flat
    noteProgressMock(id, false)
    return patchApp(id, {}).res
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/env\/ages$/))) {
    const id = decodeURIComponent(m[1]), pol = projects.find((x) => x.name === id.split('--')[0])?.secrets
    const pr = projects.find((x) => x.name === id.split('--')[0])
    return { ...(pol?.max_age_days ? { max_age_days: pol.max_age_days } : {}), patterns: secretPats(pol), keys: withRotation(mockKeyAges(pol, [...(envKeys[id] ?? appDetail(id).env_keys ?? []), ...svcEnvFlat(id)], envHistory(id)), pr ? mockRotationPlan(pr, id) : []) }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/security\/secret-leaks$/)) && method === 'DELETE') { delete secretLeaks[decodeURIComponent(m[1])]; return null }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/security$/))) return mockSecurity(appDetail(decodeURIComponent(m[1])).app)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/security$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const env = url.searchParams.get('environment')
    const rows = apps.filter((a) => a.project === pr.name && (!env || a.environment === env)).map((a) => {
      const r = mockSecurity(appDetail(a.id).app)
      const failing = [...new Set([...r.checks, ...r.services.flatMap((x) => x.checks)].filter((c) => c.status === 'fail').map((c) => c.title))]
      return { app: r.app, name: r.name, environment: r.environment, score: r.score, grade: r.grade, pass: r.pass, warn: r.warn, fail: r.fail, fixes: r.fixes, failing }
    }).sort((x, y) => x.score - y.score || x.environment.localeCompare(y.environment) || x.name.localeCompare(y.name))
    const avg = rows.length ? Math.round(rows.reduce((n, x) => n + x.score, 0) / rows.length) : null
    return { project: pr.name, ...(env ? { environment: env } : {}), apps: rows, ...(rows.length ? { score: avg, grade: secGrade(avg) } : {}) }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/idle$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const d = url.searchParams.get('days')
    if (d != null && !(Number.isInteger(Number(d)) && Number(d) >= 1 && Number(d) <= 90)) fail(400, 'days: 1-90')
    return mockIdle(pr, d ? Number(d) : 0)
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/access-review(?:\/(attest|settings))?$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    return mockAccessReview(pr.name, method, m[2], body, url.searchParams.get('format') === 'csv', raw)
  }
  if (accessRevokes.has(`${method} ${p}`)) { accessGone.add(accessRevokes.get(`${method} ${p}`)); return null }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/env-matrix(\/copy)?$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    return m[2] ? mockEnvMatrixCopy(pr, body ?? {}) : mockEnvMatrix(pr, url.searchParams.get('app') ?? '')
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/secret-rotations$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const items = mockRotationPlan(pr)
    const counts = { due: 0, scheduled: items.filter((x) => !x.skip).length, skipped: items.filter((x) => x.skip).length, pending_approval: 0, held: 0, failed: 0 }
    return { project: pr.name, rules: structuredClone(pr.secrets?.auto_rotate ?? []), checked: hoursBack(0.05), counts, items }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/stale-secrets$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    return mockStaleSecrets(pr, url.searchParams.get('all') === 'true')
  }
  // ---- rollouts ----
  if (p === '/api/rollouts' && method === 'GET') return structuredClone(rollouts.map(pub))
  if (p === '/api/rollouts' && method === 'POST') return startRollout(body)
  if ((m = p.match(/^\/api\/rollouts\/([^/]+)(?:\/(pause|resume|abort))?$/))) {
    const r = rollouts.find((x) => x.id === m[1]) ?? fail(404, 'no such rollout')
    if (m[2]) {
      const ok = { pause: ['running'], resume: ['paused'], abort: ['running', 'paused'] }[m[2]]
      if (!ok.includes(r.status)) fail(409, `rollout is ${r.status}`)
      r.status = { pause: 'paused', resume: 'running', abort: 'aborted' }[m[2]]
      r.message = { pause: `paused by ${me.name}`, resume: '', abort: `aborted by ${me.name}` }[m[2]]
      r.updated = new Date().toISOString()
    }
    return structuredClone(pub(r))
  }
  // ---- projects ----
  if (p === '/api/signatures/trust-root') return { source: 'tuf', fetched: new Date(Date.now() - 3 * 3600e3).toISOString(), root_version: 16, certificate_authorities: ['sigstore, sigstore.dev (2022-04-13 to now)'], logs: ['https://rekor.sigstore.dev (2021-01-12 to now)'] }
  if (method === 'POST' && (m = p.match(/^\/api\/projects\/([^/]+)\/signatures\/verify$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const keyless = /ghcr\.io/.test(body.image) && pr.signatures?.identities?.length
    if (keyless) {
      const id = pr.signatures.identities[0]
      return { image: body.image, verified: true, digest: 'sha256:be924970ba7438c22e18067dec5637946d6566eac711f5bedd1584e7137008fb', key: '', issuer: id.issuer,
        identity: id.issuer.includes('github') ? 'https://github.com/acme/web/.github/workflows/release.yml@refs/tags/v1.4.0' : 'release@acme.iam.gserviceaccount.com' }
    }
    const signed = /acme|ghcr\.io/.test(body.image) && (pr.signatures?.keys?.length || pr.signatures?.public_key)
    return signed ? { image: body.image, verified: true, digest: 'sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028', key: pr.signatures.keys?.[0]?.name ?? 'flotila' }
      : { image: body.image, verified: false, error: `${body.image} (sha256:8f6bb947dbc5) is not signed` }
  }
  if (method === 'PUT' && (m = p.match(/^\/api\/projects\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    if (!/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(name)) fail(422, `project "${name}": lowercase letters, digits and dashes`)
    let pr = projects.find((x) => x.name === name)
    const envs = body.environments?.length ? body.environments : ['production']
    for (const e of pr?.environments ?? []) if (!envs.includes(e) && contentsOf(name, e).length) fail(409, `environment ${e} is not empty: ${contentsOf(name, e).join(', ')}`)
    if (body.previews && !envs.includes(body.previews.from)) fail(422, `previews.from: no environment "${body.previews.from}"`)
    if (!pr) { pr = { name }; projects.push(pr) }
    if (body.quota && Object.values(body.quota).some((v) => v < 0)) fail(422, 'quota: limits are 0 (none) or more')
    const quota = body.quota === undefined ? pr?.quota : Object.values(body.quota ?? {}).some(Boolean) ? body.quota : undefined
    if (!pr) { pr = { name }; projects.push(pr) }
    const prot = (body.protected === undefined ? pr.protected ?? [] : body.protected).filter((x) => envs.includes(x.environment))
    const freezes = body.freezes === undefined ? pr.freezes : body.freezes?.length ? body.freezes : undefined
    for (const [i, f] of (freezes ?? []).entries()) {
      if (f.cron && f.cron.trim().split(/\s+/).length !== 5) fail(422, `freezes[${i}]: cron: five fields, e.g. "0 16 * * 5" (got "${f.cron}")`)
      if (!f.cron && !(Date.parse(f.until) > Date.parse(f.from))) fail(422, `freezes[${i}]: cron and duration, or from and until (until after from)`)
    }
    let access = body.access === undefined ? pr.access : body.access?.max_hours ? body.access : undefined
    const terminal = body.terminal === undefined ? pr.terminal : body.terminal && Object.values(body.terminal).some(Boolean) ? structuredClone(body.terminal) : undefined
    const backups = body.backups === undefined ? pr.backups : body.backups?.max_pinned ? { max_pinned: body.backups.max_pinned } : undefined
    if (backups && !(backups.max_pinned >= 0 && backups.max_pinned <= 100)) fail(422, 'backups: max_pinned must be 0-100 (0: 10)')
    if (access && !(access.max_hours >= 1 && access.max_hours <= 168)) fail(422, 'access.max_hours: 1-168')
    let signatures = body.signatures === undefined ? pr.signatures : body.signatures
    if (signatures && !signatures.require && !signatures.sign_builds && !signatures.keys?.length && !signatures.identities?.length && !signatures.environments?.length) signatures = undefined
    if (signatures) {
      if (signatures.require && !signatures.keys?.length && !signatures.identities?.length && !signatures.sign_builds && !pr.signatures?.public_key) fail(422, 'signatures: require needs a trusted key or identity, or sign_builds')
      for (const x of signatures.identities ?? []) if (!/^https:\/\//.test(x.issuer)) fail(422, `signatures: identity issuer "${x.issuer}": an https URL`)
      signatures = { ...signatures, public_key: pr.signatures?.public_key ?? (signatures.sign_builds ? mockPublicKey : undefined) }
    }
    const policies = body.policies === undefined ? pr.policies : body.policies?.length ? body.policies : undefined
    mockCheckPolicies(policies, envs)
    let budget = body.budget === undefined ? pr.budget : body.budget
    if (budget && !(budget.monthly > 0) && !Object.values(budget.environments ?? {}).some((v) => v > 0)) budget = undefined
    if (budget) budget = { ...budget, basis: budget.basis || 'reserved', thresholds: [...new Set(budget.thresholds?.length ? budget.thresholds : [80, 100])].sort((x, y) => x - y) }
    Object.assign(pr, { description: body.description ?? '', environments: envs, previews: body.previews ? { max: 5, ...body.previews, ...(body.previews.branches?.length ? { max_branches: body.previews.max_branches || 5 } : {}) } : undefined, quota, protected: prot.length ? prot : undefined, freezes, signatures, policies })
    const secrets = body.secrets === undefined ? pr.secrets : body.secrets?.max_age_days || body.secrets?.patterns?.length || body.secrets?.auto_rotate?.length ? structuredClone(body.secrets) : undefined
    if (secrets && !(secrets.max_age_days >= 1 && secrets.max_age_days <= 3650) && !(secrets.auto_rotate?.length && !secrets.max_age_days)) fail(422, 'secrets.max_age_days: 1-3650')
    if (secrets?.auto_rotate?.some((r) => !(r.every_days >= 1 && r.every_days <= 365))) fail(422, 'secrets.auto_rotate[0].every_days: 1-365')
    pr.secrets = secrets
    const pipeline = body.pipeline === undefined ? pr.pipeline : body.pipeline?.stages?.length ? structuredClone(body.pipeline) : undefined
    if (pipeline) {
      if (pipeline.stages.length < 2) fail(422, 'pipeline.stages: 2-6 environments, in the order an image moves')
      pipeline.stages.forEach((st, i) => {
        if (!envs.includes(st.environment)) fail(422, `pipeline.stages[${i}]: no environment "${st.environment}" in the project`)
        if (i < pipeline.stages.length - 1 && !/^(\d+d|(\d+h)?(\d+m)?(\d+s)?)$/.test(st.soak ?? '')) fail(422, `pipeline.stages[${i}].soak: a duration like 36h or 7d`)
      })
    }
    pr.pipeline = pipeline
    if (body.idle_days !== undefined) {
      if (!(Number.isInteger(body.idle_days) && body.idle_days >= 0 && body.idle_days <= 90)) fail(422, 'idle_days must be 0-90 (0: no app_idle events or digest section)')
      pr.idle_days = body.idle_days === 14 ? undefined : body.idle_days
    }
    if (body.builds !== undefined) pr.builds = body.builds?.pool ? { pool: body.builds.pool } : undefined
    if (body.costs !== undefined) {
      const ca = body.costs?.anomalies
      if (ca?.min_daily != null && !(ca.min_daily >= 0 && ca.min_daily <= 1e6)) fail(422, 'costs.anomalies.min_daily must be between 0 and 1000000')
      pr.costs = ca && (ca.enabled != null || ca.min_daily != null) ? structuredClone(body.costs) : undefined
    }
    const digest = body.digest === undefined ? pr.digest : body.digest?.frequency ? structuredClone(body.digest) : undefined
    if (digest && !digest.channels?.length) fail(422, 'digest.channels: 1 to 10 channel names')
    Object.assign(pr, { description: body.description ?? '', environments: envs, previews: body.previews ? { max: 5, ...body.previews, ...(body.previews.branches?.length ? { max_branches: body.previews.max_branches || 5 } : {}) } : undefined, quota, protected: prot.length ? prot : undefined, freezes, signatures, access, budget, terminal, digest, backups })
    return { ...structuredClone(pr), ...freezeView(pr) }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/slo$/))) return { services: sloViews([decodeURIComponent(m[1])], true) }
  if (p === '/api/slos') return { services: sloViews(apps.map((a) => a.id), false).filter((v) => !url.searchParams.get('project') || v.project === url.searchParams.get('project')) }
  if ((m = p.match(/^\/api\/(apps|projects)\/([^/]+)\/rightsizing$/))) {
    const range = url.searchParams.get('range') || '7d'
    if (!['7d', '14d'].includes(range)) fail(422, 'range: 7d or 14d')
    const name = decodeURIComponent(m[2])
    if (m[1] === 'apps') {
      const services = rightsize(appDetail(name).app, range)
      return { range, services, savings: sizeSavings(services) }
    }
    const pr = projects.find((x) => x.name === name) ?? fail(404, 'no such project')
    const rank = { under: 0, over: 1, ok: 2, unknown: 3 }
    const services = apps.filter((x) => x.project === name).flatMap((a) => rightsize(appDetail(a.id).app, range))
      .sort((a, b) => rank[a.verdict] - rank[b.verdict] || `${a.app}/${a.service}`.localeCompare(`${b.app}/${b.service}`))
    return { range, services, savings: sizeSavings(services), quota: pr.quota }
  }
  if (p === '/api/size-presets') {
    if (method === 'PUT') {
      const ps = body.presets ?? []
      if (!ps.length) fail(422, 'presets: at least one')
      for (const x of ps) {
        if (!/^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$/.test(x.name ?? '')) fail(422, `preset ${JSON.stringify(x.name)}: a name of lowercase letters, digits and dashes, at most 16`)
        if (!(x.cpu >= 10) || !(x.memory_mb >= 16)) fail(422, `preset ${x.name}: cpu 10-256000 MHz, memory_mb 16-1048576`)
      }
      sizeRec = { presets: [...ps].sort((a, b) => a.memory_mb - b.memory_mb || a.cpu - b.cpu), projects: body.projects ?? {}, updated_by: 'admin' }
      return { record: sizeRec, presets: sizeRec.presets }
    }
    if (method === 'DELETE') { sizeRec = null; return null }
    const project = url.searchParams.get('project') ?? ''
    let ps = (sizeRec?.presets ?? defaultSizes).map((x) => ({ ...x }))
    const own = sizeRec?.projects?.[project]
    if (own?.presets?.length) ps = [...ps.filter((x) => !own.presets.some((o) => o.name === x.name)), ...own.presets]
    if (own?.allow?.length) ps = ps.filter((x) => own.allow.includes(x.name))
    ps.sort((a, b) => a.memory_mb - b.memory_mb || a.cpu - b.cpu)
    const pr = project && projects.find((x) => x.name === project)
    let used = null
    if (pr?.quota && (pr.quota.cpu || pr.quota.memory_mb)) {
      used = { cpu: 0, memory_mb: 0 }
      for (const a of apps.filter((x) => x.project === project)) for (const sv of appDetail(a.id).app.services ?? []) { used.cpu += (sv.cpu || 200) * (sv.count ?? 1); used.memory_mb += (sv.memory_mb || 256) * (sv.count ?? 1) }
      for (const d of dbs.filter((x) => x.project === project)) { used.cpu += d.cpu || 500; used.memory_mb += d.memory_mb || 512 }
    }
    const fits = (x) => {
      if (!used) return undefined
      const n = [pr.quota.cpu ? Math.floor(Math.max(0, pr.quota.cpu - used.cpu) / x.cpu) : Infinity, pr.quota.memory_mb ? Math.floor(Math.max(0, pr.quota.memory_mb - used.memory_mb) / x.memory_mb) : Infinity]
      return Math.min(...n)
    }
    const r2 = (x) => Math.round(x * 100) / 100
    const out = ps.map((x) => ({ ...x, ...(pricing ? { monthly: r2(r2((x.cpu / 1000) * pricing.cpu_ghz_month) + r2((x.memory_mb / 1024) * pricing.memory_gb_month)) } : {}), ...(used ? { fits: fits(x) } : {}) }))
    return { presets: out, defaults: !sizeRec, memory_oversubscription: true, ...(pricing ? { currency: pricing.currency } : {}), ...(used ? { quota: pr.quota, used } : {}),
      record: sizeRec ?? { presets: defaultSizes } }
  }
  if (p === '/api/pricing') {
    if (method === 'PUT') {
      const n = body.node
      if (!/^[A-Za-z]{3}$/.test(body.currency ?? '')) fail(422, 'currency: a three-letter code such as EUR or USD')
      const cpu = n ? +(n.monthly / 2 / n.cpu_ghz).toFixed(4) : body.cpu_ghz_month || 0, memory = n ? +(n.monthly / 2 / n.memory_gb).toFixed(4) : body.memory_gb_month || 0
      if (!cpu && !memory && !body.volume_gb_month) fail(422, 'set at least one price (or a node)')
      pricing = { currency: body.currency.toUpperCase(), cpu_ghz_month: cpu, memory_gb_month: memory, volume_gb_month: body.volume_gb_month || 0, volume_size_gb: body.volume_size_gb || 10, ...(body.gpu_hour ? { gpu_hour: body.gpu_hour } : {}), ...(n ? { node: n } : {}), updated_by: 'admin' }
    } else if (method === 'DELETE') { pricing = null; return null }
    return { pricing }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/dora$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const days = [7, 30, 90].includes(+url.searchParams.get('days')) ? +url.searchParams.get('days') : 30
    const ratings = (x) => ({ deploy_frequency: x.deploys_per_day >= 1 ? 'elite' : x.deploys_per_day >= 1 / 7 ? 'high' : 'medium', lead_time: x.lead_time_median_s < 86400 ? 'elite' : 'high', change_failure_rate: x.change_failure_rate <= 0.05 ? 'elite' : x.change_failure_rate <= 0.1 ? 'high' : 'medium', time_to_restore: 'elite' })
    const metrics = (scale, deploys) => {
      const failures = Math.round(deploys * 0.06), rollbacks = Math.round(deploys * 0.03)
      const x = { deploys, deploys_per_day: Math.round((deploys / days) * 100) / 100, failures, rollbacks, change_failure_rate: deploys ? Math.round(((failures + rollbacks) / (deploys + failures)) * 1000) / 1000 : 0, lead_time_median_s: Math.round(5400 * scale), lead_time_samples: Math.round(deploys * 0.7), time_to_restore_mean_s: Math.round(1500 * scale), restores: Math.max(1, Math.round(deploys / 20)) }
      return { ...x, ratings: ratings(x) }
    }
    const n = Math.round(days * 1.4)
    const envs = Object.fromEntries((pr.environments ?? []).filter((e) => !e.startsWith('pr-')).map((e, i) => [e, metrics(1 + i * 0.4, Math.round(n / (i + 1.5)))]))
    const to = Date.now(), from = to - days * 86400e3
    const weeks = Array.from({ length: Math.ceil(days / 7) }, (_, i) => ({ start: new Date(from + i * 7 * 86400e3).toISOString(), deploys: 6 + ((i * 7) % 5), failures: i % 3 === 1 ? 1 : 0, lead_time_median_s: 4000 + ((i * 1300) % 5000), time_to_restore_mean_s: i % 3 === 1 ? 1200 : 0 }))
    return { project: pr.name, days, from: new Date(from).toISOString(), to: new Date(to).toISOString(), total: metrics(1, n), previous: metrics(1.3, Math.round(n * 0.8)), environments: envs, weeks }
  }
  if (p === '/api/recordings/settings') {
    if (method === 'PUT') {
      if (!(body.retention_days >= 1 && body.retention_days <= 3650)) fail(422, 'retention_days: 1-3650')
      recordingDays = body.retention_days
    }
    return { retention_days: recordingDays, recording: true }
  }
  if (p === '/api/recordings') {
    const pr = url.searchParams.get('project')
    return { recordings: mockRecordings().filter((r) => !pr || r.project === pr), retention_days: recordingDays }
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/files(\/stat)?$/))) {
    const path = url.searchParams.get('path') || ''
    if (!path.startsWith('/')) fail(422, 'path: must be absolute')
    const alloc = (url.searchParams.get('alloc') || 'a1b2c3d4').slice(0, 8)
    if (m[3]) return /nope|missing/.test(path) ? { path, exists: false, size: 0, alloc } : { path, exists: true, type: /\.\w+$/.test(path) ? 'file' : 'dir', size: 20480, alloc }
    if (method === 'PUT') return { path, alloc, entries: 1, bytes: 1024 }
    const { tarFiles } = await import('./tar.js')
    const base = path.split('/').filter(Boolean).pop() || 'root'
    const blob = tarFiles([{ name: base.includes('.') ? base : `${base}/README.txt`, data: new TextEncoder().encode(`A demo file from ${decodeURIComponent(m[2])} (${path}).\n`) }])
    return raw ? new Response(blob) : blob
  }
  if ((m = p.match(/^\/api\/recordings\/([^/]+)$/))) {
    const r = mockRecordings().find((x) => x.id === decodeURIComponent(m[1]))
    if (!r?.id) fail(404, 'no such recording')
    const cast = mockCast(r)
    return raw ? new Response(cast) : cast
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/pipeline$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    return mockPipeline(pr)
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/(compare|promote)$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const q = m[2] === 'compare' ? { from: url.searchParams.get('from'), to: url.searchParams.get('to') } : body
    if (!q.from || !q.to || q.from === q.to) fail(422, 'from and to: two environments of the project')
    for (const e of [q.from, q.to]) if (!pr.environments.includes(e)) fail(422, `project ${pr.name} has no environment "${e}"`)
    const envKeys = (a) => (a.name === 'web' ? (a.environment === 'production' ? ['DATABASE_URL', 'SECRET_KEY', 'STRIPE_KEY'] : ['DATABASE_URL', 'SECRET_KEY', 'STRIPE_KEY', 'FEATURE_CHECKOUT_V2']) : ['SECRET_KEY'])
    const side = (a) => a && { id: a.id, image: a.image, ...(a.name === 'api' ? { commit: a.image ? '4f2c9e1a77d0' : '', ref: 'main' } : {}) }
    const appsIn = (e) => apps.filter((a) => a.project === pr.name && a.environment === e)
    const fa = appsIn(q.from), ta = appsIn(q.to)
    const names = [...new Set([...fa, ...ta].map((a) => a.name))].sort()
    if (m[2] === 'promote') {
      if (body.env && !['keys', 'values'].includes(body.env)) fail(422, 'env: "keys" or "values"')
      const want = body.apps?.length ? body.apps : fa.map((a) => a.name).sort()
      for (const n of want) if (!fa.some((a) => a.name === n)) fail(422, `no app "${n}" in ${q.from}`)
      const frozen = (pr.freezes ?? []).some((f) => f.from && (!f.environments || f.environments.includes(q.to)) && new Date(f.from) <= Date.now() && Date.now() < new Date(f.until))
      const held = (pr.protected ?? []).some((x) => x.environment === q.to) && me.role !== 'admin'
      const results = want.map((n) => {
        const s = fa.find((a) => a.name === n), d = ta.find((a) => a.name === n)
        if (!d) return { app: n, status: 'skipped', error: `no app ${n} in ${q.to} (copy the environment, or create it)` }
        const r = { app: n, id: d.id }
        if (body.image !== false && s.image && s.image !== d.image) r.image = { from: d.image, to: s.image }
        if (body.resources) r.services = d.services.filter((x) => s.services.some((y) => y.name === x.name)).map((x) => x.name).slice(0, 1)
        if (body.env) r.env_keys = envKeys(s).filter((k) => !envKeys(d).includes(k))
        if (!r.services?.length) delete r.services
        if (!r.env_keys?.length) delete r.env_keys
        if (!r.image && !r.services && !r.env_keys) return { ...r, status: 'unchanged' }
        if (body.dry_run) return { ...r, status: 'planned' }
        if (frozen) return { ...r, status: 'failed', error: `environment ${q.to} of ${pr.name} is frozen: deploys wait for the window to end; an admin of the project can override it` }
        if (held) return { ...r, status: 'pending approval', approval: 'apr-' + n }
        if (r.image) d.image = s.image
        return { ...r, status: 'promoted' }
      })
      return { project: pr.name, from: q.from, to: q.to, dry_run: !!body.dry_run, results }
    }
    const out = names.map((n) => {
      const f = fa.find((a) => a.name === n), t = ta.find((a) => a.name === n)
      if (!t) return { name: n, status: 'only_from', from: side(f) }
      if (!f) return { name: n, status: 'only_to', to: side(t) }
      const changes = []
      const image = f.image === t.image || (n === 'api' && f.image && t.image) ? 'same' : 'different'
      for (const sv of new Set([...f.services, ...t.services].map((x) => x.name))) {
        const a = f.services.find((x) => x.name === sv), b = t.services.find((x) => x.name === sv)
        if (!b) { changes.push({ path: `services[${sv}]`, kind: 'only_from' }); continue }
        if (!a) { changes.push({ path: `services[${sv}]`, kind: 'only_to' }); continue }
        if (a.count !== b.count) changes.push({ path: `services[${sv}].count`, kind: 'different', from: String(a.count), to: String(b.count) })
      }
      if (String(f.domains) !== String(t.domains)) changes.push({ path: 'services[' + f.services[0].name + '].domains', kind: 'different', from: JSON.stringify(f.domains), to: JSON.stringify(t.domains) })
      for (const k of envKeys(f)) if (!envKeys(t).includes(k)) changes.push({ path: `env.${k}`, kind: 'only_from' })
      for (const k of envKeys(t)) if (!envKeys(f).includes(k)) changes.push({ path: `env.${k}`, kind: 'only_to' })
      if (n === 'web') changes.push({ path: 'env.STRIPE_KEY', kind: 'different' })
      changes.sort((x, y) => x.path.localeCompare(y.path))
      return { name: n, status: image === 'same' && !changes.length ? 'same' : 'different', image, from: side(f), to: side(t), changes }
    })
    const dbsIn = (e) => dbs.filter((d) => d.project === pr.name && d.environment === e)
    const fd = dbsIn(q.from), td = dbsIn(q.to)
    const databases = [...new Set([...fd, ...td].map((d) => d.name))].sort().map((n) => {
      const f = fd.find((d) => d.name === n), t = td.find((d) => d.name === n)
      const ds = (d) => d && { id: d.id, kind: d.kind, version: d.version }
      if (!t) return { name: n, status: 'only_from', from: ds(f) }
      if (!f) return { name: n, status: 'only_to', to: ds(t) }
      const changes = []
      if (f.version !== t.version) changes.push({ path: 'version', kind: 'different', from: f.version, to: t.version })
      for (const k of ['replicas', 'pooler', 'insights']) if (!!f[k] !== !!t[k]) changes.push({ path: k, kind: f[k] ? 'only_from' : 'only_to', ...(f[k] ? { from: String(f[k]) } : { to: String(t[k]) }) })
      if (!!f.backup !== !!t.backup) changes.push({ path: 'backup.schedule', kind: f.backup ? 'only_from' : 'only_to', ...(f.backup ? { from: '0 3 * * *' } : { to: '0 3 * * *' }) })
      return { name: n, status: changes.length ? 'different' : 'same', from: ds(f), to: ds(t), changes }
    })
    const summary = { same: 0, different: 0, only_from: 0, only_to: 0 }
    for (const a of out) summary[a.status]++
    return { project: pr.name, from: q.from, to: q.to, apps: out, addons: databases, summary }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/map$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const env = url.searchParams.get('environment')
    if (env && !pr.environments.includes(env)) fail(404, `project ${pr.name} has no environment "${env}"`)
    const nodes = [], edges = []
    const as = apps.filter((a) => a.project === pr.name && (!env || a.environment === env))
    const ds = dbs.filter((d) => d.project === pr.name && (!env || d.environment === env))
    if (as.some((a) => a.domains?.length)) nodes.push({ id: 'edge', kind: 'edge', name: 'Edge' })
    for (const a of as) {
      const want = a.services.reduce((n, s) => n + s.count, 0), have = a.services.reduce((n, s) => n + s.running, 0)
      nodes.push({ id: a.id, kind: 'app', name: a.name, environment: a.environment, detail: a.image, status: !want ? 'sleeping' : !have ? 'stopped' : have < want ? 'partial' : 'running',
        services: a.services.map((s) => ({ name: s.name, count: s.count, running: s.running, domains: s.domains, tcp_port: s.tcp_port, udp_port: s.udp_port })) })
      if (a.domains?.length) edges.push({ from: 'edge', to: a.id, kind: 'route', labels: a.domains, service: a.services[0]?.name })
      for (const [db, envName, o] of links[a.id] ?? []) if (ds.some((d) => d.id === db)) edges.push({ from: a.id, to: db, kind: 'link', labels: [envName + (o?.role ? ` as ${o.role}` : '')] })
    }
    for (const d of ds) nodes.push({ id: d.id, kind: 'addon', name: d.name, environment: d.environment, detail: `${d.kind} ${d.version}`, status: d.running ? 'running' : 'stopped' })
    const has = (id) => nodes.some((n) => n.id === id)
    const ref = (from, to, label) => has(from) && has(to) && edges.push({ from, to, kind: 'reference', labels: [label] })
    const trace = (from, to, per_minute, error_pct) => {
      if (!has(from)) return
      if (to.startsWith('ext:') && !has(to)) nodes.push({ id: to, kind: 'external', name: to.slice(4) })
      if (has(to)) edges.push({ from, to, kind: 'trace', per_minute, error_pct })
    }
    const e = env || 'production'
    ref(`${pr.name}--${e}--web`, `${pr.name}--${e}--api`, 'API_URL = ${{api.URL}}')
    trace(`${pr.name}--${e}--web`, `${pr.name}--${e}--api`, 84.2, 0.4)
    trace(`${pr.name}--${e}--api`, `${pr.name}--${e}--main`, 212.5, 0)
    trace(`${pr.name}--${e}--api`, 'ext:api.stripe.com', 3.1, 6.5)
    trace(`${pr.name}--${e}--cron`, 'ext:smtp.postmarkapp.com', 0.4, 0)
    return { project: pr.name, environment: env, environments: pr.environments, nodes, edges, traces: 'on', range: url.searchParams.get('range') || '1h' }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/digest$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const day = url.searchParams.get('period') === 'day'
    const to = new Date(), from = new Date(to - (day ? 1 : 7) * 86400e3)
    const fmt = (d) => d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })
    const lines = [`Deploys: ${day ? 3 : 18}, 1 failed (change failure rate ${day ? '33.33' : '5.56'}%)`, `Builds: ${day ? 4 : 21}, 2 failed`,
      'Alerts: 3 fired, 3 resolved in 12 min on average (service_down shop/production/api ×2, error_rate shop/production/web ×1)',
      'Incidents: 1 opened, 1 resolved', 'Uptime: api 99.98%, home 100%', 'SLOs: shop/production/web availability 99.9%: 71% budget left',
      'Cost: 184.20 EUR a month (92.1% of the 200.00 budget)', 'Expires: environment qa-42 on ' + new Date(Date.now() + 2 * 86400e3).toUTCString().slice(0, 22), 'Approvals waiting: 3',
      'Partly approved: deploy build 20261219-101500-4f2a of shop/production/web in production, 1 of 2 (jana)']
    const st = pr.secrets ? mockStaleSecrets(pr).apps.flatMap((a) => a.keys.map((k) => `${a.id.replaceAll('--', '/')} ${k.key} (${k.estimated ? '>' : ''}${k.age_days} d)`)) : []
    if (st.length) lines.splice(lines.length - 2, 0, `Stale secrets: ${st.length} key(s) not rotated in time: ${st.slice(0, 5).join(', ')}${st.length > 5 ? `, and ${st.length - 5} more` : ''}`)
    const title = `${day ? 'Daily' : 'Weekly'} digest: ${pr.name} (${fmt(from)} – ${fmt(to)})`
    const esc = (x) => x.replace(/&/g, '&amp;').replace(/</g, '&lt;')
    const html = `<!DOCTYPE html><html><body style="font-family:sans-serif;color:#1f2328;padding:16px"><h2 style="font-size:18px">${esc(title)}</h2><table style="border-collapse:collapse;width:100%;font-size:14px">` +
      lines.map((l) => { const [k, ...v] = l.split(': '); return `<tr><td style="padding:6px 12px 6px 0;border-top:1px solid #d1d9e0;color:#59636e">${esc(k)}</td><td style="padding:6px 0;border-top:1px solid #d1d9e0">${esc(v.join(': '))}</td></tr>` }).join('') + '</table></body></html>'
    return { title, text: lines.join('\n'), html, digest: pr.digest ?? null, report: { project: pr.name, period: day ? 'day' : 'week' }, ...(pr.digest ? { last_sent: new Date(Date.now() - 2 * 86400e3).toISOString() } : {}) }
  }
  if (method === 'POST' && (m = p.match(/^\/api\/projects\/([^/]+)\/digest\/send$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    if (!pr.digest) fail(422, 'the project has no digest; set its frequency and channels first')
    return { sent: pr.digest.channels.length, errors: [] }
  }
  if (p === '/api/costs/reports') {
    const cur = new Date().toISOString().slice(0, 7)
    const q = url.searchParams.get('project')
    return { current: cur, projects: projects.filter((x) => !q || x.name === q).map((x) => ({ project: x.name, months: costMonths() })) }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/cost-reports(?:\/([^/]+))?$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    if (!pricing) fail(422, 'no prices: set the cluster\'s prices first (PUT /api/pricing)')
    const month = m[2] ? decodeURIComponent(m[2]) : new Date().toISOString().slice(0, 7)
    if (m[2] && !costMonths().includes(month)) fail(404, `no cost report of ${pr.name} for ${month}`)
    const r = costReportMock(pr, month, !m[2])
    if (url.searchParams.get('format') === 'csv') return raw ? new Response(costReportCSV(r)) : costReportCSV(r)
    return r
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/cost-anomalies$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const a = pr.costs?.anomalies ?? {}
    const enabled = a.enabled ?? true
    const cur = pricing?.currency ?? 'EUR'
    const shop = pr.name === 'shop' && !!pricing
    const series = shop ? [4.1, 4.2, 4.0, 4.1, 4.3, 4.2, 4.1, 4.0, 4.2, 4.1, 4.2, 4.3, 4.1, 4.2, 7.9] : []
    const anomalies = shop && enabled ? [
      { kind: 'project', daily: 7.9, baseline: 4.15, factor: 1.9, cause: 'instances', detail: `7.90 ${cur} a day, usually 4.15 ${cur}; mostly shop/production/api +3.60 ${cur} (instances)` },
      { id: 'shop--production--api', kind: 'app', environment: 'production', daily: 5.4, baseline: 1.8, factor: 3, cause: 'instances', detail: `instances 2 → 6: 5.40 ${cur} a day, usually 1.80 ${cur}` },
    ] : []
    return { enabled, min_daily: a.min_daily ?? 1, factor: 1.5, baseline_days: 14, min_days: 7, currency: cur,
      report: { at: new Date().toISOString(), days: shop ? 14 : 0, ready: shop, daily: shop ? 7.9 : 0, baseline: shop ? 4.15 : 0, series, anomalies } }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/costs$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const price = (cpu, mb, vols, gpus = 0) => {
      if (!pricing) return undefined
      const r2 = (x) => Math.round(x * 100) / 100
      const c = { cpu: r2((cpu / 1000) * pricing.cpu_ghz_month), memory: r2((mb / 1024) * pricing.memory_gb_month), volumes: r2(vols * pricing.volume_size_gb * pricing.volume_gb_month) }
      if (gpus) c.gpus = r2(gpus * 730 * (pricing.gpu_hour ?? 0))
      return { ...c, total: r2(c.cpu + c.memory + c.volumes + (c.gpus ?? 0)) }
    }
    const items = []
    for (const a of apps.filter((x) => x.project === pr.name)) {
      let n = 0, cpu = 0, mb = 0, vols = 0, rc = 0, rm = 0, gpus = 0
      for (const sv of a.services ?? []) {
        const k = sv.running ?? sv.count ?? 1
        n += k; cpu += k * (sv.cpu || 200); mb += k * (sv.memory_mb || 256); vols += sv.volumes?.length ?? 0
        gpus += k * (appDetail(a.id).app.services.find((x) => x.name === sv.name)?.gpu?.count ?? 0)
        rc += Math.round(k * (sv.cpu || 200) * 0.35); rm += Math.round(k * (sv.memory_mb || 256) * 0.6)
      }
      items.push({ id: a.id, kind: 'app', environment: a.environment, instances: n, reserved: { cpu, memory_mb: mb, apps: 1, addons: 0, volumes: vols, ...(gpus ? { gpus } : {}) }, cost: price(cpu, mb, vols, gpus), running: { cpu: rc, memory_mb: rm }, running_cost: price(rc, rm, vols, gpus) })
    }
    for (const d of dbs.filter((x) => x.project === pr.name)) {
      items.push({ id: d.id, kind: 'addon', environment: d.environment, instances: 1, reserved: { cpu: 500, memory_mb: 512, apps: 0, addons: 1, volumes: 1 }, cost: price(500, 512, 1), running: { cpu: 120, memory_mb: 300 }, running_cost: price(120, 300, 1) })
    }
    items.sort((a, b) => (b.cost?.total ?? 0) - (a.cost?.total ?? 0) || a.id.localeCompare(b.id))
    const sumUp = (list) => {
      const r = { cpu: 0, memory_mb: 0, apps: 0, addons: 0, volumes: 0, gpus: 0 }, run = { cpu: 0, memory_mb: 0 }
      for (const it of list) { for (const k in r) r[k] += it.reserved[k] ?? 0; run.cpu += it.running.cpu; run.memory_mb += it.running.memory_mb }
      if (!r.gpus) delete r.gpus
      return { reserved: r, cost: price(r.cpu, r.memory_mb, r.volumes, r.gpus), running: run, running_cost: price(run.cpu, run.memory_mb, r.volumes, r.gpus) }
    }
    const environments = Object.fromEntries([...new Set(items.map((i) => i.environment))].map((e) => [e, sumUp(items.filter((i) => i.environment === e))]))
    const sv = sizeSavings(apps.filter((x) => x.project === pr.name).flatMap((a) => rightsize(appDetail(a.id).app, '7d')))
    const total = sumUp(items)
    let budget
    if (pr.budget && pricing) {
      const b = pr.budget
      const line = (amount, cost) => {
        const f = b.basis === 'running' ? cost?.running_cost?.total : cost?.cost?.total ?? 0
        if (f == null) return { budget: amount, percent: 0 }
        const percent = Math.round((f / amount) * 1000) / 10
        return { budget: amount, forecast: f, percent, reached: [...b.thresholds].reverse().find((t) => percent >= t) }
      }
      budget = { currency: pricing.currency, basis: b.basis, thresholds: b.thresholds, project: b.monthly ? line(b.monthly, total) : undefined,
        environments: Object.keys(b.environments ?? {}).length ? Object.fromEntries(Object.entries(b.environments).map(([e, v]) => [e, line(v, environments[e])])) : undefined }
    }
    return { project: pr.name, pricing, items, environments, total, budget, savings: { range: '7d', cpu: sv.cpu, memory_mb: sv.memory_mb, cost: price(sv.cpu, sv.memory_mb, 0) } }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/dashboards(?:\/([^/]+))?(?:\/panels\/([^/]+))?$/))) return dashboardsMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), m[3] && decodeURIComponent(m[3]), url, body)
  if (p === '/api/usage') {
    // Live usage: each service and database, used now about a third of the CPU and half of the memory it reserves.
    const qp = url.searchParams.get('project'), qe = url.searchParams.get('environment')
    if (qp && !projects.some((x) => x.name === qp)) fail(404, 'no such project')
    const keep = (x) => (!qp || x.project === qp) && (!qe || x.environment === qe)
    const wob = (s, k) => [...s].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 97, k) / 97
    const rows = []
    for (const a of apps.filter(keep)) {
      for (const sv of a.services ?? []) {
        const desired = sv.count ?? 1, running = sv.running ?? desired, cpu = sv.cpu || 200, mem = sv.memory_mb || 256
        const k = a.id + sv.name
        rows.push({ kind: 'app', id: a.id, project: a.project, environment: a.environment, name: a.name, service: sv.name, status: a.status ?? 'running',
          running, desired, cpu: Math.round(running * cpu * (0.1 + 0.6 * wob(k, 1))), cpu_reserved: desired * cpu,
          memory_mb: Math.round(running * mem * (0.3 + 0.5 * wob(k, 7))), memory_reserved_mb: desired * mem,
          ...(sv.memory_max_mb ? { memory_max_mb: desired * sv.memory_max_mb } : {}), restarts: wob(k, 3) > 0.85 ? 4 : 0 })
      }
    }
    for (const d of dbs.filter(keep)) {
      const n = 1 + (d.replicas ?? 0)
      rows.push({ kind: 'addon', id: d.id, project: d.project, environment: d.environment, name: d.name, addon_kind: d.kind, status: d.status ?? 'running',
        running: n, desired: n, cpu: Math.round(n * 500 * (0.05 + 0.4 * wob(d.id, 5))), cpu_reserved: n * 500,
        memory_mb: Math.round(n * 512 * (0.4 + 0.5 * wob(d.id, 9))), memory_reserved_mb: n * 512, restarts: 0 })
    }
    return { at: new Date().toISOString(), rows }
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/usage$/))) {
    const pr = projects.find((x) => x.name === decodeURIComponent(m[1])) ?? fail(404, 'no such project')
    const zero = () => ({ cpu: 0, memory_mb: 0, apps: 0, addons: 0, volumes: 0 })
    const envs = Object.fromEntries(pr.environments.map((e) => [e, { reserved: zero(), running: { cpu: 0, memory_mb: 0 } }]))
    for (const a of apps.filter((x) => x.project === pr.name)) {
      const r = envs[a.environment]?.reserved
      if (!r) continue
      r.apps++
      for (const sv of a.services ?? []) {
        const n = Math.max(sv.count ?? 1, sv.autoscale?.max ?? 0)
        r.cpu += n * (sv.cpu || 200); r.memory_mb += n * (sv.memory_mb || 256)
        envs[a.environment].running.cpu += Math.round((sv.running ?? sv.count ?? 1) * (sv.cpu || 200) * 0.35)
        envs[a.environment].running.memory_mb += Math.round((sv.running ?? sv.count ?? 1) * (sv.memory_mb || 256) * 0.6)
      }
    }
    for (const d of dbs.filter((x) => x.project === pr.name)) {
      const r = envs[d.environment]?.reserved
      if (!r) continue
      r.addons++; r.volumes += 1 + (d.replicas ?? 0); r.cpu += 500; r.memory_mb += 512
      envs[d.environment].running.cpu += 120; envs[d.environment].running.memory_mb += 300
    }
    const sum = (k, f) => Object.values(envs).reduce((t, e) => t + e[f][k], 0)
    const vols = [...apps, ...dbs].filter((x) => x.project === pr.name).flatMap((x) => (volumesOfMock(x.id) ?? []).map(({ history, ...v }) => ({ ...v, env: x.environment })))
    for (const v of vols) {
      const r = envs[v.env]?.reserved
      if (!r) continue
      r.volume_bytes = (r.volume_bytes ?? 0) + v.bytes; r.volumes_sized = (r.volumes_sized ?? 0) + 1
    }
    const reserved = Object.fromEntries([...Object.keys(zero()), 'volume_bytes', 'volumes_sized'].map((k) => [k, Object.values(envs).reduce((t, e) => t + (e.reserved[k] ?? 0), 0)]))
    // shop's volume size quota starts at about 92% of what its volumes hold (the near-limit warning).
    if (pr.name === 'shop' && pr.quota && !('volume_gb' in pr.quota)) pr.quota.volume_gb = Math.ceil((reserved.volume_bytes ?? 0) / 2 ** 30 / 0.92) || 10
    return { project: pr.name, quota: pr.quota, reserved, environments: envs, running: { cpu: sum('cpu', 'running'), memory_mb: sum('memory_mb', 'running') },
      volumes: vols.map(({ env, ...v }) => v).sort((a, b) => b.bytes - a.bytes) }
  }
  // Impact preview of a delete (#828): ?dry_run=true deletes nothing.
  if (method === 'DELETE' && url.searchParams.get('dry_run') === 'true' && (m = p.match(/^\/api\/(?:(apps|addons)\/([^/]+)|projects\/([^/]+)(?:\/environments\/([^/]+))?)$/))) {
    return deleteImpactMock(m[1], decodeURIComponent(m[2] ?? m[3]), m[4] && decodeURIComponent(m[4]), url)
  }
  if (method === 'DELETE' && (m = p.match(/^\/api\/projects\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1])
    const pr = projects.find((x) => x.name === name) ?? fail(404, 'no such project')
    if (pr.environments.some((e) => contentsOf(name, e).length)) fail(409, 'project is not empty')
    projects.splice(projects.indexOf(pr), 1)
    return null
  }
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/environments(?:\/([^/]+))?$/))) {
    const name = decodeURIComponent(m[1])
    const pr = projects.find((x) => x.name === name) ?? fail(404, 'no such project')
    if (method === 'POST') {
      const { name: to, from, ttl } = body
      if (pr.environments.includes(to)) fail(409, `environment ${to} exists`)
      if (!pr.environments.includes(from)) fail(404, `project ${name} has no environment "${from}"`)
      pr.environments.push(to)
      const created = []
      for (const d of dbs.filter((x) => x.project === name && x.environment === from)) {
        const id = `${name}--${to}--${d.name}`
        dbs.push({ ...structuredClone(d), id, environment: to, backup: false, status: 'running' }); created.push({ kind: 'addon', id })
      }
      for (const a of apps.filter((x) => x.project === name && x.environment === from)) {
        const id = `${name}--${to}--${a.name}`
        const src = appDetail(a.id).app
        // Settings that need a domain go with the domains (copyServices).
        const needDomain = ['path', 'sleep_after', 'redirect_from', 'basic_auth', 'allow_ips', 'maintenance', 'error_pages', 'slo', 'sign_in', 'cors', 'rate_limit', 'waf', 'headers', 'limits', 'client_auth']
        const dropped = [], domains = []
        const services = src.services.map((v) => {
          const c = { ...v, domains: undefined }
          if (!v.domains?.length) return c
          if (appsDomainMock) { c.domains = [`${mockAppsLabel(name, to, a.name, v.name)}.${appsDomainMock.domain}`]; domains.push(...c.domains); return c }
          for (const k of needDomain) if (c[k] != null && !(Array.isArray(c[k]) && !c[k].length) && !(k === 'allow_ips' && (c.tcp_port || c.udp_port))) { dropped.push(`service ${v.name}: ${k}`); delete c[k] }
          if (c.autoscale?.requests_per_second) { dropped.push(`service ${v.name}: autoscale.requests_per_second`); c.autoscale = { ...c.autoscale, requests_per_second: undefined } }
          return c
        })
        putApp(id, { ...src, services, backup: undefined,
          addons: (src.addons ?? []).map((l) => ({ ...l, addon: `${name}--${to}--${l.name}` })) })
        created.push({ kind: 'app', id, ...(domains.length ? { domains } : {}), ...(dropped.length ? { dropped } : {}) })
      }
      const out = { environment: to, created }
      if (ttl) {
        pr.ephemeral ??= {}
        pr.ephemeral[to] = out.ephemeral = { from, created_by: 'peter', created: new Date().toISOString(), expires: new Date(Date.now() + mockTTL(ttl)).toISOString(), status: 'active' }
      }
      if (body.data === 'previews') out.data = Object.fromEntries((pr.previews?.data ?? []).filter((d) => d.mode !== 'empty').map((d) => [d.addon, 'waiting']))
      return out
    }
    if (method === 'PATCH') {
      const env = decodeURIComponent(m[2])
      pr.ephemeral ??= {}
      if (!body.ttl) { delete pr.ephemeral[env]; return { environment: env, ephemeral: null } }
      pr.ephemeral[env] = { ...(pr.ephemeral[env] ?? { created: new Date().toISOString(), created_by: 'peter', status: 'active' }), expires: new Date(Date.now() + mockTTL(body.ttl)).toISOString() }
      return { environment: env, ephemeral: pr.ephemeral[env] }
    }
    if (method === 'DELETE') {
      const env = decodeURIComponent(m[2])
      if (pr.environments.length < 2) fail(409, 'the last environment cannot be removed; delete the project')
      if (pr.previews?.from === env) fail(409, `previews are copied from ${env}; change that first`)
      const deleted = []
      for (const a of apps.filter((x) => x.project === name && x.environment === env)) { apps.splice(apps.indexOf(a), 1); delete defs[a.id]; delete links[a.id]; deleted.push({ kind: 'app', id: a.id }) }
      for (const d of dbs.filter((x) => x.project === name && x.environment === env)) { dbs.splice(dbs.indexOf(d), 1); deleted.push({ kind: 'addon', id: d.id }) }
      pr.environments = pr.environments.filter((e) => e !== env)
      if (pr.ephemeral) delete pr.ephemeral[env]
      return { environment: env, deleted }
    }
  }
  // ---- central logs ----
  if (p === '/api/logs/status') return freshMock ? { available: false, reason: 'central logs are not running (Components → Central logs)' } : { available: true }
  if (p.startsWith('/api/logs/searches')) { const r = logSearchesMock(method, p, url, body); if (r !== undefined) return r }
  if (p === '/api/logs') return searchLogsMock(url.searchParams)
  if (p === '/api/logs/tail') return tailLogsMock(url.searchParams, signal)
  // ---- continuous profiling ----
  if (p === '/api/profiles/status') {
    const on = !!compDefs.find((c) => c.key === 'profiles')?.state
    return on ? { available: true, env: true } : { available: false, env: false, reason: 'continuous profiling is not running (job flotila-profiles; install it on the Components page)' }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/profiles(\/types|\/diff)?$/))) return profilesMock(decodeURIComponent(m[1]), m[2] ?? '', url.searchParams)
  // ---- traces ----
  if (p === '/api/traces/status') return { available: true, collector: true, ...(me.role === 'admin' ? { control_plane: { enabled: true, sample_rate: 0.1, exported: 1843, dropped: 0 } } : {}) }
  if (p === '/api/traces') return searchTracesMock(url.searchParams)
  if (p.startsWith('/api/traces/')) {
    const id = decodeURIComponent(p.split('/')[3])
    if (!/^[0-9a-f]{32}$/.test(id)) fail(422, 'a trace ID is 32 hex digits')
    for (let n = Math.floor(Date.now() / 4000); n > Math.floor(Date.now() / 4000) - 2000; n--) {
      if (mockTraceId(n) === id) { const { app, ...t } = mockTrace(id, n * 4000); return t }
    }
    if (id.startsWith('f1') && me.role === 'admin') {
      for (let n = Math.floor(Date.now() / 6000); n > Math.floor(Date.now() / 6000) - 2000; n--) if (mockCpTraceId(n) === id) return mockCpTrace(id, n * 6000)
    }
    fail(404, 'no such trace (or none of its spans are yours)')
  }
  if (p.startsWith('/api/oncall/') || p.startsWith('/api/me/contacts') || p === '/api/me/notifications' || p === '/api/me/oncall/calendar' || p.startsWith('/api/me/slack')) {
    const r = mockOncall(method, p, url, body, raw)
    if (r !== undefined) return r
  }
  // ---- alerts ----
  if (p === '/api/alerts') return alertsView()
  if (p === '/api/alerts/history') return structuredClone(alertHist)
  if ((m = p.match(/^\/api\/alerts\/rules\/([^/]+)$/))) {
    const name = decodeURIComponent(m[1]), i = alertRules.findIndex((r) => r.name === name)
    if (method === 'DELETE') { if (i >= 0) alertRules.splice(i, 1); return null }
    const r = { name, ...body }
    if (i >= 0) alertRules[i] = r; else alertRules.push(r)
    return r
  }
  if (p === '/api/alerts/silences' && method === 'POST') {
    const m2 = { id: Math.random().toString(16).slice(2, 10), ...body, until: new Date(Date.now() + body.minutes * 60e3).toISOString(), by: 'admin', created: new Date().toISOString() }
    silences.push(m2); return m2
  }
  if ((m = p.match(/^\/api\/alerts\/silences\/([^/]+)$/))) { const i = silences.findIndex((x) => x.id === m[1]); if (i < 0) fail(404, 'no such silence'); silences.splice(i, 1); return null }
  // ---- notifications ----
  if (p === '/api/notifications') return { channels: structuredClone(channels), events: ['deploy_failed', 'build_failed', 'backup_failed', 'cron_failed', 'release_failed', 'drill_failed', 'rollout_failed', 'deploy_succeeded', 'build_succeeded', 'drill_succeeded', 'rollout_succeeded', 'update_available', 'vulnerabilities_found', 'node_down', 'service_down', 'crash_loop', 'memory_high', 'disk_high', 'error_rate', 'latency_high', 'check_down', 'cert_expiring'],
    template_fields: tmplFields, template_functions: ['and', 'or', 'not', 'len', 'index', 'eq', 'ne', 'lt', 'le', 'gt', 'ge', 'print', 'upper', 'lower', 'trim', 'trunc', 'replace', 'contains', 'hasPrefix', 'hasSuffix', 'default', 'date'] }
  if (method === 'POST' && (m = p.match(/^\/api\/notifications\/([^/]+)\/preview$/))) return mockTemplatePreview(decodeURIComponent(m[1]), body)
  if ((m = p.match(/^\/api\/notifications\/([^/]+)(\/test)?$/))) {
    const name = decodeURIComponent(m[1])
    let c = channels.find((x) => x.name === name)
    if (m[2]) { if (!c) fail(404, 'no such channel'); await wait(600); return null }
    if (method === 'DELETE') { if (c) channels.splice(channels.indexOf(c), 1); return null }
    if (!c) {
      if (['slack', 'discord', 'teams', 'mattermost', 'googlechat', 'webhook', 'gotify', 'matrix'].includes(body.kind) && !body.url) fail(422, 'url is required')
      if (['telegram', 'pagerduty', 'gotify', 'pushover', 'matrix', 'opsgenie'].includes(body.kind) && !body.token) fail(422, 'token is required')
      c = { name }; channels.push(c)
    }
    const target = body.kind === 'telegram' ? `chat ${body.chat}` : body.kind === 'email' ? `${body.to.join(', ')} via ${body.host}`
      : body.kind === 'ntfy' ? `${(body.url || 'https://ntfy.sh').replace(/^https?:\/\//, '')}/${body.topic}` : body.kind === 'pagerduty' ? 'PagerDuty Events API'
      : body.kind === 'gotify' ? body.url.replace(/^https?:\/\//, '').replace(/\/$/, '') : body.kind === 'pushover' ? `Pushover user ${body.user.slice(0, 6)}…`
      : body.kind === 'matrix' ? `${body.chat} on ${body.url.replace(/^https?:\/\//, '').replace(/\/$/, '')}` : body.kind === 'opsgenie' ? `Opsgenie Alert API (${(body.region || 'us').toUpperCase()})`
      : body.url ? new URL(body.url).host : c.target
    const { password, token, url, signing_secret: secret, bot_token: botToken, remove_interactivity: noButtons, ...plain } = body
    if (body.kind === 'slack') {
      const on = noButtons ? false : !!secret || !!c.interactive
      Object.assign(plain, { interactive: on, interaction_path: on ? `/hooks/slack/${name}` : undefined, has_bot_token: noButtons ? false : !!botToken || !!c.has_bot_token, email_match: !noButtons && !!body.email_match })
    }
    Object.assign(c, plain, { projects: body.projects ?? [], target, ...(body.kind === 'ntfy' ? { url: url || 'https://ntfy.sh', has_token: !!token || c.has_token } : {}),
      ...(body.kind === 'gotify' ? { url: url.replace(/\/$/, ''), has_token: true } : {}),
      ...(body.kind === 'matrix' ? { url: url.replace(/\/$/, ''), has_token: true } : {}),
      ...(body.kind === 'opsgenie' ? { region: body.region || 'us', has_token: true } : {}),
      ...(body.kind === 'pushover' ? { retry: body.retry || 60, expire: body.expire || 3600, has_token: true } : {}) })
    return structuredClone(c)
  }
  if (method === 'PUT' && (m = p.match(/^\/api\/addons\/([^/]+)$/))) return putDB(decodeURIComponent(m[1]), body)
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/trash(?:\/([^/]+)(\/restore)?)?$/))) return trashMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), !!m[3], url)
  if (method === 'DELETE' && (m = p.match(/^\/api\/(apps|addons)\/([^/]+)$/))) {
    const list = m[1] === 'apps' ? apps : dbs, id = decodeURIComponent(m[2])
    const pj = projects.find((x) => x.name === id.split('--')[0])
    const i = list.findIndex((x) => x.id === id)
    if (pj && i >= 0 && (pj.trash_days ?? 7) > 0 && url.searchParams.get('purge') !== 'true') { // to the trash
      const [x] = list.splice(i, 1)
      const days = pj.trash_days ?? 7
      ;(trashStore[pj.name] ??= []).unshift({ id, kind: m[1] === 'apps' ? 'app' : 'addon', project: pj.name, environment: x.environment, name: x.name,
        deleted_by: me.name, deleted: new Date().toISOString(), expires: new Date(Date.now() + days * 864e5).toISOString(), status: 'trashed',
        purge_data: url.searchParams.get('purge_data') === 'true', ...(m[1] === 'apps' ? { image: x.image, domains: x.domains } : { addon_kind: x.kind, version: x.version }), _rec: x })
      return null
    }
    list.splice(list.findIndex((x) => x.id === id), 1)
    delete defs[id]; delete links[id]
    // Deleting a git app detaches its followers (source.from_app): image apps now.
    const warnings = m[1] === 'apps' ? apps.filter((a) => a.from_app === id).map((a) => {
      if (defs[a.id]) delete defs[a.id].source
      else defs[a.id] = { ...appDetail(a.id).app, source: undefined }
      delete a.from_app
      return `app ${a.id} deployed this app's builds; it now deploys the image ${a.image} and gets no new builds`
    }) : []
    return warnings.length ? { app: id, warnings } : null
  }
  if (p === '/api/search') return mockSearch(url.searchParams.get('q') ?? '', +(url.searchParams.get('limit') || 20))
  const onNode = (a, v) => {
    if (a.id !== 'analytics--production--plausible' && v.name !== 'ghost') return {}
    const m = volumeMoveOf(a.id)
    return { ...(volumesOn[a.id] === 'shared' || a.id.startsWith('analytics') && !v.port ? {} : { node_volumes: 1 }), ...(m?.status === 'copying' && m.service === v.name ? { moving: true } : {}) }
  }
  if (p === '/api/apps') return apps.map((a) => ({ ...structuredClone(a), services: a.services.map((v) => ({ ...structuredClone(v), ...onNode(a, v) })), ...(links[a.id]?.length ? { addons: links[a.id].map(([db, env]) => ({ addon: db, env })) } : {}),
    // Last deploy: a few hours to some days ago, the same for each app.
    ...(a.status === 'awaiting build' ? {} : { deployed_at: new Date(Date.now() - (([...a.id].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 997, 7) * 613) % (9 * 86400)) * 1000 - 1800e3).toISOString() }) }))
  if (p === '/api/addons') return dbs.map(({ _def, ...d }) => structuredClone(d))
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/status$/))) return allocs(decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/metrics$/))) return metrics(decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/markers$/))) return markersMock(m[1], decodeURIComponent(m[2]), url.searchParams)
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/metrics\/history$/))) return history(m[1], decodeURIComponent(m[2]), url.searchParams.get('range'))
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/metrics\/history$/))) return history(m[1], decodeURIComponent(m[2]), url.searchParams.get('range'))
  if (p === '/api/cluster/metrics') return history('cluster', '', url.searchParams.get('range'))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/metrics\/custom(\/[a-z]+)?$/))) return customMetrics(method, decodeURIComponent(m[1]), m[2] ?? '', url, body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/canary(?:\/(promote|abort|weight))?$/))) return canaryMock(method, decodeURIComponent(m[1]), m[2], body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/verification$/))) return verificationMock(decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/scaling$/))) {
    const a = apps.find((x) => x.id === decodeURIComponent(m[1]))
    const now = Date.now() * 1e6, min = 60e9 * 1e3 / 1e3
    // A metric target's current value (autoscale.metric): a queue's depth
    // divided by the instances, or an app metric as read.
    const metricNow = (v) => {
      const mt = v.autoscale.metric
      if (!mt) return undefined
      const per = !!mt.queue || ['rate', 'sum'].includes(mt.query?.func)
      const describe = mt.queue ? `queue ${mt.queue.name} in ${mt.queue.addon}` : `${mt.query.func} of ${mt.query.metric}`
      const query = mt.queue ? `(max(flotila_autoscale_queue_depth{flotila_app="${a.id}",flotila_service="${v.name}"})) / clamp_min(count(nomad_client_allocs_memory_usage{namespace="default",job="${a.id}",task_group="${v.name}",task="app"}), 1)` : `${mt.query.func} (${mt.query.func}_over_time(${mt.query.metric}{flotila_app="${a.id}"}[120s]))`
      if (a.paused) return { kind: mt.queue ? 'queue' : 'query', describe, target: mt.target, per_instance: per || undefined, query, error: 'no data yet: the metric has no series for this app in the window' }
      const total = 380 + Math.round(Math.random() * 40), value = per ? total / Math.max(v.running || 1, 1) : 12.5
      return { kind: mt.queue ? 'queue' : 'query', describe, target: mt.target, value, ...(per ? { total, per_instance: true } : {}), query }
    }
    return (a?.services ?? []).filter((v) => v.autoscale).map((v) => ({ service: v.name, desired: v.count, running: v.running, metric: metricNow(v), events: v.autoscale.metric?.queue ? [
      { time: now - 4 * min, message: 'scaling target from 1 to 2 (metric above 100 per instance)', previous_count: 1, count: 2 },
    ] : [
      { time: now - 7 * min, message: 'scaling target from 2 to 3 (requests above 50/s per instance)', previous_count: 2, count: 3 },
      { time: now - 95 * min, message: 'scaling target from 4 to 2', previous_count: 4, count: 2 },
    ] }))
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/logs$/))) return new Response(logStream(signal, url.searchParams.get('follow') === 'true'))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/builds\/([^/]+)\/provenance$/))) return provenanceMock(decodeURIComponent(m[1]), decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/builds\/([^/]+)\/explain$/))) {
    const b = buildsFor(decodeURIComponent(m[1])).find((x) => x.id === decodeURIComponent(m[2]))
    if (!b) fail(404, 'build not found')
    if (b.status !== 'failed') return { build: b.id, status: b.status }
    return { build: b.id, status: 'failed', kind: 'dependencies', summary: 'installing the app\'s dependencies failed',
      hint: 'run the same install locally from a clean checkout: a lock file out of date, a package or version that does not exist, or a private package without its token (a build secret)',
      docs: 'https://flotila.dev/guide/builds#when-a-build-fails',
      lines: ['#10 3.112 npm error code ETARGET', '#10 3.113 npm error notarget No matching version found for @acme/ui@^4.2.0.', '#10 ERROR: process "/bin/sh -c npm ci" did not complete successfully: exit code: 1'] }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/builds\/([^/]+)\/logs$/)))
    return new Response(['#1 [internal] load build definition from Dockerfile', '#2 [internal] load metadata for docker.io/library/node:24-alpine',
      '#5 [build 3/6] RUN npm ci', '#5 CACHED', '#8 [build 6/6] RUN npm run build', '✓ built in 9.81s',
      '#10 exporting to image', '#10 pushing layers done', 'build succeeded'].join('\n') + '\n')
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/builds\/([^/]+)\/deploy$/))) {
    const id = decodeURIComponent(m[1])
    for (const b of buildsFor(id)) b.deployed = b.id === m[2]
    return null
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/release$/))) {
    const a = apps.find((x) => x.id === decodeURIComponent(m[1]))
    if (method === 'POST') fail(409, 'the current image is released; deploy a new one')
    const t = Date.now() - 36e5
    return { command: ['bin/rails', 'db:migrate'], image: a.image, released: a.image, status: 'succeeded', pending: false, attempt: 1,
      alloc: '7c1e9a42-0000-4000-8000-000000000000', started: new Date(t).toISOString(), finished: new Date(t + 41e3).toISOString() }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/runs(?:\/([^/]+))?$/))) return runsMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/cron$/))) return structuredClone(cronMock('GET', decodeURIComponent(m[1])))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/cron\/([^/]+)\/runs$/))) return structuredClone(cronHistoryMock(decodeURIComponent(m[1]), decodeURIComponent(m[2]), url))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/restart$/)) && method === 'POST') {
    const a = apps.find((x) => x.id === decodeURIComponent(m[1])) ?? fail(404, 'no such app')
    if (a.paused) fail(409, 'the app is paused')
    const n = a.services.reduce((k, v) => k + (v.running ?? 0), 0)
    if (!n) fail(409, 'the app has no running instance')
    return { app: a.id, restarted: n }
  }
  if (p === '/api/apps/bulk' && method === 'POST') return bulkMock(body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/(pause|resume)$/)) && method === 'POST') {
    const a = apps.find((x) => x.id === decodeURIComponent(m[1]))
    if (!a) fail(404, 'no such app')
    if (m[2] === 'pause') {
      if (a.paused) fail(409, 'the app is paused')
      const at = new Date().toISOString()
      Object.assign(a, { paused: at, paused_by: 'you', paused_counts: Object.fromEntries(a.services.map((v) => [v.name, v.count])),
        paused_cron: body?.suspend_cron && a.id === 'shop--production--web' ? ['cleanup', 'invoices'] : undefined })
      for (const v of a.services) Object.assign(v, { count: 0, running: 0 })
      return { app: a.id, paused: { at, by: 'you', cron: a.paused_cron }, paused_counts: a.paused_counts }
    }
    if (!a.paused) fail(409, 'the app is not paused')
    const counts = a.paused_counts ?? {}
    for (const v of a.services) v.count = counts[v.name] ?? 1
    Object.assign(a, { paused: undefined, paused_by: undefined, paused_counts: undefined, paused_cron: undefined, paused_origin: undefined })
    setTimeout(() => { for (const v of a.services) v.running = v.count }, 3000)
    return { app: a.id, resumed: { at: new Date().toISOString(), by: 'you' }, counts }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/(sleep|wake)$/)) && method === 'POST') {
    const a = apps.find((x) => x.id === decodeURIComponent(m[1]))
    const v = a?.services.find((x) => x.name === (body?.service || (m[2] === 'sleep' ? 'web' : x.name)) && (m[2] === 'wake' ? x.sleeping : true))
    if (!v) fail(m[2] === 'wake' ? 409 : 404, m[2] === 'wake' ? 'nothing is asleep' : 'no such service')
    if (m[2] === 'sleep') {
      if (!v.sleep_after) fail(422, `service ${v.name} has no sleep_after (a request to its domains wakes it)`)
      if (v.sleeping) fail(409, `service ${v.name} is asleep already`)
      Object.assign(v, { sleeping: true, slept: new Date().toISOString(), count: 0, running: 0 })
      return { app: a.id, service: v.name, sleeping: true }
    }
    Object.assign(v, { sleeping: false, count: 1 })
    setTimeout(() => { v.running = 1 }, 3000)
    return { app: a.id, woken: [v.name] }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/cron\/([^/]+)\/run$/))) return cronMock('POST', decodeURIComponent(m[1]), decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/builds$/))) return structuredClone(buildsFor(decodeURIComponent(m[1])))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/base-images(\/check)?$/))) return baseImagesMock(method, decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/secret-scans$/))) return secretScansMock(decodeURIComponent(m[1]), url.searchParams.get('build'))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/deploy-key(\/branches)?$/))) return deployKeyMock(method, decodeURIComponent(m[1]), m[2], body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/images(?:\/([^/]+))?$/))) return imagesMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/progress$/))) return progressMock(decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/diagnose$/))) return diagnoseMock(decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/explain$/))) return explainMock(decodeURIComponent(m[1]), url.searchParams.get('version'))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/traffic$/))) return trafficMock(decodeURIComponent(m[1]), url.searchParams.get('range') || '24h', url.searchParams.get('service') || '')
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/traffic$/))) return projectTrafficMock(decodeURIComponent(m[1]), url.searchParams.get('range') || '24h')
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/template-update$/))) return templateUpdateMock(method, decodeURIComponent(m[1]), body)
  if (p === '/api/template-updates') return templateUpdatesMock()
  if (p === '/api/todo') return todoMock()
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/scheduled(?:\/([^/]+))?$/))) return scheduledDeploysMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/hooks(?:\/([^/]+))?$/))) {
    const app = decodeURIComponent(m[1])
    const list = (deployHooksMock[app] ??= app.endsWith('--api') ? [
      { id: 'h1', app, name: 'ci', created: mins(60 * 24 * 20), by: 'admin', last_used: mins(42), last_action: 'deploy', last_status: 200 },
      { id: 'h2', app, name: 'nightly', created: mins(60 * 24 * 6), by: 'admin', last_used: mins(60 * 9), last_action: 'redeploy', last_status: 423, last_error: 'prod is frozen until Jan 2 (it launch)' },
      { id: 'h3', app, name: 'ghcr', created: mins(60 * 24 * 3), by: 'admin', tags: ['v*'], signed: true, last_used: mins(75), last_action: 'deploy', last_status: 200, last_source: 'github' },
      { id: 'h4', app, name: 'hub', created: mins(60 * 24 * 2), by: 'admin', last_used: mins(60 * 30), last_action: 'deploy', last_status: 422, last_source: 'dockerhub', last_error: 'repository docker.io/acme/api-old is not the app\'s image ghcr.io/acme/api:v1.14.2' },
    ] : [])
    if (method === 'GET') return structuredClone(list)
    if (method === 'DELETE') { list.splice(list.findIndex((h) => h.name === decodeURIComponent(m[2])), 1); return null }
    const hookOpts = (b, h) => {
      const tags = b.tags ?? h.tags ?? []
      if (tags.length > 10 || tags.some((t) => !/^[A-Za-z0-9_.*?[\]!:-]{1,128}$/.test(t))) fail(422, 'tags: globs like v* or 1.*.*')
      if (b.secret && (b.secret.length < 16 || /\s/.test(b.secret))) fail(422, 'secret: 16 to 256 characters without spaces')
      if (tags.length) h.tags = tags; else delete h.tags
      if (b.secret !== undefined) { if (b.secret) h.signed = true; else delete h.signed }
    }
    if (method === 'PATCH') {
      const h = list.find((x) => x.name === decodeURIComponent(m[2]) || x.id === decodeURIComponent(m[2]))
      if (!h) fail(404, 'not found')
      hookOpts(body, h)
      return structuredClone(h)
    }
    if (!/^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/.test(body.name ?? '')) fail(422, 'name: lowercase letters, digits and dashes, at most 40 characters')
    if (list.some((h) => h.name === body.name)) fail(409, `deploy hook "${body.name}" exists; delete it to make a new token`)
    const hook = { id: Math.random().toString(16).slice(2, 14), app, name: body.name, created: new Date().toISOString(), by: 'admin' }
    hookOpts(body, hook)
    list.push(hook)
    const token = 'fdh_' + Array.from({ length: 40 }, () => Math.floor(Math.random() * 16).toString(16)).join('')
    return { hook, token, url: '/hooks/deploy/' + token }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/activity$/))) return activityMock(decodeURIComponent(m[1]), url.searchParams)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/errors(?:\/([0-9a-f]{16}))?$/))) return errorsMockRoute(decodeURIComponent(m[1]), m[2], method, body, url.searchParams)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/deploys$/))) return structuredClone(deploysFor(decodeURIComponent(m[1]))).reverse().map((d, i) => ({ ...d, current: i === 0 }))
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/deploys\/diff$/))) return deployDiffMock(decodeURIComponent(m[1]), url.searchParams)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/deploys\/(\d+)\/notes$/))) return releaseNotesMock(method, decodeURIComponent(m[1]), +m[2], body)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/build$/))) {
    const list = buildsFor(decodeURIComponent(m[1]))
    const b = { id: String(Number(list[0]?.id ?? 0) + 1), ref: body?.ref || 'main', image: '', status: 'running', deployed: false, cache: body?.no_cache ? 'fresh' : 'registry' }
    list.unshift(b)
    setTimeout(() => { b.status = 'succeeded'; b.image = 'ghcr.io/acme/shop:1.14.3' }, 14000)
    noteProgressMock(decodeURIComponent(m[1]), true)
    return { app: decodeURIComponent(m[1]), build_id: b.id }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)$/))) return appDetail(decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/users(?:\/([^/]+)(\/rotate)?)?$/))) {
    const id = decodeURIComponent(m[1]), d = dbs.find((x) => x.id === id)
    const manual = (dbUsersMock[id] ??= d?.kind === 'postgres' ? [
      { app: '', user: 'metabase', role: 'readonly', schema: 'reporting', manual: true, by: 'ana', created: mins(60 * 24 * 12) },
    ] : [])
    const conn = (user, pw) => ({ user, password: pw, database: d?.name ?? 'app', url: `${d?.kind === 'postgres' ? 'postgres' : 'mysql'}://${user}:${pw}@10.0.1.12:5432/${d?.name ?? 'app'}` })
    const newPw = () => Array.from({ length: 40 }, () => Math.floor(Math.random() * 16).toString(16)).join('')
    if (method === 'GET' && !m[2]) {
      const users = Object.entries(links).flatMap(([a, ls]) => ls.filter(([db, , o]) => db === id && o?.role).map(([, , o]) => ({ app: a, user: `u_${a.split('--').pop()}_${(a.length * 2654435761 >>> 0).toString(16).slice(0, 6)}`, role: o.role, database: o.database })))
      return { addon: id, kind: d?.kind, supported: ['postgres', 'mysql', 'mariadb'].includes(d?.kind), shared_user: 'app', users: [...users, ...structuredClone(manual)].sort((x, y) => x.user.localeCompare(y.user)) }
    }
    if (me.role !== 'admin') fail(403, 'needs the project\'s admin')
    const u = manual.find((x) => x.user === decodeURIComponent(m[2] ?? ''))
    if (method === 'DELETE') { if (!u) fail(404, 'not found'); manual.splice(manual.indexOf(u), 1); return null }
    if (m[3]) {
      if (!u) fail(404, 'not found')
      u.rotated = new Date().toISOString()
      const pw = newPw()
      return { user: structuredClone(u), password: pw, connection: conn(u.user, pw) }
    }
    const name = body?.user ?? ''
    if (!/^[a-z][a-z0-9_]{0,30}$/.test(name)) fail(422, 'user: a lowercase letter, then lowercase letters, digits or _ (at most 31)')
    if (/^(flotila_|tmp_|pg_)/.test(name) || ['app', 'root', 'postgres'].includes(name)) fail(422, `user: ${name} is reserved`)
    if (manual.some((x) => x.user === name)) fail(409, `the database has a user ${name} already`)
    const nu = { app: '', user: name, role: body?.role || 'readonly', schema: body?.schema || undefined, manual: true, rotate_with_addon: body?.rotate_with_addon || undefined, by: me.name, created: new Date().toISOString() }
    manual.push(nu)
    const pw = newPw()
    return { user: structuredClone(nu), password: pw, connection: conn(name, pw) }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/databases(?:\/([^/]+))?$/))) {
    const id = decodeURIComponent(m[1]), d = dbs.find((x) => x.id === id)
    if (!['postgres', 'mysql', 'mariadb'].includes(d?.kind)) fail(422, `databases inside an add-on are for postgres, mysql, mariadb, not ${d?.kind}`)
    const list = (innerDbsMock[id] ??= id === 'shop--production--main' ? [{ name: 'blog', size: 18.4e6 }, { name: 'old_wiki', size: 7.9e6 }] : [])
    const linked = (n) => [...Object.entries(links).flatMap(([a, ls]) => ls.filter(([db, , o]) => db === id && (o?.database ?? '') === n).map(([, , o]) => ({ app: a, role: o?.role })))]
    if (method === 'DELETE') {
      if (me.role !== 'admin') fail(403, 'needs the project\'s admin')
      const n = decodeURIComponent(m[2]), i = list.findIndex((x) => x.name === n)
      if (i < 0) fail(404, `no database ${n} in ${id}`)
      if (linked(n).length) fail(409, `${linked(n).map((x) => x.app).join(', ')} use the database ${n}: unlink them first`)
      list.splice(i, 1)
      return null
    }
    for (const ls of Object.values(links)) for (const [db, , o] of ls) if (db === id && o?.database && !list.some((x) => x.name === o.database)) list.push({ name: o.database, size: 7.6e6 })
    return { addon: id, kind: d.kind, databases: [{ name: d.name, main: true, size: 412e6, apps: linked('') }, ...list.map((x) => ({ ...x, apps: linked(x.name) }))] }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/temp-credentials(?:\/([^/]+))?$/))) {
    const db = decodeURIComponent(m[1])
    const list = (tempCredsMock[db] ??= db.endsWith('--db') ? [
      { user: 'tmp_ana_3f9c2a', db, role: 'readonly', by: 'ana', reason: 'checking yesterday\'s orders', created: mins(25), expires: new Date(Date.now() + 35 * 60e3).toISOString() },
    ] : [])
    if (method === 'GET') return structuredClone(list)
    if (method === 'DELETE') { list.splice(list.findIndex((c) => c.user === m[2]), 1); return null }
    const role = body?.role || 'readonly', ttl = body?.ttl_minutes || 60
    if (role === 'readwrite' && me.role !== 'admin') fail(403, 'readwrite credentials need the project\'s admin')
    const c = { user: `tmp_${me.name.replace(/[^a-z0-9]/g, '').slice(0, 10)}_${Math.random().toString(16).slice(2, 8)}`, db, role, database: body?.database || undefined, by: me.name, reason: body?.reason || undefined,
      created: new Date().toISOString(), expires: new Date(Date.now() + ttl * 60e3).toISOString() }
    list.push(c)
    const pw = Array.from({ length: 32 }, () => Math.floor(Math.random() * 16).toString(16)).join('')
    const name = body?.database || db.split('--').pop()
    const my = ['mysql', 'mariadb'].includes(dbs.find((x) => x.id === db)?.kind)
    const addr = my ? '10.0.3.12:3306' : '10.0.3.12:5432'
    return { credential: c, password: pw, connection: { user: c.user, database: name, address: addr, url: `${my ? 'mysql' : 'postgres'}://${c.user}:${pw}@${addr}/${name}` } }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/credentials$/))) {
    const d = dbs.find((x) => x.id === decodeURIComponent(m[1]))
    const address = `10.0.0.12:${{ redis: 6379, valkey: 6379, mysql: 3306, mariadb: 3306, mongodb: 27017, libsql: 8080, clickhouse: 8123, s3: 3900, meilisearch: 7700, nats: 4222, rabbitmq: 5672, qdrant: 6333, redpanda: 9092 }[d.kind] ?? 5432}`
    const scheme = { mariadb: 'mysql', clickhouse: 'http' }[d.kind] ?? d.kind
    if (d.kind === 's3') return { access_key_id: 'GK0123456789abcdef01234567', secret_access_key: 'demo-not-a-secret', bucket: d.name, region: 'garage', address, url: `http://${address}` }
    if (d.kind === 'meilisearch') return { master_key: 'demo-not-a-secret', address, url: `http://${address}` }
    if (d.kind === 'nats') return { user: 'app', password: 'demo-not-a-secret', address, url: `nats://app:demo-not-a-secret@${address}` }
    if (d.kind === 'rabbitmq') return { user: 'app', password: 'demo-not-a-secret', vhost: d.name, address, url: `amqp://app:demo-not-a-secret@${address}/${d.name}`, management_url: 'http://app:demo-not-a-secret@10.0.0.12:25672' }
    if (d.kind === 'clickhouse') return { user: 'app', password: 'demo-not-a-secret', database: d.name.replaceAll('-', '_'), address, url: `http://app:demo-not-a-secret@${address}/${d.name.replaceAll('-', '_')}`, native_address: '10.0.0.12:29000', native_url: `clickhouse://app:demo-not-a-secret@10.0.0.12:29000/${d.name.replaceAll('-', '_')}` }
    if (d.kind === 'qdrant') return { api_key: 'demo-not-a-secret', address, url: `http://${address}`, grpc_url: 'http://10.0.0.12:26334' }
    if (d.kind === 'redpanda') return { user: 'app', password: 'demo-not-a-secret', sasl_mechanism: 'SCRAM-SHA-256', address, brokers: address }
    if (d.kind === 'libsql') return { token: 'eyJhbGciOiJFZERTQSIsInR5cCI6IkpXVCJ9.e30.demo-not-a-secret', address, url: `http://${address}` }
    return d.kind === 'redis' || d.kind === 'valkey'
      ? { password: 'demo-not-a-secret', address, url: `redis://default:demo-not-a-secret@${address}/0` }
      : { user: 'app', password: 'demo-not-a-secret', database: d.name, address, url: `${scheme}://app:demo-not-a-secret@${address}/${d.name}${d.kind === 'mongodb' ? '?authSource=admin' : ''}` }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)$/))) {
    const id = decodeURIComponent(m[1])
    const d = dbs.find((x) => x.id === id)
    if (d?.upgrade) tickDBUpgrade(d)
    const linked = Object.entries(links).filter(([, ls]) => ls.some(([db]) => db === id)).map(([a]) => a)
    const { _def, ...plain } = d
    return { addon: { ...plain, ...dbMoveState(id), cpu: 500, memory_mb: _def?.memory_mb ?? 1024, backup: _def ? _def.backup : d.backup ? { schedule: '0 3 * * *', keep_daily: 7, keep_weekly: id === 'shop--production--main' ? 4 : undefined, keep_monthly: id === 'shop--production--main' ? 12 : undefined, copy: id === 'shop--production--main' || undefined, pitr: id === 'shop--production--main' || undefined, drill: id === 'shop--production--main' ? { schedule: '0 5 * * 0' } : undefined } : undefined, extensions: _def?.extensions ?? d.extensions,
      ...(replicasOf(d) ? { replicas: replicasOf(d), primary: primaries[id] || undefined } : {}),
      pooler: _def ? _def.pooler : d.pooler ? { mode: 'transaction', pool_size: 20, max_clients: 1000 } : undefined,
      rotate: _def ? _def.rotate : id === 'shop--production--cache' ? { every: '30d' } : undefined,
      ...(_def ? { failover: _def.failover } : id === 'shop--production--main' ? { failover: { after_seconds: 60 }, failovers: [{ time: new Date(Date.now() - 3 * 86400e3).toISOString(), from: 1, to: 0, reason: 'node node-3 down since ' + new Date(Date.now() - 3 * 86400e3 - 75e3).toISOString().slice(0, 19) + 'Z' }] } : {}) },
      summary: structuredClone(plain), linked_apps: linked, ...(['redis', 'valkey'].includes(d.kind) ? { redis_limit: d.redis?.maxmemory ?? `${Math.floor((d.memory_mb || 1024) * 0.6)}mb` } : {}), peers: [id, ...dbs.filter((x) => x.id !== id && x.kind === d.kind).map((x) => x.id)] }
  }
  if (method === 'POST' && (m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/backups$/))) {
    const id = decodeURIComponent(m[2]), job = `flotila-backup-${id}/periodic-${Math.floor(Date.now() / 1000)}`
    if (!body?.pin) return { eval_id: 'e' + Date.now().toString(36) }
    const st = pinsOf(id)
    const pinMax = pinMaxOf(id)
    if (st.pins.filter((x) => !x.repo).length + st.pending.length >= pinMax) fail(409, `${id} has ${pinMax} pinned snapshots, the project's limit (backups.max_pinned); unpin one first`)
    st.pending.push({ job, note: body.note || undefined, by: me.name, at: new Date().toISOString() })
    return { eval_id: 'e' + Date.now().toString(36), job, pin: true }
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/backups\/pins$/))) {
    const st = pinsOf(decodeURIComponent(m[2]))
    return structuredClone({ pins: st.pins, pending: st.pending, max: pinMaxOf(decodeURIComponent(m[2])) })
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/backups\/([^/]+)\/pin$/))) {
    const id = decodeURIComponent(m[2]), sid = decodeURIComponent(m[3]), st = pinsOf(id)
    const repo = method === 'DELETE' ? url.searchParams.get('repo') || '' : body?.repo || ''
    await wait(900) // a restic job tags the snapshot
    const i = st.pins.findIndex((x) => x.snapshot === sid && (x.repo || '') === repo)
    if (method === 'DELETE') {
      if (me.role !== 'admin') fail(403, 'forbidden: needs the admin role')
      if (i < 0) fail(404, `no snapshot ${sid} of ${id}`)
      st.pins.splice(i, 1)
      return null
    }
    if ((body?.note || '').length > 500) fail(422, 'note: at most 500 characters')
    const pinMax = pinMaxOf(id)
    if (i < 0 && st.pins.filter((x) => (x.repo || '') === repo).length + st.pending.length >= pinMax) fail(409, `${id} has ${pinMax} pinned snapshots, the project's limit (backups.max_pinned); unpin one first`)
    const pin = { snapshot: sid, ...(repo ? { repo } : {}), note: (body?.note || '').trim() || undefined, by: me.name, at: new Date().toISOString() }
    if (i < 0) st.pins.push(pin); else st.pins[i] = pin
    return pin
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/pitr$/))) return pitr(decodeURIComponent(m[1]), method, body)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/drills$/))) return drills(decodeURIComponent(m[1]), method)
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/drills$/))) return appDrills(decodeURIComponent(m[1]), method)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/refresh$/))) return dbRefresh(decodeURIComponent(m[1]), method)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/import$/))) return dbImport(decodeURIComponent(m[1]), method, body)
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/backups\/status$/))) return mockBackupStatus(decodeURIComponent(m[1]))
  if (method === 'GET' && (m = p.match(/^\/api\/(addons|apps)\/([^/]+)\/backups\/stats$/))) return mockBackupStats(m[1], decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/update$/))) return dbUpdate(decodeURIComponent(m[1]), method, { check: url.searchParams.get('check') === 'true' })
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/dumps(?:\/(.+))?$/))) return dumps(decodeURIComponent(m[1]), method, m[2] && decodeURIComponent(m[2]), body)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/masking\/check$/))) {
    const known = { users: ['email', 'name', 'phone', 'password_hash'], orders: ['address', 'note'], audit_log: [] }
    return { addon: decodeURIComponent(m[1]), checks: (body?.masking ?? []).map((r) => {
      const cols = known[r.table]
      if (!cols) return { ...r, warning: `relation "${r.table}" does not exist` }
      if (r.rule !== 'truncate' && !cols.includes(r.column)) return { ...r, warning: `column "${r.column}" does not exist` }
      return { ...r, rows: r.table === 'users' ? 18234 : r.table === 'orders' ? 92311 : 410552 }
    }) }
  }
  if ((m = p.match(/^\/api\/apps\/([^/]+)\/preview-data$/))) {
    const id = decodeURIComponent(m[1])
    if (!id.startsWith('shop--pr-412--')) return {}
    const started = new Date(Date.now() - 3 * 3600e3)
    return { addon: id, source: id.replace('pr-412', 'staging'), mode: 'volumes', status: 'done', started: started.toISOString(),
      finished: new Date(started.getTime() + 95e3).toISOString(), filled: ['web'], skipped: ['worker: skipped'], size: 734003200 }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/preview-data$/))) {
    const id = decodeURIComponent(m[1])
    if (id !== 'shop--pr-412--main') return {}
    const started = new Date(Date.now() - 3 * 3600e3)
    return { addon: id, source: 'shop--staging--main', mode: 'backup', status: 'done', masked: 3, started: started.toISOString(),
      finished: new Date(started.getTime() + 140e3).toISOString(), snapshot: '4f1c2a9e', snapshot_time: new Date(Date.now() - 9 * 3600e3).toISOString() }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/(rotation|rotate)$/))) return rotation(decodeURIComponent(m[1]), method)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/origin$/))) {
    const d = dbs.find((x) => x.id === decodeURIComponent(m[1]))
    if (!d?.origin) return {}
    const o = d.origin
    return { origin: structuredClone(o), logs: `── restore stdout\nflotila: restoring ${o.addon} (base backup ${o.base.slice(0, 8)}, WAL up to ${o.time || 'the end of the archived WAL'}) into ${d.id}\n` +
      (o.status === 'ready' ? `restoring <Snapshot ${o.base.slice(0, 8)}> to /pgdata/flotila-wal/in\nflotila: 214 WAL files, 1.4G restored; Postgres replays to ${o.time || 'the end of the archived WAL'} on its first start\n` : '') }
  }
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/switch$/))) {
    const id = decodeURIComponent(m[1]), d = dbs.find((x) => x.id === id)
    if (d?.upgrade && !['ready', 'switched'].includes(tickDBUpgrade(d).status)) fail(409, `the database is an upgrade that is ${d.upgrade.status}`)
    const r = switchDB(id, body.from)
    if (d?.upgrade?.status === 'ready' && d.upgrade.from === body.from) Object.assign(d.upgrade, { status: 'switched', switched: r.apps })
    return r
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/upgrade$/))) {
    const id = decodeURIComponent(m[1]), d = dbs.find((x) => x.id === id)
    if (method === 'GET') {
      if (!d?.upgrade) return {}
      const u = tickDBUpgrade(d)
      return { upgrade: structuredClone(u), logs: upgradeLogs(d) }
    }
    const major = (v) => (v.match(/^[0-9]+(\.[0-9]+)?/)?.[0] ?? '')
    if (!['postgres', 'mysql', 'mariadb'].includes(d.kind)) fail(422, `${d.kind}: major version upgrades are for postgres, mysql and mariadb`)
    if (!(parseFloat(major(body.version)) > parseFloat(major(d.version)))) fail(422, `version: "${body.version}" is not a newer major version than "${d.version}"`)
    const nid = `${d.project}--${d.environment}--${body.name}`
    if (dbs.some((x) => x.id === nid)) fail(409, `a database named "${body.name}" exists in this environment`)
    const upgrade = { from: id, from_version: d.version, run_id: Date.now().toString(36), status: d.backup ? 'backing_up' : 'starting', backup: d.backup ? `flotila-backup-${id}` : undefined,
      switch: !!body.switch || undefined, created: new Date().toISOString(), by: 'admin', _t0: Date.now() }
    dbs.push({ id: nid, name: body.name, kind: d.kind, version: body.version, status: 'running', running: 1, node: 'node-1', backup: d.backup, project: d.project, environment: d.environment, upgrade })
    return { addon: nid, upgrade: structuredClone(upgrade) }
  }
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/members$/))) return dbMembers(decodeURIComponent(m[1]))
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/health$/))) return mockDbHealth(decodeURIComponent(m[1]))
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights$/))) return mockInsights(decodeURIComponent(m[1]), url.searchParams.get('database'))
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights\/indexes\/advice$/))) return mockIndexAdvice(decodeURIComponent(m[1]) + (url.searchParams.get('database') ? '/' : ''))
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights\/indexes\/advice\/create$/))) return mockCreateIndex(decodeURIComponent(m[1]), body)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/maintenance$/))) return mockMaintenance(decodeURIComponent(m[1]), method, body ?? {})
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/params$/))) return mockDbParams(decodeURIComponent(m[1]))
  if (method === 'GET' && (m = p.match(/^\/api\/addon-params\/([^/]+)$/))) return mockParamDefs(decodeURIComponent(m[1]))
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/extensions(?:\/([^/]+))?$/))) return mockPgExtensions(decodeURIComponent(m[1]), method, m[2] && decodeURIComponent(m[2]))
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/(buckets|objects|objects\/usage|object)$/))) {
    const q = url.searchParams
    const { d, bucket, objs } = mockS3(decodeURIComponent(m[1]), q)
    const prefix = q.get('prefix') ?? '', key = q.get('key') ?? ''
    if (m[2] === 'buckets') return { buckets: [{ name: d.name, created: '2026-11-02T11:40:00Z' }], default: d.name }
    if (m[2] === 'objects') {
      const prefixes = new Set(), objects = []
      for (const [k, o] of Object.entries(objs).sort()) {
        if (!k.startsWith(prefix)) continue
        const rest = k.slice(prefix.length), i = rest.indexOf('/')
        if (i >= 0) prefixes.add(prefix + rest.slice(0, i + 1))
        else objects.push({ key: k, size: o.size, modified: o.modified })
      }
      return { bucket, prefix, prefixes: [...prefixes], objects, next_token: '' }
    }
    if (m[2] === 'objects/usage') {
      const sel = Object.entries(objs).filter(([k]) => k.startsWith(prefix))
      return { bucket, prefix, objects: sel.length, bytes: sel.reduce((n, [, o]) => n + o.size, 0), complete: true }
    }
    if (method === 'GET') {
      if (!objs[key]) fail(404, 's3: NoSuchKey')
      return new Response(`mock object ${key}\n`)
    }
    if (method === 'PUT') {
      if (!key) fail(422, 'key: 1-1024 bytes of UTF-8')
      objs[key] = { size: body?.size ?? 0, modified: new Date().toISOString() }
      return { bucket, key, size: objs[key].size }
    }
    if (method === 'DELETE') {
      if (q.has('key')) { delete objs[key]; return { deleted: 1 } }
      const ks = Object.keys(objs).filter((k) => prefix && k.startsWith(prefix))
      ks.forEach((k) => delete objs[k])
      return { deleted: ks.length, more: false }
    }
  }
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights\/reset$/))) return null
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/query$/))) return mockQuery(decodeURIComponent(m[1]), body ?? {})
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/queries(?:\/([^/]+))?$/))) { const r = savedQueriesMock(method, decodeURIComponent(m[1]), m[2] && decodeURIComponent(m[2]), body ?? {}); if (r !== undefined) return r }
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/connections\/(\d+)\/(cancel|terminate)$/))) return { pid: +m[2], action: m[3] }
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/connections\/(\d+)\/kill$/))) { redisKilled.add(`${decodeURIComponent(m[1])}/${m[2]}`); return { pid: +m[2], action: 'kill' } }
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/schema$/))) return mockSchema(decodeURIComponent(m[1]), url.searchParams)
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/schema\/table$/))) return mockSchemaTable(decodeURIComponent(m[1]), url.searchParams)
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights\/keys$/))) return mockRedisKeys(+(url.searchParams.get('db') ?? 0))
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/insights\/keys\/browse$/))) return mockRedisBrowse(decodeURIComponent(m[1]), url.searchParams)
  if ((m = p.match(/^\/api\/addons\/([^/]+)\/insights\/key$/))) return mockRedisKey(decodeURIComponent(m[1]), method, url.searchParams, body)
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/move$/))) return moveDbMock(decodeURIComponent(m[1]), body ?? {})
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/promote$/))) return promoteDB(decodeURIComponent(m[1]), body?.member)
  if (method === 'POST' && (m = p.match(/^\/api\/addons\/([^/]+)\/resync$/))) {
    const id = decodeURIComponent(m[1])
    if (body?.member === (primaries[id] ?? 0)) fail(409, `member ${body.member} is the primary; only a replica can copy the data again`)
    dbMembers(id)
    return { member: body?.member }
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/backups$/))) {
    const from = url.searchParams.get('from') || decodeURIComponent(m[2])
    await wait(700) // listing asks restic, which is slow
    const st = pinsOf(from), repo = url.searchParams.get('repo') || ''
    const list = snapshotsOf(from, m[1] === 'apps').map((x) => {
      const pin = st.pins.find((q) => q.snapshot === x.id && (q.repo || '') === repo)
      return pin ? { ...x, tags: [...x.tags, 'flotila-pinned'], pinned: true, pin: structuredClone(pin) } : x
    })
    const def = m[1] === 'apps' ? defs[from] ?? appDetail(from)?.app : null
    const vol = def?.backup?.kind === 'volumes' ? def.services.find((v) => v.volumes?.length) : null
    return vol ? list.map((x) => ({ ...x, tags: [...x.tags, 'flotila-svc=' + vol.name], service: vol.name })) : list
  }
  if (method === 'GET' && (m = p.match(/^\/api\/addons\/([^/]+)\/backups\/([^/]+)\/tables$/))) {
    const id = decodeURIComponent(m[1]), d = dbs.find((x) => x.id === id)
    if (me.role !== 'admin') fail(403, 'forbidden: needs the admin role')
    if (!['postgres', 'mysql', 'mariadb'].includes(d?.kind)) fail(422, `${d?.kind} backups do not restore table by table (postgres, mysql and mariadb do)`)
    await wait(1200) // a short job fetches the dump and lists it
    return { snapshot: decodeURIComponent(m[2]), kind: d.kind, tables: mockBackupTables(d.kind, url.searchParams.get('database')) }
  }
  if ((m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/restore$/))) {
    const id = decodeURIComponent(m[2])
    const cur = restores[id]
    if (method === 'GET') return cur ? restoreView(cur) : {}
    if (cur && restoreView(cur).status !== 'succeeded') fail(409, `restore ${cur.id} is still running`)
    if (body?.tables?.length) {
      const d = dbs.find((x) => x.id === id), avail = mockBackupTables(d?.kind, body.database)
      const target = body.target || 'rename'
      if (body.replace && target !== 'original') fail(422, 'replace: only with target "original"')
      const stamp = new Date().toISOString().replace(/\D/g, '').slice(0, 14)
      const tables = body.tables.map((t) => {
        const n = d.kind === 'postgres' && !t.includes('.') ? 'public.' + t : t
        if (!avail.includes(n)) fail(422, `tables: ${n} is not in the backup`)
        return { table: n, as: target === 'original' ? n : `${n}_restored_${stamp}` }
      })
      restores[id] = { id: 'r' + Date.now().toString(36), snapshot: body.snapshot, started: Date.now(), kind: m[1], target: id, tables }
      return { name: id, restore_id: restores[id].id, snapshot: body.snapshot, target, replace: !!body.replace, tables, ...(body.replace ? { pre_restore_tag: 'pre-restore--' + id } : {}) }
    }
    if (body?.service && !(defs[id] ?? appDetail(id)?.app)?.services?.find((v) => v.name === body.service)?.volumes?.length) fail(422, 'service: the service whose volumes the snapshot holds')
    restores[id] = { id: 'r' + Date.now().toString(36), snapshot: body.snapshot, started: Date.now(), kind: m[1], target: body.service ? `${id} (service ${body.service})` : id }
    return { name: id, restore_id: restores[id].id }
  }
  throw new Error(`mock: ${method} ${p} not handled`)
}

// A mock upgrade moves on with time: backup 4 s, start 4 s, copy 8 s.
function tickDBUpgrade(d) {
  const u = d.upgrade
  if (!u._t0 || ['ready', 'switched', 'failed'].includes(u.status)) return u
  const s = (Date.now() - u._t0) / 1000
  const steps = [...(u.backup ? [['backing_up', 4]] : []), ['starting', 4], ['copying', 8]]
  let t = 0
  for (const [st, len] of steps) { t += len; if (s < t) { u.status = st; return u } }
  u.tables = [['public.orders', 18412], ['public.order_items', 52977], ['public.customers', 4210], ['public.products', 318], ['public.schema_migrations', 87]].map(([name, n]) => ({ name, source: n, target: n }))
  u.finished = new Date().toISOString()
  u.status = 'ready'
  if (u.switch) {
    const r = switchDB(d.id, u.from)
    Object.assign(u, { status: 'switched', switched: r.apps })
  }
  return u
}
function upgradeLogs(d) {
  const u = d.upgrade
  if (['backing_up', 'starting'].includes(u.status)) return ''
  return `── copy stdout\nflotila: copying ${u.from} (${u.from_version}) into ${d.id} (${d.version})\n-rw-r--r-- 1 root root 48213004 dump\n` +
    (u.tables ? `flotila: copied; counting rows\n${u.tables.map((t) => `flotila: table ${t.source} ${t.target} ${t.name}`).join('\n')}\nflotila: check passed\n` : '')
}

// A pretend shell for the demo: same interface as the WebSocket the Shell
// component opens (binary frames for bytes, JSON text frames for control).
// ---- uptime checks and status pages ----
const checkDefs = [
  { id: 'shop--storefront', project: 'shop', name: 'storefront', type: 'http', target: 'https://shop.example.com/', interval_seconds: 60, timeout_seconds: 10, expect_status: '200-399', keyword: 'Add to cart', base: 180, flaky: 0.004,
    locations: ['control-plane', 'edge'], down_when: 'majority', edge_down: 'edge:edge-sgp-1', cert_expiry_days: 14,
    certInfo: { subject: 'shop.example.com', issuer: 'R11', names: ['shop.example.com', 'www.shop.example.com'], days: 71, fingerprint: '4f2a9c0d7e1b3a5c8d6e0f2a4b6c8d0e1f3a5b7c9d0e2f4a6b8c0d1e3f5a7b9c' } },
  { id: 'shop--api', project: 'shop', name: 'api', type: 'http', target: 'https://api.shop.example.com/health', interval_seconds: 30, timeout_seconds: 5, expect_status: '200', base: 45, flaky: 0.001, cert_expiry_days: 14,
    json: [{ path: 'status', op: 'equals', value: 'ok' }, { path: 'checks.0.healthy', op: 'equals', value: true }],
    certInfo: { subject: 'api.shop.example.com', issuer: 'R10', names: ['api.shop.example.com'], days: 6, fingerprint: '9b1d3f5a7c9e0b2d4f6a8c0e1b3d5f7a9c0e2b4d6f8a0c1e3b5d7f9a1c3e5b7d' } },
  { id: 'shop--payments', project: 'shop', name: 'payments', type: 'http', target: 'https://pay.example.com/status', interval_seconds: 60, timeout_seconds: 10, expect_status: '200-399', base: 320, flaky: 0.01, down: true, cert_expiry_days: 21,
    certInfo: { subject: 'pay.example.com', issuer: 'Sectigo RSA Domain Validation Secure Server CA', names: ['pay.example.com', '*.pay.example.com'], days: 160, fingerprint: '0c2e4a6b8d0f1a3c5e7b9d1f3a5c7e9b0d2f4a6c8e0b1d3f5a7c9e1b3d5f7a9c' } },
  { id: 'shop--checkout', project: 'shop', name: 'checkout', type: 'http-steps', target: 'https://shop.example.com/api/login', interval_seconds: 300, timeout_seconds: 30, base: 640, flaky: 0.003, cert_expiry_days: 14,
    steps: [
      { name: 'sign in', method: 'POST', url: 'https://shop.example.com/api/login', headers: [{ name: 'Content-Type', value: 'application/json' }], body_secret: true, expect_status: '200',
        captures: [{ name: 'token', from: 'json', path: 'data.token' }, { name: 'request', from: 'header', path: 'X-Request-Id' }] },
      { name: 'account page', method: 'GET', url: 'https://shop.example.com/api/account', headers: [{ name: 'Authorization', secret: true }, { name: 'X-Trace', value: '{{request}}' }], expect_status: '200-399',
        json: [{ path: 'email', op: 'exists' }] },
      { method: 'POST', url: 'https://shop.example.com/api/cart', headers: [{ name: 'Authorization', secret: true }, { name: 'Content-Type', value: 'application/json' }], body: '{"sku": "MUG-1", "qty": 1}', expect_status: '201', keyword: 'MUG-1' },
    ] },
  { id: 'shop--dns', project: 'shop', name: 'dns', type: 'dns', target: 'shop.example.com', interval_seconds: 300, timeout_seconds: 5, base: 18, flaky: 0.002,
    dns: { record: 'A', resolver: '1.1.1.1:53', values: ['203.0.113.10', '203.0.113.11'], match: 'any' } },
  { id: 'shop--postgres', project: 'shop', name: 'postgres', type: 'tcp', target: 'db.shop.internal:5432', interval_seconds: 60, timeout_seconds: 5, base: 2, flaky: 0 },
  { id: 'shop--nightly-export', project: 'shop', name: 'nightly-export', type: 'heartbeat', target: '', interval_seconds: 86400, grace_seconds: 1800, timeout_seconds: 0, base: 420000, flaky: 0.001, token: '3f9a1c7e5b2d40a8c6e1f7b9d3a5c8e2f014' },
]
function checkState(d) {
  const now = Date.now(), step = d.interval_seconds * 1000
  const recent = []
  for (let i = 119; i >= 0; i--) {
    const fail = d.down && i < 4
    recent.push({ time: new Date(now - i * step).toISOString(), ok: !fail, ms: fail ? d.timeout_seconds * 1000 : Math.round(d.base * (0.8 + Math.random() * 0.5 + (i % 37 === 0 ? 1.5 : 0))),
      ...(d.type === 'http' && !fail ? { code: 200 } : {}), ...(fail ? { error: 'context deadline exceeded (Client.Timeout exceeded while awaiting headers)' } : {}) })
  }
  const perDay = 86400 / d.interval_seconds
  const days = []
  for (let i = 89; i >= 0; i--) {
    const t = new Date(now - i * 864e5)
    const start = new Date(Date.UTC(t.getUTCFullYear(), t.getUTCMonth(), t.getUTCDate())).toISOString()
    const bad = i === 0 && d.down ? 4 : Math.random() < d.flaky * 30 ? Math.round(Math.random() * perDay * 0.02) : 0
    if (d.id === 'shop--storefront' && i > 70) continue // added later
    days.push({ start, up: perDay - bad, total: perDay, ms_sum: perDay * d.base })
  }
  const hours = Array.from({ length: 48 }, (_, i) => ({ start: new Date(now - (47 - i) * 36e5).toISOString(), up: 3600 / d.interval_seconds - (d.down && i === 47 ? 4 : 0), total: 3600 / d.interval_seconds, ms_sum: (3600 / d.interval_seconds) * d.base }))
  return { recent, days, hours }
}
const checksMock = checkDefs.map(({ base, flaky, down, ...c }) => ({ ...c, created_by: 'admin', created: mins(60 * 24 * 90), ...checkState({ ...c, base, flaky, down }) }))
function checkView(c, detail) {
  const sum = (bs, from) => bs.filter((b) => Date.parse(b.start) >= from).reduce((a, b) => ({ up: a.up + b.up, total: a.total + b.total, ms: a.ms + b.ms_sum }), { up: 0, total: 0, ms: 0 })
  const last = c.recent.at(-1)
  let fails = 0
  for (let i = c.recent.length - 1; i >= 0 && !c.recent[i].ok; i--) fails++
  const uptime = {}
  const h = sum(c.hours, Date.now() - 864e5 - 36e5)
  if (h.total) uptime['24h'] = (100 * h.up) / h.total
  for (const [k, n] of [['7d', 7], ['30d', 30], ['90d', 90]]) { const x = sum(c.days, Date.now() - n * 864e5); if (x.total) uptime[k] = (100 * x.up) / x.total }
  const { recent, days, hours, token, ...rest } = c
  if (c.type === 'heartbeat') Object.assign(rest, { ping_path: '/ping/' + token, due: new Date(Date.parse(last?.time ?? c.created) + (c.interval_seconds + (c.grace_seconds ?? 300)) * 1000).toISOString() })
  const { edge_down: edgeDown, certInfo, ...shown } = rest
  // https: the certificate the control plane's latest run saw.
  if (certInfo && /^https:/.test(c.target ?? '')) {
    const { days, ...ci } = certInfo
    const notAfter = Date.now() + days * 864e5 + 3 * 36e5
    shown.cert = { ...ci, not_before: new Date(notAfter - 90 * 864e5).toISOString(), not_after: new Date(notAfter).toISOString(), checked: last?.time,
      days_left: days, valid: true, expiring: (c.cert_expiry_days ?? 14) > 0 && days <= (c.cert_expiry_days ?? 14) }
  }
  const v = { down_when: 'any', ...shown, status: c.paused ? 'paused' : last ? (last.ok ? 'up' : 'down') : 'pending', last, failures: fails,
    since: c.recent[c.recent.length - Math.max(fails, 1)]?.time, uptime, avg_ms: h.total ? h.ms / h.total : undefined }
  // Locations: the control plane and the edge nodes (one of them failing
  // for the storefront: up, as most places pass).
  const locs = (c.locations?.length ? c.locations : ['control-plane']).flatMap((l) => (l === 'edge' ? ['edge:edge-fra-1', 'edge:edge-nyc-1', 'edge:edge-sgp-1'] : [l]))
  v.results = c.type === 'heartbeat' ? [] : locs.map((l, i) => {
    const bad = edgeDown === l && last
    return { location: l, status: !last ? 'pending' : bad ? 'down' : last.ok ? 'up' : 'down', since: v.since, failures: bad ? 3 : fails,
      last: bad ? { time: last.time, ok: false, ms: 10000, error: 'Failed to connect to shop.example.com port 443 after 10002 ms: Timeout was reached' } : last,
      uptime: bad ? Object.fromEntries(Object.entries(uptime).map(([k, x]) => [k, x - 1.7])) : uptime, avg_ms: v.avg_ms === undefined ? undefined : v.avg_ms * (1 + i * 0.35) }
  })
  v.failing = v.results.filter((r) => r.status === 'down').map((r) => r.location)
  const tagged = locs.length > 1 ? recent.map((r, i) => {
    const l = locs[i % locs.length]
    return l === edgeDown && i > recent.length - 10 ? { ...r, location: l, ok: false, code: undefined, ms: 10000, error: 'Timeout was reached' } : { ...r, location: l }
  }) : recent
  return detail ? structuredClone({ ...v, recent: tagged, days, hours }) : structuredClone(v)
}
const tempCredsMock = {}
const dbUsersMock = {}
const innerDbsMock = {}
const deployHooksMock = {}
const scheduledDeploysStore = {}
// Scheduled deploys of an app: pending ones with a countdown, one waiting
// for a freeze, finished ones; env values never listed.
// ---- template updates (templateupdates.go) ----
// The sites' Ghost apps came from the official registry's template: acme and bistro
// at 1.0.0 with 1.1.0 out (a new image tag, a key, more memory), the
// others already updated.
const tmplOrigins = Object.fromEntries(['acme', 'bistro', 'studio', 'clinic'].map((n, i) => [`sites--production--${n}`,
  { ref: 'official:ghost', template: 'ghost', source: 'official', instance: n, version: i < 2 ? '1.0.0' : '1.1.0', params: { domain: `${n}.example.com` },
    deployed_at: mins(60 * 24 * (40 + i)), deployed_by: 'eva', ...(i >= 2 ? { updated_at: mins(60 * 24 * 3) } : {}) }]))
function tmplChanges(app) {
  const a = apps.find((x) => x.id === app)
  const mem = a?.services?.[0]?.memory_mb
  return [
    { path: 'image', kind: 'changed', from: JSON.stringify(a?.image ?? 'ghost:5.116'), to: '"ghost:6-alpine"', default: true },
    { path: 'env.NODE_OPTIONS', kind: 'added', hidden: true, default: true },
    { path: 'labels.template-version', kind: 'changed', from: '"1.0.0"', to: '"1.1.0"', default: true },
    { path: 'services[ghost].memory_mb', kind: 'changed', from: String(mem && mem !== 512 ? mem : 768), to: '640', user_changed: true, default: false },
    { path: 'services[ghost].health_path', kind: 'added', to: '"/ghost/api/admin/site/"', default: true },
  ]
}
// The Overview's to-do list (GET /api/todo): only from what the mock has.
function todoMock() {
  const plausible = apps.some((a) => a.id === 'analytics--production--plausible')
  const sized = plausible && appDetail('analytics--production--plausible').app.services[0].memory_mb !== 512
  const items = !apps.some((a) => a.id === 'shop--production--web') ? [] : [
    { id: 'health/certificates', kind: 'health', level: 'fail', title: 'Certificates: 1 domain without a valid certificate', detail: "point the domain's DNS at the edge; the Edge page shows Caddy's errors", link: '#/edge', button: 'Open', docs: '/guide/edge' },
    { id: 'approval/mock', kind: 'waiting', level: 'warn', title: 'A change of web waits for approval', detail: 'image web:1.9.0 in production, asked by jana', project: 'shop', link: '#/approvals', button: 'Decide' },
    { id: 'move/node-3', kind: 'move', level: 'warn', title: 'Move main from fsn1-3 to fsn1-2', detail: 'The disk of fsn1-3 is 88% full; main (12 GB) has room on fsn1-2.', project: 'shop', link: '#/addons/shop--staging--main?move=fsn1-2', button: 'Move…' },
    ...(plausible && !sized ? [{ id: 'size/analytics--production--plausible/plausible', kind: 'size', level: 'warn', title: 'plausible needs more room', detail: 'analytics / production. memory: peaked at 476 MB of 512 reserved', project: 'analytics', link: '#/apps/analytics--production--plausible/metrics', button: 'Metrics',
      fix: { app: 'analytics--production--plausible', label: 'Set 500 MHz, 640 MB', action: 'patch', patch: { services: { plausible: { cpu: 500, memory_mb: 640 } } } } }] : []),
    { id: 'stale-secrets/shop', kind: 'stale_secrets', level: 'warn', title: '3 secrets in shop to rotate', detail: 'Not changed for 180 days or more.', project: 'shop', link: '#/p/shop/settings/env/stale-secrets', button: 'Rotate' },
    { id: 'addon-update/shop--production--main', kind: 'addon_update', level: 'info', title: 'main can be updated from 17.2 to 17.4', detail: 'shop / production, a minor version of postgres', project: 'shop', link: '#/addons/shop--production--main/settings', button: 'Review' },
    { id: 'oversized/shop', kind: 'oversized', level: 'info', title: '4 services in shop reserve more than they use', detail: 'Smaller sizes would free 900 MHz and 1024 MB for other apps.', project: 'shop', link: '#/p/shop/settings/cost/rightsizing', button: 'Review' },
  ]
  return { checked: new Date().toISOString(), items }
}
function templateUpdatesMock() {
  return Object.entries(tmplOrigins).map(([app, o]) => ({ app, project: app.split('--')[0], ref: o.ref, template: o.template, version: o.version,
    ...(o.version !== '1.1.0' ? { available: '1.1.0', found: mins(60 * 5) } : {}) }))
}
function templateUpdateMock(method, app, body) {
  const o = tmplOrigins[app] ?? fail(404, 'the app was not deployed from a template')
  const behind = o.version !== '1.1.0'
  const changes = behind ? tmplChanges(app) : []
  if (method === 'GET') return { app, ...o, latest: '1.1.0', available: behind, changes, addons: [] }
  if (method !== 'POST') fail(405, 'method not allowed')
  const chosen = body?.changes ? changes.filter((c) => body.changes.includes(c.path)) : changes.filter((c) => c.default)
  if (body?.dry_run) return { app, version: '1.1.0', changes: chosen, status: 'planned', dry_run: true }
  const a = apps.find((x) => x.id === app)
  if (a && chosen.some((c) => c.path === 'image')) a.image = 'ghost:6-alpine'
  Object.assign(o, { version: '1.1.0', updated_at: new Date().toISOString() })
  if (body?.backup) return { app, version: '1.1.0', changes: chosen, status: 'rollout', rollout: startRollout({ selector: { labels: a?.labels ?? { template: 'ghost' }, project: 'sites', apps: [app] }, patch: { image: 'ghost:6-alpine' }, batch_size: 1, first_batch: 1, wait_seconds: 0, backup: true }).id }
  return { app, version: '1.1.0', changes: chosen, status: chosen.length ? 'applied' : 'up to date' }
}

function scheduledDeploysMock(method, app, sid, body) {
  const ahead = (n) => new Date(Date.now() + n * 60e3).toISOString()
  const [project, environment] = app.split('--')
  const list = (scheduledDeploysStore[app] ??= app.endsWith('--web') ? [
    { id: '3fa9c1e2', app, project, environment, at: ahead(60 * 14), summary: 'image ghcr.io/acme/shop:1.15.0', note: 'after the sale', by: 'ana', by_user: true, role: 'deployer', created: mins(90), status: 'pending' },
    { id: '7be01d44', app, project, environment, at: ahead(60 * 24 * 3), summary: 'env FEATURE_CHECKOUT_V2', by: 'admin', by_user: true, role: 'admin', created: mins(30), status: 'pending' },
    { id: 'c0ffee12', app, project, environment, at: mins(12), summary: 'redeploy', note: 'nightly', by: 'ana', by_user: true, role: 'deployer', created: mins(60 * 20), status: 'pending', attempts: 12, waiting: `environment ${environment} of ${project} is frozen until Dec 27 08:00 UTC (holidays)` },
    { id: 'a1b2c3d4', app, project, environment, at: mins(60 * 26), summary: 'image ghcr.io/acme/shop:1.14.2; services web', by: 'admin', by_user: true, role: 'admin', created: mins(60 * 30), status: 'done', attempts: 1, code: 200, finished: mins(60 * 26) },
    { id: 'deadbeef', app, project, environment, at: mins(60 * 50), summary: 'image ghcr.io/acme/shop:1.14.1-rc', by: 'ci', role: 'deployer', created: mins(60 * 60), status: 'failed', attempts: 1, code: 422, error: 'policy no-rc-tags: images tagged -rc are not allowed in prod', finished: mins(60 * 50) },
  ] : [])
  if (method === 'GET') return structuredClone(list)
  if (method === 'DELETE') {
    const i = list.findIndex((d) => d.id === sid)
    if (i < 0) fail(404, 'no such scheduled deploy')
    if (list[i].status === 'pending') { Object.assign(list[i], { status: 'cancelled', cancelled_by: 'admin', finished: new Date().toISOString(), waiting: undefined }); return structuredClone(list[i]) }
    list.splice(i, 1)
    return null
  }
  const at = Date.parse(body?.at ?? '')
  if (!at) fail(422, 'at: an RFC 3339 time such as 2026-12-24T02:00:00Z')
  if (at <= Date.now()) fail(422, 'at: a time in the future')
  if (at - Date.now() > 30 * 864e5) fail(422, 'at: at most 30 days ahead')
  if (!!body.redeploy === !!body.patch) fail(422, 'patch (a PATCH body) or redeploy: one of them')
  let summary = 'redeploy'
  if (body.patch) {
    if (typeof body.patch !== 'object' || Array.isArray(body.patch) || !Object.keys(body.patch).length) fail(422, 'patch: a JSON object, the body of PATCH /api/apps/{id}')
    summary = Object.keys(body.patch).sort().map((k) => k === 'image' ? `image ${body.patch.image}` : k === 'env' ? `env ${Object.keys(body.patch.env).filter((e) => body.patch.env[e] !== null).sort().join(', ')}` : k).join('; ')
  }
  const d = { id: Math.random().toString(16).slice(2, 10), app, project, environment, at: new Date(at).toISOString(), redeploy: !!body.redeploy || undefined, summary, note: body.note || undefined, by: 'admin', by_user: true, role: 'admin', created: new Date().toISOString(), status: 'pending' }
  list.push(d)
  list.sort((a, b) => a.at.localeCompare(b.at))
  return structuredClone(d)
}
const statusPagesMock = [{
  name: 'shop', project: 'shop', title: 'Shop status', description: 'Live state of the storefront, API and payments.', domain: 'status.shop.example.com',
  subscriptions: { email: true, via: 'ops-mail' }, embed_origins: ['https://shop.example.com'],
  branding: { accent: '#7c3aed', theme: 'auto', footer: '© Shop Ltd. · Questions: help@shop.example.com',
    links: [{ label: 'Shop', url: 'https://shop.example.com' }, { label: 'Support', url: 'mailto:help@shop.example.com' }] },
  maintenance: [{ id: '9a8b7c6d5e4f', title: 'Payment provider migration', message: 'Card payments may fail for a few minutes; invoices keep working.', components: ['Payments'],
    from: new Date(Date.now() + 2 * 864e5).toISOString(), until: new Date(Date.now() + 2 * 864e5 + 2 * 36e5).toISOString(), by: 'admin', created: mins(60), told: 'announced' }],
  components: [{ name: 'Storefront', check: 'shop--storefront' }, { name: 'API', check: 'shop--api' }, { name: 'Payments', check: 'shop--payments' }],
  incidents: [
    { id: 'a1b2c3d4e5f6', title: 'Payments time out', impact: 'minor', components: ['Payments'], status: 'identified', created: mins(9),
      updates: [{ time: mins(3), status: 'identified', message: 'The payment provider has an outage; card payments fail, invoices still work.', by: 'admin' },
        { time: mins(9), status: 'investigating', message: 'Some payments time out. We are looking into it.', by: 'admin' }] },
    { id: 'f6e5d4c3b2a1', title: 'Scheduled database upgrade', impact: 'maintenance', components: ['API'], status: 'resolved', created: mins(60 * 24 * 3), resolved: mins(60 * 24 * 3 - 25),
      updates: [{ time: mins(60 * 24 * 3 - 25), status: 'resolved', message: 'Postgres 17 is live.', by: 'admin' }, { time: mins(60 * 24 * 3), status: 'monitoring', message: 'Upgrading Postgres; the API may answer slowly for a few minutes.', by: 'admin' }] },
  ],
}, {
  name: 'shop-partners', project: 'shop', title: 'Shop partner API', description: 'For partners under NDA: the partner API and its webhooks.', access: 'password',
  components: [{ name: 'Partner API', check: 'shop--api' }], incidents: [],
}]
// Feed tokens of private pages (statusaccess.go).
const statusFeedTokens = { 'shop-partners': '5f3c9a0e7b1d4c2a8e6f0b9d3a7c1e5f2b8d4a6c0e9f7b3d' }
const statusSubsMock = {
  shop: [
    { id: 's1', kind: 'email', email: 'ana@example.com', confirmed: true, created: mins(60 * 24 * 12) },
    { id: 's2', kind: 'email', email: 'ben@example.org', confirmed: true, created: mins(60 * 24 * 5) },
    { id: 's3', kind: 'email', email: 'cleo@example.net', confirmed: false, created: mins(4) },
    { id: 's4', kind: 'webhook', url: 'https://hooks.partner.example/flotila', confirmed: true, created: mins(60 * 24 * 30), by: 'admin' },
  ],
}
// mockBranding checks a status page's branding like the server and turns
// uploads into their type, size and hash.
function mockBranding(old, b) {
  if (b.accent && !/^#[0-9a-fA-F]{6}$/.test(b.accent)) fail(422, `branding.accent "${b.accent}": a color as #rrggbb`)
  if ((b.links ?? []).length > 5) fail(422, 'branding.links: at most 5')
  for (const [i, l] of (b.links ?? []).entries()) if (!/^(https:\/\/.+|mailto:.+@.+)$/.test(l.url)) fail(422, `branding.links[${i}].url "${l.url}": an https or mailto URL`)
  const out = { ...b, theme: b.theme || 'auto', accent: b.accent?.toLowerCase() }
  for (const k of ['logo', 'favicon']) {
    const im = b[k]
    if (!im) continue
    if (im.url) { if (!/^https:\/\/./.test(im.url)) fail(422, `branding.${k}.url: an https URL`); out[k] = { url: im.url } }
    else if (im.data) {
      const type = im.data.slice(5, im.data.indexOf(';'))
      let h = 0
      for (let i = 0; i < im.data.length; i++) h = (h * 31 + im.data.charCodeAt(i)) >>> 0
      out[k] = { type, hash: h.toString(16).padStart(8, '0').repeat(2), size: Math.round((im.data.length - im.data.indexOf(',') - 1) * 3 / 4) }
    } else if (old?.[k]?.hash === im.hash) out[k] = old[k]
    else fail(422, `branding.${k}: no uploaded image ${im.hash} on this page; upload it again`)
  }
  return out
}
function uptimeMock(method, p, body, url) {
  let m
  if ((m = p.match(/^\/api\/status-pages\/([^/]+)\/subscribers(?:\/([^/]+))?$/))) {
    const list = (statusSubsMock[m[1]] ??= [])
    if (method === 'GET') return structuredClone(list)
    if (method === 'DELETE') { list.splice(list.findIndex((x) => x.id === m[2]), 1); return null }
    const now = new Date().toISOString(), id = Math.random().toString(16).slice(2, 14)
    if (body.webhook) {
      if (!/^https?:\/\/./.test(body.webhook)) fail(422, 'webhook: an http(s) URL')
      const sub = { id, kind: 'webhook', url: body.webhook, confirmed: true, created: now, by: 'admin' }
      list.push(sub)
      return { subscriber: sub, secret: Math.random().toString(16).slice(2).repeat(3).slice(0, 48) }
    }
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(body.email ?? '')) fail(422, 'email: an email address')
    const sub = list.find((x) => x.email === body.email.toLowerCase()) ?? { id, kind: 'email', email: body.email.toLowerCase(), confirmed: false, created: now, by: 'admin' }
    if (!list.includes(sub)) list.push(sub)
    return { subscriber: sub }
  }
  if ((m = p.match(/^\/api\/status-pages\/([^/]+)\/feed-token$/))) {
    const sp = statusPagesMock.find((x) => x.name === decodeURIComponent(m[1]))
    if (!sp) fail(404, 'not found')
    if (!sp.access || sp.access === 'public') fail(409, 'a public page needs no feed token')
    if (method === 'POST' || !statusFeedTokens[sp.name]) statusFeedTokens[sp.name] = Array.from({ length: 48 }, () => '0123456789abcdef'[Math.floor(Math.random() * 16)]).join('')
    const t = statusFeedTokens[sp.name], base = sp.domain ? `https://${sp.domain}` : `${location.origin}/status/${sp.name}`
    return { token: t, urls: Object.fromEntries(['feed.atom', 'feed.rss', 'status.json', 'embed', 'badge.svg'].map((k) => [k, `${base}/${k}?token=${t}`])) }
  }
  if ((m = p.match(/^\/api\/status-pages\/([^/]+)\/maintenance(?:\/([^/]+))?$/))) {
    const sp = statusPagesMock.find((x) => x.name === decodeURIComponent(m[1]))
    if (!sp) fail(404, 'not found')
    sp.maintenance ??= []
    if (method === 'DELETE') { sp.maintenance = sp.maintenance.filter((x) => x.id !== m[2]); return structuredClone(sp) }
    if (!body.title?.trim()) fail(422, 'title: 1 to 100 characters')
    if (!(Date.parse(body.until) > Date.parse(body.from))) fail(422, 'from and until: a window, until after from')
    sp.maintenance.push({ ...body, id: Math.random().toString(16).slice(2, 14), by: 'admin', created: new Date().toISOString() })
    sp.maintenance.sort((a, b) => Date.parse(a.from) - Date.parse(b.from))
    return structuredClone(sp)
  }
  if (p === '/api/checks') return checksMock.map((c) => checkView(c))
  if ((m = p.match(/^\/api\/checks\/([^/]+)(\/run)?$/))) {
    const id = decodeURIComponent(m[1])
    let c = checksMock.find((x) => x.id === id)
    if (m[2]) {
      if (!c) fail(404, 'not found')
      const r = c.recent.at(-1)?.ok !== false ? { time: new Date().toISOString(), ok: true, ms: c.type === 'dns' ? 18 : 120, ...(c.type === 'http' ? { code: 200 } : {}) } : { time: new Date().toISOString(), ok: false, ms: 5000, error: c.recent.at(-1).error }
      c.recent.push(r); c.recent.shift(); return r
    }
    if (method === 'GET') { if (!c) fail(404, 'not found'); return checkView(c, true) }
    if (method === 'DELETE') {
      if (statusPagesMock.some((sp) => sp.components.some((x) => x.check === id))) fail(409, 'status page shop shows this check; remove it there first')
      checksMock.splice(checksMock.indexOf(c), 1); return null
    }
    if (body?.cert_expiry_days !== undefined && !(body.cert_expiry_days >= 0 && body.cert_expiry_days <= 365)) fail(422, 'cert_expiry_days: 0 (off) to 365')
    const [project, name] = id.split('--')
    if (!c) { c = { id, project, name, created_by: 'admin', created: new Date().toISOString(), recent: [], days: [], hours: [] }; checksMock.push(c) }
    if (body?.type === 'dns') {
      if (!/^[A-Za-z0-9_.-]+$/.test(body.target ?? '')) fail(422, 'target: a DNS name, e.g. example.com')
      if ((body.locations ?? []).some((l) => l.startsWith('edge'))) fail(422, 'locations: dns checks and json assertions run from the control plane only')
      body.dns = { record: 'A', match: 'any', ...body.dns }
      if (!['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'NS'].includes(body.dns.record)) fail(422, 'dns.record: A, AAAA, CNAME, MX, TXT, NS')
      if (body.dns.resolver && !body.dns.resolver.includes(':')) body.dns.resolver += ':53'
      if (!body.dns.resolver) delete body.dns.resolver
      if (!body.dns.values?.length) delete body.dns.values
    }
    if ((body?.json ?? []).length > 5) fail(422, 'json: at most 5 assertions')
    if ((body?.json ?? []).length && (body.locations ?? []).some((l) => l.startsWith('edge'))) fail(422, 'locations: dns checks and json assertions run from the control plane only')
    if (body && !body.json?.length) delete body.json
    if (body?.type !== 'dns') delete c.dns
    if (body?.type === 'http-steps') {
      if (!body.steps?.length || body.steps.length > 10) fail(422, 'steps: 1 to 10')
      if ((body.locations ?? []).some((l) => l.startsWith('edge'))) fail(422, 'locations: dns and http-steps checks and json assertions run from the control plane only')
      // Secret values are write-only: the demo keeps none of them.
      body.steps = body.steps.map((st) => ({ ...st, method: st.method || 'GET', expect_status: st.expect_status || '200-399', body: st.body_secret ? undefined : st.body || undefined,
        headers: (st.headers ?? []).map((h) => (h.secret ? { name: h.name, secret: true } : h)) }))
      body.target = body.steps[0].url
    } else delete c.steps
    if (!body?.json) delete c.json
    if (body?.locations?.length === 1 && body.locations[0] === 'control-plane') body.locations = []
    Object.assign(c, { type: 'http', ...body })
    if (!/^https:/.test(c.target ?? '') || (c.type !== 'http' && c.type !== 'http-steps')) { delete c.cert_expiry_days; delete c.ignore_tls } else c.cert_expiry_days ??= 14
    if (c.type === 'heartbeat' && (!c.token || url?.searchParams.get('rotate_token') === 'true')) c.token = Math.random().toString(16).slice(2).padEnd(36, '0')
    return checkView(c)
  }
  if (p === '/api/status-pages') return structuredClone(statusPagesMock)
  if ((m = p.match(/^\/api\/status-pages\/([^/]+)(?:\/incidents(?:\/([^/]+))?)?$/))) {
    const name = decodeURIComponent(m[1])
    let sp = statusPagesMock.find((x) => x.name === name)
    const now = new Date().toISOString()
    if (p.includes('/incidents')) {
      if (!sp) fail(404, 'not found')
      if (!m[2]) {
        sp.incidents.unshift({ id: Math.random().toString(16).slice(2, 14), title: body.title, impact: body.impact, components: body.components, status: body.status, created: now,
          ...(body.status === 'resolved' ? { resolved: now } : {}), updates: [{ time: now, status: body.status, message: body.message, by: 'admin' }] })
        return structuredClone(sp)
      }
      const i = sp.incidents.findIndex((x) => x.id === m[2])
      if (i < 0) fail(404, 'not found')
      if (method === 'DELETE') { sp.incidents.splice(i, 1); return structuredClone(sp) }
      const inc = sp.incidents[i]
      inc.status = body.status
      inc.updates.unshift({ time: now, status: body.status, message: body.message, by: 'admin' })
      if (body.status === 'resolved') inc.resolved = now; else delete inc.resolved
      return structuredClone(sp)
    }
    if (method === 'GET') { if (!sp) fail(404, 'not found'); return structuredClone(sp) }
    if (method === 'DELETE') { statusPagesMock.splice(statusPagesMock.indexOf(sp), 1); return null }
    if (body.branding) body.branding = mockBranding(sp?.branding, body.branding)
    if ((body.embed_origins ?? []).length > 10) fail(422, 'embed_origins: at most 10')
    for (const [i, o] of (body.embed_origins ?? []).entries()) if (!/^https:\/\/(\*\.)?[a-z0-9.-]+(:\d+)?\/?$/i.test(o)) fail(422, `embed_origins[${i}] "${o}": an https origin like https://example.com`)
    if (body.embed_origins) body.embed_origins = [...new Set(body.embed_origins.map((o) => o.replace(/\/$/, '').toLowerCase()))].sort()
    if (!body.embed_origins?.length) delete body.embed_origins
    body.access ||= 'public'
    if (!['public', 'password', 'sign_in'].includes(body.access)) fail(422, 'access: one of public, password, sign_in')
    if (body.password && body.access !== 'password') fail(422, 'password: only with access password')
    if (body.password && (body.password.length < 8 || body.password.length > 72)) fail(422, 'password: 8 to 72 bytes')
    if (body.access === 'password' && !body.password && sp?.access !== 'password') fail(422, 'password: set one for access password')
    delete body.password // never stored nor returned
    if (body.access !== 'sign_in' || !(body.sign_in?.teams?.length || body.sign_in?.users?.length)) delete body.sign_in
    if (body.access === 'public') delete statusFeedTokens[name]
    else statusFeedTokens[name] ??= Math.random().toString(16).slice(2).repeat(4).slice(0, 48)
    if (!sp) { sp = { name, incidents: [] }; statusPagesMock.push(sp) }
    Object.assign(sp, { branding: undefined, embed_origins: undefined, sign_in: undefined }, body)
    return structuredClone(sp)
  }
  fail(404, 'not found')
}

let recordingDays = 30
function mockRecordings() {
  const now = Date.now(), at = (h) => new Date(now - h * 3600e3).toISOString()
  const id = (h, x) => `${Math.floor((now - h * 3600e3) / 1000)}-${x.repeat(16).slice(0, 16)}`
  return [
    { id: id(0.4, 'a1'), time: at(0.4), user: 'admin', project: 'shop', target: 'shop--production--api', duration_s: 74, detail: 'terminal in allocation 4f2a91c0 for 1m14s, 3.2 KB out, 41 B in; recorded; exit code 0' },
    { id: id(5, 'b2'), time: at(5), user: 'jana', project: 'shop', target: 'shop--staging--web', duration_s: 312, detail: 'terminal in allocation 9c03e1aa for 5m12s, 18.4 KB out, 220 B in; recorded; exit code 0' },
    { id: id(8, 'c3'), time: at(8), user: 'jana', project: 'shop', target: 'shop--production--api', duration_s: 2, detail: 'download /app/logs from allocation 4f2a91c0: 1.8 MB; recorded' },
    { id: '', time: at(30), user: 'marek', project: 'blog', target: 'blog--production--ghost', duration_s: 41, detail: 'terminal in allocation 77d0b2f1 for 41s; not recorded (central logs are not running); exit code 0' },
  ]
}
function mockCast(r) {
  const lines = [JSON.stringify({ version: 2, width: 90, height: 18, timestamp: Math.floor(Date.parse(r.time) / 1000), title: `${r.user} in ${r.target}` })]
  let t = 0.3
  const o = (s, d = 0.05) => { t += d; lines.push(JSON.stringify([+t.toFixed(3), 'o', s])) }
  const typed = (cmd, out) => {
    for (const ch of cmd) { t += 0.12; lines.push(JSON.stringify([+t.toFixed(3), 'i', ch])); o(ch, 0.01) }
    t += 0.3; lines.push(JSON.stringify([+t.toFixed(3), 'i', '\r'])); o('\r\n' + out + '\r\n', 0.2); o('\x1b[1;32mapp@4f2a91c0\x1b[0m:\x1b[1;34m/app\x1b[0m$ ', 0.05)
  }
  o('\x1b[1;32mapp@4f2a91c0\x1b[0m:\x1b[1;34m/app\x1b[0m$ ')
  typed('ls', 'Dockerfile  bin  config  node_modules  package.json  server.js')
  typed('node -e "console.log(process.version)"', 'v22.11.0')
  typed('exit', 'exit')
  return lines.join('\n') + '\n'
}

export function mockSocket(url) {
  // Parse by hand: in the demo the page origin may be data: or file:.
  const [, kind = 'apps', rawId = 'app'] = url.match(/\/api\/(apps|addons)\/([^/?]+)\/exec/) ?? []
  const id = decodeURIComponent(rawId)
  const host = decodeURIComponent(url.match(/[?&]alloc=([^&]+)/)?.[1] ?? 'a1b2c3d4')
  const isDb = kind === 'addons'
  const enc = new TextEncoder()
  const s = { readyState: 0, binaryType: 'arraybuffer', onopen: null, onmessage: null, onclose: null }
  const out = (t) => s.readyState === 1 && s.onmessage?.({ data: enc.encode(t).buffer })
  const prompt = () => out(`\x1b[1;32m${isDb ? 'postgres' : 'app'}@${host}\x1b[0m:\x1b[1;34m${isDb ? '/' : '/app'}\x1b[0m$ `)
  const files = isDb ? 'bin  data  etc  tmp  usr  var' : 'Dockerfile  bin  config  node_modules  package.json  public  server.js'
  const cmds = {
    help: () => 'Demo shell. Try: ls, pwd, whoami, env, ps, df -h, uname -a, date, clear, exit',
    ls: () => files, pwd: () => (isDb ? '/' : '/app'), whoami: () => (isDb ? 'postgres' : 'app'),
    'uname -a': () => `Linux ${host} 6.8.0-flotila #1 SMP x86_64 GNU/Linux`,
    date: () => new Date().toUTCString(),
    env: () => (isDb ? 'PGDATA=/var/lib/postgresql/data\nPOSTGRES_DB=main\nHOSTNAME=' + host
      : `NODE_ENV=production\nPORT=8080\nDATABASE_URL=postgres://app:••••••@db.internal:5432/main\nFLOTILA_APP=${id}\nHOSTNAME=${host}`).replace(/\n/g, '\r\n'),
    ps: () => (isDb ? '  PID USER     COMMAND\n    1 postgres postgres\n   42 postgres postgres: checkpointer\n   43 postgres postgres: walwriter\n   88 postgres sh'
      : '  PID USER     COMMAND\n    1 app      node server.js\n   27 app      sh').replace(/\n/g, '\r\n'),
    'df -h': () => 'Filesystem  Size  Used Avail Use% Mounted on\r\noverlay      40G   12G   28G  31% /\r\n/dev/vdb     20G  3.1G   17G  16% /data',
  }
  let line = ''
  s.send = (d) => {
    if (typeof d === 'string') return // resize and other control messages
    for (const ch of new TextDecoder().decode(d)) {
      if (ch === '\r' || ch === '\n') {
        const c = line.trim(); line = ''
        out('\r\n')
        if (c === 'exit') { s.onmessage?.({ data: JSON.stringify({ exit: 0 }) }); s.close(1000); return }
        if (c === 'clear') { out('\x1b[2J\x1b[H'); prompt(); continue }
        if (c) out((cmds[c] ? cmds[c]() : `sh: ${c.split(' ')[0]}: not found in the demo (try help)`) + '\r\n')
        prompt()
      } else if (ch === '\x7f') { if (line) { line = line.slice(0, -1); out('\b \b') } }
      else if (ch === '\x03') { line = ''; out('^C\r\n'); prompt() }
      else if (ch >= ' ') { line += ch; out(ch) }
    }
  }
  s.close = (code = 1000) => {
    if (s.readyState >= 2) return
    s.readyState = 3
    setTimeout(() => s.onclose?.({ code }), 0)
  }
  setTimeout(() => {
    s.readyState = 1; s.onopen?.()
    s.onmessage?.({ data: JSON.stringify({ recording: `${Math.floor(Date.now() / 1000)}-0123456789abcdef` }) })
    out('\x1b[2mThis is a demo shell; nothing runs for real. Type help.\x1b[0m\r\n')
    prompt()
  }, 400)
  return s
}

// ---- backups: daily snapshots, and a restore that plays out over ~12 s ----
const restores = {}
// Pinned backups per database or app: retention keeps them. A pinned
// "Back up now" waits a few seconds, then its newest snapshot is pinned.
const pinMaxOf = (id) => projects.find((x) => x.name === id.split('--')[0])?.backups?.max_pinned || 10
const pinState = {}
function pinsOf(id) {
  if (!pinState[id]) {
    pinState[id] = { pins: [], pending: [] }
    if (id === 'shop--production--main') {
      const s = snapshotsOf(id, false)[5]
      pinState[id].pins.push({ snapshot: s.id, note: 'Before the orders table split (v2.4 migration); keep until the audit closes', by: 'ana', at: new Date(new Date(s.time).getTime() + 3600e3).toISOString() })
    }
  }
  const st = pinState[id]
  for (const q of [...st.pending]) {
    if (Date.now() - new Date(q.at).getTime() < 6000) continue
    st.pending.splice(st.pending.indexOf(q), 1)
    const s = snapshotsOf(id, false)[0]
    if (!st.pins.some((x) => x.snapshot === s.id && !x.repo)) st.pins.push({ snapshot: s.id, note: q.note, by: q.by, at: new Date().toISOString() })
  }
  return st
}
function snapshotsOf(id, isApp) {
  let h = 0
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0
  const hex = (n) => ((h ^ (n * 2654435761)) >>> 0).toString(16).padStart(8, '0')
  const day = new Date(); day.setUTCHours(isApp ? 4 : 3, 0, 7, 0)
  if (day > Date.now()) day.setUTCDate(day.getUTCDate() - 1)
  return Array.from({ length: 7 }, (_, i) => {
    const t = new Date(day.getTime() - i * 864e5 + (h % 50) * 1000)
    const sid = hex(i + 1) + hex(i + 11) + hex(i + 21) + hex(i + 31)
    return { id: sid, short_id: sid.slice(0, 8), time: t.toISOString(), tags: [id], node: isApp ? 'node-2' : undefined }
  })
}
function mockBackupTables(kind, database) {
  const names = database ? ['authors', 'comments', 'posts'] : ['customers', 'order_items', 'orders', 'products', 'schema_migrations', 'sessions', 'users']
  return kind === 'postgres' ? [...names.map((n) => 'public.' + n), ...(database ? [] : ['billing.invoices', 'billing.payments'])].sort() : names
}
function restoreView(r) {
  const s = (Date.now() - r.started) / 1000
  const steps = [
    [1, '── fetch stdout', 'restoring snapshot ' + r.snapshot.slice(0, 8) + ' of ' + r.target],
    [3, '', 'repository 7c1e2f opened (version 2, compression level auto)'],
    [5, '', r.kind === 'apps' ? 'restoring 1,284 files (212.6 MiB) to /srv/ghost/content' : 'downloading dump.sql.zst (48.3 MiB)'],
    ...(r.tables ? [[8, '── restore stdout', `flotila: restoring tables ${r.tables.map((x) => x.table).join(', ')} of ${r.snapshot.slice(0, 8)}`],
      ...r.tables.map((x, i) => [9 + i * 0.3, '', `flotila: table ${x.table} as ${x.as}: ${1200 + i * 317} rows`])]
      : [[8, '── restore stdout', r.kind === 'apps' ? 'removed 3 files not in the snapshot' : 'DROP TABLE … CREATE TABLE … COPY 184213']]),
    [11, '', 'done in ' + (r.kind === 'apps' ? '9.4s' : '10.2s')],
  ]
  const logs = steps.filter(([t]) => s >= t).flatMap(([, h, l]) => (h ? [h, l] : [l])).join('\n')
  return { id: r.id, snapshot: r.snapshot, status: s < 1 ? 'queued' : s < 12 ? 'running' : 'succeeded', logs, ...(r.tables ? { tables: r.tables.map((x) => x.table) } : {}) }
}

// ---- the event log and project webhooks ----
const evLog = (() => {
  const out = []
  const add = (minsBack, e) => out.push({ time: new Date(Date.now() - minsBack * 6e4).toISOString(), ...e })
  const audit = (m, user, method, path, status, project, name, detail = 'via session', changes) => add(m, { type: 'audit', user, method, path, status, project, name, detail, ...(changes ? { changes } : {}) })
  for (let d = 2; d >= 0; d--) {
    const b = d * 1440
    audit(b + 700, 'peter', 'PATCH', '/api/apps/shop--staging--web', 200, 'shop', 'shop--staging--web', 'via session', [
      { path: 'services[web].memory_mb', kind: 'changed', from: '256', to: '512' },
      { path: 'env.STRIPE_KEY', kind: 'changed', to: '(changed)' },
      { path: 'env.FEATURE_CHECKOUT', kind: 'added', to: '(set)' },
    ])
    add(b + 698, { type: 'build_succeeded', project: 'shop', name: 'shop--staging--web', detail: 'build 20261212-101500-a1b2 of main' })
    add(b + 690, { type: 'deploy_succeeded', project: 'shop', name: 'shop--staging--web', detail: 'version 41 is live' })
    audit(b + 520, 'eva', 'PUT', '/api/apps/shop--production--api', 200, 'shop', 'shop--production--api', 'via token', [
      { path: 'image', kind: 'changed', from: 'ghcr.io/acme/api:2.3.0', to: 'ghcr.io/acme/api:2.4.0' },
      { path: 'services[api].count', kind: 'changed', from: '2', to: '3' },
    ])
    audit(b + 500, 'peter', 'PUT', '/api/addons/shop--production--orders', 200, 'shop', 'shop--production--orders', 'via session', [
      { path: 'backup.schedule', kind: 'changed', from: '0 3 * * *', to: '0 */6 * * *' },
      { path: 'memory_mb', kind: 'changed', from: '512', to: '1024' },
    ])
    add(b + 515, { type: 'deploy_failed', project: 'shop', name: 'shop--production--api', detail: 'version 12: Failed due to unhealthy allocations - rolling back to job version 11' })
    add(b + 470, { type: 'crash_loop', project: 'analytics', name: 'analytics--production--plausible', detail: 'plausible restarted 4 times in 10 min', rule: 'crash_loop' })
    add(b + 440, { type: 'crash_loop', project: 'analytics', name: 'analytics--production--plausible', detail: 'plausible restarted 4 times in 10 min', rule: 'crash_loop', resolved: true })
    audit(b + 300, 'marek', 'DELETE', '/api/apps/blog--production--ghost', 403, 'blog', 'blog--production--ghost')
    add(b + 240, { type: 'rollout_succeeded', project: 'sites', name: 'rollout r-7f3a', detail: '4 apps: ghost 5.116 → 6.0' })
    add(b + 200, { type: 'update_available', project: 'blog', name: 'blog--production--ghost', detail: 'ghost:6-alpine → ghost:6.1-alpine (watch ghost)' })
    add(b + 260, { type: 'vulnerabilities_found', project: 'shop', name: 'shop--production--web', detail: '1 new critical vulnerability in ghcr.io/acme/shop:1.14.2: CVE-2024-45337' })
    add(b + 120, { type: 'backup_failed', project: 'shop', name: 'shop--production--orders', detail: 'the scheduled backup did not finish; see job flotila-backup-shop--production--orders/periodic-1765' })
    audit(b + 60, 'peter', 'LOGIN', '/api/login', 200, '', '', 'password sign-in')
  }
  add(3 * 1440, { type: 'network_isolation_changed', user: 'peter', name: 'network-isolation', detail: 'network isolation: mode audit, trusted jobs monitoring/prometheus' })
  add(2 * 1440 + 30, { type: 'hardening_changed', user: 'peter', name: 'hardening', detail: 'root token break_glass, admin allowlist 203.0.113.0/24' })
  add(1440 + 15, { type: 'root_token_used', user: 'root', name: 'root', detail: 'the root token was used from 198.51.100.23 (GET /api/me): SSO provider down, ticket OPS-4711' })
  audit(1440 + 12, 'root', 'PUT', '/api/sso/providers/okta', 200, '', '', 'via root; break glass: SSO provider down, ticket OPS-4711')
  out.sort((a, b) => a.time.localeCompare(b.time))
  // Alerts of shop firing for days, older than the rest (the TV mode's
  // strip, #873); numbered below it so the other events keep their numbers.
  const firing = [
    { time: new Date(Date.now() - (3 * 1440 + 200) * 6e4).toISOString(), type: 'latency_high', project: 'shop', name: 'shop--production--api', rule: 'latency_high', alert: 'latency_high/shop--production--api/api', detail: 'p95 latency 1.84 s, over 1 s for 5 min' },
    { time: new Date(Date.now() - (3 * 1440 + 150) * 6e4).toISOString(), type: 'cert_expiring', project: 'shop', name: 'shop--production--web', rule: 'cert_expiring', alert: 'cert_expiring/shop.example.com', detail: 'the certificate of shop.example.com expires in 9 days' },
  ]
  return [...firing.map((e, i) => ({ seq: 4200 - firing.length + i + 1, ...e })), ...out.map((e, i) => ({ seq: 4200 + i + 1, ...e }))]
})()

const hooksMock = [
  { id: 'shop--ci', project: 'shop', name: 'ci', url: 'https://ci.example.com/hooks/flotila', events: ['deploy_succeeded', 'deploy_failed', 'build_failed'],
    paused: false, created_by: 'peter', created: new Date(Date.now() - 20 * 864e5).toISOString(), cursor: 0, failing: false, attempts: 0 },
  { id: 'shop--audit-sink', project: 'shop', name: 'audit-sink', url: 'https://siem.example.com/ingest/flotila?source=prod', events: ['audit'],
    paused: false, created_by: 'peter', created: new Date(Date.now() - 4 * 864e5).toISOString(), cursor: 0, failing: true, attempts: 3,
    next_attempt: new Date(Date.now() + 4 * 6e4).toISOString() },
]
for (const h of hooksMock) {
  const mine = evLog.filter((e) => e.project === h.project && (!h.events.length || h.events.includes(e.type))).slice(-6).reverse()
  h.recent = mine.map((e, i) => h.failing && i === 0
    ? { seq: e.seq, type: e.type, time: new Date(Date.now() - 6e4).toISOString(), attempt: 3, status: 502, error: 'HTTP 502 Bad Gateway', duration_ms: 841 }
    : { seq: e.seq, type: e.type, time: e.time, attempt: 1, status: 200, duration_ms: 90 + (e.seq % 7) * 23 })
  h.cursor = h.failing ? mine[1]?.seq ?? 0 : mine[0]?.seq ?? 0
}

// ?mock&notify (#800): the desktop notifier runs, and the event log gets a
// build or deploy of yours now and then to show it.
const notifyDemo = typeof location !== 'undefined' && new URLSearchParams(location.search).has('notify')
let notifyDemoN = 0
function eventsMock(method, p, body, url) {
  const q = url.searchParams
  if (p === '/api/events') {
    const types = q.get('type')?.split(',').filter(Boolean)
    const project = q.get('project')
    const field = q.get('field')?.toLowerCase(), name = q.get('name')
    const keep = (e) => (!project || e.project === project) && (!types || types.includes(e.type) || (types.includes('alerts') && e.rule && !e.type.startsWith('incident_'))) && (!name || e.name === name) &&
      (!field || (e.changes ?? []).some((c) => c.path.toLowerCase().includes(field)))
    const limit = +(q.get('limit') || 100)
    if (q.has('after') && notifyDemo && types?.includes('deploy_succeeded') && notifyDemoN++ % 2 === 1) {
      const kinds = [['build_succeeded', 'build 20261226-101500-ab12 of main'], ['deploy_succeeded', 'version 8 is healthy'], ['build_failed', 'build 20261226-102000-cd34 of main: npm ci exited 1'], ['deploy_failed', 'version 9 failed its checks and was rolled back (version 8): GET /healthz 500']]
      const [type, detail] = kinds[(notifyDemoN >> 1) % kinds.length]
      evLog.push({ seq: evLog.length + 4201, time: new Date().toISOString(), type, project: 'shop', name: 'shop--staging--web', detail, user: me.name })
    }
    if (q.has('after')) {
      if (Math.random() < 0.3) { // something happens while you watch
        const n = evLog.length + 4201
        evLog.push({ seq: n, time: new Date().toISOString(), type: 'audit', user: 'eva', method: 'PATCH', path: '/api/apps/shop--staging--web', status: 200, project: 'shop', name: 'shop--staging--web', detail: 'via token' })
      }
      const after = +q.get('after')
      const evs = evLog.filter((e) => e.seq > after)
      return { events: evs.filter(keep).slice(0, limit), next: evs.at(-1)?.seq ?? after }
    }
    const before = +(q.get('before') || 0)
    const evs = evLog.filter((e) => !before || e.seq < before).reverse().filter(keep)
    const page = evs.slice(0, limit)
    const next = evs.length > limit ? page.at(-1).seq : 0
    return { events: page, next, ...(before ? {} : { latest: evLog.at(-1).seq }) }
  }
  let m
  if ((m = p.match(/^\/api\/projects\/([^/]+)\/webhooks(?:\/([^/]+))?(\/test)?$/))) {
    const project = decodeURIComponent(m[1]), name = m[2] && decodeURIComponent(m[2])
    if (!name) return structuredClone(hooksMock.filter((h) => h.project === project))
    let h = hooksMock.find((x) => x.project === project && x.name === name)
    if (method === 'GET') return h ? structuredClone(h) : fail(404, `webhook "${name}" not found`)
    if (method === 'DELETE') { if (!h) fail(404, `webhook "${name}" not found`); hooksMock.splice(hooksMock.indexOf(h), 1); return null }
    if (m[3]) {
      if (!h) fail(404, `webhook "${name}" not found`)
      const d = { seq: 0, type: 'test', time: new Date().toISOString(), attempt: 1, status: 200, duration_ms: 112, test: true }
      h.recent.unshift(d)
      return d
    }
    const secret = () => 'whsec_' + Array.from({ length: 32 }, () => 'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'[Math.floor(Math.random() * 56)]).join('')
    if (body?.url !== undefined && !/^https?:\/\/\S+$/.test(body.url)) fail(422, 'url: an http(s) URL')
    let shown
    if (!h) {
      if (!body?.url) fail(422, 'url: an http(s) URL')
      h = { id: `${project}--${name}`, project, name, url: '', events: [], paused: false, created_by: me.name, created: new Date().toISOString(), cursor: evLog.at(-1).seq, failing: false, attempts: 0, recent: [] }
      hooksMock.push(h); shown = secret()
    } else if (body?.rotate_secret) shown = secret()
    if (body?.url !== undefined) h.url = body.url
    if (body?.events) h.events = body.events
    if (body?.paused !== undefined) h.paused = body.paused
    return { ...structuredClone(h), ...(shown ? { secret: shown } : {}) }
  }
}

// ---- MCP: tools/list for the Account page ----
function mcpMock(body) {
  const ro = (name, description) => ({ name, description, annotations: { readOnlyHint: true } })
  const rw = (name, description) => ({ name, description, annotations: { readOnlyHint: false } })
  const tools = [ro('whoami', 'The user of this token'), ro('list_projects', 'Projects'), ro('list_apps', 'Apps'), ro('get_app', 'An app'),
    ro('app_status', 'Instances and deployment'), ro('app_explain', 'Why a deploy failed'), ro('app_traffic', 'Traffic through the edge'), ro('app_logs', 'Recent output'), ro('search_logs', 'Central logs'), ro('app_metrics', 'CPU and memory'),
    ro('list_addons', 'Databases'), ro('list_events', 'The event log'), ro('env_keys', 'Env variable names'),
    ...(me.role !== 'viewer' ? [ro('addon_schema', 'Database schema'), rw('deploy', 'Deploy an image or build'), rw('rollback', 'An earlier build'), rw('set_env', 'Set env variables')] : [])]
  if (body?.method === 'tools/list') return { jsonrpc: '2.0', id: body.id, result: { tools } }
  return { jsonrpc: '2.0', id: body?.id ?? null, error: { code: -32601, message: 'mock: tools/list only' } }
}

// ---- the Edge page ----
const edgeSettingsMock = { acme_email: 'ops@example.com', acme_staging: false, dns_provider: 'cloudflare', dns_zones: ['firma.sk=route53'],
  wildcards: ['*.apps.example.com'], trusted_proxies: '', client_ip_headers: '', custom_storage: false, unknown_app_page: true, access_log: true,
  crowdsec: true, status_domains: ['status.example.com'], secrets: ['AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY', 'CF_API_TOKEN', 'CROWDSEC_API_KEY'] }
let edgeGeoMock = { geo: true, geo_db_month: '2026-12', geo_db_url: 'https://download.db-ip.com/free/dbip-country-lite-2026-12.mmdb.gz', geo_db_sha256: '6f1ed002ab5595859014ebf0951522d9a9c3aa1e6d2e4f9c6e0d9a1f5c3b7e21' }
function edgeMock(method, p, body) {
  const now = Date.now()
  if (p === '/api/edge') {
    return { installed: true, image: 'ghcr.io/pipozzz/flotila-caddy:2.11-8', image_version: '2.11-8', job_version: 14, status: 'running', https_port: 443,
      settings: structuredClone(edgeSettingsMock), geo: structuredClone(edgeGeoMock),
      nodes: [
        { id: 'n1', name: 'edge-1', address: '10.0.0.11', public_ip: '203.0.113.11', status: 'ready', healthy: true, alloc: '7c1e2f90-aa', alloc_status: 'running', job_version: 14, started: new Date(now - 6 * 864e5).toISOString(), restarts: 0, last_event: 'Task started by client', last_event_at: new Date(now - 6 * 864e5).toISOString() },
        { id: 'n2', name: 'edge-2', address: '10.0.0.12', public_ip: '203.0.113.12', status: 'ready', healthy: true, alloc: '91b0d4e2-bb', alloc_status: 'running', job_version: 14, started: new Date(now - 2 * 864e5).toISOString(), restarts: 1, last_event: 'Template re-rendered', last_event_at: new Date(now - 40 * 6e4).toISOString() },
        { id: 'n3', name: 'node-3', address: '10.0.0.13', public_ip: '', status: 'down', healthy: false, reason: 'node down', alloc: '', job_version: 0, restarts: 0 },
      ] }
  }
  if (p === '/api/edge/routes') {
    const routes = []
    for (const a of apps) for (const s of a.services) {
      if (s.tcp_port || s.udp_port) continue
      for (const d of a.domains.filter((x) => x === a.domains[0] || s.name === 'web' || s.name === a.services[0].name)) {
        if (routes.some((r) => r.domain === d)) continue
        routes.push({ domain: d, kind: 'app', app: a.id, project: a.project, environment: a.environment, service: s.name, port: s.port, running: s.running, count: s.count,
          ...(d.endsWith('.apps.example.com') ? { wildcard: '*.apps.example.com' } : {}), ...(a.id === 'shop--staging--web' ? { allow_ips: 2, basic_auth_users: 1, waf: 'detect/2' } : {}), ...(a.id === 'analytics--production--plausible' ? { sign_in: true } : {}), ...(a.id === 'shop--production--api' ? { client_auth: 'require', client_cas: 2, geo: 'deny BY RU' } : {}), ...(a.id === 'shop--production--web' ? { rate_limit: '100/1m', rate_limited_1h: 37, waf: 'block/1', headers: 8, security_headers: true, cors: ['https://shop.example.com', 'https://*.partners.example.com'], limits: { max_body: '25MB', read_timeout: '2m' }, cache: { enabled: true, ttl: '10m', exclude: ['/cart/*', '/account/*'] },
            redirects: [{ from: '/blog/*', to: 'https://blog.example.com/{path}', code: 301 }, { from: '/sale', to: '/collections/winter', code: 302 }], rewrites: [{ from: '/v1/*', to: '/api/v1/{path}' }] } : {}) })
      }
      break
    }
    // A path on a shared domain (shop--staging--api's spec).
    routes.push({ domain: 'staging.shop.example.com', path: '/api', strip_prefix: true, kind: 'app', app: 'shop--staging--api', project: 'shop', environment: 'staging', service: 'api', port: 3000, running: 0, count: 1 })
    routes.push({ domain: 'shop.example.org', kind: 'redirect', app: 'shop--production--web', project: 'shop', environment: 'production', service: 'web', target: 'shop.example.com', running: 3, count: 3 })
    routes.push({ domain: 'status.example.com', kind: 'status', project: 'shop', target: 'shop', running: 0, count: 0 })
    routes.sort((a, b) => a.domain.localeCompare(b.domain) || (a.path ?? '').localeCompare(b.path ?? ''))
    return { routes, tcp: [
      { port: 10478, protocol: 'tcp', app: 'shop--production--web', project: 'shop', environment: 'production', service: 'turn', target_port: 3478, running: 1, count: 1 },
      { port: 10479, protocol: 'udp', app: 'shop--production--web', project: 'shop', environment: 'production', service: 'turn', target_port: 3478, running: 1, count: 1 },
      { port: 10883, protocol: 'tcp', app: 'shop--production--web', project: 'shop', environment: 'production', service: 'mqtt', target_port: 1883, allow_ips: 1, running: 1, count: 1 }] }
  }
  if (p === '/api/edge/certificates') {
    const r = edgeMock('GET', '/api/edge/routes')
    const day = 864e5
    return { checked: new Date().toISOString(), node: 'edge-1', certificates: [...new Set(r.routes.map((x) => x.domain))].map((d, i) => {
      if (d === 'pr-412.shop.example.com') return { domain: d, status: 'missing', days_left: 0, error: 'remote error: tls: internal error', acme_error: 'could not get certificate from issuer: HTTP 400 urn:ietf:params:acme:error:dns - DNS problem: NXDOMAIN looking up A for pr-412.shop.example.com', acme_error_at: new Date(now - 12 * 6e4).toISOString() }
      const up = Object.values(certsMock).flat().find((c) => c.domains.includes(d))
      if (up) { const v = certView(up); return { domain: d, status: v.status, source: 'uploaded', certificate_id: up.id, fingerprint: up.fingerprint, issuer: up.issuer, subject: up.subject, not_after: up.not_after, days_left: v.days_left } }
      const left = d === 'stats.example.com' ? 9 : 30 + ((i * 17) % 55)
      return { domain: d, status: left < 14 ? 'expiring' : 'ok', source: 'acme', issuer: d.endsWith('apps.example.com') ? 'E6' : 'R11', subject: d, not_after: new Date(now + left * day).toISOString(), days_left: left }
    }) }
  }
  if (p === '/api/edge/settings' && method === 'PUT') {
    for (const k of ['acme_email', 'trusted_proxies', 'client_ip_headers']) if (body?.[k] !== undefined) edgeSettingsMock[k] = body[k].trim()
    if (body?.access_log !== undefined) edgeSettingsMock.access_log = !!body.access_log
    if (body?.geo_db === 'dbip') edgeGeoMock = { geo: true, geo_db_month: '2026-12', geo_db_url: 'https://download.db-ip.com/free/dbip-country-lite-2026-12.mmdb.gz', geo_db_sha256: '6f1ed002ab5595859014ebf0951522d9a9c3aa1e6d2e4f9c6e0d9a1f5c3b7e21' }
    if (body?.geo_db_url !== undefined) {
      const url = body.geo_db_url.trim()
      if (url && !/^[0-9a-f]{64}$/.test(body.geo_db_sha256 ?? '')) fail(422, 'geo_db_sha256: the file\'s SHA-256 (64 hex characters)')
      edgeGeoMock = url ? { geo: true, geo_db_url: url, geo_db_sha256: body.geo_db_sha256 } : { geo: false, geo_db_url: '', geo_db_sha256: '' }
    }
    if (/\bcdn\b/.test(edgeSettingsMock.trusted_proxies)) fail(422, 'trusted_proxies: "cdn" is not an IP, CIDR range or private_ranges')
    return structuredClone(edgeSettingsMock)
  }
}

// ---- image scanning ----
let scanSettingsMock = { enabled: true, image: '', rescan_hours: 24, block_severity: 'CRITICAL', ignore_unfixed: false }
const scanRequested = new Set()
const vuln = (id, severity, pkg, installed, fixed, title) => ({ id, severity, package: pkg, installed, fixed, target: 'ghcr.io/acme/shop:1.14.2 (debian 12.8)', title })
const scanResults = {
  'ghcr.io/acme/shop:1.14.2': { counts: { CRITICAL: 1, HIGH: 3, MEDIUM: 11, LOW: 24 }, hours: 5, vulns: [
    vuln('CVE-2024-45337', 'CRITICAL', 'golang.org/x/crypto', 'v0.26.0', '0.31.0', 'golang.org/x/crypto/ssh: Misuse of ServerConfig.PublicKeyCallback may cause authorization bypass'),
    vuln('CVE-2024-6119', 'HIGH', 'openssl', '3.0.13-1~deb12u1', '3.0.14-1~deb12u2', 'openssl: Possible denial of service in X.509 name checks'),
    vuln('CVE-2024-45491', 'HIGH', 'libexpat1', '2.5.0-1', '2.5.0-1+deb12u1', 'libexpat: Integer Overflow or Wraparound'),
    vuln('CVE-2023-52425', 'HIGH', 'libexpat1', '2.5.0-1', '', 'expat: parsing large tokens can trigger a denial of service'),
    vuln('CVE-2024-2511', 'MEDIUM', 'openssl', '3.0.13-1~deb12u1', '3.0.14-1~deb12u1', 'openssl: Unbounded memory growth with session handling in TLSv1.3'),
    vuln('CVE-2023-50495', 'MEDIUM', 'ncurses-base', '6.4-4', '', 'ncurses: segmentation fault via _nc_wrap_entry()'),
    vuln('CVE-2011-3374', 'LOW', 'apt', '2.6.1', '', 'It was found that apt-key in apt, all versions, do not correctly validate gpg keys'),
  ] },
  'ghcr.io/acme/shop-api:2.3.0': { counts: { HIGH: 1, MEDIUM: 2 }, hours: 7, vulns: [
    vuln('CVE-2024-24790', 'HIGH', 'stdlib', 'v1.22.3', '1.22.4', 'golang: net/netip: Unexpected behavior from Is methods for IPv4-mapped IPv6 addresses'),
    vuln('CVE-2024-24789', 'MEDIUM', 'stdlib', 'v1.22.3', '1.22.4', 'golang: archive/zip: Incorrect handling of certain ZIP files'),
    vuln('CVE-2024-24791', 'MEDIUM', 'stdlib', 'v1.22.3', '1.22.5', 'net/http: Denial of service due to improper 100-continue handling'),
  ] },
  'ghost:6-alpine': { counts: {}, hours: 20, vulns: [] },
  'ghcr.io/acme/shop:pr-412': { error: 'unable to find the specified image in ["remote"]: GET https://ghcr.io/v2/acme/shop/manifests/pr-412: MANIFEST_UNKNOWN', hours: 2, counts: {}, vulns: [] },
}
function scanResultMock(image) {
  const r = scanResults[image]
  if (!r) return null
  const counts = { CRITICAL: 0, HIGH: 0, MEDIUM: 0, LOW: 0, UNKNOWN: 0, ...r.counts }
  return { image, scanned: new Date(Date.now() - r.hours * 3600000).toISOString(), counts, vulns: structuredClone(r.vulns), ...(r.error ? {} : { packages: packagesMock(image).length }), ...(r.error ? { error: r.error } : {}) }
}
const worstMock = (r) => ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW'].find((s) => r?.counts?.[s] > 0) ?? ''
const packagesMock = (image) => {
  const base = [['libc6', '2.36-9', 'LGPL-2.1'], ['openssl', '3.0.11-1', 'Apache-2.0'], ['zlib1g', '1.2.13', 'Zlib'], ['bash', '5.2.15-2', 'GPL-3.0'], ['ca-certificates', '20230311', 'MPL-2.0'], ['tzdata', '2024a-0', '']]
  const shop = image.includes('acme/shop:') ? [['readline-common', '8.2-1.3', 'GPL-3.0-only'], ['libgmp10', '6.2.1', 'LGPL-3.0-or-later OR GPL-2.0-or-later']] : []
  const app = image.includes('node') || image.includes('web') ? [['express', '4.19.2', 'MIT'], ['lodash', '4.17.21', 'MIT'], ['pg', '8.11.3', 'MIT']] : [['requests', '2.31.0', 'Apache-2.0'], ['django', '5.0.4', 'BSD-3-Clause'], ['uvloop', '0.19.0', 'MIT OR Apache-2.0']]
  const lic = (l) => (l ? [l] : [])
  return [...[...base, ...shop].map(([name, version, l]) => ({ name, version, purl: `pkg:deb/debian/${name}@${version}`, target: 'debian 12.5', licenses: lic(l) })),
    ...app.map(([name, version, l]) => ({ name, version, purl: `pkg:generic/${name}@${version}`, target: 'app', licenses: lic(l) }))]
}

// licenseMock: an app's license report (server/licenses.go), against the
// global and project policies with license rules for its environment.
function licenseMock(a, ps) {
  const pr = projects.find((x) => x.name === a.project)
  ps ??= [...globalPolicies, ...(pr?.policies ?? [])]
  const lps = ps.filter((po) => po.licenses && (!po.environments?.length || po.environments.includes(a.environment)))
  const r = scanResultMock(a.image)
  const v = { app: a.id, project: a.project, image: a.image, sbom: !!(r && !r.error), packages: 0, unknown: 0, licenses: [], policies: lps.map((po) => po.name), deny: [], warn: [] }
  const say = (po, m, deny) => (deny && po.mode !== 'warn' ? v.deny : v.warn).push(`${po.name}: ${m}`)
  if (!v.sbom) {
    for (const po of lps) {
      const mode = po.licenses.missing || 'warn'
      if (mode === 'allow') continue
      if (mode === 'deny' && !a.source) say(po, `image ${a.image} has no SBOM yet: the license policy needs one; scan it first (image scanning, Security)`, true)
      else say(po, `image ${a.image} has no SBOM yet: its licenses are not checked until it is scanned`, false)
    }
    return v
  }
  const pk = packagesMock(a.image)
  const counts = {}
  v.list = pk.map((p) => {
    const names = p.licenses.length ? p.licenses : ['unknown']
    for (const l of names) counts[l] = (counts[l] ?? 0) + 1
    const refused = lps.filter((po) => !allows(po.licenses, p.licenses))
    const status = !lps.length ? undefined : refused.some((po) => po.mode !== 'warn') ? 'denied' : refused.length ? 'warned' : 'allowed'
    return { name: p.name, version: p.version, licenses: names, purl: p.purl, target: p.target, ...(status ? { status } : {}), ...(refused.length ? { refused_by: refused.map((po) => po.name) } : {}) }
  })
  for (const po of lps) {
    const bad = pk.filter((p) => !allows(po.licenses, p.licenses))
    if (bad.length) say(po, `image ${a.image}: ${bad.length} package${bad.length === 1 ? '' : 's'} with licenses the policy does not allow: ${bad.slice(0, 10).map((b) => `${b.name} ${b.version} (${(b.licenses.length ? b.licenses : ['unknown']).join(', ')})`).join('; ')}`, true)
  }
  Object.assign(v, { scanned: r.scanned, packages: pk.length, unknown: pk.filter((p) => !p.licenses.length).length,
    licenses: Object.entries(counts).map(([license, packages]) => ({ license, packages })).sort((x, y) => y.packages - x.packages || x.license.localeCompare(y.license)) })
  return v
}

const mockPublicKey = '-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE3Ivj5u0dJYBJdC2ufS0nqJp4Rk0N\nW2lC6s7mWTZlXy9n5o7vqk2W5yQx2f1zj0zTq3kHq7J8yYzq0m8Z8m6o3w==\n-----END PUBLIC KEY-----\n'

export function scanMock(method, p, body, url) {
  if (p === '/api/scanning') {
    if (method === 'PUT') {
      const sev = (body.block_severity ?? '').toUpperCase()
      if (sev && !['CRITICAL', 'HIGH', 'MEDIUM', 'LOW'].includes(sev)) fail(422, 'block_severity: one of CRITICAL, HIGH, MEDIUM, LOW, or empty')
      scanSettingsMock = { ...scanSettingsMock, ...body, block_severity: sev }
    }
    return { ...structuredClone(scanSettingsMock), rescan_hours: scanSettingsMock.rescan_hours || 24, default_image: 'aquasec/trivy:0.76.2' }
  }
  if (p === '/api/scans') {
    return apps.filter((a) => a.image).map((a) => {
      const r = scanResultMock(a.image)
      return { app: a.id, project: a.project, image: a.image, scanned: r?.scanned ?? null, ...(r ? { counts: r.counts, worst: worstMock(r) } : {}), ...(r?.error ? { error: r.error } : {}) }
    })
  }
  if (p === '/api/scans/licenses') return apps.filter((a) => a.image).map((a) => { const { list, ...v } = licenseMock(a); return { ...v, licenses: v.licenses.slice(0, 20) } })
  const lm = p.match(/^\/api\/apps\/([^/]+)\/licenses$/)
  if (lm) return licenseMock(apps.find((x) => x.id === decodeURIComponent(lm[1])) ?? fail(404, 'no such app'))
  if (p.startsWith('/api/scans/packages')) {
    const q = url?.searchParams.get('q')?.toLowerCase() ?? ''
    if (q.length < 2) fail(422, 'q: at least 2 characters (name, or name@version)')
    const [n, v = ''] = q.split('@')
    return apps.filter((a) => a.image && scanResultMock(a.image)).map((a) => ({ app: a.id, project: a.project, image: a.image,
      packages: packagesMock(a.image).filter((x) => x.name.includes(n) && x.version.startsWith(v)) })).filter((h) => h.packages.length)
  }
  const pm = p.match(/^\/api\/apps\/([^/]+)\/packages/)
  if (pm) {
    const a = apps.find((x) => x.id === decodeURIComponent(pm[1])) ?? fail(404, 'no such app')
    if (!scanResultMock(a.image)) fail(404, `no SBOM for ${a.image} yet`)
    const q = url?.searchParams.get('q')?.toLowerCase() ?? ''
    return { image: a.image, scanned: new Date().toISOString(), packages: packagesMock(a.image).filter((x) => !q || x.name.includes(q)) }
  }
  const m = p.match(/^\/api\/apps\/([^/]+)\/scan$/) ?? fail(404, 'not found')
  const a = apps.find((x) => x.id === decodeURIComponent(m[1])) ?? fail(404, 'no such app')
  if (method === 'POST') {
    if (!scanSettingsMock.enabled) fail(409, 'image scanning is off')
    scanRequested.add(a.image)
    setTimeout(() => { scanRequested.delete(a.image); if (scanResults[a.image]) scanResults[a.image].hours = 0 }, 4000)
    return { image: a.image, status: 'queued' }
  }
  const r = scanResultMock(a.image)
  return { image: a.image, enabled: scanSettingsMock.enabled, queued: scanRequested.has(a.image), result: r, worst: worstMock(r),
    ...(scanSettingsMock.block_severity ? { block_severity: scanSettingsMock.block_severity } : {}) }
}

// ---- platform components ----
const compDefs = [
  { key: 'control-plane', title: 'Control plane', job: 'flotila', namespace: 'default', required: true, description: 'The API and this UI. Stateless; run two or more replicas.', needed_for: ['every change: deploys, builds, users, settings'], docs: '/guide/install', spec: 'deploy/jobs/flotila.nomad.hcl',
    state: { type: 'service', image: 'ghcr.io/pipozzz/flotila:0.4.0', job_version: 12, desired: 2, running: 2, nodes: ['node-1', 'node-2'], health: 'ok' } },
  { key: 'edge', title: 'Edge', job: 'flotila-edge', namespace: 'default', description: 'Caddy on the nodes with meta flotila_edge=true: TLS certificates and routing for every domain.', needed_for: ['domains of apps', 'status page domains', 'TCP services'], docs: '/guide/edge', spec: 'deploy/jobs/edge.nomad.hcl',
    state: { type: 'system', image: 'ghcr.io/pipozzz/flotila-edge:2.10.2-7', job_version: 31, desired: 3, running: 3, nodes: ['node-1', 'node-2', 'node-3'], health: 'ok' } },
  { key: 'registry', title: 'Build registry', job: 'flotila-registry', namespace: 'default', description: 'zot: stores the images of git builds and uploaded directories in S3 (Cloudflare R2, AWS S3) or on its node.', needed_for: ['git builds', 'deploys from a directory', 'pull request previews'], docs: '/guide/builds', spec: 'deploy/jobs/registry.nomad.hcl',
    state: { type: 'service', image: 'ghcr.io/project-zot/zot:v2.1.24', job_version: 3, desired: 1, running: 1, nodes: ['node-3'], health: 'ok' } },
  { key: 'logs', title: 'Central logs', job: 'flotila-logs', namespace: 'flotila-system', description: 'VictoriaLogs: keeps the output of every task for search.', needed_for: ['log search and live tail across apps'], docs: '/guide/logs', spec: 'deploy/jobs/logs.nomad.hcl',
    state: { type: 'service', image: 'victoriametrics/victoria-logs:v1.26.0-victorialogs', job_version: 2, desired: 1, running: 1, nodes: ['node-2'], health: 'ok',
      update: { variables: [{ variable: 'image', from: 'victoriametrics/victoria-logs:v1.26.0-victorialogs', to: 'victoriametrics/victoria-logs:v1.55.0' }], images: ['victoriametrics/victoria-logs:v1.26.0-victorialogs → victoriametrics/victoria-logs:v1.55.0'] } } },
  { key: 'log-collector', title: 'Log collector', job: 'flotila-log-collector', namespace: 'flotila-system', description: 'Vector on every node: ships the tasks\' output to central logs.', needed_for: ['log search and live tail across apps'], docs: '/guide/logs', spec: 'deploy/jobs/log-collector.nomad.hcl',
    state: { type: 'system', image: 'timberio/vector:0.48.0-alpine', job_version: 2, desired: 3, running: 3, nodes: ['node-1', 'node-2', 'node-3'], health: 'ok' } },
  { key: 'traces', title: 'Tracing', job: 'flotila-traces', namespace: 'flotila-system', description: "VictoriaTraces: keeps the apps' OpenTelemetry spans for search.", needed_for: ['trace search and the waterfall view'], docs: '/guide/tracing', spec: 'deploy/jobs/traces.nomad.hcl',
    state: { type: 'service', image: 'victoriametrics/victoria-traces:v0.13.0', job_version: 1, desired: 1, running: 1, nodes: ['node-3'], health: 'ok' } },
  { key: 'trace-collector', title: 'Trace collector', job: 'flotila-trace-collector', namespace: 'flotila-system', description: "OpenTelemetry Collector on every node: receives the apps' spans (OTLP) and sends them to tracing. While it runs, deploys set OTEL_EXPORTER_OTLP_ENDPOINT in every service.", needed_for: ['traces from apps (the OTEL_* env)'], docs: '/guide/tracing', spec: 'deploy/jobs/trace-collector.nomad.hcl',
    state: { type: 'system', image: 'otel/opentelemetry-collector:0.167.0', job_version: 1, desired: 3, running: 3, nodes: ['node-1', 'node-2', 'node-3'], health: 'ok' } },
  { key: 'profiles', title: 'Continuous profiling', job: 'flotila-profiles', namespace: 'flotila-system', description: "Pyroscope: keeps the apps' CPU and memory profiles for flame graphs. While it runs, deploys set PYROSCOPE_SERVER_ADDRESS in every service.", needed_for: ['flame graphs per app and service', 'profiles from apps (the PYROSCOPE_* env)'], docs: '/guide/profiling', spec: 'deploy/jobs/profiles.nomad.hcl',
    state: { type: 'service', image: 'grafana/pyroscope:2.5.1', job_version: 1, desired: 1, running: 1, nodes: ['node-2'], health: 'ok' } },
  { key: 'autoscaler', title: 'Autoscaler and metrics', job: 'flotila-autoscaler', namespace: 'flotila-system', description: 'Nomad Autoscaler with a small Prometheus that scrapes the nodes and the edge.', needed_for: ['app autoscaling', 'metrics history', 'error_rate and latency_high alerts'], docs: '/guide/app-autoscaling', spec: 'deploy/jobs/autoscaler.nomad.hcl', state: null },
  { key: 'snapshots', title: 'Raft snapshots', job: 'flotila-snapshot', namespace: 'flotila-ops', installer: 'bootstrap.sh', description: 'Periodic snapshots of Nomad\'s state (all of flotila\'s data) to the backup repository with restic. bootstrap.sh installs it in flotila-ops, out of flotila\'s reach.', needed_for: ['disaster recovery'], docs: '/guide/disaster-recovery', spec: 'deploy/jobs/snapshot.nomad.hcl',
    state: { type: 'batch', image: 'restic/restic:0.17.3', encryption: 'age', recipient: 'age1dw66462s4w38frynmdcyxd8dlk08zkpvf9dy9pspjrjxyvytdyds2n8jkg', job_version: 1, desired: 1, running: 0, health: 'periodic', periodic: '0 */6 * * *', next_run: new Date(Date.now() + 2.5 * 3600000).toISOString(), last_run: { job: 'flotila-snapshot/periodic-1765700000', status: 'succeeded', time: new Date(Date.now() - 3.5 * 3600000).toISOString() } } },
  { key: 'shared-storage', title: 'Shared storage', job: 'flotila-storage-csi', namespace: 'flotila-system', managed_on: 'storage', description: 'Volumes that are not tied to a node, on JuiceFS: files in S3, metadata in a Postgres pair beside the cluster. Preview.', needed_for: ['shared volumes'], docs: '/guide/shared-storage', state: null },
  { key: 'crowdsec', title: 'CrowdSec', job: 'flotila-crowdsec', namespace: 'flotila-system', managed_on: 'edge', description: 'Local API and agents on the edge nodes; the edge blocks the IPs it decides on.', needed_for: ['blocking attackers at the edge'], docs: '/guide/edge#crowdsec', state: null },
]
function compView(d) {
  const { state, ...def } = d
  const installable = !def.required && !def.managed_on && !def.installer && !!def.spec
  if (!state) return { ...def, installable, installed: false, health: 'missing', job_version: 0, desired: 0, running: 0, failed: 0 }
  const version = state.image?.split(':').pop()
  return { ...def, installable, installed: true, status: 'running', failed: 0, version, submitted: new Date(Date.now() - 86400000 * 3).toISOString(), ...structuredClone(state) }
}
const compVars = {
  edge: [{ name: 'caddy_image', type: 'string', default: 'ghcr.io/pipozzz/flotila-caddy:2.11-3' }, { name: 'http_port', type: 'number', default: '80' }, { name: 'https_port', type: 'number', default: '443' }],
  registry: [{ name: 'domain', type: 'string', default: '', description: 'Domain the edge serves the registry on (TLS); empty: not through the edge.' }, { name: 'address', type: 'string', default: '', description: "Private IP:port of a node: the registry runs there and builds push to it over plain HTTP (bootstrap.sh sets the first node's)." }, { name: 'disk_mb', type: 'number', default: '2000', description: "Disk reserved for the images on the node without S3 storage (MB; Nomad's accounting, not a limit: retention keeps it in check)." }, { name: 'image', type: 'string', default: 'ghcr.io/project-zot/zot:v2.1.24' }],
  logs: [{ name: 'image', type: 'string', default: 'victoriametrics/victoria-logs:v1.55.0' }, { name: 'retention', type: 'string', default: '7d' }, { name: 'max_disk_mb', type: 'number', default: '8000', description: 'Oldest days are dropped beyond this much disk.' }],
  'log-collector': [{ name: 'image', type: 'string', default: 'timberio/vector:0.63.0-alpine' }],
  traces: [{ name: 'image', type: 'string', default: 'victoriametrics/victoria-traces:v0.13.0' }, { name: 'retention', type: 'string', default: '7d' }, { name: 'max_disk_mb', type: 'number', default: '4000', description: 'Oldest days are dropped beyond this much disk.' }],
  'trace-collector': [{ name: 'image', type: 'string', default: 'otel/opentelemetry-collector:0.167.0' }],
  profiles: [{ name: 'image', type: 'string', default: 'grafana/pyroscope:2.5.1' }, { name: 'retention', type: 'string', default: '7d' }, { name: 'port', type: 'number', default: '4040', description: 'The port apps push to (static, so restarts keep the address).' }, { name: 'max_disk_mb', type: 'number', default: '4000', description: 'Disk reserved for the profiles.' }],
  autoscaler: [{ name: 'autoscaler_image', type: 'string', default: 'hashicorp/nomad-autoscaler:0.6.0' }, { name: 'retention', type: 'string', default: '15d' }, { name: 'retention_size', type: 'string', default: '1GB' }, { name: 'prometheus_image', type: 'string', default: 'prom/prometheus:v3.16.0' }],
  snapshots: [{ name: 'schedule', type: 'string', default: '15 * * * *' }],
}
// ?fresh: bootstrap.sh ran with --no-registry (the app form and Setup install it in place).
if (freshMock) delete compDefs.find((c) => c.key === 'registry').state
const compValues = { registry: freshMock ? {} : { address: '10.0.0.11:5000' } }
// As bootstrap.sh sets it up: the first node's private address (?fresh: none).
const regMock = freshMock ? { domain: '', username: '', endpoint: '', region: '', bucket: '', access_key_set: false, secret_key_set: false }
  : { domain: '', address: '10.0.0.11:5000', username: 'flotila', endpoint: 'https://0123abcd.r2.cloudflarestorage.com', region: 'auto', bucket: 'flotila-images', access_key_set: true, secret_key_set: true }
// A project's logins in the managed registry (rotation stamps them).
const regProjMock = { shop: { created: new Date(Date.now() - 41 * 864e5).toISOString(), rotated: new Date(Date.now() - 9 * 864e5).toISOString(), rotated_by: 'anna' } }
export function registryProjectMock(method, pj) {
  if (!projects.some((x) => x.name === pj)) fail(404, 'not found')
  if (!regMock.username) {
    if (method === 'POST') fail(409, 'per-project registry users are off: no managed build registry')
    return { enabled: false, reason: 'no managed build registry' }
  }
  const r = (regProjMock[pj] ??= { created: new Date(Date.now() - 12 * 864e5).toISOString() })
  if (method === 'POST') Object.assign(r, { rotated: new Date().toISOString(), rotated_by: me.name })
  return { enabled: true, host: regMock.address || regMock.domain, repositories: [`${pj}--**`], push_user: `prj-${pj}-push`, pull_user: `prj-${pj}-pull`, ...r }
}
export function registryMock(method, p, body) {
  const shared = backupRepo.configured && backupRepo.access_key_id ? backupRepo.repository.match(/^s3:(?:https:\/\/)?[^/]+\/([^/]+)/)?.[1] : undefined
  if (body?.backup_bucket) {
    if (!shared) fail(422, 'backup_bucket: no backup repository is set up (System page)')
    body = { ...body, bucket: shared, endpoint: '', region: backupRepo.region, access_key: 'x', secret_key: 'x' }
  }
  const view = () => ({ survive: false, backup_bucket: false, ...regMock, ...(shared ? { backup_bucket_name: shared } : { backup_bucket_unavailable: 'no backup repository is set up (System page)' }), active: (!regMock.survive && regMock.address) || regMock.domain, component: compView(compDefs.find((c) => c.key === 'registry')),
    project_users: regMock.username ? { enabled: true, projects: projects.length } : { enabled: false, reason: 'no managed build registry', projects: 0 } })
  if (method === 'GET') return view()
  if (!/^[a-z0-9.-]+\.[a-z]{2,}$/.test(body.domain ?? '') && (body.domain || !regMock.address)) fail(422, 'domain: a host name such as registry.example.com')
  if (body.bucket && !(body.access_key || regMock.access_key_set) ) fail(422, 'access_key and secret_key: required with a bucket')
  if (body.endpoint && !body.endpoint.startsWith('https://')) fail(422, 'endpoint: an https:// URL, e.g. https://<account>.r2.cloudflarestorage.com')
  if (p.endsWith('/test')) {
    if (!body.bucket) fail(422, 'no bucket: the registry keeps images on its node\'s disk')
    if (body.bucket === 'nope') fail(422, 'storage check failed: write: 404 Not Found: NoSuchBucket: The specified bucket does not exist')
    return { status: 'ok' }
  }
  if (body.survive && !body.domain) fail(422, 'survive: needs a domain, the one address that stays when the registry moves to another machine')
  if (body.survive && !body.bucket) fail(422, 'survive: needs an S3 bucket: images on a machine\'s disk are lost with it')
  if (body.survive !== undefined && body.survive !== !!regMock.survive) {
    regMock.survive = body.survive
    regMock.move = { step: 'registry', error: 'waiting for the registry to start (its images are copied to the bucket first)' }
    setTimeout(() => { regMock.move = { step: 'apps', left: 2 } }, 4000)
    setTimeout(() => { delete regMock.move }, 9000)
  }
  Object.assign(regMock, { domain: body.domain, backup_bucket: !!body.backup_bucket, endpoint: body.endpoint ?? '', region: body.region ?? '', bucket: body.bucket ?? '',
    access_key_set: body.bucket ? regMock.access_key_set || !!body.access_key : false, secret_key_set: body.bucket ? regMock.secret_key_set || !!body.secret_key : false })
  if (!regMock.username) regMock.username = 'flotila'
  compValues.registry = { ...compValues.registry, domain: body.domain }
  return view()
}
export function componentsMock(method, p, body) {
  if (p === '/api/components') return compDefs.map(compView)
  const sub = p.match(/^\/api\/components\/([^/]+)\/(install|plan)$/)
  if (sub || method === 'PUT') {
    const k = decodeURIComponent(sub ? sub[1] : p.split('/').pop())
    const d = compDefs.find((c) => c.key === k) ?? fail(404, 'no such component')
    if (d.required || d.managed_on) fail(409, `${d.title} cannot be installed from here`)
    if (d.installer) fail(409, `${d.title} is installed by ${d.installer} in ${d.namespace}, which flotila cannot change`)
    const vars = (compVars[k] ?? []).map((v) => ({ ...v, value: compValues[k]?.[v.name] ?? v.default }))
    if (sub?.[2] === 'install') return { key: k, title: d.title, file: d.spec, installed: !!d.state, updates: d.state?.update?.variables,
      variables: vars.map((v) => ({ ...v, value: d.state?.update?.variables?.find((u) => u.variable === v.name)?.to ?? v.value })),
      notes: [] }
    const vals = body?.variables ?? {}
    for (const v of vars) {
      const val = vals[v.name] ?? v.value
      if (v.required && !val) fail(422, `${v.name}: required`)
      if (v.type === 'number' && val !== '' && isNaN(Number(val))) fail(422, `${v.name}: not a number`)
    }
    if (sub?.[2] === 'plan') {
      if (!d.state) return { type: 'Added', changes: ['new job'] }
      const changes = vars.filter((v) => vals[v.name] !== undefined && String(vals[v.name]) !== v.value).map((v) => `${k}.${v.name}: ${v.value} → ${vals[v.name]}`)
      return { type: changes.length ? 'Edited' : 'None', changes }
    }
    compValues[k] = Object.fromEntries(vars.map((v) => [v.name, String(vals[v.name] ?? v.value)]))
    d.state ??= { type: 'service', image: vars[0]?.value ?? '', job_version: 0, desired: 1, running: 0, health: 'down' }
    // A new install runs after a moment (Nomad pulls the image and places it).
    if (!d.state.running) setTimeout(() => Object.assign(d.state, { running: 1, health: 'ok', nodes: ['node-1'] }), 2500)
    d.state.job_version++
    if (d.state.update) { d.state.image = d.state.update.variables?.[0]?.to ?? d.state.image; delete d.state.update }
    return { eval_id: 'e-mock', component: compView(d) }
  }
  const key = decodeURIComponent(p.split('/').pop())
  const d = compDefs.find((c) => c.key === key) ?? fail(404, 'no such component')
  if (method === 'DELETE') {
    if (d.required) fail(409, `${d.title.toLowerCase()} cannot be removed here`)
    if (d.managed_on) fail(409, `${d.title} is managed on the ${d.managed_on} page`)
    if (d.installer) fail(409, `${d.title} is installed by ${d.installer} in ${d.namespace}, which flotila cannot change`)
    d.state = null
    return null
  }
  return compView(d)
}

// ---- guardrail policies ----
let globalPolicies = [{ name: 'tags', mode: 'warn', no_latest: true }, { name: 'pools', projects: ['!ml'], node_pools: ['default', 'workers', '{project}'] }]
// mockPoliciesFor: the global policies covering a project, then its own,
// {project} in node pool patterns replaced (app.ForProject).
function mockPoliciesFor(pr) {
  const covers = (po) => { const inc = (po.projects ?? []).filter((x) => !x.startsWith('!')); return !(po.projects ?? []).includes('!' + pr.name) && (!inc.length || inc.includes(pr.name)) }
  return [...globalPolicies.filter(covers), ...(pr.policies ?? [])].map((po) => (po.node_pools ? { ...po, node_pools: po.node_pools.map((x) => x.replaceAll('{project}', pr.name)) } : po))
}
// mockPoolOK: pool matches a pattern (* and ?).
const mockPoolOK = (pats, pool) => pats.some((x) => new RegExp('^' + x.replace(/[*?]/g, (c) => (c === '*' ? '.*' : '.')) + '$').test(pool))
const mockPools = (pl) => (!pl?.pool || pl.pool === 'default' ? ['default'] : pl.prefer ? [pl.pool, 'default'] : [pl.pool])
function mockCheckPolicies(ps, envs) {
  const seen = new Set()
  for (const [i, po] of (ps ?? []).entries()) {
    if (!/^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/.test(po.name ?? '')) fail(422, `policies[${i}]: name: lowercase letters, digits and dashes`)
    if (seen.has(po.name)) fail(422, `policies[${i}]: name "${po.name}" twice`)
    seen.add(po.name)
    if (po.mode && !['deny', 'warn'].includes(po.mode)) fail(422, `policy ${po.name}: mode: deny or warn`)
    for (const e of po.environments ?? []) if (envs && !envs.includes(e)) fail(422, `policy ${po.name}: no environment "${e}"`)
    if (po.licenses) {
      const l = po.licenses
      for (const id of [...(l.allow ?? []), ...(l.deny ?? [])]) if (!validLicenseID(id)) fail(422, `policy ${po.name}: licenses: "${id}" is not an SPDX identifier (letters, digits, dots, dashes, an optional +; or unknown)`)
      if (l.missing && !['warn', 'deny', 'allow'].includes(l.missing)) fail(422, `policy ${po.name}: licenses: missing: warn, deny or allow`)
      if (!l.allow?.length && !l.deny?.length && l.missing !== 'deny') fail(422, `policy ${po.name}: licenses: set allow or deny (or missing: deny)`)
    }
    if (po.projects?.length && envs) fail(422, `policy ${po.name}: projects: only in global policies (a project's own cover that project)`)
    for (const x of po.node_pools ?? []) if (!/^[a-zA-Z0-9_*?-]*$/.test(x.replaceAll('{project}', '')) || !x) fail(422, `policy ${po.name}: node_pools "${x}": a pool name or glob of letters, digits, -, _, * and ?, or {project}`)
    if (!(po.node_pools?.length || po.registries?.length || po.no_latest || po.digest || po.min_instances || po.verify || po.max_cpu || po.max_memory_mb || po.max_memory_max_mb || po.backups || po.licenses || Object.values(po.container ?? {}).some(Boolean))) fail(422, `policy ${po.name}: no rules`)
  }
}

// ---- deploy freezes ----
// The windows in force and next per environment; recurring ones only in
// the "M H * * D" shape, in the browser's zone (close enough for a demo).
function freezeState(pr, env, now) {
  let cur = null, next = null
  for (const f of pr?.freezes ?? []) {
    if (f.environments?.length && !f.environments.includes(env)) continue
    const wins = []
    if (f.cron) {
      const m = f.cron.match(/^(\d+) (\d+) \* \* (\d)$/)
      const hours = parseInt(f.duration) || 1
      if (!m) continue
      for (let w = -1; w <= 1; w++) {
        const d = new Date(now); d.setHours(+m[2], +m[1], 0, 0); d.setDate(d.getDate() - d.getDay() + +m[3] + 7 * w)
        wins.push([d.getTime(), d.getTime() + hours * 3600e3])
      }
    } else wins.push([Date.parse(f.from), Date.parse(f.until)])
    for (const [a, b] of wins) {
      const st = { reason: f.reason, start: new Date(a).toISOString(), until: new Date(b).toISOString(), environments: f.environments }
      if (a <= now && now < b && (!cur || b > Date.parse(cur.until))) cur = st
      if (a > now && (!next || a < Date.parse(next.start))) next = st
    }
  }
  return { cur, next }
}
function freezeView(pr) {
  if (!pr.freezes?.length) return {}
  const frozen = {}, next_freeze = {}
  for (const e of pr.environments) {
    const { cur, next } = freezeState(pr, e, Date.now())
    if (cur) frozen[e] = cur
    if (next) next_freeze[e] = next
  }
  return { frozen, next_freeze }
}

// ---- CI trust rules ----
// Domain verification (Edge page) and each project's claims.
// The apps domain (#602): web apps without a domain get
// <name>-<env>-<project>.apps.example.com; ?fresh has none yet.
let appsDomainMock = freshMock ? null : { domain: 'apps.example.com', since: new Date(Date.now() - 12 * 86400e3).toISOString(), by: 'admin' }
function mockAppsLabel(project, env, name, service = 'web') {
  const clean = (x) => (x ?? '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '')
  let l = [service !== 'web' ? service : '', name, env, project].map(clean).filter(Boolean).join('-') || 'app'
  if (l.length > 63) l = l.slice(0, 54).replace(/-+$/, '') + '-' + [...l].reduce((h, c) => (h * 31 + c.charCodeAt(0)) >>> 0, 7).toString(16).padStart(8, '0').slice(0, 8)
  return l
}
function appsDomainMockRoute(method, p, body, url) {
  if (p === '/api/cluster/apps-domain') {
    if (me.role !== 'admin') fail(403, 'forbidden')
    if (method === 'PUT') {
      const d = (body.domain ?? '').trim().toLowerCase().replace(/^\*\./, '').replace(/\.$/, '')
      if (d && !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(d)) fail(422, `apps domain "${d}": a domain such as apps.example.com`)
      if (body.edge_dns) {
        if (!edgeDNS) fail(422, 'edge_dns: edge DNS is not set up (Edge page → Edge DNS)')
        if (!edgeDNS.names.includes('*.' + d)) edgeDNS.names.push('*.' + d)
      }
      appsDomainMock = d ? { domain: d, since: appsDomainMock?.domain === d ? appsDomainMock.since : new Date().toISOString(), by: appsDomainMock?.domain === d ? appsDomainMock.by : me.name } : null
    }
    if (!appsDomainMock) return { domain: '' }
    const d = appsDomainMock.domain, edgeIPs = ['203.0.113.11', '203.0.113.12']
    const inDNS = d === 'apps.example.com' || edgeDNS?.names.includes('*.' + d)
    return { ...structuredClone(appsDomainMock), wildcard: '*.' + d, example: mockAppsLabel('shop', 'production', 'web') + '.' + d,
      edge_dns: { configured: !!edgeDNS, wildcard: !!edgeDNS?.names.includes('*.' + d) },
      ...(url?.searchParams.get('check') === 'false' ? {} : { dns: inDNS
        ? { name: 'flotila-dns-check.' + d, addresses: edgeIPs, edge_ips: edgeIPs, status: 'ok', finding: `*.${d} resolves to ${edgeIPs.join(', ')} (the edge)`, checked: new Date().toISOString() }
        : { name: 'flotila-dns-check.' + d, addresses: [], edge_ips: edgeIPs, status: 'missing', finding: `flotila-dns-check.${d} does not resolve (no record): create an A record *.${d} pointing at the edge`, checked: new Date().toISOString() } }) }
  }
  const m = p.match(/^\/api\/projects\/([^/]+)\/apps-domain$/)
  if (!appsDomainMock) return { domain: '', apps_domain: '' }
  const pj = decodeURIComponent(m[1]), env = url.searchParams.get('environment') ?? '', name = url.searchParams.get('name') ?? '', svc = url.searchParams.get('service') || 'web'
  if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(env) || !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(name)) fail(422, 'environment and name: lowercase letters, digits and single dashes')
  return { domain: mockAppsLabel(pj, env, name, svc) + '.' + appsDomainMock.domain, apps_domain: appsDomainMock.domain }
}
let domainSettings = { require: true, free_suffixes: ['apps.example.com'], since: new Date(Date.now() - 40 * 86400e3).toISOString(), by: 'admin' }
// Uploaded TLS certificates per project (never the key).
const certsMock = {
  shop: [
    { id: 'c3a91f04b2e7', project: 'shop', domains: ['shop.example.com'], subject: 'shop.example.com', issuer: 'Acme Corp CA', sans: ['shop.example.com', 'www.shop.example.com'],
      not_before: new Date(Date.now() - 60 * 864e5).toISOString(), not_after: new Date(Date.now() + 305 * 864e5).toISOString(), fingerprint: '5f1d0c9a7be2443e1c8f63a09d2b7e51c4a8f09e3b6d2c71a50e9f84b3c6d2a1',
      key_type: 'rsa-2048', chain: 2, trusted: false, slot: 0, size: 4120, created: new Date(Date.now() - 30 * 864e5).toISOString(), by: 'admin' },
    { id: '9e02b7c1d4f8', project: 'shop', domains: ['*.internal.example.com'], subject: '*.internal.example.com', issuer: '*.internal.example.com', sans: ['*.internal.example.com'],
      not_before: new Date(Date.now() - 356 * 864e5).toISOString(), not_after: new Date(Date.now() + 9 * 864e5).toISOString(), fingerprint: 'a07c3e5512d98b46f0e2c91b7a3d58e64f1b2c09d8e7a6f53c4b2a1908f7e6d5',
      key_type: 'ecdsa-p256', chain: 1, self_signed: true, trusted: false, slot: 1, size: 1240, created: new Date(Date.now() - 356 * 864e5).toISOString(), by: 'admin' },
  ],
}
function certView(c) {
  const left = Math.floor((new Date(c.not_after) - Date.now()) / 864e5)
  return { ...structuredClone(c), days_left: left, status: left < 0 ? 'expired' : left < 14 ? 'expiring' : 'ok', serves: c.domains.includes('shop.example.com') ? ['shop.example.com'] : [] }
}

const domainClaims = {
  shop: [
    { domain: 'shop.example.com', status: 'verified', grandfathered: true, created: new Date(Date.now() - 40 * 86400e3).toISOString(), verified: new Date(Date.now() - 40 * 86400e3).toISOString() },
    { domain: '*.shop.example.com', status: 'verified', token: 'a3f9c1d2e4b5', created: new Date(Date.now() - 30 * 86400e3).toISOString(), created_by: 'admin', verified: new Date(Date.now() - 30 * 86400e3).toISOString() },
    { domain: 'shop.example.org', status: 'pending', token: '5d1e8f0a7c2b4e6f9a3d1c8b0e7f2a4d', created: new Date(Date.now() - 3600e3).toISOString(), created_by: 'admin', tries: 0 },
  ],
}

// ---- domain registration expiry (RDAP) ----
const dayMs = 86400e3
let domainWarnDays = [30, 14, 7, 1]
const domainRecords = [
  { domain: 'example.com', names: ['api.shop.example.com', 'blog.example.com', 'shop.example.com', 'stats.example.com', 'www.shop.example.com'], projects: ['blog', 'shop'], cluster: true,
    byProj: { shop: ['api.shop.example.com', 'shop.example.com', 'www.shop.example.com'], blog: ['blog.example.com'] },
    state: 'ok', registrar: 'Example Registrar, Inc.', expires: Date.now() + 287 * dayMs, status: ['clientTransferProhibited'], nameservers: ['ns1.dns.example.net', 'ns2.dns.example.net'] },
  { domain: 'acme-shop.io', names: ['acme-shop.io', 'www.acme-shop.io'], projects: ['shop'], state: 'ok', registrar: 'Gandi SAS', expires: Date.now() + 12 * dayMs,
    status: ['clientTransferProhibited'], nameservers: ['ns-1.gandi.net', 'ns-2.gandi.net'] },
  { domain: 'oldbrand.co.uk', names: ['oldbrand.co.uk'], projects: ['shop'], state: 'ok', registrar: 'Nominet Registrar Ltd', expires: Date.now() + 40 * dayMs,
    status: ['clientHold'], nameservers: ['ns1.example.co.uk'] },
  { domain: 'example.zz', names: ['status.example.zz'], projects: ['blog'], state: 'unknown' },
]
function domainExpiryMock(method, pj, p, body) {
  if (pj && !projects.some((x) => x.name === pj)) fail(404, `project ${pj} not found`)
  if (p.endsWith('/settings')) {
    const d = [...new Set((body.warn_days ?? []).map(Number))]
    if (d.some((x) => !Number.isInteger(x) || x < 1 || x > 365)) fail(422, 'warn_days: each 1 to 365')
    if (d.length > 6) fail(422, 'warn_days: at most 6 values')
    domainWarnDays = d.length ? d.sort((a, b) => b - a) : [30, 14, 7, 1]
    return { warn_days: domainWarnDays }
  }
  const now = Date.now()
  if (p.endsWith('/refresh')) for (const r of domainRecords) if ((!pj || r.projects.includes(pj)) && (!body?.domain || r.domain === body.domain || r.names.includes(body.domain))) r.checked = now
  const view = (r) => {
    const v = { ...structuredClone(r), checked: new Date(r.checked ?? now - 5 * 3600e3).toISOString() }
    if (pj) { v.names = r.byProj?.[pj] ?? r.names; delete v.projects; delete v.cluster }
    delete v.byProj
    if (r.expires) {
      v.expires = new Date(r.expires).toISOString()
      v.days_left = Math.ceil((r.expires - now) / dayMs)
    }
    v.holds = (r.status ?? []).filter((s) => ['clientHold', 'serverHold', 'redemptionPeriod', 'pendingDelete', 'pendingRestore'].includes(s))
    v.level = v.holds.length || (v.days_left != null && v.days_left <= domainWarnDays.at(-1)) ? 'critical' : v.days_left != null && v.days_left <= domainWarnDays[0] ? 'warn' : r.state === 'ok' ? 'ok' : 'unknown'
    return v
  }
  return { warn_days: domainWarnDays, domains: domainRecords.filter((r) => !pj || r.projects.includes(pj)).map(view) }
}

// ---- managed DNS records of app domains ----
const managedDNS = {
  shop: { manage: true, updated: new Date(Date.now() - 6 * 86400e3).toISOString(), updated_by: 'admin', records: {
    'pr-412.shop.example.com': { status: 'ok', zone: 'example.com', addresses: ['203.0.113.11', '203.0.113.12'], changed: new Date(Date.now() - 47 * 60e3).toISOString() },
    'www.shop.example.com': { status: 'ok', zone: 'example.com', addresses: ['203.0.113.11', '203.0.113.12'], changed: new Date(Date.now() - 6 * 86400e3).toISOString() },
    'api.shop.example.com': { status: 'conflict', zone: 'example.com', addresses: [], foreign: ['198.51.100.20'],
      error: 'api.shop.example.com already has A records flotila did not create (198.51.100.20): flotila does not touch them; remove them at the DNS provider to let flotila manage the name' },
    'staging.shop.example.com': { status: 'error', zone: 'example.com', addresses: [], error: 'add 203.0.113.12: Cloudflare: DNS Edit permission missing for zone example.com (403)' },
    'api.staging.shop.example.com': { status: 'pending', addresses: [] },
    'old.shop.example.com': { status: 'removing', zone: 'example.com', addresses: ['203.0.113.11'], apps: ['shop--production--legacy'] },
  } },
}
function managedDNSMock(method, pj, sync, body) {
  if (!projects.some((x) => x.name === pj)) fail(404, `project ${pj} not found`)
  const st = (managedDNS[pj] ??= { manage: false, records: {} })
  const targets = edgeDNS?.enabled ? edgeDNS.status.nodes.filter((n) => n.in_dns).map((n) => n.public_ip).sort() : []
  const unavailable = !edgeDNS ? 'edge DNS is not set up (Edge page → Edge DNS): its provider and credentials manage the records' : !edgeDNS.enabled ? 'edge DNS is turned off (Edge page → Edge DNS)' : ''
  if (method === 'PUT') {
    if (body.manage && unavailable) fail(422, 'manage: ' + unavailable)
    if (st.manage !== !!body.manage) Object.assign(st, { updated: new Date().toISOString(), updated_by: me.name })
    st.manage = !!body.manage
    for (const r of Object.values(st.records)) if (!st.manage && r.addresses.length) r.status = 'removing'
  }
  const now = new Date().toISOString()
  if (sync) {
    if (unavailable) fail(502, unavailable)
    for (const [name, r] of Object.entries(st.records)) {
      if (r.status === 'removing') { delete st.records[name]; continue }
      if (r.status === 'pending') Object.assign(r, { status: 'ok', zone: 'example.com', addresses: targets, changed: now })
      r.checked = now
    }
    st.checked = now
  }
  const reasonText = {
    not_verified: 'not proven by this project: add the domain (or a *. wildcard above it) on the Domains card and verify its TXT record',
    grandfathered: 'its claim was in use before verification was turned on, never proven with a TXT record: remove the claim and add it again to prove it',
  }
  const names = new Map()
  for (const a of apps.filter((x) => x.project === pj)) {
    for (const d of a.domains) {
      const n = names.get(d) ?? { name: d, apps: [] }
      n.apps.push(a.id)
      names.set(d, n)
    }
  }
  const claims = domainClaims[pj] ?? []
  const out = []
  for (const n of names.values()) {
    const proven = claims.some((c) => c.status === 'verified' && !c.grandfathered && (c.domain === n.name || (c.domain.startsWith('*.') && n.name.endsWith(c.domain.slice(1)))))
    const grand = claims.some((c) => c.status === 'verified' && c.grandfathered && c.domain === n.name)
    const r = st.records[n.name]
    const reason = proven ? '' : grand ? 'grandfathered' : 'not_verified'
    const v = { name: n.name, apps: n.apps, managed: !reason && st.manage, addresses: [], checked: st.manage ? (r?.checked ?? new Date(Date.now() - 40e3).toISOString()) : undefined }
    if (reason) Object.assign(v, { status: 'unmanaged', reason, message: reasonText[reason], checked: undefined })
    else if (!st.manage) Object.assign(v, { status: r?.status === 'removing' ? 'removing' : 'off' })
    else Object.assign(v, { status: r?.status ?? 'pending', message: r?.error, zone: r?.zone, foreign: r?.foreign, changed: r?.changed })
    if (r) v.addresses = [...r.addresses]
    out.push(v)
  }
  for (const [name, r] of Object.entries(st.records)) {
    if (!names.has(name)) out.push({ name, apps: r.apps ?? [], managed: false, status: 'removing', zone: r.zone, addresses: [...r.addresses], checked: r.checked })
  }
  out.sort((a, b) => a.name.localeCompare(b.name))
  return { manage: st.manage, updated: st.updated, updated_by: st.updated_by, available: !unavailable, unavailable: unavailable || undefined,
    provider: edgeDNS?.provider, provider_name: { cloudflare: 'Cloudflare', route53: 'AWS Route 53', hetzner: 'Hetzner DNS', digitalocean: 'DigitalOcean' }[edgeDNS?.provider],
    targets, checked: st.manage ? (st.checked ?? new Date(Date.now() - 40e3).toISOString()) : undefined, names: out }
}

const ciTrust = {
  shop: [{ name: 'web-main', project: 'shop', issuer: 'https://token.actions.githubusercontent.com', audience: 'flotila', claims: { repository: 'acme/shop-web', ref: 'refs/heads/main' },
    role: 'deployer', ttl_minutes: 15, scopes: ['deploy', 'logs'], created: new Date(Date.now() - 30 * 864e5).toISOString(), created_by: 'peter',
    last_used: new Date(Date.now() - 2 * 3600e3).toISOString(), last_subject: 'repo:acme/shop-web:ref:refs/heads/main' }],
}

// ---- status badges ----
function badgeValue(b) {
  if (b.kind === 'app') {
    const a = apps.find((x) => x.id === b.target)
    if (!a) return { value: 'unknown', color: '#9f9f9f' }
    if (b.metric === 'version') { const i = a.image.lastIndexOf(':'); return { value: i > a.image.lastIndexOf('/') ? a.image.slice(i + 1) : 'latest', color: '#4c1' } }
    return { value: 'running', color: '#4c1' }
  }
  if (b.kind === 'check') {
    const c = checksMock.find((x) => x.id === b.target)
    if (!c) return { value: 'unknown', color: '#9f9f9f' }
    const v = checkView(c)
    if (b.metric === 'status') return { value: v.status, color: v.status === 'up' ? '#4c1' : v.status === 'down' ? '#e05d44' : '#9f9f9f' }
    const u = v.uptime[b.metric]
    if (u == null) return { value: 'no data', color: '#9f9f9f' }
    return { value: Math.floor(u * 100) / 100 + '%', color: u >= 99.9 ? '#4c1' : u >= 99 ? '#97ca00' : u >= 95 ? '#dfb317' : u >= 90 ? '#fe7d37' : '#e05d44' }
  }
  const sp = statusPagesMock.find((x) => x.name === b.target)
  if (!sp) return { value: 'unknown', color: '#9f9f9f' }
  if (sp.access && sp.access !== 'public') return { value: 'private', color: '#9f9f9f' }
  const down = sp.components.filter((c) => checkView(checksMock.find((x) => x.id === c.check)).status === 'down').length
  return down ? { value: 'degraded', color: '#dfb317' } : { value: 'operational', color: '#4c1' }
}
const badgeStore = (() => {
  const b = (id, kind, target, metric, label, days) => ({ id, project: 'shop', kind, target, metric, label, created: mins(60 * 24 * days), by: 'admin' })
  return { shop: [b('b1a2c3d4e5f6', 'app', 'shop--production--web', 'status', 'deploy', 30), b('b2b3c4d5e6f7', 'check', 'shop--storefront', '30d', 'uptime 30d', 12), b('b3c4d5e6f7a8', 'page', 'shop', 'status', 'status', 2)] }
})()
function badgesMock(method, project, id, body) {
  const list = (badgeStore[project] ??= [])
  if (method === 'GET') return list.map((b) => ({ ...structuredClone(b), ...badgeValue(b) }))
  if (method === 'DELETE') { badgeStore[project] = list.filter((b) => b.id !== id); return null }
  const metrics = { app: ['status', 'version'], check: ['30d', '7d', '90d', '24h', 'status'], page: ['status'] }[body.kind]
  if (!metrics) fail(422, 'kind: app, check or page')
  const metric = body.metric || metrics[0]
  if (!metrics.includes(metric)) fail(422, `metric: one of ${metrics.join(', ')} for a ${body.kind} badge`)
  const known = body.kind === 'app' ? apps.some((a) => a.id === body.target && a.project === project)
    : body.kind === 'check' ? checksMock.some((c) => c.id === body.target && c.project === project) : statusPagesMock.some((x) => x.name === body.target && x.project === project)
  if (!known) fail(422, `target: no ${body.kind} "${body.target ?? ''}" in project ${project}`)
  if (body.kind === 'page' && !['public', undefined].includes(statusPagesMock.find((x) => x.name === body.target).access)) fail(422, `target: status page ${body.target} is private; a badge would show its state to anyone`)
  const label = (body.label ?? '').trim() || (body.kind === 'app' ? (metric === 'version' ? 'version' : 'deploy') : body.kind === 'check' ? (metric === 'status' ? 'check' : 'uptime ' + metric) : 'status')
  if (label.length > 40) fail(422, 'label: 1-40 characters')
  const badge = { id: Math.random().toString(16).slice(2, 14), project, kind: body.kind, target: body.target, metric, label, created: new Date().toISOString(), by: 'admin' }
  list.push(badge)
  const token = 'fbg_' + Array.from({ length: 40 }, () => Math.floor(Math.random() * 16).toString(16)).join('')
  return { badge: { ...badge, ...badgeValue(badge) }, url: '/badge/' + token + '.svg' }
}

// ---- share links ----
const shareStore = [
  { id: '5a1e0c9d3b7f', kind: 'logs', project: 'shop', app: 'shop--production--web', title: 'Logs of shop/production/web (1h)', members_only: true, created: hoursAgo(3), expires: new Date(Date.now() + 21 * 36e5).toISOString(), by: 'peter', views: 4, last_view: hoursAgo(1), size: 48211, chunks: 1 },
  { id: '7c2d4e6f8a0b', kind: 'deploy', project: 'shop', app: 'shop--production--web', title: 'Deploy #42 of shop/production/web', members_only: true, created: hoursAgo(30), expires: new Date(Date.now() - 6 * 36e5).toISOString(), by: 'marek', views: 1, size: 2210, chunks: 1 },
]
function sharesMock(method, project, id, body) {
  const now = Date.now()
  const view = (s) => ({ ...structuredClone(s), expired: Date.parse(s.expires) <= now, public: !s.members_only && hardening.public_shares })
  if (method === 'GET') return { shares: shareStore.filter((s) => (project ? s.project === project : s.by === me.name)).map(view), public_allowed: hardening.public_shares }
  if (method === 'DELETE') {
    const i = shareStore.findIndex((s) => s.id === id)
    if (i < 0) fail(404, 'no such share')
    shareStore.splice(i, 1)
    return null
  }
  const b = body ?? {}
  const ttl = { '1h': 1, '24h': 24, '3d': 72, '7d': 168 }[b.expires_in || '24h']
  if (!ttl) fail(422, 'expires_in: 1h to 7d')
  if (b.members_only === false && !hardening.public_shares) fail(422, 'members_only: public shares are off (an admin allows them under Users → Hardening); this share would need a sign-in', { code: 'public_shares_off' })
  const a = b.app ? apps.find((x) => x.id === b.app) : null
  if ((b.kind === 'deploy' || b.kind === 'error') && !a) fail(404, `app: no app "${b.app ?? ''}"`)
  const proj = a?.project ?? b.project
  if (!proj) fail(422, 'project: the project the logs or trace belong to')
  const where = a ? `${a.project}/${a.environment}/${a.name}` : [proj, b.query?.environment, b.query?.app].filter(Boolean).join('/')
  const title = (b.title ?? '').trim() || { logs: `Logs of ${where} (${b.query?.range || '1h'})`, trace: `Trace ${(b.trace_id ?? '').slice(0, 8)}`, deploy: `Deploy #${b.to || 'latest'} of ${where}`, error: `Error in ${where}` }[b.kind]
  if (!title) fail(422, 'kind: logs, trace, deploy or error')
  const share = { id: Math.random().toString(16).slice(2, 14), kind: b.kind, project: proj, app: a?.id ?? '', title, members_only: b.members_only !== false, created: new Date(now).toISOString(), expires: new Date(now + ttl * 36e5).toISOString(), by: me.name, views: 0, size: 12000, chunks: 1 }
  shareStore.unshift(share)
  const token = 'fsh_' + Array.from({ length: 40 }, () => Math.floor(Math.random() * 16).toString(16)).join('')
  return { share: view(share), path: '/s/' + token, url: '', truncated: false }
}

// ---- the trash (deleted apps and databases, kept for trash_days) ----
const trashStore = {
  shop: [
    { id: 'shop--staging--search', kind: 'app', project: 'shop', environment: 'staging', name: 'search', image: 'getmeili/meilisearch:v1.11', domains: ['search.staging.shop.example.com'],
      deleted_by: 'marek', deleted: hoursAgo(20), expires: new Date(Date.now() + (7 * 24 - 20) * 36e5).toISOString(), status: 'trashed',
      _rec: { id: 'shop--staging--search', name: 'search', project: 'shop', environment: 'staging', image: 'getmeili/meilisearch:v1.11', domains: ['search.staging.shop.example.com'], status: 'running', services: [svc('web', 7700, 1, 1)] } },
    { id: 'shop--staging--cache2', kind: 'addon', project: 'shop', environment: 'staging', name: 'cache2', addon_kind: 'redis', version: '7.4',
      deleted_by: 'peter', deleted: hoursAgo(150), expires: new Date(Date.now() + 18 * 36e5).toISOString(), status: 'trashed', purge_data: true },
  ],
}
function trashMock(method, project, id, restore, url) {
  const pj = projects.find((x) => x.name === project)
  if (!pj) fail(404, `project ${project} not found`)
  const list = (trashStore[project] ??= [])
  const view = (e) => { const { _rec, ...v } = e; return structuredClone(v) }
  if (method === 'GET') return { trash_days: pj.trash_days ?? 7, items: list.map(view) }
  const i = list.findIndex((e) => e.id === id)
  if (i < 0) fail(404, `${id} is not in the trash of ${project}`)
  const e = list[i]
  if (restore) {
    if (e.kind === 'app' && e.domains?.some((d) => apps.some((a) => a.domains?.includes(d)))) fail(409, `${e.domains[0]} is used by another app`)
    if (e.kind === 'app') apps.push(e._rec ?? { id: e.id, name: e.name, project, environment: e.environment, image: e.image, domains: e.domains ?? [], status: 'deploying', services: [svc('web', 8080, 1, 0)] })
    else dbs.push(e._rec ?? { id: e.id, name: e.name, project, environment: e.environment, kind: e.addon_kind, version: e.version, status: 'running' })
    list.splice(i, 1)
    return { id: e.id, kind: e.kind, restored: true }
  }
  if (url.searchParams.get('purge_data') === 'true') e.purge_data = true
  list.splice(i, 1)
  return null
}

// ---- archiving a project (archive.go) ----
function archiveMock(method, project, verb, body) {
  const pj = projects.find((x) => x.name === project)
  if (!pj) fail(404, `project ${project} not found`)
  const pApps = apps.filter((a) => a.project === project).sort((a, b) => a.id.localeCompare(b.id))
  const pDBs = dbs.filter((d) => d.project === project).sort((a, b) => a.id.localeCompare(b.id))
  if (method === 'GET') {
    if (pj.archived) return { project, archived: structuredClone(pj.archived), unarchived: pj.unarchived }
    return { project, archived: null, unarchived: pj.unarchived, preview: {
      apps: pApps.map((a) => ({ id: a.id, environment: a.environment, paused: !!a.paused, instances: a.paused ? 0 : a.services.reduce((n, v) => n + (v.count ?? 0), 0), cron: (a.cron ?? []).filter((c) => !c.suspended).length })),
      addons: pDBs.map((d) => ({ id: d.id, environment: d.environment, kind: d.kind, backups: !!d.backup })),
      previews: !!pj.previews, pipeline: !!pj.pipeline, gitops: !!gitopsState[project], digest: !!pj.digest,
      cron_suspended: pApps.reduce((n, a) => n + (a.cron ?? []).filter((c) => !c.suspended).length, 0) } }
  }
  const at = new Date().toISOString()
  if (verb === 'archive') {
    if (pj.archived) fail(409, 'the project is archived')
    if ((body?.reason ?? '').length > 200) fail(422, 'reason: at most 200 characters')
    const paused = []
    for (const a of pApps.filter((a) => !a.paused)) {
      Object.assign(a, { paused: at, paused_by: me.name, paused_origin: 'archive', paused_counts: Object.fromEntries(a.services.map((v) => [v.name, v.count])) })
      for (const v of a.services) Object.assign(v, { count: 0, running: 0 })
      paused.push(a.id)
    }
    const databases = pDBs.map((d) => {
      const status = d.backup ? (body?.keep_backups ? 'running' : 'backing_up') : 'stopped'
      if (status !== 'running') { d._archivedStatus = d.status; d.status = 'missing'; d.running = 0 }
      return { id: d.id, status, since: at }
    })
    pj.archived = { at, by: me.name, ...(body?.reason ? { reason: body.reason } : {}), ...(body?.keep_backups ? { keep_backups: true } : {}), apps: paused, addons: databases }
    // The final backups end a moment later.
    setTimeout(() => { for (const d of pj.archived?.addons ?? []) if (d.status === 'backing_up') Object.assign(d, { status: 'stopped', since: new Date().toISOString() }) }, 4000)
    return { project, archived: structuredClone(pj.archived) }
  }
  if (!pj.archived) fail(409, 'the project is not archived')
  for (const d of pDBs) if (d._archivedStatus) { d.status = d._archivedStatus; d.running = 1; delete d._archivedStatus }
  for (const a of pApps.filter((a) => a.paused && a.paused_origin === 'archive')) {
    for (const v of a.services) v.count = v.running = a.paused_counts?.[v.name] ?? 1
    Object.assign(a, { paused: undefined, paused_by: undefined, paused_counts: undefined, paused_origin: undefined })
  }
  pj.unarchived = { at, by: me.name, archived_at: pj.archived.at, archived_by: pj.archived.by }
  delete pj.archived
  return { project, unarchived: structuredClone(pj.unarchived) }
}

// ---- approvals (protected environments) ----
const approvals = [
  { id: 'ap-3f9c21a0b7d4', project: 'shop', environment: 'production', kind: 'app', target: 'shop--production--api', action: 'update',
    summary: 'update app shop/production/api', fields: ['image', 'env.STRIPE_KEY'], method: 'PUT', path: '/api/apps/shop--production--api',
    requested_by: 'dana', via: 'token', requested: hoursAgo(0.4), status: 'pending', approvers: 'release', stale: true, required: 2, missing: 2 },
  { id: 'ap-5b20e7c1d9aa', project: 'shop', environment: 'production', kind: 'build', target: 'shop--production--web', action: 'deploy',
    summary: 'deploy build 20261219-101500-4f2a of shop/production/web', method: 'POST', path: '/api/apps/shop--production--web/builds/20261219-101500-4f2a/deploy',
    requested_by: 'git push', via: 'git', requested: hoursAgo(0.1), status: 'pending', approvers: 'release', required: 2, missing: 1,
    approvals: [{ user: 'jana', at: hoursAgo(0.05), comment: 'commits look fine' }] },
  { id: 'ap-81be0c5521fa', project: 'shop', environment: 'production', kind: 'rollout', target: 'tier=web', action: 'rollout',
    summary: 'rollout to apps labeled tier=web', fields: ['image'], method: 'POST', path: '/api/rollouts',
    requested_by: 'marek', via: 'session', requested: hoursAgo(3), status: 'pending', approvers: 'release', required: 2, missing: 2 },
  { id: 'ap-0d77e2c94b13', project: 'shop', environment: 'production', kind: 'app', target: 'shop--production--worker', action: 'update',
    summary: 'change app shop/production/worker', fields: ['services'], method: 'PATCH', path: '/api/apps/shop--production--worker',
    requested_by: 'dana', via: 'token', requested: hoursAgo(26), status: 'approved', decided_by: 'admin', decided: hoursAgo(25), comment: 'after the sale', approvers: 'release',
    required: 2, approvals: [{ user: 'jana', at: hoursAgo(25.5) }, { user: 'admin', at: hoursAgo(25), comment: 'after the sale' }] },
  { id: 'ap-c4a1f93e07b2', project: 'shop', environment: 'production', kind: 'addon', target: 'shop--production--db', action: 'update',
    summary: 'update database shop/production/db', fields: ['memory_mb'], method: 'PUT', path: '/api/addons/shop--production--db',
    requested_by: 'marek', via: 'session', requested: hoursAgo(50), status: 'rejected', decided_by: 'admin', decided: hoursAgo(49), comment: 'needs a maintenance window', approvers: 'release' },
]
// Comment threads (GET/POST/PATCH/DELETE /api/comments/{kind}/{id}[/{n}]):
// one on the web app's newest deploy, one on a pending approval, one on
// the open incident (which also lists its timeline notes).
const commentThreads = {
  'deploy/shop--production--web:3': [
    { id: 1, by: 'dana', time: hoursAgo(5), text: 'Rolled forward to fix the **cart total** for discounted bundles; see `a41f0c9`. @peter can you watch the error rate tonight?', mentions: ['peter'] },
    { id: 2, by: 'peter', time: hoursAgo(4.5), text: 'Watching. Errors back to baseline after 10 min.' },
  ],
  'approval/ap-3f9c21a0b7d4': [
    { id: 1, by: 'dana', time: hoursAgo(0.3), text: 'New Stripe key from the rotation ticket; @release please approve before 18:00.', mentions: ['release'] },
  ],
  'incident/shop--inc-7f3a91c2': [
    { id: 1, by: 'peter', time: hoursAgo(0.05), text: 'Looks like the cache node again. Restarting `redis` first.' },
  ],
}
function commentsMock(method, p, body) {
  const m = p.match(/^\/api\/comments\/(deploy|build|approval|incident)\/([^/]+)(?:\/(\d+))?$/) ?? fail(404, 'not found')
  const kind = m[1], id = decodeURIComponent(m[2]), key = `${kind}/${id}`
  const list = (commentThreads[key] ??= [])
  const mentions = (t) => [...new Set([...t.matchAll(/(?:^|[^A-Za-z0-9_@./-])@([a-z][a-z0-9-]{1,30})/g)].map((x) => x[1]))]
  const check = (t) => { t = (t ?? '').trim(); if (!t) fail(422, 'text: empty'); if (new TextEncoder().encode(t).length > 2048) fail(422, 'text: at most 2 KiB'); return t }
  const view = (c) => ({ ...c, can_edit: !c.deleted && c.by === me.name, can_delete: !c.deleted })
  const project = id.split('--')[0].startsWith('ap-') ? 'shop' : id.split('--')[0]
  if (method === 'GET' && !m[3]) {
    let cs = list.map(view)
    if (kind === 'incident') {
      const inc = oncallIncidents.find((x) => x.id === id)
      const notes = (inc?.log ?? []).filter((e) => e.kind === 'note').map((e, i) => ({ id: -(i + 1), by: e.by, time: e.time, text: e.text, source: 'timeline' }))
      cs = [...cs, ...notes].sort((a, b) => new Date(a.time) - new Date(b.time))
    }
    return { kind, id, project, label: `${kind} ${id}`, link: '', count: list.length, max: 200, comments: cs }
  }
  if (method === 'POST' && !m[3]) {
    if (list.length >= 200) fail(409, 'this thread is full (200 comments)')
    const text = check(body?.text)
    const c = { id: list.length + 1, by: me.name, time: new Date().toISOString(), text, mentions: mentions(text) }
    list.push(c)
    return view(c)
  }
  const c = list.find((x) => x.id === +m[3] && !x.deleted) ?? fail(404, 'no such comment')
  if (method === 'PATCH') {
    if (c.by !== me.name) fail(403, 'only its author edits a comment')
    Object.assign(c, { text: check(body?.text), edited: new Date().toISOString() })
    c.mentions = mentions(c.text)
    return view(c)
  }
  if (method === 'DELETE') {
    Object.assign(c, { text: '', mentions: undefined, deleted: true, deleted_by: me.name })
    return view(c)
  }
  fail(405, 'method')
}

function approvalsMock(method, p, body, url) {
  let dm
  if ((dm = p.match(/^\/api\/approvals\/([^/]+)\/diff$/))) {
    const a = approvals.find((x) => x.id === decodeURIComponent(dm[1])) ?? fail(404, 'no such approval')
    if (a.kind === 'build') return { changes: [{ path: 'image', kind: 'changed', from: 'ghcr.io/acme/shop:1.14.2', to: 'ghcr.io/acme/shop:1.15.0' }],
      commits: { available: true, commits: mockCommits.map((c, k) => ({ ...c, time: new Date(Date.now() - (3 - k) * 3600e3).toISOString(), url: `https://github.com/acme/shop-web/commit/${c.sha}` })), total: 5, url: 'https://github.com/acme/shop-web/compare/7c1e2a9...4f2a8b1' } }
    if (a.kind !== 'app') return { changes: null, commits: { available: false, reason: 'only changes to existing apps have a diff' } }
    return { changes: (a.fields ?? []).map((f) => (f.startsWith('env.') ? { path: f, kind: 'changed' } : f === 'image' ? { path: 'image', kind: 'changed', from: 'ghcr.io/acme/shop-api:2.3.0', to: 'ghcr.io/acme/shop-api:2.4.0' } : { path: f === 'services' ? 'services[worker].count' : f, kind: 'changed', from: '1', to: '2' })),
      commits: { available: false, reason: 'the app is not built from a repository' } }
  }
  const view = (a) => ({ ...structuredClone(a), ...(a.status === 'pending' ? { expires: new Date(Date.parse(a.requested) + 7 * 86400e3).toISOString() } : {}) })
  if (p === '/api/approvals') {
    const q = url.searchParams
    return approvals.filter((a) => (!q.get('status') || a.status === q.get('status')) && (!q.get('project') || a.project === q.get('project')) &&
      (!q.get('target') || a.target === q.get('target'))).map(view)
  }
  const m = p.match(/^\/api\/approvals\/([^/]+)(?:\/(approve|reject))?$/)
  const a = approvals.find((x) => x.id === m?.[1]) ?? fail(404, 'no such approval')
  if (!m[2]) return view(a)
  if (a.status !== 'pending') fail(409, `the change is ${a.status}`)
  if (m[2] === 'approve' && a.stale && !body?.force && (a.approvals?.length ?? 0) + 1 >= (a.required ?? 1)) fail(409, `${a.target.replaceAll('--', '/')} changed since ${a.requested_by} asked for this change: review it again and approve with force to apply it anyway`, { stale: true })
  if (m[2] === 'approve') {
    // Required approvals: each user once; the last one applies the change.
    if ((a.approvals ?? []).some((v) => v.user === 'admin')) fail(409, `you approved this change already (${a.approvals.length} of ${a.required ?? 1}): ${a.missing} more approval(s) needed`)
    a.approvals = [...(a.approvals ?? []), { user: 'admin', at: new Date().toISOString(), ...(body?.comment ? { comment: body.comment } : {}) }]
    a.missing = Math.max(0, (a.required ?? 1) - a.approvals.length)
    if (a.missing > 0) return { approval: view(a), status: 'partially approved', approvals: a.approvals.length, required: a.required, missing: a.missing,
      message: `approved ${a.approvals.length} of ${a.required}: ${a.missing} more approval(s) needed` }
  }
  delete a.stale
  delete a.missing
  Object.assign(a, { status: m[2] === 'approve' ? 'approved' : 'rejected', decided_by: 'admin', decided: new Date().toISOString(), comment: body?.comment ?? '' })
  return m[2] === 'approve' ? { approval: view(a), result: {} } : view(a)
}

// Just-in-time access: one request waiting for peter (an admin), one in
// force, a rejected one. Peter's own requests are approved by "release".
const hAgo = (h) => new Date(Date.now() - h * 36e5).toISOString()
const accessReqs = [
  { id: 'ac-4f1e9a', user: 'jana', project: 'shop', role: 'admin', hours: 2, reason: 'rotate the production database password', status: 'pending', created: hAgo(0.3) },
  { id: 'ac-77c2d0', user: 'marek', project: 'shop', role: 'deployer', hours: 4, reason: 'hotfix for checkout totals', status: 'approved', created: hAgo(1.5), decided_by: 'peter', decided: hAgo(1.4), until: new Date(Date.now() + 2.6 * 36e5).toISOString() },
  { id: 'ac-0b93aa', user: 'jana', project: 'shop', role: 'admin', hours: 8, reason: 'look around', status: 'rejected', created: hAgo(50), decided_by: 'peter', decided: hAgo(49), note: 'ask for deployer' },
]
function accessState(a) {
  const now = Date.now()
  if (a.status === 'approved' && Date.parse(a.until) <= now) return 'expired'
  if (a.status === 'pending' && Date.parse(a.created) + 24 * 36e5 <= now) return 'expired'
  return a.status
}
function accessView(a) {
  const state = accessState(a)
  return { ...structuredClone(a), state, can_decide: a.user !== me.name && (state === 'pending' || state === 'approved') }
}
function syncElevations() {
  const els = accessReqs.filter((a) => a.kind !== 'session' && a.user === me.name && accessState(a) === 'approved').map((a) => ({ id: a.id, project: a.project, role: a.role, until: a.until }))
  if (els.length) me.elevations = els; else delete me.elevations
}
// What a session in an app or database needs (the project's terminal
// policy); session requests are access requests of kind "session".
function sessionAccessMock(id) {
  const [project, env] = id.split('--')
  const pr = projects.find((x) => x.name === project)
  const t = pr?.terminal ?? {}
  const prot = !!pr?.protected?.some((x) => x.environment === env)
  const mine = accessReqs.filter((a) => a.kind === 'session' && a.user === me.name && a.target === id)
  const grant = mine.find((a) => accessState(a) === 'approved')
  const open = mine.find((a) => accessState(a) === 'pending')
  return {
    require_reason: !!t.require_reason, require_recording: !!t.require_recording, require_approval: !!t.require_approval && prot, protected: prot,
    environment: env, min_minutes: 15, max_minutes: t.max_minutes || 240,
    ...(grant ? { grant: { id: grant.id, until: grant.until, reason: grant.reason, decided_by: grant.decided_by } } : {}),
    ...(open ? { request: { id: open.id, created: open.created, minutes: open.minutes, reason: open.reason } } : {}),
    ...(lockdownRec.on && (lockdownRec.scope === 'cluster' || lockdownRec.scope === project)
      ? (me.role === 'admin' ? { lockdown: true, require_reason: true } : { lockdown: true, lockdown_refused: true }) : {}),
  }
}
function accessMock(method, p, body) {
  if (method === 'GET') return { requests: accessReqs.map(accessView).sort((a, b) => b.created.localeCompare(a.created)), elevations: me.elevations ?? [] }
  if (p === '/api/access' && body?.kind === 'session') {
    const info = sessionAccessMock(body.target)
    if (!info.require_approval) fail(422, `sessions in ${body.target} need no approval`)
    if (!(body.minutes >= 15 && body.minutes <= info.max_minutes)) fail(422, `minutes: 15-${info.max_minutes}`)
    if (!(body.reason?.trim().length >= 3)) fail(422, 'reason: 3-500 characters')
    if (info.request || info.grant) fail(409, 'conflict: a request is pending or in force')
    const [project, environment] = body.target.split('--')
    const a = { id: 'ac-' + Math.random().toString(16).slice(2, 8), kind: 'session', user: me.name, project, environment, target: body.target, minutes: body.minutes, reason: body.reason.trim(), status: 'pending', created: new Date().toISOString() }
    setTimeout(() => Object.assign(a, { status: 'approved', decided_by: 'release-lead', decided: new Date().toISOString(), until: new Date(Date.now() + a.minutes * 6e4).toISOString() }), 8000)
    accessReqs.unshift(a)
    return accessView(a)
  }
  if (p === '/api/access') {
    const pr = projects.find((x) => x.name === body.project) ?? fail(404, `no project "${body.project}"`)
    if (!pr.access) fail(422, `project ${pr.name} takes no access requests (set access in its settings)`)
    if (!['deployer', 'admin'].includes(body.role)) fail(422, 'role: deployer or admin')
    if (!(body.hours >= 1 && body.hours <= pr.access.max_hours)) fail(422, `hours: 1-${pr.access.max_hours} in project ${pr.name}`)
    if (!body.reason?.trim()) fail(422, 'reason: why, in up to 500 characters')
    if (body.break_glass && !pr.access.break_glass) fail(422, `project ${pr.name} does not allow break glass`)
    if (accessReqs.some((a) => a.user === me.name && a.project === pr.name && accessState(a) === 'pending')) fail(409, 'conflict: a request is pending')
    const now = new Date()
    const a = { id: 'ac-' + Math.random().toString(16).slice(2, 8), user: me.name, project: pr.name, role: body.role, hours: body.hours, reason: body.reason.trim(), status: 'pending', created: now.toISOString() }
    if (body.break_glass) Object.assign(a, { break_glass: true, status: 'approved', decided_by: me.name, decided: a.created, until: new Date(+now + body.hours * 36e5).toISOString() })
    else setTimeout(() => { Object.assign(a, { status: 'approved', decided_by: 'release-lead', decided: new Date().toISOString(), until: new Date(Date.now() + a.hours * 36e5).toISOString() }); syncElevations() }, 8000)
    accessReqs.unshift(a)
    syncElevations()
    return accessView(a)
  }
  const [, , , id, action] = p.split('/')
  const a = accessReqs.find((x) => x.id === id) ?? fail(404, 'no such request')
  const now = new Date().toISOString()
  const state = accessState(a)
  if (action === 'approve' || action === 'reject') {
    if (a.user === me.name) fail(403, 'your own request: someone else decides it')
    if (state !== 'pending') fail(409, `the request is ${state}`)
    Object.assign(a, { status: action === 'approve' ? 'approved' : 'rejected', decided_by: me.name, decided: now, note: body?.note })
    if (action === 'approve') a.until = new Date(Date.now() + (a.kind === 'session' ? a.minutes * 6e4 : a.hours * 36e5)).toISOString()
  } else if (action === 'revoke') {
    if (state !== 'approved') fail(409, `the request is ${state}, not in force`)
    Object.assign(a, { status: 'revoked', revoked_by: me.name, revoked: now })
  } else if (action === 'cancel') {
    if (state !== 'pending') fail(409, `the request is ${state}`)
    Object.assign(a, { status: 'cancelled', revoked: now })
  } else fail(404, 'unknown action')
  syncElevations()
  return accessView(a)
}
// Service level objectives: made-up budgets per objective (web: latency
// burning fast after a slow deploy; api: healthy), hourly burn history.
function sloViews(ids, history) {
  const out = []
  for (const id of ids) {
    let a
    try { a = appDetail(id).app } catch { continue }
    for (const sv of a.services ?? []) {
      if (!sv.slo) continue
      const o = sv.slo, win = o.window ?? '7d'
      const mk = (kind, objective, target, left, burns, good, requests) => {
        const fast = Math.min(burns['1h'], burns['5m']) >= 14.4, slow = Math.min(burns['6h'], burns['30m']) >= 6
        const days = win === '28d' ? 28 : 7
        const h = days * 24 / burns['1h']
        return { kind, objective, target, good, requests, budget_left: left, burn: burns, exhausted: left <= 0, fast_burn: fast, slow_burn: slow,
          budget_lasts: burns['1h'] > 0 ? (h >= 48 ? `${Math.round(h / 24)} days` : `${Math.round(h)}h`) : undefined }
      }
      const objectives = []
      const hot = id === 'shop--production--web'
      if (o.availability) objectives.push(mk('availability', `availability ${o.availability}%`, o.availability, hot ? 0.62 : 0.91, hot ? { '5m': 0.4, '30m': 0.6, '1h': 0.7, '6h': 1.1 } : { '5m': 0.2, '30m': 0.3, '1h': 0.25, '6h': 0.4 }, hot ? 99.962 : 99.995, hot ? 1840211 : 912004))
      if (o.latency) objectives.push(mk('latency', `p${o.latency.percentile} under ${o.latency.ms} ms`, o.latency.percentile, 0.18, { '5m': 17.2, '30m': 9.4, '1h': 15.1, '6h': 6.8 }, 95.9, 1840211))
      const now = Math.floor(Date.now() / 3600e3) * 3600
      const n = win === '28d' ? 672 : 168
      const hist = history ? objectives.flatMap((ob) => Array.from({ length: n }, (_, i) => {
        const t = now - (n - 1 - i) * 3600
        const base = ob.kind === 'latency' ? (i > n - 8 ? 12 + 4 * Math.sin(i) : 0.6 + 0.3 * Math.sin(i / 9)) : 0.5 + 0.35 * Math.sin(i / 13) + (i % 97 === 0 ? 3 : 0)
        return { t, kind: ob.kind, burn: Math.max(0, +base.toFixed(3)) }
      })) : undefined
      out.push({ app: a.id, project: a.project, environment: a.environment, service: sv.name, window: win, slo: o, objectives, ...(hist ? { history: hist } : {}) })
    }
  }
  return out
}
// The edge's WAF log (GET /api/edge/waf): a few blocked scans on the
// production shop, would-block matches on staging (detect mode).
function wafMock(domain) {
  const min = 6e4, now = Date.now()
  const rules = {
    xss: [{ id: 941100, msg: 'XSS Attack Detected via libinjection', severity: 'critical', data: 'Matched Data: XSS data found within ARGS:q: <script>alert(1)</script>' }, { id: 941110, msg: 'XSS Filter - Category 1: Script Tag Vector', severity: 'critical' }],
    sqli: [{ id: 942100, msg: 'SQL Injection Attack Detected via libinjection', severity: 'critical', data: "Matched Data: s&sos found within ARGS:id: 1' or '1'='1" }],
    lfi: [{ id: 930120, msg: 'OS File Access Attempt', severity: 'critical', data: 'Matched Data: etc/passwd found within ARGS:file: ../../etc/passwd' }, { id: 932160, msg: 'Remote Command Execution: Unix Shell Code Found', severity: 'critical' }],
    json: [{ id: 942200, msg: 'Detects MySQL comment-/space-obfuscated injections and backtick termination', severity: 'critical', data: 'Matched Data: ,"note":"` found within ARGS_POST:json.note' }],
  }
  const rows = [
    ['shop.example.com', 'blocked', '/search?q=%3Cscript%3Ealert(1)%3C%2Fscript%3E', '198.51.100.23', 'xss', 15, 3],
    ['shop.example.com', 'blocked', "/products?id=1'%20or%20'1'='1", '198.51.100.23', 'sqli', 5, 4],
    ['shop.example.com', 'blocked', '/download?file=../../etc/passwd', '203.0.113.90', 'lfi', 10, 22],
    ['staging.shop.example.com', 'would_block', '/api/notes', '192.0.2.14', 'json', 5, 41],
    ['staging.shop.example.com', 'matched', '/api/notes', '192.0.2.14', 'json', 0, 95],
    ['shop.example.com', 'blocked', '/wp-login.php?redirect=%3Cscript%3E', '203.0.113.90', 'xss', 10, 180],
  ]
  const recent = rows.filter((r) => !domain || r[0] === domain).map(([d, outcome, uri, client, kind, score, ago], i) => ({
    time: new Date(now - ago * min).toISOString(), node: i % 2 ? 'edge-2' : 'edge-1', domain: d, uri, client,
    id: `${d}_${(1e8 + i * 7919).toString(16)}-mock`, outcome, ...(score ? { score } : {}), rules: rules[kind] }))
  const by = {}
  for (const r of recent) {
    const x = (by[r.domain] ??= { domain: r.domain, blocked: 0, would_block: 0, matched: 0, hits: {} })
    x[r.outcome]++
    for (const ru of r.rules) (x.hits[ru.id] ??= { id: ru.id, msg: ru.msg, count: 0 }).count++
  }
  const domains = Object.values(by).map(({ hits, ...x }) => ({ ...x, top_rules: Object.values(hits).sort((a, b) => b.count - a.count).slice(0, 5) }))
  return { checked: new Date().toISOString(), nodes: ['edge-1', 'edge-2'], since: recent.at(-1)?.time ?? null, domains, recent }
}
// Size presets (#834): the defaults until an admin saves a list; shop
// adds a bigger size and offers only some.
const defaultSizes = [
  { name: 'xs', cpu: 100, memory_mb: 128, memory_max_mb: 256 },
  { name: 's', cpu: 200, memory_mb: 256, memory_max_mb: 512 },
  { name: 'm', cpu: 500, memory_mb: 512, memory_max_mb: 1024 },
  { name: 'l', cpu: 1000, memory_mb: 1024, memory_max_mb: 2048 },
  { name: 'xl', cpu: 2000, memory_mb: 2048, memory_max_mb: 4096 },
]
let sizeRec = null

// Cluster prices for cost estimates (PUT /api/pricing): derived from a
// server's monthly price.
let pricing = { currency: 'EUR', cpu_ghz_month: 1.6, memory_gb_month: 1, volume_gb_month: 0.05, volume_size_gb: 10, gpu_hour: 0.6, node: { name: '4 vCPU / 16 GB server', monthly: 32, cpu_ghz: 10, memory_gb: 16 }, updated_by: 'admin' }

// Monthly cost reports: the last six months (the running one partial).
function costMonths() {
  const d = new Date()
  return Array.from({ length: 6 }, (_, i) => new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() - i, 1)).toISOString().slice(0, 7))
}

function costReportMock(pr, month, generated) {
  const r2 = (x) => Math.round(x * 100) / 100
  const start = new Date(`${month}-01T00:00:00Z`)
  const end = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 1))
  const final = end <= new Date()
  const to = final ? end : new Date()
  const monthHours = (end - start) / 3600e3, hours = Math.round(((to - start) / 3600e3) * 10) / 10, share = hours / monthHours
  // Older months a little cheaper: the project grew.
  const age = costMonths().indexOf(month), grow = 1 - 0.06 * Math.max(0, age)
  const cost = (cpu, mb, vols, f = 1) => {
    const c = { cpu: r2((cpu / 1000) * pricing.cpu_ghz_month * f), memory: r2((mb / 1024) * pricing.memory_gb_month * f), volumes: r2(vols * pricing.volume_size_gb * pricing.volume_gb_month * f) }
    return { ...c, total: r2(c.cpu + c.memory + c.volumes) }
  }
  const items = []
  for (const a of apps.filter((x) => x.project === pr.name)) {
    let n = 0, cpu = 0, mb = 0, vols = 0
    for (const sv of a.services ?? []) { const k = sv.count ?? 1; n += k; cpu += k * (sv.cpu || 200) * grow; mb += k * (sv.memory_mb || 256) * grow; vols += sv.volumes?.length ?? 0 }
    items.push({ id: a.id, kind: 'app', environment: a.environment, instances: Math.round(n * grow * 10) / 10, cpu: Math.round(cpu), memory_mb: Math.round(mb), volumes: vols,
      reserved: cost(cpu, mb, vols, share), used: cost(cpu * 0.35, mb * 0.6, vols, share), used_cpu: Math.round(cpu * 0.35), used_memory_mb: Math.round(mb * 0.6) })
  }
  for (const d of dbs.filter((x) => x.project === pr.name)) {
    items.push({ id: d.id, kind: 'addon', environment: d.environment, instances: 1, cpu: 500, memory_mb: 512, volumes: 1,
      reserved: cost(500, 512, 1, share), used: cost(120, 300, 1, share), used_cpu: 120, used_memory_mb: 300 })
  }
  items.sort((a, b) => b.reserved.total - a.reserved.total || a.id.localeCompare(b.id))
  const add = (a, b) => ({ cpu: r2(a.cpu + b.cpu), memory: r2(a.memory + b.memory), volumes: r2(a.volumes + b.volumes), total: r2(a.total + b.total) })
  const zero = () => ({ cpu: 0, memory: 0, volumes: 0, total: 0 })
  const sum = (list) => {
    const s = { reserved: zero(), used: zero(), monthly: zero() }
    for (const it of list) { s.reserved = add(s.reserved, it.reserved); s.used = add(s.used, it.used); s.monthly = add(s.monthly, share ? { cpu: r2(it.reserved.cpu / share), memory: r2(it.reserved.memory / share), volumes: r2(it.reserved.volumes / share), total: r2(it.reserved.total / share) } : zero()) }
    return s
  }
  const environments = Object.fromEntries([...new Set(items.map((i) => i.environment))].map((e) => [e, sum(items.filter((i) => i.environment === e))]))
  const total = sum(items)
  const b = pr.budget
  const withBudget = (s, amount) => {
    if (!amount) return
    const actual = b.basis === 'running' ? s.used.total : s.reserved.total
    Object.assign(s, { budget: amount, actual, percent: Math.round((actual / amount) * 1000) / 10, forecast: r2(s.monthly.total * 0.95) })
  }
  if (b) {
    withBudget(total, b.monthly)
    for (const [e, v] of Object.entries(b.environments ?? {})) withBudget((environments[e] ??= sum([])), v)
  }
  const notes = []
  if (generated) notes.push('Generated now: includes a sample of this moment, which is not stored.')
  if (!final) notes.push(`The month is not over: the costs up to ${to.toUTCString().slice(5, 22)}.`)
  if (age === 3) notes.push('Used costs from 690 of 720 samples: the metrics were not always there.')
  const samples = Math.round(hours)
  return { project: pr.name, month, status: final ? 'final' : 'partial', from: start.toISOString(), to: to.toISOString(), hours, month_hours: monthHours,
    samples: samples + (generated ? 1 : 0), used_samples: samples + (generated ? 1 : 0) - (age === 3 ? 30 : 0), currency: pricing.currency, pricing,
    ...(b ? { budget_basis: b.basis ?? 'reserved' } : {}), items, environments, total, notes }
}

function costReportCSV(r) {
  const f2 = (v) => (v == null ? '' : v.toFixed(2))
  const rows = [['month', 'status', 'from', 'to', 'project', 'environment', 'kind', 'id', 'instances', 'cpu_mhz', 'memory_mb', 'volumes', 'reserved_cpu', 'reserved_memory', 'reserved_volumes', 'reserved_total', 'used_total', 'budget', 'currency']]
  const row = (env, kind, id, n, cpu, mb, vol, c, used, budget) => rows.push([r.month, r.status, r.from.replace('.000', ''), r.to.replace(/\.\d+Z$/, 'Z'), r.project, env, kind, id, n, cpu, mb, vol, f2(c.cpu), f2(c.memory), f2(c.volumes), f2(c.total), f2(used?.total), f2(budget), r.currency])
  for (const it of r.items) row(it.environment, it.kind, it.id, it.instances, it.cpu, it.memory_mb, it.volumes, it.reserved, it.used)
  for (const [e, s] of Object.entries(r.environments).sort(([a], [b]) => a.localeCompare(b))) row(e, 'environment', '', '', '', '', '', s.reserved, s.used, s.budget)
  row('', 'project', '', '', '', '', '', r.total.reserved, r.total.used, r.total.budget)
  return rows.map((x) => x.join(',')).join('\n') + '\n'
}

// Global search over the mock's records, ranked like the server
// (internal/server/search.go): exact > prefix > word start > anywhere.
// Notes per app and database (Markdown, the previous 10 versions kept).
const notesMockState = {
  'shop--production--web': {
    text: '# Runbook\n\nOwners: **payments team** (#shop-oncall).\n\n## When checkout errors spike\n\n1. Look at the `api` logs for `stripe` timeouts.\n2. Roll back with `flotila rollback shop/production/web`.\n3. Page Eva if it lasts more than 10 minutes.\n\n## When it is slow\n\n- Check the connections of the `orders` database and slow queries.\n- Scale `web` to 4 instances while it lasts.\n\nDashboards: [Grafana](https://grafana.example.com/d/shop) and [Stripe status](https://status.stripe.com).',
    versions: [
      { version: 2, by: 'peter', updated: hoursBack(24 * 3), text: '# Runbook\n\nOwners: payments team.\n\nRoll back with `flotila rollback shop/production/web`.' },
      { version: 1, by: 'eva', updated: hoursBack(24 * 30), text: 'Owners: payments team.' },
    ],
    version: 3, by: 'eva', updated: hoursBack(5),
  },
  'shop--production--main': {
    text: 'Primary for orders. **Never** run `VACUUM FULL` during the day.\n\n- Replica `main--ro` serves the reports\n- Restore drills every Sunday',
    versions: [], version: 1, by: 'peter', updated: hoursBack(24 * 12),
  },
}
function noteView(id) {
  const n = notesMockState[id]
  const kind = dbs.some((d) => d.id === id) ? 'addon' : 'app'
  if (!n) return { kind, id, text: '', version: 0, history: [] }
  return { kind, id, text: n.text, version: n.version, by: n.by, updated: n.updated,
    history: n.versions.map(({ text, ...v }) => ({ ...v, bytes: text.length })) }
}
function notesMock(method, p, body) {
  const m = p.match(/^\/api\/(apps|addons)\/([^/]+)\/notes(?:\/versions\/(\d+))?$/)
  if (!m) return undefined
  const id = decodeURIComponent(m[2])
  if (!(m[1] === 'apps' ? apps : dbs).some((x) => x.id === id)) fail(404, 'not found')
  if (m[3]) {
    const v = notesMockState[id]?.versions.find((x) => x.version === +m[3]) ?? fail(404, 'version not kept')
    return { ...v, bytes: v.text.length }
  }
  if (method === 'GET') return noteView(id)
  const text = (body?.text ?? '').replace(/\r\n/g, '\n').trimEnd()
  if (new TextEncoder().encode(text).length > 32 << 10) fail(422, 'text: at most 32 KiB')
  const cur = notesMockState[id] ?? { text: '', versions: [], version: 0 }
  if (body?.version != null && body.version !== cur.version) fail(409, `the note was changed meanwhile (version ${cur.version} by ${cur.by}); reload it`)
  if (cur.text === text) return noteView(id)
  const versions = cur.version ? [{ version: cur.version, by: cur.by, updated: cur.updated, text: cur.text }, ...cur.versions].slice(0, 10) : []
  notesMockState[id] = { text, versions, version: cur.version + 1, by: me.name, updated: new Date().toISOString() }
  return noteView(id)
}

function mockSearch(q, limit) {
  q = q.trim()
  if (!q) fail(400, 'q: what to search for')
  if (q.length > 100) fail(400, 'q: at most 100 characters')
  const ql = q.toLowerCase(), paths = ql.includes('/')
  const rank = (s) => {
    s = (s ?? '').toLowerCase()
    if (!s) return 0
    if (s === ql) return 4
    if (s.startsWith(ql)) return 3
    let best = 0
    for (let i = s.indexOf(ql); i >= 0; i = s.indexOf(ql, i + 1)) {
      if (!/[\p{L}\p{N}]/u.test(s[i - 1])) return 2
      best = 1
    }
    return best
  }
  const best = (...keys) => Math.max(0, ...keys.map(rank))
  const names = ['', 'substring', 'word', 'prefix', 'exact']
  const types = ['app', 'addon', 'project', 'environment', 'service', 'domain', 'status_page', 'check', 'note', 'team', 'user']
  const by = {}
  const add = (r, x) => { if (r > 0) (by[x.type] ??= []).push({ ...x, match: names[r], rank: r }) }
  const where = (p, e) => `${p} / ${e}`
  const enc = encodeURIComponent
  for (const p of projects) {
    add(rank(p.name), { type: 'project', id: p.name, title: p.name, subtitle: p.description || `${p.environments.length} environments`, url: `#/p/${enc(p.name)}/${enc(p.environments[0])}`, project: p.name })
    for (const e of p.environments)
      add(best(e, paths ? `${p.name}/${e}` : ''), { type: 'environment', id: `${p.name}/${e}`, title: where(p.name, e), subtitle: 'environment', url: `#/p/${enc(p.name)}/${enc(e)}`, project: p.name, environment: e })
  }
  for (const a of apps) {
    const u = `#/apps/${enc(a.id)}`, ctx = { project: a.project, environment: a.environment }
    add(best(a.name, paths ? `${a.project}/${a.environment}/${a.name}` : ''), { type: 'app', id: a.id, title: a.name, subtitle: where(a.project, a.environment), url: u, ...ctx })
    for (const sv of a.services) if (sv.name !== a.name)
      add(rank(sv.name), { type: 'service', id: `${a.id}/${sv.name}`, title: sv.name, subtitle: `service of ${a.name} · ${where(a.project, a.environment)}`, url: u, ...ctx })
    for (const d of new Set(a.domains)) add(rank(d), { type: 'domain', id: d, title: d, subtitle: `${a.name} · ${where(a.project, a.environment)}`, url: u, ...ctx })
  }
  for (const d of dbs)
    add(best(d.name, paths ? `${d.project}/${d.environment}/${d.name}` : ''), { type: 'addon', id: d.id, title: d.name, subtitle: `${d.kind} · ${where(d.project, d.environment)}`, url: `#/addons/${enc(d.id)}`, project: d.project, environment: d.environment })
  for (const p of statusPagesMock)
    add(best(p.name, p.title, p.domain), { type: 'status_page', id: p.name, title: p.title || p.name, subtitle: `status page · ${p.project}`, url: `#/uptime/pages/${enc(p.name)}`, project: p.project })
  for (const [id, n] of Object.entries(notesMockState)) {
    const o = apps.find((a) => a.id === id) ?? dbs.find((d) => d.id === id)
    if (!o || !n.text) continue
    const i = Math.max(0, n.text.toLowerCase().indexOf(ql) - 25), snip = n.text.slice(i, i + 80).split(/\s+/).join(' ')
    add(Math.min(rank(n.text), 2), { type: 'note', id, title: `${o.name} notes`, subtitle: (i > 0 ? '…' : '') + snip + (i + 80 < n.text.length ? '…' : ''),
      url: `#/${apps.includes(o) ? 'apps' : 'addons'}/${enc(id)}`, project: o.project, environment: o.environment })
  }
  for (const c of checksMock)
    add(best(c.name, c.target), { type: 'check', id: c.id, title: c.name, subtitle: `${c.type} check · ${c.project}`, url: `#/uptime/checks/${enc(c.id)}`, project: c.project })
  if (me.role === 'admin') {
    for (const u of users) add(rank(u.name), { type: 'user', id: u.name, title: u.name, subtitle: u.role, url: '#/users' })
    for (const t of teams) add(rank(t.name), { type: 'team', id: t.name, title: t.name, subtitle: t.description || 'team', url: '#/users' })
  }
  const order = (a, b) => b.rank - a.rank || types.indexOf(a.type) - types.indexOf(b.type) || a.title.length - b.title.length || a.title.localeCompare(b.title)
  let out = [], truncated = false
  for (const l of Object.values(by)) { l.sort(order); if (l.length > 8) truncated = true; out.push(...l.slice(0, 8)) }
  out.sort(order)
  if (out.length > limit) { truncated = true; out = out.slice(0, limit) }
  return { query: q, results: out.map(({ rank: _, ...r }) => r), truncated }
}

// Release pipeline view (GET /api/projects/{p}/pipeline): shop/web is held
// by a firing alert after its soak, api soaks, cron runs only in production.
function mockPipeline(pr) {
  const pl = pr.pipeline
  if (!pl?.stages?.length) return { project: pr.name, pipeline: null, apps: [] }
  const now = Date.now(), iso = (ms) => new Date(now + ms).toISOString()
  const envs = pl.stages.map((s) => s.environment)
  const names = [...new Set(apps.filter((a) => a.project === pr.name && envs.includes(a.environment) && (!pl.apps?.length || pl.apps.includes(a.name))).map((a) => a.name))].sort()
  const soakMs = (v) => (/d$/.test(v) ? parseInt(v) * 864e5 : ((+(v.match(/(\d+)h/)?.[1] ?? 0)) * 3600 + (+(v.match(/(\d+)m/)?.[1] ?? 0)) * 60) * 1000)
  const out = names.map((n) => {
    const stages = pl.stages.map((st) => {
      const a = apps.find((x) => x.project === pr.name && x.environment === st.environment && x.name === n)
      if (!a) return { environment: st.environment, deploy: 'missing' }
      const image = a.image || (n === 'api' ? 'ghcr.io/acme/shop-api:2.4.0-rc2' : '')
      const healthy = n === 'api' && st.environment === envs[0] ? -80 * 60e3 : n === 'web' && st.environment === envs[0] ? -3.2 * 3600e3 : -4 * 864e5
      return { environment: st.environment, id: a.id, image, deploy: 'healthy', healthy_since: iso(healthy) }
    })
    pl.stages.slice(0, -1).forEach((st, i) => {
      const src = stages[i], dst = stages[i + 1], to = pl.stages[i + 1].environment
      const mv = { to, soak: st.soak, status: 'none' }
      if (n === 'web') Object.assign(mv, { promoted: iso(-3 * 864e5), promoted_image: dst.image })
      if (src.deploy === 'missing') { src.next = mv; return }
      const until = new Date(new Date(src.healthy_since).getTime() + soakMs(st.soak)).toISOString()
      if (dst.deploy === 'missing') Object.assign(mv, { status: 'no_target', reason: 'no app of that name in the next stage' })
      else if (src.image === dst.image) mv.status = 'in_sync'
      else if (new Date(until) > now) Object.assign(mv, { status: 'soaking', soak_until: until })
      else if (pl.paused) Object.assign(mv, { status: 'paused', reason: 'the pipeline is paused', soak_until: until })
      else if (n === 'web' && !st.allow_alerts) Object.assign(mv, { status: 'held', hold: 'alert', reason: 'firing alert error_rate: 5xx responses 3.4% of requests on web (over 2%)', soak_until: until })
      else Object.assign(mv, { status: 'pending_approval', reason: 'waits for approval apr-' + n, approval: 'apr-' + n, soak_until: until })
      src.next = mv
    })
    return { name: n, stages }
  })
  return { project: pr.name, pipeline: structuredClone(pl), checked: new Date(now - 12e3).toISOString(), apps: out }
}

// ---- first-run setup (GET/PATCH /api/setup, POST /api/setup/admin) ----
// Done comes from the demo's state; skips and the dismissal are kept here.
const setupRec = { skipped: {}, dismissed: null }
function setupMock(method, p, body) {
  if (me.role !== 'admin') fail(403, 'forbidden')
  if (p === '/api/setup/admin') {
    const { username = '', password = '' } = body ?? {}
    if (!/^[a-z0-9][a-z0-9-]{1,30}$/.test(username)) fail(422, `username "${username}": 2-31 lowercase letters, digits, dashes`)
    if (['root', 'dev'].includes(username)) fail(422, `username "${username}" is reserved`)
    mockPassword(password, [username])
    if (users.some((u) => u.name === username)) fail(409, `user ${username} exists: sign in as ${username}, or pick another name`)
    users.push({ name: username, role: 'admin', has_password: true, tokens: 0, created: new Date().toISOString(), projects: [], totp: false, passkeys: 0, sso: {}, bindings: [] })
    me.name = username; me.role = 'admin'
    return { name: username, role: 'admin' }
  }
  const by = me.name
  // "project" (a first project) of earlier releases became first_app.
  const alias = (id) => (id === 'project' ? 'first_app' : id)
  if (method === 'PATCH') {
    const ids = ['admin', 'first_app', 'backups', 'notifications', 'registry', 'apps_domain']
    if (!body?.steps && body?.dismissed === undefined) fail(422, 'nothing to change: {"steps": {"backups": "skipped"}} or {"dismissed": true}')
    for (const [raw, state] of Object.entries(body.steps ?? {})) {
      const id = alias(raw)
      if (!ids.includes(id)) fail(422, `steps: "${raw}" is not a step (${ids.join(', ')})`)
      if (state === 'todo') delete setupRec.skipped[id]
      else if (state === 'skipped') setupRec.skipped[id] ??= { at: new Date().toISOString(), by }
      else fail(422, `steps.${raw}: "${state}" is not skipped or todo`)
    }
    if (body.dismissed === false) setupRec.dismissed = null
    else if (body.dismissed) setupRec.dismissed ??= { at: new Date().toISOString(), by }
  }
  const admins = users.filter((u) => u.role === 'admin' && !u.disabled).map((u) => u.name)
  const facts = {
    admin: [admins.length > 0, !admins.length ? 'no admin account yet' : admins.length === 1 ? `admin ${admins[0]}` : `${admins.length} admins`],
    first_app: [apps.length > 0, !apps.length ? 'no app yet: a template or an image' : apps.length === 1 ? apps[0].id.replaceAll('--', '/') : `${apps.length} apps`],
    backups: [!!backupRepo.configured, backupRepo.configured ? backupRepo.repository : 'no repository: scheduled backups fail'],
    notifications: [channels.length > 0, channels.length ? channels.map((c) => c.name).sort().join(', ') : 'no channel: failures and alerts reach nobody'],
    registry: [!!(regMock.address || regMock.domain), regMock.address || regMock.domain || 'none: apps run images only (no git or local builds)'],
    apps_domain: [!!appsDomainMock, appsDomainMock ? '*.' + appsDomainMock.domain : 'none: every web app needs its own domain and DNS record'],
  }
  const titles = { admin: ['Admin account', 'start'], first_app: ['Deploy your first app', 'start'], backups: ['Backup repository', 'production'], notifications: ['Notification channel', 'production'], registry: ['Build registry', 'production'], apps_domain: ['Apps domain', 'production'] }
  const steps = Object.entries(titles).map(([id, [title, group]]) => {
    const [done, detail] = facts[id]
    const skipped = setupRec.skipped[id]
    return { id, title, group, state: done ? 'done' : skipped ? 'skipped' : 'todo', detail, ...(!done && skipped ? { skipped: { ...skipped } } : {}) }
  })
  const done = steps.filter((x) => x.state !== 'todo').length
  return { steps, done, total: steps.length, complete: done === steps.length, ...(setupRec.dismissed ? { dismissed: { ...setupRec.dismissed } } : {}), no_users: users.length === 0 }
}

// ---- ?mock&fresh: a cluster just installed ----
// No projects, apps, databases, autoscaling groups, cloud accounts,
// approvals, access requests, custom templates or template registries,
// rollouts, watches, uptime checks, status pages, on-call, invites,
// teams and the like (the pages' empty states), and no optional
// part set up: the sidebar shows the "No projects yet"
// state and leaves out Logs, Traces, Approvals, Access and Autoscaling
// (the command palette still lists them). Plain ?mock is a cluster with everything set up.
if (freshMock) for (const list of [projects, apps, dbs, groups, clouds, approvals, accessReqs, users, channels, passkeys, customTemplates, templateRegistries,
  rollouts, watches, checksMock, statusPagesMock, oncallSchedules, oncallPolicies, oncallIncidents, inboundEndpoints, silences,
  invites, teams, auditSinks, logDrains, nodeMaint, ssoProviders, gitConns, secretStores, githubApps, registries, envScheds]) list.splice(0)
// Nobody has an account: the login opens on the install token and the
// Setup page walks through the first run.
if (freshMock) me.name = 'root'

// ---- ?mock&large: a big fleet (#550) ----
// 30 projects, ~300 apps, 100 databases and 10k events, generated from a
// fixed seed so every load is the same; for measuring the UI with many
// objects (test/ui/perf.mjs). Plain ?mock stays the small demo.
const largeMock = typeof location !== 'undefined' && new URLSearchParams(location.search).has('large') && !freshMock
if (largeMock) {
  let seed = 550
  const rnd = () => ((seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648)
  const pick = (xs) => xs[Math.floor(rnd() * xs.length)]
  const words = ['atlas', 'beacon', 'cedar', 'delta', 'ember', 'fjord', 'granite', 'harbor', 'iris', 'juniper', 'kestrel', 'lumen', 'meadow', 'nova', 'orbit', 'pine', 'quartz', 'river', 'summit', 'tundra', 'umber', 'vale', 'willow', 'xenon', 'yarrow', 'zephyr']
  const appNames = ['web', 'api', 'worker', 'admin', 'cron', 'gateway', 'auth', 'billing', 'search', 'mailer', 'reports', 'images']
  const kinds = [['postgres', '17'], ['postgres', '16'], ['mysql', '8.4'], ['redis', '8'], ['valkey', '9.2-alpine'], ['mariadb', '11.4'], ['mongodb', '8.2']]
  const statuses = ['running', 'running', 'running', 'running', 'running', 'running', 'running', 'running', 'pending', 'dead']
  const envSets = [['production'], ['production', 'staging'], ['production', 'staging', 'dev']]
  let nApps = apps.length, nDbs = dbs.length
  const extra = []
  for (let i = 0; extra.length < 25; i++) {
    const name = `${words[i % words.length]}${i >= words.length ? '-' + Math.floor(i / words.length) : ''}`
    if (projects.some((p) => p.name === name)) continue
    extra.push({ name, description: `${name[0].toUpperCase()}${name.slice(1)} services`, environments: [...envSets[i % envSets.length]] })
  }
  projects.push(...extra)
  // Apps and databases spread over the new projects' environments, about
  // 300 and 100 in all.
  const slots = extra.flatMap((p) => p.environments.map((e) => [p, e]))
  // The first project's production holds 60 of them (one big environment).
  for (let k = 0; nApps < 300; k++) {
    const big = k < 60, j = big ? k : k - 60
    const [p, e] = big ? slots[0] : slots[j % slots.length]
    const name = big ? `${appNames[k % appNames.length]}-${Math.floor(k / appNames.length) + 1}`
      : appNames[Math.floor(j / slots.length) % appNames.length] + (j >= slots.length * appNames.length ? `-${Math.floor(j / (slots.length * appNames.length))}` : '')
    const id = `${p.name}--${e}--${name}`
    const st = pick(statuses), web = !/worker|cron|mailer|reports/.test(name)
    const count = e === 'production' ? 1 + Math.floor(rnd() * 3) : 1
    const running = st === 'running' ? (rnd() < 0.05 ? count - 1 : count) : 0
    apps.push({ id, name, project: p.name, environment: e, image: `ghcr.io/acme/${p.name}-${name}:${1 + Math.floor(rnd() * 3)}.${Math.floor(rnd() * 20)}.${Math.floor(rnd() * 10)}`,
      domains: web ? [`${name}.${e === 'production' ? '' : e + '.'}${p.name}.example.com`] : [], status: st,
      services: [svc(name, web ? 8080 : 0, count, running)], labels: { team: pick(['core', 'growth', 'platform', 'data']) } })
    nApps++
  }
  for (let k = 0; nDbs < 100; k++) {
    const [p, e] = slots[(k * 7) % slots.length]
    const [kind, version] = kinds[k % kinds.length]
    const name = `${kind === 'redis' || kind === 'valkey' ? 'cache' : 'db'}${k >= slots.length ? k : ''}`
    const id = `${p.name}--${e}--${name}`
    if (dbs.some((d) => d.id === id)) continue
    dbs.push({ id, name, kind, version, status: rnd() < 0.95 ? 'running' : 'pending', running: 1, node: `node-${1 + (k % 3)}`, backup: e === 'production', project: p.name, environment: e })
    nDbs++
  }
  for (const a of apps) {
    if (links[a.id]) continue
    const ds = dbs.filter((d) => d.project === a.project && d.environment === a.environment)
    if (ds.length) links[a.id] = ds.slice(0, 2).map((d) => [d.id, /redis|valkey/.test(d.kind) ? 'REDIS_URL' : 'DATABASE_URL'])
  }
  // 10k events over the last 30 days, merged with the demo's own.
  const types = ['deploy_succeeded', 'build_succeeded', 'audit', 'audit', 'audit', 'deploy_failed', 'crash_loop', 'backup_succeeded', 'update_available']
  const users = ['peter', 'eva', 'marek', 'jana']
  const gen = []
  for (let i = 0; gen.length + evLog.length < 10000; i++) {
    const a = pick(apps), type = pick(types)
    const e = { time: new Date(Date.now() - Math.floor(rnd() * 30 * 1440) * 6e4 - 3 * 1440 * 6e4).toISOString(), type, project: a.project, name: a.id }
    if (type === 'audit') Object.assign(e, { user: pick(users), method: pick(['PATCH', 'PUT', 'POST']), path: `/api/apps/${a.id}`, status: 200, detail: 'via session' })
    else e.detail = type === 'deploy_failed' ? 'Failed due to unhealthy allocations' : type === 'crash_loop' ? `${a.name} restarted 4 times in 10 min` : `${a.name}: ${type.replace('_', ' ')}`
    gen.push(e)
  }
  const all = [...gen, ...evLog.map(({ seq, ...e }) => e)].sort((a, b) => a.time.localeCompare(b.time))
  evLog.splice(0, evLog.length, ...all.map((e, i) => ({ seq: 4200 + i + 1, ...e })))
}

// ---- access review (Project settings → Deploy safety) ----
const accessGone = new Set()
const accessRevokes = new Map() // "METHOD path" of a row's revoke → its key
const accessRecs = {}
function mockAccessRows(project) {
  const act = (label, method, path, body) => ({ label, method, path, ...(body ? { body } : {}) })
  const rows = [
    { kind: 'user', id: 'peter', name: 'peter', role: 'admin', via: ['account role admin'], created: daysAgo(210), last_used: daysAgo(0), flags: ['admin', 'no_2fa'] },
    { kind: 'user', id: 'eva', name: 'eva', role: 'admin', via: ['account role deployer (project limit)', 'binding admin'], projects: [project], created: daysAgo(64), last_used: daysAgo(1), flags: ['admin', 'sso_managed'],
      revoke: act('Remove binding', 'PUT', '/api/users/eva', { bindings: [] }) },
    { kind: 'user', id: 'marek', name: 'marek', role: 'deployer', via: ['account role viewer (project limit)', 'team ops deployer'], teams: ['ops'], created: daysAgo(12), flags: ['sso_managed'] },
    { kind: 'user', id: 'jana', name: 'jana', role: 'viewer', via: ['account role viewer'], created: daysAgo(160), last_used: daysAgo(120), flags: ['unused_90d', 'no_2fa', 'disabled'] },
    { kind: 'team', id: 'ops', name: 'ops', role: 'deployer', via: ['binding deployer'], members: ['marek'], detail: 'On-call engineers', flags: [],
      revoke: act('Remove team binding', 'PUT', '/api/teams/ops', { name: 'ops', description: 'On-call engineers', members: ['marek'], bindings: [] }) },
    { kind: 'token', id: 'github-ci/t-9f2c', name: 'deploy from Actions', role: 'deployer', owner: 'github-ci', via: ['API token of github-ci'], projects: [project], scopes: ['deploy'], created: daysAgo(150), expires: daysAgo(-30), last_used: daysAgo(0), flags: [],
      revoke: act('Revoke token', 'DELETE', '/api/users/github-ci/tokens/t-9f2c') },
    { kind: 'token', id: 'peter/t-01ab', name: 'laptop', role: 'admin', owner: 'peter', via: ['API token of peter'], created: daysAgo(200), last_used: daysAgo(130), flags: ['admin', 'unused_90d', 'never_expires', 'broad'],
      revoke: act('Revoke token', 'DELETE', '/api/me/tokens/t-01ab') },
    { kind: 'ci_trust', id: 'gha', name: 'gha', role: 'deployer', owner: 'peter', via: ['CI trust: https://token.actions.githubusercontent.com'], scopes: ['deploy'], created: daysAgo(40), last_used: daysAgo(2), detail: 'tokens for 15 minutes; repository=acme/' + project, flags: [],
      revoke: act('Delete rule', 'DELETE', `/api/projects/${project}/ci-trust/gha`) },
    { kind: 'deploy_hook', id: `${project}--production--web/hk-7d1e`, name: 'registry', role: 'deployer', owner: 'eva', app: `${project}--production--web`, via: [`deploy hook of ${project}--production--web`], created: daysAgo(100), flags: ['never_expires', 'unused_90d'],
      revoke: act('Delete hook', 'DELETE', `/api/apps/${project}--production--web/hooks/hk-7d1e`) },
    { kind: 'invite', id: 'inv-3a9b', name: 'new.dev@firma.sk', role: 'viewer', owner: 'peter', via: ['role viewer'], projects: [project], created: daysAgo(1), expires: daysAgo(-6), flags: [],
      revoke: act('Revoke invite', 'DELETE', '/api/invites/inv-3a9b') },
    { kind: 'elevation', id: 'ac-51c0', name: 'marek', role: 'admin', owner: 'eva', via: ['just-in-time access'], created: daysAgo(0), expires: daysAgo(-0.1), detail: 'incident 42: rotate the payment keys', flags: ['admin'],
      revoke: act('End elevation', 'POST', '/api/access/ac-51c0/revoke') },
  ]
  for (const r of rows) if (r.revoke) accessRevokes.set(`${r.revoke.method} ${r.revoke.path}`, `${project}|${r.kind}|${r.id}`)
  return rows.filter((r) => !accessGone.has(`${project}|${r.kind}|${r.id}`))
}
function mockAccessReview(project, method, sub, body, csv, raw) {
  const rec = (accessRecs[project] ??= { every_days: project === 'shop' ? 90 : 0, since: daysAgo(120), reviews: project === 'shop' ? [{ by: 'eva', at: daysAgo(100), note: 'Quarterly review: removed two stale tokens', rows: 13, flagged: 6 }] : [] })
  const due = () => {
    if (!rec.every_days) return null
    const from = Math.max(Date.parse(rec.since), rec.reviews[0] ? Date.parse(rec.reviews[0].at) : 0)
    return new Date(from + rec.every_days * 864e5).toISOString()
  }
  const rows = mockAccessRows(project)
  if (sub === 'settings' && method === 'PUT') {
    const n = Number(body?.every_days)
    if (!(n === 0 || (Number.isInteger(n) && n >= 7 && n <= 730))) fail(422, 'every_days: 0 (off) or 7-730')
    if (n !== rec.every_days) rec.since = new Date().toISOString()
    rec.every_days = n
    return { every_days: n, due_at: due() }
  }
  if (sub === 'attest' && method === 'POST') {
    const note = String(body?.note ?? '').trim()
    if (note.length > 1000) fail(422, 'note: up to 1000 characters')
    rec.reviews.unshift({ by: me.name, at: new Date().toISOString(), ...(note ? { note } : {}), rows: rows.length, flagged: rows.filter((r) => r.flags.length).length })
    rec.reviews.length = Math.min(rec.reviews.length, 20)
    return { last_review: rec.reviews[0], reviews: rec.reviews, every_days: rec.every_days, due_at: due() }
  }
  if (csv) {
    const cell = (v) => { v = String(v ?? ''); if (/^[=+\-@\t\r]/.test(v)) v = "'" + v; return /[",\n]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v }
    const text = ['kind,id,name,role,via,owner,flags', ...rows.map((r) => [r.kind, r.id, r.name, r.role, r.via.join('; '), r.owner, r.flags.join(' ')].map(cell).join(','))].join('\n') + '\n'
    return raw ? new Response(text, { headers: { 'Content-Type': 'text/csv; charset=utf-8' } }) : text
  }
  const counts = Object.fromEntries(['admin', 'unused_90d', 'never_expires', 'no_2fa', 'broad', 'disabled', 'sso_managed', 'expired'].map((f) => [f, rows.filter((r) => r.flags.includes(f)).length]))
  const kinds = {}
  for (const r of rows) kinds[r.kind] = (kinds[r.kind] ?? 0) + 1
  const d = due()
  return { project, rows: structuredClone(rows), counts, kinds, last_review: rec.reviews[0] ?? null, reviews: structuredClone(rec.reviews), every_days: rec.every_days,
    ...(d ? { due_at: d } : {}), overdue: !!d && Date.parse(d) <= Date.now(), generated: new Date().toISOString() }
}

// ---- the in-app inbox (GET /api/me/inbox, POST /api/me/inbox/read) ----
// What waits for peter (approvals, the incident that paged them) and the
// events of their own doing, newest first; read state kept in memory.
const inboxRead = new Set()
let inboxAllAt = 0
function inboxItems() {
  if (freshMock) return []
  const at = (min) => new Date(Date.now() - min * 60e3).toISOString()
  const items = [
    { id: 'incident/shop--inc-7f3a91c2', time: at(7), kind: 'incident_paged', project: 'shop', name: 'shop--production--web', detail: 'p95 latency 1240 ms (threshold 800 ms) for 10 min', link: '#/incidents/shop--inc-7f3a91c2', waiting: true, runbook: '#/apps/shop--production--web?note=when-it-is-slow' },
    { id: 'approval/ap-5b20e7c1d9aa', time: at(6), kind: 'approval_waiting', project: 'shop', name: 'shop--production--web', detail: 'deploy build 20261219-101500-4f2a of shop/production/web in production, asked by git push', link: '#/approvals', waiting: true },
    { id: 'approval/ap-3f9c21a0b7d4', time: at(24), kind: 'approval_waiting', project: 'shop', name: 'shop--production--api', detail: 'update app shop/production/api in production, asked by dana', link: '#/approvals', waiting: true },
    { id: 'e1042', seq: 1042, time: at(41), kind: 'deploy_failed', project: 'shop', name: 'shop--staging--web', detail: 'deployment failed: task "app" failed its health check 3 times (GET /healthz: 503)', link: '#/apps/shop--staging--web' },
    { id: 'e1037', seq: 1037, time: at(95), kind: 'deploy_succeeded', project: 'shop', name: 'shop--production--web', detail: 'version 14 healthy: ghcr.io/acme/shop:1.14.2', link: '#/apps/shop--production--web' },
    { id: 'e1019', seq: 1019, time: at(60 * 5), kind: 'token_expiring', name: 'peter', detail: 'API token "ci-deploy" of peter expires in 7 days', link: '#/account' },
    { id: 'e998', seq: 998, time: at(60 * 26), kind: 'approval_decided', project: 'shop', name: 'shop--production--worker', detail: 'change app shop/production/worker in production: approved (jana, admin; asked by peter): after the sale', link: '#/approvals' },
    { id: 'e981', seq: 981, time: at(60 * 30), kind: 'invite_accepted', name: 'marek', detail: 'marek accepted the invite of peter (marek@example.com) with a password, as deployer in shop.', link: '#/users' },
    { id: 'e956', seq: 956, time: at(60 * 50), kind: 'deploy_rolled_back', project: 'shop', name: 'shop--production--api', detail: 'version 13 was rolled back (version 14): alert error_rate fired after the deploy: 7.2% of requests answered 5xx (threshold 5%)', link: '#/apps/shop--production--api' },
    { id: 'e955', seq: 955, time: at(60 * 52), kind: 'deploy_verified', project: 'blog', name: 'blog--production--ghost', detail: 'verification passed: 3 checks over 5m', link: '#/apps/blog--production--ghost' },
  ]
  return items.map((it) => ({ ...it, read: inboxRead.has(it.id) || Date.parse(it.time) <= inboxAllAt || (!it.waiting && it.seq < 1000) }))
}
function inboxMock(method, p, body) {
  if (p === '/api/me/inbox/read' && method === 'POST') {
    if (!body?.all && !body?.ids?.length) fail(422, 'ids or all')
    if (body.all) { inboxAllAt = Date.now(); inboxRead.clear() } else body.ids.forEach((id) => inboxRead.add(id))
    return { unread: inboxItems().filter((it) => !it.read).length }
  }
  if (p === '/api/me/inbox') {
    const items = inboxItems()
    return { items, next: 0, unread: items.filter((it) => !it.read).length, latest: freshMock ? 0 : 1042, available: true }
  }
  return undefined
}

// ---- per-user preferences (GET/PUT /api/me/prefs): pins, saved list views ----
let myPins = []
let myViews = freshMock ? [] : [
  { id: 'by-cost', name: 'By cost', columns: ['status', 'instances', 'cpu', 'memory', 'cost'], sort: 'cost', desc: true, scope: 'project', at: '2026-12-20T09:00:00Z' },
  { id: 'by-tier', name: 'By tier', columns: ['type', 'status', 'instances', 'image', 'deployed'], group: 'label:tier', at: '2026-12-21T09:00:00Z' },
]
let prefsVersion = 0
let myAppearance = null
let myDesktop = null // desktop notifications opt-in (#800)
let mySeenVersion = ''

// What's new (#795): a short sample of the changelog; the dialog opens on
// load only with ?mock&whatsnew (lib/whatsnew.svelte.js).
const mockReleases = [
  { version: '0.52.0', date: '2026-12-26', intro: 'Know what changed: release notes after each upgrade and a daily check for new releases.', sections: [
    { title: 'Breaking / action needed', body: '- The control plane asks `api.github.com` once a day for new releases. Turn it off on the System page or with `FLOTILA_UPDATE_CHECK_URL=off`.' },
    { title: 'Added', body: "- What's new after an upgrade: each user sees the release notes since the release they last saw, once (#795).\n- Update check: `GET /api/system/update`, `flotila version -check`, the `flotila_update_available` event (#795)." },
  ] },
  { version: '0.51.0', date: '2026-12-25', intro: 'From your laptop to the cluster with less friction.', sections: [
    { title: 'Breaking / action needed', body: '- None. The new `POST /api/as-code` changes nothing and works in read-only mode.' },
    { title: 'Added', body: '- `flotila dev [-a APP] -- CMD`: a local command with the app\'s databases tunnelled to local ports (#787).\n- Build failure explanations on the Builds tab (#788).' },
  ] },
  { version: '0.50.1', date: '2026-12-25', intro: '', sections: [
    { title: 'Breaking / action needed', body: '- Re-run `deploy/bootstrap.sh` on every node to pick up the new agent.' },
    { title: 'Fixed', body: '- The command palette keeps its group when the page changes.' },
  ] },
]
let updateMock = { enabled: true, configured: true, version: 'dev', checked: new Date(Date.now() - 3 * 3600e3).toISOString(), ok: new Date(Date.now() - 3 * 3600e3).toISOString(), available: false, releases: [], releases_url: 'https://github.com/pipozzz/flotila/releases' }
if (new URLSearchParams(location.search).has('update')) {
  updateMock.releases = [{ version: '0.52.0', url: 'https://github.com/pipozzz/flotila/releases/tag/v0.52.0', published: new Date(Date.now() - 86400e3).toISOString(), breaking: mockReleases[0].sections[0].body }]
  updateMock.available = true
  updateMock.latest = updateMock.releases[0]
}

function whatsNewMock(method, p, body, url) {
  if (p === '/api/system/whats-new') {
    const since = url.searchParams.get('since')
    if (since && !/^v?\d+\.\d+\.\d+$/.test(since)) fail(400, `since "${since}": a release such as 0.50.0`)
    const cmp = (a, b) => { const x = a.split('.').map(Number), y = b.replace(/^v/, '').split('.').map(Number); return x[0] - y[0] || x[1] - y[1] || x[2] - y[2] }
    if (since) return { version: 'dev', since: since.replace(/^v/, ''), show: false, releases: structuredClone(mockReleases.filter((r) => cmp(r.version, since) > 0)) }
    // The running release is a development build in the mock: show the
    // newest two as if the user had seen 0.50.1.
    const show = new URLSearchParams(location.search).has('whatsnew') && mySeenVersion !== '0.52.0'
    return show ? { version: '0.52.0', seen: '0.50.1', since: '0.50.1', show: true, releases: structuredClone(mockReleases.slice(0, 2)) }
      : { version: 'dev', ...(mySeenVersion ? { seen: mySeenVersion } : {}), show: false, releases: structuredClone(mockReleases.slice(0, 1)) }
  }
  if (me.role !== 'admin' && method !== 'GET') fail(403, 'admin only')
  if (p === '/api/system/update' && method === 'PUT') {
    if (typeof body?.enabled !== 'boolean') fail(400, 'body: {"enabled": true|false}')
    updateMock = { ...updateMock, enabled: body.enabled, by: me.name }
  } else if (p === '/api/system/update/check') {
    if (!updateMock.enabled) fail(409, 'the update check is turned off; turn it on first')
    updateMock = { ...updateMock, checked: new Date().toISOString(), ok: new Date().toISOString() }
  }
  const out = structuredClone(updateMock)
  if (me.role !== 'admin') { delete out.error; delete out.by }
  return out
}

function prefsMock(method, body) {
  if (method === 'PUT') {
    if (body.version && body.version !== prefsVersion) fail(409, 'preferences changed since they were read; read them again')
    if (body.pins) {
      const seen = new Set()
      const next = []
      for (const [i, pin] of body.pins.entries()) {
        if (!['app', 'addon', 'project', 'environment', 'dashboard', 'log_search'].includes(pin.type)) fail(422, `pin ${i + 1}: type "${pin.type}"`)
        const k = pin.type + '/' + pin.id
        if (seen.has(k)) continue
        seen.add(k)
        const old = myPins.find((x) => x.type === pin.type && x.id === pin.id)
        const project = pin.type === 'project' ? pin.id : pin.type === 'log_search' ? (logSearches.find((x) => x.id === pin.id && x.shared)?.project ?? '') : pin.id.split(pin.type === 'environment' || pin.type === 'dashboard' ? '/' : '--')[0]
        next.push({ type: pin.type, id: pin.id, project, ...(pin.title ? { title: pin.title.slice(0, 100) } : {}), at: old?.at ?? new Date().toISOString() })
      }
      if (next.length > 50) fail(422, 'at most 50 pins')
      myPins = next
    }
    if (body.views) {
      if (body.views.length > 20) fail(422, 'at most 20 saved views')
      const ids = new Set()
      myViews = body.views.map((v, i) => {
        if (!/^[a-z0-9][a-z0-9-]{0,39}$/.test(v.id ?? '') || ids.has(v.id)) fail(422, `view ${i + 1}: id "${v.id}"`)
        ids.add(v.id)
        if (!v.name?.trim()) fail(422, `view ${i + 1}: name: one line of 1-60 characters`)
        return { ...v, name: v.name.trim(), at: new Date().toISOString() }
      })
    }
    if (body.appearance) {
      const a = {}
      for (const [k, ok] of [['theme', ['light', 'dark']], ['contrast', ['high', 'normal']], ['motion', ['reduce']]]) {
        const v = body.appearance[k] ?? ''
        if (v && v !== 'system' && !ok.includes(v)) fail(422, `appearance: ${k} "${v}": system or one of ${ok.join(', ')}`)
        if (v && v !== 'system') a[k] = v
      }
      myAppearance = Object.keys(a).length ? a : null
    }
    if (body.seen_version !== undefined) {
      if (body.seen_version && !/^v?\d+\.\d+\.\d+$/.test(body.seen_version)) fail(422, `seen_version "${body.seen_version}": a release such as 0.52.0`)
      mySeenVersion = (body.seen_version ?? '').replace(/^v/, '')
    }
    if (body.desktop) {
      const off = [...new Set(body.desktop.off ?? [])].sort()
      for (const k of off) if (!['approval', 'build', 'deploy', 'run'].includes(k)) fail(422, `desktop: off "${k}": one of build, deploy, run, approval`)
      myDesktop = body.desktop.enabled || off.length ? { enabled: !!body.desktop.enabled, ...(off.length ? { off } : {}) } : null
    }
    if (body.pins || body.views || body.appearance || body.seen_version !== undefined || body.desktop) prefsVersion++
  }
  return { pins: structuredClone(myPins), views: structuredClone(myViews), ...(myAppearance ? { appearance: { ...myAppearance } } : {}), ...(mySeenVersion ? { seen_version: mySeenVersion } : {}), ...(myDesktop ? { desktop: structuredClone(myDesktop) } : {}), version: prefsVersion, available: true, limits: { pins: 50, views: 20 } }
}

// deleteImpactMock: what a delete would break (internal/server/deleteimpact.go).
function deleteImpactMock(kind, id, env, url) {
  const purge = url.searchParams.get('purge') === 'true', data = url.searchParams.get('purge_data') === 'true'
  const out = { dry_run: true, dependents: [], destroyed: [], kept: [], confirm: false }
  const fates = (what, vols, days) => {
    if (days > 0) {
      out.trash = { days, until: new Date(Date.now() + days * 864e5).toISOString() }
      out.destroyed.push(`the running ${what} stops and leaves the edge (restored from the trash, it deploys again)`)
      out.kept.push(`everything else for ${days} day${days === 1 ? '' : 's'} in the trash: the record, env values, config files, volumes and backups`)
      return
    }
    out.destroyed.push(`the running ${what} and its platform jobs (backups, cron, builds)`, 'its record, env values, config files, passwords and history: there is no undo')
    if (vols.length) (data ? out.destroyed : out.kept).push(data ? `volumes (purge_data): ${vols.join(', ')}` : `volumes (data), found again by a new ${what} of the same name: ${vols.join(', ')}`)
    out.kept.push('backups already in the backup repository (no new ones are made)')
  }
  if (kind === 'apps' || kind === 'addons') {
    const pj = projects.find((x) => x.name === id.split('--')[0])
    const days = purge || !pj ? 0 : (pj.trash_days ?? 7)
    Object.assign(out, { kind: kind === 'apps' ? 'app' : 'addon', id })
    if (kind === 'apps') {
      const a = apps.find((x) => x.id === id) ?? fail(404, `no app ${id}`)
      for (const f of apps.filter((x) => x.from_app === id)) out.dependents.push({ kind: 'app', id: f.id, detail: "deploys this app's builds (source.from_app): it becomes an image app on its current image" })
      if (id === 'shop--production--web') {
        out.dependents.push({ kind: 'app', id: 'shop--production--api', detail: 'env WEB_URL references ${{web.INTERNAL_URL}}: its next deploy fails to resolve it' },
          { kind: 'check', id: 'shop--storefront', detail: 'uptime check storefront requests shop.example.com: it goes down' },
          { kind: 'status_page', id: 'shop-status', detail: 'component Storefront of status page Shop status shows that check' })
      }
      out.addons = (links[id] ?? []).map(([db]) => db).filter((db, i, l) => l.indexOf(db) === i && Object.entries(links).every(([o, l]) => o === id || !l.some(([x]) => x === db)))
      fates('app', (a.volumes ?? []).map((v) => `web/${v}`), days)
      out.cost = { monthly: a.cost ?? 9.8, currency: 'EUR' }
    } else {
      const d = dbs.find((x) => x.id === id) ?? fail(404, `no database ${id}`)
      const linked = Object.entries(links).filter(([, l]) => l.some(([db]) => db === id)).map(([a]) => a)
      for (const a of linked) out.dependents.push({ kind: 'app', id: a, detail: `uses it (a link or a \${{${d.name}.…}} reference)` })
      if (linked.length) out.refused = `database is linked to: ${linked.join(', ')} (unlink it first)`
      fates('addon', [`${id}-data`], days)
      out.cost = { monthly: 6.4, currency: 'EUR' }
    }
  } else if (env) {
    const pr = projects.find((x) => x.name === id) ?? fail(404, 'no such project')
    Object.assign(out, { kind: 'environment', id: `${id}--${env}`, contents: contentsOf(id, env).map((x) => ({ kind: apps.some((a) => a.id === x) ? 'app' : 'addon', id: x })) })
    if (pr.environments.length < 2) out.refused = 'the last environment cannot be removed; delete the project'
    const napps = out.contents.filter((x) => x.kind === 'app').length
    out.destroyed.push(`${napps} app(s) and ${out.contents.length - napps} database(s), past the trash: there is no undo`, "the environment's env groups, trash entries and schedules")
    out.kept.push(data ? 'nothing on volumes: they are deleted (purge_data)' : 'volumes (data) of its apps and databases', 'backups already in the backup repository')
    out.cost = { monthly: 18.2, currency: 'EUR' }
  } else {
    projects.find((x) => x.name === id) ?? fail(404, 'no such project')
    const pr = projects.find((x) => x.name === id)
    Object.assign(out, { kind: 'project', id, contents: pr.environments.flatMap((e) => contentsOf(id, e)).map((x) => ({ kind: apps.some((a) => a.id === x) ? 'app' : 'addon', id: x })) })
    if (out.contents.length) out.refused = `project is not empty: ${out.contents.length} app(s) and database(s) (delete its environments or them first)`
    out.destroyed.push("the project's settings, environments, env groups and trash", 'its GitOps link, signing key, webhooks, domain claims, log drains, certificates, dashboards and badges',
      'its uptime checks, status pages, alert rules, on-call setup, image watches, CI trust rules and secret stores')
  }
  out.confirm = out.dependents.length > 0
  return out
}
