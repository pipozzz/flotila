<script>
  import { plural } from '../lib/plural.js'
  // Central logs: search every app's and database's output (and, for
  // admins, the platform's) by project, environment, app, service, level,
  // text, time and trace ID; or follow new lines live. Lines that carry a
  // trace ID link to that trace. Filters live in the URL
  // (#/logs?project=…), so an app page links here pre-filtered.
  import Icon from '../components/Icon.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import MissingComponent from '../components/MissingComponent.svelte'
  import SavedLogSearches from '../components/SavedLogSearches.svelte'
  import LogExclusions from '../components/LogExclusions.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { query = {} } = $props()
  let f = $state({ scope: 'apps', project: '', environment: '', app: '', service: '', level: '', q: '', range: '1h', ...query })
  let entries = $state([])
  let more = $state(false)
  let loading = $state(false)
  let error = $state(null)
  let missing = $state(false) // central logs not running (503)
  let status = $state(null)
  let live = $state(false)
  let wrap = $state(false)
  let ctl

  api.logsStatus().then((s) => (status = s)).catch(() => (status = { available: false }))

  const params = (extra = {}) => {
    const p = new URLSearchParams()
    for (const [k, v] of Object.entries({ ...f, ...extra })) if (v && !(k === 'scope' && v === 'apps')) p.set(k, v)
    return p
  }
  async function search(ev) {
    ev?.preventDefault()
    stopLive()
    history.replaceState(null, '', href.logs(params({ range: f.range === '1h' ? '' : f.range })))
    loading = true; error = null; missing = false
    try {
      const r = await api.searchLogs(params({ limit: 200 }))
      entries = r.entries; more = r.more
    } catch (e) { error = e; missing = e.status === 503 && /not running|not installed/.test(e.message); entries = [] } finally { loading = false }
  }
  async function older() {
    const last = entries.at(-1)
    if (!last) return
    loading = true
    try {
      const r = await api.searchLogs(params({ limit: 200, before: last.time }))
      entries = [...entries, ...r.entries]; more = r.more
    } catch (e) { toast(e.message, 'bad') } finally { loading = false }
  }
  function startLive() {
    stopLive()
    ctl = new AbortController()
    const c = ctl
    live = true; error = null
    api.tailLogs(params({ range: '' }), c.signal)
      .then((res) => streamLines(res, (ls) => {
        const add = []
        for (const l of ls) { try { add.push(JSON.parse(l)) } catch {} }
        entries = [...add.reverse(), ...entries].slice(0, 2000)
      }))
      .catch((e) => { if (!c.signal.aborted) error = e })
      .finally(() => { if (ctl === c) live = false })
  }
  function stopLive() { ctl?.abort(); ctl = null; live = false }
  $effect(() => () => ctl?.abort())
  if (status !== false) search()

  const projects = $derived(fleet.projects.map((p) => p.name))
  const envs = $derived(fleet.projects.find((p) => p.name === f.project)?.environments ?? [])
  const apps = $derived(f.project && f.environment
    ? [...fleet.apps, ...fleet.dbs].filter((a) => a.project === f.project && a.environment === f.environment).map((a) => a.name)
    : [])
  const time = (t) => {
    const d = new Date(t)
    return d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
  }
  const tone = { error: 'text-bad', warn: 'text-warn', info: 'text-muted', debug: 'text-faint' }
  const where = (e) => e.app ? `${e.project}/${e.environment}/${e.app}` : e.job
  function only(field, value) { f[field] = value; search() }
  // A saved search: its filters replace the form's, then search.
  function openSaved(s) {
    f = { scope: s.scope || 'apps', project: s.project ?? '', environment: s.environment ?? '', app: s.app ?? '', service: s.service ?? '',
      level: s.level ?? '', q: s.q ?? '', trace: s.trace ?? '', range: s.range || '1h' }
    search()
  }
</script>

<div class="mx-auto max-w-7xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Logs</span>
  </nav>
  <div class="mt-3">
    <h1 class="text-[26px] font-semibold tracking-tight">Logs</h1>
    <p class="mt-1 text-[13.5px] text-muted">Output of every app and database, kept after their instances are gone. Newest first.</p>
  </div>

  {#if status && !status.available}
    <div class="card mt-6 px-5 py-6 text-[13px] text-muted">
      <p class="font-medium text-ink">Central logs are not running.</p>
      <p class="mt-1">{status.reason} Each app's page still shows the live output of its instances.</p>
    </div>
  {:else}
    <form class="card mt-6 grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-[repeat(4,minmax(0,1fr))_auto]" onsubmit={search}>
      {#if can.admin()}
        <label class="grid gap-1 text-[12px] text-muted">Logs of
          <select class="input" bind:value={f.scope}>
            <option value="apps">Apps and databases</option><option value="platform">Platform (flotila, edge, builds…)</option><option value="all">Everything</option>
          </select>
        </label>
      {/if}
      <label class="grid gap-1 text-[12px] text-muted">Project
        <select class="input" bind:value={f.project} onchange={() => { f.environment = ''; f.app = ''; f.service = '' }} disabled={f.scope === 'platform'}>
          <option value="">All</option>{#each projects as p (p)}<option value={p}>{p}</option>{/each}
        </select>
      </label>
      <label class="grid gap-1 text-[12px] text-muted">Environment
        <select class="input" bind:value={f.environment} onchange={() => { f.app = ''; f.service = '' }} disabled={!f.project}>
          <option value="">All</option>{#each envs as e (e)}<option value={e}>{e}</option>{/each}
        </select>
      </label>
      <label class="grid gap-1 text-[12px] text-muted">App or database
        <select class="input" bind:value={f.app} disabled={!f.environment}>
          <option value="">All</option>{#each apps as a (a)}<option value={a}>{a}</option>{/each}
        </select>
      </label>
      <label class="grid gap-1 text-[12px] text-muted">Service
        <input class="input mono" bind:value={f.service} placeholder="all" disabled={!f.app} />
      </label>
      <label class="grid gap-1 text-[12px] text-muted">Level
        <select class="input" bind:value={f.level}>
          <option value="">Any</option><option value="error">Errors</option><option value="warn">Warnings and errors</option><option value="info">Info and worse</option>
        </select>
      </label>
      <label class="grid gap-1 text-[12px] text-muted sm:col-span-2">Text
        <input class="input" bind:value={f.q} placeholder="contains, any case" maxlength="200" />
      </label>
      <label class="grid gap-1 text-[12px] text-muted">Time
        <select class="input" bind:value={f.range} disabled={live}>
          {#each [['15m', 'Last 15 min'], ['1h', 'Last hour'], ['6h', 'Last 6 hours'], ['24h', 'Last day'], ['7d', 'Last 7 days']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
        </select>
      </label>
      <div class="flex items-end gap-2">
        <button type="submit" class="btn-primary" disabled={loading}><Icon name="search" class="size-3.5" />Search</button>
        {#if live}
          <button type="button" class="btn-outline" onclick={stopLive}><Icon name="pause" class="size-3.5" />Stop</button>
        {:else}
          <button type="button" class="btn-outline" onclick={startLive} title="Follow new lines (a few seconds behind)"><Icon name="play" class="size-3.5" />Live</button>
        {/if}
      </div>
    </form>

    <SavedLogSearches filters={f} onopen={openSaved} />
    {#if f.project && f.scope !== 'platform'}<LogExclusions project={f.project} />{/if}

    {#if error}<ErrorState {error} retry={live ? startLive : search} what="the log lines" compact class="mt-3" />{#if missing}<MissingComponent what="central logs and the log collector" />{/if}{/if}

    <div class="card mt-4 overflow-hidden">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-4 py-2 text-[12px] text-faint">
        <span>{plural(entries.length, 'line')}{more ? ' (more below)' : ''}</span>
        {#if f.trace}
          <span class="inline-flex items-center gap-1.5 rounded-full border border-line px-2 py-0.5 text-muted">trace <a class="mono text-info hover:underline" href={href.traces({ trace: f.trace })}>{f.trace.slice(0, 16)}…</a>
            <button type="button" class="text-faint hover:text-ink" aria-label="Clear the trace filter" onclick={() => { f.trace = ''; search() }}>×</button></span>
        {/if}
        {#if live}<span class="inline-flex items-center gap-1.5 text-ok"><span class="size-1.5 animate-pulse rounded-full bg-ok"></span>live</span>{/if}
        <label class="ml-auto inline-flex items-center gap-1.5"><input type="checkbox" bind:checked={wrap} />Wrap</label>
      </div>
      <div class="mono max-h-[70vh] overflow-auto text-[12px] leading-[1.55]" aria-busy={loading}>
        {#each entries as e, i (i)}
          <div class="flex gap-3 border-b border-line/60 px-4 py-1 hover:bg-surface-2 {wrap ? '' : 'whitespace-nowrap'}">
            <span class="shrink-0 text-faint tabular-nums" title={e.time}>{time(e.time)}</span>
            <span class="w-11 shrink-0 uppercase {tone[e.level] ?? 'text-faint'}">{e.level || '·'}</span>
            <button type="button" class="shrink-0 text-left text-info hover:underline" title="Only this {e.app ? 'app' : 'job'}"
              onclick={() => e.app ? (f.project = e.project, f.environment = e.environment, only('app', e.app)) : null}>{where(e)}{e.service && e.service !== e.app ? `·${e.service}` : ''}</button>
            {#if e.trace_id}<a class="shrink-0 font-sans text-[11.5px] text-info hover:underline" href={href.traces({ trace: e.trace_id })} title="Trace {e.trace_id}">trace</a>{/if}
            <span class="min-w-0 {wrap ? 'break-all whitespace-pre-wrap' : ''} {e.stream === 'stderr' && !e.level ? 'text-warn' : ''}">{e.message}</span>
          </div>
        {:else}
          {#if loading}<Skeleton kind="lines" rows={8} label="Searching" class="px-4 py-4" />
          {:else if error}<p class="px-4 py-10 text-center font-sans text-[13px] text-faint">No lines to show: the search failed (above).</p>
          {:else}<p class="px-4 py-10 text-center font-sans text-[13px] text-faint">{live ? 'Waiting for new lines…' : 'No lines match these filters in this time range. Widen the range, clear a filter or follow new lines with Live.'}</p>{/if}
        {/each}
      </div>
      {#if more && !live}
        <div class="border-t border-line px-4 py-2 text-center"><button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={older} disabled={loading}>Older lines</button></div>
      {/if}
    </div>
  {/if}
</div>
