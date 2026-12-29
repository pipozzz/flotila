<script>
  // Cluster → Capacity (admin): per node pool what the instances reserve of
  // the ready, eligible nodes' CPU, memory and disk, the node with the most
  // room, a 30-day trend and when the pool is full at that growth.
  import ErrorState from './ErrorState.svelte'
  import Sparkline from './Sparkline.svelte'
  import { plural } from '../lib/plural.js'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let v = $state(null)
  let error = $state('')
  const load = () => api.capacity().then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => clearInterval(t)
  })
  // Where new databases go when they name no pool.
  let pools = $state([])
  let dbPool = $state('default')
  const loadPools = () => api.pools().then((ps) => { pools = ps; dbPool = ps.find((p) => p.databases)?.name ?? 'default' }).catch(() => {})
  loadPools()
  const setDbPool = () => api.putDatabasePool(dbPool).then(() => toast(`New databases go to pool ${dbPool}`)).catch((e) => toast(e.message, 'bad')).finally(loadPools)
  const low = $derived(v?.low_percent ?? 85)
  const tone = (p) => (p >= 95 ? 'bg-bad' : p >= low ? 'bg-warn' : 'bg-accent')
  const mb = (x) => (x >= 1024 ? `${Math.round((x / 1024) * 10) / 10} GiB` : `${Math.max(0, x)} MiB`)
  const ghz = (x) => (x >= 1000 ? `${Math.round(x / 100) / 10} GHz` : `${Math.max(0, x)} MHz`)
  const rows = (p) => [
    ['CPU', p.cpu_percent, `${ghz(p.cpu - p.cpu_reserved)} free of ${ghz(p.cpu)}`],
    ['Memory', p.memory_percent, `${mb(p.memory_mb - p.memory_reserved_mb)} free of ${mb(p.memory_mb)}`],
    ['Disk', p.disk_percent, `${mb(p.disk_mb - p.disk_reserved_mb)} free of ${mb(p.disk_mb)}`],
  ]
  const series = (p, name) => (p.trend ?? []).find((s) => s.name === name)?.points.map((x) => x[1]) ?? []
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-capacity">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-capacity" class="text-[14px] font-semibold">Capacity</h2>
    <span class="mr-auto text-[12px] text-faint">Reserved by instances, of the ready, eligible nodes; alert at {low}%</span>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if v?.pools?.length}
    <table class="w-full text-left text-[13px]">
      <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
        <tr><th class="px-5 py-2.5 font-medium">Pool</th><th class="px-5 py-2.5 font-medium">Reserved</th><th class="px-5 py-2.5 font-medium">Largest free node</th><th class="px-5 py-2.5 font-medium">30 days</th></tr>
      </thead>
      <tbody class="divide-y divide-line">
        {#each v.pools as p (p.pool)}
          <tr class="align-top">
            <td class="px-5 py-3">
              <span class="mono font-medium">{p.pool}</span>
              <p class="text-[11.5px] text-faint">{plural(p.nodes, 'node')}</p>
              {#if p.grows}<p class="text-[11.5px] text-ok">grows: {p.grows}</p>{:else if p.autoscaling_groups?.length}<p class="text-[11.5px] text-faint">{p.autoscaling_groups.join(', ')} at max</p>{/if}
            </td>
            <td class="min-w-56 px-5 py-3">
              {#if p.nodes}
                {#each rows(p) as [label, pc, note] (label)}
                  <div class="flex items-center gap-2" title={note}>
                    <span class="w-14 text-[11.5px] text-muted">{label}</span>
                    <span class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {tone(pc)}" style="width: {Math.min(100, pc)}%"></span></span>
                    <span class="mono w-12 text-right text-[12px] text-muted">{Math.round(pc)}%</span>
                  </div>
                {/each}
              {:else}<span class="text-[12.5px] text-faint">no ready node{p.grows ? ': its autoscaling group adds one when needed' : ''}</span>{/if}
            </td>
            <td class="px-5 py-3 text-[12.5px]">
              {#if p.largest_free_node}
                {@const l = p.largest_free_node}
                <span class="mono">{l.name}</span>
                <p class="text-[11.5px] text-faint">{ghz(l.cpu)} · {mb(l.memory_mb)} · {mb(l.disk_mb)} disk free</p>
              {:else}<span class="text-faint">—</span>{/if}
            </td>
            <td class="min-w-40 px-5 py-3">
              {#if p.trend?.length}
                <Sparkline values={series(p, 'memory')} max={100} height={32} tone={p.memory_percent >= low ? 'warn' : 'accent'} />
                <p class="mt-0.5 text-[11.5px] {p.full_in_days != null && p.full_in_days < 30 ? 'text-bad' : 'text-faint'}">
                  {#if p.full_in_days != null}{p.full_of} full in ~{p.full_in_days} {p.full_in_days === 1 ? 'day' : 'days'}{:else}not growing{/if}
                </p>
              {:else if p.trend_error}<span class="text-[11.5px] text-faint" title={p.trend_error}>no trend</span>
              {:else}<span class="text-faint">—</span>{/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {:else if v}
    <p class="px-5 py-4 text-[13px] text-faint">No node pool yet.</p>
  {/if}
  {#if pools.length > 1}
    <div class="flex flex-wrap items-center gap-2.5 border-t border-line px-5 py-3 text-[13px]">
      <label for="db-pool" class="font-medium">New databases go to</label>
      <select id="db-pool" class="input h-8 w-44" bind:value={dbPool} onchange={setDbPool}>
        {#each pools as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
      </select>
      <span class="text-[12px] text-faint">unless they name a pool; existing ones stay where their data is.</span>
    </div>
  {/if}
</section>
