<script>
  // New or edited autoscaling group: the pool, how its servers are made
  // (Hetzner Cloud servers or DigitalOcean droplets, by the cloud account's
  // provider), how many, and when to add or remove one.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Field from '../components/form/Field.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import CloudAccountModal from '../components/CloudAccountModal.svelte'
  import DigitalOceanServers from '../components/DigitalOceanServers.svelte'
  import { providers } from '../lib/autoscaling.js'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()
  const editing = !!id

  let name = $state('')
  let enabled = $state(true)
  let pool = $state('default')
  let cloud = $state('')
  let serverTypes = $state(['cpx32'])
  let location = $state('nbg1')
  let image = $state('ubuntu-24.04')
  let network = $state('')
  let firewalls = $state([])
  let sshKeys = $state([])
  // DigitalOcean droplets.
  let doRegion = $state('fra1')
  let doSizes = $state([])
  let doImage = $state('ubuntu-24-04-x64')
  let doVpc = $state('')
  let doTags = $state([])
  let doSSH = $state([])
  let min = $state(1)
  let max = $state(3)
  let desired = $state(1)
  let upCPU = $state(80)
  let upMem = $state(75)
  let downCPU = $state(25)
  let downMem = $state(25)
  let cooldown = $state(300)
  let drain = $state(600)
  let allowVolumes = $state(false)
  let extraArgs = $state('')
  let loading = $state(true)
  let loadError = $state(null)

  // Cloud accounts, and what the chosen one's project offers.
  let clouds = $state([])
  let cloudOpen = $state(false)
  let opts = $state(null)
  let optsError = $state('')
  let optsFor = ''
  async function loadClouds(pick) {
    clouds = await api.clouds()
    if (pick) cloud = pick
    else if (!cloud && clouds.length) cloud = clouds[0].name
  }
  async function loadOptions() {
    const c = cloud
    optsFor = c; opts = null; optsError = ''
    if (!c) return
    try { const o = await api.cloudOptions(c); if (optsFor === c) opts = o }
    catch (e) { if (optsFor === c) optsError = e.message }
  }
  $effect(() => { if (cloud !== optsFor) loadOptions() })
  const provider = $derived(clouds.find((c) => c.name === cloud)?.provider ?? 'hetzner')
  const prov = $derived(providers[provider] ?? providers.hetzner)
  // The options of the account's provider (Hetzner's have no provider field).
  const hopts = $derived(opts && opts.provider !== 'digitalocean' ? opts : null)
  const dopts = $derived(opts?.provider === 'digitalocean' ? opts : null)

  const loc = $derived(hopts?.locations.find((l) => l.name === location))
  const typeOf = (n) => hopts?.server_types.find((t) => t.name === n)
  // Types sold in the location (and deprecated ones only if already chosen).
  const typesHere = $derived((hopts?.server_types ?? []).filter((t) => (t.monthly_prices?.[location] && !t.deprecated) || serverTypes.includes(t.name)))
  const archs = $derived([...new Set(serverTypes.map((n) => typeOf(n)?.architecture).filter(Boolean))])
  const imagesOK = $derived((hopts?.images ?? []).filter((i) => archs.every((a) => i.architectures.includes(a))))
  const netOK = (n) => !loc || n.network_zones.includes(loc.network_zone)
  function toggleType(n) { serverTypes = serverTypes.includes(n) ? serverTypes.filter((x) => x !== n) : [...serverTypes, n] }
  function toggleIn(list, v) { return list.includes(v) ? list.filter((x) => x !== v) : [...list, v] }
  const eur = (v) => (v ? `€${v.toFixed(2)}` : '—')
  // A new location keeps only the types sold there, and a network there.
  $effect(() => {
    if (!hopts) return
    const sold = serverTypes.filter((n) => typeOf(n)?.monthly_prices?.[location])
    if (sold.length !== serverTypes.length) serverTypes = sold
    if (network && !hopts.networks.some((n) => n.id === network && netOK(n))) network = ''
    if (!network) { const n = hopts.networks.filter(netOK); if (n.length === 1) network = n[0].id }
  })

  function loadForm() {
    loading = true; loadError = null
    const ready = loadClouds().catch((e) => { loadError = e })
    if (!editing) return ready.then(() => (loading = false))
    return Promise.all([api.group(id), ready]).then(([g]) => {
      name = g.name; enabled = g.enabled; pool = g.node_pool; cloud = g.cloud ?? ''
      serverTypes = g.hetzner?.server_types ?? []; location = g.hetzner?.location ?? ''; image = g.hetzner?.image ?? ''
      network = g.hetzner?.network ?? ''; firewalls = g.hetzner?.firewalls ?? []; sshKeys = g.hetzner?.ssh_keys ?? []
      if (g.digitalocean) {
        const d = g.digitalocean
        doRegion = d.region ?? ''; doSizes = d.sizes ?? []; doImage = d.image ?? ''; doVpc = d.vpc ?? ''; doTags = d.tags ?? []; doSSH = d.ssh_keys ?? []
      }
      min = g.min; max = g.max; desired = g.desired
      upCPU = g.scale_up_cpu; upMem = g.scale_up_memory; downCPU = g.scale_down_cpu; downMem = g.scale_down_memory
      cooldown = g.cooldown_seconds; drain = g.drain_deadline_seconds; extraArgs = g.bootstrap_args ?? ''; allowVolumes = !!g.allow_volumes
      loading = false
    }).catch((e) => { loadError = e; loading = false })
  }
  loadForm()

  $effect(() => { if (+max < +min) max = +min })
  $effect(() => { desired = Math.max(+min, Math.min(+desired, +max)) })

  const hetznerErrors = $derived(provider !== 'hetzner' ? {} : {
    ...(!serverTypes.length ? { types: 'Pick at least one server type.' } : {}),
    ...(!/^[0-9]+$/.test(network) ? { network: 'Pick the private network the cluster is on.' } : {}),
    ...(!location.trim() ? { location: 'Pick a location.' } : {}),
    ...(hopts && !/^[0-9]+$/.test(image) && !imagesOK.some((i) => i.name === image) ? { image: 'Pick an image for these server types.' } : {}),
  })
  const doErrors = $derived(provider !== 'digitalocean' ? {} : {
    ...(!doRegion ? { region: 'Pick a region.' } : {}),
    ...(!doSizes.length ? { sizes: 'Pick at least one size.' } : doSizes.length > 5 ? { sizes: 'At most 5 sizes.' } : {}),
    ...(!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(doVpc) ? { vpc: 'Pick the VPC the cluster is on.' } : {}),
    ...(dopts && !/^[0-9]+$/.test(doImage) && !dopts.images.some((i) => i.slug === doImage && (!i.regions.length || i.regions.includes(doRegion))) ? { image: `Pick an image offered in ${doRegion || 'the region'}.` } : {}),
  })
  const errors = $derived({
    ...(!editing && nameError(name, 'Name') ? { name: nameError(name, 'Name') } : {}),
    ...(!cloud ? { cloud: 'Add the cloud account the servers are made in.' } : {}),
    ...hetznerErrors,
    ...doErrors,
    ...(+downCPU >= +upCPU || +downMem >= +upMem ? { thresholds: 'Remove thresholds must be below the add thresholds.' } : {}),
  })
  let tried = $state(false)
  const err = (k) => (tried ? errors[k] ?? '' : '')
  const doErr = (k) => (tried ? doErrors[k] ?? '' : '')
  let saving = $state(false)
  let serverError = $state('')

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errors).length) return
    saving = true; serverError = ''
    const body = {
      enabled, node_pool: pool, cloud,
      ...(provider === 'digitalocean'
        ? { digitalocean: { sizes: $state.snapshot(doSizes), region: doRegion, image: doImage.trim(), vpc: doVpc,
            tags: $state.snapshot(doTags), ssh_keys: $state.snapshot(doSSH) } }
        : { hetzner: { server_types: $state.snapshot(serverTypes), location: location.trim(), image: image.trim(), network: network.trim(),
            firewalls: $state.snapshot(firewalls), ssh_keys: $state.snapshot(sshKeys) } }),
      min: +min, max: +max, desired: +desired,
      scale_up_cpu: +upCPU, scale_up_memory: +upMem, scale_down_cpu: +downCPU, scale_down_memory: +downMem,
      cooldown_seconds: +cooldown, drain_deadline_seconds: +drain, bootstrap_args: extraArgs.trim(), allow_volumes: allowVolumes,
    }
    try {
      if (!editing) {
        let exists = false
        try { await api.group(name); exists = true } catch {}
        if (exists) { serverError = `A group named ${name} already exists.`; return }
      }
      await api.putGroup(editing ? id : name, body)
      toast(editing ? `Saved group ${id}` : `Group ${name} created`)
      go(href.group(editing ? id : name))
    } catch (e2) { serverError = e2.message } finally { saving = false }
  }
</script>

<form class="mx-auto max-w-4xl pb-28" onsubmit={save} novalidate>
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.groups()} class="hover:text-ink">Autoscaling</a><Icon name="chevron" class="size-3 text-faint" />
    {#if editing}<a href={href.group(id)} class="hover:text-ink">{id}</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Edit</span>{:else}<span class="text-ink">New</span>{/if}
  </nav>
  <div class="mt-2">
    <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">{editing ? `Edit ${id}` : 'New autoscaling group'}</h1>
    <HelpLink class="ml-1" key="page.autoscaling" />
  </div>
  <p class="mt-1 max-w-2xl text-muted">New servers join the cluster on their own: their user data runs <span class="mono">bootstrap.sh --join</span> as a client of the pool. The cluster must have been bootstrapped with TLS (bootstrap.sh v0.3.0 or newer on the first node).</p>

  {#if loading}
    <Skeleton rows={3} class="mt-6" />
  {:else if loadError}
    <ErrorState error={loadError} retry={loadForm} what="the autoscaling group" class="mt-6" />
  {:else}
    {#if serverError}
      <div role="alert" class="mt-6 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13.5px] text-bad"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{serverError}</span></div>
    {/if}

    <div class="mt-8 space-y-6">
      <section class="card p-5 sm:p-6" aria-labelledby="h-pool">
        <h2 id="h-pool" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">1</span>Pool</h2>
        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          {#if !editing}
            <Field label="Group name" id="g-name" error={err('name')} hint="Also the prefix of server names, e.g. workers-3f2a1c.">
              <input id="g-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" placeholder="workers" aria-invalid={!!err('name')} />
            </Field>
          {/if}
          <Field label="Nomad node pool" id="g-pool" hint="Apps run in the default pool; other pools are for jobs that ask for them.">
            <input id="g-pool" class="input mono" bind:value={pool} autocomplete="off" spellcheck="false" />
          </Field>
        </div>
        <div class="mt-5 flex items-start gap-3 rounded-lg border border-line px-4 py-3">
          <Toggle id="g-enabled" bind:checked={enabled} label="Autoscaling on" />
          <div>
            <label for="g-enabled" class="text-[13.5px] font-medium">Autoscaling on</label>
            <p class="mt-0.5 text-[12.5px] text-muted">Off: the group only reports what it sees and would do.</p>
          </div>
        </div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-servers">
        <h2 id="h-servers" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">2</span>{provider === 'digitalocean' ? 'DigitalOcean droplets' : 'Hetzner Cloud servers'}</h2>
        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          <Field label="Cloud account" id="g-cloud" error={err('cloud')} hint="A Hetzner Cloud project's or DigitalOcean team's API token, stored once.">
            <div class="flex gap-2">
              <select id="g-cloud" class="input min-w-0 flex-1" bind:value={cloud} aria-invalid={!!err('cloud')}>
                {#if !clouds.length}<option value="">No accounts yet</option>{/if}
                {#each clouds as c (c.name)}<option value={c.name}>{c.name} · {providers[c.provider]?.name ?? c.provider}</option>{/each}
              </select>
              <button type="button" class="btn-ghost shrink-0" onclick={() => (cloudOpen = true)}><Icon name="plus" class="size-3.5" />Add</button>
            </div>
          </Field>
          {#if provider === 'hetzner'}
            <Field label="Location" id="g-loc" error={err('location')}>
              <select id="g-loc" class="input" bind:value={location} disabled={!hopts} aria-invalid={!!err('location')}>
                {#if !hopts}<option value={location}>{location || '…'}</option>{/if}
                {#each hopts?.locations ?? [] as l (l.name)}<option value={l.name}>{l.name} · {l.city}, {l.country}</option>{/each}
              </select>
            </Field>
          {/if}
        </div>

        {#if cloud && !opts && !optsError}
          <div class="mt-5 h-48 animate-pulse rounded-xl bg-surface-2" aria-busy="true" aria-label="Loading the project's options"></div>
        {:else if optsError}
          <div role="alert" class="mt-5 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13px] text-bad">
            <Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span class="flex-1">Could not read the {provider === 'digitalocean' ? 'team' : 'project'} from {prov.name}: {optsError}</span>
            <button type="button" class="btn-ghost h-7 px-2.5 text-[12px]" onclick={loadOptions}>Retry</button>
          </div>
        {/if}

        {#if dopts && provider === 'digitalocean'}
          <DigitalOceanServers opts={dopts} err={doErr} bind:region={doRegion} bind:sizes={doSizes} bind:image={doImage} bind:vpc={doVpc} bind:tags={doTags} bind:sshKeys={doSSH} />
        {/if}

        {#if hopts && provider === 'hetzner'}
          <fieldset class="mt-6">
            <legend class="text-[13.5px] font-medium">Server types</legend>
            <p class="mt-0.5 text-[12.5px] text-muted">Tried in the order you pick them, when one is sold out. Prices per month in {location}.</p>
            {#if err('types')}<p role="alert" class="mt-1.5 text-[12.5px] text-bad">{err('types')}</p>{/if}
            <div class="mt-3 max-h-80 overflow-auto rounded-lg border border-line">
              <table class="w-full text-[13px]">
                <thead class="sticky top-0 bg-surface text-left text-[11px] uppercase tracking-wide text-faint">
                  <tr class="border-b border-line"><th class="w-12 px-3 py-2"><span class="sr-only">Order</span></th><th class="px-3 py-2">Type</th><th class="px-3 py-2 text-right">vCPU</th><th class="px-3 py-2 text-right">Memory</th><th class="px-3 py-2 text-right">Disk</th><th class="px-3 py-2">CPU</th><th class="px-3 py-2 text-right">Month</th></tr>
                </thead>
                <tbody class="divide-y divide-line">
                  {#each typesHere as t (t.name)}
                    {@const i = serverTypes.indexOf(t.name)}
                    <tr class={i >= 0 ? 'bg-accent/[.05]' : 'hover:bg-surface-2/60'}>
                      <td class="px-3 py-2">
                        <input type="checkbox" class="peer sr-only" id="st-{t.name}" checked={i >= 0} onchange={() => toggleType(t.name)} />
                        <label for="st-{t.name}" class="flex size-5 cursor-pointer items-center justify-center rounded-full border text-[11px] font-semibold peer-focus-visible:ring-2 peer-focus-visible:ring-accent {i >= 0 ? 'border-accent bg-accent text-accent-ink' : 'border-line-strong'}"><span class="sr-only">{t.name}</span>{i >= 0 ? i + 1 : ''}</label>
                      </td>
                      <td class="mono px-3 py-2 font-medium"><label for="st-{t.name}" class="cursor-pointer">{t.name}</label>{#if t.deprecated}<span class="ml-1.5 text-[11px] font-normal text-warn">deprecated</span>{/if}</td>
                      <td class="px-3 py-2 text-right tabular-nums">{t.cores}</td>
                      <td class="px-3 py-2 text-right tabular-nums">{t.memory} GB</td>
                      <td class="px-3 py-2 text-right tabular-nums">{t.disk} GB</td>
                      <td class="px-3 py-2 text-muted">{t.cpu_type}{t.architecture === 'arm' ? ' · Arm' : ''}</td>
                      <td class="px-3 py-2 text-right tabular-nums text-muted">{eur(t.monthly_prices?.[location])}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          </fieldset>

          <div class="mt-6 grid gap-5 sm:grid-cols-2">
            <Field label="Image" id="g-image" error={err('image')} hint={archs.length ? `Built for ${archs.join(' and ')}.` : ''}>
              <select id="g-image" class="input" bind:value={image} aria-invalid={!!err('image')}>
                {#if /^[0-9]+$/.test(image)}<option value={image}>snapshot {image}</option>{/if}
                {#each imagesOK as im (im.name)}<option value={im.name}>{im.description || im.name}</option>{/each}
              </select>
            </Field>
            <Field label="Private network" id="g-net" error={err('network')} hint="The network the cluster's private addresses are on; it needs a subnet in {loc?.network_zone ?? 'the location\'s zone'}.">
              <select id="g-net" class="input" bind:value={network} aria-invalid={!!err('network')}>
                <option value="" disabled>{hopts.networks.length ? 'Pick a network' : 'No networks in this project'}</option>
                {#each hopts.networks as n (n.id)}<option value={n.id} disabled={!netOK(n)}>{n.name} · {n.ip_range}{netOK(n) ? '' : ` (no subnet in ${loc?.network_zone})`}</option>{/each}
              </select>
            </Field>
          </div>

          <div class="mt-6 grid gap-5 sm:grid-cols-2">
            {#each [['Firewalls', 'Hetzner firewalls to attach (the host firewall is on anyway).', hopts.firewalls, 'id', firewalls, (v) => (firewalls = toggleIn(firewalls, v))], ['SSH keys', 'For logging in to debug; without one Hetzner mails a root password.', hopts.ssh_keys, 'name', sshKeys, (v) => (sshKeys = toggleIn(sshKeys, v))]] as [label, hint, items, key, sel, flip] (label)}
              <fieldset>
                <legend class="text-[13.5px] font-medium">{label} <span class="font-normal text-faint">optional</span></legend>
                <p class="mt-0.5 text-[12.5px] text-muted">{hint}</p>
                <div class="mt-2.5 flex flex-wrap gap-2">
                  {#each items as it (it.id)}
                    {@const on = sel.includes(it[key])}
                    <label class="inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-accent {on ? 'border-accent bg-accent/10 text-ink' : 'border-line text-muted hover:border-line-strong'}">
                      <input type="checkbox" class="sr-only" checked={on} onchange={() => flip(it[key])} />
                      {#if on}<Icon name="check" class="size-3 text-accent" />{/if}{it.name}
                    </label>
                  {:else}
                    <span class="text-[12.5px] text-faint">None in this project.</span>
                  {/each}
                </div>
              </fieldset>
            {/each}
          </div>
        {/if}

        <div class="mt-6 grid gap-5 sm:grid-cols-2">
          <Field label="More bootstrap.sh flags" id="g-args" optional hint="e.g. --cpu-total-compute 4000">
            <input id="g-args" class="input mono" bind:value={extraArgs} spellcheck="false" />
          </Field>
        </div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-size">
        <h2 id="h-size" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">3</span>How many</h2>
        <p class="mt-1 text-[13px] text-muted">How many servers the group may make. Nodes you added yourself are not counted; a minimum of 0 adds servers only when the pool runs out of room.</p>
        <div class="mt-5 grid gap-5 sm:grid-cols-3">
          <Field label="Minimum" id="g-min"><Stepper id="g-min" bind:value={min} min={0} max={100} /></Field>
          <Field label="Desired" id="g-desired" hint="Where it is now; load moves it."><Stepper id="g-desired" bind:value={desired} min={+min} max={+max} /></Field>
          <Field label="Maximum" id="g-max"><Stepper id="g-max" bind:value={max} min={+min} max={100} /></Field>
        </div>
        <label class="mt-5 flex items-start gap-2.5 text-[13px]">
          <input type="checkbox" class="mt-0.5" bind:checked={allowVolumes} />
          <span><span class="font-medium">Allow databases and volumes</span> <span class="text-muted">on its servers. Off, new ones go only to nodes of your own. A server that holds data is never removed, so the group cannot shrink below it.</span></span>
        </label>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-when">
        <h2 id="h-when" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">4</span>When</h2>
        <p class="mt-1 text-[13px] text-muted">By what the running instances reserve on the ready nodes (not live usage). An instance that cannot be placed adds a node too. One change per cooldown.</p>
        {#if err('thresholds')}<p role="alert" class="mt-3 text-[13px] text-bad">{err('thresholds')}</p>{/if}
        <div class="mt-5 grid gap-5 sm:grid-cols-4">
          <Field label="Add at CPU" id="g-ucpu"><Stepper id="g-ucpu" bind:value={upCPU} min={1} max={100} suffix="%" /></Field>
          <Field label="Add at memory" id="g-umem"><Stepper id="g-umem" bind:value={upMem} min={1} max={100} suffix="%" /></Field>
          <Field label="Remove at CPU" id="g-dcpu" hint="Both under these."><Stepper id="g-dcpu" bind:value={downCPU} min={1} max={99} suffix="%" /></Field>
          <Field label="Remove at memory" id="g-dmem"><Stepper id="g-dmem" bind:value={downMem} min={1} max={99} suffix="%" /></Field>
          <Field label="Cooldown" id="g-cool"><Stepper id="g-cool" bind:value={cooldown} min={60} max={86400} step={60} suffix="s" /></Field>
          <Field label="Drain deadline" id="g-drain" hint="Then the instances still on the node stop."><Stepper id="g-drain" bind:value={drain} min={0} max={86400} step={60} suffix="s" /></Field>
        </div>
      </section>
    </div>

    <div class="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/80 backdrop-blur-xl lg:left-[260px]">
      <div class="mx-auto flex max-w-4xl items-center gap-3 px-6 py-3">
        {#if provider === 'digitalocean'}
          {@const first = dopts?.sizes.find((s) => s.slug === doSizes[0])}
          <p class="hidden min-w-0 flex-1 truncate text-[13px] text-muted sm:block">pool {pool} · {min}–{max} droplets · {doSizes[0] ?? '?'}{first?.price_monthly ? ` ($${first.price_monthly.toFixed(2)}/month each)` : ''} in {doRegion || '?'} · {enabled ? 'on' : 'off'}</p>
        {:else}
          <p class="hidden min-w-0 flex-1 truncate text-[13px] text-muted sm:block">pool {pool} · {min}–{max} servers · {serverTypes[0] ?? '?'}{typeOf(serverTypes[0])?.monthly_prices?.[location] ? ` (${eur(typeOf(serverTypes[0]).monthly_prices[location])}/month each)` : ''} in {location || '?'} · {enabled ? 'on' : 'off'}</p>
        {/if}
        <a href={editing ? href.group(id) : href.groups()} class="btn-ghost ml-auto">Cancel</a>
        <button type="submit" class="btn-primary" disabled={saving}><Icon name="check" class="size-3.5" />{saving ? 'Saving…' : editing ? 'Save' : 'Create group'}</button>
      </div>
    </div>
  {/if}
</form>

<CloudAccountModal bind:open={cloudOpen} onsaved={(c) => loadClouds(c.name)} />
