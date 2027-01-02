<script>
  import { plural } from '../lib/plural.js'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import PinButton from '../components/PinButton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Health from '../components/Health.svelte'
  import Pips from '../components/Pips.svelte'
  import Labels from '../components/Labels.svelte'
  import Tabs from '../components/Tabs.svelte'
  import QuickEdit from '../components/QuickEdit.svelte'
  import Logs from '../components/Logs.svelte'
  import Shell from '../components/Shell.svelte'
  import Backups from '../components/Backups.svelte'
  import Cron from '../components/Cron.svelte'
  import Release from '../components/Release.svelte'
  import Runs from '../components/Runs.svelte'
  import AppLicenses from '../components/AppLicenses.svelte'
  import AppSecurity from '../components/AppSecurity.svelte'
  import Vulnerabilities from '../components/Vulnerabilities.svelte'
  import Scale from '../components/Scale.svelte'
  import Metrics from '../components/Metrics.svelte'
  import History from '../components/History.svelte'
  import Notes from '../components/Notes.svelte'
  import AppMetrics from '../components/AppMetrics.svelte'
  import Verification from '../components/Verification.svelte'
  import Rightsizing from '../components/Rightsizing.svelte'
  import { autoSizeText } from '../lib/autosize.js'
  import SLOCard from '../components/SLOCard.svelte'
  import Copy from '../components/Copy.svelte'
  import Modal from '../components/Modal.svelte'
  import { offerUndo, trashed, undoApp } from '../lib/undo.js'
  import DangerZone from '../components/DangerZone.svelte'
  import Canary from '../components/Canary.svelte'
  import PendingChanges from '../components/PendingChanges.svelte'
  import FreezeBanner from '../components/FreezeBanner.svelte'
  import ArchivedBanner from '../components/ArchivedBanner.svelte'
  import EnvHistory from '../components/EnvHistory.svelte'
  import EnvImport from '../components/EnvImport.svelte'
  import DeployHooks from '../components/DeployHooks.svelte'
  import ScheduledDeploys from '../components/ScheduledDeploys.svelte'
  import Deploys from '../components/Deploys.svelte'
  import RestoreDrills from '../components/RestoreDrills.svelte'
  import Activity from '../components/Activity.svelte'
  import AppErrors from '../components/AppErrors.svelte'
  import { sys } from '../lib/system.svelte.js'
  import Traffic from '../components/Traffic.svelte'
  import Profiles from '../components/Profiles.svelte'
  import DeployDiff from '../components/DeployDiff.svelte'
  import DeployProblem from '../components/DeployProblem.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { appHealth, instanceHealth, splitId, dbKind, ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { takeNote, linkify } from '../lib/templates.svelte.js'
  import { withTag } from '../lib/watches.js'
  import PreviewData from '../components/PreviewData.svelte'
  import VolumeMove from '../components/VolumeMove.svelte'
  import VolumeSizes from '../components/VolumeSizes.svelte'
  import SaveTemplate from '../components/SaveTemplate.svelte'
  import ShowAsCode from '../components/ShowAsCode.svelte'
  import CloneApp from '../components/CloneApp.svelte'
  import BuildImages from '../components/BuildImages.svelte'
  import BuildExplain from '../components/BuildExplain.svelte'
  import CommentThread from '../components/CommentThread.svelte'
  import BuildProvenance from '../components/BuildProvenance.svelte'
  import BaseImages from '../components/BaseImages.svelte'
  import SecretFindings from '../components/SecretFindings.svelte'
  import DeployKey from '../components/DeployKey.svelte'
  import { isSSHRepo } from '../lib/deploykeys.js'
  import ScaleMetricNow from '../components/ScaleMetricNow.svelte'
  import AppSummary from '../components/AppSummary.svelte'
  import TemplateUpdate from '../components/TemplateUpdate.svelte'
  import DeployProgress from '../components/DeployProgress.svelte'
  import Announce from '../components/Announce.svelte'
  import ActionMenu from '../components/ActionMenu.svelte'
  import EnvEdit from '../components/EnvEdit.svelte'
  import AppDiagnose from '../components/AppDiagnose.svelte'
  import EnvMatrix from '../components/EnvMatrix.svelte'
  import { containerSummary, hardeningLabel, hardeningSummary } from '../lib/container.js'
  const devKinds = ['postgres', 'mysql', 'mariadb'] // kinds with temporary credentials (flotila dev)

  let { id, tab, note: noteFocus = '' } = $props()
  let templateOpen = $state(false)
  let cloneOpen = $state(false)
  let codeOpen = $state(false)
  let pauseOpen = $state(false)
  let pauseCron = $state(false)
  let envImportOpen = $state(false)
  let matrixOpen = $state(false) // the env matrix for non-admins (admins: project settings)
  let envImportService = $state('') // '' = the app's env, else a service's own
  let note = $state(takeNote(id)) // after a template deploy: what to do next
  // A watch that found a newer image for this app.
  let updates = $state([]) // [{ watch, newest, image, rollout, status }]
  api.watches().then((ws) => {
    updates = ws.flatMap((w) => (w.apps ?? []).filter((a) => a.id === id && ['update', 'rollout'].includes(a.status) && a.newest)
      .map((a) => ({ watch: w.name, newest: a.newest, image: a.image, rollout: a.rollout, status: a.status })))
  }).catch(() => {})
  const sum = $derived(fleet.apps.find((a) => a.id === id))
  const ids = $derived(splitId(id))
  let detail = $state(null)
  let error = $state(null)
  let allocs = $state([])
  let defOpen = $state(false) // Settings: the definition as JSON
  let scaling = $state([]) // autoscaled services: [{service, desired, running, events}]
  let nudge = $state(0) // bumped after starting a deploy: the progress panel reads again
  let progressExplains = $state(false) // the progress panel shows why the deploy failed

  const reload = () => api.app(id).then((d) => { detail = d; error = null }).catch((e) => (error = e))
  // Undo the last change (undo.go): offered in the ⋯ menu while the app
  // is still what its last deploy deployed; read again with the app.
  let undo = $state(null)
  let undoOpen = $state(false)
  $effect(() => {
    if (!detail || !can.deploy(id)) { undo = null; return }
    let alive = true
    api.undoPlan(id).then((p) => alive && (undo = p)).catch(() => alive && (undo = null))
    return () => { alive = false }
  })
  async function runUndo() {
    busy = true
    try { await undoApp(id, undo?.etag, () => { nudge++; reload(); refresh() }) } finally { busy = false; undoOpen = false }
  }
  $effect(() => {
    reload()
    let alive = true
    const poll = () => api.status('apps', id).then((s) => alive && (allocs = s)).catch(() => {})
    poll()
    const t = setInterval(() => !document.hidden && poll(), 5000)
    return () => { alive = false; clearInterval(t) }
  })

  const app = $derived(detail?.app)
  const scaled = $derived(!!app?.services?.some((s) => s.autoscale))
  $effect(() => {
    if (!scaled) return
    let alive = true
    const poll = () => api.appScaling(id).then((s) => alive && (scaling = s)).catch(() => {})
    poll()
    const t = setInterval(() => !document.hidden && poll(), 15000)
    return () => { alive = false; clearInterval(t) }
  })
  const hasSource = $derived(!!app?.source)
  const onOverview = $derived(tab === 'overview' || !tabs.some((t) => t.key === tab))
  // A follower (source.from_app): its builds are that app's.
  const follows = $derived(app?.source?.from_app ?? '')
  const followers = $derived(fleet.apps.filter((a) => a.from_app === id))
  // Six tabs, some with pages of their own (a second row); every page keeps
  // its address (#/apps/<id>/<page>).
  const page = (key, label, icon) => ({ key, label, icon, href: key === 'overview' ? href.app(id) : href.app(id, key) })
  const groups = $derived([
    { label: 'Overview', icon: 'grid', pages: [page('overview', 'Status', 'grid'), page('diagnose', 'Diagnose', 'activity')] },
    { label: 'Deploys', icon: 'rollout', pages: [
      page('deploys', 'History', 'rollout'),
      hasSource && page('builds', 'Builds', 'hammer'),
      app?.release?.length && page('release', 'Release command', 'terminal'),
      page('activity', 'Activity', 'activity'),
    ].filter(Boolean) },
    { label: 'Logs', icon: 'logs', pages: [
      page('logs', 'Logs', 'logs'),
      (sys.info?.features?.logs !== false || sys.info?.features?.traces === true) && page('errors', 'Errors', 'alert'),
    ].filter(Boolean) },
    { label: 'Metrics', icon: 'chart', pages: [
      page('metrics', 'Usage', 'chart'),
      app?.services?.some((s) => s.domains?.length) && page('traffic', 'Traffic', 'globe'),
      page('profiles', 'Profiles', 'cpu'),
    ].filter(Boolean) },
    { label: 'Run', icon: 'play', pages: [
      page('runs', 'One-off runs', 'play'),
      can.deploy(id) && page('shell', 'Shell', 'terminal'),
      app?.cron?.length && page('cron', 'Cron', 'clock'),
    ].filter(Boolean) },
    { label: 'Settings', icon: 'settings', pages: [
      page('config', 'Settings', 'settings'),
      app?.image && page('security', 'Security', 'shieldCheck'),
      app?.backup && page('backups', 'Backups', 'shield'),
    ].filter(Boolean) },
  ])
  const tabs = $derived(groups.flatMap((g) => g.pages))

  // Size and domains are changed in place (QuickEdit).
  let quick = $state(null)
  const quickDomains = (s) => can.deploy(id) && s.port > 0 && !s.tcp_port && !s.udp_port

  // ---- builds ----
  let builds = $state([])
  let openBuild = $state(null)
  let buildLog = $state([])
  let busy = $state(false)
  let provBuild = $state(null) // the build whose provenance dialog is open
  const loadBuilds = () => api.builds(id).then((b) => (builds = b)).catch(() => {})
  $effect(() => {
    if (!hasSource) return
    loadBuilds()
    const t = setInterval(() => !document.hidden && loadBuilds(), 4000)
    return () => clearInterval(t)
  })
  // Open the newest build when the tab opens, e.g. right after saving a git app.
  $effect(() => { if (tab === 'builds' && !openBuild && builds.length) openBuild = builds[0].id })
  // A queued build has no log yet: wait, and start streaming once it runs.
  const openQueued = $derived(builds.find((b) => b.id === openBuild)?.status === 'queued')
  const openWaits = $derived(openQueued ? builds.find((b) => b.id === openBuild)?.reason : '')
  // A push skipped by the watch paths has no log: its reason and files instead.
  const openSkipped = $derived(builds.find((b) => b.id === openBuild && b.status === 'skipped'))
  // A failed build: why, above its log (BuildExplain).
  const openFailed = $derived(builds.some((b) => b.id === openBuild && b.status === 'failed'))
  // A build whose secret scan found credentials: the findings, above its log.
  const openSecrets = $derived(builds.some((b) => b.id === openBuild && b.secrets && (b.secrets.findings > 0 || b.secrets.status === 'blocked')))
  $effect(() => {
    const b = openBuild
    if (!b) return
    if (openQueued) { buildLog = [openWaits ? `The build is ${openWaits}.` : 'Waiting for the build to start…']; return }
    if (openSkipped) { buildLog = [`Push of ${openSkipped.ref} not built: ${openSkipped.reason}`, ...(openSkipped.files?.length ? ['', 'Changed files:', ...openSkipped.files.map((f) => '  ' + f)] : [])]; return }
    const c = new AbortController()
    buildLog = []
    api.buildLogs(id, b, c.signal).then((r) => streamLines(r, (ls) => buildLog.push(...ls))).catch((e) => { if (!c.signal.aborted) buildLog.push(e.message) })
    return () => c.abort()
  })
  let buildOpen = $state(false)
  let buildRef = $state('')
  let buildFresh = $state(false)
  let secretShown = $state(false)
  async function build(e) {
    e?.preventDefault()
    busy = true
    try {
      const r = await api.build(id, buildRef.trim(), buildFresh)
      toast('Build started'); buildOpen = false; buildRef = ''; buildFresh = false; nudge++
      await loadBuilds()
      openBuild = r?.build_id ?? openBuild
      go(href.app(id, 'builds'))
    } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
  let deployB = $state(null) // build waiting for confirmation
  let deployOpen = $state(false)
  // What deploying that build changes: the deploy record that ran it
  // compared with the current one (none recorded: nothing shown).
  let deployDiff = $state(null)
  $effect(() => {
    const b = deployB
    deployDiff = null
    if (!deployOpen || !b) return
    api.appDeploys(id).then((ds) => {
      const cur = ds.find((d) => d.current) ?? ds[0]
      const to = ds.find((d) => d.build === b.id)
      if (cur && to && cur.seq !== to.seq) return api.deployDiff(id, cur.seq, to.seq).then((r) => { if (deployB === b) deployDiff = r })
    }).catch(() => {})
  })
  async function deploy(b) {
    busy = true
    try { await api.deploy(id, b.id); toast(`Deploying build #${b.id}`); deployOpen = false; nudge++; loadBuilds(); refresh() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // Sleeping services (sleep_after): wake one now, or put it to sleep.
  async function setSleep(s, sleep) {
    busy = true
    try {
      if (sleep) await api.sleepApp(id, s.name); else await api.wakeApp(id, s.name)
      toast(sleep ? `${s.name} is asleep: the next request wakes it` : `Waking ${s.name}`)
      reload()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // Pause the whole app (every service to 0, the maintenance page) or resume it.
  async function setPaused(on) {
    busy = true
    try {
      const r = on ? await api.pauseApp(id, pauseCron) : await api.resumeApp(id)
      offerUndo(id, r, on ? `${app.name} paused: its domains show the maintenance page` : `Resuming ${app.name}`, () => { nudge++; reload(); refresh() })
      pauseOpen = false
      nudge++; reload(); refresh()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // Restart in place: the running instances' tasks, no new deployment.
  async function restart() {
    if (!confirm(`Restart every running instance of ${app.name} in place? They restart at once (a short interruption); Redeploy rolls them one by one.`)) return
    busy = true
    try {
      const r = await api.restartApp(id)
      toast(`Restarted ${r.restarted} instance(s) of ${app.name}`)
      reload()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // Redeploy: the same spec with a new "restarted" time, so Nomad replaces
  // every instance like a deploy (the command palette's Redeploy too).
  let redeployOpen = $state(false)
  async function redeploy() {
    busy = true
    try {
      await api.patchApp(id, { restarted: new Date().toISOString() })
      toast(`Redeploying ${app.name}`)
      redeployOpen = false
      nudge++; reload(); refresh()
    } catch (e) { toast(e.message, e.held ? 'ok' : 'bad', e.held ? 6000 : undefined); if (e.held) redeployOpen = false } finally { busy = false }
  }
  // The app's definition as a JSON file, as on the Settings tab.
  function exportJSON() {
    const url = URL.createObjectURL(new Blob([JSON.stringify(app, null, 2) + '\n'], { type: 'application/json' }))
    const a = Object.assign(document.createElement('a'), { href: url, download: `${app.name}.json` })
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  // The header's "⋯" menu: everything but Open and the primary action.
  const menu = $derived(app ? [
    can.deploy(id) && { label: 'Edit settings', icon: 'settings', href: href.editApp(id) },
    can.deploy(id) && undo?.available && { label: 'Undo last change', icon: 'undo', title: 'Put back what the last deploy replaced', disabled: busy, onclick: () => (undoOpen = true) },
    can.deploy(id) && hasSource && !follows && !app.paused && { label: 'Redeploy without a build', icon: 'rotate', title: 'Replace every instance with the current image', onclick: () => (redeployOpen = true) },
    can.deploy(id) && !app.paused && { label: 'Restart in place', icon: 'rotate', title: 'Restart the running instances in place (no new deployment)', disabled: busy, onclick: restart },
    can.deploy(id) && !app.paused && { label: 'Pause…', icon: 'pause', title: 'Scale every service to 0 until resumed', onclick: () => (pauseOpen = true) },
    { label: 'Diagnose', icon: 'activity', title: 'One checklist of what is wrong and what to do', href: href.app(id, 'diagnose') },
    { separator: true },
    can.deploy(id) && { label: 'Clone…', icon: 'copy', title: 'Copy this app into another environment or project', onclick: () => (cloneOpen = true) },
    { label: 'Save as template…', icon: 'template', title: 'Make a template of this app and its databases', onclick: () => (templateOpen = true) },
    can.deploy(id) && { label: 'Show as code…', icon: 'code', dialog: true, title: 'flotila.yaml, CLI, curl and Terraform for this app', onclick: () => (codeOpen = true) },
    { label: 'Export definition (JSON)', icon: 'download', onclick: exportJSON },
  ] : [])
  const pausedCounts = $derived(Object.entries(app?.paused_counts ?? {}).map(([s, n]) => `${s} ${n}`).join(', '))
  // The maintenance page of a service (edge only: instances keep running).
  // Visitors see it at once, so turning it on asks first.
  let maintOpen = $state(false)
  let maintOf = $state(null)
  async function setMaint(s, on) {
    busy = true
    try {
      await api.patchApp(id, { services: { [s.name]: { maintenance: { enabled: on } } } })
      toast(on ? `Maintenance on for ${s.name}: the edge shows the maintenance page` : `Maintenance off for ${s.name}`)
      maintOpen = false
      reload()
    } catch (e) { toast(e.message, e.held ? 'ok' : 'bad', e.held ? 6000 : undefined); if (e.held) maintOpen = false } finally { busy = false }
  }
  const shortRef = (r) => (/^[0-9a-f]{40}$/.test(r ?? '') ? r.slice(0, 7) : r)
  const bstat = {
    succeeded: ['text-ok', 'check', 'Succeeded'], failed: ['text-bad', 'x', 'Failed'],
    running: ['text-info', 'rotate', 'Running'], queued: ['text-faint', 'pause', 'Queued'],
    skipped: ['text-faint', 'skip', 'Skipped'],
  }
</script>

{#if error && !detail}
  <ErrorState {error} retry={reload} what="the app" />
{:else}
  {#if error}<ErrorState {error} retry={reload} what="the app" compact class="mb-4" />{/if}
  <!-- On a phone the wrappers step aside (contents) so the actions can stay
       in view under the top bar while the page scrolls. -->
  <div class="animate-rise max-sm:contents">
    <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
      <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{sum?.project ?? ids.project}</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{sum?.environment ?? ids.environment}</a><Icon name="chevron" class="size-3 text-faint" />
      <span aria-current="page" class="text-ink">{sum?.name ?? ids.name}</span>
    </nav>
    <div class="mt-3 flex flex-wrap items-start justify-between gap-4 max-sm:contents">
      <div class="flex min-w-0 items-center gap-4 max-sm:mt-3">
        <span class="flex size-12 shrink-0 items-center justify-center rounded-2xl border border-line bg-surface text-accent shadow-card"><Icon name="box" class="size-6" /></span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-3">
            <h1 class="text-[26px] font-semibold leading-tight tracking-tight">{sum?.name ?? ids.name}</h1>
            <HelpLink key="page.app" />
            {#if sum}<Health health={appHealth(sum)} size="lg" />{/if}
            <PinButton type="app" {id} title={sum?.name ?? ids.name} label="app {sum?.name ?? ids.name}" />
          </div>
          <p class="mono mt-1 flex items-center gap-1 truncate text-[12.5px] text-faint">{sum?.image || app?.image || 'awaiting first build'}</p>
          <Labels labels={app?.labels ?? sum?.labels} class="mt-2" />
        </div>
      </div>
      <!-- One primary action (#606): Deploy for a git app (a new build),
           Redeploy for an image, Resume while paused; the rest in "⋯". -->
      <div class="flex flex-wrap items-center gap-2 max-sm:sticky max-sm:top-14 max-sm:z-10 max-sm:-mx-4 max-sm:mt-3 max-sm:bg-bg/90 max-sm:px-4 max-sm:py-2 max-sm:backdrop-blur-xl">
        {#each (sum?.domains ?? []).slice(0, 1) as d}
          <a class="btn-outline" href="https://{d}" target="_blank" rel="noopener"><Icon name="external" class="size-3.5" />Open</a>
        {/each}
        {#if app && can.deploy(id)}
          {#if app.paused}<button type="button" class="btn-primary" disabled={busy} title="Start its services with the counts they had" onclick={() => setPaused(false)}><Icon name="play" class="size-3.5" />Resume</button>
          {:else if hasSource && !follows}<button type="button" class="btn-primary" disabled={busy} title="Build the branch's newest commit and deploy it" onclick={() => (buildOpen = true)}><Icon name="hammer" class="size-3.5" />Deploy</button>
          {:else}<button type="button" class="btn-primary" disabled={busy} title="Replace every instance one by one, with the same image and settings" onclick={() => (redeployOpen = true)}><Icon name="rotate" class="size-3.5" />Redeploy</button>{/if}
        {/if}
        {#if app}<ActionMenu label="More actions for {app.name}" items={menu} />{/if}
      </div>
    </div>
  </div>

  <!-- The summary first, above the banners, so the first screen says where
       the app lives, whether it runs, its last deploy and its databases. -->
  {#if onOverview}
    {#key id}<DeployProgress {id} {app} {nudge} unwell={!!sum && appHealth(sum) === 'down'} bind:showing={progressExplains} onchange={() => { reload(); refresh() }} />{/key}
    <Announce text={builds[0] ? `Build #${builds[0].id} ${(bstat[builds[0].status]?.[2] ?? builds[0].status).toLowerCase()}.` : ''} />
    <AppSummary {id} {app} {sum} envKeys={detail?.env_keys ?? []} serviceEnvKeys={detail?.service_env_keys ?? {}} class="mt-5" />
  {/if}

  {#if onOverview}{#key id}<TemplateUpdate {id} onchange={reload} class="mt-5" />{/key}{/if}

  {#each updates as u (u.watch)}
    <div class="mt-5 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-info/30 bg-info/[.06] px-4 py-2.5 text-[13px]">
      <span class="text-info"><Icon name="eye" class="size-4" /></span>
      <span class="min-w-0 flex-1">Newer image: <span class="mono font-medium">{withTag(u.image, u.newest)}</span>
        <span class="text-muted">(watch <a class="text-accent hover:underline" href={href.watch(u.watch)}>{u.watch}</a>)</span></span>
      {#if u.status === 'rollout' && u.rollout}<a class="inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline" href={href.rollout(u.rollout)}><Icon name="rollout" class="size-3" />rolling out</a>
      {:else if can.deploy(id)}<a class="btn-outline h-7 px-2.5 text-[12.5px]" href={href.editApp(id)}>Edit image</a>{/if}
    </div>
  {/each}

  {#if app?.paused}
    <div role="status" class="mt-5 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-warn/30 bg-warn/[.06] px-4 py-2.5 text-[13px]">
      <span class="text-warn"><Icon name="pause" class="size-4" /></span>
      <span class="min-w-0 flex-1">Paused {ago(app.paused.at)}{#if app.paused.origin === 'schedule'}{' '}by the <a class="underline" href={href.project(app.project, 'general', 'schedules')}>environment's schedule</a>{#if app.paused.by && !app.paused.by.startsWith('schedule:')}{' '}(applied by <span class="font-medium">{app.paused.by}</span>){/if}{:else if app.paused.by}{' '}by <span class="font-medium">{app.paused.by}</span>{/if}: no instance runs and its domains show the maintenance page.
        {#if pausedCounts}<span class="text-muted">Resume starts {pausedCounts}.</span>{/if}
        {#if app.paused.cron?.length}<span class="text-muted">Cron suspended: <span class="mono">{app.paused.cron.join(', ')}</span>.</span>{/if}</span>
      {#if can.deploy(id)}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={() => setPaused(false)}>Resume</button>{/if}
    </div>
  {/if}

  {#if sum && ['degraded', 'down', 'stopped'].includes(appHealth(sum)) && tab !== 'diagnose' && !(progressExplains && onOverview)}
    <div role="status" class="mt-5 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-bad/30 bg-bad/[.05] px-4 py-2.5 text-[13px]">
      <span class="text-bad"><Icon name="activity" class="size-4" /></span>
      <span class="min-w-0 flex-1">{appHealth(sum) === 'degraded' ? sum.running >= sum.count ? 'Some instances do not pass their health check.' : 'Some instances do not run.' : 'No instance runs.'} Diagnose checks everything at once and says what to do.</span>
      <a class="btn-outline h-7 px-2.5 text-[12.5px]" href={href.app(id, 'diagnose')}>Diagnose</a>
    </div>
  {/if}

  {#if !(progressExplains && onOverview)}{#key id}<DeployProblem {id} />{/key}{/if}
  <FreezeBanner {id} />
  <ArchivedBanner project={id.split('--')[0]} />
  <PendingChanges {id} />

  {#if app?.services?.some((s) => s.verify)}
    {#key id}<Verification {id} />{/key}
  {/if}

  {#if app?.services?.some((s) => s.deploy?.strategy === 'canary' || s.deploy?.strategy === 'blue_green')}
    {#key id}<Canary {id} onchange={reload} />{/key}
  {/if}

  {#if note}
    <div role="status" class="animate-rise mt-5 flex items-start gap-3 rounded-xl border border-accent/40 bg-accent/[.05] px-4 py-3 text-[13.5px]">
      <span class="mt-0.5 text-accent"><Icon name="rocket" class="size-4" /></span>
      <p class="min-w-0 flex-1"><span class="font-medium">Next:</span>
        {#each linkify(note) as part}{#if part.url}<a href={part.url} target="_blank" rel="noopener noreferrer" class="text-accent hover:underline">{part.url}</a>{:else}{part.text}{/if}{/each}</p>
      <button type="button" class="btn-ghost -my-1 size-7 px-0" aria-label="Dismiss" onclick={() => (note = '')}><Icon name="x" class="size-3.5" /></button>
    </div>
  {/if}

  <div class="mt-5 empty:hidden"><PreviewData {id} kind="apps" /></div>

  <div class="mt-6"><Tabs {groups} active={onOverview ? 'overview' : tab} /></div>

  <div class="mt-6">
    {#if tab === 'logs'}
      {@const sid = splitId(id)}
      <p class="mb-2 text-[12.5px] text-muted">Live output of the running instances, and what the last failed ones wrote. Older lines, all instances and search: <a class="text-accent hover:underline" href={href.logs({ project: sid.project, environment: sid.environment, app: sid.name })}>central logs</a>.</p>
      <Logs kind="apps" {id} {allocs} />
    {:else if tab === 'diagnose'}
      {#key id}<AppDiagnose {id} />{/key}
    {:else if tab === 'metrics'}
      <section aria-labelledby="h-m">
        <h2 id="h-m" class="mb-3 text-[15px] font-semibold">Performance</h2>
        <Metrics kind="apps" {id} />
      </section>

      {#if (detail?.app?.services ?? []).some((s) => s.slo)}<div class="mt-8"><SLOCard {id} /></div>{/if}

      <section class="mt-8" aria-labelledby="h-hist">
        <h2 id="h-hist" class="mb-1 text-[15px] font-semibold">History</h2>
        <History kind="apps" {id} />
      </section>

      <section class="mt-8" aria-labelledby="h-cm">
        <h2 id="h-cm" class="mb-1 text-[15px] font-semibold">Custom metrics</h2>
        <AppMetrics {id} services={detail?.app?.services ?? []} />
      </section>

      <div class="mt-8"><Rightsizing {id} onchange={reload} /></div>
    {:else if tab === 'cron'}
      <Cron {id} />
    {:else if tab === 'release'}
      <Release {id} />
    {:else if tab === 'security' && app?.image}
      <AppSecurity {id} project={app.project} onchange={reload} />
      <Vulnerabilities {id} />
      <AppLicenses {id} project={app.project} />
    {:else if tab === 'traffic'}
      <Traffic {id} services={app?.services ?? []} />
    {:else if tab === 'profiles'}
      <Profiles {id} services={app?.services ?? []} />
    {:else if tab === 'deploys'}
      <Deploys {id} />
    {:else if tab === 'activity'}
      <Activity {id} />
    {:else if tab === 'errors'}
      <AppErrors {id} />
    {:else if tab === 'runs'}
      <Runs {id} hasImage={!!app?.image} />
    {:else if tab === 'shell' && can.deploy(id)}
      <Shell kind="apps" {id} {allocs} />
      {#if app?.services?.some((s) => s.port > 0)}
        {@const ported = app.services.filter((s) => s.port > 0)}
        <div class="card mt-4 p-4 text-[12.5px]">
          <p class="font-medium">Reach a service from your machine</p>
          <p class="mt-0.5 text-muted">A local port tunnelled through flotila to one instance, for a debugger or a request that skips the edge (<a class="text-accent hover:underline" href="https://flotila.dev/guide/cli#proxy" target="_blank" rel="noopener">CLI guide</a>):</p>
          {#each ported as sv (sv.name)}
            {@const cmd = `flotila proxy ${id.replaceAll('--', '/')}${ported.length > 1 ? '/' + sv.name : ''}`}
            <p class="mono mt-1.5 flex items-center gap-1 break-all">{cmd}<Copy text={cmd} label="Copy command" /><span class="ml-2 font-sans text-faint">→ 127.0.0.1:8080, port {sv.port} of {sv.name}</span></p>
          {/each}
        </div>
      {/if}
    {:else if tab === 'backups' && app?.backup}
      <Backups o={{ kind: 'apps', id, name: app.name, backup: app.backup, editHref: href.editApp(id), showNode: app.backup.kind === 'volume', restoring: app.restoring,
        summary: app.backup.kind === 'volumes' ? 'Service volumes via restic' : app.backup.kind === 'volume' ? 'Host directory via restic' : 'External Postgres via pg_dump',
        target: app.backup.kind === 'volume' ? 'the backed-up host path' : 'the backed-up database',
        warn: app.backup.kind === 'volumes'
          ? 'The service stops, its volumes are replaced with the snapshot (files that are not in it are deleted), and it starts again when the restore ends.'
          : app.backup.kind === 'volume'
          ? 'Files are written back to the host path on the node the backup ran on; files that are not in the backup are deleted. The app keeps running: restart it afterwards if it caches data.'
          : 'Tables in the backup are dropped and re-created in the database the backup reads from; current data in them is replaced.' }} />
      {#if app.backup.kind === 'volumes'}
        <div class="mt-6"><RestoreDrills {id} kind="apps" hasBackup /></div>
      {/if}
    {:else if tab === 'builds' && hasSource}
      {#if follows}
        <p class="mb-3 flex items-start gap-2 rounded-lg bg-surface-2 px-3.5 py-3 text-[13px] text-muted"><Icon name="layers" class="mt-0.5 size-4 shrink-0" /><span>The builds of <a class="mono text-accent hover:underline" href={href.app(follows, 'builds')}>{follows.replaceAll('--', '/')}</a>: each successful one is deployed here too (this environment's freezes and approvals apply). Deploy an older one to roll back.</span></p>
      {:else if followers.length}
        <p class="mb-3 flex items-start gap-2 rounded-lg bg-surface-2 px-3.5 py-3 text-[13px] text-muted"><Icon name="layers" class="mt-0.5 size-4 shrink-0" /><span>Each successful build is also deployed to {#each followers as f, i (f.id)}<a class="mono text-accent hover:underline" href={href.app(f.id)}>{f.environment}/{f.name}</a>{i < followers.length - 1 ? ', ' : ''}{/each} (they deploy this app's builds).</span></p>
      {/if}
      {#if !follows && isSSHRepo(app?.source?.repo ?? '')}<DeployKey {id} class="mb-4" />{/if}
      <div class="grid gap-4 lg:grid-cols-[minmax(0,420px)_minmax(0,1fr)]">
        <ol class="card divide-y divide-line overflow-hidden">
          {#each builds as b (b.id)}
            {@const s = bstat[b.status] ?? ['text-faint', 'pause', b.status]}
            <li>
              <div class="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 {openBuild === b.id ? 'bg-surface-2' : ''}">
                <button type="button" class="flex min-w-0 flex-[1_1_15rem] items-center gap-3 text-left" onclick={() => (openBuild = openBuild === b.id ? null : b.id)} aria-expanded={openBuild === b.id}>
                  <span class="flex size-8 shrink-0 items-center justify-center rounded-full border border-line bg-surface {s[0]}"><Icon name={s[1]} class="size-3.5 {b.status === 'running' ? 'animate-spin' : ''}" /></span>
                  <span class="min-w-0 flex-1">
                    <span class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13.5px] font-medium"><span class="whitespace-nowrap">#{b.id}</span> {#if b.ref?.startsWith('upload:')}<span class="chip" title="Uploaded with flotila deploy -dir ({b.ref.slice(7)})"><Icon name="upload" class="size-3" />local upload</span>{:else}<span class="chip min-w-0 max-w-full" title={b.ref}><Icon name="branch" class="size-3 shrink-0" /><span class="truncate">{shortRef(b.ref)}</span></span>{/if}
                      {#if b.deployed}<span class="rounded-md bg-accent/15 px-1.5 py-0.5 text-[11px] font-semibold text-accent">live</span>
                        <a class="text-[11px] font-normal text-muted hover:text-accent" href={api.sbomURL(id, b.id)} download title="The image's packages as CycloneDX (from image scanning)">SBOM</a>{/if}</span>
                    <span class="block truncate text-[11.5px] text-faint" title={b.image}>{b.status === 'queued' && b.reason ? b.reason : s[2]}{#if b.started}{' '}· {ago(b.started)}{/if}{#if b.by}{' '}by {b.by}{/if}</span>
                    {#if b.cache === 'fresh'}<span class="block text-[11.5px] text-faint">Rebuilt without the cache</span>{/if}
                    {#if b.error}<span class="block text-[11.5px] text-bad" title={b.error}>Not deployed: {b.error}</span>{/if}
                    {#if b.status === 'skipped'}<span class="block text-[11.5px] text-faint" title={b.reason}>Skipped: no change under the watch paths</span>{/if}
                  </span>
                </button>
                <div class="ml-auto flex items-center gap-2 empty:hidden">
                {#if b.secrets && (b.secrets.findings > 0 || b.secrets.status === 'blocked')}
                  <button type="button" class="chip h-7 text-bad" onclick={() => (openBuild = b.id)}
                    title="The secret scan found credentials in the repository" aria-label="Secrets found in build #{b.id}"><Icon name="key" class="size-3" />{b.secrets.findings} {b.secrets.findings === 1 ? 'secret' : 'secrets'}</button>
                {/if}
                {#if b.provenance}
                  <button type="button" class="chip h-7 {b.provenance === 'signed' ? 'text-ok' : b.provenance === 'failed' ? 'text-bad' : 'text-muted'}" onclick={() => (provBuild = b.id)}
                    title="SLSA build provenance attached to the image: {b.provenance}" aria-label="Provenance of build #{b.id} ({b.provenance})"><Icon name="shield" class="size-3" />{b.provenance === 'signed' ? 'Provenance' : b.provenance === 'failed' ? 'No provenance' : 'Unsigned'}</button>
                {/if}
                {#if b.status === 'succeeded' && !b.deployed && can.deploy(id)}
                  <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => { deployB = b; deployOpen = true }}><Icon name="rotate" class="size-3" />Deploy</button>
                {/if}
                </div>
              </div>
            </li>
          {:else}
            <li class="px-4 py-8 text-center text-[13px] text-faint">No builds yet.</li>
          {/each}
          {#if !follows}<li class="px-4 py-2.5 text-[12px] text-muted">Build what you have locally, without a push: <span class="mono">flotila deploy -dir .</span>, or <span class="mono">-watch</span> to deploy again after every change (<a class="text-accent hover:underline" href="https://flotila.dev/guide/cli#deploy-and-roll-back" target="_blank" rel="noopener">CLI</a>)</li>{/if}
        </ol>
        <div class="card overflow-hidden">
          <div class="border-b border-line px-4 py-2.5 text-[13px] font-medium">{openBuild ? (openSkipped ? `Push #${openBuild} (skipped)` : `Build #${openBuild} log`) : 'Select a build to see its log'}</div>
          {#if openFailed}<BuildExplain {id} build={openBuild} />{/if}
          {#if openSecrets}<SecretFindings {id} build={openBuild} />{/if}
          <pre class="mono h-[55vh] overflow-auto bg-[#07090d] p-4 text-[12.5px] leading-[1.6] text-[#c9d3df]">{buildLog.join('\n')}</pre>
          {#if openBuild && !openSkipped}<CommentThread kind="build" tid="{follows || id}:{openBuild}" class="border-t border-line px-4 py-3" />{/if}
        </div>
      </div>
      <BaseImages {id} class="mt-4" />
      {#if !follows}<BuildImages {id} class="mt-4" />{/if}
      <BuildProvenance {id} bind:build={provBuild} />
    {:else if tab === 'config'}
      {#if app}
        <div class="grid gap-4 lg:grid-cols-2">
          <section class="card p-5">
            <div class="flex items-start gap-2">
              <h2 class="mr-auto text-[14px] font-semibold">Source</h2>
              {#if can.deploy(id)}<a class="-mt-1 inline-flex h-7 items-center px-1 text-[12px] text-accent hover:underline" href={href.editApp(id, 'source')} aria-label="Edit the source">Edit</a>{/if}
            </div>
            <dl class="mt-3 space-y-2 text-[13px]">
              <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Image</dt><dd class="mono min-w-0 break-all">{app.image || '—'}</dd></div>
              {#if app.signature?.image === app.image}
                <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Signature</dt><dd class="min-w-0 text-[12.5px]"><span class="text-ok"><Icon name="shield" class="mr-1 inline size-3.5" />signed by <span class="mono">{app.signature.key}</span></span> <span class="text-faint">· runs pinned to</span> <span class="mono break-all">{app.signature.digest}</span>{#if app.signature.provenance}<span class="block text-[12px] text-muted">SLSA provenance signed by <span class="mono">{app.signature.provenance.key}</span>{#if app.signature.provenance.commit}: commit <span class="mono">{app.signature.provenance.commit.slice(0, 12)}</span>{/if}</span>{/if}</dd></div>
              {/if}
              {#if follows}
                <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Builds of</dt><dd class="min-w-0"><a class="mono text-accent hover:underline" href={href.app(follows)}>{follows.replaceAll('--', '/')}</a> <span class="block text-[12px] text-faint">Each successful build of that app is deployed here too.</span></dd></div>
              {:else if app.source}
                <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Repository</dt><dd class="mono min-w-0 break-all">{app.source.repo}{#if app.source.github}<a class="ml-2 font-sans text-[12px] text-accent hover:underline" href="{app.source.repo}/deployments/{encodeURIComponent(app.environment)}" target="_blank" rel="noopener">deployments on GitHub<Icon name="external" class="ml-0.5 inline size-3" /></a>{/if}</dd></div>
                <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Branch</dt><dd class="mono">{app.source.ref || 'main'}</dd></div>
                {#if app.source.watch_paths?.length}
                  <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Watch paths</dt><dd class="mono min-w-0 break-all">{app.source.watch_paths.join(', ')} <span class="block font-sans text-[12px] text-faint">Pushes that change nothing here do not build.</span></dd></div>
                {/if}
                <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Builder</dt><dd class="mono">{#if app.source.builder === 'railpack'}Railpack{:else}{app.source.builder === 'dockerfile' ? '' : 'auto: '}{app.source.dockerfile || 'Dockerfile'}{#if app.source.builder !== 'dockerfile'}{' '}<span class="text-faint">or</span> Railpack{/if}{/if}{#if app.source.context}{' '}<span class="text-faint">in</span> {app.source.context}{/if}</dd></div>
                {#if app.source.config_path}
                  {@const rc = app.repo_config}
                  <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">Config file</dt><dd class="min-w-0">
                    <span class="mono">{app.source.config_path}</span>
                    {#if !rc}<span class="block text-[12px] text-faint">Applied with the next build.</span>
                    {:else if rc.error}<span class="block text-[12px] text-bad">Build #{rc.build}: {rc.error}</span>
                    {:else if rc.none}<span class="block text-[12px] text-faint">Not in build #{rc.build}: nothing applied.</span>
                    {:else}<span class="block text-[12px] text-faint">From build #{rc.build}: {rc.managed?.join(', ') || 'nothing'}</span>{/if}
                    {#if rc?.missing?.length}<span class="block text-[12px] text-warn">Declared without a value here: <span class="mono">{rc.missing.join(', ')}</span></span>{/if}
                  </dd></div>
                {/if}
                <div class="flex items-center gap-3"><dt class="w-28 shrink-0 text-muted">Webhook</dt><dd class="mono flex min-w-0 items-center gap-1 break-all">{location.origin}{detail.webhook_url_path}<Copy text={location.origin + detail.webhook_url_path} label="Copy webhook URL" /></dd></div>
                {#if detail.webhook_secret}
                  <div class="flex items-center gap-3"><dt class="w-28 shrink-0 text-muted">Secret</dt>
                    <dd class="mono flex min-w-0 items-center gap-1 break-all">{secretShown ? detail.webhook_secret : '••••••••••••••••'}
                      <button type="button" class="btn-ghost h-7 px-2" onclick={() => (secretShown = !secretShown)} aria-pressed={secretShown} aria-label={secretShown ? 'Hide secret' : 'Show secret'}><Icon name="eye" class="size-3.5" /></button>
                      <Copy text={detail.webhook_secret} label="Copy webhook secret" /></dd></div>
                  <p class="text-[12px] leading-snug text-faint">GitHub: content type <span class="mono">application/json</span>, push events (and pull requests, if the project has previews). GitLab: put the secret in “Secret token”. Pushes to <span class="mono">{app.source.ref || 'main'}</span> build the pushed commit; other refs are ignored.</p>
                {/if}
              {/if}
            </dl>
            <div class="mt-5 flex items-start gap-2 border-t border-line pt-4">
              <h2 class="mr-auto text-[14px] font-semibold">Services</h2>
              {#if can.deploy(id)}<a class="-mt-1 inline-flex h-7 items-center px-1 text-[12px] text-accent hover:underline" href={href.editApp(id, 'services')} aria-label="Edit the services">Edit</a>{/if}
            </div>
            <dl class="mt-3 space-y-2 text-[13px]">
              {#each app.services as s (s.name)}
                <div class="flex gap-3"><dt class="mono w-28 shrink-0 truncate text-muted">{s.name}</dt><dd class="min-w-0">{s.port ? `port ${s.port}` : 'no port'}{' '}· {s.cpu} MHz, {s.memory_mb} MB
                  {#if s.domains?.length}<span class="mono block break-all text-[12.5px] text-muted">{s.domains.join(', ')}</span>{/if}</dd></div>
              {/each}
            </dl>
            {#if can.deploy(id)}<p class="mt-2 text-[12px] text-faint">Ports, domains, health checks, sizes, volumes and commands.</p>{/if}
          </section>
          <section class="card p-5">
            <div class="flex items-start gap-2">
              <h2 class="mr-auto text-[14px] font-semibold">Environment variables</h2>
              {#if can.deploy(id)}<button type="button" class="btn-ghost -mt-1 h-7 px-2 text-[12px]" onclick={() => { envImportService = ''; envImportOpen = true }}><Icon name="upload" class="size-3" />Import .env</button>
                <a class="-mt-1 inline-flex h-7 items-center px-1 text-[12px] text-accent hover:underline" href={href.editApp(id, 'env')} aria-label="Edit the environment variables in the form">Edit</a>{/if}
            </div>
            <p class="mt-1 text-xs text-faint">Values are never returned by the API, only names.{#if can.deploy(id)} Click a name to set a new value; each change redeploys the app.{/if}</p>
            {#if detail.env_schema_problems?.length}
              <div role="status" class="mt-3 rounded-lg border border-warn/40 bg-warn/5 p-3 text-[12.5px]" aria-label="Env schema problems">
                <p class="flex items-center gap-1.5 font-medium text-warn"><Icon name="alert" class="size-3.5" />{detail.env_schema_problems.length} {detail.env_schema_problems.length === 1 ? 'key does' : 'keys do'} not match the env schema</p>
                <ul class="mt-1.5 space-y-1">
                  {#each detail.env_schema_problems as p (p.key + p.detail)}
                    <li><span class="mono">{p.key}</span> <span class="text-warn">{p.problem === 'missing' ? 'required, not set' : p.detail}</span>{#if p.description}<span class="text-muted"> · {p.description}</span>{/if}</li>
                  {/each}
                </ul>
              </div>
            {/if}
            <EnvEdit {id} keys={detail.env_keys ?? []} editable={can.deploy(id)} onchange={reload} />
            {#if app.services.length > 1 || Object.keys(detail.service_env_keys ?? {}).length}
              <div class="mt-4 border-t border-line pt-3">
                <p class="text-[12.5px] font-medium text-muted">Per service <span class="font-normal text-faint">· over the app's variables, for that service only</span></p>
                {#each app.services as sv (sv.name)}
                  {@const keys = detail.service_env_keys?.[sv.name] ?? []}
                  <div class="mt-2.5">
                    <div class="flex items-center gap-2">
                      <span class="mono mr-auto text-[12.5px]">{sv.name}</span>
                      {#if can.deploy(id)}<button type="button" class="btn-ghost h-6 px-2 text-[11.5px]" onclick={() => { envImportService = sv.name; envImportOpen = true }}><Icon name="upload" class="size-3" />Import .env</button>{/if}
                    </div>
                    {#if !keys.length}<p class="mt-1 text-[12px] text-faint">The app's variables only.</p>{/if}
                    {#if keys.length || can.deploy(id)}<EnvEdit {id} {keys} service={sv.name} editable={can.deploy(id)} onchange={reload} />{/if}
                  </div>
                {/each}
              </div>
            {/if}
            {#if can.admin(detail.app.project)}
              <p class="mt-3 text-[12.5px] text-muted"><a class="text-accent hover:underline" href={href.project(detail.app.project, 'env', 'env-matrix') + '?app=' + encodeURIComponent(detail.app.name)}>Compare across environments</a> <span class="text-faint">· which keys are missing or differ in the other environments of {detail.app.project}</span></p>
            {:else}
              <details class="mt-3 text-[12.5px]" bind:open={matrixOpen}>
                <summary class="cursor-pointer text-accent">Compare across environments</summary>
                {#if matrixOpen}<EnvMatrix project={detail.app.project} environments={(fleet.projects.find((x) => x.name === detail.app.project)?.environments ?? []).filter((e) => !/^pr-\d+$/.test(e) && !e.startsWith('br-'))} app={detail.app.name} bare />{/if}
              </details>
            {/if}
            {#if detail.app.env_groups?.length}
              <p class="mt-3 text-[12.5px] text-muted">Env groups: {#each detail.app.env_groups as g, i (g)}<a class="mono text-accent hover:underline" href={href.project(detail.app.project, 'env', 'env-groups')}>{g}</a>{i < detail.app.env_groups.length - 1 ? ', ' : ''}{/each}</p>
            {/if}
            <EnvHistory {id} onchange={reload} />
          </section>
          <div class="lg:col-span-2"><ScheduledDeploys {id} image={app.image ?? ''} git={!!app.source} onchange={reload} /></div>
          {#if !app.source?.upload}
            <div class="lg:col-span-2"><DeployHooks {id} git={!!app.source} {follows} /></div>
          {/if}
          <section class="card overflow-hidden lg:col-span-2" aria-labelledby="h-def">
            <div class="flex items-center justify-between px-5 py-3">
              <h2 id="h-def" class="text-[14px] font-semibold">
                <button type="button" class="flex items-center gap-2 hover:text-accent" aria-expanded={defOpen} onclick={() => (defOpen = !defOpen)}>
                  <Icon name="chevron" class="size-3.5 transition-transform {defOpen ? 'rotate-90' : ''}" />Definition (JSON)</button>
              </h2>
              <Copy text={JSON.stringify(app, null, 2)} />
            </div>
            {#if defOpen}<pre class="mono max-h-[50vh] overflow-auto border-t border-line p-5 text-[12.5px] leading-relaxed">{JSON.stringify(app, null, 2)}</pre>{/if}
          </section>
          {#if can.deploy(id)}
            <div class="lg:col-span-2">
              <DangerZone what="app" name={app.name} dataLabel={app.services.some((s) => s.volumes?.length) ? 'Also delete the data on volumes' : ''}
                trashDays={app.project ? (fleet.projects.find((x) => x.name === app.project)?.trash_days ?? 7) : 0} canSkip={can.admin(id)} canAddons={can.admin(id)} preview={(purge, final) => api.deleteAppImpact(id, purge, final)}
                ondelete={async (purge, final, addons) => { const r = await api.deleteApp(id, purge, final); const gone = []; for (const d of addons) { try { await api.deleteDB(d, purge, final); gone.push(d) } catch (e) { if (!e.held) toast(`Add-on ${splitId(d).name} not deleted: ${e.message}`, 'bad', 10000) } } const what = `App ${app.name}${gone.length ? ` and ${gone.map((d) => splitId(d).name).join(', ')}` : ''}`; if (final || !app.project || (fleet.projects.find((x) => x.name === app.project)?.trash_days ?? 7) === 0) toast(`${what} deleted`); else trashed(app.project, [...gone, id], `${what} moved to the trash`, can.admin(id), refresh); for (const w of r?.warnings ?? []) toast(w, 'bad', 10000); await refresh(); go(href.env(app.project, app.environment)) }} />
            </div>
          {/if}
        </div>
      {/if}
    {:else}
      <div class="grid grid-cols-[minmax(0,1fr)] gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
        <section aria-labelledby="h-svc">
          <h2 id="h-svc" class="mb-3 text-[15px] font-semibold">Services</h2>
          <div class="space-y-4">
            {#each app?.services ?? [] as s (s.name)}
              {@const live = sum?.services.find((x) => x.name === s.name)}
              {@const mine = allocs.filter((a) => a.service === s.name && a.status !== 'complete')}
              <article class="card overflow-hidden">
                <div class="flex flex-wrap items-center gap-3 px-5 py-4">
                  <h3 class="text-[15px] font-semibold">{s.name}</h3>
                  <span class="chip mono">{s.port ? ':' + s.port : 'worker'}</span>
                  {#if s.mode === 'global'}<span class="chip" title="One instance on every eligible node of its pool{live ? `: ${live.running} running on ${live.count} ${live.count === 1 ? 'node' : 'nodes'}` : ''}"><Icon name="server" class="size-3" />every node{live ? ` · ${live.running}/${live.count}` : ''}</span>{/if}
                  {#if s.cpu || s.memory_mb}
                    {#if can.deploy(id)}<button type="button" class="chip hover:text-ink" title="Change the size" aria-label="Change the size of {s.name}: {s.cpu} MHz, {s.memory_mb} MB" onclick={() => (quick = { what: 'size', service: $state.snapshot(s) })}><Icon name="cpu" class="size-3" />{s.cpu ?? '—'} MHz · {s.memory_mb ?? '—'}{s.memory_max_mb ? `–${s.memory_max_mb}` : ''} MB<Icon name="settings" class="size-3 text-faint" /></button>
                    {:else}<span class="chip"><Icon name="cpu" class="size-3" />{s.cpu ?? '—'} MHz · {s.memory_mb ?? '—'}{s.memory_max_mb ? `–${s.memory_max_mb}` : ''} MB</span>{/if}
                  {/if}
                  {#if s.gpu}<span class="chip" title="GPUs per instance">{s.gpu.count}× {s.gpu.vendor ? `${s.gpu.vendor} ` : ''}GPU{s.gpu.model ? ` · ${s.gpu.model}` : ''}</span>{/if}
                  {#if s.auto_size}<span class="chip" title="flotila sets the size within these bounds (Metrics → Right-sizing)">size {autoSizeText(s.auto_size)}</span>{/if}
                  {#if s.disk_mb}<span class="chip" title="Ephemeral disk per instance">disk {s.disk_mb} MB</span>{/if}
                  {#if hardeningLabel(s.container)}<span class="chip" title="Hardening: {hardeningSummary(s.container)}"><Icon name="shield" class="size-3" />{hardeningLabel(s.container)}</span>{/if}
                  {#if containerSummary(s.container)}<span class="chip" title="Container options: {containerSummary(s.container)}"><Icon name="box" class="size-3" />{containerSummary(s.container).split(' · ').slice(0, 2).join(' · ')}</span>{/if}
                  {#if s.shutdown}<span class="chip" title="Graceful shutdown: out of the edge, {s.shutdown.delay ? `wait ${s.shutdown.delay}, ` : ''}{s.shutdown.signal || 'SIGTERM'}, killed after {s.shutdown.timeout || '5s'}"><Icon name="clock" class="size-3" />stop {[s.shutdown.delay ? `+${s.shutdown.delay}` : '', s.shutdown.signal && s.shutdown.signal !== 'SIGTERM' ? s.shutdown.signal : '', s.shutdown.timeout || ''].filter(Boolean).join(' · ') || 'default'}</span>{/if}
                  {#if s.geo}<span class="chip" title="Countries at the edge: {s.geo.allow?.length ? `only ${s.geo.allow.join(', ')}` : `all but ${s.geo.deny.join(', ')}`}; others get 403"><Icon name="globe" class="size-3" />{s.geo.allow?.length ? 'only' : 'not'} {(s.geo.allow?.length ? s.geo.allow : s.geo.deny).join(' ')}</span>{/if}
                  {#if s.client_auth}
                    {@const cs = detail?.client_cas?.[s.name] ?? []}
                    {@const soon = cs.filter((c) => c.days_left < 14)}
                    <span class="chip {soon.length ? '!border-warn/40 !text-warn' : ''}" title="Client certificates (mutual TLS): {s.client_auth.mode === 'verify_if_given' ? 'verified when sent; requests without one reach the app without X-Client-Cert-Subject' : 'required at the edge'}. CAs: {cs.map((c) => `${c.subject} (until ${new Date(c.not_after).toLocaleDateString()})`).join('; ') || '—'}"><Icon name="lock" class="size-3" />mTLS {s.client_auth.mode === 'verify_if_given' ? 'optional' : 'required'}{#if soon.length}{' '}· CA {soon.some((c) => c.days_left < 0) ? 'expired' : 'expires soon'}{/if}</span>
                  {/if}
                  {#if s.cache?.enabled}<span class="chip" title="HTTP cache at the edge: GET responses without cookies kept for their max-age, else {s.cache.ttl || '5m'}{s.cache.exclude?.length ? `; never ${s.cache.exclude.join(', ')}` : ''}. Each deploy starts empty."><Icon name="layers" class="size-3" />cached {s.cache.ttl || '5m'}</span>{/if}
                  {#if app.sleeping?.[s.name]}<span class="chip !border-info/40 !text-info" title="Asleep since {new Date(app.sleeping[s.name]).toLocaleString()}: the next request to its domains wakes it"><Icon name="pause" class="size-3" />asleep {ago(app.sleeping[s.name])}</span>
                  {:else if s.sleep_after}<span class="chip" title="Scales to 0 after {s.sleep_after} without requests"><Icon name="clock" class="size-3" />sleeps after {s.sleep_after}</span>{/if}
                  {#if app.scheduled?.[s.name]}
                    {@const sc = app.scheduled[s.name]}
                    {@const nx = detail?.schedule_next?.[s.name]}
                    {@const what = (e) => (e.count === 0 && !e.max ? 'none' : e.max ? `${e.min}–${e.max}` : `${e.count}`)}
                    <span class="chip" title="Schedule{s.schedule_time_zone ? ` (${s.schedule_time_zone})` : ' (UTC)'}: {sc.cron} → {what(sc)} since {new Date(sc.since).toLocaleString()}{nx ? `; next ${nx.cron} → ${what(nx)} at ${new Date(nx.since).toLocaleString()}` : ''}"><Icon name="clock" class="size-3" />scheduled {what(sc)}{nx ? ` · ${what(nx)} at ${new Date(nx.since).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' })}` : ''}</span>
                  {/if}
                  {#if s.maintenance?.enabled}<span class="chip !border-warn/40 !text-warn" title={s.maintenance.allow_ips?.length ? `Still reachable from ${s.maintenance.allow_ips.join(', ')}` : 'The edge answers with the maintenance page'}><Icon name="alert" class="size-3" />maintenance</span>{/if}
                  <span class="ml-auto flex items-center gap-3">
                    {#if s.sleep_after && can.deploy(id)}
                      <button type="button" class="btn-ghost h-7 text-[12px]" disabled={busy} title={app.sleeping?.[s.name] ? 'Start its instances now' : 'Scale it to 0 now; the next request wakes it'} onclick={() => setSleep(s, !app.sleeping?.[s.name])}>{app.sleeping?.[s.name] ? 'Wake' : 'Sleep now'}</button>
                    {/if}
                    {#if s.domains?.length && !s.tcp_port && !s.udp_port && can.deploy(id)}
                      <button type="button" class="btn-ghost h-7 text-[12px]" disabled={busy} title={s.maintenance?.enabled ? 'Proxy to the app again' : 'The edge shows a maintenance page instead of the app'} onclick={() => { if (s.maintenance?.enabled) setMaint(s, false); else { maintOf = $state.snapshot(s); maintOpen = true } }}>{s.maintenance?.enabled ? 'End maintenance' : 'Maintenance…'}</button>
                    {/if}
                    {#if live}<Pips running={live.running - (live.unhealthy ?? 0)} count={live.count} />{/if}
                    {#if s.autoscale}
                      <span class="chip" title="Set by the Nomad Autoscaler">
                        <Icon name="chart" class="size-3" />autoscaled {s.autoscale.min}–{s.autoscale.max}
                      </span>
                    {:else if can.deploy(id)}<Scale {id} service={s.name} count={s.count ?? live?.count ?? 1} max={s.volumes?.length && !s.concurrent_volumes ? 1 : 100} volumes={s.concurrent_volumes ? '' : (s.volumes ?? []).some((v) => v.from) ? 'from' : s.volumes?.[0] ? s.volumes[0].storage ?? 'node' : ''} onsaved={reload} />{/if}
                  </span>
                </div>
                {#if s.domains?.length || quickDomains(s) || s.command || s.entrypoint || s.volumes?.length || s.files?.length || s.sidecars?.length || s.health_path || s.health || s.redirect_from?.length || s.tcp_port || s.udp_port || s.extra_ports?.length}
                  <div class="flex flex-wrap gap-1.5 px-5 pb-4 text-[12px]">
                    {#each s.domains ?? [] as d}<a href="https://{d}{s.path ?? ''}" target="_blank" rel="noopener" class="chip hover:text-ink" title={s.path ? `Only ${s.path} and below${s.strip_prefix ? ', the prefix stripped' : ''}` : undefined}><Icon name="globe" class="size-3" />{d}{#if s.path}<span class="text-accent">{s.path}</span>{/if}</a>{/each}
                    {#if quickDomains(s)}<button type="button" class="chip hover:text-ink" aria-label="Change the domains of {s.name}" onclick={() => (quick = { what: 'domains', service: $state.snapshot(s) })}><Icon name={s.domains?.length ? 'settings' : 'plus'} class="size-3" />{s.domains?.length ? 'Domains' : 'Add a domain'}</button>{/if}
                    {#if s.tcp_port}<span class="chip mono" title="Plain TCP on every edge node, to port {s.port}"><Icon name="terminal" class="size-3" />edge :{s.tcp_port} → :{s.port}</span>{/if}
                    {#if s.udp_port}<span class="chip mono" title="UDP on every edge node, to port {s.port}"><Icon name="terminal" class="size-3" />edge udp/:{s.udp_port} → :{s.port}</span>{/if}
                    {#each s.extra_ports ?? [] as x}<span class="chip mono" title="Extra port {x.name}: reachable inside the cluster as ${'{{'}{app.name}.{s.name}--{x.name}.HOSTPORT{'}}'}{x.tcp_port || x.udp_port ? ', published at the edge' : ''}"><Icon name="server" class="size-3" />{x.name} :{x.port}{#if x.tcp_port}<span class="text-faint">· edge :{x.tcp_port}</span>{/if}{#if x.udp_port}<span class="text-faint">· edge udp/:{x.udp_port}</span>{/if}</span>{/each}
                    {#each s.redirect_from ?? [] as d}<span class="chip mono" title="Redirects (308) to {s.domains?.[0]}">{d} → {s.domains?.[0]}</span>{/each}
                    {#if s.allow_ips?.length}<span class="chip" title={s.allow_ips.join(', ')}><Icon name="shield" class="size-3" />allow {s.allow_ips.length === 1 ? s.allow_ips[0] : `${s.allow_ips.length} ranges`}</span>{/if}
                    {#if s.basic_auth?.length}<span class="chip" title={s.basic_auth.map((u) => u.user).join(', ')}><Icon name="key" class="size-3" />basic auth · {s.basic_auth.length} {s.basic_auth.length === 1 ? 'user' : 'users'}</span>{/if}
                    {#if s.health}
                      {@const h = s.health}
                      <span class="chip" title="Health check every {h.interval ?? '10s'}, timeout {h.timeout ?? '3s'}{h.failures ? `, restarted after ${h.failures} failures in a row` : ''}"><Icon name="check" class="size-3" />{#if !h.type || h.type === 'http'}<span class="mono">{h.path ?? s.health_path ?? '/'}</span>{:else if h.type === 'command'}<span class="mono">{(h.command ?? []).join(' ')}</span>{:else}{h.type}{h.grpc_service ? ` ${h.grpc_service}` : ''}{/if}{#if h.failures}<span class="text-faint">· restart after {h.failures}</span>{/if}</span>
                    {:else if s.health_path}<span class="chip"><Icon name="check" class="size-3" />{s.health_path}</span>{/if}
                    {#if s.entrypoint}<span class="chip mono" title="Entrypoint">entrypoint: {s.entrypoint.join(' ')}</span>{/if}
                    {#if s.command}<span class="chip mono">{s.command.join(' ')}</span>{/if}
                    {#each s.volumes ?? [] as v}<span class="chip" title={v.from ? `The volume of service ${v.from}, shared: both run on its node` : undefined}><Icon name="db" class="size-3" />{v.name} → <span class="mono">{v.path}</span>{#if v.from}<span class="text-faint">shared from {v.from}</span>{/if}{#if v.read_only}<span class="text-faint">read-only</span>{/if}{#if v.size_gb}<span class="text-faint">up to {v.size_gb} GB</span>{/if}{#if v.storage === 'shared'}<span class="text-faint" title={s.concurrent_volumes ? 'On shared storage: several instances use it at once' : 'On shared storage: not tied to a node'}>shared storage{s.concurrent_volumes ? ', several instances' : ''}</span>{/if}</span>{/each}
                    {#each s.sidecars ?? [] as sc (sc.name)}<span class="chip" title="{sc.lifecycle === 'init' ? 'Init task: runs before the app starts and must exit 0' : sc.lifecycle === 'post_stop' ? 'Runs after the app stops' : 'Sidecar: runs next to the app'} · {sc.image || "the app's image"}{sc.command ? ` · ${sc.command.join(' ')}` : ''} · {sc.cpu ?? 100} MHz · {sc.memory_mb ?? 128} MB{(sc.inherit_env ?? !sc.image) ? ' · the service\'s env' : ''}"><Icon name={sc.lifecycle === 'init' ? 'play' : sc.lifecycle === 'post_stop' ? 'pause' : 'layers'} class="size-3" />{sc.lifecycle === 'init' ? 'init' : sc.lifecycle === 'post_stop' ? 'post stop' : 'sidecar'} <span class="mono">{sc.name}</span></span>{/each}
                    {#each s.files ?? [] as f}<span class="chip" title="Config file{f.secret ? ' (secret)' : ''} · {f.content_sha256 ?? ''}"><Icon name={f.secret ? 'lock' : 'code'} class="size-3" /><span class="mono">{f.path}</span></span>{/each}
                  </div>
                {/if}
                {#if s.autoscale}
                  {@const sc = scaling.find((x) => x.service === s.name)}
                  {@const ev = sc?.events?.[0]}
                  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-5 py-2.5 text-[12px] text-muted">
                    <span>Targets per instance:
                      {[s.autoscale.cpu_percent && `CPU ${s.autoscale.cpu_percent}%`, s.autoscale.memory_percent && `memory ${s.autoscale.memory_percent}%`, s.autoscale.requests_per_second && `${s.autoscale.requests_per_second} requests/s`].filter(Boolean).join(' · ')}</span>
                    {#if s.autoscale.metric}<ScaleMetricNow metric={s.autoscale.metric} now={sc?.metric} loaded={!!sc} />{/if}
                    {#if ev}
                      <span class="min-w-0 truncate {ev.error ? 'text-bad' : ''}" title={ev.message}>
                        {ev.count != null ? `${ev.previous_count} → ${ev.count}` : 'checked'} {ago(new Date(ev.time / 1e6).toISOString())}: {ev.message}
                      </span>
                    {:else}
                      <span class="text-faint">No scaling yet.</span>
                    {/if}
                  </div>
                {/if}
                {#if mine.length}
                  <div class="overflow-x-auto">
                    <table class="w-full border-t border-line text-[12.5px]">
                      <caption class="sr-only">Instances of service {s.name}</caption>
                      <thead><tr class="text-left [&>th]:label [&>th]:px-5 max-sm:[&>th]:px-3 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Instance</th><th scope="col">Node</th><th scope="col">Status</th><th scope="col">Version</th></tr></thead>
                      <tbody class="divide-y divide-line">
                        {#each mine as a (a.id)}
                          <tr>
                            <td class="mono whitespace-nowrap px-5 py-2 max-sm:px-3">{a.id}</td>
                            <td class="mono whitespace-nowrap px-5 py-2 max-sm:px-3 text-muted">{a.node}</td>
                            <td class="px-5 py-2 max-sm:px-3"><span class="flex flex-wrap items-center gap-1.5"><Health health={instanceHealth(a, sum?.updating)} />
                              {#each Object.entries(a.tasks ?? {}).sort() as [t, st] (t)}<span class="chip mono !py-0 text-[11px] {st === 'failed' ? '!border-bad/40 !text-bad' : st === 'running' ? '' : 'text-faint'}" title="Task {t}: {st}">{t} · {st}</span>{/each}</span></td>
                            <td class="mono whitespace-nowrap px-5 py-2 max-sm:px-3 text-muted">v{a.version}</td>
                          </tr>
                        {/each}
                      </tbody>
                    </table>
                  </div>
                {/if}
              </article>
            {:else}
              <div class="h-40 animate-pulse rounded-xl bg-surface-2"></div>
            {/each}
          </div>
          <VolumeMove {id} {app} onsaved={reload} class="mt-4" />
          {#if app?.services?.some((s) => s.volumes?.length)}<VolumeSizes kind="apps" {id} class="mt-4" />{/if}
        </section>

        <aside class="space-y-6">
          {#if sum?.domains?.length}
            <section aria-labelledby="h-dom">
              <h2 id="h-dom" class="mb-3 text-[15px] font-semibold">Domains</h2>
              <ul class="card divide-y divide-line overflow-hidden">
                {#each sum.domains as d}
                  <li class="flex items-center gap-2 px-4 py-2.5 text-[13px]">
                    <span class="text-ok"><Icon name="shield" class="size-3.5" /></span>
                    <a href="https://{d}" target="_blank" rel="noopener" class="min-w-0 flex-1 truncate hover:text-accent">{d}</a>
                    <Copy text="https://{d}" />
                  </li>
                {/each}
              </ul>
            </section>
          {/if}
          <section aria-labelledby="h-db">
            <h2 id="h-db" class="mb-3 text-[15px] font-semibold">Add-ons</h2>
            <ul class="card divide-y divide-line overflow-hidden">
              {#each app?.addons ?? [] as l, i (i)}
                {@const k = dbKind[l.kind] ?? { short: '?', color: '#64748b', label: l.kind }}
                <li><a href={href.db(l.addon)} class="flex items-center gap-3 px-4 py-3 hover:bg-surface-2/60">
                  <span aria-hidden="true" class="mono flex size-8 items-center justify-center rounded-lg text-[11px] font-bold text-white" style="background:{k.color}">{k.short}</span>
                  <span class="min-w-0 flex-1"><span class="block text-[13.5px] font-medium">{l.name}{#if l.database}<span class="mono font-normal text-muted">/{l.database}</span>{/if}</span><span class="mono block text-[11.5px] text-faint">{l.env || (dbKind[l.kind]?.env ?? 'DATABASE_URL')}{#if l.env_parts && Object.keys(l.env_parts).length}{@const ps = Object.entries(l.env_parts)}<span title={ps.map(([k, v]) => `${v} = ${k}`).join('\n')}>{' · '}+{plural(ps.length, 'part')}</span>{/if}</span></span>
                  <span class="text-faint"><Icon name="chevron" /></span>
                </a></li>
              {:else}
                <li class="px-4 py-5 text-center text-[13px] text-faint">No database</li>
              {/each}
            </ul>
            {#if can.deploy(id) && (app?.addons ?? []).some((l) => devKinds.includes(l.kind))}
              {@const devCmd = `flotila dev -a ${id.split('--').join('/')} -- <your command>`}
              <div class="mt-2 rounded-lg border border-line px-3 py-2.5 text-[12.5px]" data-testid="dev-locally">
                <div class="flex items-center gap-2"><span class="font-medium">Develop locally</span><span class="flex-1"></span><Copy text={devCmd} label="Copy the command" /></div>
                <code class="mono mt-1 block break-words text-[11.5px] text-muted">{devCmd}</code>
                <p class="mt-1 text-faint">Runs your command with these links' variables pointing at tunnels with your own temporary readonly user (Postgres, MySQL, MariaDB), revoked when it exits. <a class="text-accent hover:underline" href="https://flotila.dev/guide/cli#running-locally-against-the-app-s-databases" target="_blank" rel="noreferrer">How it works</a></p>
              </div>
            {/if}
          </section>
        </aside>
      </div>
      <Notes kind="apps" {id} focus={noteFocus} class="mt-8" />
    {/if}
  </div>
{/if}

{#if app}<EnvImport bind:open={envImportOpen} target={{ app: id, ...(envImportService ? { service: envImportService } : {}) }} label={envImportService ? `${app.name} / ${envImportService}` : app.name} onapplied={reload} />{/if}
{#if app}<SaveTemplate {id} name={app.name} envKeys={detail?.env_keys ?? []} bind:open={templateOpen} />{/if}
{#if app}<ShowAsCode kind="app" {id} button={false} bind:open={codeOpen} />{/if}
{#if app}<QuickEdit {id} bind:edit={quick} onchange={() => { nudge++; reload(); refresh() }} />{/if}
{#if app}<CloneApp {id} {app} envKeys={detail?.env_keys ?? []} bind:open={cloneOpen} />{/if}

<Modal bind:open={redeployOpen} title="Redeploy {app?.name}?">
  Every instance is replaced one by one with the same image and settings{#if app?.services?.some((s) => s.deploy?.strategy === 'canary')}, a canary first{/if}. Use it to pick up a changed env group or secret, or to start fresh instances. Nothing is built.
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (redeployOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={redeploy}><Icon name="rotate" class="size-3.5" />{busy ? 'Redeploying…' : 'Redeploy'}</button>
  {/snippet}
</Modal>

<Modal bind:open={maintOpen} title="Turn on maintenance for {maintOf?.name}?">
  Visitors of <b class="text-ink">{(maintOf?.domains ?? []).join(', ')}</b> get the maintenance page at once{#if maintOf?.maintenance?.allow_ips?.length}, except from {maintOf.maintenance.allow_ips.join(', ')}{/if}. The instances keep running, and <b class="text-ink">End maintenance</b> brings the app back.
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (maintOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={() => setMaint(maintOf, true)}>{busy ? 'Turning on…' : 'Turn on maintenance'}</button>
  {/snippet}
</Modal>

<Modal bind:open={undoOpen} title="Undo the last change of {app?.name}?">
  {#if undo?.reverts}<p>Deploy #{undo.reverts.seq}{#if undo.reverts.by} by {undo.reverts.by}{/if}, {new Date(undo.reverts.time).toLocaleString()}. This comes back, as a new deploy (approvals and freezes apply):</p>{/if}
  <ul class="mt-2 max-h-64 space-y-1 overflow-auto text-[12.5px]">
    {#each undo?.changes ?? [] as c (c.path)}
      <li><code class="font-mono">{c.path}</code>
        {#if c.path === 'paused'}<span class="text-muted">{undo.action === 'resume' ? 'resumed' : 'paused again'}</span>
        {:else if c.from || c.to}<span class="text-muted">{c.from || '(none)'} → {c.to || '(none)'}</span>
        {:else}<span class="text-muted">{c.kind}{#if c.path.startsWith('env.') || c.path.includes('].env.')} (value not shown){/if}</span>{/if}
      </li>
    {/each}
  </ul>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (undoOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={runUndo}><Icon name="undo" class="size-3.5" />{busy ? 'Undoing…' : 'Undo'}</button>
  {/snippet}
</Modal>

<Modal bind:open={pauseOpen} title="Pause {app?.name}?">
  Every service is scaled to 0 and its domains answer with the maintenance page until you resume it. The job, volumes, databases and backups stay; autoscaling, sleeping and scheduled scaling wait for the resume, which starts each service with the count it has now.
  {#if app?.cron?.length}
    <label class="mt-3 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={pauseCron} class="accent-accent" />Also suspend its cron jobs until the resume</label>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (pauseOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={() => setPaused(true)}><Icon name="pause" class="size-3.5" />{busy ? 'Pausing…' : 'Pause'}</button>
  {/snippet}
</Modal>

<Modal bind:open={buildOpen} title="New build">
  <form id="build-form" onsubmit={build}>
    <label for="b-ref" class="mb-1.5 block text-[13px] font-medium text-ink">Branch, tag or commit</label>
    <input id="b-ref" class="input mono" bind:value={buildRef} placeholder={app?.source?.ref || 'main'} autocomplete="off" />
    <p class="mt-1.5 text-[12px] text-faint">Empty builds {app?.source?.ref || 'main'}. A successful build deploys right away.</p>
    {#if app?.source?.cache !== false}
      <label class="mt-3 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={buildFresh} class="accent-accent" />Rebuild without the cache</label>
      <p class="mt-1 text-[12px] text-faint">Every step runs again, and the new layers replace the stored cache. Use it when a cached step hides a change, e.g. a package that moved under the same version.</p>
    {/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (buildOpen = false)}>Cancel</button>
    <button type="submit" form="build-form" class="btn-primary" disabled={busy}><Icon name="hammer" class="size-3.5" />{busy ? 'Starting…' : 'Build'}</button>
  {/snippet}
</Modal>

<Modal bind:open={deployOpen} title="Deploy build #{deployB?.id}?">
  Instances are replaced one by one, a canary first. {#if deployB?.ref}It runs the code of <span class="mono">{deployB.ref}</span>.{/if}
  {#if deployDiff}
    <div class="mt-3"><p class="label mb-1.5">Compared with the current deploy</p><DeployDiff changes={deployDiff.changes} commits={deployDiff.commits} /></div>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (deployOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={() => deploy(deployB)}><Icon name="rotate" class="size-3.5" />{busy ? 'Deploying…' : 'Deploy'}</button>
  {/snippet}
</Modal>
