<script>
  // SQL console (POST /api/addons/{id}/query): a statement (postgres, mysql,
  // mariadb) or a command (redis) run in the database's primary, results
  // as a table. Read-only by default (a role that can only read, redis
  // read commands); admins of the project can switch to write, which runs
  // as the superuser. Every query is in the audit log with its text.
  // Explain / Explain analyze (not redis) show the statement's plan as a
  // tree (ExplainPlan); analyze runs it, rolled back.
  // The Saved queries sidebar (GET /api/addons/{id}/queries): own, the
  // project's shared ones and the built-in library; one runs through the
  // same route with "saved" and its typed parameters (SaveQuery saves).
  import Icon from './Icon.svelte'
  import DatabasePicker from './DatabasePicker.svelte'
  import ExplainPlan from './ExplainPlan.svelte'
  import SessionGate from './SessionGate.svelte'
  import SaveQuery from './SaveQuery.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { redisLike } from '../lib/format.js'
  import { csvText } from '../lib/sqlqueries.js'

  let { id, kind } = $props()
  const redis = $derived(redisLike(kind))
  // EXPLAIN ANALYZE: postgres and mariadb (mysql's prints only text).
  const analyzable = $derived(kind === 'postgres' || kind === 'mariadb')
  let database = $state(null) // one inside the add-on; '': the main one
  const inDb = $derived(database ? { database } : {})
  let sql = $state('')
  let write = $state(false)
  // Writes may need a reason or an approval (the project's terminal policy).
  let gateReady = $state(true)
  let reason = $state('')
  let busy = $state(false)
  let res = $state(null)
  let error = $state('')
  // The last queries of this browser session, newest first.
  let history = $state([])

  // Saved queries: the list, the one picked and its parameter values.
  let queries = $state(null)
  let qError = $state('')
  let picked = $state(null)
  let values = $state({})
  let saving = $state(false)
  const groups = $derived([
    { title: 'Mine', list: (queries ?? []).filter((q) => !q.builtin && !q.shared) },
    { title: 'Shared', list: (queries ?? []).filter((q) => !q.builtin && q.shared) },
    { title: 'Built-in', list: (queries ?? []).filter((q) => q.builtin) },
  ])
  async function loadQueries() {
    try { queries = await api.dbQueries(id); qError = '' } catch (e) { qError = e.message; queries = [] }
  }
  $effect(() => { if (id && kind) loadQueries() })
  function pick(q) {
    picked = q
    values = Object.fromEntries((q.params ?? []).map((p) => [p.name, p.default ?? '']))
    res = null
    error = ''
  }
  async function runSaved() {
    const q = picked
    if (!q || busy || (q.write && !gateReady)) return
    busy = 'saved'
    error = ''
    try {
      const params = {}
      for (const p of q.params ?? []) if (values[p.name] !== '' && values[p.name] != null) params[p.name] = String(values[p.name])
      res = await api.dbQuery(id, { saved: q.id, params, ...inDb }, q.write ? reason.trim() : '')
    } catch (e) {
      res = null
      error = e.message
    } finally { busy = false }
  }
  async function removeQuery(q) {
    if (!confirm(`Delete the saved query “${q.name}”?`)) return
    try {
      await api.deleteDbQuery(id, q.id)
      if (picked?.id === q.id) picked = null
      toast('Deleted.')
      loadQueries()
    } catch (e) { toast(e.message, 'bad') }
  }
  function download() {
    const url = URL.createObjectURL(new Blob([csvText(res)], { type: 'text/csv' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `${(picked?.name ?? 'query').replace(/[^\w.-]+/g, '-').toLowerCase()}.csv`
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const placeholder = $derived(redis ? 'GET session:42' : 'SELECT id, email FROM users ORDER BY id DESC LIMIT 20;')

  async function run(explain = '') {
    const q = sql.trim()
    if (!q || busy || (write && !gateReady)) return
    busy = explain || 'run'
    error = ''
    try {
      res = await api.dbQuery(id, { sql: q, write, ...(explain && { explain }), ...inDb }, write ? reason.trim() : '')
      history = [q, ...history.filter((h) => h !== q)].slice(0, 10)
    } catch (e) {
      res = null
      error = e.message
    } finally { busy = false }
  }
  const keydown = (e) => {
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); run() }
  }
  function csv() {
    const esc = (s) => (/[",\n]/.test(s ?? '') ? `"${String(s).replaceAll('"', '""')}"` : (s ?? ''))
    const text = [res.columns, ...res.rows].map((r) => r.map(esc).join(',')).join('\n')
    navigator.clipboard.writeText(text).then(() => toast('Copied as CSV.'), () => toast('Copy failed.', 'bad'))
  }
</script>

<div class="grid gap-4 lg:grid-cols-[16rem_minmax(0,1fr)]">
<aside class="card self-start overflow-hidden" aria-labelledby="h-saved">
  <div class="flex items-center gap-1.5 border-b border-line px-4 py-3">
    <h2 id="h-saved" class="text-[14px] font-semibold">Saved queries</h2>
    <HelpLink key="card.savedQueries" />
  </div>
  {#if queries === null}
    <p class="px-4 py-3 text-[12.5px] text-muted">Loading…</p>
  {:else}
    {#if qError}<p role="alert" class="px-4 py-2 text-[12.5px] text-bad">{qError}</p>{/if}
    <div class="max-h-[36rem] overflow-auto py-1">
      {#each groups as g (g.title)}
        {#if g.list.length}
          <p class="label px-4 pt-2 pb-1">{g.title}</p>
          <ul>
            {#each g.list as q (q.id)}
              <li class="group flex items-center">
                <button type="button" class="min-w-0 flex-1 truncate px-4 py-1.5 text-left text-[12.5px] hover:bg-surface-2 {picked?.id === q.id ? 'bg-surface-2 font-medium text-accent' : ''}"
                  aria-pressed={picked?.id === q.id} title={q.description || q.name} onclick={() => pick(q)}>
                  {q.name}{#if q.write}<span class="ml-1 text-warn">· writes</span>{/if}{#if !q.builtin && !q.addon}<span class="ml-1 text-faint">· all {kind}</span>{/if}
                </button>
                {#if q.can_delete}
                  <button type="button" class="btn-ghost mr-2 h-6 px-1.5 opacity-60 group-hover:opacity-100" aria-label="Delete {q.name}" onclick={() => removeQuery(q)}><Icon name="x" class="size-3" /></button>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      {/each}
    </div>
  {/if}
</aside>
<section class="card min-w-0 overflow-hidden" aria-labelledby="h-console">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-console" class="text-[14px] font-semibold">{redis ? (kind === 'valkey' ? 'Valkey console' : 'Redis console') : 'SQL console'}</h2>
    <DatabasePicker {id} {kind} field="sql-db" bind:value={database} />
    <span class="text-[12px] text-faint">Runs in the primary; at most 1000 rows, 30 s. Every query is in the audit log.</span>
    {#if can.admin(id)}
      <label class="ml-auto flex items-center gap-2 text-[12.5px]">
        <input type="checkbox" bind:checked={write} />
        Allow writes
      </label>
    {/if}
  </div>
  {#if picked}
    <div class="grid gap-3 border-b border-line bg-surface-2/50 p-5">
      <div class="flex flex-wrap items-start gap-2">
        <div class="row-text">
          <p class="text-[13.5px] font-semibold">{picked.name}
            <span class="chip ml-1">{picked.builtin ? 'built-in' : picked.shared ? 'shared' : 'mine'}</span>
            {#if picked.write}<span class="chip ml-1 text-warn">writes</span>{:else}<span class="chip ml-1">read-only</span>{/if}</p>
          {#if picked.description}<p class="mt-1 text-[12.5px] text-muted">{picked.description}</p>{/if}
        </div>
        <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => { sql = picked.sql; picked = null }}><Icon name="code" class="size-3" />Edit as new</button>
        <button type="button" class="btn-ghost h-7 px-2 text-[12px]" aria-label="Close the saved query" onclick={() => (picked = null)}><Icon name="x" class="size-3" /></button>
      </div>
      <pre class="max-h-48 overflow-auto rounded-lg border border-line bg-surface p-2 font-mono text-[12px] whitespace-pre-wrap">{picked.sql}</pre>
      <form class="grid gap-2" onsubmit={(e) => { e.preventDefault(); runSaved() }}>
        {#each picked.params ?? [] as p (p.name)}
          <div class="grid items-center gap-2 sm:grid-cols-[10rem_minmax(0,1fr)]">
            <label for="qp-{p.name}" class="text-[12.5px]"><span class="mono">:{p.name}</span> <span class="text-faint">{p.type}</span></label>
            {#if p.type === 'bool'}
              <select id="qp-{p.name}" class="input h-8 text-[12.5px]" bind:value={values[p.name]}><option value="">—</option><option value="true">true</option><option value="false">false</option></select>
            {:else}
              <input id="qp-{p.name}" class="input h-8 font-mono text-[12.5px]" inputmode={p.type === 'string' ? 'text' : 'decimal'} placeholder={p.help || (p.default ? '' : 'required')} bind:value={values[p.name]} />
            {/if}
          </div>
        {/each}
        {#if picked.write}
          <p role="note" class="flex items-center gap-2 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />Runs as the superuser.</p>
          {#if !write}<SessionGate kind="addons" {id} what="writes from the console" bind:ready={gateReady} bind:reason compact />{/if}
        {/if}
        <div><button type="submit" class="btn-primary h-8 px-3 text-[12.5px]" disabled={!!busy || (picked.write && (!can.admin(id) || !gateReady))}><Icon name="play" class="size-3" />{busy === 'saved' ? 'Running…' : 'Run saved query'}</button></div>
      </form>
    </div>
  {/if}
  <div class="grid gap-3 p-5">
    <label for="sql" class="sr-only">{redis ? 'Command' : 'SQL'}</label>
    <textarea id="sql" rows="5" spellcheck="false" class="input min-h-24 font-mono text-[12.5px]" {placeholder} bind:value={sql} onkeydown={keydown}></textarea>
    {#if write}
      <p role="note" class="flex items-center gap-2 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />
        {redis ? 'Any command runs, including ones that change or delete keys.' : 'Runs as the superuser: statements can change or drop data.'}</p>
      <SessionGate kind="addons" {id} what="writes from the console" bind:ready={gateReady} bind:reason compact />
    {:else}
      <p class="text-[12.5px] text-muted">{redis ? 'Read-only: only commands that read keys (GET, HGETALL, SCAN, TTL, INFO…).' : 'Read-only: runs as a role that can only read, so writes fail.'}</p>
    {/if}
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn-primary h-8 px-3 text-[12.5px]" disabled={!!busy || !sql.trim() || (write && !gateReady)} onclick={() => run()}><Icon name="play" class="size-3" />{busy === 'run' ? 'Running…' : 'Run'}</button>
      {#if !redis}
        <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={!!busy || !sql.trim()} onclick={() => run('plan')} title="The planner's plan without running the statement">
          <Icon name="branch" class="size-3" />{busy === 'plan' ? 'Explaining…' : 'Explain'}</button>
        {#if analyzable}
          <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={!!busy || !sql.trim()} onclick={() => run('analyze')}
            title={write ? 'Runs the statement as the superuser in a transaction that is rolled back' : 'Runs the statement read-only and measures each step; a statement that writes needs Allow writes'}>
            <Icon name="clock" class="size-3" />{busy === 'analyze' ? 'Analyzing…' : 'Explain analyze'}</button>
        {/if}
      {/if}
      <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={!sql.trim()} onclick={() => (saving = true)}><Icon name="plus" class="size-3" />Save query…</button>
      <span class="text-[12px] text-faint">Ctrl+Enter</span>
      {#if history.length}
        <label class="ml-auto flex items-center gap-2 text-[12.5px] text-muted">History
          <select class="input h-8 max-w-72 text-[12.5px]" onchange={(e) => { if (e.currentTarget.value) sql = e.currentTarget.value; e.currentTarget.value = '' }}>
            <option value="">Earlier queries…</option>
            {#each history as h (h)}<option value={h}>{h.length > 80 ? h.slice(0, 80) + '…' : h}</option>{/each}
          </select>
        </label>
      {/if}
    </div>
  </div>
  {#if error}
    <div role="alert" class="border-t border-line px-5 py-3 font-mono text-[12.5px] whitespace-pre-wrap text-bad">{error}</div>
  {:else if res?.plan}
    <ExplainPlan {res} />
  {:else if res}
    <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-2 text-[12.5px] text-muted">
      {#if res.columns?.length}<span>{res.rows.length} {res.rows.length === 1 ? 'row' : 'rows'}{res.truncated ? ' (truncated)' : ''}</span>{/if}
      {#if res.message}<span class="font-mono">{res.message}</span>{/if}
      <span>{res.ms} ms</span>
      {#if res.write}<span class="rounded bg-warn/15 px-1.5 text-warn">write</span>{/if}
      {#if res.columns?.length}
        <button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" onclick={csv}><Icon name="copy" class="size-3" />Copy CSV</button>
        <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={download}><Icon name="download" class="size-3" />Download CSV</button>
      {/if}
    </div>
    {#if res.columns?.length}
      <div class="max-h-[32rem] overflow-auto border-t border-line">
        <table class="w-full text-[12.5px]">
          <thead class="sticky top-0 bg-surface text-left text-muted"><tr>{#each res.columns as c, i (i)}<th class="px-3 py-2 font-medium whitespace-nowrap">{c}</th>{/each}</tr></thead>
          <tbody>
            {#each res.rows as r, i (i)}
              <tr class="border-t border-line">{#each r as cell, j (j)}<td class="max-w-96 truncate px-3 py-1.5 font-mono" title={cell}>{cell}</td>{/each}</tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  {/if}
</section>
</div>
<SaveQuery {id} {kind} {sql} {write} bind:open={saving} saved={(q) => { loadQueries(); pick(q) }} />
