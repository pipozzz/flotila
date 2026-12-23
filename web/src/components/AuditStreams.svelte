<script>
  // Audit log streaming (admins, cluster-wide): the event log sent to a
  // syslog server, an S3 bucket or an HTTP endpoint, each with a cursor
  // that moves only after the sink accepted a batch. Credentials are
  // write-only: the form shows which are set and keeps them when left
  // empty. Shows lag, failures and lost events per sink.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { onDestroy } from 'svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { eventGroups, eventLabel } from '../lib/events.js'

  let data = $state(null)
  let loadError = $state('')
  async function load() {
    try { data = await api.auditSinks(); loadError = '' } catch (e) { loadError = e }
  }
  load()
  const timer = setInterval(() => { if (!document.hidden && !open) load() }, 15000)
  onDestroy(() => clearInterval(timer))

  const admin = $derived(can.admin())
  const kinds = { syslog: 'Syslog', s3: 'S3 bucket', http: 'HTTP endpoint' }
  const facilities = ['local0', 'local1', 'local2', 'local3', 'local4', 'local5', 'local6', 'local7', 'auth', 'authpriv', 'daemon', 'user']
  const nameRe = /^[a-z][a-z0-9-]{0,30}$/
  const n = (x) => Intl.NumberFormat().format(x ?? 0)
  const fullTime = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'medium' })
  const dur = (s) => (s < 90 ? `${Math.round(s)} s` : s < 5400 ? `${Math.round(s / 60)} min` : s < 172800 ? `${Math.round(s / 3600)} h` : `${Math.round(s / 86400)} days`)
  const until = (t) => dur(Math.max(0, (new Date(t) - Date.now()) / 1000))
  const where = (k) => (k.kind === 'syslog' ? `${k.transport}://${k.address}` : k.kind === 's3' ? `${k.endpoint}/${k.bucket}/${k.prefix ?? ''}` : k.url)
  const typesText = (k) => (k.types?.length ? (k.types.length <= 3 ? k.types.map(eventLabel).join(', ') : `${k.types.length} event types`) : 'every event')
  const privateHost = (h) => /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.|\[?fd|\[?fc)/i.test(h) || !h.includes('.') || /\.(local|lan|internal|home\.arpa|consul|localhost)$/i.test(h)
  const hostOf = (u) => { try { return new URL(u).hostname } catch { return '' } }
  const originOf = (u) => { try { const x = new URL(u.trim()); return `${x.protocol}//${x.host}`.toLowerCase() } catch { return '' } }

  function status(k) {
    if (k.paused) return { word: 'Paused', icon: 'pause', tone: 'text-muted bg-surface-2' }
    if (k.state.failing) return { word: 'Failing', icon: 'alert', tone: 'text-bad bg-bad/10' }
    if (k.state.lag_seconds > 900 && k.kind !== 's3') return { word: 'Behind', icon: 'clock', tone: 'text-warn bg-warn/10' }
    if (k.kind === 's3' && k.state.lag_events > 0 && k.state.lag_seconds < (k.interval_s ?? 300) + 60) return { word: 'Collecting', icon: 'clock', tone: 'text-info bg-info/10' }
    return { word: 'Streaming', icon: 'check', tone: 'text-ok bg-ok/10' }
  }

  // ---------- the form ----------
  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  const blank = { name: '', kind: 'syslog', address: '', transport: 'tls', facility: 'local0', ca_cert: '', client_cert: '', client_key: '',
    endpoint: '', region: '', bucket: '', prefix: 'flotila/', access_key: '', secret_key: '', interval_s: 300,
    url: '', batch_size: 100, headers: [], allTypes: true, types: [], paused: false, start: 'now' }
  function openNew() {
    ed = { ...structuredClone(blank), isNew: true }
    tried = false; saveError = ''; open = true
    queueMicrotask(() => document.getElementById('as-name')?.focus())
  }
  function openEdit(k) {
    ed = { ...structuredClone(blank), ...structuredClone(k), isNew: false, oldKind: k.kind, oldUrl: k.url ?? '', client_key: '', access_key: '', secret_key: '',
      ca_cert: k.ca_cert ?? '', client_cert: k.client_cert ?? '', prefix: k.prefix ?? '', region: k.region ?? '',
      headers: (k.header_names ?? []).map((name) => ({ name, value: '', stored: true })),
      allTypes: !k.types?.length, types: [...(k.types ?? [])] }
    tried = false; saveError = ''; open = true
  }
  const keep = $derived(ed && !ed.isNew && ed.kind === ed.oldKind)
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.isNew && (!nameRe.test(ed.name) || ed.name.includes('--'))) e.name = 'Lowercase letters, digits and single dashes, up to 31, starting with a letter.'
    if (ed.isNew && data?.sinks?.some((k) => k.name === ed.name)) e.name = 'A sink with this name exists.'
    if (ed.kind === 'syslog') {
      if (!/^(\[[0-9a-fA-F:]+\]|[A-Za-z0-9.-]+):\d{1,5}$/.test(ed.address.trim())) e.address = 'host:port, e.g. siem.example.com:6514.'
      if (ed.transport === 'tls' && ed.client_cert.trim() && !ed.client_key && !(keep && ed.has_client_key)) e.client_key = 'The client certificate’s private key (PEM).'
      if (ed.transport === 'tls' && !ed.client_cert.trim() && ed.client_key) e.client_cert = 'The certificate for this key (PEM).'
    }
    if (ed.kind === 's3') {
      const u = ed.endpoint.trim()
      if (!/^https?:\/\/[^\s/?#@]+\/?$/.test(u)) e.endpoint = 'The endpoint only: https://host[:port], no path.'
      else if (u.startsWith('http:') && !privateHost(hostOf(u))) e.endpoint = 'https (plain http only to a private address or an internal name).'
      if (!/^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(ed.bucket.trim())) e.bucket = '3-63 lowercase letters, digits, dots and dashes.'
      if (ed.prefix.includes('..') || !/^[A-Za-z0-9!_.*'()/-]{0,200}$/.test(ed.prefix.trim())) e.prefix = 'Letters, digits and !_.*\'()/- without “..”.'
      if (!(ed.interval_s >= 60 && ed.interval_s <= 3600)) e.interval_s = '60-3600 seconds.'
      if ((!ed.access_key && !(keep && ed.has_access_key)) || (!ed.secret_key && !(keep && ed.has_secret_key))) e.keys = 'Both keys are required.'
    }
    if (ed.kind === 'http') {
      const u = ed.url.trim()
      if (!/^https?:\/\/[^\s#@]+$/.test(u)) e.url = 'An https URL.'
      else if (u.startsWith('http:') && !privateHost(hostOf(u))) e.url = 'https (plain http only to a private address or an internal name).'
      if (!(ed.batch_size >= 1 && ed.batch_size <= 500)) e.batch_size = '1-500 events.'
      const names = ed.headers.map((h) => h.name.trim().toLowerCase())
      if (ed.headers.length > 10) e.headers = 'At most 10 headers.'
      else if (ed.headers.some((h) => !/^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$/.test(h.name.trim()))) e.headers = 'Header names: letters, digits and dashes.'
      else if (new Set(names).size !== names.length) e.headers = 'Each header once.'
      else if (names.some((x) => ['host', 'content-type', 'content-length', 'user-agent', 'cookie', 'connection'].includes(x) || x.startsWith('x-flotila-'))) e.headers = 'flotila sets this header itself.'
      else if (ed.headers.some((h) => !h.value && !(keep && h.stored))) e.headers = 'Every new header needs a value.'
      else if (keep && originOf(ed.url) !== originOf(ed.oldUrl) && ed.headers.some((h) => h.stored && !h.value)) e.headers = 'The URL’s host changed: enter the values of the stored headers again (they only go where they were set for).'
    }
    if (!ed.allTypes && !ed.types.length) e.types = 'Pick at least one type, or send every event.'
    return e
  })

  // The record without credentials (a PUT without them keeps the stored ones).
  function recordBody(k) {
    const b = { kind: k.kind, types: k.allTypes === false || (k.allTypes === undefined && k.types?.length) ? k.types : [], paused: !!k.paused }
    if (k.kind === 'syslog') Object.assign(b, { address: k.address.trim(), transport: k.transport, facility: k.facility, ...(k.transport === 'tls' ? { ca_cert: (k.ca_cert ?? '').trim(), client_cert: (k.client_cert ?? '').trim() } : {}) })
    if (k.kind === 's3') Object.assign(b, { endpoint: k.endpoint.trim(), region: (k.region ?? '').trim(), bucket: k.bucket.trim(), prefix: (k.prefix ?? '').trim(), interval_s: +k.interval_s })
    if (k.kind === 'http') Object.assign(b, { url: k.url.trim(), batch_size: +k.batch_size })
    return b
  }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true; saveError = ''
    const body = recordBody(ed)
    if (ed.kind === 'syslog') {
      if (ed.transport !== 'tls' || !ed.client_cert.trim()) body.client_key = ''
      else if (ed.client_key) body.client_key = ed.client_key
    }
    if (ed.kind === 's3') { if (ed.access_key) body.access_key = ed.access_key.trim(); if (ed.secret_key) body.secret_key = ed.secret_key.trim() }
    if (ed.kind === 'http') body.headers = Object.fromEntries(ed.headers.map((h) => [h.name.trim(), h.value]))
    if (ed.isNew) body.start = ed.start
    try {
      await api.putAuditSink(ed.name, body)
      toast(ed.isNew ? `Added ${ed.name}: events stream ${ed.start === 'oldest' ? 'from the oldest kept one' : 'from now on'}` : `Saved ${ed.name}`)
      open = false
      load()
    } catch (err) { saveError = err.message } finally { saving = false }
  }

  let busy = $state('')
  async function togglePause(k) {
    busy = k.name
    try {
      await api.putAuditSink(k.name, { ...recordBody(k), paused: !k.paused })
      toast(k.paused ? `Resumed ${k.name}: it catches up from where it stopped` : `Paused ${k.name}: events wait in the log (it keeps the newest 10,000)`)
      load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function runTest(k) {
    busy = k.name
    try {
      const r = await api.testAuditSink(k.name)
      if (r.ok) toast(`Sent a test event to ${k.name} (${r.duration_ms} ms)`); else toast(`${k.name}: ${r.error}`, 'bad')
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }

  let delOpen = $state(false)
  let del = $state(null)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try { await api.deleteAuditSink(del.name); toast(`Deleted ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
  const toggleType = (t) => { ed.types = ed.types.includes(t) ? ed.types.filter((x) => x !== t) : [...ed.types, t] }
</script>

<section class="card mt-5 overflow-hidden" aria-labelledby="h-as">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <div class="mr-auto max-w-2xl">
      <h2 id="h-as" class="text-[15px] font-semibold">Audit log streaming</h2>
      <p class="text-[12.5px] text-muted">Every event (or the types you pick) sent to a SIEM over syslog, to an S3 bucket as JSON lines per hour, or to an HTTP endpoint. Each event carries its <span class="mono">prev</span> and <span class="mono">hash</span>, so the receiver can check that nothing is missing.</p>
    </div>
    {#if admin}<button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />Add sink</button>{/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  <ul class="divide-y divide-line" aria-busy={data === null}>
    {#each data?.sinks ?? [] as k (k.name)}
      {@const st = status(k)}
      <li class="flex flex-wrap items-start gap-x-4 gap-y-2 px-5 py-3">
        <span class="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name={k.kind === 's3' ? 'box' : k.kind === 'http' ? 'globe' : 'logs'} class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-64">
          <p class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[14px] font-medium">
            <span class="mono">{k.name}</span>
            <span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{kinds[k.kind] ?? k.kind}</span>
            <span class="flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-semibold {st.tone}"><Icon name={st.icon} class="size-3" />{st.word}</span>
            {#if k.insecure}<span class="flex items-center gap-1 rounded-md bg-warn/10 px-1.5 py-0.5 text-[11px] font-semibold text-warn" title="Events cross the network unencrypted: use TLS or https where you can"><Icon name="lock" class="size-3" />Unencrypted</span>{/if}
          </p>
          <p class="mt-0.5 truncate text-[12px] text-faint" title={where(k)}><span class="mono">{where(k)}</span> · {typesText(k)}</p>
          <p class="mt-1 text-[12px] text-muted">
            {n(k.state.sent)} sent{#if k.state.last_sent}{' '}· last <time datetime={k.state.last_sent} title={fullTime(k.state.last_sent)}>{ago(k.state.last_sent)}</time>{/if}
            · {#if k.state.lag_events}<span title="Events in the log after the cursor; the oldest one waiting is {dur(k.state.lag_seconds)} old">{n(k.state.lag_events)} behind{k.state.lag_seconds ? ` (${dur(k.state.lag_seconds)})` : ''}</span>{:else}up to date{/if}
            {#if k.state.cursor}<span class="mono text-faint" title="The cursor: the last event handled"> · #{k.state.cursor}</span>{/if}
          </p>
          {#if k.state.failing}
            <p class="mt-1 text-[12px] text-bad" role="status">
              <Icon name="alert" class="mr-1 inline size-3" />Failing since <time datetime={k.state.failing_since} title={fullTime(k.state.failing_since)}>{ago(k.state.failing_since)}</time>
              · {k.state.attempts} {k.state.attempts === 1 ? 'attempt' : 'attempts'}{#if k.state.next && !k.paused}{' '}· next try in {until(k.state.next)}{/if}
              <span class="block truncate" title={k.state.last_error}>{k.state.last_error}</span>
            </p>
          {/if}
          {#if k.state.lost}
            <p class="mt-1 text-[12px] text-warn"><Icon name="alert" class="mr-1 inline size-3" />{n(k.state.lost)} events left the log before they were sent (last <time datetime={k.state.lost_at} title={fullTime(k.state.lost_at)}>{ago(k.state.lost_at)}</time>). They are gone from flotila too; the sink sees the gap in <span class="mono">seq</span> and <span class="mono">prev</span>.</p>
          {/if}
        </div>
        {#if admin}
          <div class="ml-auto flex items-center gap-1">
            <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy === k.name} onclick={() => runTest(k)} title="Send one test event now (the cursor does not move)">Send test</button>
            <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy === k.name} onclick={() => togglePause(k)}>{k.paused ? 'Resume' : 'Pause'}</button>
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(k)}>Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete {k.name}" title="Delete" onclick={() => { del = k; delOpen = true }}><Icon name="x" class="size-4" /></button>
          </div>
        {/if}
      </li>
    {:else}
      {#if data === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No sinks. The event log stays in flotila (the newest 10,000 events); add a sink to keep a copy in your SIEM or a bucket.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add audit sink' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="as-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="as-name" error={tried ? errs.name : ''}>
            <input id="as-name" class="input mono" bind:value={ed.name} placeholder="siem" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <div>
          <p class="text-[13px] font-medium">Destination</p>
          <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Destination">
            {#each Object.entries(kinds) as [kk, l] (kk)}
              <button type="button" role="radio" aria-checked={ed.kind === kk} onclick={() => (ed.kind = kk)}
                class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.kind === kk ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
            {/each}
          </div>
          {#if !ed.isNew && ed.kind !== ed.oldKind}<p class="mt-1 text-[12px] text-warn">Changing the destination drops the stored credentials.</p>{/if}
        </div>

        {#if ed.kind === 'syslog'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Address" id="as-addr" error={tried ? errs.address : ''} hint="host:port of the syslog server (RFC 5424, octet-counted frames).">
              <input id="as-addr" class="input mono" bind:value={ed.address} placeholder="siem.example.com:6514" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.address} />
            </Field>
            <Field label="Facility" id="as-fac">
              <select id="as-fac" class="input" bind:value={ed.facility}>{#each facilities as f (f)}<option value={f}>{f}</option>{/each}</select>
            </Field>
          </div>
          <div>
            <p class="text-[13px] font-medium">Transport</p>
            <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Transport">
              {#each [['tls', 'TLS (verified)'], ['tcp', 'Plain TCP']] as [t, l] (t)}
                <button type="button" role="radio" aria-checked={ed.transport === t} onclick={() => (ed.transport = t)}
                  class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.transport === t ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
              {/each}
            </div>
            {#if ed.transport === 'tcp'}
              <p role="alert" class="mt-2 flex gap-2 rounded-lg bg-warn/10 px-3 py-2 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />Plain TCP sends who changed what, from which address, unencrypted and to whoever answers at that address. Use it only inside a network you trust.</p>
            {:else}
              <p class="mt-1 text-[12px] text-faint">The server’s certificate is checked against the system’s CAs, or only against the CA below.</p>
            {/if}
          </div>
          {#if ed.transport === 'tls'}
            <Field label="CA certificate" id="as-ca" optional hint="PEM. For a server with its own CA.">
              <textarea id="as-ca" class="input mono h-20 py-2 text-[12px]" bind:value={ed.ca_cert} placeholder="-----BEGIN CERTIFICATE-----" spellcheck="false"></textarea>
            </Field>
            <div class="grid gap-4 sm:grid-cols-2">
              <Field label="Client certificate" id="as-cc" optional error={tried ? errs.client_cert : ''} hint="PEM, when the server asks for one.">
                <textarea id="as-cc" class="input mono h-20 py-2 text-[12px]" bind:value={ed.client_cert} placeholder="-----BEGIN CERTIFICATE-----" spellcheck="false"></textarea>
              </Field>
              <Field label="Client key" id="as-ck" optional error={tried ? errs.client_key : ''} hint={keep && ed.has_client_key ? 'Stored and never shown; empty keeps it.' : 'PEM private key; write-only.'}>
                <textarea id="as-ck" class="input mono h-20 py-2 text-[12px] [-webkit-text-security:disc]" bind:value={ed.client_key} placeholder={keep && ed.has_client_key ? 'Stored; empty keeps it' : '-----BEGIN PRIVATE KEY-----'} spellcheck="false" autocomplete="off"></textarea>
              </Field>
            </div>
          {/if}
        {:else if ed.kind === 's3'}
          <Field label="Endpoint" id="as-ep" error={tried ? errs.endpoint : ''} hint="The S3 API’s address, path-style requests. AWS: https://s3.<region>.amazonaws.com">
            <input id="as-ep" class="input mono" bind:value={ed.endpoint} placeholder="https://s3.eu-central-1.amazonaws.com" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.endpoint} />
          </Field>
          {#if ed.endpoint.trim().startsWith('http:')}<p role="alert" class="-mt-2 text-[12px] text-warn">Plain http: events and the request signatures cross the network unencrypted.</p>{/if}
          <div class="grid gap-4 sm:grid-cols-3">
            <Field label="Bucket" id="as-bucket" error={tried ? errs.bucket : ''}>
              <input id="as-bucket" class="input mono" bind:value={ed.bucket} placeholder="audit-logs" autocomplete="off" spellcheck="false" />
            </Field>
            <Field label="Region" id="as-region" optional hint="Empty: us-east-1.">
              <input id="as-region" class="input mono" bind:value={ed.region} placeholder="eu-central-1" autocomplete="off" spellcheck="false" />
            </Field>
            <Field label="Prefix" id="as-prefix" optional error={tried ? errs.prefix : ''}>
              <input id="as-prefix" class="input mono" bind:value={ed.prefix} placeholder="flotila/" autocomplete="off" spellcheck="false" />
            </Field>
          </div>
          <div>
            <p class="text-[13px] font-medium">Credentials</p>
            <div class="mt-2 grid gap-2 sm:grid-cols-2">
              <input class="input mono" type="password" bind:value={ed.access_key} aria-label="Access key ID" placeholder={keep && ed.has_access_key ? 'Access key: stored; empty keeps it' : 'Access key ID'} autocomplete="new-password" />
              <input class="input mono" type="password" bind:value={ed.secret_key} aria-label="Secret access key" placeholder={keep && ed.has_secret_key ? 'Secret key: stored; empty keeps it' : 'Secret access key'} autocomplete="new-password" />
            </div>
            <p class="mt-1 text-[12px] {tried && errs.keys ? 'text-bad' : 'text-faint'}">{tried && errs.keys ? errs.keys : 'Write-only. The key needs s3:PutObject on the prefix; a bucket with object lock keeps the copy tamper-proof.'}</p>
          </div>
          <Field label="Write at least every" id="as-int" error={tried ? errs.interval_s : ''} hint="Seconds (60-3600). Events collect into one object per batch, named <prefix>YYYY/MM/DD/HH/<first event>.jsonl; a full batch (1,000) goes at once.">
            <input id="as-int" type="number" min="60" max="3600" class="input w-32" bind:value={ed.interval_s} />
          </Field>
        {:else}
          <Field label="URL" id="as-url" error={tried ? errs.url : ''} hint="Receives POSTs of NDJSON batches (one event a line) with X-Flotila-First-Seq/Last-Seq; any 2xx answer is success, redirects are not followed.">
            <input id="as-url" class="input mono" bind:value={ed.url} placeholder="https://siem.example.com/ingest" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.url} />
          </Field>
          {#if ed.url.trim().startsWith('http:')}<p role="alert" class="-mt-2 text-[12px] text-warn">Plain http: events and the headers below cross the network unencrypted.</p>{/if}
          <Field label="Batch size" id="as-batch" error={tried ? errs.batch_size : ''} hint="Events per request, 1-500.">
            <input id="as-batch" type="number" min="1" max="500" class="input w-32" bind:value={ed.batch_size} />
          </Field>
          <div>
            <p class="text-[13px] font-medium">Headers <span class="text-[11.5px] font-normal text-faint">optional, write-only (e.g. Authorization)</span></p>
            <div class="mt-2 grid gap-2">
              {#each ed.headers as h, i (i)}
                <div class="flex gap-2">
                  <input class="input mono w-44" bind:value={h.name} aria-label="Header name" placeholder="Authorization" disabled={h.stored && keep} autocomplete="off" spellcheck="false" />
                  <input class="input mono min-w-0 flex-1" type="password" bind:value={h.value} aria-label="Value of {h.name || 'the header'}" placeholder={h.stored && keep ? 'Stored; empty keeps it' : 'Value'} autocomplete="new-password" />
                  <button type="button" class="btn-ghost size-9 shrink-0 px-0 text-faint hover:text-bad" aria-label="Remove {h.name || 'header'}" onclick={() => (ed.headers = ed.headers.filter((_, j) => j !== i))}><Icon name="x" class="size-4" /></button>
                </div>
              {/each}
              {#if ed.headers.length < 10}<button type="button" class="btn-ghost h-8 w-fit text-[12.5px]" onclick={() => (ed.headers = [...ed.headers, { name: '', value: '', stored: false }])}><Icon name="plus" class="size-3.5" />Add header</button>{/if}
            </div>
            {#if tried && errs.headers}<p class="mt-1 text-[12px] text-bad">{errs.headers}</p>{/if}
          </div>
        {/if}

        <fieldset>
          <legend class="text-[13px] font-medium">Events</legend>
          <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Events">
            {#each [[true, 'Every event'], [false, 'Only these types']] as [v, l] (l)}
              <button type="button" role="radio" aria-checked={ed.allTypes === v} onclick={() => (ed.allTypes = v)}
                class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.allTypes === v ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
            {/each}
          </div>
          {#if !ed.allTypes}
            <div class="mt-2 max-h-52 overflow-y-auto rounded-lg border border-line px-3 py-2">
              {#each eventGroups as g (g.label)}
                <p class="mt-1.5 text-[11.5px] font-semibold uppercase tracking-wide text-faint first:mt-0">{g.label}</p>
                <div class="flex flex-wrap gap-x-4 gap-y-1 py-1">
                  {#each g.types as t (t)}
                    <label class="flex items-center gap-1.5 text-[12.5px]"><input type="checkbox" checked={ed.types.includes(t)} onchange={() => toggleType(t)} />{eventLabel(t)}</label>
                  {/each}
                </div>
              {/each}
            </div>
            <p class="mt-1 text-[12px] {tried && errs.types ? 'text-bad' : 'text-faint'}">{tried && errs.types ? errs.types : `${ed.types.length} selected. “Change” is the audit trail of API writes and sign-ins.`}</p>
          {/if}
        </fieldset>

        {#if ed.isNew}
          <Field label="Start with" id="as-start">
            <select id="as-start" class="input" bind:value={ed.start}>
              <option value="now">Events from now on</option>
              <option value="oldest">Every event the log still keeps (up to 10,000)</option>
            </select>
          </Field>
        {/if}
        <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={ed.paused} /> Paused (events wait in the log; a sink paused too long loses the oldest)</label>
        <p class="text-[12px] text-faint">Delivery is at least once: after a failure or a restart a batch may arrive twice. Deduplicate by <span class="mono">seq</span>; S3 objects are overwritten instead.</p>
        {#if saveError}<p role="alert" class="text-[13px] text-bad">{saveError}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="as-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  <p>Streaming to <span class="mono text-ink">{del ? where(del) : ''}</span> stops and its cursor is removed. Events already sent stay there.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
