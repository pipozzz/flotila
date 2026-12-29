<script>
  // Create or edit an uptime check (modal). onsaved(check) after a save.
  import { untrack } from 'svelte'
  import Modal from './Modal.svelte'
  import ShowAsCode from './ShowAsCode.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import CheckSteps, { blankStep, fromSteps, toSteps, stepErrors, sensitive } from './CheckSteps.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import { onOpen } from '../lib/follow.svelte.js'
  import DraftBanner from './DraftBanner.svelte'

  let { open = $bindable(false), check = null, onsaved } = $props()

  let f = $state(blank())
  let tried = $state(false)
  let saving = $state(false)
  onOpen(() => open, () => { f = check ? fromCheck(check) : blank(); tried = false })

  function blank() {
    return { project: fleet.projects[0]?.name ?? '', name: '', type: 'http', target: 'https://', interval: 60, timeout: 10, expect: '200-399', keyword: '', json: [], steps: [blankStep()], dns: blankDNS(), paused: false, grace: 300, cp: true, edge: false, nodes: [], downWhen: 'any', ignoreTLS: false, certDays: 14 }
  }
  function blankDNS() { return { record: 'A', resolver: '', values: '', match: 'any' } }
  // json values: the form's text, sent as JSON when it parses (true, 200,
  // null, "x"), else as the text.
  const showValue = (v) => (v === undefined ? '' : typeof v === 'string' ? v : JSON.stringify(v))
  function parseValue(t) {
    t = t.trim()
    if (/^(true|false|null|-?\d+(\.\d+)?)$/.test(t)) return JSON.parse(t)
    if (/^".*"$/.test(t)) { try { return JSON.parse(t) } catch { /* the text */ } }
    return t
  }
  function fromCheck(c) {
    return { project: c.project, name: c.name, type: c.type, target: c.target, interval: c.interval_seconds, timeout: c.timeout_seconds,
      expect: c.expect_status ?? '200-399', keyword: c.keyword ?? '',
      json: (c.json ?? []).map((a) => ({ path: a.path, op: a.op || 'equals', value: showValue(a.value) })),
      steps: c.type === 'http-steps' ? fromSteps(c.steps) : [blankStep()],
      dns: c.dns ? { record: c.dns.record || 'A', resolver: c.dns.resolver ?? '', values: (c.dns.values ?? []).join('\n'), match: c.dns.match || 'any' } : blankDNS(), paused: !!c.paused, grace: c.grace_seconds ?? 300,
      ...fromLocations(c.locations), downWhen: c.down_when || 'any', ignoreTLS: !!c.ignore_tls, certDays: c.cert_expiry_days ?? 14 }
  }
  // locations: control-plane (the default when empty), edge (every edge
  // node) or edge:<node> (kept as they are).
  function fromLocations(ls) {
    ls = ls?.length ? ls : ['control-plane']
    return { cp: ls.includes('control-plane'), edge: ls.includes('edge'), nodes: ls.filter((l) => l.startsWith('edge:')) }
  }
  const https = $derived((f.type === 'http' && /^https:\/\//i.test(f.target.trim())) || (f.type === 'http-steps' && /^https:\/\//i.test(f.steps[0]?.url.trim() ?? '')))
  // DNS and multi-step checks and JSON assertions run on the control plane only.
  const cpOnly = $derived(f.type === 'dns' || f.type === 'http-steps' || (f.type === 'http' && f.json.length > 0))
  const timeoutMax = $derived(f.type === 'http-steps' ? 60 : 30)
  const locations = $derived(cpOnly ? ['control-plane'] : [...(f.cp ? ['control-plane'] : []), ...(f.edge ? ['edge'] : f.nodes)])
  const dnsValues = $derived(f.dns.values.split(/[\n,]/).map((v) => v.trim()).filter(Boolean))
  const errs = $derived.by(() => {
    const e = {}
    if (!check && !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(f.name)) e.name = 'Lowercase letters, digits and single dashes.'
    else if (f.name.length > 30) e.name = 'At most 30 characters.'
    if (!f.project) e.project = 'Pick a project.'
    if (f.type === 'http' && !/^https?:\/\/[^/\s]+/.test(f.target)) e.target = 'An http:// or https:// URL.'
    if (f.type === 'dns' && !/^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$/.test(f.target.trim())) e.target = 'A DNS name, e.g. shop.example.com'
    if (f.type === 'dns' && f.dns.resolver.trim() && !/^(\[[0-9a-f:]+\]|[0-9a-f:]*:[0-9a-f:]*|[A-Za-z0-9.-]+)(:\d{1,5})?$/i.test(f.dns.resolver.trim())) e.resolver = 'host:port, e.g. 1.1.1.1:53'
    if (f.type === 'dns' && dnsValues.length > 20) e.values = 'At most 20 values.'
    else if (f.type === 'dns' && f.dns.record === 'A' && dnsValues.some((v) => !/^\d{1,3}(\.\d{1,3}){3}$/.test(v))) e.values = 'IPv4 addresses, e.g. 203.0.113.10'
    else if (f.type === 'dns' && f.dns.record === 'AAAA' && dnsValues.some((v) => !v.includes(':'))) e.values = 'IPv6 addresses, e.g. 2001:db8::1'
    if (f.type === 'http') f.json.forEach((a, i) => {
      if (!/^[^.\s]+(\.[^.\s]+)*$/.test(a.path.trim())) e[`json${i}`] = 'A path like data.status or items.0.ok'
      else if (a.op !== 'exists' && !a.value.trim()) e[`json${i}`] = 'A value to compare with.'
    })
    if (f.type === 'tcp' && !/^[^\s:]+:\d{1,5}$/.test(f.target) && !/^\[[0-9a-f:]+\]:\d{1,5}$/i.test(f.target)) e.target = 'host:port, e.g. db.internal:5432'
    if (f.type === 'heartbeat') {
      if (!(f.interval >= 30 && f.interval <= 35 * 86400)) e.interval = '30 seconds to 35 days.'
      if (!(f.grace >= 1 && f.grace <= 7 * 86400)) e.grace = '1 second to 7 days.'
    } else {
      if (!(f.interval >= 30 && f.interval <= 86400)) e.interval = '30 to 86400 seconds.'
      if (!(f.timeout >= 1 && f.timeout <= timeoutMax && f.timeout <= f.interval)) e.timeout = `1 to ${timeoutMax} seconds, at most the interval.`
    }
    if (f.type !== 'heartbeat' && !locations.length) e.locations = 'Pick at least one place.'
    if (https && !(f.certDays >= 0 && f.certDays <= 365)) e.certDays = '0 (off) to 365 days.'
    if (f.type === 'http' && !/^\s*\d{3}(\s*-\s*\d{3})?(\s*,\s*\d{3}(\s*-\s*\d{3})?)*\s*$/.test(f.expect)) e.expect = 'Codes and ranges, e.g. 200-399 or 200,204.'
    if (f.type === 'http-steps') Object.assign(e, stepErrors(f.steps))
    return e
  })

  function checkBody() {
    const body = f.type === 'heartbeat'
      ? { type: 'heartbeat', interval_seconds: +f.interval, grace_seconds: +f.grace, paused: f.paused }
      : { type: f.type, target: f.target.trim(), interval_seconds: +f.interval, timeout_seconds: +f.timeout, paused: f.paused }
    if (f.type !== 'heartbeat') Object.assign(body, { locations, down_when: f.downWhen })
    if (f.type === 'http') Object.assign(body, { expect_status: f.expect.replace(/\s+/g, ''), keyword: f.keyword,
      json: f.json.map((a) => (a.op === 'exists' ? { path: a.path.trim(), op: 'exists' } : { path: a.path.trim(), op: a.op, value: parseValue(a.value) })) })
    if (f.type === 'http-steps') { delete body.target; body.steps = toSteps(f.steps) }
    if (f.type === 'dns') body.dns = { record: f.dns.record, resolver: f.dns.resolver.trim(), values: dnsValues, match: f.dns.match }
    if (https) Object.assign(body, { ignore_tls: f.ignoreTLS, cert_expiry_days: +f.certDays })
    return body
  }

  async function save(ev) {
    ev.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const id = check?.id ?? `${f.project}--${f.name}`
    const body = checkBody()
    try {
      const c = await api.putCheck(id, body)
      draft.clear()
      toast(check ? `Saved ${f.name}` : `Check ${f.name} added`)
      open = false
      onsaved?.(c)
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  // A draft while the dialog is open and edited (#733), kept when it is
  // closed without saving; secret header values and secret bodies stay out.
  const draft = useDraft({
    form: 'check', id: untrack(() => check?.id ?? ''), ready: () => open,
    secrets: 'secret header values or request bodies',
    snapshot: () => ({ ...f, steps: f.steps.map((st) => ({ ...st,
      headers: st.headers.map((h) => (h.secret || sensitive(h.name) ? { ...h, value: '' } : h)),
      body: st.bodySecret ? '' : st.body })) }),
    restore: (d) => {
      f = { ...f, ...d, ...(check ? { project: f.project, name: f.name } : {}) }
    },
  })
</script>

<Modal bind:open wide title={check ? `Edit ${check.name}` : 'New uptime check'}>
  {#snippet children()}
    <form id="check-form" class="grid gap-5 text-ink" onsubmit={save} novalidate {@attach draft.track}>
      <DraftBanner {draft} kind="check" class="" />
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
          {#each [['http', 'HTTP(S) request'], ['http-steps', 'Multi-step HTTP'], ['tcp', 'TCP connection'], ['dns', 'DNS record'], ['heartbeat', 'Heartbeat (pinged)']] as [v, t] (v)}
            <button type="button" role="radio" aria-checked={f.type === v}
              onclick={() => { if (f.type !== v) { if (v === 'http-steps' && f.type === 'http' && /^https?:\/\/[^/\s]+/.test(f.target)) f.steps = [blankStep(f.target.trim())]; if (v === 'http-steps' && f.timeout < 30) f.timeout = Math.min(30, f.interval); f.type = v; f.target = v === 'http' ? 'https://' : ''; if (v === 'heartbeat' && f.interval < 300) f.interval = 86400 } }}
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
      {#if f.type === 'http-steps'}
        <CheckSteps bind:steps={f.steps} {errs} {tried} />
      {:else}
      <Field label={f.type === 'http' ? 'URL' : f.type === 'dns' ? 'Name' : 'Host and port'} id="c-target" error={tried ? errs.target : ''}
        hint={f.type === 'http' ? 'Requested with GET; redirects are followed.' : f.type === 'dns' ? 'The name whose record is looked up.' : 'A connection is opened and closed.'}>
        <input id="c-target" class="input mono" bind:value={f.target} autocomplete="off" placeholder={f.type === 'http' ? 'https://shop.example.com/health' : f.type === 'dns' ? 'shop.example.com' : 'db.example.com:5432'} aria-invalid={tried && !!errs.target} />
      </Field>
      {/if}
      {#if f.type === 'dns'}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Record type" id="c-rec">
            <select id="c-rec" class="input mono" bind:value={f.dns.record}>
              {#each ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'NS'] as r (r)}<option value={r}>{r}</option>{/each}
            </select>
          </Field>
          <Field label="Resolver" id="c-res" optional error={tried ? errs.resolver : ''} hint="host:port of the DNS server to ask; empty: the control plane's own.">
            <input id="c-res" class="input mono" bind:value={f.dns.resolver} autocomplete="off" placeholder="1.1.1.1:53" aria-invalid={tried && !!errs.resolver} />
          </Field>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Expected values" id="c-vals" optional error={tried ? errs.values : ''}
            hint={f.dns.record === 'TXT' ? 'One per line, the whole text. Empty: any answer passes.' : f.dns.record === 'MX' ? 'Mail server names, one per line. Empty: any answer passes.' : 'One per line. Empty: any answer passes.'}>
            <textarea id="c-vals" class="input mono" rows="3" bind:value={f.dns.values} placeholder={f.dns.record === 'A' ? '203.0.113.10' : f.dns.record === 'AAAA' ? '2001:db8::10' : f.dns.record === 'TXT' ? 'v=spf1 include:_spf.example.com -all' : 'edge.example.net'} aria-invalid={tried && !!errs.values}></textarea>
          </Field>
          {#if dnsValues.length > 1}
            <Field label="Passes when" id="c-match">
              <select id="c-match" class="input" bind:value={f.dns.match}>
                <option value="any">Any of the values is in the answer</option>
                <option value="all">All of the values are in the answer</option>
              </select>
            </Field>
          {/if}
        </div>
      {/if}
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Every (seconds)" id="c-int" error={tried ? errs.interval : ''} hint="30 seconds to a day.">
          <input id="c-int" class="input mono" type="number" min="30" max="86400" bind:value={f.interval} aria-invalid={tried && !!errs.interval} />
        </Field>
        <Field label="Timeout (seconds)" id="c-to" error={tried ? errs.timeout : ''} hint={f.type === 'http-steps' ? 'For all the steps together.' : ''}>
          <input id="c-to" class="input mono" type="number" min="1" max={timeoutMax} bind:value={f.timeout} aria-invalid={tried && !!errs.timeout} />
        </Field>
      </div>
      {/if}
      {#if cpOnly}
        <p class="text-[12.5px] text-faint">{f.type === 'dns' ? 'DNS checks' : f.type === 'http-steps' ? 'Multi-step checks' : 'Checks with JSON assertions'} run from the control plane only.</p>
      {:else if f.type !== 'heartbeat'}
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
        <div>
          <p class="mb-1.5 text-[13px] font-medium">JSON assertions <span class="font-normal text-faint">· optional, all must pass</span></p>
          {#each f.json as a, i (i)}
            <div class="mb-2 grid grid-cols-[1fr_9rem_1fr_auto] items-center gap-2">
              <input class="input mono" bind:value={a.path} placeholder="data.status" aria-label="Path" aria-invalid={tried && !!errs[`json${i}`]} />
              <select class="input" bind:value={a.op} aria-label="Condition">
                <option value="equals">equals</option>
                <option value="not_equals">not equals</option>
                <option value="exists">exists</option>
              </select>
              <input class="input mono" bind:value={a.value} placeholder={a.op === 'exists' ? '' : 'ok'} disabled={a.op === 'exists'} aria-label="Value" />
              <button type="button" class="btn-ghost px-2 text-muted hover:text-bad" aria-label="Remove assertion" onclick={() => f.json.splice(i, 1)}>×</button>
              {#if tried && errs[`json${i}`]}<p class="col-span-4 -mt-1 text-[12px] text-bad">{errs[`json${i}`]}</p>{/if}
            </div>
          {/each}
          {#if f.json.length < 5}
            <button type="button" class="chip hover:text-ink" onclick={() => f.json.push({ path: '', op: 'equals', value: '' })}>+ Add assertion</button>
          {/if}
          <p class="mt-1.5 text-[12px] text-faint">Keys and array indices separated by dots, e.g. <code class="mono">items.0.ok</code>. Values like <code class="mono">true</code>, <code class="mono">200</code> or <code class="mono">null</code> match those JSON values; anything else is text.</p>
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
    <ShowAsCode kind="check" id={() => check?.id ?? `${f.project}--${f.name}`} spec={checkBody} class="btn-ghost mr-auto" />
    <button type="submit" form="check-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : check ? 'Save' : 'Add check'}</button>
  {/snippet}
</Modal>
