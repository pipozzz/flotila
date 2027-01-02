<script>
  // An app's or database's volumes: the size measured every hour, the
  // growth per day and a 30-day sparkline of the daily sizes.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Sparkline from './Sparkline.svelte'
  import { api } from '../lib/api.js'
  import { ago, bytes } from '../lib/format.js'

  let { kind = 'apps', id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  const load = () => (kind === 'addons' ? api.dbVolumes(id) : api.appVolumes(id)).then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    id
    load()
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => clearInterval(t)
  })
  const label = (x) => (x.volume ? `${x.service} / ${x.volume}` : x.member ? `member ${x.member}` : 'data')
  const growth = (g) => (g == null ? '—' : g === 0 ? 'flat' : `${g > 0 ? '+' : '−'}${bytes(Math.abs(g))} a day`)
</script>

{#if error || v?.volumes?.length}
  <section class="card overflow-hidden {cls}" aria-labelledby="h-vols-{id}">
    <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
      <h2 id="h-vols-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="db" class="size-4 text-muted" />Volume sizes</h2>
      <span class="text-[12px] text-faint">Measured every hour{v?.last_run ? `, last ${ago(v.last_run)}` : ''}; growth over up to a week.</span>
    </div>
    {#if error}
      <ErrorState error={error} retry={() => load()} what="the volume sizes" compact class="m-3" />
    {:else}
      <div class="overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead><tr class="text-left [&>th]:label [&>th]:px-5 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Volume</th><th scope="col">Node</th><th scope="col">Size</th><th scope="col">Growth</th><th scope="col" class="w-48">30 days</th></tr></thead>
          <tbody class="divide-y divide-line">
            {#each v.volumes as x (x.name)}
              <tr>
                <td class="px-5 py-2"><span class="font-medium">{label(x)}</span><span class="mono block text-[11px] text-faint">{x.name}</span></td>
                <td class="mono px-5 py-2 text-muted">{x.shared ? 'shared storage' : x.node || '—'}</td>
                <td class="px-5 py-2 tabular-nums">
                  {#if x.bytes != null}{bytes(x.bytes)}{:else}<span class="text-faint">not measured yet</span>{/if}
                  {#if x.error}<span class="block text-[11.5px] text-warn" title={x.error}>last try failed</span>{/if}
                </td>
                <td class="px-5 py-2 tabular-nums {x.growth_per_day > 0 ? 'text-warn' : 'text-muted'}">{growth(x.growth_per_day)}</td>
                <td class="px-5 py-2">
                  {#if x.history?.length > 1}
                    {@const vals = x.history.map((p) => p.bytes)}
                    <Sparkline values={vals} max={Math.max(...vals) * 1.1 || 1} height={28} tone="info" />
                  {:else}<span class="text-faint">—</span>{/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>
{/if}
