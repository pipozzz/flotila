<script>
  // Postgres missing index advice (GET /api/addons/{id}/insights/indexes/advice):
  // indexes the plans of the heaviest statements could use, each with its
  // CREATE INDEX CONCURRENTLY statement to copy, and the tables read most
  // by sequential scans. Planning only (EXPLAIN): loaded with the tab and
  // again by Check again. The project's admin can create a suggestion:
  // the server builds and runs the statement (POST .../advice/create),
  // behind the session gate like a console write.
  import ErrorState from './ErrorState.svelte'
  import Copy from './Copy.svelte'
  import HelpLink from './HelpLink.svelte'
  import Icon from './Icon.svelte'
  import SessionGate from './SessionGate.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'

  let { id, database = '' } = $props()
  let v = $state(null)
  let error = $state(null)
  let busy = $state(false)
  // Create: per suggestion (by statement) the request running or its answer.
  let made = $state({})
  let gateReady = $state(false)
  let reason = $state('')
  const admin = $derived(can.admin(id))

  async function create(s) {
    made[s.statement] = { busy: true }
    try { made[s.statement] = await api.dbCreateIndex(id, s, reason.trim(), database) } catch (e) { made[s.statement] = { error: e.message } }
  }

  async function load() {
    busy = true
    try { v = await api.dbIndexAdvice(id, database); error = null } catch (e) { error = e } finally { busy = false }
  }
  $effect(() => { load() })
  const name = (schema, n) => (schema === 'public' ? n : `${schema}.${n}`)
  const ms = (n) => (n >= 1000 ? `${(n / 1000).toFixed(1)} s` : `${(+n).toFixed(0)} ms`)
  const num = (n) => (n ?? 0).toLocaleString('en')
</script>

<section class="card overflow-hidden" aria-labelledby="h-advice">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-advice" class="text-[14px] font-semibold">Index advice</h2>
    <HelpLink key="card.indexAdvice" />
    <span class="mr-auto text-[12.5px] text-muted">from the plans of the heaviest queries{admin ? '' : '; nothing is created'}</span>
    <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={load}><Icon name="rotate" class="size-3" />{busy ? 'Checking…' : 'Check again'}</button>
  </div>
  {#if error}
    <ErrorState {error} retry={load} what="the index advice" compact class="m-3" />
  {:else if !v}
    <div class="m-5 h-24 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    {#if !v.statements}
      <p class="px-5 pt-4 text-[13px] text-muted">Query statistics (pg_stat_statements) are not loaded, so no statement could be explained. Turn on <b>Query insights</b> in the database's settings.</p>
    {:else if !v.generic_plans && v.failed}
      <p class="px-5 pt-4 text-[13px] text-muted">Postgres before 16 cannot plan statements with parameters ($1) without values: {v.failed} of {v.explained + v.failed} statements were skipped.</p>
    {/if}
    {#if v.suggestions.length}
      {#if admin}<div class="px-5 pt-3"><SessionGate kind="addons" {id} what="creating an index" bind:ready={gateReady} bind:reason compact /></div>{/if}
      <ul class="divide-y divide-line">
        {#each v.suggestions as s (s.statement)}
          <li class="px-5 py-3.5">
            <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
              <span class="text-[13.5px] font-medium">{name(s.schema, s.table)} <span class="text-muted">({s.columns.join(', ')})</span></span>
              <span class="text-[12.5px] text-muted">{num(s.rows)} rows · helps {s.queries.length} {s.queries.length === 1 ? 'query' : 'queries'} taking {ms(s.total_ms)} in total</span>
            </div>
            <div class="mt-2 flex flex-wrap items-center gap-2 rounded-lg bg-surface-2 px-3 py-1.5">
              <code class="mono row-text break-all text-[12.5px]">{s.statement}</code>
              <Copy text={s.statement} label="Copy the CREATE INDEX statement for {s.table}" />
              {#if admin}
                {@const m = made[s.statement]}
                <button type="button" class="btn-outline h-7 shrink-0 px-2.5 text-[12.5px]" disabled={m?.busy || m?.status || !gateReady}
                  aria-label="Create the index on {s.table} ({s.columns.join(', ')})" onclick={() => create(s)}><Icon name="plus" class="size-3" />{m?.busy ? 'Creating…' : 'Create index'}</button>
              {/if}
            </div>
            {#if made[s.statement] && !made[s.statement].busy}
              {@const m = made[s.statement]}
              <p class="mt-1.5 text-[12.5px] {m.error ? 'text-bad' : m.status === 'running' ? 'text-warn' : 'text-ok'}" role={m.error ? 'alert' : 'status'}>
                {#if m.error}{m.error}
                {:else if m.status === 'created'}Created {m.index} in {ms(m.ms)}. Check again to see the advice without it; add the statement to your migrations too.
                {:else if m.status === 'exists'}{m.index} already exists.
                {:else}{m.message}{/if}
              </p>
            {/if}
            <p class="mt-1.5 text-[12.5px] text-muted">{s.reason}</p>
            <details class="mt-1 text-[12.5px]">
              <summary class="cursor-pointer text-accent">Queries</summary>
              <ul class="mt-1 grid gap-1">
                {#each s.queries as q (q.id)}
                  <li class="flex gap-3"><code class="mono min-w-0 flex-1 truncate" title={q.query}>{q.query}</code><span class="shrink-0 tabular-nums text-muted">{num(q.calls)} calls · {ms(q.total_ms)}</span></li>
                {/each}
              </ul>
            </details>
          </li>
        {/each}
      </ul>
    {:else if v.statements}
      <p class="px-5 py-4 text-[13px] text-muted">No missing index found in the {v.explained} heaviest {v.explained === 1 ? 'query' : 'queries'}.</p>
    {/if}
    {#if v.tables.length}
      <div class="border-t border-line px-5 py-3">
        <h3 class="text-[12.5px] font-medium text-muted">Most rows read by sequential scans</h3>
        <div class="mt-1.5 overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-faint"><tr><th class="py-1 font-normal">Table</th><th class="py-1 text-right font-normal">Rows</th><th class="py-1 text-right font-normal">Seq scans</th><th class="py-1 text-right font-normal">Rows read</th><th class="py-1 text-right font-normal">Index scans</th></tr></thead>
            <tbody class="tabular-nums">
              {#each v.tables as t (t.schema + '.' + t.name)}
                <tr class="border-t border-line"><td class="py-1">{name(t.schema, t.name)}</td><td class="py-1 text-right">{num(t.rows)}</td><td class="py-1 text-right">{num(t.seq_scans)}</td><td class="py-1 text-right">{num(t.seq_rows)}</td><td class="py-1 text-right">{num(t.index_scans)}</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    {/if}
  {/if}
</section>
