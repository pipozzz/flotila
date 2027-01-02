<script>
  // Postgres insights (GET /api/addons/{id}/insights): the slowest, most
  // frequent and heaviest queries (pg_stat_statements), table and index
  // sizes with unused indexes, and the client connections, which an admin
  // can cancel or terminate.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, bytes } from '../lib/format.js'

  // enabled: the database's insights setting (the statistics need a restart
  // after turning it on, until then statements is false).
  let { id, enabled = false, database = '' } = $props()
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
  const unused = $derived((d.indexes ?? []).filter((i) => !i.scans && !i.unique && !i.primary))
  const views = [['slowest', 'Slowest', 'by mean time'], ['frequent', 'Most frequent', 'by calls'], ['heaviest', 'Most time', 'mean × calls']]
  const ms = (n) => (n >= 1000 ? `${(n / 1000).toFixed(2)} s` : `${(+n).toFixed(n < 10 ? 2 : 0)} ms`)

  async function reset() {
    busy = true
    try { await api.resetInsights(id); toast('Query statistics start over.'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function stop() {
    busy = true
    try {
      await api.stopConnection(id, pick.pid, pick.action)
      toast(pick.action === 'cancel' ? `Query of connection ${pick.pid} cancelled.` : `Connection ${pick.pid} terminated.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <section class="card overflow-hidden" aria-labelledby="h-q">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-q" class="text-[14px] font-semibold">Queries</h2>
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
          {#if enabled}Query statistics are on but postgres has not restarted since; they appear after the next restart or deploy of the database.
          {:else}Query statistics are off for this database. Turn on <em>Query insights</em> in <a class="text-accent hover:underline" href={href.editDB(id)}>its settings</a>; saving restarts the database.{/if}
        </p>
      {:else if !queries.length}
        <p class="px-5 py-4 text-[13px] text-muted">No queries recorded yet.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Query</th><th class="px-3 py-2 text-right font-medium">Calls</th><th class="px-3 py-2 text-right font-medium">Mean</th><th class="px-3 py-2 text-right font-medium">Total</th><th class="px-5 py-2 text-right font-medium">Rows</th></tr></thead>
            <tbody>
              {#each queries as q (q.id)}
                <tr class="border-t border-line align-top">
                  <td class="mono max-sm:min-w-52 max-w-[60ch] px-5 py-2"><span class="line-clamp-3 break-all" title={q.query}>{q.query}</span></td>
                  <td class="px-3 py-2 text-right tabular-nums">{q.calls}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{ms(q.mean_ms)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{ms(q.total_ms)}</td>
                  <td class="px-5 py-2 text-right tabular-nums">{q.rows}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card overflow-hidden" aria-labelledby="h-t">
        <h2 id="h-t" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Largest tables</h2>
        {#if !(d.tables ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No tables.</p>{:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Table</th><th class="px-3 py-2 text-right font-medium">Rows</th><th class="px-3 py-2 text-right font-medium">Data</th><th class="px-5 py-2 text-right font-medium">Indexes</th></tr></thead>
              <tbody>
                {#each d.tables as t (t.schema + '.' + t.name)}
                  <tr class="border-t border-line"><td class="mono px-5 py-2">{t.schema === 'public' ? '' : t.schema + '.'}{t.name}</td><td class="px-3 py-2 text-right tabular-nums">~{t.rows}</td><td class="px-3 py-2 text-right tabular-nums">{bytes(t.table_bytes)}</td><td class="px-5 py-2 text-right tabular-nums">{bytes(t.index_bytes)}</td></tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
      <section class="card overflow-hidden" aria-labelledby="h-i">
        <div class="border-b border-line px-5 py-3"><h2 id="h-i" class="text-[14px] font-semibold">Unused indexes</h2><p class="text-[12px] text-muted">Never scanned since the statistics started; they still slow down writes. Primary keys and unique indexes are left out.</p></div>
        {#if !unused.length}<p class="px-5 py-4 text-[13px] text-muted">None.</p>{:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <tbody>
                {#each unused as i (i.schema + '.' + i.name)}
                  <tr class="border-t border-line first:border-t-0"><td class="mono px-5 py-2">{i.name}</td><td class="mono px-3 py-2 text-muted">on {i.table}</td><td class="px-5 py-2 text-right tabular-nums">{bytes(i.bytes)}</td></tr>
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
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">PID</th><th class="px-3 py-2 font-medium">Client</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Query</th><th class="px-5 py-2"></th></tr></thead>
            <tbody>
              {#each d.connections as c (c.pid)}
                <tr class="border-t border-line align-top">
                  <td class="mono px-5 py-2">{c.pid}</td>
                  <td class="px-3 py-2"><span class="mono">{c.user}</span>{#if c.application}<span class="text-muted"> · {c.application}</span>{/if}<div class="text-[11.5px] text-faint">{c.client ?? 'local'}{c.started ? ` · connected ${ago(c.started)}` : ''}</div></td>
                  <td class="px-3 py-2">{c.state ?? '—'}{#if c.wait}<div class="text-[11.5px] text-warn">waits: {c.wait}</div>{/if}{#if c.state === 'active' && c.query_start}<div class="text-[11.5px] text-faint">for {ago(c.query_start).replace(' ago', '')}</div>{/if}</td>
                  <td class="mono max-sm:min-w-52 max-w-[50ch] px-3 py-2"><span class="line-clamp-2 break-all" title={c.query}>{c.query || '—'}</span></td>
                  <td class="whitespace-nowrap px-5 py-2 text-right">
                    {#if can.admin(id)}
                      {#if c.state === 'active'}<button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => { pick = { pid: c.pid, action: 'cancel' }; open = true }}>Cancel query</button>{/if}
                      <button type="button" class="btn-outline h-7 px-2 text-[12px] text-bad" onclick={() => { pick = { pid: c.pid, action: 'terminate' }; open = true }}>Terminate</button>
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

<Modal bind:open title={pick?.action === 'cancel' ? 'Cancel the query?' : 'Terminate the connection?'}>
  {#if pick?.action === 'cancel'}<p>The running query of connection <span class="mono">{pick?.pid}</span> stops with an error; the connection stays open.</p>
  {:else}<p>Connection <span class="mono">{pick?.pid}</span> is closed; an open transaction is rolled back. Apps usually reconnect.</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Keep it</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={stop}>{busy ? 'Working…' : pick?.action === 'cancel' ? 'Cancel query' : 'Terminate'}</button>
  {/snippet}
</Modal>
