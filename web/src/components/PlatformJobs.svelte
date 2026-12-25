<script>
  import { plural } from '../lib/plural.js'
  // Platform jobs (admin, Components page): the backup, drill and WAL jobs
  // flotila renders from database and app records, re-registered once per
  // control-plane version when this release renders them otherwise. The
  // last run and Re-render now.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let st = $state(null)
  let error = $state('')
  let loadError = $state(null)
  let busy = $state(false)
  let showAll = $state(false)
  const load = () => api.rerender().then((r) => { st = r; loadError = null }).catch((e) => (loadError = e))
  $effect(() => { load() })

  async function run() {
    busy = true; error = ''
    try {
      st = await api.runRerender()
      const n = st.last_run.updated.length
      toast(st.last_run.failed.length ? `${st.last_run.failed.length} jobs could not be re-rendered` : n ? `${plural(n, 'job')} re-registered` : 'Every platform job is current', st.last_run.failed.length ? 'bad' : 'ok')
    } catch (e) { error = e.message } finally { busy = false }
  }
  const r = $derived(st?.last_run)
  const shown = $derived(showAll ? r?.updated ?? [] : (r?.updated ?? []).slice(0, 5))
</script>

<section class="card mt-6 p-5" aria-labelledby="pj-title">
  <div class="flex flex-wrap items-start gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="pj-title" class="flex flex-wrap items-center gap-2 text-[15px] font-semibold">Platform jobs
        {#if st}
          {#if st.done}<span class="rounded-md bg-ok/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-ok">Current</span>
          {:else if r?.version !== st.version}<span class="rounded-md bg-warn/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-warn">Pending</span>
          {:else}<span class="rounded-md bg-warn/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-warn">Needs attention</span>{/if}
        {/if}
      </h2>
      <p class="mt-1 text-[12.5px] text-muted">The backup, drill and WAL jobs of databases and apps. After an upgrade the control plane renders them again from their records and re-registers those this version renders otherwise, so fixes reach them without a save.</p>
    </div>
    <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={!st || busy} onclick={run}><Icon name="rotate" class="size-3.5" />{busy ? 'Re-rendering…' : 'Re-render now'}</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={load} what="the platform jobs" compact class="mt-3" />{/if}
  {#if error}<p role="alert" class="mt-3 text-[12.5px] text-bad">{error}</p>{/if}
  {#if !st}
    {#if !loadError}<Skeleton kind="lines" rows={2} class="mt-3" />{/if}
  {:else if r}
    {#if !r.last}
      <p class="mt-3 text-[12.5px] text-faint">Not run yet: the control plane does it within minutes of starting version <span class="mono">{st.version}</span>.</p>
    {:else}
      <dl class="mt-3 grid grid-cols-[7rem_minmax(0,1fr)] gap-x-3 gap-y-1 text-[12.5px]">
        <dt class="text-muted">Last run</dt><dd>{ago(r.last)} for <span class="mono">{r.version}</span>{#if r.by}<span class="text-faint"> · by {r.by}</span>{/if}{#if r.version !== st.version}<span class="text-warn"> · this control plane is {st.version}</span>{/if}</dd>
        <dt class="text-muted">Jobs</dt><dd>{r.jobs} looked at · {r.current} current · {r.updated.length} re-registered{#if r.skipped.length}<span class="text-warn"> · {r.skipped.length} running, retried later</span>{/if}{#if r.failed.length}<span class="text-bad"> · {r.failed.length} failed</span>{/if}</dd>
        {#if r.updated.length}
          <dt class="text-muted">Re-registered</dt>
          <dd class="mono text-[12px]">{#each shown as j (j)}<span class="block truncate" title={j}>{j}</span>{/each}
            {#if r.updated.length > 5}<button type="button" class="font-sans text-[12px] text-accent hover:underline" onclick={() => (showAll = !showAll)}>{showAll ? 'Show fewer' : `Show all ${r.updated.length}`}</button>{/if}
          </dd>
        {/if}
        {#if r.failed.length || r.error}
          <dt class="text-muted">Errors</dt>
          <dd class="text-[12px] text-bad">{#if r.error}<span class="block">{r.error}</span>{/if}{#each r.failed as f, i (i)}<span class="mono block truncate" title={f}>{f}</span>{/each}</dd>
        {/if}
      </dl>
    {/if}
  {/if}
</section>
