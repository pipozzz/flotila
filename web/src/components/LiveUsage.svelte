<script>
  // Live usage of a project's services and databases (GET /api/usage, the
  // same rows as `flotila top`): instances, CPU and memory used now
  // against what they reserve, restarts; refreshed every 10 s.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'

  let { project } = $props()
  let u = $state(null)
  let error = $state('')
  let sort = $state('cpu')
  const load = () => api.usage(project).then((r) => { u = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    project
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })

  const val = (r) => (sort === 'mem' ? r.memory_mb ?? 0 : sort === 'restarts' ? r.restarts : r.cpu ?? 0)
  const rows = $derived(u ? [...u.rows].sort((a, b) => val(b) - val(a) || `${a.environment}/${a.name}/${a.service ?? ''}`.localeCompare(`${b.environment}/${b.name}/${b.service ?? ''}`)) : [])
  const pct = (v, r) => (v == null || !r ? null : Math.round((100 * v) / r))
  const tone = (p) => (p >= 90 ? 'bg-bad' : p >= 70 ? 'bg-warn' : 'bg-accent')
  const mb = (v) => (v >= 1024 ? `${(v / 1024).toFixed(1)} GB` : `${v} MB`)
</script>

<section class="card mt-6 p-5" aria-labelledby="h-live-usage">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="chart" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-live-usage" class="text-[15px] font-semibold">Live usage</h2>
      <p class="mt-0.5 text-[13px] text-muted">Each service and database now: instances running of desired, CPU and memory used against what they reserve, restarts of the current instances. In the terminal: <code class="mono">flotila top -p {project}</code>.</p>
    </div>
    <label class="flex items-center gap-2 text-[12.5px] text-muted">Sort
      <select class="input py-1 text-[12.5px]" bind:value={sort} aria-label="Sort by">
        <option value="cpu">CPU</option><option value="mem">Memory</option><option value="restarts">Restarts</option>
      </select>
    </label>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if u}
    {#if u.metrics_error}<p class="mt-3 text-[12px] text-faint">CPU and memory used now need the metrics (Components → Autoscaler and metrics).</p>{/if}
    {#if rows.length}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">Name</th><th class="pr-3 font-medium">Status</th><th class="pr-3 font-medium">Instances</th><th class="pr-3 font-medium">CPU (MHz)</th><th class="pr-3 font-medium">Memory</th><th class="font-medium">Restarts</th></tr></thead>
          <tbody class="tabular-nums">
            {#each rows as r (r.id + '/' + (r.service ?? ''))}
              {@const cp = pct(r.cpu, r.cpu_reserved)}
              {@const mp = pct(r.memory_mb, r.memory_reserved_mb)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={r.kind === 'app' ? href.app(r.id) : href.db(r.id)}>{r.environment}/{r.name}</a><span class="text-faint">{r.kind === 'app' ? ` · ${r.service}` : ` · ${r.addon_kind}`}</span></td>
                <td class="pr-3 {r.status === 'running' ? '' : 'text-warn'}">{r.status}</td>
                <td class="pr-3 {r.running < r.desired ? 'text-warn' : ''}">{r.running}/{r.desired}</td>
                <td class="pr-3">
                  <span>{r.cpu ?? '—'} / {r.cpu_reserved}</span>
                  {#if cp != null}<span class="ml-1 inline-block h-1.5 w-12 overflow-hidden rounded-full bg-surface-2 align-middle" role="meter" aria-label="CPU used of reserved" aria-valuemin="0" aria-valuemax="100" aria-valuenow={cp}><span class="block h-full rounded-full {tone(cp)}" style="width: {Math.min(100, cp)}%"></span></span>{/if}
                </td>
                <td class="pr-3">
                  <span>{r.memory_mb != null ? mb(r.memory_mb) : '—'} / {mb(r.memory_reserved_mb)}</span>{#if r.memory_max_mb}<span class="text-faint"> (max {mb(r.memory_max_mb)})</span>{/if}
                  {#if mp != null}<span class="ml-1 inline-block h-1.5 w-12 overflow-hidden rounded-full bg-surface-2 align-middle" role="meter" aria-label="Memory used of reserved" aria-valuemin="0" aria-valuemax="100" aria-valuenow={mp}><span class="block h-full rounded-full {tone(mp)}" style="width: {Math.min(100, mp)}%"></span></span>{/if}
                </td>
                <td class={r.restarts ? 'text-warn' : 'text-faint'}>{r.restarts}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <p class="mt-4 text-[13px] text-muted">No apps or databases in this project yet.</p>
    {/if}
  {:else if !error}
    <div class="mt-5 h-20 animate-pulse rounded-lg bg-surface-2"></div>
  {/if}
</section>
