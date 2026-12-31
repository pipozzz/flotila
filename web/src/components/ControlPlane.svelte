<script>
  // Cluster → Control plane (admin): the numbers of the replica that
  // answered (request rate, errors, background loops and their leases).
  // Each replica keeps its own; Prometheus scrapes all of them (/metrics).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago, bytes } from '../lib/format.js'

  let v = $state(null)
  let error = $state('')
  let showLoops = $state(false)
  let showRoutes = $state(false)
  const load = () => api.controlPlane().then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })
  const rate = (x) => (x >= 10 ? Math.round(x) : x.toFixed(x >= 1 ? 1 : 2))
  const ms = (x) => (x >= 100 ? Math.round(x) : x.toFixed(1))
  const dur = (s) => (s >= 1 ? `${s.toFixed(1)} s` : `${Math.round(s * 1000)} ms`)
  let failing = $derived(v ? v.loops.filter((l) => l.errors > 0) : [])
  let leases = $derived(v ? v.loops.filter((l) => l.lease_held).map((l) => l.name) : [])
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-cp">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-cp" class="text-[14px] font-semibold">Control plane</h2>
    <span class="mr-auto text-[12px] text-faint">{#if v}This replica: <span class="mono">{v.replica}</span> · {v.version} · up since {ago(v.started)}{/if}</span>
    {#if v}
      <span class="text-[12px] {v.last_scrape ? 'text-faint' : 'text-warn'}" title="GET /metrics with the scrape token ({v.metrics_token === 'env' ? 'FLOTILA_METRICS_TOKEN' : v.metrics_token === 'stored' ? 'generated, in flotila/metrics-token' : 'none yet'})">
        <Icon name="chart" class="mr-1 inline size-3.5" />{v.last_scrape ? `Scraped ${ago(v.last_scrape)}` : 'Not scraped by Prometheus yet'}
      </span>
    {/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if v}
    {#if v.read_only}<p class="border-b border-line px-5 py-2 text-[12.5px] text-warn">Read-only: {v.read_only_reason}</p>{/if}
    <div class="grid grid-cols-2 gap-px bg-line sm:grid-cols-4">
      <div class="bg-surface px-5 py-3">
        <p class="label">Requests</p>
        <p class="mt-1 text-[16px] font-semibold tabular-nums">{rate(v.request_rate)}<span class="text-[12px] font-normal text-faint"> /s</span></p>
        <p class="text-[11.5px] text-faint">{v.requests.toLocaleString()} since start · {v.in_flight} in flight</p>
      </div>
      <div class="bg-surface px-5 py-3">
        <p class="label">Errors (5xx)</p>
        <p class="mt-1 text-[16px] font-semibold tabular-nums {v.error_rate > 0 ? 'text-bad' : ''}">{rate(v.error_rate)}<span class="text-[12px] font-normal text-faint"> /s</span></p>
        <p class="text-[11.5px] text-faint">{v.errors_5xx.toLocaleString()} since start · {v.errors_4xx.toLocaleString()} 4xx</p>
      </div>
      <div class="bg-surface px-5 py-3">
        <p class="label">Background loops</p>
        <p class="mt-1 text-[16px] font-semibold tabular-nums {failing.length ? 'text-warn' : ''}">{failing.length ? `${failing.length} with errors` : 'All quiet'}</p>
        <p class="text-[11.5px] text-faint">{v.loops.length} loops · leases held here: {leases.length}</p>
      </div>
      <div class="bg-surface px-5 py-3">
        <p class="label">Process</p>
        <p class="mt-1 text-[16px] font-semibold tabular-nums">{bytes(v.heap_bytes)}</p>
        <p class="text-[11.5px] text-faint">{v.goroutines} goroutines · schema v{v.stored_schema_version || v.schema_version}</p>
      </div>
    </div>
    {#if v.routes.length}
      <div class="border-t border-line px-5 py-3">
        <button type="button" class="flex items-center gap-1.5 text-[12.5px] font-medium text-muted hover:text-ink" aria-expanded={showRoutes} onclick={() => (showRoutes = !showRoutes)}>
          <Icon name={showRoutes ? 'down' : 'chevron'} class="size-3.5" />Busiest routes
        </button>
        {#if showRoutes}
        <ul class="mt-1.5 divide-y divide-line text-[12.5px]">
          {#each v.routes as r (r.pattern)}
            <li class="flex items-center gap-3 py-1.5">
              <span class="mono min-w-0 flex-1 truncate">{r.pattern}</span>
              {#if r.errors}<span class="tabular-nums text-bad">{r.errors} 5xx</span>{/if}
              <span class="tabular-nums text-faint">{r.avg_ms ? `${ms(r.avg_ms)} ms avg` : '—'}</span>
              <span class="w-20 text-right font-medium tabular-nums">{r.requests.toLocaleString()}</span>
            </li>
          {/each}
        </ul>
        {/if}
      </div>
    {/if}
    <div class="border-t border-line px-5 py-3">
      <button type="button" class="flex items-center gap-1.5 text-[12.5px] font-medium text-muted hover:text-ink" aria-expanded={showLoops} onclick={() => (showLoops = !showLoops)}>
        <Icon name={showLoops ? 'down' : 'chevron'} class="size-3.5" />Loops on this replica
      </button>
      {#if showLoops}
        <table class="mt-2 w-full text-left text-[12.5px]">
          <thead class="whitespace-nowrap text-[11px] uppercase tracking-wide text-faint">
            <tr><th class="py-1.5 pr-4 font-medium">Loop</th><th class="py-1.5 pr-4 font-medium">Last run</th><th class="py-1.5 pr-4 font-medium">Took</th><th class="py-1.5 pr-4 font-medium">Runs</th><th class="py-1.5 pr-4 font-medium">Errors</th><th class="py-1.5 font-medium">Lease</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each v.loops as l (l.name)}
              <tr>
                <td class="mono py-1.5 pr-4">{l.name}{#if l.running}<span class="ml-1.5 font-sans text-[11px] text-accent">running</span>{/if}</td>
                <td class="py-1.5 pr-4 text-faint">{l.last_run ? ago(l.last_run) : '—'}</td>
                <td class="py-1.5 pr-4 tabular-nums">{l.last_run ? dur(l.last_duration_s) : '—'}</td>
                <td class="py-1.5 pr-4 tabular-nums">{l.runs.toLocaleString()}</td>
                <td class="py-1.5 pr-4 tabular-nums {l.errors ? 'text-warn' : 'text-faint'}">{l.errors}</td>
                <td class="py-1.5">{#if !l.lease}<span class="text-faint">—</span>{:else if l.lease_held}<span class="text-ok">held here</span>{:else}<span class="text-faint">another replica</span>{/if}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
    </div>
    <p class="border-t border-line px-5 py-2 text-[11.5px] text-faint">Numbers are this replica's, since it started; Prometheus scrapes every replica at <span class="mono">/metrics</span>.</p>
  {/if}
</section>
