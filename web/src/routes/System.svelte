<script>
  import { plural } from '../lib/plural.js'
  // System (admin): build version, data schema, migration history and the
  // backups taken before each migration, with restore (to go back to an
  // older release after an upgrade); GitHub connections; registry credentials; edge DNS.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Registries from '../components/Registries.svelte'
  import BackupRepository from '../components/BackupRepository.svelte'
  import Announcements from '../components/Announcements.svelte'
  import UpdateCheck from '../components/UpdateCheck.svelte'
  import BackupCopy from '../components/BackupCopy.svelte'
  import Policies from '../components/Policies.svelte'
  import GitHubApps from '../components/GitHubApps.svelte'
  import GitConnections from '../components/GitConnections.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { sys, loadSystem, parseBackup } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let error = $state(null)
  async function load() { error = null; if (!(await loadSystem())) error = sys.error ?? 'Could not load the system state.' }
  load()

  // Global guardrail policies (every project).
  let policies = $state([])
  api.globalPolicies().then((r) => (policies = r.policies ?? [])).catch(() => {})
  async function savePolicies(list, msg) {
    const r = await api.putGlobalPolicies(list)
    policies = r.policies ?? []
    toast(msg)
  }

  const info = $derived(sys.info)
  const backups = $derived([...(info?.backups ?? [])].sort().reverse().map((name) => ({ name, ...parseBackup(name) })))
  const history = $derived([...(info?.history ?? [])].reverse())
  const migrating = $derived(!!info?.migrating_to)
  // Only a build that knows exactly the backup's schema can restore it.
  const why = (b) => migrating ? 'A migration is running.' : b.schema !== info?.schema ? `Schema v${b.schema}: restore it with a flotila release that knows v${b.schema} (this one knows v${info?.schema}).` : ''

  let pick = $state(null)
  let open = $state(false)
  let busy = $state(false)
  let result = $state(null) // { backup, restored, schema, kept }
  let restoreError = $state('')
  function ask(b) { pick = b; restoreError = ''; open = true }
  async function restore() {
    busy = true; restoreError = ''
    try {
      const r = await api.restoreSystem(pick.name)
      result = { backup: pick.name, ...r }
      open = false
      toast(`Restored ${r.restored} records from ${pick.name}`)
      load(); refresh()
    } catch (e) { restoreError = e.message } finally { busy = false }
  }
  // Folded, unless there is something to restore after a downgrade.
  let migOpen = $state(null)
  const showMigrations = $derived(migOpen ?? !!info?.read_only)
</script>

<div class="mx-auto max-w-4xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">System</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">System</h1>
    <HelpLink class="ml-1" key="page.system" />
  </div>
  <p class="mt-1 max-w-2xl text-[13.5px] text-muted">The flotila release this replica runs and the format of the data it keeps in Nomad. An upgrade migrates the data once, after backing it up; reads keep working during it.</p>

  {#if !info}
    {#if error}<ErrorState {error} retry={load} what="the system state" class="mt-6" />{:else}<Skeleton kind="cards" rows={3} h="h-24" cols="sm:grid-cols-3" class="mt-6" />{/if}
  {:else}
    <dl class="mt-6 grid gap-3 sm:grid-cols-3">
      <div class="card p-4"><dt class="label">Release</dt><dd class="mono mt-1 text-[15px] font-medium">{info.version}</dd><dd class="mt-0.5 text-[11.5px] text-faint">this replica</dd></div>
      <div class="card p-4"><dt class="label">Data schema</dt>
        <dd class="mt-1 text-[15px] font-medium">v{info.stored_schema}{#if info.stored_schema !== info.schema}<span class="text-warn"> · replica knows v{info.schema}</span>{/if}</dd>
        <dd class="mt-0.5 text-[11.5px] text-faint">{migrating ? `migrating to v${info.migrating_to}` : info.stored_schema === info.schema ? 'matches this release' : info.stored_schema > info.schema ? 'newer than this release' : 'not migrated yet'}</dd></div>
      <div class="card p-4"><dt class="label">Writes</dt>
        <dd class="mt-1 flex items-center gap-1.5 text-[15px] font-medium {info.read_only ? 'text-warn' : 'text-ok'}"><span class="size-2 rounded-full {info.read_only ? 'bg-warn animate-pulse' : 'bg-ok'}"></span>{info.read_only ? 'Read-only' : 'Allowed'}</dd>
        <dd class="mt-0.5 text-[11.5px] text-faint">{info.read_only || 'changes are saved normally'}</dd></div>
    </dl>

    {#if result}
      <section role="status" class="card mt-6 border-ok/40 p-5" aria-labelledby="h-res">
        <h2 id="h-res" class="flex items-center gap-2 text-[14px] font-semibold"><span class="text-ok"><Icon name="check" /></span>Restored {result.backup}</h2>
        <p class="mt-1 text-[13px] text-muted">{plural(result.restored, 'record')} put back; the data is at schema v{result.schema}.</p>
        {#if result.kept?.length}
          <p class="mt-3 text-[13px]">Created after the backup, so kept as they are ({result.kept.length}). Check them: they may not fit the older data.</p>
          <ul class="mono mt-2 max-h-48 space-y-0.5 overflow-y-auto rounded-lg border border-line bg-surface-2/50 px-3 py-2 text-[12px] text-muted">
            {#each result.kept as k (k)}<li>{k}</li>{/each}
          </ul>
        {/if}
      </section>
    {/if}
  {/if}

  <UpdateCheck />
  <BackupRepository />
  <BackupCopy />
  <Announcements />
  <GitHubApps />
  <GitConnections />
  <Registries />
  <Policies list={policies} save={savePolicies} title="Global policies"
    intro="Rules for every project's app and database saves, before each project's own (on its settings page). Name the environments a policy covers, or leave them empty for all. A deny policy refuses a save that breaks it; a warn policy lets it through with a warning." />
  {#if info}
    <button type="button" class="mt-10 flex items-center gap-2 text-[16px] font-semibold tracking-tight hover:text-accent" aria-expanded={showMigrations} onclick={() => (migOpen = !showMigrations)}>
      <Icon name={showMigrations ? 'down' : 'chevron'} class="size-4" />Data migrations
    </button>
    <p class="mt-1 text-[13px] text-muted">What upgrades changed in the stored data, and the backups taken before.</p>
    {#if showMigrations}
      {#if info.backups}
        <section class="card mt-6 overflow-hidden" aria-labelledby="h-bak">
          <div class="border-b border-line px-5 py-3">
            <h2 id="h-bak" class="text-[14px] font-semibold">Backups before migrations</h2>
            <p class="mt-0.5 text-[12.5px] text-muted">Kept in Nomad under <span class="mono">flotila/backup/</span>, the last few. To go back after an upgrade: deploy the older release (it starts read-only), then restore its backup here.</p>
          </div>
          {#if !backups.length}
            <p class="px-5 py-6 text-center text-[13px] text-faint">No backups yet; one is taken before each migration.</p>
          {:else}
            <ul class="divide-y divide-line">
              {#each backups as b (b.name)}
                {@const no = why(b)}
                <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3">
                  <span class="min-w-0 flex-1">
                    <span class="mono block text-[13px] font-medium">{b.name}</span>
                    <span class="block text-[12px] text-faint">{b.at ? `${b.at.toLocaleString()} · ${ago(b.at)}` : ''}{b.schema !== null ? ` · schema v${b.schema}` : ''}</span>
                    {#if no}<span class="block text-[12px] text-faint">{no}</span>{/if}
                  </span>
                  <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={!!no} onclick={() => ask(b)}><Icon name="rotate" class="size-3.5" />Restore…</button>
                </li>
              {/each}
            </ul>
          {/if}
        </section>
      {/if}

      <section class="card mt-6 overflow-hidden" aria-labelledby="h-hist">
        <h2 id="h-hist" class="border-b border-line px-5 py-3 text-[14px] font-semibold">History</h2>
        {#if !history.length}
          <p class="px-5 py-6 text-center text-[13px] text-faint">No migrations yet.</p>
        {:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[13px]">
              <thead class="border-b border-line text-left">
                <tr class="[&>th]:label [&>th]:px-5 [&>th]:py-2.5 [&>th]:font-medium"><th scope="col">Schema</th><th scope="col">What</th><th scope="col">Release</th><th scope="col">When</th></tr>
              </thead>
              <tbody class="divide-y divide-line">
                {#each history as h, i (i)}
                  {@const back = h.to < h.from || /^restored/.test(h.note ?? '')}
                  <tr class="align-top">
                    <td class="mono whitespace-nowrap px-5 py-3">v{h.from} <span class="text-faint">→</span> v{h.to}{#if back}<span class="ml-1.5 rounded-md bg-warn/10 px-1.5 py-0.5 font-sans text-[11px] text-warn">restore</span>{/if}</td>
                    <td class="px-5 py-3 text-muted">{h.note || '—'}{#if h.backup}<span class="mono block text-[11.5px] text-faint">{back ? 'from' : 'backup'} {h.backup}</span>{/if}</td>
                    <td class="mono px-5 py-3 text-[12px] text-muted">{h.by}</td>
                    <td class="whitespace-nowrap px-5 py-3 text-[12px] text-faint" title={new Date(h.at).toLocaleString()}>{ago(h.at)}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
    {/if}
  {/if}
  <a href={href.edge()} class="card mt-6 flex items-center gap-3 p-4 text-[13px] hover:border-line-strong">
    <span class="flex size-9 items-center justify-center rounded-lg bg-accent/10 text-accent"><Icon name="shield" class="size-4" /></span>
    <span class="min-w-0 flex-1"><span class="font-medium">Edge DNS, the unknown-app page and CrowdSec</span> are on the <span class="text-accent">Edge</span> page, with the edge's nodes, certificates and routes.</span>
    <Icon name="chevron" class="size-4 text-faint" />
  </a>
</div>

<Modal bind:open title="Restore {pick?.name}?">
  <p>The stored data goes back to how it was when this backup was taken, at schema v{pick?.schema}.</p>
  <ul class="mt-2 list-disc space-y-1 pl-5">
    <li class="text-bad">Changes made to existing records since then are lost (apps, databases, users, rollouts…).</li>
    <li>Records created after the backup are kept as they are; the result lists them.</li>
    <li>The restore itself does not redeploy running apps or databases.</li>
  </ul>
  {#if restoreError}<p role="alert" class="mt-3 text-[13px] text-bad">{restoreError}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy} onclick={restore}>{busy ? 'Restoring…' : 'Restore'}</button>
  {/snippet}
</Modal>
