<script>
  // Cluster → Node pools (admin): per pool its nodes, autoscaling groups,
  // what the instances reserve of the ready, eligible nodes' CPU, memory and
  // disk, the node with the most room, a 30-day trend and when the pool is
  // full at that growth, and the apps and add-ons that use it.
  import ErrorState from './ErrorState.svelte'
  import Rebalance from './Rebalance.svelte'
  import Sparkline from './Sparkline.svelte'
  import { plural } from '../lib/plural.js'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // The Cluster page's nodes, ready or not.
  let { nodes = [], scheduler = null, onchange = () => {} } = $props()
  // Fill one node before the next, or spread (Nomad's scheduler algorithm).
  let switching = $state(false)
  const mode = $derived(scheduler?.pending || scheduler?.algorithm || 'binpack')
  async function setMode(e) {
    const want = e.currentTarget.value
    switching = true
    try { await api.putScheduler(want); toast('Switching within a minute; running instances stay where they are') }
    catch (err) { e.target.value = mode; toast(err.message, 'bad') }
    finally { switching = false; onchange() }
  }
  $effect(() => {
    if (!scheduler?.pending) return
    const t = setInterval(() => !document.hidden && onchange(), 5000)
    return () => clearInterval(t)
  })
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
  // Where builds run and how many at once.
  let builds = $state(null)
  let bPool = $state('default')
  let bMax = $state(0)
  const showBuilds = (b) => { builds = b; bPool = b.pool; bMax = b.max_running }
  const loadBuilds = () => api.buildSettings().then(showBuilds).catch(() => {})
  loadBuilds()
  const setBuilds = (body, msg) => api.putBuildSettings(body).then((b) => { showBuilds(b); toast(msg) }).catch((e) => { toast(e.message, 'bad'); loadBuilds() })
  const setBuildMax = () => {
    const n = Number(bMax || 0)
    setBuilds({ max_running: n }, n ? `At most ${plural(n, 'build')} at once` : 'No limit on builds at once')
  }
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
  const nodesOf = (p) => nodes.filter((n) => n.pool === p.pool)
  const ready = (n) => n.status === 'ready' && n.eligible && !n.drain
  const uses = (p, kind) => (p.used_by ?? []).filter((u) => u.kind === kind)
  const needs = (p) => (p.used_by ?? []).filter((u) => u.requires).length
  const usedBy = (p) => [[uses(p, 'app').length, 'app'], [uses(p, 'database').length, 'add-on']].filter(([n]) => n).map(([n, w]) => plural(n, w)).join(', ')
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-capacity">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-capacity" class="text-[14px] font-semibold">Node pools</h2>
    <span class="mr-auto text-[12px] text-faint">Reserved by instances, of the ready, eligible nodes; alert at {low}%</span>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if v?.pools?.length}
    <table class="w-full text-left text-[13px]">
      <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
        <tr><th class="px-5 py-2.5 font-medium">Pool</th><th class="px-5 py-2.5 font-medium">Reserved</th><th class="px-5 py-2.5 font-medium">Largest free node</th><th class="px-5 py-2.5 font-medium">30 days</th></tr>
      </thead>
      <tbody>
        {#each v.pools as p (p.pool)}
          <tr class="border-t border-line align-top first:border-t-0">
            <td class="min-w-44 px-5 py-3">
              <span class="mono font-medium">{p.pool}</span>
              <p class="text-[11.5px] text-faint">{plural(p.nodes, 'ready node')}</p>
              {#if p.autoscaling_groups?.length}
                <p class="text-[11.5px] {p.grows ? 'text-ok' : 'text-faint'}">{p.grows ? 'grows with' : 'at max:'}
                  {#each p.autoscaling_groups as g, i (g)}{i ? ', ' : ''}<a class="underline hover:text-accent" href={href.group(g)}>{g}</a>{/each}</p>
              {/if}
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
          <tr>
            <td colspan="4" class="px-5 pb-3 text-[12.5px]">
              {#if !p.nodes && !p.grows && needs(p)}<p class="mb-1 text-bad">{needs(p) === 1 ? '1 app or add-on runs' : `${needs(p)} apps and add-ons run`} only in this pool, which has no ready node: new instances cannot start.</p>{/if}
              {#if usedBy(p) || nodesOf(p).length}
              <details id="pool-{p.pool}">
                <summary class="w-fit cursor-pointer text-muted hover:text-ink">{usedBy(p) ? `Used by ${usedBy(p)}` : 'Not used by any app or add-on'}</summary>
                <dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
                  {#if nodesOf(p).length}
                    <dt class="text-faint">Nodes</dt>
                    <dd class="flex flex-wrap gap-1.5">{#each nodesOf(p) as n (n.id)}<span class="chip mono">{n.name}{ready(n) ? '' : ` · ${n.status !== 'ready' ? n.status : n.drain ? 'draining' : 'not eligible'}`}</span>{/each}</dd>
                  {/if}
                  {#each [['Apps', 'app', href.app], ['Add-ons', 'database', href.db]] as [label, kind, to] (kind)}
                    {#if uses(p, kind).length}
                      <dt class="text-faint">{label}</dt>
                      <dd class="flex flex-wrap gap-1.5">
                        {#each uses(p, kind) as u (u.id)}
                          <a class="chip hover:text-accent" href={to(u.id)} title="{plural(u.instances, 'instance')} in this pool{u.requires ? '; runs only here' : ''}"><span class="mono">{u.id.split('--').join('/')}</span> · {plural(u.instances, 'instance')}{#if u.requires}&nbsp;· only here{/if}</a>
                        {/each}
                      </dd>
                    {/if}
                  {/each}
                </dl>
              </details>
              {:else}<span class="text-faint">Not used by any app or add-on</span>{/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {:else if v}
    <p class="px-5 py-4 text-[13px] text-faint">No node pool yet.</p>
  {/if}
  {#if scheduler}
    <div class="flex flex-wrap items-center gap-2.5 border-t border-line px-5 py-3 text-[13px]">
      <label for="sched-mode" class="font-medium">New instances</label>
      <select id="sched-mode" class="input h-8 w-72 max-w-full" value={mode} onchange={setMode} disabled={switching || !!scheduler.pending || !scheduler.can_switch}>
        <option value="binpack">fill one node, then the next</option>
        <option value="spread">spread over the nodes</option>
      </select>
      <span class="min-w-0 flex-1 basis-64 text-[12px] text-faint" role="status">
        {#if scheduler.pending}Switching, within a minute…
        {:else if scheduler.failed}<span class="text-warn">Not applied. On the first node run <span class="mono">{scheduler.failed}</span></span>
        {:else if !scheduler.can_switch}To change it, run on the first node: <span class="mono">nomad operator scheduler set-config -scheduler-algorithm={mode === 'spread' ? 'binpack' : 'spread'}</span>
        {:else if mode === 'spread'}The emptier nodes first: an even load. What runs stays until its next deploy.
        {:else}Leaves whole nodes free, which suits autoscaling. With a fixed set of servers, spreading keeps one from filling up.{/if}
      </span>
    </div>
  {/if}
  <Rebalance onchange={() => { load(); onchange() }} />
  {#if builds}
    <div class="flex flex-wrap items-center gap-2.5 border-t border-line px-5 py-3 text-[13px]">
      <label for="build-pool" class="font-medium">Builds run in</label>
      <select id="build-pool" class="input h-8 w-44" bind:value={bPool} onchange={() => setBuilds({ pool: bPool }, `Builds run in pool ${bPool} from the next one on`)}>
        {#each [...new Set([...pools.map((p) => p.name), bPool])] as n (n)}<option value={n}>{n}</option>{/each}
      </select>
      <label for="build-max" class="font-medium">at most</label>
      <input id="build-max" class="input h-8 w-20" type="number" min="0" max="100" bind:value={bMax} onchange={setBuildMax} aria-describedby="build-note" />
      <span id="build-note" class="min-w-0 flex-1 basis-64 text-[12px] text-faint">
        at once (0: no limit); the others wait for their turn. Now {builds.running} running, {builds.waiting} waiting.
        {#if !builds.pool_ready}<span class="text-warn">Pool {builds.pool} has no ready node: builds wait until one joins or its autoscaling group adds one.</span>{/if}
      </span>
    </div>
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
