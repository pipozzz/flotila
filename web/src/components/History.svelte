<script>
  // Metrics history from the cluster's Prometheus (the app autoscaling
  // job): a range picker and a chart per metric, refreshed every minute.
  import ErrorState from './ErrorState.svelte'
  import TimeChart from './TimeChart.svelte'
  import MissingComponent from './MissingComponent.svelte'
  import MarkersToggle from './MarkersToggle.svelte'
  import { chartMarkers } from '../lib/markers.svelte.js'
  import { api } from '../lib/api.js'
  import { ranges, fmtValue } from '../lib/metrics.js'

  let { kind, id = '' } = $props() // kind: apps | addons | cluster | storage
  let range = $state(stored() ?? '1h')
  let h = $state(null)
  let error = $state('')
  let missing = $state(false) // the autoscaler's Prometheus is away (503)

  function stored() {
    try { const r = localStorage.getItem('flotila.metricsRange'); return ranges.includes(r) ? r : null } catch { return null }
  }
  function pick(r) {
    range = r
    try { localStorage.setItem('flotila.metricsRange', r) } catch {}
  }

  let tick = $state(0) // Retry
  $effect(() => {
    const r = range
    void tick
    let alive = true
    async function load() {
      try {
        const res = await api.metricsHistory(kind, id, r)
        if (alive) { h = res; error = ''; missing = false }
      } catch (e) { if (alive) { error = e; missing = e.status === 503 && /not running|not installed|autoscaler|prometheus/i.test(e.message) } }
    }
    load()
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => { alive = false; clearInterval(t) }
  })
  const whole = $derived(kind === 'cluster' || kind === 'storage')
  const last = (s) => s.points.at(-1)?.[1]
  // Deploy markers: apps and databases (not the cluster or its storage).
  const marks = chartMarkers(() => (!whole && h ? { kind, id, start: h.start, end: h.end } : null))
</script>

<div class="mb-3 flex flex-wrap items-center justify-between gap-2">
  <p class="text-[12.5px] text-muted">{kind === 'cluster' ? 'Per node, and the edge in total.' : kind === 'storage' ? 'The database servers, the bucket and the volumes in total.' : kind === 'apps' ? 'Per service; requests, errors, latency and traffic from the edge for services with domains.' : 'The database instance.'}</p>
  <div class="flex items-center gap-2">
    {#if !whole}<MarkersToggle error={marks.error} count={h ? marks.list.length : null} />{/if}
    <div class="inline-flex rounded-lg border border-line bg-surface-2 p-0.5" role="group" aria-label="Time range">
      {#each ranges as r (r)}
        <button type="button" aria-pressed={range === r} onclick={() => pick(r)}
          class="rounded-md px-2.5 py-1 text-[12px] font-medium tabular-nums {range === r ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}">{r}</button>
      {/each}
    </div>
  </div>
</div>

{#if error && !h && missing}
  <div class="card px-4 py-8 text-center text-[13px] text-faint">{error.message}<div><MissingComponent what="the autoscaler and metrics" /></div></div>
{:else if error && !h}
  <ErrorState {error} retry={() => tick++} what="the metrics history" />
{:else if !h}
  <div class="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">
    {#each [1, 2, 3, 4] as i (i)}<div class="card h-52 animate-pulse"></div>{/each}
  </div>
{:else}
  <div class="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">
    {#each h.charts as c (c.key)}
      <section class="card p-4" aria-label={c.title}>
        <div class="mb-2 flex items-start justify-between gap-2">
          <h3 class="text-[13px] font-semibold">{c.title}</h3>
          {#if c.series.length === 1 && last(c.series[0]) !== undefined}
            <span class="mono text-[12px] tabular-nums text-muted">{fmtValue(last(c.series[0]), c.unit)}</span>
          {/if}
        </div>
        {#if c.series.length > 1}
          <ul class="mb-1.5 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-muted">
            {#each c.series as s, i (s.name)}
              <li class="inline-flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" style="background:var(--s{(i % 8) + 1})"></span>{s.name}
                {#if last(s) !== undefined}<span class="mono tabular-nums text-faint">{fmtValue(last(s), c.unit)}</span>{/if}</li>
            {/each}
          </ul>
        {/if}
        {#if c.error}
          <p class="py-10 text-center text-[12px] text-bad">{c.error}</p>
        {:else if !c.series.some((s) => s.points.length)}
          <p class="py-12 text-center text-[12px] text-faint">No data in this range.</p>
        {:else}
          <TimeChart chart={c} start={h.start} end={h.end} step={h.step} markers={marks.list} />
        {/if}
      </section>
    {/each}
  </div>
{/if}
