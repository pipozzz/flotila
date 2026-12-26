<script>
  // One incident: what it is, its timeline (opened, pages, escalations,
  // updates, acknowledgement, resolution, notes), a note box for
  // deployers, and its postmortem: read by everyone in the project,
  // written by its admins, published to a status page of the project.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Markdown from '../components/Markdown.svelte'
  import RunbookLink from '../components/RunbookLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { when } from '../lib/oncall.js'

  let { id } = $props()
  let inc = $state(null)
  let pm = $state(undefined) // undefined: loading; null: none yet
  let error = $state(null)
  let busy = $state(false)

  async function load() {
    try {
      inc = await api.oncallIncident(id)
      error = null
    } catch (e) { error = e }
  }
  async function loadPM() {
    try { pm = await api.postmortem(id) } catch (e) { pm = e.status === 404 ? null : pm ?? null }
  }
  load()
  loadPM()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden && !editing) load() }, 15000)
    return () => clearInterval(t)
  })

  const st = $derived(inc ? (inc.resolved ? 'resolved' : inc.acked ? 'acknowledged' : 'open') : '')
  const evTitle = (e) => e.replaceAll('_', ' ')
  async function act(what) {
    busy = true
    try {
      inc = await (what === 'ack' ? api.ackIncident(id) : api.resolveIncident(id))
      toast(what === 'ack' ? 'Acknowledged: escalation stopped.' : 'Resolved.')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  // Timeline entries: an icon and a tone per kind.
  const kindIcon = { opened: 'alert', page: 'bell', escalated: 'rollout', update: 'rotate', ack: 'check', resolved: 'check', note: 'list', postmortem: 'code' }
  const kindTone = { opened: 'text-bad', escalated: 'text-warn', ack: 'text-warn', resolved: 'text-ok', note: 'text-accent', postmortem: 'text-info' }
  const pageLine = (n) => n.target ? `paged ${n.target}${n.method ? ` by ${n.method}` : ''}: ${n.result || 'sent'}` : n.text

  let note = $state('')
  let noting = $state(false)
  async function addNote(ev) {
    ev.preventDefault()
    if (!note.trim()) return
    noting = true
    try { inc = await api.addIncidentNote(id, note.trim()); note = '' } catch (e) { toast(e.message, 'bad') } finally { noting = false }
  }

  // Postmortem.
  let editing = $state(false)
  let f = $state(null)
  let saving = $state(false)
  function edit() {
    f = structuredClone({ summary: pm?.summary ?? '', impact: pm?.impact ?? '', root_cause: pm?.root_cause ?? '', action_items: pm?.action_items ?? [], status: pm?.status ?? 'draft' })
    editing = true
  }
  async function savePM(ev) {
    ev?.preventDefault()
    saving = true
    try {
      pm = await api.putPostmortem(id, { ...f, action_items: f.action_items.filter((a) => a.text.trim()) })
      editing = false
      toast('Postmortem saved')
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  async function toggleDone(i) {
    const items = pm.action_items.map((a, j) => (j === i ? { ...a, done: !a.done } : a))
    try { pm = await api.putPostmortem(id, { ...pm, action_items: items }) } catch (e) { toast(e.message, 'bad') }
  }
  let delOpen = $state(false)
  async function deletePM() {
    delOpen = false
    try { await api.deletePostmortem(id); pm = null; toast('Postmortem deleted'); load() } catch (e) { toast(e.message, 'bad') }
  }

  // Publish to a status page of the project.
  let pubOpen = $state(false)
  let pages = $state([])
  let pub = $state({ page: '', incident: '', title: '', impact: 'minor', message: '' })
  let publishing = $state(false)
  const plain = (s) => (s ?? '').replace(/\[([^\]]*)\]\((https?:\/\/[^)\s]+)\)/g, '$1 ($2)').replace(/^#{1,6}\s+/gm, '').replace(/\*\*|__|`/g, '').trim()
  function message() {
    const parts = [`Postmortem: ${plain(pm.summary)}`]
    if (pm.impact) parts.push(`Impact: ${plain(pm.impact)}`)
    if (pm.root_cause) parts.push(`Root cause: ${plain(pm.root_cause)}`)
    if (pm.action_items?.length) parts.push('Follow-ups:\n' + pm.action_items.map((a) => `- ${a.text}`).join('\n'))
    const m = parts.join('\n\n')
    return m.length > 2000 ? m.slice(0, 1999) + '…' : m
  }
  async function openPublish() {
    try { pages = (await api.statusPages()).filter((p) => p.project === inc.project) } catch (e) { toast(e.message, 'bad'); return }
    const prev = pm.published && pages.some((p) => p.name === pm.published.page) ? pm.published : null
    pub = { page: prev?.page ?? pages[0]?.name ?? '', incident: prev?.incident ?? '', title: inc.name ? inc.name.replaceAll('--', '/') : evTitle(inc.event), impact: 'minor', message: message() }
    pubOpen = true
  }
  const pageIncidents = $derived(pages.find((p) => p.name === pub.page)?.incidents ?? [])
  async function publish(ev) {
    ev.preventDefault()
    publishing = true
    try {
      const r = await api.publishPostmortem(id, pub.incident ? { page: pub.page, incident: pub.incident, message: pub.message } : pub)
      pm = r.postmortem
      pubOpen = false
      toast(`Published to ${pub.page}`)
      load()
    } catch (e) { toast(e.message, 'bad') } finally { publishing = false }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.incidents()} class="hover:text-ink">Incidents</a><Icon name="chevron" class="size-3 text-faint" /><span class="mono text-ink">{id.replace('--', '/')}</span>
  </nav>
  {#if error && inc}<ErrorState error={error} retry={load} what="the incident" compact class="mt-4" />{/if}
  {#if error?.status === 404 && !inc}
    <EmptyState icon="search" title="No incident {id.replace('--', '/')}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.incidents()}>Incidents</a>{/snippet}</EmptyState>
  {:else if error && !inc}
    <ErrorState {error} retry={load} what="the incident" class="mt-6" />
  {:else if !inc}
    <Skeleton rows={3} class="mt-6" />
  {:else}
    <div class="mt-3 flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[24px] font-semibold tracking-tight">
          <span class="size-3 shrink-0 rounded-full {st === 'open' ? 'bg-bad animate-ping-soft' : st === 'acknowledged' ? 'bg-warn' : 'bg-ok'}" aria-hidden="true"></span>
          {evTitle(inc.event)}{#if inc.name}<span class="mono text-[18px] font-normal text-muted">{inc.name.replaceAll('--', '/')}</span>{/if}
        </h1>
        <p class="mt-1 text-[13px] text-muted">
          {inc.project} · started {when(inc.started)} ({ago(inc.started)}) · {st}{#if inc.acked_by}{' '}by {inc.acked_by}{/if}{#if inc.resolved}{' '}· resolved {when(inc.resolved)}{/if}
          {#if inc.source} · from {inc.source.replace('--', '/')}{/if}{#if inc.severity}{' '}· {inc.severity}{/if}{#if /^https?:\/\//i.test(inc.url ?? '')}{' '}· <a class="text-accent hover:underline" href={inc.url} target="_blank" rel="noopener noreferrer">source</a>{/if}
        </p>
      </div>
      {#if st !== 'resolved' && can.deploy(inc.project)}
        <div class="flex shrink-0 gap-1.5 max-sm:w-full">
          {#if st === 'open'}<button type="button" class="btn-primary h-9 max-sm:h-11 max-sm:flex-1" disabled={busy} onclick={() => act('ack')}><Icon name="check" class="size-3.5" />Acknowledge</button>{/if}
          <button type="button" class="btn-outline h-9 max-sm:h-11 max-sm:flex-1" disabled={busy} onclick={() => act('resolve')}>Resolve</button>
        </div>
      {/if}
    </div>
    <pre class="card mt-4 whitespace-pre-wrap px-5 py-3.5 text-[12.5px] text-muted">{inc.detail}</pre>
    {#if inc.runbook}<p class="mt-2 text-[13px]"><RunbookLink href={inc.runbook} label="Open the runbook" /></p>{/if}

    <div class="mt-6 grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]">
      <section aria-labelledby="tl-h">
        <h2 id="tl-h" class="text-[15px] font-semibold">Timeline</h2>
        <div class="card mt-3 px-5 py-4">
          <ol class="relative space-y-3 border-l border-line pl-5">
            {#each inc.log ?? [] as n, i (i)}
              <li class="relative text-[12.5px]">
                <span class="absolute -left-[27px] top-0.5 flex size-3.5 items-center justify-center rounded-full bg-surface {kindTone[n.kind] ?? 'text-faint'}"><Icon name={kindIcon[n.kind] ?? 'clock'} class="size-3" /></span>
                <p class="text-faint tabular-nums">{when(n.time)}{#if n.by}{' '}· {n.by}{/if}{#if n.kind === 'page' && n.level}{' '}· level {n.level}{/if}</p>
                {#if n.kind === 'note'}
                  <p class="mt-0.5 whitespace-pre-wrap rounded-lg bg-surface-2 px-2.5 py-1.5 text-ink">{n.text}</p>
                {:else}
                  <p class="mt-0.5 {n.kind === 'page' && n.result && n.result !== 'sent' ? 'text-bad' : 'text-muted'}">{n.kind === 'page' ? pageLine(n) : n.text}</p>
                {/if}
              </li>
              {#if i === 0 && inc.log_dropped}<li class="text-[12px] italic text-faint">{inc.log_dropped} older entries dropped</li>{/if}
            {/each}
          </ol>
          {#if can.deploy(inc.project)}
            <form class="mt-4 grid gap-2" onsubmit={addNote}>
              <label for="in-note" class="text-[12.5px] font-medium">Add a note</label>
              <textarea id="in-note" class="input min-h-16 text-[13px]" maxlength="2000" bind:value={note} placeholder="What you found, what you tried…"></textarea>
              <div><button type="submit" class="btn-outline h-8 text-[12.5px]" disabled={noting || !note.trim()}>{noting ? 'Adding…' : 'Add note'}</button></div>
            </form>
          {/if}
        </div>
      </section>

      <section aria-labelledby="pm-h">
        <div class="flex flex-wrap items-center gap-2">
          <h2 id="pm-h" class="text-[15px] font-semibold">Postmortem</h2>
          {#if pm}<span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {pm.status === 'published' ? 'bg-ok/15 text-ok' : 'bg-surface-2 text-muted'}">{pm.status}</span>{/if}
          {#if can.admin(inc.project) && !editing}
            <div class="ml-auto flex gap-1.5">
              {#if pm}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (delOpen = true)}>Delete</button>
                <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={openPublish} disabled={!pm.summary}><Icon name="globe" class="size-3.5" />Publish to status page</button>
              {/if}
              <button type="button" class="btn-primary h-8 text-[12.5px]" onclick={edit}>{pm ? 'Edit' : 'Write postmortem'}</button>
            </div>
          {/if}
        </div>
        {#if editing}
          <form class="card mt-3 grid gap-4 px-5 py-4" onsubmit={savePM}>
            <Field label="Summary" id="pm-summary" hint="Markdown: headings, lists, **bold**, *italics*, `code`, [links](https://…).">
              <textarea id="pm-summary" class="input min-h-24 text-[13px]" bind:value={f.summary}></textarea>
            </Field>
            <Field label="Impact" id="pm-impact" optional><textarea id="pm-impact" class="input min-h-16 text-[13px]" bind:value={f.impact}></textarea></Field>
            <Field label="Root cause" id="pm-root" optional><textarea id="pm-root" class="input min-h-20 text-[13px]" bind:value={f.root_cause}></textarea></Field>
            <fieldset class="grid gap-2">
              <legend class="mb-1.5 text-[13px] font-medium">Action items</legend>
              {#each f.action_items as a, i (i)}
                <div class="flex items-center gap-2">
                  <input type="checkbox" bind:checked={a.done} aria-label="Done" />
                  <input class="input h-8 min-w-0 flex-1 text-[13px]" bind:value={a.text} placeholder="What to do" aria-label="Action item {i + 1}" maxlength="300" />
                  <input class="input mono h-8 w-32 text-[12.5px]" bind:value={a.owner} placeholder="owner" aria-label="Owner of item {i + 1}" maxlength="64" />
                  <button type="button" class="btn-ghost h-8 px-2" aria-label="Remove item {i + 1}" onclick={() => f.action_items.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
                </div>
              {/each}
              <div><button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => f.action_items.push({ text: '', owner: '', done: false })}><Icon name="plus" class="size-3" />Add item</button></div>
            </fieldset>
            <Field label="Status" id="pm-status">
              <select id="pm-status" class="input w-auto" bind:value={f.status}><option value="draft">Draft</option><option value="published">Published</option></select>
            </Field>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn-ghost" onclick={() => (editing = false)}>Cancel</button>
              <button type="submit" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
            </div>
          </form>
        {:else if pm === undefined}
          <div class="mt-3 h-24 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
        {:else if !pm}
          <p class="card mt-3 px-5 py-4 text-[13px] text-muted">No postmortem yet.{#if !can.admin(inc.project)}{' '}The project's admins write it.{/if}</p>
        {:else}
          <div class="card mt-3 grid gap-4 px-5 py-4">
            {#each [['Summary', pm.summary], ['Impact', pm.impact], ['Root cause', pm.root_cause]] as [t, v] (t)}
              {#if v}<div><h3 class="text-[12px] font-semibold uppercase tracking-wide text-faint">{t}</h3><Markdown text={v} class="mt-1" /></div>{/if}
            {/each}
            {#if pm.action_items?.length}
              <div>
                <h3 class="text-[12px] font-semibold uppercase tracking-wide text-faint">Action items</h3>
                <ul class="mt-1.5 space-y-1">
                  {#each pm.action_items as a, i (i)}
                    <li class="flex items-start gap-2 text-[13px]">
                      <input type="checkbox" class="mt-1" checked={a.done} disabled={!can.admin(inc.project)} onchange={() => toggleDone(i)} aria-label="Done: {a.text}" />
                      <span class="{a.done ? 'text-faint line-through' : ''}">{a.text}{#if a.owner}<span class="mono text-[12px] text-muted"> · {a.owner}</span>{/if}</span>
                    </li>
                  {/each}
                </ul>
              </div>
            {/if}
            <p class="text-[12px] text-faint">by {pm.author}, {ago(pm.updated)}{#if pm.published}{' '}· published to <a class="text-accent hover:underline" href={href.statusPage(pm.published.page)}>{pm.published.page}</a> by {pm.published.by} {ago(pm.published.update)}{/if}</p>
          </div>
        {/if}
      </section>
    </div>
  {/if}
</div>

<Modal bind:open={pubOpen} title="Publish to a status page">
  <form id="pub-form" class="grid gap-4" onsubmit={publish} novalidate>
    {#if !pages.length}
      <p class="text-[13px] text-muted">Project {inc?.project} has no status page. Make one on the <a class="text-accent hover:underline" href={href.uptime()}>Uptime</a> page first.</p>
    {:else}
      <p class="text-[13px] text-muted">Status pages show plain text: the postmortem in short, which you can edit here. Publishing again to the same incident rewrites this update.</p>
      <Field label="Status page" id="pub-page">
        <select id="pub-page" class="input" bind:value={pub.page} onchange={() => (pub.incident = '')}>{#each pages as p (p.name)}<option value={p.name}>{p.title} ({p.name})</option>{/each}</select>
      </Field>
      <Field label="Incident on the page" id="pub-inc">
        <select id="pub-inc" class="input" bind:value={pub.incident}>
          <option value="">A new incident (resolved)</option>
          {#each pageIncidents as x (x.id)}<option value={x.id}>{x.title} · {x.status}</option>{/each}
        </select>
      </Field>
      {#if !pub.incident}
        <div class="grid gap-4 sm:grid-cols-[1fr_auto]">
          <Field label="Title" id="pub-title"><input id="pub-title" class="input" maxlength="100" bind:value={pub.title} /></Field>
          <Field label="Impact" id="pub-impact"><select id="pub-impact" class="input" bind:value={pub.impact}><option value="minor">Minor</option><option value="major">Major</option></select></Field>
        </div>
      {/if}
      <Field label="Text" id="pub-msg" hint="{pub.message.length} / 2000">
        <textarea id="pub-msg" class="input min-h-40 text-[13px]" maxlength="2000" bind:value={pub.message}></textarea>
      </Field>
    {/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (pubOpen = false)}>Cancel</button>
    <button type="submit" form="pub-form" class="btn-primary" disabled={publishing || !pages.length || !pub.page}>{publishing ? 'Publishing…' : 'Publish'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete the postmortem?">
  {#snippet children()}<p>The postmortem is removed; what it published to a status page stays there. The incident is cleaned up 90 days after it was resolved.</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Keep it</button>
    <button type="button" class="btn-danger" onclick={deletePM}>Delete</button>
  {/snippet}
</Modal>
