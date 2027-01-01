<script>
  // A status page: its settings (title, domain, components) and incidents.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Choice from '../components/form/Choice.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import { when, toLocalInput, fromLocalInput } from '../lib/oncall.js'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import StatusBranding from '../components/StatusBranding.svelte'
  import Copy from '../components/Copy.svelte'
  import { checkStatus, incidentStatuses, impacts, impactTone, cap, brandingForm, brandingBody } from '../lib/uptime.js'

  let { name } = $props()
  let page = $state(null)
  let checks = $state([])
  let error = $state(null)
  let f = $state(null) // settings being edited
  async function load() {
    try {
      const [p, cs] = await Promise.all([api.statusPage(name), api.checks()])
      page = p
      checks = cs.filter((c) => c.project === p.project)
      if (can.deploy(p.project)) api.statusSubscribers(name).then((x) => (subs = x)).catch(() => {})
      loadFeedToken(p)
      f ??= settingsOf(p)
      error = null
    } catch (e) { error = e }
  }
  load()
  const settingsOf = (p) => ({ title: p.title, description: p.description ?? '', domain: p.domain ?? '', components: p.components.map((c) => ({ ...c })),
    subscriptions: { email: !!p.subscriptions?.email, via: p.subscriptions?.via ?? '' }, branding: brandingForm(p.branding),
    embed: (p.embed_origins ?? []).join('\n'),
    access: p.access || 'public', password: '', signTeams: [...(p.sign_in?.teams ?? [])], signUsers: [...(p.sign_in?.users ?? [])] })
  const accessOptions = [
    { value: 'public', title: 'Public', sub: 'Anyone with the address', icon: 'globe' },
    { value: 'password', title: 'Password', sub: 'One shared password; a cookie for 7 days', icon: 'key' },
    { value: 'sign_in', title: 'Project sign-in', sub: 'flotila users who may view the project', icon: 'users' },
  ]
  const isPrivate = (p) => !!p?.access && p.access !== 'public'
  // A private page's feed token: feeds, JSON, the widget and the badge take it as ?token=.
  let feedTok = $state(null)
  function loadFeedToken(p) {
    if (!isPrivate(p) || !can.deploy(p.project)) { feedTok = null; return }
    api.statusFeedToken(name).then((t) => (feedTok = t)).catch(() => (feedTok = null))
  }
  async function rotateFeedToken() {
    busy = 'tok'
    try { feedTok = await api.rotateStatusFeedToken(name); toast('New feed token: the old links stop working') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  let brandSrcs = $state({}) // hash → data URL of the images uploaded here (the preview)
  // Email channels for the subscriptions (the list is for admins; others type the name).
  let mailChannels = $state([])
  api.notifications().then((n) => (mailChannels = n.channels.filter((c) => c.kind === 'email').map((c) => c.name))).catch(() => {})
  const dirty = $derived(page && f && JSON.stringify(f) !== JSON.stringify(settingsOf(page)))
  const publicURL = $derived(page ? (page.domain ? `https://${page.domain}/` : `${location.origin}/status/${page.name}`) : '')
  // Feeds and the widget: where to paste them (the page's public address).
  const pageBase = $derived(publicURL.replace(/\/$/, ''))
  const tq = $derived(isPrivate(page) && feedTok?.token ? `?token=${feedTok.token}` : '')
  const snippets = $derived(page ? [
    { label: 'Atom feed', text: `${pageBase}/feed.atom${tq}` },
    { label: 'RSS feed', text: `${pageBase}/feed.rss${tq}` },
    { label: 'JSON', text: `${pageBase}/status.json${tq}` },
    { label: 'Widget (iframe)', text: `<iframe src="${pageBase}/embed${tq}" title="${page.title} status" width="300" height="60" style="border:0"></iframe>` },
    ...(isPrivate(page) ? [] : [{ label: 'Badge (Markdown)', text: `[![status](${pageBase}/badge.svg)](${publicURL})` }]),
  ] : [])
  const checkOf = (id) => checks.find((c) => c.id === id)
  const unused = $derived(checks.filter((c) => !f?.components.some((x) => x.check === c.id)))

  let saving = $state(false)
  async function save(ev) {
    ev.preventDefault()
    saving = true
    try {
      page = await api.putStatusPage(name, { project: page.project, title: f.title, description: f.description, domain: f.domain.trim(), components: f.components,
        subscriptions: f.subscriptions.email ? { email: true, via: f.subscriptions.via.trim() } : undefined, branding: brandingBody(f.branding),
        embed_origins: f.embed.split(/[\s,]+/).filter(Boolean), access: f.access,
        ...(f.access === 'password' && f.password ? { password: f.password } : {}),
        ...(f.access === 'sign_in' && (f.signTeams.length || f.signUsers.length) ? { sign_in: { teams: f.signTeams, users: f.signUsers } } : {}) })
      loadFeedToken(page)
      for (const k of ['logo', 'favicon']) if (f.branding[k].data && page.branding?.[k]?.hash) brandSrcs[page.branding[k].hash] = f.branding[k].data
      f = settingsOf(page)
      toast('Saved')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  function addComponent(id) {
    const c = checkOf(id)
    if (c) f.components.push({ name: cap(c.name.replace(/-/g, ' ')), check: c.id })
  }
  function move(i, d) {
    const [x] = f.components.splice(i, 1)
    f.components.splice(i + d, 0, x)
  }

  // Incidents.
  let incOpen = $state(false)
  let inc = $state({ title: '', impact: 'minor', status: 'investigating', components: [], message: '' })
  let incTried = $state(false)
  let busy = $state('')
  function newIncident() {
    inc = { title: '', impact: 'minor', status: 'investigating', components: [], message: '' }
    incTried = false
    incOpen = true
  }
  async function createIncident(ev) {
    ev.preventDefault()
    incTried = true
    if (!inc.title.trim() || !inc.message.trim()) return
    busy = 'new'
    try { page = await api.createIncident(name, inc); incOpen = false; toast('Incident posted') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  let upd = $state({}) // incident id → { status, message }
  $effect(() => {
    for (const i of page?.incidents ?? []) if (!upd[i.id]) upd[i.id] = { status: i.status, message: '' }
  })
  async function postUpdate(i) {
    const u = upd[i.id]
    if (!u?.message.trim()) return
    busy = i.id
    try { page = await api.updateIncident(name, i.id, u); delete upd[i.id]; toast(u.status === 'resolved' ? 'Resolved' : 'Update posted') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  let delInc = $state(null)
  let delIncOpen = $state(false)
  async function removeIncident() {
    busy = 'del-inc'
    try { page = await api.deleteIncident(name, delInc.id); toast('Incident deleted') }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delIncOpen = false }
  }
  // Maintenance windows.
  let mtOpen = $state(false)
  let mt = $state(null)
  let mtTried = $state(false)
  function newMaintenance() {
    const start = new Date(Date.now() + 864e5)
    start.setMinutes(0, 0, 0)
    mt = { title: '', message: '', components: [], from: toLocalInput(start.toISOString()), until: toLocalInput(new Date(start.getTime() + 2 * 3600e3).toISOString()) }
    mtTried = false
    mtOpen = true
  }
  async function createMaintenance(ev) {
    ev.preventDefault()
    mtTried = true
    if (!mt.title.trim() || !mt.from || !mt.until || mt.until <= mt.from) return
    busy = 'mt'
    try {
      page = await api.createMaintenance(name, { ...mt, from: fromLocalInput(mt.from), until: fromLocalInput(mt.until) })
      mtOpen = false
      toast('Maintenance scheduled')
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function cancelMaintenance(m) {
    busy = 'mt-' + m.id
    try { page = await api.deleteMaintenance(name, m.id); toast(Date.parse(m.from) <= Date.now() ? 'Maintenance ended' : 'Maintenance cancelled') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const mtState = (m) => (Date.parse(m.until) <= Date.now() ? 'ended' : Date.parse(m.from) <= Date.now() ? 'in progress' : 'scheduled')
  const mtTone = { ended: 'bg-surface-2 text-faint', 'in progress': 'bg-warn/10 text-warn', scheduled: 'bg-accent/10 text-accent' }

  // Subscribers.
  let subs = $state(null)
  let newSub = $state('')
  let secret = $state(null) // { url, secret } once, after adding a webhook
  let secretOpen = $state(false)
  async function addSubscriber(ev) {
    ev.preventDefault()
    const v = newSub.trim()
    if (!v) return
    busy = 'sub'
    try {
      const r = await api.addStatusSubscriber(name, /^https?:\/\//.test(v) ? { webhook: v } : { email: v })
      if (r.secret) { secret = { url: r.subscriber.url, secret: r.secret }; secretOpen = true }
      else toast(r.subscriber.confirmed ? 'Already subscribed' : `Confirmation sent to ${r.subscriber.email}`)
      newSub = ''
      subs = await api.statusSubscribers(name)
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function removeSubscriber(x) {
    busy = 'sub-' + x.id
    try { await api.deleteStatusSubscriber(name, x.id); subs = subs.filter((y) => y.id !== x.id); toast('Removed') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }

  let delOpen = $state(false)
  async function removePage() {
    busy = 'delete'
    try { await api.deleteStatusPage(name); toast(`Deleted ${name}`); go(href.uptime()) }
    catch (e) { toast(e.message, 'bad'); delOpen = false } finally { busy = '' }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.uptime()} class="hover:text-ink">Uptime</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">{page?.title ?? name}</span>
  </nav>
  {#if error && page}<ErrorState error={error} retry={load} what="the status page" compact class="mt-4" />{/if}
  {#if error?.status === 404 && !page}
    <EmptyState icon="search" title="No status page {name}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.uptime()}>Uptime</a>{/snippet}</EmptyState>
  {:else if error && !page}
    <ErrorState {error} retry={load} what="the status page" class="mt-6" />
  {:else if !page || !f}
    <Skeleton rows={3} class="mt-6" />
  {:else}
    <div class="mt-3 flex flex-wrap items-end gap-3">
      <div class="row-text">
        <h1 class="text-[26px] font-semibold tracking-tight">{page.title}{#if isPrivate(page)}<span class="ml-3 inline-flex items-center gap-1 rounded-full bg-surface-2 px-2.5 py-0.5 align-middle text-[12px] font-medium text-muted"><Icon name="lock" class="size-3" />{page.access === 'password' ? 'Password' : 'Project sign-in'}</span>{/if}</h1>
        <a href={publicURL} target="_blank" rel="noopener" class="mono mt-1 inline-flex max-w-full items-center gap-1 text-[12.5px] text-muted hover:text-accent"><span class="min-w-0 [overflow-wrap:anywhere]">{publicURL}</span><Icon name="external" class="size-3 shrink-0" /></a>
        {#if page.domain}<p class="text-[12px] text-faint">also at <span class="mono">{location.origin}/status/{page.name}</span></p>{/if}
      </div>
      {#if can.deploy(page?.project)}
        <button type="button" class="btn-outline" onclick={newMaintenance}><Icon name="clock" class="size-3.5" />Schedule maintenance</button>
        <button type="button" class="btn-primary" onclick={newIncident}><Icon name="alert" class="size-3.5" />Report incident</button>
        <button type="button" class="btn-ghost text-bad" onclick={() => (delOpen = true)} aria-label="Delete status page"><Icon name="x" class="size-4" /></button>
      {/if}
    </div>

    <section class="mt-6" aria-labelledby="inc-h">
      <h2 id="inc-h" class="text-[15px] font-semibold">Incidents</h2>
      <ul class="mt-3 space-y-3">
        {#each page.incidents as i (i.id)}
          {@const u = can.deploy(page?.project) ? upd[i.id] : null}
          <li class="card p-5">
            <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
              <h3 class="text-[14.5px] font-semibold">{i.title}</h3>
              <span class="text-[11.5px] font-semibold uppercase tracking-wide {impactTone[i.impact]}">{i.impact}</span>
              <span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {i.status === 'resolved' ? 'bg-ok/10 text-ok' : 'bg-warn/10 text-warn'}">{cap(i.status)}</span>
              {#if i.components?.length}<span class="text-[12px] text-faint">{i.components.join(', ')}</span>{/if}
              {#if can.deploy(page?.project)}<button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px] text-faint" onclick={() => { delInc = i; delIncOpen = true }}>Delete</button>{/if}
            </div>
            <ol class="mt-3 space-y-2 border-l border-line pl-4">
              {#each i.updates as up, k (k)}
                <li class="text-[13px]">
                  <p><b class="font-semibold">{cap(up.status)}</b> <span class="text-[12px] text-faint" title={new Date(up.time).toLocaleString()}>{ago(up.time)}{up.by ? ` · ${up.by}` : ''}</span></p>
                  <p class="whitespace-pre-line text-muted">{up.message}</p>
                </li>
              {/each}
            </ol>
            {#if u}
              <form class="mt-4 flex flex-wrap items-start gap-2" onsubmit={(e) => { e.preventDefault(); postUpdate(i) }}>
                <label class="sr-only" for="u-st-{i.id}">Status</label>
                <select id="u-st-{i.id}" class="input w-40" bind:value={u.status}>
                  {#each incidentStatuses as s (s)}<option value={s}>{cap(s)}</option>{/each}
                </select>
                <label class="sr-only" for="u-msg-{i.id}">Update</label>
                <input id="u-msg-{i.id}" class="input min-w-48 flex-1" bind:value={u.message} maxlength="2000" placeholder={i.status === 'resolved' ? 'Reopen with an update…' : 'Post an update…'} />
                <button type="submit" class="btn-outline" disabled={busy === i.id || !u.message.trim()}>Post</button>
              </form>
            {/if}
          </li>
        {:else}
          <li class="card px-5 py-4 text-[13px] text-faint">No incidents. The page says all systems are operational while its checks are up.</li>
        {/each}
      </ul>
    </section>

    {#if page.maintenance?.length}
      <section class="mt-8" aria-labelledby="mt-h">
        <h2 id="mt-h" class="text-[15px] font-semibold">Maintenance</h2>
        <p class="mt-1 text-[12.5px] text-muted">During a window its components show <b>Maintenance</b> and their checks do not run, count or alert.</p>
        <ul class="card mt-3 divide-y divide-line">
          {#each page.maintenance as m (m.id)}
            {@const st = mtState(m)}
            <li class="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-5 py-3">
              <span class="text-[14px] font-semibold">{m.title}</span>
              <span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {mtTone[st]}">{st}</span>
              <span class="text-[12.5px] text-muted">{when(m.from)} – {when(m.until)}</span>
              <span class="text-[12px] text-faint">{m.components?.length ? m.components.join(', ') : 'all components'}</span>
              {#if can.deploy(page?.project) && st !== 'ended'}
                <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px] text-faint" disabled={busy === 'mt-' + m.id} onclick={() => cancelMaintenance(m)}>{st === 'scheduled' ? 'Cancel' : 'End now'}</button>
              {/if}
              {#if m.message}<p class="w-full whitespace-pre-line text-[13px] text-muted">{m.message}</p>{/if}
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    {#if subs}
      <section class="mt-8" aria-labelledby="sub-h">
        <h2 id="sub-h" class="text-[15px] font-semibold">Subscribers <span class="font-normal text-faint">· {subs.filter((x) => x.confirmed).length} confirmed</span></h2>
        <p class="mt-1 text-[12.5px] text-muted">Told about incidents, components going down and back up, and maintenance. Emails confirm by a link first{page.subscriptions?.email ? '; visitors subscribe on the page' : ''}. Webhooks are signed like outgoing webhooks.</p>
        <ul class="card mt-3 divide-y divide-line">
          {#each subs as x (x.id)}
            <li class="flex items-center gap-3 px-5 py-2.5 text-[13px]">
              <Icon name={x.kind === 'webhook' ? 'code' : 'bell'} class="size-3.5 text-faint" />
              <span class="mono min-w-0 flex-1 truncate">{x.email ?? x.url}</span>
              {#if !x.confirmed}<span class="rounded-full bg-warn/10 px-2 py-0.5 text-[11.5px] font-medium text-warn">pending</span>{/if}
              <span class="text-[12px] text-faint" title={new Date(x.created).toLocaleString()}>{ago(x.created)}{x.by ? ` · ${x.by}` : ''}</span>
              <button type="button" class="btn-ghost size-7 px-0" aria-label="Remove {x.email ?? x.url}" disabled={busy === 'sub-' + x.id} onclick={() => removeSubscriber(x)}><Icon name="x" class="size-3.5" /></button>
            </li>
          {:else}
            <li class="px-5 py-3 text-[13px] text-faint">No subscribers yet.</li>
          {/each}
        </ul>
        <form class="mt-2 flex flex-wrap gap-2" onsubmit={addSubscriber}>
          <label class="sr-only" for="sub-new">Email or webhook URL</label>
          <input id="sub-new" class="input mono min-w-64 flex-1" bind:value={newSub} placeholder="ops@example.com or https://hooks.example.com/status" autocomplete="off" />
          <button type="submit" class="btn-outline" disabled={busy === 'sub' || !newSub.trim()}>Add</button>
        </form>
      </section>
    {/if}

    {#if can.deploy(page?.project)}
      <form class="card mt-8 grid gap-5 p-5" onsubmit={save} aria-labelledby="set-h">
        <h2 id="set-h" class="text-[15px] font-semibold">Page</h2>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Title" id="s-title"><input id="s-title" class="input" bind:value={f.title} maxlength="100" required /></Field>
          <Field label="Own domain" id="s-domain" optional hint="Point its DNS at the edge; the edge serves the page there with its own certificate.">
            <input id="s-domain" class="input mono" bind:value={f.domain} placeholder="status.example.com" autocomplete="off" />
          </Field>
        </div>
        <Field label="Description" id="s-desc" optional>
          <textarea id="s-desc" class="input min-h-16" bind:value={f.description} maxlength="2000"></textarea>
        </Field>
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Components <span class="font-normal text-faint">· checks of {page.project}, under a public name</span></p>
          <ul class="divide-y divide-line rounded-xl border border-line">
            {#each f.components as comp, i (comp.check)}
              {@const c = checkOf(comp.check)}
              <li class="flex flex-wrap items-center gap-2 px-3 py-2">
                <span class="size-2 rounded-full {(checkStatus[c?.status] ?? checkStatus.pending).dot}"></span>
                <label class="sr-only" for="comp-{i}">Public name of {comp.check}</label>
                <input id="comp-{i}" class="input h-8 w-56" bind:value={comp.name} maxlength="100" />
                <span class="mono min-w-0 flex-1 truncate text-[12px] text-faint">{c?.name ?? comp.check}</span>
                {#if c?.cert?.expiring}<span class="chip !border-warn/40 !text-warn" title="TLS certificate expires {new Date(c.cert.not_after).toLocaleDateString()}">{c.cert.days_left < 0 ? 'cert expired' : `cert ${c.cert.days_left} d`}</span>{:else if c?.cert && !c.cert.valid && !c.ignore_tls}<span class="chip !border-bad/40 !text-bad" title={c.cert.error}>cert invalid</span>{/if}
                <button type="button" class="btn-ghost size-8 px-0" aria-label="Move up" disabled={i === 0} onclick={() => move(i, -1)}><Icon name="chevron" class="size-3.5 -rotate-90" /></button>
                <button type="button" class="btn-ghost size-8 px-0" aria-label="Move down" disabled={i === f.components.length - 1} onclick={() => move(i, 1)}><Icon name="chevron" class="size-3.5 rotate-90" /></button>
                <button type="button" class="btn-ghost size-8 px-0" aria-label="Remove {comp.name}" onclick={() => f.components.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
              </li>
            {:else}
              <li class="px-3 py-3 text-[13px] text-faint">No components: add the checks to show.</li>
            {/each}
          </ul>
          {#if unused.length}
            <label class="sr-only" for="add-comp">Add a check</label>
            <select id="add-comp" class="input mt-2 w-64" value="" onchange={(e) => { addComponent(e.currentTarget.value); e.currentTarget.value = '' }}>
              <option value="">Add a check…</option>
              {#each unused as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
            </select>
          {:else if !checks.length}
            <p class="mt-2 text-[12px] text-faint">{page.project} has no checks yet: <a class="text-accent hover:underline" href={href.uptime()}>add one</a>.</p>
          {/if}
        </div>
        <div class="grid gap-3">
          <p class="text-[13px] font-medium">Who can see it</p>
          <Choice bind:value={f.access} options={accessOptions} label="Who can see the page" />
          {#if f.access === 'password'}
            <Field label={page.access === 'password' ? 'New password' : 'Password'} id="s-pw" optional={page.access === 'password'}
              hint={page.access === 'password' ? 'Empty keeps the current one. A new password signs everyone out.' : '8 to 72 characters. Stored as a bcrypt hash; flotila never shows it again.'}>
              <input id="s-pw" type="password" class="input w-72" bind:value={f.password} minlength="8" maxlength="72" autocomplete="new-password" required={page.access !== 'password'} />
            </Field>
          {:else if f.access === 'sign_in'}
            <div class="grid gap-4 sm:grid-cols-2">
              <Field label="Teams" id="s-si-teams" optional hint="Empty lists: every user who may view {page.project}. Admins always pass.">
                <TagInput id="s-si-teams" bind:values={f.signTeams} placeholder="support" max={50} />
              </Field>
              <Field label="Users" id="s-si-users" optional>
                <TagInput id="s-si-users" bind:values={f.signUsers} placeholder="ana" max={50} />
              </Field>
            </div>
          {/if}
          {#if f.access !== 'public'}
            <p class="text-[12px] text-faint">Feeds, JSON and the widget take the page's feed token (under Feeds and embedding); badges of a private page show "private". Subscribers keep getting updates.</p>
          {/if}
        </div>
        <div class="grid gap-3">
          <div class="flex items-center gap-3">
            <Toggle id="s-subs" bind:checked={f.subscriptions.email} label="Email subscriptions" />
            <label for="s-subs" class="text-[13px]"><span class="font-medium">Email subscriptions</span> <span class="text-faint">· a form on the page; confirmed by a link</span></label>
          </div>
          {#if f.subscriptions.email}
            <Field label="Send through" id="s-via" hint="An email notification channel: its SMTP settings and sender send the messages, one per subscriber.">
              <input id="s-via" class="input mono w-64" bind:value={f.subscriptions.via} list="s-via-list" required autocomplete="off" />
              <datalist id="s-via-list">{#each mailChannels as c (c)}<option value={c}></option>{/each}</datalist>
            </Field>
          {/if}
        </div>
        <details class="group rounded-xl border border-line" open={!!page.branding}>
          <summary class="flex cursor-pointer list-none items-center gap-2 px-4 py-3 text-[13px] font-medium">
            <Icon name="chevron" class="size-3.5 text-faint transition-transform group-open:rotate-90" />Branding
            <span class="font-normal text-faint">· logo, favicon, colors, links and footer</span>
          </summary>
          <div class="border-t border-line p-4">
            <StatusBranding bind:value={f.branding} title={f.title} base={`${location.origin}/status/${page.name}`} srcs={brandSrcs} />
          </div>
        </details>
        <details class="group rounded-xl border border-line" open={!!page.embed_origins?.length}>
          <summary class="flex cursor-pointer list-none items-center gap-2 px-4 py-3 text-[13px] font-medium">
            <Icon name="chevron" class="size-3.5 text-faint transition-transform group-open:rotate-90" />Feeds and embedding
            <span class="font-normal text-faint">· Atom, RSS, JSON, a widget and a badge for other sites</span>
          </summary>
          <div class="grid gap-4 border-t border-line p-4">
            {#if isPrivate(page)}
              <div class="flex flex-wrap items-center gap-2 text-[12.5px] text-muted">
                <Icon name="lock" class="size-3.5" />
                <span class="flex-1">{feedTok ? 'Private page: these links carry its feed token. Anyone with a link reads the feed.' : 'Private page: the links need its feed token.'}</span>
                <button type="button" class="btn-outline h-8" onclick={rotateFeedToken} disabled={busy === 'tok'}><Icon name="rotate" class="size-3.5" />Rotate token</button>
              </div>
            {/if}
            <ul class="grid gap-1.5">
              {#each snippets as sn (sn.label)}
                <li class="flex items-center gap-2">
                  <span class="w-32 shrink-0 text-[12.5px] text-muted">{sn.label}</span>
                  <code class="mono min-w-0 flex-1 truncate rounded-md bg-surface-2 px-2 py-1 text-[12px]" title={sn.text}>{sn.text}</code>
                  <Copy text={sn.text} label="Copy {sn.label}" />
                </li>
              {/each}
            </ul>
            <Field label="Sites that may embed the widget" id="s-embed" optional
              hint="https origins, one per line (https://example.com, https://*.example.com), at most 10. Empty: the widget cannot be shown in a frame. On a public page feeds, JSON and the badge are public too.">
              <textarea id="s-embed" class="input mono min-h-16" bind:value={f.embed} placeholder="https://www.example.com"></textarea>
            </Field>
          </div>
        </details>
        <div class="flex justify-end gap-2">
          {#if dirty}<button type="button" class="btn-outline" onclick={() => (f = settingsOf(page))}>Discard</button>{/if}
          <button type="submit" class="btn-primary" disabled={!dirty || saving}>{saving ? 'Saving…' : 'Save page'}</button>
        </div>
      </form>
    {/if}
  {/if}
</div>

<Modal bind:open={incOpen} wide title="Report an incident">
  {#snippet children()}
    <form id="inc-form" class="grid gap-5 text-ink" onsubmit={createIncident} novalidate>
      <Field label="Title" id="i-title" error={incTried && !inc.title.trim() ? 'A title.' : ''} hint="e.g. Checkout is slow">
        <!-- svelte-ignore a11y_autofocus -->
        <input id="i-title" class="input" bind:value={inc.title} maxlength="100" autofocus />
      </Field>
      <div>
        <p class="mb-1.5 text-[13px] font-medium">Impact</p>
        <Choice bind:value={inc.impact} options={impacts} label="Impact" />
      </div>
      {#if page?.components.length}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Affected <span class="font-normal text-faint">optional</span></p>
          <div class="flex flex-wrap gap-2" role="group" aria-label="Affected components">
            {#each page.components as c (c.name)}
              {@const on = inc.components.includes(c.name)}
              <button type="button" aria-pressed={on} onclick={() => (inc.components = on ? inc.components.filter((x) => x !== c.name) : [...inc.components, c.name])}
                class="rounded-full border px-3 py-1.5 text-[12.5px] {on ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">{c.name}</button>
            {/each}
          </div>
        </div>
      {/if}
      <div class="grid gap-4 sm:grid-cols-[12rem_1fr]">
        <Field label="Status" id="i-status">
          <select id="i-status" class="input" bind:value={inc.status}>
            {#each incidentStatuses as s (s)}<option value={s}>{cap(s)}</option>{/each}
          </select>
        </Field>
        <Field label="Message" id="i-msg" error={incTried && !inc.message.trim() ? 'What your users should know.' : ''}>
          <textarea id="i-msg" class="input min-h-20" bind:value={inc.message} maxlength="2000"></textarea>
        </Field>
      </div>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (incOpen = false)}>Cancel</button>
    <button type="submit" form="inc-form" class="btn-primary" disabled={busy === 'new'}>Post incident</button>
  {/snippet}
</Modal>

<Modal bind:open={mtOpen} wide title="Schedule maintenance">
  {#snippet children()}
    {#if mt}
      <form id="mt-form" class="grid gap-5 text-ink" onsubmit={createMaintenance} novalidate>
        <Field label="Title" id="m-title" error={mtTried && !mt.title.trim() ? 'A title.' : ''} hint="e.g. Database upgrade">
          <!-- svelte-ignore a11y_autofocus -->
          <input id="m-title" class="input" bind:value={mt.title} maxlength="100" autofocus />
        </Field>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="From" id="m-from"><input id="m-from" type="datetime-local" class="input" bind:value={mt.from} /></Field>
          <Field label="Until" id="m-until" error={mtTried && mt.until <= mt.from ? 'After the start.' : ''}><input id="m-until" type="datetime-local" class="input" bind:value={mt.until} /></Field>
        </div>
        {#if page?.components.length}
          <div>
            <p class="mb-1.5 text-[13px] font-medium">Affected <span class="font-normal text-faint">none picked: all</span></p>
            <div class="flex flex-wrap gap-2" role="group" aria-label="Affected components">
              {#each page.components as c (c.name)}
                {@const on = mt.components.includes(c.name)}
                <button type="button" aria-pressed={on} onclick={() => (mt.components = on ? mt.components.filter((x) => x !== c.name) : [...mt.components, c.name])}
                  class="rounded-full border px-3 py-1.5 text-[12.5px] {on ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">{c.name}</button>
              {/each}
            </div>
          </div>
        {/if}
        <Field label="Message" id="m-msg" optional hint="What your users should expect.">
          <textarea id="m-msg" class="input min-h-20" bind:value={mt.message} maxlength="2000"></textarea>
        </Field>
        <p class="text-[12.5px] text-muted">Subscribers are told now, when it starts and when it ends. The checks of the affected components pause for the window.</p>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (mtOpen = false)}>Cancel</button>
    <button type="submit" form="mt-form" class="btn-primary" disabled={busy === 'mt'}>Schedule</button>
  {/snippet}
</Modal>

<Modal bind:open={secretOpen} title="Webhook added">
  {#snippet children()}
    <p>Messages to <span class="mono">{secret?.url}</span> carry <span class="mono">X-Flotila-Signature</span>, an HMAC-SHA256 with this secret. It is shown only now.</p>
    <p class="mono mt-3 break-all rounded-lg bg-surface-2 px-3 py-2 text-[12.5px]">{secret?.secret}</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (secretOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={delIncOpen} title="Delete {delInc?.title ?? ''}?">
  {#snippet children()}<p>The incident and its updates leave the page. To close it instead, post a <b>Resolved</b> update.</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delIncOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={removeIncident} disabled={busy === 'del-inc'}>Delete</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {page?.title ?? ''}?">
  {#snippet children()}<p>The public page goes away{page?.domain ? `, and the edge stops serving ${page.domain}` : ''}. Its checks stay.</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={removePage} disabled={busy === 'delete'}>Delete</button>
  {/snippet}
</Modal>
