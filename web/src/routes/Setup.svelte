<script>
  // First-run setup (admin): the admin account and a first app get a new
  // cluster going; backups, notifications, the build registry and the apps
  // domain make it production-ready. Whether a step is done comes from the
  // cluster (GET /api/setup), so work done elsewhere counts; each step can
  // be skipped and the skip taken back. The open step follows
  // #/setup/<step>, else the first one still to do.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import PasswordStrength from '../components/PasswordStrength.svelte'
  import { strength } from '../lib/password.js'
  import Field from '../components/form/Field.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Copy from '../components/Copy.svelte'
  import BackupRepository from '../components/BackupRepository.svelte'
  import RegistrySettings from '../components/RegistrySettings.svelte'
  import AppsDomain from '../components/AppsDomain.svelte'
  import InstallRegistry from '../components/InstallRegistry.svelte'
  import TwoFactor from '../components/TwoFactor.svelte'
  import Passkeys from '../components/Passkeys.svelte'
  import { api } from '../lib/api.js'
  import { session, fleet, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { nameError, segRe } from '../lib/forms.js'
  import { setup, loadSetup, patchSetup } from '../lib/setup.svelte.js'
  import { sys, loadSystem } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { OFFICIAL } from '../lib/registries.js'
  import { tick } from 'svelte'

  let { step = undefined } = $props()

  $effect(() => {
    loadSetup()
    const t = setInterval(() => !document.hidden && loadSetup(), 10000)
    return () => clearInterval(t)
  })
  const st = $derived(setup.status)
  const steps = $derived(st?.steps ?? [])
  const groups = $derived([
    { id: 'start', title: 'Get started', sub: 'Your own account, then an app running on the cluster.' },
    { id: 'production', title: 'Make it production-ready', sub: 'Backups, alerts, builds from git and addresses for every app. Best done before real users arrive; each can be skipped and done later.' },
  ].map((g) => ({ ...g, steps: steps.filter((s) => (s.group ?? 'production') === g.id) })).filter((g) => g.steps.length))
  const current = $derived(step && steps.some((s) => s.id === step) ? step : steps.find((s) => s.state === 'todo')?.id ?? null)
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')
  const pct = $derived(st ? Math.round((st.done / st.total) * 100) : 0)

  const intro = {
    admin: 'Your own account, so the install token can go back in the drawer. Every change is then recorded under your name.',
    backups: 'Where database and volume backups and flotila\'s own state snapshots go. Without one, a lost disk loses the data.',
    notifications: 'Where failed deploys, failed backups and alerts are sent, so problems do not wait for someone to look.',
    registry: 'Where images built from git repositories and local directories are pushed. Apps from ready-made images do not need it.',
    apps_domain: 'A domain of the cluster, such as apps.example.com: every web app without a domain of its own gets a name under it, with a certificate, and needs no DNS work. One wildcard DNS record points at the edge.',
    templates: 'flotila has a few templates built in. The official registry adds over 200 more (databases, analytics, chat, automation) and updates them between releases. flotila downloads it from GitHub once a day and checks its signature; nothing about the cluster is sent.',
    first_app: 'A ready-made app from a template (Ghost, Uptime Kuma, n8n and more, with their database) or any Docker image. Apps live in a project\'s environments (production, staging); flotila creates the project with it.',
  }

  // The official template registry: added as the Templates page would.
  let tplBusy = $state(false)
  async function addOfficial() {
    tplBusy = true
    try {
      const { name, ...body } = OFFICIAL
      const r = await api.putTemplateRegistry(name, body)
      if (r.error) toast(`Added, but not fetched yet: ${r.error}`, 'bad')
      else toast(`${r.templates} templates added`)
      await loadSetup()
    } catch (e) { toast(e.message, 'bad') } finally { tplBusy = false }
  }

  function open(id) { go(href.setup(id === current ? '' : id)) }
  function next(after) {
    const i = steps.findIndex((s) => s.id === after)
    const n = steps.slice(i + 1).find((s) => s.state === 'todo') ?? steps.find((s) => s.state === 'todo' && s.id !== after)
    focusStep = n?.id ?? ''
    go(href.setup(n?.id ?? ''))
  }
  // Skip and Next step close the step their button is in: the focus moves
  // to the header of the step that opens, not back to the top of the page.
  let focusStep = $state('')
  $effect(() => {
    if (!focusStep || current !== focusStep) return
    const id = focusStep
    focusStep = ''
    tick().then(() => document.querySelector(`[aria-controls="step-${id}"]`)?.focus())
  })

  let skipping = $state('')
  async function skip(id, undo = false) {
    skipping = id
    try {
      await patchSetup({ steps: { [id]: undo ? 'todo' : 'skipped' } })
      if (!undo) next(id)
    } catch (e) { toast(e.message, 'bad') } finally { skipping = '' }
  }
  let dismissing = $state(false)
  async function finish() {
    dismissing = true
    try { await patchSetup({ dismissed: true }); go(href.overview()) } catch (e) { toast(e.message, 'bad') } finally { dismissing = false }
  }

  // ---- 1. the first admin ----
  const viaToken = $derived(session.me?.via === 'root' || session.me?.via === 'open')
  let adm = $state({ username: '', password: '', confirm: '' })
  let admTried = $state(false)
  let admBusy = $state(false)
  let admError = $state('')
  const admPw = $derived(strength(adm.password, { personal: [adm.username] }))
  const admErrs = $derived({
    ...(!/^[a-z0-9][a-z0-9-]{1,30}$/.test(adm.username) ? { username: '2-31 lowercase letters, digits and dashes.' } : ['root', 'dev'].includes(adm.username) ? { username: 'This name is reserved.' } : {}),
    ...(adm.password.length > 256 ? { password: 'At most 256 characters.' } : !admPw.ok ? { password: admPw.reason || 'At least 10 characters.' } : {}),
    ...(adm.confirm !== adm.password ? { confirm: 'The passwords differ.' } : {}),
  })
  async function createAdmin(e) {
    e.preventDefault()
    admTried = true; admError = ''
    if (Object.keys(admErrs).length) return
    admBusy = true
    try {
      await api.setupAdmin(adm.username, adm.password)
      // Signed in as the new account from now on: the install token is dropped.
      session.me = await api.login(adm.username, adm.password)
      adm = { username: '', password: '', confirm: '' }; admTried = false
      toast(`Signed in as ${session.me.name}`)
      // Stay on this step: its second half is two-factor sign-in.
      go(href.setup('admin'))
      loadSetup(); loadSystem()
    } catch (err) { admError = err.message } finally { admBusy = false }
  }

  // ---- 3. a notification channel ----
  const quickKinds = [
    { value: 'slack', title: 'Slack', hint: 'An incoming webhook URL (hooks.slack.com/services/…).' },
    { value: 'discord', title: 'Discord', hint: 'A channel webhook URL (Server settings → Integrations → Webhooks).' },
    { value: 'teams', title: 'Microsoft Teams', hint: 'A workflow webhook URL of the channel.' },
    { value: 'mattermost', title: 'Mattermost', hint: 'An incoming webhook URL.' },
    { value: 'googlechat', title: 'Google Chat', hint: 'A space webhook URL.' },
    { value: 'webhook', title: 'Webhook', hint: 'Any https URL; flotila POSTs JSON to it.' },
  ]
  let notify = $state(null) // { channels, events }
  let notifyError = $state(null)
  let ch = $state({ kind: 'slack', name: 'ops', url: '' })
  let chTried = $state(false)
  let chBusy = $state(false)
  let testing = $state('')
  const chErrs = $derived({
    ...(!/^[a-z][a-z0-9-]{0,30}$/.test(ch.name) ? { name: 'Lowercase letters, digits and dashes; starts with a letter.' } : notify?.channels?.some((c) => c.name === ch.name) ? { name: 'A channel with this name exists.' } : {}),
    ...(!/^https:\/\/\S+$/.test(ch.url.trim()) ? { url: 'An https:// URL.' } : {}),
  })
  const loadNotify = () => api.notifications().then((d) => { notify = d; notifyError = null }).catch((e) => (notifyError = e))
  $effect(() => { if (current === 'notifications' && !notify) loadNotify() })
  async function addChannel(e) {
    e.preventDefault()
    chTried = true
    if (Object.keys(chErrs).length) return
    chBusy = true
    try {
      // No events: the server's defaults (failures, alerts and security
      // events such as root_token_used and auth_failures).
      await api.putChannel(ch.name, { kind: ch.kind, url: ch.url.trim(), events: [], projects: [] })
      toast(`Channel ${ch.name} added: failures, alerts and security events go there`)
      chTried = false
      await loadNotify(); loadSetup()
    } catch (err) { toast(err.message, 'bad') } finally { chBusy = false }
  }
  async function testChannel(name) {
    testing = name
    try { await api.testChannel(name); toast(`Test message sent to ${name}`) } catch (e) { toast(e.message, 'bad', 8000) } finally { testing = '' }
  }

  // ---- 4. the build registry ----
  let reg = $state(null)
  let regError = $state(null)
  let regOpen = $state(false)
  const loadReg = () => api.registrySettings().then((r) => { reg = r; regError = null }).catch((e) => (regError = e))
  $effect(() => { if (current === 'registry' && !reg) loadReg() })

  // ---- 2. the first app ----
  // Into a new project (none exists yet) or one of the projects there are.
  let pr = $state({ name: '', envs: ['production'] })
  let into = $state('') // "<project>/<env>" when projects exist
  const targets = $derived(fleet.projects.flatMap((p) => p.environments.map((e) => ({ p: p.name, e }))))
  $effect(() => { if (targets.length && !targets.some((t) => `${t.p}/${t.e}` === into)) into = `${targets[0].p}/${targets[0].e}` })
  let prTried = $state(false)
  let prBusy = $state('')
  const prErrs = $derived(targets.length ? {} : {
    ...(nameError(pr.name, 'Project name') ? { name: nameError(pr.name, 'Project name') } : fleet.projects.some((p) => p.name === pr.name) ? { name: 'This project exists.' } : {}),
    ...(!pr.envs.length ? { envs: 'At least one environment.' } : {}),
  })
  const appsDomain = $derived(sys.info?.apps_domain ?? '')
  let domainOpen = $state(false)
  async function startApp(kind) {
    prTried = true
    // A new project only once the list is known: a PUT of an existing one would change it.
    if (Object.keys(prErrs).length || !fleet.loaded || fleet.error) return
    prBusy = kind
    try {
      let p, e
      if (targets.length) [p, e] = into.split('/')
      else {
        await api.putProject(pr.name, { description: '', environments: pr.envs })
        await refresh()
        toast(`Project ${pr.name} created`)
        ;[p, e] = [pr.name, pr.envs[0]]
      }
      go(kind === 'demo' ? href.fromTemplate(p, e, 'hello') : kind === 'template' ? href.fromTemplate(p, e) : href.newApp(p, e))
    } catch (x) { toast(x.message, 'bad') } finally { prBusy = '' }
  }

  const stateIcon = { done: 'check', skipped: 'skip', todo: '' }
  const stateWord = { done: 'Done', skipped: 'Skipped', todo: 'To do' }
</script>

<div class="mx-auto max-w-3xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Setup</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">Set up flotila</h1>
    <HelpLink class="ml-1" key="page.setup" />
  </div>
  <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Your admin account and a first app running in a few minutes, then a short checklist that makes the cluster safe to rely on. Each step can be skipped and done later; this page and the checklist on the overview remember where you are.</p>

  {#if setup.error && !st}
    <p role="alert" class="mt-6 flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{setup.error}</p>
  {:else if !st}
    <div class="mt-6 space-y-3" aria-busy="true" aria-label="Loading">{#each Array(5) as _}<div class="h-16 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
  {:else}
    <div class="mt-6 flex items-center gap-3">
      <div class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-3" role="progressbar" aria-valuemin="0" aria-valuemax={st.total} aria-valuenow={st.done} aria-label="Setup progress">
        <div class="h-full rounded-full bg-accent transition-[width] duration-700" style="width:{pct}%"></div>
      </div>
      <span class="text-[12.5px] tabular-nums text-muted">{st.done} of {st.total} done or skipped</span>
    </div>

    {#if st.complete}
      <section role="status" class="card mt-6 flex flex-wrap items-center gap-4 border-ok/40 p-5">
        <span class="flex size-10 items-center justify-center rounded-full bg-ok/15 text-ok"><Icon name="check" class="size-5" /></span>
        <div class="row-text">
          <p class="text-[15px] font-semibold">flotila is set up.</p>
          <p class="text-[13px] text-muted">{steps.some((s) => s.state === 'skipped') ? 'Skipped steps stay here: open one to do it later.' : 'Everything on the list is in place.'}</p>
        </div>
        <button type="button" class="btn-primary h-9" onclick={finish} disabled={dismissing}>{dismissing ? 'Closing…' : 'Go to the overview'}</button>
      </section>
    {/if}

    {#each groups as g (g.id)}
    <section class="mt-8" aria-labelledby="h-grp-{g.id}">
    <h2 id="h-grp-{g.id}" class="text-[16px] font-semibold tracking-tight">{g.title}</h2>
    <p class="mt-0.5 max-w-2xl text-[13px] text-muted">{g.sub}</p>
    <ol class="mt-3 space-y-3">
      {#each g.steps as s (s.id)}
        {@const i = steps.indexOf(s)}
        {@const isOpen = current === s.id}
        <li class="card overflow-hidden {isOpen ? 'border-line-strong shadow-pop' : ''}">
          <h3>
            <button type="button" class="flex w-full items-center gap-3 px-4 py-3.5 text-left hover:bg-surface-2/60" aria-expanded={isOpen} aria-controls="step-{s.id}" onclick={() => open(s.id)}>
              <span class="flex size-8 shrink-0 items-center justify-center rounded-full text-[13px] font-semibold {s.state === 'done' ? 'bg-ok/15 text-ok' : s.state === 'skipped' ? 'bg-surface-3 text-muted' : isOpen ? 'bg-accent text-accent-ink' : 'bg-surface-3 text-ink'}">
                {#if stateIcon[s.state]}<Icon name={stateIcon[s.state]} class="size-4" />{:else}{i + 1}{/if}
              </span>
              <span class="min-w-0 flex-1">
                <span class="block text-[14.5px] font-semibold">{s.title}</span>
                {#if s.detail}<span class="block truncate text-[12.5px] text-faint" title={s.detail}>{s.detail}</span>{/if}
              </span>
              <span class="chip shrink-0 {s.state === 'done' ? '!text-ok' : ''}">{#if stateIcon[s.state]}<Icon name={stateIcon[s.state]} class="size-3" />{/if}{stateWord[s.state]}</span>
              <span class="text-faint transition-transform {isOpen ? 'rotate-90' : ''}"><Icon name="chevron" /></span>
            </button>
          </h3>
          {#if isOpen}
            <div id="step-{s.id}" class="border-t border-line px-4 py-4 text-[13px]">
              <p class="max-w-2xl text-muted">{intro[s.id]}</p>

              {#if s.id === 'admin'}
                {#if viaToken && s.state !== 'done'}
                  <form class="mt-4 grid max-w-md gap-4" onsubmit={createAdmin} novalidate>
                    <Field label="Username" id="su-user" error={admTried ? admErrs.username : ''} hint="Lowercase, e.g. your first name.">
                      <!-- svelte-ignore a11y_autofocus -->
                      <input id="su-user" class="input" bind:value={adm.username} autocomplete="username" autofocus aria-invalid={admTried && !!admErrs.username} />
                    </Field>
                    <Field label="Password" id="su-pw" error={admTried ? admErrs.password : ''}>
                      <input id="su-pw" class="input" type="password" bind:value={adm.password} autocomplete="new-password" aria-invalid={admTried && !!admErrs.password} aria-describedby="su-pw-strength" />
                      <PasswordStrength value={adm.password} id="su-pw-strength" personal={[adm.username]} />
                    </Field>
                    <Field label="Password again" id="su-pw2" error={admTried ? admErrs.confirm : ''}>
                      <input id="su-pw2" class="input" type="password" bind:value={adm.confirm} autocomplete="new-password" aria-invalid={admTried && !!admErrs.confirm} />
                    </Field>
                    {#if admError}<p role="alert" class="flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-bad"><Icon name="alert" />{admError}</p>{/if}
                    <div><button class="btn-primary h-9" disabled={admBusy}>{admBusy ? 'Creating…' : 'Create the admin account and sign in'}</button></div>
                  </form>
                  <p class="mt-3 text-[12.5px] text-faint">Then add two-factor sign-in (an authenticator app or a passkey) here. Others join later through Users → Invite.</p>
                {:else if viaToken}
                  <p class="mt-3 flex items-start gap-2 rounded-lg border border-line bg-surface-2/60 px-3 py-2"><Icon name="info" class="mt-0.5 size-4 shrink-0 text-info" />You are signed in with the install token, and an admin account exists ({s.detail}). Sign out and sign in with that account to set up its two-factor sign-in.</p>
                {:else if session.me?.via === 'session'}
                  <p class="mt-3 flex items-center gap-2"><Icon name="check" class="size-4 text-ok" /><span>Signed in as <b>{session.me.name}</b>. Protect the account with a second factor:</span></p>
                  <div class="grid [&>section]:mt-3">
                    <TwoFactor />
                    <Passkeys />
                  </div>
                  <p class="mt-3 text-[12.5px] text-faint">Then limit the install token to emergencies and the admin UI to your networks: <a class="text-accent hover:underline" href={href.users('security')}>Users → Security → Hardening</a>.</p>
                {:else}
                  <p class="mt-3">Signed in as <b>{session.me?.name}</b> with an API token. Two-factor sign-in is set up on the <a class="text-accent hover:underline" href={href.account()}>Account</a> page of a password session.</p>
                {/if}

              {:else if s.id === 'backups'}
                <div class="mt-4"><BackupRepository embedded onchange={loadSetup} /></div>

              {:else if s.id === 'notifications'}
                {#if notifyError}
                  <ErrorState error={notifyError} retry={loadNotify} what="the notification channels" compact class="mt-3" />
                {:else if !notify}
                  <Skeleton kind="lines" rows={3} class="mt-3" />
                {:else}
                  {#if notify.channels.length}
                    <ul class="mt-3 divide-y divide-line rounded-lg border border-line">
                      {#each notify.channels as c (c.name)}
                        <li class="flex items-center gap-3 px-3 py-2">
                          <span class="mono font-medium">{c.name}</span>
                          <span class="min-w-0 flex-1 truncate text-faint" title={c.target}>{c.kind}{c.target ? ` · ${c.target}` : ''}</span>
                          <button type="button" class="btn-outline h-7 px-2 text-[12px]" disabled={testing === c.name} onclick={() => testChannel(c.name)}><Icon name="send" class="size-3.5" />{testing === c.name ? 'Sending…' : 'Send a test'}</button>
                        </li>
                      {/each}
                    </ul>
                  {:else}
                    {@const k = quickKinds.find((x) => x.value === ch.kind)}
                    <form class="mt-4 grid max-w-xl gap-4 sm:grid-cols-[180px_1fr]" onsubmit={addChannel} novalidate>
                      <Field label="Kind" id="su-ck">
                        <select id="su-ck" class="input" bind:value={ch.kind}>
                          {#each quickKinds as q}<option value={q.value}>{q.title}</option>{/each}
                        </select>
                      </Field>
                      <Field label="Name" id="su-cn" error={chTried ? chErrs.name : ''}>
                        <input id="su-cn" class="input mono" bind:value={ch.name} autocomplete="off" aria-invalid={chTried && !!chErrs.name} />
                      </Field>
                      <div class="sm:col-span-2">
                        <Field label="Webhook URL" id="su-cu" error={chTried ? chErrs.url : ''} hint={k?.hint}>
                          <input id="su-cu" class="input mono" type="password" bind:value={ch.url} autocomplete="off" spellcheck="false" placeholder="https://…" aria-invalid={chTried && !!chErrs.url} />
                        </Field>
                      </div>
                      <div class="sm:col-span-2"><button class="btn-primary h-9" disabled={chBusy}>{chBusy ? 'Adding…' : 'Add the channel'}</button></div>
                    </form>
                  {/if}
                  <p class="mt-3 text-[12.5px] text-faint">New channels get failures, alerts and security events (such as a use of the install token). Email, Telegram, PagerDuty, ntfy and the rest, and which events go where: <a class="text-accent hover:underline" href={href.notifications()}>Notifications</a>.</p>
                {/if}

              {:else if s.id === 'registry'}
                {#if regError}
                  <ErrorState error={regError} retry={loadReg} what="the registry settings" compact class="mt-3" />
                {:else if !reg}
                  <Skeleton kind="lines" rows={2} class="mt-3" />
                {:else}
                  <dl class="mt-3 grid gap-x-6 gap-y-1.5 sm:grid-cols-[auto_1fr]">
                    <dt class="text-faint">Builds push to</dt>
                    <dd>{#if reg.active}<span class="mono">{reg.active}</span>{:else}<span class="text-muted">nowhere yet: builds are off</span>{/if}</dd>
                    <dt class="text-faint">Managed registry</dt>
                    <dd>{#if reg.component?.installed}<span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />Installed</span>{:else}<span class="text-muted">Not installed</span>{/if}{reg.active ? ` · ${reg.active}` : ''}</dd>
                  </dl>
                  {#if !reg.env_registry && (!reg.active || !reg.component?.installed)}
                    <div class="mt-3 max-w-xl"><InstallRegistry onready={() => { loadReg(); loadSetup() }} /></div>
                  {/if}
                  <div class="mt-3 flex flex-wrap gap-2">
                    {#if !reg.env_registry}<button type="button" class="{reg.component?.installed ? 'btn-primary' : 'btn-outline'} h-8 px-3 text-[12.5px]" onclick={() => (regOpen = true)}><Icon name="settings" class="size-3.5" />{reg.domain || reg.address ? 'Registry settings' : 'Storage and domain settings'}</button>{/if}
                    <a class="btn-outline h-8 px-3 text-[12.5px]" href={href.components()}>{(reg.domain || reg.address) && !reg.component?.installed ? 'Install it on Components' : 'Components'}</a>
                  </div>
                  <p class="mt-3 text-[12.5px] text-faint">bootstrap.sh installs the registry (zot) on the first node's private address unless told not to; a domain through the edge and an S3 bucket are optional. An external registry instead: <code>FLOTILA_REGISTRY</code> of the control plane (<a class="text-accent hover:underline" href="https://flotila.dev/guide/builds" target="_blank" rel="noreferrer">builds guide</a>).</p>
                {/if}

              {:else if s.id === 'apps_domain'}
                <AppsDomain embedded onsaved={loadSetup} />

              {:else if s.id === 'templates'}
                <div class="mt-3 flex flex-wrap gap-2">
                  {#if s.state !== 'done'}<button type="button" class="btn-primary h-9" disabled={tplBusy} onclick={addOfficial}><Icon name="shield" class="size-3.5" />{tplBusy ? 'Fetching…' : 'Add the official registry'}</button>{/if}
                  <a class="btn-outline h-9" href={href.templates()}>Templates</a>
                </div>

              {:else if s.id === 'first_app'}
                {#if s.state === 'done'}
                  <ul class="mt-3 flex flex-wrap gap-2">
                    {#each fleet.apps.slice(0, 6) as a (a.id)}<li><a class="chip hover:text-ink" href={href.app(a.id)}><Icon name="box" class="size-3" />{a.project ? `${a.project}/${a.environment}/` : ''}{a.name}</a></li>{/each}
                  </ul>
                  <p class="mt-3">Running. Next, make the cluster production-ready: backups, alerts, builds from git and app addresses.</p>
                {:else if !fleet.loaded || fleet.error}
                  <Skeleton kind="lines" rows={3} class="mt-3" />
                {:else}
                  <div class="mt-4 grid max-w-xl gap-4">
                    {#if targets.length}
                      <Field label="Into" id="su-into" hint="The project and environment the app runs in.">
                        <select id="su-into" class="input mono" bind:value={into}>
                          {#each targets as t (`${t.p}/${t.e}`)}<option value="{t.p}/{t.e}">{t.p}/{t.e}</option>{/each}
                        </select>
                      </Field>
                    {:else}
                      <Field label="Project" id="su-pn" error={prTried ? prErrs.name : ''} hint="A new project for it: part of every app's address, e.g. shop.">
                        <input id="su-pn" class="input mono" bind:value={pr.name} placeholder="shop" autocomplete="off" aria-invalid={prTried && !!prErrs.name} />
                      </Field>
                      <Field label="Environments" id="su-pe" error={prTried ? prErrs.envs : ''} hint="Enter or comma adds one, e.g. staging. The app goes into the first.">
                        <TagInput id="su-pe" bind:values={pr.envs} mono placeholder="staging" validate={(v) => (segRe.test(v) ? '' : 'Lowercase letters, digits and dashes.')} />
                      </Field>
                    {/if}
                    {#if appsDomain}
                      <p class="flex items-start gap-2 text-muted"><Icon name="globe" class="mt-0.5 size-4 shrink-0 text-ok" /><span>It gets an address under <span class="mono text-ink">*.{appsDomain}</span> as soon as it runs, with a certificate.</span></p>
                    {:else}
                      <div class="rounded-lg border border-line bg-surface-2/60 px-3 py-2">
                        <p class="flex items-start gap-2 text-muted"><Icon name="globe" class="mt-0.5 size-4 shrink-0 text-faint" /><span>No apps domain yet: a web app needs a domain of its own and a DNS record. With one, every app gets an address at once.</span></p>
                        {#if domainOpen}
                          <AppsDomain embedded onsaved={() => { loadSetup(); domainOpen = false }} />
                        {:else}
                          <button type="button" class="btn-ghost mt-1 h-7 px-2 text-[12.5px]" onclick={() => (domainOpen = true)}><Icon name="plus" class="size-3.5" />Set the apps domain</button>
                        {/if}
                      </div>
                    {/if}
                    <div class="flex flex-wrap gap-2">
                      <button type="button" class="btn-primary h-9" disabled={!!prBusy} onclick={() => startApp('template')}><Icon name="template" class="size-3.5" />{prBusy === 'template' ? 'Creating…' : 'Pick a template'}</button>
                      <button type="button" class="btn-outline h-9" disabled={!!prBusy} onclick={() => startApp('image')}><Icon name="box" class="size-3.5" />{prBusy === 'image' ? 'Creating…' : 'Deploy an image'}</button>
                      <button type="button" class="btn-ghost h-9" disabled={!!prBusy} onclick={() => startApp('demo')} title="flotila's demo app, built from git: a guestbook with Postgres, a Redis queue and a worker"><Icon name="rocket" class="size-3.5" />{prBusy === 'demo' ? 'Creating…' : 'Try the demo app'}</button>
                    </div>
                  </div>
                  <p class="mt-3 text-[12.5px] text-faint">From a git repository instead: the build registry (below) builds it on every push. From your laptop: <code class="mono">flotila init</code> with the command line.</p>
                {/if}
              {/if}

              <div class="mt-5 flex flex-wrap items-center gap-2 border-t border-line pt-3">
                {#if s.state === 'todo'}
                  <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" disabled={skipping === s.id} onclick={() => skip(s.id)}><Icon name="skip" class="size-3.5" />{skipping === s.id ? 'Skipping…' : 'Skip for now'}</button>
                {:else if s.state === 'skipped'}
                  <span class="text-[12.5px] text-faint" title={exact(s.skipped?.at)}>Skipped {ago(s.skipped?.at)}{s.skipped?.by ? ` by ${s.skipped.by}` : ''}</span>
                  <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" disabled={skipping === s.id} onclick={() => skip(s.id, true)}>Undo skip</button>
                {:else}
                  <span class="inline-flex items-center gap-1 text-[12.5px] text-ok"><Icon name="check" class="size-3.5" />Done</span>
                {/if}
                {#if s.state !== 'todo' || i < steps.length - 1}
                  <button type="button" class="btn-outline ml-auto h-8 px-2.5 text-[12.5px]" onclick={() => next(s.id)}>Next step<Icon name="chevron" class="size-3.5" /></button>
                {/if}
              </div>
            </div>
          {/if}
        </li>
      {/each}
    </ol>
    </section>
    {/each}

    <section class="card mt-6 p-4 text-[13px]" aria-labelledby="h-cli">
      <h2 id="h-cli" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="terminal" class="size-4" />The command line</h2>
      <p class="mt-1 text-muted">Deploy, follow logs and open a shell from your laptop or CI.</p>
      <div class="mt-2 flex items-center gap-2 rounded-lg border border-line bg-surface-2 px-3 py-1.5">
        <code class="mono min-w-0 flex-1 truncate">curl -fsSL https://flotila.dev/cli.sh | sh</code>
        <Copy text="curl -fsSL https://flotila.dev/cli.sh | sh" label="Copy the install command" />
      </div>
    </section>
  {/if}
</div>

<RegistrySettings bind:open={regOpen} ondone={() => { loadReg(); loadSetup() }} />
