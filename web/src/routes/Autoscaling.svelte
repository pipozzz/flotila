<script>
  // Cluster autoscaling groups: node pools whose node count flotila keeps
  // between min and max with Hetzner Cloud servers or DigitalOcean droplets.
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import CloudAccountModal from '../components/CloudAccountModal.svelte'
  import { toast } from '../lib/toast.svelte.js'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { decision, pct, loadTone, madeByGroup, providers, groupProvider, serversLine } from '../lib/autoscaling.js'

  let list = $state(null)
  let clouds = $state(null)
  let error = $state(null)
  async function load() {
    try { [list, clouds] = await Promise.all([api.groups(), api.clouds()]); error = null } catch (e) { error = e }
  }
  let cloudOpen = $state(false)
  let cloudAccount = $state(null) // replacing its token
  let cloudProvider = $state('hetzner')
  let delCloud = $state(null)
  let deleting = $state(false)
  async function removeCloud() {
    deleting = true
    try { await api.deleteCloud(delCloud); toast(`Cloud account ${delCloud} deleted`); delCloud = null; load() }
    catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
  const usedBy = (c) => (list ?? []).filter((g) => g.cloud === c).map((g) => g.name)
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
      <div class="flex items-center gap-1.5">
        <h1 class="text-[26px] font-semibold tracking-tight">Cluster autoscaling</h1>
        <HelpLink key="page.autoscaling" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Each group keeps a Nomad node pool between a minimum and a maximum number of nodes. It adds a Hetzner Cloud server or a DigitalOcean droplet when the pool runs out of room and removes servers it made when they sit idle. Nodes you added yourself are never removed.</p>
    </div>
    <a class="btn-primary" href={href.newGroup()}><Icon name="plus" class="size-3.5" />New group</a>
  </div>

  {#if error && list}<ErrorState {error} retry={load} what="the autoscaling groups" compact class="mt-4" />{/if}

  {#if list === null}
    {#if error}<ErrorState {error} retry={load} what="the autoscaling groups" class="mt-6" />{:else}<Skeleton rows={2} class="mt-6" />{/if}
  {:else if !list.length}
    <EmptyState icon="layers" title="No autoscaling groups yet" doc="https://flotila.dev/guide/autoscaling" class="mt-6">
      <p class="mt-1 max-w-md text-[13px] text-muted">For example: keep the <code class="mono">default</code> pool between 3 and 6 nodes, adding a <code class="mono">cpx32</code> in Nuremberg when reserved CPU passes 80%.</p>
      {#snippet action()}<a class="btn-primary" href={href.newGroup()}><Icon name="plus" class="size-3.5" />New group</a>{/snippet}
    </EmptyState>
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
                <span class="mono min-w-0 truncate text-[12px] text-faint" title={serversLine(g)}>pool {g.node_pool} · {providers[groupProvider(g)].name} · {serversLine(g)}</span>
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

  <section class="mt-10" aria-labelledby="h-clouds">
    <div class="flex flex-wrap items-end gap-3">
      <div class="min-w-0 flex-1">
        <h2 id="h-clouds" class="text-[17px] font-semibold">Cloud accounts</h2>
        <p class="mt-0.5 text-[13px] text-muted">API tokens of Hetzner Cloud projects and DigitalOcean teams. Groups make their servers in one, and their form lists what it offers: locations or regions, server types or sizes, networks or VPCs, firewalls, tags and SSH keys.</p>
      </div>
      <button type="button" class="btn-ghost" onclick={() => { cloudAccount = null; cloudProvider = 'hetzner'; cloudOpen = true }}><Icon name="plus" class="size-3.5" />Add account</button>
    </div>
    {#if clouds === null}
      {#if !error}<Skeleton rows={1} h="h-8" class="mt-4" />{/if}
    {:else if !clouds.length}
      <EmptyState icon="key" title="No cloud accounts yet" text="A group needs one: add the API token of the Hetzner Cloud project or DigitalOcean team your cluster runs in." doc="https://flotila.dev/guide/autoscaling#cloud-accounts" class="mt-4">
        {#snippet action()}<button type="button" class="btn-primary" onclick={() => { cloudAccount = null; cloudProvider = 'hetzner'; cloudOpen = true }}><Icon name="plus" class="size-3.5" />Add account</button>{/snippet}
      </EmptyState>
    {:else}
      <ul class="card mt-4 divide-y divide-line">
        {#each clouds as c (c.name)}
          {@const used = usedBy(c.name)}
          {@const pr = providers[c.provider] ?? providers.hetzner}
          <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3.5">
            <span class="flex size-8 items-center justify-center rounded-lg text-[11px] font-bold" style="background: color-mix(in srgb, {pr.color} 12%, transparent); color: {pr.color}" aria-hidden="true">{pr.short}</span>
            <div class="min-w-0 flex-1">
              <p class="truncate text-[14px] font-medium" title={c.name}>{c.name} <span class="ml-1 text-[12px] font-normal text-faint">{pr.name}</span></p>
              <p class="text-[12px] text-faint">added {ago(c.created)}{c.created_by ? ` by ${c.created_by}` : ''}{c.updated ? ` · token replaced ${ago(c.updated)}` : ''} · {used.length ? `used by ${used.join(', ')}` : 'not used'}</p>
            </div>
            <button type="button" class="btn-ghost h-8 px-3 text-[12.5px]" onclick={() => { cloudAccount = c.name; cloudProvider = c.provider; cloudOpen = true }}>Replace token</button>
            <button type="button" class="btn-ghost h-8 px-3 text-[12.5px] text-bad" disabled={used.length > 0} title={used.length ? 'Used by a group' : ''} onclick={() => (delCloud = c.name)}>Delete</button>
          </li>
        {/each}
      </ul>
    {/if}
  </section>
</div>

<CloudAccountModal bind:open={cloudOpen} account={cloudAccount} accountProvider={cloudProvider} onsaved={load} />
<Modal open={!!delCloud} title="Delete cloud account {delCloud}?">
  <p>flotila forgets the token of <span class="mono">{delCloud}</span>. The project or team and its servers are not touched.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delCloud = null)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={deleting} onclick={removeCloud}>{deleting ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
