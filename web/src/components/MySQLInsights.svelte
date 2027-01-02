<script>
  // MySQL and MariaDB insights (GET /api/addons/{id}/insights): statement
  // digests from performance_schema (slowest, most frequent, most time),
  // table sizes, unused and redundant indexes, and the connections, whose
  // statement or connection an admin can kill.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, bytes } from '../lib/format.js'

  let { id, database = '' } = $props()
  let v = $state(null)
  let error = $state(null)
  let view = $state('slowest')
  let pick = $state(null) // { pid, action }
  let open = $state(false)
  let busy = $state(false)

  const load = () => api.dbInsights(id, database).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const queries = $derived(d[view] ?? [])
  const engine = $derived(v?.kind === 'mariadb' ? 'MariaDB' : 'MySQL')
  const views = [['slowest', 'Slowest', 'by mean time'], ['frequent', 'Most frequent', 'by calls'], ['heaviest', 'Most time', 'mean × calls']]
  const ms = (n) => (n >= 1000 ? `${(n / 1000).toFixed(2)} s` : `${(+n).toFixed(n < 10 ? 2 : 0)} ms`)
  const secs = (n) => (n >= 3600 ? `${Math.floor(n / 3600)} h` : n >= 60 ? `${Math.floor(n / 60)} min` : `${n} s`)
  const cols = (c) => (c ?? []).join(', ')

  async function reset() {
    busy = true
    try { await api.resetInsights(id); toast('Statement statistics start over.'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function stop() {
    busy = true
    try {
      await api.stopConnection(id, pick.pid, pick.action)
      toast(pick.action === 'cancel' ? `Statement of connection ${pick.pid} killed.` : `Connection ${pick.pid} killed.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  function copy(text) {
    navigator.clipboard?.writeText(text).then(() => toast('Copied.'), () => {})
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <section class="card overflow-hidden" aria-labelledby="h-q">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-q" class="text-[14px] font-semibold">Statements</h2>
        <span class="text-[12px] text-faint">{engine} {d.version}</span>
        {#if v.statements}
          <div class="flex gap-1" role="tablist">
            {#each views as [key, label, hint] (key)}
              <button type="button" role="tab" aria-selected={view === key} title={hint} class="rounded-md px-2.5 py-1 text-[12.5px] {view === key ? 'bg-surface-2 font-medium' : 'text-muted hover:text-fg'}" onclick={() => (view = key)}>{label}</button>
            {/each}
          </div>
          <span class="text-[12px] text-faint">{d.stats_since ? `since ${ago(d.stats_since)}` : ''}</span>
          <button type="button" class="btn-outline ml-auto h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={reset}><Icon name="rotate" class="size-3" />Reset statistics</button>
        {/if}
      </div>
      {#if !v.statements}
        <p class="px-5 py-4 text-[13px] text-muted">
          {#if !v.performance_schema && v.enabled}Query insights are on but {engine} has not restarted since; the statistics appear after the next restart or deploy of the database.
          {:else if !v.performance_schema}<span class="mono">performance_schema</span> is off for this database, so there are no statement statistics or unused indexes; tables, redundant indexes and connections are below. Turn on <em>Query insights</em> in <a class="text-accent hover:underline" href={href.editDB(id)}>its settings</a>; saving restarts the database.
          {:else}<span class="mono">performance_schema</span> is on but its <span class="mono">statements_digest</span> consumer is off.{/if}
        </p>
      {:else if !queries.length}
        <p class="px-5 py-4 text-[13px] text-muted">No statements recorded yet.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Statement</th><th class="px-3 py-2 text-right font-medium">Calls</th><th class="px-3 py-2 text-right font-medium">Mean</th><th class="px-3 py-2 text-right font-medium">Total</th><th class="px-3 py-2 text-right font-medium">Rows sent</th><th class="px-5 py-2 text-right font-medium" title="Rows read to answer; far more than sent hints at a missing index">Examined</th></tr></thead>
            <tbody>
              {#each queries as q (q.id)}
                <tr class="border-t border-line align-top">
                  <td class="mono max-w-[60ch] px-5 py-2"><span class="line-clamp-3 break-all" title={q.query}>{q.query}</span>{#if q.errors}<div class="text-[11.5px] text-bad">{q.errors} errors</div>{/if}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{q.calls}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{ms(q.mean_ms)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{ms(q.total_ms)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{q.rows}</td>
                  <td class="px-5 py-2 text-right tabular-nums {q.rows_examined > 100 * Math.max(q.rows, q.calls) ? 'text-warn' : ''}">{q.rows_examined}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-t">
      <h2 id="h-t" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Largest tables</h2>
      {#if !(d.tables ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No tables.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Table</th><th class="px-3 py-2 font-medium">Engine</th><th class="px-3 py-2 text-right font-medium">Rows</th><th class="px-3 py-2 text-right font-medium">Data</th><th class="px-5 py-2 text-right font-medium">Indexes</th></tr></thead>
            <tbody>
              {#each d.tables as t (t.name)}
                <tr class="border-t border-line"><td class="mono px-5 py-2">{t.name}</td><td class="px-3 py-2 text-muted">{t.engine}</td><td class="px-3 py-2 text-right tabular-nums">~{t.rows}</td><td class="px-3 py-2 text-right tabular-nums">{bytes(t.table_bytes)}</td><td class="px-5 py-2 text-right tabular-nums">{bytes(t.index_bytes)}</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card overflow-hidden" aria-labelledby="h-i">
        <div class="border-b border-line px-5 py-3"><h2 id="h-i" class="text-[14px] font-semibold">Unused indexes</h2><p class="text-[12px] text-muted">Not used since {engine} started; they still slow down writes. Primary keys and unique indexes are left out.</p></div>
        {#if d.unused_indexes == null}<p class="px-5 py-4 text-[13px] text-muted">Needs <span class="mono">performance_schema</span>.</p>
        {:else if !d.unused_indexes.length}<p class="px-5 py-4 text-[13px] text-muted">None.</p>{:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <tbody>
                {#each d.unused_indexes as i (i.table + '.' + i.name)}
                  <tr class="border-t border-line first:border-t-0"><td class="mono px-5 py-2">{i.name}</td><td class="mono px-3 py-2 text-muted">on {i.table} ({cols(i.columns)})</td></tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
      <section class="card overflow-hidden" aria-labelledby="h-r">
        <div class="border-b border-line px-5 py-3"><h2 id="h-r" class="text-[14px] font-semibold">Redundant indexes</h2><p class="text-[12px] text-muted">Their columns lead another index of the table, which answers the same lookups.</p></div>
        {#if !(d.redundant_indexes ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">None.</p>{:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <tbody>
                {#each d.redundant_indexes as i (i.table + '.' + i.name)}
                  <tr class="border-t border-line align-top first:border-t-0">
                    <td class="px-5 py-2"><span class="mono">{i.name}</span> <span class="mono text-muted">({cols(i.columns)})</span><div class="text-[11.5px] text-faint">on {i.table}, covered by <span class="mono">{i.by}</span> ({cols(i.by_columns)})</div></td>
                    <td class="px-5 py-2 text-right"><button type="button" class="btn-ghost h-7 px-2 text-[12px]" title={i.drop} onclick={() => copy(i.drop)}><Icon name="copy" class="size-3" />Copy DROP</button></td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
    </div>

    <section class="card overflow-hidden" aria-labelledby="h-c">
      <h2 id="h-c" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Connections <span class="font-normal text-muted">{(d.connections ?? []).length}</span></h2>
      {#if !(d.connections ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No client connections.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">ID</th><th class="px-3 py-2 font-medium">Client</th><th class="px-3 py-2 font-medium">Command</th><th class="px-3 py-2 font-medium">Statement</th><th class="px-5 py-2"></th></tr></thead>
            <tbody>
              {#each d.connections as c (c.pid)}
                <tr class="border-t border-line align-top">
                  <td class="mono px-5 py-2">{c.pid}</td>
                  <td class="px-3 py-2"><span class="mono">{c.user}</span>{#if c.database}<span class="text-muted"> · {c.database}</span>{/if}<div class="text-[11.5px] text-faint">{c.client || 'local'}</div></td>
                  <td class="px-3 py-2">{c.command} <span class="text-faint">for {secs(c.time_s)}</span>{#if c.state}<div class="text-[11.5px] text-muted">{c.state}</div>{/if}</td>
                  <td class="mono max-w-[50ch] px-3 py-2"><span class="line-clamp-2 break-all" title={c.query}>{c.query || '—'}</span></td>
                  <td class="whitespace-nowrap px-5 py-2 text-right">
                    {#if can.admin(id)}
                      {#if c.command === 'Query'}<button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => { pick = { pid: c.pid, action: 'cancel' }; open = true }}>Kill query</button>{/if}
                      <button type="button" class="btn-outline h-7 px-2 text-[12px] text-bad" onclick={() => { pick = { pid: c.pid, action: 'terminate' }; open = true }}>Kill connection</button>
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
{/if}

<Modal bind:open title={pick?.action === 'cancel' ? 'Kill the statement?' : 'Kill the connection?'}>
  {#if pick?.action === 'cancel'}<p>The running statement of connection <span class="mono">{pick?.pid}</span> stops with an error (<span class="mono">KILL QUERY</span>); the connection stays open.</p>
  {:else}<p>Connection <span class="mono">{pick?.pid}</span> is closed (<span class="mono">KILL CONNECTION</span>); an open transaction is rolled back. Apps usually reconnect.</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Keep it</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={stop}>{busy ? 'Working…' : pick?.action === 'cancel' ? 'Kill query' : 'Kill connection'}</button>
  {/snippet}
</Modal>
