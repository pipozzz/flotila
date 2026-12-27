<script>
  // Postgres maintenance (GET /api/addons/{id}/maintenance): transaction ID
  // age against wraparound, per table dead rows, (auto)vacuum and analyze
  // times and estimated bloat of tables and indexes; an admin runs VACUUM
  // (ANALYZE), ANALYZE or REINDEX CONCURRENTLY in the background (POST),
  // and the runs (also the scheduled ones) are listed.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, bytes } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  let error = $state('')
  let pick = $state(null) // { action, schema, table | index, what }
  let open = $state(false)
  let busy = $state(false)

  const load = () => api.dbMaintenance(id).then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => { load() })
  // Faster while a run is in progress.
  const running = $derived(!!v?.running)
  $effect(() => {
    const t = setInterval(() => !document.hidden && load(), running ? 5000 : 15000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? null)
  const pctTone = (p) => (p >= (v?.fail_percent ?? 75) ? 'bg-bad' : p >= (v?.warn_percent ?? 50) ? 'bg-warn' : 'bg-ok')
  const name = (schema, n) => (schema === 'public' ? n : `${schema}.${n}`)
  const later = (a, b) => (!a ? b : !b ? a : new Date(a) > new Date(b) ? a : b)
  const millions = (n) => (n >= 1e6 ? `${(n / 1e6).toFixed(n >= 1e8 ? 0 : 1)} M` : n?.toLocaleString('en') ?? '—')
  const label = { vacuum: 'VACUUM (ANALYZE)', analyze: 'ANALYZE', reindex: 'REINDEX CONCURRENTLY' }
  const secs = (s) => (s == null ? '' : s < 90 ? `${s.toFixed(s < 10 ? 1 : 0)} s` : `${Math.round(s / 60)} min`)
  const bloat = (x) => (x.bloat_bytes == null ? null : x.bloat_bytes)

  function ask(action, schema, rel, isIndex) {
    pick = { action, ...(schema ? { schema } : {}), ...(rel ? (isIndex ? { index: rel } : { table: rel }) : {}), what: rel ? name(schema, rel) : 'the whole database' }
    open = true
  }
  async function start() {
    busy = true
    try {
      const { what, ...body } = pick
      await api.runMaintenance(id, body)
      toast(`${label[pick.action]} of ${what} started.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card overflow-hidden" aria-labelledby="h-maint">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-maint" class="mr-auto text-[14px] font-semibold">Maintenance</h2>
    {#if v?.schedule}<span class="text-[12.5px] text-muted">VACUUM (ANALYZE) on <code class="chip">{v.schedule}</code> UTC{v.next ? ` · next ${new Date(v.next).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })}` : ''}</span>
    {:else if v && can.admin(id)}<a class="text-[12.5px] text-accent hover:underline" href={href.editDB(id)}>Schedule a VACUUM</a>{/if}
    {#if can.admin(id) && d}
      <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={!!v.running} onclick={() => ask('vacuum')}><Icon name="play" class="size-3" />Vacuum database</button>
    {/if}
  </div>
  {#if error}
    <ErrorState error={error} retry={() => load()} what="the maintenance state" compact class="m-3" />
  {:else if !v}
    <div class="m-5 h-24 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    <div class="grid gap-4 px-5 py-4 sm:grid-cols-3">
      <div class="sm:col-span-2">
        <p class="text-[12.5px] text-muted">Transaction ID age <span class="text-faint">(wraparound at 2^31; writes stop near 100%)</span></p>
        {#if d}
          <div class="mt-1.5 flex items-center gap-3">
            <div class="h-2 flex-1 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Transaction ID age" aria-valuenow={d.xid_percent} aria-valuemin="0" aria-valuemax="100">
              <div class="h-full {pctTone(d.xid_percent)}" style="width: {Math.max(1, Math.min(100, d.xid_percent))}%"></div>
            </div>
            <span class="tabular-nums text-[13px] font-medium">{(+d.xid_percent).toFixed(1)}%</span>
          </div>
          <p class="mt-1 text-[12px] text-faint">{millions(d.xid_age)} transactions; autovacuum forces a freeze at {millions(d.freeze_max_age)}{d.xid_percent >= v.warn_percent ? '. Vacuum the tables with the oldest XID age below.' : '.'}</p>
        {:else}
          <p class="mt-1 text-[13px] text-muted">{v.error || 'The database is not running.'}</p>
        {/if}
      </div>
      {#if d}
        <div>
          <p class="text-[12.5px] text-muted">Autovacuum</p>
          <p class="mt-1 text-[13px] font-medium {d.autovacuum ? 'text-ok' : 'text-bad'}">{d.autovacuum ? 'On' : 'Off for the server'}</p>
        </div>
      {/if}
    </div>

    {#if v.running}
      <div class="flex flex-wrap items-center gap-2 border-t border-line px-5 py-3 text-[13px] text-accent">
        <Icon name="rotate" class="size-3.5 animate-spin" />
        <span><span class="mono">{label[v.running.action]}</span> of {v.running.target || 'the whole database'} is running, started {ago(v.running.started)} by {v.running.by}.</span>
        {#each d?.running ?? [] as p (p.pid)}
          <span class="text-[12px] text-muted">{p.command} {p.relation}: {p.phase}{p.blocks_total ? ` (${Math.round((100 * p.blocks_done) / p.blocks_total)}%)` : ''}</span>
        {/each}
      </div>
    {/if}

    {#if d}
      <div class="border-t border-line">
        <div class="px-5 pt-3"><h3 class="text-[13px] font-semibold">Tables</h3><p class="text-[12px] text-muted">By dead rows. Bloat is an <em>estimate</em> from the planner's statistics (no extension): space the live rows do not need, reused by new rows after a VACUUM; only VACUUM FULL or a rewrite gives it back to the disk.</p></div>
        {#if !d.tables.length}<p class="px-5 py-3 text-[13px] text-muted">No tables.</p>{:else}
          <div class="overflow-x-auto">
            <table class="mt-2 w-full text-[12.5px]">
              <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Table</th><th class="px-3 py-2 text-right font-medium">Dead rows</th><th class="px-3 py-2 font-medium">Last vacuum</th><th class="px-3 py-2 font-medium">Last analyze</th><th class="px-3 py-2 text-right font-medium" title="An estimate">Bloat (est.)</th><th class="px-3 py-2 text-right font-medium">XID age</th><th class="px-5 py-2"></th></tr></thead>
              <tbody>
                {#each d.tables as t (t.schema + '.' + t.name)}
                  {@const vac = later(t.last_vacuum, t.last_autovacuum)}
                  {@const an = later(t.last_analyze, t.last_autoanalyze)}
                  <tr class="border-t border-line align-top">
                    <td class="px-5 py-2"><span class="mono">{name(t.schema, t.name)}</span>{#if !t.autovacuum}<span class="ml-1.5 chip text-warn" title="autovacuum_enabled = false on this table">no autovacuum</span>{/if}<div class="text-[11.5px] text-faint">{bytes(t.bytes)} · ~{t.live_tuples.toLocaleString('en')} rows</div></td>
                    <td class="px-3 py-2 text-right tabular-nums">{t.dead_tuples.toLocaleString('en')}{#if t.dead_pct != null}<div class="text-[11.5px] {t.dead_pct >= 20 ? 'text-warn' : 'text-faint'}">{t.dead_pct}%</div>{/if}</td>
                    <td class="px-3 py-2">{vac ? ago(vac) : 'never'}{#if vac}<div class="text-[11.5px] text-faint">{vac === t.last_autovacuum ? 'auto' : 'manual'} · {t.vacuum_count + t.autovacuum_count}×</div>{/if}</td>
                    <td class="px-3 py-2">{an ? ago(an) : 'never'}{#if t.modified_since_analyze}<div class="text-[11.5px] text-faint">{t.modified_since_analyze.toLocaleString('en')} changed since</div>{/if}</td>
                    <td class="px-3 py-2 text-right tabular-nums">{#if bloat(t) == null}<span class="text-faint" title="No statistics: ANALYZE the table first">—</span>{:else}~{bytes(t.bloat_bytes)}<div class="text-[11.5px] {t.bloat_pct >= 30 ? 'text-warn' : 'text-faint'}">{t.bloat_pct}%</div>{/if}</td>
                    <td class="px-3 py-2 text-right tabular-nums">{millions(t.xid_age)}</td>
                    <td class="whitespace-nowrap px-5 py-2 text-right">
                      {#if can.admin(id)}
                        <button type="button" class="btn-outline h-7 px-2 text-[12px]" disabled={!!v.running} onclick={() => ask('vacuum', t.schema, t.name)}>Vacuum</button>
                        <button type="button" class="btn-ghost h-7 px-2 text-[12px]" disabled={!!v.running} onclick={() => ask('analyze', t.schema, t.name)}>Analyze</button>
                      {/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </div>

      <div class="border-t border-line">
        <div class="px-5 pt-3"><h3 class="text-[13px] font-semibold">Indexes</h3><p class="text-[12px] text-muted">By estimated bloat (btree indexes whose columns have statistics). REINDEX CONCURRENTLY rebuilds an index without blocking writes.</p></div>
        {#if !d.indexes.length}<p class="px-5 py-3 text-[13px] text-muted">No indexes.</p>{:else}
          <div class="overflow-x-auto">
            <table class="mt-2 w-full text-[12.5px]">
              <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Index</th><th class="px-3 py-2 font-medium">Table</th><th class="px-3 py-2 text-right font-medium">Size</th><th class="px-3 py-2 text-right font-medium" title="An estimate">Bloat (est.)</th><th class="px-5 py-2"></th></tr></thead>
              <tbody>
                {#each d.indexes as i (i.schema + '.' + i.name)}
                  <tr class="border-t border-line">
                    <td class="px-5 py-2"><span class="mono">{i.name}</span>{#if !i.valid}<span class="ml-1.5 chip text-bad" title="A failed CREATE INDEX or REINDEX CONCURRENTLY left it; drop it or reindex">invalid</span>{/if}{#if i.method !== 'btree'}<span class="ml-1.5 text-[11.5px] text-faint">{i.method}</span>{/if}</td>
                    <td class="mono px-3 py-2 text-muted">{name(i.schema, i.table)}</td>
                    <td class="px-3 py-2 text-right tabular-nums">{bytes(i.bytes)}</td>
                    <td class="px-3 py-2 text-right tabular-nums">{#if bloat(i) == null}<span class="text-faint" title="No estimate: not a btree, an expression, or no statistics">—</span>{:else}~{bytes(i.bloat_bytes)} <span class="text-[11.5px] {i.bloat_pct >= 30 ? 'text-warn' : 'text-faint'}">{i.bloat_pct}%</span>{/if}</td>
                    <td class="whitespace-nowrap px-5 py-2 text-right">
                      {#if can.admin(id)}<button type="button" class="btn-outline h-7 px-2 text-[12px]" disabled={!!v.running} onclick={() => ask('reindex', i.schema, i.name, true)}>Reindex</button>{/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </div>
    {/if}

    <div class="border-t border-line">
      <h3 class="px-5 pt-3 text-[13px] font-semibold">Runs</h3>
      {#if !v.runs.length}<p class="px-5 py-3 text-[13px] text-muted">None yet.</p>{:else}
        <ul class="divide-y divide-line">
          {#each v.runs as r (r.id)}
            <li class="px-5 py-2.5 text-[12.5px]">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                {#if r.status === 'succeeded'}<span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Done</span>
                {:else}<span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>{/if}
                <span class="mono">{label[r.action]}</span>
                <span class="text-muted">{r.target || 'whole database'}</span>
                <span class="text-faint">{r.by === 'schedule' ? 'scheduled' : `by ${r.by}`} · {ago(r.finished)} · {secs(r.seconds)}</span>
              </div>
              {#if r.error}<pre class="mono mt-1.5 max-h-32 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[12px] text-bad">{r.error}</pre>{/if}
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}
</section>

<Modal bind:open title={pick ? `${label[pick.action]}?` : ''}>
  {#if pick?.action === 'reindex'}<p>Index <span class="mono">{pick.what}</span> is rebuilt next to the old one and swapped in; reads and writes go on. It takes extra disk space for the copy while it runs. If it fails, an invalid index named <span class="mono">…_ccnew</span> may be left to drop.</p>
  {:else if pick?.action === 'analyze'}<p>The planner's statistics of <span class="mono">{pick.what}</span> are refreshed. Reads a sample of the rows; nothing is locked.</p>
  {:else}<p>Dead rows of {pick?.what === 'the whole database' ? 'the whole database' : pick?.what} are freed for reuse, old transaction IDs frozen and the statistics refreshed. Reads and writes go on; it adds I/O while it runs.</p>{/if}
  <p class="mt-2 text-[12.5px] text-muted">It runs in the background for up to 2 hours; the run is listed here and in the audit log.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Not now</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={start}>{busy ? 'Starting…' : 'Start'}</button>
  {/snippet}
</Modal>
