<script>
  // Minor version updates (updates): the newest tag of the database's
  // series from the registry, the setting and its maintenance window, the
  // update in progress and the recorded ones; deployers check the
  // registry again or update now.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, onchange = () => {} } = $props()

  let v = $state(null)
  let err = $state('')
  let checking = $state(false)
  let starting = $state(false)
  let confirming = $state(false)
  async function load(check = false) {
    if (check) checking = true
    err = ''
    try { v = await api.dbUpdate(id, check) } catch (e) { err = e } finally { checking = false }
  }
  $effect(() => { load() })
  // While one runs, look again every few seconds; reload the page's
  // database when it ends (its version changed).
  let wasRunning = false
  $effect(() => {
    if (!v) return
    if (wasRunning && !v.running) { refresh(); onchange() }
    wasRunning = !!v.running
    if (!v.running) return
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  })

  async function run() {
    starting = true
    try { const r = await api.runDbUpdate(id); toast(`Updating to ${r.running.to}`); confirming = false; load() } catch (e) { toast(e.message, 'bad') } finally { starting = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const took = (r) => { const s = r.seconds ?? (new Date(r.finished) - new Date(r.started)) / 1000; return s < 90 ? `${Math.max(1, Math.round(s))} s` : `${Math.round(s / 60)} min` }
  const stage = { waiting: 'Waiting', backing_up: 'Pre-update backup', replicas: 'Updating the replicas', updating: 'Updating' }
  const modes = { off: 'Off', notify: 'Notify', apply: 'Apply in the window' }
</script>

<section class="card overflow-hidden" aria-labelledby="h-updates">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-updates" class="mr-auto text-[14px] font-semibold">Minor version updates</h2>
    {#if can.deploy(id)}
      <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => load(true)} disabled={checking || !v || !!v.unsupported}><Icon name="rotate" class="size-3.5 {checking ? 'animate-spin' : ''}" />{checking ? 'Checking…' : 'Check now'}</button>
      {#if v?.available && !v.running && (!v.protected || can.admin(id))}
        {#if confirming}
          <span class="text-[12.5px] text-warn">Restart the database on {v.available}?</span>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (confirming = false)}>Cancel</button>
          <button type="button" class="btn-primary h-8 text-[12.5px]" onclick={run} disabled={starting}>{starting ? 'Starting…' : 'Update'}</button>
        {:else}
          <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => (confirming = true)}><Icon name="upload" class="size-3.5" />Update now</button>
        {/if}
      {/if}
    {/if}
  </div>
  <div class="p-5" aria-live="polite">
    <p class="text-[13px] text-muted">Newer image tags of the same major, looked up in the registry. An update takes a backup first, then restarts the database on the new tag (replicas before the primary) and watches it come up healthy; a failed one goes back to the old tag.</p>
    {#if err}
      <ErrorState error={err} retry={() => load()} what="the updates" compact class="mt-4" />
    {:else if !v}
      <div class="mt-4 h-16 animate-pulse rounded-xl bg-surface-2"></div>
    {:else}
      {#if v.unsupported}
        <p class="mt-4 text-[13px] text-muted">{v.unsupported}.</p>
      {:else}
        <div class="mt-4 flex flex-wrap items-center gap-2 text-[13px]">
          Running <code class="chip">{v.version}</code>
          {#if v.available}
            <span class="flex items-center gap-1.5 font-medium text-info"><Icon name="upload" class="size-3.5" />{v.available} is available</span>
            {#if v.found}<span class="text-faint">since {since(v.found)}</span>{/if}
          {:else if v.checked && !v.error && !v.detail}
            <span class="flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />newest of its series</span>
          {/if}
          {#if v.checked}<span class="text-faint">· checked {since(v.checked)}</span>{:else}<span class="text-faint">· not checked yet</span>{/if}
        </div>
        {#if v.detail}<p class="mt-2 text-[12.5px] {v.error ? 'text-bad' : 'text-muted'}">{v.detail}</p>{/if}
        <p class="mt-3 flex flex-wrap items-center gap-2 text-[13px]">
          <span class="text-muted">Mode</span><span class="chip">{modes[v.mode] ?? v.mode}</span>
          {#if v.updates?.window}
            <span class="text-muted">window</span><code class="chip">{v.updates.window.cron}</code><span class="text-faint">for {v.updates.window.duration}{v.updates.window.time_zone ? ` (${v.updates.window.time_zone})` : ' (UTC)'}</span>
            {#if v.window}<span class="text-ok">open until {when(v.window.until)}</span>{:else if v.next_window}<span class="text-faint">next {when(v.next_window.start)}</span>{/if}
          {/if}
          {#if can.deploy(id)}<a class="text-accent hover:underline" href={href.editDB(id)}>Change in Settings</a>{/if}
        </p>
        {#if v.protected && !can.admin(id)}
          <p class="mt-2 flex items-center gap-2 text-[12.5px] text-warn"><Icon name="shield" class="size-3.5" />A protected environment: the project's admins update it.</p>
        {/if}
      {/if}
      {#if v.running}
        <div class="mt-4 rounded-xl border border-info/30 bg-info/5 px-4 py-3 text-[13px]">
          <p class="flex items-center gap-2 font-medium text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{stage[v.running.status] ?? v.running.status}</p>
          <p class="mt-1 text-muted"><span class="mono">{v.running.from}</span> → <span class="mono">{v.running.to}</span>, started {since(v.running.started)} {v.running.by === 'window' ? 'in the maintenance window' : `by ${v.running.by}`}.</p>
          {#if v.running.reason}<p class="mt-1 text-[12.5px] text-muted">{v.running.reason}</p>{/if}
        </div>
      {/if}
      {#if v.runs.length}
        <ul class="mt-4 divide-y divide-line rounded-xl border border-line">
          {#each v.runs as r (r.id)}
            <li class="px-4 py-3 text-[13px]">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                {#if r.status === 'succeeded'}
                  <span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Updated</span>
                {:else}
                  <span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>
                {/if}
                <span class="mono">{r.from} → {r.to}</span>
                <span class="text-muted" title={when(r.finished)}>{since(r.finished)}</span>
                <span class="text-faint">{took(r)}</span>
                <span class="text-faint">{r.by === 'window' ? 'in the window' : `by ${r.by}`}</span>
                {#if r.backup}<span class="flex items-center gap-1 text-faint"><Icon name="shield" class="size-3.5" />backed up first</span>{/if}
                {#if r.reverted}<span class="text-warn">old tag restored</span>{/if}
              </div>
              {#if r.reason}<p class="mt-1.5 text-[12.5px] {r.status === 'failed' ? 'text-bad' : 'text-muted'}">{r.reason}</p>{/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
  </div>
</section>
