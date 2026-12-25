<script>
  // One environment as a live harbour chart: edge → apps → databases, with
  // the wiring drawn between them. Hover a node to trace its connections.
  import EmptyState from '../components/EmptyState.svelte'
  import { tick } from 'svelte'
  import ExportCode from '../components/ExportCode.svelte'
  import Icon from '../components/Icon.svelte'
  import PinButton from '../components/PinButton.svelte'
  import Health from '../components/Health.svelte'
  import Pips from '../components/Pips.svelte'
  import Labels from '../components/Labels.svelte'
  import BulkActions from '../components/BulkActions.svelte'
  import ActionMenu from '../components/ActionMenu.svelte'
  import { fleet, can, inEnv } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { appHealth, dbHealth, dbKind } from '../lib/format.js'

  let { project: projectName, env: envName } = $props()

  const project = $derived(fleet.projects.find((p) => p.name === projectName))
  const env = $derived(project?.environments.includes(envName) ? envName : project?.environments[0])
  const apps = $derived(inEnv(projectName, env).apps)
  const dbs = $derived(inEnv(projectName, env).dbs)
  const edgeApps = $derived(apps.filter((a) => a.domains?.length))

  let view = $state((() => { try { return localStorage.getItem('envView') ?? 'canvas' } catch { return 'canvas' } })())
  $effect(() => { try { localStorage.setItem('envView', view) } catch {} })

  // Apps selected in the list for a bulk action (BulkActions.svelte).
  let picked = $state({})
  const deployable = $derived(apps.filter((a) => can.deploy(a.id)))
  const selected = $derived(deployable.filter((a) => picked[a.id]))
  $effect(() => { projectName; env; picked = {} })
  const allPicked = $derived(deployable.length > 0 && selected.length === deployable.length)
  function pickAll(on) { picked = on ? Object.fromEntries(deployable.map((a) => [a.id, true])) : {} }

  // App → linked databases: in the app list (GET /api/apps), so the map
  // needs no request per app.
  const dbName = $derived(Object.fromEntries(fleet.dbs.map((d) => [d.id, d.name])))
  const links = $derived(Object.fromEntries(apps.map((a) => [a.id, (a.databases ?? []).map((l) => ({ ...l, name: dbName[l.db] ?? l.db.split('--').at(-1) }))])))

  // ---- wiring ----
  let canvas = $state()
  let nodes = {}
  let wires = $state([])
  let hover = $state(null) // node id
  const register = (node, id) => { nodes[id] = node; return { destroy() { delete nodes[id] } } }

  async function measure() {
    await tick()
    if (!canvas) return
    const c = canvas.getBoundingClientRect()
    const pt = (id, side) => {
      const n = nodes[id]
      if (!n) return null
      const r = n.getBoundingClientRect()
      return { x: (side === 'r' ? r.right : r.left) - c.left, y: r.top + Math.min(r.height / 2, 44) - c.top }
    }
    const out = []
    for (const a of edgeApps) {
      const from = pt('edge', 'r'), to = pt(a.id, 'l')
      if (from && to) out.push({ id: `edge>${a.id}`, a: 'edge', b: a.id, from, to, live: appHealth(a) === 'healthy', label: a.domains[0] })
    }
    for (const a of apps) for (const l of links[a.id] ?? []) {
      const from = pt(a.id, 'r'), to = pt(l.db, 'l')
      if (from && to) out.push({ id: `${a.id}>${l.db}`, a: a.id, b: l.db, from, to, live: appHealth(a) === 'healthy', label: l.env })
    }
    wires = out
  }
  $effect(() => {
    apps; dbs; links; view
    measure()
    if (!canvas) return
    const ro = new ResizeObserver(measure)
    ro.observe(canvas)
    return () => ro.disconnect()
  })

  const path = (w) => {
    const dx = Math.max(40, (w.to.x - w.from.x) / 2)
    return `M${w.from.x} ${w.from.y} C${w.from.x + dx} ${w.from.y}, ${w.to.x - dx} ${w.to.y}, ${w.to.x} ${w.to.y}`
  }
  const lit = (w) => hover && (w.a === hover || w.b === hover)
  const related = (id) => !hover || id === hover || wires.some((w) => lit(w) && (w.a === id || w.b === id))

  const counts = $derived(Object.fromEntries((project?.environments ?? []).map((e) => [e,
    inEnv(projectName, e).apps.length])))

  // One primary action per header (#606): New app; the rest in "⋯".
  let exportOpen = $state(false)
  const menu = $derived([
    { label: 'New database', icon: 'db', href: href.newDB(projectName, env) },
    { label: 'From a template', icon: 'template', href: href.fromTemplate(projectName, env) },
    { label: 'Import…', icon: 'upload', title: 'docker-compose, docker run, Heroku or Render', href: href.importCompose(projectName, env) },
    { separator: true },
    { label: 'Dashboards', icon: 'chart', title: `Charts, checks, SLOs, log counts and live usage of ${projectName} on one page`, href: href.dashboards(projectName) },
    { label: 'Export as code', icon: 'code', title: 'The project as flotila.yaml', onclick: () => (exportOpen = true) },
    can.admin(projectName) && { label: 'Project settings', icon: 'settings', href: href.project(projectName) },
  ])
  // The empty environment's "Import…" menu.
  const importMenu = $derived([
    { label: 'Git repository', icon: 'branch', href: href.deployRepo(projectName, env) },
    { label: 'docker-compose file', icon: 'upload', href: href.importCompose(projectName, env) },
    { label: 'docker run command', icon: 'upload', href: href.importCompose(projectName, env, 'docker-run') },
    { label: 'Heroku app', icon: 'upload', href: href.importCompose(projectName, env, 'heroku') },
    { label: 'render.yaml', icon: 'upload', href: href.importCompose(projectName, env, 'render') },
    { label: 'Kubernetes manifests', icon: 'upload', href: href.importCompose(projectName, env, 'kubernetes') },
    can.admin(projectName) && { label: '.env file into an env group', icon: 'key', href: href.project(projectName, 'env', 'env-groups') },
  ])

  let tabs = []
  function tabKey(e, i) {
    const n = project.environments.length
    const j = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, Home: 0, End: n - 1 }[e.key]
    if (j === undefined) return
    e.preventDefault()
    go(href.env(projectName, project.environments[j]))
    queueMicrotask(() => tabs[j]?.focus())
  }
</script>

{#if !project}
  <EmptyState icon="search" title="No project {projectName}" text="It does not exist, or you have no access to it: an admin can add you to it.">{#snippet action()}<a class="btn-outline" href={href.overview()}>All projects</a>{/snippet}</EmptyState>
{:else}
  <div class="animate-rise flex flex-wrap items-end justify-between gap-4">
    <div class="min-w-0">
      <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
        <a href={href.overview()} class="hover:text-ink">Projects</a>
        <Icon name="chevron" class="size-3 text-faint" />
        <span aria-current="page" class="text-ink">{project.name}</span>
      </nav>
      <div class="mt-1.5 flex items-center gap-2">
        <h1 class="text-[28px] font-semibold leading-tight tracking-tight">{project.name}</h1>
        <PinButton type="environment" id="{project.name}/{env}" title={env} label="environment {project.name}/{env}" />
      </div>
      {#if project.description}<p class="mt-1 text-muted">{project.description}</p>{/if}
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <div class="flex rounded-lg border border-line bg-surface p-0.5" role="group" aria-label="View">
        {#each [['canvas', 'Map', 'canvas'], ['list', 'List', 'list']] as [v, l, ic]}
          <button type="button" aria-pressed={view === v} onclick={() => (view = v)}
            class="inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-[12.5px] font-medium {view === v ? 'bg-surface-3 text-ink' : 'text-muted hover:text-ink'}">
            <Icon name={ic} class="size-3.5" />{l}
          </button>
        {/each}
      </div>
      <ActionMenu label="More actions for {projectName}" items={menu} />
      <ExportCode project={projectName} button={false} bind:open={exportOpen} />
      <a href={href.newApp(projectName, env)} class="btn-primary"><Icon name="plus" class="size-3.5" />New app</a>
    </div>
  </div>

  <div role="tablist" aria-label="Environments" class="mt-6 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none]">
    {#each project.environments as e, i (e)}
      {@const sel = e === env}
      <a bind:this={tabs[i]} role="tab" href={href.env(projectName, e)} aria-selected={sel} tabindex={sel ? 0 : -1} onkeydown={(ev) => tabKey(ev, i)}
        class="relative inline-flex shrink-0 items-center gap-2 px-3 pb-2.5 pt-1 text-[13.5px] font-medium {sel ? 'text-ink' : 'text-muted hover:text-ink'}">
        {#if /^(pr-\d+$|br-)/.test(e)}<Icon name="branch" class="size-3.5 text-info" />{/if}{e}
        <span class="rounded-full bg-surface-3 px-1.5 text-[11px] tabular-nums text-muted">{counts[e]}</span>
        {#if sel}<span class="absolute inset-x-2 bottom-0 h-0.5 rounded-full bg-accent" style="box-shadow:0 0 12px var(--accent)"></span>{/if}
      </a>
    {/each}
  </div>

  {#if apps.length === 0 && dbs.length === 0}
    <!-- Three ways in (#606): an app, a template, a database; imports and
         copying an environment in a small menu below. -->
    <section aria-labelledby="h-empty" class="dotgrid mt-6 rounded-2xl border border-dashed border-line-strong px-5 py-10 sm:px-8 sm:py-14">
      <div class="text-center">
        <h2 id="h-empty" class="text-[16px] font-semibold">Environment <span class="mono">{env}</span> is empty</h2>
        <p class="mt-1 text-[13px] text-muted">Start with one of these:</p>
      </div>
      <ul class="mx-auto mt-6 grid max-w-3xl gap-3 sm:grid-cols-3">
        {#each [
          { href: href.newApp(projectName, env), icon: 'box', title: 'App', text: 'A Docker image or a Git repository, built on every push.' },
          { href: href.fromTemplate(projectName, env), icon: 'template', title: 'Template', text: 'Ghost, WordPress, n8n and more, with their databases.' },
          { href: href.newDB(projectName, env), icon: 'db', title: 'Database', text: 'Postgres, MySQL, Redis and others, backed up.' },
        ] as c, i (c.title)}
          <li><a href={c.href} class="card group flex h-full flex-col gap-2 p-4 transition-[border-color,box-shadow,transform] hover:-translate-y-0.5 hover:border-accent/50 hover:shadow-pop {i === 0 ? '!border-accent/40' : ''}">
            <span class="flex size-9 items-center justify-center rounded-lg border border-line bg-surface-2 text-accent"><Icon name={c.icon} class="size-[18px]" /></span>
            <span class="text-[14.5px] font-semibold">{c.title}</span>
            <span class="text-[12.5px] leading-snug text-muted">{c.text}</span>
          </a></li>
        {/each}
      </ul>
      <div class="mt-5 flex flex-wrap items-center justify-center gap-2 text-[13px]">
        <ActionMenu text="Import…" align="left" label="Import into {env}" items={importMenu} />
        {#if can.admin(projectName)}<a href={href.project(projectName, 'general', 'environments')} class="btn-ghost"><Icon name="copy" class="size-3.5" />Copy an environment</a>{/if}
      </div>
    </section>
  {:else if view === 'canvas'}
    <div bind:this={canvas} role="tabpanel" aria-label="Map of environment {env}"
      class="dotgrid relative mt-6 overflow-hidden rounded-2xl border border-line bg-surface-2/40 p-5 sm:p-8">
      <svg class="pointer-events-none absolute inset-0 hidden h-full w-full md:block" aria-hidden="true">
        {#each wires as w (w.id)}
          <path d={path(w)} fill="none" stroke="var(--line-strong)" stroke-width={lit(w) ? 2 : 1.5} opacity={hover && !lit(w) ? 0.25 : 1} />
          {#if w.live}
            <path d={path(w)} fill="none" stroke="var(--accent)" stroke-width={lit(w) ? 2 : 1.5} stroke-dasharray="4 8" class="animate-flow"
              opacity={hover && !lit(w) ? 0.1 : lit(w) ? 1 : 0.65} />
          {/if}
          <circle cx={w.to.x} cy={w.to.y} r="3.5" fill="var(--surface)" stroke={w.live ? 'var(--accent)' : 'var(--line-strong)'} stroke-width="1.5" />
          {#if lit(w)}
            {@const mx = (w.from.x + w.to.x) / 2}{@const my = (w.from.y + w.to.y) / 2}
            <g transform="translate({mx} {my})">
              <rect x={-(w.label.length * 3.4 + 8)} y="-10" width={w.label.length * 6.8 + 16} height="20" rx="6" fill="var(--surface)" stroke="var(--line)" />
              <text text-anchor="middle" y="4" font-size="11" fill="var(--muted)" font-family="var(--font-mono)">{w.label}</text>
            </g>
          {/if}
        {/each}
      </svg>

      <div class="relative grid grid-cols-1 items-start gap-6 md:grid-cols-[auto_minmax(0,1fr)_minmax(220px,280px)] md:gap-x-16 lg:gap-x-24">
        <!-- Edge -->
        <div class="hidden md:block md:pt-6">
          {#if edgeApps.length}
            <div use:register={'edge'} onmouseenter={() => (hover = 'edge')} onmouseleave={() => (hover = null)} role="img" aria-label="Edge (Caddy), public internet"
              class="flex size-16 flex-col items-center justify-center gap-1 rounded-2xl border border-line bg-surface shadow-card transition-opacity {related('edge') ? '' : 'opacity-40'}">
              <span class="text-accent"><Icon name="globe" class="size-6" /></span>
              <span class="text-[10px] font-medium uppercase tracking-wider text-faint">edge</span>
            </div>
          {/if}
        </div>

        <!-- Apps -->
        <div>
          <p class="label mb-3">Apps · {apps.length}</p>
          <ul class="grid grid-cols-1 gap-4 xl:grid-cols-2">
            {#each apps as a, i (a.id)}
              {@const h = appHealth(a)}
              <li use:register={a.id} onmouseenter={() => (hover = a.id)} onmouseleave={() => (hover = null)}
                class="animate-rise transition-opacity duration-200 {related(a.id) ? '' : 'opacity-40'}" style="animation-delay:{i * 60}ms">
                <a href={href.app(a.id)} class="card group block p-0 transition-[border-color,box-shadow,transform] hover:-translate-y-0.5 hover:border-accent/50 hover:shadow-pop {h === 'healthy' ? '' : h === 'down' ? '!border-bad/40' : ''}">
                  <div class="flex items-start gap-3 p-4 pb-3">
                    <span class="flex size-9 shrink-0 items-center justify-center rounded-lg border border-line bg-surface-2 text-muted group-hover:text-accent"><Icon name="box" class="size-[18px]" /></span>
                    <span class="min-w-0 flex-1">
                      <span class="flex items-center justify-between gap-2">
                        <span class="truncate text-[15px] font-semibold">{a.name}</span>
                        <Health health={h} />
                      </span>
                      <span class="mono mt-0.5 block truncate text-[11.5px] text-faint" title={a.image}>{a.image || 'awaiting first build'}</span>
                      <Labels labels={a.labels} max={3} class="mt-1.5" />
                    </span>
                  </div>
                  {#if a.domains?.length}
                    <div class="flex flex-wrap gap-1.5 px-4 pb-3">
                      {#each a.domains.slice(0, 2) as d}<span class="chip"><Icon name="globe" class="size-3" />{d}</span>{/each}
                      {#if a.domains.length > 2}<span class="chip">+{a.domains.length - 2}</span>{/if}
                    </div>
                  {/if}
                  <ul class="space-y-1.5 border-t border-line px-4 py-3">
                    {#each a.services as s (s.name)}
                      <li class="flex items-center gap-2 text-[13px]">
                        <span class="flex-1 truncate">{s.name}</span>
                        <span class="mono w-12 text-right text-[11.5px] text-faint">{s.port ? ':' + s.port : 'worker'}</span>
                        <Pips running={s.running} count={s.count} />
                      </li>
                    {/each}
                  </ul>
                  {#if links[a.id]?.length}
                    <div class="flex flex-wrap gap-1.5 border-t border-line px-4 py-2.5 md:hidden">
                      {#each links[a.id] as l}<span class="chip"><Icon name="db" class="size-3" />{l.name} · <span class="mono">{l.env}</span></span>{/each}
                    </div>
                  {/if}
                </a>
              </li>
            {/each}
          </ul>
        </div>

        <!-- Databases -->
        <div>
          <p class="label mb-3">Databases · {dbs.length}</p>
          <ul class="space-y-4">
            {#each dbs as d, i (d.id)}
              {@const k = dbKind[d.kind] ?? { label: d.kind, short: '?', color: '#64748b' }}
              <li use:register={d.id} onmouseenter={() => (hover = d.id)} onmouseleave={() => (hover = null)}
                class="animate-rise transition-opacity duration-200 {related(d.id) ? '' : 'opacity-40'}" style="animation-delay:{120 + i * 60}ms">
                <a href={href.db(d.id)} class="card group flex items-center gap-3 p-3.5 transition-[border-color,box-shadow,transform] hover:-translate-y-0.5 hover:border-accent/50 hover:shadow-pop">
                  <span aria-hidden="true" class="mono flex size-10 shrink-0 items-center justify-center rounded-xl text-[12px] font-bold text-white" style="background:linear-gradient(135deg, {k.color}, color-mix(in oklab, {k.color} 60%, black)); box-shadow:0 6px 16px -6px {k.color}">{k.short}</span>
                  <span class="min-w-0 flex-1">
                    <span class="flex items-center justify-between gap-2">
                      <span class="truncate text-[14px] font-semibold">{d.name}</span>
                      <Health health={dbHealth(d)} label={false} />
                    </span>
                    <span class="mt-0.5 flex min-w-0 items-center gap-2 text-[12px] text-faint">
                      <span class="shrink-0 whitespace-nowrap">{k.label} {d.version}</span>
                      {#if d.backup}<span class="inline-flex items-center gap-0.5 text-ok" title="Backed up"><Icon name="shield" class="size-3" /><span class="sr-only">backed up</span></span>{/if}
                      {#if d.node}<span class="mono ml-auto min-w-0 truncate" title="node {d.node}">{d.node}</span>{/if}
                    </span>
                  </span>
                </a>
              </li>
            {:else}
              <li class="rounded-xl border border-dashed border-line-strong p-5 text-center text-[13px] text-faint">No databases</li>
            {/each}
          </ul>
        </div>
      </div>
    </div>
    <p class="mt-3 hidden text-xs text-faint md:block">Tip: hover an app or database to trace its connections. <kbd class="mono">⌘K</kbd> opens search. Select apps in the List view to redeploy, restart, pause, scale or change env of several at once.</p>
  {:else}
    <div role="tabpanel" aria-label="List of environment {env}" class="card mt-6 overflow-x-auto">
      <table class="w-full text-[13px]">
        <thead class="border-b border-line text-left">
          <tr class="[&>th]:label [&>th]:px-4 [&>th]:py-2.5 [&>th]:font-medium">
            <th scope="col" class="w-8 !pr-0">{#if deployable.length}<input type="checkbox" class="accent-[var(--accent)]" aria-label="Select every app" checked={allPicked} indeterminate={selected.length > 0 && !allPicked} onchange={(e) => pickAll(e.currentTarget.checked)} />{/if}</th>
            <th scope="col">Name</th><th scope="col">Type</th><th scope="col">Status</th><th scope="col">Instances</th><th scope="col">Domains / node</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each apps as a (a.id)}
            <tr class="hover:bg-surface-2/60 {picked[a.id] ? 'bg-accent/[.05]' : ''}">
              <td class="w-8 py-3 pl-4 pr-0">{#if can.deploy(a.id)}<input type="checkbox" class="accent-[var(--accent)]" aria-label="Select {a.name}" bind:checked={picked[a.id]} />{/if}</td>
              <th scope="row" class="px-4 py-3 text-left font-medium"><a href={href.app(a.id)} class="hover:text-accent">{a.name}</a><Labels labels={a.labels} max={4} class="ml-2 align-middle" /></th>
              <td class="px-4 py-3 text-muted">app · {a.services.length} {a.services.length === 1 ? 'service' : 'services'}</td>
              <td class="px-4 py-3"><Health health={appHealth(a)} /></td>
              <td class="px-4 py-3"><Pips running={a.services.reduce((n, s) => n + s.running, 0)} count={a.services.reduce((n, s) => n + s.count, 0)} /></td>
              <td class="px-4 py-3 text-muted">{a.domains?.join(', ') || '—'}</td>
            </tr>
          {/each}
          {#each dbs as d (d.id)}
            <tr class="hover:bg-surface-2/60">
              <td></td>
              <th scope="row" class="px-4 py-3 text-left font-medium"><a href={href.db(d.id)} class="hover:text-accent">{d.name}</a></th>
              <td class="px-4 py-3 text-muted">{dbKind[d.kind]?.label ?? d.kind} {d.version}</td>
              <td class="px-4 py-3"><Health health={dbHealth(d)} /></td>
              <td class="px-4 py-3"><Pips running={d.running} count={1} /></td>
              <td class="mono px-4 py-3 text-muted">{d.node || '—'}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <BulkActions apps={selected} onclear={() => (picked = {})} />
  {/if}
{/if}
