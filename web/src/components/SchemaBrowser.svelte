<script>
  // Schema browser (the Schema tab of postgres, mysql and mariadb): the
  // schemas and a page of tables and views with row estimates and sizes
  // (GET /api/addons/{id}/schema, filtered by schema and a name search), and
  // one table's columns, indexes, foreign keys both ways, checks and a
  // view's definition (GET .../schema/table). Read from the catalogs.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { untrack } from 'svelte'
  import Icon from './Icon.svelte'
  import DatabasePicker from './DatabasePicker.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { bytes } from '../lib/format.js'

  let { id, kind } = $props()
  const pg = $derived(kind === 'postgres')
  let database = $state(null) // '': the main one
  let schema = $state('')
  let q = $state('')
  let list = $state(null) // the overview with every page loaded so far
  let loading = $state(false)
  let error = $state('')
  let sel = $state(null) // { schema, name } of the open table
  let table = $state(null)
  let tableErr = $state(null)
  let tableLoading = $state(false)
  // Another database: nothing of the one before fits.
  $effect(() => { database; untrack(() => { schema = ''; list = null; sel = null; table = null }) })

  const num = (n) => (n ?? 0).toLocaleString('en')
  const rows = (n) => (n < 0 ? '—' : `~${num(n)}`)
  const size = (b) => (b > 0 ? bytes(b) : '—')

  async function load(more = false) {
    const db = database
    loading = true
    error = ''
    try {
      const r = await api.dbSchema(id, { schema, q: q.trim(), offset: more ? list.tables.length : 0, database: db })
      if (db !== database) return
      list = more ? { ...r, tables: [...list.tables, ...r.tables] } : r
    } catch (e) {
      error = e
    } finally { loading = false }
  }
  // The search runs a moment after typing stops.
  let timer
  $effect(() => {
    schema; q
    clearTimeout(timer)
    if (database === null) return
    timer = setTimeout(() => load(), untrack(() => list) ? 300 : 0)
    return () => clearTimeout(timer)
  })

  async function open(s, name) {
    sel = { schema: s, name }
    tableLoading = true
    tableErr = null
    try { table = await api.dbSchemaTable(id, s, name, database) } catch (e) { table = null; tableErr = e } finally { tableLoading = false }
  }
  const isSel = (t) => sel?.schema === t.schema && sel?.name === t.name
  const qualified = (s, n) => (pg && (s !== 'public' || (list?.schemas?.length ?? 0) > 1) ? `${s}.${n}` : n)
  function copy(text) {
    navigator.clipboard.writeText(text).then(() => toast('Copied.'), () => toast('Copy failed.', 'bad'))
  }
</script>

<div class="grid items-start gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
  <section class="card overflow-hidden" aria-labelledby="h-schema">
    <div class="border-b border-line px-5 py-3">
      <h2 id="h-schema" class="text-[14px] font-semibold">Tables</h2>
      <p class="text-[12px] text-muted">From the database's catalogs; rows are the planner's estimate.</p>
      <div class="mt-3 flex flex-wrap items-center gap-2">
        <DatabasePicker {id} {kind} field="sc-db" bind:value={database} />
        {#if pg && list?.schemas?.length}
          <label class="sr-only" for="sc-schema">Schema</label>
          <select id="sc-schema" class="input h-8 w-auto py-0 text-[12.5px]" bind:value={schema}>
            <option value="">All schemas</option>
            {#each list.schemas as s (s.name)}<option value={s.name}>{s.name} ({s.tables + s.views})</option>{/each}
          </select>
        {/if}
        <label class="sr-only" for="sc-q">Search tables</label>
        <div class="relative min-w-[16ch] flex-1">
          <Icon name="search" class="pointer-events-none absolute top-2.5 left-2.5 size-3 text-faint" />
          <input id="sc-q" type="search" class="input h-8 w-full py-0 pl-7 text-[12.5px]" placeholder="Search tables" bind:value={q} />
        </div>
      </div>
    </div>
    {#if error}
      <ErrorState {error} retry={() => load()} what="the schema" compact class="m-3" />
    {:else if !list}
      <Skeleton rows={4} h="h-8" class="m-5" />
    {:else if !list.tables.length}
      <p class="px-5 py-4 text-[13px] text-muted">{list.q || list.schema ? 'No table matches.' : 'No tables yet: the database is empty until your app\'s migrations (or the Console) create some.'}</p>
    {:else}
      <div class="max-h-[36rem] overflow-auto">
        <table class="w-full text-[12.5px]">
          <thead class="sticky top-0 bg-surface text-left text-muted"><tr><th class="px-5 py-2 font-medium">Name</th><th class="px-3 py-2 text-right font-medium">Rows</th><th class="px-5 py-2 text-right font-medium">Size</th></tr></thead>
          <tbody>
            {#each list.tables as t (t.schema + '.' + t.name)}
              <tr class="border-t border-line {isSel(t) ? 'bg-accent/8' : ''}">
                <td class="max-w-[40ch] px-5 py-1.5">
                  <button type="button" class="mono line-clamp-1 break-all text-left text-accent hover:underline" title={t.comment || t.name} onclick={() => open(t.schema, t.name)}>{qualified(t.schema, t.name)}</button>
                  {#if t.kind !== 'table'}<span class="rounded bg-surface-2 px-1 text-[10.5px] text-muted">{t.kind}</span>{/if}
                </td>
                <td class="px-3 py-1.5 text-right tabular-nums">{rows(t.rows)}</td>
                <td class="px-5 py-1.5 text-right tabular-nums">{size(t.bytes)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if list && !error}
      <div class="flex items-center gap-3 border-t border-line px-5 py-2.5 text-[12px] text-muted">
        <span>{num(list.tables.length)} of {num(list.total)}{list.q ? ` matching “${list.q}”` : ''}</span>
        {#if list.truncated}<button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" disabled={loading} onclick={() => load(true)}>{loading ? 'Loading…' : 'Load more'}</button>{/if}
      </div>
    {/if}
  </section>

  <section class="card overflow-hidden" aria-label="Table">
    {#if !sel}
      <div class="px-5 py-10 text-center text-[13px] text-muted">
        <Icon name="db" class="mx-auto mb-2 size-5 text-faint" />
        Pick a table to see its columns, indexes and foreign keys.
      </div>
    {:else}
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 class="mono text-[14px] font-semibold break-all">{qualified(sel.schema, sel.name)}</h2>
        {#if table && !tableLoading}
          <span class="text-[12px] text-muted">{table.kind}{table.engine ? ` · ${table.engine}` : ''} · {rows(table.rows)} rows · {size(table.bytes)}</span>
        {/if}
        <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px]" onclick={() => copy(qualified(sel.schema, sel.name))}><Icon name="copy" class="size-3" />Copy name</button>
      </div>
      {#if tableErr}
        <ErrorState error={tableErr} retry={() => open(sel.schema, sel.name)} what="the table" compact class="m-3" />
      {:else if tableLoading || !table}
        <div class="m-5 h-40 animate-pulse rounded-lg bg-surface-2" aria-busy="true"></div>
      {:else}
        {#if table.comment}<p class="border-b border-line px-5 py-2 text-[12.5px] text-muted">{table.comment}</p>{/if}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Column</th><th class="px-3 py-2 font-medium">Type</th><th class="px-3 py-2 font-medium">Null</th><th class="px-5 py-2 font-medium">Default</th></tr></thead>
            <tbody>
              {#each table.columns as c (c.position)}
                <tr class="border-t border-line align-top">
                  <td class="px-5 py-1.5">
                    <span class="mono text-ink">{c.name}</span>
                    {#if c.primary}<span class="ml-1 rounded bg-accent/12 px-1 text-[10.5px] text-accent" title="In the primary key">PK</span>{/if}
                    {#if table.foreign_keys.some((f) => f.columns.includes(c.name))}<span class="ml-1 rounded bg-surface-2 px-1 text-[10.5px] text-muted" title="In a foreign key">FK</span>{/if}
                    {#if c.comment}<div class="text-[11.5px] text-faint">{c.comment}</div>{/if}
                  </td>
                  <td class="mono px-3 py-1.5 text-muted">{c.type}{#if c.extra}<div class="text-[11px] text-faint">{c.extra}</div>{/if}</td>
                  <td class="px-3 py-1.5 text-muted">{c.nullable ? 'yes' : 'no'}</td>
                  <td class="mono max-w-[32ch] truncate px-5 py-1.5 text-muted" title={c.default ?? ''}>{c.default ?? ''}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>

        {#if table.indexes.length}
          <h3 class="border-t border-line px-5 pt-3 pb-1 text-[12.5px] font-semibold">Indexes</h3>
          <ul class="px-5 pb-3 text-[12.5px]">
            {#each table.indexes as i (i.name)}
              <li class="flex flex-wrap items-baseline gap-x-2 py-0.5" title={i.definition ?? ''}>
                <span class="mono text-ink">{i.name}</span>
                {#if i.primary}<span class="rounded bg-accent/12 px-1 text-[10.5px] text-accent">primary</span>{:else if i.unique}<span class="rounded bg-surface-2 px-1 text-[10.5px] text-muted">unique</span>{/if}
                <span class="mono text-muted">{i.method?.toLowerCase()} ({i.columns.join(', ')}){i.where ? ` where ${i.where}` : ''}</span>
                {#if i.valid === false}<span class="rounded bg-bad/12 px-1 text-[10.5px] text-bad">invalid</span>{/if}
                {#if i.bytes}<span class="ml-auto tabular-nums text-faint">{bytes(i.bytes)}</span>{/if}
              </li>
            {/each}
          </ul>
        {/if}

        {#if table.foreign_keys.length}
          <h3 class="border-t border-line px-5 pt-3 pb-1 text-[12.5px] font-semibold">Foreign keys</h3>
          <ul class="px-5 pb-3 text-[12.5px]">
            {#each table.foreign_keys as f (f.name)}
              <li class="py-0.5">
                <span class="mono text-muted">({f.columns.join(', ')}) →</span>
                <button type="button" class="mono text-accent hover:underline" onclick={() => open(f.ref_schema, f.ref_table)}>{qualified(f.ref_schema, f.ref_table)}</button>
                <span class="mono text-muted">({f.ref_columns.join(', ')})</span>
                <span class="text-faint">· {f.name} · on delete {f.on_delete.toLowerCase()}</span>
              </li>
            {/each}
          </ul>
        {/if}

        {#if table.referenced_by.length}
          <h3 class="border-t border-line px-5 pt-3 pb-1 text-[12.5px] font-semibold">Referenced by</h3>
          <ul class="px-5 pb-3 text-[12.5px]">
            {#each table.referenced_by as f (f.schema + '.' + f.table + '.' + f.name)}
              <li class="py-0.5">
                <button type="button" class="mono text-accent hover:underline" onclick={() => open(f.schema, f.table)}>{qualified(f.schema, f.table)}</button>
                <span class="mono text-muted">({f.columns.join(', ')})</span>
                <span class="text-faint">· {f.name} · on delete {f.on_delete.toLowerCase()}</span>
              </li>
            {/each}
          </ul>
        {/if}

        {#if table.checks.length}
          <h3 class="border-t border-line px-5 pt-3 pb-1 text-[12.5px] font-semibold">Checks</h3>
          <ul class="px-5 pb-3 text-[12.5px]">
            {#each table.checks as c (c.name)}<li class="py-0.5"><span class="mono text-ink">{c.name}</span> <span class="mono text-muted">{c.definition}</span></li>{/each}
          </ul>
        {/if}

        {#if table.definition}
          <h3 class="border-t border-line px-5 pt-3 pb-1 text-[12.5px] font-semibold">Definition</h3>
          <pre class="mx-5 mb-4 max-h-80 overflow-auto rounded-lg border border-line bg-surface-2/50 p-3 font-mono text-[12px] whitespace-pre-wrap text-ink">{table.definition.trim()}</pre>
        {/if}
      {/if}
    {/if}
  </section>
</div>
