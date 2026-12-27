<script>
  // Jobs changed outside flotila (admins): jobs flotila renders whose spec
  // in Nomad is none of the versions flotila registered, with Nomad's diff;
  // Restore registers flotila's version again, Accept keeps the change.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  let data = $state(null)
  let error = $state('')
  let busy = $state('')
  let shown = $state({})
  const load = () => api.jobDrift().then((d) => { data = d; error = '' }).catch((e) => (error = e))
  $effect(() => { load() })

  const kinds = { app: 'app', cron: 'cron entry', addon: 'database', platform: 'platform job' }

  async function restore(j) {
    if (!confirm(`Register flotila's version of ${j.job} again? The change made outside flotila is replaced${j.kind === 'app' ? ' and the app is deployed' : ''}.`)) return
    busy = j.id
    try { await api.restoreJobDrift(j.id); toast(`${j.job} restored`); load() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function accept(j) {
    if (!confirm(`Keep the changed version of ${j.job}? It counts as known from now on; the next save of its ${kinds[j.kind] ?? 'record'} replaces it again.`)) return
    busy = j.id
    try { await api.acceptJobDrift(j.id); toast(`Change of ${j.job} accepted`); load() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-drift">
  <div class="flex flex-wrap items-start gap-4 border-b border-line p-5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="layers" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-drift" class="text-[15px] font-semibold">Jobs changed outside flotila</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">Jobs of apps, cron entries, databases and their backups as Nomad runs them, compared every minute with the versions flotila registered. Instance counts, stopping and auto-reverts are Nomad's own and left out. A change raises the <code class="mono">job_drift</code> alert.</p>
      {#if data}<p class="mt-1 text-[12px] text-faint">{data.tracked} jobs tracked</p>{/if}
    </div>
  </div>
  {#if error}<ErrorState {error} retry={() => load()} what="the tracked jobs" compact class="m-3" />{/if}
  {#if data}
    {#if data.drifted.length}
      <ul class="divide-y divide-line">
        {#each data.drifted as j (j.id)}
          <li class="px-5 py-3 text-[13px]">
            <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span class="rounded-md bg-bad/10 px-1.5 py-0.5 text-[11.5px] font-medium text-bad">changed</span>
              <span class="mono">{j.job}</span>
              <span class="text-[12px] text-faint">{kinds[j.kind] ?? j.kind}{#if j.project} · {j.project}{/if}{#if j.namespace !== 'default'} · {j.namespace}{/if}</span>
              <span class="flex-1"></span>
              <button class="btn-outline h-8 px-3 text-[12px]" disabled={busy === j.id} onclick={() => restore(j)}><Icon name="rotate" class="size-3.5" />Restore</button>
              <button class="btn-ghost h-8 px-2 text-[12px]" disabled={busy === j.id} onclick={() => accept(j)}>Accept</button>
            </div>
            <p class="mt-1 text-[12.5px] text-muted">
              Version {j.drift.version}{#if j.drift.submitted} submitted {ago(j.drift.submitted)}{/if}{#if j.drift.token} by Nomad token <span class="mono">{j.drift.token.slice(0, 8)}</span>{/if}{#if j.drift.base != null}, compared with version {j.drift.base}{:else}; flotila's version is no longer in Nomad's history{/if}.
            </p>
            {#if j.drift.changes.length}
              <button class="mt-1 text-[12px] text-accent hover:underline" aria-expanded={!!shown[j.id]} onclick={() => (shown[j.id] = !shown[j.id])}>{shown[j.id] ? 'Hide' : 'Show'} the {j.drift.changes.length} change{j.drift.changes.length === 1 ? '' : 's'}</button>
              {#if shown[j.id]}
                <ul class="mt-1.5 space-y-0.5 rounded-lg bg-surface-2 p-2 text-[12px]">
                  {#each j.drift.changes as c, i (i)}
                    <li class="flex flex-wrap gap-x-3"><span class="w-14 shrink-0 text-faint">{c.type}</span><span class="mono">{c.path}</span>{#if c.old || c.new}<span class="min-w-0 flex-1 truncate mono text-muted" title={`${c.old ?? ''} → ${c.new ?? ''}`}>{c.old ?? ''} → {c.new ?? ''}</span>{/if}</li>
                  {/each}
                </ul>
              {/if}
            {/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="px-5 py-4 text-[13px] text-muted">Every tracked job is as flotila registered it.</p>
    {/if}
  {/if}
</section>
