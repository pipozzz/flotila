<script>
  // Edge entry (admin): a Hetzner Cloud load balancer whose targets follow
  // the healthy edge nodes, or a floating IP kept on one of them. One stable
  // public address for the cluster (the alternative to edge DNS).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let e = $state(undefined) // undefined: loading, null: not set up
  let loadError = $state('')
  async function load() {
    try { e = await api.edgeEntry(); loadError = '' } catch (err) {
      if (err.status === 404) { e = null; loadError = '' } else loadError = err.message
    }
  }
  load()
  $effect(() => { const t = setInterval(load, 15000); return () => clearInterval(t) })

  const st = $derived(e?.status)
  const nodes = $derived(st?.nodes ?? [])
  const healthy = $derived(nodes.filter((n) => n.healthy).length)
  const isLB = $derived(e?.kind === 'load_balancer')

  let open = $state(false)
  let ed = $state(null)
  let clouds = $state([])
  let opts = $state(null) // the cloud account's locations and networks
  let tried = $state(false)
  let saving = $state(false)
  const idRe = /^[0-9]{1,20}$/
  const errs = $derived(!ed ? {} : {
    ...(!ed.cloud ? { cloud: 'Pick a cloud account.' } : {}),
    ...(ed.kind === 'load_balancer' && ed.mode === 'existing' && !idRe.test(ed.load_balancer) ? { load_balancer: 'The load balancer’s ID (a number, in its URL in the Hetzner console).' } : {}),
    ...(ed.kind === 'load_balancer' && ed.mode === 'create' && !ed.location ? { location: 'Pick a location.' } : {}),
    ...(ed.kind === 'load_balancer' && ed.mode === 'create' && !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(ed.name) ? { name: 'Lowercase letters, digits and dashes.' } : {}),
    ...(ed.kind === 'floating_ip' && !idRe.test(ed.floating_ip) ? { floating_ip: 'The floating IP’s ID (a number).' } : {}),
  })

  async function openEdit() {
    ed = e ? { kind: e.kind, cloud: e.cloud, mode: 'existing', load_balancer: e.load_balancer ?? '', floating_ip: e.floating_ip ?? '',
      proxy_protocol: e.proxy_protocol, enabled: e.enabled, name: 'flotila-edge', type: 'lb11', location: '', network: '' }
      : { kind: 'load_balancer', cloud: '', mode: 'create', load_balancer: '', floating_ip: '', proxy_protocol: true, enabled: true,
        name: 'flotila-edge', type: 'lb11', location: '', network: '' }
    tried = false; open = true
    try {
      clouds = (await api.clouds()).filter((c) => c.provider === 'hetzner')
      if (!ed.cloud && clouds.length) ed.cloud = clouds[0].name
    } catch (err) { toast(err.message, 'bad') }
  }
  // Locations and networks for a new load balancer.
  $effect(() => {
    const c = ed?.cloud
    if (!open || !c || ed.mode !== 'create') return
    opts = null
    api.cloudOptions(c).then((o) => { if (ed?.cloud === c) opts = o }).catch((err) => toast(err.message, 'bad'))
  })

  async function save(ev) {
    ev?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, cloud: ed.cloud, enabled: ed.enabled }
    if (ed.kind === 'floating_ip') body.floating_ip = ed.floating_ip
    else {
      body.proxy_protocol = ed.proxy_protocol
      if (ed.mode === 'existing') body.load_balancer = ed.load_balancer
      else body.create = { name: ed.name, type: ed.type, location: ed.location, network: ed.network }
    }
    try {
      const fresh = !e
      e = await api.putEdgeEntry(body)
      toast(body.create ? `Load balancer ${e.load_balancer} created; the first sync runs within 30 seconds` : fresh ? 'Set up; the first sync runs within 30 seconds' : 'Saved')
      open = false
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }

  let syncing = $state(false)
  async function syncNow() {
    syncing = true
    try { e = await api.syncEdgeEntry(); toast(e.status.error ? 'Synced with problems' : 'Synced', e.status.error ? 'bad' : undefined) }
    catch (err) { toast(err.message, 'bad') } finally { syncing = false }
  }

  let delOpen = $state(false)
  async function doDelete() {
    try { await api.deleteEdgeEntry(); toast('No longer managed; the load balancer or floating IP stays as it is'); delOpen = false; e = null }
    catch (err) { toast(err.message, 'bad') }
  }

  const kinds = [
    { value: 'load_balancer', title: 'Load balancer', sub: 'Traffic spread over every healthy edge node; health checks by Hetzner.', icon: 'layers' },
    { value: 'floating_ip', title: 'Floating IP', sub: 'One address on one healthy edge node; moves when it fails.', icon: 'globe' },
  ]
</script>

<section class="mt-10" aria-labelledby="h-entry">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-entry" class="flex items-center gap-2 text-[18px] font-semibold tracking-tight">Edge entry
        {#if e}<span class="rounded-full px-2 py-0.5 text-[12px] font-medium {e.enabled ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{e.enabled ? 'On' : 'Paused'}</span>{/if}
      </h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">One public address in front of the edge: a Hetzner Cloud load balancer whose targets follow the healthy edge nodes, or a floating IP kept on one of them. Checked every 30 seconds; with no healthy node nothing changes.</p>
    </div>
    {#if e}
      <button type="button" class="btn-ghost border border-line" onclick={syncNow} disabled={syncing}><Icon name="rotate" class="size-3.5" />{syncing ? 'Syncing…' : 'Sync now'}</button>
      <button type="button" class="btn-ghost border border-line" onclick={openEdit}><Icon name="settings" class="size-3.5" />Edit</button>
      <button type="button" class="btn-ghost size-9 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Stop managing the edge entry" title="Remove" onclick={() => (delOpen = true)}><Icon name="x" class="size-4" /></button>
    {:else if e === null}
      <button type="button" class="btn-ghost border border-line" onclick={openEdit}><Icon name="plus" class="size-3.5" />Set up</button>
    {/if}
  </div>
  {#if loadError}<p role="alert" class="mt-3 text-[13px] text-bad">{loadError}</p>{/if}

  {#if e === null}
    <p class="card mt-4 px-5 py-8 text-center text-[13px] text-faint">Not set up. Needs a Hetzner cloud account (Autoscaling, Cloud accounts).</p>
  {:else if e}
    {#if st?.error}
      <p class="mt-4 flex items-start gap-2 rounded-xl border {st.kept ? 'border-bad/30 bg-bad/5 text-bad' : 'border-warn/40 bg-warn/5 text-ink'} px-4 py-3 text-[13px]"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{st.error}</span></p>
    {/if}
    <div class="card mt-4 overflow-hidden">
      <div class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-4">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name={isLB ? 'layers' : 'globe'} class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-48">
          <p class="text-[13.5px] font-medium">{isLB ? `Load balancer ${st?.name || e.load_balancer}` : `Floating IP ${e.floating_ip}`}</p>
          <p class="text-[12.5px] text-muted">cloud account {e.cloud}{isLB ? ` · proxy protocol ${e.proxy_protocol ? 'on' : 'off'}` : ''}</p>
        </div>
        <p class="mono text-[13.5px]" title="Point app domains here (A record)">{st?.address || '—'}</p>
      </div>
      <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-t border-line px-5 py-3 text-[12.5px] text-muted">
        <span><strong class="text-ink">{healthy}</strong> of {nodes.length} edge node{nodes.length === 1 ? '' : 's'} healthy</span>
        <span title={st?.checked ? new Date(st.checked).toLocaleString() : ''}>checked {st?.checked ? ago(st.checked) : 'not yet'}</span>
        {#if st?.changed}<span title={new Date(st.changed).toLocaleString()}>{isLB ? 'targets' : 'assignment'} changed {ago(st.changed)}</span>{/if}
        {#if isLB && st?.proxy_protocol_from}<span>edge accepts PROXY headers from <span class="mono">{st.proxy_protocol_from}</span></span>{/if}
      </div>
    </div>

    <div class="card mt-4 overflow-x-auto">
      <table class="w-full text-left text-[13px]">
        <caption class="sr-only">Edge nodes</caption>
        <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-5 py-2.5 font-medium">Edge node</th><th class="px-5 py-2.5 font-medium">Public address</th><th class="px-5 py-2.5 font-medium">Health</th>
            <th class="px-5 py-2.5 font-medium">{isLB ? 'Target' : 'Has the IP'}</th>{#if isLB}<th class="px-5 py-2.5 font-medium">Load balancer sees</th>{/if}</tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each nodes as n (n.id)}
            <tr>
              <td class="mono whitespace-nowrap px-5 py-3">{n.name}</td>
              <td class="mono whitespace-nowrap px-5 py-3 text-muted">{n.public_ip || '—'}{#if n.server_id}<span class="text-faint"> · server {n.server_id}</span>{/if}</td>
              <td class="px-5 py-3">
                {#if n.healthy}<span class="inline-flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />Healthy</span>
                {:else}<span class="inline-flex items-center gap-1.5 text-bad"><Icon name="alert" class="size-3.5" />{n.reason}{n.failures > 1 ? ` · ${n.failures} checks` : ''}</span>{/if}
              </td>
              <td class="px-5 py-3">{n.target ? 'Yes' : 'No'}</td>
              {#if isLB}<td class="px-5 py-3 {n.lb_health === 'unhealthy' ? 'text-bad' : n.lb_health === 'healthy' ? 'text-ok' : 'text-muted'}">{n.lb_health || '—'}</td>{/if}
            </tr>
          {:else}
            <tr><td colspan={isLB ? 5 : 4} class="px-5 py-6 text-center text-faint">{st?.checked ? 'No edge nodes (Nomad nodes with meta flotila_edge=true).' : 'Not checked yet.'}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<Modal bind:open title={e ? 'Edit edge entry' : 'Set up the edge entry'}>
  {#snippet children()}
    {#if ed}
      <form id="entry-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        <Choice label="Kind" bind:value={ed.kind} options={kinds} />
        <Field label="Cloud account" id="entry-cloud" error={tried ? errs.cloud : ''} hint={clouds.length ? 'The Hetzner Cloud project the edge nodes are in.' : 'No Hetzner cloud account yet: add one on the Autoscaling page.'}>
          <select id="entry-cloud" class="input" bind:value={ed.cloud} aria-invalid={tried && !!errs.cloud}>
            {#each clouds as c (c.name)}<option value={c.name}>{c.name}</option>{/each}
          </select>
        </Field>
        {#if ed.kind === 'load_balancer'}
          <div class="flex gap-4 text-[13px]" role="radiogroup" aria-label="Load balancer">
            <label class="flex items-center gap-2"><input type="radio" bind:group={ed.mode} value="create" />Create a new one</label>
            <label class="flex items-center gap-2"><input type="radio" bind:group={ed.mode} value="existing" />Use an existing one</label>
          </div>
          {#if ed.mode === 'existing'}
            <Field label="Load balancer ID" id="entry-lb" error={tried ? errs.load_balancer : ''} hint="Its services on ports 80 and 443 and its server targets are managed by flotila from now on.">
              <input id="entry-lb" class="input mono w-48" inputmode="numeric" bind:value={ed.load_balancer} aria-invalid={tried && !!errs.load_balancer} />
            </Field>
          {:else}
            <div class="grid gap-4 sm:grid-cols-2">
              <Field label="Name" id="entry-name" error={tried ? errs.name : ''}>
                <input id="entry-name" class="input mono" bind:value={ed.name} aria-invalid={tried && !!errs.name} />
              </Field>
              <Field label="Type" id="entry-type" hint="lb11 is enough for most clusters.">
                <select id="entry-type" class="input" bind:value={ed.type}><option>lb11</option><option>lb21</option><option>lb31</option></select>
              </Field>
              <Field label="Location" id="entry-loc" error={tried ? errs.location : ''} hint="Where the edge nodes are.">
                <select id="entry-loc" class="input" bind:value={ed.location} disabled={!opts} aria-invalid={tried && !!errs.location}>
                  <option value="">{opts ? 'Pick one' : 'Loading…'}</option>
                  {#each opts?.locations ?? [] as l (l.name)}<option value={l.name}>{l.name} · {l.city}</option>{/each}
                </select>
              </Field>
              <Field label="Private network" id="entry-net" hint="The cluster's: targets are reached over it.">
                <select id="entry-net" class="input" bind:value={ed.network} disabled={!opts}>
                  <option value="">None (public addresses)</option>
                  {#each opts?.networks ?? [] as n (n.id)}<option value={n.id}>{n.name} · {n.ip_range}</option>{/each}
                </select>
              </Field>
            </div>
          {/if}
          <span class="flex items-start gap-2.5">
            <Toggle id="entry-pp" label="Proxy protocol" bind:checked={ed.proxy_protocol} />
            <label for="entry-pp" class="text-[13px]">Proxy protocol <span class="block text-faint">The edge sees the visitors' addresses (allow_ips, logs, X-Forwarded-For). The edge is told first, the load balancer follows on the next sync.</span></label>
          </span>
        {:else}
          <Field label="Floating IP ID" id="entry-fip" error={tried ? errs.floating_ip : ''} hint="An IPv4 floating IP. Every edge node needs it on its public interface: bootstrap.sh --floating-ip <address>.">
            <input id="entry-fip" class="input mono w-48" inputmode="numeric" bind:value={ed.floating_ip} aria-invalid={tried && !!errs.floating_ip} />
          </Field>
        {/if}
        <span class="flex items-center gap-2.5">
          <Toggle id="entry-on" label="Keep it up to date" bind:checked={ed.enabled} />
          <label for="entry-on" class="text-[13px]">Keep it up to date <span class="text-faint">(off: left as it is)</span></label>
        </span>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="entry-form" class="btn-primary" disabled={saving}>{saving ? 'Checking…' : e ? 'Save' : 'Set up'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Stop managing the edge entry?">
  <p>flotila stops updating it. The load balancer (with its targets) or the floating IP stays as it is now; remove it in the Hetzner console if you no longer need it.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Stop managing</button>
  {/snippet}
</Modal>
