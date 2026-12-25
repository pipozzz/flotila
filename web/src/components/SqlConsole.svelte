<script>
  // SQL console (POST /api/dbs/{id}/query): a statement (postgres, mysql,
  // mariadb) or a command (redis) run in the database's primary, results
  // as a table. Read-only by default (a role that can only read, redis
  // read commands); admins of the project can switch to write, which runs
  // as the superuser. Every query is in the audit log with its text.
  // Explain / Explain analyze (not redis) show the statement's plan as a
  // tree (ExplainPlan); analyze runs it, rolled back.
  import Icon from './Icon.svelte'
  import ExplainPlan from './ExplainPlan.svelte'
  import SessionGate from './SessionGate.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { redisLike } from '../lib/format.js'

  let { id, kind } = $props()
  const redis = $derived(redisLike(kind))
  // EXPLAIN ANALYZE: postgres and mariadb (mysql's prints only text).
  const analyzable = $derived(kind === 'postgres' || kind === 'mariadb')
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

  const placeholder = $derived(redis ? 'GET session:42' : 'SELECT id, email FROM users ORDER BY id DESC LIMIT 20;')

  async function run(explain = '') {
    const q = sql.trim()
    if (!q || busy || (write && !gateReady)) return
    busy = explain || 'run'
    error = ''
    try {
      res = await api.dbQuery(id, explain ? { sql: q, write, explain } : { sql: q, write }, write ? reason.trim() : '')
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

<section class="card overflow-hidden" aria-labelledby="h-console">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-console" class="text-[14px] font-semibold">{redis ? (kind === 'valkey' ? 'Valkey console' : 'Redis console') : 'SQL console'}</h2>
    <span class="text-[12px] text-faint">Runs in the primary; at most 1000 rows, 30 s. Every query is in the audit log.</span>
    {#if can.admin(id)}
      <label class="ml-auto flex items-center gap-2 text-[12.5px]">
        <input type="checkbox" bind:checked={write} />
        Allow writes
      </label>
    {/if}
  </div>
  <div class="grid gap-3 p-5">
    <label for="sql" class="sr-only">{redis ? 'Command' : 'SQL'}</label>
    <textarea id="sql" rows="5" spellcheck="false" class="input min-h-24 font-mono text-[12.5px]" {placeholder} bind:value={sql} onkeydown={keydown}></textarea>
    {#if write}
      <p role="note" class="flex items-center gap-2 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />
        {redis ? 'Any command runs, including ones that change or delete keys.' : 'Runs as the superuser: statements can change or drop data.'}</p>
      <SessionGate kind="dbs" {id} what="writes from the console" bind:ready={gateReady} bind:reason compact />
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
      {#if res.columns?.length}<button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" onclick={csv}><Icon name="copy" class="size-3" />Copy CSV</button>{/if}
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
