<script>
  import { plural } from '../lib/plural.js'
  // Cluster (admin): Nomad nodes with roles, versions and load, the Raft
  // servers' health, drain / eligibility, a join command for new client
  // nodes, and removing nodes that are gone.
  import Icon from '../components/Icon.svelte'
  import ActionMenu from '../components/ActionMenu.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Copy from '../components/Copy.svelte'
  import Field from '../components/form/Field.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import ClusterUpgrades from '../components/ClusterUpgrades.svelte'
  import History from '../components/History.svelte'
  import HealthChecks from '../components/HealthChecks.svelte'
  import ClusterVolumes from '../components/ClusterVolumes.svelte'
  import ClusterCapacity from '../components/ClusterCapacity.svelte'
  import SizePresets from '../components/SizePresets.svelte'
  import ControlPlane from '../components/ControlPlane.svelte'
  import NodeMaintenance from '../components/NodeMaintenance.svelte'
  import NodeMeta from '../components/NodeMeta.svelte'
  import NetworkIsolation from '../components/NetworkIsolation.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import Choice from '../components/form/Choice.svelte'
  import CloudMachine from '../components/CloudMachine.svelte'
  import CloudAccountModal from '../components/CloudAccountModal.svelte'
  import { providers } from '../lib/autoscaling.js'

  let c = $state(null)
  let error = $state(null)
  async function load() {
    try { c = await api.cluster(); error = null } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 10000)
    return () => clearInterval(t)
  })

  const nodes = $derived(c?.nodes ?? [])
  const ready = $derived(nodes.filter((n) => n.status === 'ready').length)
  const leader = $derived(c?.servers?.find((s) => s.leader))
  const versions = $derived([...new Set(nodes.filter((n) => n.status === 'ready').map((n) => n.nomad_version))].sort())
  const totals = $derived(nodes.filter((n) => n.status === 'ready').reduce((a, n) => ({ cpu: a.cpu + n.cpu, cpuUsed: a.cpuUsed + n.cpu_used, mem: a.mem + n.memory_mb, memUsed: a.memUsed + n.memory_used_mb }), { cpu: 0, cpuUsed: 0, mem: 0, memUsed: 0 }))
  const share = (used, total) => (total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0)
  const gb = (mb) => (mb >= 1024 ? `${(mb / 1024).toFixed(mb >= 10240 ? 0 : 1)} GB` : `${mb} MB`)
  const ghz = (mhz) => `${(mhz / 1000).toFixed(1)} GHz`
  const nodeState = (n) => n.status !== 'ready' ? { label: n.status, tone: 'text-bad' }
    : n.drain ? { label: 'draining', tone: 'text-warn' }
    : !n.eligible ? { label: 'ineligible', tone: 'text-warn' }
    : { label: 'ready', tone: 'text-ok' }

  // ---- actions ----
  let busy = $state('')
  async function act(n, what, fn, msg) {
    busy = n.id + what
    try { await fn(); toast(msg); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  let drainOf = $state(null)
  let drainOpen = $state(false)
  // Add-ons with one server on the node: a volume does not follow a drain.
  const movable = ['postgres', 'mysql', 'mariadb', 'mongodb']
  const onlyHere = $derived(drainOf ? fleet.dbs.filter((d) => d.node === drainOf.name && !d.replicas) : [])
  let deadline = $state(600)
  function drain() {
    const n = drainOf
    drainOpen = false
    act(n, 'drain', () => api.drainNode(n.id, +deadline), `Draining ${n.name}`)
  }
  let maint = $state()
  let metaDlg = $state()
  // Meta keys shown on a node's row: not the ones it shows already (edge,
  // public IP) or Nomad's own connect.* settings.
  // Everything else a ready node offers sits in its menu.
  const nodeMenu = (n) => [
    !(n.drain || !n.eligible) && { label: 'Drain…', icon: 'box', dialog: true, disabled: !!busy, title: 'Move its app instances to other nodes', onclick: () => { deadline = 600; drainOf = n; drainOpen = true } },
    !(n.drain || !n.eligible) && { label: 'Take no new instances', icon: 'pause', disabled: !!busy, title: 'Running ones stay', onclick: () => act(n, 'inel', () => api.nodeEligibility(n.id, false), `${n.name}: no new instances`) },
    !(n.drain || !n.eligible) && { label: 'Schedule maintenance…', icon: 'clock', dialog: true, disabled: !!busy, title: 'Drain it for a window, now or later; eligible again after', onclick: () => maint?.schedule(n) },
    { label: 'Labels (node meta)…', icon: 'settings', dialog: true, title: 'Labels such as zone=a for placement', onclick: () => metaDlg?.edit(n) },
    n.machine && { label: 'Remove and delete its server…', icon: 'trash', dialog: true, danger: true, disabled: !!busy || n.eligible, title: n.eligible ? 'Drain the node first' : `Deletes the server at ${cloudOf(n.machine)}`, onclick: () => askRemove(n) },
  ]
  const labelsOf = (n) => Object.entries(n.meta ?? {}).filter(([k]) => !k.startsWith('flotila_') && !k.startsWith('connect.')).sort(([a], [b]) => a.localeCompare(b))
  let windows = $state([])
  const windowOf = (n) => windows.find((w) => w.node_id === n.id && w.status === 'active') ?? windows.find((w) => w.node_id === n.id && w.status === 'scheduled')
  let removeOf = $state(null)
  let removeOpen = $state(false)
  let removeError = $state('')
  let hasVolumes = $state(false) // the server refused: data would be lost
  let loseData = $state(false)
  const cloudOf = (m) => providers[m.provider]?.name ?? m.provider
  function askRemove(n) { removeOf = n; removeError = ''; hasVolumes = loseData = false; removeOpen = true }
  // n: a node, or a machine that never joined (no id).
  async function remove() {
    const n = removeOf
    busy = (n.id ?? n.name) + 'remove'; removeError = ''
    try {
      await (n.id ? api.removeNode(n.id, loseData) : api.removeMachine(n.name))
      removeOpen = false; toast(`Removed ${n.name}`); await load()
    } catch (e) {
      hasVolumes = / volumes, /.test(e.message)
      if (!hasVolumes) removeError = e.message
    } finally { busy = '' }
  }

  let addOpen = $state(false)
  // What the new machine is for: 'survive' = a server (it keeps a copy of the
  // cluster's state), 'capacity' = a client. Three servers survive one failure.
  let add = $state({ purpose: 'capacity', pool: 'default', edge: false })
  const servers = $derived(c?.servers?.length ?? 0)
  const missing = $derived(c && !c.servers_error && servers > 0 ? Math.max(0, 3 - servers) : 0)
  const resilience = $derived(
    !missing ? ''
      : servers === 2 ? 'Two servers do not survive a failure: when either is lost, apps on the other keep running, but nothing can be changed. Add one more machine.'
      : nodes.length > 1 ? 'One server manages this cluster: when it is lost, apps on the other machines keep running, but nothing can be changed. Add two more servers.'
      : 'Everything runs on one machine: when it is lost, everything stops. Add two more machines to survive a failure.')
  const serverCommand = 'curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --join-command'
  let join = $state(null)
  let joining = $state(false)
  async function makeJoin(e) {
    e?.preventDefault()
    joining = true
    try { join = await api.joinCommand({ pool: add.pool.trim() || 'default', edge: add.edge }) } catch (e) { toast(e.message, 'bad') } finally { joining = false }
  }
  async function openAdd() {
    add = { purpose: missing ? 'survive' : 'capacity', pool: 'default', edge: false }
    join = null; made = ''; addError = ''
    await loadAccounts()
    how = accounts.length ? 'cloud' : 'own'
    addOpen = true
  }
  // A client can be made in a cloud account, or be a machine of one's own.
  let how = $state('cloud')
  let accounts = $state(null)
  let accountOpen = $state(false)
  let pick = $state(null)
  let price = $state('')
  let made = $state('') // the name of the machine just made
  let addError = $state('')
  async function loadAccounts() { try { accounts = await api.clouds() } catch { accounts = [] } }
  const joined = $derived(nodes.find((n) => n.name === made && n.status === 'ready'))
  const lateOne = $derived(c?.machines?.find((m) => m.name === made)?.late)
  function connect() { addOpen = false; accountOpen = true }
  async function connected() { addOpen = true; add.purpose = 'capacity'; how = 'cloud'; await loadAccounts() }
  async function create(e) {
    e.preventDefault()
    if (how === 'own') return makeJoin()
    joining = true; addError = ''
    try {
      made = (await api.createNode({ ...pick, pool: add.pool.trim() || 'default', edge: add.edge })).name
      load()
    } catch (e) { addError = e.message } finally { joining = false }
  }
</script>

<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Cluster</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="row-text">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">Cluster</h1>
        <HelpLink class="ml-1" key="page.cluster" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">The machines flotila runs on: Nomad servers keep the state (a majority must be up), every node runs apps, edge nodes take the traffic. Drain a node before maintenance; its apps move to the others.</p>
    </div>
    <a class="btn-ghost border border-line" href={href.groups()}><Icon name="cpu" class="size-3.5" />Autoscaling</a>
    <button type="button" class="btn-primary" onclick={openAdd}><Icon name="plus" class="size-3.5" />Add node</button>
  </div>

  {#if error && c}<ErrorState {error} retry={load} what="the cluster" compact class="mt-4" />{/if}

  {#if c === null}
    {#if error}<ErrorState {error} retry={load} what="the cluster" class="mt-6" />{:else}<Skeleton kind="cards" rows={4} h="h-24" cols="sm:grid-cols-2 lg:grid-cols-4" class="mt-6" /><Skeleton rows={4} class="mt-4" />{/if}
  {:else}
    {#if resilience}
      <div class="mt-6 flex flex-wrap items-center gap-3 rounded-lg bg-warn/10 px-4 py-3 text-[13px]" role="note">
        <Icon name="alert" class="size-4 shrink-0 text-warn" />
        <p class="min-w-0 flex-1 basis-60">{resilience}</p>
      </div>
    {/if}
    <!-- Summary -->
    <div class="mt-6 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <div class="card p-4">
        <p class="label">Nodes</p>
        <p class="mt-1 text-[22px] font-semibold tracking-tight">{ready}<span class="text-[14px] font-normal text-muted"> / {nodes.length} ready</span></p>
        <p class="mt-0.5 text-[12px] text-faint">{plural(nodes.filter((n) => n.server).length, 'server')} · {nodes.filter((n) => n.edge).length} edge</p>
      </div>
      <div class="card p-4">
        <p class="label">Raft</p>
        {#if c.servers_error}
          <p class="mt-1 text-[13px] text-bad">{c.servers_error}</p>
        {:else}
          <p class="mt-1 flex items-center gap-2 text-[22px] font-semibold tracking-tight">
            <span class={c.healthy ? 'text-ok' : 'text-bad'}><Icon name={c.healthy ? 'check' : 'alert'} class="size-5" /></span>{c.healthy ? 'Healthy' : 'Degraded'}
          </p>
          <p class="mt-0.5 text-[12px] text-faint">{plural(c.servers.length, 'server')} · survives {plural(c.failure_tolerance, 'failure')}{leader ? ` · leader ${leader.name.replace(/\.global$/, '')}` : ''}</p>
        {/if}
      </div>
      <div class="card p-4">
        <p class="label">Reserved</p>
        <div class="mt-2 space-y-1.5 text-[12px]">
          {#each [['CPU', share(totals.cpuUsed, totals.cpu), `${ghz(totals.cpuUsed)} of ${ghz(totals.cpu)}`], ['Memory', share(totals.memUsed, totals.mem), `${gb(totals.memUsed)} of ${gb(totals.mem)}`]] as [k, p, t] (k)}
            <div class="flex items-center gap-2" title={t}><span class="w-12 text-muted">{k}</span>
              <span class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {p >= 85 ? 'bg-warn' : 'bg-accent'}" style="width: {p}%"></span></span>
              <span class="mono w-9 text-right text-muted">{p}%</span></div>
          {/each}
        </div>
      </div>
      <div class="card p-4">
        <p class="label">Nomad</p>
        <p class="mono mt-1 text-[16px] font-semibold">{versions.join(', ') || '—'}</p>
        <p class="mt-0.5 text-[12px] {versions.length > 1 ? 'text-warn' : 'text-faint'}">{versions.length > 1 ? 'Mixed versions: an upgrade is in progress or unfinished' : 'Same version everywhere'}</p>
        {#if c.scheduler}
          <p class="mt-1 text-[12px] text-faint" title={c.scheduler.hint ? `Turn it on: ${c.scheduler.hint}` : 'Services may burst above their reserved memory (memory_max_mb)'}>
            Memory oversubscription <span class={c.scheduler.memory_oversubscription ? 'text-ok' : 'text-muted'}>{c.scheduler.memory_oversubscription ? 'on' : 'off'}</span>
            · <span title={c.scheduler.preemption ? 'A database without room on its node takes the room of apps, which move to other nodes' : 'Databases wait for room on their node. Turn it on: nomad operator scheduler set-config -preempt-service-scheduler=true'}>databases first <span class={c.scheduler.preemption ? 'text-ok' : 'text-muted'}>{c.scheduler.preemption ? 'on' : 'off'}</span></span>
          </p>
        {/if}
      </div>
    </div>

    <HealthChecks />

    <!-- Nodes -->
    <section class="card mt-4 overflow-x-auto" aria-labelledby="h-nodes">
      <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
        <h2 id="h-nodes" class="mr-auto text-[14px] font-semibold">Nodes</h2>
      </div>
      <table class="w-full text-left text-[13px]">
        <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-3.5 first:pl-5 last:pr-5 py-2.5 font-medium">Node</th><th class="px-3.5 first:pl-5 last:pr-5 py-2.5 font-medium">Status</th><th class="px-3.5 first:pl-5 last:pr-5 py-2.5 font-medium">CPU</th><th class="px-3.5 first:pl-5 last:pr-5 py-2.5 font-medium">Memory</th><th class="px-3.5 first:pl-5 last:pr-5 py-2.5 font-medium">Versions</th><th class="px-3.5 first:pl-5 last:pr-5 py-2.5"><span class="sr-only">Actions</span></th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each c.machines ?? [] as m (m.name)}
            <tr class="align-top">
              <td class="px-3.5 first:pl-5 last:pr-5 py-3">
                <p class="mono whitespace-nowrap font-medium">{m.name}</p>
                <p class="mt-0.5 whitespace-nowrap text-[11.5px] text-faint">{cloudOf(m)} {m.type} · {m.location}</p>
              </td>
              <td class="px-3.5 first:pl-5 last:pr-5 py-3" colspan="4">
                {#if m.late}<span class="font-medium text-bad">has not joined</span>
                  <p class="mt-0.5 text-[11.5px] text-faint">Made {ago(m.at)}. Why is in <span class="mono">/var/log/flotila-join.log</span> on it. Remove it and add another.</p>
                {:else}<span class="inline-flex items-center gap-1.5 font-medium text-info"><Icon name="rotate" class="size-3.5 animate-spin" />joining</span>
                  <p class="mt-0.5 text-[11.5px] text-faint">Made {ago(m.at)}; installing takes a few minutes.</p>{/if}
              </td>
              <td class="px-3.5 first:pl-5 last:pr-5 py-3 text-right"><button type="button" class="btn-ghost h-8 text-[12.5px] hover:!text-bad" onclick={() => askRemove(m)} disabled={!!busy}>Remove<span class="sr-only"> {m.name}</span></button></td>
            </tr>
          {/each}
          {#each nodes as n (n.id)}
            {@const st = nodeState(n)}
            <tr class="align-top">
              <td class="px-3.5 first:pl-5 last:pr-5 py-3">
                <p class="mono whitespace-nowrap font-medium">{n.name}</p>
                <p class="mono mt-0.5 whitespace-nowrap text-[11.5px] text-faint">{n.address}{n.public_ip ? ` · ${n.public_ip}` : ''}</p>
                <p class="mt-1 flex flex-wrap gap-1">
                  {#if n.server}<span class="rounded bg-accent/10 px-1.5 py-px text-[11px] font-medium text-accent">server</span>{/if}
                  {#if n.edge}<span class="rounded bg-surface-2 px-1.5 py-px text-[11px] text-muted">edge</span>{/if}
                  {#if n.pool !== 'default'}<span class="mono rounded bg-surface-2 px-1.5 py-px text-[11px] text-muted">pool {n.pool}</span>{/if}
                  {#if n.machine}<span class="rounded bg-surface-2 px-1.5 py-px text-[11px] text-muted" title="{n.machine.group ? `The autoscaling group ${n.machine.group}` : 'flotila'} made this server in the cloud account {n.machine.cloud}: removing the node deletes it">{cloudOf(n.machine)} {n.machine.type}</span>{/if}
                  {#if n.arch}<span class="mono rounded bg-surface-2 px-1.5 py-px text-[11px] text-muted" title="CPU architecture: apps built with source.platforms run on nodes of their architectures">{n.arch}</span>{/if}
                  {#each n.devices ?? [] as d (`${d.vendor}/${d.type}/${d.model}`)}
                    <span class="rounded bg-info/10 px-1.5 py-px text-[11px] font-medium text-info" title="{d.vendor}/{d.type}: {d.healthy} of {d.count} healthy, {d.used ?? 0} in use">{d.count}× {d.model || `${d.vendor} ${d.type}`}{d.used ? ` · ${d.used} used` : ''}{d.healthy < d.count ? ` · ${d.count - d.healthy} unhealthy` : ''}</span>
                  {/each}
                </p>
                {#if labelsOf(n).length}
                  {@const ls = labelsOf(n)}
                  <p class="mt-1 flex max-w-sm flex-wrap gap-1">
                    {#each ls.slice(0, 4) as [k, v] (k)}
                      <span class="mono max-w-48 truncate rounded border border-line px-1.5 py-px text-[11px] text-muted" title={`node meta ${k}=${v}: placement.spread and \${meta.${k}} read it`}>{k}={v}</span>
                    {/each}
                    {#if ls.length > 4}<button type="button" class="rounded px-1 text-[11px] text-accent hover:underline" onclick={() => metaDlg?.edit(n)} title={ls.slice(4).map(([k, v]) => `${k}=${v}`).join('\n')}>+{ls.length - 4} more</button>{/if}
                  </p>
                {/if}
              </td>
              <td class="px-3.5 first:pl-5 last:pr-5 py-3">
                <span class="font-medium {st.tone}">{st.label}</span>
                <p class="mt-0.5 text-[11.5px] text-faint"><span title="Nomad allocations, the platform's own included">{plural(n.allocs, 'instance')}</span>{n.drain?.deadline ? ` · stop by ${new Date(n.drain.deadline).toLocaleTimeString()}` : ''}</p>
                {#if windowOf(n)}
                  {@const w = windowOf(n)}
                  <p class="mt-0.5 text-[11.5px] {w.status === 'active' ? 'text-warn' : 'text-info'}" title={w.reason}>{w.status === 'active' ? `maintenance until ${new Date(w.end).toLocaleString()}` : `maintenance ${new Date(w.start).toLocaleString()}`}</p>
                {/if}
                {#if !n.docker_healthy && n.status === 'ready'}<p class="mt-0.5 text-[11.5px] text-bad">Docker unhealthy</p>{/if}
              </td>
              {#each [[n.cpu_used, n.cpu, ghz], [n.memory_used_mb, n.memory_mb, gb]] as [u, t, f], i (i)}
                {@const p = share(u, t)}
                <td class="min-w-28 px-3.5 first:pl-5 last:pr-5 py-3" title="{f(u)} reserved of {f(t)}">
                  <div class="flex items-center gap-2"><span class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {p >= 85 ? 'bg-warn' : 'bg-accent'}" style="width: {p}%"></span></span><span class="mono w-9 text-right text-[12px] text-muted">{p}%</span></div>
                  <p class="mt-0.5 text-[11.5px] text-faint">{f(t)}</p>
                </td>
              {/each}
              <td class="mono whitespace-nowrap px-3.5 first:pl-5 last:pr-5 py-3 text-[11.5px] text-muted">
                <p>Nomad {n.nomad_version}</p>
                {#if n.consul_version}<p>Consul {n.consul_version}</p>{/if}
                {#if n.docker_version}<p>Docker {n.docker_version}</p>{/if}
                {#if n.agent?.state === 'running'}<p class="text-accent" title={n.agent.message}>upgrading…</p>
                {:else if !n.agent && n.status === 'ready'}<p class="text-faint" title="No node agent: upgrades from flotila skip this node">no agent</p>{/if}
              </td>
              <td class="px-3.5 first:pl-5 last:pr-5 py-3">
                <div class="flex justify-end gap-1 whitespace-nowrap">
                  {#if n.status === 'down' || n.status === 'disconnected'}
                    <button type="button" class="btn-ghost h-8 text-[12.5px] hover:!text-bad" onclick={() => askRemove(n)} disabled={!!busy}>Remove</button>
                  {:else if n.drain || !n.eligible}
                    <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" disabled={!!busy}
                      onclick={() => act(n, 'undrain', () => api.undrainNode(n.id), `${n.name} takes new instances again`)}>{n.drain ? 'Cancel drain' : 'Resume'}</button>
                  {/if}
                  {#if n.status === 'ready'}<ActionMenu label="Actions for {n.name}" items={nodeMenu(n)} />{/if}
                </div>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </section>

    <NodeMaintenance bind:this={maint} bind:windows {nodes} onchange={load} />
    <NodeMeta bind:this={metaDlg} onchange={load} />

    <ClusterCapacity {nodes} scheduler={c.scheduler} onchange={load} />

    <SizePresets />

    <ClusterVolumes />

    <section class="mt-6" aria-labelledby="h-metrics">
      <h2 id="h-metrics" class="mb-1 text-[15px] font-semibold">Metrics</h2>
      <History kind="cluster" />
    </section>

    <ControlPlane />

    {#if !c.servers_error && c.servers.length}
      <section class="card mt-4 overflow-x-auto" aria-labelledby="h-srv">
        <h2 id="h-srv" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Servers</h2>
        <table class="w-full text-left text-[13px]">
          <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2.5 font-medium">Server</th><th class="px-5 py-2.5 font-medium">Address</th><th class="px-5 py-2.5 font-medium">Version</th><th class="px-5 py-2.5 font-medium">Role</th><th class="px-5 py-2.5 font-medium">Health</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each c.servers as s (s.name)}
              <tr>
                <td class="mono whitespace-nowrap px-5 py-2.5">{s.name}</td>
                <td class="mono px-5 py-2.5 text-muted">{s.address}</td>
                <td class="mono px-5 py-2.5 text-muted">{s.version}</td>
                <td class="px-5 py-2.5">{#if s.leader}<span class="rounded-full bg-accent/10 px-2 py-0.5 text-[11.5px] font-medium text-accent">Leader</span>{:else}{s.voter ? 'Voter' : 'Non-voter'}{/if}</td>
                <td class="px-5 py-2.5">{#if s.healthy}<span class="inline-flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />Healthy{#if s.stable_since}<span class="text-faint">· since {ago(s.stable_since)}</span>{/if}</span>
                  {:else}<span class="inline-flex items-center gap-1.5 text-bad"><Icon name="alert" class="size-3.5" />{s.serf_status === 'alive' ? 'Unhealthy' : s.serf_status}</span>{/if}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </section>
    {/if}

    <ClusterUpgrades {nodes} onchange={load} />

    <NetworkIsolation />
  {/if}
</div>

<Modal bind:open={drainOpen} title="Drain {drainOf?.name}?">
  <p>Its app instances move to other nodes, respecting each app's update settings; it takes no new ones. The edge and other platform services keep running on it. Cancel the drain to bring it back.</p>
  <label class="mt-4 block text-[13px] font-medium" for="dr-deadline">Stop what is left after</label>
  <select id="dr-deadline" class="input mt-1.5 w-56" bind:value={deadline}>
    <option value={600}>10 minutes</option><option value={1800}>30 minutes</option><option value={3600}>1 hour</option><option value={0}>Now (stop everything)</option>
  </select>
  {#if onlyHere.length}
    <div class="mt-4 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2.5 text-[13px]">
      <p class="font-medium">{onlyHere.length === 1 ? 'One add-on has its data only here and stops' : `${onlyHere.length} add-ons have their data only here and stop`} until the drain ends:</p>
      <ul class="mt-1.5 space-y-1">
        {#each onlyHere.slice(0, 8) as d (d.id)}
          <li class="flex flex-wrap items-baseline gap-x-2"><a class="font-medium hover:underline" href={href.db(d.id)}>{d.name}</a><span class="text-muted">{d.project} / {d.environment}</span>{#if movable.includes(d.kind)}<a class="ml-auto text-accent hover:underline" href={href.moveDb(d.id)}>Move it first…<span class="sr-only"> {d.name}</span></a>{/if}</li>
        {/each}
        {#if onlyHere.length > 8}<li class="text-muted">and {onlyHere.length - 8} more</li>{/if}
      </ul>
    </div>
  {/if}
  {#if drainOf?.server}<p class="mt-3 text-[13px] text-warn">This node is also a Nomad server: draining moves its apps, but the server keeps voting in Raft.</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (drainOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={drain}>Drain</button>
  {/snippet}
</Modal>

<Modal bind:open={removeOpen} title="Remove {removeOf?.name}?">
  {#if !removeOf?.id}
    <p>It has not joined the cluster. Its server at {removeOf && cloudOf(removeOf)} is deleted.</p>
  {:else if removeOf.machine}
    <p>The node leaves the cluster and its server at {cloudOf(removeOf.machine)} ({[removeOf.machine.type, removeOf.machine.location].filter(Boolean).join(', ')}) is deleted with everything on its disk.</p>
    {#if removeOf.machine.group}<p class="mt-2 text-muted">The autoscaling group {removeOf.machine.group} made it and may make another one while it is on.</p>{/if}
  {:else}
    <p>flotila forgets the node: it is down and its app instances have been replaced elsewhere. If the machine comes back with its Nomad agent, it registers again.</p>
  {/if}
  {#if hasVolumes}
    <div class="mt-4 rounded-lg border border-bad/40 bg-bad/10 px-3 py-2.5 text-[13px]" role="alert">
      <p>Volumes of add-ons or apps are on this node. Move them to another node first, or their data is lost.</p>
      <label class="mt-2 flex items-start gap-2 font-medium"><input type="checkbox" class="mt-0.5" bind:checked={loseData} />Delete the data, too</label>
    </div>
  {/if}
  {#if removeError}<p role="alert" class="mt-3 text-[13px] text-bad">{removeError}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (removeOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove} disabled={!!busy || (hasVolumes && !loseData)}>{removeOf?.machine || !removeOf?.id ? 'Remove and delete the server' : 'Remove'}</button>
  {/snippet}
</Modal>

<Modal bind:open={addOpen} title="Add a node">
  {#snippet children()}
    {#if !c?.join_available}
      <p>Other machines cannot join this cluster yet. They reach the first machine over a private network (the provider's, WireGuard or Tailscale), so it needs an address there. Run this on it with that address:</p>
      <pre class="mono mt-3 overflow-x-auto rounded-lg bg-surface-2 p-3 text-[12px]">curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh -s -- --private-ip &lt;its private address&gt;</pre>
      <p class="mt-3 text-[12px] text-faint">Then open this dialog again. <a class="text-accent hover:underline" href="https://flotila.dev/guide/install#growing-past-one-server" target="_blank" rel="noreferrer">Growing past one server</a></p>
    {:else if made}
      <p class="text-[13px]">flotila made the server <span class="mono">{made}</span>. It installs Docker, Nomad and Consul and joins by itself, which takes a few minutes. You can close this.</p>
      <p class="mt-3 text-[13px]" role="status">
        {#if joined}<span class="inline-flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />{made} has joined</span>
        {:else if lateOne}<span class="inline-flex items-center gap-1.5 text-bad"><Icon name="alert" class="size-3.5" />{made} has not joined; why is in /var/log/flotila-join.log on it</span>
        {:else}<span class="inline-flex items-center gap-1.5 text-muted"><Icon name="rotate" class="size-3.5 animate-spin" />Waiting for {made}…</span>{/if}
      </p>
    {:else if !join}
      <form id="join-form" class="grid grid-cols-[minmax(0,1fr)] gap-4 text-ink" onsubmit={create}>
        <fieldset class="grid gap-2">
          <legend class="mb-1.5 text-[13px] font-medium">What is it for?</legend>
          <label class="flex items-start gap-2 text-[13px]"><input type="radio" class="mt-0.5" name="j-purpose" value="survive" bind:group={add.purpose} /><span><span class="font-medium">Survive a failure</span><span class="block text-[12px] text-faint">Runs apps and keeps a copy of the cluster's state (a server). {missing ? `${missing} more to survive losing a machine.` : 'Three survive losing one, five survive two.'}</span></span></label>
          <label class="flex items-start gap-2 text-[13px]"><input type="radio" class="mt-0.5" name="j-purpose" value="capacity" bind:group={add.purpose} /><span><span class="font-medium">More capacity</span><span class="block text-[12px] text-faint">Only runs apps (a client). Any number of them.</span></span></label>
        </fieldset>
        {#if add.purpose === 'survive'}
          <p class="text-[13px] text-muted">Use a fresh Debian or Ubuntu machine on the cluster's private network.</p>
          <div>
            <p class="text-[13px]">1. Run this on the first machine, the one flotila was installed on:</p>
            <div class="relative mt-2">
              <pre class="mono whitespace-pre-wrap rounded-lg bg-surface-2 p-3 pr-10 text-[11.5px] leading-relaxed">{serverCommand}</pre>
              <div class="absolute right-1.5 top-1.5"><Copy text={serverCommand} label="Copy the command" /></div>
            </div>
            <p class="mt-3 text-[13px]">2. It prints a command. Run that on the new machine{#if !missing}, with <code class="mono">--server</code> added at its end{/if}.</p>
            <p class="mt-3 text-[12px] text-faint">flotila cannot print the second command here: it gives access to the cluster's keys, which stay on the servers.</p>
          </div>
        {:else}
        <Choice bind:value={how} label="Where the machine comes from" disabled={joining} options={[
          { value: 'cloud', title: 'Create it for me', sub: 'At Hetzner or DigitalOcean, joins by itself', icon: 'cloud' },
          { value: 'own', title: 'My own machine', sub: 'One command to run on it', icon: 'server' }]} />
        {#if how === 'own'}
          <p class="text-[13px] text-muted">Use a fresh Debian or Ubuntu machine on the cluster's private network.</p>
        {:else if !accounts}
          <p role="status" class="text-[13px] text-muted">Loading…</p>
        {:else if !accounts.length}
          <div class="rounded-lg border border-line bg-surface-2 p-4 text-[13px]">
            <p class="text-muted">flotila needs an API token of the cloud your cluster runs in.</p>
            <button type="button" class="btn-outline mt-3" onclick={connect}><Icon name="plus" class="size-3.5" />Add a cloud account</button>
          </div>
        {:else}
          <CloudMachine {accounts} load={api.nodeCloud} near="Near the other nodes: apps and their add-ons talk a lot." disabled={joining} bind:pick bind:price />
        {/if}
        {#if how === 'own' || accounts?.length}
        <Field label="Node pool" id="j-pool" hint="Apps and autoscaling groups can target a pool; most clusters use default.">
          <input id="j-pool" class="input mono" bind:value={add.pool} list="j-pools" autocomplete="off" spellcheck="false" />
          <datalist id="j-pools">{#each c.pools as p (p)}<option value={p}></option>{/each}</datalist>
        </Field>
        <span class="flex items-center gap-2.5">
          <Toggle id="j-edge" label="Run the edge on it" bind:checked={add.edge} />
          <label for="j-edge" class="text-[13px]">Run the edge on it <span class="text-faint">(public ports 80 and 443; it joins edge DNS)</span></label>
        </span>
        {/if}
        {#if addError && how === 'cloud'}<p role="alert" class="text-[12.5px] text-bad">{addError}</p>{/if}
        {/if}
      </form>
    {:else}
      <p class="text-[13px]">Run this as root on the new machine. It is valid until {new Date(join.expires).toLocaleString()} and works for one or more machines; the node appears here once it registers.</p>
      <div class="relative mt-3">
        <pre class="mono overflow-x-auto rounded-lg bg-surface-2 p-3 pr-10 text-[11.5px] leading-relaxed">{join.command}</pre>
        <div class="absolute right-1.5 top-1.5"><Copy text={join.command} label="Copy the join command" /></div>
      </div>
      <p class="mt-3 text-[12px] text-faint">It contains secrets that let a machine join the cluster: share it only with whoever sets up the machine.</p>
      {#if join.legacy_token}
        <p class="mt-3 flex items-start gap-1.5 rounded-md bg-warn/10 px-3 py-2 text-[12px] text-warn" role="note"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>Its join token never expires: the first node last ran an older bootstrap.sh. Run bootstrap.sh v0.28.0 or newer there again to switch to join tokens that expire with the command (it revokes the old one).</span></p>
      {/if}
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if c?.join_available && !join && !made && add.purpose === 'capacity'}
      <button type="button" class="btn-ghost" onclick={() => (addOpen = false)}>Cancel</button>
      <button type="submit" form="join-form" class="btn-primary" disabled={joining || (how === 'cloud' && !pick)}>{how === 'own' ? (joining ? 'Making…' : 'Make join command') : joining ? 'Creating the server…' : `Create node${price ? ` · ${price}/month` : ''}`}</button>
    {:else}
      <button type="button" class="btn-primary" onclick={() => (addOpen = false)}>Done</button>
    {/if}
  {/snippet}
</Modal>

<CloudAccountModal bind:open={accountOpen} onsaved={connected} />
