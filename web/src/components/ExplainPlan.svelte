<script>
  // A plan from the SQL console's EXPLAIN (POST /api/addons/{id}/query with
  // "explain"): the normalized tree with estimates, what ANALYZE measured
  // and each node's share; the most expensive nodes highlighted, hints
  // above, details and the engine's raw JSON on demand.
  import Icon from './Icon.svelte'
  import { toast } from '../lib/toast.svelte.js'

  let { res } = $props()
  let open = $state({}) // node id -> details shown
  let raw = $state(false)

  const rows = $derived.by(() => {
    const out = []
    const walk = (n, depth) => {
      out.push({ n, depth })
      for (const c of n.children ?? []) walk(c, depth + 1)
    }
    if (res.plan) walk(res.plan, 0)
    return out
  })
  const hinted = $derived(new Set((res.hints ?? []).map((h) => h.node)))
  const num = (v) => (v == null ? '—' : v >= 1e6 ? (v / 1e6).toFixed(1) + 'M' : v >= 1e4 ? Math.round(v / 1e3) + 'k' : String(+v.toFixed(2)))
  const ms = (v) => (v == null ? '—' : v < 1 ? v.toFixed(3) : v < 100 ? v.toFixed(1) : Math.round(v)) + (v == null ? '' : ' ms')
  const analyzed = $derived(res.unit === 'ms')
  // Estimated vs actual rows off by 10x or more.
  const miss = (n) => n.rows != null && n.actual_rows != null && Math.max(n.rows, n.actual_rows) >= 100 &&
    (n.actual_rows >= 10 * Math.max(n.rows, 1) || n.rows >= 10 * Math.max(n.actual_rows, 1))
  const detailText = (v) => (typeof v === 'object' ? JSON.stringify(v) : String(v))
  function copyRaw() {
    navigator.clipboard.writeText(JSON.stringify(res.raw, null, 2)).then(() => toast('Copied the plan JSON.'), () => toast('Copy failed.', 'bad'))
  }
</script>

<div class="border-t border-line">
  <div class="flex flex-wrap items-center gap-3 px-5 py-2 text-[12.5px] text-muted">
    <span class="font-medium text-ink">{res.explain === 'analyze' ? 'Explain analyze' : 'Explain'}</span>
    {#if res.planning_ms != null}<span>planning {ms(res.planning_ms)}</span>{/if}
    {#if res.execution_ms != null}<span>execution {ms(res.execution_ms)}</span>{/if}
    <span>{res.ms} ms in all</span>
    {#if res.write}<span class="rounded bg-warn/15 px-1.5 text-warn">write, rolled back</span>{/if}
    <span class="ml-auto flex items-center gap-2">
      <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => (raw = !raw)}><Icon name="code" class="size-3" />{raw ? 'Tree' : 'Raw JSON'}</button>
      <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={copyRaw}><Icon name="copy" class="size-3" />Copy JSON</button>
    </span>
  </div>
  {#if res.hints?.length}
    <ul class="grid gap-1 border-t border-line bg-warn/5 px-5 py-2 text-[12.5px]" aria-label="Hints">
      {#each res.hints as h, i (i)}
        <li class="flex items-start gap-2"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0 text-warn" /><span>{h.message}</span></li>
      {/each}
    </ul>
  {/if}
  {#if raw}
    <pre class="max-h-[32rem] overflow-auto border-t border-line px-5 py-3 font-mono text-[12px]">{JSON.stringify(res.raw, null, 2)}</pre>
  {:else}
    <div class="max-h-[32rem] overflow-auto border-t border-line">
      <table class="w-full text-[12.5px]">
        <thead class="sticky top-0 bg-surface text-left text-muted">
          <tr>
            <th class="px-3 py-2 font-medium">Node</th>
            <th class="px-3 py-2 text-right font-medium whitespace-nowrap">Est. rows</th>
            <th class="px-3 py-2 text-right font-medium">Cost</th>
            {#if analyzed}
              <th class="px-3 py-2 text-right font-medium whitespace-nowrap">Rows</th>
              <th class="px-3 py-2 text-right font-medium">Loops</th>
              <th class="px-3 py-2 text-right font-medium">Time</th>
            {/if}
            <th class="px-3 py-2 font-medium whitespace-nowrap" title={analyzed ? 'Own time, children taken away' : 'Own cost, children taken away'}>Share ({analyzed ? 'time' : 'cost'})</th>
          </tr>
        </thead>
        <tbody>
          {#each rows as { n, depth } (n.id)}
            <tr class="border-t border-line align-top {n.hot ? 'bg-bad/5' : ''}">
              <td class="px-3 py-1.5" style="padding-left: {0.75 + depth * 1.1}rem">
                <button type="button" class="flex items-start gap-1.5 text-left" aria-expanded={!!open[n.id]} onclick={() => (open[n.id] = !open[n.id])} disabled={!n.details}>
                  <Icon name="chevron" class="mt-0.5 size-3 shrink-0 transition-transform {n.details ? '' : 'opacity-0'} {open[n.id] ? 'rotate-90' : ''}" />
                  <span>
                    <span class="font-medium {n.hot ? 'text-bad' : ''}">{n.type}</span>
                    {#if n.relation}<span class="text-muted"> on </span><span class="font-mono">{n.relation}</span>{/if}
                    {#if n.index}<span class="text-muted"> using </span><span class="font-mono">{n.index}</span>{/if}
                    {#if hinted.has(n.id)}<Icon name="alert" class="ml-1 inline size-3 text-warn" />{/if}
                  </span>
                </button>
                {#if open[n.id] && n.details}
                  <dl class="mt-1 ml-5 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[12px]">
                    {#each Object.entries(n.details) as [k, v] (k)}
                      <dt class="text-muted">{k}</dt><dd class="font-mono break-all">{detailText(v)}</dd>
                    {/each}
                  </dl>
                {/if}
              </td>
              <td class="px-3 py-1.5 text-right font-mono {miss(n) ? 'text-warn' : ''}">{num(n.rows)}</td>
              <td class="px-3 py-1.5 text-right font-mono">{num(n.cost)}</td>
              {#if analyzed}
                <td class="px-3 py-1.5 text-right font-mono {miss(n) ? 'text-warn' : ''}" title={miss(n) ? 'Far from the estimate' : ''}>{num(n.actual_rows)}</td>
                <td class="px-3 py-1.5 text-right font-mono">{num(n.loops)}</td>
                <td class="px-3 py-1.5 text-right font-mono">{ms(n.actual_ms)}</td>
              {/if}
              <td class="px-3 py-1.5">
                <div class="flex items-center gap-2">
                  <div class="h-1.5 w-20 overflow-hidden rounded bg-line" aria-hidden="true"><div class="h-full {n.hot ? 'bg-bad' : 'bg-accent'}" style="width: {Math.min(100, n.share)}%"></div></div>
                  <span class="font-mono text-[12px] {n.hot ? 'text-bad' : 'text-muted'}">{n.share}%</span>
                </div>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>
