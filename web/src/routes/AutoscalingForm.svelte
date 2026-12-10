<script>
  // New or edited autoscaling group: the pool, how its servers are made
  // (Hetzner Cloud), how many, and when to add or remove one.
  import Icon from '../components/Icon.svelte'
  import Field from '../components/form/Field.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()
  const editing = !!id

  let name = $state('')
  let enabled = $state(true)
  let pool = $state('default')
  let token = $state('')
  let tokenSet = $state(false)
  let serverTypes = $state(['cpx32'])
  let location = $state('nbg1')
  let image = $state('ubuntu-24.04')
  let network = $state('')
  let firewalls = $state([])
  let sshKeys = $state([])
  let min = $state(1)
  let max = $state(3)
  let desired = $state(1)
  let upCPU = $state(80)
  let upMem = $state(75)
  let downCPU = $state(25)
  let downMem = $state(25)
  let cooldown = $state(300)
  let drain = $state(600)
  let extraArgs = $state('')
  let loading = $state(editing)
  let loadError = $state('')

  if (editing) {
    api.group(id).then((g) => {
      name = g.name; enabled = g.enabled; pool = g.node_pool; tokenSet = g.token_set
      serverTypes = g.hetzner?.server_types ?? []; location = g.hetzner?.location ?? ''; image = g.hetzner?.image ?? ''
      network = g.hetzner?.network ?? ''; firewalls = g.hetzner?.firewalls ?? []; sshKeys = g.hetzner?.ssh_keys ?? []
      min = g.min; max = g.max; desired = g.desired
      upCPU = g.scale_up_cpu; upMem = g.scale_up_memory; downCPU = g.scale_down_cpu; downMem = g.scale_down_memory
      cooldown = g.cooldown_seconds; drain = g.drain_deadline_seconds; extraArgs = g.bootstrap_args ?? ''
      loading = false
    }).catch((e) => { loadError = e.message; loading = false })
  }

  $effect(() => { if (+max < +min) max = +min })
  $effect(() => { desired = Math.max(+min, Math.min(+desired, +max)) })

  const errors = $derived({
    ...(!editing && nameError(name, 'Name') ? { name: nameError(name, 'Name') } : {}),
    ...(!editing || !tokenSet ? (!token.trim() ? { token: 'A Hetzner Cloud API token with read & write access.' } : {}) : {}),
    ...(!serverTypes.length ? { types: 'At least one server type, e.g. cpx32.' } : {}),
    ...(!/^[0-9]+$/.test(network) ? { network: 'The numeric ID of the private network the cluster uses (Hetzner console → Networks).' } : {}),
    ...(!location.trim() ? { location: 'e.g. nbg1, fsn1, hel1, ash.' } : {}),
    ...(+downCPU >= +upCPU || +downMem >= +upMem ? { thresholds: 'Remove thresholds must be below the add thresholds.' } : {}),
  })
  let tried = $state(false)
  const err = (k) => (tried ? errors[k] ?? '' : '')
  let saving = $state(false)
  let serverError = $state('')

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errors).length) return
    saving = true; serverError = ''
    const body = {
      enabled, node_pool: pool, provider: 'hetzner', token: token.trim(),
      hetzner: { server_types: $state.snapshot(serverTypes), location: location.trim(), image: image.trim(), network: network.trim(),
        firewalls: $state.snapshot(firewalls), ssh_keys: $state.snapshot(sshKeys) },
      min: +min, max: +max, desired: +desired,
      scale_up_cpu: +upCPU, scale_up_memory: +upMem, scale_down_cpu: +downCPU, scale_down_memory: +downMem,
      cooldown_seconds: +cooldown, drain_deadline_seconds: +drain, bootstrap_args: extraArgs.trim(),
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
  <h1 class="mt-2 text-[28px] font-semibold leading-tight tracking-tight">{editing ? `Edit ${id}` : 'New autoscaling group'}</h1>
  <p class="mt-1 max-w-2xl text-muted">New servers join the cluster on their own: their user data runs <span class="mono">bootstrap.sh --join</span> as a client of the pool. The cluster must have been bootstrapped with TLS (bootstrap.sh v0.3.0 or newer on the first node).</p>

  {#if loading}
    <div class="mt-6 h-40 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else if loadError}
    <p role="alert" class="mt-6 text-bad">{loadError}</p>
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
        <h2 id="h-servers" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">2</span>Hetzner Cloud servers</h2>
        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          <Field label="API token" id="g-token" error={err('token')} hint={tokenSet ? 'Stored; leave empty to keep it.' : 'Project → Security → API tokens, read & write. Never shown again.'}>
            <input id="g-token" class="input mono" type="password" bind:value={token} autocomplete="off" placeholder={tokenSet ? '••••••••' : ''} aria-invalid={!!err('token')} />
          </Field>
          <Field label="Private network ID" id="g-net" error={err('network')} hint="The network the cluster's private addresses are on.">
            <input id="g-net" class="input mono" bind:value={network} inputmode="numeric" placeholder="4711" aria-invalid={!!err('network')} />
          </Field>
          <Field label="Server types" id="g-types" error={err('types')} hint="Tried in order when one is sold out.">
            <TagInput id="g-types" bind:values={serverTypes} mono placeholder="cpx32" />
          </Field>
          <Field label="Location" id="g-loc" error={err('location')}>
            <input id="g-loc" class="input mono" bind:value={location} placeholder="nbg1" aria-invalid={!!err('location')} />
          </Field>
          <Field label="Image" id="g-image" hint="Debian 12/13 or Ubuntu 22.04/24.04.">
            <input id="g-image" class="input mono" bind:value={image} />
          </Field>
          <Field label="SSH keys" id="g-ssh" optional hint="Names in the Hetzner project, for logging in to debug.">
            <TagInput id="g-ssh" bind:values={sshKeys} lower={false} mono placeholder="ops" />
          </Field>
          <Field label="Firewall IDs" id="g-fw" optional hint="Hetzner firewalls to attach (the host firewall is on anyway).">
            <TagInput id="g-fw" bind:values={firewalls} mono placeholder="1234" />
          </Field>
          <Field label="More bootstrap.sh flags" id="g-args" optional hint="e.g. --cpu-total-compute 4000">
            <input id="g-args" class="input mono" bind:value={extraArgs} spellcheck="false" />
          </Field>
        </div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-size">
        <h2 id="h-size" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">3</span>How many</h2>
        <p class="mt-1 text-[13px] text-muted">All ready nodes of the pool count, yours too. Set the minimum to at least the nodes you run yourself, or the group never sees the pool as full.</p>
        <div class="mt-5 grid gap-5 sm:grid-cols-3">
          <Field label="Minimum" id="g-min"><Stepper id="g-min" bind:value={min} min={0} max={100} /></Field>
          <Field label="Desired" id="g-desired" hint="Where it is now; load moves it."><Stepper id="g-desired" bind:value={desired} min={+min} max={+max} /></Field>
          <Field label="Maximum" id="g-max"><Stepper id="g-max" bind:value={max} min={+min} max={100} /></Field>
        </div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-when">
        <h2 id="h-when" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">4</span>When</h2>
        <p class="mt-1 text-[13px] text-muted">By what allocations reserve on the ready nodes (not live usage). A job that cannot be placed adds a node too. One change per cooldown.</p>
        {#if err('thresholds')}<p role="alert" class="mt-3 text-[13px] text-bad">{err('thresholds')}</p>{/if}
        <div class="mt-5 grid gap-5 sm:grid-cols-4">
          <Field label="Add at CPU" id="g-ucpu"><Stepper id="g-ucpu" bind:value={upCPU} min={1} max={100} suffix="%" /></Field>
          <Field label="Add at memory" id="g-umem"><Stepper id="g-umem" bind:value={upMem} min={1} max={100} suffix="%" /></Field>
          <Field label="Remove at CPU" id="g-dcpu" hint="Both under these."><Stepper id="g-dcpu" bind:value={downCPU} min={1} max={99} suffix="%" /></Field>
          <Field label="Remove at memory" id="g-dmem"><Stepper id="g-dmem" bind:value={downMem} min={1} max={99} suffix="%" /></Field>
          <Field label="Cooldown" id="g-cool"><Stepper id="g-cool" bind:value={cooldown} min={60} max={86400} step={60} suffix="s" /></Field>
          <Field label="Drain deadline" id="g-drain" hint="Then remaining allocations stop."><Stepper id="g-drain" bind:value={drain} min={0} max={86400} step={60} suffix="s" /></Field>
        </div>
      </section>
    </div>

    <div class="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/80 backdrop-blur-xl lg:left-[260px]">
      <div class="mx-auto flex max-w-4xl items-center gap-3 px-6 py-3">
        <p class="hidden min-w-0 flex-1 truncate text-[13px] text-muted sm:block">pool {pool} · {min}–{max} nodes · {serverTypes[0] ?? '?'} in {location || '?'} · {enabled ? 'on' : 'off'}</p>
        <a href={editing ? href.group(id) : href.groups()} class="btn-ghost ml-auto">Cancel</a>
        <button type="submit" class="btn-primary" disabled={saving}><Icon name="check" class="size-3.5" />{saving ? 'Saving…' : editing ? 'Save' : 'Create group'}</button>
      </div>
    </div>
  {/if}
</form>
