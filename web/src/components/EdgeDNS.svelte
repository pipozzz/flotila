<script>
  // Edge DNS (admin): A records that list the healthy edge nodes' public
  // addresses, kept up to date through the DNS provider's API (Cloudflare,
  // Route 53, Hetzner, DigitalOcean). App domains point at one
  // of the names (CNAME), so a dead edge node drops out of DNS.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import TagInput from './form/TagInput.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { sys } from '../lib/system.svelte.js'

  let d = $state(undefined) // undefined: loading, null: not set up
  let loadError = $state('')
  async function load() {
    try { d = await api.edgeDNS(); loadError = '' } catch (e) {
      if (e.status === 404) { d = null; loadError = '' } else loadError = e
    }
  }
  load()
  $effect(() => { const t = setInterval(load, 15000); return () => clearInterval(t) })

  const st = $derived(d?.status)
  const nodes = $derived(st?.nodes ?? [])
  const healthy = $derived(nodes.filter((n) => n.healthy).length)

  // Each provider: its name, what its credentials are called and need.
  const providers = {
    cloudflare: { title: 'Cloudflare', token: 'Cloudflare API token', hint: 'Permissions Zone:Read and DNS:Edit on the names’ zones.' },
    route53: { title: 'AWS Route 53', token: 'Secret access key', hint: 'Of an IAM user allowed route53:ListHostedZonesByName, ListResourceRecordSets and ChangeResourceRecordSets on the zones.' },
    hetzner: { title: 'Hetzner DNS', token: 'Hetzner Cloud API token', hint: 'Read & write, of the Cloud project that holds the zones.' },
    digitalocean: { title: 'DigitalOcean', token: 'DigitalOcean API token', hint: 'Scopes domain:read and domain:update (or full access).' },
  }
  const prov = $derived(providers[d?.provider || 'cloudflare'])
  // The stored secret applies only to the stored provider and key.
  const keepsToken = $derived(!!ed && !!d?.token_set && ed.provider === (d.provider || 'cloudflare') && (ed.provider !== 'route53' || ed.key_id === d.key_id))

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const hostRe = /^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/
  const errs = $derived(!ed ? {} : {
    ...(!ed.names.length ? { names: 'At least one name, e.g. edge.example.com.' } : {}),
    ...(!keepsToken && !ed.token ? { token: 'Required.' } : {}),
    ...(ed.provider === 'route53' && !ed.key_id.trim() ? { key_id: 'Required (AKIA…).' } : {}),
    ...(!(ed.ttl >= 30 && ed.ttl <= 86400) ? { ttl: '30 to 86400 seconds.' } : {}),
  })

  function openEdit() {
    ed = d ? { provider: d.provider || 'cloudflare', key_id: d.key_id ?? '', names: [...d.names], ttl: d.ttl, enabled: d.enabled, token: '' }
      : { provider: 'cloudflare', key_id: '', names: sys.info?.apps_domain ? [`*.${sys.info.apps_domain}`] : [], ttl: 60, enabled: true, token: '' }
    tried = false; open = true
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { provider: ed.provider, names: ed.names, ttl: Number(ed.ttl), enabled: ed.enabled }
    if (ed.provider === 'route53') body.key_id = ed.key_id.trim()
    if (ed.token) body.token = ed.token
    try {
      const fresh = !d
      d = await api.putEdgeDNS(body)
      toast(fresh ? 'Edge DNS is set up; the first sync runs within 30 seconds' : 'Saved')
      open = false
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let syncing = $state(false)
  async function syncNow() {
    syncing = true
    try { d = await api.syncEdgeDNS(); toast(d.status.error ? 'Synced with problems' : 'Synced', d.status.error ? 'bad' : undefined) }
    catch (e) { toast(e.message, 'bad') } finally { syncing = false }
  }

  let delOpen = $state(false)
  async function doDelete() {
    try { await api.deleteEdgeDNS(); toast('Edge DNS removed; the records stay as they are'); delOpen = false; d = null }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-edns">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-edns" class="flex items-center gap-2 text-[18px] font-semibold tracking-tight">Edge DNS
        {#if d}<span class="rounded-full px-2 py-0.5 text-[12px] font-medium {d.enabled ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{d.enabled ? 'On' : 'Paused'}</span>{/if}
      </h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">A records with the public addresses of the healthy edge nodes, kept up to date in {d ? prov.title : 'your DNS provider (Cloudflare, AWS Route 53, Hetzner, DigitalOcean)'} every 30 seconds. Point app domains at a name (CNAME) and a node that fails drops out of DNS; the last address is never removed.</p>
    </div>
    {#if d}
      <button type="button" class="btn-ghost border border-line" onclick={syncNow} disabled={syncing}><Icon name="rotate" class="size-3.5" />{syncing ? 'Syncing…' : 'Sync now'}</button>
      <button type="button" class="btn-ghost border border-line" onclick={openEdit}><Icon name="settings" class="size-3.5" />Edit</button>
      <button type="button" class="btn-ghost size-9 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove edge DNS" title="Remove" onclick={() => (delOpen = true)}><Icon name="x" class="size-4" /></button>
    {:else if d === null}
      <button type="button" class="btn-ghost border border-line" onclick={openEdit}><Icon name="plus" class="size-3.5" />Set up</button>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="mt-3" />{/if}

  {#if d === null}
    <p class="card mt-4 px-5 py-8 text-center text-[13px] text-faint">Not set up. A machine that dies stays in DNS and some visitors are still sent to it, unless a floating IP or a load balancer is in front of the edge nodes.</p>
  {:else if d}
    {#if st?.error}
      <p class="mt-4 flex items-start gap-2 rounded-xl border {st.kept ? 'border-bad/30 bg-bad/5 text-bad' : 'border-warn/40 bg-warn/5 text-ink'} px-4 py-3 text-[13px]"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{st.error}</span></p>
    {/if}
    <div class="card mt-4 overflow-hidden">
      <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-line px-5 py-3 text-[12.5px] text-muted">
        <span><strong class="text-ink">{healthy}</strong> of {nodes.length} edge node{nodes.length === 1 ? '' : 's'} healthy</span>
        <span>TTL {d.ttl} s</span>
        <span title={st?.checked ? new Date(st.checked).toLocaleString() : ''}>checked {st?.checked ? ago(st.checked) : 'not yet'}</span>
        {#if st?.changed}<span title={new Date(st.changed).toLocaleString()}>records changed {ago(st.changed)}</span>{/if}
      </div>
      <ul class="divide-y divide-line">
        {#each d.names as name (name)}
          <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3">
            <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="globe" class="size-4" /></span>
            <p class="mono min-w-0 flex-1 basis-48 text-[13.5px] font-medium">{name}</p>
            <p class="mono text-[12.5px] text-muted">A {(st?.records?.[name] ?? []).join(', ') || '—'}</p>
          </li>
        {/each}
      </ul>
    </div>

    <div class="card mt-4 overflow-x-auto">
      <table class="w-full text-left text-[13px]">
        <caption class="sr-only">Edge nodes</caption>
        <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-5 py-2.5 font-medium">Edge node</th><th class="px-5 py-2.5 font-medium">Public address</th><th class="px-5 py-2.5 font-medium">Health</th><th class="px-5 py-2.5 font-medium">In DNS</th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each nodes as n (n.id)}
            <tr>
              <td class="mono whitespace-nowrap px-5 py-3">{n.name}</td>
              <td class="mono whitespace-nowrap px-5 py-3 text-muted">{n.public_ip || '—'}</td>
              <td class="px-5 py-3">
                {#if n.healthy}<span class="inline-flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />Healthy</span>
                {:else}<span class="inline-flex items-center gap-1.5 text-bad"><Icon name="alert" class="size-3.5" />{n.reason}{n.failures > 1 ? ` · ${n.failures} checks` : ''}</span>{/if}
              </td>
              <td class="px-5 py-3">{n.in_dns ? 'Yes' : 'No'}</td>
            </tr>
          {:else}
            <tr><td colspan="4" class="px-5 py-6 text-center text-faint">{st?.checked ? 'No edge nodes (Nomad nodes with meta flotila_edge=true).' : 'Not checked yet.'}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<Modal bind:open title={d ? 'Edit edge DNS' : 'Set up edge DNS'}>
  {#snippet children()}
    {#if ed}
      <form id="edns-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        <Field label="DNS provider" id="edns-provider">
          <select id="edns-provider" class="input" bind:value={ed.provider}>
            {#each Object.entries(providers) as [k, v] (k)}<option value={k}>{v.title}</option>{/each}
          </select>
        </Field>
        <Field label="Names" id="edns-names" error={tried ? errs.names : ''} hint="Host names flotila owns the A records of, e.g. edge.example.com (CNAME app domains to it), an apex like example.com, or *.example.com for every name without a record of its own. Their zones must be in {providers[ed.provider].title}.">
          <TagInput id="edns-names" bind:values={ed.names} placeholder="edge.example.com" mono max={10} validate={(v) => (hostRe.test(v) ? '' : 'Not a host name.')} />
        </Field>
        {#if ed.provider === 'route53'}
          <Field label="Access key ID" id="edns-keyid" error={tried ? errs.key_id : ''}>
            <input id="edns-keyid" class="input mono" bind:value={ed.key_id} autocomplete="off" placeholder="AKIA…" aria-invalid={tried && !!errs.key_id} />
          </Field>
        {/if}
        <Field label={providers[ed.provider].token} id="edns-token" error={tried ? errs.token : ''} hint={keepsToken ? 'Empty = keep the stored one.' : providers[ed.provider].hint}>
          <input id="edns-token" class="input mono" type="password" bind:value={ed.token} autocomplete="new-password" placeholder={keepsToken ? '••••••••' : ''} aria-invalid={tried && !!errs.token} />
        </Field>
        <Field label="TTL (seconds)" id="edns-ttl" error={tried ? errs.ttl : ''} hint="How long resolvers keep the answer: 60 lets a failed node drop out within about two minutes.">
          <input id="edns-ttl" class="input mono w-32" type="number" min="30" max="86400" bind:value={ed.ttl} aria-invalid={tried && !!errs.ttl} />
        </Field>
        <span class="flex items-center gap-2.5">
          <Toggle id="edns-on" label="Keep the records up to date" bind:checked={ed.enabled} />
          <label for="edns-on" class="text-[13px]">Keep the records up to date <span class="text-faint">(off: they stay as they are)</span></label>
        </span>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="edns-form" class="btn-primary" disabled={saving}>{saving ? 'Checking…' : d ? 'Save' : 'Set up'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove edge DNS?">
  <p>flotila stops updating the records. They stay in DNS as they are now; remove them in {prov.title} if you no longer need them.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
