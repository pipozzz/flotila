<script>
  // Database dumps: a logical dump (pg_dump, mysqldump, mongodump, redis
  // RDB, libSQL's SQLite file) of the live database or of a backup, kept on a node for
  // an hour and downloaded through a short-lived link. A database with
  // masking rules dumps masked (the rules run on a throwaway copy first);
  // only the project's admins may untick it.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { bytes, since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, kind, hasBackup } = $props()

  let info = $state(null)
  const list = $derived(info?.dumps ?? null)
  let masked = $state(true)
  let err = $state('')
  let loading = $state(false)
  let starting = $state('')
  // Databases inside the add-on: one dump holds one of them.
  let inner = $state([])
  let database = $state('')
  $effect(() => {
    database = ''
    inner = []
    if (['postgres', 'mysql', 'mariadb'].includes(kind)) api.dbDatabases(id).then((r) => (inner = r.databases.filter((x) => !x.main).map((x) => x.name))).catch(() => (inner = []))
  })
  async function load() {
    loading = true; err = ''
    try { info = await api.dumps(id) } catch (e) { err = e } finally { loading = false }
  }
  $effect(() => { load() })
  const running = $derived(list?.some((d) => d.status === 'running'))
  $effect(() => {
    if (!running) return
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  })

  async function start(snapshot) {
    starting = snapshot || 'live'
    const m = info?.masking ? masked && !database : undefined // the rules are the main database's
    try { await api.createDump(id, snapshot, m, database); toast(m ? 'Masked dump started' : 'Dump started'); await load() } catch (e) { toast(e.message, 'bad') } finally { starting = '' }
  }
  async function download(d) {
    try {
      const l = await api.dumpLink(id, d.id)
      const a = document.createElement('a')
      a.href = l.url; a.download = l.file
      document.body.append(a); a.click(); a.remove()
    } catch (e) { toast(e.message, 'bad') }
  }
  async function remove(d) {
    try { await api.deleteDump(id, d.id); await load() } catch (e) { toast(e.message, 'bad') }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const tone = { running: 'text-accent', ready: 'text-ok', failed: 'text-bad', expired: 'text-faint' }
</script>

<section class="card overflow-hidden" aria-labelledby="h-dumps">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-dumps" class="mr-auto text-[14px] font-semibold">Dumps</h2>
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Refresh</button>
    {#if can.deploy(id)}
      {#if info?.masking}
        <label class="flex items-center gap-1.5 text-[12.5px] text-muted" title={info.can_unmask ? 'Run the masking rules on a throwaway copy before dumping' : "Unmasked dumps need the project's admin"}>
          <input type="checkbox" checked={masked && !database} onchange={(e) => (masked = e.currentTarget.checked)} disabled={!info.can_unmask || !!database} />Masked
        </label>
      {/if}
      {#if inner.length}
        <select class="input h-8 w-auto text-[12.5px]" aria-label="Database to dump" bind:value={database}>
          <option value="">Main database</option>
          {#each inner as n (n)}<option value={n}>{n}</option>{/each}
        </select>
      {/if}
      {#if hasBackup}
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => start('latest')} disabled={!!starting || running}>{starting === 'latest' ? 'Starting…' : 'From latest backup'}</button>
      {/if}
      <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => start('')} disabled={!!starting || running}><Icon name="download" class="size-3.5" />{starting === 'live' ? 'Starting…' : 'Dump now'}</button>
    {/if}
  </div>
  <div class="p-5">
    <p class="text-[13px] text-muted">A dump is the database in its own tool's format: pg_dump's custom format, gzipped SQL for MySQL and MariaDB, a mongodump archive, a Redis RDB file or a SQLite file for libSQL. It is taken from the running database or restored from a backup, kept for an hour and downloaded through a link that works for 15 minutes.</p>
    {#if info?.masking}
      <p class="mt-2 text-[13px] text-muted">This database has masking rules: a masked dump loads the data into a throwaway copy inside the dump job, runs the rules there and dumps the copy, so the file never holds the real values of the masked columns. {info.can_unmask ? 'As an admin of the project you may untick Masked.' : "Unmasked dumps need the project's admin."}</p>
    {/if}
    {#if err}
      <ErrorState error={err} retry={() => load()} what="the dumps" compact class="mt-4" />
    {:else if !list}
      <div class="mt-4 h-12 animate-pulse rounded-xl bg-surface-2"></div>
    {:else if list.length}
      <ul class="mt-4 divide-y divide-line rounded-xl border border-line">
        {#each list as d (d.id)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 text-[13px]">
            <span class="flex items-center gap-1.5 font-medium {tone[d.status] ?? 'text-muted'}">
              {#if d.status === 'running'}<Icon name="rotate" class="size-3.5 animate-spin" />{:else if d.status === 'ready'}<Icon name="check" class="size-3.5" />{:else if d.status === 'failed'}<Icon name="x" class="size-3.5" />{/if}{d.status}
            </span>
            <span class="text-muted" title={when(d.created)}>{since(d.created)}</span>
            <span class="text-faint">{d.source === 'live' ? 'live database' : d.source === 'latest' ? 'latest backup' : `snapshot ${d.source}`}</span>
            {#if d.database}<span class="mono text-[12px] text-muted">{d.database}</span>{/if}
            {#if d.masked}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11.5px] text-muted">masked</span>{/if}
            <span class="text-faint">by {d.by}</span>
            {#if d.size}<span class="text-faint">{bytes(d.size)}</span>{/if}
            <span class="ml-auto flex gap-1">
              {#if d.status === 'ready' && can.deploy(id)}
                <button type="button" class="btn-outline h-7 text-[12px]" onclick={() => download(d)}><Icon name="download" class="size-3.5" />Download</button>
              {/if}
              {#if d.status !== 'running' && can.deploy(id)}
                <button type="button" class="btn-ghost h-7 text-[12px]" aria-label="Remove dump {d.id}" onclick={() => remove(d)}><Icon name="x" class="size-3.5" /></button>
              {/if}
            </span>
            {#if d.error}<pre class="mono mt-1 w-full max-h-40 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[12px] text-bad">{d.error}</pre>{/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="mt-3 text-[13px] text-faint">No dumps yet.</p>
    {/if}
  </div>
</section>
