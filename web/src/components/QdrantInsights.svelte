<script>
  // Qdrant insights (GET /api/addons/{id}/insights for a qdrant service): the
  // server's version and its collections with points, indexed vectors,
  // segments, vector parameters, aliases and the size on disk and in RAM,
  // read by the control plane from Qdrant's REST API.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { bytes } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  let error = $state(null)
  let filter = $state('')

  const load = () => api.dbInsights(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const all = $derived(d.collections ?? [])
  const cols = $derived(all.filter((c) => !filter || c.name.toLowerCase().includes(filter.toLowerCase()) || (c.aliases ?? []).some((a) => a.toLowerCase().includes(filter.toLowerCase()))))
  const sum = (k) => all.reduce((a, c) => a + (c[k] ?? 0), 0)
  const num = (n) => (n ?? 0).toLocaleString('en')
  const statusClass = { green: 'bg-ok', yellow: 'bg-warn', grey: 'bg-faint', red: 'bg-bad' }
  const statusTitle = { green: 'Ready', yellow: 'Optimizing', grey: 'Optimizations pending (start on the next write)', red: 'An operation failed' }
  const vec = (x) => `${x.name ? x.name + ': ' : ''}${x.size} · ${x.distance}${x.on_disk ? ' · on disk' : ''}`
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <section class="card p-5" aria-labelledby="h-qdrant">
      <div class="flex flex-wrap items-center gap-3">
        <h2 id="h-qdrant" class="text-[14px] font-semibold">Server</h2>
        <span class="text-[12px] text-faint">Qdrant {d.version}</span>
      </div>
      <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-4">
        <div><dt class="text-muted">Collections</dt><dd class="text-[18px] font-semibold tabular-nums">{num(d.collection_count)}</dd></div>
        <div><dt class="text-muted">Points</dt><dd class="text-[18px] font-semibold tabular-nums">{num(sum('points'))}</dd><dd class="text-[11.5px] text-faint">{num(sum('indexed_vectors'))} vectors indexed</dd></div>
        <div><dt class="text-muted">On disk</dt><dd class="text-[18px] font-semibold tabular-nums">{d.sizes ? bytes(sum('disk_bytes')) : '–'}</dd></div>
        <div><dt class="text-muted">In RAM</dt><dd class="text-[18px] font-semibold tabular-nums">{d.sizes ? bytes(sum('ram_bytes')) : '–'}</dd></div>
      </dl>
      {#if !d.sizes}<p class="mt-2 text-[12px] text-faint">Sizes are not available: Qdrant's telemetry did not report segments.</p>{/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-collections">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-collections" class="text-[14px] font-semibold">Collections</h2>
        <span class="text-[12px] text-faint">{num(d.collection_count)}{d.truncated ? `, the first ${num(all.length)} by name shown` : ''}</span>
        <input class="input ml-auto h-8 w-48 text-[12.5px]" placeholder="Filter by name or alias" aria-label="Filter collections" bind:value={filter} />
      </div>
      {#if !all.length}
        <p class="px-5 py-4 text-[13px] text-muted">No collections yet: apps create them through the API.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr>
              <th class="px-5 py-2 font-medium">Collection</th>
              <th class="px-3 py-2 font-medium">Vectors</th>
              <th class="px-3 py-2 text-right font-medium">Points</th>
              <th class="px-3 py-2 text-right font-medium" title="Vectors in a search index (HNSW); small segments are searched without one">Indexed</th>
              <th class="px-3 py-2 text-right font-medium">Segments</th>
              <th class="px-3 py-2 text-right font-medium">Disk</th>
              <th class="px-5 py-2 text-right font-medium">RAM</th>
            </tr></thead>
            <tbody>
              {#each cols as c (c.name)}
                <tr class="border-t border-line align-top">
                  <td class="px-5 py-2">
                    <span class="inline-flex items-center gap-2"><span class="size-2 rounded-full {statusClass[c.status] ?? 'bg-faint'}" title={statusTitle[c.status] ?? c.status} aria-label="Status {c.status}"></span><span class="mono">{c.name}</span></span>
                    {#if c.aliases?.length}<div class="text-[11.5px] text-faint">alias {c.aliases.join(', ')}</div>{/if}
                    {#if c.optimizer && c.optimizer !== 'ok'}<div class="text-[11.5px] text-bad">optimizer {c.optimizer}</div>{/if}
                  </td>
                  <td class="px-3 py-2 text-[11.5px] text-muted">{#each c.vectors ?? [] as x, i (i)}<div class="mono">{vec(x)}</div>{/each}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(c.points)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(c.indexed_vectors)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(c.segments)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{d.sizes ? bytes(c.disk_bytes) : '–'}</td>
                  <td class="px-5 py-2 text-right tabular-nums">{d.sizes ? bytes(c.ram_bytes) : '–'}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
{/if}
