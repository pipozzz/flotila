<script>
  // Project dashboards (#/dashboards/<project>[/<id>]): a grid of panels
  // with one time range for all. Viewers read; deployers create, arrange
  // (drag a panel's header, resize by its corner, or the arrow keys on its
  // handle), add, change and remove panels, then save (409 when somebody
  // saved meanwhile). Each panel loads its own data (DashboardPanel).
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import DashboardPanel from '../components/DashboardPanel.svelte'
  import DashboardPanelForm from '../components/DashboardPanelForm.svelte'
  import ConflictDialog from '../components/ConflictDialog.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import PinButton from '../components/PinButton.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ranges } from '../lib/metrics.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { COLS, ROW_H, GAP, MAX_H, MAX_PANELS, compact, freeSpot, clamp, newPanelId, panelSpec, panelTitle, slug, idRe } from '../lib/dashboards.js'

  let { project, id = '' } = $props()
  const pr = $derived(fleet.projects.find((p) => p.name === project))
  const editor = $derived(can.deploy(project))
  const noEdit = $derived(`Editing dashboards needs the deployer role in ${project}`)

  let list = $state(null) // summaries
  let max = $state(20)
  let listErr = $state('')
  let dash = $state(null) // the open dashboard as saved (with problems)
  let dashErr = $state('')
  let range = $state('1h')
  let tick = $state(0) // refresh all panels

  async function loadList() {
    try { const r = await api.dashboards(project); list = r.dashboards; max = r.max ?? 20; listErr = null } catch (e) { listErr = e }
  }
  async function loadDash(d) {
    dashErr = ''
    try { dash = await api.dashboard(project, d); range = dash.range || '1h' } catch (e) { dash = null; dashErr = e.status === 404 ? `There is no dashboard ${d} in ${project}.` : e }
  }
  $effect(() => { void project; list = null; loadList() }) // another project's list must not open its first dashboard here
  // No dashboard in the URL: open the first one.
  $effect(() => {
    if (!id && list?.length) go(href.dashboards(project, list[0].id))
  })
  $effect(() => {
    if (!id) { dash = null; return }
    editing = false
    loadDash(id)
  })

  // ---- editing ----
  let editing = $state(false)
  let draft = $state(null) // {title, description, range, panels}
  let saving = $state(false)
  let conflict = $state(false)
  const savedSpec = $derived(new Map((dash?.panels ?? []).map((p) => [p.id, panelSpec(p)])))
  const dirty = $derived(editing && draft && JSON.stringify(draft) !== JSON.stringify(fromDash(dash)))
  const panels = $derived(editing ? draft.panels : dash?.panels ?? [])

  function fromDash(d) {
    return d ? { title: d.title, description: d.description ?? '', range: d.range || '1h', panels: structuredClone($state.snapshot(d.panels)) } : null
  }
  function startEdit() { draft = fromDash(dash); editing = true }
  function cancelEdit() { editing = false; draft = null }
  async function save(overwrite = false) {
    saving = true
    try {
      const body = { title: draft.title, description: draft.description, range: draft.range, panels: draft.panels, ...(overwrite ? {} : { version: dash.version }) }
      dash = await api.putDashboard(project, dash.id, body)
      editing = false; draft = null; conflict = false
      toast(`Dashboard ${dash.title} saved`)
      loadList()
    } catch (e) {
      if (e.status === 409) conflict = true
      else toast(e.message, 'bad')
    } finally { saving = false }
  }
  async function reloadAfterConflict() { conflict = false; editing = false; draft = null; await loadDash(dash.id) }

  // ---- panels ----
  let formOpen = $state(false)
  let formPanel = $state(null)
  function addPanel() {
    if (!editing) startEdit()
    formPanel = null; formOpen = true
  }
  function editPanel(p) { formPanel = p; formOpen = true }
  function onPanelSaved(fields) {
    const w = clamp(fields.w, 2, COLS), h = clamp(fields.h, 2, MAX_H)
    if (formPanel) {
      draft.panels = compact(draft.panels.map((p) => (p.id === formPanel.id ? { id: p.id, x: Math.min(p.x, COLS - w), y: p.y, ...fields, w, h } : p)))
    } else {
      const spot = freeSpot(draft.panels, w, h)
      draft.panels = compact([...draft.panels, { id: newPanelId(), ...spot, ...fields, w, h }])
    }
  }
  let removing = $state(null)
  let removeOpen = $state(false)
  function removePanel() {
    draft.panels = compact(draft.panels.filter((p) => p.id !== removing.id))
    removeOpen = false
  }

  // ---- grid geometry and dragging ----
  let gridW = $state(960)
  let narrow = $state(false)
  $effect(() => {
    const mq = matchMedia('(max-width: 767px)')
    narrow = mq.matches
    const on = () => (narrow = mq.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  })
  const colW = $derived((gridW - GAP * (COLS - 1)) / COLS)
  const rows = $derived(panels.reduce((m, p) => Math.max(m, p.y + p.h), 0))
  const ordered = $derived([...panels].sort((a, b) => a.y - b.y || a.x - b.x))
  const pxH = (h) => h * ROW_H + (h - 1) * GAP
  // The panel's body under its 30 px title row (and the 37 px edit bar).
  const bodyH = (p) => Math.max(60, pxH(narrow ? Math.max(p.h, 3) : p.h) - 30 - (editing ? 37 : 0))

  let drag = $state(null) // {id, mode: move|resize, sx, sy, x, y, w, h}
  function down(e, p, mode) {
    if (!editing || narrow || e.button !== 0) return
    e.preventDefault()
    e.currentTarget.setPointerCapture(e.pointerId)
    drag = { id: p.id, mode, sx: e.clientX, sy: e.clientY, x: p.x, y: p.y, w: p.w, h: p.h }
  }
  function move(e) {
    if (!drag) return
    const dx = Math.round((e.clientX - drag.sx) / (colW + GAP)), dy = Math.round((e.clientY - drag.sy) / (ROW_H + GAP))
    const next = drag.mode === 'move'
      ? { x: clamp(drag.x + dx, 0, COLS - drag.w), y: Math.max(0, drag.y + dy), w: drag.w, h: drag.h }
      : { x: drag.x, y: drag.y, w: clamp(drag.w + dx, 2, COLS - drag.x), h: clamp(drag.h + dy, 2, MAX_H) }
    const cur = draft.panels.find((p) => p.id === drag.id)
    if (cur && (cur.x !== next.x || cur.y !== next.y || cur.w !== next.w || cur.h !== next.h)) {
      draft.panels = compact(draft.panels.map((p) => (p.id === drag.id ? { ...p, ...next } : p)), drag.id)
    }
  }
  function up() {
    if (!drag) return
    drag = null
    draft.panels = compact(draft.panels)
  }
  // Keyboard on a panel's handle: arrows move, Shift + arrows resize.
  function key(e, p) {
    const d = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key]
    if (!d || !editing || narrow) return
    e.preventDefault()
    const next = e.shiftKey
      ? { w: clamp(p.w + d[0], 2, COLS - p.x), h: clamp(p.h + d[1], 2, MAX_H) }
      : { x: clamp(p.x + d[0], 0, COLS - p.w), y: Math.max(0, p.y + d[1]) }
    if (!e.shiftKey && d[1] > 0) {
      // Down: past the nearest panel below in its columns (a row down
      // would only push that panel along, and gravity floats it back).
      const below = draft.panels.filter((o) => o.id !== p.id && o.y > p.y && o.x < p.x + p.w && p.x < o.x + o.w)
        .sort((a, b) => a.y - b.y)[0]
      if (!below) { announce = `${panelTitle(p)} is the lowest in its columns`; return }
      next.y = below.y + below.h
    }
    // The moved panel first, then gravity: no gaps are left behind.
    draft.panels = compact(compact(draft.panels.map((x) => (x.id === p.id ? { ...x, ...next } : x)), p.id))
    const q = draft.panels.find((x) => x.id === p.id)
    announce = `${panelTitle(q)}: column ${q.x + 1}, row ${q.y + 1}, ${q.w} wide, ${q.h} high`
  }
  let announce = $state('')

  // ---- new dashboard, settings, delete ----
  let newOpen = $state(false)
  let nf = $state({ title: '', id: '', idTouched: false, description: '', range: '1h' })
  let nErr = $state({})
  let creating = $state(false)
  function openNew() { nf = { title: '', id: '', idTouched: false, description: '', range: '1h' }; nErr = {}; newOpen = true; setTimeout(() => document.getElementById('nd-title')?.focus(), 30) }
  async function create(e) {
    e.preventDefault()
    const err = {}
    if (!nf.title.trim()) err.title = 'Required.'
    else if (nf.title.trim().length > 80) err.title = 'At most 80 characters.'
    if (!idRe.test(nf.id)) err.id = 'Lowercase letters, digits and dashes, at most 40, starting with a letter or digit.'
    nErr = err
    if (Object.keys(err).length) return
    creating = true
    try {
      await api.putDashboard(project, nf.id, { title: nf.title.trim(), description: nf.description.trim(), range: nf.range, panels: [], version: 0 })
      newOpen = false
      await loadList()
      go(href.dashboards(project, nf.id))
      toast(`Dashboard ${nf.title.trim()} created: add its first panel`)
    } catch (e2) {
      if (e2.status === 409) nErr = { id: e2.message }
      else if (/^title/.test(e2.message)) nErr = { title: e2.message }
      else if (/^id/.test(e2.message)) nErr = { id: e2.message }
      else nErr = { form: e2.message }
    } finally { creating = false }
  }

  let settingsOpen = $state(false)
  let sf = $state({ title: '', description: '', range: '1h' })
  let sErr = $state('')
  function openSettings() { sf = { title: draft.title, description: draft.description, range: draft.range }; sErr = ''; settingsOpen = true; setTimeout(() => document.getElementById('ds-title')?.focus(), 30) }
  function applySettings(e) {
    e.preventDefault()
    if (!sf.title.trim() || sf.title.trim().length > 80) { sErr = 'Title: 1 to 80 characters.'; return }
    if (sf.description.length > 500) { sErr = 'Description: at most 500 characters.'; return }
    Object.assign(draft, { title: sf.title.trim(), description: sf.description.trim(), range: sf.range })
    settingsOpen = false
  }

  let delOpen = $state(false)
  let deleting = $state(false)
  async function del() {
    deleting = true
    try {
      await api.deleteDashboard(project, dash.id)
      toast(`Dashboard ${dash.title} removed`)
      delOpen = false; editing = false; dash = null
      await loadList()
      go(href.dashboards(project, list?.[0]?.id))
    } catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }

  $effect(() => {
    if (!dirty) return
    const f = (e) => { e.preventDefault() }
    addEventListener('beforeunload', f)
    return () => removeEventListener('beforeunload', f)
  })
</script>

<svelte:window onpointermove={move} onpointerup={up} onpointercancel={up} />

{#if !pr}
  <EmptyState icon="search" title="No project {project}" text="It does not exist, or you have no access to it: an admin can add you to it.">{#snippet action()}<a class="btn-outline" href={href.overview()}>All projects</a>{/snippet}</EmptyState>
{:else}
  <div class="animate-rise flex flex-wrap items-end justify-between gap-4">
    <div class="min-w-0">
      <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
        <a href={href.overview()} class="hover:text-ink">Projects</a>
        <Icon name="chevron" class="size-3 text-faint" />
        <a href={href.env(project, pr.environments[0])} class="hover:text-ink">{project}</a>
        <Icon name="chevron" class="size-3 text-faint" />
        <span aria-current="page" class="text-ink">Dashboards</span>
      </nav>
      <div class="mt-1.5 flex min-w-0 items-center gap-2">
        <h1 class="truncate text-[28px] font-semibold leading-tight tracking-tight" title={editing ? draft.title : dash?.title}>{editing ? draft.title : dash?.title ?? 'Dashboards'}</h1>
        <HelpLink key="page.dashboards" />
        {#if dash?.id && !editing}<PinButton type="dashboard" id="{project}/{dash.id}" title={dash.title} label="dashboard {dash.title}" />{/if}
      </div>
      {#if (editing ? draft.description : dash?.description)}<p class="mt-1 max-w-3xl text-muted">{editing ? draft.description : dash.description}</p>{/if}
      {#if dash && !editing && dash.updated}<p class="mt-1 text-[12px] text-faint" title={new Date(dash.updated).toLocaleString()}>Saved {ago(dash.updated)}{dash.by ? ` by ${dash.by}` : ''}</p>{/if}
    </div>
    <div class="flex flex-wrap items-center gap-2">
      {#if dash}
        <div class="inline-flex rounded-lg border border-line bg-surface-2 p-0.5" role="group" aria-label="Time range of every panel">
          {#each ranges as r (r)}
            <button type="button" aria-pressed={range === r} onclick={() => (range = r)}
              class="rounded-md px-2.5 py-1 text-[12px] font-medium tabular-nums {range === r ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}">{r}</button>
          {/each}
        </div>
        {#if !editing}
          <button type="button" class="btn-ghost size-9 px-0" onclick={() => tick++} aria-label="Refresh every panel" title="Refresh every panel"><Icon name="rotate" /></button>
          <a class="btn-outline" href={href.tv(project, dash.id)} title="Full screen for a TV: large type, a clock and firing alerts, refreshed by itself"><Icon name="monitor" class="size-3.5" />TV mode</a>
          <button type="button" class="btn-outline" onclick={startEdit} disabled={!editor} title={editor ? 'Arrange, add and remove panels' : noEdit}><Icon name="settings" class="size-3.5" />Edit</button>
        {:else}
          <button type="button" class="btn-ghost" onclick={openSettings}>Settings</button>
          <button type="button" class="btn-ghost text-bad hover:bg-bad/10" onclick={() => (delOpen = true)}>Delete</button>
          <button type="button" class="btn-outline" onclick={addPanel} disabled={draft.panels.length >= MAX_PANELS} title={draft.panels.length >= MAX_PANELS ? `At most ${MAX_PANELS} panels` : 'Add a panel'}><Icon name="plus" class="size-3.5" />Add panel</button>
          <button type="button" class="btn-ghost" onclick={cancelEdit} disabled={saving}>Cancel</button>
          <button type="button" class="btn-primary" onclick={() => save()} disabled={saving || !dirty}><Icon name="check" class="size-3.5" />{saving ? 'Saving…' : 'Save'}</button>
        {/if}
      {/if}
    </div>
  </div>

  <!-- Dashboards of the project -->
  {#if list?.length || editor}
    <div role="tablist" aria-label="Dashboards" class="mt-6 flex items-center gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none]">
      {#each list ?? [] as d (d.id)}
        {@const sel = d.id === id}
        <a href={href.dashboards(project, d.id)} role="tab" aria-selected={sel} title={d.description || d.title}
          class="-mb-px inline-flex shrink-0 items-center gap-2 border-b-2 px-3 py-2 text-[13.5px] {sel ? 'border-accent font-medium text-ink' : 'border-transparent text-muted hover:text-ink'}">
          {d.title}<span class="rounded-md bg-surface-2 px-1.5 text-[11px] tabular-nums text-faint">{d.panels}</span>
        </a>
      {/each}
      {#if editor}
        <button type="button" class="btn-ghost ml-1 h-8 shrink-0 text-[12.5px]" onclick={openNew} disabled={(list?.length ?? 0) >= max || editing}
          title={(list?.length ?? 0) >= max ? `A project has at most ${max} dashboards` : editing ? 'Save or cancel the changes first' : 'New dashboard'}><Icon name="plus" class="size-3.5" />New dashboard</button>
      {/if}
    </div>
  {/if}

  {#if listErr && list}<ErrorState error={listErr} retry={loadList} what="the dashboards" compact class="mt-4" />{/if}

  {#if list === null}
    {#if listErr}<ErrorState error={listErr} retry={loadList} what="the dashboards" class="mt-6" />
    {:else}<Skeleton kind="cards" rows={4} h="h-48" cols="md:grid-cols-2" label="Loading dashboards" class="mt-6" />{/if}
  {:else if !list.length && !id}
    <EmptyState icon="chart" title="No dashboards yet" text="A dashboard puts the charts, uptime checks, SLOs, log counts and live usage of {project} on one page, with one time range for all." doc="https://flotila.dev/guide/ui#dashboards" class="mt-6">
      {#if !editor}<p class="mt-2 text-[12.5px] text-faint">Ask a deployer of {project} to create one.</p>{/if}
      {#snippet action()}{#if editor}<button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />New dashboard</button>{/if}{/snippet}
    </EmptyState>
  {:else if dashErr && typeof dashErr !== 'string'}
    <ErrorState error={dashErr} retry={() => loadDash(id)} what="the dashboard" class="mt-6" />
  {:else if dashErr}
    <div class="card mt-6 px-6 py-10 text-center text-[13.5px]" role="alert">
      <p class="text-bad">{dashErr}</p>
      {#if list.length}<a class="mt-2 inline-block text-accent hover:underline" href={href.dashboards(project, list[0].id)}>Open {list[0].title}</a>{/if}
    </div>
  {:else if !dash}
    <Skeleton kind="cards" rows={4} h="h-48" cols="md:grid-cols-2" label="Loading the dashboard" class="mt-6" />
  {:else}
    {#if editing}
      <p class="mt-4 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-accent/30 bg-accent/5 px-3 py-2 text-[12.5px] text-muted" role="status">
        <Icon name="settings" class="size-3.5 text-accent" />
        {#if narrow}Arrange panels on a wider screen; here you can add, change and remove them.
        {:else}Drag a panel by its header to move it, by its lower right corner to resize it. On a focused handle: arrow keys move, Shift + arrows resize.{/if}
        {#if dirty}<span class="font-medium text-warn">Unsaved changes</span>{/if}
      </p>
    {/if}
    {#if !panels.length}
      <div class="card mt-6 flex flex-col items-center gap-3 px-6 py-12 text-center">
        <h2 class="text-[15px] font-semibold">This dashboard has no panels yet</h2>
        <p class="max-w-md text-[13px] text-muted">Add a chart of an app or database, a saved custom metric, an uptime check, an SLO, a log count or live usage.</p>
        {#if editor}<button type="button" class="btn-primary" onclick={addPanel}><Icon name="plus" class="size-3.5" />Add panel</button>{:else}<p class="text-[12.5px] text-faint">Ask a deployer of {project} to add panels.</p>{/if}
      </div>
    {:else}
      <div class="mt-5" bind:clientWidth={gridW}>
        <div class={narrow ? 'flex flex-col gap-3' : 'relative grid'}
          style={narrow ? '' : `grid-template-columns:repeat(${COLS},minmax(0,1fr));grid-auto-rows:${ROW_H}px;gap:${GAP}px;min-height:${pxH(Math.max(rows, 1))}px`}>
          {#if editing && !narrow}
            <!-- the grid's cells, behind the panels while arranging -->
            {#each Array(Math.max(rows + 2, 4) * COLS) as _, i (i)}
              <div aria-hidden="true" class="rounded-md border border-dashed border-line/60" style="grid-column:{(i % COLS) + 1};grid-row:{Math.floor(i / COLS) + 1}"></div>
            {/each}
          {/if}
          {#each narrow ? ordered : panels as p (p.id)}
            {@const unsaved = editing && savedSpec.get(p.id) !== panelSpec(p)}
            {@const dragging = drag?.id === p.id}
            <section aria-label={panelTitle(p)}
              class="card relative flex min-w-0 flex-col overflow-hidden {dragging ? 'z-10 shadow-pop ring-2 ring-accent' : ''} {editing ? 'transition-[box-shadow]' : ''}"
              style={narrow ? `height:${pxH(Math.max(p.h, 3))}px` : `grid-column:${p.x + 1} / span ${p.w};grid-row:${p.y + 1} / span ${p.h}`}>
              {#if editing}
                <div class="flex items-center gap-1 border-b border-line bg-surface-2/60 px-2 py-1">
                  <button type="button" class="btn-ghost h-7 flex-1 cursor-grab justify-start px-1.5 text-[12px] active:cursor-grabbing {narrow ? 'cursor-default' : ''}"
                    onpointerdown={(e) => down(e, p, 'move')} onkeydown={(e) => key(e, p)}
                    aria-label="Move {panelTitle(p)}: arrow keys move, Shift and arrow keys resize" aria-describedby="dash-announce">
                    <Icon name="grid" class="size-3.5" /><span class="truncate text-faint">{p.w}×{p.h}</span>
                  </button>
                  <button type="button" class="btn-ghost size-7 px-0" onclick={() => editPanel(p)} aria-label="Change {panelTitle(p)}" title="Change"><Icon name="settings" class="size-3.5" /></button>
                  <button type="button" class="btn-ghost size-7 px-0 text-bad hover:bg-bad/10" onclick={() => { removing = p; removeOpen = true }} aria-label="Remove {panelTitle(p)}" title="Remove"><Icon name="x" class="size-3.5" /></button>
                </div>
              {/if}
              <div class="min-h-0 flex-1">
                <DashboardPanel {project} dashboard={dash.id} panel={p} {range} refresh={tick} problem={dash.problems?.[p.id] ?? ''} {unsaved}
                  bodyH={bodyH(p)} />
              </div>
              {#if editing && !narrow}
                <button type="button" tabindex="-1" aria-hidden="true" class="absolute bottom-0 right-0 size-4 cursor-se-resize text-faint hover:text-accent"
                  onpointerdown={(e) => down(e, p, 'resize')}>
                  <svg viewBox="0 0 16 16" class="size-4" fill="none" stroke="currentColor" stroke-width="1.5"><path d="M14 6 6 14M14 10l-4 4" /></svg>
                </button>
              {/if}
            </section>
          {/each}
        </div>
      </div>
      <p id="dash-announce" class="sr-only" aria-live="polite">{announce}</p>
    {/if}
  {/if}
{/if}

<DashboardPanelForm bind:open={formOpen} {project} panel={formPanel} onsave={onPanelSaved} />

<ConflictDialog bind:open={conflict} kind="dashboard" name={dash?.title ?? ''} busy={saving} onreload={reloadAfterConflict} onoverwrite={() => save(true)} />

<Modal bind:open={newOpen} title="New dashboard">
  <form id="nd-form" class="space-y-4" onsubmit={create} novalidate>
    <Field label="Title" id="nd-title" error={nErr.title}>
      <input id="nd-title" class="input" bind:value={nf.title} maxlength="80" autocomplete="off" placeholder="Production overview"
        oninput={() => { if (!nf.idTouched) nf.id = slug(nf.title) }} aria-invalid={!!nErr.title} />
    </Field>
    <Field label="ID" id="nd-id" error={nErr.id} hint="In the URL and in flotila.yaml.">
      <input id="nd-id" class="input mono" bind:value={nf.id} maxlength="40" autocomplete="off" oninput={() => (nf.idTouched = true)} aria-invalid={!!nErr.id} />
    </Field>
    <Field label="Description" id="nd-desc" optional>
      <input id="nd-desc" class="input" bind:value={nf.description} maxlength="500" autocomplete="off" />
    </Field>
    <Field label="Default time range" id="nd-range" hint="Viewers can switch it; this is what the dashboard opens with.">
      <select id="nd-range" class="input" bind:value={nf.range}>{#each ranges as r (r)}<option value={r}>{r}</option>{/each}</select>
    </Field>
    {#if nErr.form}<p class="text-[12.5px] text-bad" role="alert">{nErr.form}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (newOpen = false)}>Cancel</button>
    <button type="submit" form="nd-form" class="btn-primary" disabled={creating}>{creating ? 'Creating…' : 'Create'}</button>
  {/snippet}
</Modal>

<Modal bind:open={settingsOpen} title="Dashboard settings">
  <form id="ds-form" class="space-y-4" onsubmit={applySettings} novalidate>
    <Field label="Title" id="ds-title"><input id="ds-title" class="input" bind:value={sf.title} maxlength="80" autocomplete="off" /></Field>
    <Field label="Description" id="ds-desc" optional><input id="ds-desc" class="input" bind:value={sf.description} maxlength="500" autocomplete="off" /></Field>
    <Field label="Default time range" id="ds-range"><select id="ds-range" class="input" bind:value={sf.range}>{#each ranges as r (r)}<option value={r}>{r}</option>{/each}</select></Field>
    {#if sErr}<p class="text-[12.5px] text-bad" role="alert">{sErr}</p>{/if}
    <p class="text-[12px] text-faint">Applied when you save the dashboard.</p>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (settingsOpen = false)}>Cancel</button>
    <button type="submit" form="ds-form" class="btn-primary">Apply</button>
  {/snippet}
</Modal>

<Modal bind:open={removeOpen} title="Remove panel">
  <p>Remove <b class="font-semibold text-ink">{removing ? panelTitle(removing) : ''}</b> from this dashboard? Nothing it shows is changed. The removal is saved with the dashboard.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (removeOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={removePanel}>Remove</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete dashboard">
  <p>Delete the dashboard <b class="font-semibold text-ink">{dash?.title}</b> with its {dash?.panels?.length ?? 0} panel{dash?.panels?.length === 1 ? '' : 's'}? The apps, checks and searches it shows stay as they are.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)} disabled={deleting}>Cancel</button>
    <button type="button" class="btn-danger" onclick={del} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete dashboard'}</button>
  {/snippet}
</Modal>
