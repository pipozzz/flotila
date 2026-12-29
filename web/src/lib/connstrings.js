// Ready-made connection strings for a database (#797): the database
// page's Connect dialog turns the credentials (GET /api/addons/{id}/credentials
// or a temporary credential) into a URL, a client command and snippets for
// common frameworks. Pure functions: nothing is sent, stored or logged.
//
// A connection is { kind, user, password, host, port, database }. With
// `mask` set the password is printed as MASK (for the screen; the copy
// button takes the unmasked text).

export const MASK = '••••••••'

// Kinds with more than a URL; the rest of the kinds show the URL alone.
export const connectKinds = ['postgres', 'mysql', 'mariadb', 'redis', 'valkey', 'mongodb']

// The port `flotila proxy` listens on locally by default (cmd/flotila/proxy.go);
// -pool listens on POOL_PORT.
export const POOL_PORT = 6432
export const proxyPorts = { postgres: 5432, mysql: 3306, mariadb: 3306, mongodb: 27017, redis: 6379, valkey: 6379, clickhouse: 8123, libsql: 8080, meilisearch: 7700, nats: 4222, s3: 3900, rabbitmq: 5672, qdrant: 6333, redpanda: 9092 }

// splitAddress: "ip:port" (or "[v6]:port") into host and port.
export function splitAddress(addr) {
  const s = String(addr ?? '')
  const m = s.match(/^\[([^\]]+)\]:(\d+)$/) || s.match(/^([^:]+):(\d+)$/)
  return m ? { host: m[1], port: +m[2] } : { host: s, port: 0 }
}

// connection: a connection from a credentials answer (the main one or a
// temporary credential's `connection` + its password), for one side:
// `local` = through `flotila proxy` on 127.0.0.1, else the address in the
// cluster ('' host while the database is not running). `pool`: through
// `flotila proxy -pool` (the connection pooler's local port).
export function connection(kind, creds, { local = false, pool = false, password } = {}) {
  const c = creds ?? {}
  const { host, port } = splitAddress(c.address)
  return {
    kind,
    user: c.user ?? (isRedis(kind) ? 'default' : ''),
    password: password ?? c.password ?? '',
    host: local ? '127.0.0.1' : host,
    port: local ? (pool ? POOL_PORT : proxyPorts[kind] ?? 0) : port,
    database: c.database ?? '',
    // The tunnel leads to one server: a driver must not go looking for the
    // other members of a replica set.
    direct: local && kind === 'mongodb',
  }
}

const mongoQuery = (c) => 'authSource=admin' + (c.direct ? '&directConnection=true' : '')
const isRedis = (k) => k === 'redis' || k === 'valkey'
const isMy = (k) => k === 'mysql' || k === 'mariadb'
const enc = encodeURIComponent
const pw = (c, mask, f = (s) => s) => (mask ? MASK : f(c.password))
const hostport = (c) => (c.host.includes(':') ? `[${c.host}]` : c.host) + ':' + c.port
// Single-quoted for a POSIX shell.
const sq = (s) => `'${String(s).replaceAll("'", `'"'"'`)}'`
// A double-quoted string literal (JSON is valid JavaScript, Go and YAML).
const dq = (s) => JSON.stringify(String(s))
// Masked text keeps the bullets out of the string escapes.
const lit = (c, mask) => (mask ? `"${MASK}"` : dq(c.password))

// url: the standard URL of the connection.
export function url(c, { mask = false, scheme } = {}) {
  const p = pw(c, mask, enc)
  switch (c.kind) {
    case 'postgres':
      return `${scheme ?? 'postgres'}://${enc(c.user)}:${p}@${hostport(c)}/${enc(c.database)}`
    case 'mysql':
    case 'mariadb':
      return `${scheme ?? 'mysql'}://${enc(c.user)}:${p}@${hostport(c)}/${enc(c.database)}`
    case 'mongodb':
      return `${scheme ?? 'mongodb'}://${enc(c.user)}:${p}@${hostport(c)}/${enc(c.database)}?${mongoQuery(c)}`
    case 'redis':
    case 'valkey':
      return `${scheme ?? 'redis'}://${enc(c.user || 'default')}:${p}@${hostport(c)}/0`
  }
  return ''
}

// cli: the kind's own client, the password in its environment variable
// (not in the process arguments; still in the shell history unless the
// shell skips lines that start with a space). mongosh asks for it (-p).
function cli(c, mask) {
  const p = pw(c, mask, sq)
  switch (c.kind) {
    case 'postgres':
      return `PGPASSWORD=${p} psql -h ${c.host} -p ${c.port} -U ${sq(c.user)} ${sq(c.database)}`
    case 'mysql':
      return `MYSQL_PWD=${p} mysql -h ${c.host} -P ${c.port} -u ${sq(c.user)} ${sq(c.database)}`
    case 'mariadb':
      return `MYSQL_PWD=${p} mariadb -h ${c.host} -P ${c.port} -u ${sq(c.user)} ${sq(c.database)}`
    case 'redis':
    case 'valkey':
      return `REDISCLI_AUTH=${p} ${c.kind === 'valkey' ? 'valkey-cli' : 'redis-cli'} -h ${c.host} -p ${c.port} --user ${sq(c.user || 'default')}`
    case 'mongodb':
      return `mongosh ${sq(`mongodb://${enc(c.user)}@${hostport(c)}/${enc(c.database)}?${mongoQuery(c)}`)} -p`
  }
  return ''
}

// prop: a value escaped for a Java .properties file.
const prop = (s) => String(s).replace(/\\/g, '\\\\').replace(/([=:#!])/g, '\\$1').replace(/^ /, '\\ ')

function jdbc(c, mask) {
  const db = c.database
  const base = c.kind === 'postgres' ? `jdbc:postgresql://${hostport(c)}/${db}` : `jdbc:${c.kind}://${hostport(c)}/${db}`
  return [
    '# JDBC URL, user and password (a .properties file)',
    `url=${prop(base)}`,
    `user=${prop(c.user)}`,
    `password=${mask ? MASK : prop(c.password)}`,
  ].join('\n')
}

function prisma(c, mask) {
  const provider = c.kind === 'postgres' ? 'postgresql' : c.kind === 'mongodb' ? 'mongodb' : 'mysql'
  return [
    ...(c.kind === 'mongodb' ? ['# Prisma writes only to a MongoDB replica set: a highly available database.'] : []),
    '# .env',
    `DATABASE_URL="${url(c, { mask, scheme: c.kind === 'postgres' ? 'postgresql' : undefined })}"`,
    '',
    '// schema.prisma',
    'datasource db {',
    `  provider = "${provider}"`,
    '  url      = env("DATABASE_URL")',
    '}',
  ].join('\n')
}

function python(c, mask) {
  if (c.kind === 'mongodb') {
    return ['from pymongo import MongoClient', '', `client = MongoClient(${dq(url(c, { mask }))})`, `db = client[${dq(c.database)}]`].join('\n')
  }
  if (isRedis(c.kind)) {
    return ['import redis', '', `r = redis.Redis(host=${dq(c.host)}, port=${c.port}, username=${dq(c.user || 'default')}, password=${lit(c, mask)})`].join('\n')
  }
  const sa = c.kind === 'postgres' ? 'postgresql+psycopg' : 'mysql+pymysql'
  const engine = c.kind === 'postgres' ? 'django.db.backends.postgresql' : 'django.db.backends.mysql'
  return [
    '# SQLAlchemy',
    'from sqlalchemy import create_engine',
    `engine = create_engine(${dq(url(c, { mask, scheme: sa }))})`,
    '',
    '# Django settings.py',
    'DATABASES = {',
    '    "default": {',
    `        "ENGINE": ${dq(engine)},`,
    `        "NAME": ${dq(c.database)},`,
    `        "USER": ${dq(c.user)},`,
    `        "PASSWORD": ${lit(c, mask)},`,
    `        "HOST": ${dq(c.host)},`,
    `        "PORT": ${dq(c.port)},`,
    '    }',
    '}',
  ].join('\n')
}

function node(c, mask) {
  switch (c.kind) {
    case 'postgres':
      return ["import pg from 'pg'", '', 'const pool = new pg.Pool({', `  host: ${dq(c.host)},`, `  port: ${c.port},`, `  user: ${dq(c.user)},`, `  password: ${lit(c, mask)},`, `  database: ${dq(c.database)},`, '})'].join('\n')
    case 'mysql':
    case 'mariadb':
      return ["import mysql from 'mysql2/promise'", '', 'const pool = mysql.createPool({', `  host: ${dq(c.host)},`, `  port: ${c.port},`, `  user: ${dq(c.user)},`, `  password: ${lit(c, mask)},`, `  database: ${dq(c.database)},`, '})'].join('\n')
    case 'redis':
    case 'valkey':
      return ["import Redis from 'ioredis'", '', 'const redis = new Redis({', `  host: ${dq(c.host)},`, `  port: ${c.port},`, `  username: ${dq(c.user || 'default')},`, `  password: ${lit(c, mask)},`, '})'].join('\n')
    case 'mongodb':
      return ["import { MongoClient } from 'mongodb'", '', `const client = new MongoClient(${dq(url(c, { mask }))})`, `const db = client.db(${dq(c.database)})`].join('\n')
  }
  return ''
}

function golang(c, mask) {
  switch (c.kind) {
    case 'postgres':
      return ['// github.com/jackc/pgx/v5/pgxpool', `pool, err := pgxpool.New(ctx, ${dq(url(c, { mask }))})`].join('\n')
    case 'mysql':
    case 'mariadb': {
      // go-sql-driver DSN: user:password@tcp(host:port)/db
      const dsn = `${c.user}:${pw(c, mask)}@tcp(${hostport(c)})/${c.database}?parseTime=true`
      return ['// github.com/go-sql-driver/mysql', `db, err := sql.Open("mysql", ${dq(dsn)})`].join('\n')
    }
    case 'redis':
    case 'valkey':
      return ['// github.com/redis/go-redis/v9', 'rdb := redis.NewClient(&redis.Options{', `\tAddr:     ${dq(hostport(c))},`, `\tUsername: ${dq(c.user || 'default')},`, `\tPassword: ${lit(c, mask)},`, '})'].join('\n')
    case 'mongodb':
      return ['// go.mongodb.org/mongo-driver/v2/mongo', `client, err := mongo.Connect(options.Client().ApplyURI(${dq(url(c, { mask }))}))`].join('\n')
  }
  return ''
}

function rails(c, mask) {
  if (isRedis(c.kind)) {
    return ['# config/cable.yml or a cache store', 'production:', '  adapter: redis', `  url: ${dq(url(c, { mask }))}`].join('\n')
  }
  return [
    '# config/database.yml',
    'production:',
    `  adapter: ${c.kind === 'postgres' ? 'postgresql' : 'mysql2'}`,
    `  host: ${dq(c.host)}`,
    `  port: ${c.port}`,
    `  database: ${dq(c.database)}`,
    `  username: ${dq(c.user)}`,
    `  password: ${lit(c, mask)}`,
  ].join('\n')
}

// formats: the tabs of the Connect dialog for a connection: { key, label,
// text }. Masked text for the screen with { mask: true }.
export function formats(c, { mask = false } = {}) {
  const k = c.kind
  if (!connectKinds.includes(k)) return []
  const client = { postgres: 'psql', mysql: 'mysql', mariadb: 'mariadb', redis: 'redis-cli', valkey: 'valkey-cli', mongodb: 'mongosh' }[k]
  const out = [
    { key: 'url', label: 'URL', text: url(c, { mask }) },
    { key: 'cli', label: client, text: cli(c, mask) },
  ]
  if (k === 'postgres' || isMy(k)) out.push({ key: 'jdbc', label: 'JDBC', text: jdbc(c, mask) })
  if (!isRedis(k)) out.push({ key: 'prisma', label: 'Prisma', text: prisma(c, mask) })
  out.push({ key: 'python', label: isRedis(k) ? 'Python' : k === 'mongodb' ? 'PyMongo' : 'SQLAlchemy / Django', text: python(c, mask) })
  out.push({ key: 'node', label: { postgres: 'Node (pg)', mysql: 'Node (mysql2)', mariadb: 'Node (mysql2)', redis: 'Node (ioredis)', valkey: 'Node (ioredis)', mongodb: 'Node (mongodb)' }[k], text: node(c, mask) })
  out.push({ key: 'go', label: 'Go', text: golang(c, mask) })
  if (k !== 'mongodb') out.push({ key: 'rails', label: 'Rails', text: rails(c, mask) })
  return out
}

// proxyCommand: the `flotila proxy` command for a database ID, with the
// port pinned (-p) so the strings stay right: the proxy fails instead of
// taking another port when that one is busy.
export function proxyCommand(id, kind, { pool = false } = {}) {
  const port = pool ? POOL_PORT : proxyPorts[kind]
  return `flotila proxy ${String(id).replaceAll('--', '/')}${pool ? ' -pool' : ''}${port ? ' -p ' + port : ''}`
}
