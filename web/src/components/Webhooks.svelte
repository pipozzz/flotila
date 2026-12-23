<script>
  // Outgoing webhooks of a project (admin): its events as signed JSON POSTs,
  // in order, retried with backoff. The signing secret is shown once.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { eventGroups, eventLabel, eventTone } from '../lib/events.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  let hooks = $state(null)
  let loadError = $state('')
  async function load() {
    try { hooks = await api.webhooks(project); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { project; load() })

  const nameRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.isNew && (!nameRe.test(ed.name) || ed.name.length > 31)) e.name = 'Lowercase letters, digits and single dashes, up to 31.'
    if (ed.isNew && hooks?.some((h) => h.name === ed.name)) e.name = 'A webhook with this name exists.'
    if (!/^https?:\/\/[^\s/]+\S*$/.test(ed.url.trim())) e.url = 'An http(s):// URL.'
    return e
  })
  function openNew() {
    ed = { isNew: true, name: '', url: '', all: true, events: [], paused: false, rotate: false }
    tried = false; open = true
  }
  function openEdit(h) {
    ed = { isNew: false, name: h.name, url: h.url, all: !h.events.length, events: [...h.events], paused: h.paused, rotate: false }
    tried = false; open = true
  }
  const toggle = (t) => (ed.events = ed.events.includes(t) ? ed.events.filter((x) => x !== t) : [...ed.events, t])

  let secret = $state(null) // { name, secret } right after create or rotate
  let secretOpen = $state(false)
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { url: ed.url.trim(), events: ed.all ? [] : ed.events, paused: ed.paused }
    if (ed.rotate) body.rotate_secret = true
    try {
      const r = await api.putWebhook(project, ed.name, body)
      toast(ed.isNew ? `Webhook ${ed.name} added` : `Saved ${ed.name}`)
      open = false
      if (r.secret) { secret = { name: ed.name, secret: r.secret }; secretOpen = true }
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let testing = $state('')
  async function test(h) {
    testing = h.name
    try {
      const d = await api.testWebhook(project, h.name)
      if (d.error) toast(`${h.name}: ${d.error}`, 'bad', 8000)
      else toast(`Test event delivered to ${h.name} (HTTP ${d.status}, ${d.duration_ms} ms)`)
      load()
    } catch (e) { toast(e.message, 'bad', 8000) } finally { testing = '' }
  }
  async function setPaused(h, paused) {
    try { await api.putWebhook(project, h.name, { paused }); toast(paused ? `Paused ${h.name}` : `Resumed ${h.name}`); load() }
    catch (e) { toast(e.message, 'bad') }
  }
  let shown = $state('') // webhook whose deliveries are open

  let delOpen = $state(false)
  let del = $state(null)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try { await api.deleteWebhook(project, del.name); toast(`Deleted ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }

  function hookState(h) {
    if (h.paused) return { label: 'Paused', tone: 'text-muted bg-surface-2' }
    if (h.failing && h.attempts) return { label: `Failing · next try ${until(h.next_attempt)}`, tone: 'text-bad bg-bad/10' }
    if (h.failing) return { label: 'Gave up on an event', tone: 'text-bad bg-bad/10' }
    if (!h.recent.length) return { label: 'Waiting for events', tone: 'text-muted bg-surface-2' }
    return { label: 'Delivering', tone: 'text-ok bg-ok/10' }
  }
  function until(t) {
    const s = (new Date(t) - Date.now()) / 1000
    if (!t || !(s > 30)) return 'soon'
    return s < 3600 ? `in ${Math.round(s / 60) || 1} min` : `in ${Math.round(s / 3600)} h`
  }
  const fullTime = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'medium' })
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-wh">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <div class="mr-auto min-w-0 flex-1 basis-72">
      <h2 id="h-wh" class="text-[15px] font-semibold">Webhooks</h2>
      <p class="text-[12.5px] text-muted">The project's <a class="text-accent hover:underline" href={href.events({ project })}>events</a> as signed JSON POSTs, in order, retried when the receiver fails.</p>
    </div>
    <button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />Add webhook</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  <ul class="divide-y divide-line" aria-busy={hooks === null}>
    {#if hooks === null}
      {#if !loadError}<li class="h-16 animate-pulse"></li>{/if}
    {:else}
      {#each hooks as h (h.id)}
        {@const st = hookState(h)}
        <li class="px-5 py-3">
          <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
            <div class="min-w-0 flex-1 basis-60">
              <p class="flex flex-wrap items-center gap-2 text-[14px] font-medium">{h.name}
                <span class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold {st.tone}">{st.label}</span></p>
              <p class="mono mt-0.5 truncate text-[12px] text-faint" title={h.url}>{h.url}</p>
            </div>
            <div class="flex min-w-0 basis-56 flex-wrap gap-1">
              {#if h.events.length}
                {#each h.events as t (t)}<span class="rounded-md px-1.5 py-0.5 text-[11.5px] font-medium {eventTone(t)}">{eventLabel(t)}</span>{/each}
              {:else}<span class="text-[12px] text-muted">All events</span>{/if}
            </div>
            <div class="ml-auto flex items-center gap-1">
              <button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={shown === h.name} onclick={() => (shown = shown === h.name ? '' : h.name)}><Icon name="list" class="size-3.5" />Deliveries</button>
              <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => test(h)} disabled={testing === h.name}><Icon name="play" class="size-3.5" />{testing === h.name ? 'Sending…' : 'Send test'}</button>
              <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => setPaused(h, !h.paused)}><Icon name={h.paused ? 'play' : 'pause'} class="size-3.5" />{h.paused ? 'Resume' : 'Pause'}</button>
              <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(h)}><Icon name="settings" class="size-3.5" />Edit</button>
              <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete {h.name}" title="Delete" onclick={() => { del = h; delOpen = true }}><Icon name="x" class="size-4" /></button>
            </div>
          </div>
          {#if shown === h.name}
            <div class="mt-3 overflow-x-auto rounded-lg border border-line">
              <table class="w-full text-left text-[12.5px]">
                <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
                  <tr><th class="px-3 py-1.5 font-medium">When</th><th class="px-3 py-1.5 font-medium">Event</th><th class="px-3 py-1.5 font-medium">Attempt</th><th class="px-3 py-1.5 font-medium">Result</th><th class="px-3 py-1.5 text-right font-medium">Time</th></tr>
                </thead>
                <tbody class="divide-y divide-line">
                  {#each h.recent as d, i (i)}
                    <tr>
                      <td class="whitespace-nowrap px-3 py-1.5 text-muted"><time datetime={d.time} title={fullTime(d.time)}>{ago(d.time)}</time></td>
                      <td class="px-3 py-1.5"><span class="mono">{d.test ? 'test' : `#${d.seq}`}</span> <span class="text-muted">{eventLabel(d.type)}</span></td>
                      <td class="px-3 py-1.5 text-muted">{d.attempt}</td>
                      <td class="px-3 py-1.5">
                        {#if d.error}<span class="text-bad">{d.error}</span>{#if d.gave_up}<span class="ml-1 rounded bg-bad/10 px-1 text-[11px] font-semibold text-bad">gave up</span>{/if}
                        {:else}<span class="mono rounded bg-ok/10 px-1 text-[11px] font-semibold text-ok">{d.status}</span>{/if}
                      </td>
                      <td class="mono px-3 py-1.5 text-right text-muted">{d.duration_ms} ms</td>
                    </tr>
                  {:else}
                    <tr><td colspan="5" class="px-3 py-4 text-center text-muted">No deliveries yet: events from now on are sent.</td></tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {/if}
        </li>
      {:else}
        <li class="px-5 py-6 text-center text-[13px] text-muted">No webhooks. Add one to tell CI, chat bots or your own services what happens in {project}.</li>
      {/each}
    {/if}
  </ul>
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add webhook' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="wh-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="wh-name" error={tried ? errs.name : ''} hint="For you, e.g. ci or audit-sink.">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="wh-name" class="input mono" bind:value={ed.name} placeholder="ci" autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <Field label="URL" id="wh-url" error={tried ? errs.url : ''} hint="Gets a POST with the event as JSON for each event.">
          <input id="wh-url" class="input mono" bind:value={ed.url} placeholder="https://example.com/hooks/flotila" autocomplete="off" aria-invalid={tried && !!errs.url} />
        </Field>
        <div>
          <div class="mb-1.5 flex items-center gap-3">
            <p class="text-[13px] font-medium">Events</p>
            <label class="flex items-center gap-2 text-[12.5px] text-muted"><input type="checkbox" bind:checked={ed.all} /> All, including types added later</label>
          </div>
          {#if !ed.all}
            {#each eventGroups as g (g.label)}
              <p class="mb-1 mt-2.5 text-[12px] text-muted">{g.label}</p>
              <div class="flex flex-wrap gap-1.5" role="group" aria-label={g.label}>
                {#each g.types as t (t)}
                  {@const on = ed.events.includes(t)}
                  <button type="button" aria-pressed={on} onclick={() => toggle(t)}
                    class="inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] transition-colors {on ? 'border-accent/50 bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">
                    <Icon name={on ? 'check' : 'plus'} class="size-3" />{eventLabel(t)}
                  </button>
                {/each}
              </div>
            {/each}
          {/if}
        </div>
        <div class="flex items-center gap-3">
          <Toggle bind:checked={ed.paused} id="wh-paused" label="Paused" />
          <label for="wh-paused" class="text-[13px]">Paused <span class="text-muted">(events wait and are sent on resume)</span></label>
        </div>
        {#if !ed.isNew}
          <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={ed.rotate} /> New signing secret <span class="text-muted">(the old one stops working at once)</span></label>
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="wh-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add webhook' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={secretOpen} title="Signing secret of {secret?.name ?? ''}">
  {#snippet children()}
    <p class="text-[13px] text-muted">Copy it now: it is not shown again. Each delivery carries <code class="mono">X-Flotila-Signature: t=…,v1=…</code>, an HMAC-SHA256 of <code class="mono">&lt;t&gt;.&lt;body&gt;</code> with this secret.</p>
    <div class="mt-3 flex items-center gap-2 rounded-lg border border-line bg-surface-2 px-3 py-2">
      <code class="mono min-w-0 flex-1 break-all text-[12.5px]">{secret?.secret}</code>
      <Copy text={secret?.secret ?? ''} label="Copy secret" />
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (secretOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  {#snippet children()}Nothing is sent to it any more; its delivery history goes too.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete webhook'}</button>
  {/snippet}
</Modal>
