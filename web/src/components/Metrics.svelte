<script>
  // Point-in-time readings polled every 3 s; flotila keeps no history,
  // so the sparkline is what this page has seen since it opened.
  import Sparkline from './Sparkline.svelte'
  import Icon from './Icon.svelte'
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { bytes, pct } from '../lib/format.js'

  let { kind, id } = $props()
  let hist = $state({}) // alloc -> {node, cpu[], mem[], last}
  let err = $state(null) // the last poll's error (polling goes on)
  let loaded = $state(false)

  $effect(() => {
    let alive = true
    async function poll() {
      try {
        const ms = await api.metrics(kind, id)
        if (!alive) return
        err = null; loaded = true
        for (const m of ms) {
          const h = (hist[m.alloc] ??= { node: m.node, cpu: [], mem: [], last: m })
          h.cpu.push(pct(m.cpu_mhz, m.cpu_limit_mhz)); h.mem.push(pct(m.mem_bytes, m.mem_limit_bytes)); h.last = m
          if (h.cpu.length > 60) { h.cpu.shift(); h.mem.shift() }
        }
        for (const k of Object.keys(hist)) if (!ms.some((m) => m.alloc === k)) delete hist[k]
      } catch (e) { if (alive) err = e }
    }
    poll()
    const t = setInterval(() => !document.hidden && poll(), 3000)
    return () => { alive = false; clearInterval(t) }
  })
  const entries = $derived(Object.entries(hist))
  // Zoom the y-axis to what was seen, so small swings stay visible.
  const scale = (vs) => Math.min(100, Math.max(10, Math.max(...vs) * 1.3))
</script>

{#if entries.length}
  <div class="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">
    {#each entries as [alloc, h] (alloc)}
      <div class="card p-4">
        <div class="flex items-center justify-between text-xs text-faint">
          <span class="mono">{alloc} · {h.node}</span>
          <span class="inline-flex items-center gap-1"><span class="size-1.5 rounded-full bg-ok"></span>live</span>
        </div>
        <div class="mt-3 grid grid-cols-2 gap-4">
          <div>
            <p class="flex items-center gap-1.5 text-[12px] text-muted"><Icon name="cpu" class="size-3.5" />CPU</p>
            <p class="mt-1 text-[20px] font-semibold tabular-nums leading-none">{Math.round(h.cpu.at(-1))}<span class="text-[13px] text-faint">%</span></p>
            <p class="mono mt-0.5 text-[11px] text-faint">{Math.round(h.last.cpu_mhz)} / {h.last.cpu_limit_mhz} MHz</p>
            <div class="mt-2"><Sparkline values={h.cpu} max={scale(h.cpu)} height={40} /></div>
          </div>
          <div>
            <p class="flex items-center gap-1.5 text-[12px] text-muted"><Icon name="memory" class="size-3.5" />Memory</p>
            <p class="mt-1 text-[20px] font-semibold tabular-nums leading-none">{Math.round(h.mem.at(-1))}<span class="text-[13px] text-faint">%</span></p>
            <p class="mono mt-0.5 text-[11px] text-faint">{bytes(h.last.mem_bytes)} / {bytes(h.last.mem_limit_bytes)}</p>
            <div class="mt-2"><Sparkline values={h.mem} max={scale(h.mem)} height={40} tone="info" /></div>
          </div>
        </div>
      </div>
    {/each}
  </div>
{:else if err}
  <ErrorState error={err} what="the live metrics" compact />
{:else if !loaded}
  <Skeleton rows={1} h="h-20" />
{:else}
  <div class="card px-4 py-8 text-center text-[13px] text-faint">No running instance, nothing to measure. Metrics show up here while an instance runs.</div>
{/if}
