<script>
  // One panel of a project dashboard: loads its data from the server
  // (GET …/dashboards/{id}/panels/{panel}) on its own, with its own
  // loading, empty and error states, refreshed every minute while the
  // page is visible. Panels not saved yet (new or changed in the editor)
  // say so instead of loading.
  import TimeChart from './TimeChart.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { fmtValue } from '../lib/metrics.js'
  import { checkStatus, fmtUptime, fmtMs, lastDays, dayTone } from '../lib/uptime.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { panelTitle, kindOf, pooled } from '../lib/dashboards.js'

  // problem: why the saved panel cannot load (what it names is gone);
  // unsaved: new or changed in the editor; bodyH: the body's height (px).
  let { project, dashboard, panel, range, problem = '', unsaved = false, refresh = 0, bodyH = 160 } = $props()

  let data = $state(null)
  let error = $state('')
  let status = $state(0)
  let loading = $state(false)
  let at = $state(null)

  // Only what changes the data reloads it: not the panel's place or size
  // (a new object on every step of a drag).
  const pid = $derived(panel.id)
  async function load(signal, id = pid, rng = range) {
    loading = true
    const pr = project, dash = dashboard // read now: the effect reloads when they change
    try {
      data = await pooled(() => api.dashboardPanel(pr, dash, id, rng, signal), signal)
      error = ''; status = 0; at = new Date()
    } catch (e) {
      if (e.name === 'AbortError') return
      error = e.message; status = e.status ?? 0
    } finally { loading = false }
  }
  $effect(() => {
    const id = pid, rng = range
    void refresh
    if (problem || unsaved) { data = null; error = ''; return }
    const ctl = new AbortController()
    data = null; error = ''
    load(ctl.signal, id, rng)
    const t = setInterval(() => !document.hidden && load(ctl.signal, id, rng), 60000)
    return () => { clearInterval(t); ctl.abort() }
  })

  const title = $derived(panelTitle(panel, data))
  const last = (s) => s?.points?.at(-1)?.[1]
  const hasPoints = (c) => c?.series?.some((s) => s.points.length)
  const link = $derived(
    panel.kind === 'check' ? href.check(`${project}--${panel.check}`)
    : panel.app && panel.environment ? href.app(`${project}--${panel.environment}--${panel.app}`, ['app_metric', 'custom_metric', 'slo'].includes(panel.kind) ? 'metrics' : '')
    : panel.database ? href.db(`${project}--${panel.environment}--${panel.database}`)
    : panel.kind === 'node_metric' ? href.cluster()
    : panel.kind === 'log_count' ? href.logs({ project, ...(panel.environment ? { environment: panel.environment } : {}), ...(panel.app ? { app: panel.app } : {}), ...(panel.log?.level ? { level: panel.log.level } : {}), ...(panel.log?.q ? { q: panel.log.q } : {}) })
    : '')
  const sloTone = (o) => (o.budget_left <= 0 || o.fast_burn ? 'bad' : o.slow_burn || o.budget_left < 0.25 ? 'warn' : 'ok')
  const sloWord = { bad: 'Burning', warn: 'At risk', ok: 'Healthy' }
  const pct = (v, r) => (v == null || !r ? null : Math.round((100 * v) / r))
  const usageRows = $derived(data?.usage ? [...data.usage.rows].sort((a, b) => (pct(b.cpu, b.cpu_reserved) ?? -1) - (pct(a.cpu, a.cpu_reserved) ?? -1)) : [])
  const legendH = $derived(data?.chart?.series?.length > 1 ? 22 : 0)
  const inner = $derived(bodyH - 20) // inside the body's padding
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="flex h-[30px] min-w-0 shrink-0 items-end gap-2 px-4">
    <Icon name={kindOf(panel.kind).icon} class="size-3.5 shrink-0 text-faint" />
    <h3 class="min-w-0 flex-1 truncate text-[13px] font-semibold" title={title}>{title}</h3>
    {#if data?.chart?.series?.length === 1 && last(data.chart.series[0]) !== undefined && panel.kind !== 'log_count'}
      <span class="mono shrink-0 text-[12px] tabular-nums text-muted">{fmtValue(last(data.chart.series[0]), data.chart.unit)}</span>
    {/if}
    {#if loading && data}<span class="size-1.5 shrink-0 animate-pulse rounded-full bg-accent" title="Refreshing" aria-label="Refreshing"></span>{/if}
    {#if link && !unsaved}<a href={link} class="shrink-0 text-faint hover:text-ink" title="Open" aria-label="Open {title}"><Icon name="external" class="size-3.5" /></a>{/if}
  </div>

  <div class="min-h-0 overflow-hidden px-4 pb-3 pt-2" style="height:{bodyH}px">
    {#if unsaved}
      <div class="flex h-full flex-col items-center justify-center gap-1 text-center text-[12.5px] text-faint">
        <Icon name="clock" class="size-4" /><span>Save the dashboard to load this panel.</span>
      </div>
    {:else if problem}
      <div class="flex h-full flex-col items-center justify-center gap-1 px-2 text-center text-[12.5px]" role="status">
        <span class="inline-flex items-center gap-1.5 font-medium text-warn"><Icon name="alert" class="size-3.5" />Cannot load</span>
        <span class="text-muted">{problem}. Edit the panel or remove it.</span>
      </div>
    {:else if error}
      <div class="flex h-full flex-col items-center justify-center gap-1 px-2 text-center text-[12.5px]" role="alert">
        {#if status === 403}
          <span class="inline-flex items-center gap-1.5 font-medium text-muted"><Icon name="lock" class="size-3.5" />Not for your role</span>
          <span class="text-faint">{error}</span>
        {:else}
          <span class="inline-flex items-center gap-1.5 font-medium text-bad"><Icon name="alert" class="size-3.5" />Could not load</span>
          <span class="text-muted">{error}</span>
          <button type="button" class="btn-ghost mt-1 h-7 text-[12px]" onclick={() => load(undefined, pid, range)}><Icon name="rotate" class="size-3" />Retry</button>
        {/if}
      </div>
    {:else if !data}
      <div class="h-full animate-pulse rounded-lg bg-surface-2" aria-busy="true" aria-label="Loading {title}"></div>
    {:else if data.chart}
      {@const c = data.chart}
      {#if panel.kind === 'log_count'}
        <p class="mb-1 flex items-baseline gap-2"><span class="text-[22px] font-semibold tabular-nums">{(data.total ?? 0).toLocaleString('en')}</span><span class="text-[12px] text-muted">lines in {data.range}</span></p>
      {/if}
      {#if c.series.length > 1}
        <ul class="mb-1 flex h-[18px] flex-wrap gap-x-3 overflow-hidden text-[11.5px] text-muted">
          {#each c.series as s, i (s.name)}
            <li class="inline-flex items-center gap-1.5" title="{s.name}: {last(s) === undefined ? 'no data' : fmtValue(last(s), c.unit)}"><span class="h-0.5 w-3 rounded-full" style="background:var(--s{(i % 8) + 1})"></span>{s.name || '(none)'}</li>
          {/each}
        </ul>
      {/if}
      {#if c.error}
        <p class="flex h-full items-center justify-center text-center text-[12px] text-bad">{c.error}</p>
      {:else if !hasPoints(c) || (panel.kind === 'log_count' && !data.total)}
        <p class="flex h-full items-center justify-center text-center text-[12px] text-faint">{panel.kind === 'log_count' ? 'No matching lines in this range.' : 'No data in this range.'}</p>
      {:else}
        <TimeChart chart={c} start={data.start} end={data.end} step={data.step} height={Math.max(60, inner - legendH - (panel.kind === 'log_count' ? 34 : 0))} />
      {/if}
    {:else if data.check}
      {@const ck = data.check}
      {@const st = checkStatus[ck.status] ?? checkStatus.pending}
      <div class="flex h-full min-h-0 flex-col gap-2 overflow-hidden">
        <p class="flex items-center gap-2 text-[13px]">
          <span class="size-2 rounded-full {st.dot}" aria-hidden="true"></span><span class="font-semibold {st.text}">{st.label}</span>
          {#if ck.since}<span class="text-faint" title={new Date(ck.since).toLocaleString()}>since {ago(ck.since)}</span>{/if}
        </p>
        <dl class="grid grid-cols-4 gap-2 text-[12px]">
          {#each [['24h', ck.uptime?.['24h']], ['7d', ck.uptime?.['7d']], ['30d', ck.uptime?.['30d']]] as [k, v] (k)}
            <div><dt class="text-faint">{k}</dt><dd class="font-semibold tabular-nums">{fmtUptime(v)}</dd></div>
          {/each}
          <div><dt class="text-faint">Response</dt><dd class="font-semibold tabular-nums">{fmtMs(ck.avg_ms)}</dd></div>
        </dl>
        {#if ck.days?.length && inner > 90}
          {@const ds = lastDays(ck.days, 30)}
          <div class="mt-auto flex h-6 gap-[2px]" role="img" aria-label="Daily uptime over 30 days">
            {#each ds as d (d.date)}<span class="flex-1 rounded-[2px] {dayTone(d.uptime)}" title="{d.date}: {d.uptime === null ? 'no data' : fmtUptime(d.uptime)}"></span>{/each}
          </div>
        {/if}
        {#if ck.status === 'down' && ck.last?.error}<p class="truncate text-[11.5px] text-bad" title={ck.last.error}>{ck.last.error}</p>{/if}
      </div>
    {:else if data.slo}
      {@const v = data.slo}
      {#if v.error}
        <p class="flex h-full items-center justify-center text-center text-[12px] text-bad">{v.error}</p>
      {:else if !v.objectives.length}
        <p class="flex h-full items-center justify-center text-center text-[12px] text-faint">No requests measured yet.</p>
      {:else}
        <ul class="grid h-full gap-3 overflow-hidden" style="grid-template-columns:repeat({v.objectives.length},minmax(0,1fr))">
          {#each v.objectives as o (o.kind)}
            {@const tone = sloTone(o)}
            <li class="min-w-0">
              <p class="truncate text-[11.5px] text-faint" title={o.objective}>{o.objective}</p>
              <p class="text-[22px] font-semibold tabular-nums {tone === 'bad' ? 'text-bad' : tone === 'warn' ? 'text-warn' : 'text-ink'}">{Math.round(Math.max(0, o.budget_left) * 100)}%</p>
              <p class="text-[11.5px] text-muted">budget left · {v.window}</p>
              <p class="mt-1 inline-flex items-center gap-1 text-[11.5px] font-medium {tone === 'bad' ? 'text-bad' : tone === 'warn' ? 'text-warn' : 'text-ok'}">
                <Icon name={tone === 'ok' ? 'check' : 'alert'} class="size-3" />{sloWord[tone]}{#if o.burn?.['1h'] !== undefined}<span class="font-normal text-faint">· burn {o.burn['1h'].toFixed(1)}×</span>{/if}
              </p>
            </li>
          {/each}
        </ul>
      {/if}
    {:else if data.usage}
      {#if !usageRows.length}
        <p class="flex h-full items-center justify-center text-center text-[12px] text-faint">Nothing runs here yet.</p>
      {:else}
        <div class="h-full overflow-auto">
          <table class="w-full text-[12px]">
            <thead class="sticky top-0 bg-surface text-left text-faint"><tr><th class="py-1 pr-2 font-medium">Name</th><th class="pr-2 font-medium">Instances</th><th class="pr-2 font-medium">CPU</th><th class="font-medium">Memory</th></tr></thead>
            <tbody class="tabular-nums">
              {#each usageRows as r (r.id + '/' + (r.service ?? ''))}
                {@const cp = pct(r.cpu, r.cpu_reserved)}
                {@const mp = pct(r.memory_mb, r.memory_reserved_mb)}
                <tr class="border-t border-line">
                  <td class="max-w-0 truncate py-1 pr-2" title="{r.environment}/{r.name}{r.service ? ' · ' + r.service : ''}"><span class="mono">{r.environment}/{r.name}</span><span class="text-faint">{r.kind === 'app' ? ` · ${r.service}` : ` · ${r.db_kind}`}</span></td>
                  <td class="pr-2 {r.running < r.desired ? 'text-warn' : ''}">{r.running}/{r.desired}{#if r.running < r.desired}<span class="sr-only"> (fewer than desired)</span>{/if}</td>
                  <td class="pr-2">{cp == null ? '—' : cp + '%'}</td>
                  <td>{mp == null ? '—' : mp + '%'}</td>
                </tr>
              {/each}
            </tbody>
          </table>
          {#if data.usage.metrics_error}<p class="mt-1 text-[11px] text-faint">CPU and memory need the metrics (Components → Autoscaler and metrics).</p>{/if}
        </div>
      {/if}
    {/if}
  </div>
  {#if at && !unsaved && !problem && !error}<span class="sr-only">Updated {ago(at)}</span>{/if}
</div>
