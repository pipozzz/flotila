<script>
  // A postgres, mysql or mariadb database's health (GET /api/addons/{id}/health):
  // connections against max_connections, the oldest open transaction and
  // each replica's lag, measured every minute for the alerts
  // db_connections, db_long_transaction and db_replication_lag, with the
  // thresholds of the rules in force and the database's alerts.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import RunbookLink from './RunbookLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'

  let { id, class: cls = '' } = $props()
  let h = $state(null)
  let error = $state('')
  const load = () => api.dbHealth(id).then((v) => { h = v; error = '' }).catch((e) => (error = e))
  $effect(() => {
    id
    load()
    const t = setInterval(() => !document.hidden && load(), 30000)
    return () => clearInterval(t)
  })

  const titles = { db_connections: 'Connections', db_long_transaction: 'Long transaction', db_replication_lag: 'Replication lag' }
  // A duration in seconds: "45 s", "12 min", "3.5 h".
  const dur = (s) => (s < 120 ? `${Math.round(s)} s` : s < 7200 ? `${Math.round(s / 60)} min` : `${(s / 3600).toFixed(1)} h`)
  const exact = (t) => new Date(t).toLocaleString()
  const th = (k) => h?.thresholds?.[k]
  const firing = (k) => h?.alerts?.some((a) => a.kind === k && a.state === 'firing')
  // A value's state: over the threshold (or its alert firing, unless per
  // replica), close to it, fine.
  function level(k, v, own = true) {
    const t = th(k)
    if ((own && firing(k)) || (t && v >= t.threshold)) return 'bad'
    if (t && v >= 0.8 * t.threshold) return 'warn'
    return 'ok'
  }
  const tone = { ok: 'text-ok', warn: 'text-warn', bad: 'text-bad' }
  const word = { ok: 'OK', warn: 'Close to the threshold', bad: 'Over the threshold' }
  const icon = { ok: 'check', warn: 'alert', bad: 'alert' }
  const connPct = $derived(h?.max_connections ? (100 * h.connections) / h.max_connections : 0)
  const longest = $derived(h?.longest?.seconds ?? 0)
  const connL = $derived(level('db_connections', connPct))
  const longL = $derived(h?.longest ? level('db_long_transaction', longest) : 'ok')
  const replicaLevel = (r) => (!r.streaming ? 'bad' : level('db_replication_lag', r.lag_seconds, false))
  const alertAt = (k, unit) => (th(k) ? `alert at ${unit === '%' ? `${th(k).threshold}%` : dur(th(k).threshold)}${th(k).for_seconds ? ` for ${dur(th(k).for_seconds)}` : ''}${th(k).rule !== k ? ` (rule ${th(k).rule})` : ''}` : 'no rule in force')
</script>

{#snippet status(l)}
  <span class="inline-flex items-center gap-1 text-[11.5px] font-medium {tone[l]}"><Icon name={icon[l]} class="size-3.5" />{word[l]}</span>
{/snippet}

<section class="card overflow-hidden {cls}" aria-labelledby="h-dbh-{id}">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
    <h2 id="h-dbh-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="monitor" class="size-4 text-muted" />Health</h2>
    <span class="text-[12px] text-faint">
      Measured every minute{#if h?.measured}, last <span title={exact(h.measured)}>{ago(h.measured)}</span>{/if}; alerts follow the
      {#if can.admin()}<a class="text-accent hover:underline" href={href.notifications()}>alert rules</a>{:else}alert rules{/if}.
    </span>
  </div>
  {#if error}
    <ErrorState error={error} retry={() => load()} what="the health" compact class="m-3" />
  {:else if !h}
    <div class="h-28 animate-pulse bg-surface-2/50"></div>
  {:else if !h.measured}
    <p class="px-5 py-4 text-[13px] text-muted">Not measured yet: the first measurement comes within a minute of the database running.{#if h.error}<span class="mt-1 block text-[12px] text-warn">Last try: {h.error}</span>{/if}</p>
  {:else}
    {#if h.error}
      <p class="flex items-start gap-2 border-b border-line bg-surface-2/50 px-5 py-2 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>The last try <span title={exact(h.checked)}>{ago(h.checked)}</span> failed: {h.error}. The values are from the measurement before.</span></p>
    {/if}
    {#if h.alerts?.length}
      <ul class="divide-y divide-line border-b border-line text-[12.5px]" aria-label="Alerts of this database">
        {#each h.alerts as a (a.kind + a.rule + (a.detail ?? '') + a.since)}
          <li class="flex flex-wrap items-start gap-x-2 gap-y-0.5 px-5 py-2">
            <span class="inline-flex items-center gap-1 font-medium {a.state === 'firing' ? 'text-bad' : 'text-warn'}"><Icon name={a.state === 'firing' ? 'bell' : 'clock'} class="size-3.5" />{a.state === 'firing' ? 'Firing' : 'Pending'}</span>
            <span class="font-medium">{titles[a.kind] ?? a.kind}</span>
            <span class="text-faint" title={exact(a.since)}>since {ago(a.since)}</span>
            {#if a.detail}<span class="basis-full text-muted">{a.detail}</span>{:else}<span class="basis-full text-faint">Waits for the rule's time before it is sent.</span>{/if}
            {#if a.runbook}<span class="basis-full"><RunbookLink href={a.runbook} /></span>{/if}
          </li>
        {/each}
      </ul>
    {/if}
    <div class="grid gap-px bg-line {h.replicas?.length ? 'md:grid-cols-3' : 'md:grid-cols-2'}">
      <div class="bg-surface px-5 py-3.5">
        <div class="flex items-center justify-between gap-2"><span class="label">Connections</span>{@render status(connL)}</div>
        <p class="mt-1 text-[16px] font-semibold tabular-nums">{h.connections}<span class="text-[12px] font-normal text-faint"> of {h.max_connections} · {connPct.toFixed(0)}%</span></p>
        <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Connections in use" aria-valuemin="0" aria-valuemax={h.max_connections} aria-valuenow={h.connections}>
          <div class="h-full rounded-full {connL === 'bad' ? 'bg-bad' : connL === 'warn' ? 'bg-warn' : 'bg-ok'}" style="width: {Math.min(100, connPct)}%"></div>
        </div>
        <p class="mt-1.5 text-[11.5px] text-faint">{alertAt('db_connections', '%')}</p>
      </div>
      <div class="min-w-0 bg-surface px-5 py-3.5">
        <div class="flex items-center justify-between gap-2"><span class="label">Oldest transaction</span>{@render status(longL)}</div>
        {#if h.longest}
          <p class="mt-1 text-[16px] font-semibold tabular-nums">{dur(longest)}<span class="text-[12px] font-normal text-faint"> · {h.longest.state || 'open'}</span></p>
          <p class="mt-0.5 truncate text-[12px] text-muted" title="session {h.longest.pid}{h.longest.user ? ` of ${h.longest.user}` : ''}{h.longest.database ? ` in ${h.longest.database}` : ''}">session <span class="mono">{h.longest.pid}</span>{#if h.longest.user}{' '}of <span class="mono">{h.longest.user}</span>{/if}{#if h.longest.database}{' '}in <span class="mono">{h.longest.database}</span>{/if}</p>
          {#if h.longest.query}<p class="mono mt-0.5 truncate text-[11.5px] text-faint" title={h.longest.query}>{h.longest.query}</p>{/if}
        {:else}
          <p class="mt-1 text-[13px] text-muted">None open: no client is inside a transaction or a statement.</p>
        {/if}
        <p class="mt-1.5 text-[11.5px] text-faint">{alertAt('db_long_transaction')}{#if h.longest && longL !== 'ok' && can.deploy(id)}{' '}· <a class="text-accent hover:underline" href={href.db(id, 'insights')}>end it in Insights</a>{/if}</p>
      </div>
      {#if h.replicas?.length}
        <div class="bg-surface px-5 py-3.5">
          <span class="label">Replication lag</span>
          <ul class="mt-1.5 space-y-1 text-[12.5px]">
            {#each h.replicas as r (r.member)}
              {@const l = r.error ? 'warn' : replicaLevel(r)}
              <li class="flex flex-wrap items-center justify-between gap-x-2">
                <span class="mono">{r.group}</span>
                {#if r.error}
                  <span class="inline-flex items-center gap-1 text-warn" title={r.error}><Icon name="alert" class="size-3.5" />not measured</span>
                {:else if !r.streaming}
                  <span class="inline-flex items-center gap-1 text-bad"><Icon name="alert" class="size-3.5" />not replicating</span>
                {:else}
                  <span class="inline-flex items-center gap-1 tabular-nums {tone[l]}"><Icon name={icon[l]} class="size-3.5" />{r.lag_seconds < 10 ? r.lag_seconds.toFixed(1) + ' s' : dur(r.lag_seconds)} behind</span>
                {/if}
              </li>
            {/each}
          </ul>
          <p class="mt-1.5 text-[11.5px] text-faint">{alertAt('db_replication_lag')}</p>
        </div>
      {/if}
    </div>
  {/if}
</section>
