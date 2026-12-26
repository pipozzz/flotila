<script>
  // On-call: open incidents (acknowledge, resolve), schedules with who is
  // on call and their next two weeks, escalation policies, and where
  // acknowledge links point, and inbound alert endpoints.
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import ScheduleForm from '../components/ScheduleForm.svelte'
  import PolicyForm from '../components/PolicyForm.svelte'
  import InboundAlerts from '../components/InboundAlerts.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { when, levelLines, toLocalInput, fromLocalInput } from '../lib/oncall.js'

  let incidents = $state(null)
  let schedules = $state(null)
  let policies = $state(null)
  let settings = $state(null)
  let error = $state(null)
  let showResolved = $state(false)
  let users = $state([])
  let channels = $state([])

  async function load() {
    try {
      ;[incidents, schedules, policies] = await Promise.all([api.oncallIncidents(showResolved), api.oncallSchedules(), api.oncallPolicies()])
      error = null
    } catch (e) { error = e }
  }
  $effect(() => {
    showResolved
    load()
  })
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 15000)
    return () => clearInterval(t)
  })
  if (can.admin()) {
    api.users().then((us) => (users = us.map((u) => u.name))).catch(() => {})
    api.notifications().then((n) => (channels = n.channels.map((c) => c.name))).catch(() => {})
    api.oncallSettings().then((s) => { settings = s; publicURL = s.public_url ?? '' }).catch(() => {})
  }
  const adminAny = $derived(can.admin() || fleet.projects.some((p) => can.admin(p.name)))

  // Incidents.
  let open = $state({}) // id → log shown
  let busy = $state('')
  async function act(inc, what) {
    busy = inc.id
    try {
      await (what === 'ack' ? api.ackIncident(inc.id) : api.resolveIncident(inc.id))
      toast(what === 'ack' ? 'Acknowledged: escalation stopped.' : 'Resolved.')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const evTitle = (e) => e.replaceAll('_', ' ')

  // Schedules.
  let schedOpen = $state(false)
  let schedEdit = $state(null)
  let detail = $state({}) // id → schedule with shifts
  async function toggleDetail(sc) {
    if (detail[sc.id]) { delete detail[sc.id]; return }
    try { detail[sc.id] = await api.oncallSchedule(sc.id, 14) } catch (e) { toast(e.message, 'bad') }
  }
  // Shifts as bars over 14 days.
  const span = (sh) => {
    const t0 = new Date(sh[0].start).getTime(), t1 = new Date(sh[sh.length - 1].end).getTime()
    return (s) => ({ left: ((new Date(s.start) - t0) / (t1 - t0)) * 100, width: ((new Date(s.end) - new Date(s.start)) / (t1 - t0)) * 100 })
  }
  const palette = ['bg-accent/70', 'bg-info/70', 'bg-ok/70', 'bg-warn/70', 'bg-accent/40', 'bg-info/40']
  const colorOf = (sc, u) => {
    const all = [...new Set((sc.layers ?? []).flatMap((l) => l.users).concat((sc.overrides ?? []).map((o) => o.user)))]
    return palette[all.indexOf(u) % palette.length] ?? 'bg-surface-2'
  }

  // Calendar download (.ics of the schedule's shifts).
  let calBusy = $state('')
  async function downloadCal(sc) {
    calBusy = sc.id
    try { await api.downloadScheduleCalendar(sc.id) } catch (e) { toast(e.message, 'bad') } finally { calBusy = '' }
  }

  // Overrides.
  let ovOpen = $state(false)
  let ov = $state({ sc: null, user: '', from: '', until: '' })
  let ovSaving = $state(false)
  function newOverride(sc) {
    const now = new Date()
    ov = { sc, user: '', from: toLocalInput(now.toISOString()), until: toLocalInput(new Date(now.getTime() + 8 * 3600e3).toISOString()) }
    ovOpen = true
  }
  const scUsers = (sc) => [...new Set([...(sc?.layers ?? []).flatMap((l) => l.users), ...users])]
  async function saveOverride(ev) {
    ev?.preventDefault()
    if (!ov.user || !ov.from || !ov.until || ov.until <= ov.from) { toast('Pick who, and an end after the start.', 'bad'); return }
    ovSaving = true
    try {
      const list = [...(ov.sc.overrides ?? []), { user: ov.user.trim(), from: fromLocalInput(ov.from), until: fromLocalInput(ov.until) }]
      await api.putOverrides(ov.sc.id, list)
      toast(`${ov.user} is on call ${when(fromLocalInput(ov.from))} – ${when(fromLocalInput(ov.until))}`)
      ovOpen = false
      delete detail[ov.sc.id]
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { ovSaving = false }
  }
  async function dropOverride(sc, i) {
    try {
      await api.putOverrides(sc.id, sc.overrides.filter((_, j) => j !== i))
      toast('Override removed')
      delete detail[sc.id]
      await load()
    } catch (e) { toast(e.message, 'bad') }
  }

  // Policies.
  let polOpen = $state(false)
  let polEdit = $state(null)

  // Deletes (schedules and policies).
  let delOpen = $state(false)
  let del = $state(null) // { kind, item }
  async function doDelete() {
    delOpen = false
    try {
      await (del.kind === 'schedule' ? api.deleteSchedule(del.item.id) : api.deletePolicy(del.item.id))
      toast(`Deleted ${del.item.name}`)
      await load()
    } catch (e) { toast(e.message, 'bad') }
  }

  // Settings.
  let publicURL = $state('')
  async function saveSettings(ev) {
    ev.preventDefault()
    try { settings = await api.putOncallSettings({ public_url: publicURL.trim() }); toast('Saved') } catch (e) { toast(e.message, 'bad') }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">On-call</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">On-call</h1>
        <HelpLink class="ml-1" key="page.oncall" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">An alert rule with an escalation policy pages the people on call, level after level, until someone acknowledges. People are reached through the contact methods on their <a class="text-accent hover:underline" href={href.account()}>account page</a>, where they also get their own shifts as a calendar feed.</p>
    </div>
  </div>

  {#if error}<ErrorState {error} retry={load} what="on-call" compact={!!incidents} class="mt-4" />{/if}

  <section class="mt-6" aria-labelledby="inc-h">
    <div class="flex flex-wrap items-center gap-3">
      <h2 id="inc-h" class="text-[15px] font-semibold">Incidents</h2>
      <label class="ml-auto flex items-center gap-2 text-[12.5px] text-muted"><input type="checkbox" bind:checked={showResolved} />Show resolved</label>
      <a class="text-[12.5px] text-accent hover:underline" href={href.incidents()}>All incidents, MTTA/MTTR</a>
    </div>
    {#if !incidents}
      {#if !error}<Skeleton rows={2} h="h-10" class="mt-3" />{/if}
    {:else if !incidents.length}
      <p class="card mt-3 px-5 py-4 text-[13px] text-muted">{showResolved ? 'No incidents in the last 90 days.' : 'Nothing open. Incidents start when an alert rule with an escalation policy fires, or an inbound alert arrives.'}</p>
    {:else}
      <ul class="card mt-3 divide-y divide-line">
        {#each incidents as inc (inc.id)}
          {@const state = inc.resolved ? 'resolved' : inc.acked ? 'acknowledged' : 'open'}
          <li class="px-5 py-3.5">
            <div class="flex flex-wrap items-start gap-3">
              <span class="mt-1 size-2.5 shrink-0 rounded-full {state === 'open' ? 'bg-bad animate-ping-soft' : state === 'acknowledged' ? 'bg-warn' : 'bg-ok'}" aria-hidden="true"></span>
              <div class="min-w-0 flex-1">
                <p class="text-[13.5px] font-medium">{evTitle(inc.event)}{#if inc.name}<span class="mono font-normal text-muted"> · {inc.name.replaceAll('--', '/')}</span>{/if}</p>
                <p class="mt-0.5 whitespace-pre-wrap text-[12.5px] text-muted">{inc.detail}</p>
                <p class="mt-1 text-[12px] text-faint">
                  {inc.project} · started {ago(inc.started)} · {state === 'open' ? `level ${inc.level + 1} paged${inc.next_at ? `, next level ${when(inc.next_at)}` : ', no level left'}` : state === 'acknowledged' ? `acknowledged by ${inc.acked_by} ${ago(inc.acked)}` : `resolved ${ago(inc.resolved)}`}
                  {#if inc.paged?.length} · paged {inc.paged.map((t) => t.name).join(', ')}{/if}
                  {#if inc.source} · from {inc.source.replace('--', '/')}{/if}{#if inc.severity}{' '}· {inc.severity}{/if}{#if /^https?:\/\//i.test(inc.url ?? '')}{' '}· <a class="text-accent hover:underline" href={inc.url} target="_blank" rel="noopener noreferrer">source</a>{/if}
                </p>
              </div>
              <div class="flex shrink-0 flex-wrap gap-1.5 max-sm:w-full max-sm:pl-5.5">
                <button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={!!open[inc.id]} onclick={() => (open[inc.id] = !open[inc.id])}><Icon name="list" class="size-3.5" />Log</button>
                <a class="btn-ghost h-8 text-[12.5px]" href={href.incident(inc.id)}>Details</a>
                {#if state !== 'resolved' && can.deploy(inc.project)}
                  {#if state === 'open'}<button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy === inc.id} onclick={() => act(inc, 'ack')}><Icon name="check" class="size-3.5" />Acknowledge</button>{/if}
                  <button type="button" class="btn-outline h-8 text-[12.5px]" disabled={busy === inc.id} onclick={() => act(inc, 'resolve')}>Resolve</button>
                {/if}
              </div>
            </div>
            {#if open[inc.id]}
              <ol class="mt-3 ml-5 space-y-1 border-l border-line pl-4 text-[12.5px]">
                {#each inc.log ?? [] as n, i (i)}<li><span class="text-faint tabular-nums">{when(n.time)}</span> <span class="text-muted">{n.text}</span></li>{/each}
              </ol>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  <section class="mt-8" aria-labelledby="sch-h">
    <div class="flex flex-wrap items-center gap-3">
      <h2 id="sch-h" class="text-[15px] font-semibold">Schedules</h2>
      {#if adminAny}<button type="button" class="btn-outline ml-auto h-8 text-[12.5px]" onclick={() => { schedEdit = null; schedOpen = true }}><Icon name="plus" class="size-3" />New schedule</button>{/if}
    </div>
    {#if !schedules}
      {#if !error}<Skeleton rows={1} h="h-16" class="mt-3" />{/if}
    {:else if !schedules.length}
      <EmptyState icon="calendar" title="No schedules yet" text="A schedule says who is on call when: people take turns, daily or weekly, with layers for nights or weekends." doc="https://flotila.dev/guide/notifications#on-call-and-escalation" class="mt-3">
        {#snippet action()}{#if adminAny}<button type="button" class="btn-primary" onclick={() => { schedEdit = null; schedOpen = true }}><Icon name="plus" class="size-3.5" />New schedule</button>{/if}{/snippet}
      </EmptyState>
    {:else}
      <div class="mt-3 grid gap-3">
        {#each schedules as sc (sc.id)}
          {@const d = detail[sc.id]}
          <article class="card p-5">
            <div class="flex flex-wrap items-start gap-3">
              <div class="min-w-0 flex-1">
                <p class="text-[14px] font-semibold"><span class="text-muted font-normal">{sc.project} /</span> {sc.name}</p>
                <p class="mt-0.5 text-[12px] text-faint">{sc.layers.length} {sc.layers.length === 1 ? 'layer' : 'layers'} · {sc.time_zone || 'UTC'}{sc.used_by?.length ? ` · paged by ${sc.used_by.map((p) => p.split('--')[1]).join(', ')}` : ''}</p>
              </div>
              <div class="text-right max-sm:w-full max-sm:text-left">
                {#if sc.on_call}
                  <p class="text-[14px] font-semibold"><Icon name="bell" class="mr-1 inline size-3.5 text-accent" />{sc.on_call.user}</p>
                  <p class="text-[12px] text-faint">{sc.on_call.source} · until {when(sc.on_call.end)}</p>
                {:else}
                  <p class="text-[13px] text-warn">Nobody on call now</p>
                {/if}
              </div>
            </div>
            <div class="mt-3 flex flex-wrap gap-1.5">
              <button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={!!d} onclick={() => toggleDetail(sc)}><Icon name="clock" class="size-3.5" />Next 14 days</button>
              <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={calBusy === sc.id} title="Every shift from last week to 90 days ahead, as an .ics file to import. Your own shifts as a feed to subscribe to: Account page." onclick={() => downloadCal(sc)}><Icon name="download" class="size-3.5" />{calBusy === sc.id ? 'Downloading…' : 'Calendar (.ics)'}</button>
              {#if can.deploy(sc.project)}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => newOverride(sc)}><Icon name="users" class="size-3.5" />Override</button>{/if}
              {#if can.admin(sc.project)}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { schedEdit = sc; schedOpen = true }}><Icon name="settings" class="size-3.5" />Edit</button>
                <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => { del = { kind: 'schedule', item: sc }; delOpen = true }}>Delete</button>
              {/if}
            </div>
            {#if d?.shifts?.length}
              {@const pos = span(d.shifts)}
              <div class="mt-3">
                <div class="relative h-7 overflow-hidden rounded-md bg-surface-2" role="img" aria-label="Shifts over the next 14 days">
                  {#each d.shifts as s, i (i)}
                    {@const p = pos(s)}
                    <span class="absolute inset-y-0 border-r-2 border-surface {s.user ? colorOf(sc, s.user) : ''}" style="left:{p.left}%;width:{p.width}%" title="{s.user || 'nobody'}: {when(s.start)} – {when(s.end)}"></span>
                  {/each}
                </div>
                <ul class="mt-2 grid gap-0.5 text-[12.5px]">
                  {#each d.shifts.slice(0, 30) as s, i (i)}
                    <li class="flex flex-wrap gap-x-3"><span class="w-64 shrink-0 tabular-nums text-faint max-sm:w-full">{when(s.start)} – {when(s.end)}</span><span class="{s.user ? 'font-medium' : 'text-warn'}">{s.user || 'nobody'}</span><span class="text-faint">{s.source}</span></li>
                  {/each}
                </ul>
              </div>
            {/if}
            {#if sc.overrides?.length}
              <div class="mt-3 border-t border-line pt-3">
                <p class="text-[12px] font-medium text-muted">Overrides</p>
                <ul class="mt-1 grid gap-1 text-[12.5px]">
                  {#each sc.overrides as o, i (i)}
                    <li class="flex items-center gap-2"><span class="font-medium">{o.user}</span><span class="text-faint">{when(o.from)} – {when(o.until)}{o.by ? ` · by ${o.by}` : ''}</span>
                      {#if can.deploy(sc.project)}<button type="button" class="btn-ghost h-6 px-1.5 text-[11.5px]" aria-label="Remove override of {o.user}" onclick={() => dropOverride(sc, i)}><Icon name="x" class="size-3" /></button>{/if}</li>
                  {/each}
                </ul>
              </div>
            {/if}
          </article>
        {/each}
      </div>
    {/if}
  </section>

  <section class="mt-8" aria-labelledby="pol-h">
    <div class="flex flex-wrap items-center gap-3">
      <h2 id="pol-h" class="text-[15px] font-semibold">Escalation policies</h2>
      {#if adminAny}<button type="button" class="btn-outline ml-auto h-8 text-[12.5px]" onclick={() => { polEdit = null; polOpen = true }}><Icon name="plus" class="size-3" />New policy</button>{/if}
    </div>
    {#if !policies}
      {#if !error}<Skeleton rows={2} h="h-10" class="mt-3" />{/if}
    {:else if !policies.length}
      <EmptyState icon="siren" title="No escalation policies yet" text="A policy says whom to page first and whom next when nobody acknowledges; pick it in an alert rule." doc="https://flotila.dev/guide/notifications#on-call-and-escalation" class="mt-3">
        {#snippet action()}{#if adminAny}<button type="button" class="btn-primary" onclick={() => { polEdit = null; polOpen = true }}><Icon name="plus" class="size-3.5" />New policy</button>{/if}{/snippet}
      </EmptyState>
    {:else}
      <ul class="card mt-3 divide-y divide-line">
        {#each policies as p (p.id)}
          <li class="flex flex-wrap items-start gap-3 px-5 py-3.5">
            <div class="min-w-0 flex-1">
              <p class="text-[13.5px] font-semibold"><span class="font-normal text-muted">{p.project} /</span> {p.name}</p>
              <ul class="mt-1 text-[12.5px] text-muted">{#each levelLines(p) as l, i (i)}<li>{l}</li>{/each}</ul>
              <p class="mt-1 text-[12px] text-faint">{p.repeat ? `starts over ${p.repeat}× · ` : ''}{p.rules?.length || p.endpoints?.length ? `used by ${[...(p.rules ?? []), ...(p.endpoints ?? []).map((e) => `endpoint ${e.replace(`${p.project}--`, '')}`)].join(', ')}` : 'no alert rule or endpoint uses it yet'}</p>
            </div>
            {#if can.admin(p.project)}
              <div class="flex gap-1.5 max-sm:w-full">
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { polEdit = p; polOpen = true }}><Icon name="settings" class="size-3.5" />Edit</button>
                <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => { del = { kind: 'policy', item: p }; delOpen = true }}>Delete</button>
              </div>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  <InboundAlerts policies={policies ?? []} />

  {#if can.admin() && settings}
    <form class="card mt-8 p-5" onsubmit={saveSettings} aria-labelledby="set-h">
      <h2 id="set-h" class="text-[15px] font-semibold">Acknowledge links</h2>
      <p class="mt-1 text-[13px] text-muted">Pages carry a link that acknowledges the incident without signing in. {settings.ack_base ? `Links point to ${settings.ack_base}.` : 'Without an address, pages go out without a link.'}</p>
      <div class="mt-4 flex flex-wrap items-end gap-3">
        <div class="min-w-64 flex-1">
          <Field label="flotila's address" id="oc-url" hint="FLOTILA_PUBLIC_URL wins when it is set." optional>
            <input id="oc-url" class="input mono" bind:value={publicURL} placeholder={location.origin} />
          </Field>
        </div>
        {#if !publicURL}<button type="button" class="btn-ghost h-9 text-[12.5px]" onclick={() => (publicURL = location.origin)}>Use {location.origin}</button>{/if}
        <button class="btn-primary h-9">Save</button>
      </div>
    </form>
  {/if}
</div>

<ScheduleForm bind:open={schedOpen} schedule={schedEdit} {users} onsaved={() => load()} />
<PolicyForm bind:open={polOpen} policy={polEdit} schedules={schedules ?? []} {users} {channels} onsaved={() => load()} />

<Modal bind:open={ovOpen} title="Override {ov.sc?.name ?? ''}">
  <form id="ov-form" class="grid gap-4" onsubmit={saveOverride} novalidate>
    <p class="text-[13px] text-muted">Someone else takes the shift for a while: swaps, sick days, holidays. It wins over every layer.</p>
    <Field label="Who" id="ov-user">
      {#if scUsers(ov.sc).length}
        <select id="ov-user" class="input" bind:value={ov.user}><option value="">Pick…</option>{#each scUsers(ov.sc) as u (u)}<option value={u}>{u}</option>{/each}</select>
      {:else}
        <input id="ov-user" class="input mono" bind:value={ov.user} />
      {/if}
    </Field>
    <div class="grid gap-4 sm:grid-cols-2">
      <Field label="From" id="ov-from"><input id="ov-from" type="datetime-local" class="input" bind:value={ov.from} /></Field>
      <Field label="Until" id="ov-until"><input id="ov-until" type="datetime-local" class="input" bind:value={ov.until} /></Field>
    </div>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (ovOpen = false)}>Cancel</button>
    <button type="submit" form="ov-form" class="btn-primary" disabled={ovSaving}>{ovSaving ? 'Saving…' : 'Add override'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.item?.name ?? ''}?">
  {#snippet children()}<p>{del?.kind === 'schedule' ? 'The schedule and its overrides are removed. A policy that pages it must drop it first.' : 'The policy is removed. An alert rule that uses it must drop it first.'}</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Keep it</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Delete</button>
  {/snippet}
</Modal>
