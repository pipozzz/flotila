<script>
  import { plural } from '../lib/plural.js'
  // CrowdSec at the edge (admin): on/off, how it runs, the addresses blocked
  // now (unblock, block by hand) and the scenarios that fired lately.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { paged } from '../lib/lists.svelte.js'
  import MoreRows from './MoreRows.svelte'
  import { toast } from '../lib/toast.svelte.js'

  let c = $state(undefined)
  let decisions = $state([])
  // One row per address: a scanner sets off several scenarios, each its own decision.
  const blocked = $derived.by(() => {
    const m = new Map()
    for (const d of decisions) {
      const g = m.get(d.value)
      if (!g) { m.set(d.value, { ...d, ids: [d.id], scenarios: [d.scenario], events: d.events || 1 }); continue }
      g.ids.push(d.id)
      g.events += d.events || 1
      if (!g.scenarios.includes(d.scenario)) g.scenarios.push(d.scenario)
      if (new Date(d.until) > new Date(g.until)) g.until = d.until
    }
    return [...m.values()]
  })
  const page = paged(10)
  let loadError = $state('')
  async function load() {
    try {
      c = await api.crowdsec(); loadError = ''
      decisions = c.enabled && c.healthy ? await api.crowdsecDecisions() : []
    } catch (e) { loadError = e }
  }
  load()
  $effect(() => { const t = setInterval(load, 20000); return () => clearInterval(t) })

  let open = $state(false)
  let ed = $state(null)
  let saving = $state(false)
  function openEdit() {
    ed = { enabled: c.enabled || !c.updated, community: c.community, enroll_key: '', remove_key: false }
    open = true
  }
  async function save(e) {
    e?.preventDefault()
    saving = true
    const body = { enabled: ed.enabled, community: ed.community }
    if (ed.remove_key) body.enroll_key = '-'
    else if (ed.enroll_key) body.enroll_key = ed.enroll_key.trim()
    try {
      const was = c.enabled
      c = await api.putCrowdSec(body)
      toast(c.enabled && !was ? 'CrowdSec is starting; the edge uses it once its Local API is healthy' : c.enabled ? 'Saved' : 'CrowdSec is off')
      open = false
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }

  let allowOpen = $state(false)
  let allowText = $state('')
  let allowErr = $state('')
  const entries = $derived(allowText.split(/[\s,]+/).filter(Boolean))
  function openAllow() { allowText = (c.allow ?? []).join('\n'); allowErr = ''; allowOpen = true }
  async function saveAllow(e) {
    e?.preventDefault()
    const bad = entries.find((v) => !ipRe.test(v))
    allowErr = bad ? `${bad} is not an IP address or a range.` : ''
    if (allowErr) return
    saving = true
    try {
      c = await api.putCrowdSec({ allow: entries })
      toast(c.enabled ? 'Saved; bans on these addresses are lifted within a minute or two' : 'Saved')
      allowOpen = false; load()
    } catch (err) { allowErr = err.message } finally { saving = false }
  }

  let unblock = $state(null)
  let unblockOpen = $state(false)
  async function doUnblock() {
    try { for (const id of unblock.ids) await api.crowdsecUnblock(id); toast(`${unblock.value} unblocked`); decisions = decisions.filter((d) => !unblock.ids.includes(d.id)); unblockOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }

  let banOpen = $state(false)
  let ban = $state({ value: '', duration: '24h', reason: '' })
  let banErr = $state('')
  const ipRe = /^([0-9]{1,3}(\.[0-9]{1,3}){3}|[0-9a-fA-F:]+:[0-9a-fA-F:.]*)(\/[0-9]{1,3})?$/
  async function doBan(e) {
    e?.preventDefault()
    banErr = ipRe.test(ban.value.trim()) ? '' : 'An IP address or a range, e.g. 203.0.113.7 or 203.0.113.0/24.'
    if (banErr) return
    try {
      await api.crowdsecBan({ value: ban.value.trim(), duration: ban.duration, reason: ban.reason.trim() })
      toast(`${ban.value} blocked; edge nodes apply it within 15 seconds`)
      banOpen = false; ban = { value: '', duration: '24h', reason: '' }; load()
    } catch (err) { toast(err.message, 'bad') }
  }
  const durations = [['1h', '1 hour'], ['24h', '1 day'], ['168h', '1 week'], ['720h', '30 days'], ['8760h', '1 year']]
  function left(until) {
    const s = (new Date(until) - Date.now()) / 1000
    if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`
    if (s < 172800) return `${Math.round(s / 3600)} h`
    return `${Math.round(s / 86400)} d`
  }
</script>

<section class="mt-10" aria-labelledby="h-cs">
  <div class="flex flex-wrap items-end gap-3">
    <div class="row-text">
      <h2 id="h-cs" class="flex items-center gap-2 text-[18px] font-semibold tracking-tight">CrowdSec
        {#if c}<span class="rounded-full px-2 py-0.5 text-[12px] font-medium {c.enabled ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{c.enabled ? 'On' : 'Off'}</span>{/if}
      </h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Agents on the edge nodes read the access logs and ban addresses that scan, brute-force or exploit (CrowdSec scenarios); the edge blocks them with 403. Optional: share signals and get the community blocklist.</p>
    </div>
    {#if c}
      {#if c.enabled && c.healthy}<button type="button" class="btn-ghost border border-line" onclick={() => { banOpen = true; banErr = '' }}><Icon name="shield" class="size-3.5" />Block an address</button>{/if}
      <button type="button" class="btn-ghost border border-line" onclick={openEdit}><Icon name={c.enabled ? 'settings' : 'plus'} class="size-3.5" />{c.enabled ? 'Settings' : 'Turn on'}</button>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="mt-3" />{/if}

  {#if c}
    {#if !c.edge_image_ok}
      <p class="mt-4 flex items-start gap-2 rounded-xl border border-warn/40 bg-warn/5 px-4 py-3 text-[13px]"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>The edge runs <span class="mono">{c.edge_image}</span>, which has no CrowdSec bouncer. Update the edge (deploy/install.sh, edge image 2.11-3 or newer) before turning it on.</span></p>
    {/if}
    {#if !c.enabled}
      <p class="card mt-4 px-5 py-8 text-center text-[13px] text-faint">Off. Turning it on runs CrowdSec's Local API and an agent on every edge node.</p>
    {:else}
      {#if c.error}
        <p class="mt-4 flex items-start gap-2 rounded-xl border border-warn/40 bg-warn/5 px-4 py-3 text-[13px]"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{c.error}</span></p>
      {/if}
      <div class="card mt-4 flex flex-wrap items-center gap-x-6 gap-y-1 px-5 py-3 text-[12.5px] text-muted">
        <span class="inline-flex items-center gap-1.5 {c.healthy ? 'text-ok' : 'text-warn'}"><Icon name={c.healthy ? 'check' : 'clock'} class="size-3.5" />Local API {c.healthy ? 'healthy' : 'starting'}</span>
        <span><strong class="text-ink">{c.agents}</strong> of {plural(c.edge_nodes, 'agent')} running</span>
        <span><strong class="text-ink">{c.decisions ?? 0}</strong> blocked</span>
        <span>community {c.community ? 'on' : 'off'}{c.enroll_key_set ? ' · enrolled in the console' : ''}</span>
        <span class="mono">{c.collections.join(' · ')}</span>
      </div>

      {#if c.scenarios?.length}
        <div class="card mt-4 px-5 py-3">
          <p class="text-[11.5px] uppercase tracking-wide text-faint">Scenarios that fired, last 24 hours</p>
          <ul class="mt-2 flex flex-wrap gap-2">
            {#each c.scenarios as sc (sc.name)}<li class="mono rounded-lg bg-surface-2 px-2.5 py-1 text-[12px]">{sc.name} <span class="text-muted">× {sc.alerts}</span></li>{/each}
          </ul>
        </div>
      {/if}

      <div class="card mt-4 flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
        <div class="row-text">
          <p class="text-[13px] font-medium">Never blocked</p>
          <p class="text-[12.5px] text-muted">{#if c.allow?.length}<span class="mono break-all">{c.allow.join(' · ')}</span>{:else}No addresses. Add yours, so that working on your own apps cannot lock you out.{/if}</p>
        </div>
        <button type="button" class="btn-ghost border border-line" onclick={openAllow}>{c.allow?.length ? 'Edit' : 'Add addresses'}</button>
      </div>

      <div class="card mt-4 overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <caption class="sr-only">Blocked addresses</caption>
          <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2.5 font-medium">Address</th><th class="px-5 py-2.5 font-medium">Why</th><th class="px-5 py-2.5 font-medium">By</th><th class="px-5 py-2.5 font-medium">Left</th><th class="px-5 py-2.5"><span class="sr-only">Unblock</span></th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each blocked.slice(0, page.limit) as d (d.value)}
              <tr>
                <td class="mono whitespace-nowrap px-5 py-3">{d.value}{#if d.country}<span class="text-faint"> · {d.country}</span>{/if}</td>
                <td class="px-5 py-3"><span class="mono text-[12.5px]">{d.scenarios.join(', ')}</span>{#if d.events > 1}<span class="text-faint"> · {d.events} events</span>{/if}</td>
                <td class="whitespace-nowrap px-5 py-3 text-muted" title={d.created ? new Date(d.created).toLocaleString() : ''}>{d.origin === 'crowdsec' ? 'agent' : d.origin === 'flotila' || d.origin === 'cscli' ? 'admin' : d.origin}{d.created ? ` · ${ago(d.created)}` : ''}</td>
                <td class="whitespace-nowrap px-5 py-3 text-muted" title={new Date(d.until).toLocaleString()}>{left(d.until)}</td>
                <td class="px-5 py-3 text-right"><button type="button" class="btn-ghost h-8 border border-line px-2.5 text-[12.5px]" onclick={() => { unblock = d; unblockOpen = true }}>Unblock</button></td>
              </tr>
            {:else}
              <tr><td colspan="5" class="px-5 py-6 text-center text-faint">{c.healthy ? 'Nothing blocked.' : 'Waiting for the Local API.'}</td></tr>
            {/each}
          </tbody>
        </table>
        <MoreRows shown={Math.min(page.limit, blocked.length)} total={blocked.length} what="addresses" step={10} onmore={page.more} onall={() => page.all(blocked.length)} />
      </div>
    {/if}
  {/if}
</section>

<Modal bind:open title="CrowdSec">
  {#snippet children()}
    {#if ed}
      <form id="cs-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        <span class="flex items-start gap-2.5">
          <Toggle id="cs-on" label="CrowdSec at the edge" bind:checked={ed.enabled} />
          <label for="cs-on" class="text-[13px]">CrowdSec at the edge <span class="block text-faint">Off stops the Local API and the agents; the edge stops checking first.</span></label>
        </span>
        <span class="flex items-start gap-2.5">
          <Toggle id="cs-community" label="Community" bind:checked={ed.community} />
          <label for="cs-community" class="text-[13px]">Community <span class="block text-faint">Share the addresses your edge bans with CrowdSec and block the ones in the community blocklist (the Central API). Off: only your own decisions.</span></label>
        </span>
        {#if ed.community}
          <Field label="Console enrollment key (optional)" id="cs-enroll" hint={c.enroll_key_set ? 'Enrolled. Empty = keep.' : 'From app.crowdsec.net → Security Engines → Enroll: alerts and decisions in the CrowdSec console.'}>
            <input id="cs-enroll" class="input mono" type="password" bind:value={ed.enroll_key} autocomplete="off" placeholder={c.enroll_key_set ? '••••••••' : ''} disabled={ed.remove_key} />
          </Field>
          {#if c.enroll_key_set}<label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={ed.remove_key} />Forget the enrollment key</label>{/if}
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="cs-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={banOpen} title="Block an address">
  {#snippet children()}
    <form id="cs-ban" class="grid gap-4 text-ink" onsubmit={doBan} novalidate>
      <Field label="Address or range" id="cs-ban-v" error={banErr}>
        <input id="cs-ban-v" class="input mono" bind:value={ban.value} placeholder="203.0.113.7 or 203.0.113.0/24" aria-invalid={!!banErr} />
      </Field>
      <Field label="For" id="cs-ban-d">
        <select id="cs-ban-d" class="input w-48" bind:value={ban.duration}>{#each durations as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
      </Field>
      <Field label="Reason (optional)" id="cs-ban-r">
        <input id="cs-ban-r" class="input" bind:value={ban.reason} maxlength="200" placeholder="blocked by you" />
      </Field>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (banOpen = false)}>Cancel</button>
    <button type="submit" form="cs-ban" class="btn-danger">Block</button>
  {/snippet}
</Modal>

<Modal bind:open={allowOpen} title="Never blocked">
  {#snippet children()}
    <form id="cs-allow" class="grid gap-3 text-ink" onsubmit={saveAllow} novalidate>
      <Field label="Addresses and ranges" id="cs-allow-v" error={allowErr} hint="One per line, up to 20. CrowdSec never blocks them, whatever they do, and bans on them are lifted.">
        <textarea id="cs-allow-v" class="input mono h-32 w-full py-2 text-[12.5px]" bind:value={allowText} placeholder={'203.0.113.7\n198.51.100.0/24'} spellcheck="false" aria-invalid={!!allowErr}></textarea>
      </Field>
      {#if c?.your_address && !entries.includes(c.your_address)}
        <button type="button" class="btn-ghost justify-self-start border border-line" onclick={() => (allowText = [...entries, c.your_address].join('\n'))}><Icon name="plus" class="size-3.5" />Add my address <span class="mono">{c.your_address}</span></button>
      {/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (allowOpen = false)}>Cancel</button>
    <button type="submit" form="cs-allow" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={unblockOpen} title="Unblock {unblock?.value}?">
  <p>The edge lets it through again within 15 seconds. If it keeps misbehaving, an agent bans it again.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (unblockOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={doUnblock}>Unblock</button>
  {/snippet}
</Modal>
