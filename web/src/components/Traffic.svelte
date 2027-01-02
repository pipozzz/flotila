<script>
  // Traffic of an app through the edge (GET /api/apps/{id}/traffic): from
  // the edge's access log in central logs. Tiles, requests over time by
  // status class, then the top paths, status codes, referrers, user agents
  // and (admins) client IPs.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import TimeChart from './TimeChart.svelte'
  import MarkersToggle from './MarkersToggle.svelte'
  import { chartMarkers } from '../lib/markers.svelte.js'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { bytes } from '../lib/format.js'

  let { id, services = [] } = $props()
  const ranges = ['1h', '6h', '24h', '7d']
  let range = $state('24h')
  let service = $state('')
  let v = $state(null)
  let error = $state(null)
  let loading = $state(false)
  async function load() {
    loading = true
    try { v = await api.traffic(id, range, service); error = null } catch (e) { error = e } finally { loading = false }
  }
  $effect(() => { range; service; load() })

  const withDomains = $derived(services.filter((s) => s.domains?.length))
  const n = (x) => (x >= 1e6 ? `${(x / 1e6).toFixed(1)}M` : x >= 1e4 ? `${Math.round(x / 1e3)}k` : x >= 1e3 ? `${(x / 1e3).toFixed(1)}k` : String(x ?? 0))
  const pct = (a, b) => (b ? `${(Math.round((a / b) * 1000) / 10).toLocaleString('en')} %` : '–')
  const msTxt = (x) => (x >= 1000 ? `${(x / 1000).toFixed(2)} s` : `${Math.round(x)} ms`)
  const classes = ['2xx', '3xx', '4xx', '5xx']
  const chart = $derived.by(() => {
    if (!v?.series?.length) return null
    const series = classes.map((c) => ({ name: c, points: v.series.map((p) => [Date.parse(p.time) / 1000, p[c]]) }))
      .filter((s) => s.points.some((p) => p[1] > 0))
    return { title: 'Requests by status class', unit: 'count', series }
  })
  const start = $derived(v?.series?.length ? Date.parse(v.series[0].time) / 1000 : 0)
  const end = $derived(v?.series?.length ? Date.parse(v.series[v.series.length - 1].time) / 1000 : 1)
  const marks = chartMarkers(() => (v?.series?.length ? { kind: 'apps', id, start, end } : null))
  const tiles = $derived(v?.available ? [
    { label: 'Requests', value: n(v.totals.requests), sub: `${n(v.totals.bots)} from bots (${pct(v.totals.bots, v.totals.requests)})` },
    { label: 'Server errors', value: pct(v.totals.status_5xx, v.totals.requests), sub: `${n(v.totals.status_5xx)} 5xx · ${n(v.totals.status_4xx)} 4xx`, bad: v.totals.status_5xx > 0 },
    { label: 'Latency p95', value: v.totals.requests ? msTxt(v.totals.p95_ms) : '–', sub: v.totals.requests ? `p50 ${msTxt(v.totals.p50_ms)} · p99 ${msTxt(v.totals.p99_ms)}` : '' },
    { label: 'Sent', value: bytes(v.totals.bytes), sub: v.totals.requests ? `${bytes(v.totals.bytes / v.totals.requests)} per request` : '' },
  ] : [])
  const tables = $derived(v?.available ? [
    { key: 'paths', title: 'Top paths', col: 'Path', rows: v.paths, errors: true, mono: true, note: 'Query strings dropped; numbers and ids shown as :id.' },
    { key: 'status', title: 'Status codes', col: 'Status', rows: v.status, mono: true },
    { key: 'referrers', title: 'Referrers', col: 'Site', rows: v.referrers, note: 'Other sites only.' },
    { key: 'agents', title: 'User agents', col: 'User agent', rows: v.agents, bot: true },
    ...(v.clients ? [{ key: 'clients', title: 'Client IPs', col: 'IP', rows: v.clients, mono: true, note: 'Admins of the project only.' }] : []),
    { key: 'methods', title: 'Methods', col: 'Method', rows: v.methods, mono: true },
  ] : [])
</script>

<div class="flex flex-wrap items-center gap-2">
  <div class="inline-flex rounded-lg border border-line p-0.5" role="group" aria-label="Range">
    {#each ranges as r (r)}
      <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {range === r ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={range === r} onclick={() => (range = r)}>{r}</button>
    {/each}
  </div>
  {#if withDomains.length > 1}
    <select class="input h-8 w-auto text-[12.5px]" bind:value={service} aria-label="Service">
      <option value="">All services</option>
      {#each withDomains as s (s.name)}<option value={s.name}>{s.name}</option>{/each}
    </select>
  {/if}
  {#if v?.domains?.length}<span class="mono truncate text-[12px] text-faint">{v.domains.join(' · ')}</span>{/if}
  <span class="ml-auto"><MarkersToggle error={marks.error} /></span>
  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Refresh</button>
</div>

{#if error}<ErrorState {error} retry={load} what="the traffic" compact={!!v} class="mt-4" />{/if}
{#if !v}
  {#if !error}<Skeleton kind="cards" rows={4} h="h-24" cols="sm:grid-cols-4" class="mt-4" />{/if}
{:else if !v.available}
  <div class="card mt-4 px-5 py-8 text-center text-[13px]">
    <p class="text-muted">{v.reason}</p>
    {#if v.reason?.includes('access log')}<a class="mt-2 inline-block text-accent hover:underline" href={href.edge()}>Edge settings</a>
    {:else if v.reason?.includes('central logs')}<a class="mt-2 inline-block text-accent hover:underline" href={href.components()}>Components</a>{/if}
  </div>
{:else}
  {#if v.errors?.length}<p class="mt-3 text-[12.5px] text-warn">Some parts failed: {v.errors.join('; ')}</p>{/if}
  <div class="mt-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
    {#each tiles as t (t.label)}
      <div class="card px-4 py-3">
        <p class="text-[12px] text-muted">{t.label}</p>
        <p class="mt-1 text-[22px] font-semibold tabular-nums {t.bad ? 'text-bad' : ''}">{t.value}</p>
        <p class="text-[12px] text-faint tabular-nums">{t.sub}</p>
      </div>
    {/each}
  </div>
  <section class="card mt-4 px-4 py-3">
    <h3 class="text-[13px] font-semibold">Requests by status class <span class="font-normal text-faint">per {v.step_seconds >= 3600 ? `${v.step_seconds / 3600} h` : `${v.step_seconds / 60} min`}</span></h3>
    {#if chart?.series.length}
      <ul class="mb-1.5 mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-muted">
        {#each chart.series as s, i (s.name)}<li class="inline-flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" style="background:var(--s{(i % 8) + 1})"></span>{s.name}</li>{/each}
      </ul>
      <TimeChart {chart} {start} {end} step={v.step_seconds} height={170} markers={marks.list} />
    {:else}
      <p class="py-12 text-center text-[12px] text-faint">No requests in this range.</p>
    {/if}
  </section>
  <div class="mt-4 grid gap-4 lg:grid-cols-2">
    {#each tables as tb (tb.key)}
      <section class="card overflow-hidden" aria-labelledby="h-tr-{tb.key}">
        <div class="flex items-baseline gap-2 border-b border-line px-4 py-2.5">
          <h3 id="h-tr-{tb.key}" class="text-[13px] font-semibold">{tb.title}</h3>
          {#if tb.note}<span class="text-[11.5px] text-faint">{tb.note}</span>{/if}
        </div>
        {#if tb.rows.length}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <thead><tr class="text-left text-[11.5px] text-faint"><th class="px-4 py-1.5 font-medium">{tb.col}</th>{#if tb.errors}<th class="px-2 py-1.5 text-right font-medium">5xx</th>{/if}<th class="px-4 py-1.5 text-right font-medium">Requests</th></tr></thead>
              <tbody>
                {#each tb.rows as r (r.key)}
                  {@const share = v.totals.requests ? r.count / v.totals.requests : 0}
                  <tr class="border-t border-line/60">
                    <td class="max-w-0 px-4 py-1.5">
                      <div class="flex items-center gap-2">
                        <span class="truncate {tb.mono ? 'mono' : ''}" title={r.key}>{r.key || '(none)'}</span>
                        {#if tb.bot && r.bot}<span class="chip shrink-0 text-[10.5px]">bot</span>{/if}
                      </div>
                      <div class="mt-1 h-1 rounded-full bg-surface-2"><div class="h-1 rounded-full bg-accent/60" style="width:{Math.max(1, share * 100)}%"></div></div>
                    </td>
                    {#if tb.errors}<td class="px-2 py-1.5 text-right tabular-nums {r.errors ? 'text-bad' : 'text-faint'}">{r.errors ? n(r.errors) : '–'}</td>{/if}
                    <td class="px-4 py-1.5 text-right tabular-nums" title={pct(r.count, v.totals.requests)}>{n(r.count)}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else}
          <p class="px-4 py-6 text-center text-[12px] text-faint">Nothing in this range.</p>
        {/if}
      </section>
    {/each}
  </div>
{/if}
