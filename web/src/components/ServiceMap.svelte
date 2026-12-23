<script>
  // Service map of a project's environment: the edge, apps, databases and
  // external hosts in columns (callers left of what they call), and the
  // edges between them: routes, database links, env references and, with
  // tracing, the calls the apps' spans show.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'

  let { project, environments = [] } = $props()
  let env = $state('')
  let range = $state('1h')
  let m = $state(null)
  let error = $state(null)
  $effect(() => { if (!env && environments.length) env = environments.includes('production') ? 'production' : environments[0] })
  const load = () => api.serviceMap(project, env, range).then((x) => { m = x; error = null }).catch((x) => (error = x))
  $effect(() => {
    project; range
    if (env) load()
  })

  const W = 176, H = 58, GX = 96, GY = 22
  const layout = $derived.by(() => {
    if (!m) return null
    const kindOf = Object.fromEntries(m.nodes.map((n) => [n.id, n.kind]))
    // Apps: the longest chain of app-to-app calls before them.
    const rank = {}
    for (const n of m.nodes) if (n.kind === 'app') rank[n.id] = 1
    for (let i = 0; i < m.nodes.length; i++) {
      let moved = false
      for (const e of m.edges) {
        if (kindOf[e.from] === 'app' && kindOf[e.to] === 'app' && e.from !== e.to && rank[e.to] < rank[e.from] + 1 && rank[e.from] < 20) { rank[e.to] = rank[e.from] + 1; moved = true }
      }
      if (!moved) break
    }
    const appMax = Math.max(1, ...Object.values(rank))
    const col = (n) => (n.kind === 'edge' ? 0 : n.kind === 'app' ? rank[n.id] : n.kind === 'database' ? appMax + 1 : appMax + 2)
    const cols = {}
    for (const n of m.nodes) (cols[col(n)] ??= []).push(n)
    const order = { edge: 0, app: 1, database: 2, external: 3 }
    const pos = {}
    let height = 0
    const used = Object.keys(cols).map(Number).sort((a, b) => a - b)
    used.forEach((c, ci) => {
      const list = cols[c].sort((a, b) => order[a.kind] - order[b.kind] || a.name.localeCompare(b.name))
      list.forEach((n, i) => { pos[n.id] = { x: 8 + ci * (W + GX), y: 8 + i * (H + GY) } })
      height = Math.max(height, list.length * (H + GY))
    })
    const edges = m.edges.filter((e) => pos[e.from] && pos[e.to]).map((e, i) => {
      const a = pos[e.from], b = pos[e.to]
      // Several edges between two nodes: spread them a little.
      const twins = m.edges.filter((x) => (x.from === e.from && x.to === e.to)).indexOf(e)
      const off = (twins - 0.5) * 8
      let d
      if (b.x > a.x) {
        const x1 = a.x + W, y1 = a.y + H / 2 + off, x2 = b.x, y2 = b.y + H / 2 + off, cx = (x1 + x2) / 2
        d = `M${x1},${y1} C${cx},${y1} ${cx},${y2} ${x2},${y2}`
      } else { // same column or backwards: a loop under the nodes
        const x1 = a.x + W / 2 + off, y1 = a.y + H, x2 = b.x + W / 2 + off, y2 = b.y + H, low = Math.max(y1, y2) + 28
        d = `M${x1},${y1} C${x1},${low} ${x2},${low} ${x2},${y2}`
      }
      return { ...e, d, i, mid: { x: (a.x + W + b.x) / 2, y: (a.y + b.y + H) / 2 + off } }
    })
    return { pos, edges, width: used.length * (W + GX) - GX + 16, height: height + 40 }
  })

  const nodeHref = (n) => (n.kind === 'app' ? href.app(n.id) : n.kind === 'database' ? href.db(n.id) : null)
  const stroke = (e) => (e.kind === 'trace' && e.error_pct >= 5 ? 'var(--bad)' : e.kind === 'route' ? 'var(--accent)' : e.kind === 'trace' ? 'var(--info)' : 'var(--muted)')
  const dash = { reference: '6 4', trace: '2 4' }
  const dot = { running: 'bg-ok', partial: 'bg-warn', stopped: 'bg-bad', sleeping: 'bg-faint' }
  const icon = { app: 'box', database: 'db', edge: 'globe', external: 'external' }
  const title = (e) => `${e.kind}${e.service ? ` → ${e.service}` : ''}${e.labels?.length ? `: ${e.labels.join(', ')}` : ''}${e.kind === 'trace' ? `: ${e.per_minute}/min, ${e.error_pct ?? 0}% errors` : ''}`
  let hover = $state(null)
</script>

<section class="card mt-6 p-5" aria-labelledby="h-map">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="layers" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-map" class="text-[15px] font-semibold">Service map</h2>
      <p class="mt-0.5 text-[13px] text-muted">What talks to what: routes from the edge, database links, env references{m?.traces === 'on' ? ', and the calls traced over the window' : ''}. Click an app or a database to open it.</p>
    </div>
    <label class="sr-only" for="map-env">Environment</label>
    <select id="map-env" class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]" bind:value={env}>
      {#each environments as e (e)}<option value={e}>{e}</option>{/each}
    </select>
    {#if m?.traces === 'on'}
      <label class="sr-only" for="map-range">Traces over</label>
      <select id="map-range" class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]" bind:value={range}>
        {#each ['15m', '1h', '6h', '24h'] as r (r)}<option value={r}>calls over {r}</option>{/each}
      </select>
    {/if}
  </div>
  {#if error}<ErrorState {error} retry={load} what="the service map" compact class="mt-3" />{/if}
  {#if m && layout}
    {#if !m.nodes.length}
      <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px] text-muted">Nothing in {env} yet.</p>
    {:else}
      <div class="mt-4 overflow-x-auto rounded-lg border border-line bg-surface-2/40">
        <div class="relative" style="width: {layout.width}px; height: {layout.height}px">
          <svg class="absolute inset-0" width={layout.width} height={layout.height} aria-hidden="true">
            <defs>
              {#each ['accent', 'muted', 'info', 'bad'] as c (c)}
                <marker id="arr-{c}" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L8,4 L0,8 z" fill="var(--{c})" /></marker>
              {/each}
            </defs>
            {#each layout.edges as e (e.i)}
              {@const c = stroke(e).slice(6, -1)}
              <path d={e.d} fill="none" stroke={stroke(e)} stroke-width={hover === e.i ? 3 : e.kind === 'trace' ? Math.min(4, 1.5 + Math.log10(1 + (e.per_minute ?? 0))) : 1.5}
                stroke-dasharray={dash[e.kind] ?? ''} marker-end="url(#arr-{c})" opacity={hover === null || hover === e.i ? 0.9 : 0.25} />
              <path d={e.d} fill="none" stroke="transparent" stroke-width="12" class="pointer-events-auto cursor-help" role="presentation"
                onmouseenter={() => (hover = e.i)} onmouseleave={() => (hover = null)}><title>{title(e)}</title></path>
            {/each}
          </svg>
          {#each m.nodes as n (n.id)}
            {@const p = layout.pos[n.id]}
            {@const link = nodeHref(n)}
            <svelte:element this={link ? 'a' : 'div'} href={link} class="absolute flex flex-col justify-center gap-0.5 rounded-lg border bg-surface px-3 shadow-card {link ? 'hover:border-accent' : ''} {n.kind === 'external' ? 'border-dashed border-line-strong' : 'border-line'}"
              style="left: {p.x}px; top: {p.y}px; width: {W}px; height: {H}px" title={n.detail || n.id}>
              <span class="flex items-center gap-1.5 text-[12.5px] font-medium">
                <Icon name={icon[n.kind]} class="size-3.5 shrink-0 text-muted" />
                <span class="truncate {n.kind === 'app' || n.kind === 'database' ? 'mono' : ''}">{n.name}</span>
                {#if n.status}<span class="ml-auto size-2 shrink-0 rounded-full {dot[n.status] ?? 'bg-faint'}" title={n.status}></span>{/if}
              </span>
              <span class="truncate text-[11px] text-faint">
                {#if n.kind === 'app'}{n.services?.map((s) => `${s.name} ${s.running}/${s.count}`).join(' · ')}{:else if n.kind === 'database'}{n.detail}{:else if n.kind === 'edge'}domains and TCP/UDP ports{:else}external host{/if}
              </span>
            </svelte:element>
          {/each}
        </div>
      </div>
      <div class="mt-3 flex flex-wrap items-center gap-x-5 gap-y-1 text-[12px] text-muted">
        <span class="flex items-center gap-1.5"><svg width="26" height="6" aria-hidden="true"><line x1="0" y1="3" x2="26" y2="3" stroke="var(--accent)" stroke-width="2" /></svg>route</span>
        <span class="flex items-center gap-1.5"><svg width="26" height="6" aria-hidden="true"><line x1="0" y1="3" x2="26" y2="3" stroke="var(--muted)" stroke-width="2" /></svg>database link</span>
        <span class="flex items-center gap-1.5"><svg width="26" height="6" aria-hidden="true"><line x1="0" y1="3" x2="26" y2="3" stroke="var(--muted)" stroke-width="2" stroke-dasharray="6 4" /></svg>env reference</span>
        <span class="flex items-center gap-1.5"><svg width="26" height="6" aria-hidden="true"><line x1="0" y1="3" x2="26" y2="3" stroke="var(--info)" stroke-width="2" stroke-dasharray="2 4" /></svg>traced calls (red: 5% errors or more)</span>
        {#if m.traces !== 'on'}<span class="text-faint">{m.traces === 'off' ? 'Tracing is off: no traced calls.' : `Traces: ${m.traces_error}`}</span>{/if}
      </div>
      {#if hover !== null}
        {@const e = layout.edges.find((x) => x.i === hover)}
        {#if e}<p class="mt-2 text-[12px] text-muted"><span class="mono">{e.from}</span> → <span class="mono">{e.to}</span>: {title(e)}</p>{/if}
      {/if}
    {/if}
  {:else if !error}
    <Skeleton rows={1} h="h-40" kind="cards" cols="" class="mt-4" />
  {/if}
</section>
