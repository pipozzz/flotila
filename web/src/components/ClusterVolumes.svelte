<script>
  import { plural } from '../lib/plural.js'
  // Cluster → Volumes (admin): each node's disk against the volumes on it
  // and their growth, the largest volumes, and "measure now".
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, bytes } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let v = $state(null)
  let error = $state('')
  let busy = $state(false)
  const load = () => api.volumes().then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 30000)
    return () => clearInterval(t)
  })
  async function measure() {
    busy = true
    try { await api.measureVolumes(); toast('Measuring within a minute'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  const used = (d) => (d.total_bytes ? Math.round((100 * (d.total_bytes - d.free_bytes)) / d.total_bytes) : 0)
  const where = (x) => `${x.owner.split('--').join('/')}${x.volume ? ` · ${x.service}/${x.volume}` : x.member ? ` · member ${x.member}` : ''}`
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-volumes">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-volumes" class="text-[14px] font-semibold">Volumes</h2>
    <span class="mr-auto text-[12px] text-faint">{#if v?.running}Measuring now…{:else if v?.requested}Measuring within a minute{:else if v?.last_run}Measured {ago(v.last_run)}, every hour{:else}Not measured yet{/if}</span>
    <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" disabled={busy || v?.running || v?.requested} onclick={measure}><Icon name="rotate" class="size-3.5" />Measure now</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if v?.error}<p class="px-5 py-2 text-[12.5px] text-warn">{v.error}</p>{/if}
  {#if v?.nodes?.length}
    <table class="w-full text-left text-[13px]">
      <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
        <tr><th class="px-5 py-2.5 font-medium">Node</th><th class="px-5 py-2.5 font-medium">Disk</th><th class="px-5 py-2.5 font-medium">Volumes</th><th class="px-5 py-2.5 font-medium">Growth</th></tr>
      </thead>
      <tbody class="divide-y divide-line">
        {#each v.nodes as d (d.id)}
          {@const p = used(d)}
          <tr class="align-top">
            <td class="mono px-5 py-3 font-medium">{d.name || d.id.slice(0, 8)}{#if d.error}<p class="mt-0.5 font-sans text-[11.5px] font-normal text-warn">{d.error}</p>{/if}</td>
            <td class="min-w-44 px-5 py-3" title="{bytes(d.free_bytes)} free of {bytes(d.total_bytes)}">
              {#if d.total_bytes}
                <div class="flex items-center gap-2"><span class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {p >= 90 ? 'bg-bad' : p >= 80 ? 'bg-warn' : 'bg-accent'}" style="width: {p}%"></span></span><span class="mono w-9 text-right text-[12px] text-muted">{p}%</span></div>
                <p class="mt-0.5 text-[11.5px] text-faint">{bytes(d.free_bytes)} free of {bytes(d.total_bytes)}</p>
              {:else}<span class="text-faint">—</span>{/if}
            </td>
            <td class="px-5 py-3 tabular-nums">{bytes(d.volume_bytes)}<p class="text-[11.5px] text-faint">{plural(d.volumes, 'volume')}</p></td>
            <td class="px-5 py-3 tabular-nums">
              {#if d.growth_per_day > 0}<span class="text-warn">+{bytes(d.growth_per_day)} a day</span>{:else}<span class="text-muted">flat</span>{/if}
              {#if d.days_to_full != null}<p class="text-[11.5px] {d.days_to_full < 14 ? 'text-bad' : 'text-faint'}">full in about {Math.round(d.days_to_full)} days</p>{/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
  {#if v?.volumes?.length}
    <div class="border-t border-line px-5 py-3">
      <h3 class="text-[12.5px] font-medium text-muted">Largest volumes</h3>
      <ul class="mt-1.5 divide-y divide-line text-[12.5px]">
        {#each v.volumes.slice(0, 8) as x (x.name)}
          <li class="flex items-center gap-3 py-1.5">
            <a class="mono min-w-0 flex-1 truncate text-accent hover:underline" href={x.kind === 'app' ? href.app(x.owner) : href.db(x.owner)}>{where(x)}</a>
            <span class="mono text-faint">{x.shared ? "shared storage" : x.node}</span>
            {#if x.growth_per_day > 0}<span class="tabular-nums text-warn">+{bytes(x.growth_per_day)}/day</span>{/if}
            <span class="w-20 text-right font-medium tabular-nums">{x.bytes != null ? bytes(x.bytes) : '—'}</span>
          </li>
        {/each}
      </ul>
    </div>
  {:else if v && !v.nodes?.length}
    <p class="px-5 py-4 text-[13px] text-faint">{v.last_run ? 'No app or add-on has a volume.' : 'No volume measured yet.'}</p>
  {/if}
</section>
