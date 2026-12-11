<script>
  // A line chart over time (metrics history): one line per series in the
  // fixed series colours, y from zero, a crosshair with every series' value.
  // Gaps (no data for longer than two steps) break the line.
  import { fmtValue, fmtTime } from '../lib/metrics.js'

  let { chart, start, end, step, height = 150 } = $props()
  let w = $state(320)
  let hover = $state(null) // time under the pointer (unix s)

  const padL = 44, padR = 8, padT = 8, padB = 20
  const plotW = $derived(Math.max(40, w - padL - padR))
  const plotH = $derived(height - padT - padB)
  const color = (i) => `var(--s${(i % 8) + 1})`

  const top = $derived.by(() => {
    let m = 0
    for (const s of chart.series) for (const p of s.points) m = Math.max(m, p[1])
    if (chart.unit === 'percent') return m > 50 ? 100 : Math.max(10, niceCeil(m * 1.15))
    if (chart.unit === 'count') return Math.max(1, Math.ceil(m * 1.15))
    return m > 0 ? niceCeil(m * 1.15) : 1
  })
  function niceCeil(v) {
    const e = 10 ** Math.floor(Math.log10(v))
    for (const f of [1, 2, 2.5, 5, 10]) if (f * e >= v) return f * e
    return 10 * e
  }
  const x = (t) => padL + ((t - start) / Math.max(1, end - start)) * plotW
  const y = (v) => padT + plotH - (Math.min(v, top) / top) * plotH

  const paths = $derived(chart.series.map((s) => {
    let d = '', prev = null
    for (const [t, v] of s.points) {
      d += (prev !== null && t - prev <= 2 * step ? 'L' : 'M') + x(t).toFixed(1) + ' ' + y(v).toFixed(1)
      prev = t
    }
    return d
  }))
  const ticks = $derived([0, top / 2, top])
  const xTicks = $derived([start, start + (end - start) / 2, end])

  function move(e) {
    const r = e.currentTarget.getBoundingClientRect()
    const px = e.clientX - r.left
    if (px < padL || px > padL + plotW) { hover = null; return }
    hover = start + ((px - padL) / plotW) * (end - start)
  }
  // The point of each series nearest the pointer (within a step).
  const at = $derived(hover === null ? [] : chart.series.map((s, i) => {
    let best = null
    for (const p of s.points) if (!best || Math.abs(p[0] - hover) < Math.abs(best[0] - hover)) best = p
    return best && Math.abs(best[0] - hover) <= step ? { name: s.name, i, t: best[0], v: best[1] } : null
  }).filter(Boolean))
  const hx = $derived(at.length ? x(at[0].t) : null)
</script>

<div class="relative" bind:clientWidth={w}>
  <svg width={w} {height} class="block select-none" role="img" aria-label={chart.title}
    onpointermove={move} onpointerleave={() => (hover = null)}>
    {#each ticks as v, i (i)}
      <line x1={padL} x2={padL + plotW} y1={y(v)} y2={y(v)} stroke="var(--line)" stroke-width="1" />
      <text x={padL - 6} y={y(v) + 3.5} text-anchor="end" class="fill-faint text-[10px] tabular-nums">{fmtValue(v, chart.unit, true)}</text>
    {/each}
    {#each xTicks as t, i (i)}
      <text x={x(t)} y={height - 5} text-anchor={i === 0 ? 'start' : i === 2 ? 'end' : 'middle'} class="fill-faint text-[10px] tabular-nums">{fmtTime(t, end - start)}</text>
    {/each}
    {#each paths as d, i (chart.series[i].name)}
      <path {d} fill="none" stroke={color(i)} stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
    {/each}
    {#if hx !== null}
      <line x1={hx} x2={hx} y1={padT} y2={padT + plotH} stroke="var(--line-strong)" stroke-width="1" />
      {#each at as p (p.name)}
        <circle cx={hx} cy={y(p.v)} r="4" fill={color(p.i)} stroke="var(--surface)" stroke-width="2" />
      {/each}
    {/if}
  </svg>
  {#if at.length}
    <div class="pointer-events-none absolute top-1 z-10 min-w-32 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-[11.5px] shadow-lg"
      style={hx > w / 2 ? `right:${w - hx + 10}px` : `left:${hx + 10}px`}>
      <p class="mb-1 text-faint tabular-nums">{fmtTime(at[0].t, 0)}</p>
      {#each at as p (p.name)}
        <p class="flex items-center justify-between gap-3">
          <span class="inline-flex items-center gap-1.5 text-muted"><span class="size-2 rounded-full" style="background:{color(p.i)}"></span>{p.name}</span>
          <span class="mono tabular-nums">{fmtValue(p.v, chart.unit)}</span>
        </p>
      {/each}
    </div>
  {/if}
</div>
