<script>
  import Icon from '../components/Icon.svelte'
  import Health from '../components/Health.svelte'
  import Tabs from '../components/Tabs.svelte'
  import Logs from '../components/Logs.svelte'
  import Shell from '../components/Shell.svelte'
  import Backups from '../components/Backups.svelte'
  import Metrics from '../components/Metrics.svelte'
  import History from '../components/History.svelte'
  import Copy from '../components/Copy.svelte'
  import DangerZone from '../components/DangerZone.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { dbHealth, dbKind, splitId } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, tab } = $props()
  const sum = $derived(fleet.dbs.find((d) => d.id === id))
  const ids = $derived(splitId(id))
  let detail = $state(null)
  let error = $state('')
  let allocs = $state([])
  let creds = $state(null)
  let reveal = $state(false)

  $effect(() => {
    api.db(id).then((d) => (detail = d)).catch((e) => (error = e.message))
    let alive = true
    const poll = () => api.status('dbs', id).then((s) => alive && (allocs = s)).catch(() => {})
    poll()
    const t = setInterval(() => !document.hidden && poll(), 5000)
    return () => { alive = false; clearInterval(t) }
  })
  const k = $derived(dbKind[sum?.kind ?? detail?.db?.kind] ?? { label: sum?.kind, short: '?', color: '#64748b' })
  const tabs = $derived([
    { key: 'overview', label: 'Overview', icon: 'grid', href: href.db(id) },
    { key: 'logs', label: 'Logs', icon: 'logs', href: href.db(id, 'logs') },
    { key: 'backups', label: 'Backups', icon: 'shield', href: href.db(id, 'backups') },
    ...(can.admin() ? [{ key: 'shell', label: 'Shell', icon: 'terminal', href: href.db(id, 'shell') }] : []),
  ])
  async function loadCreds() {
    try { creds = await api.dbCredentials(id) } catch (e) { toast(e.message, 'bad') }
  }
  const mask = (s) => (reveal ? s : s.replace(/:([^:@/]+)@/, ':••••••••@'))
</script>

{#if error}
  <div role="alert" class="card border-bad/40 p-4 text-bad">{error}</div>
{:else}
  <div class="animate-rise">
    <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
      <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{ids.project}</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(ids.project, ids.environment)} class="hover:text-ink">{ids.environment}</a><Icon name="chevron" class="size-3 text-faint" />
      <span aria-current="page" class="text-ink">{ids.name}</span>
    </nav>
    <div class="mt-3 flex flex-wrap items-center gap-4">
      <span class="mono flex size-12 items-center justify-center rounded-2xl text-[15px] font-bold text-white" style="background:linear-gradient(135deg,{k.color},color-mix(in oklab,{k.color} 60%,black));box-shadow:0 10px 24px -10px {k.color}">{k.short}</span>
      <div>
        <div class="flex flex-wrap items-center gap-3">
          <h1 class="text-[26px] font-semibold leading-tight tracking-tight">{sum?.name ?? ids.name}</h1>
          {#if sum}<Health health={dbHealth(sum)} size="lg" />{/if}
        </div>
        <p class="mt-1 text-[13px] text-muted">{k.label} {sum?.version}{#if sum?.node}{' '}· node <span class="mono">{sum.node}</span>{/if}</p>
      </div>
      {#if can.deploy()}<a class="btn-outline ml-auto" href={href.editDB(id)}><Icon name="settings" class="size-3.5" />Edit</a>{/if}
    </div>
  </div>

  <div class="mt-6"><Tabs {tabs} active={tab} /></div>

  <div class="mt-6">
    {#if tab === 'logs'}
      {@const sid = splitId(id)}
      <p class="mb-2 text-[12.5px] text-muted">Live output of the running instances. Older lines, all instances and search: <a class="text-accent hover:underline" href={href.logs({ project: sid.project, environment: sid.environment, app: sid.name })}>central logs</a>.</p>
      <Logs kind="dbs" {id} {allocs} />
    {:else if tab === 'shell' && can.admin()}
      <Shell kind="dbs" {id} {allocs} />
    {:else if tab === 'backups'}
      {#if detail}
        <Backups o={{ kind: 'dbs', id, name: detail.db.name, backup: detail.db.backup, peers: detail.peers ?? [id], editHref: href.editDB(id),
          target: `${detail.db.name} (${ids.project} / ${ids.environment})`,
          warn: detail.db.kind === 'redis' ? 'All keys are replaced by the ones in the backup. Apps stay connected.'
            : detail.db.kind === 'libsql' ? 'All tables and views are replaced by the ones in the backup, in one transaction. Apps stay running.'
            : detail.db.kind === 'mongodb' ? 'Collections in the backup are dropped and re-created; current data in them is replaced. Apps stay running.'
            : 'Tables in the backup are dropped and re-created; current data in them is replaced. Apps stay running.' }} />
      {:else}
        <div class="card h-40 animate-pulse"></div>
      {/if}
    {:else}
      <Metrics kind="dbs" {id} />
      <section class="mt-6" aria-labelledby="h-hist">
        <h2 id="h-hist" class="mb-1 text-[15px] font-semibold">History</h2>
        <History kind="dbs" {id} />
      </section>
      <div class="mt-6 grid gap-6 lg:grid-cols-2">
        <section class="card overflow-hidden lg:col-span-2" aria-labelledby="h-inst">
          <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-line px-5 py-3">
            <h2 id="h-inst" class="text-[14px] font-semibold">Instance</h2>
            {#if detail?.db}
              <span class="text-[12.5px] text-muted">{detail.db.cpu ? `${detail.db.cpu} MHz` : 'default CPU'} · {detail.db.memory_mb ? `${detail.db.memory_mb} MB` : 'default memory'}</span>
              <span class="text-[12.5px] text-muted">data on volume <span class="mono">{id}-data</span>{#if sum?.node}{' '}on <span class="mono">{sum.node}</span>{/if}</span>
            {/if}
          </div>
          {#if allocs.filter((a) => a.status !== 'complete').length}
            <table class="w-full text-[12.5px]">
              <thead><tr class="text-left [&>th]:label [&>th]:px-5 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Instance</th><th scope="col">Node</th><th scope="col">Status</th><th scope="col">Version</th></tr></thead>
              <tbody class="divide-y divide-line">
                {#each allocs.filter((a) => a.status !== 'complete') as a (a.id)}
                  <tr>
                    <td class="mono px-5 py-2">{a.id}</td>
                    <td class="mono px-5 py-2 text-muted">{a.node}</td>
                    <td class="px-5 py-2"><Health health={a.status === 'running' ? (a.healthy === false ? 'degraded' : 'healthy') : a.status === 'pending' ? 'deploying' : 'stopped'} /></td>
                    <td class="mono px-5 py-2 text-muted">v{a.version}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {:else}
            <p class="px-5 py-4 text-[13px] text-faint">Not running.</p>
          {/if}
        </section>
        <section class="card p-5" aria-labelledby="h-conn">
          <div class="flex items-center justify-between">
            <h2 id="h-conn" class="text-[14px] font-semibold">Connection</h2>
            {#if creds}<button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => (reveal = !reveal)}><Icon name="eye" class="size-3.5" />{reveal ? 'Hide' : 'Reveal'}</button>{/if}
          </div>
          {#if creds}
            <dl class="mt-3 space-y-2 text-[13px]">
              {#if creds.url}<div class="flex items-center gap-2 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1"><code class="min-w-0 flex-1 truncate">{mask(creds.url)}</code><Copy text={creds.url} label="Copy URL" /></div>{/if}
              {#if creds.address}<div class="flex gap-3"><dt class="w-24 text-muted">Address</dt><dd class="mono">{creds.address}</dd></div>{/if}
              {#if creds.user}<div class="flex gap-3"><dt class="w-24 text-muted">User</dt><dd class="mono">{creds.user}</dd></div>{/if}
              {#if creds.database}<div class="flex gap-3"><dt class="w-24 text-muted">Database</dt><dd class="mono">{creds.database}</dd></div>{/if}
              {#if creds.password}<div class="flex items-center gap-3"><dt class="w-24 text-muted">Password</dt><dd class="mono flex min-w-0 items-center gap-1 break-all">{reveal ? creds.password : '••••••••••••'}<Copy text={creds.password} label="Copy password" /></dd></div>{/if}
              {#if creds.token}<div class="flex items-center gap-3"><dt class="w-24 text-muted">Auth token</dt><dd class="mono flex min-w-0 items-center gap-1 break-all">{reveal ? creds.token : '••••••••••••'}<Copy text={creds.token} label="Copy auth token" /></dd></div>{/if}
              {#if !creds.address}<p class="text-[12px] text-faint">No address while the database is not running.</p>{/if}
            </dl>
          {:else if can.deploy()}
            <p class="mt-2 text-[13px] text-muted">Credentials are only loaded on request.</p>
            <button type="button" class="btn-outline mt-3" onclick={loadCreds}><Icon name="key" class="size-3.5" />Show credentials</button>
          {:else}
            <p class="mt-2 text-[13px] text-muted">Only deployers and admins can see credentials.</p>
          {/if}
        </section>
        <section class="card p-5" aria-labelledby="h-bk">
          <h2 id="h-bk" class="text-[14px] font-semibold">Backups</h2>
          {#if detail?.db?.backup}
            <p class="mt-3 flex items-center gap-2 text-[13px]"><span class="text-ok"><Icon name="shield" /></span>Schedule <code class="chip">{detail.db.backup.schedule}</code>{#if detail.db.backup.keep_daily}, keeps {detail.db.backup.keep_daily} days{/if}</p>
          {:else}
            <p class="mt-3 flex items-center gap-2 text-[13px] text-warn"><Icon name="alert" />This database is not backed up.</p>
          {/if}
          <div class="mt-4 flex flex-wrap gap-2">{#if can.deploy()}<a href={href.editDB(id)} class="btn-outline">Settings</a>{/if}<a href={href.db(id, 'backups')} class="btn-ghost">{detail?.db?.backup ? 'Snapshots and restore' : 'Backups'}</a></div>
        </section>
        <section class="card overflow-hidden lg:col-span-2" aria-labelledby="h-la">
          <h2 id="h-la" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Linked apps</h2>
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
              <li class="px-5 py-5 text-[13px] text-faint">No app uses this database.</li>
            {/each}
          </ul>
        </section>
        {#if can.admin() && detail && detail.linked_apps?.length}
          <p class="lg:col-span-2 rounded-xl border border-line px-5 py-4 text-[13px] text-muted">To delete this database, unlink it from {detail.linked_apps.map((a) => splitId(a).name).join(', ')} first (Edit app → Databases).</p>
        {:else if can.admin() && detail}
          <div class="lg:col-span-2">
            <DangerZone what="database" name={detail.db.name} dataLabel="Also delete the data (the database volume)"
              ondelete={async (purge) => { await api.deleteDB(id, purge); toast(`Database ${detail.db.name} deleted`); await refresh(); go(href.env(ids.project, ids.environment)) }} />
          </div>
        {/if}
      </div>
    {/if}
  </div>
{/if}
