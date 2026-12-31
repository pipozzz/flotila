<script>
  // A line chart over time (metrics history): one line per series in the
  // fixed series colours, y from zero, a crosshair with every series' value.
  // Gaps (no data for longer than two steps) break the line.
  // markers (lib/markers.svelte.js): thin dashed lines where the app or
  // database changed, described in the tooltip when the pointer is near.
  import { fmtValue, fmtTime } from '../lib/metrics.js'
  import { markerStyle, shortImage } from '../lib/markers.svelte.js'

  let { chart, start, end, step, height = 150, markers = [] } = $props()
  let w = $state(320)
  let hover = $state(null) // time under the pointer (unix s)
  let hoverPx = $state(null) // its x in the chart

  const padR = 8, padT = 8, padB = 20
  const ticks = $derived([0, top / 2, top])
  const tickLabels = $derived(ticks.map((v) => fmtValue(v, chart.unit, true)))
  // The axis labels' width (10px tabular figures, about 6px a character):
  // a fixed margin cut "238.4 MB" to "38.4 MB".
  const padL = $derived(Math.max(28, Math.max(...tickLabels.map((l) => l.length)) * 6 + 10))
  const plotW = $derived(Math.max(40, w - padL - padR))
  const plotH = $derived(height - padT - padB)
  const color = (i) => `var(--s${(i % 8) + 1})`

  const top = $derived.by(() => {
    let m = 0
    for (const s of chart.series) for (const p of s.points) m = Math.max(m, p[1])
    if (chart.unit === 'percent') return m > 50 ? 100 : Math.max(10, niceCeil(m * 1.15))
    if (chart.unit === 'count') return Math.max(1, Math.ceil(m * 1.15))
    // Bytes are shown in 1024 steps: a round MiB/GiB top, not 2.5e8 bytes
    // (238.4 MB on the axis).
    if (chart.unit === 'bytes' || chart.unit === 'bytes_per_second') {
      if (m <= 0) return 1024
      const e = 1024 ** Math.max(0, Math.floor(Math.log(m * 1.15) / Math.log(1024)))
      return niceCeil((m * 1.15) / e) * e
    }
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
  // A point with no neighbour draws no line: a dot shows it.
  const lone = $derived(chart.series.flatMap((s, i) => s.points
    .filter(([t], n) => (n === 0 || t - s.points[n - 1][0] > 2 * step) && (n === s.points.length - 1 || s.points[n + 1][0] - t > 2 * step))
    .map(([t, v]) => ({ i, t, v }))))
  const xTicks = $derived([start, start + (end - start) / 2, end])

  function move(e) {
    const r = e.currentTarget.getBoundingClientRect()
    const px = e.clientX - r.left
    if (px < padL - 4 || px > padL + plotW + 4) { hover = null; hoverPx = null; return }
    hoverPx = px
    hover = start + ((Math.min(Math.max(px, padL), padL + plotW) - padL) / plotW) * (end - start)
  }
  function leave() { hover = null; hoverPx = null }

  // Markers in the window, those a few pixels apart drawn as one line in
  // the colour of the most important of them.
  const rank = (k) => (k === 'failed' ? 3 : ['rollback', 'restore', 'failover', 'move'].includes(k) ? 2 : ['deploy', 'change', 'update', 'refresh'].includes(k) ? 1 : 0)
  const groups = $derived.by(() => {
    const out = []
    for (const m of [...markers].filter((m) => m.t >= start && m.t <= end).sort((a, b) => a.t - b.t)) {
      const mx = x(m.t), g = out.at(-1)
      if (g && mx - g.x0 <= 4) { g.list.push(m); if (rank(m.kind) >= rank(g.top.kind)) g.top = m; g.x = (g.x0 + mx) / 2 }
      else out.push({ x0: mx, x: mx, list: [m], top: m })
    }
    return out
  })
  const near = $derived.by(() => {
    if (hoverPx === null) return null
    let best = null
    for (const g of groups) if (Math.abs(g.x - hoverPx) <= 6 && (!best || Math.abs(g.x - hoverPx) < Math.abs(best.x - hoverPx))) best = g
    return best
  })
  // The point of each series nearest the pointer (within a step).
  const at = $derived(hover === null ? [] : chart.series.map((s, i) => {
    let best = null
    for (const p of s.points) if (!best || Math.abs(p[0] - hover) < Math.abs(best[0] - hover)) best = p
    return best && Math.abs(best[0] - hover) <= step ? { name: s.name, i, t: best[0], v: best[1] } : null
  }).filter(Boolean))
  const hx = $derived(at.length ? x(at[0].t) : null)
  const tipX = $derived(near ? near.x : hx)
  // For screen readers: a summary of each series (latest, lowest, highest)
  // and a table of up to 24 evenly spaced times, hidden from the eye.
  const uid = $props.id()
  const summary = $derived(chart.series.map((s) => {
    if (!s.points.length) return `${s.name}: no data`
    let lo = Infinity, hi = -Infinity
    for (const p of s.points) { lo = Math.min(lo, p[1]); hi = Math.max(hi, p[1]) }
    return `${s.name}: now ${fmtValue(s.points.at(-1)[1], chart.unit)}, lowest ${fmtValue(lo, chart.unit)}, highest ${fmtValue(hi, chart.unit)}`
  }).join('; ') || 'No data.')
  const rows = $derived.by(() => {
    const ts = [...new Set(chart.series.flatMap((s) => s.points.map((p) => p[0])))].sort((a, b) => a - b)
    const pick = ts.length <= 24 ? ts : Array.from({ length: 24 }, (_, i) => ts[Math.round(i * (ts.length - 1) / 23)])
    return pick.map((t) => ({ t, v: chart.series.map((s) => s.points.find((p) => p[0] === t)?.[1]) }))
  })
  function markerLine(m) {
    const parts = []
    if (m.version != null) parts.push(`v${m.version}`)
    if (m.image && m.kind !== 'scale') parts.push(shortImage(m.image))
    if (m.commit) parts.push(m.commit.slice(0, 7))
    return parts.join(' · ')
  }
</script>

<div class="relative" bind:clientWidth={w}>
  <svg width={w} {height} class="block select-none" role="img" aria-label={groups.length ? `${chart.title} (${groups.reduce((n, g) => n + g.list.length, 0)} changes marked)` : chart.title}
    aria-describedby="{uid}-sum" onpointermove={move} onpointerleave={leave}>
    {#each ticks as v, i (i)}
      <line x1={padL} x2={padL + plotW} y1={y(v)} y2={y(v)} stroke="var(--line)" stroke-width="1" />
      <text x={padL - 6} y={y(v) + 3.5} text-anchor="end" class="fill-faint text-[10px] tabular-nums">{tickLabels[i]}</text>
    {/each}
    {#each xTicks as t, i (i)}
      <text x={x(t)} y={height - 5} text-anchor={i === 0 ? 'start' : i === 2 ? 'end' : 'middle'} class="fill-faint text-[10px] tabular-nums">{fmtTime(t, end - start)}</text>
    {/each}
    {#each groups as g (g.x0)}
      {@const c = markerStyle(g.top.kind).color}
      <g opacity={near === g ? 1 : 0.6}>
        <line x1={g.x} x2={g.x} y1={padT} y2={padT + plotH} stroke={c} stroke-width={near === g ? 1.5 : 1} stroke-dasharray="3 3" />
        <path d="M{(g.x - 3).toFixed(1)} {padT - 6}h6l-3 4z" fill={c} />
      </g>
    {/each}
    {#each paths as d, i (chart.series[i].name)}
      <path {d} fill="none" stroke={color(i)} stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
    {/each}
    {#each lone as p (`${p.i} ${p.t}`)}
      <circle cx={x(p.t)} cy={y(p.v)} r="3" fill={color(p.i)} />
    {/each}
    {#if hx !== null}
      <line x1={hx} x2={hx} y1={padT} y2={padT + plotH} stroke="var(--line-strong)" stroke-width="1" />
      {#each at as p (p.name)}
        <circle cx={hx} cy={y(p.v)} r="4" fill={color(p.i)} stroke="var(--surface)" stroke-width="2" />
      {/each}
    {/if}
  </svg>
  <p id="{uid}-sum" class="sr-only">{summary}</p>
  <div class="sr-only"><table>
    <caption>{chart.title}: values over time</caption>
    <thead><tr><th scope="col">Time</th>{#each chart.series as s (s.name)}<th scope="col">{s.name}</th>{/each}</tr></thead>
    <tbody>
      {#each rows as r (r.t)}
        <tr><th scope="row">{fmtTime(r.t, 0)}</th>{#each r.v as v, i (i)}<td>{v == null ? 'no data' : fmtValue(v, chart.unit)}</td>{/each}</tr>
      {/each}
    </tbody>
  </table></div>
  {#if at.length || near}
    <div class="pointer-events-none absolute top-1 z-10 min-w-32 max-w-72 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-[11.5px] shadow-lg"
      style={tipX > w / 2 ? `right:${w - tipX + 10}px` : `left:${tipX + 10}px`}>
      {#if near}
        <ul class="space-y-1 {at.length ? 'mb-1.5 border-b border-line pb-1.5' : ''}">
          {#each near.list.slice(-4).reverse() as m, i (i)}
            {@const st = markerStyle(m.kind)}
            <li>
              <p class="flex items-center gap-1.5 font-medium text-ink">
                <svg width="8" height="10" aria-hidden="true" class="shrink-0"><path d="M1 1h6L4 5z" fill={st.color} /><line x1="4" y1="5" x2="4" y2="10" stroke={st.color} stroke-dasharray="2 1.5" /></svg>
                {st.label}<span class="ml-auto pl-2 font-normal text-faint tabular-nums">{fmtTime(m.t, 0)}</span>
              </p>
              {#if markerLine(m)}<p class="mono truncate text-muted">{markerLine(m)}</p>{/if}
              {#if m.detail}<p class="line-clamp-2 text-muted">{m.detail}</p>{/if}
              {#if m.by}<p class="text-faint">by {m.by}</p>{/if}
            </li>
          {/each}
          {#if near.list.length > 4}<li class="text-faint">+{near.list.length - 4} more</li>{/if}
        </ul>
      {/if}
      {#if at.length}<p class="mb-1 text-faint tabular-nums">{fmtTime(at[0].t, 0)}</p>{/if}
      {#each at as p (p.name)}
        <p class="flex items-center justify-between gap-3">
          <span class="inline-flex items-center gap-1.5 text-muted"><span class="size-2 rounded-full" style="background:{color(p.i)}"></span>{p.name}</span>
          <span class="mono tabular-nums">{fmtValue(p.v, chart.unit)}</span>
        </p>
      {/each}
    </div>
  {/if}
</div>
