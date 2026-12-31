<script>
  import { plural } from '../lib/plural.js'
  // One autoscaling group: the pool's nodes (which ones it made), reserved
  // CPU and memory against its thresholds, what it decided and did.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { nodeStatus, eventTone, decision, pct, loadTone, providers, groupProvider } from '../lib/autoscaling.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id: name } = $props()

  let g = $state(null)
  let error = $state('')
  let loadError = $state(null)
  let dry = $state(null)
  let busy = $state('') // 'check' | 'dry' | 'delete' | 'toggle'
  let delOpen = $state(false)

  async function load() {
    try { g = await api.group(name); loadError = null } catch (e) { loadError = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden && !busy) load() }, 10000)
    return () => clearInterval(t)
  })

  const shown = $derived(dry ?? g)
  const st = $derived(shown?.status ?? {})
  const d = $derived(decision(shown))
  const made = $derived((st.nodes ?? []).filter((n) => n.server_id))
  const others = $derived((st.nodes ?? []).filter((n) => !n.server_id))

  async function check(mode) {
    busy = mode; error = ''
    try {
      const r = await api.checkGroup(name, mode === 'dry')
      if (mode === 'dry') { dry = r; return }
      dry = null; g = r
      toast(r.status?.error ? 'Checked, with errors' : 'Checked', r.status?.error ? 'bad' : 'ok')
    } catch (e) { error = e.message } finally { busy = '' }
  }
  async function toggle() {
    busy = 'toggle'
    try { g = await api.putGroup(name, { ...$state.snapshot(g), enabled: !g.enabled }); toast(g.enabled ? 'Autoscaling on' : 'Autoscaling off') }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function del() {
    busy = 'delete'
    try { await api.deleteGroup(name); toast(`Deleted group ${name}`); go(href.groups()) }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delOpen = false }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.groups()} class="hover:text-ink">Autoscaling</a><Icon name="chevron" class="size-3 text-faint" /><span aria-current="page" class="text-ink">{name}</span>
  </nav>

  {#if loadError && g}<ErrorState error={loadError} retry={load} what="the autoscaling group" compact class="mt-4" />{/if}
  {#if loadError?.status === 404 && !g}
    <EmptyState icon="search" title="No autoscaling group {name}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.groups()}>Autoscaling</a>{/snippet}</EmptyState>
  {:else if loadError && !g}
    <ErrorState error={loadError} retry={load} what="the autoscaling group" class="mt-6" />
  {:else if !g}
    <Skeleton rows={3} class="mt-6" />
  {:else}
    <div class="mt-3 flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="flex items-center gap-2.5 text-[26px] font-semibold tracking-tight">{g.name}
          <span class="rounded-full px-2 py-0.5 text-[12px] font-medium {g.enabled ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{g.enabled ? 'On' : 'Off'}</span></h1>
        {#if g.digitalocean}
          {@const d = g.digitalocean}
          <p class="mono mt-1.5 break-words text-[12.5px] text-faint">pool {g.node_pool} · {g.cloud} (DigitalOcean): {d.sizes?.join(' → ')} · {d.region} · {d.image} · VPC <span title={d.vpc}>{d.vpc?.slice(0, 8)}…</span>{d.tags?.length ? ` · tags ${d.tags.join(', ')}` : ''}</p>
        {:else}
          <p class="mono mt-1.5 text-[12.5px] text-faint">pool {g.node_pool} · {g.cloud}: {g.hetzner?.server_types?.join(' → ')} · {g.hetzner?.location} · {g.hetzner?.image} · network {g.hetzner?.network}</p>
        {/if}
      </div>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="btn-outline" disabled={!!busy} onclick={() => check('dry')} title="What a check would do now; changes nothing">
          <Icon name="eye" class="size-3.5" />{busy === 'dry' ? 'Checking…' : 'Dry run'}</button>
        <button type="button" class="btn-outline" disabled={!!busy} onclick={toggle}>
          <Icon name={g.enabled ? 'pause' : 'play'} class="size-3.5" />{g.enabled ? 'Turn off' : 'Turn on'}</button>
        <button type="button" class="btn-primary" disabled={!!busy} onclick={() => check('check')}><Icon name="rotate" class="size-3.5" />{busy === 'check' ? 'Checking…' : 'Check now'}</button>
        <a class="btn-ghost size-9 px-0" href={href.editGroup(g.name)} aria-label="Edit group" title="Edit"><Icon name="settings" /></a>
        <button type="button" class="btn-ghost size-9 px-0 hover:!text-bad" aria-label="Delete group" title="Delete" onclick={() => (delOpen = true)}><Icon name="x" /></button>
      </div>
    </div>

    <dl class="mt-6 grid gap-3 sm:grid-cols-4">
      <div class="card p-4"><dt class="label">Servers</dt><dd class="mt-1 text-[22px] font-semibold tabular-nums">{st.made ?? 0}<span class="text-[14px] font-normal text-faint"> / {g.desired}</span></dd>
        <dd class="mt-0.5 text-[11.5px] text-faint">made by this group / desired{st.joining ? ` · ${st.joining} joining` : ''}</dd></div>
      <div class="card p-4"><dt class="label">Range</dt><dd class="mt-1 text-[22px] font-semibold tabular-nums">{g.min}–{g.max}</dd>
        <dd class="mt-0.5 text-[11.5px] text-faint">cooldown {g.cooldown_seconds}s · drain {g.drain_deadline_seconds}s{g.allow_volumes ? ' · databases allowed' : ''}</dd></div>
      {#each [['CPU reserved', st.cpu_percent, g.scale_up_cpu, g.scale_down_cpu], ['Memory reserved', st.memory_percent, g.scale_up_memory, g.scale_down_memory]] as [label, v, up, down] (label)}
        <div class="card p-4"><dt class="label">{label}</dt><dd class="mt-1 text-[22px] font-semibold tabular-nums">{pct(v)}</dd>
          <dd class="relative mt-2 h-1.5 overflow-hidden rounded-full bg-surface-2" aria-hidden="true">
            <span class="block h-full rounded-full {loadTone(v ?? 0, up)}" style="width: {Math.min(100, v ?? 0)}%"></span>
          </dd>
          <dd class="mt-1 text-[11.5px] text-faint">add at {up}% · remove at {down}%</dd>
          <dd class="text-[11.5px] text-faint">of the pool's {plural(st.ready ?? 0, 'ready node')}</dd></div>
      {/each}
    </dl>

    {#if error}<p role="alert" class="mt-4 rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}
    {#if st.error}
      <p class="mt-4 flex items-start gap-2 rounded-xl border border-bad/30 bg-bad/5 px-4 py-3 text-[13px] text-bad"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{st.error}</span></p>
    {/if}
    {#if d.text}
      <p class="mt-4 flex flex-wrap items-center gap-2 rounded-xl border border-line px-4 py-3 text-[13px]">
        {#if dry}<span class="rounded-full bg-warn/10 px-2 py-0.5 text-[11.5px] font-medium text-warn">dry run: nothing was changed</span>{/if}
        <span class="font-medium">{d.action === 'up' ? 'Adding a server' : d.action === 'down' ? 'Removing a server' : 'No change'}</span>
        <span class="text-muted">{d.text}</span>
        {#if st.blocked_evals}<span class="text-warn">· {st.blocked_evals} blocked evaluation{st.blocked_evals === 1 ? '' : 's'}</span>{/if}
        {#if st.checked}<span class="ml-auto text-[12px] text-faint">checked {ago(st.checked)}</span>{/if}
        {#if dry}<button type="button" class="btn-ghost h-7 px-2 text-[12.5px]" onclick={() => (dry = null)}>Back</button>{/if}
      </p>
    {/if}

    {#snippet status(n)}
      {@const s = nodeStatus[n.status] ?? nodeStatus.ineligible}
      <span class="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11.5px] font-medium {s.tone}"><span class="size-1.5 rounded-full {s.dot}"></span>{s.label}</span>
    {/snippet}

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-nodes">
      <div class="border-b border-line px-5 py-3"><h2 id="h-nodes" class="text-[14px] font-semibold">Servers of this group</h2></div>
      {#if !made.length}
        <p class="px-5 py-8 text-center text-[13px] text-faint">{!st.checked ? 'Not checked yet.' : g.max === 0 ? 'None. The maximum is 0, so the group makes no servers.' : g.enabled ? 'None now. The group makes one when the pool runs out of room.' : 'None. The group is off.'}</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[13px]">
            <thead class="border-b border-line text-left">
              <tr class="[&>th]:label [&>th]:px-5 [&>th]:py-2.5 [&>th]:font-medium"><th scope="col">Server</th><th scope="col">Status</th><th scope="col" title="App instances placed on the node (Nomad allocations)">Instances</th><th scope="col">Type</th></tr>
            </thead>
            <tbody class="divide-y divide-line">
              {#each made as n (n.name)}
                {@const leaving = (g.removing ?? []).some((r) => r.name === n.name)}
                <tr>
                  <th scope="row" class="mono px-5 py-3 text-left text-[12.5px] font-medium">{n.name}</th>
                  <td class="px-5 py-3">{@render status(n)}
                    {#if leaving}<span class="ml-1.5 text-[12px] text-warn">being removed</span>{/if}
                    {#if n.volumes}<span class="ml-1.5 text-[12px] text-muted" title="{plural(n.volumes, 'volume')} on its disk: the group never removes this server. Move or delete the data first.">holds data, kept</span>{/if}</td>
                  <td class="px-5 py-3 tabular-nums text-muted">{n.node_id ? n.allocs : '—'}</td>
                  <td class="px-5 py-3 text-[12.5px] text-muted">{n.server_type || providers[groupProvider(g)].server} <span class="text-faint">#{n.server_id}</span></td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
      {#if others.length}
        <details class="border-t border-line">
          <summary class="cursor-pointer px-5 py-3 text-[13px] text-muted hover:text-ink">{plural(others.length, 'other node')} in pool {g.node_pool}, not made by this group</summary>
          <p class="px-5 text-[12.5px] text-faint">Their room and load count for when to add a server. The group never removes them, and its range does not include them.</p>
          <ul class="divide-y divide-line px-5 pb-2 pt-1">
            {#each others as n (n.name)}
              <li class="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5 text-[13px]">
                <span class="mono min-w-0 flex-1 truncate text-[12.5px]">{n.name}</span>{@render status(n)}
                <span class="w-24 text-right tabular-nums text-[12.5px] text-muted">{plural(n.allocs, 'instance')}</span>
              </li>
            {/each}
          </ul>
        </details>
      {/if}
    </section>

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-events">
      <div class="border-b border-line px-5 py-3"><h2 id="h-events" class="text-[14px] font-semibold">Activity</h2></div>
      {#if !g.events?.length}
        <p class="px-5 py-8 text-center text-[13px] text-faint">Nothing yet.</p>
      {:else}
        <ol class="divide-y divide-line">
          {#each g.events as e, i (i)}
            {@const t = eventTone[e.type] ?? eventTone.config}
            <li class="flex items-start gap-3 px-5 py-2.5 text-[13px]">
              <Icon name={t.icon} class="mt-0.5 size-3.5 shrink-0 {t.tone}" />
              <span class="min-w-0 flex-1 {e.type === 'error' ? 'text-bad' : ''}">{e.message}</span>
              <time class="shrink-0 text-[12px] text-faint" datetime={e.time} title={new Date(e.time).toLocaleString()}>{ago(e.time)}</time>
            </li>
          {/each}
        </ol>
      {/if}
    </section>
  {/if}
</div>

<Modal bind:open={delOpen} title="Delete autoscaling group {name}?">
  <p>Only a group without servers can be deleted: set its minimum and maximum to 0 first and wait until its servers are removed. Nodes you added yourself stay.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy === 'delete'} onclick={del}>{busy === 'delete' ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
