<script>
  // The environment's List view (#752): apps and databases with columns to
  // pick, sorting by any column, grouping by status, environment or a
  // label, all environments of the project at once, a filter and views
  // saved per user (GET/PUT /api/me/prefs "views"). The view is in the
  // address, so a link opens the same list. Apps can be selected for a
  // bulk action (BulkActions.svelte); long lists show 50 rows at a time.
  import { untrack } from 'svelte'
  import Health from './Health.svelte'
  import Pips from './Pips.svelte'
  import Labels from './Labels.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import MoreRows from './MoreRows.svelte'
  import BulkActions from './BulkActions.svelte'
  import { api } from '../lib/api.js'
  import { can, inEnv } from '../lib/data.svelte.js'
  import { href, replaceHash } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { debounced, paged } from '../lib/lists.svelte.js'
  import { pins, saveViews } from '../lib/pins.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { COLUMNS, fromQuery, toQuery, sameView, toSaved, fromSaved, viewId, rowsOf, filterRows, sortRows, groupRows, labelKeys } from '../lib/listviews.js'

  // current: the list's address query now (the environment tabs keep it).
  let { project, env, query = {}, current = $bindable(null) } = $props()

  // The view: from the address (a saved view's ID too), kept there.
  let v = $state(fromQuery(untrack(() => query)))
  let saved = $state(untrack(() => query.saved ?? ''))
  let filter = $state(v.filter)
  $effect(() => {
    // A new address from outside (a link, back/forward): its view.
    const q = query
    untrack(() => { v = fromQuery(q); saved = q.saved ?? ''; filter = v.filter })
  })
  const typed = debounced(() => filter.trim())
  $effect(() => { const f = typed.current; untrack(() => { if (v.filter !== f) v.filter = f }) })
  $effect(() => {
    const q = { view: 'list', ...toQuery(v, saved) }
    current = q
    replaceHash(href.env(project.name, env, q))
  })
  const savedView = $derived(pins.views.find((x) => x.id === saved))
  const changed = $derived(!!savedView && !sameView(fromSaved(savedView), v))

  const shownCols = $derived(COLUMNS.filter((c) => v.columns.includes(c.key)))
  const apps = $derived(v.scope === 'project' ? project.environments.flatMap((e) => inEnv(project.name, e).apps) : inEnv(project.name, env).apps)
  const dbs = $derived(v.scope === 'project' ? project.environments.flatMap((e) => inEnv(project.name, e).dbs) : inEnv(project.name, env).dbs)

  // CPU, memory and cost: read only while such a column shows.
  const needsUsage = $derived(shownCols.some((c) => c.needs === 'usage') || ['cpu', 'memory'].includes(v.sort))
  const needsCosts = $derived(v.columns.includes('cost') || v.sort === 'cost')
  let usage = $state(null), costs = $state(null), currency = $state('EUR'), extraErr = $state('')
  $effect(() => {
    if (!needsUsage) return
    const p = project.name, e = v.scope === 'project' ? '' : env
    let stop = false
    const load = () => api.usage(p, e).then((r) => { if (!stop) { usage = r.rows ?? []; extraErr = r.metrics_error ? 'CPU and memory: ' + r.metrics_error : '' } }).catch((err) => { if (!stop) extraErr = 'CPU and memory: ' + err.message })
    load()
    const t = setInterval(load, 30000)
    return () => { stop = true; clearInterval(t) }
  })
  $effect(() => {
    if (!needsCosts) return
    const p = project.name
    let stop = false
    api.projectCosts(p).then((r) => { if (!stop) { costs = r.items ?? []; currency = r.pricing?.currency ?? 'EUR'; if (!r.pricing) extraErr = 'Cost: no prices set (Project settings → Cost)' } }).catch((err) => { if (!stop) extraErr = 'Cost: ' + err.message })
    return () => { stop = true }
  })
  const money = (x) => { try { return new Intl.NumberFormat(undefined, { style: 'currency', currency, maximumFractionDigits: x >= 100 ? 0 : 2 }).format(x) } catch { return x.toFixed(2) } }
  const mhz = (x) => (x >= 1000 ? `${(x / 1000).toFixed(1)} GHz` : `${x} MHz`)
  const mb = (x) => (x >= 1024 ? `${(x / 1024).toFixed(1)} GB` : `${x} MB`)

  const rows = $derived(sortRows(filterRows(rowsOf(apps, dbs, needsUsage ? usage : null, needsCosts ? costs : null), v.filter), v.sort, v.desc))
  const groups = $derived(groupRows(rows, v.group, project.environments))
  const page = paged()
  $effect(() => { v.filter; v.scope; v.group; v.sort; v.desc; untrack(() => page.reset()) })
  // The groups with only the rows of the current page.
  const visible = $derived.by(() => {
    let left = page.limit
    const out = []
    for (const g of groups) {
      if (left <= 0) break
      out.push({ ...g, total: g.rows.length, rows: g.rows.slice(0, left) })
      left -= g.rows.length
    }
    return out
  })
  const shownCount = $derived(Math.min(page.limit, rows.length))

  // Sorting: a column header's button; again: the other way.
  const numeric = ['instances', 'cpu', 'memory', 'cost', 'deployed']
  function sortBy(key) {
    const k = key === 'name' ? '' : key
    if (v.sort === k) v.desc = !v.desc
    else { v.sort = k; v.desc = numeric.includes(k) }
  }
  const ariaSort = (key) => ((key === 'name' ? '' : key) === v.sort ? (v.desc ? 'descending' : 'ascending') : undefined)

  function toggleCol(key, on) {
    const order = COLUMNS.map((c) => c.key)
    v.columns = order.filter((k) => (k === key ? on : v.columns.includes(k)))
  }

  // Bulk selection: apps the user may deploy among the filtered rows.
  let picked = $state({})
  const deployable = $derived(rows.filter((r) => r.kind === 'app' && can.deploy(r.id)).map((r) => r.app))
  const selected = $derived(deployable.filter((a) => picked[a.id]))
  $effect(() => { project.name; env; v.scope; untrack(() => (picked = {})) })
  const allPicked = $derived(deployable.length > 0 && selected.length === deployable.length)
  function pickAll(on) { picked = on ? Object.fromEntries(deployable.map((a) => [a.id, true])) : {} }

  // Group options: status, environment, each label key of the apps.
  const keys = $derived(labelKeys(apps))
  const groupOpts = $derived([['', 'No grouping'], ['status', 'Status'], ['environment', 'Environment'], ...keys.map((k) => [`label:${k}`, `Label ${k}`]),
    ...(v.group.startsWith('label:') && !keys.includes(v.group.slice(6)) ? [[v.group, `Label ${v.group.slice(6)}`]] : [])])

  // Saved views.
  function openSaved(id) {
    if (!id) { saved = ''; v = fromQuery({}); filter = ''; return }
    const s = pins.views.find((x) => x.id === id)
    if (!s) return
    saved = id
    v = fromSaved(s)
    filter = v.filter
  }
  let saveOpen = $state(false), name = $state(''), asNew = $state(true), busy = $state(false), nameErr = $state('')
  function startSave() {
    asNew = !savedView
    name = savedView?.name ?? ''
    nameErr = ''
    saveOpen = true
  }
  async function save(e) {
    e?.preventDefault()
    const n = name.trim()
    if (!n) { nameErr = 'Give the view a name.'; return }
    if (pins.views.some((x) => x.name.toLowerCase() === n.toLowerCase() && (asNew || x.id !== saved))) { nameErr = 'You have a view of that name.'; return }
    busy = true
    let id = asNew ? '' : saved
    const ok = await saveViews((cur) => {
      if (!id) id = viewId(n, cur.map((x) => x.id))
      const next = toSaved(v, id, n)
      return cur.some((x) => x.id === id) ? cur.map((x) => (x.id === id ? next : x)) : [...cur, next]
    })
    busy = false
    if (ok) { saved = id; saveOpen = false; toast(`Saved the view ${n}`) }
  }
  let delOpen = $state(false)
  async function del() {
    const s = savedView
    if (!s) return
    busy = true
    const ok = await saveViews((cur) => cur.filter((x) => x.id !== s.id))
    busy = false
    if (ok) { delOpen = false; saved = ''; toast(`Deleted the view ${s.name}`) }
  }

  // The Columns panel closes on a click outside it.
  let colsBox = $state()
  $effect(() => {
    const off = (e) => { if (colsBox?.open && !colsBox.contains(e.target)) colsBox.open = false }
    document.addEventListener('click', off)
    return () => document.removeEventListener('click', off)
  })

  const ctl = 'h-8 rounded-lg border border-line bg-surface px-2 text-[13px]'
</script>

<div role="tabpanel" aria-label="List of environment {env}" class="mt-6">
  <div class="flex flex-wrap items-center gap-2" role="toolbar" aria-label="List view">
    <label class="sr-only" for="al-filter">Filter the list</label>
    <span class="relative">
      <Icon name="search" class="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-faint" />
      <input id="al-filter" type="search" title="Words in the name, domain, image, environment or a label (tier=web)" class="{ctl} w-48 pl-7" placeholder="Filter apps" bind:value={filter} maxlength="100" />
    </span>
    <div class="inline-flex rounded-lg border border-line bg-surface p-0.5" role="group" aria-label="Scope">
      {#each [['', env], ['project', 'All environments']] as [s, l]}
        <button type="button" aria-pressed={v.scope === s} onclick={() => (v.scope = s)}
          class="inline-flex h-7 items-center rounded-md px-2.5 text-[12.5px] font-medium {v.scope === s ? 'bg-surface-3 text-ink' : 'text-muted hover:text-ink'}">{l}</button>
      {/each}
    </div>
    <label class="sr-only" for="al-group">Group by</label>
    <select id="al-group" class={ctl} value={v.group} onchange={(e) => (v.group = e.currentTarget.value)}>
      {#each groupOpts as [g, l] (g)}<option value={g}>{g ? `Group: ${l}` : l}</option>{/each}
    </select>
    <details class="relative" bind:this={colsBox} onkeydown={(e) => { if (e.key === 'Escape' && colsBox.open) { colsBox.open = false; colsBox.querySelector('summary')?.focus() } }}>
      <summary class="btn-ghost h-8 cursor-pointer list-none text-[13px] [&::-webkit-details-marker]:hidden"><Icon name="eye" class="size-3.5" />Columns</summary>
      <fieldset class="absolute left-0 z-20 mt-1 grid w-56 md:max-lg:left-auto md:max-lg:right-0 max-sm:fixed max-sm:inset-x-4 max-sm:w-auto gap-1 rounded-lg border border-line bg-surface p-2 shadow-lg">
        <legend class="sr-only">Columns to show</legend>
        {#each COLUMNS as c (c.key)}
          <label class="flex items-center gap-2 rounded px-1.5 py-1 text-[13px] hover:bg-surface-2" title={c.title}>
            <input type="checkbox" class="accent-[var(--accent)]" checked={v.columns.includes(c.key)} onchange={(e) => toggleCol(c.key, e.currentTarget.checked)} />{c.label}
          </label>
        {/each}
      </fieldset>
    </details>
    <span class="ml-auto inline-flex flex-wrap items-center gap-2">
      <label class="sr-only" for="al-view">Saved view</label>
      <select id="al-view" class={ctl} value={saved} onchange={(e) => openSaved(e.currentTarget.value)}>
        <option value="">Default view</option>
        {#each pins.views as s (s.id)}<option value={s.id}>{s.name}{s.id === saved && changed ? ' (changed)' : ''}</option>{/each}
      </select>
      <button type="button" class="btn-ghost h-8 text-[13px]" onclick={startSave}><Icon name="plus" class="size-3.5" />{savedView ? (changed ? 'Save changes…' : 'Save as…') : 'Save view…'}</button>
      {#if savedView}<button type="button" class="btn-ghost h-8 text-[13px]" aria-label="Delete the view {savedView.name}" title="Delete this saved view" onclick={() => (delOpen = true)}><Icon name="x" class="size-3.5" /></button>{/if}
    </span>
  </div>
  {#if extraErr}<p class="mt-2 text-[12.5px] text-warn">{extraErr}</p>{/if}

  <div class="card mt-3 overflow-x-auto">
    <table class="stack-sm w-full text-[13px]">
      <thead class="border-b border-line text-left">
        <tr class="[&>th]:label [&>th]:px-4 [&>th]:py-2.5 [&>th]:font-medium">
          <th scope="col" class="w-8 !pr-0">{#if deployable.length}<input type="checkbox" class="accent-[var(--accent)]" aria-label="Select every app" checked={allPicked} indeterminate={selected.length > 0 && !allPicked} onchange={(e) => pickAll(e.currentTarget.checked)} />{/if}</th>
          {#each [{ key: 'name', label: 'Name' }, ...shownCols] as c (c.key)}
            <th scope="col" aria-sort={ariaSort(c.key)} title={c.title}>
              <button type="button" class="inline-flex items-center gap-1 whitespace-nowrap uppercase hover:text-ink {ariaSort(c.key) ? 'text-ink' : ''}" onclick={() => sortBy(c.key)}>
                {c.label}{#if ariaSort(c.key)}<span aria-hidden="true">{v.desc ? '↓' : '↑'}</span>{/if}
              </button>
            </th>
          {/each}
        </tr>
      </thead>
      {#each visible as g (g.key)}
        <tbody class="divide-y divide-line border-b border-line last:border-b-0">
          {#if v.group}
            <tr class="bg-surface-2/60"><th scope="colgroup" colspan={shownCols.length + 2} class="px-4 py-2 text-left text-[12.5px] font-semibold">
              {#if v.group === 'status'}<Health health={g.key} />{:else}{g.label}{/if}<span class="ml-2 font-normal text-faint tabular-nums">{g.total}</span>
            </th></tr>
          {/if}
          {#each g.rows as r (r.id)}
            <tr class="hover:bg-surface-2/60 {picked[r.id] ? 'bg-accent/[.05]' : ''}">
              <td class="w-8 py-3 pl-4 pr-0">{#if r.kind === 'app' && can.deploy(r.id)}<input type="checkbox" class="accent-[var(--accent)]" aria-label="Select {r.name}{v.scope ? ` in ${r.environment}` : ''}" bind:checked={picked[r.id]} />{/if}</td>
              <th scope="row" class="px-4 py-3 text-left font-medium">
                <a href={r.kind === 'app' ? href.app(r.id) : href.db(r.id)} class="hover:text-accent">{r.name}</a>{#if v.scope && !v.columns.includes('environment')}<span class="ml-1.5 text-[12px] font-normal text-faint">{r.environment}</span>{/if}{#if !v.columns.includes('labels')}<Labels labels={r.labels} max={4} class="ml-2 align-middle" />{/if}
              </th>
              {#each shownCols as c (c.key)}
                {#if c.key === 'type'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3 text-muted">{r.type}</td>
                {:else if c.key === 'status'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3"><Health health={r.health} /></td>
                {:else if c.key === 'instances'}<td data-label={c.label} class="px-4 py-3"><Pips running={r.running} count={r.count} /></td>
                {:else if c.key === 'domains'}<td data-label={c.label} class="px-4 py-3 text-muted {r.kind === 'db' ? 'mono' : ''}">{r.domains.join(', ') || '—'}</td>
                {:else if c.key === 'labels'}<td data-label={c.label} class="px-4 py-3">{#if Object.keys(r.labels).length}<Labels labels={r.labels} />{:else}<span class="text-faint">—</span>{/if}</td>
                {:else if c.key === 'image'}<td data-label={c.label} class="mono max-w-72 truncate px-4 py-3 text-[12px] text-muted" title={r.image}>{r.image || '—'}</td>
                {:else if c.key === 'cpu'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3 tabular-nums text-muted">{#if r.use}{r.use.cpu != null ? mhz(r.use.cpu) : '—'} <span class="text-faint">/ {mhz(r.use.cpuRes)}</span>{:else}—{/if}</td>
                {:else if c.key === 'memory'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3 tabular-nums text-muted">{#if r.use}{r.use.mem != null ? mb(r.use.mem) : '—'} <span class="text-faint">/ {mb(r.use.memRes)}</span>{:else}—{/if}</td>
                {:else if c.key === 'cost'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3 tabular-nums text-muted">{r.cost != null ? money(r.cost) : '—'}</td>
                {:else if c.key === 'deployed'}<td data-label={c.label} class="whitespace-nowrap px-4 py-3 text-muted">{#if r.deployed}<time datetime={r.deployed} title={new Date(r.deployed).toLocaleString()}>{ago(r.deployed)}</time>{:else}—{/if}</td>
                {:else if c.key === 'environment'}<td data-label={c.label} class="px-4 py-3 text-muted">{r.environment}</td>
                {/if}
              {/each}
            </tr>
          {/each}
        </tbody>
      {:else}
        <tbody><tr><td colspan={shownCols.length + 2} class="px-4 py-8 text-center text-muted">{v.filter ? `Nothing matches “${v.filter}”.` : 'No apps or databases here.'}</td></tr></tbody>
      {/each}
    </table>
    <MoreRows shown={shownCount} total={rows.length} what="rows" onmore={page.more} onall={() => page.all(rows.length)} />
  </div>
  <BulkActions apps={selected} onclear={() => (picked = {})} />
</div>

<Modal bind:open={saveOpen} title={savedView && !asNew ? `Save changes to ${savedView.name}` : 'Save this view'}>
  <form id="al-save" class="grid gap-4" onsubmit={save}>
    {#if savedView}
      <div class="flex gap-4 text-[13px]" role="radiogroup" aria-label="Save as">
        <label class="flex items-center gap-1.5"><input type="radio" name="al-as" class="accent-[var(--accent)]" checked={!asNew} onchange={() => { asNew = false; name = savedView.name }} />Update {savedView.name}</label>
        <label class="flex items-center gap-1.5"><input type="radio" name="al-as" class="accent-[var(--accent)]" checked={asNew} onchange={() => { asNew = true; name = '' }} />A new view</label>
      </div>
    {/if}
    <Field label="Name" id="al-name" error={nameErr} hint={pins.available ? 'Saved to your account: it opens on any environment’s list, in any browser.' : 'Saved in this browser (no user account).'}>
      <input id="al-name" class="input" bind:value={name} maxlength="60" placeholder="By cost" />
    </Field>
    <p class="text-[12.5px] text-muted">Columns: {['Name', ...shownCols.map((c) => c.label)].join(', ')}; sorted by {v.sort ? COLUMNS.find((c) => c.key === v.sort)?.label : 'name'}{v.desc ? ' (descending)' : ''}{v.group ? `; grouped by ${groupOpts.find(([g]) => g === v.group)?.[1].toLowerCase() ?? v.group}` : ''}{v.scope ? '; all environments' : ''}{v.filter ? `; filter “${v.filter}”` : ''}.</p>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (saveOpen = false)}>Cancel</button>
    <button type="submit" form="al-save" class="btn" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete the view {savedView?.name ?? ''}?">
  <p>Only the saved view goes; the list goes back to the default view.</p>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy} onclick={del}>Delete</button>
  {/snippet}
</Modal>
