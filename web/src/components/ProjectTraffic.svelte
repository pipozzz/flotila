<script>
  // Traffic per app of a project through the edge (requests, 5xx, p95,
  // bytes) from the edge's access log; each row opens the app's Traffic tab.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { bytes } from '../lib/format.js'

  let { project } = $props()
  let range = $state('24h')
  let d = $state(null)
  let error = $state(null)
  const load = () => api.projectTraffic(project, range).then((x) => { d = x; error = null }).catch((e) => (error = e))
  $effect(() => { project; range; load() })
  const n = (x) => (x >= 1e6 ? `${(x / 1e6).toFixed(1)}M` : x >= 1e4 ? `${Math.round(x / 1e3)}k` : x >= 1e3 ? `${(x / 1e3).toFixed(1)}k` : String(x ?? 0))
  const peak = $derived(Math.max(1, ...(d?.apps ?? []).map((a) => a.requests)))
  const name = (id) => id.split('--').slice(1).join(' / ')
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-ptraffic">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-ptraffic" class="mr-auto text-[15px] font-semibold">Traffic</h2>
    <div class="inline-flex rounded-lg border border-line p-0.5" role="group" aria-label="Range">
      {#each ['1h', '24h', '7d'] as r (r)}
        <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {range === r ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={range === r} onclick={() => (range = r)}>{r}</button>
      {/each}
    </div>
  </div>
  {#if error}<ErrorState {error} retry={load} what="the traffic" compact class="m-3" />{/if}
  {#if !d}
    {#if !error}<Skeleton kind="lines" rows={3} class="m-5" />{/if}
  {:else if !d.available}
    <p class="px-5 py-6 text-[13px] text-muted">{d.reason}{#if d.reason?.includes('access log')}{' '}<a class="text-accent hover:underline" href={href.edge()}>Edge settings</a>{/if}</p>
  {:else if !d.apps.length}
    <p class="px-5 py-6 text-[13px] text-faint">No requests in this range.</p>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-[13px]">
        <thead><tr class="text-left text-[11.5px] text-faint"><th class="px-5 py-2 font-medium">App</th><th class="px-3 py-2 text-right font-medium">Requests</th><th class="px-3 py-2 text-right font-medium">5xx</th><th class="px-3 py-2 text-right font-medium">p95</th><th class="px-5 py-2 text-right font-medium">Sent</th></tr></thead>
        <tbody>
          {#each d.apps as a (a.app)}
            <tr class="border-t border-line/60">
              <td class="max-w-0 px-5 py-2">
                <a class="truncate text-accent hover:underline" href={href.app(a.app, 'traffic')}>{name(a.app)}</a>
                <div class="mt-1 h-1 rounded-full bg-surface-2"><div class="h-1 rounded-full bg-accent/60" style="width:{Math.max(1, (a.requests / peak) * 100)}%"></div></div>
              </td>
              <td class="px-3 py-2 text-right tabular-nums">{n(a.requests)}</td>
              <td class="px-3 py-2 text-right tabular-nums {a.status_5xx ? 'text-bad' : 'text-faint'}">{a.status_5xx ? n(a.status_5xx) : '–'}</td>
              <td class="px-3 py-2 text-right tabular-nums">{a.p95_ms >= 1000 ? `${(a.p95_ms / 1000).toFixed(2)} s` : `${Math.round(a.p95_ms)} ms`}</td>
              <td class="px-5 py-2 text-right tabular-nums">{bytes(a.bytes)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>
