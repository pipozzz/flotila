<script>
  // An app's scheduled deploys: a change (a new image, env variables, any
  // PATCH body) or a redeploy applied at a time, as the person who
  // scheduled it; approvals and freezes apply when it runs. The list never
  // shows env values, only a summary.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toLocalInput, fromLocalInput, when } from '../lib/oncall.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, image = '', git = false, onchange = () => {} } = $props()
  let list = $state(null)
  let error = $state('')
  const load = () => api.scheduledDeploys(id).then((r) => { list = r; error = '' }).catch((e) => { error = e })
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 30000)
    return () => clearInterval(t)
  })

  const open = $derived((list ?? []).filter((d) => d.status === 'pending' || d.status === 'running'))
  const past = $derived((list ?? []).filter((d) => d.status !== 'pending' && d.status !== 'running').sort((a, b) => (b.finished || b.created).localeCompare(a.finished || a.created)).slice(0, 10))
  let showPast = $state(false)

  const tone = (d) => d.status === 'pending' ? (d.waiting ? 'bg-warn/10 text-warn' : 'bg-info/10 text-info') : d.status === 'running' ? 'bg-info/10 text-info'
    : d.status === 'done' ? (d.approval ? 'bg-warn/10 text-warn' : 'bg-ok/10 text-ok') : d.status === 'failed' ? 'bg-bad/10 text-bad' : 'bg-surface-2 text-muted'
  function inTime(t) {
    const m = Math.round((Date.parse(t) - Date.now()) / 60000)
    if (m <= 0) return 'due'
    if (m < 60) return `in ${m} min`
    if (m < 48 * 60) return `in ${Math.round(m / 60)} h`
    return `in ${Math.round(m / 1440)} days`
  }

  // ---- the dialog ----
  let dlgOpen = $state(false)
  let f = $state({ at: '', kind: 'image', image: '', env: '', json: '{\n  \n}', note: '' })
  let saving = $state(false)
  let formError = $state('')
  function schedule() {
    f = { at: toLocalInput(new Date(Date.now() + 3600000).toISOString()), kind: git ? 'redeploy' : 'image', image, env: '', json: '{\n  \n}', note: '' }
    formError = ''
    dlgOpen = true
  }
  // KEY=value sets a variable, -KEY removes it.
  function envPatch(text) {
    const env = {}
    for (const [i, raw] of text.split('\n').entries()) {
      const line = raw.trim()
      if (!line || line.startsWith('#')) continue
      if (line.startsWith('-')) { env[line.slice(1).trim()] = null; continue }
      const eq = line.indexOf('=')
      if (eq < 1) throw new Error(`line ${i + 1}: KEY=value, or -KEY to remove it`)
      env[line.slice(0, eq).trim()] = line.slice(eq + 1)
    }
    if (!Object.keys(env).length) throw new Error('No variables: KEY=value per line')
    return env
  }
  async function save(e) {
    e?.preventDefault()
    saving = true
    formError = ''
    try {
      const body = { at: fromLocalInput(f.at), note: f.note.trim() }
      if (f.kind === 'redeploy') body.redeploy = true
      else if (f.kind === 'image') body.patch = { image: f.image.trim() }
      else if (f.kind === 'env') body.patch = { env: envPatch(f.env) }
      else {
        try { body.patch = JSON.parse(f.json) } catch (err) { throw new Error('PATCH body: ' + err.message) }
      }
      const d = await api.scheduleDeploy(id, body)
      dlgOpen = false
      toast(`Scheduled for ${when(d.at)}: ${d.summary}`)
      await load()
      onchange()
    } catch (err) { formError = err.message } finally { saving = false }
  }

  let busy = $state('')
  async function cancel(d) {
    busy = d.id
    try {
      await api.cancelScheduledDeploy(id, d.id)
      toast(d.status === 'pending' ? 'Scheduled deploy cancelled' : 'Removed')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
</script>

<section class="card p-5" aria-labelledby="sched-h">
  <div class="flex flex-wrap items-start gap-2">
    <h2 id="sched-h" class="mr-auto text-[14px] font-semibold">Scheduled deploys</h2>
    {#if past.length}<button type="button" class="btn-ghost -mt-1 h-7 px-2 text-[12px]" aria-expanded={showPast} onclick={() => (showPast = !showPast)}>{showPast ? 'Hide' : 'Show'} past</button>{/if}
    {#if can.deploy(id)}<button type="button" class="btn-outline -mt-1 h-7 text-[12px]" onclick={schedule}><Icon name="clock" class="size-3.5" />Schedule</button>{/if}
  </div>
  <p class="mt-1 text-xs text-faint">A change or a redeploy at a time, sent as the person who scheduled it: approvals apply, and a freeze makes it wait.</p>
  {#if error}<ErrorState error={error} retry={() => load()} what="the scheduled deploys" compact class="mt-2" />{/if}
  <ul class="mt-3 divide-y divide-line rounded-lg border border-line" aria-busy={list === null}>
    {#if list === null}
      {#if error}<li class="px-3 py-2 text-[12.5px] text-faint">Not loaded.</li>{:else}<li class="h-10 animate-pulse bg-surface-2"></li>{/if}
    {:else}
      {#each [...open, ...(showPast ? past : [])] as d (d.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-[12.5px]">
          <span class="whitespace-nowrap font-medium text-ink">{when(d.at)}</span>
          {#if d.status === 'pending' && !d.waiting}<span class="text-faint">{inTime(d.at)}</span>{/if}
          <span class="mono min-w-0 truncate text-muted" title={d.summary}>{d.summary}</span>
          <span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {tone(d)}">{d.status === 'done' && d.approval ? 'waiting for approval' : d.status}</span>
          <span class="ml-auto text-faint">by {d.by}{d.note ? ` · ${d.note}` : ''}</span>
          {#if can.deploy(id) && d.status !== 'running'}
            <button type="button" class="btn-ghost h-7 px-2 text-[12px] hover:!text-bad" disabled={busy === d.id} aria-label={d.status === 'pending' ? `Cancel the deploy scheduled for ${when(d.at)}` : 'Remove the record'} onclick={() => cancel(d)}>
              {#if d.status === 'pending'}Cancel{:else}<Icon name="x" class="size-3.5" />{/if}
            </button>
          {/if}
          {#if d.waiting}<p class="w-full text-[11.5px] text-warn">{d.waiting} · tried {d.attempts}×, again within a minute</p>{/if}
          {#if d.error}<p class="w-full text-[11.5px] text-bad">{d.error}</p>{/if}
          {#if d.approval}<p class="w-full text-[11.5px] text-faint">Held in a protected environment as approval <span class="mono">{d.approval}</span></p>{/if}
          {#if d.finished}<p class="w-full text-[11.5px] text-faint">{d.status === 'cancelled' ? `cancelled by ${d.cancelled_by}` : d.status} {ago(d.finished)}</p>{/if}
        </li>
      {:else}
        <li class="px-3 py-2.5 text-[12.5px] text-faint">Nothing scheduled.</li>
      {/each}
    {/if}
  </ul>
</section>

<Modal bind:open={dlgOpen} title="Schedule a deploy" wide>
  {#snippet children()}
    <form id="sd-form" class="grid gap-4 text-ink" onsubmit={save}>
      <p class="text-[13px] text-muted">At this time flotila sends the change as a PATCH of the app in your name, with your role in the project then. In a protected environment it waits for an approval; during a freeze it waits for the window to end.</p>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="When" id="sd-at" hint="In your browser’s time, at most 30 days ahead.">
          <input id="sd-at" type="datetime-local" class="input" bind:value={f.at} required />
        </Field>
        <Field label="Change" id="sd-kind">
          <select id="sd-kind" class="input" bind:value={f.kind}>
            {#if !git}<option value="image">A new image</option>{/if}
            <option value="env">Env variables</option>
            <option value="redeploy">Redeploy (new instances)</option>
            <option value="json">Any change (PATCH body)</option>
          </select>
        </Field>
      </div>
      {#if f.kind === 'image'}
        <Field label="Image" id="sd-image">
          <input id="sd-image" class="input mono" bind:value={f.image} placeholder="ghcr.io/acme/web:1.5.0" required autocomplete="off" />
        </Field>
      {:else if f.kind === 'env'}
        <Field label="Variables" id="sd-env" hint="KEY=value per line sets it, -KEY removes it. Values are never shown again.">
          <textarea id="sd-env" class="input mono min-h-28" bind:value={f.env} placeholder={'FEATURE_X=on\n-OLD_FLAG'} spellcheck="false"></textarea>
        </Field>
      {:else if f.kind === 'json'}
        <Field label="PATCH body" id="sd-json" hint={'The same JSON as PATCH /api/apps/{id}: services and env merge by name, null removes.'}>
          <textarea id="sd-json" class="input mono min-h-36" bind:value={f.json} spellcheck="false"></textarea>
        </Field>
      {/if}
      <Field label="Note" id="sd-note" optional hint="Shown in the list and in the deploy_scheduled event.">
        <input id="sd-note" class="input" maxlength="200" bind:value={f.note} placeholder="after the sale ends" />
      </Field>
      {#if formError}<p role="alert" class="text-[13px] text-bad">{formError}</p>{/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (dlgOpen = false)}>Cancel</button>
    <button type="submit" form="sd-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Schedule'}</button>
  {/snippet}
</Modal>
