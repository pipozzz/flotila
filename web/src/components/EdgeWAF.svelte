<script>
  // The edge's web application firewall (admin): requests the OWASP Core
  // Rule Set matched on services with a waf, read from the end of every
  // edge node's log. A service's mode, paranoia and excluded rules are in
  // its app form.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'

  let { domains = [] } = $props() // the routes with a waf: [{domain, waf}]

  let data = $state(null)
  let error = $state('')
  let loading = $state(false)
  let domain = $state('')
  let open = $state(null) // the expanded request's id

  async function load() {
    loading = true
    try { data = await api.edgeWAF(domain); error = '' } catch (e) { error = e } finally { loading = false }
  }
  load()

  const outcome = {
    blocked: { label: 'Blocked', cls: 'bg-bad/10 text-bad' },
    would_block: { label: 'Would block', cls: 'bg-warn/10 text-warn' },
    matched: { label: 'Matched', cls: 'bg-surface-2 text-muted' },
  }
</script>

<section class="mt-10" aria-labelledby="h-ewaf">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-ewaf" class="text-[18px] font-semibold tracking-tight">Web application firewall</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Requests the OWASP Core Rule Set matched on services with a firewall, from the end of each edge node's log. <b>Would block</b>: a service in detect mode let a request through that block mode would stop. A rule that misfires for an app can be excluded in its app form.</p>
    </div>
    <select class="input h-9 w-56" bind:value={domain} onchange={load} aria-label="Domain">
      <option value="">All domains</option>
      {#each domains as d (d.domain)}<option value={d.domain}>{d.domain} ({d.waf})</option>{/each}
    </select>
    <button type="button" class="btn-ghost h-9 border border-line" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5" />Refresh</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if data}
    {#if data.domains.length}
      <div class="card mt-4 overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">Domain</th><th class="px-3 py-2 text-right font-medium">Blocked</th><th class="px-3 py-2 text-right font-medium">Would block</th><th class="px-3 py-2 text-right font-medium">Matched</th><th class="px-3 py-2 font-medium">Most matched rules</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each data.domains as d (d.domain)}
              <tr>
                <td class="mono px-5 py-2.5 text-[12.5px]">{d.domain || '(unknown)'}</td>
                <td class="px-3 py-2.5 text-right tabular-nums {d.blocked ? 'font-medium text-bad' : 'text-faint'}">{d.blocked}</td>
                <td class="px-3 py-2.5 text-right tabular-nums {d.would_block ? 'font-medium text-warn' : 'text-faint'}">{d.would_block}</td>
                <td class="px-3 py-2.5 text-right tabular-nums text-muted">{d.matched}</td>
                <td class="px-3 py-2.5">
                  <div class="flex flex-wrap gap-1 text-[11.5px]">
                    {#each d.top_rules as r (r.id)}<span class="mono rounded bg-surface-2 px-1.5 py-0.5 text-muted" title={r.msg}>{r.id} <span class="text-faint">×{r.count}</span></span>{/each}
                  </div>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    <div class="card mt-4 overflow-hidden">
      <div class="border-b border-line px-5 py-3">
        <p class="text-[13.5px] font-medium">Recent requests</p>
        <p class="text-[12px] text-muted">{data.nodes.length ? `From ${data.nodes.join(', ')}` : 'No edge node to read'}{data.recent.length && data.since ? `, since ${ago(data.since)}` : ''}; the newest 100.</p>
      </div>
      <ul class="divide-y divide-line">
        {#each data.recent as r (r.id + r.node)}
          <li class="px-5 py-2.5 text-[12.5px]">
            <button type="button" class="flex w-full flex-wrap items-center gap-x-3 gap-y-1 text-left" aria-expanded={open === r.id} onclick={() => (open = open === r.id ? null : r.id)}>
              <span class="rounded px-1.5 py-0.5 text-[11px] font-semibold {outcome[r.outcome]?.cls}">{outcome[r.outcome]?.label ?? r.outcome}</span>
              <span class="mono">{r.domain || '(unknown)'}</span>
              <span class="mono min-w-0 flex-1 truncate text-muted" title={r.uri}>{r.uri}</span>
              <span class="mono text-faint">{r.client}</span>
              {#if r.score}<span class="text-faint" title="Inbound anomaly score">score {r.score}</span>{/if}
              <span class="text-faint" title={new Date(r.time).toLocaleString()}>{ago(r.time)}</span>
            </button>
            {#if open === r.id}
              <ul class="mt-2 grid gap-1 rounded-lg bg-surface-2 p-3 text-[12px]">
                {#each r.rules as ru (ru.id)}
                  <li><span class="mono font-medium">{ru.id}</span> {ru.msg}{#if ru.severity && ru.severity !== 'unknown'}{' '}<span class="text-faint">· {ru.severity}</span>{/if}{#if ru.data}<div class="mono truncate text-faint" title={ru.data}>{ru.data}</div>{/if}</li>
                {:else}
                  <li class="text-faint">No rule lines for this request in the log.</li>
                {/each}
                <li class="text-faint">Edge node {r.node} · request {r.id}</li>
              </ul>
            {/if}
          </li>
        {:else}
          <li class="px-5 py-6 text-center text-[13px] text-muted">Nothing matched in the edge's recent log.</li>
        {/each}
      </ul>
    </div>
  {:else if !error}
    <Skeleton kind="lines" rows={3} class="mt-3" />
  {/if}
</section>
