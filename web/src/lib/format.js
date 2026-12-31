// Health of an app or database, derived from the Nomad job status and the
// running/desired instance counts; updating: a deployment starts the missing
// ones and none of them failed. One vocabulary for the whole UI.
export function health(status, running, count, updating = false) {
  if (status === 'awaiting build') return 'building'
  if (status === 'restoring') return 'restoring' // a point-in-time restore fills the volume
  if (status === 'failed') return 'down'
  if (status === 'pending') return 'deploying'
  // Nomad gave up on every instance (a failed deploy), nobody stopped it.
  if (status === 'dead' && count > 0) return 'down'
  if (status === 'dead' || status === 'missing') return 'stopped'
  if (updating && running < count) return running ? 'updating' : 'deploying'
  if (count > 0 && running === 0) return 'down'
  if (running < count) return 'degraded'
  return 'healthy'
}

export const healthLabel = {
  healthy: 'Running', degraded: 'Degraded', down: 'Down', deploying: 'Deploying', updating: 'Updating',
  building: 'Awaiting build', stopped: 'Stopped', restoring: 'Restoring', asleep: 'Asleep', paused: 'Paused', failed: 'Failed',
}

export const healthTone = {
  healthy: 'ok', degraded: 'warn', down: 'bad', deploying: 'info', updating: 'info', building: 'info', stopped: 'muted', restoring: 'info', asleep: 'muted', paused: 'muted', failed: 'bad',
}

// An instance's state: one that failed says so, one replaced or scaled away
// is stopped.
// updating: its app is being deployed, so one not judged yet is on its way.
export const instanceHealth = (a, updating = false) => a.status === 'running' ? (a.healthy === false ? 'degraded' : updating && a.healthy == null ? 'deploying' : 'healthy')
  : a.status === 'pending' ? 'deploying' : a.status === 'failed' || a.status === 'lost' ? 'failed' : 'stopped'

export function appHealth(a) {
  if (a.paused) return 'paused' // scaled to 0 on purpose until resumed
  const count = a.services.reduce((n, s) => n + s.count, 0)
  const running = a.services.reduce((n, s) => n + s.running, 0)
  let h = health(a.status, running, count, a.updating)
  // Running, but the health check has not passed: nothing serves yet.
  const ready = a.services.reduce((n, s) => n + s.running - (s.unhealthy ?? 0), 0)
  if (h === 'healthy' && ready < count) h = !a.updating ? 'degraded' : ready > 0 ? 'updating' : 'deploying'
  // Every service with traffic asleep (sleep_after): waiting for a request.
  return h === 'healthy' && a.services.some((s) => s.sleeping) && !a.services.some((s) => s.port && !s.sleeping) ? 'asleep' : h
}

// A database with replicas runs one server per member.
export const dbHealth = (d) => health(d.status, d.running, 1 + (d.replicas ?? 0), d.updating)

export function bytes(n) {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)))
  return `${(n / 1024 ** i).toFixed(i > 1 ? 1 : 0)} ${u[i]}`
}

export const pct = (v, max) => (max ? Math.min(100, (v / max) * 100) : 0)

// env: the link variable by default (app.Kinds EnvVar).
export const dbKind = {
  postgres: { env: 'DATABASE_URL', label: 'PostgreSQL', short: 'PG', color: '#336791' },
  mysql: { env: 'DATABASE_URL', label: 'MySQL', short: 'My', color: '#00758f' },
  mariadb: { env: 'DATABASE_URL', label: 'MariaDB', short: 'Ma', color: '#a46b42' },
  mongodb: { env: 'MONGODB_URL', label: 'MongoDB', short: 'Mg', color: '#13aa52' },
  libsql: { env: 'LIBSQL_URL', label: 'libSQL', short: 'Ls', color: '#1a9e84' },
  redis: { env: 'REDIS_URL', label: 'Redis', short: 'Rd', color: '#d82c20' },
  valkey: { env: 'REDIS_URL', label: 'Valkey', short: 'Vk', color: '#5d6ef0' },
  clickhouse: { env: 'CLICKHOUSE_URL', label: 'ClickHouse', short: 'CH', color: '#b08800', backupNote: 'Each table is dumped over HTTP in turn (ClickHouse has no snapshot across tables). Views and dictionaries keep their definition; Kafka, URL and similar tables have no rows of their own.' },
  s3: { env: 'S3_ENDPOINT', label: 'S3 storage', short: 'S3', color: '#c2410c', service: true, backupNote: 'A copy of the bucket\'s objects; restic stores each unchanged object once. A restore makes the bucket match the backup (newer objects are deleted).' },
  meilisearch: { env: 'MEILI_URL', label: 'Meilisearch', short: 'Me', color: '#d6338a', service: true, noBackup: 'A search index has no backups: rebuild it from your app\'s data.' },
  nats: { env: 'NATS_URL', label: 'NATS', short: 'Na', color: '#2a8fbd', service: true, noBackup: 'Streams and messages are not backed up.' },
  rabbitmq: { env: 'RABBITMQ_URL', label: 'RabbitMQ', short: 'Rb', color: '#ff6600', service: true, backupNote: 'The definitions of the service\'s vhost (queues, exchanges, bindings, policies) from the management API; messages are not backed up. A restore imports them: what was declared since stays.' },
  qdrant: { env: 'QDRANT_URL', label: 'Qdrant', short: 'Qd', color: '#dc244c', service: true, backupNote: 'A snapshot of each collection (points, vectors, payload indexes) and the aliases, taken through Qdrant\'s API. A restore uploads each snapshot: the collection is created or its data replaced; collections that are not in the backup stay.' },
  redpanda: { env: 'KAFKA_BROKERS', label: 'Redpanda', short: 'Rp', color: '#e2401b', service: true, noBackup: 'Topics and messages are not backed up.' },
}

// isService: kinds that are not databases (s3, meilisearch, nats, rabbitmq,
// qdrant, redpanda). They share the API's "databases" (/api/addons), but the UI
// names them "service" (#896); dbNoun picks the word for one record.
export const isService = (kind) => !!dbKind[kind]?.service
export const dbNoun = (kind) => (isService(kind) ? 'service' : 'database')

// The default image tag and memory per kind (mirrors app.Kinds,
// internal/app/db.go).
export const dbDefaults = { postgres: { version: '17-alpine', mem: 512 }, mysql: { version: '8.4', mem: 768 }, mariadb: { version: '11.4', mem: 512 }, mongodb: { version: '8.2', mem: 1024 }, libsql: { version: 'v0.24.33', mem: 256 }, redis: { version: '7.4-alpine', mem: 256 }, valkey: { version: '9.2-alpine', mem: 256 },
  clickhouse: { version: '26.8-alpine', mem: 1536 }, s3: { version: 'v2.6.0', mem: 256 }, meilisearch: { version: 'v1.60', mem: 512 }, nats: { version: '2.15-alpine', mem: 256 }, rabbitmq: { version: '4.4-management-alpine', mem: 512 }, qdrant: { version: 'v1.21.0', mem: 1024 }, redpanda: { version: 'v26.2.8', mem: 1024 } }

// redisLike: the kinds that speak the Redis protocol and share its UI
// (insights, key browser, console, memory limit; app.RedisLike).
export const redisLike = (kind) => kind === 'redis' || kind === 'valkey'

// Credential keys of GET /api/addons/{id}/credentials, in display order;
// secret ones are masked until revealed.
export const credFields = [
  { key: 'address', label: 'Address' },
  { key: 'user', label: 'User' },
  { key: 'database', label: 'Database' },
  { key: 'vhost', label: 'Vhost' },
  { key: 'bucket', label: 'Bucket' },
  { key: 'region', label: 'Region' },
  { key: 'access_key_id', label: 'Access key ID' },
  { key: 'password', label: 'Password', secret: true },
  { key: 'token', label: 'Auth token', secret: true },
  { key: 'master_key', label: 'Master key', secret: true },
  { key: 'api_key', label: 'API key', secret: true },
  { key: 'grpc_url', label: 'gRPC URL' },
  { key: 'native_address', label: 'Native address' },
  { key: 'brokers', label: 'Brokers' },
  { key: 'sasl_mechanism', label: 'SASL mechanism' },
  { key: 'secret_access_key', label: 'Secret key', secret: true },
]

export function splitId(id) {
  const p = id.split('--')
  return p.length === 3 ? { project: p[0], environment: p[1], name: p[2] } : { project: 'default', environment: 'production', name: id }
}

// "today", "yesterday", "5 days ago", then a plain date.
export function since(t) {
  const d = new Date(t)
  if (isNaN(d)) return ''
  const days = Math.floor((Date.now() - d.getTime()) / 864e5)
  if (days < 1) return 'today'
  if (days < 2) return 'yesterday'
  if (days < 30) return `${days} days ago`
  return d.toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' })
}

// "just now", "5 min ago", "3 h ago", then since().
export function ago(t) {
  const d = new Date(t)
  if (!t || isNaN(d)) return ''
  const s = (Date.now() - d.getTime()) / 1000
  if (s < 45) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return since(t)
}
// Seconds between two timestamps as "1m 12s".
export function took(a, b) {
  const s = Math.max(0, Math.round((new Date(b || Date.now()) - new Date(a)) / 1000))
  if (!a || isNaN(s)) return ''
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`
}

// The variables a link sets next to its URL variable (app.DBLink.Companions).
export function linkCompanions(kind, env) {
  if (!env) return []
  if (kind === 'libsql') return [env.replace(/_URL$/, '') + '_AUTH_TOKEN']
  if (kind === 'meilisearch') return [env.replace(/(_URL|_HOST)$/, '') + '_MASTER_KEY']
  if (kind === 's3') {
    const p = env.replace(/(_ENDPOINT_URL|_ENDPOINT|_URL)$/, '')
    return ['_ACCESS_KEY_ID', '_SECRET_ACCESS_KEY', '_BUCKET', '_REGION'].map((x) => p + x)
  }
  if (kind === 'rabbitmq') return [env.replace(/_URL$/, '') + '_MANAGEMENT_URL']
  if (kind === 'qdrant') return [env.replace(/_URL$/, '') + '_API_KEY']
  if (kind === 'redpanda') {
    const p = env.replace(/(_BOOTSTRAP_SERVERS|_BROKERS|_URL)$/, '')
    return ['_USERNAME', '_PASSWORD', '_SASL_MECHANISM'].map((x) => p + x)
  }
  return []
}

// A key's scheduled rotation (#863, env/ages and stale-secrets fields):
// a short text for a title, "" when no rule covers it.
export function rotationNote(k) {
  if (!k?.auto_rotate) return ''
  if (k.rotate_skip) return `not rotated on schedule: ${k.rotate_skip}`
  if (k.rotate_status === 'pending_approval') return 'scheduled rotation waits for an approval'
  if (k.rotate_status === 'held') return 'scheduled rotation held'
  if (k.rotate_status === 'failed') return 'scheduled rotation failing (retried hourly)'
  if (!k.next_rotation) return ''
  const d = Math.ceil((Date.parse(k.next_rotation) - Date.now()) / 864e5)
  return d <= 0 ? 'rotates on schedule now' : `rotates on schedule in ${d} day${d === 1 ? '' : 's'}`
}
// rotationOn: the key rotates on schedule (a chip's small marker).
export const rotationOn = (k) => !!(k?.auto_rotate && !k.rotate_skip)
