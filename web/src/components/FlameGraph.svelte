<script>
  // A flame graph on a canvas (Pyroscope's layout from GET
  // /api/apps/{id}/profiles[/diff]): the root on top, callees below, each
  // node as wide as its total. Rules: a node's colour follows its name (the
  // same function keeps its colour across views); a diff colours by the
  // change of the node's share of all samples (more in the comparison: red,
  // less: green, the size in the tooltip as text); labels only where they
  // fit. Click zooms into a node (its ancestors stay on top, dimmed);
  // Escape or "Reset zoom" goes back. Search highlights matching functions
  // and says what share of the samples they hold. Keyboard: the graph is
  // focusable; arrows walk parent/child/siblings, Enter zooms; the focused
  // node is described in a live region (function, self, total).
  import { untrack } from 'svelte'
  import { fmtValue } from '../lib/profiles.js'

  let { graph, diff = false, unit = '', search = '', onselect = () => {} } = $props()

  const ROW = 18
  const MIN_LABEL = 36

  // Nodes with absolute positions, parents and children.
  const model = $derived.by(() => build(graph, diff))
  function build(g, isDiff) {
    const per = isDiff ? 7 : 4
    const list = []
    const levels = []
    for (let L = 0; L < (g?.levels?.length ?? 0); L++) {
      const vals = g.levels[L]
      const row = []
      let prevEnd = 0, prevLEnd = 0, prevREnd = 0
      for (let i = 0; i + per <= vals.length; i += per) {
        const n = { i: list.length, level: L, name: g.names[vals[i + per - 1]] ?? '?', children: [], parent: -1 }
        if (isDiff) {
          const lx = prevLEnd + vals[i], rx = prevREnd + vals[i + 3]
          n.lt = vals[i + 1]; n.ls = vals[i + 2]; n.rt = vals[i + 4]; n.rs = vals[i + 5]
          n.x = lx + rx; n.w = n.lt + n.rt; n.total = n.w; n.self = n.ls + n.rs
          prevLEnd = lx + n.lt; prevREnd = rx + n.rt
        } else {
          n.x = prevEnd + vals[i]; n.w = vals[i + 1]; n.total = n.w; n.self = vals[i + 2]
          prevEnd = n.x + n.w
        }
        list.push(n); row.push(n.i)
      }
      levels.push(row)
    }
    // Parents: the node of the level above that covers x (both sorted by x).
    for (let L = 1; L < levels.length; L++) {
      let p = 0
      const above = levels[L - 1]
      for (const i of levels[L]) {
        const n = list[i]
        while (p < above.length - 1 && list[above[p]].x + list[above[p]].w <= n.x) p++
        if (above.length) { n.parent = above[p]; list[above[p]].children.push(i) }
      }
    }
    const total = list.length ? levels[0].reduce((s, i) => s + list[i].w, 0) : 0
    return { list, levels, total, lticks: g?.left_ticks ?? 0, rticks: g?.right_ticks ?? 0 }
  }

  // Zoom: the node whose range fills the width (null: all).
  let zoom = $state(null)
  let cursor = $state(null) // keyboard focus
  let hover = $state(null)
  let tip = $state({ x: 0, y: 0 })
  $effect(() => { model; untrack(() => { zoom = null; cursor = null; hover = null }) })

  const view = $derived.by(() => {
    const z = zoom !== null ? model.list[zoom] : null
    if (!z) return { x0: 0, x1: model.total || 1, level: 0, up: new Set() }
    // The zoomed node's ancestors: the only frames drawn above it.
    const up = new Set()
    for (let p = z.parent; p >= 0; p = model.list[p].parent) up.add(p)
    return { x0: z.x, x1: z.x + z.w, level: z.level, up }
  })
  // A frame is on screen: an ancestor of the zoomed frame or inside its range.
  const visible = (n) => (n.level < view.level ? view.up.has(n.i) : n.x + n.w > view.x0 && n.x < view.x1 && n.w > 0)

  const needle = $derived(search.trim().toLowerCase())
  const matches = (n) => needle && n.name.toLowerCase().includes(needle)
  // The share of samples in matching functions (outermost matches only).
  const matched = $derived.by(() => {
    if (!needle) return null
    let sum = 0, count = 0
    for (const n of model.list) {
      if (!matches(n)) continue
      count++
      let p = n.parent, inner = false
      while (p >= 0) { if (matches(model.list[p])) { inner = true; break } p = model.list[p].parent }
      if (!inner) sum += n.total
    }
    return { count, share: model.total ? sum / model.total : 0 }
  })

  let wrap = $state()
  let canvas = $state()
  let width = $state(0)
  let themeTick = $state(0)
  $effect(() => {
    const mo = new MutationObserver(() => themeTick++)
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
    return () => mo.disconnect()
  })
  $effect(() => {
    if (!wrap) return
    const ro = new ResizeObserver(([e]) => (width = Math.floor(e.contentRect.width)))
    ro.observe(wrap)
    return () => ro.disconnect()
  })

  const height = $derived(Math.max(1, model.levels.length) * ROW)

  function hash(s) {
    let h = 0
    for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0
    return Math.abs(h)
  }
  // The package part of a name (before the last . or ::) picks the hue, so a
  // package's functions look alike.
  const pkg = (name) => name.replace(/[.:/][^.:/]*$/, '') || name
  function lum(hex) {
    const m = /^#?([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex.trim())
    if (!m) return 0.5
    const [r, g, b] = m.slice(1).map((x) => parseInt(x, 16) / 255)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
  }
  function mix(a, b, t) {
    const pa = /^#?([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(a.trim()), pb = /^#?([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(b.trim())
    if (!pa || !pb) return b
    const c = [1, 2, 3].map((k) => Math.round(parseInt(pa[k], 16) * (1 - t) + parseInt(pb[k], 16) * t).toString(16).padStart(2, '0'))
    return '#' + c.join('')
  }
  // The change of a diff node's share, in parts of the whole (-1..1).
  function change(n) {
    const l = model.lticks ? n.lt / model.lticks : 0
    const r = model.rticks ? n.rt / model.rticks : 0
    return r - l
  }

  $effect(() => {
    themeTick
    if (!canvas || !width) return
    const st = getComputedStyle(document.documentElement)
    const v = (k) => st.getPropertyValue(k).trim()
    const series = [1, 2, 3, 4, 5, 6, 7, 8].map((i) => v(`--s${i}`))
    const surface = v('--surface-3'), ink = v('--ink'), bad = v('--bad'), ok = v('--ok'), accent = v('--accent')
    const dpr = window.devicePixelRatio || 1
    canvas.width = width * dpr
    canvas.height = height * dpr
    const ctx = canvas.getContext('2d')
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.clearRect(0, 0, width, height)
    ctx.font = '11.5px ' + (v('--font-mono') || 'monospace')
    ctx.textBaseline = 'middle'
    const { x0, x1, level: zl } = view
    const scale = width / (x1 - x0)
    for (const n of model.list) {
      if (n.level < zl && !view.up.has(n.i)) continue
      const ax = n.level < zl ? 0 : (n.x - x0) * scale
      const aw = n.level < zl ? width : n.w * scale
      if (ax + aw <= 0 || ax >= width || aw < 0.5) continue
      const x = Math.max(0, ax), w = Math.min(width, ax + aw) - x
      const y = n.level * ROW
      let fill
      if (diff) {
        const c = change(n)
        fill = n.lt === 0 && n.rt > 0 ? bad : n.rt === 0 && n.lt > 0 ? ok : mix(surface, c > 0 ? bad : ok, Math.min(1, Math.abs(c) / 0.05))
      } else {
        fill = series[hash(pkg(n.name)) % series.length]
      }
      let alpha = 1
      if (needle && !matches(n)) { fill = surface; alpha = 0.9 }
      if (n.level < zl) alpha = 0.55
      ctx.globalAlpha = alpha
      ctx.fillStyle = fill
      ctx.fillRect(x, y, Math.max(0.5, w - 1), ROW - 1)
      if ((hover === n.i || cursor === n.i)) {
        ctx.globalAlpha = 1
        ctx.strokeStyle = cursor === n.i ? accent : ink
        ctx.lineWidth = 2
        ctx.strokeRect(x + 1, y + 1, Math.max(1, w - 3), ROW - 3)
      }
      if (w >= MIN_LABEL) {
        ctx.globalAlpha = 1
        ctx.fillStyle = fill === surface ? ink : lum(fill) > 0.55 ? '#0b1220' : '#ffffff'
        let label = n.name
        const room = w - 8
        if (ctx.measureText(label).width > room) {
          // Keep the end of long names (the function), cut the package.
          let lo = 0, hi = label.length
          while (lo < hi) { const mid = (lo + hi) >> 1; if (ctx.measureText('…' + label.slice(mid)).width <= room) hi = mid; else lo = mid + 1 }
          label = lo >= label.length ? '' : '…' + label.slice(lo)
        }
        if (label) ctx.fillText(label, x + 4, y + ROW / 2)
      }
    }
    ctx.globalAlpha = 1
  })

  function nodeAt(px, py) {
    const L = Math.floor(py / ROW)
    if (L < 0 || L >= model.levels.length) return null
    const { x0, x1, level: zl } = view
    if (L < zl) {
      // An ancestor of the zoomed node fills the row.
      let p = zoom
      while (p !== null && p >= 0 && model.list[p].level > L) p = model.list[p].parent
      return p ?? null
    }
    const x = x0 + (px / width) * (x1 - x0)
    for (const i of model.levels[L]) {
      const n = model.list[i]
      if (x >= n.x && x < n.x + n.w) return i
    }
    return null
  }
  function move(e) {
    const r = canvas.getBoundingClientRect()
    hover = nodeAt(e.clientX - r.left, e.clientY - r.top)
    tip = { x: e.clientX - r.left, y: e.clientY - r.top }
  }
  function click(e) {
    const r = canvas.getBoundingClientRect()
    const i = nodeAt(e.clientX - r.left, e.clientY - r.top)
    if (i === null) return
    zoomTo(i)
  }
  function zoomTo(i) {
    const n = model.list[i]
    zoom = n.level === 0 ? null : i
    cursor = i
    onselect(n.name)
  }
  function key(e) {
    const cur = cursor ?? (model.levels[0]?.[0] ?? null)
    if (cur === null) return
    const n = model.list[cur]
    let next = null
    if (e.key === 'Escape') { if (zoom !== null) { zoom = null; e.preventDefault(); e.stopPropagation() } return }
    if (e.key === 'Enter' || e.key === ' ') { zoomTo(cur); e.preventDefault(); return }
    if (e.key === 'ArrowUp') next = n.parent >= 0 ? n.parent : null
    else if (e.key === 'ArrowDown') next = n.children.length ? n.children.reduce((a, b) => (model.list[b].w > model.list[a].w ? b : a)) : null
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      // The next frame on screen in this row (not one hidden by the zoom).
      const row = model.levels[n.level], step = e.key === 'ArrowLeft' ? -1 : 1
      for (let k = row.indexOf(cur) + step; k >= 0 && k < row.length; k += step) {
        if (visible(model.list[row[k]])) { next = row[k]; break }
      }
    } else return
    e.preventDefault()
    if (next !== null) cursor = next
    else if (cursor === null) cursor = cur
    reveal(cursor)
  }
  // Scroll the focused frame's row into the graph's scrolled area.
  function reveal(i) {
    if (!wrap || i === null) return
    const y = model.list[i].level * ROW
    if (y < wrap.scrollTop) wrap.scrollTop = y
    else if (y + ROW > wrap.scrollTop + wrap.clientHeight) wrap.scrollTop = y + ROW - wrap.clientHeight
  }

  const share = (v, of) => (of ? `${(Math.round((v / of) * 1000) / 10).toLocaleString('en')} %` : '–')
  function describe(i) {
    if (i === null || i === undefined) return ''
    const n = model.list[i]
    if (!n) return ''
    if (diff) {
      const c = change(n)
      return `${n.name}: baseline ${fmtValue(n.lt, unit)} (${share(n.lt, model.lticks)}), comparison ${fmtValue(n.rt, unit)} (${share(n.rt, model.rticks)}), ${c >= 0 ? '+' : '−'}${Math.abs(Math.round(c * 1000) / 10)} points`
    }
    return `${n.name}: self ${fmtValue(n.self, unit)} (${share(n.self, model.total)}), total ${fmtValue(n.total, unit)} (${share(n.total, model.total)})`
  }
  const shown = $derived(hover ?? null)
  const tipNode = $derived(shown !== null ? model.list[shown] : null)
</script>

<div class="space-y-2">
  <div class="flex flex-wrap items-center gap-2 text-[12px] text-muted">
    {#if zoom !== null}
      <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => { zoom = null }}>Reset zoom</button>
      <span class="mono min-w-0 truncate" title={model.list[zoom]?.name}>{model.list[zoom]?.name}</span>
    {:else}
      <span>Click a frame to zoom in; Escape goes back. Arrow keys move between frames when the graph has focus.</span>
    {/if}
    {#if matched}
      <span class="ml-auto tabular-nums" aria-live="polite">{matched.count ? `${matched.count} frames match · ${share(matched.share, 1)} of all samples` : 'No frame matches'}</span>
    {/if}
  </div>
  {#if diff}
    <div class="flex flex-wrap items-center gap-3 text-[11.5px] text-muted" aria-hidden="true">
      <span class="inline-flex items-center gap-1.5"><span class="size-2.5 rounded-sm bg-ok"></span>less in the comparison</span>
      <span class="inline-flex items-center gap-1.5"><span class="size-2.5 rounded-sm bg-surface-3"></span>unchanged</span>
      <span class="inline-flex items-center gap-1.5"><span class="size-2.5 rounded-sm bg-bad"></span>more in the comparison</span>
      <span class="text-faint">Colour by the change of the frame's share; full colour at 5 points or more.</span>
    </div>
  {/if}
  <!-- A custom keyboard widget (role application): the canvas has no DOM nodes to focus. -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
  <div bind:this={wrap} class="relative max-h-[70vh] overflow-y-auto rounded-lg border border-line bg-surface focus-visible:outline-2 focus-visible:outline-accent"
    tabindex="0" role="application" aria-roledescription="flame graph" onkeydown={key}
    aria-label="Flame graph: {model.list.length} frames, {model.levels.length} levels deep. Arrow keys move between frames, Enter zooms, Escape resets the zoom.">
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <canvas bind:this={canvas} style="width:{width}px;height:{height}px" class="block cursor-pointer" aria-hidden="true"
      onmousemove={move} onmouseleave={() => (hover = null)} onclick={click}></canvas>
    {#if tipNode}
      {@const left = Math.min(tip.x + 12, Math.max(0, width - 300))}
      <div class="pointer-events-none absolute z-10 w-[288px] rounded-lg border border-line bg-surface px-3 py-2 text-[12px] shadow-lg" style="left:{left}px;top:{tip.y + 14}px" role="tooltip">
        <p class="mono break-all font-medium text-ink">{tipNode.name}</p>
        {#if diff}
          {@const c = change(tipNode)}
          <dl class="mt-1 grid grid-cols-[auto_1fr] gap-x-3 tabular-nums text-muted">
            <dt>Baseline</dt><dd>{fmtValue(tipNode.lt, unit)} · {share(tipNode.lt, model.lticks)}</dd>
            <dt>Comparison</dt><dd>{fmtValue(tipNode.rt, unit)} · {share(tipNode.rt, model.rticks)}</dd>
            <dt>Change</dt><dd class={c > 0.0005 ? 'text-bad' : c < -0.0005 ? 'text-ok' : ''}>{c >= 0 ? '+' : '−'}{Math.abs(Math.round(c * 1000) / 10)} points {c > 0.0005 ? '(more)' : c < -0.0005 ? '(less)' : '(same)'}</dd>
          </dl>
        {:else}
          <dl class="mt-1 grid grid-cols-[auto_1fr] gap-x-3 tabular-nums text-muted">
            <dt>Self</dt><dd>{fmtValue(tipNode.self, unit)} · {share(tipNode.self, model.total)}</dd>
            <dt>Total</dt><dd>{fmtValue(tipNode.total, unit)} · {share(tipNode.total, model.total)}</dd>
          </dl>
        {/if}
      </div>
    {/if}
  </div>
  <p class="sr-only" aria-live="polite">{describe(cursor)}</p>
</div>
