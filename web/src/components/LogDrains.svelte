<script>
  // Log drains of a project: the log collector ships the project's app
  // logs (optionally only some environments, apps or levels) to Loki,
  // Datadog, Better Stack, a syslog server or an HTTP endpoint. Tokens
  // and passwords are write-only. Status: what the collectors reported
  // in the last 15 minutes.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project, environments = [] } = $props()

  let data = $state(null)
  let loadError = $state('')
  async function load() {
    try { data = await api.logDrains(project); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { project; load() })

  const admin = $derived(can.admin(project))
  const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  const kinds = { loki: 'Grafana Loki', datadog: 'Datadog', betterstack: 'Better Stack', syslog: 'Syslog', http: 'HTTP endpoint' }
  const urlHint = {
    http: 'Receives NDJSON: one JSON object a line, POSTed in batches.',
    loki: 'The base URL; /loki/api/v1/push is added. Grafana Cloud: https://logs-prod-….grafana.net',
    datadog: 'Optional: an intake URL instead of the site’s.',
    betterstack: 'The source’s ingesting host; empty: https://in.logs.betterstack.com',
    syslog: 'tcp://host:port, udp://host:port or tls://host:port (RFC 5424).',
  }
  const levels = { '': 'All lines', info: 'Info and above', warn: 'Warnings and errors', error: 'Errors only' }
  const n = (x) => Intl.NumberFormat().format(x ?? 0)
  const since = (t) => { const s = Math.max(0, (Date.now() - new Date(t)) / 1000); return s < 90 ? `${Math.round(s)} s ago` : s < 5400 ? `${Math.round(s / 60)} min ago` : `${Math.round(s / 3600)} h ago` }
  const scope = (d) => [d.environments?.length ? d.environments.join(', ') : 'all environments', d.apps?.length ? d.apps.join(', ') : 'all apps', d.min_level ? levels[d.min_level].toLowerCase() : ''].filter(Boolean).join(' · ')
  const where = (d) => d.kind === 'datadog' ? (d.url || d.site || 'datadoghq.com') : d.kind === 'betterstack' ? (d.url || 'in.logs.betterstack.com') : d.url

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const needsToken = (k) => k === 'datadog' || k === 'betterstack'
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.isNew && (!segRe.test(ed.name) || ed.name.length > 30)) e.name = 'Lowercase letters, digits and single dashes, at most 30 characters.'
    if (ed.isNew && data?.drains?.some((d) => d.name === ed.name)) e.name = 'A drain with this name exists.'
    const u = ed.url.trim()
    if (ed.kind === 'syslog' && !/^(tcp|udp|tls):\/\/[^\s/?#]+:\d+$/.test(u)) e.url = 'tcp://, udp:// or tls:// with a host and a port.'
    if (ed.kind !== 'syslog' && (u || ed.kind === 'http' || ed.kind === 'loki') && !/^https?:\/\/[^\s#]+$/.test(u)) e.url = 'An http(s) URL.'
    const keep = !ed.isNew && ed.kind === ed.oldKind
    if (needsToken(ed.kind) && !ed.token && !(keep && ed.has_token)) e.token = ed.kind === 'datadog' ? 'The Datadog API key.' : 'The source’s token.'
    if ((ed.kind === 'http' || ed.kind === 'loki') && ed.auth === 'basic' && (!ed.user.trim() || (!ed.password && !(keep && ed.has_password)))) e.auth = 'User and password.'
    if (ed.apps.trim() && !ed.apps.split(/[\s,]+/).filter(Boolean).every((a) => segRe.test(a))) e.apps = 'App names, separated by commas.'
    return e
  })

  function openNew() {
    ed = { isNew: true, name: '', kind: 'loki', url: '', site: '', tenant: '', auth: 'basic', user: '', password: '', token: '', environments: [], apps: '', min_level: '', disabled: false }
    tried = false; open = true
  }
  function openEdit(d) {
    ed = { isNew: false, name: d.name, kind: d.kind, oldKind: d.kind, url: d.url ?? '', site: d.site ?? '', tenant: d.tenant ?? '', auth: d.user ? 'basic' : d.has_token ? 'token' : 'none',
      user: d.user ?? '', password: '', token: '', has_token: d.has_token, has_password: d.has_password, environments: [...(d.environments ?? [])], apps: (d.apps ?? []).join(', '),
      min_level: d.min_level ?? '', disabled: !!d.disabled }
    tried = false; open = true
  }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, url: ed.url.trim(), environments: ed.environments, apps: ed.apps.split(/[\s,]+/).filter(Boolean), min_level: ed.min_level, disabled: ed.disabled }
    if (ed.kind === 'datadog') body.site = ed.site.trim()
    if (ed.kind === 'loki') body.tenant = ed.tenant.trim()
    if (ed.kind === 'http' || ed.kind === 'loki') {
      if (ed.auth === 'basic') { body.user = ed.user.trim(); body.token = ''; if (ed.password) body.password = ed.password }
      else { body.password = ''; if (ed.auth === 'none') body.token = ''; else if (ed.token) body.token = ed.token }
    } else if (ed.token) body.token = ed.token
    try {
      const r = await api.putLogDrain(project, ed.name, body)
      toast(`${ed.isNew ? 'Added' : 'Saved'} ${ed.name} · the collectors restart with it`)
      if (r.collector !== 'ok') toast(r.collector === 'missing' ? 'The log collector is not installed: drains need it.' : 'The log collector runs an older job file: reinstall it on the Components page.', 'bad')
      open = false
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let testing = $state('')
  async function runTest(d) {
    testing = d.name
    try {
      const r = await api.testLogDrain(project, d.name)
      if (r.ok) toast(`Sent a test line to ${d.name}`); else toast(`${d.name}: ${r.error}`, 'bad')
    } catch (e) { toast(e.message, 'bad') } finally { testing = '' }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteLogDrain(project, del.name); toast(`Deleted ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
  const toggleEnv = (e) => { ed.environments = ed.environments.includes(e) ? ed.environments.filter((x) => x !== e) : [...ed.environments, e] }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-ld">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <div class="mr-auto max-w-2xl">
      <h2 id="h-ld" class="text-[15px] font-semibold">Log drains</h2>
      <p class="text-[12.5px] text-muted">Ship this project’s app logs to Loki, Datadog, Better Stack, syslog or any HTTP endpoint, straight from the log collector on every node.</p>
    </div>
    {#if admin}<button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />Add drain</button>{/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  {#if data && data.collector !== 'ok' && data.drains.length}
    <p role="alert" class="border-b border-line bg-warn/10 px-5 py-2.5 text-[12.5px] text-warn">
      {data.collector === 'missing' ? 'The log collector is not installed, so nothing is sent.' : 'The log collector runs an older job file that does not read drains: reinstall it.'}
      <a class="font-medium underline" href={href.components()}>Components</a>
    </p>
  {/if}
  <ul class="divide-y divide-line" aria-busy={data === null}>
    {#each data?.drains ?? [] as d (d.name)}
      {@const st = d.status}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="logs" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-60">
          <p class="text-[14px] font-medium"><span class="mono">{d.name}</span>
            <span class="ml-2 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{kinds[d.kind] ?? d.kind}</span>
            {#if d.disabled}<span class="ml-1 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-faint">paused</span>{/if}</p>
          <p class="mt-0.5 truncate text-[12px] text-faint"><span class="mono">{where(d)}</span> · {scope(d)}</p>
          {#if !d.disabled}
            <p class="mt-1 text-[12px] {st?.last_error && st.errors ? 'text-bad' : 'text-muted'}">
              {#if !st}No reports from the collectors in the last 15 minutes{data.status_error ? ` (${data.status_error})` : ''}.
              {:else}{n(st.sent)} sent · {n(st.errors)} errors{st.dropped ? ` · ${n(st.dropped)} dropped` : ''} in 15 min · {st.nodes} {st.nodes === 1 ? 'node' : 'nodes'}{#if st.last_error}<span class="block truncate" title={st.last_error}>Last error {since(st.last_error_at)}: {st.last_error}</span>{/if}{/if}
            </p>
          {/if}
        </div>
        <div class="ml-auto flex items-center gap-1">
          {#if can.deploy(project)}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={testing === d.name} onclick={() => runTest(d)}>{testing === d.name ? 'Sending…' : 'Send test'}</button>{/if}
          {#if admin}
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(d)}>Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete {d.name}" title="Delete" onclick={() => { del = d; delOpen = true }}><Icon name="x" class="size-4" /></button>
          {/if}
        </div>
      </li>
    {:else}
      {#if data === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No log drains. Logs stay in central logs.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open title={ed?.isNew ? 'Add log drain' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="ld-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        <div class="grid gap-4 sm:grid-cols-2">
          {#if ed.isNew}
            <Field label="Name" id="ld-name" error={tried ? errs.name : ''}>
              <input id="ld-name" class="input mono" bind:value={ed.name} placeholder="grafana" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
            </Field>
          {/if}
          <Field label="Destination" id="ld-kind">
            <select id="ld-kind" class="input" bind:value={ed.kind}>
              {#each Object.entries(kinds) as [k, l] (k)}<option value={k}>{l}</option>{/each}
            </select>
          </Field>
        </div>
        <Field label="URL" id="ld-url" optional={ed.kind === 'datadog' || ed.kind === 'betterstack'} error={tried ? errs.url : ''} hint={urlHint[ed.kind]}>
          <input id="ld-url" class="input mono" bind:value={ed.url} placeholder={ed.kind === 'syslog' ? 'tls://logs.example.com:6514' : 'https://'} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.url} />
        </Field>
        {#if ed.kind === 'datadog'}
          <Field label="Site" id="ld-site" optional hint="datadoghq.com (default), datadoghq.eu, us3.datadoghq.com, …"><input id="ld-site" class="input mono" bind:value={ed.site} placeholder="datadoghq.com" /></Field>
        {:else if ed.kind === 'loki'}
          <Field label="Tenant" id="ld-tenant" optional hint="X-Scope-OrgID of a multi-tenant Loki."><input id="ld-tenant" class="input mono" bind:value={ed.tenant} /></Field>
        {/if}
        {#if ed.kind !== 'syslog'}
          <div>
            <p class="text-[13px] font-medium">Credentials</p>
            {#if ed.kind === 'http' || ed.kind === 'loki'}
              <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Authentication">
                {#each [['basic', 'User and password'], ['token', 'Bearer token'], ['none', 'None']] as [m, l] (m)}
                  <button type="button" role="radio" aria-checked={ed.auth === m} onclick={() => (ed.auth = m)}
                    class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.auth === m ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
                {/each}
              </div>
            {/if}
            <div class="mt-2 grid gap-2 sm:grid-cols-2">
              {#if (ed.kind === 'http' || ed.kind === 'loki') && ed.auth === 'basic'}
                <input class="input mono" bind:value={ed.user} placeholder="User" aria-label="User" autocomplete="off" />
                <input class="input mono" type="password" bind:value={ed.password} placeholder={ed.has_password && ed.kind === ed.oldKind ? 'Stored; empty keeps it' : 'Password or token'} aria-label="Password" autocomplete="new-password" />
              {:else if ed.auth !== 'none' || needsToken(ed.kind)}
                <input class="input mono sm:col-span-2" type="password" bind:value={ed.token} placeholder={ed.has_token && ed.kind === ed.oldKind ? 'Stored; empty keeps it' : ed.kind === 'datadog' ? 'API key' : 'Token'} aria-label="Token" autocomplete="new-password" />
              {/if}
            </div>
            {#if tried && (errs.token || errs.auth)}<p class="mt-1 text-[12px] text-bad">{errs.token || errs.auth}</p>{/if}
          </div>
        {/if}
        <fieldset>
          <legend class="text-[13px] font-medium">Environments</legend>
          <div class="mt-2 flex flex-wrap gap-1.5">
            {#each environments as e (e)}
              <button type="button" aria-pressed={ed.environments.includes(e)} onclick={() => toggleEnv(e)}
                class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.environments.includes(e) ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{e}</button>
            {/each}
          </div>
          <p class="mt-1 text-[12px] text-faint">{ed.environments.length ? '' : 'None selected: every environment, previews included.'}</p>
        </fieldset>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Apps" id="ld-apps" optional error={tried ? errs.apps : ''} hint="App names, comma-separated; empty: all.">
            <input id="ld-apps" class="input mono" bind:value={ed.apps} placeholder="web, worker" autocomplete="off" spellcheck="false" />
          </Field>
          <Field label="Lines" id="ld-level">
            <select id="ld-level" class="input" bind:value={ed.min_level}>
              {#each Object.entries(levels) as [k, l] (k)}<option value={k}>{l}</option>{/each}
            </select>
          </Field>
        </div>
        <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={ed.disabled} /> Paused (keep the drain, send nothing)</label>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="ld-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  <p>The collectors stop sending to it. Logs already sent stay there.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Delete</button>
  {/snippet}
</Modal>
