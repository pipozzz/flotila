<script>
  // Incidents: every on-call incident with filters (project, state, time),
  // 25 to a page, and MTTA/MTTR per project over 30 or 90 days. A row
  // opens the incident's page (timeline, notes, postmortem).
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { when } from '../lib/oncall.js'

  let { query = {} } = $props()
  const pageSize = 25
  const project = $derived(query.project ?? '')
  const fstate = $derived(query.state ?? 'all')
  const days = $derived(query.days ?? '30')
  const page = $derived(Math.max(0, +(query.page ?? 0) || 0))

  let incidents = $state(null)
  let more = $state(false)
  let error = $state(null)
  let statsError = $state(null)
  let statsDays = $state(30)
  let stats = $state(null)

  async function load() {
    try {
      const list = await api.incidents({ project, state: fstate, days: days === 'any' ? '' : days, limit: pageSize + 1, offset: page * pageSize })
      more = list.length > pageSize
      incidents = list.slice(0, pageSize)
      error = null
    } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 30000)
    return () => clearInterval(t)
  })
  $effect(() => {
    const d = statsDays
    loadStats(d)
  })
  function loadStats(d = statsDays) {
    statsError = null
    return api.incidentStats(d, project).then((s) => (stats = s.projects)).catch((e) => { statsError = e })
  }

  function set(k, v) {
    const q = { project, state: fstate, days, [k]: v }
    delete q.page
    if (k === 'page' && v) q.page = v
    go(href.incidents(Object.fromEntries(Object.entries(q).filter(([, x]) => x !== '' && x != null))))
  }
  const evTitle = (e) => e.replaceAll('_', ' ')
  const stateOf = (inc) => inc.resolved ? 'resolved' : inc.acked ? 'acknowledged' : 'open'
  // Seconds as "3m 20s", "2h 5m", "1d 4h".
  function dur(s) {
    if (!s) return '–'
    if (s < 60) return `${s}s`
    if (s < 3600) return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`
    if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`
    return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Incidents</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1.5">
        <h1 class="text-[26px] font-semibold tracking-tight">Incidents</h1>
        <HelpLink key="page.incidents" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">What the <a class="text-accent hover:underline" href={href.oncall()}>on-call</a> escalations went through: each incident's timeline, the responders' notes and its postmortem, and how fast incidents get acknowledged and resolved.</p>
    </div>
  </div>

  <section class="mt-6" aria-labelledby="st-h">
    <div class="flex flex-wrap items-center gap-3">
      <h2 id="st-h" class="text-[15px] font-semibold">Response times</h2>
      <div class="ml-auto flex gap-1" role="group" aria-label="Period">
        {#each [30, 90] as d (d)}
          <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {statsDays === d ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={statsDays === d} onclick={() => (statsDays = d)}>{d} days</button>
        {/each}
      </div>
    </div>
    {#if statsError}
      <ErrorState error={statsError} retry={() => loadStats()} what="the response times" compact class="mt-3" />
    {:else if !stats}
      <Skeleton rows={1} h="h-10" class="mt-3" />
    {:else if !stats.length}
      <p class="card mt-3 px-5 py-4 text-[13px] text-muted">No incidents in the last {statsDays} days. Incidents are opened by alert rules with an escalation policy (<a class="text-accent hover:underline" href={href.oncall()}>On-call</a>).</p>
    {:else}
      <div class="card mt-3 overflow-x-auto">
        <table class="w-full text-[13px]">
          <thead><tr class="text-left text-[12px] text-faint">
            <th class="px-5 py-2.5 font-medium">Project</th><th class="px-3 py-2.5 text-right font-medium">Incidents</th><th class="px-3 py-2.5 text-right font-medium">Open</th>
            <th class="px-3 py-2.5 text-right font-medium" title="Mean time from opened to the first acknowledgement">MTTA</th>
            <th class="px-5 py-2.5 text-right font-medium" title="Mean time from opened to resolved">MTTR</th>
          </tr></thead>
          <tbody class="divide-y divide-line">
            {#each stats as s (s.project)}
              <tr>
                <td class="px-5 py-2.5 font-medium">{s.project}</td>
                <td class="px-3 py-2.5 text-right tabular-nums">{s.incidents}</td>
                <td class="px-3 py-2.5 text-right tabular-nums {s.open ? 'text-bad' : 'text-muted'}">{s.open}</td>
                <td class="px-3 py-2.5 text-right tabular-nums" title="{s.acknowledged} acknowledged">{dur(s.mtta_s)}</td>
                <td class="px-5 py-2.5 text-right tabular-nums" title="{s.resolved} resolved">{dur(s.mttr_s)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section class="mt-8" aria-labelledby="li-h">
    <div class="flex flex-wrap items-end gap-3">
      <h2 id="li-h" class="text-[15px] font-semibold">All incidents</h2>
      <div class="ml-auto flex flex-wrap gap-2">
        <label class="sr-only" for="if-project">Project</label>
        <select id="if-project" class="input h-8 w-auto text-[12.5px]" value={project} onchange={(e) => set('project', e.currentTarget.value)}>
          <option value="">All projects</option>{#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
        </select>
        <label class="sr-only" for="if-state">State</label>
        <select id="if-state" class="input h-8 w-auto text-[12.5px]" value={fstate} onchange={(e) => set('state', e.currentTarget.value)}>
          {#each [['all', 'Any state'], ['open', 'Open'], ['unacknowledged', 'Not acknowledged'], ['acknowledged', 'Acknowledged'], ['resolved', 'Resolved']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
        </select>
        <label class="sr-only" for="if-days">Started</label>
        <select id="if-days" class="input h-8 w-auto text-[12.5px]" value={days} onchange={(e) => set('days', e.currentTarget.value)}>
          {#each [['7', 'Last 7 days'], ['30', 'Last 30 days'], ['90', 'Last 90 days'], ['any', 'Any time']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
        </select>
      </div>
    </div>
    {#if error && incidents}<ErrorState {error} retry={load} what="the incidents" compact class="mt-3" />{/if}
    {#if !incidents}
      {#if error}<ErrorState {error} retry={load} what="the incidents" class="mt-3" />{:else}<Skeleton rows={3} h="h-10" class="mt-3" />{/if}
    {:else if !incidents.length}
      <p class="card mt-3 px-5 py-4 text-[13px] text-muted">No incidents match these filters.{#if project || fstate !== 'all' || days !== '30'}{' '}<a class="text-accent hover:underline" href={href.incidents()}>Show every incident</a>.{/if}</p>
    {:else}
      <ul class="card mt-3 divide-y divide-line">
        {#each incidents as inc (inc.id)}
          {@const st = stateOf(inc)}
          <li>
            <a href={href.incident(inc.id)} class="flex flex-wrap items-start gap-3 px-5 py-3 hover:bg-surface-2/50">
              <span class="mt-1.5 size-2.5 shrink-0 rounded-full {st === 'open' ? 'bg-bad' : st === 'acknowledged' ? 'bg-warn' : 'bg-ok'}" aria-hidden="true"></span>
              <span class="min-w-0 flex-1">
                <span class="block text-[13.5px] font-medium">{evTitle(inc.event)}{#if inc.name}<span class="mono font-normal text-muted"> · {inc.name.replaceAll('--', '/')}</span>{/if}</span>
                <span class="mt-0.5 block text-[12px] text-faint">{inc.project} · {when(inc.started)} ({ago(inc.started)}) · {st}{#if inc.acked_by}{' '}by {inc.acked_by}{/if}{#if inc.resolved}{' '}· lasted {dur(Math.round((new Date(inc.resolved) - new Date(inc.started)) / 1000))}{/if}</span>
              </span>
              {#if inc.postmortem}<span class="shrink-0 rounded-full px-2 py-0.5 text-[11.5px] font-medium {inc.postmortem === 'published' ? 'bg-ok/15 text-ok' : 'bg-surface-2 text-muted'}">postmortem {inc.postmortem}</span>{/if}
              {#if inc.severity}<span class="shrink-0 rounded-full bg-surface-2 px-2 py-0.5 text-[11.5px] text-muted">{inc.severity}</span>{/if}
            </a>
          </li>
        {/each}
      </ul>
      {#if page > 0 || more}
        <div class="mt-3 flex items-center justify-end gap-2 text-[12.5px]">
          <span class="text-faint">Page {page + 1}</span>
          <button type="button" class="btn-ghost h-8" disabled={page === 0} onclick={() => set('page', page - 1)}>Newer</button>
          <button type="button" class="btn-ghost h-8" disabled={!more} onclick={() => set('page', page + 1)}>Older</button>
        </div>
      {/if}
    {/if}
  </section>
</div>
