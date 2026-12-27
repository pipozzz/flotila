<script>
  // Restore drills of a database or of an app's volume backups
  // (backup.drill): the schedule and check, the recorded runs, and
  // starting one now. kind 'apps' reads /api/apps/{id}/drills.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, hasBackup, kind = 'addons' } = $props()
  const isApp = $derived(kind === 'apps')

  let v = $state(null)
  let err = $state('')
  let loading = $state(false)
  let starting = $state(false)
  async function load() {
    loading = true; err = ''
    try { v = await (isApp ? api.appDrills(id) : api.drills(id)) } catch (e) { err = e } finally { loading = false }
  }
  $effect(() => { load() })
  // While one runs, look again every few seconds.
  $effect(() => {
    if (!v?.running) return
    const t = setInterval(load, 5000)
    return () => clearInterval(t)
  })

  async function run() {
    starting = true
    try { await (isApp ? api.runAppDrill(id) : api.runDrill(id)); toast('Drill started'); setTimeout(load, 1500) } catch (e) { toast(e.message, 'bad') } finally { starting = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const minutes = (r) => { const s = (new Date(r.finished) - new Date(r.started)) / 1000; return s < 90 ? `${Math.max(1, Math.round(s))} s` : `${Math.round(s / 60)} min` }
</script>

<section class="card overflow-hidden" aria-labelledby="h-drills">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-drills" class="mr-auto text-[14px] font-semibold">Restore drills</h2>
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Refresh</button>
    {#if can.deploy(id) && v?.schedule}
      <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={run} disabled={starting || v?.running}><Icon name="play" class="size-3.5" />{v?.running ? 'Running…' : starting ? 'Starting…' : 'Run drill now'}</button>
    {/if}
  </div>
  <div class="p-5">
    {#if isApp}
      <p class="text-[13px] text-muted">A drill restores each service's latest snapshot into a scratch directory and compares its files and size with the snapshot's. The app and its volumes are not touched.</p>
    {:else}
      <p class="text-[13px] text-muted">A drill restores the latest backup into a throwaway copy of the database (no volume, no open port), runs a check against it and throws it away. The running database is not touched.</p>
    {/if}
    {#if err}
      <ErrorState error={err} retry={() => load()} what="the drills" compact class="mt-4" />
    {:else if !v}
      <div class="mt-4 h-16 animate-pulse rounded-xl bg-surface-2"></div>
    {:else}
      {#if v.schedule}
        <p class="mt-4 flex flex-wrap items-center gap-2 text-[13px]"><span class="text-ok"><Icon name="clock" /></span>Schedule <code class="chip">{v.schedule}</code> · check <code class="chip max-w-full truncate" title={v.check}>{v.check}</code></p>
      {:else}
        <p class="mt-4 flex flex-wrap items-center gap-2 text-[13px] text-muted"><Icon name="alert" class="size-3.5 text-warn" />No drill scheduled.{#if can.deploy(id)}<a class="text-accent hover:underline" href={isApp ? href.editApp(id) : href.editDB(id)}>{hasBackup ? 'Turn it on in Settings' : 'Set up backups first'}</a>{/if}</p>
      {/if}
      {#if v.running}
        <p class="mt-3 flex items-center gap-2 text-[13px] text-accent"><Icon name="rotate" class="size-3.5 animate-spin" />A drill is running.</p>
      {/if}
      {#if v.runs.length}
        <ul class="mt-4 divide-y divide-line rounded-xl border border-line">
          {#each v.runs as r (r.job)}
            <li class="px-4 py-3 text-[13px]">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                {#if r.status === 'succeeded'}
                  <span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Restored</span>
                {:else}
                  <span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>
                {/if}
                <span class="text-muted" title={when(r.finished)}>{since(r.finished)}</span>
                <span class="text-faint">{minutes(r)}</span>
                {#if r.snapshot}<span class="text-faint">snapshot <span class="mono">{r.snapshot}</span>{#if r.taken}{' '}from {when(r.taken)}{/if}</span>{/if}
              </div>
              {#if r.check}<p class="mt-1 text-[12.5px] text-muted">Check: <span class="mono text-ink">{r.check}</span></p>{/if}
              {#if r.error}<pre class="mono mt-2 max-h-40 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[12px] text-bad">{r.error}</pre>{/if}
            </li>
          {/each}
        </ul>
      {:else if v.schedule}
        <p class="mt-3 text-[13px] text-faint">No drill has run yet.</p>
      {/if}
    {/if}
  </div>
</section>
