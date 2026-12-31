<script>
  import { plural } from '../lib/plural.js'
  // Notification channels (admin): where failures, alerts (and optionally successes) go.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Choice from '../components/form/Choice.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Alerts from '../components/Alerts.svelte'
  import Copy from '../components/Copy.svelte'
  import NotifyTemplates from '../components/NotifyTemplates.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { segRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let data = $state(null)
  let error = $state(null)
  async function load() {
    try { data = await api.notifications(); error = null } catch (e) { error = e }
  }
  load()

  const kinds = [
    { value: 'slack', title: 'Slack', sub: 'Incoming webhook', swatch: '#4a154b', short: 'S' },
    { value: 'discord', title: 'Discord', sub: 'Channel webhook', swatch: '#5865f2', short: 'D' },
    { value: 'telegram', title: 'Telegram', sub: 'Bot token and chat', swatch: '#229ed9', short: 'T' },
    { value: 'teams', title: 'Microsoft Teams', sub: 'Workflow webhook', swatch: '#4b53bc', short: 'MT' },
    { value: 'email', title: 'Email', sub: 'Over your SMTP server', swatch: '#0f766e', short: '@' },
    { value: 'ntfy', title: 'ntfy', sub: 'Push to a topic', swatch: '#338574', short: 'n' },
    { value: 'pagerduty', title: 'PagerDuty', sub: 'Incidents from alerts', swatch: '#06ac38', short: 'PD' },
    { value: 'mattermost', title: 'Mattermost', sub: 'Incoming webhook', swatch: '#1e325c', short: 'M' },
    { value: 'googlechat', title: 'Google Chat', sub: 'Space webhook', swatch: '#00832d', short: 'G' },
    { value: 'gotify', title: 'Gotify', sub: 'Your push server', swatch: '#3b82c4', short: 'Go' },
    { value: 'pushover', title: 'Pushover', sub: 'Push to phones', swatch: '#249df1', short: 'P' },
    { value: 'matrix', title: 'Matrix', sub: 'A room via a bot account', swatch: '#0dbd8b', short: '[m]' },
    { value: 'opsgenie', title: 'Opsgenie', sub: 'Alerts that close themselves', swatch: '#2684ff', short: 'OG' },
    { value: 'webhook', title: 'Webhook', sub: 'JSON POST to any URL', swatch: '#475569', short: '{}' },
  ]
  const urlKinds = ['slack', 'discord', 'teams', 'mattermost', 'googlechat', 'webhook']
  // Gotify and Matrix may be plain http on a private address (as the server checks).
  const privateHost = (h) => /^(10\.|127\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.|169\.254\.|\[f[cd]|\[::1\])/i.test(h) || !h.includes('.') || /\.(localhost|local|lan|internal|home\.arpa|consul)(:\d+)?$/i.test(h)
  const gotifyURLok = (u) => { const m = /^(https?):\/\/([^\s/?#@]+)(\/[^\s?#]*)?$/.exec(u); return !!m && (m[1] === 'https' || privateHost(m[2])) }
  const poKeyRe = /^[A-Za-z0-9]{30}$/
  const roomRe = /^![A-Za-z0-9._=~+/-]{1,200}(:[A-Za-z0-9.:[\]-]{1,200})?$/
  const uuidRe = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
  const emailRe = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/
  const kindOf = (k) => kinds.find((x) => x.value === k) ?? { title: k, swatch: '#64748b', short: '?' }
  const evLabel = (e) => e.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase())
  // Alerts: conditions sent when they last (and again when they clear).
  const alerts = ['node_down', 'service_down', 'crash_loop', 'memory_high', 'disk_high', 'error_rate', 'latency_high', 'check_down', 'cert_expiring']
  const alertHint = {
    node_down: 'a node stops responding', service_down: 'fewer instances running than set',
    crash_loop: 'a service keeps crashing', memory_high: 'a service near its memory limit',
    disk_high: 'a node disk filling up', error_rate: 'many 5xx answers at the edge', latency_high: 'slow responses at the edge', check_down: 'an uptime check keeps failing', cert_expiring: 'a TLS certificate (uptime check or uploaded) expires soon',
  }
  const isBad = (e) => e.endsWith('failed') || alerts.includes(e)
  const evTone = (e) => (e.endsWith('failed') || e === 'vulnerabilities_found' ? 'text-bad bg-bad/10' : alerts.includes(e) ? 'text-warn bg-warn/10' : e === 'update_available' ? 'text-info bg-info/10' : 'text-ok bg-ok/10')

  // ---- add / edit ----
  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const nameRe = /^[a-z][a-z0-9-]{0,30}$/
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && !nameRe.test(ed.name) ? { name: 'Lowercase letters, digits and dashes; starts with a letter.' } : {}),
    ...(ed.isNew && data?.channels.some((c) => c.name === ed.name) ? { name: 'A channel with this name exists.' } : {}),
    ...(urlKinds.includes(ed.kind) && (ed.isNew || ed.url) && !/^https:\/\/\S+$/.test(ed.url) ? { url: 'An https:// URL.' } : {}),
    ...(ed.kind === 'ntfy' && ed.url && !/^https?:\/\/[^\s/?]+\/?$/.test(ed.url) ? { url: 'The server, e.g. https://ntfy.sh.' } : {}),
    ...(ed.kind === 'ntfy' && !/^[A-Za-z0-9_-]{1,64}$/.test(ed.topic) ? { topic: 'Letters, digits, _ and -.' } : {}),
    ...(ed.kind === 'gotify' && !gotifyURLok(ed.url.trim()) ? { url: 'The server: https, or http on a private address.' } : {}),
    ...(ed.kind === 'gotify' && (ed.isNew || ed.token) && !/^[A-Za-z0-9._-]{8,128}$/.test(ed.token.trim()) ? { token: 'The token of a Gotify application.' } : {}),
    ...(ed.kind === 'matrix' && !gotifyURLok(ed.url.trim()) ? { url: 'The homeserver: https, or http on a private address.' } : {}),
    ...(ed.kind === 'matrix' && !roomRe.test(ed.chat.trim()) ? { chat: ed.chat.trim().startsWith('#') ? 'The room ID (starts with !), not its #alias.' : 'The room ID, e.g. !AbCdEf:example.org.' } : {}),
    ...(ed.kind === 'matrix' && (ed.isNew || ed.token) && !/^[\x21-\x7e]{8,1000}$/.test(ed.token.trim()) ? { token: 'The access token of the bot account.' } : {}),
    ...(ed.kind === 'opsgenie' && (ed.isNew || ed.token) && !uuidRe.test(ed.token.trim()) ? { token: 'The API key of an API integration (a UUID).' } : {}),
    ...(ed.kind === 'pushover' && (ed.isNew || ed.token) && !poKeyRe.test(ed.token.trim()) ? { token: 'The 30-character API token of an application.' } : {}),
    ...(ed.kind === 'pushover' && !poKeyRe.test(ed.user.trim()) ? { user: 'The 30-character user or group key.' } : {}),
    ...(ed.kind === 'pushover' && ed.retry && !(ed.retry >= 30 && ed.retry <= 10800) ? { retry: '30-10800 seconds.' } : {}),
    ...(ed.kind === 'pushover' && ed.expire && !(ed.expire >= (Number(ed.retry) || 60) && ed.expire <= 10800) ? { expire: 'Retry-10800 seconds.' } : {}),
    ...(ed.kind === 'pagerduty' && (ed.isNew || ed.token) && !/^[A-Za-z0-9]{32}$/.test(ed.token.trim()) ? { token: 'The 32-character integration key.' } : {}),
    ...(ed.kind === 'email' && !/^[A-Za-z0-9.-]+$/.test(ed.host) ? { host: 'The SMTP server, e.g. smtp.example.com.' } : {}),
    ...(ed.kind === 'email' && ed.port && !(ed.port >= 1 && ed.port <= 65535) ? { port: '1-65535.' } : {}),
    ...(ed.kind === 'email' && ed.user && (ed.isNew || ed.user !== ed.oldUser) && !ed.password ? { password: 'The password for this user.' } : {}),
    ...(ed.kind === 'email' && !emailRe.test(ed.from) ? { from: 'An email address.' } : {}),
    ...(ed.kind === 'email' && !ed.to.length ? { to: 'At least one address.' } : {}),
    ...(ed.kind === 'telegram' && (ed.isNew || ed.token) && !ed.token.trim() ? { token: 'The bot token from @BotFather.' } : {}),
    ...(ed.kind === 'telegram' && !ed.chat.trim() ? { chat: 'The chat ID, e.g. -1001234567890.' } : {}),
    ...(ed.kind === 'slack' && ed.secret && !/^[A-Za-z0-9]{16,128}$/.test(ed.secret.trim()) ? { secret: 'The app\'s signing secret: letters and digits.' } : {}),
    ...(ed.kind === 'slack' && ed.botToken && !/^xoxb-[A-Za-z0-9-]{10,250}$/.test(ed.botToken.trim()) ? { botToken: 'A bot token: xoxb-…' } : {}),
    ...(ed.kind === 'slack' && ed.emailMatch && !(ed.botToken || ed.hasBotToken) ? { botToken: 'Matching SSO emails needs the bot token.' } : {}),
    ...(ed.kind === 'slack' && ed.emailMatch && !(ed.secret || (ed.interactive && !ed.removeInteractive)) ? { secret: 'Buttons need the signing secret.' } : {}),
    ...(!ed.events.length ? { events: 'Pick at least one event.' } : {}),
    ...(Object.values(ed.templates).some((t) => new TextEncoder().encode(t).length > 4096) ? { templates: 'A template is longer than 4096 bytes.' } : {}),
  })
  function openNew() {
    ed = { isNew: true, name: '', kind: 'slack', url: '', token: '', chat: '', topic: '', host: '', port: '', tls: 'starttls', user: '', oldUser: '', password: '', from: '', to: [], retry: '', expire: '', region: 'us', secret: '', botToken: '', emailMatch: false, projects: [], templates: {}, events: (data?.events ?? []).filter(isBad) }
    tried = false; open = true
  }
  function openEdit(c) {
    ed = { isNew: false, name: c.name, kind: c.kind, url: ['ntfy', 'gotify', 'matrix'].includes(c.kind) ? c.url : '', token: '', chat: c.chat ?? (c.kind === 'telegram' ? c.target.replace(/^chat /, '') : ''),
      topic: c.topic ?? '', host: c.host ?? '', port: c.port ?? '', tls: c.tls ?? 'starttls', user: c.user ?? '', oldUser: c.user ?? '', password: '', from: c.from ?? '', to: [...(c.to ?? [])],
      retry: c.retry ?? '', expire: c.expire ?? '', region: c.region ?? 'us', hasToken: !!c.has_token, secret: '', botToken: '', interactive: !!c.interactive, interactionPath: c.interaction_path ?? '', hasBotToken: !!c.has_bot_token, emailMatch: !!c.email_match, removeInteractive: false, projects: [...(c.projects ?? [])], events: [...c.events], target: c.target, templates: { ...(c.templates ?? {}) } }
    tried = false; open = true
  }
  const toggle = (e) => (ed.events = ed.events.includes(e) ? ed.events.filter((x) => x !== e) : [...ed.events, e])
  async function save(ev) {
    ev?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, events: ed.events, projects: ed.projects, templates: Object.fromEntries(Object.entries(ed.templates).filter(([, t]) => t.trim())) }
    if (ed.kind === 'telegram') { body.chat = ed.chat.trim(); if (ed.token) body.token = ed.token.trim() }
    else if (ed.kind === 'email') {
      Object.assign(body, { host: ed.host.trim(), tls: ed.tls, user: ed.user.trim(), from: ed.from.trim(), to: ed.to })
      if (ed.port) body.port = Number(ed.port)
      if (ed.password) body.password = ed.password
    } else if (ed.kind === 'ntfy') {
      body.topic = ed.topic.trim(); if (ed.url) body.url = ed.url.trim(); if (ed.token) body.token = ed.token.trim()
    } else if (ed.kind === 'gotify') {
      body.url = ed.url.trim(); if (ed.token) body.token = ed.token.trim()
    } else if (ed.kind === 'pushover') {
      body.user = ed.user.trim(); if (ed.token) body.token = ed.token.trim()
      if (ed.retry) body.retry = Number(ed.retry)
      if (ed.expire) body.expire = Number(ed.expire)
    } else if (ed.kind === 'matrix') {
      body.url = ed.url.trim(); body.chat = ed.chat.trim(); if (ed.token) body.token = ed.token.trim()
    } else if (ed.kind === 'opsgenie') {
      body.region = ed.region; if (ed.token) body.token = ed.token.trim()
    } else if (ed.kind === 'pagerduty') { if (ed.token) body.token = ed.token.trim() }
    else if (ed.url) body.url = ed.url.trim()
    if (ed.kind === 'slack') {
      if (ed.removeInteractive) body.remove_interactivity = true
      else {
        if (ed.secret) body.signing_secret = ed.secret.trim()
        if (ed.botToken) body.bot_token = ed.botToken.trim()
        body.email_match = ed.emailMatch
      }
    }
    try {
      await api.putChannel(ed.name, body)
      toast(ed.isNew ? `Channel ${ed.name} added` : `Saved ${ed.name}`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  let testing = $state('')
  let allEvents = $state({}) // channels whose whole event list shows
  async function test(c) {
    testing = c.name
    try { await api.testChannel(c.name); toast(`Test message sent to ${c.name}`) } catch (e) { toast(e.message, 'bad', 8000) } finally { testing = '' }
  }
  let delOpen = $state(false)
  let del = $state(null)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try { await api.deleteChannel(del.name); toast(`Deleted ${del.name}`); delOpen = false; await load() }
    catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
  const projectNames = $derived(fleet.projects.map((p) => p.name))
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Notifications</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">Notifications</h1>
        <HelpLink class="ml-1" key="page.notifications" />
      </div>
      <p class="mt-1 text-[13.5px] text-muted">Tell a chat, an inbox, a pager or a webhook when a deploy, build or backup fails. Checked about every 20 seconds.</p>
    </div>
    <button type="button" class="btn-primary" onclick={openNew} disabled={!data}><Icon name="plus" class="size-3.5" />Add channel</button>
  </div>

  {#if error && data}<ErrorState {error} retry={load} what="the channels" compact class="mt-4" />{/if}

  <ul class="mt-6 grid gap-3" aria-busy={data === null}>
    {#if data === null}
      {#if error}<li><ErrorState {error} retry={load} what="the channels" /></li>{:else}<li><Skeleton kind="cards" rows={2} h="h-20" cols="" /></li>{/if}
    {:else}
      {#each data.channels as c (c.name)}
        {@const k = kindOf(c.kind)}
        <li class="card flex flex-wrap items-center gap-x-4 gap-y-3 p-4">
          <span aria-hidden="true" class="flex size-10 shrink-0 items-center justify-center rounded-xl text-[13px] font-bold text-white" style="background:{k.swatch}">{k.short}</span>
          <div class="min-w-0 flex-1 basis-56">
            <p class="text-[14px] font-medium">{c.name} <span class="ml-1 text-[12px] font-normal text-faint">{k.title}</span>
              {#if c.interactive}<span class="chip ml-1 !text-[11px]" title="Approve, Reject and Acknowledge buttons in its messages"><Icon name="check" class="size-3" />buttons</span>{/if}
              {#if c.templates && Object.keys(c.templates).length}{@const n = Object.keys(c.templates).length}<span class="chip ml-1 !text-[11px]" title="Message templates: {Object.keys(c.templates).join(', ')}"><Icon name="code" class="size-3" />{plural(n, 'template')}</span>{/if}</p>
            <p class="mono mt-0.5 truncate text-[12px] text-faint" title={c.target}>{c.target}</p>
          </div>
          <div class="flex min-w-0 basis-64 flex-wrap gap-1">
            {#each c.events.length > 8 && !allEvents[c.name] ? c.events.slice(0, 5) : c.events as e (e)}<span class="rounded-md px-1.5 py-0.5 text-[11.5px] font-medium {evTone(e)}">{evLabel(e)}</span>{/each}
            {#if c.events.length > 8}<button type="button" class="px-1 text-[11.5px] text-accent hover:underline" aria-expanded={!!allEvents[c.name]} onclick={() => (allEvents[c.name] = !allEvents[c.name])}>{allEvents[c.name] ? 'fewer' : `+${c.events.length - 5} more`}</button>{/if}
            <span class="px-1 text-[11.5px] text-faint">· {c.projects?.length ? c.projects.join(', ') : 'all projects'}</span>
          </div>
          <div class="ml-auto flex items-center gap-1">
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => test(c)} disabled={testing === c.name}><Icon name="play" class="size-3.5" />{testing === c.name ? 'Sending…' : 'Send test'}</button>
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(c)}><Icon name="settings" class="size-3.5" />Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete {c.name}" title="Delete" onclick={() => { del = c; delOpen = true }}><Icon name="x" class="size-4" /></button>
          </div>
        </li>
      {:else}
        <li class="card flex flex-col items-center gap-2 px-6 py-12 text-center">
          <span class="flex size-11 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="bell" class="size-5" /></span>
          <p class="text-[15px] font-medium">Nobody hears about failures yet</p>
          <p class="max-w-sm text-[13px] text-muted">Add a Slack, Discord, Teams, Mattermost, Google Chat or Telegram channel, Matrix room, email, ntfy, Gotify, Pushover, PagerDuty, Opsgenie or a webhook, and failed deploys, builds and backups show up there.</p>
          <button type="button" class="btn-primary mt-2" onclick={openNew}><Icon name="plus" class="size-3.5" />Add channel</button>
        </li>
      {/each}
    {/if}
  </ul>

  <Alerts channels={data?.channels.map((c) => c.name) ?? []} />
</div>

<Modal bind:open wide title={ed?.isNew ? 'Add channel' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="ch-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="ch-name" error={tried ? errs.name : ''} hint="For you, e.g. ops-slack.">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="ch-name" class="input mono" bind:value={ed.name} placeholder="ops-slack" autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Send to</p>
          <Choice bind:value={ed.kind} label="Kind" options={kinds} disabled={!ed.isNew} />
        </div>
        {#if ed.kind === 'telegram'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Bot token" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'Write-only: never shown again.' : 'Empty = keep the current one.'}>
              <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? '123456:ABC…' : 'unchanged'} aria-invalid={tried && !!errs.token} />
            </Field>
            <Field label="Chat ID" id="ch-chat" error={tried ? errs.chat : ''}>
              <input id="ch-chat" class="input mono" bind:value={ed.chat} placeholder="-1001234567890" aria-invalid={tried && !!errs.chat} />
            </Field>
          </div>
        {:else if ed.kind === 'email'}
          <div class="grid gap-4 sm:grid-cols-[1fr_7rem_9rem]">
            <Field label="SMTP server" id="ch-host" error={tried ? errs.host : ''}>
              <input id="ch-host" class="input mono" bind:value={ed.host} placeholder="smtp.example.com" autocomplete="off" aria-invalid={tried && !!errs.host} />
            </Field>
            <Field label="Port" id="ch-port" optional error={tried ? errs.port : ''}>
              <input id="ch-port" class="input mono" inputmode="numeric" bind:value={ed.port} placeholder={{ starttls: '587', tls: '465', none: '25' }[ed.tls]} aria-invalid={tried && !!errs.port} />
            </Field>
            <Field label="Encryption" id="ch-tls">
              <select id="ch-tls" class="input" bind:value={ed.tls}>
                <option value="starttls">STARTTLS</option><option value="tls">TLS</option><option value="none">None</option>
              </select>
            </Field>
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="User" id="ch-user" optional hint="Empty = no login.">
              <input id="ch-user" class="input mono" bind:value={ed.user} autocomplete="off" />
            </Field>
            <Field label="Password" id="ch-pass" error={tried ? errs.password : ''} hint={ed.isNew || ed.user !== ed.oldUser ? 'Write-only: never shown again.' : 'Empty = keep the current one.'}>
              <input id="ch-pass" class="input mono" type="password" autocomplete="new-password" bind:value={ed.password} disabled={!ed.user} placeholder={ed.isNew || ed.user !== ed.oldUser ? '' : 'unchanged'} aria-invalid={tried && !!errs.password} />
            </Field>
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="From" id="ch-from" error={tried ? errs.from : ''}>
              <input id="ch-from" class="input mono" bind:value={ed.from} placeholder="flotila@example.com" aria-invalid={tried && !!errs.from} />
            </Field>
            <Field label="To" id="ch-to" error={tried ? errs.to : ''} hint="Up to 20 addresses.">
              <TagInput id="ch-to" bind:values={ed.to} mono placeholder="ops@example.com" validate={(a) => (emailRe.test(a) ? '' : 'Not an email address.')} />
            </Field>
          </div>
        {:else if ed.kind === 'ntfy'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Server" id="ch-url" optional error={tried ? errs.url : ''} hint="Empty = https://ntfy.sh.">
              <input id="ch-url" class="input mono" bind:value={ed.url} placeholder="https://ntfy.sh" autocomplete="off" aria-invalid={tried && !!errs.url} />
            </Field>
            <Field label="Topic" id="ch-topic" error={tried ? errs.topic : ''} hint="On ntfy.sh anyone who knows the topic can read it: pick a long one.">
              <input id="ch-topic" class="input mono" bind:value={ed.topic} placeholder="flotila-ops-7f3k2" aria-invalid={tried && !!errs.topic} />
            </Field>
          </div>
          <Field label="Access token" id="ch-token" optional hint={ed.isNew ? 'For protected topics. Write-only.' : ed.hasToken ? 'Set. Empty = keep it.' : 'None set.'}>
            <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder="tk_…" />
          </Field>
          <p class="-mt-2 text-[12px] text-faint">Priority follows the event: node and service down are urgent, other alerts and failures high, successes low.</p>
        {:else if ed.kind === 'gotify'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Server" id="ch-url" error={tried ? errs.url : ''} hint="https, or http on a private address.">
              <input id="ch-url" class="input mono" bind:value={ed.url} placeholder="https://gotify.example.com" autocomplete="off" aria-invalid={tried && !!errs.url} />
            </Field>
            <Field label="App token" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'Of a Gotify application. Write-only.' : 'Empty = keep the current one.'}>
              <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? 'AbCdEf.123456' : 'unchanged'} aria-invalid={tried && !!errs.token} />
            </Field>
          </div>
          <p class="-mt-2 text-[12px] text-faint">Priority follows the event: node and service down 9, other failures 7, other alerts 5, successes 2.</p>
        {:else if ed.kind === 'pushover'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="User or group key" id="ch-user" error={tried ? errs.user : ''}>
              <input id="ch-user" class="input mono" bind:value={ed.user} placeholder="uQiRzpo4DXghDmr9QzzfQu27cmVRsG" autocomplete="off" aria-invalid={tried && !!errs.user} />
            </Field>
            <Field label="App API token" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'Of an application you created. Write-only.' : 'Empty = keep the current one.'}>
              <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? '30 characters' : 'unchanged'} aria-invalid={tried && !!errs.token} />
            </Field>
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Emergency retry" id="ch-retry" optional error={tried ? errs.retry : ''} hint="Seconds between repeats; empty = 60.">
              <input id="ch-retry" class="input mono" inputmode="numeric" bind:value={ed.retry} placeholder="60" aria-invalid={tried && !!errs.retry} />
            </Field>
            <Field label="Emergency expire" id="ch-expire" optional error={tried ? errs.expire : ''} hint="Seconds of repeats; empty = 3600.">
              <input id="ch-expire" class="input mono" inputmode="numeric" bind:value={ed.expire} placeholder="3600" aria-invalid={tried && !!errs.expire} />
            </Field>
          </div>
          <p class="-mt-2 text-[12px] text-faint">Node, service and check down page with emergency priority, repeated until acknowledged in the app, and stop when the alert clears; failures are high, successes quiet.</p>
        {:else if ed.kind === 'matrix'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Homeserver" id="ch-url" error={tried ? errs.url : ''} hint="https, or http on a private address.">
              <input id="ch-url" class="input mono" bind:value={ed.url} placeholder="https://matrix.example.org" autocomplete="off" aria-invalid={tried && !!errs.url} />
            </Field>
            <Field label="Room ID" id="ch-chat" error={tried ? errs.chat : ''} hint="Room settings → Advanced. Not the #alias.">
              <input id="ch-chat" class="input mono" bind:value={ed.chat} placeholder="!AbCdEfGh:example.org" autocomplete="off" aria-invalid={tried && !!errs.chat} />
            </Field>
          </div>
          <Field label="Access token" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'Of a bot account that has joined the room. Write-only.' : 'Empty = keep the current one.'}>
            <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? 'syt_…' : 'unchanged'} aria-invalid={tried && !!errs.token} />
          </Field>
          <p class="-mt-2 text-[12px] text-faint">Messages are formatted (the title in bold). Failures and firing alerts notify; successes and resolved alerts are quiet notices.</p>
        {:else if ed.kind === 'opsgenie'}
          <div class="grid gap-4 sm:grid-cols-[1fr_12rem]">
            <Field label="API key" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'From a team\'s API integration. Write-only.' : 'Empty = keep the current one.'}>
              <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx' : 'unchanged'} aria-invalid={tried && !!errs.token} />
            </Field>
            <Field label="Region" id="ch-region" hint="Where the account lives.">
              <select id="ch-region" class="input" bind:value={ed.region}>
                <option value="us">US (api.opsgenie.com)</option><option value="eu">EU (api.eu.opsgenie.com)</option>
              </select>
            </Field>
          </div>
          <p class="-mt-2 text-[12px] text-faint">Alerts open an Opsgenie alert (P1 for node, service and check down, P3 for other alerts) and close it when they clear; failures open one each (P2); successes and Send test are recorded as P5 and closed at once.</p>
        {:else if ed.kind === 'pagerduty'}
          <Field label="Integration key" id="ch-token" error={tried ? errs.token : ''} hint={ed.isNew ? 'From a service\'s Events API v2 integration. Write-only.' : 'Empty = keep the current one.'}>
            <input id="ch-token" class="input mono" type="password" autocomplete="off" bind:value={ed.token} placeholder={ed.isNew ? '32 characters' : 'unchanged'} aria-invalid={tried && !!errs.token} />
          </Field>
          <p class="-mt-2 text-[12px] text-faint">Alerts open an incident and resolve it when they clear; failures open one each; successes, sleep and wake are change events. Send test opens an incident and resolves it again.</p>
        {:else}
          <Field label="Webhook URL" id="ch-url" error={tried ? errs.url : ''} hint={ed.isNew ? 'Write-only: stored in Nomad Variables, never shown again.' : `Now: ${ed.target}. Empty = keep it.`}>
            <input id="ch-url" class="input mono" type="password" autocomplete="off" bind:value={ed.url} aria-invalid={tried && !!errs.url}
              placeholder={ed.isNew ? { slack: 'https://hooks.slack.com/services/…', discord: 'https://discord.com/api/webhooks/…', teams: 'https://….logic.azure.com/workflows/…', mattermost: 'https://chat.example.com/hooks/…', googlechat: 'https://chat.googleapis.com/v1/spaces/…/messages?key=…', webhook: 'https://example.com/hooks/flotila' }[ed.kind] : 'unchanged'} />
          </Field>
          {#if ed.kind === 'slack'}
            <fieldset class="rounded-lg border border-line px-4 pb-4 pt-2">
              <legend class="px-1 text-[13px] font-medium">Buttons <span class="font-normal text-faint">(optional)</span> <HelpLink key="card.slackButtons" /></legend>
              <p class="text-[12px] text-faint">Approve and Reject on approval requests, Acknowledge on on-call pages, run as the clicker's linked flotila user. In the Slack app: turn on Interactivity and add a <span class="mono">/flotila</span> slash command, both with the Request URL below, then paste the app's signing secret here.</p>
              <p class="mono mt-2 flex items-center gap-1 break-all text-[12px]">{location.origin}/hooks/slack/{ed.name || '<name>'}<Copy text={`${location.origin}/hooks/slack/${ed.name}`} label="Copy the Request URL" /></p>
              {#if ed.interactive && !ed.removeInteractive}
                <p class="mt-2 flex items-center gap-2 text-[12.5px]"><Icon name="check" class="size-3.5 text-ok" />On: a signing secret is set.
                  <button type="button" class="btn-ghost h-7 text-[12px] text-bad" onclick={() => { ed.removeInteractive = true; ed.emailMatch = false }}>Turn off</button></p>
              {:else if ed.removeInteractive}
                <p class="mt-2 text-[12.5px] text-warn">Buttons and the bot token are removed when you save. <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => (ed.removeInteractive = false)}>Keep them</button></p>
              {/if}
              {#if !ed.removeInteractive}
                <div class="mt-3 grid gap-4 sm:grid-cols-2">
                  <Field label="Signing secret" id="ch-secret" error={tried ? errs.secret : ''} hint={ed.interactive ? 'Empty = keep the current one.' : 'Basic Information → App Credentials. Write-only.'}>
                    <input id="ch-secret" class="input mono" type="password" autocomplete="off" bind:value={ed.secret} placeholder={ed.interactive ? 'unchanged' : '32 characters'} aria-invalid={tried && !!errs.secret} />
                  </Field>
                  <Field label="Bot token" id="ch-bot" error={tried ? errs.botToken : ''} hint={ed.hasBotToken ? 'Empty = keep the current one.' : 'Only to match SSO emails: scope users:read.email. Write-only.'}>
                    <input id="ch-bot" class="input mono" type="password" autocomplete="off" bind:value={ed.botToken} placeholder={ed.hasBotToken ? 'unchanged' : 'xoxb-…'} aria-invalid={tried && !!errs.botToken} />
                  </Field>
                </div>
                <label class="mt-3 flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={ed.emailMatch} />
                  <span>Match SSO emails <span class="block text-[12px] text-faint">A Slack user not linked yet whose confirmed email is exactly one flotila user's SSO email acts as that user. Otherwise people link with a code from their Account page.</span></span></label>
              {/if}
            </fieldset>
          {/if}
          {#if ed.kind === 'mattermost'}<p class="-mt-2 text-[12px] text-faint">In Mattermost: Integrations → Incoming Webhooks → Add, pick the channel, then copy its URL. Messages use Markdown.</p>{/if}
          {#if ed.kind === 'googlechat'}<p class="-mt-2 text-[12px] text-faint">In Google Chat: the space's Apps &amp; integrations → Webhooks → Add, then copy its URL.</p>{/if}
          {#if ed.kind === 'teams'}<p class="-mt-2 text-[12px] text-faint">In Teams: Workflows → "Send webhook alerts to a channel" (or "to a chat"), then copy its URL. Messages are Adaptive Cards.</p>{/if}
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Events</p>
          {#each [['Events', data.events.filter((e) => !alerts.includes(e))], ['Alerts: sent when the condition lasts, and again when it clears', data.events.filter((e) => alerts.includes(e))]] as [label, list], gi}
            {#if list.length}
              {#if gi}<p class="mb-1.5 mt-3 text-[12px] text-muted">{label}</p>{/if}
              <div class="flex flex-wrap gap-2" role="group" aria-label={gi ? 'Alerts' : 'Events'}>
                {#each list as e (e)}
                  {@const on = ed.events.includes(e)}
                  <button type="button" aria-pressed={on} onclick={() => toggle(e)} title={alertHint[e] ?? ''}
                    class="inline-flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-[12.5px] transition-colors {on ? (e.endsWith('failed') ? 'border-bad/50 bg-bad/10 text-bad' : alerts.includes(e) ? 'border-warn/50 bg-warn/10 text-warn' : 'border-ok/50 bg-ok/10 text-ok') : 'border-line text-muted hover:border-line-strong'}">
                    <Icon name={on ? 'check' : 'plus'} class="size-3" />{evLabel(e)}
                  </button>
                {/each}
              </div>
            {/if}
          {/each}
          {#if tried && errs.events}<p class="mt-1.5 text-[12px] text-bad">{errs.events}</p>{/if}
        </div>
        <Field label="Only projects" id="ch-proj" optional hint="Empty = every project.">
          <TagInput id="ch-proj" bind:values={ed.projects} mono placeholder="shop" validate={(p) => (segRe.test(p) ? '' : 'Not a valid project name.')} />
          {@const rest = projectNames.filter((p) => !ed.projects.includes(p))}
          {#if rest.length}
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each rest as p (p)}<button type="button" class="chip mono !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => (ed.projects = [...ed.projects, p])}><Icon name="plus" class="size-3" />{p}</button>{/each}
            </div>
          {/if}
        </Field>
        <p class="-mt-1 text-[12px] text-faint">Events from before a channel existed are not sent.</p>
        <NotifyTemplates bind:templates={ed.templates} name={ed.name} kind={ed.kind} saved={!ed.isNew} events={data.events} fields={data.template_fields ?? []} functions={data.template_functions ?? []} />
        {#if tried && errs.templates}<p class="-mt-3 text-[12px] text-bad">{errs.templates}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="ch-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add channel' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  {#snippet children()}Nothing is sent to it any more.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete channel'}</button>
  {/snippet}
</Modal>
