<script>
  // TV mode of a project dashboard (#/tv/<project>/<id>, #873): the
  // dashboard full screen for a TV in the office, with the viewer's own
  // session (sign in once on the TV's browser). No sidebar or header; dark
  // unless ?theme=light; type scaled with the screen's width; a clock and
  // the project's firing alerts (from its event log) on top; panels
  // refresh themselves every minute, the dashboard and the alerts every
  // 30 s (10 s while the server cannot be reached, with a banner);
  // ?rotate=a,b&every=30s shows those dashboards in turn.
  import DashboardPanel from '../components/DashboardPanel.svelte'
  import Icon from '../components/Icon.svelte'
  import Logo from '../components/Logo.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { theme, applyTheme } from '../lib/theme.svelte.js'
  import { untrack } from 'svelte'
  import { COLS, ROW_H, GAP, panelTitle } from '../lib/dashboards.js'
  import { parseEvery, tvSequence, firingAlerts, shortName, firingFor, nextShown } from '../lib/tv.js'

  let { project, id = '', rotate = [], every = '', light = false } = $props()

  // Dark by default: forced over the account's theme (which may arrive
  // after this page opened, or follow the OS) until TV mode closes.
  $effect(() => {
    const f = light ? 'light' : 'dark'
    untrack(() => { theme.force = f; applyTheme() })
    return () => untrack(() => { theme.force = null; applyTheme() })
  })

  let first = $state('') // the project's first dashboard, without an ID in the address
  const seq = $derived(tvSequence(id || first, rotate))
  let idx = $state(0)
  const cur = $derived(seq[idx % Math.max(seq.length, 1)] ?? '')
  const period = $derived(parseEvery(every))

  let defs = $state({}) // id → the dashboard as saved
  let missing = $state({}) // id → why it cannot be shown (404, 403)
  let alerts = $state([])
  let alertsErr = $state('')
  let lost = $state(null) // the server cannot be reached: since when
  let updated = $state(null)
  let now = $state(Date.now())

  // No answer, or the edge's for a control plane that is down.
  const unreachable = (e) => !e?.status || [502, 503, 504].includes(e.status)
  async function poll() {
    let down = false
    try {
      if (!id && !first) {
        const l = await api.dashboards(project)
        if (l.dashboards?.length) first = l.dashboards[0].id
        else missing = { '': `${project} has no dashboards yet.` }
      }
      const ids = tvSequence(id || first, rotate)
      const got = await Promise.allSettled(ids.map((d) => api.dashboard(project, d)))
      const nd = { ...defs }, nm = {}
      got.forEach((r, i) => {
        if (r.status === 'fulfilled') nd[ids[i]] = r.value
        else if (unreachable(r.reason)) { down = true; if (missing[ids[i]]) nm[ids[i]] = missing[ids[i]] }
        else nm[ids[i]] = r.reason.status === 404 ? `There is no dashboard ${ids[i]} in ${project}.` : r.reason.message
      })
      defs = nd
      if (ids.length) missing = nm
    } catch (e) {
      if (unreachable(e)) down = true
      else missing = { '': e.status === 404 ? `There is no project ${project}, or you have no access to it.` : e.message }
    }
    try {
      const r = await api.events({ project, type: 'alerts', limit: 500 })
      alerts = firingAlerts(r.events); alertsErr = ''
    } catch (e) {
      if (unreachable(e)) down = true
      else alertsErr = e.message
    }
    if (down) lost ??= new Date()
    else { lost = null; updated = new Date() }
  }

  $effect(() => {
    let t, stop = false
    const run = async () => {
      await poll()
      if (!stop) t = setTimeout(run, lost ? 10000 : 30000)
    }
    untrack(run)
    return () => { stop = true; clearTimeout(t) }
  })
  $effect(() => {
    const t = setInterval(() => (now = Date.now()), 1000)
    return () => clearInterval(t)
  })
  $effect(() => {
    if (seq.length < 2) return
    const t = setInterval(() => (idx = nextShown(seq, idx % seq.length, missing)), period)
    return () => clearInterval(t)
  })

  const SHOWN = 4 // alerts in the strip, then "+N more"
  const dash = $derived(defs[cur])
  const why = $derived(missing[''] ?? missing[cur] ?? '')

  // Layout: the grid fills the screen below the top bar; type grows with
  // the width (zoom, 1440 px = 1). Narrow screens stack the panels.
  let vw = $state(1440)
  const narrow = $derived(vw < 768)
  const zoom = $derived(narrow ? 1 : Math.min(2.5, Math.max(1, vw / 1440)))
  let gridH = $state(600)
  const rows = $derived((dash?.panels ?? []).reduce((m, p) => Math.max(m, p.y + p.h), 1))
  const rowH = $derived(narrow ? ROW_H : Math.max(24, (gridH - GAP * (rows - 1)) / rows))
  const pxH = (h) => h * rowH + (h - 1) * GAP
  const ordered = $derived([...(dash?.panels ?? [])].sort((a, b) => a.y - b.y || a.x - b.x))

  const clock = $derived(new Date(now).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' }))
  const day = $derived(new Date(now).toLocaleDateString('en', { weekday: 'long', month: 'long', day: 'numeric' }))
  const hhmm = (d) => d?.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' }) ?? ''
</script>

<svelte:window bind:innerWidth={vw} />

<main id="main" class="fixed inset-0 flex flex-col overflow-hidden bg-bg text-ink" style={zoom !== 1 ? `zoom:${zoom}` : ''} aria-label="TV mode: {dash?.title ?? project}">
  <header class="flex shrink-0 flex-wrap items-center gap-x-6 gap-y-2 px-6 pb-3 pt-4">
    <Logo class="size-8 shrink-0" />
    <div class="min-w-[14rem] flex-1">
      <h1 class="truncate text-[30px] font-semibold leading-tight tracking-tight">{dash?.title ?? (why ? 'Dashboard' : 'Loading…')}</h1>
      <p class="truncate text-[15px] text-muted">{project}{dash?.description ? ` · ${dash.description}` : ''}</p>
    </div>
    {#if seq.length > 1}
      <ol class="flex items-center gap-1.5" aria-label="Dashboards shown in turn, every {period / 1000} s">
        {#each seq as d, i (d)}
          <li class="h-2 rounded-full {i === idx % seq.length ? 'w-6 bg-accent' : 'w-2 bg-line-strong'}" title={defs[d]?.title ?? d} aria-current={i === idx % seq.length ? 'true' : undefined}><span class="sr-only">{defs[d]?.title ?? d}</span></li>
        {/each}
      </ol>
    {/if}
    <div class="text-right">
      <time class="mono block text-[40px] font-semibold leading-none tabular-nums" datetime={new Date(now).toISOString()}>{clock}</time>
      <p class="mt-1 text-[13px] text-muted">{day}</p>
    </div>
    <a href={href.dashboards(project, cur)} class="btn-ghost h-9 shrink-0 text-[13px] text-muted" title="Leave TV mode"><Icon name="x" class="size-4" />Exit</a>
  </header>

  {#if lost}
    <p class="mx-6 mb-3 flex items-center gap-2 rounded-lg border border-warn/40 bg-warn/15 px-4 py-2 text-[15px] font-medium" role="alert">
      <span class="size-2.5 animate-pulse rounded-full bg-warn" aria-hidden="true"></span>
      Cannot reach flotila: reconnecting…{#if updated}<span class="font-normal text-muted">Showing data from {hhmm(updated)}.</span>{/if}
    </p>
  {/if}

  <section aria-label="Firing alerts" class="mx-6 mb-4 shrink-0">
    {#if alertsErr}
      <p class="rounded-lg border border-line bg-surface px-4 py-2 text-[14px] text-muted">Alerts: {alertsErr}</p>
    {:else if alerts.length}
      <ul class="flex flex-wrap gap-2">
        {#each alerts.slice(0, SHOWN) as a (a.key)}
          <li class="flex min-w-0 max-w-full items-center gap-2 rounded-lg border border-bad/40 bg-bad/15 px-3 py-1.5 text-[15px]" title={a.detail}>
            <span class="size-2.5 shrink-0 animate-pulse rounded-full bg-bad" aria-hidden="true"></span>
            <b class="shrink-0 font-semibold">{a.rule === a.kind ? a.kind : `${a.rule} (${a.kind})`}</b>
            <span class="truncate">{shortName(a.name)}{a.detail ? `: ${a.detail}` : ''}</span>
            <span class="shrink-0 tabular-nums text-muted">{firingFor(a.since, now)}</span>
          </li>
        {/each}
        {#if alerts.length > SHOWN}<li class="flex items-center rounded-lg border border-bad/40 px-3 py-1.5 text-[15px] font-medium">+{alerts.length - SHOWN} more</li>{/if}
      </ul>
    {:else}
      <p class="flex items-center gap-2 rounded-lg border border-ok/30 bg-ok/10 px-4 py-2 text-[15px]"><Icon name="check" class="size-4 text-ok" />No alerts firing in {project}</p>
    {/if}
  </section>

  <div class="min-h-0 flex-1 overflow-y-auto px-6 pb-6">
   <div class="h-full" bind:clientHeight={gridH}>
    {#if why}
      <div class="flex h-full items-center justify-center text-center text-[18px] text-muted" role="alert">{why}</div>
    {:else if !dash}
      <div class="flex h-full items-center justify-center" role="status" aria-label="Loading the dashboard"><Logo class="size-10 animate-pulse" /></div>
    {:else if !dash.panels.length}
      <div class="flex h-full items-center justify-center text-[18px] text-muted">This dashboard has no panels yet.</div>
    {:else}
      {#key dash.id}
        <div class={narrow ? 'flex flex-col gap-3' : 'grid h-full'}
          style={narrow ? '' : `grid-template-columns:repeat(${COLS},minmax(0,1fr));grid-template-rows:repeat(${rows},${rowH}px);gap:${GAP}px`}>
          {#each narrow ? ordered : dash.panels as p (p.id)}
            {@const h = narrow ? Math.max(p.h, 3) : p.h}
            <section class="card relative flex min-w-0 flex-col overflow-hidden" aria-label={panelTitle(p)}
              style={narrow ? `height:${pxH(h)}px` : `grid-column:${p.x + 1} / span ${p.w};grid-row:${p.y + 1} / span ${p.h}`}>
              <DashboardPanel {project} dashboard={dash.id} panel={p} range={dash.range || '1h'} problem={dash.problems?.[p.id] ?? ''} bodyH={Math.max(60, pxH(h) - 30)} />
            </section>
          {/each}
        </div>
      {/key}
    {/if}
   </div>
  </div>
</main>
