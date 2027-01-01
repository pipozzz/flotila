<script>
  import { smooth } from '../lib/theme.svelte.js'
  import { plural } from '../lib/plural.js'
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import { untrack, tick } from 'svelte'
  // Create or edit a database. Engine and name are fixed after creation.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ConflictDialog from '../components/ConflictDialog.svelte'
  import ShowAsCode from '../components/ShowAsCode.svelte'
  import DraftBanner from '../components/DraftBanner.svelte'
  import { useDraft } from '../lib/drafts.svelte.js'
  import Field from '../components/form/Field.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Choice from '../components/form/Choice.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import DbParamsEditor from '../components/DbParamsEditor.svelte'
  import LinkApps from '../components/LinkApps.svelte'
  import { linkToApps, linkSummary, validEnv } from '../lib/dblinks.js'
  import FormGroup from '../components/form/FormGroup.svelte'
  import SettingSearch from '../components/form/SettingSearch.svelte'
  import { api } from '../lib/api.js'
  import { refresh, fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { sys } from '../lib/system.svelte.js'
  import { dbKind, dbDefaults, dbNoun, splitId, redisLike } from '../lib/format.js'
  import { nameError, schedules } from '../lib/forms.js'
  import SizePresetPicker from '../components/SizePresetPicker.svelte'
  import { defaultPresets, loadPresets } from '../lib/sizes.js'

  let { id: idProp = null, project: newProject = null, env: newEnv = null, kind: newKind = '', section = '' } = $props()
  // App.svelte keys this form by route, so a different target remounts it:
  // read the props once.
  const { id, where } = untrack(() => ({
    id: idProp,
    where: idProp ? splitId(idProp) : { project: newProject, environment: newEnv },
  }))
  const editing = !!id
  const defaults = dbDefaults
  const subs = { redis: 'Cache and queues', valkey: 'Cache and queues (Redis fork)', mongodb: 'Document database', libsql: 'SQLite over HTTP', clickhouse: 'Analytics (columnar SQL)',
    s3: 'Object storage, one bucket', meilisearch: 'Search engine', nats: 'Messaging and streams (JetStream)', rabbitmq: 'Message broker (AMQP)', qdrant: 'Vector database', redpanda: 'Event streaming (Kafka API)' }
  const nameHints = { s3: 'Also the bucket name (at least 3 characters).', meilisearch: 'Names the service.', nats: 'Names the service.', rabbitmq: 'Also the vhost name.', qdrant: 'Names the service.', redpanda: 'Names the service.' }
  // Mirrors app.ReservedDBNames: the server's own databases (ClickHouse turns dashes into underscores).
  const reserved = { postgres: ['postgres', 'template0', 'template1'], mysql: ['mysql', 'sys'], mariadb: ['mysql', 'sys'], mongodb: ['admin', 'config', 'local'], clickhouse: ['system', 'information-schema'] }
  const noBackup = $derived(!!dbKind[kind]?.noBackup)

  let loading = $state(editing)
  let loadError = $state(null)
  let saving = $state(false)
  let linking = $state(false)
  let serverError = $state('')
  // The database's ETag when the form was filled (If-Match on save; a 412
  // opens the conflict dialog).
  let etag = ''
  let conflict = $state(false)
  let tried = $state(false)

  let name = $state('')
  let kind = $state(untrack(() => (dbKind[newKind] ? newKind : 'postgres')))
  // Apps to link the new database to (#603): {[appId]: {on, env}}.
  let linkPicks = $state({})
  const linkChosen = $derived(Object.entries(linkPicks).filter(([, p]) => p.on))
  let version = $state('')
  let memory = $state(512)
  let cpu = $state(500) // what an unset one gets
  // Size presets (#834): a pick sets CPU and memory (the record keeps numbers).
  let sizeInfo = $state({ presets: defaultPresets, currency: '' })
  loadPresets(where.project ?? '').then((r) => { sizeInfo = r })
  let backupOn = $state(true)
  let schedule = $state('0 3 * * *')
  let keep = $state(14)
  let keepWeekly = $state(0)
  let keepMonthly = $state(0)
  // backup.anomaly (#825): '' = the project's threshold
  let anom = $state({ off: false, shrink: '', slow: '', failures: '' })
  let copyOn = $state(false)
  let copyRepo = $state(null) // the cluster's second repository (admins see it)
  api.backupCopy().then((c) => (copyRepo = c)).catch(() => {})
  let pitr = $state(false)
  let drillOn = $state(false)
  let drillSchedule = $state('0 5 * * 0')
  let drillCheck = $state('')
  const checkHint = {
    postgres: 'SQL, e.g. SELECT 1/count(*) FROM orders',
    mysql: 'SQL, e.g. SELECT 1/count(*) FROM orders',
    mariadb: 'SQL, e.g. SELECT 1/count(*) FROM orders',
    libsql: 'SQL, e.g. SELECT count(*) FROM orders',
    mongodb: 'mongosh, e.g. db.orders.countDocuments()',
    redis: 'A command, e.g. EXISTS config',
    valkey: 'A command, e.g. EXISTS config',
    clickhouse: 'SQL, e.g. SELECT 1/count() FROM events',
    s3: 'A prefix in the bucket, e.g. uploads/',
  }
  const checkEmpty = { s3: 'Empty: count all objects.', redis: 'Empty: count the keys.', valkey: 'Empty: count the keys.', mongodb: 'Empty: count the collections.' }
  // One extension per database (each runs its own image); a stored one
  // cannot be switched off or changed.
  let ext = $state('')
  let ext0 = $state('')
  const extensions = [
    { id: 'vector', label: 'pgvector', image: 'pgvector/pgvector', min: 13, max: 18, help: 'Vector similarity search (vector type, <-> distance).' },
    { id: 'postgis', label: 'PostGIS', image: 'postgis/postgis', min: 13, max: 18, help: 'Geographic objects and queries (geometry, geography, ST_ functions).' },
    { id: 'timescaledb', label: 'TimescaleDB', image: 'timescale/timescaledb', min: 15, max: 18, help: 'Time series: hypertables partitioned by time, compression, continuous aggregates.' },
  ]
  const extOf = (id) => extensions.find((x) => x.id === id)
  // Extensions created in the database (pg_extensions): the allow list,
  // plus the image's own extension; one taken off stays installed.
  let pgExt = $state([])
  let pgExt0 = $state([])
  const contrib = [
    ['pg_trgm', 'trigram similarity, fast LIKE/ILIKE indexes'], ['uuid-ossp', 'UUID generators'], ['citext', 'case-insensitive text'],
    ['hstore', 'key/value pairs in a column'], ['unaccent', 'text search without accents'], ['pgcrypto', 'hashing and encryption functions'],
    ['btree_gin', 'GIN indexes on scalar types'], ['btree_gist', 'GiST indexes on scalar types, exclusion constraints'], ['tablefunc', 'crosstab and other table functions'],
    ['fuzzystrmatch', 'soundex, levenshtein'], ['intarray', 'integer array operators and indexes'], ['ltree', 'hierarchical labels (tree paths)'],
    ['pg_stat_statements', 'query statistics (the Insights tab creates it too)'],
  ]
  const pgExtChoices = $derived(ext ? [[ext, `${extOf(ext)?.label ?? ext}, from the image`], ...contrib] : contrib)
  const pgExtDropped = $derived(pgExt0.filter((e) => !pgExt.includes(e)))
  let replicas = $state(0)
  let replicas0 = $state(0)
  let primary = $state(0) // the member that is the primary (a promote sets it)
  let failoverOn = $state(false)
  let failoverAfter = $state(60)
  let poolOn = $state(false)
  let poolMode = $state('transaction')
  let poolSize = $state(20)
  let poolClients = $state(1000)
  let pool = $state('') // node pool (placement); fixed once the database has data
  let poolPrefer = $state(false)
  let pools = $state([])
  const dbPool = $derived(pools.find((p) => p.databases)?.name ?? 'default') // new databases without a pool
  api.pools().then((ps) => { pools = ps }).catch(() => {})
  // Query insights: pg_stat_statements (postgres, new databases get it) or
  // performance_schema (mysql: on by default; mariadb: opt-in, costs memory).
  let insights = $state(true)
  const insightKinds = ['postgres', 'mysql', 'mariadb']
  let insights0 = $state(true)
  const autoPct = $derived(maxPolicy && maxPolicy !== 'noeviction' ? 50 : 60) // app.RedisLimit
  let maxmemory = $state('') // redis: maxmemory ('' = a part of the memory) and maxmemory-policy
  let maxPolicy = $state('')
  let redis0 = $state('')
  const redisPolicies = [['noeviction', 'errors on writes when full (default)'], ['allkeys-lru', 'least recently used key'], ['allkeys-lfu', 'least frequently used key'], ['allkeys-random', 'any key'], ['volatile-lru', 'least recently used key with a TTL'], ['volatile-lfu', 'least frequently used key with a TTL'], ['volatile-random', 'any key with a TTL'], ['volatile-ttl', 'key with the nearest expiry']]
  // Redis's notation: bytes or k/kb/m/mb/g/gb (k = 1000, kb = 1024).
  function redisBytes(s) {
    const m = s.trim().toLowerCase().match(/^([0-9]{1,15})(b|k|kb|m|mb|g|gb)?$/)
    if (!m) return null
    return +m[1] * ({ '': 1, b: 1, k: 1e3, kb: 1024, m: 1e6, mb: 2 ** 20, g: 1e9, gb: 2 ** 30 })[m[2] ?? '']
  }
  let slowms = $state('') // mongodb: the profiler's threshold (profile.slowms; '' = off)
  let slowms0 = $state('')
  // Configuration parameters (params): rows of name and value.
  const paramKinds = ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey']
  let params = $state([])
  let params0 = $state('')
  const paramsBody = () => Object.fromEntries(params.filter((p) => p.name && String(p.value).trim()).map((p) => [p.name, String(p.value).trim()]))
  const paramsSig = () => JSON.stringify(Object.entries(paramsBody()).sort())
  let maintOn = $state(false) // postgres: scheduled VACUUM (ANALYZE) (maintenance)
  let maintSchedule = $state('0 3 * * 0')
  // Minor version updates (updates): off, notify or apply in a window.
  // A new one asks to be told; an existing one keeps what it has.
  let updMinor = $state(id ? 'off' : 'notify')
  let updCron = $state('0 3 * * 0')
  let updDuration = $state('2h')
  let updTz = $state('')
  const updOff = $derived(kind === 'postgres' && !!ext)
  let rotateOn = $state(false) // password rotation (rotate)
  let rotateOn0 = $state(false)
  let rotateEvery = $state('') // '' = on demand
  const rotateKinds = ['postgres', 'mysql', 'mariadb', 'redis', 'valkey']
  // Masking rules: run on this database's copies (previews, environment
  // copies, restores with mask).
  let masking = $state([])
  const maskKinds = ['postgres', 'mysql', 'mariadb']
  const maskRules = [['email', 'email: user+hash@example.com'], ['name', 'name: Person ABC123'], ['phone', 'phone: +1555…'], ['hash', 'hash: md5 of the value'], ['null', 'null'], ['fixed', 'fixed value…'], ['truncate', 'truncate: empty the table']]
  let maskCheck = $state(null)
  let maskChecking = $state(false)
  const ruleOf = (m) => (m.kind === 'fixed' ? 'fixed:' + (m.value ?? '') : m.kind)
  const maskBody = () => masking.filter((m) => m.table.trim()).map((m) => ({ table: m.table.trim(), ...(m.kind === 'truncate' ? {} : { column: m.column.trim() }), rule: ruleOf(m) }))
  // Refresh from another database of the project (refresh): set or
  // changed by the project's admins.
  let refreshOn = $state(false)
  let refreshFrom = $state('')
  let refreshSchedule = $state('')
  let refreshMask = $state(false)
  let refreshStop = $state(false)
  const refreshAdmin = $derived(can.admin(where.project))
  const refreshSources = $derived(fleet.dbs.filter((d) => d.project === where.project && d.kind === kind && d.id !== id))
  async function checkMasking() {
    maskChecking = true
    try { maskCheck = (await api.checkMasking(id, { masking: maskBody() })).checks } catch (e) { toast(e.message, 'bad') } finally { maskChecking = false }
  }

  $effect(() => { if (!editing) memory = defaults[kind].mem })
  $effect(() => { if (!editing) insights = kind !== 'mariadb' })

  function loadDB() {
    loading = true; loadError = null
    api.db(id).then(({ addon: db, etag: et }) => {
      etag = et ?? ''
      name = db.name; kind = db.kind; version = db.version ?? ''; memory = db.memory_mb || defaults[db.kind]?.mem || 512; cpu = db.cpu || 500
      ext0 = ext = db.extensions?.[0] ?? ''
      pgExt = [...(db.pg_extensions ?? [])]; pgExt0 = [...pgExt]
      replicas0 = replicas = db.replicas ?? 0; primary = db.primary ?? 0
      failoverOn = !!db.failover; failoverAfter = db.failover?.after_seconds ?? 60
      insights0 = insights = db.insights ?? db.kind === 'mysql'
      maxmemory = db.redis?.maxmemory ?? ''; maxPolicy = db.redis?.maxmemory_policy ?? ''; redis0 = `${maxmemory}|${maxPolicy}`
      masking = (db.masking ?? []).map((r) => ({ table: r.table, column: r.column ?? '', kind: r.rule.startsWith('fixed:') ? 'fixed' : r.rule, value: r.rule.startsWith('fixed:') ? r.rule.slice(6) : '' }))
      rotateOn0 = rotateOn = !!db.rotate; rotateEvery = db.rotate?.every ?? ''
      slowms0 = slowms = db.profile?.slowms ? String(db.profile.slowms) : ''
      params = Object.entries(db.params ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, value]) => ({ name, value })); params0 = paramsSig()
      maintOn = !!db.maintenance; maintSchedule = db.maintenance?.schedule ?? '0 3 * * 0'
      updMinor = db.updates?.minor || 'off'; updCron = db.updates?.window?.cron ?? '0 3 * * 0'; updDuration = db.updates?.window?.duration ?? '2h'; updTz = db.updates?.window?.time_zone ?? ''
      refreshOn = !!db.refresh; refreshFrom = db.refresh?.from ?? ''; refreshSchedule = db.refresh?.schedule ?? ''; refreshMask = !!db.refresh?.mask; refreshStop = !!db.refresh?.stop_apps
      pool = db.placement?.pool ?? ''; poolPrefer = !!db.placement?.prefer
      poolOn = !!db.pooler; poolMode = db.pooler?.mode ?? 'transaction'; poolSize = db.pooler?.pool_size ?? 20; poolClients = db.pooler?.max_clients ?? 1000
      backupOn = !!db.backup; schedule = db.backup?.schedule ?? '0 3 * * *'; keep = db.backup?.keep_daily ?? 14; pitr = !!db.backup?.pitr
      keepWeekly = db.backup?.keep_weekly ?? 0; keepMonthly = db.backup?.keep_monthly ?? 0; copyOn = !!db.backup?.copy
      { const a = db.backup?.anomaly ?? {}; anom = { off: !!a.off, shrink: a.shrink_percent || '', slow: a.slow_factor || '', failures: a.failures || '' } }
      drillOn = !!db.backup?.drill; drillSchedule = db.backup?.drill?.schedule ?? '0 5 * * 0'; drillCheck = db.backup?.drill?.check ?? ''
      dbOpen = Object.fromEntries(Object.keys(dbOpen).map((g) => [g, dbSet(g).length > 0]))
      loading = false
      // ?section=: the database page's links; "Turn on backups" turns them on.
      if (section === 'backup') { backupOn = true; tick().then(() => { const el = document.getElementById('d-sch'); el?.scrollIntoView({ block: 'center' }); el?.focus() }) }
      if (section === 'size') tick().then(() => { const el = document.getElementById('d-mem'); el?.scrollIntoView({ block: 'center' }); el?.focus() })
      if (section === 'ha') tick().then(() => { const el = document.getElementById('d-ha'); el?.scrollIntoView({ block: 'center' }); el?.focus() })
    }).catch((e) => { loadError = e; loading = false })
  }
  if (editing) loadDB()

  // Kinds with replicas, and the versions they need (as the API checks).
  const replicaKind = $derived(['postgres', 'mysql', 'mariadb', 'mongodb'].includes(kind))
  // MongoDB: always three servers, which elect a primary by themselves.
  const mongoSet = $derived(kind === 'mongodb')
  function replicaVersionError(kind, tag) {
    const v = (tag.match(/^[0-9.]*/)[0] || '0').split('.').map((n) => +n || 0)
    if (kind === 'postgres' && v[0] < 13) return 'Replicas need a tag starting with the Postgres major, 13 or newer.'
    if (kind === 'mysql' && (v[0] < 8 || (v[0] === 8 && v[1] === 0 && v.length > 2 && v[2] < 26))) return 'Replicas need a tag starting with the MySQL version, 8.0.26 or newer.'
    if (kind === 'mariadb' && (v[0] < 10 || (v[0] === 10 && v.length > 1 && v[1] < 5))) return 'Replicas need a tag starting with the MariaDB version, 10.5 or newer.'
    if (kind === 'mongodb' && v[0] < 5) return 'Replicas need a tag starting with the MongoDB version, 5.0 or newer.'
    return ''
  }
  const errors = $derived.by(() => {
    const e = {}
    if (!editing) { const n = nameError(name); if (n) e.name = n; else if (kind === 's3' && name.length < 3) e.name = 'A bucket name needs at least 3 characters.'; else if (reserved[kind]?.includes(name)) e.name = `${name} is reserved: ${kind} keeps a database of that name for itself.` }
    if (backupOn && !schedule.trim()) e.schedule = 'Enter a backup schedule.'
    if (backupOn && drillOn && !drillSchedule.trim()) e.drill = 'Enter a drill schedule.'
    if (backupOn && drillOn && drillCheck.length > 2000) e.check = 'At most 2000 characters.'
    if (kind === 'postgres' && ext) {
      const x = extOf(ext), major = parseInt(version.trim() || defaults.postgres.version) || 0
      if (major < x.min || major > x.max) e.version = `${x.label} needs a tag starting with the Postgres major, ${x.min} to ${x.max}.`
    }
    if (kind === 'postgres' && backupOn && pitr && (parseInt(version.trim() || defaults.postgres.version) || 0) < 13) e.version = 'Point-in-time recovery needs a tag starting with the Postgres major, 13 or newer.'
    if (replicas > 0) { const v = replicaVersionError(kind, version.trim() || defaults[kind].version); if (v) e.version = v }
    if (redisLike(kind) && maxmemory.trim()) {
      const n = redisBytes(maxmemory)
      if (n == null) e.maxmemory = 'Bytes or a number with k, kb, m, mb, g or gb, e.g. 200mb.'
      else if (n < 2 ** 20) e.maxmemory = 'At least 1mb.'
      else if (+memory && n > +memory * 2 ** 20) e.maxmemory = `More than the memory (${memory} MB): ${kind} would be killed before it evicts.`
    }
    if (kind === 'mongodb' && slowms.trim() && !(/^[0-9]+$/.test(slowms.trim()) && +slowms >= 1 && +slowms <= 60000)) e.slowms = 'Milliseconds, 1 to 60000.'
    if (kind === 'postgres' && maintOn && !maintSchedule.trim()) e.maint = 'Enter a schedule.'
    else if (kind === 'postgres' && maintOn && maintSchedule.trim().split(/\s+/).length !== 5) e.maint = 'Five fields: minute hour day month weekday.'
    if (kind === 'redpanda' && +memory < 512) e.memory = 'Redpanda needs at least 512 MB.'
    if (refreshOn && !noBackup && !refreshFrom) e.refresh = 'Choose the source database.'
    else if (refreshOn && !noBackup && refreshSchedule.trim() && refreshSchedule.trim().split(/\s+/).length !== 5) e.refreshSchedule = 'Five fields: minute hour day month weekday.'
    if (!updOff && updMinor === 'apply' && updCron.trim().split(/\s+/).length !== 5) e.updCron = 'Five fields: minute hour day month weekday.'
    if (!updOff && updMinor === 'apply' && !/^(?=.)([0-9]+h)?([0-9]+m)?$/.test(updDuration.trim())) e.updDuration = 'A duration from 15m to 24h, e.g. 2h or 90m.'
    if (paramKinds.includes(kind) && params.some((p) => !p.name && String(p.value).trim())) e.params = 'Choose a parameter for each value, or remove the row.'
    if (!editing && linkChosen.some(([, p]) => !validEnv(p.env.trim()))) e.links = 'A variable name for each app to link.'
    if (replicaKind && replicas < primary) e.replicas = `Member ${primary} is the primary: promote member 0 before removing it.`
    return e
  })
  const err = (k) => (tried ? errors[k] ?? '' : '')

  function dbBody() {
    const b = { kind }
    if (!editing) Object.assign(b, { project: where.project, environment: where.environment, name })
    if (version.trim()) b.version = version.trim()
    if (+memory) b.memory_mb = +memory
    if (cpu) b.cpu = cpu
    if (kind === 'postgres' && ext) b.extensions = [ext]
    if (kind === 'postgres') b.pg_extensions = pgExt.filter((e) => !['vector', 'postgis', 'timescaledb'].includes(e) || e === ext)
    if (replicaKind && replicas) b.replicas = replicas
    if (replicaKind && !mongoSet && replicas && failoverOn) b.failover = { after_seconds: failoverAfter }
    if (insightKinds.includes(kind)) b.insights = insights
    if (kind === 'mongodb' && slowms.trim()) b.profile = { slowms: +slowms }
    if (paramKinds.includes(kind)) b.params = paramsBody()
    if (kind === 'postgres' && maintOn) b.maintenance = { schedule: maintSchedule.trim() }
    if (redisLike(kind) && (maxmemory.trim() || maxPolicy)) b.redis = { ...(maxmemory.trim() ? { maxmemory: maxmemory.trim().toLowerCase() } : {}), ...(maxPolicy ? { maxmemory_policy: maxPolicy } : {}) }
    if (maskKinds.includes(kind)) b.masking = maskBody()
    if (!updOff && updMinor !== 'off') b.updates = { minor: updMinor, ...(updMinor === 'apply' ? { window: { cron: updCron.trim(), duration: updDuration.trim(), ...(updTz.trim() ? { time_zone: updTz.trim() } : {}) } } : {}) }
    if (refreshOn && !noBackup) b.refresh = { from: refreshFrom, ...(refreshSchedule.trim() ? { schedule: refreshSchedule.trim() } : {}), ...(refreshMask && maskKinds.includes(kind) ? { mask: true } : {}), ...(refreshStop ? { stop_apps: true } : {}) }
    if (rotateKinds.includes(kind) && rotateOn && !replicas) b.rotate = rotateEvery ? { every: rotateEvery } : {}
    if (pool) b.placement = { pool, ...(poolPrefer && pool !== 'default' ? { prefer: true } : {}) }
    if (kind === 'postgres' && poolOn) b.pooler = { mode: poolMode, pool_size: poolSize, max_clients: poolClients }
    if (backupOn && !noBackup) b.backup = { schedule: schedule.trim(), keep_daily: +keep || 14, ...(+keepWeekly ? { keep_weekly: +keepWeekly } : {}), ...(+keepMonthly ? { keep_monthly: +keepMonthly } : {}), ...(copyOn ? { copy: true } : {}), ...(kind === 'postgres' && pitr ? { pitr: true } : {}),
      ...(drillOn ? { drill: { schedule: drillSchedule.trim(), ...(drillCheck.trim() ? { check: drillCheck.trim() } : {}) } } : {}) }
    if (b.backup) {
      const a = { ...(anom.off ? { off: true } : {}), ...(+anom.shrink ? { shrink_percent: +anom.shrink } : {}), ...(+anom.slow ? { slow_factor: +anom.slow } : {}), ...(+anom.failures ? { failures: +anom.failures } : {}) }
      if (Object.keys(a).length) b.backup.anomaly = a
    }
    return b
  }

  async function save(ev) {
    ev?.preventDefault()
    tried = true; serverError = ''
    if (Object.keys(errors).length) {
      // Unfold the groups holding an error, then scroll to the first one.
      for (const [g, keys] of Object.entries(dbErrKeys)) if (keys.some((k) => errors[k])) dbOpen[g] = true
      tick().then(() => document.querySelector('[aria-invalid="true"], p.text-bad, [id$="-err"]')?.scrollIntoView({ block: 'center', behavior: smooth() }))
      return
    }
    const b = dbBody()
    const target = id ?? `${where.project}--${where.environment}--${name}`
    saving = true
    try {
      const res = await api.putDB(target, b, editing ? etag || undefined : undefined)
      conflict = false
      draft.clear()
      toast(editing ? 'Saved' : res?.approval ? `Waiting for approval: the ${dbNoun(kind)} is created once it is approved` : `Creating ${dbNoun(kind)}…`)
      if (res?.warning) toast(res.warning, 'bad', 8000)
      for (const w of res?.warnings ?? []) toast(w.startsWith('backups: ') ? w.slice(9) : w.startsWith('capacity: ') ? `Capacity: ${w.slice(10)}` : `Policy warning: ${w}`, 'bad', 8000)
      // The record exists now (it need not run yet): link the chosen apps,
      // one PATCH each through the normal gated route.
      if (!editing && linkChosen.length) {
        if (res?.approval) toast(`The apps were not linked: link them from the ${dbNoun(kind)} page once it is approved`, 'bad', 8000)
        else {
          linking = true
          const out = await linkToApps({ id: target, name, kind }, linkChosen.map(([app, p]) => ({ app, env: p.env.trim() })))
          const ok = linkSummary(out)
          if (ok) toast(ok)
          for (const r of out.filter((x) => x.status === 'failed')) toast(`Could not link ${r.app.split('--').pop()}: ${r.error}`, 'bad', 10000)
        }
      }
      await refresh()
      go(href.db(target))
    } catch (e) {
      if (e.conflict) { conflict = true; return }
      conflict = false; serverError = e.message
    } finally { saving = false; linking = false }
  }
  // Overwrite: save again against the version stored now.
  function overwrite() {
    api.db(id).then((d) => { etag = d.etag ?? ''; save() }).catch((e) => { conflict = false; serverError = e.message })
  }
  function reload() {
    conflict = false; tried = false; serverError = ''
    draft.reset()
    loadDB()
    toast(`Reloaded ${name}: the form shows the current version`)
  }
  const back = editing ? href.db(id) : href.env(where.project, where.environment)

  // ---- folded groups and the search ----
  // Engine, name, version, memory and the backup schedule come first; the
  // rest is folded into groups that open by themselves when the stored
  // database sets something in them.
  let dbOpen = $state({ retention: false, extensions: false, pooler: false, config: false, security: false, updates: false, placement: false })
  const dbErrKeys = { config: ['slowms', 'maint', 'params'], updates: ['refresh', 'refreshSchedule', 'updCron', 'updDuration'] }
  function dbSet(g) {
    const out = []
    const add = (on, l) => { if (on) out.push(l) }
    if (g === 'retention') { add(+keepWeekly, 'weekly'); add(+keepMonthly, 'monthly'); add(copyOn, 'copy'); add(kind === 'postgres' && pitr, 'point-in-time recovery'); add(anom.off || +anom.shrink || +anom.slow || +anom.failures, 'anomaly thresholds') }
    else if (g === 'extensions' && kind === 'postgres') { add(ext, extOf(ext)?.label ?? ext); add(pgExt.length, `${pgExt.length} in the database`) }
    else if (g === 'pooler') add(kind === 'postgres' && poolOn, 'on')
    else if (g === 'config') {
      add(kind === 'mongodb' && slowms.trim(), 'profiler')
      add(paramKinds.includes(kind) && params.some((p) => p.name), 'parameters'); add(insightKinds.includes(kind) && insights !== (kind !== 'mariadb'), insights ? 'insights on' : 'insights off'); add(kind === 'postgres' && maintOn, 'maintenance')
    } else if (g === 'security') { add(rotateKinds.includes(kind) && !replicas && rotateOn, 'password rotation'); add(maskKinds.includes(kind) && masking.length, 'masking') }
    else if (g === 'updates') { add(!updOff && updMinor !== 'off', `updates: ${updMinor}`); add(!noBackup && refreshOn, 'refresh') }
    else if (g === 'placement') { add(pool, `pool ${pool}`) }
    return out
  }
  const searchItems = $derived.by(() => {
    const out = []
    const it = (key, label, where, target, keywords = '', grp = '', when = true) => { if (when) out.push({ key, label, where, target, keywords, grp }) }
    it('name', 'Name', 'Engine', 'd-name', 'database name')
    it('ver', 'Version (image tag)', 'Engine', 'd-ver', 'version tag image')
    it('mem', 'Memory', 'Engine', 'd-mem', 'size ram mb storage')
    const bk = !noBackup, r = 'Backups · Retention and recovery'
    it('bk', 'Back up', 'Backups', 'd-bk', 'backup restic', '', bk)
    it('sch', 'Backup schedule', 'Backups', 'd-sch', 'cron backup', '', bk && backupOn)
    it('keep', 'Keep daily backups', 'Backups', 'd-keep', 'retention', '', bk && backupOn)
    it('keepw', 'Keep weekly', r, 'd-keepw', 'retention weeks', 'retention', bk && backupOn)
    it('keepm', 'Keep monthly', r, 'd-keepm', 'retention months', 'retention', bk && backupOn)
    it('copy', 'Copy to the second repository', r, 'd-copy', 'backup copy repository', 'retention', bk && backupOn)
    it('pitr', 'Point-in-time recovery', r, 'd-pitr', 'pitr wal', 'retention', bk && backupOn && kind === 'postgres')
    it('drill', 'Restore drill', 'Backups', 'd-drill-on', 'drill test restore check', '', bk && backupOn)
    const pg = kind === 'postgres'
    it('ext', 'Extension image', 'More settings · Extensions', 'd-ext', 'pgvector postgis timescaledb vector', 'extensions', pg)
    it('pgext', 'Extensions in the database', 'More settings · Extensions', 'd-pgext', 'pg_trgm uuid citext hstore pgcrypto create extension', 'extensions', pg)
    it('ha', 'High availability', 'High availability', 'd-ha', 'ha replica standby cluster failover')
    it('rep', 'Replicas', 'High availability', 'd-rep', 'replica standby read-only ha', '', replicaKind && !mongoSet && replicas > 0)
    it('fo', 'Automatic failover', 'High availability', 'd-failover', 'failover promote ha', '', replicaKind && !mongoSet && replicas > 0)
    it('pooler', 'Connection pooler', 'More settings · Connection pooler', 'd-pool-on', 'pgbouncer pool connections', 'pooler', pg)
    const c = 'More settings · Configuration and insights'
    it('maxmem', 'Data limit (maxmemory)', 'Engine', 'd-maxmem', 'memory limit eviction size storage', '', redisLike(kind))
    it('maxpol', 'When the limit is reached (maxmemory-policy)', 'Engine', 'd-maxpol', 'eviction lru lfu policy', '', redisLike(kind))
    it('slowms', 'Slow operation threshold', c, 'd-slowms', 'profiler slowms', 'config', kind === 'mongodb')
    it('params', 'Configuration parameters', c, 'd-params-add', 'params work_mem shared_buffers max_connections settings', 'config', paramKinds.includes(kind))
    it('ins', 'Query insights', c, 'd-insights', 'pg_stat_statements performance_schema', 'config', insightKinds.includes(kind))
    it('maint', 'Scheduled maintenance', c, 'd-maint-on', 'vacuum analyze', 'config', pg)
    const sc = 'More settings · Credentials and masking'
    it('rot', 'Password rotation', sc, 'd-rotate', 'rotate password credentials', 'security', rotateKinds.includes(kind) && !replicas)
    it('mask', 'Data masking', sc, 'd-maskadd', 'mask anonymize pii', 'security', maskKinds.includes(kind))
    const u = 'More settings · Updates and refresh'
    it('upd', 'Minor version updates', u, 'd-updmode', 'update patch version window', 'updates', !updOff)
    it('refresh', 'Refresh from another database', u, 'd-refresh', 'refresh staging copy', 'updates', !noBackup)
    it('pool', 'Node pool', 'More settings · Placement', 'd-pool', 'placement pool node', 'placement')
    return out
  })
  // Highly available = a replica that takes over by itself.
  function setHA(v) {
    if (v === 'one') replicas = 0
    else if (!replicas) { replicas = mongoSet ? 2 : 1; failoverOn = !mongoSet }
  }
  const pickSetting = (x) => { if (x.grp) dbOpen[x.grp] = true }

  // A draft of the form while it is edited (#733); the form holds no
  // secret values (flotila generates the passwords).
  const draft = useDraft({
    form: 'db', id: id ?? `new:${where.project}/${where.environment}`, etag: () => etag, ready: () => !loading && !loadError,
    snapshot: () => ({ name, kind, linkPicks, version, memory, cpu, backupOn, schedule, keep, keepWeekly, keepMonthly, anom, copyOn, pitr, drillOn, drillSchedule, drillCheck, ext, pgExt, replicas, failoverOn, failoverAfter, poolOn, poolMode, poolSize, poolClients, pool, poolPrefer, insights, maxmemory, maxPolicy, slowms, params, maintOn, maintSchedule, updMinor, updCron, updDuration, updTz, rotateOn, rotateEvery, masking, refreshOn, refreshFrom, refreshSchedule, refreshMask, refreshStop }),
    restore: (d) => {
      const cur = { name, kind, linkPicks, version, memory, cpu, backupOn, schedule, keep, keepWeekly, keepMonthly, anom, copyOn, pitr, drillOn, drillSchedule, drillCheck, ext, pgExt, replicas, failoverOn, failoverAfter, poolOn, poolMode, poolSize, poolClients, pool, poolPrefer, insights, maxmemory, maxPolicy, slowms, params, maintOn, maintSchedule, updMinor, updCron, updDuration, updTz, rotateOn, rotateEvery, masking, refreshOn, refreshFrom, refreshSchedule, refreshMask, refreshStop }
      ;({ name, kind, linkPicks, version, memory, cpu, backupOn, schedule, keep, keepWeekly, keepMonthly, anom, copyOn, pitr, drillOn, drillSchedule, drillCheck, ext, pgExt, replicas, failoverOn, failoverAfter, poolOn, poolMode, poolSize, poolClients, pool, poolPrefer, insights, maxmemory, maxPolicy, slowms, params, maintOn, maintSchedule, updMinor, updCron, updDuration, updTz, rotateOn, rotateEvery, masking, refreshOn, refreshFrom, refreshSchedule, refreshMask, refreshStop } = { ...cur, ...d })
      if (editing) { name = cur.name; kind = cur.kind } // fixed once created
    },
  })
</script>

{#if loadError}
  <ErrorState error={loadError} retry={loadDB} what="the database" />
{:else if loading}
  <Skeleton rows={4} h="h-14" />
{:else}
<form onsubmit={save} novalidate class="mx-auto max-w-3xl" {@attach draft.track}>
  <div class="animate-rise">
    <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
      <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(where.project, where.environment)} class="hover:text-ink">{where.project}</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(where.project, where.environment)} class="hover:text-ink">{where.environment}</a><Icon name="chevron" class="size-3 text-faint" />
      <span aria-current="page" class="text-ink">{editing ? `${name} · edit` : 'new add-on'}</span>
    </nav>
    <div class="mt-2">
      <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">{editing ? `Edit ${name}` : 'New add-on'}</h1>
      <HelpLink class="ml-1" key="page.db" />
    </div>
    <p class="mt-1 text-muted">On a persistent volume, on one server or with replicas. flotila generates the password (or keys); linked apps get them automatically.</p>
  </div>
  <DraftBanner {draft} kind="database" />

  <div class="mt-6 max-w-sm">
    <SettingSearch items={searchItems} onpick={pickSetting} id="db-setting-search" placeholder="Find a setting: replicas, pooler, masking…" />
  </div>

  {#if serverError}
    <div role="alert" class="mt-6 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13.5px] text-bad"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span><b>Could not save.</b> {serverError}</span></div>
  {/if}

  <section class="card mt-8 p-5 sm:p-6" aria-labelledby="h-eng">
    <div>
      <h2 id="h-eng" class="inline text-[16px] font-semibold">Engine</h2>
      <HelpLink class="ml-1" key="db.engines" />
    </div>
    <div class="mt-4">
      {#if editing}
        <p class="flex items-center gap-3 text-[14px]"><span aria-hidden="true" class="mono flex size-9 items-center justify-center rounded-lg text-[11px] font-bold text-white" style="background:{dbKind[kind]?.color}">{dbKind[kind]?.short}</span><span class="font-medium">{dbKind[kind]?.label}</span><span class="text-[12.5px] text-faint">The engine cannot change after creation.</span></p>
      {:else}
      <Choice label="Engine" bind:value={kind} options={Object.entries(dbKind).map(([k, v]) => ({
        value: k, title: v.label, sub: subs[k] ?? 'Relational database', swatch: v.color, short: v.short,
      }))} />
      {/if}
    </div>
    <div class="mt-5 grid gap-5 sm:grid-cols-2">
      <Field label="Name" id="d-name" error={err('name')} hint={editing ? 'Cannot be changed.' : nameHints[kind] ?? 'Also the database name inside the engine.'}>
        <input id="d-name" class="input mono" bind:value={name} readonly={editing} maxlength="30" placeholder="main" autocomplete="off" aria-invalid={!!err('name')} />
      </Field>
      <Field label="Version (image tag)" id="d-ver" optional error={err('version')} hint="Defaults to {defaults[kind].version}. {editing && ['postgres', 'mysql', 'mariadb'].includes(kind) ? 'For a new major version use Upgrade in the database’s Settings tab.' : ''}">
        <input id="d-ver" class="input mono" bind:value={version} placeholder={defaults[kind].version} />
      </Field>
      <div class="sm:col-span-2">
        <SizePresetPicker id="d-size" presets={sizeInfo.presets} currency={sizeInfo.currency} cpu={cpu || 500} mem={memory} onpick={(p) => { cpu = p.cpu; memory = p.memory_mb }} label="{dbNoun(kind) === 'service' ? 'Service' : 'Database'} size" />
      </div>
      <Field label="CPU" id="d-cpu" hint="Reserved."><Stepper id="d-cpu" bind:value={cpu} min={0} max={64000} step={100} suffix="MHz" /></Field>
      <Field label="Memory" id="d-mem" error={err('memory')} hint={kind === 'redpanda' ? 'The broker takes 80 % for itself; at least 512 MB.' : redisLike(kind) ? `${dbKind[kind].label} keeps all its data in memory: this is how much fits.` : undefined}><Stepper id="d-mem" bind:value={memory} min={kind === 'redpanda' ? 512 : 64} max={65536} step={128} suffix="MB" /></Field>
      {#if redisLike(kind)}
        <Field label="Data limit (maxmemory)" id="d-maxmem" optional error={err('maxmemory')} hint="Empty: {autoPct} % of the memory. The rest is for {kind} itself and for saving to disk.">
          <input id="d-maxmem" class="input mono" placeholder={`automatic: ${Math.floor((+memory || 256) * autoPct / 100)}mb`} bind:value={maxmemory} />
        </Field>
        <Field label="When the limit is reached" id="d-maxpol" hint={redisPolicies.find(([p]) => p === (maxPolicy || 'noeviction'))?.[1]}>
          <select id="d-maxpol" class="input mono" bind:value={maxPolicy}>
            <option value="">default (noeviction)</option>
            {#each redisPolicies as [p] (p)}<option value={p}>{p}</option>{/each}
          </select>
        </Field>
      {/if}
    </div>
    <p class="mt-4 max-w-xl text-[12.5px] text-muted">{#if redisLike(kind)}On disk it keeps only a copy of the data for a restart.{:else}Storage has no size to set.{/if} The volume grows with the data, up to the free disk of its machine.{#if redisLike(kind) && editing && `${maxmemory.trim().toLowerCase()}|${maxPolicy}` !== redis0}{' '}<span class="text-warn">Saving restarts {kind} (it reloads its data from the append-only file).</span>{/if}</p>
  </section>

  <section class="card mt-6 p-5 sm:p-6" aria-labelledby="h-ha">
    <div>
      <h2 id="h-ha" class="inline text-[16px] font-semibold">High availability</h2>
      <HelpLink class="ml-1" key="db.replicas" />
    </div>
    {#if replicaKind}
      <p class="mt-1 text-[13px] text-muted">What happens when the machine this database runs on fails.</p>
      <div id="d-ha" tabindex="-1" class="mt-4">
        <Choice label="High availability" bind:value={() => (replicas > 0 ? 'ha' : 'one'), setHA} options={[
          { value: 'one', icon: 'server', title: 'One server', sub: 'The database is down until its machine is back.' },
          { value: 'ha', icon: 'layers', title: 'Highly available', sub: mongoSet ? 'Three servers on three machines (a replica set); another takes over by itself.' : 'Copies on other machines; one takes over by itself.' },
        ]} />
      </div>
      {#if replicas > 0 && mongoSet}
        <p class="mt-4 max-w-xl text-[12.5px] text-muted">When the primary's machine fails, the other two elect a new one in about ten seconds. Two of the three must run. Each takes the memory and CPU above, on its own volume, so the cluster needs three machines with room for it.</p>
        <p class="mt-2 max-w-xl text-[12.5px] text-muted">Transactions and change streams work too, as they need a replica set.</p>
        {#if replicas0 === 0 && editing}<p class="mt-2 flex items-center gap-1.5 text-[12px] text-warn"><Icon name="alert" class="size-3" />Saving restarts the database once; the others then copy its data.</p>{/if}
      {:else if replicas > 0}
        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          <Field label="Replicas" id="d-rep" error={err('replicas')} hint="Each takes the memory and CPU above, on its own volume.">
            <Stepper id="d-rep" bind:value={replicas} min={1} max={2} />
          </Field>
          {#if failoverOn}
            <Field label="Take over after" id="d-fo" hint="Seconds with the machine down (30-3600). Planned maintenance moves the primary at once.">
              <Stepper id="d-fo" bind:value={failoverAfter} min={30} max={3600} step={10} suffix="s" />
            </Field>
          {/if}
        </div>
        <div class="mt-5 flex items-start justify-between gap-4">
          <div>
            <p class="text-[14px] font-medium">Automatic failover</p>
            <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">The replica that received the most becomes the primary; apps connect to it by the same address. The last writes a replica had not received yet are lost. Off: promote one yourself on the database page.</p>
          </div>
          <Toggle id="d-failover" bind:checked={failoverOn} label="Automatic failover" />
        </div>
        <p class="mt-3 max-w-xl text-[12.5px] text-muted">Replicas also serve read-only connections (a link with <span class="mono">replica</span>) and the backups.</p>
        {#if replicas > replicas0 && editing}<p class="mt-1 text-[12px] text-faint">A new replica copies the whole database first.</p>{/if}
        {#if replicas0 === 0 && editing}<p class="mt-1 flex items-center gap-1.5 text-[12px] text-warn"><Icon name="alert" class="size-3" />Saving restarts the primary once.</p>{/if}
      {:else if err('replicas')}<p class="mt-2 text-[12px] text-bad" role="alert">{err('replicas')}</p>{/if}
    {:else}
      <p id="d-ha" tabindex="-1" class="mt-1 max-w-xl text-[13px] text-muted">{dbKind[kind].label} runs on one server here: when its machine fails, it is down until the machine is back{noBackup ? '' : ', or until you restore a backup into a new one'}. Replicas that take over are there for Postgres, MySQL, MariaDB and MongoDB.</p>
    {/if}
  </section>

  {#if !editing}
  <section class="card mt-6 p-5 sm:p-6" aria-labelledby="h-links">
    <div>
      <h2 id="h-links" class="inline text-[16px] font-semibold">Link to apps <span class="text-[12.5px] font-normal text-faint">optional</span></h2>
      <HelpLink class="ml-1" key="db.links" />
    </div>
    <p class="mt-1 text-[13px] text-muted">Apps of {where.project} / {where.environment} that get this {dbNoun(kind)} once it is created. You can link more later from its page.</p>
    <div class="mt-4"><LinkApps db={{ name, kind, project: where.project, environment: where.environment }} bind:picks={linkPicks} idp="dl" /></div>
    {#if err('links')}<p class="mt-2 text-[12px] text-bad" role="alert">{err('links')}</p>{/if}
  </section>
  {/if}

  {#if noBackup}
  <section class="card mt-6 p-5 sm:p-6" aria-labelledby="h-bk">
    <div>
      <h2 id="h-bk" class="inline text-[16px] font-semibold">Backups</h2>
      <HelpLink class="ml-1" key="db.backups" />
    </div>
    <p class="mt-1 text-[13px] text-muted">{dbKind[kind].noBackup}</p>
  </section>
  {:else}
  <section class="card mt-6 p-5 sm:p-6" aria-labelledby="h-bk">
    <div class="flex items-start justify-between gap-4">
      <div>
        <div>
          <h2 id="h-bk" class="inline text-[16px] font-semibold">Backups</h2>
          <HelpLink class="ml-1" key="db.backups" />
        </div>
        <p class="mt-1 text-[13px] text-muted">A dump into the restic repository. Restore lives on the {dbNoun(kind)} page.</p>
        {#if dbKind[kind]?.backupNote}<p class="mt-1 max-w-xl text-[12.5px] text-muted">{dbKind[kind].backupNote}</p>{/if}
      </div>
      <Toggle id="d-bk" bind:checked={backupOn} label="Back up" />
    </div>
    {#if backupOn && sys.info?.backup_repository === false}
      <p role="alert" class="mt-4 flex items-start gap-2 rounded-lg border border-bad/40 bg-bad/5 p-3 text-[12.5px] text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>No backup repository is set up, so these backups fail until there is one. {#if can.admin()}<a class="font-medium underline" href={href.system()}>Set it up on the System page</a>.{:else}Ask an admin to set it up on the System page.{/if}</span></p>
    {/if}
    {#if backupOn}
      <div class="mt-5 grid gap-5 sm:grid-cols-2">
        <Field label="Schedule" id="d-sch" error={err('schedule')} hint="Cron expression in UTC.">
          <input id="d-sch" class="input mono" bind:value={schedule} aria-invalid={!!err('schedule')} />
          <div class="mt-2 flex flex-wrap gap-1.5">
            {#each schedules as sc}<button type="button" class="chip hover:text-ink {schedule === sc.cron ? '!border-accent !text-accent' : ''}" onclick={() => (schedule = sc.cron)}>{sc.label}</button>{/each}
          </div>
        </Field>
        <Field label="Keep daily backups" id="d-keep"><Stepper id="d-keep" bind:value={keep} min={1} max={365} suffix="days" /></Field>
      </div>
      <div class="mt-6 flex items-start justify-between gap-4 border-t border-line pt-5">
        <div>
          <p class="text-[14px] font-medium">Restore drill</p>
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Restores the latest backup into a throwaway copy of the database and runs a check, so a backup that does not restore shows up before you need it. Results go to the database page and notifications.</p>
        </div>
        <Toggle id="d-drill-on" bind:checked={drillOn} label="Restore drill" />
      </div>
      {#if drillOn}
        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          <Field label="Drill schedule" id="d-drill" error={err('drill')} hint="Cron expression in UTC. After the backup it tests.">
            <input id="d-drill" class="input mono" bind:value={drillSchedule} aria-invalid={!!err('drill')} />
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each [{ label: 'Weekly (Sunday 5:00)', cron: '0 5 * * 0' }, { label: 'Daily at 5:00', cron: '0 5 * * *' }] as sc}<button type="button" class="chip hover:text-ink {drillSchedule === sc.cron ? '!border-accent !text-accent' : ''}" onclick={() => (drillSchedule = sc.cron)}>{sc.label}</button>{/each}
            </div>
          </Field>
          <Field label="Check" id="d-check" error={err('check')} hint={kind === 's3' ? 'The drill prints the count and size of the objects under the prefix. ' + checkEmpty.s3 : 'Runs against the restored data; an error fails the drill. ' + (checkEmpty[kind] ?? 'Empty: count the tables.')}>
            <input id="d-check" class="input mono" bind:value={drillCheck} placeholder={checkHint[kind]} aria-invalid={!!err('check')} />
          </Field>
        </div>
      {/if}
      <div class="mt-5">
        <FormGroup id="g-db-retention" title="Retention and recovery" icon="shield" sub="Weekly and monthly backups, the second repository{kind === 'postgres' ? ', point-in-time recovery' : ''}" set={dbSet('retention')} bind:open={dbOpen.retention}>
            <Field label="Keep weekly" id="d-keepw" optional hint="The newest backup of each of that many weeks, besides the daily ones."><Stepper id="d-keepw" bind:value={keepWeekly} min={0} max={520} suffix="weeks" /></Field>
            <Field label="Keep monthly" id="d-keepm" optional hint="The newest backup of each of that many months."><Stepper id="d-keepm" bind:value={keepMonthly} min={0} max={240} suffix="months" /></Field>
            <div class="flex items-start justify-between gap-4 sm:col-span-2">
              <div>
                <p class="text-[13.5px] font-medium">Copy to the second repository</p>
                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">{copyRepo?.configured ? `Each backup is stored in ${copyRepo.repository} too, with the same retention; restore from either.` : copyRepo ? 'No second repository is set up yet: an admin adds one on the System page.' : 'Each backup also goes to the cluster\'s second repository (set up by an admin on the System page).'}</p>
              </div>
              <Toggle id="d-copy" bind:checked={copyOn} label="Copy to the second repository" disabled={copyRepo && !copyRepo.configured && !copyOn} />
            </div>
          <fieldset class="border-t border-line pt-5 sm:col-span-2">
            <legend class="text-[13.5px] font-medium">Backup anomaly alert</legend>
            <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Alerts when a backup is much smaller or slower than the median of the 7 before it, or keeps failing. Empty: the project's threshold (50%, 3×, 3 by default).</p>
            <div class="mt-2 flex flex-wrap items-end gap-3">
              <label class="grid gap-1 text-[12px] text-muted" for="d-an-shrink">Smaller by (%)<input id="d-an-shrink" type="number" min="1" max="99" class="input h-9 w-24" bind:value={anom.shrink} placeholder="project" disabled={anom.off} /></label>
              <label class="grid gap-1 text-[12px] text-muted" for="d-an-slow">Slower by (×)<input id="d-an-slow" type="number" min="2" max="100" class="input h-9 w-24" bind:value={anom.slow} placeholder="project" disabled={anom.off} /></label>
              <label class="grid gap-1 text-[12px] text-muted" for="d-an-fail">Failures in a row<input id="d-an-fail" type="number" min="1" max="100" class="input h-9 w-24" bind:value={anom.failures} placeholder="project" disabled={anom.off} /></label>
              <label class="flex h-9 items-center gap-2 text-[13px]"><input id="d-an-off" type="checkbox" bind:checked={anom.off} />Off for this database</label>
            </div>
          </fieldset>
          {#if kind === 'postgres'}
            <div class="flex items-start justify-between gap-4 border-t border-line pt-5 sm:col-span-2">
              <div>
                <p class="text-[14px] font-medium">Point-in-time recovery</p>
                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Streams the WAL to the repository continuously and adds a base backup to each scheduled one, so a new database can be restored to any second of the last {keep} days. Allows replication for the stream in <span class="mono">pg_hba.conf</span>; saving restarts the database once.</p>
              </div>
              <Toggle id="d-pitr" bind:checked={pitr} label="Point-in-time recovery" />
            </div>
          {/if}
        </FormGroup>
      </div>
    {:else}
      <p class="mt-4 flex items-center gap-2 text-[13px] text-warn"><Icon name="alert" class="size-3.5" />Without backups a disk failure loses the data.</p>
    {/if}
  </section>
  {/if}

  <section class="card mt-6 p-5 sm:p-6" aria-labelledby="h-more">
    <h2 id="h-more" class="text-[16px] font-semibold">More settings</h2>
    <p class="mt-1 text-[13px] text-muted">Folded until you need them; a group opens by itself when it holds a setting.</p>
    <div class="mt-4 grid gap-2.5">
      {#if kind === 'postgres'}
      <FormGroup id="g-db-extensions" title="Extensions" icon="layers" sub={'An image with pgvector, PostGIS or TimescaleDB, extensions created in the database'} set={dbSet('extensions')} cols={false} divided bind:open={dbOpen.extensions}>
        <div><fieldset disabled={!!ext0}>
          <legend class="text-[14px] font-medium">Extension</legend>
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Runs an image of the same Postgres major that carries the extension and creates it; existing data stays. One per database.</p>
          <div class="mt-3 grid gap-2 sm:grid-cols-4">
            <label class="flex cursor-pointer items-start gap-2 rounded-lg border p-3 text-[13px] {ext === '' ? 'border-accent bg-accent/5' : 'border-line'}">
              <input id="d-ext" type="radio" class="mt-0.5" name="d-ext" value="" bind:group={ext} /><span><span class="font-medium">None</span><span class="block text-[12px] text-faint">The official image.</span></span>
            </label>
            {#each extensions as x (x.id)}
              <label class="flex cursor-pointer items-start gap-2 rounded-lg border p-3 text-[13px] {ext === x.id ? 'border-accent bg-accent/5' : 'border-line'}">
                <input type="radio" class="mt-0.5" name="d-ext" value={x.id} bind:group={ext} />
                <span class="min-w-0 [overflow-wrap:anywhere]"><span class="font-medium">{x.label}</span><span class="block text-[12px] text-faint">{x.help} <span class="mono">{x.image}</span>, Postgres {x.min}-{x.max}.</span></span>
              </label>
            {/each}
          </div>
          {#if ext0}<p class="mt-2 text-[12px] text-faint">{extOf(ext0)?.label ?? ext0} cannot be switched off or changed: tables may use it.</p>
          {:else if editing && ext}<p class="mt-2 flex items-center gap-1.5 text-[12px] text-warn"><Icon name="alert" class="size-3" />Saving restarts the database on the new image; text indexes are rebuilt once.</p>{/if}
        </fieldset></div>
        <div><fieldset>
          <legend class="text-[14px] font-medium">Extensions in the database</legend>
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Created with <span class="mono">CREATE EXTENSION IF NOT EXISTS</span> when the database runs; no restart. Taking one off the list leaves it installed: drop it on the database page.</p>
          <div id="d-pgext" tabindex="-1" class="mt-3 grid gap-x-4 gap-y-1.5 sm:grid-cols-2 lg:grid-cols-3">
            {#each pgExtChoices as [n, help] (n)}
              <label class="flex cursor-pointer items-start gap-2 text-[13px]">
                <input type="checkbox" class="mt-0.5" value={n} bind:group={pgExt} />
                <span><span class="mono">{n}</span><span class="block text-[12px] text-faint">{help}</span></span>
              </label>
            {/each}
          </div>
          {#if pgExtDropped.length}<p class="mt-2 text-[12px] text-faint">{pgExtDropped.join(', ')} stay{pgExtDropped.length === 1 ? 's' : ''} installed until dropped on the database page.</p>{/if}
        </fieldset></div>
      </FormGroup>
      {/if}
      {#if kind === 'postgres'}
      <FormGroup id="g-db-pooler" title="Connection pooler" icon="server" sub="PgBouncer in front of the database" set={dbSet('pooler')} cols={false} divided bind:open={dbOpen.pooler}>
          <div>
            <div class="flex items-start justify-between gap-4">
              <div>
                <p class="text-[14px] font-medium">Connection pooler</p>
                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">PgBouncer in front of the primary, for apps that open many short connections. Links with <span class="mono">pooled</span> connect through it; it follows a promote. Takes 100 MHz and 64 MB.</p>
              </div>
              <Toggle id="d-pool-on" bind:checked={poolOn} label="Connection pooler" />
            </div>
            {#if poolOn}
              <div class="mt-5 grid gap-5 sm:grid-cols-3">
                <Field label="Pool mode" id="d-pmode" hint={poolMode === 'transaction' ? 'A server connection per transaction: no session state (SET, LISTEN, advisory locks) across transactions.' : 'A server connection per client connection.'}>
                  <select id="d-pmode" class="input" bind:value={poolMode}>
                    <option value="transaction">transaction</option>
                    <option value="session">session</option>
                  </select>
                </Field>
                <Field label="Pool size" id="d-psize" hint="Server connections per database and user.">
                  <Stepper id="d-psize" bind:value={poolSize} min={1} max={80} />
                </Field>
                <Field label="Max clients" id="d-pcli" hint="Client connections the pooler accepts.">
                  <Stepper id="d-pcli" bind:value={poolClients} min={10} max={10000} step={50} />
                </Field>
              </div>
            {/if}
          </div>
      </FormGroup>
      {/if}
      {#if paramKinds.includes(kind)}
      <FormGroup id="g-db-config" title="Configuration and insights" icon="settings" sub={'Engine parameters, profiler, query insights, scheduled maintenance'} set={dbSet('config')} error={tried && !!(errors.slowms || errors.maint || errors.params)} cols={false} divided bind:open={dbOpen.config}>
        {#if kind === 'mongodb'}
          <div>
            <p class="text-[14px] font-medium">Profiler</p>
            <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Records operations slower than the threshold in each database's <span class="mono">system.profile</span> (1 MB per database) for the slow operations on the Insights tab. Costs a write per slow operation.{#if editing && slowms.trim() !== slowms0}{' '}<span class="text-warn">Saving restarts the database (a few seconds without connections).</span>{/if}</p>
            <div class="mt-4 grid gap-5 sm:grid-cols-2">
              <Field label="Slow operation threshold (ms)" id="d-slowms" error={err('slowms')} hint="Empty: the profiler is off. E.g. 100.">
                <input id="d-slowms" class="input mono" inputmode="numeric" placeholder="off" bind:value={slowms} />
              </Field>
            </div>
          </div>
        {/if}
          {#if paramKinds.includes(kind)}
            <div>
          <DbParamsEditor {kind} {editing} bind:rows={params} changed={paramsSig() !== params0} />
          {#if err('params')}<p class="mt-2 text-[12px] text-bad">{err('params')}</p>{/if}
            </div>
          {/if}
        {#if insightKinds.includes(kind)}
          <div class="flex items-start justify-between gap-4">
            <div>
              <p class="text-[14px] font-medium">Query insights</p>
              <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">
                {#if kind === 'postgres'}Loads <span class="mono">pg_stat_statements</span> for the slowest and most frequent queries on the Insights tab. Costs a little CPU per query.
                {:else if kind === 'mysql'}Keeps <span class="mono">performance_schema</span> on (MySQL's default) for the slowest and most frequent statements and unused indexes on the Insights tab.
                {:else}Turns on <span class="mono">performance_schema</span> for the slowest and most frequent statements and unused indexes on the Insights tab. Off by default in MariaDB: it takes some memory (plan about 100 MB more).{/if}
                {#if editing && insights !== insights0} <span class="text-warn">Saving restarts the database (a few seconds without connections).</span>{/if}</p>
            </div>
            <Toggle id="d-insights" bind:checked={insights} label="Query insights" />
          </div>
        {/if}
          {#if kind === 'postgres'}
          <div>
            <div class="flex items-start justify-between gap-4">
              <div>
                <p class="text-[14px] font-medium">Scheduled maintenance</p>
                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">A <span class="mono">VACUUM (ANALYZE)</span> of the whole database on a schedule, besides autovacuum: it frees dead rows for reuse, freezes old transaction IDs and refreshes the planner's statistics. Runs are listed on the Insights tab. Does not lock out reads or writes.</p>
              </div>
              <Toggle id="d-maint-on" bind:checked={maintOn} label="Scheduled maintenance" />
            </div>
            {#if maintOn}
              <div class="mt-4 max-w-xs">
                <Field label="Schedule (cron, UTC)" id="d-maint" error={err('maint')} hint="At most once an hour. 0 3 * * 0: Sundays at 03:00.">
                  <input id="d-maint" class="input mono" bind:value={maintSchedule} />
                </Field>
              </div>
            {/if}
          </div>
          {/if}
      </FormGroup>
      {/if}
      {#if (rotateKinds.includes(kind) && !replicas) || maskKinds.includes(kind)}
      <FormGroup id="g-db-security" title="Credentials and masking" icon="key" sub={'Password rotation, data masking for copies'} set={dbSet('security')} cols={false} divided bind:open={dbOpen.security}>
        {#if rotateKinds.includes(kind) && !replicas}
          <div>
            <div class="flex items-start justify-between gap-4">
              <div>
                <p class="text-[14px] font-medium">Password rotation</p>
                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">flotila sets a new password in the running database and restarts the linked apps with it, from the database page or on a schedule.{#if kind === 'mysql' || redisLike(kind)}{' '}The old one keeps working for 5 minutes.{/if}{#if editing && rotateOn !== rotateOn0}{' '}<span class="text-warn">Saving restarts the database once (a few seconds without connections).</span>{/if}</p>
              </div>
              <Toggle id="d-rotate" bind:checked={rotateOn} label="Password rotation" />
            </div>
            {#if rotateOn}
              <div class="mt-4 max-w-xs">
                <label class="label" for="d-rot">Rotate</label>
                <select id="d-rot" class="input mt-1.5" bind:value={rotateEvery}>
                  <option value="">On demand only</option>
                  <option value="7d">Every 7 days</option>
                  <option value="30d">Every 30 days</option>
                  <option value="90d">Every 90 days</option>
                  <option value="180d">Every 180 days</option>
                  {#if rotateEvery && !['7d', '30d', '90d', '180d'].includes(rotateEvery)}<option value={rotateEvery}>Every {rotateEvery}</option>{/if}
                </select>
              </div>
            {/if}
          </div>
        {/if}
          {#if maskKinds.includes(kind)}
        <div>
          <p class="text-[14px] font-medium">Data masking</p>
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Rules that run on copies of this database right after their restore: preview data, environment copies with data and restores with <b>mask</b>. This database is never changed. Values mask the same way each time, so joins on them still work.</p>
          {#if masking.length}
            <ul class="mt-4 grid gap-2">
              {#each masking as m, i (i)}
                {@const c = maskCheck?.[i]}
                <li class="flex flex-wrap items-center gap-2">
                  <label class="sr-only" for="mk-t-{i}">Table</label>
                  <input id="mk-t-{i}" class="input mono h-8 w-44" bind:value={m.table} placeholder="table" autocomplete="off" oninput={() => (maskCheck = null)} />
                  {#if m.kind !== 'truncate'}
                    <label class="sr-only" for="mk-c-{i}">Column</label>
                    <input id="mk-c-{i}" class="input mono h-8 w-36" bind:value={m.column} placeholder="column" autocomplete="off" oninput={() => (maskCheck = null)} />
                  {/if}
                  <label class="sr-only" for="mk-r-{i}">Rule</label>
                  <select id="mk-r-{i}" class="input h-8 w-48" bind:value={m.kind} onchange={() => (maskCheck = null)}>
                    {#each maskRules as [k, l] (k)}<option value={k}>{l}</option>{/each}
                  </select>
                  {#if m.kind === 'fixed'}<input class="input h-8 w-36" bind:value={m.value} placeholder="value" aria-label="Fixed value" maxlength="200" />{/if}
                  {#if c}<span class="text-[12px] {c.warning ? 'text-warn' : 'text-muted'}" title={c.warning ?? ''}>{c.warning ? 'not found' : `${c.rows?.toLocaleString() ?? '?'} rows`}</span>{/if}
                  <button type="button" class="btn-ghost ml-auto size-8 px-0" aria-label="Remove rule" onclick={() => { masking.splice(i, 1); maskCheck = null }}><Icon name="x" class="size-3.5" /></button>
                </li>
              {/each}
            </ul>
          {/if}
          <div class="mt-3 flex flex-wrap gap-2">
            <button type="button" id="d-maskadd" class="btn-outline h-8 text-[12.5px]" onclick={() => masking.push({ table: '', column: '', kind: 'email', value: '' })}><Icon name="plus" class="size-3.5" />Add rule</button>
            {#if editing && masking.length}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={maskChecking} onclick={checkMasking}>{maskChecking ? 'Checking…' : 'Check against this database'}</button>{/if}
          </div>
          {#if maskCheck}<p class="mt-2 text-[12px] text-faint">Rows each rule would change in a copy of this database now; nothing was changed.</p>{/if}
        </div>
          {/if}
      </FormGroup>
      {/if}
      <FormGroup id="g-db-updates" title="Updates and refresh" icon="rotate" sub={'Minor version updates, refresh from another database'} set={dbSet('updates')} error={tried && !!(errors.refresh || errors.refreshSchedule || errors.updCron || errors.updDuration)} cols={false} divided bind:open={dbOpen.updates}>
      <div>
        <p class="text-[14px] font-medium">Minor version updates</p>
        {#if updOff}
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">The extension's image follows the Postgres major on its own: there is no tag to update here.</p>
        {:else}
          <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Look in the registry for newer tags of the same major ({kind === 'postgres' ? '16.4 → 16.6' : ['redis', 'valkey'].includes(kind) ? '7.2.4 → 7.4.1' : '8.4.3 → 8.4.5'}) and notify, or update in a maintenance window: a backup first, replicas before the primary, back to the old tag if it does not come up. Needs a full version tag; a floating one (17-alpine) is pulled again when the database restarts.</p>
          <div class="mt-5 grid gap-5 sm:grid-cols-2">
            <Field label="Mode" id="d-updmode">
              <select id="d-updmode" class="input" bind:value={updMinor}>
                <option value="off">Off</option>
                <option value="notify">Notify (db_update_available)</option>
                <option value="apply">Apply in the maintenance window</option>
              </select>
            </Field>
            {#if updMinor === 'apply'}
              <Field label="Window opens (cron)" id="d-updcron" error={err('updCron')} hint="0 3 * * 0: Sundays at 03:00.">
                <input id="d-updcron" class="input mono" bind:value={updCron} />
              </Field>
              <Field label="Window length" id="d-upddur" error={err('updDuration')} hint="15m to 24h.">
                <input id="d-upddur" class="input mono" bind:value={updDuration} placeholder="2h" />
              </Field>
              <Field label="Time zone" id="d-updtz" optional hint="IANA name, e.g. Europe/Bratislava; empty: UTC.">
                <input id="d-updtz" class="input mono" bind:value={updTz} placeholder="UTC" />
              </Field>
            {/if}
          </div>
        {/if}
      </div>
        {#if !noBackup}
      <div>
        <div class="flex items-start justify-between gap-4">
          <div>
            <p class="text-[14px] font-medium">Refresh from another database</p>
            <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Restore the latest backup of another {dbKind[kind]?.label ?? kind} {dbNoun(kind)} of this project into this one, on a schedule or on demand from the Backups tab: a staging copy kept close to production. This {dbNoun(kind)}'s data is replaced each time. Not in a protected environment.{#if !refreshAdmin}{' '}Only the project's admins set or change it.{/if}</p>
          </div>
          <Toggle id="d-refresh" bind:checked={refreshOn} label="Refresh from another database" disabled={!refreshAdmin} />
        </div>
        {#if refreshOn}
          <div class="mt-5 grid gap-5 sm:grid-cols-2">
            <Field label="Source database" id="d-rfrom" error={err('refresh')} hint="Same project and engine, with backups.">
              <select id="d-rfrom" class="input mono" bind:value={refreshFrom} disabled={!refreshAdmin}>
                <option value="">Choose…</option>
                {#each refreshSources as s (s.id)}<option value={s.id}>{s.environment} / {s.name}{s.backup ? '' : ' (no backups)'}</option>{/each}
                {#if refreshFrom && !refreshSources.some((s) => s.id === refreshFrom)}<option value={refreshFrom}>{refreshFrom}</option>{/if}
              </select>
            </Field>
            <Field label="Schedule (cron, UTC)" id="d-rsch" optional error={err('refreshSchedule')} hint="At most once an hour; empty: only on demand. 0 4 * * *: daily at 04:00.">
              <input id="d-rsch" class="input mono" bind:value={refreshSchedule} placeholder="0 4 * * *" disabled={!refreshAdmin} />
            </Field>
            {#if maskKinds.includes(kind)}
              <label class="flex items-start gap-2.5 text-[13px] sm:col-span-full">
                <input type="checkbox" class="mt-0.5" bind:checked={refreshMask} disabled={!refreshAdmin} />
                <span><span class="font-medium">Mask the copy</span> <span class="text-muted">with the source's masking rules, right after the restore.</span></span>
              </label>
            {/if}
            <label class="flex items-start gap-2.5 text-[13px] sm:col-span-full">
              <input type="checkbox" class="mt-0.5" bind:checked={refreshStop} disabled={!refreshAdmin} />
              <span><span class="font-medium">Pause the linked apps</span> <span class="text-muted">while it runs (they show a maintenance page and are resumed after it), instead of seeing the data change under them.</span></span>
            </label>
          </div>
        {/if}
      </div>
        {/if}
      </FormGroup>
      <FormGroup id="g-db-placement" title="Placement" icon="pin" sub={'Node pool of the data volume'} set={dbSet('placement')} cols={false} divided bind:open={dbOpen.placement}>
        <div class="max-w-md">
      <Field label="Node pool" id="d-pool" hint={editing ? 'The data lives on a node of this pool. ' + (replicaKind ? 'To change it, use Move… in the ⋯ menu of its page.' : 'To change it, create a new one there and restore a backup into it.') : 'Where the data volume is created (bootstrap.sh --node-pool).'}>
        <div class="flex gap-2">
          <select id="d-pool" class="input min-w-0 flex-1" bind:value={pool} disabled={editing}>
            <option value="">{!editing && dbPool !== 'default' ? `${dbPool} (pool for databases)` : 'default'}</option>
            {#if !editing && dbPool !== 'default'}<option value="default">default</option>{/if}
            {#each pools.filter((p) => p.name !== 'default' && (editing || p.name !== dbPool)).concat(pool && pool !== 'default' && !pools.some((p) => p.name === pool) ? [{ name: pool, ready: 0 }] : []) as p (p.name)}
              <option value={p.name}>{p.name} · {plural(p.ready, 'node')}</option>
            {/each}
          </select>
          {#if pool && pool !== 'default'}<select class="input w-32" bind:value={poolPrefer} aria-label="Required or preferred"><option value={false}>required</option><option value={true}>preferred</option></select>{/if}
        </div>
      </Field>
        </div>
      </FormGroup>
    </div>
  </section>

  <div class="mt-6 flex items-center justify-end gap-2">
    <ShowAsCode kind="addon" id={() => id ?? `${where.project}--${where.environment}--${name}`} spec={dbBody} class="btn-ghost mr-auto" />
    <a href={back} class="btn-ghost">Cancel</a>
    <button type="submit" class="btn-primary h-9 px-4" disabled={saving}><Icon name="db" class="size-3.5" />{linking ? 'Linking apps…' : saving ? 'Saving…' : editing ? 'Save' : `Create ${dbNoun(kind)}`}</button>
  </div>
</form>
<ConflictDialog bind:open={conflict} kind="database" {name} busy={saving} onreload={reload} onoverwrite={overwrite} />
{/if}
