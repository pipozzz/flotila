<script>
  // Traces: the apps' OpenTelemetry spans (tracing component). The list
  // finds traces with a matching span by project, environment, app,
  // service, span name, errors, duration and time; ?trace=<id> shows one
  // trace as a waterfall, linked both ways with the log lines that carry
  // its trace ID. Filters live in the URL, like the Logs page. Admins can
  // switch to the control plane's own traces (API requests, loop runs).
  import { untrack } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import MissingComponent from '../components/MissingComponent.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import ShareButton from '../components/ShareButton.svelte'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { query = {} } = $props()
  // The page is keyed by its query (App.svelte): read it once.
  const { trace: traceId = '', start: traceStart = '', ...filters } = untrack(() => query)
  let f = $state({ project: '', environment: '', app: '', service: '', name: '', errors: '', min_ms: '', control_plane: '', range: '1h', ...filters })
  let traces = $state([])
  let more = $state(false)
  let loading = $state(!traceId)
  let error = $state(null)
  let missing = $state(false)
  let status = $state(null)
  let detail = $state(null)
  let open = $state({})

  // The search waits for the status: it says whether control_plane may be sent.
  const ready = api.tracesStatus().then((s) => (status = s)).catch(() => (status = { available: false }))

  const params = (extra = {}) => {
    const p = new URLSearchParams()
    // control_plane only for admins (status says so): a shared link stays usable.
    for (const [k, v] of Object.entries({ ...f, ...extra })) if (v && (k !== 'control_plane' || status?.control_plane)) p.set(k, v)
    return p
  }
  async function search(ev) {
    ev?.preventDefault()
    history.replaceState(null, '', href.traces(params({ range: f.range === '1h' ? '' : f.range })))
    loading = true; error = null; missing = false
    try {
      const r = await api.searchTraces(params({ limit: 50 }))
      traces = r.traces; more = r.more
    } catch (e) { error = e; missing = e.status === 503 && /not running|not installed/.test(e.message); traces = [] } finally { loading = false }
  }
  async function older() {
    const last = traces.at(-1)
    if (!last) return
    loading = true
    try {
      const r = await api.searchTraces(params({ limit: 50, before: last.start }))
      traces = [...traces, ...r.traces]; more = r.more
    } catch (e) { toast(e.message, 'bad') } finally { loading = false }
  }
  async function load() {
    loading = true; error = null; missing = false
    try { detail = await api.trace(traceId, traceStart) } catch (e) { error = e; missing = e.status === 503 && /not running|not installed/.test(e.message) } finally { loading = false }
  }
  if (traceId) load()
  else ready.then(() => search())

  const projects = $derived(fleet.projects.map((p) => p.name))
  const envs = $derived(fleet.projects.find((p) => p.name === f.project)?.environments ?? [])
  const apps = $derived(f.project && f.environment
    ? fleet.apps.filter((a) => a.project === f.project && a.environment === f.environment).map((a) => a.name)
    : [])
  const time = (t) => {
    const d = new Date(t)
    return d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
  }
  const ms = (v) => v >= 1000 ? `${(v / 1000).toFixed(v >= 10000 ? 1 : 2)} s` : v >= 10 ? `${Math.round(v)} ms` : `${v.toFixed(v >= 1 ? 1 : 2)} ms`
  const filtered = (t) => ({ ...Object.fromEntries(Object.entries(f).filter(([, v]) => v)), trace: t.trace_id, start: t.start })
  const back = () => href.traces(Object.fromEntries(Object.entries(f).filter(([k, v]) => v && !(k === 'range' && v === '1h'))))

  // The spans in tree order (children under their parent, by start), with
  // their depth; spans whose parent the caller cannot see start a tree.
  const rows = $derived.by(() => {
    if (!detail) return []
    const ids = new Set(detail.spans.map((s) => s.span_id))
    const kids = {}
    for (const s of detail.spans) {
      const p = s.parent_id && ids.has(s.parent_id) ? s.parent_id : ''
      ;(kids[p] ??= []).push(s)
    }
    const out = []
    const walk = (p, depth) => {
      for (const s of (kids[p] ?? []).toSorted((a, b) => a.offset_ms - b.offset_ms)) {
        out.push({ s, depth })
        if (depth < 40) walk(s.span_id, depth + 1)
      }
    }
    walk('', 0)
    return out
  })
  const total = $derived(Math.max(detail?.duration_ms ?? 0, 0.001))
  const services = $derived([...new Set((detail?.spans ?? []).map((s) => s.service).filter(Boolean))])
  // A share link of the trace: the spans of one project (the root span's,
  // else the one with most spans); the server leaves the others out.
  const shareProject = $derived.by(() => {
    const spans = detail?.spans ?? []
    const root = spans.find((s) => !s.parent_id && s.project)
    if (f.project || root) return f.project || root.project
    const n = {}
    for (const s of spans) if (s.project) n[s.project] = (n[s.project] ?? 0) + 1
    return Object.entries(n).sort((a, b) => b[1] - a[1])[0]?.[0] ?? ''
  })
  const shareHint = $derived(!shareProject ? 'No spans of a project to share' : !can.deploy(shareProject) ? `Sharing needs the deployer role in ${shareProject}` : '')
  // The control plane's own tracing (admins only).
  const cpt = $derived(status?.control_plane)
  const cpOn = $derived(f.control_plane === 'true')
  const pct = (r) => `${+(r * 100).toFixed(1)} %`
</script>

<div class="mx-auto max-w-7xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    {#if traceId}
      <a href={back()} class="hover:text-ink">Traces</a><Icon name="chevron" class="size-3 text-faint" /><span class="mono text-ink">{traceId.slice(0, 16)}…</span>
    {:else}
      <span class="text-ink">Traces</span>
    {/if}
  </nav>
  <div class="mt-3">
    <div>
      <h1 class="inline text-[26px] font-semibold tracking-tight">{traceId ? 'Trace' : 'Traces'}</h1>
      <HelpLink class="ml-1" key="page.traces" />
    </div>
    <p class="mt-1 text-[13.5px] text-muted">
      {#if traceId}<span class="mono">{traceId}</span>{:else if cpOn}Flotila's own API requests and background loop runs, sampled. Newest first.{:else}Requests through your apps, from the OpenTelemetry spans they send. Newest first.{/if}
    </p>
    {#if cpt && !traceId}
      <p class="mt-1 text-[12.5px] text-faint">
        {#if cpt.enabled}Control plane tracing is on: {pct(cpt.sample_rate)} of requests and loop runs, plus every error and every one over a second · {cpt.exported} sent{cpt.dropped ? `, ${cpt.dropped} dropped` : ''} by this replica.
        {:else}Control plane tracing is off: it starts with the trace collector (or FLOTILA_OTEL_ENDPOINT).{/if}
      </p>
    {/if}
  </div>

  {#if status && !status.available}
    <div class="card mt-6 px-5 py-6 text-[13px] text-muted">
      <p class="font-medium text-ink">Tracing is not running.</p>
      <p class="mt-1">{status.reason} With it, every service gets <span class="mono">OTEL_EXPORTER_OTLP_ENDPOINT</span> and its spans show up here.</p>
      <MissingComponent what="tracing and the trace collector" />
    </div>
  {:else}
    {#if status && !status.collector}
      <p class="mt-4 rounded-lg border border-warn/40 bg-warn/10 px-4 py-2.5 text-[12.5px] text-warn">The trace collector is not running: apps do not get the OpenTelemetry env and send no new spans.</p>
    {/if}

    {#if traceId}
      {#if error}<ErrorState {error} retry={load} what="the trace" class="mt-4" />{#if missing}<MissingComponent what="tracing and the trace collector" />{/if}{:else if loading && !detail}<Skeleton rows={6} h="h-6" class="mt-5" />{/if}
      {#if detail}
        <div class="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2 text-[13px] text-muted">
          <span><span class="text-ink tabular-nums">{ms(detail.duration_ms)}</span> total</span>
          <span><span class="text-ink tabular-nums">{detail.spans.length}</span> span{detail.spans.length === 1 ? '' : 's'}{detail.truncated ? ' (first 5000)' : ''}</span>
          <span>{services.join(', ')}</span>
          <span>{time(detail.start)}</span>
          <span class="ml-auto flex flex-wrap gap-2">
            <ShareButton class="btn-outline h-8 px-3 text-[12.5px]" what="this trace{shareProject ? ` (spans of ${shareProject})` : ''}" body={() => ({ kind: 'trace', project: shareProject, trace_id: traceId, start: traceStart || detail.start })} disabled={!!shareHint} hint={shareHint} />
            <a class="btn-outline h-8 px-3 text-[12.5px]" href={href.logs({ trace: traceId, range: '7d' })}><Icon name="logs" class="size-3.5" />Log lines of this trace</a>
          </span>
        </div>
        <div class="card mt-4 overflow-hidden">
          <div class="grid grid-cols-[minmax(220px,2fr)_3fr_80px] border-b border-line px-4 py-2 text-[12px] text-faint">
            <span>Span</span>
            <span class="flex justify-between"><span>0</span><span>{ms(total / 2)}</span><span>{ms(total)}</span></span>
            <span class="text-right">Duration</span>
          </div>
          {#each rows as { s, depth } (s.span_id)}
            <button type="button" class="grid w-full grid-cols-[minmax(220px,2fr)_3fr_80px] items-center gap-0 border-b border-line/60 px-4 py-1.5 text-left text-[12.5px] hover:bg-surface-2"
              aria-expanded={!!open[s.span_id]} onclick={() => (open[s.span_id] = !open[s.span_id])}>
              <span class="flex min-w-0 items-center gap-1.5" style="padding-left: {depth * 14}px">
                {#if s.error}<Icon name="alert" class="size-3 shrink-0 text-bad" />{/if}
                <span class="truncate text-ink" title={s.name}>{s.name}</span>
                <span class="shrink-0 truncate text-[11.5px] text-faint">{s.service}</span>
              </span>
              <span class="relative h-3.5">
                <span class="absolute top-0 h-full min-w-[2px] rounded-[3px] {s.error ? 'bg-bad' : 'bg-info'}"
                  style="left: {Math.min(s.offset_ms / total, 1) * 100}%; width: {Math.max(Math.min(s.duration_ms / total, 1 - s.offset_ms / total), 0) * 100}%"
                  title="{s.name}: {ms(s.duration_ms)} at +{ms(s.offset_ms)}"></span>
              </span>
              <span class="text-right tabular-nums text-muted">{ms(s.duration_ms)}</span>
            </button>
            {#if open[s.span_id]}
              <div class="border-b border-line/60 bg-surface-2/60 px-4 py-3 text-[12px]" style="padding-left: {16 + depth * 14}px">
                <dl class="mono grid grid-cols-[max-content_1fr] gap-x-4 gap-y-0.5">
                  <dt class="text-faint">span</dt><dd>{s.span_id}{s.kind ? ` · ${s.kind}` : ''}{s.parent_id ? ` · parent ${s.parent_id}` : ''}</dd>
                  <dt class="text-faint">start</dt><dd>{s.start} (+{ms(s.offset_ms)})</dd>
                  {#if s.error}<dt class="text-bad">error</dt><dd class="text-bad">{s.status_message || 'status error'}</dd>{/if}
                  {#each Object.entries(s.attributes ?? {}).toSorted() as [k, v] (k)}<dt class="text-faint">{k}</dt><dd class="break-all">{v}</dd>{/each}
                  {#each Object.entries(s.resource ?? {}).toSorted() as [k, v] (k)}<dt class="text-faint">resource {k}</dt><dd class="break-all">{v}</dd>{/each}
                </dl>
                {#if s.app && s.project}
                  <a class="mt-2 inline-block font-sans text-info hover:underline" href={href.logs({ project: s.project, app: s.app, range: '1h' })}>Logs of {s.app}</a>
                {/if}
              </div>
            {/if}
          {:else}
            <p class="px-4 py-10 text-center text-[13px] text-faint">{loading ? 'Loading…' : 'No spans.'}</p>
          {/each}
        </div>
      {:else if loading}
        <p class="mt-6 text-[13px] text-faint">Loading…</p>
      {/if}
    {:else}
      <form class="card mt-6 grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-[repeat(4,minmax(0,1fr))_auto]" onsubmit={search}>
        <label class="grid gap-1 text-[12px] text-muted">Project
          <select class="input" bind:value={f.project} onchange={() => { f.environment = ''; f.app = ''; f.service = '' }} disabled={cpOn}>
            <option value="">All</option>{#each projects as p (p)}<option value={p}>{p}</option>{/each}
          </select>
        </label>
        <label class="grid gap-1 text-[12px] text-muted">Environment
          <select class="input" bind:value={f.environment} onchange={() => { f.app = ''; f.service = '' }} disabled={!f.project}>
            <option value="">All</option>{#each envs as e (e)}<option value={e}>{e}</option>{/each}
          </select>
        </label>
        <label class="grid gap-1 text-[12px] text-muted">App
          <select class="input" bind:value={f.app} disabled={!f.environment}>
            <option value="">All</option>{#each apps as a (a)}<option value={a}>{a}</option>{/each}
          </select>
        </label>
        <label class="grid gap-1 text-[12px] text-muted">Service
          <input class="input mono" bind:value={f.service} placeholder="all" disabled={!f.app} />
        </label>
        <label class="grid gap-1 text-[12px] text-muted sm:col-span-2">Span name
          <input class="input" bind:value={f.name} placeholder="words, any case: GET /api" maxlength="200" />
        </label>
        <label class="grid gap-1 text-[12px] text-muted">Slower than (ms)
          <input class="input" type="number" min="0" bind:value={f.min_ms} placeholder="any" />
        </label>
        <label class="grid gap-1 text-[12px] text-muted">Time
          <select class="input" bind:value={f.range}>
            {#each [['15m', 'Last 15 min'], ['1h', 'Last hour'], ['6h', 'Last 6 hours'], ['24h', 'Last day'], ['7d', 'Last 7 days']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
          </select>
        </label>
        <div class="flex items-end gap-3">
          <label class="inline-flex h-9 items-center gap-1.5 text-[12.5px] text-muted"><input type="checkbox" checked={f.errors === 'true'} onchange={(e) => (f.errors = e.currentTarget.checked ? 'true' : '')} />Errors</label>
          {#if cpt}<label class="inline-flex h-9 items-center gap-1.5 text-[12.5px] text-muted" title="Flotila's own API requests and loop runs instead of the apps'"><input type="checkbox" checked={cpOn}
            onchange={(e) => { f.control_plane = e.currentTarget.checked ? 'true' : ''; if (cpOn) { f.project = ''; f.environment = ''; f.app = ''; f.service = '' } }} />Control plane</label>{/if}
          <button type="submit" class="btn-primary" disabled={loading}><Icon name="search" class="size-3.5" />Search</button>
        </div>
      </form>

      {#if error}<ErrorState {error} retry={search} what="the traces" compact class="mt-3" />{#if missing}<MissingComponent what="tracing and the trace collector" />{/if}{/if}

      <div class="card mt-4 overflow-x-auto">
        <table class="w-full text-[13px]">
          <thead class="border-b border-line text-left text-[12px] text-faint">
            <tr><th class="px-4 py-2 font-normal">Started</th><th class="px-2 py-2 font-normal">Root span</th><th class="px-2 py-2 font-normal">App</th>
              <th class="px-2 py-2 text-right font-normal">Duration</th><th class="px-2 py-2 text-right font-normal">Spans</th><th class="px-4 py-2 text-right font-normal">Errors</th></tr>
          </thead>
          <tbody aria-busy={loading}>
            {#each traces as t (t.trace_id)}
              <tr class="border-b border-line/60 hover:bg-surface-2">
                <td class="whitespace-nowrap px-4 py-2 text-muted tabular-nums">{time(t.start)}</td>
                <td class="max-w-[28rem] px-2 py-2"><a class="block truncate text-ink hover:underline" href={href.traces(filtered(t))} title={t.root}>{t.root || '(unnamed)'}</a>
                  <span class="mono text-[11px] text-faint">{t.trace_id.slice(0, 16)}</span></td>
                <td class="px-2 py-2 text-muted">{t.app ? `${t.project}/${t.environment}/${t.app}` : t.root_service || '·'}{t.services > 1 ? ` +${t.services - 1}` : ''}</td>
                <td class="px-2 py-2 text-right tabular-nums">{ms(t.duration_ms)}</td>
                <td class="px-2 py-2 text-right tabular-nums text-muted">{t.spans}</td>
                <td class="px-4 py-2 text-right tabular-nums {t.errors ? 'text-bad' : 'text-faint'}">{t.errors || '·'}</td>
              </tr>
            {:else}
              <tr><td colspan="6" class="px-4 {loading ? 'py-3' : 'py-10'} text-center text-[13px] text-faint">{#if loading}<Skeleton kind="lines" rows={6} label="Searching" />{:else if error}No traces to show: the search failed (above).{:else}No traces match these filters in this time range. Widen the range or clear a filter; apps send spans only while the trace collector runs.{/if}</td></tr>
            {/each}
          </tbody>
        </table>
        {#if more}
          <div class="border-t border-line px-4 py-2 text-center"><button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={older} disabled={loading}>Older traces</button></div>
        {/if}
      </div>
    {/if}
  {/if}
</div>
