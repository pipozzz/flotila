<script>
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import PinButton from '../components/PinButton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Health from '../components/Health.svelte'
  import Tabs from '../components/Tabs.svelte'
  import Logs from '../components/Logs.svelte'
  import Shell from '../components/Shell.svelte'
  import Backups from '../components/Backups.svelte'
  import Metrics from '../components/Metrics.svelte'
  import History from '../components/History.svelte'
  import Notes from '../components/Notes.svelte'
  import RecentChanges from '../components/RecentChanges.svelte'
  import Copy from '../components/Copy.svelte'
  import DangerZone from '../components/DangerZone.svelte'
  import PointInTime from '../components/PointInTime.svelte'
  import RestoreDrills from '../components/RestoreDrills.svelte'
  import DbRefresh from '../components/DbRefresh.svelte'
  import DbImport from '../components/DbImport.svelte'
  import Dumps from '../components/Dumps.svelte'
  import SwitchApps from '../components/SwitchApps.svelte'
  import DbUpgrade from '../components/DbUpgrade.svelte'
  import DbMove from '../components/DbMove.svelte'
  import DbUpdates from '../components/DbUpdates.svelte'
  import Replicas from '../components/Replicas.svelte'
  import PendingChanges from '../components/PendingChanges.svelte'
  import FreezeBanner from '../components/FreezeBanner.svelte'
  import ArchivedBanner from '../components/ArchivedBanner.svelte'
  import Insights from '../components/Insights.svelte'
  import RedisInsights from '../components/RedisInsights.svelte'
  import PgMaintenance from '../components/PgMaintenance.svelte'
  import DatabasePicker from '../components/DatabasePicker.svelte'
  import IndexAdvice from '../components/IndexAdvice.svelte'
  import PgExtensions from '../components/PgExtensions.svelte'
  import DbParams from '../components/DbParams.svelte'
  import MySQLInsights from '../components/MySQLInsights.svelte'
  import MongoInsights from '../components/MongoInsights.svelte'
  import RabbitInsights from '../components/RabbitInsights.svelte'
  import QdrantInsights from '../components/QdrantInsights.svelte'
  import RedpandaInsights from '../components/RedpandaInsights.svelte'
  import PreviewData from '../components/PreviewData.svelte'
  import PasswordRotation from '../components/PasswordRotation.svelte'
  import { api } from '../lib/api.js'
  import DbUsers from '../components/DbUsers.svelte'
  import InnerDatabases from '../components/InnerDatabases.svelte'
  import TempCredentials from '../components/TempCredentials.svelte'
  import SqlConsole from '../components/SqlConsole.svelte'
  import SchemaBrowser from '../components/SchemaBrowser.svelte'
  import S3Browser from '../components/S3Browser.svelte'
  import VolumeSizes from '../components/VolumeSizes.svelte'
  import DbHealth from '../components/DbHealth.svelte'
  import DbSummary from '../components/DbSummary.svelte'
  import Modal from '../components/Modal.svelte'
  import LinkApps from '../components/LinkApps.svelte'
  import { linkToApps, linkSummary, validEnv } from '../lib/dblinks.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { trashed } from '../lib/undo.js'
  import { credFields, instanceHealth, dbHealth, dbKind, dbNoun, splitId, redisLike } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import ActionMenu from '../components/ActionMenu.svelte'
  import ShowAsCode from '../components/ShowAsCode.svelte'
  import DbConnect from '../components/DbConnect.svelte'
  import { connectKinds } from '../lib/connstrings.js'

  let { id, tab, note = '', move = '', member = 0 } = $props()
  // The database the insights are of: one inside the add-on; '': its main one.
  let insDb = $state(null)
  $effect(() => { id; insDb = null })
  const sum = $derived(fleet.dbs.find((d) => d.id === id))
  const ids = $derived(splitId(id))
  let detail = $state(null)
  let error = $state(null)
  let allocs = $state([])
  let creds = $state(null)
  let reveal = $state(false)

  const load = () => api.db(id).then((d) => { detail = d; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    let alive = true
    const poll = () => api.status('addons', id).then((s) => alive && (allocs = s)).catch(() => {})
    poll()
    const t = setInterval(() => !document.hidden && poll(), 5000)
    return () => { alive = false; clearInterval(t) }
  })
  const k = $derived(dbKind[sum?.kind ?? detail?.addon?.kind] ?? { label: sum?.kind, short: '?', color: '#64748b' })
  // "database" or "service" (NATS, S3, …) in sentences about this record (#896).
  const noun = $derived(dbNoun(sum?.kind ?? detail?.addon?.kind))
  const Noun = $derived(noun[0].toUpperCase() + noun.slice(1))
  // flotila proxy: the usual local port of the kind (the CLI's default).
  const proxyPorts = { postgres: 5432, mysql: 3306, mariadb: 3306, mongodb: 27017, redis: 6379, valkey: 6379, clickhouse: 8123, libsql: 8080, meilisearch: 7700, nats: 4222, s3: 3900, rabbitmq: 5672, qdrant: 6333, redpanda: 9092 }
  const proxyCmd = $derived(`flotila proxy ${id.replaceAll('--', '/')}`)
  const clientName = $derived({ postgres: 'psql', mysql: 'mysql', mariadb: 'mariadb', mongodb: 'mongosh', redis: 'redis-cli', valkey: 'valkey-cli' }[detail?.addon?.kind] ?? 'a command')
  const proxyPort = $derived(proxyPorts[detail?.addon?.kind] ?? 8080)
  // Kinds the SQL console runs queries in (POST /api/addons/{id}/query).
  const consoleKinds = ['postgres', 'mysql', 'mariadb', 'redis', 'valkey']
  // Like the app page: a tab with several pages shows them in a second row.
  const page = (key, label, icon) => ({ key, label, icon, href: key === 'overview' ? href.db(id) : href.db(id, key) })
  const kindNow = $derived(sum?.kind ?? detail?.addon?.kind)
  const groups = $derived([
    { pages: [page('overview', 'Overview', 'grid')] },
    { label: 'Insights', icon: 'chart', pages: [
      ['postgres', 'mysql', 'mariadb', 'redis', 'valkey', 'mongodb', 'rabbitmq', 'qdrant', 'redpanda'].includes(kindNow) && can.deploy(id)
        && page('insights', ['postgres', 'mysql', 'mariadb'].includes(kindNow) ? 'Queries' : 'Engine', 'chart'),
      page('metrics', 'Metrics', 'chart'),
    ] },
    { label: 'Data', icon: 'db', pages: [
      ['postgres', 'mysql', 'mariadb'].includes(kindNow) && can.deploy(id) && page('schema', 'Schema', 'list'),
      kindNow === 's3' && can.deploy(id) && page('browser', 'Browser', 'layers'),
      consoleKinds.includes(kindNow) && can.deploy(id) && page('console', 'Console', 'code'),
      can.admin(id) && page('shell', 'Shell', 'terminal'),
    ] },
    { pages: [!k.noBackup && page('backups', 'Backups', 'shield')] },
    { pages: [page('logs', 'Logs', 'logs')] },
    { pages: [can.deploy(id) && page('settings', 'Settings', 'settings')] },
  ].map((g) => ({ ...g, pages: g.pages.filter(Boolean) })).filter((g) => g.pages.length)
    .map((g) => (g.pages.length > 1 ? g : { ...g, label: g.pages[0].label, icon: g.pages[0].icon })))
  const tabs = $derived(groups.flatMap((g) => g.pages))
  let revealBtn = $state()
  async function loadCreds() {
    try {
      creds = await api.dbCredentials(id)
      // The button that asked is gone: keep keyboard focus in the card.
      queueMicrotask(() => revealBtn?.focus())
    } catch (e) { toast(e.message, 'bad') }
  }
  // "Link an app" (#603): the same picker as the database form; one PATCH
  // per chosen app, each result listed in the dialog.
  let linkOpen = $state(false)
  let linkPicks = $state({})
  let linkBusy = $state(false)
  let linkResults = $state([])
  const linkChosen = $derived(Object.entries(linkPicks).filter(([, p]) => p.on))
  const linkBad = $derived(linkChosen.some(([, p]) => !validEnv(p.env.trim())))
  function openLink() { linkPicks = {}; linkResults = []; linkOpen = true }
  async function linkApps() {
    linkBusy = true
    try {
      const d = detail.addon
      linkResults = await linkToApps({ id, name: d.name, kind: d.kind }, linkChosen.map(([app, p]) => ({ app, env: p.env.trim() })))
      const ok = linkSummary(linkResults)
      if (ok) toast(ok)
      if (!linkResults.some((r) => r.status === 'failed')) linkOpen = false
      else linkPicks = Object.fromEntries(Object.entries(linkPicks).map(([a, p]) => [a, { ...p, on: linkResults.some((r) => r.app === a && r.status === 'failed') }]))
      load(); refresh()
    } finally { linkBusy = false }
  }
  const mask = (s) => (reveal ? s : s.replace(/:([^:@/]+)@/, ':••••••••@'))

  // A point-in-time restore: its progress until the database starts.
  const origin = $derived(detail?.addon?.origin)
  let originLogs = $state('')
  $effect(() => {
    if (!origin) return
    let alive = true
    const poll = async () => {
      try {
        const r = await api.dbOrigin(id)
        if (!alive) return
        originLogs = r.logs ?? ''
        if (r.origin?.status !== origin.status) { load(); refresh() }
      } catch {}
    }
    poll()
    const t = setInterval(() => origin.status === 'restoring' && !document.hidden && poll(), 4000)
    return () => { alive = false; clearInterval(t) }
  })
  // A major version upgrade into this database: its steps until ready.
  const upgrade = $derived(detail?.addon?.upgrade)
  const upgrading = $derived(upgrade && ['backing_up', 'starting', 'copying'].includes(upgrade.status))
  let upgradeLogs = $state('')
  let upgradeNow = $state(null)
  $effect(() => {
    if (!upgrade) return
    let alive = true
    const poll = async () => {
      try {
        const r = await api.dbUpgrade(id)
        if (!alive) return
        upgradeLogs = r.logs ?? ''
        upgradeNow = r.upgrade
        if (r.upgrade?.status !== upgrade.status) { load(); refresh() }
      } catch {}
    }
    poll()
    const t = setInterval(() => upgrading && !document.hidden && poll(), 3000)
    return () => { alive = false; clearInterval(t) }
  })
  const upgradeSteps = [['backing_up', 'Backup of the old database'], ['starting', 'New database starts'], ['copying', 'Copy and row counts'], ['ready', 'Ready to switch'], ['switched', 'Apps switched']]
  const stepState = (u, key) => {
    const order = upgradeSteps.map(([k]) => k)
    const at = order.indexOf(u.status === 'failed' ? (u.tables?.length ? 'copying' : 'starting') : u.status)
    const i = order.indexOf(key)
    if (key === 'backing_up' && !u.backup) return 'skip'
    if (u.status === 'failed' && i === at) return 'failed'
    return i < at ? 'done' : i === at ? (key === 'ready' || key === 'switched' ? 'done' : 'now') : 'todo'
  }
  // The header (#606): Back up now as the one primary action while backups
  // are on (else Edit), the rest in "⋯".
  let codeOpen = $state(false)
  // Connect (#797): connection strings for clients and frameworks.
  let connectOpen = $state(false)
  let moveOpen = $state(false)
  let asked = '' // a link with ?move=<node> opens the dialog once
  $effect(() => { if (move && canMove && asked !== move) { asked = move; moveOpen = true } })
  const canMove = $derived(can.admin(id) && ['postgres', 'mysql', 'mariadb', 'mongodb'].includes(detail?.addon?.kind) && (!detail.addon.move || detail.addon.move.status === 'stopped') && !upgrading && (!origin || origin.status === 'ready'))
  let tempKey = $state(0)
  const canConnect = $derived(can.deploy(id) && connectKinds.includes(sum?.kind ?? detail?.addon?.kind))
  const canBackup = $derived(can.deploy(id) && !k.noBackup && !!detail?.addon?.backup)
  const menu = $derived([
    can.deploy(id) && canBackup && { label: 'Edit settings', icon: 'settings', href: href.editDB(id) },
    !k.noBackup && { label: detail?.addon?.backup ? 'Snapshots and restore' : 'Backups', icon: 'shield', href: href.db(id, 'backups') },
    tabs.some((t) => t.key === 'console') && { label: 'Query console', icon: 'code', href: href.db(id, 'console') },
    canConnect && { label: 'Connect…', icon: 'link', dialog: true, title: 'Connection strings for clients and frameworks', onclick: () => (connectOpen = true) },
    canMove && { label: 'Move…', icon: 'pin', dialog: true, title: 'Move the data to another node or node pool', onclick: () => (moveOpen = true) },
    { label: 'Copy the proxy command', icon: 'terminal', title: proxyCmd, onclick: () => navigator.clipboard?.writeText(proxyCmd).then(() => toast('Copied: ' + proxyCmd), () => toast('Could not copy', 'bad')) },
    can.deploy(id) && { label: 'Show as code…', icon: 'code', dialog: true, title: `flotila.yaml, CLI, curl and Terraform for this ${noun}`, onclick: () => (codeOpen = true) },
    { label: 'Copy the ID', icon: 'copy', title: id, onclick: () => navigator.clipboard?.writeText(id).then(() => toast('Copied ' + id), () => toast('Could not copy', 'bad')) },
  ])
  let backingUp = $state(false)
  async function backupNow() {
    backingUp = true
    try { await api.backupNow(id); toast('Backup started') } catch (e) { toast(e.message, 'bad') } finally { backingUp = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'medium' })
</script>

{#if error && !detail}
  <ErrorState {error} retry={load} what="the {noun}" />
{:else}
  {#if error}<ErrorState {error} retry={load} what="the {noun}" compact class="mb-4" />{/if}
  <div class="animate-rise max-sm:contents">
    <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
      <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{ids.project}</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{ids.environment}</a><Icon name="chevron" class="size-3 text-faint" />
      <span aria-current="page" class="text-ink">{ids.name}</span>
    </nav>
    <div class="mt-3 flex flex-wrap items-center gap-4 max-sm:contents">
      <div class="flex items-center gap-4 max-sm:mt-3 max-sm:min-w-0">
      <span aria-hidden="true" class="mono flex size-12 items-center justify-center rounded-2xl text-[15px] font-bold text-white" style="background:linear-gradient(135deg,{k.color},color-mix(in oklab,{k.color} 60%,black));box-shadow:0 10px 24px -10px {k.color}">{k.short}</span>
      <div>
        <div class="flex flex-wrap items-center gap-3">
          <h1 class="text-[26px] font-semibold leading-tight tracking-tight">{sum?.name ?? ids.name}</h1>
          <HelpLink key="page.db" />
          {#if sum}<Health health={dbHealth(sum)} size="lg" />{/if}
          <PinButton type="addon" {id} title={sum?.name ?? ids.name} label="{noun} {sum?.name ?? ids.name}" />
        </div>
        <p class="mt-1 text-[13px] text-muted">{k.label} {sum?.version}{#if sum?.node}{' '}· node <span class="mono">{sum.node}</span>{/if}</p>
      </div>
      </div>
      <div class="ml-auto flex items-center gap-2 max-sm:sticky max-sm:top-14 max-sm:z-10 max-sm:-mx-4 max-sm:mt-3 max-sm:bg-bg/90 max-sm:px-4 max-sm:py-2 max-sm:backdrop-blur-xl">
        {#if canBackup}<button type="button" class="btn-primary" onclick={backupNow} disabled={backingUp} title="Start a backup now, besides the schedule"><Icon name="upload" class="size-3.5" />{backingUp ? 'Starting…' : 'Back up now'}</button>
        {:else if can.deploy(id)}<a class="btn-outline" href={href.editDB(id)}><Icon name="settings" class="size-3.5" />Edit</a>{/if}
        <ActionMenu label="More actions for {sum?.name ?? ids.name}" items={menu} />
        <ShowAsCode kind="addon" {id} button={false} bind:open={codeOpen} />
        <DbConnect {id} kind={sum?.kind ?? detail?.addon?.kind} pooler={!!detail?.addon?.pooler} {creds} bind:open={connectOpen} onmade={() => tempKey++} />
      </div>
    </div>
  </div>

  <!-- The summary first, above the banners (#708), like the app page's:
       how to connect, who uses it, backups, size and version. -->
  {#if tab === 'overview' || !tabs.some((t) => t.key === tab)}
    <DbSummary {id} limit={detail?.redis_limit} db={detail?.addon} {sum} linked={detail?.linked_apps ?? []} onlink={detail ? openLink : null} class="mt-5" />
  {/if}

  <FreezeBanner {id} />
  <ArchivedBanner project={id.split('--')[0]} />
  <PendingChanges {id} />

  {#if origin}
    {@const src = splitId(origin.addon)}
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-origin" aria-live="polite">
      <div class="flex flex-wrap items-center gap-3 px-5 py-3 {origin.status === 'failed' ? 'bg-bad/[.06]' : origin.status === 'restoring' ? 'bg-info/[.06]' : ''}">
        <span class={origin.status === 'failed' ? 'text-bad' : origin.status === 'restoring' ? 'text-info' : 'text-ok'}><Icon name={origin.status === 'failed' ? 'x' : origin.status === 'restoring' ? 'rotate' : 'clock'} class="size-4 {origin.status === 'restoring' ? 'animate-spin' : ''}" /></span>
        <h2 id="h-origin" class="text-[13.5px] font-medium">
          {origin.status === 'restoring' ? 'Restoring' : origin.status === 'failed' ? 'Restore failed:' : 'Restored'} from <a class="text-accent hover:underline" href={href.db(origin.addon)}>{src.name}</a> as of {origin.time && !origin.time.startsWith('0001') ? when(origin.time) : 'the end of its archive'}
        </h2>
        {#if origin.status === 'failed'}<span class="text-[12.5px] text-bad">{origin.error}</span>{/if}
        {#if origin.status === 'restoring'}<span class="text-[12.5px] text-muted">The database starts when the data is in place, then replays the WAL.</span>{/if}
      </div>
      {#if origin.status !== 'ready' && originLogs}
        <pre class="mono max-h-60 overflow-auto bg-[#07090d] p-4 text-[12px] leading-[1.6] text-[#c9d3df]">{originLogs}</pre>
      {/if}
      {#if origin.status === 'failed'}<p class="border-t border-line px-5 py-2.5 text-[12.5px] text-muted">Delete this database with its data (Settings) and try again, e.g. with another moment.</p>{/if}
    </section>
  {/if}

  {#if upgrade}
    {@const u = upgradeNow ?? upgrade}
    {@const src = splitId(u.from)}
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-upgrade" aria-live="polite">
      <div class="flex flex-wrap items-center gap-3 px-5 py-3 {u.status === 'failed' ? 'bg-bad/[.06]' : upgrading ? 'bg-info/[.06]' : ''}">
        <span class={u.status === 'failed' ? 'text-bad' : upgrading ? 'text-info' : 'text-ok'}><Icon name={u.status === 'failed' ? 'x' : upgrading ? 'rotate' : 'check'} class="size-4 {upgrading ? 'animate-spin' : ''}" /></span>
        <h2 id="h-upgrade" class="text-[13.5px] font-medium">
          {u.status === 'failed' ? 'Upgrade failed' : upgrading ? 'Upgrading' : 'Upgraded'} from <a class="text-accent hover:underline" href={href.db(u.from)}>{src.name}</a> ({u.from_version} → {detail.addon.version})
        </h2>
        {#if u.status === 'failed'}<span class="text-[12.5px] text-bad">{u.error}</span>{/if}
        {#if u.status === 'switched' && u.error}<span class="text-[12.5px] text-warn">{u.error}</span>{/if}
      </div>
      <ol class="flex flex-wrap gap-x-5 gap-y-2 border-t border-line px-5 py-3 text-[12.5px]">
        {#each upgradeSteps as [key, label] (key)}
          {@const st = stepState(u, key)}
          {#if st !== 'skip' && !(key === 'switched' && st === 'todo' && !u.switch && u.status === 'ready')}
            <li class="flex items-center gap-1.5 {st === 'done' ? 'text-ok' : st === 'now' ? 'text-info' : st === 'failed' ? 'text-bad' : 'text-faint'}">
              <Icon name={st === 'done' ? 'check' : st === 'failed' ? 'x' : st === 'now' ? 'rotate' : 'clock'} class="size-3.5 {st === 'now' ? 'animate-spin' : ''}" />{label}
            </li>
          {/if}
        {/each}
      </ol>
      {#if u.tables?.length}
        <details class="border-t border-line px-5 py-2.5 text-[12.5px]" open={u.status === 'failed'}>
          <summary class="cursor-pointer text-muted">{u.tables.length} tables checked{u.tables.some((t) => t.source !== t.target) ? ` · ${u.tables.filter((t) => t.source !== t.target).length} differ` : ' · row counts match'}</summary>
          <div class="overflow-x-auto">
            <table class="mt-2 w-full max-w-xl text-left">
              <thead><tr class="text-faint"><th class="py-1 font-medium">Table</th><th class="py-1 text-right font-medium">{src.name}</th><th class="py-1 text-right font-medium">{detail.addon.name}</th></tr></thead>
              <tbody>{#each u.tables as t (t.name)}<tr class={t.source !== t.target ? 'text-bad' : ''}><td class="mono py-0.5">{t.name}</td><td class="mono py-0.5 text-right">{t.source < 0 ? '–' : t.source}</td><td class="mono py-0.5 text-right">{t.target < 0 ? '–' : t.target}</td></tr>{/each}</tbody>
            </table>
          </div>
        </details>
      {/if}
      {#if u.status === 'ready'}<p class="border-t border-line px-5 py-2.5 text-[12.5px] text-muted">Check passed. Point the apps here below; {src.name} keeps running until you delete it.</p>{/if}
      {#if u.status === 'switched'}<p class="border-t border-line px-5 py-2.5 text-[12.5px] text-muted">{u.switched?.length ? `Switched: ${u.switched.map((a) => splitId(a).name).join(', ')}.` : 'No app used ' + src.name + '.'} Delete {src.name} once you no longer need it to go back.</p>{/if}
      {#if u.status === 'failed'}<p class="border-t border-line px-5 py-2.5 text-[12.5px] text-muted">{src.name} was not changed. Delete this database with its data (Settings) and start the upgrade again.</p>{/if}
      {#if (upgrading || u.status === 'failed') && upgradeLogs}
        <pre class="mono max-h-60 overflow-auto bg-[#07090d] p-4 text-[12px] leading-[1.6] text-[#c9d3df]">{upgradeLogs}</pre>
      {/if}
    </section>
  {/if}

  <div class="mt-6"><Tabs {groups} active={tabs.some((t) => t.key === tab) ? tab : 'overview'} /></div>

  <div class="mt-6">
    {#if tab === 'logs'}
      {@const sid = splitId(id)}
      <p class="mb-2 text-[12.5px] text-muted">Live output of the running instances, and what the last failed ones wrote. Older lines, all instances and search: <a class="text-accent hover:underline" href={href.logs({ project: sid.project, environment: sid.environment, app: sid.name })}>central logs</a>.</p>
      <Logs kind="addons" {id} {allocs} />
    {:else if tab === 'shell' && can.admin(id)}
      <Shell kind="addons" {id} {allocs} />
    {:else if tab === 'console' && can.deploy(id)}
      <SqlConsole {id} kind={sum?.kind ?? detail?.addon?.kind} />
    {:else if tab === 'schema' && can.deploy(id)}
      <SchemaBrowser {id} kind={sum?.kind ?? detail?.addon?.kind} />
    {:else if tab === 'browser' && can.deploy(id)}
      <S3Browser {id} />
    {:else if tab === 'insights' && redisLike(sum?.kind ?? detail?.addon?.kind)}
      <RedisInsights {id} />
    {:else if tab === 'insights' && ['mysql', 'mariadb'].includes(sum?.kind ?? detail?.addon?.kind)}
      <div class="mb-3 empty:hidden"><DatabasePicker {id} kind={sum?.kind ?? detail?.addon?.kind} field="ins-db" bind:value={insDb} label /></div>
      {#if insDb !== null}{#key insDb}<MySQLInsights {id} database={insDb} />{/key}{/if}
    {:else if tab === 'insights' && (sum?.kind ?? detail?.addon?.kind) === 'mongodb'}
      <MongoInsights {id} />
    {:else if tab === 'insights' && (sum?.kind ?? detail?.addon?.kind) === 'rabbitmq'}
      <RabbitInsights {id} />
    {:else if tab === 'insights' && (sum?.kind ?? detail?.addon?.kind) === 'qdrant'}
      <QdrantInsights {id} />
    {:else if tab === 'insights' && (sum?.kind ?? detail?.addon?.kind) === 'redpanda'}
      <RedpandaInsights {id} />
    {:else if tab === 'insights'}
      <div class="grid gap-4">
        <div class="empty:hidden"><DatabasePicker {id} kind={sum?.kind ?? detail?.addon?.kind} field="ins-db" bind:value={insDb} label /></div>
        {#if insDb !== null}
          {#key insDb}
            <Insights {id} database={insDb} enabled={!!detail?.addon?.insights} />
            {#if (sum?.kind ?? detail?.addon?.kind) === 'postgres'}<IndexAdvice {id} database={insDb} />{/if}
          {/key}
        {/if}
        <PgMaintenance {id} />
      </div>
    {:else if tab === 'backups' && !k.noBackup}
      {#if detail}
        <Backups o={{ kind: 'addons', id, name: detail.addon.name, engine: detail.addon.kind, backup: detail.addon.backup, peers: detail.peers ?? [id], editHref: href.editDB(id, 'backup'), masking: !!detail.addon.masking?.length,
          target: `${detail.addon.name} (${ids.project} / ${ids.environment})`,
          warn: redisLike(detail.addon.kind) ? 'All keys are replaced by the ones in the backup. Apps stay connected.'
            : detail.addon.kind === 'libsql' ? 'All tables and views are replaced by the ones in the backup, in one transaction. Apps stay running.'
            : detail.addon.kind === 'mongodb' ? 'Collections in the backup are dropped and re-created; current data in them is replaced. Apps stay running.'
            : 'Tables in the backup are dropped and re-created; current data in them is replaced. Apps stay running.' }} />
        {#if detail.addon.kind === 'postgres' && detail.addon.backup?.pitr}
          <div class="mt-6"><PointInTime {id} name={detail.addon.name} /></div>
        {/if}
        <div class="mt-6"><RestoreDrills {id} hasBackup={!!detail.addon.backup} /></div>
        <div class="mt-6"><DbRefresh {id} /></div>
        {#if ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey'].includes(detail.addon.kind)}
          <div class="mt-6"><DbImport {id} name={detail.addon.name} kind={detail.addon.kind} /></div>
        {/if}
        {#if ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey', 'libsql'].includes(detail.addon.kind)}
          <div class="mt-6"><Dumps {id} kind={detail.addon.kind} hasBackup={!!detail.addon.backup} /></div>
        {/if}
      {:else}
        <div class="card h-40 animate-pulse"></div>
      {/if}
    {:else if tab === 'metrics'}
      <Metrics kind="addons" {id} />
      <section class="mt-6" aria-labelledby="h-hist">
        <h2 id="h-hist" class="mb-1 text-[15px] font-semibold">History</h2>
        <History kind="addons" {id} />
      </section>
      <VolumeSizes kind="addons" {id} class="mt-6" />
    {:else if tab === 'settings' && can.deploy(id)}
      <!-- What is set up once: who may use it, the engine, the version. -->
      <div class="grid gap-6 lg:grid-cols-2">
        <DbUsers db={id} />
        {#if ['postgres', 'mysql', 'mariadb'].includes(sum?.kind ?? detail?.addon?.kind)}<InnerDatabases db={id} />{/if}
        {#if ['postgres', 'mysql', 'mariadb'].includes(sum?.kind ?? detail?.addon?.kind) && can.deploy(id)}{#key tempKey}<TempCredentials db={id} kind={sum?.kind ?? detail?.addon?.kind} />{/key}{/if}
        {#if (sum?.kind ?? detail?.addon?.kind) === 'postgres' && can.deploy(id)}<PgExtensions {id} />{/if}
        {#if ['postgres', 'mysql', 'mariadb', 'mongodb', 'redis', 'valkey'].includes(sum?.kind ?? detail?.addon?.kind) && can.deploy(id)}<DbParams {id} />{/if}
        {#if detail && ['postgres', 'mysql', 'mariadb', 'redis', 'valkey'].includes(detail.addon.kind) && !detail.addon.replicas}
          <PasswordRotation {id} kind={detail.addon.kind} linked={detail.linked_apps?.length ?? 0} onrotated={() => { creds = null; reveal = false }} />
        {/if}
        {#if detail && !upgrading && (!origin || origin.status === 'ready')}
          <div class="lg:col-span-2"><DbUpdates {id} onchange={load} /></div>
        {/if}
        {#if can.admin(id) && detail && ['postgres', 'mysql', 'mariadb'].includes(detail.addon.kind) && !upgrading && upgrade?.status !== 'failed' && (!origin || origin.status === 'ready')}
          <div class="lg:col-span-2"><DbUpgrade {id} db={detail.addon} /></div>
        {/if}
        {#if !origin && !upgrade && can.deploy(id) && detail && (!origin || origin.status === 'ready') && (!upgrade || ['ready', 'switched'].includes(upgrade.status))}
          <div class="lg:col-span-2"><SwitchApps {id} name={detail.addon.name} peers={detail.peers ?? []} from={origin?.addon ?? upgrade?.from ?? ''} done={load} /></div>
        {/if}
        {#if can.admin(id) && detail && detail.linked_apps?.length}
          <p class="lg:col-span-2 rounded-xl border border-line px-5 py-4 text-[13px] text-muted">To delete this {noun}, unlink it from {detail.linked_apps.map((a) => splitId(a).name).join(', ')} first (Edit app → Add-ons).</p>
        {:else if can.admin(id) && detail}
          <div class="lg:col-span-2">
            <DangerZone what={noun} name={detail.addon.name} dataLabel="Also delete the data (the {noun} volume)"
              trashDays={ids.project ? (fleet.projects.find((x) => x.name === ids.project)?.trash_days ?? 7) : 0} canSkip={can.admin(id)} preview={(purge, final) => api.deleteDBImpact(id, purge, final)}
              ondelete={async (purge, final) => { await api.deleteDB(id, purge, final); if (final || !ids.project || (fleet.projects.find((x) => x.name === ids.project)?.trash_days ?? 7) === 0) toast(`${Noun} ${detail.addon.name} deleted`); else trashed(ids.project, id, `${Noun} ${detail.addon.name} moved to the trash`, can.admin(id), refresh); await refresh(); go(href.env(ids.project, ids.environment)) }} />
          </div>
        {/if}
      </div>
    {:else}
      <PreviewData {id} />
      <div class="mt-6 grid gap-6 lg:grid-cols-2">
        <section class="card overflow-hidden lg:col-span-2" aria-labelledby="h-inst">
          <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-line px-5 py-3">
            <h2 id="h-inst" class="text-[14px] font-semibold">Instance</h2>
            {#if detail?.addon}
              <span class="text-[12.5px] text-muted">{detail.addon.cpu ? `${detail.addon.cpu} MHz` : 'default CPU'} · {detail.addon.memory_mb ? `${detail.addon.memory_mb} MB` : 'default memory'}</span>
              <span class="text-[12.5px] text-muted">{#if detail.addon.replicas}{detail.addon.replicas + 1} servers (primary and {detail.addon.replicas === 1 ? 'a replica' : `${detail.addon.replicas} replicas`}), each on its own volume <span class="mono">{id}-data[-n]</span>{:else}data on volume <span class="mono">{id}-data</span>{#if sum?.node}{' '}on <span class="mono">{sum.node}</span>{/if}{/if}</span>
              {#if detail.addon.pooler}<span class="text-[12.5px] text-muted">PgBouncer ({detail.addon.pooler.mode}, pool {detail.addon.pooler.pool_size}) at <span class="mono">{id}--pool</span></span>{/if}
            {/if}
          </div>
          {#if allocs.filter((a) => a.status !== 'complete').length}
            <div class="overflow-x-auto">
              <table class="w-full text-[12.5px]">
                <thead><tr class="text-left [&>th]:label [&>th]:px-5 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Instance</th><th scope="col">Node</th><th scope="col">Status</th><th scope="col">Version</th></tr></thead>
                <tbody class="divide-y divide-line">
                  {#each allocs.filter((a) => a.status !== 'complete') as a (a.id)}
                    <tr>
                      <td class="mono px-5 py-2">{a.id}{#if detail?.addon?.replicas || detail?.addon?.pooler}<span class="ml-2 text-faint">{a.service}</span>{/if}</td>
                      <td class="mono px-5 py-2 text-muted">{a.node}</td>
                      <td class="px-5 py-2"><Health health={instanceHealth(a)} /></td>
                      <td class="mono px-5 py-2 text-muted">v{a.version}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {:else}
            <p class="px-5 py-4 text-[13px] text-faint">Not running.</p>
          {/if}
        </section>
        {#if ['postgres', 'mysql', 'mariadb'].includes(sum?.kind ?? detail?.addon?.kind)}<DbHealth {id} class="lg:col-span-2" />{/if}
        {#if detail?.addon && (canMove || detail.addon.move || detail.addon.moves)}<DbMove {id} db={detail.addon} node={sum?.node} {noun} to={move === '*' ? '' : move} server={member} bind:open={moveOpen} onchange={load} />{/if}
        {#if detail?.addon?.replicas}<Replicas {id} kind={detail.addon.kind} failover={detail.addon.failover} failovers={detail.addon.failovers ?? []} onchange={load} />{/if}
        <section class="card p-5" aria-labelledby="h-conn">
          <div class="flex items-center justify-between">
            <h2 id="h-conn" class="text-[14px] font-semibold">Connection</h2>
            <div class="flex items-center gap-1">
            {#if canConnect}<button type="button" class="btn-outline h-7 text-[12px]" aria-haspopup="dialog" aria-expanded={connectOpen} onclick={() => (connectOpen = true)}><Icon name="link" class="size-3.5" />Connect…</button>{/if}
            {#if creds}<button bind:this={revealBtn} type="button" class="btn-ghost h-7 text-[12px]" aria-pressed={reveal} onclick={() => (reveal = !reveal)}><Icon name="eye" class="size-3.5" />{reveal ? 'Hide' : 'Reveal'}</button>{/if}
            </div>
          </div>
          {#if creds}
            <dl class="mt-3 space-y-2 text-[13px]">
              {#if creds.url}<div class="flex items-center gap-2 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1"><code class="min-w-0 flex-1 truncate">{mask(creds.url)}</code><Copy text={creds.url} label="Copy URL" /></div>{/if}
              {#if creds.native_url}<div class="flex items-center gap-2 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1"><code class="min-w-0 flex-1 truncate">{mask(creds.native_url)}</code><Copy text={creds.native_url} label="Copy native URL" /></div>{/if}
              {#if creds.management_url}<div class="flex items-center gap-2 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1"><code class="min-w-0 flex-1 truncate">{mask(creds.management_url)}</code><Copy text={creds.management_url} label="Copy management URL" /></div>{/if}
              {#each credFields.filter((f) => creds[f.key]) as f (f.key)}
                {#if f.secret}
                  <div class="flex items-center gap-3"><dt class="w-28 shrink-0 text-muted">{f.label}</dt><dd class="mono flex min-w-0 items-center gap-1 break-all">{reveal ? creds[f.key] : '••••••••••••'}<Copy text={creds[f.key]} label="Copy {f.label.toLowerCase()}" /></dd></div>
                {:else}
                  <div class="flex gap-3"><dt class="w-28 shrink-0 text-muted">{f.label}</dt><dd class="mono break-all">{creds[f.key]}</dd></div>
                {/if}
              {/each}
              {#if !creds.address}<p class="text-[12px] text-faint">No address while the {noun} is not running.</p>{/if}
            </dl>
          {:else if can.deploy(id)}
            <p class="mt-2 text-[13px] text-muted">Credentials are only loaded on request.</p>
            <button type="button" class="btn-outline mt-3" onclick={loadCreds}><Icon name="key" class="size-3.5" />Show credentials</button>
          {:else}
            <p class="mt-2 text-[13px] text-muted">Only deployers and admins can see credentials.</p>
          {/if}
          {#if can.deploy(id)}
            <div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]">
              <p class="font-medium">From your machine</p>
              <p class="mt-0.5 text-muted">A local port tunnelled through flotila, for {clientName}, a GUI client or a script; nothing is exposed (<a class="text-accent hover:underline" href="https://flotila.dev/guide/cli#proxy" target="_blank" rel="noopener">CLI guide</a>):</p>
              <p class="mono mt-1.5 flex items-center gap-1 break-all">{proxyCmd}<Copy text={proxyCmd} label="Copy command" /></p>
              <p class="mt-1 text-faint">Then connect to <code class="mono">127.0.0.1:{proxyPort}</code> with the credentials above.{#if detail?.addon?.pooler}{' '}Add <code class="mono">-pool</code> for the connection pooler.{/if}{#if detail?.addon?.kind === 'rabbitmq'}{' '}Add <code class="mono">-management</code> for the management UI on <code class="mono">127.0.0.1:15672</code>.{/if}{#if detail?.addon?.kind === 'qdrant'}{' '}Add <code class="mono">-grpc</code> for the gRPC API on <code class="mono">127.0.0.1:6334</code>.{/if}{#if detail?.addon?.kind === 'redpanda'}{' '}Use SASL {creds?.sasl_mechanism ?? 'SCRAM-SHA-256'}. The port must be 9092: the broker tells clients of the tunnel to come back to <code class="mono">127.0.0.1:9092</code>.{/if}</p>
            </div>
          {/if}
        </section>
        <section class="card overflow-hidden" aria-labelledby="h-la">
          <div class="flex items-center justify-between gap-3 border-b border-line px-5 py-2.5">
            <h2 id="h-la" class="text-[14px] font-semibold">Linked apps</h2>
            {#if can.deploy(id) && detail}<button type="button" class="btn-outline h-8 px-3 text-[12.5px]" onclick={openLink}><Icon name="plus" class="size-3.5" />Link an app</button>{/if}
          </div>
          <ul class="divide-y divide-line">
            {#each detail?.linked_apps ?? [] as a}
              {@const s = fleet.apps.find((x) => x.id === a)}
              <li><a href={href.app(a)} class="flex items-center gap-3 px-5 py-3 hover:bg-surface-2/60">
                <span class="text-muted"><Icon name="box" /></span>
                <span class="flex-1 text-[13.5px] font-medium">{s?.name ?? a}</span>
                <span class="text-xs text-faint">{s ? `${s.project} / ${s.environment}` : ''}</span>
                <span class="text-faint"><Icon name="chevron" /></span>
              </a></li>
            {:else}
              <li class="px-5 py-5 text-[13px] text-faint">No app uses this {noun}.</li>
            {/each}
          </ul>
        </section>
        {#if (origin || upgrade) && can.deploy(id) && detail && (!origin || origin.status === 'ready') && (!upgrade || ['ready', 'switched'].includes(upgrade.status))}
          <div class="lg:col-span-2"><SwitchApps {id} name={detail.addon.name} peers={detail.peers ?? []} from={origin?.addon ?? upgrade?.from ?? ''} done={load} /></div>
        {/if}
      </div>
      <Notes kind="addons" {id} focus={note} class="mt-6" />
      <RecentChanges {id} class="mt-6" />
    {/if}
  </div>
{/if}

{#if detail}
  <Modal bind:open={linkOpen} wide title="Link {detail.addon.name} to apps">
    <LinkApps db={{ name: detail.addon.name, kind: detail.addon.kind, project: ids.project, environment: ids.environment }} linked={detail.linked_apps ?? []} bind:picks={linkPicks} />
    {#if linkResults.some((r) => r.status === 'failed')}
      <ul class="mt-3 space-y-1 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[12.5px] text-bad" role="alert">
        {#each linkResults.filter((r) => r.status === 'failed') as r (r.app)}<li><b>{splitId(r.app).name}:</b> {r.error}</li>{/each}
      </ul>
    {/if}
    {#snippet footer()}
      <button type="button" class="btn-ghost" onclick={() => (linkOpen = false)}>Cancel</button>
      <button type="button" class="btn-primary h-9 px-4" disabled={linkBusy || !linkChosen.length || linkBad} onclick={linkApps}>{linkBusy ? 'Linking…' : linkChosen.length > 1 ? `Link ${linkChosen.length} apps` : 'Link'}</button>
    {/snippet}
  </Modal>
{/if}
