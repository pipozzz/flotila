<script>
  import { plural } from '../lib/plural.js'
  // Central logs: search every app's and database's output (and, for
  // admins, the platform's) by project, environment, app, service, level,
  // text, time and trace ID; or follow new lines live. Lines that carry a
  // trace ID link to that trace. Filters live in the URL
  // (#/logs?project=…), so an app page links here pre-filtered. Lines are
  // parsed in the browser (lib/logline.js) and drawn by LogLine (#746):
  // ?at=<time> opens the lines around one line (its context), highlighted;
  // ?before=<time> pins the end of the time range, so a copied link shows
  // the same lines later.
  import { tick } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import MissingComponent from '../components/MissingComponent.svelte'
  import SavedLogSearches from '../components/SavedLogSearches.svelte'
  import LogExclusions from '../components/LogExclusions.svelte'
  import LogLine from '../components/LogLine.svelte'
  import LogViewOptions from '../components/LogViewOptions.svelte'
  import ShareButton from '../components/ShareButton.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { parseLine, normLevel, fmtTime, loadView } from '../lib/logline.js'

  let { query = {} } = $props()
  const blank = { scope: 'apps', project: '', environment: '', app: '', service: '', level: '', q: '', trace: '', range: '1h', before: '', at: '', ctx: '' }
  let f = $state({ ...blank, ...query })
  let entries = $state.raw([]) // newest first, each with .line (parsed)
  let more = $state(false)
  let newer = $state(false) // context: lines after the newest shown may exist
  let loading = $state(false)
  let error = $state(null)
  let missing = $state(false) // central logs not running (503)
  let status = $state(null)
  let live = $state(false)
  const view = loadView()
  let wrap = $state(view.wrap)
  let timeMode = $state(view.time)
  let now = $state(Date.now())
  let ctl

  api.logsStatus().then((s) => (status = s)).catch(() => (status = { available: false }))

  // The filters the API takes (at, ctx are the page's own; before pins the range).
  const params = (extra = {}) => {
    const p = new URLSearchParams()
    for (const [k, v] of Object.entries({ ...f, at: '', ctx: '', ...extra })) if (v && !(k === 'scope' && v === 'apps')) p.set(k, v)
    return p
  }
  // The page's address for the current view: the filters, or in context
  // the line's source, its time and the lines on each side.
  const pageParams = (extra = {}) => {
    if (!f.at) return params({ range: f.range === '1h' ? '' : f.range, ...extra })
    const p = params({ level: '', q: '', trace: '', range: '', before: '' })
    p.set('at', f.at)
    if (f.ctx) p.set('ctx', f.ctx)
    return p
  }
  const keep = () => history.replaceState(null, '', href.logs(pageParams()))
  // Server levels come from the collector; a line it did not classify
  // keeps the level the browser parsed.
  let seq = 0
  const withLine = (es) => es.map((e) => { const line = parseLine(e.message); const lv = normLevel(e.level ?? ''); if (lv) line.level = lv; return { ...e, line, key: ++seq } })

  async function search(ev) {
    ev?.preventDefault()
    stopLive()
    if (ev) { f.before = ''; f.at = '' } // a new search ends at now
    if (f.at) return around()
    keep()
    loading = true; error = null; missing = false; newer = false
    try {
      const r = await api.searchLogs(params({ limit: 200 }))
      entries = withLine(r.entries); more = r.more; now = Date.now()
    } catch (e) { error = e; missing = e.status === 503 && /not running|not installed/.test(e.message); entries = [] } finally { loading = false }
  }
  // The lines around f.at: ctx lines before it and from it on (24h either side).
  const ctxN = () => Math.min(Math.max(+f.ctx || 20, 1), 200)
  async function around() {
    keep()
    loading = true; error = null; missing = false
    const base = { level: '', q: '', trace: '', before: '', range: '24h' }
    try {
      const [older, from] = await Promise.all([
        api.searchLogs(params({ ...base, before: f.at, limit: ctxN() })),
        api.searchLogs(params({ ...base, after: f.at, limit: ctxN() + 1 })),
      ])
      entries = withLine([...from.entries, ...older.entries]); more = older.more; newer = from.more; now = Date.now()
      await tick()
      document.getElementById('log-at')?.scrollIntoView?.({ block: 'center' })
    } catch (e) { error = e; missing = e.status === 503 && /not running|not installed/.test(e.message); entries = [] } finally { loading = false }
  }
  const same = (a, b) => a.time === b.time && a.message === b.message && a.alloc === b.alloc
  async function older() {
    const last = entries.at(-1)
    if (!last) return
    loading = true
    try {
      const r = await api.searchLogs(params({ limit: 200, before: last.time, ...(f.at ? { level: '', q: '', trace: '', range: '24h' } : {}) }))
      entries = [...entries, ...withLine(r.entries)]; more = r.more
    } catch (e) { toast(e.message, 'bad') } finally { loading = false }
  }
  async function newerLines() {
    const first = entries[0]
    if (!first) return
    loading = true
    try {
      const r = await api.searchLogs(params({ limit: 200, after: first.time, level: '', q: '', trace: '', before: '', range: '24h' }))
      const add = withLine(r.entries).filter((e) => !entries.some((x) => same(x, e)))
      entries = [...add, ...entries]; newer = r.more
    } catch (e) { toast(e.message, 'bad') } finally { loading = false }
  }
  // Context of a line: the same app (and service) or job, no other filter.
  function context(e) {
    stopLive()
    f = { ...blank, scope: f.scope, project: e.project ?? '', environment: e.environment ?? '', app: e.app ?? '', service: e.app ? e.service ?? '' : '', at: e.time, ctx: f.ctx }
    around()
  }
  function endContext() { f.at = ''; search() }
  // Links: one line (its context) or the shown time range, pinned.
  async function copyLink(p) {
    const url = location.origin + location.pathname + href.logs(p)
    try { await navigator.clipboard.writeText(url); toast('Link copied') } catch { toast(url) }
  }
  const lineLink = (e) => {
    const p = new URLSearchParams()
    if (f.scope !== 'apps') p.set('scope', f.scope)
    for (const [k, v] of [['project', e.project], ['environment', e.environment], ['app', e.app], ['service', e.app ? e.service : '']]) if (v) p.set(k, v)
    p.set('at', e.time)
    return p
  }
  const viewLink = () => f.at ? pageParams() : pageParams({ before: f.before || new Date(now).toISOString() })

  function startLive() {
    stopLive()
    ctl = new AbortController()
    const c = ctl
    live = true; error = null; f.at = ''; f.before = ''; newer = false
    keep()
    api.tailLogs(params({ range: '' }), c.signal)
      .then((res) => streamLines(res, (ls) => {
        const add = []
        for (const l of ls) { try { add.push(JSON.parse(l)) } catch {} }
        entries = [...withLine(add.reverse()), ...entries].slice(0, 2000)
        now = Date.now()
      }))
      .catch((e) => { if (!c.signal.aborted) error = e })
      .finally(() => { if (ctl === c) live = false })
  }
  function stopLive() { ctl?.abort(); ctl = null; live = false }
  $effect(() => () => ctl?.abort())
  // Relative times move on while the page is open.
  $effect(() => {
    if (timeMode !== 'relative') return
    const t = setInterval(() => (now = Date.now()), 15000)
    return () => clearInterval(t)
  })
  // #/logs?saved=<id> (a pinned search): open that saved search.
  const savedID = f.saved
  delete f.saved
  if (savedID) api.logSearches().then((list) => { const s = list?.find((x) => x.id === savedID); if (s) openSaved(s); else toast('That saved search no longer exists', 'bad') }).catch(() => {})
  else if (status !== false) search()

  const projects = $derived(fleet.projects.map((p) => p.name))
  const envs = $derived(fleet.projects.find((p) => p.name === f.project)?.environments ?? [])
  const apps = $derived(f.project && f.environment
    ? [...fleet.apps, ...fleet.dbs].filter((a) => a.project === f.project && a.environment === f.environment).map((a) => a.name)
    : [])
  const where = (e) => e.app ? `${e.project}/${e.environment}/${e.app}` : e.job
  // A share link of the search: the apps' lines of one project, the
  // filters the server runs again (up to 1000 lines, newest first).
  const shareHint = $derived(f.scope !== 'apps' ? 'Only the logs of apps and databases can be shared'
    : !f.project ? 'Pick a project to share its lines' : !can.deploy(f.project) ? `Sharing needs the deployer role in ${f.project}` : '')
  const shareBody = () => {
    const q = {}
    for (const k of ['environment', 'app', 'service', 'level', 'q', 'trace', 'range', 'before']) if (f[k]) q[k] = f[k]
    q.limit = String(Math.min(1000, Math.max(200, entries.length)))
    return { kind: 'logs', project: f.project, query: q }
  }
  function only(field, value) { f[field] = value; f.at = ''; f.before = ''; search() }
  // A saved search: its filters replace the form's, then search.
  function openSaved(s) {
    f = { ...blank, scope: s.scope || 'apps', project: s.project ?? '', environment: s.environment ?? '', app: s.app ?? '', service: s.service ?? '',
      level: s.level ?? '', q: s.q ?? '', trace: s.trace ?? '', range: s.range || '1h' }
    search()
  }
</script>

<div class="mx-auto max-w-7xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Logs</span>
  </nav>
  <div class="mt-3">
    <div>
      <h1 class="inline text-[26px] font-semibold tracking-tight">Logs</h1>
      <HelpLink class="ml-1" key="page.logs" />
    </div>
    <p class="mt-1 text-[13.5px] text-muted">Output of every app and database, kept after their instances are gone. Newest first.</p>
  </div>

  {#if status && !status.available}
    <div class="card mt-6 px-5 py-6 text-[13px] text-muted">
      <p class="font-medium text-ink">Central logs are not running.</p>
      <p class="mt-1">Each app's page still shows the live output of its instances.</p>
      <MissingComponent what="central logs and the log collector" />
    </div>
  {:else}
    <form class="card mt-6 grid grid-cols-2 gap-3 p-4 lg:grid-cols-[repeat(4,minmax(0,1fr))_auto]" onsubmit={search}>
      {#if can.admin()}
        <label class="grid gap-1 text-[12px] text-muted max-sm:col-span-2">Logs of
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
      <label class="grid gap-1 text-[12px] text-muted">Time
        <select class="input" bind:value={f.range} disabled={live}>
          {#each [['15m', 'Last 15 min'], ['1h', 'Last hour'], ['6h', 'Last 6 hours'], ['24h', 'Last day'], ['7d', 'Last 7 days']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
        </select>
      </label>
      <label class="grid gap-1 text-[12px] text-muted col-span-2">Text
        <input class="input" bind:value={f.q} placeholder="contains, any case" maxlength="200" />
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
        {#if f.at}
          <span class="inline-flex items-center gap-1.5 rounded-full border border-info/40 px-2 py-0.5 text-muted">around <span class="mono text-ink" title={f.at}>{fmtTime(f.at, 'absolute', now)}</span>
            <label class="sr-only" for="ls-ctx">Lines on each side</label>
            <select id="ls-ctx" class="rounded border border-line bg-surface px-1 text-[11.5px]" value={String(ctxN())} onchange={(ev) => { f.ctx = ev.currentTarget.value === '20' ? '' : ev.currentTarget.value; around() }}>
              {#each [5, 10, 20, 50, 100] as n (n)}<option value={String(n)}>{n} each side</option>{/each}
            </select>
            <button type="button" class="text-faint hover:text-ink" aria-label="Back to the search" onclick={endContext}>×</button></span>
        {/if}
        {#if f.trace && !f.at}
          <span class="inline-flex items-center gap-1.5 rounded-full border border-line px-2 py-0.5 text-muted">trace <a class="mono text-info hover:underline" href={href.traces({ trace: f.trace })}>{f.trace.slice(0, 16)}…</a>
            <button type="button" class="text-faint hover:text-ink" aria-label="Clear the trace filter" onclick={() => { f.trace = ''; search() }}>×</button></span>
        {/if}
        {#if f.before && !f.at}
          <span class="inline-flex items-center gap-1.5 rounded-full border border-line px-2 py-0.5 text-muted">until <span class="mono" title={f.before}>{fmtTime(f.before, 'absolute', now)}</span>
            <button type="button" class="text-faint hover:text-ink" aria-label="Search up to now" onclick={() => { f.before = ''; search() }}>×</button></span>
        {/if}
        {#if live}<span class="inline-flex items-center gap-1.5 text-ok"><span class="size-1.5 animate-pulse rounded-full bg-ok"></span>live</span>{/if}
        <span class="ml-auto inline-flex flex-wrap items-center gap-2">
          <LogViewOptions bind:wrap bind:time={timeMode} showLevel={false} idp="ls" />
          {#if !live && entries.length && !f.at}<ShareButton class="btn-ghost h-7 px-2 text-[12px]" what="these log lines" body={shareBody} disabled={!!shareHint} hint={shareHint} />{/if}
          {#if !live && entries.length}<button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => copyLink(viewLink())} title="A link to these lines: the same filters and time range"><Icon name="link" class="size-3.5" />Copy link</button>{/if}
        </span>
      </div>
      {#if f.at && newer && !live}
        <div class="border-b border-line px-4 py-1.5 text-center"><button type="button" class="btn-ghost h-7 text-[12px]" onclick={newerLines} disabled={loading}>Newer lines</button></div>
      {/if}
      <div class="mono max-h-[70vh] overflow-auto text-[12px] leading-[1.55]" aria-busy={loading}>
        {#each entries as e, i (e.key)}
          {@const hit = !!f.at && e.time === f.at}
          <LogLine line={e.line} time={e.time} {wrap} {timeMode} {now} highlight={hit} id={hit && !entries.slice(0, i).some((x) => x.time === f.at) ? 'log-at' : undefined}>
            {#snippet meta()}
              <button type="button" class="shrink-0 text-left font-mono text-info hover:underline max-sm:min-w-0 max-sm:flex-1 max-sm:truncate" title="Only this {e.app ? 'app' : 'job'}"
                onclick={() => e.app ? (f.project = e.project, f.environment = e.environment, only('app', e.app)) : null}>{where(e)}{e.service && e.service !== e.app ? `·${e.service}` : ''}</button>
              {#if e.trace_id}<a class="shrink-0 font-sans text-[11.5px] text-info hover:underline" href={href.traces({ trace: e.trace_id })} title="Trace {e.trace_id}">trace</a>{/if}
            {/snippet}
            {#snippet actions()}
              <span class="inline-flex shrink-0 items-start gap-0.5 font-sans">
                <button type="button" class="rounded p-0.5 text-faint hover:text-ink" aria-label="Lines around this one" title="Context: the lines around this one" onclick={() => context(e)}><Icon name="list" class="size-3.5" /></button>
                <button type="button" class="rounded p-0.5 text-faint hover:text-ink" aria-label="Copy a link to this line" title="Copy a link to this line" onclick={() => copyLink(lineLink(e))}><Icon name="link" class="size-3.5" /></button>
              </span>
            {/snippet}
          </LogLine>
        {:else}
          {#if loading}<Skeleton kind="lines" rows={8} label="Searching" class="px-4 py-4" />
          {:else if error}<p class="px-4 py-10 text-center font-sans text-[13px] text-faint">No lines to show: the search failed (above).</p>
          {:else}<p class="px-4 py-10 text-center font-sans text-[13px] text-faint">{live ? 'Waiting for new lines…' : f.at ? 'No lines around this time: they may be older than the log store keeps.' : 'No lines match these filters in this time range. Widen the range, clear a filter or follow new lines with Live.'}</p>{/if}
        {/each}
      </div>
      {#if more && !live}
        <div class="border-t border-line px-4 py-2 text-center"><button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={older} disabled={loading}>Older lines</button></div>
      {/if}
    </div>
  {/if}
</div>
