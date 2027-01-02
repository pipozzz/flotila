<script>
  // Project settings: the node pool of the project's builds (builds.pool),
  // instead of the cluster's (Cluster → Node pools).
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { follow } from '../lib/follow.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, save } = $props() // save(builds, message)
  let pools = $state([])
  $effect(() => { api.pools().then((x) => (pools = x)).catch(() => {}) })
  let pool = $state('')
  follow(() => p.builds?.pool ?? '', (v) => { pool = v })
  const clusters = $derived(pools.find((x) => x.builds)?.name ?? 'default')
  const names = $derived([...new Set([...pools.map((x) => x.name), ...(pool ? [pool] : [])])])
  const picked = $derived(pools.find((x) => x.name === (pool || clusters)))
  let saving = $state(false)
  async function submit(e) {
    e.preventDefault()
    saving = true
    try { await save(pool ? { pool } : {}, pool ? `Builds run in pool ${pool} from the next one on` : "Builds run in the cluster's pool from the next one on") }
    catch (x) { toast(x.message, 'bad', 6000) } finally { saving = false }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} aria-labelledby="h-build-pool">
  <div><h2 id="h-build-pool" class="inline text-[15px] font-semibold">Build nodes</h2><HelpLink class="ml-1" key="card.buildPool" /></div>
  <p class="mt-0.5 text-[13px] text-muted">The node pool this project's builds run in. On nodes of their own they take no CPU and memory from running apps.</p>
  <div class="mt-4 flex flex-wrap items-end gap-3">
    <div>
      <label class="label" for="pb-pool">Builds run in</label>
      <select id="pb-pool" class="input mt-1 w-64 max-w-full" bind:value={pool} disabled={!can.admin}>
        <option value="">the cluster's pool ({clusters})</option>
        {#each names as n (n)}<option value={n}>{n}</option>{/each}
      </select>
    </div>
    <button class="btn-primary" disabled={saving || !can.admin || pool === (p.builds?.pool ?? '')}>{saving ? 'Saving…' : 'Save'}</button>
  </div>
  {#if picked && !picked.ready}
    <p class="mt-3 text-[12.5px] text-warn">Pool {picked.name} has no ready node. {picked.autoscaling_groups ? 'Its autoscaling group adds one when a build waits.' : 'Builds wait until one joins.'}</p>
  {/if}
</form>
