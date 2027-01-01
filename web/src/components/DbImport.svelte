<script>
  import { plural } from '../lib/plural.js'
  // Import from an external database by URL (POST /api/addons/{id}/import):
  // the import in progress with its output, the finished ones with row
  // counts per table, and the dialog that starts one (the project's
  // admins). The URL's password never comes back: runs show it as ***.
  import ErrorState from './ErrorState.svelte'
  import DatabasePicker from './DatabasePicker.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { since, dbKind } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, name, kind } = $props()

  let v = $state(null)
  let err = $state('')
  let loading = $state(false)
  let cancelling = $state(false)
  let confirmCancel = $state(false)
  async function load() {
    loading = true; err = ''
    try { v = await api.dbImport(id) } catch (e) { err = e } finally { loading = false }
  }
  $effect(() => { load() })
  // While one runs, look again every few seconds.
  $effect(() => {
    if (!v?.running) return
    const t = setInterval(load, 3000)
    return () => clearInterval(t)
  })

  const admin = $derived(can.admin(id))
  const label = $derived(dbKind[kind]?.label ?? kind)
  const sql = $derived(['postgres', 'mysql', 'mariadb'].includes(kind))
  const redis = $derived(['redis', 'valkey'].includes(kind))

  // The dialog.
  let open = $state(false)
  let url = $state('')
  let database = $state(null) // the one inside the add-on to fill; '': its main one
  let show = $state(false)
  let backupFirst = $state(true)
  let confirm = $state('')
  let busy = $state(false)
  let formErr = $state('')
  let tried = $state(false)
  const schemes = { postgres: ['postgres', 'postgresql'], mysql: ['mysql', 'mariadb'], mariadb: ['mysql', 'mariadb'], mongodb: ['mongodb', 'mongodb+srv'], redis: ['redis', 'rediss'], valkey: ['redis', 'rediss'] }
  const examples = {
    postgres: 'postgres://user:password@old-db.example.com:5432/database?sslmode=require',
    mysql: 'mysql://user:password@old-db.example.com:3306/database',
    mariadb: 'mysql://user:password@old-db.example.com:3306/database',
    mongodb: 'mongodb://user:password@old-db.example.com:27017/database',
    redis: 'rediss://:password@cache.example.com:6380/0',
    valkey: 'rediss://:password@cache.example.com:6380/0',
  }
  const how = {
    postgres: 'pg_dump of the whole database (no owners or grants), loaded with pg_restore in one transaction: a failed load changes nothing.',
    mysql: 'mysqldump with --single-transaction (DEFINER clauses removed), loaded with mysql.',
    mariadb: 'mariadb-dump with --single-transaction (DEFINER clauses removed), loaded with mariadb.',
    mongodb: "mongodump of the URL's database, restored into this one with --drop.",
    redis: "A snapshot of the source (SYNC); a managed source that refuses one gets the URL's database copied key by key. Loaded by replication, so a failed import changes nothing.",
  }
  const urlErr = $derived.by(() => {
    const u = url.trim()
    if (!u) return 'The URL of the database to import from.'
    const m = u.match(/^([A-Za-z+]+):\/\//)
    if (!m || !(schemes[kind] ?? []).includes(m[1].toLowerCase())) return `Starts with ${(schemes[kind] ?? []).map((s) => s + '://').join(' or ')}.`
    if (/\s/.test(u)) return 'No spaces.'
    return ''
  })
  const confirmed = $derived(confirm.trim() === name)
  // The URL holds a password: not kept once the dialog is closed.
  $effect(() => { if (!open) url = '' })

  function openDialog() {
    url = ''; show = false; backupFirst = !!v?.backups; confirm = ''; formErr = ''; tried = false
    open = true
  }
  async function start(e) {
    e?.preventDefault()
    tried = true
    if (urlErr || !confirmed) return
    busy = true; formErr = ''
    try {
      await api.startDbImport(id, url.trim(), v?.backups && !backupFirst, database)
      url = ''
      open = false
      toast('Import started')
      load()
    } catch (e2) { formErr = e2.message } finally { busy = false }
  }
  async function cancel() {
    cancelling = true
    try { await api.cancelDbImport(id); toast('Import cancelled'); confirmCancel = false; load() } catch (e) { toast(e.message, 'bad') } finally { cancelling = false }
  }

  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const took = (r) => { const s = r.seconds ?? (new Date(r.finished) - new Date(r.started)) / 1000; return s < 90 ? `${Math.max(1, Math.round(s))} s` : `${Math.round(s / 60)} min` }
  const stage = { backing_up: 'Backing up this database first', waiting: 'Waiting', importing: 'Dumping and loading' }
  const n = (x) => (x < 0 ? '–' : x.toLocaleString('en'))
</script>

<section class="card overflow-hidden" aria-labelledby="h-import">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-import" class="mr-auto text-[14px] font-semibold">Import from an external database</h2>
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Reload</button>
    {#if v?.supported}
      <span title={!admin ? "Only the project's admins can import" : v.running ? 'An import is running' : ''}>
        <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={openDialog} disabled={!admin || !!v.running}><Icon name="download" class="size-3.5" />Import…</button>
      </span>
    {/if}
  </div>
  <div class="p-5" aria-live="polite">
    <p class="text-[13px] text-muted">Fill this database from one outside flotila (a managed service, an old server) by its URL: a job dumps it with {label}'s own tools and loads the dump here, replacing what the dump holds. The URL's password is used only by that job and never stored or shown.</p>
    {#if err}
      <ErrorState error={err} retry={() => load()} what="the imports" compact class="mt-4" />
    {:else if !v}
      <div class="mt-4 h-16 animate-pulse rounded-xl bg-surface-2"></div>
    {:else}
      {#if v.running}
        {@const r = v.running}
        <div class="mt-4 rounded-xl border border-info/30 bg-info/5 px-4 py-3 text-[13px]">
          <div class="flex flex-wrap items-center gap-2">
            <p class="mr-auto flex items-center gap-2 font-medium text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{stage[r.status] ?? r.status}</p>
            {#if admin}
              {#if confirmCancel}
                <span class="text-[12.5px] text-warn">Stop the import?</span>
                <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => (confirmCancel = false)}>Keep it</button>
                <button type="button" class="btn-danger h-7 text-[12px]" onclick={cancel} disabled={cancelling}>{cancelling ? 'Stopping…' : 'Stop'}</button>
              {:else}
                <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => (confirmCancel = true)}><Icon name="x" class="size-3.5" />Cancel</button>
              {/if}
            {/if}
          </div>
          <p class="mt-1 min-w-0 text-muted">From <span class="mono break-all">{r.source}</span>{#if r.database}{' '}into <span class="mono">{r.database}</span>{/if}, started <span title={when(r.started)}>{since(r.started)}</span> by {r.by}.</p>
          {#if r.reason}<p class="mt-1 text-[12.5px] text-muted">{r.reason}</p>{/if}
          {#if r.log}<pre class="mono mt-2 max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 p-2.5 text-[11.5px] text-ink">{r.log}</pre>{/if}
        </div>
      {/if}
      {#if v.runs.length}
        <ul class="mt-4 divide-y divide-line rounded-xl border border-line">
          {#each v.runs as r (r.id)}
            <li class="px-4 py-3 text-[13px]">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                {#if r.status === 'succeeded' && r.mismatched}
                  <span class="flex items-center gap-1.5 font-medium text-warn"><Icon name="alert" class="size-3.5" />Imported, {r.mismatched} differ</span>
                {:else if r.status === 'succeeded'}
                  <span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Imported</span>
                {:else if r.status === 'cancelled'}
                  <span class="flex items-center gap-1.5 font-medium text-muted"><Icon name="x" class="size-3.5" />Cancelled</span>
                {:else}
                  <span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>
                {/if}
                <span class="text-muted" title={when(r.finished)}>{since(r.finished)}</span>
                <span class="text-faint">{took(r)}</span>
                <span class="text-faint">by {r.by}</span>
                {#if r.backup}<span class="text-faint">backed up first</span>{/if}
                {#if r.tables?.length}<span class="text-faint">{plural(r.tables.length, 'table')}</span>{/if}
              </div>
              <p class="mono mt-1 truncate text-[12px] text-muted" title={r.source}>{r.source}{#if r.database}{' → '}{r.database}{/if}</p>
              {#if r.reason}<p class="mt-1.5 text-[12.5px] {r.status === 'failed' ? 'text-bad' : r.status === 'succeeded' ? 'text-warn' : 'text-muted'}">{r.reason}</p>{/if}
              {#if r.tables?.length}
                <details class="mt-2">
                  <summary class="cursor-pointer text-[12.5px] text-accent">Row counts</summary>
                  <div class="mt-2 overflow-x-auto">
                    <table class="w-full text-[12.5px]">
                      <thead><tr class="text-left [&>th]:label [&>th]:py-1.5 [&>th]:pr-4 [&>th]:font-medium"><th scope="col">Table</th><th scope="col" class="text-right">Source</th><th scope="col" class="text-right">Imported</th><th scope="col"><span class="sr-only">Check</span></th></tr></thead>
                      <tbody class="divide-y divide-line">
                        {#each r.tables as t (t.name)}
                          <tr>
                            <td class="mono max-w-[16rem] truncate py-1.5 pr-4" title={t.name}>{t.name}</td>
                            <td class="mono py-1.5 pr-4 text-right">{n(t.source)}</td>
                            <td class="mono py-1.5 pr-4 text-right">{n(t.target)}</td>
                            <td class="py-1.5">{#if t.source === t.target}<span class="flex items-center gap-1 text-ok"><Icon name="check" class="size-3.5" />same</span>{:else}<span class="flex items-center gap-1 text-warn"><Icon name="alert" class="size-3.5" />differs</span>{/if}</td>
                          </tr>
                        {/each}
                      </tbody>
                    </table>
                  </div>
                </details>
              {/if}
              {#if r.log}
                <details class="mt-2">
                  <summary class="cursor-pointer text-[12.5px] text-accent">Output</summary>
                  <pre class="mono mt-2 max-h-56 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 p-2.5 text-[11.5px] text-ink">{r.log}</pre>
                </details>
              {/if}
            </li>
          {/each}
        </ul>
      {:else if !v.running}
        <p class="mt-3 text-[13px] text-faint">No imports yet.{#if admin}{' '}Start one with Import… and the old database's URL.{/if}</p>
      {/if}
    {/if}
  </div>
</section>

<Modal bind:open title="Import into {name}" wide>
  <form id="import-form" onsubmit={start} novalidate>
    <label for="imp-url" class="mb-1.5 block text-[13px] font-medium text-ink">Source URL</label>
    <div class="flex gap-2">
      <!-- svelte-ignore a11y_autofocus -->
      <input id="imp-url" class="input mono flex-1" type={show ? 'text' : 'password'} bind:value={url} placeholder={examples[kind]} autocomplete="off" spellcheck="false" autofocus
        aria-invalid={tried && !!urlErr} aria-describedby="imp-url-help" />
      <button type="button" class="btn-ghost h-9 shrink-0 text-[12.5px]" onclick={() => (show = !show)} aria-pressed={show}><Icon name="eye" class="size-3.5" />{show ? 'Hide' : 'Show'}</button>
    </div>
    {#if tried && urlErr}<p class="mt-1 text-[12px] text-bad">{urlErr}</p>{/if}
    <p id="imp-url-help" class="mt-1 text-[12px] text-faint">{#if redis}Database 0 unless the URL names another; rediss:// for TLS (?skip_verify=true for a self-signed certificate).{:else}A user and the database are required{#if kind === 'postgres'}; ?sslmode=require for TLS{:else if sql}; ?ssl-mode=REQUIRED for TLS{:else}; several hosts for a replica set, or mongodb+srv://{/if}.{/if} The password stays in the import job's own variable until it ends.</p>

    {#if sql}<div class="mt-4 empty:hidden"><DatabasePicker {id} {kind} bind:value={database} field="imp-db" label /></div>{/if}

    <p class="mt-4 text-[12.5px] text-ink">{how[redis ? 'redis' : kind]}</p>
    {#if sql}<p class="mt-1 text-[12.5px]">Rows are counted per table in the source and here afterwards.</p>{/if}

    <label class="mt-4 flex items-center gap-2 text-[12.5px] {v?.backups ? 'text-ink' : 'text-faint'}">
      <input type="checkbox" bind:checked={backupFirst} disabled={!v?.backups} class="accent-accent" />Back up {name} first
    </label>
    <p class="ml-6 mt-0.5 text-[12px] text-faint">{v?.backups ? 'So the import can be undone with a restore.' : 'This database has no backup schedule, so there is nothing to back up first.'}</p>

    <div class="mt-4 rounded-lg border border-warn/30 bg-warn/5 px-3 py-2 text-[12.5px] text-warn">
      <p class="flex items-start gap-1.5"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />{redis ? `The keys in the import replace ${name}'s keys.` : kind === 'mongodb' ? `Collections in the dump replace those of ${name}.` : `Tables in the dump are dropped and re-created in ${database || name}; others stay.`} Linked apps keep running: pause them for a cut-over.</p>
    </div>
    <label for="imp-confirm" class="mb-1.5 mt-4 block text-[13px] font-medium text-ink">Type <span class="mono">{name}</span> to confirm</label>
    <input id="imp-confirm" class="input mono" bind:value={confirm} autocomplete="off" spellcheck="false" aria-invalid={tried && !confirmed} />
    {#if tried && !confirmed}<p class="mt-1 text-[12px] text-bad">Type the database's name.</p>{/if}
    {#if formErr}<p class="mt-3 text-[12.5px] text-bad" role="alert">{formErr}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="import-form" class="btn-danger" disabled={busy || (tried && (!!urlErr || !confirmed))}><Icon name="download" class="size-3.5" />{busy ? 'Starting…' : 'Import'}</button>
  {/snippet}
</Modal>
