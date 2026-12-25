<script>
  import { plural } from '../lib/plural.js'
  // Refresh of a database from another one of the project (refresh): the
  // setting, the next scheduled run, the run in progress and the recorded
  // runs; the project's admins start one now.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()

  let v = $state(null)
  let err = $state('')
  let loading = $state(false)
  let starting = $state(false)
  let confirming = $state(false)
  async function load() {
    loading = true; err = ''
    try { v = await api.dbRefresh(id) } catch (e) { err = e } finally { loading = false }
  }
  $effect(() => { load() })
  // While one runs, look again every few seconds.
  $effect(() => {
    if (!v?.running) return
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  })

  async function run() {
    starting = true
    try { await api.runDbRefresh(id); toast('Refresh started'); confirming = false; load() } catch (e) { toast(e.message, 'bad') } finally { starting = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const took = (r) => { const s = r.seconds ?? (new Date(r.finished) - new Date(r.started)) / 1000; return s < 90 ? `${Math.max(1, Math.round(s))} s` : `${Math.round(s / 60)} min` }
  const stage = { waiting: 'Waiting', restoring: 'Restoring the backup', masking: 'Masking' }
</script>

<section class="card overflow-hidden" aria-labelledby="h-refresh">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-refresh" class="mr-auto text-[14px] font-semibold">Refresh from another database</h2>
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Reload</button>
    {#if can.admin(id) && v?.refresh && !v.protected}
      {#if confirming}
        <span class="text-[12.5px] text-warn">Replace this database's data?</span>
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (confirming = false)}>Cancel</button>
        <button type="button" class="btn-danger h-8 text-[12.5px]" onclick={run} disabled={starting}>{starting ? 'Starting…' : 'Refresh'}</button>
      {:else}
        <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => (confirming = true)} disabled={!!v.running}><Icon name="play" class="size-3.5" />{v.running ? 'Running…' : 'Refresh now'}</button>
      {/if}
    {/if}
  </div>
  <div class="p-5" aria-live="polite">
    <p class="text-[13px] text-muted">A refresh restores the latest backup of the source into this database, replacing its data: a staging copy kept close to production. With masking, the source's rules run on the copy after the restore.</p>
    {#if err}
      <ErrorState error={err} retry={() => load()} what="the refreshes" compact class="mt-4" />
    {:else if !v}
      <div class="mt-4 h-16 animate-pulse rounded-xl bg-surface-2"></div>
    {:else}
      {#if v.protected}
        <p class="mt-4 flex items-center gap-2 text-[13px] text-warn"><Icon name="shield" class="size-3.5" />This environment is protected: refreshes are refused here.</p>
      {/if}
      {#if v.refresh}
        <p class="mt-4 flex flex-wrap items-center gap-2 text-[13px]">
          <span class="text-ok"><Icon name="download" class="size-3.5" /></span>From <a class="mono text-accent hover:underline" href={href.db(v.refresh.from)}>{v.refresh.from}</a>
          {#if v.refresh.schedule}· schedule <code class="chip">{v.refresh.schedule}</code>{#if v.next}<span class="text-faint">next {when(v.next)}</span>{/if}{:else}<span class="text-faint">· on demand only</span>{/if}
          {#if v.refresh.mask}<span class="chip">masked</span>{/if}
          {#if v.refresh.stop_apps}<span class="chip">linked apps paused</span>{/if}
        </p>
      {:else}
        <p class="mt-4 flex flex-wrap items-center gap-2 text-[13px] text-muted">No refresh set.{#if can.admin(id)}<a class="text-accent hover:underline" href={href.editDB(id)}>Set one up in Settings</a>{/if}</p>
      {/if}
      {#if v.running}
        <div class="mt-4 rounded-xl border border-info/30 bg-info/5 px-4 py-3 text-[13px]">
          <p class="flex items-center gap-2 font-medium text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{stage[v.running.status] ?? v.running.status}</p>
          <p class="mt-1 text-muted">From <span class="mono">{v.running.source}</span>, started {since(v.running.started)} by {v.running.by}{#if v.running.snapshot}; backup <span class="mono">{v.running.snapshot}</span> of {when(v.running.snapshot_time)}{/if}.</p>
          {#if v.running.paused?.length}<p class="mt-1 text-[12.5px] text-warn">Paused until it ends: {#each v.running.paused as a, i (a)}{i ? ', ' : ''}<a class="mono hover:underline" href={href.app(a)}>{a}</a>{/each}</p>{/if}
          {#if v.running.reason}<p class="mt-1 text-[12.5px] text-muted">{v.running.reason}</p>{/if}
        </div>
      {/if}
      {#if v.runs.length}
        <ul class="mt-4 divide-y divide-line rounded-xl border border-line">
          {#each v.runs as r (r.id)}
            <li class="px-4 py-3 text-[13px]">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                {#if r.status === 'succeeded'}
                  <span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Refreshed</span>
                {:else}
                  <span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>
                {/if}
                <span class="text-muted" title={when(r.finished)}>{since(r.finished)}</span>
                <span class="text-faint">{took(r)}</span>
                <span class="text-faint">{r.by === 'schedule' ? 'scheduled' : `by ${r.by}`}</span>
                {#if r.snapshot}<span class="text-faint">backup <span class="mono">{r.snapshot}</span> of {when(r.snapshot_time)}</span>{/if}
                {#if r.masked}<span class="flex items-center gap-1 text-ok"><Icon name="shield" class="size-3.5" />{r.masked} masking rule{r.masked === 1 ? '' : 's'}</span>{/if}
                {#if r.paused?.length}<span class="text-faint">{plural(r.paused.length, 'app')} paused</span>{/if}
              </div>
              {#if r.reason}<p class="mt-1.5 text-[12.5px] {r.status === 'failed' ? 'text-bad' : 'text-muted'}">{r.reason}</p>{/if}
            </li>
          {/each}
        </ul>
      {:else if v.refresh && !v.running}
        <p class="mt-3 text-[13px] text-faint">No refresh has run yet.</p>
      {/if}
    {/if}
  </div>
</section>
