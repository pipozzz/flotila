<script>
  // The first thing on a database's Overview (#708), like AppSummary on an
  // app's: how to reach it, which apps use it, whether it is backed up, how
  // big it is and which version it runs, each from an endpoint of its own
  // so one that fails or is slow leaves the others.
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, bytes, dbKind, splitId } from '../lib/format.js'

  let { id, limit = undefined, db = null, sum = null, linked = [], onlink = null, class: cls = '' } = $props()

  const kind = $derived(db?.kind ?? sum?.kind ?? '')
  const k = $derived(dbKind[kind] ?? { label: kind, env: 'DATABASE_URL' })
  const ids = $derived(splitId(id))
  // Kinds with temporary credentials (flotila addon connect).
  const sqlKinds = ['postgres', 'mysql', 'mariadb']
  const healthKinds = sqlKinds

  // Each part: undefined while loading, null when there is nothing, false
  // when it could not be read.
  let backup = $state(undefined)
  let vols = $state(undefined)
  let update = $state(undefined)
  let health = $state(undefined)
  let quota = $state(undefined)
  const get = (p, set) => p.then(set, () => set(false))
  $effect(() => {
    let alive = true
    const on = (set) => (v) => alive && set(v)
    get(api.dbBackupStatus(id), on((v) => (backup = v)))
    get(api.dbVolumes(id), on((v) => (vols = v)))
    get(api.dbUpdate(id), on((v) => (update = v)))
    return () => { alive = false }
  })
  $effect(() => {
    if (!healthKinds.includes(kind)) { health = null; return }
    let alive = true
    get(api.dbHealth(id), (v) => alive && (health = v))
    return () => { alive = false }
  })
  // The project's volume quota: usage is read only when the project has a quota.
  const hasQuota = $derived(!!fleet.projects.find((x) => x.name === ids.project)?.quota)
  $effect(() => {
    const p = ids.project
    if (!p || !hasQuota) { quota = null; return }
    let alive = true
    get(api.projectUsage(p), (v) => alive && (quota = v))
    return () => { alive = false }
  })

  // Used by: the env variable each app reads it from (the app list's links).
  const users = $derived(linked.map((a) => {
    const s = fleet.apps.find((x) => x.id === a)
    const envs = (s?.addons ?? []).filter((l) => l.addon === id).map((l) => l.env)
    return { id: a, name: s?.name ?? splitId(a).name, envs }
  }))

  const ref = $derived(id.replaceAll('--', '/'))
  const proxyCmd = $derived(`flotila proxy ${ref}`)
  const connectCmd = $derived(`flotila addon connect ${ref}`)

  // Backups: warn without a repository, after a failed run or without a
  // success in twice the schedule's interval (stale).
  const bTone = $derived(!backup || backup.supported === false ? '' : !backup.schedule || !backup.repository || backup.stale || backup.last?.status === 'failed' ? 'warn' : 'ok')
  const keep = (r) => [r?.daily && `${r.daily}d`, r?.weekly && `${r.weekly}w`, r?.monthly && `${r.monthly}m`].filter(Boolean).join(' ')
  const inTime = (t) => {
    const s = (new Date(t) - Date.now()) / 1000
    if (!t || isNaN(s)) return ''
    return s < 60 ? 'in a minute' : s < 3600 ? `in ${Math.round(s / 60)} min` : s < 86400 ? `in ${Math.round(s / 3600)} h` : `in ${Math.round(s / 86400)} days`
  }

  const total = $derived(vols ? (vols.volumes ?? []).reduce((n, v) => n + (v.bytes ?? 0), 0) : 0)
  const measured = $derived(vols ? (vols.volumes ?? []).some((v) => v.bytes != null) : false)
  const growth = $derived(vols ? (vols.volumes ?? []).reduce((n, v) => n + (v.growth_per_day ?? 0), 0) : 0)
  const redis = $derived(['redis', 'valkey'].includes(db?.kind)) // all data in memory: its size is the memory
  const quotaGB = $derived(quota?.quota?.volume_gb ?? 0)
  const usedPct = $derived(quotaGB && quota?.reserved?.volume_bytes != null ? Math.round((100 * quota.reserved.volume_bytes) / (quotaGB * 2 ** 30)) : null)

  const connPct = $derived(health?.max_connections ? Math.round((100 * health.connections) / health.max_connections) : null)
  const lag = $derived(health?.replicas?.length ? Math.max(...health.replicas.map((r) => (r.streaming ? r.lag_seconds ?? 0 : Infinity))) : null)
  const firing = (kind) => health?.alerts?.some((a) => a.kind === kind && a.state === 'firing')
  const chipTone = (bad, warn) => (bad ? 'border-bad/30 bg-bad/10 text-bad' : warn ? 'border-warn/30 bg-warn/10 text-warn' : 'border-line text-muted')
</script>

{#snippet loading()}<p class="h-4 w-28 animate-pulse rounded bg-surface-2"></p>{/snippet}
{#snippet unreadable(what)}<p class="text-faint">{what} could not be read</p>{/snippet}

<dl aria-label="Summary" class="card grid gap-x-6 gap-y-4 p-4 text-[13px] grid-cols-2 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)] {cls}">
  <div class="col-span-2 min-w-0 lg:col-span-1">
    <dt class="label mb-1.5">Connect</dt>
    <dd class="min-w-0">
      <p class="flex min-w-0 items-center gap-1.5" title="Apps reach it through this service with the URL in their environment"><Icon name="db" class="size-3.5 shrink-0 text-muted" /><span class="mono truncate">{id}</span></p>
      <p class="mt-0.5 text-[12px] text-muted">in apps as <span class="mono">{k.env}</span></p>
      {#if can.deploy(id)}
        <p class="mono mt-1 flex min-w-0 items-center text-[12px]"><span class="truncate" title={proxyCmd}>{proxyCmd}</span><Copy text={proxyCmd} label="Copy the proxy command" /></p>
        {#if sqlKinds.includes(kind)}<p class="mono flex min-w-0 items-center text-[12px]"><span class="truncate" title={connectCmd}>{connectCmd}</span><Copy text={connectCmd} label="Copy the connect command" /></p>{/if}
      {/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Used by</dt>
    <dd class="min-w-0">
    {#each users.slice(0, 4) as u (u.id)}
      <a class="flex min-w-0 items-baseline gap-1.5 hover:text-accent" href={href.app(u.id)}><span class="truncate font-medium">{u.name}</span>{#if u.envs.length}<span class="mono truncate text-[11.5px] text-faint">{u.envs.join(', ')}</span>{/if}</a>
    {:else}
      <p class="text-faint">No app{#if onlink && can.deploy(id)}: <button type="button" class="text-accent hover:underline" onclick={onlink}>link one</button>{/if}</p>
    {/each}
    {#if users.length > 4}<p class="mt-0.5 text-[12px] text-faint">+{users.length - 4} more below</p>{/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Backups</dt>
    <dd class="min-w-0">
    {#if backup === undefined}{@render loading()}
    {:else if backup === false}{@render unreadable('Backups')}
    {:else if !backup.supported}
      <p class="text-faint">None for {k.label}</p>
    {:else if !backup.schedule}
      <p class="flex items-center gap-1.5 text-warn"><Icon name="alert" class="size-3.5 shrink-0" />Not backed up</p>
      {#if can.deploy(id)}<a class="text-[12px] text-accent hover:underline" href={href.editDB(id)}>Set a schedule</a>{/if}
    {:else}
      <a class="block min-w-0 hover:text-accent" href={href.db(id, 'backups')}>
        {#if !backup.repository}
          <span class="flex items-center gap-1.5 text-warn"><Icon name="alert" class="size-3.5 shrink-0" />No backup repository</span>
        {:else if backup.last}
          <span class="flex items-center gap-1.5 {bTone === 'warn' ? 'text-warn' : ''}"><Icon name={backup.last.status === 'failed' ? 'alert' : 'check'} class="size-3.5 shrink-0 {bTone === 'warn' ? '' : 'text-ok'}" />{backup.last.status === 'failed' ? 'Failed' : 'OK'} {ago(backup.last.time)}</span>
          {#if backup.last.status === 'failed' || backup.stale}<span class="block text-[12px] {backup.stale ? 'text-warn' : 'text-muted'}">{backup.last_success ? `last good ${ago(backup.last_success)}` : 'no good backup yet'}</span>{/if}
        {:else}
          <span class="flex items-center gap-1.5 {backup.stale ? 'text-warn' : 'text-muted'}">{#if backup.stale}<Icon name="alert" class="size-3.5 shrink-0" />{/if}No backup yet</span>
        {/if}
        <span class="block text-[12px] text-muted">{#if backup.waiting}<span class="text-warn">{backup.waiting}</span>{:else if backup.running}running now{:else if backup.next}next {inTime(backup.next)}{/if}{#if keep(backup.retention)}{' '}· keeps {keep(backup.retention)}{/if}{#if backup.pitr}{' '}· PITR{/if}</span>
      </a>
    {/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Size</dt>
    <dd class="min-w-0">
    {#if vols === undefined}{@render loading()}
    {:else if vols === false}{@render unreadable('Sizes')}
    {:else if !measured}
      <p class="text-faint">Not measured yet</p>
    {:else}
      <p><span class="font-medium tabular-nums">{bytes(total)}</span>{#if growth}<span class="ml-1.5 text-[12px] tabular-nums {growth > 0 ? 'text-warn' : 'text-muted'}">{growth > 0 ? '+' : '−'}{bytes(Math.abs(growth))}/day</span>{/if}</p>
      {#if quotaGB}<p class="text-[12px] {usedPct >= 90 ? 'text-warn' : 'text-muted'}">project {usedPct ?? '?'}% of {quotaGB} GB</p>{/if}
    {/if}
    {#if db?.memory_mb || redis}
      <p class="text-[12px] text-muted">{#if db?.memory_mb}{db.memory_mb} MB memory{:else}default memory{/if}{#if redis}{' '}· {#if limit}data limit {limit}{#if !db.redis?.maxmemory}{' '}(automatic){/if}{:else if limit === ''}<span class="text-warn" title="When the memory is full it is killed. Save its settings once: it gets a limit that fits its memory.">no data limit</span>{:else}data limit {db.redis?.maxmemory ?? 'automatic'}{/if}{/if}{#if can.deploy(id)}{' '}· <a class="text-accent hover:underline" href={`${href.editDB(id)}?section=size`}>change</a>{/if}</p>
    {/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Version</dt>
    <dd class="min-w-0">
      <p class="truncate">{k.label} <span class="mono">{db?.version ?? sum?.version ?? ''}</span></p>
      {#if update?.running}<p class="text-[12px] text-info">updating to {update.running.to}</p>
      {:else if update?.available}<p class="text-[12px] text-info">{update.available} available</p>{/if}
      {#if db && !db.replicas && ['postgres', 'mysql', 'mariadb', 'mongodb'].includes(db.kind)}<p class="text-[12px] text-muted">one server{#if can.deploy(id)} · <a class="text-accent hover:underline" href={`${href.editDB(id)}?section=ha`}>make it highly available</a>{/if}</p>{/if}
      {#if db?.replicas || db?.pooler || connPct != null || lag != null}
        <p class="mt-1 flex flex-wrap gap-1 text-[11.5px]">
          {#if db?.replicas}<span class="chip">{db.replicas === 1 ? '1 replica' : `${db.replicas} replicas`}</span>{/if}
          {#if db?.pooler}<span class="chip">pooler</span>{/if}
          {#if connPct != null}<span class="rounded border px-1.5 tabular-nums {chipTone(firing('db_connections') || connPct >= 90, connPct >= 70)}" title="Connections: {health.connections} of {health.max_connections}">conn {connPct}%</span>{/if}
          {#if lag != null}<span class="rounded border px-1.5 tabular-nums {chipTone(firing('db_replication_lag') || lag === Infinity, lag >= 30)}" title="The largest replica lag">{lag === Infinity ? 'replica stopped' : `lag ${lag < 10 ? lag.toFixed(1) : Math.round(lag)} s`}</span>{/if}
        </p>
      {/if}
    </dd>
  </div>
</dl>
