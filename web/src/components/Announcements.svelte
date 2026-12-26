<script>
  // System → Announcements (cluster admins, #794): banners shown to users
  // on every page while active ("cluster maintenance Saturday 22:00"),
  // optionally on the sign-in page and sent to notification channels.
  // Node maintenance windows and upgrades can make one themselves.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Markdown from './Markdown.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toLocalInput, fromLocalInput } from '../lib/oncall.js'
  import { loadAnnouncements, levelTone } from '../lib/announcements.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let list = $state(null)
  let loadError = $state('')
  const load = () => api.announcements(true).then((l) => { list = l; loadError = '' }).catch((e) => (loadError = e))
  $effect(() => { load() })

  const stateOf = (a) => a.active ? 'active' : Date.parse(a.starts) > Date.now() ? 'scheduled' : 'ended'
  const stateTone = { active: 'bg-ok/10 text-ok', scheduled: 'bg-info/10 text-info', ended: 'bg-surface-2 text-muted' }
  const fmt = (t) => t ? new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' }) : ''
  const sourceText = (s) => s?.startsWith('node-maintenance:') ? 'node maintenance' : s?.startsWith('upgrade:') ? 'upgrade' : ''

  // ---- the create dialog ----
  let open = $state(false)
  let f = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  let preview = $state(false)
  let channels = $state([])
  const errs = $derived(!f ? {} : {
    ...(!f.title.trim() || f.title.trim().length > 120 || /[\r\n]/.test(f.title) ? { title: 'One line of 1-120 characters.' } : {}),
    ...(new TextEncoder().encode(f.body).length > 4096 ? { body: 'At most 4 KiB.' } : {}),
    ...(f.ends && !f.startNow && f.starts && Date.parse(fromLocalInput(f.ends)) <= Date.parse(fromLocalInput(f.starts)) ? { ends: 'After the start.' } : {}),
    ...(f.ends && Date.parse(fromLocalInput(f.ends)) <= Date.now() ? { ends: 'In the future.' } : {}),
    ...(f.audience === 'projects' && !f.projects.length ? { projects: 'Pick at least one project.' } : {}),
  })
  function create() {
    f = { title: '', body: '', level: 'info', startNow: true, starts: toLocalInput(new Date(Date.now() + 3600000).toISOString()), ends: '', audience: 'all', projects: [], dismissible: true, public: false, notify: false, channels: [] }
    tried = false; saveError = ''; preview = false; open = true
    api.notifications().then((n) => (channels = (n?.channels ?? []).map((x) => x.name))).catch(() => (channels = []))
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true; saveError = ''
    const body = { title: f.title.trim(), body: f.body.trim(), level: f.level, dismissible: f.dismissible }
    if (!f.startNow && f.starts) body.starts = fromLocalInput(f.starts)
    if (f.ends) body.ends = fromLocalInput(f.ends)
    if (f.audience === 'projects') body.projects = f.projects
    else body.public = f.public
    if (f.notify) { body.notify = true; body.channels = f.channels }
    try {
      await api.createAnnouncement(body)
      open = false
      toast(f.notify ? 'Announcement published and sent' : 'Announcement published')
      await load(); loadAnnouncements()
    } catch (err) { saveError = err.message } finally { saving = false }
  }

  let rm = $state(null)
  let rmOpen = $state(false)
  async function remove() {
    try { await api.deleteAnnouncement(rm.id); rmOpen = false; toast('Announcement removed'); await load(); loadAnnouncements() } catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-ann" id="announcements">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-ann" class="text-[18px] font-semibold tracking-tight">Announcements</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Banners on every page while they are active: planned maintenance, changes, incidents. For everyone or the users of some projects; public ones also on the sign-in page.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={create}><Icon name="plus" class="size-3.5" />New announcement</button>
  </div>
  {#if loadError}
    <ErrorState error={loadError} retry={() => load()} compact class="mt-4" />
  {:else if !list}
    <div class="mt-4 h-20 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else if !list.length}
    <p class="card mt-4 p-4 text-[13px] text-faint">No announcements. Node maintenance windows and upgrades on the Cluster page can announce themselves.</p>
  {:else}
    <ul class="card mt-4 divide-y divide-line">
      {#each list as a (a.id)}
        {@const st = stateOf(a)}
        {@const tone = levelTone[a.level] ?? levelTone.info}
        <li class="flex flex-wrap items-start gap-3 px-4 py-3 text-[13px]">
          <span class="mt-0.5 {tone.text}"><Icon name={tone.icon} class="size-4" /></span>
          <div class="min-w-0 flex-1">
            <p class="flex flex-wrap items-center gap-2"><span class="font-medium">{a.title}</span><span class="rounded-md px-1.5 py-0.5 text-[11px] {stateTone[st]}">{st}</span>{#if a.public}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted">sign-in page</span>{/if}{#if !a.dismissible}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted">not dismissible</span>{/if}</p>
            <p class="mt-0.5 text-[12px] text-faint">
              {a.level} · {a.projects?.length ? `projects ${a.projects.join(', ')}` : 'everyone'} · {fmt(a.starts)} → {a.ends ? fmt(a.ends) : 'until removed'}
              · by {a.by}{sourceText(a.source) ? ` (${sourceText(a.source)})` : ''}
            </p>
            {#if a.body}<Markdown text={a.body} class="mt-1.5 text-muted" />{/if}
          </div>
          <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px] text-bad" onclick={() => { rm = a; rmOpen = true }}>Remove<span class="sr-only"> {a.title}</span></button>
        </li>
      {/each}
    </ul>
  {/if}
</section>

<Modal bind:open wide title="New announcement">
  {#snippet children()}
    {#if f}
      <form id="ann-form" class="grid gap-4" onsubmit={save}>
        <Field label="Title" id="ann-title" error={tried ? errs.title : ''}>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="ann-title" class="input" maxlength="120" bind:value={f.title} placeholder="Cluster maintenance Saturday 22:00-23:00 UTC" autofocus />
        </Field>
        <Field label="Details" id="ann-body" optional error={tried ? errs.body : ''} hint="Markdown: **bold**, *italic*, `code`, lists and links (no HTML).">
          {#if preview}
            <div class="min-h-24 rounded-lg border border-line p-3">{#if f.body.trim()}<Markdown text={f.body} />{:else}<p class="text-[13px] text-faint">Nothing to preview.</p>{/if}</div>
          {:else}
            <textarea id="ann-body" class="input min-h-24 py-2" rows="4" bind:value={f.body} placeholder="Nodes restart one at a time; apps with one instance may be down for a minute."></textarea>
          {/if}
          <button type="button" class="mt-1 text-[12px] text-accent hover:underline" onclick={() => (preview = !preview)}>{preview ? 'Edit' : 'Preview'}</button>
        </Field>
        <fieldset class="grid gap-2">
          <legend class="label">Level</legend>
          <div class="flex flex-wrap gap-4 text-[13px] text-ink">
            {#each [['info', 'Info'], ['warning', 'Warning'], ['critical', 'Critical']] as [v, l] (v)}
              <label class="flex items-center gap-2"><input type="radio" name="ann-level" value={v} bind:group={f.level} />{l}</label>
            {/each}
          </div>
        </fieldset>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Shown from" id="ann-starts">
            <div class="flex items-center gap-3">
              <input id="ann-starts" type="datetime-local" class="input" bind:value={f.starts} disabled={f.startNow} />
              <label class="flex items-center gap-1.5 whitespace-nowrap text-[12.5px]"><input type="checkbox" bind:checked={f.startNow} />Now</label>
            </div>
          </Field>
          <Field label="Until" id="ann-ends" optional error={tried ? errs.ends : ''} hint="Empty: until removed.">
            <input id="ann-ends" type="datetime-local" class="input" bind:value={f.ends} />
          </Field>
        </div>
        <fieldset class="grid gap-2">
          <legend class="label">Who sees it</legend>
          <label class="flex items-center gap-2 text-[13px] text-ink"><input type="radio" name="ann-aud" value="all" bind:group={f.audience} />Everyone signed in</label>
          <label class="flex items-center gap-2 text-[13px] text-ink"><input type="radio" name="ann-aud" value="projects" bind:group={f.audience} />Users who see these projects</label>
          {#if f.audience === 'projects'}
            <div class="ml-6 flex flex-wrap gap-x-4 gap-y-1.5 text-[13px]">
              {#each fleet.projects as p (p.name)}
                <label class="flex items-center gap-1.5"><input type="checkbox" value={p.name} bind:group={f.projects} /><span class="mono">{p.name}</span></label>
              {:else}<span class="text-faint">No projects.</span>{/each}
            </div>
            {#if tried && errs.projects}<p class="ml-6 text-[12px] text-bad">{errs.projects}</p>{/if}
          {:else}
            <label class="ml-6 flex items-center gap-2 text-[13px] text-ink"><input type="checkbox" bind:checked={f.public} />Also on the sign-in page (title and details, to anyone)</label>
          {/if}
        </fieldset>
        <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={f.dismissible} /><span>Users can dismiss it<span class="block text-[12px] text-muted">Remembered per user on every browser and in the CLI, which prints new ones before a command.</span></span></label>
        <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={f.notify} /><span>Also send it to notification channels</span></label>
        {#if f.notify}
          <div class="ml-6 flex flex-wrap gap-x-4 gap-y-1.5 text-[13px]">
            {#each channels as c (c)}
              <label class="flex items-center gap-1.5"><input type="checkbox" value={c} bind:group={f.channels} /><span class="mono">{c}</span></label>
            {:else}<span class="text-faint">No channels set up.</span>{/each}
            {#if channels.length}<p class="basis-full text-[12px] text-muted">None picked: every channel.</p>{/if}
          </div>
        {/if}
        {#if saveError}<p role="alert" class="text-[12.5px] text-bad">{saveError}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="ann-form" class="btn-primary" disabled={saving}>{saving ? 'Publishing…' : 'Publish'}</button>
  {/snippet}
</Modal>

<Modal bind:open={rmOpen} title="Remove the announcement?">
  {#snippet children()}
    <p>“{rm?.title}” disappears from every page now.</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (rmOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Remove</button>
  {/snippet}
</Modal>
