<script>
  import { plural } from '../lib/plural.js'
  // Project settings (admin) in sections (lib/projectSettings.js), each at
  // its own URL #/p/<project>/settings/<section>: description and
  // environments (add empty, copy, tear down, compare and promote), domains,
  // env and secrets, deploy safety (approvals, freezes, policies...),
  // previews, cost and usage, notifications, integrations, danger zone.
  import EmptyState from '../components/EmptyState.svelte'
  import { tick, untrack } from 'svelte'
  import { SvelteSet } from 'svelte/reactivity'
  import ConflictDialog from '../components/ConflictDialog.svelte'
  import EnvGroups from '../components/EnvGroups.svelte'
  import SecretStores from '../components/SecretStores.svelte'
  import LogDrains from '../components/LogDrains.svelte'
  import CITrust from '../components/CITrust.svelte'
  import Badges from '../components/Badges.svelte'
  import ShareLinks from '../components/ShareLinks.svelte'
  import ProjectDomains from '../components/ProjectDomains.svelte'
  import Certificates from '../components/Certificates.svelte'
  import ProjectRegistry from '../components/ProjectRegistry.svelte'
  import Webhooks from '../components/Webhooks.svelte'
  import ProjectUsage from '../components/ProjectUsage.svelte'
  import LiveUsage from '../components/LiveUsage.svelte'
  import ProjectCosts from '../components/ProjectCosts.svelte'
  import SizePresets from '../components/SizePresets.svelte'
  import ProjectCostReports from '../components/ProjectCostReports.svelte'
  import ProjectDORA from '../components/ProjectDORA.svelte'
  import ProjectTraffic from '../components/ProjectTraffic.svelte'
  import ServiceMap from '../components/ServiceMap.svelte'
  import EnvCompare from '../components/EnvCompare.svelte'
  import ReleasePipeline from '../components/ReleasePipeline.svelte'
  import Rightsizing from '../components/Rightsizing.svelte'
  import ExportCode from '../components/ExportCode.svelte'
  import DeployFreezes from '../components/DeployFreezes.svelte'
  import EnvSchedules from '../components/EnvSchedules.svelte'
  import { untilText } from '../lib/freeze.js'
  import { follow } from '../lib/follow.svelte.js'
  import Policies from '../components/Policies.svelte'
  import ImageSignatures from '../components/ImageSignatures.svelte'
  import AccessPolicy from '../components/AccessPolicy.svelte'
  import TerminalPolicy from '../components/TerminalPolicy.svelte'
  import BackupPinPolicy from '../components/BackupPinPolicy.svelte'
  import BackupAnomalyPolicy from '../components/BackupAnomalyPolicy.svelte'
  import Trash from '../components/Trash.svelte'
  import ArchiveProject from '../components/ArchiveProject.svelte'
  import ArchivedBanner from '../components/ArchivedBanner.svelte'
  import ProjectDigest from '../components/ProjectDigest.svelte'
  import StaleSecrets from '../components/StaleSecrets.svelte'
  import SecretRotation from '../components/SecretRotation.svelte'
  import EnvMatrix from '../components/EnvMatrix.svelte'
  import IdleApps from '../components/IdleApps.svelte'
  import ProjectBuildPool from '../components/ProjectBuildPool.svelte'
  import ProjectSecurity from '../components/ProjectSecurity.svelte'
  import AccessReview from '../components/AccessReview.svelte'
  import GitOps from '../components/GitOps.svelte'
  import SealedValues from '../components/SealedValues.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import PinButton from '../components/PinButton.svelte'
  import Modal from '../components/Modal.svelte'
  import DeleteImpact from '../components/DeleteImpact.svelte'
  import Field from '../components/form/Field.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Choice from '../components/form/Choice.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet, inEnv, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { nameError, domainRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'
  import { sys } from '../lib/system.svelte.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import DraftBanner from '../components/DraftBanner.svelte'
  import { settingsSections, settingsSection, sectionOfCard, holds } from '../lib/projectSettings.js'

  let { project, section = '', card = '', app = '', copy = '', all = false } = $props()
  // The section shown: the route's, the one holding the route's card, or
  // General (also for the old #/p/<project>/settings).
  const sec = $derived(settingsSections.find((x) => x.id === section) ?? sectionOfCard(card) ?? settingsSection(''))
  // A card in the route (#/p/<p>/settings/<section>/<card>) is scrolled to
  // once the section shows.
  $effect(() => {
    const id = card
    if (!id || !p || !sec) return
    untrack(() => open(id))
    const t = setTimeout(() => document.getElementById('ps-' + id)?.scrollIntoView({ block: 'start' }), 50)
    return () => clearTimeout(t)
  })
  const p = $derived(fleet.projects.find((x) => x.name === project))

  // Cards of features the project does not use are left out and listed
  // under "More features" (lib/projectSettings.js). A card once shown stays
  // for the visit, so that removing the last item does not take it away.
  const opened = new SvelteSet() // <project>/<card>
  const loaded = new SvelteSet() // the same, asked the server
  const open = (id) => opened.add(`${project}/${id}`)
  $effect(() => {
    if (!p) return
    const pj = p, name = project
    for (const c of sec.cards) {
      const k = `${name}/${c.id}`
      if (c.used && holds(c.used(pj))) untrack(() => opened.add(k))
      else if (c.load && !untrack(() => loaded.has(k) || opened.has(k)))
        // An error shows the card, which says what is wrong.
        c.load(name).then(holds, () => true).then((on) => { if (on) opened.add(k); loaded.add(k) })
    }
  })
  const shown = (id) => all || opened.has(`${project}/${id}`)
  const more = $derived(sec.cards.filter((c) => c.add && !shown(c.id) && (!c.load || loaded.has(`${project}/${c.id}`))))
  async function addCard(id) {
    open(id)
    await tick()
    const el = document.getElementById('ps-' + id)
    el?.focus({ preventScroll: true })
    el?.scrollIntoView({ block: 'start' })
  }
  const isPreview = (e) => /^pr-\d+$/.test(e) || e.startsWith('br-')
  const isBranchPreview = (e) => e.startsWith('br-')
  const count = (e) => (p?.apps?.[e] ?? 0) + (p?.addons?.[e] ?? 0)
  const empty = $derived(!!p && p.environments.every((e) => count(e) === 0))
  let envScheds = $state([]) // environment schedules (EnvSchedules loads them)
  const schedOf = (e) => envScheds.find((x) => x.environment === e)

  // Full body for PUT: the server replaces the project.
  const body = (patch = {}) => ({ description: p.description ?? '', environments: [...p.environments], previews: p.previews ?? null, ...patch })
  // If-Match: the project as this page shows it; a 412 (somebody saved it
  // meanwhile) keeps the change aside and opens the conflict dialog.
  let conflict = $state(false)
  let conflictBusy = $state(false)
  let pending = null
  async function put(patch, msg) {
    try { await api.putProject(project, body(patch), p.etag) } catch (e) {
      if (!e.conflict) throw e
      pending = { patch, msg }; conflict = true
      throw new Error('Not saved yet: the project changed meanwhile')
    }
    await refresh()
    if (msg) toast(msg)
  }
  async function conflictReload() {
    conflictBusy = true
    try { await refresh(); conflict = false; pending = null; toast('Reloaded: the page shows the current project') } finally { conflictBusy = false }
  }
  async function conflictSave() {
    conflictBusy = true
    try {
      await refresh()
      const { patch, msg } = pending
      conflict = false
      await put(patch, msg) // a new conflict opens the dialog again
      pending = null
    } catch (e) { if (!conflict) toast(e.message, 'bad') } finally { conflictBusy = false }
  }

  // ---- description ----
  let desc = $state('')
  let descSaved = $state('')
  $effect(() => { const d = p?.description ?? ''; untrack(() => { if (desc === descSaved) desc = d; descSaved = d }) })
  let savingDesc = $state(false)
  async function saveDesc(e) {
    e.preventDefault()
    savingDesc = true
    try { await put({ description: desc.trim() }, 'Description saved') } catch (e) { toast(e.message, 'bad') } finally { savingDesc = false }
  }

  // ---- add / copy environment ----
  let envOpen = $state(false)
  let envName = $state('')
  let envFrom = $state('')
  let envTried = $state(false)
  let envBusy = $state(false)
  let copyResult = $state(null)
  // Ephemeral: removed when its TTL runs out; data: the databases filled
  // like previews (the project's previews.data).
  let envTTL = $state('')
  let envData = $state(false)
  const ttlChoices = [['', 'Keep it'], ['2h', '2 hours'], ['8h', '8 hours'], ['1d', '1 day'], ['3d', '3 days'], ['7d', '7 days']]
  const envErr = $derived(nameError(envName, 'Environment name') || (p?.environments.includes(envName) ? 'This environment exists.' : ''))
  function openEnv(from = '') { envName = ''; envFrom = from; envTried = false; copyResult = null; envTTL = ''; envData = false; envOpen = true }
  // ?copy=<environment> (the environment page's "Copy environment…") opens
  // the dialog once; the address forgets it, so a reload does not.
  $effect(() => {
    const from = copy
    if (!from || !p?.environments.includes(from)) return
    untrack(() => openEnv(from))
    history.replaceState(history.state, '', location.hash.split('?')[0])
  })
  async function addEnv(e) {
    e?.preventDefault()
    envTried = true
    if (envErr) return
    envBusy = true
    try {
      if (envFrom) {
        const r = await api.copyEnv(project, envName, envFrom, { ...(envTTL ? { ttl: envTTL } : {}), ...(envData ? { data: 'previews' } : {}) })
        await refresh()
        const failed = (r.created ?? []).filter((x) => x.error)
        copyResult = { env: envName, created: r.created ?? [], failed, expires: r.ephemeral?.expires, data: r.data }
        toast(failed.length ? `${envName} created, ${plural(failed.length, 'item')} failed` : `${envName} created from ${envFrom}`, failed.length ? 'bad' : 'ok')
      } else {
        await put({ environments: [...p.environments, envName] }, `Environment ${envName} added`)
        envOpen = false
      }
    } catch (e) { toast(e.message, 'bad') } finally { envBusy = false }
  }

  // ---- ephemeral environments: extend or keep ----
  let extOpen = $state(false)
  let extEnv = $state('')
  let extTTL = $state('8h')
  let extBusy = $state(false)
  function askExtend(e) { extEnv = e; extTTL = '8h'; extOpen = true }
  async function doExtend(ttl) {
    extBusy = true
    try {
      await api.envTTL(project, extEnv, ttl)
      await refresh()
      toast(ttl ? `${extEnv} now expires in ${ttlChoices.find((c) => c[0] === ttl)?.[1] ?? ttl}` : `${extEnv} is kept`)
      extOpen = false
    } catch (e) { toast(e.message, 'bad') } finally { extBusy = false }
  }
  const left = (t) => {
    const ms = new Date(t) - Date.now()
    if (ms <= 0) return 'expired'
    const h = Math.floor(ms / 3600e3), m = Math.round((ms % 3600e3) / 60e3)
    return h >= 48 ? `${Math.round(h / 24)}d left` : h ? `${h}h ${m}m left` : `${m}m left`
  }

  // ---- tear down an environment ----
  let delEnvOpen = $state(false)
  let delEnv = $state('')
  let delTyped = $state('')
  let delPurge = $state(false)
  let delEnvRefused = $state(false)
  let delBusy = $state(false)
  const cantDelete = (e) => p.environments.length < 2 ? 'The last environment cannot be removed; delete the project.'
    : p.previews?.from === e ? 'Previews are copied from here; change that first.' : ''
  function askDelEnv(e) { delEnv = e; delTyped = ''; delPurge = false; delEnvRefused = false; delEnvOpen = true }
  async function doDelEnv() {
    delBusy = true
    try {
      const r = await api.deleteEnv(project, delEnv, delPurge)
      const failed = (r?.deleted ?? []).filter((x) => x.error)
      await refresh()
      toast(failed.length ? `${delEnv} removed; ${plural(failed.length, 'item')} failed: ${failed.map((x) => x.id).join(', ')}` : `Environment ${delEnv} torn down`, failed.length ? 'bad' : 'ok', failed.length ? 9000 : 3500)
      delEnvOpen = false
    } catch (e) { toast(e.message, 'bad') } finally { delBusy = false }
  }

  // ---- protected environments (deploy approvals) ----
  let prot = $state({}) // env -> { on, approvers, required }
  let protBusy = $state(false)
  let teams = $state([])
  api.teams().then((t) => (teams = t.map((x) => x.name))).catch(() => {})
  const protFrom = (pp) => Object.fromEntries(pp.environments.filter((e) => !isPreview(e)).map((e) => {
    const pe = pp.protected?.find((x) => x.environment === e)
    return [e, { on: !!pe, approvers: pe?.approvers ?? '', required: pe?.required || 1 }]
  }))
  follow(() => p && protFrom(p), (v) => { if (v) prot = v })
  const protList = $derived(Object.entries(prot).filter(([, v]) => v.on).map(([environment, v]) => ({ environment, ...(v.approvers.trim() ? { approvers: v.approvers.trim() } : {}), ...(+v.required > 1 ? { required: +v.required } : {}) })))
  const protChanged = $derived(!!p && JSON.stringify(protList) !== JSON.stringify((p.protected ?? []).map((x) => ({ environment: x.environment, ...(x.approvers ? { approvers: x.approvers } : {}), ...(x.required > 1 ? { required: x.required } : {}) }))))
  async function saveProt(e) {
    e.preventDefault()
    protBusy = true
    try { await put({ protected: protList }, protList.length ? `Protected: ${protList.map((x) => x.environment).join(', ')}` : 'No environment is protected') }
    catch (e) { toast(e.message, 'bad') } finally { protBusy = false }
  }

  // ---- previews ----
  let pvOn = $state(false)
  let pvFrom = $state('')
  let pvDomain = $state('')
  let pvMax = $state(5)
  let pvSleep = $state('') // '' = previews do not sleep
  let pvBranches = $state('') // branch patterns, one per line or comma separated
  let pvMaxBranches = $state(5)
  let pvTried = $state(false)
  let pvBusy = $state(false)
  let pvLoadedFor = ''
  $effect(() => {
    if (!p || pvLoadedFor === p.name) return
    pvLoadedFor = p.name
    pvOn = !!p.previews
    pvFrom = p.previews?.from ?? (p.environments.includes('staging') ? 'staging' : p.environments[0])
    pvDomain = p.previews?.domain ?? ''
    pvMax = p.previews?.max ?? 5
    pvSleep = p.previews?.sleep_after ?? ''
    pvBranches = (p.previews?.branches ?? []).join('\n')
    pvMaxBranches = p.previews?.max_branches || 5
    pvVol = Object.fromEntries((p.previews?.data ?? []).filter((d) => d.mode === 'volumes').map((d) => [d.app, { on: true, max_age: d.max_age ?? '', skip: [...(d.skip_services ?? [])] }]))
    pvData = Object.fromEntries((p.previews?.data ?? []).filter((d) => d.mode !== 'volumes').map((d) => [d.addon, {
      mode: d.mode, max_age: d.max_age ?? '', app: d.app ?? '',
      command: d.command?.[0] === 'sh' && d.command?.[1] === '-c' && d.command.length === 3 ? d.command[2] : (d.command ?? []).join(' ') }]))
  })
  // Preview data: what each database of the source environment starts
  // with in a preview (empty, the latest backup, or a seed command).
  let pvData = $state({}) // db name → { mode, max_age, app, command }
  const noBackup = ['meilisearch', 'nats', 'redpanda']
  const pvDbs = $derived(fleet.dbs.filter((d) => d.project === project && d.environment === pvFrom))
  const pvApps = $derived(fleet.apps.filter((a) => a.project === project && a.environment === pvFrom).map((a) => a.name))
  // Rows are added by an effect, not while rendering (Svelte refuses state
  // changes in the template); the template reads a default until then.
  const pvRow = (name) => pvData[name] ?? { mode: 'empty', max_age: '', app: '', command: '' }
  $effect.pre(() => { const list = pvDbs, rows = pvData; untrack(() => { for (const d of list) if (!(d.name in rows)) rows[d.name] = { mode: 'empty', max_age: '', app: '', command: '' } }) })
  // Volumes: apps of the source environment with volume backups start
  // from their latest backup (services can be skipped).
  let pvVol = $state({}) // app name → { on, max_age, skip: [service] }
  let pvSizes = $state({}) // app name → { service: bytes } (loaded on demand)
  const pvVolApps = $derived(fleet.apps.filter((a) => a.project === project && a.environment === pvFrom && a.volume_backups))
  const pvVolRow = (name) => pvVol[name] ?? { on: false, max_age: '', skip: [] }
  $effect.pre(() => { const list = pvVolApps, rows = pvVol; untrack(() => { for (const a of list) if (!(a.name in rows)) rows[a.name] = { on: false, max_age: '', skip: [] } }) })
  async function loadSizes(a) {
    try {
      const snaps = await api.backups('apps', a.id)
      const out = {}
      for (const sn of snaps) if (sn.service && !(sn.service in out)) out[sn.service] = sn.size ?? 0
      pvSizes[a.name] = out
    } catch (e) { toast(e.message, 'bad') }
  }
  const bytes = (n) => (n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.round(n / 1024)} KB`)
  const dataList = () => [...Object.entries(pvData).filter(([, d]) => d.mode && d.mode !== 'empty').sort(([a], [b]) => a.localeCompare(b)).map(([db, d]) => ({
    addon: db, mode: d.mode, ...(d.mode === 'backup' && d.max_age.trim() ? { max_age: d.max_age.trim() } : {}),
    ...(d.mode === 'seed' ? { app: d.app, command: ['sh', '-c', d.command.trim()] } : {}) })),
  ...Object.entries(pvVol).filter(([, v]) => v.on).sort(([a], [b]) => a.localeCompare(b)).map(([a, v]) => ({
    mode: 'volumes', app: a, ...(v.max_age.trim() ? { max_age: v.max_age.trim() } : {}), ...(v.skip.length ? { skip_services: [...v.skip].sort() } : {}) }))]
  const pvDataErr = $derived(Object.entries(pvData).find(([, d]) => d.mode === 'seed' && (!d.app || !d.command.trim())) ? 'A seed needs an app and a command.' : '')
  const dataKey = (d) => (d.mode === 'volumes' ? '~' + d.app : d.addon)
  const sameData = (a, b) => JSON.stringify(a ?? []) === JSON.stringify([...(b ?? [])].sort((x, y) => dataKey(x).localeCompare(dataKey(y))))
  const branchList = () => pvBranches.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean)
  const pvBranchErr = $derived(branchList().length && branchList().every((x) => x.startsWith('!')) ? 'At least one pattern that is not an exclude (!).' : branchList().length > 20 ? 'At most 20 patterns.' : '')
  const sameBranches = () => JSON.stringify(branchList()) === JSON.stringify(p.previews?.branches ?? []) && (!branchList().length || pvMaxBranches === (p.previews?.max_branches || 5))
  // Without a domain previews get names under the apps domain.
  const pvErr = $derived(pvOn && !(pvDomain.trim() ? domainRe.test(pvDomain.trim()) : sys.info?.apps_domain) ? 'A domain, e.g. preview.example.com; point *.preview.example.com at the edge.' : '')
  const pvChanged = $derived(!!p && (pvOn !== !!p.previews || (pvOn && (pvFrom !== p.previews?.from || pvDomain.trim() !== (p.previews?.domain ?? '') || pvMax !== p.previews?.max || pvSleep !== (p.previews?.sleep_after ?? '') || !sameData(dataList(), p.previews?.data) || !sameBranches()))))
  const previewEnvs = $derived((p?.environments ?? []).filter(isPreview))
  async function savePreviews(e) {
    e.preventDefault()
    pvTried = true
    if (pvErr || pvDataErr || pvBranchErr) return
    pvBusy = true
    try {
      await put({ previews: pvOn ? { from: pvFrom, ...(pvDomain.trim() ? { domain: pvDomain.trim() } : {}), max: pvMax, ...(pvSleep ? { sleep_after: pvSleep } : {}), ...(dataList().length ? { data: dataList() } : {}), ...(branchList().length ? { branches: branchList(), max_branches: pvMaxBranches } : {}) } : null }, pvOn ? 'Preview environments on' : 'Preview environments off')
      pvTried = false
      pvDraft.clear()
    } catch (e) { toast(e.message, 'bad') } finally { pvBusy = false }
  }

  // ---- delete project ----
  let delPOpen = $state(false)
  let delPTyped = $state('')
  let delPRefused = $state(false)
  let delPBusy = $state(false)
  async function doDelProject() {
    delPBusy = true
    try { await api.deleteProject(project); await refresh(); toast(`Project ${project} deleted`); delPOpen = false; go(href.overview()) }
    catch (e) { toast(e.message, 'bad') } finally { delPBusy = false }
  }

  // A draft of the previews card while it is edited (#733); moving between
  // the settings' sections keeps the page, so only leaving it asks.
  const pvDraft = useDraft({
    form: 'project-previews', id: untrack(() => project), etag: () => p?.etag ?? '', ready: () => !!p,
    keep: (h) => h.split('?')[0].startsWith(href.project(project)),
    snapshot: () => ({ pvOn, pvFrom, pvDomain, pvMax, pvSleep, pvBranches, pvMaxBranches, pvData, pvVol }),
    restore: (d) => { ({ pvOn, pvFrom, pvDomain, pvMax, pvSleep, pvBranches, pvMaxBranches, pvData, pvVol } = { pvOn, pvFrom, pvDomain, pvMax, pvSleep, pvBranches, pvMaxBranches, pvData, pvVol, ...d }) },
  })
</script>

{#if !p}
  <EmptyState icon="search" title="No project {project}" text="It does not exist, or you have no access to it: an admin can add you to it.">{#snippet action()}<a class="btn-outline" href={href.overview()}>All projects</a>{/snippet}</EmptyState>
{:else}
<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.env(project, p.environments[0])} class="hover:text-ink">{project}</a><Icon name="chevron" class="size-3 text-faint" /><a href={href.project(project)} class="hover:text-ink">Settings</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink" aria-current="page">{sec.title}</span>
  </nav>
  <div class="mt-3 flex items-center gap-3">
    <span class="flex size-11 items-center justify-center rounded-xl bg-gradient-to-br from-accent to-info text-[18px] font-semibold text-accent-ink">{project[0].toUpperCase()}</span>
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-[26px] font-semibold leading-tight tracking-tight">{project}</h1>
        <HelpLink key="page.project" />
        <PinButton type="project" id={project} title={project} label="project {project}" />
      </div>
      <p class="text-[13px] text-muted">Project settings</p>
    </div>
    <div class="ml-auto"><ExportCode {project} /></div>
  </div>
  {#if sec.id !== 'danger'}<ArchivedBanner {project} />{/if}

  <div class="mt-6 grid gap-6 lg:grid-cols-[13rem_minmax(0,1fr)]">
    <!-- Sections: a rail on wide screens, a select on narrow ones. -->
    <div class="lg:hidden">
      <label for="ps-section" class="label">Section</label>
      <select id="ps-section" class="input mt-1" value={sec.id} onchange={(e) => go(href.project(project, e.currentTarget.value))}>
        {#each settingsSections as x (x.id)}<option value={x.id}>{x.title}</option>{/each}
      </select>
    </div>
    <nav aria-label="Settings sections" class="hidden lg:block">
      <ul class="sticky top-20 space-y-0.5">
        {#each settingsSections as x (x.id)}
          {@const on = x.id === sec.id}
          <li><a href={href.project(project, x.id)} aria-current={on ? 'page' : undefined}
            class="flex items-center gap-2.5 rounded-lg px-3 py-2 text-[13.5px] {on ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'} {x.id === 'danger' && !on ? 'hover:text-bad' : ''}">
            <Icon name={x.icon} class="size-4 shrink-0 {on ? (x.id === 'danger' ? 'text-bad' : 'text-accent') : 'text-faint'}" />{x.title}</a></li>
        {/each}
      </ul>
    </nav>
    <div class="min-w-0 -mt-6">
      {#if sec.id === 'general'}
        <div id="ps-description" class="scroll-mt-16">
          <form class="card mt-6 flex flex-wrap items-end gap-3 p-5" onsubmit={saveDesc}>
            <div class="min-w-0 flex-1 basis-72">
              <Field label="Description" id="pj-desc" optional hint="Shown on the overview. Up to 200 characters.">
                <input id="pj-desc" class="input" bind:value={desc} maxlength="200" placeholder="What runs here?" />
              </Field>
            </div>
            <button class="btn-outline mb-[22px]" disabled={savingDesc || desc.trim() === (p.description ?? '')}>{savingDesc ? 'Saving…' : 'Save'}</button>
          </form>
        </div>
        <div id="ps-environments" class="scroll-mt-16">
          <section class="card mt-6 overflow-hidden" aria-labelledby="h-envs">
            <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
              <div class="mr-auto">
                <h2 id="h-envs" class="text-[15px] font-semibold">Environments</h2>
                <p class="text-[12.5px] text-muted">Each has its own apps, databases, variables and domains.</p>
              </div>
              <button type="button" class="btn-primary" onclick={() => openEnv(p.environments.find((e) => !isPreview(e)) ?? '')}><Icon name="plus" class="size-3.5" />Add environment</button>
            </div>
            <ul class="divide-y divide-line">
              {#each p.environments as e (e)}
                {@const why = cantDelete(e)}
                <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
                  <span class="flex size-8 items-center justify-center rounded-lg {isPreview(e) ? 'bg-info/10 text-info' : 'bg-surface-2 text-muted'}"><Icon name={isPreview(e) ? 'branch' : 'layers'} class="size-4" /></span>
                  <a href={href.env(project, e)} class="mono min-w-0 flex-1 text-[14px] font-medium hover:text-accent">{e}
                    {#if isBranchPreview(e)}<span class="ml-2 rounded-md bg-info/10 px-1.5 py-0.5 font-sans text-[11px] font-semibold text-info" title="Removed when the branch is deleted">branch {p.branch_previews?.[e]?.branch ?? 'preview'}</span>{:else if isPreview(e)}<span class="ml-2 rounded-md bg-info/10 px-1.5 py-0.5 font-sans text-[11px] font-semibold text-info">PR preview</span>{/if}
                    {#if schedOf(e)?.next}{@const x = schedOf(e)}<span class="ml-2 rounded-md px-1.5 py-0.5 font-sans text-[11px] font-semibold {x.state?.action === 'pause' ? 'bg-surface-2 text-muted' : 'bg-info/10 text-info'}" title="Environment schedule{x.state?.override ? ` (overridden by ${x.state.by})` : ''}">{x.state?.action === 'pause' ? 'paused' : 'on'} · {x.next.action === 'pause' ? 'pauses' : 'resumes'} {untilText(x.next.since)}</span>{/if}
                    {#if p.previews?.from === e}<span class="ml-2 rounded-md bg-accent/10 px-1.5 py-0.5 font-sans text-[11px] font-semibold text-accent">previews copy this</span>{/if}
                    {#if p.ephemeral?.[e]}{@const x = p.ephemeral[e]}<span class="ml-2 rounded-md px-1.5 py-0.5 font-sans text-[11px] font-semibold {x.status === 'failed' ? 'bg-bad/10 text-bad' : 'bg-warn/10 text-warn'}" title="{x.status === 'failed' ? 'Removal failed: ' + x.error : 'Removed at ' + new Date(x.expires).toLocaleString()}{x.created_by ? ' · created by ' + x.created_by : ''}">{x.status === 'failed' ? 'removal failed' : x.status === 'deleting' ? 'removing…' : left(x.expires)}</span>{/if}
                  </a>
                  <span class="text-[12.5px] text-faint">{plural(p.apps?.[e] ?? 0, 'app')} · {plural(p.addons?.[e] ?? 0, 'add-on')}</span>
                  <div class="flex items-center gap-1">
                    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEnv(e)} title="Copy {e} into a new environment"><Icon name="copy" class="size-3.5" />Copy</button>
                    {#if !isPreview(e) && !why}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askExtend(e)} title={p.ephemeral?.[e] ? `Extend or keep ${e}` : `Remove ${e} automatically after a while`}><Icon name="clock" class="size-3.5" />{p.ephemeral?.[e] ? 'Extend' : 'Expire'}</button>{/if}
                    <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad hover:bg-bad/10 disabled:text-faint disabled:hover:bg-transparent" disabled={!!why} title={why || `Tear down ${e}`} onclick={() => askDelEnv(e)}>Tear down</button>
                  </div>
                </li>
              {/each}
            </ul>
          </section>
        </div>
        <div id="ps-compare" class="scroll-mt-16">
          <EnvCompare {project} environments={p.environments.filter((e) => !isPreview(e))} />
        </div>
        <div id="ps-service-map" class="scroll-mt-16">
          <ServiceMap {project} environments={p.environments.filter((e) => !isPreview(e))} />
        </div>
        {#if shown('schedules')}
        <div id="ps-schedules" class="scroll-mt-16 outline-none" tabindex="-1">
          <EnvSchedules {project} environments={p.environments.filter((e) => !isPreview(e))} protectedEnvs={(p.protected ?? []).map((x) => x.environment)} bind:schedules={envScheds} />
        </div>
        {/if}
        {#if shown('build-pool')}
        <div id="ps-build-pool" class="scroll-mt-16 outline-none" tabindex="-1">
          <ProjectBuildPool {p} save={(builds, msg) => put({ builds }, msg)} />
        </div>
        {/if}
        {#if shown('pinned-backups')}
        <div id="ps-pinned-backups" class="scroll-mt-16 outline-none" tabindex="-1">
          <BackupPinPolicy {p} save={(backups, msg) => put({ backups }, msg)} />
        </div>
        {/if}
        {#if shown('backup-anomalies')}
        <div id="ps-backup-anomalies" class="scroll-mt-16 outline-none" tabindex="-1">
          <BackupAnomalyPolicy {p} save={(backups, msg) => put({ backups }, msg)} />
        </div>
        {/if}
      {:else if sec.id === 'domains'}
        <div id="ps-domains" class="scroll-mt-16">
          <ProjectDomains {project} />
        </div>
        {#if shown('certificates')}
        <div id="ps-certificates" class="scroll-mt-16 outline-none" tabindex="-1">
          {#if can.admin(project)}<Certificates {project} />{/if}
        </div>
        {/if}
      {:else if sec.id === 'env'}
        <div id="ps-env-groups" class="scroll-mt-16">
          <EnvGroups {project} environments={p.environments.filter((e) => !isPreview(e))} />
        </div>
        <div id="ps-env-matrix" class="scroll-mt-16">
          <EnvMatrix {project} environments={p.environments.filter((e) => !isPreview(e))} {app} />
        </div>
        {#if shown('secret-stores')}
        <div id="ps-secret-stores" class="scroll-mt-16 outline-none" tabindex="-1">
          <SecretStores {project} />
        </div>
        {/if}
        <div id="ps-sealed" class="scroll-mt-16">
          <SealedValues {project} />
        </div>
        {#if shown('stale-secrets')}
        <div id="ps-stale-secrets" class="scroll-mt-16 outline-none" tabindex="-1">
          <StaleSecrets {p} save={(secrets, msg) => put({ secrets }, msg)} />
        </div>
        {/if}
        {#if shown('secret-rotation')}
        <div id="ps-secret-rotation" class="scroll-mt-16 outline-none" tabindex="-1">
          <SecretRotation {p} save={(secrets, msg) => put({ secrets }, msg)} />
        </div>
        {/if}
      {:else if sec.id === 'safety'}
        <div id="ps-security" class="scroll-mt-16">
          <ProjectSecurity {project} environments={p.environments.filter((e) => !isPreview(e))} />
        </div>
        {#if shown('approvals')}
        <div id="ps-approvals" class="scroll-mt-16 outline-none" tabindex="-1">
          <form class="card mt-6 p-5" onsubmit={saveProt} novalidate aria-labelledby="h-prot">
            <div class="flex items-start gap-4">
              <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="check" class="size-5" /></span>
              <div class="min-w-0 flex-1">
                <h2 id="h-prot" class="text-[15px] font-semibold">Deploy approvals</h2>
                <p class="mt-0.5 text-[13px] text-muted">In a protected environment, what a deployer changes (apps, databases, env groups, rollouts, deploying a build, <code class="mono">flotila apply</code>) waits on the <a class="text-accent hover:underline" href={href.approvals()}>Approvals</a> page until a project admin, or a member of the approvers team, accepts it. Admins deploy directly. Require two or three approvals for the two-person rule: different people each approve, and the last one applies the change.</p>
              </div>
            </div>
            <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
              {#each Object.keys(prot) as e (e)}
                <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
                  <Toggle bind:checked={prot[e].on} id="prot-{e}" label="Protect {e}" />
                  <span class="mono min-w-24 text-[13.5px] font-medium">{e}</span>
                  {#if prot[e].on}
                    <label class="ml-auto flex items-center gap-2 text-[12.5px] text-muted">Approvals
                      <select class="input h-8 w-20 text-[12.5px]" bind:value={prot[e].required} aria-label="Approvals required in {e}">
                        {#each [1, 2, 3] as n (n)}<option value={n}>{n}</option>{/each}
                      </select>
                    </label>
                    <label class="flex items-center gap-2 text-[12.5px] text-muted">Approvers team
                      <input class="input mono h-8 w-44 text-[12.5px]" list="prot-teams" bind:value={prot[e].approvers} placeholder="admins only" aria-label="Approvers team of {e}" />
                    </label>
                  {/if}
                </li>
              {/each}
            </ul>
            <datalist id="prot-teams">{#each teams as t (t)}<option value={t}></option>{/each}</datalist>
            <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={protBusy || !protChanged}>{protBusy ? 'Saving…' : 'Save approvals'}</button></div>
          </form>
        </div>
        {/if}
        {#if shown('freezes')}
        <div id="ps-freezes" class="scroll-mt-16 outline-none" tabindex="-1">
          <DeployFreezes {p} save={(freezes, msg) => put({ freezes }, msg)} />
        </div>
        {/if}
        {#if shown('policies')}
        <div id="ps-policies" class="scroll-mt-16 outline-none" tabindex="-1">
          <Policies list={p.policies ?? []} envs={p.environments.filter((e) => !isPreview(e))} project={p.name} save={(policies, msg) => put({ policies }, msg)}
            intro="Rules every app and database save in this project must pass, on top of the global ones on the System page: allowed registries, tagged or pinned images, a minimum of instances, verified deploys, size limits, backups. A deny policy refuses a save that breaks it; a warn policy lets it through and says so. flotila plan lists what a change would break." />
        </div>
        {/if}
        {#if shown('signatures')}
        <div id="ps-signatures" class="scroll-mt-16 outline-none" tabindex="-1">
          <ImageSignatures {p} save={(signatures, msg) => put({ signatures }, msg)} />
        </div>
        {/if}
        {#if shown('pipeline')}
        <div id="ps-pipeline" class="scroll-mt-16 outline-none" tabindex="-1">
          <ReleasePipeline {p} environments={p.environments.filter((e) => !isPreview(e))} save={(pipeline, msg) => put({ pipeline }, msg)} />
        </div>
        {/if}
        {#if shown('access')}
        <div id="ps-access" class="scroll-mt-16 outline-none" tabindex="-1">
          <AccessPolicy {p} {teams} save={(access, msg) => put({ access }, msg)} />
        </div>
        {/if}
        <div id="ps-access-review" class="scroll-mt-16">
          {#if can.admin(project)}<AccessReview {project} />{/if}
        </div>
        {#if shown('terminal')}
        <div id="ps-terminal" class="scroll-mt-16 outline-none" tabindex="-1">
          <TerminalPolicy {p} save={(terminal, msg) => put({ terminal }, msg)} />
        </div>
        {/if}
      {:else if sec.id === 'previews'}
        <div id="ps-previews" class="scroll-mt-16">
          <form class="card mt-6 p-5" onsubmit={savePreviews} novalidate aria-labelledby="h-pv" {@attach pvDraft.track}>
            <DraftBanner draft={pvDraft} kind="project" class="mb-4" />
            <div class="flex items-start gap-4">
              <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="branch" class="size-5" /></span>
              <div class="min-w-0 flex-1">
                <div>
                  <h2 id="h-pv" class="inline text-[15px] font-semibold">Pull request previews</h2>
                  <HelpLink class="ml-1" key="card.previews" />
                </div>
                <p class="mt-0.5 text-[13px] text-muted">Every open pull or merge request gets its own environment <code class="mono">pr-&lt;n&gt;</code>: a copy of one environment, with the request's branch built and deployed. It is torn down when the request closes. Pushed branches matching the patterns below get <code class="mono">br-&lt;branch&gt;</code> the same way, torn down when the branch is deleted.</p>
              </div>
              <Toggle bind:checked={pvOn} id="pv-on" label="Preview environments" />
            </div>
            {#if pvOn}
              <div class="mt-5 grid animate-rise gap-4 sm:grid-cols-2">
                <Field label="Copy of" id="pv-from" hint="Databases start as set below; no backups.">
                  <select id="pv-from" class="input" bind:value={pvFrom}>
                    {#each p.environments.filter((e) => !isPreview(e)) as e (e)}<option value={e}>{e}</option>{/each}
                  </select>
                </Field>
                <Field label="Domain" id="pv-domain" optional={!!sys.info?.apps_domain} error={pvTried ? pvErr : ''} hint={!pvDomain.trim() && sys.info?.apps_domain ? `Empty: apps get <app>-pr-<n>-${project}.${sys.info.apps_domain}, no DNS to set up.` : `Apps get pr-<n>-<app>.${pvDomain || 'preview.example.com'}`}>
                  <input id="pv-domain" class="input mono" bind:value={pvDomain} placeholder={sys.info?.apps_domain ? 'automatic' : 'preview.example.com'} aria-invalid={pvTried && !!pvErr} />
                </Field>
                <Field label="At most" id="pv-max" hint="Running at once.">
                  <Stepper id="pv-max" bind:value={pvMax} min={1} max={50} />
                </Field>
                <Field label="Sleep when idle" id="pv-sleep" hint="Web services of a preview scale to 0 after this long without requests; the next visit wakes them.">
                  <select id="pv-sleep" class="input" bind:value={pvSleep}>
                    {#each [['', 'Never'], ['15m', 'after 15 minutes'], ['30m', 'after 30 minutes'], ['1h', 'after 1 hour'], ['6h', 'after 6 hours'], ['24h', 'after 24 hours']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
                  </select>
                </Field>
              </div>
              <div class="mt-4 grid gap-4 sm:grid-cols-[1.4fr_auto]">
                <Field label="Branch previews" id="pv-branches" error={pvTried ? pvBranchErr : ''} hint="Branch patterns, one per line: * stays within a segment, ** spans segments, ! excludes. Empty: only pull requests get previews.">
                  <textarea id="pv-branches" class="input mono min-h-[4.5rem]" rows="3" bind:value={pvBranches} placeholder={'feature/*\n!feature/wip-*'} aria-invalid={pvTried && !!pvBranchErr}></textarea>
                </Field>
                <Field label="Branches at most" id="pv-max-branches" hint="Branch previews at once.">
                  <Stepper id="pv-max-branches" bind:value={pvMaxBranches} min={1} max={50} />
                </Field>
              </div>
              {#if pvDbs.length}
                <fieldset class="mt-5">
                  <legend class="label">Data in the preview's databases</legend>
                  <ul class="mt-2 divide-y divide-line rounded-lg border border-line">
                    {#each pvDbs as d (d.id)}
                      {@const row = pvRow(d.name)}
                      <li class="grid gap-3 px-4 py-3 sm:grid-cols-[10rem_12rem_1fr] sm:items-center">
                        <span class="mono text-[13.5px] font-medium">{d.name} <span class="font-sans text-[12px] font-normal text-faint">{d.kind}</span></span>
                        <select class="input h-9" bind:value={row.mode} aria-label="Data of {d.name} in previews">
                          <option value="empty">Empty</option>
                          <option value="backup" disabled={noBackup.includes(d.kind)}>Latest backup of {pvFrom}</option>
                          <option value="seed">Seed command</option>
                        </select>
                        {#if row.mode === 'backup'}
                          <label class="flex items-center gap-2 text-[12.5px] text-muted">No older than
                            <input class="input mono h-9 w-24" bind:value={row.max_age} placeholder="7d" aria-label="Oldest backup used for {d.name}" />
                            <span>{d.backup ? '' : `(${d.name} has no backup schedule)`}</span>
                          </label>
                        {:else if row.mode === 'seed'}
                          <div class="flex flex-wrap items-center gap-2">
                            <select class="input h-9 w-36" bind:value={row.app} aria-label="App that runs the seed of {d.name}">
                              <option value="">app…</option>
                              {#each pvApps as a (a)}<option value={a}>{a}</option>{/each}
                            </select>
                            <input class="input mono h-9 min-w-48 flex-1" bind:value={row.command} placeholder="npm run seed" aria-label="Seed command for {d.name}" />
                          </div>
                        {:else}
                          <span class="text-[12.5px] text-faint">Starts without data.</span>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                  <p class="mt-2 text-[12.5px] text-muted">A backup is restored, or the seed runs as a one-off run of the preview's copy of the app (its image, env and links), once the preview's database is up. The database's page shows how it went.</p>
                  {#if pvTried && pvDataErr}<p role="alert" class="mt-1 text-[12.5px] text-bad">{pvDataErr}</p>{/if}
                </fieldset>
              {/if}
              {#if pvVolApps.length}
                <fieldset class="mt-5">
                  <legend class="label">Data in the preview's volumes</legend>
                  <ul class="mt-2 divide-y divide-line rounded-lg border border-line">
                    {#each pvVolApps as a (a.id)}
                      {@const row = pvVolRow(a.name)}
                      {@const vsvc = a.services.filter((s) => s.volumes > 0)}
                      <li class="px-4 py-3">
                        <div class="grid gap-3 sm:grid-cols-[10rem_12rem_1fr] sm:items-center">
                          <span class="mono text-[13.5px] font-medium">{a.name}</span>
                          <select class="input h-9" value={row.on ? 'volumes' : 'empty'} onchange={(e) => (row.on = e.currentTarget.value === 'volumes')} aria-label="Volumes of {a.name} in previews">
                            <option value="empty">Empty</option>
                            <option value="volumes">Latest backup of {pvFrom}</option>
                          </select>
                          {#if row.on}
                            <label class="flex items-center gap-2 text-[12.5px] text-muted">No older than
                              <input class="input mono h-9 w-24" bind:value={row.max_age} placeholder="7d" aria-label="Oldest volume backup used for {a.name}" />
                              {#if !pvSizes[a.name]}<button type="button" class="text-accent hover:underline" onclick={() => loadSizes(a)}>Show sizes</button>{/if}
                            </label>
                          {:else}
                            <span class="text-[12.5px] text-faint">Volumes start empty.</span>
                          {/if}
                        </div>
                        {#if row.on}
                          <div class="mt-2 flex flex-wrap gap-x-4 gap-y-1 sm:pl-[10.75rem]">
                            {#each vsvc as s (s.name)}
                              <label class="flex items-center gap-1.5 text-[12.5px]">
                                <input type="checkbox" checked={!row.skip.includes(s.name)} onchange={(e) => (row.skip = e.currentTarget.checked ? row.skip.filter((x) => x !== s.name) : [...row.skip, s.name])} />
                                <span class="mono">{s.name}</span>
                                {#if pvSizes[a.name]}<span class="text-faint">{s.name in pvSizes[a.name] ? (pvSizes[a.name][s.name] ? bytes(pvSizes[a.name][s.name]) : 'size unknown') : 'no backup yet'}</span>{/if}
                              </label>
                            {/each}
                          </div>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                  <p class="mt-2 text-[12.5px] text-muted">The preview's copy of the app starts its services with volumes only after each one's newest backup is restored into its volumes; unchecked services start empty. The app's page shows how it went.</p>
                </fieldset>
              {/if}
              <p class="mt-3 flex items-center gap-2 text-[12.5px] text-muted"><Icon name="alert" class="size-3.5 text-warn" />Previews get the copied environment's secrets, so requests from forks are never deployed. Point the repository's webhook at the app's webhook URL.</p>
              {#if previewEnvs.length}<p class="mt-2 text-[12.5px] text-muted">Running now: {#each previewEnvs as e, i (e)}<a class="mono text-accent hover:underline" href={href.env(project, e)}>{e}</a>{#if p.branch_previews?.[e]}<span class="text-faint"> ({p.branch_previews[e].branch})</span>{/if}{i < previewEnvs.length - 1 ? ', ' : ''}{/each}</p>{/if}
            {/if}
            <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={pvBusy || !pvChanged}>{pvBusy ? 'Saving…' : 'Save previews'}</button></div>
          </form>
        </div>
      {:else if sec.id === 'cost'}
        <div id="ps-usage" class="scroll-mt-16">
          <ProjectUsage {project} />
        </div>
        <div id="ps-live-usage" class="scroll-mt-16">
          <LiveUsage {project} />
        </div>
        <div id="ps-costs" class="scroll-mt-16">
          <ProjectCosts {project} {p} saveBudget={(budget, msg) => put({ budget }, msg)} saveCosts={(costs, msg) => put({ costs }, msg)} />
        </div>
        <div id="ps-cost-reports" class="scroll-mt-16">
          <ProjectCostReports {project} />
        </div>
        <div id="ps-rightsizing" class="scroll-mt-16">
          <Rightsizing {project} />
        </div>
        <div id="ps-size-presets" class="scroll-mt-16">
          <SizePresets {project} />
        </div>
        <div id="ps-idle" class="scroll-mt-16">
          <IdleApps {p} save={(idle_days, msg) => put({ idle_days }, msg)} />
        </div>
        <div id="ps-traffic" class="scroll-mt-16">
          <ProjectTraffic {project} />
        </div>
        <div id="ps-dora" class="scroll-mt-16">
          <ProjectDORA {project} />
        </div>
      {:else if sec.id === 'notify'}
        {#if shown('digest')}
        <div id="ps-digest" class="scroll-mt-16 outline-none" tabindex="-1">
          <ProjectDigest {p} save={(digest, msg) => put({ digest }, msg)} />
        </div>
        {/if}
        {#if shown('webhooks')}
        <div id="ps-webhooks" class="scroll-mt-16 outline-none" tabindex="-1">
          <Webhooks {project} />
        </div>
        {/if}
        {#if shown('badges')}
        <div id="ps-badges" class="scroll-mt-16 outline-none" tabindex="-1">
          <Badges {project} />
        </div>
        {/if}
        {#if shown('shares')}
        <div id="ps-shares" class="scroll-mt-16 outline-none" tabindex="-1">
          <ShareLinks {project} />
        </div>
        {/if}
      {:else if sec.id === 'integrations'}
        {#if shown('ci')}
        <div id="ps-ci" class="scroll-mt-16 outline-none" tabindex="-1">
          <CITrust {project} />
        </div>
        {/if}
        {#if shown('log-drains')}
        <div id="ps-log-drains" class="scroll-mt-16 outline-none" tabindex="-1">
          <LogDrains {project} environments={p.environments.filter((e) => !isPreview(e))} />
        </div>
        {/if}
        {#if shown('gitops')}
        <div id="ps-gitops" class="scroll-mt-16 outline-none" tabindex="-1">
          <GitOps {project} />
        </div>
        {/if}
        <div id="ps-registry" class="scroll-mt-16">
          <ProjectRegistry {project} />
        </div>
      {:else if sec.id === 'danger'}
        <div id="ps-archive" class="scroll-mt-16">
          <ArchiveProject {project} />
        </div>
        <div id="ps-trash" class="scroll-mt-16">
          <Trash {p} save={(trash_days, msg) => put({ trash_days }, msg)} />
        </div>
        <div id="ps-delete" class="scroll-mt-16">
          <section class="mt-6 rounded-xl border border-bad/30 p-5" aria-labelledby="h-pdel">
            <h2 id="h-pdel" class="text-[14px] font-semibold text-bad">Delete project</h2>
            <div class="mt-2 flex flex-wrap items-center justify-between gap-3">
              <p class="text-[13px] text-muted">{empty ? 'Deletes the project, its environments and what its trash holds.' : 'Only an empty project can be deleted. Still in it:'}</p>
              <button type="button" class="btn-danger" disabled={!empty} onclick={() => { delPTyped = ''; delPRefused = false; delPOpen = true }}><Icon name="x" class="size-3.5" />Delete project</button>
            </div>
            {#if !empty}
              <!-- The last environment cannot be torn down, so its apps and
                   add-ons are linked: each is deleted on its own page. -->
              <ul class="mt-3 divide-y divide-line rounded-lg border border-line" aria-label="What is still in the project">
                {#each p.environments.filter((e) => count(e) > 0) as e (e)}
                  {@const c = inEnv(project, e)}
                  <li class="flex flex-wrap items-start justify-between gap-x-4 gap-y-2 px-4 py-3 text-[13px]">
                    <div class="min-w-0">
                      <p class="font-medium">{e}</p>
                      <ul class="mt-1 flex flex-wrap gap-x-4 gap-y-1">
                        {#each c.apps as a (a.id)}<li><a class="inline-flex items-center gap-1.5 text-accent hover:underline" href={href.app(a.id, 'config')}><Icon name="box" class="size-3.5" />{a.name}</a></li>{/each}
                        {#each c.dbs as d (d.id)}<li><a class="inline-flex items-center gap-1.5 text-accent hover:underline" href={href.db(d.id)}><Icon name="db" class="size-3.5" />{d.name}</a></li>{/each}
                      </ul>
                    </div>
                    {#if !cantDelete(e)}<button type="button" class="btn-outline h-8 text-[12.5px] text-bad" onclick={() => askDelEnv(e)}>Tear down {e}</button>{/if}
                  </li>
                {/each}
              </ul>
              <p class="mt-2 text-[12.5px] text-muted">Delete an app at the bottom of its Settings tab, then an add-on at the bottom of its Settings tab.</p>
            {/if}
          </section>
        </div>
      {/if}
      {#if more.length}
        <section class="mt-6 rounded-xl border border-dashed border-line p-5" aria-labelledby="h-more">
          <h2 id="h-more" class="text-[14px] font-semibold">More features</h2>
          <p class="mt-0.5 text-[12.5px] text-muted">Not set up in this project.</p>
          <ul class="mt-3 grid gap-2 sm:grid-cols-2">
            {#each more as c (c.id)}
              <li><button type="button" class="flex h-full w-full items-start gap-2.5 rounded-lg border border-line bg-surface px-3 py-2.5 text-left hover:bg-surface-2" onclick={() => addCard(c.id)}>
                <Icon name="plus" class="mt-0.5 size-3.5 shrink-0 text-accent" />
                <span class="min-w-0"><span class="block text-[13px] font-medium">{c.title}</span><span class="block text-[12.5px] text-muted">{c.add}</span></span>
              </button></li>
            {/each}
          </ul>
        </section>
      {/if}
    </div>
  </div>
</div>

<Modal bind:open={envOpen} wide title={copyResult ? `${copyResult.env} is ready` : 'Add environment'}>
  {#snippet children()}
    {#if copyResult}
      <ul class="grid gap-1.5 text-[13px] text-ink">
        {#each copyResult.created as x (x.id)}
          <li class="flex items-center gap-2"><Icon name={x.error ? 'x' : 'check'} class="size-3.5 {x.error ? 'text-bad' : 'text-ok'}" /><span class="chip !text-[10.5px]">{x.kind}</span><span class="mono">{x.id}</span>{#if x.error}<span class="text-bad">{x.error}</span>{/if}</li>
          {#each x.domains ?? [] as d (d)}<li class="ml-5.5 text-[12.5px]"><a class="mono text-accent hover:underline" href="https://{d}" target="_blank" rel="noopener">{d}</a></li>{/each}
          {#if x.dropped?.length}<li class="ml-5.5 text-[12px] text-warn">Left out without a domain: {x.dropped.join(', ')}</li>{/if}
        {:else}
          <li class="text-faint">Nothing to copy: the environment is empty.</li>
        {/each}
      </ul>
      <p class="mt-3 text-[12.5px]">Backups were not copied.{#if copyResult.created.some((x) => x.dropped?.length)} Settings that need a domain were left out where it says so: add a domain to those apps, then the settings again.{/if}</p>
      {#if copyResult.expires}<p class="mt-1 text-[12.5px] text-warn">Removed with its data at {new Date(copyResult.expires).toLocaleString()} unless extended.</p>{/if}
      {#if copyResult.data && Object.keys(copyResult.data).length}<p class="mt-1 text-[12.5px] text-muted">Data: {Object.entries(copyResult.data).map(([db, st]) => `${db} ${st}`).join(', ')}.</p>{/if}
    {:else}
      <form id="env-form" class="grid gap-5 text-ink" onsubmit={addEnv} novalidate>
        <Field label="Name" id="env-name" error={envTried ? envErr : ''} hint="e.g. staging, qa, demo.">
          <!-- svelte-ignore a11y_autofocus -->
          <input id="env-name" class="input mono" bind:value={envName} placeholder="staging" autocomplete="off" autofocus aria-invalid={envTried && !!envErr} />
        </Field>
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Start from</p>
          <Choice bind:value={envFrom} label="Start from" options={[
            { value: '', title: 'Empty', sub: 'Add apps yourself', icon: 'box' },
            ...p.environments.filter((e) => !isPreview(e)).map((e) => ({ value: e, title: `Copy of ${e}`, sub: `${plural(p.apps?.[e] ?? 0, 'app')}, ${plural(p.addons?.[e] ?? 0, 'add-on')}`, icon: 'copy' })),
          ]} />
        </div>
        {#if envFrom}<p class="-mt-2 text-[12.5px] text-muted">Same apps (image, variables, services) and databases, new and empty, linked like in {envFrom}. Without backups. {sys.info?.apps_domain ? `Web apps get their own addresses under ${sys.info.apps_domain}.` : 'Without domains: add new ones after the copy.'} Everything deploys right away.</p>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Remove after" id="env-ttl" hint="For demos, QA and agents: removed with its data when this runs out. You can extend it.">
              <select id="env-ttl" class="input" bind:value={envTTL}>{#each ttlChoices as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
            </Field>
            {#if p.previews?.data?.some((d) => d.mode && d.mode !== 'empty')}
              <div class="flex items-start gap-3 pt-6">
                <Toggle id="env-data" bind:checked={envData} label="Fill databases like previews" />
                <label for="env-data" class="text-[12.5px] text-muted">Fill the databases like previews do ({p.previews.data.filter((d) => d.mode && d.mode !== 'empty').map((d) => `${d.addon}: ${d.mode}`).join(', ')}).</label>
              </div>
            {/if}
          </div>
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if copyResult}
      <button type="button" class="btn-ghost" onclick={() => (envOpen = false)}>Close</button>
      <a class="btn-primary" href={href.env(project, copyResult.env)} onclick={() => (envOpen = false)}>Open {copyResult.env}</a>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (envOpen = false)}>Cancel</button>
      <button type="submit" form="env-form" class="btn-primary" disabled={envBusy}>{envBusy ? (envFrom ? 'Copying…' : 'Adding…') : envFrom ? 'Copy environment' : 'Add environment'}</button>
    {/if}
  {/snippet}
</Modal>

<Modal bind:open={extOpen} title={p?.ephemeral?.[extEnv] ? `Extend ${extEnv}` : `Remove ${extEnv} automatically`}>
  {#snippet children()}
    <div class="grid gap-4 text-ink">
      {#if p?.ephemeral?.[extEnv]}<p class="text-[13px] text-muted">It is removed with its data at {new Date(p.ephemeral[extEnv].expires).toLocaleString()} ({left(p.ephemeral[extEnv].expires)}).</p>
      {:else}<p class="text-[13px] text-muted">After this time, {extEnv} and everything in it, data included, is removed.</p>{/if}
      <Field label="Remove in" id="ext-ttl" hint="Counted from now.">
        <select id="ext-ttl" class="input" bind:value={extTTL}>{#each ttlChoices.filter((c) => c[0]) as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
      </Field>
    </div>
  {/snippet}
  {#snippet footer()}
    {#if p?.ephemeral?.[extEnv]}<button type="button" class="btn-ghost mr-auto" disabled={extBusy} onclick={() => doExtend('')}>Keep for good</button>{/if}
    <button type="button" class="btn-ghost" onclick={() => (extOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={extBusy} onclick={() => doExtend(extTTL)}>{p?.ephemeral?.[extEnv] ? 'Extend' : 'Set expiry'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delEnvOpen} title="Tear down {delEnv}?">
  {#snippet children()}
    <p>Deletes its {plural(p.apps?.[delEnv] ?? 0, 'app')} and {plural(p.addons?.[delEnv] ?? 0, 'add-on')}, then removes the environment. This cannot be undone. To confirm, type <b class="mono text-ink">{delEnv}</b>.</p>
    <input class="input mono mt-3" bind:value={delTyped} aria-label="Type the environment name to confirm" autocomplete="off" />
    {#if (p.addons?.[delEnv] ?? 0) + (p.apps?.[delEnv] ?? 0) > 0}
      <label class="mt-3 flex items-start gap-2.5 text-[13px] text-ink">
        <input type="checkbox" bind:checked={delPurge} class="mt-0.5 size-4 accent-[var(--bad)]" />
        <span>Also delete data on volumes<span class="block text-[12px] text-muted">Unchecked, the data stays on its nodes and a new environment with the same name picks it up again.</span></span>
      </label>
    {/if}
    {#if delEnvOpen}<DeleteImpact key="{delEnv}-{delPurge}" load={() => api.deleteEnvImpact(project, delEnv, delPurge)} onresult={(r) => (delEnvRefused = r === undefined || !!r?.refused)} />{/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delEnvOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelEnv} disabled={delBusy || delTyped !== delEnv || delEnvRefused}>{delBusy ? 'Tearing down…' : 'Tear down'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delPOpen} title="Delete project {project}?">
  {#snippet children()}
    <p>To confirm, type <b class="mono text-ink">{project}</b>.</p>
    <input class="input mono mt-3" bind:value={delPTyped} aria-label="Type the project name to confirm" autocomplete="off" />
    {#if delPOpen}<DeleteImpact key={project} load={() => api.deleteProjectImpact(project)} onresult={(r) => (delPRefused = r === undefined || !!r?.refused)} />{/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delPOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelProject} disabled={delPBusy || delPTyped !== project || delPRefused}>{delPBusy ? 'Deleting…' : 'Delete project'}</button>
  {/snippet}
</Modal>
<ConflictDialog bind:open={conflict} kind="project" name={project} partial busy={conflictBusy} onreload={conflictReload} onoverwrite={conflictSave} />
{/if}
