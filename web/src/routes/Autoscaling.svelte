<script>
  // Cluster autoscaling groups: node pools whose node count flotila keeps
  // between min and max with Hetzner Cloud servers.
  import Icon from '../components/Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { decision, pct, loadTone, madeByGroup } from '../lib/autoscaling.js'

  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = await api.groups(); error = '' } catch (e) { error = e.message; list ??= [] }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 15000)
    return () => clearInterval(t)
  })
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Autoscaling</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h1 class="text-[26px] font-semibold tracking-tight">Cluster autoscaling</h1>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Each group keeps a Nomad node pool between a minimum and a maximum number of nodes. It adds a Hetzner Cloud server when the pool runs out of room and removes servers it made when they sit idle. Nodes you added yourself are never removed.</p>
    </div>
    <a class="btn-primary" href={href.newGroup()}><Icon name="plus" class="size-3.5" />New group</a>
  </div>

  {#if error}<p role="alert" class="mt-4 text-[13px] text-bad">{error}</p>{/if}

  {#if list === null}
    <div class="card mt-6 space-y-3 p-5" aria-busy="true">
      {#each [1, 2] as i (i)}<div class="h-12 animate-pulse rounded-lg bg-surface-2"></div>{/each}
    </div>
  {:else if !list.length}
    <div class="card mt-6 flex flex-col items-center px-6 py-14 text-center">
      <span class="flex size-12 items-center justify-center rounded-2xl bg-accent/10 text-accent"><Icon name="layers" class="size-5" /></span>
      <h2 class="mt-4 text-[16px] font-semibold">No autoscaling groups yet</h2>
      <p class="mt-1 max-w-md text-[13.5px] text-muted">For example: keep the <code class="mono">default</code> pool between 3 and 6 nodes, adding a <code class="mono">cpx32</code> in Nuremberg when reserved CPU passes 80%.</p>
      <a class="btn-primary mt-5" href={href.newGroup()}><Icon name="plus" class="size-3.5" />New group</a>
    </div>
  {:else}
    <ul class="card mt-6 divide-y divide-line overflow-hidden">
      {#each list as g (g.name)}
        {@const d = decision(g)}
        {@const st = g.status ?? {}}
        <li>
          <a href={href.group(g.name)} class="group grid gap-x-5 gap-y-2 px-5 py-4 hover:bg-surface-2/60 md:grid-cols-[minmax(0,1fr)_16rem]">
            <div class="min-w-0">
              <p class="flex flex-wrap items-center gap-2">
                <span class="text-[14.5px] font-semibold group-hover:text-accent">{g.name}</span>
                <span class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11.5px] font-medium {g.enabled ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{g.enabled ? 'On' : 'Off'}</span>
                <span class="mono text-[12px] text-faint">pool {g.node_pool} · {g.hetzner?.server_types?.join(', ')} · {g.hetzner?.location}</span>
              </p>
              <p class="mt-1.5 text-[12px] text-faint">
                {st.ready ?? 0} ready{st.joining ? `, ${st.joining} joining` : ''} · desired {g.desired} ({g.min}–{g.max}) · {madeByGroup(g)} made by this group{st.checked ? ` · checked ${ago(st.checked)}` : ''}
              </p>
              {#if st.error}<p class="mt-1 flex items-center gap-1.5 truncate text-[12px] text-bad"><Icon name="alert" class="size-3.5 shrink-0" /><span class="truncate">{st.error}</span></p>
              {:else if d.text}<p class="mt-1 truncate text-[12px] text-muted">{d.text}</p>{/if}
            </div>
            <div class="flex flex-col justify-center gap-1.5 text-[11.5px] text-faint">
              {#each [['CPU', st.cpu_percent, g.scale_up_cpu], ['Memory', st.memory_percent, g.scale_up_memory]] as [label, v, up] (label)}
                <div class="flex items-center gap-2">
                  <span class="w-12">{label}</span>
                  <span class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {loadTone(v ?? 0, up)}" style="width: {Math.min(100, v ?? 0)}%"></span></span>
                  <span class="mono w-9 text-right text-muted">{pct(v)}</span>
                </div>
              {/each}
            </div>
          </a>
        </li>
      {/each}
    </ul>
  {/if}
</div>
