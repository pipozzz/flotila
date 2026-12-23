<script>
  // Edge page (admin): require domain verification. On, apps may only add
  // domains a verified claim of their project covers (Project page →
  // Domains) or names under a free suffix; the domains in use when it is
  // turned on become grandfathered claims.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let set = $state(null)
  let loadError = $state(null)
  let require = $state(false)
  let suffixes = $state('')
  let saving = $state(false)
  function fill(s) { set = s; require = !!s.require; suffixes = (s.free_suffixes ?? []).join(' ') }
  const load = () => api.domainSettings().then((s) => { fill(s); loadError = null }).catch((e) => (loadError = e))
  load()

  const list = $derived(suffixes.split(/[\s,]+/).map((x) => x.trim().toLowerCase().replace(/^\./, '')).filter(Boolean))
  const re = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/
  const sufErr = $derived(list.find((x) => !re.test(x)) ? `Not a domain: ${list.find((x) => !re.test(x))}` : list.length > 20 ? 'At most 20.' : '')
  const dirty = $derived(set && (require !== !!set.require || list.join(' ') !== (set.free_suffixes ?? []).join(' ')))

  async function save(e) {
    e.preventDefault()
    if (sufErr) return
    if (require && !set.require && !confirm('Turn on domain verification? The domains apps use now are recorded as grandfathered claims of their projects; new ones need a TXT record.')) return
    saving = true
    try {
      fill(await api.putDomainSettings({ require, free_suffixes: list }))
      toast(require ? 'Domain verification is on' : 'Domain verification is off')
    } catch (err) { toast(err.message, 'bad', 6000) } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-dver">
  <h2 id="h-dver" class="text-[18px] font-semibold tracking-tight">Domain verification</h2>
  <p class="mt-1 max-w-2xl text-[13px] text-muted">Make projects prove a domain with a TXT record (<span class="mono">_flotila-challenge.&lt;domain&gt;</span>) before their apps use it, so the edge never serves, or asks a certificate for, a name a project does not control. Each project lists its domains in its settings.</p>
  {#if loadError}<ErrorState error={loadError} retry={load} what="the domain settings" compact class="mt-4" />
  {:else if !set}<Skeleton rows={2} h="h-12" class="mt-4" />{/if}
  {#if set}
    <form class="card mt-4 grid gap-4 p-5" onsubmit={save} novalidate>
      <div class="flex items-start gap-3">
        <Toggle id="dver-on" label="Require verified domains" bind:checked={require} />
        <div class="text-[13px]">
          <p class="font-medium">Require verified domains</p>
          <p class="text-muted">{#if set.require && set.since}On since <time datetime={set.since}>{ago(set.since)}</time>{#if set.by}{' '}({set.by}){/if}. {/if}Domains an app already has are kept.</p>
        </div>
      </div>
      <Field label="Free suffixes" id="dver-free" optional error={sufErr} hint="Names equal to or below these need no proof: the cluster's own zone, e.g. apps.example.com.">
        <input id="dver-free" class="input mono" bind:value={suffixes} placeholder="apps.example.com" autocomplete="off" aria-invalid={!!sufErr} />
      </Field>
      {#if require && !set.require}<p class="flex items-center gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />Saving records every domain in use as a grandfathered claim of its project.</p>{/if}
      <div class="flex justify-end"><button class="btn-primary" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button></div>
    </form>
  {/if}
</section>
