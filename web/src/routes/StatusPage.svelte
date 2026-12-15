<script>
  // A status page: its settings (title, domain, components) and incidents.
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Choice from '../components/form/Choice.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { checkStatus, incidentStatuses, impacts, impactTone, cap } from '../lib/uptime.js'

  let { name } = $props()
  let page = $state(null)
  let checks = $state([])
  let error = $state('')
  let f = $state(null) // settings being edited
  async function load() {
    try {
      const [p, cs] = await Promise.all([api.statusPage(name), api.checks()])
      page = p
      checks = cs.filter((c) => c.project === p.project)
      f ??= settingsOf(p)
      error = ''
    } catch (e) { error = e.message }
  }
  load()
  const settingsOf = (p) => ({ title: p.title, description: p.description ?? '', domain: p.domain ?? '', components: p.components.map((c) => ({ ...c })) })
  const dirty = $derived(page && f && JSON.stringify(f) !== JSON.stringify(settingsOf(page)))
  const publicURL = $derived(page ? (page.domain ? `https://${page.domain}/` : `${location.origin}/status/${page.name}`) : '')
  const checkOf = (id) => checks.find((c) => c.id === id)
  const unused = $derived(checks.filter((c) => !f?.components.some((x) => x.check === c.id)))

  let saving = $state(false)
  async function save(ev) {
    ev.preventDefault()
    saving = true
    try {
      page = await api.putStatusPage(name, { project: page.project, title: f.title, description: f.description, domain: f.domain.trim(), components: f.components })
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
  {#if error && !page}
    <p role="alert" class="mt-6 text-[13px] text-bad">{error}</p>
  {:else if !page || !f}
    <div class="mt-6 h-40 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    <div class="mt-3 flex flex-wrap items-end gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="text-[26px] font-semibold tracking-tight">{page.title}</h1>
        <a href={publicURL} target="_blank" rel="noopener" class="mono mt-1 inline-flex items-center gap-1 text-[12.5px] text-muted hover:text-accent">{publicURL}<Icon name="external" class="size-3" /></a>
        {#if page.domain}<p class="text-[12px] text-faint">also at <span class="mono">{location.origin}/status/{page.name}</span></p>{/if}
      </div>
      {#if can.deploy(page?.project)}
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
