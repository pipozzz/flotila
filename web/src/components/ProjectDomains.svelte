<script>
  // Project settings: custom domains proven with a TXT record
  // (_flotila-challenge.<domain>). With verification on (Edge page), apps
  // may only use names a verified claim covers; *.example.com covers the
  // names below example.com and is proven at example.com.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Field from './form/Field.svelte'
  import Copy from './Copy.svelte'
  import ManagedDNS from './ManagedDNS.svelte'
  import DomainExpiry from './DomainExpiry.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let data = $state(null)
  let error = $state('')
  async function load() {
    try { data = await api.domainClaims(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  let adding = $state(false)
  let domain = $state('')
  let tried = $state(false)
  let busy = $state('')
  const re = /^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/
  const domErr = $derived(!re.test(domain.trim().toLowerCase().replace(/\.$/, '')) ? 'A name like example.com, or *.example.com for every name below it.'
    : data?.claims.some((c) => c.domain === domain.trim().toLowerCase()) ? 'Already on the list.' : '')

  async function add(e) {
    e.preventDefault()
    tried = true
    if (domErr) return
    busy = 'add'
    try {
      const c = await api.addDomainClaim(project, domain.trim())
      toast(`Create the TXT record for ${c.domain}, then Verify`)
      adding = false; domain = ''; tried = false
      load()
    } catch (err) { toast(err.message, 'bad', 6000) } finally { busy = '' }
  }
  async function verify(c) {
    busy = c.domain
    try {
      const r = await api.verifyDomainClaim(project, c.domain)
      toast(r.status === 'verified' ? `${c.domain} verified` : r.error, r.status === 'verified' ? 'ok' : 'bad', 6000)
      load()
    } catch (err) { toast(err.message, 'bad', 6000) } finally { busy = '' }
  }
  async function remove(c) {
    if (!confirm(`Remove ${c.domain}? Apps keep the names they have, but cannot add names it covers.`)) return
    try { await api.deleteDomainClaim(project, c.domain); toast(`${c.domain} removed`); load() } catch (err) { toast(err.message, 'bad', 6000) }
  }
  const on = $derived(!!data?.settings?.require)
</script>

<section class="card mt-6 p-5" aria-labelledby="h-domains">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="globe" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div class="flex flex-wrap items-center gap-x-1 gap-y-1">
        <h2 id="h-domains" class="text-[15px] font-semibold">Domains</h2>
        <HelpLink key="card.domains" />
        {#if data}<span class="chip ml-1 !text-[11px] {on ? 'bg-ok/10 text-ok' : ''}">{on ? 'verification required' : 'verification off'}</span>{/if}
      </div>
      <p class="mt-0.5 text-[13px] text-muted">Prove a domain with a TXT record and this project's apps may use it; no other project can.
        <span class="mono">*.example.com</span> covers every name below <span class="mono">example.com</span> and is proven at the apex.
        {#if data && !on}Verification is off in this cluster: apps may use any domain (an admin turns it on on the Edge page).{/if}
        {#if on && data.settings.free_suffixes?.length}Names under {#each data.settings.free_suffixes as f, i (f)}{i ? ', ' : ''}<span class="mono">{f}</span>{/each} need no proof.{/if}</p>
    </div>
    {#if can.admin(project) && !adding}<button type="button" class="btn-outline h-8 shrink-0" onclick={() => (adding = true)}><Icon name="plus" class="size-3.5" />Add domain</button>{/if}
  </div>

  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}

  {#if adding}
    <form class="mt-4 flex animate-rise flex-wrap items-start gap-2 rounded-lg border border-line p-4" onsubmit={add} novalidate>
      <div class="min-w-64 flex-1">
        <Field label="Domain" id="dc-domain" error={tried ? domErr : ''}><input id="dc-domain" class="input mono" bind:value={domain} placeholder="shop.example.com or *.example.com" aria-invalid={tried && !!domErr} /></Field>
      </div>
      <div class="flex gap-2 pt-6">
        <button type="button" class="btn-ghost h-9" onclick={() => { adding = false; tried = false }}>Cancel</button>
        <button type="submit" class="btn-primary h-9" disabled={busy === 'add'}>{busy === 'add' ? 'Adding…' : 'Add'}</button>
      </div>
    </form>
  {/if}

  {#if data?.claims.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each data.claims as c (c.domain)}
        <li class="px-4 py-3">
          <div class="flex flex-wrap items-center gap-2">
            <span class="mono text-[13.5px] font-medium">{c.domain}</span>
            {#if c.status === 'verified'}
              <span class="chip bg-ok/10 !text-[11px] text-ok"><Icon name="check" class="size-3" />{c.grandfathered ? 'in use before verification' : 'verified'}</span>
            {:else}
              <span class="chip bg-warn/10 !text-[11px] text-warn">pending</span>
            {/if}
            {#if c.shared_with?.length}<span class="chip !text-[11px]" title="Grandfathered in these projects too">also {c.shared_with.join(', ')}</span>{/if}
            <span class="ml-auto flex gap-1">
              {#if c.status !== 'verified' && can.admin(project)}<button type="button" class="btn-outline h-8 text-[12.5px]" disabled={busy === c.domain} onclick={() => verify(c)}><Icon name="rotate" class="size-3.5 {busy === c.domain ? 'animate-spin' : ''}" />Verify</button>{/if}
              {#if can.admin(project)}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => remove(c)} aria-label="Remove {c.domain}"><Icon name="x" class="size-3.5" />Remove</button>{/if}
            </span>
          </div>
          {#if c.record}
            <div class="mt-2 grid gap-1 rounded-lg bg-surface-2 p-3 text-[12.5px]">
              <p class="text-muted">Create this record at your DNS provider, then press Verify:</p>
              <p class="flex items-center gap-2"><span class="w-12 text-faint">Type</span><span class="mono">TXT</span></p>
              <p class="flex items-center gap-2"><span class="w-12 text-faint">Name</span><span class="mono break-all">{c.record.name}</span><Copy text={c.record.name} label="Copy the record name" /></p>
              <p class="flex items-center gap-2"><span class="w-12 text-faint">Value</span><span class="mono break-all">{c.record.value}</span><Copy text={c.record.value} label="Copy the record value" /></p>
            </div>
          {/if}
          {#if c.error}<p class="mt-1.5 text-[12.5px] text-bad">{c.error}{#if c.checked}{' '}· checked <time datetime={c.checked}>{ago(c.checked)}</time>{/if}</p>{/if}
          <p class="mt-1 text-[12px] text-faint">
            {#if c.status === 'verified' && c.verified}Verified <time datetime={c.verified}>{ago(c.verified)}</time>{:else}Added <time datetime={c.created}>{ago(c.created)}</time>{/if}{#if c.created_by}{' '}by {c.created_by}{/if}
            {#if c.used_by.length} · used by {#each c.used_by as u, i (u)}{i ? ', ' : ''}<span class="mono">{u.split('--').slice(1).join('/') || u}</span>{/each}{/if}
          </p>
        </li>
      {/each}
    </ul>
  {:else if data && !adding}
    <p class="mt-4 text-[13px] text-muted">No domains yet.</p>
  {/if}
  {#if on && data?.unverified_in_use?.length}
    <p class="mt-3 text-[12.5px] text-muted"><Icon name="alert" class="mr-1 inline size-3.5 text-warn" />In use without a claim (kept, but cannot be added to other apps): {#each data.unverified_in_use as d, i (d)}{i ? ', ' : ''}<span class="mono">{d}</span>{/each}</p>
  {/if}
  <ManagedDNS {project} />
  {#if can.admin(project)}<DomainExpiry {project} />{/if}
</section>
