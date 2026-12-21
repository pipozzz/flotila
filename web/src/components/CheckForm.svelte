<script>
  // Create or edit an uptime check (modal). onsaved(check) after a save.
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), check = null, onsaved } = $props()

  let f = $state(blank())
  let tried = $state(false)
  let saving = $state(false)
  $effect(() => { if (open) { f = check ? fromCheck(check) : blank(); tried = false } })

  function blank() {
    return { project: fleet.projects[0]?.name ?? '', name: '', type: 'http', target: 'https://', interval: 60, timeout: 10, expect: '200-399', keyword: '', paused: false, grace: 300, cp: true, edge: false, nodes: [], downWhen: 'any', ignoreTLS: false, certDays: 14 }
  }
  function fromCheck(c) {
    return { project: c.project, name: c.name, type: c.type, target: c.target, interval: c.interval_seconds, timeout: c.timeout_seconds,
      expect: c.expect_status ?? '200-399', keyword: c.keyword ?? '', paused: !!c.paused, grace: c.grace_seconds ?? 300,
      ...fromLocations(c.locations), downWhen: c.down_when || 'any', ignoreTLS: !!c.ignore_tls, certDays: c.cert_expiry_days ?? 14 }
  }
  // locations: control-plane (the default when empty), edge (every edge
  // node) or edge:<node> (kept as they are).
  function fromLocations(ls) {
    ls = ls?.length ? ls : ['control-plane']
    return { cp: ls.includes('control-plane'), edge: ls.includes('edge'), nodes: ls.filter((l) => l.startsWith('edge:')) }
  }
  const https = $derived(f.type === 'http' && /^https:\/\//i.test(f.target.trim()))
  const locations = $derived([...(f.cp ? ['control-plane'] : []), ...(f.edge ? ['edge'] : f.nodes)])
  const errs = $derived.by(() => {
    const e = {}
    if (!check && !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(f.name)) e.name = 'Lowercase letters, digits and single dashes.'
    else if (f.name.length > 30) e.name = 'At most 30 characters.'
    if (!f.project) e.project = 'Pick a project.'
    if (f.type === 'http' && !/^https?:\/\/[^/\s]+/.test(f.target)) e.target = 'An http:// or https:// URL.'
    if (f.type === 'tcp' && !/^[^\s:]+:\d{1,5}$/.test(f.target) && !/^\[[0-9a-f:]+\]:\d{1,5}$/i.test(f.target)) e.target = 'host:port, e.g. db.internal:5432'
    if (f.type === 'heartbeat') {
      if (!(f.interval >= 30 && f.interval <= 35 * 86400)) e.interval = '30 seconds to 35 days.'
      if (!(f.grace >= 1 && f.grace <= 7 * 86400)) e.grace = '1 second to 7 days.'
    } else {
      if (!(f.interval >= 30 && f.interval <= 86400)) e.interval = '30 to 86400 seconds.'
      if (!(f.timeout >= 1 && f.timeout <= 30 && f.timeout <= f.interval)) e.timeout = '1 to 30 seconds, at most the interval.'
    }
    if (f.type !== 'heartbeat' && !locations.length) e.locations = 'Pick at least one place.'
    if (https && !(f.certDays >= 0 && f.certDays <= 365)) e.certDays = '0 (off) to 365 days.'
    if (f.type === 'http' && !/^\s*\d{3}(\s*-\s*\d{3})?(\s*,\s*\d{3}(\s*-\s*\d{3})?)*\s*$/.test(f.expect)) e.expect = 'Codes and ranges, e.g. 200-399 or 200,204.'
    return e
  })

  async function save(ev) {
    ev.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const id = check?.id ?? `${f.project}--${f.name}`
    const body = f.type === 'heartbeat'
      ? { type: 'heartbeat', interval_seconds: +f.interval, grace_seconds: +f.grace, paused: f.paused }
      : { type: f.type, target: f.target.trim(), interval_seconds: +f.interval, timeout_seconds: +f.timeout, paused: f.paused }
    if (f.type !== 'heartbeat') Object.assign(body, { locations, down_when: f.downWhen })
    if (f.type === 'http') Object.assign(body, { expect_status: f.expect.replace(/\s+/g, ''), keyword: f.keyword })
    if (https) Object.assign(body, { ignore_tls: f.ignoreTLS, cert_expiry_days: +f.certDays })
    try {
      const c = await api.putCheck(id, body)
      toast(check ? `Saved ${f.name}` : `Check ${f.name} added`)
      open = false
      onsaved?.(c)
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<Modal bind:open wide title={check ? `Edit ${check.name}` : 'New uptime check'}>
  {#snippet children()}
    <form id="check-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
      {#if !check}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Project" id="c-proj" error={tried ? errs.project : ''} hint="Who sees it, and which status pages can show it.">
            <select id="c-proj" class="input" bind:value={f.project}>
              {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
            </select>
          </Field>
          <Field label="Name" id="c-name" error={tried ? errs.name : ''} hint="e.g. website">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="c-name" class="input mono" bind:value={f.name} autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
          </Field>
        </div>
      {/if}
      <div>
        <p class="mb-1.5 text-[13px] font-medium">Type</p>
        <div class="flex gap-2" role="radiogroup" aria-label="Check type">
          {#each [['http', 'HTTP(S) request'], ['tcp', 'TCP connection'], ['heartbeat', 'Heartbeat (pinged)']] as [v, t] (v)}
            <button type="button" role="radio" aria-checked={f.type === v}
              onclick={() => { if (f.type !== v) { f.type = v; f.target = v === 'http' ? 'https://' : ''; if (v === 'heartbeat' && f.interval < 300) f.interval = 86400 } }}
              class="rounded-full border px-3 py-1.5 text-[12.5px] {f.type === v ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">{t}</button>
          {/each}
        </div>
      </div>
      {#if f.type === 'heartbeat'}
        <p class="rounded-lg bg-surface-2 px-3.5 py-3 text-[13px] text-muted">flotila makes no request: your job calls the check's ping URL when it ran (shown after saving). The check goes down when no ping arrives in time, or when the job pings <code class="mono">/fail</code>.</p>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Expected every (seconds)" id="c-int" error={tried ? errs.interval : ''} hint="How often the job runs.">
            <input id="c-int" class="input mono" type="number" min="30" bind:value={f.interval} aria-invalid={tried && !!errs.interval} />
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each [['5 min', 300], ['hourly', 3600], ['daily', 86400], ['weekly', 604800]] as [l, v] (v)}<button type="button" class="chip hover:text-ink {+f.interval === v ? '!border-accent !text-accent' : ''}" onclick={() => (f.interval = v)}>{l}</button>{/each}
            </div>
          </Field>
          <Field label="Grace (seconds)" id="c-grace" error={tried ? errs.grace : ''} hint="Extra time before a late ping counts as missed, e.g. how long the job may run.">
            <input id="c-grace" class="input mono" type="number" min="1" bind:value={f.grace} aria-invalid={tried && !!errs.grace} />
          </Field>
        </div>
      {:else}
      <Field label={f.type === 'http' ? 'URL' : 'Host and port'} id="c-target" error={tried ? errs.target : ''}
        hint={f.type === 'http' ? 'Requested with GET; redirects are followed.' : 'A connection is opened and closed.'}>
        <input id="c-target" class="input mono" bind:value={f.target} autocomplete="off" placeholder={f.type === 'http' ? 'https://shop.example.com/health' : 'db.example.com:5432'} aria-invalid={tried && !!errs.target} />
      </Field>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Every (seconds)" id="c-int" error={tried ? errs.interval : ''} hint="30 seconds to a day.">
          <input id="c-int" class="input mono" type="number" min="30" max="86400" bind:value={f.interval} aria-invalid={tried && !!errs.interval} />
        </Field>
        <Field label="Timeout (seconds)" id="c-to" error={tried ? errs.timeout : ''}>
          <input id="c-to" class="input mono" type="number" min="1" max="30" bind:value={f.timeout} aria-invalid={tried && !!errs.timeout} />
        </Field>
      </div>
      {/if}
      {#if f.type !== 'heartbeat'}
        <div class="grid gap-4 sm:grid-cols-2">
          <div>
            <p class="mb-1.5 text-[13px] font-medium">Run from</p>
            <div class="flex flex-wrap gap-2" role="group" aria-label="Run from">
              <button type="button" aria-pressed={f.cp} onclick={() => (f.cp = !f.cp)}
                class="rounded-full border px-3 py-1.5 text-[12.5px] {f.cp ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">Control plane</button>
              <button type="button" aria-pressed={f.edge} onclick={() => (f.edge = !f.edge)}
                class="rounded-full border px-3 py-1.5 text-[12.5px] {f.edge ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">Every edge node</button>
            </div>
            {#if !f.edge && f.nodes.length}<p class="mt-1.5 text-[12px] text-muted">Also from {f.nodes.map((n) => n.slice(5)).join(', ')}</p>{/if}
            {#if tried && errs.locations}<p class="mt-1.5 text-[12px] text-bad">{errs.locations}</p>{:else}<p class="mt-1.5 text-[12px] text-faint">Edge nodes probe from their own network, as your users reach them.</p>{/if}
          </div>
          {#if locations.length > 1 || f.edge}
            <Field label="Down when" id="c-down" hint="How many of the places reporting must fail.">
              <select id="c-down" class="input" bind:value={f.downWhen}>
                <option value="any">Any place fails</option>
                <option value="majority">Most places fail</option>
                <option value="all">Every place fails</option>
              </select>
            </Field>
          {/if}
        </div>
      {/if}
      {#if f.type === 'http'}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Expected status" id="c-exp" error={tried ? errs.expect : ''} hint="Codes and ranges.">
            <input id="c-exp" class="input mono" bind:value={f.expect} aria-invalid={tried && !!errs.expect} />
          </Field>
          <Field label="Response contains" id="c-kw" optional hint="Fails when the body lacks this text.">
            <input id="c-kw" class="input" bind:value={f.keyword} maxlength="200" />
          </Field>
        </div>
      {/if}
      {#if https}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Certificate warning (days)" id="c-cert" error={tried ? errs.certDays : ''} hint="cert_expiring fires this many days before the certificate expires; 0 turns it off.">
            <input id="c-cert" class="input mono" type="number" min="0" max="365" bind:value={f.certDays} aria-invalid={tried && !!errs.certDays} />
          </Field>
          <div class="flex items-center gap-3 sm:pt-6">
            <Toggle id="c-tls" bind:checked={f.ignoreTLS} label="Ignore certificate errors" />
            <label for="c-tls" class="text-[13px]">Ignore certificate errors <span class="text-faint">· self-signed, expired or another name is not a failure</span></label>
          </div>
        </div>
      {/if}
      <div class="flex items-center gap-3">
        <Toggle id="c-paused" bind:checked={f.paused} label="Paused" />
        <label for="c-paused" class="text-[13px]">Paused <span class="text-faint">· not run, no alerts</span></label>
      </div>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="check-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : check ? 'Save' : 'Add check'}</button>
  {/snippet}
</Modal>
