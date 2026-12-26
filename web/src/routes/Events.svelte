<script>
  // The event log: deploys, builds, rollouts, alerts and API changes, newest
  // first, followed live (after=) and paged back (before=).
  import { onDestroy } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import AuditStreams from '../components/AuditStreams.svelte'
  import AuditChanges from '../components/AuditChanges.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { eventGroups, eventLabel, eventTone, eventIcon } from '../lib/events.js'

  let { query = {} } = $props()
  const project = $derived(query.project ?? '')
  const type = $derived(query.type ?? '')
  const field = $derived(query.field ?? '') // audit events that changed a setting with this in its path
  const name = $derived(query.name ?? '') // events about one app, database or record

  let events = $state(null)
  let older = $state(0) // cursor for before= (0: nothing older)
  let latest = 0 // cursor for after=
  let error = $state(null)
  let loadingOlder = $state(false)
  let fresh = $state(new Set()) // just arrived: highlighted
  const filter = () => ({ ...(project ? { project } : {}), ...(type ? { type } : {}), ...(field ? { field } : {}), ...(name ? { name } : {}) })
  const filtered = $derived(!!(project || type || field || name))
  let open = $state(new Set()) // audit events whose change set is shown
  const toggle = (seq) => { const o = new Set(open); o.has(seq) ? o.delete(seq) : o.add(seq); open = o }

  async function load() {
    try {
      const r = await api.events({ limit: 50, ...filter() })
      events = r.events; older = r.next; latest = r.latest ?? 0; error = null
    } catch (e) { error = e }
  }
  // The hash chain (admins): verified on demand, exported as JSON lines.
  let chain = $state(null) // null | 'busy' | report | { error }
  async function verify() {
    chain = 'busy'
    try { chain = await api.verifyEvents() } catch (e) { chain = { error: e.message } }
  }
  if (can.admin()) verify()
  let exporting = $state(false)
  async function exportLog() {
    exporting = true
    try {
      const text = await api.exportEvents()
      const a = document.createElement('a')
      a.href = URL.createObjectURL(new Blob([text], { type: 'application/x-ndjson' }))
      a.download = `flotila-events-${new Date().toISOString().slice(0, 10)}.jsonl`
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
    } catch (e) { toast(`Export failed: ${e.message}`, 'bad') } finally { exporting = false }
  }

  async function loadOlder() {
    loadingOlder = true
    try {
      const r = await api.events({ before: older, limit: 50, ...filter() })
      events = [...events, ...r.events]; older = r.next
    } catch (e) { toast(`Older events: ${e.message}`, 'bad') } finally { loadingOlder = false }
  }
  async function follow() {
    if (events === null || document.hidden) return
    try {
      const r = await api.events({ after: latest, limit: 100, ...filter() })
      latest = r.next
      if (r.events.length) {
        fresh = new Set(r.events.map((e) => e.seq))
        events = [...r.events.reverse(), ...events]
      }
    } catch {}
  }
  load()
  const timer = setInterval(follow, 10000)
  onDestroy(() => clearInterval(timer))

  function setFilter(k, v) {
    const f = { ...filter(), [k]: v }
    go(href.events(Object.fromEntries(Object.entries(f).filter(([, x]) => x))))
  }
  const appIds = $derived(new Set(fleet.apps.map((a) => a.id)))
  const dbIds = $derived(new Set(fleet.dbs.map((d) => d.id)))
  const short = (n) => n?.split('--').slice(1).join('/') || n
  const fullTime = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'medium' })
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Events</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">Events</h1>
        <HelpLink class="ml-1" key="page.events" />
      </div>
      <p class="mt-1 text-[13.5px] text-muted">
        Deploys, builds, rollouts, alerts and every change made through the API, as they were recorded. New ones appear on their own.
        {#if can.admin()}Send them to your own systems with a project's <span class="text-ink">webhooks</span> (project settings), or all of them to a SIEM or a bucket with audit log streaming below.{/if}
      </p>
    </div>
  </div>

  {#if can.admin()}
    <section class="card mt-5 flex flex-wrap items-center gap-3 px-4 py-3" aria-label="Integrity of the event log">
      {#if chain === null || chain === 'busy'}
        <span class="flex items-center gap-2 text-[13px] text-muted"><Icon name="rotate" class="size-3.5 animate-spin" />Checking the hash chain…</span>
      {:else if chain.error}
        <span class="flex items-center gap-2 text-[13px] text-bad"><Icon name="alert" class="size-3.5" />{chain.error}</span>
      {:else if chain.ok}
        <span class="flex items-center gap-2 text-[13px]"><span class="text-ok"><Icon name="shield" /></span>
          <span><span class="font-medium">Chain intact</span> <span class="text-muted">· {chain.checked} events (#{chain.from}–#{chain.to}){#if chain.unchained}, {chain.unchained} from before the chain{/if}</span>
          {#if chain.head}<span class="mono ml-1 text-faint" title="The newest event's hash: keep it elsewhere to check this log later">head {chain.head.slice(0, 12)}</span>{/if}</span></span>
      {:else}
        <div class="min-w-0 flex-1 text-[13px]">
          <p class="flex items-center gap-2 font-medium text-bad"><Icon name="alert" class="size-3.5" />The chain is broken: events were changed or removed</p>
          <ul class="mt-1 text-[12.5px] text-muted">
            {#each chain.breaks.slice(0, 5) as b (b.seq + b.reason)}<li>#{b.seq}: {b.reason}</li>{/each}
            {#if chain.breaks.length > 5}<li>… {chain.breaks.length - 5} more</li>{/if}
          </ul>
        </div>
      {/if}
      <div class="ml-auto flex gap-2">
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={verify} disabled={chain === 'busy'}><Icon name="rotate" class="size-3.5" />Verify</button>
        <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={exportLog} disabled={exporting}><Icon name="download" class="size-3.5" />{exporting ? 'Exporting…' : 'Export JSON lines'}</button>
      </div>
    </section>
    <AuditStreams />
  {/if}

  <div class="mt-5 flex flex-wrap items-end gap-3">
    <label class="grid gap-1 text-[12px] text-muted">Project
      <select class="input h-9 min-w-40" value={project} onchange={(e) => setFilter('project', e.currentTarget.value)}>
        <option value="">All projects</option>
        {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
      </select>
    </label>
    <label class="grid gap-1 text-[12px] text-muted">Type
      <select class="input h-9 min-w-48" value={type} onchange={(e) => setFilter('type', e.currentTarget.value)}>
        <option value="">Everything</option>
        {#each eventGroups as g (g.label)}
          <optgroup label={g.label}>
            {#if g.types.length > 1}<option value={g.types.join(',')}>All: {g.label.toLowerCase()}</option>{/if}
            {#each g.types as t (t)}<option value={t}>{eventLabel(t)}</option>{/each}
          </optgroup>
        {/each}
      </select>
    </label>
    <label class="grid gap-1 text-[12px] text-muted">Changed setting
      <input class="input mono h-9 w-48" placeholder="memory_mb" value={field} onchange={(e) => setFilter('field', e.currentTarget.value.trim())} />
    </label>
    {#if name}<span class="mono flex h-9 items-center gap-1 rounded-md bg-surface-2 px-2 text-[12.5px]">{short(name)}<button type="button" class="text-faint hover:text-ink" aria-label="Show every record" onclick={() => setFilter('name', '')}><Icon name="x" class="size-3" /></button></span>{/if}
    {#if filtered}<button type="button" class="btn-ghost h-9 text-[12.5px]" onclick={() => go(href.events())}><Icon name="x" class="size-3.5" />Clear</button>{/if}
  </div>

  {#if error && events}<ErrorState {error} retry={load} what="the events" compact class="mt-4" />{/if}

  {#if error && !events}<ErrorState {error} retry={load} what="the events" class="mt-4" />{:else}
  <ol class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={events === null} aria-label="Events, newest first">
    {#if events === null}
      {#each [1, 2, 3, 4] as i (i)}<li class="h-14 animate-pulse"></li>{/each}
    {:else}
      {#each events as e (e.seq)}
        <li class="flex items-start gap-3 px-4 py-3 transition-colors max-sm:flex-wrap max-sm:gap-y-1 {fresh.has(e.seq) ? 'bg-accent/5' : ''}">
          <span class="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg {eventTone(e.type, e)}"><Icon name={eventIcon(e.type)} class="size-3.5" /></span>
          <div class="min-w-0 flex-1">
            <p class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[13.5px]">
              {#if e.type === 'audit'}
                <span class="font-medium">{e.user}</span>
                <span class="mono text-[12.5px] text-muted"><span class="font-semibold">{e.method}</span> {e.path}</span>
                {#if e.status}<span class="mono rounded px-1 text-[11px] font-semibold {e.status >= 400 ? 'bg-bad/10 text-bad' : 'bg-ok/10 text-ok'}">{e.status}</span>{/if}
              {:else}
                <span class="rounded-md px-1.5 py-0.5 text-[11.5px] font-medium {eventTone(e.type, e)}">{eventLabel(e.type)}{e.resolved ? ' · resolved' : ''}</span>
                {#if e.name && appIds.has(e.name)}<a class="mono text-[12.5px] font-medium hover:text-accent" href={href.app(e.name)}>{short(e.name)}</a>
                {:else if e.name && dbIds.has(e.name)}<a class="mono text-[12.5px] font-medium hover:text-accent" href={href.db(e.name)}>{short(e.name)}</a>
                {:else if e.name}<span class="mono text-[12.5px] font-medium">{short(e.name)}</span>{/if}
              {/if}
            </p>
            {#if e.detail}<p class="mt-0.5 break-words text-[12.5px] text-muted">{e.detail}{e.rule ? ` · rule ${e.rule}` : ''}</p>{/if}
            {#if e.changes?.length}
              <button type="button" class="mt-1 flex items-center gap-1 text-[12px] font-medium text-accent hover:underline" aria-expanded={open.has(e.seq)} aria-controls="ch-{e.seq}" onclick={() => toggle(e.seq)}>
                <Icon name="chevron" class="size-3 transition-transform {open.has(e.seq) ? 'rotate-90' : ''}" />{e.changes.length + (e.changes_more ?? 0)} {e.changes.length + (e.changes_more ?? 0) === 1 ? 'change' : 'changes'}
              </button>
              <div id="ch-{e.seq}" hidden={!open.has(e.seq)}><AuditChanges changes={e.changes} more={e.changes_more} class="mt-1.5 rounded-md bg-surface-2 px-2.5 py-2" /></div>
            {/if}
          </div>
          <!-- On a phone: one line under the event, so its text gets the width. -->
          <div class="shrink-0 text-right text-[12px] text-faint max-sm:flex max-sm:basis-full max-sm:gap-2 max-sm:pl-10 max-sm:text-left">
            <time datetime={e.time} title={fullTime(e.time)}>{ago(e.time)}</time>
            <p class="mt-0.5 max-sm:mt-0">{#if e.project}<a class="mono hover:text-ink" href={href.events({ project: e.project })}>{e.project}</a>{/if} <span class="mono" title="Event number (the cursor of GET /api/events)">#{e.seq}</span></p>
          </div>
        </li>
      {:else}
        <li class="flex flex-col items-center gap-2 px-6 py-12 text-center">
          <span class="flex size-11 items-center justify-center rounded-xl bg-surface-2 text-muted"><Icon name="list" class="size-5" /></span>
          <p class="text-[15px] font-medium">{filtered ? 'Nothing matches' : 'Nothing recorded yet'}</p>
          <p class="max-w-sm text-[13px] text-muted">{filtered ? 'No event of this kind was recorded in this project. Clear the filters to see every event.' : 'Events show up here as deploys, builds and changes happen.'}</p>
          {#if filtered}<button type="button" class="btn-outline mt-2" onclick={() => go(href.events())}><Icon name="x" class="size-3.5" />Clear the filters</button>{/if}
        </li>
      {/each}
    {/if}
  </ol>
  {/if}
  {#if events?.length && older}
    <div class="mt-3 flex justify-center">
      <button type="button" class="btn-outline" onclick={loadOlder} disabled={loadingOlder}>{loadingOlder ? 'Loading…' : 'Older events'}</button>
    </div>
  {/if}
</div>
