<script>
  import { plural } from '../lib/plural.js'
  // Custom app metrics: what the app's services expose on their metrics
  // endpoint, scraped by the cluster's Prometheus. Saved charts per app, a
  // builder (metric, function, window, service, labels, by) with a
  // preview, and the scrape targets' state. Queries are built by the
  // server with the app's label: the UI never sends PromQL.
  import ErrorState from './ErrorState.svelte'
  import TimeChart from './TimeChart.svelte'
  import Field from './form/Field.svelte'
  import Icon from './Icon.svelte'
  import MissingComponent from './MissingComponent.svelte'
  import MarkersToggle from './MarkersToggle.svelte'
  import { chartMarkers } from '../lib/markers.svelte.js'
  import { api } from '../lib/api.js'
  import { ranges, fmtValue } from '../lib/metrics.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, services = [] } = $props()
  const scraped = $derived(services.filter((s) => s.metrics))

  const funcs = [
    { key: 'rate', label: 'rate (per second, counters)' },
    { key: 'avg', label: 'avg (gauges)' },
    { key: 'sum', label: 'sum (gauges, added up)' },
    { key: 'max', label: 'max' },
    { key: 'min', label: 'min' },
    { key: 'histogram_quantile', label: 'quantile (histograms)' },
  ]
  const units = [
    { key: '', label: 'Number' }, { key: 'per_second', label: 'Per second' }, { key: 'seconds', label: 'Seconds' },
    { key: 'bytes', label: 'Bytes' }, { key: 'bytes_per_second', label: 'Bytes per second' }, { key: 'percent', label: 'Percent' }, { key: 'count', label: 'Count' },
  ]

  let range = $state('1h')
  let data = $state(null) // saved charts with data
  let names = $state(null) // { names, targets, services }
  let error = $state(null)
  let missing = $state(false)
  let ed = $state(null) // the chart being built
  let labels = $state([]) // labels of ed.metric: [{name, values}]
  let preview = $state(null)
  let previewErr = $state('')
  let busy = $state(false)

  async function load() {
    try { data = await api.appMetricCharts(id, range); error = null; missing = false } catch (e) { error = e; missing = e.status === 503 }
  }
  async function loadNames() {
    try { names = await api.appMetricNames(id) } catch { /* the charts say why */ }
  }
  $effect(() => {
    void range
    if (!scraped.length) return
    load()
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => clearInterval(t)
  })
  $effect(() => {
    if (!scraped.length) return
    loadNames()
    const t = setInterval(() => !document.hidden && loadNames(), 60000)
    return () => clearInterval(t)
  })

  const guessFunc = (m) => (m.endsWith('_bucket') ? 'histogram_quantile' : m.endsWith('_total') || m.endsWith('_count') || m.endsWith('_sum') ? 'rate' : 'avg')
  function edit(c) {
    const q = c?.query ?? {}
    ed = { id: c?.id ?? '', title: c?.title ?? '', unit: c?.unit ?? '', metric: q.metric ?? names?.names?.[0] ?? '', func: q.func ?? '',
      quantile: q.quantile ?? 0.95, window: q.window_seconds ? String(q.window_seconds / 60) : '', service: q.service ?? '', by: q.by ?? '',
      labels: Object.entries(q.labels ?? {}).map(([k, v]) => ({ k, v })) }
    if (!ed.func && ed.metric) ed.func = guessFunc(ed.metric)
    preview = null; previewErr = ''
  }
  $effect(() => {
    const m = ed?.metric
    labels = []
    if (!m) return
    let alive = true
    api.appMetricLabels(id, m).then((r) => { if (alive) labels = r.labels }).catch(() => {})
    return () => { alive = false }
  })
  function query(e) {
    return { metric: e.metric, func: e.func, ...(e.func === 'histogram_quantile' ? { quantile: +e.quantile } : {}),
      ...(+e.window ? { window_seconds: Math.round(+e.window * 60) } : {}), ...(e.service ? { service: e.service } : {}), ...(e.by ? { by: e.by } : {}),
      ...(e.labels.some((l) => l.k) ? { labels: Object.fromEntries(e.labels.filter((l) => l.k).map((l) => [l.k, l.v])) } : {}) }
  }
  async function runPreview() {
    try { preview = await api.appMetricQuery(id, query(ed), range, ed.unit); previewErr = '' } catch (e) { previewErr = e.message; preview = null }
  }
  async function putCharts(list, msg) {
    busy = true
    try {
      await api.putAppMetricCharts(id, list.map(({ id, title, unit, query }) => ({ id, title, unit, query })))
      toast(msg); ed = null; await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  function save() {
    const c = { id: ed.id, title: ed.title.trim(), unit: ed.unit, query: query(ed) }
    const list = data?.saved ?? []
    const next = ed.id ? list.map((x) => (x.id === ed.id ? c : x)) : [...list, c]
    putCharts(next, ed.id ? 'Chart saved' : 'Chart added')
  }
  const remove = (c) => putCharts((data?.saved ?? []).filter((x) => x.id !== c.id), `Chart ${c.title} removed`)
  const last = (s) => s.points.at(-1)?.[1]
  // Deploy markers over the saved charts' window (the preview shares it).
  const marks = chartMarkers(() => {
    const h = data ?? preview
    return h ? { kind: 'apps', id, start: h.start, end: h.end } : null
  })
  const valuesOf = (k) => labels.find((l) => l.name === k)?.values ?? []
</script>

{#snippet chartCard(c, saved, h)}
  <section class="card p-4" aria-label={c.title}>
    <div class="mb-2 flex items-start justify-between gap-2">
      <h3 class="min-w-0 truncate text-[13px] font-semibold" title={c.title}>{c.title}</h3>
      <div class="flex shrink-0 items-center gap-1.5">
        {#if c.series.length === 1 && last(c.series[0]) !== undefined}<span class="mono text-[12px] tabular-nums text-muted">{fmtValue(last(c.series[0]), c.unit)}</span>{/if}
        {#if saved && can.deploy(id)}
          <button type="button" class="btn-ghost px-1.5" onclick={() => edit(saved)} aria-label="Edit chart {c.title}"><Icon name="settings" class="size-3.5" /></button>
          <button type="button" class="btn-ghost px-1.5" onclick={() => remove(saved)} disabled={busy} aria-label="Remove chart {c.title}"><Icon name="x" class="size-3.5" /></button>
        {/if}
      </div>
    </div>
    {#if c.series.length > 1}
      <ul class="mb-1.5 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-muted">
        {#each c.series as s, i (s.name)}
          <li class="inline-flex items-center gap-1.5"><span class="h-0.5 w-3 rounded-full" style="background:var(--s{(i % 8) + 1})"></span>{s.name || '(none)'}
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
{/snippet}

<div class="mb-3 flex flex-wrap items-center justify-between gap-2">
  <p class="text-[12.5px] text-muted">
    What the app's services expose on their metrics endpoint.
    {#if names?.targets?.length}
      <span class="ml-1">{names.targets.filter((x) => x.up).length} of {names.targets.length} instances scraped.</span>
    {/if}
  </p>
  <div class="flex flex-wrap items-center gap-2">
    {#if scraped.length && can.deploy(id) && !ed}<button type="button" class="btn-outline" onclick={() => edit(null)}><Icon name="plus" class="size-3.5" />Add chart</button>{/if}
    {#if scraped.length}
      <MarkersToggle error={marks.error} />
      <div class="inline-flex rounded-lg border border-line bg-surface-2 p-0.5" role="group" aria-label="Time range of custom metrics">
        {#each ranges as r (r)}
          <button type="button" aria-pressed={range === r} onclick={() => (range = r)}
            class="rounded-md px-2.5 py-1 text-[12px] font-medium tabular-nums {range === r ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}">{r}</button>
        {/each}
      </div>
    {/if}
  </div>
</div>

{#if !scraped.length}
  <div class="card px-4 py-6 text-center text-[13px] text-faint">
    No service exposes metrics. Turn on <span class="font-medium text-ink">Prometheus metrics</span> for a service in its settings (the <span class="mono">metrics</span> field), and its series show up here.
  </div>
{:else if error && !data}
  {#if missing}<div class="card px-4 py-8 text-center text-[13px] text-faint">{error.message}<div><MissingComponent what="the autoscaler and metrics" /></div></div>
  {:else}<ErrorState {error} retry={load} what="the custom metrics" />{/if}
{:else}
  {#if names?.targets?.some((x) => !x.up)}
    <p class="mb-3 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-[12.5px]" role="status">
      Not scraped: {names.targets.filter((x) => !x.up).map((x) => `${x.service} ${x.instance}`).join(', ')}. Check the port and path.
    </p>
  {/if}
  {#if ed}
    <section class="card mb-3 p-4" aria-labelledby="h-mb">
      <h3 id="h-mb" class="mb-3 text-[13px] font-semibold">{ed.id ? 'Edit chart' : 'New chart'}</h3>
      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Metric" id="mb-metric">
          {#if names?.names?.length}
            <select id="mb-metric" class="input mono" bind:value={ed.metric} onchange={() => { ed.func = guessFunc(ed.metric); ed.by = ''; ed.labels = [] }}>
              {#each names.names.concat(names.names.includes(ed.metric) || !ed.metric ? [] : [ed.metric]) as n (n)}<option value={n}>{n}</option>{/each}
            </select>
          {:else}
            <input id="mb-metric" class="input mono" bind:value={ed.metric} placeholder="http_requests_total" autocomplete="off" />
          {/if}
        </Field>
        <Field label="Function" id="mb-func">
          <select id="mb-func" class="input" bind:value={ed.func}>{#each funcs as f (f.key)}<option value={f.key}>{f.label}</option>{/each}</select>
        </Field>
        {#if ed.func === 'histogram_quantile'}
          <Field label="Quantile" id="mb-q">
            <select id="mb-q" class="input" bind:value={ed.quantile}>{#each [0.5, 0.9, 0.95, 0.99] as q (q)}<option value={q}>p{q * 100}</option>{/each}</select>
          </Field>
        {/if}
        <Field label="Window (minutes)" id="mb-win" optional hint="Empty = the chart's step.">
          <input id="mb-win" class="input mono" type="number" min="1" max="1440" bind:value={ed.window} placeholder="auto" />
        </Field>
        <Field label="Service" id="mb-svc">
          <select id="mb-svc" class="input" bind:value={ed.service}><option value="">All</option>{#each scraped as s (s.name)}<option value={s.name}>{s.name}</option>{/each}</select>
        </Field>
        <Field label="A line per" id="mb-by" optional>
          <select id="mb-by" class="input mono" bind:value={ed.by}>
            <option value="">(one line)</option><option value="flotila_service">service</option>
            {#each labels.filter((l) => l.name !== 'le') as l (l.name)}<option value={l.name}>{l.name}</option>{/each}
          </select>
        </Field>
        <Field label="Title" id="mb-title" optional hint="Empty = what it shows.">
          <input id="mb-title" class="input" bind:value={ed.title} maxlength="80" autocomplete="off" />
        </Field>
        <Field label="Unit" id="mb-unit">
          <select id="mb-unit" class="input" bind:value={ed.unit}>{#each units as u (u.key)}<option value={u.key}>{u.label}</option>{/each}</select>
        </Field>
      </div>
      <div class="mt-3">
        <p class="mb-1.5 text-[12.5px] font-medium">Only series with</p>
        {#each ed.labels as l, i (i)}
          <div class="mb-1.5 flex items-center gap-2">
            <select class="input mono w-44" bind:value={l.k} aria-label="Label name">
              <option value="">label…</option>
              {#each labels.filter((x) => x.name !== 'le').map((x) => x.name).concat(l.k && !labels.some((x) => x.name === l.k) ? [l.k] : []) as n (n)}<option value={n}>{n}</option>{/each}
            </select>
            <span class="text-faint">=</span>
            <input class="input mono w-48" bind:value={l.v} list="mb-vals-{i}" aria-label="Label value" autocomplete="off" />
            <datalist id="mb-vals-{i}">{#each valuesOf(l.k) as v (v)}<option value={v}></option>{/each}</datalist>
            <button type="button" class="btn-ghost px-1.5" onclick={() => ed.labels.splice(i, 1)} aria-label="Remove label"><Icon name="x" class="size-3.5" /></button>
          </div>
        {/each}
        {#if ed.labels.length < 10}<button type="button" class="btn-ghost text-[12.5px]" onclick={() => ed.labels.push({ k: '', v: '' })}><Icon name="plus" class="size-3.5" />Label</button>{/if}
      </div>
      <div class="mt-4 flex flex-wrap items-center gap-2">
        <button type="button" class="btn-outline" onclick={runPreview} disabled={!ed.metric}>Preview</button>
        <button type="button" class="btn-primary" onclick={save} disabled={busy || !ed.metric}>{ed.id ? 'Save chart' : 'Add chart'}</button>
        <button type="button" class="btn-ghost" onclick={() => (ed = null)}>Cancel</button>
        {#if previewErr}<span class="text-[12px] text-bad" role="alert">{previewErr}</span>{/if}
      </div>
      {#if preview}<div class="mt-3 max-w-xl">{@render chartCard(preview.charts[0], null, preview)}</div>{/if}
    </section>
  {/if}
  {#if !data}
    <div class="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">{#each [1, 2] as i (i)}<div class="card h-52 animate-pulse"></div>{/each}</div>
  {:else if !data.charts.length}
    <div class="card px-4 py-6 text-center text-[13px] text-faint">
      No charts yet.{#if names?.names?.length}{' '}The app exposes {plural(names.names.length, 'metric')}{#if can.deploy(id)}: add a chart to follow one{/if}.{:else}{' '}No series in the last day: is the endpoint answering?{/if}
    </div>
  {:else}
    <div class="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">
      {#each data.charts as c (c.key)}{@render chartCard(c, data.saved.find((x) => x.id === c.key), data)}{/each}
    </div>
  {/if}
{/if}
