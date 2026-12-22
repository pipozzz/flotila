<script>
  // Add or change a dashboard panel: what it shows (kind, then the
  // environment, app, database, chart, check or search of the project) and
  // its size. Choices come from what the project has; the server checks
  // every name again when the dashboard is saved.
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { kinds, kindOf, appCharts, edgeChartKeys, dbCharts, nodeCharts } from '../lib/dashboards.js'

  // panel: the one to change (null: a new one); onsave(panel fields).
  let { open = $bindable(false), project, panel = null, onsave } = $props()

  const blank = () => ({ kind: 'app_metric', title: '', environment: '', app: '', database: '', service: '', chart: '', check: '', search: '', level: '', q: '', w: 6, h: 4, logFrom: 'filters' })
  let f = $state(blank())
  let errors = $state({})
  let checks = $state(null)
  let searches = $state(null)
  let saved = $state(null) // the app's saved charts
  let slos = $state(null)
  let loadErr = $state('')

  const pr = $derived(fleet.projects.find((p) => p.name === project))
  const envs = $derived((pr?.environments ?? []).filter((e) => !/^pr-\d+$/.test(e) && !e.startsWith('br-')))
  const apps = $derived(fleet.apps.filter((a) => a.project === project && a.environment === f.environment).sort((a, b) => a.name.localeCompare(b.name)))
  const dbs = $derived(fleet.dbs.filter((d) => d.project === project && d.environment === f.environment).sort((a, b) => a.name.localeCompare(b.name)))
  const theApp = $derived(apps.find((a) => a.name === f.app))
  const hasWeb = $derived(!!theApp?.domains?.length)
  const sloServices = $derived((slos ?? []).filter((v) => v.environment === f.environment && v.app === `${project}--${f.environment}--${f.app}`))
  const isAdmin = $derived(can.admin())

  // Opening: fill the form from the panel (or the defaults).
  let wasOpen = false
  $effect(() => {
    if (open && !wasOpen) {
      const p = panel
      f = p ? { ...blank(), ...p, title: p.title ?? '', level: p.log?.level ?? '', q: p.log?.q ?? '', logFrom: p.search ? 'search' : 'filters',
        environment: p.environment ?? '', app: p.app ?? '', database: p.database ?? '', service: p.service ?? '', chart: p.chart ?? '', check: p.check ?? '', search: p.search ?? '' }
        : { ...blank(), environment: envs[0] ?? '' }
      errors = {}; loadErr = ''
      setTimeout(() => document.getElementById('dp-kind')?.focus(), 30)
    }
    wasOpen = open
  })
  // Lists the kinds need, read once per opening.
  $effect(() => {
    if (!open) return
    if (f.kind === 'check' && checks === null) api.checks().then((l) => (checks = l.filter((c) => c.project === project))).catch((e) => { checks = []; loadErr = e.message })
    if (f.kind === 'log_count' && searches === null) api.logSearches(project).then((l) => (searches = l.filter((s) => s.shared && s.project === project))).catch((e) => { searches = []; loadErr = e.message })
    if (f.kind === 'slo' && slos === null) api.slos(project).then((r) => (slos = r.services ?? [])).catch((e) => { slos = []; loadErr = e.message })
  })
  $effect(() => {
    const id = f.kind === 'custom_metric' && f.environment && f.app ? `${project}--${f.environment}--${f.app}` : ''
    saved = null
    if (!id || !open) return
    let alive = true
    api.appMetricCharts(id, '1h').then((r) => { if (alive) saved = r.saved ?? [] }).catch((e) => { if (alive) { saved = []; loadErr = e.message } })
    return () => { alive = false }
  })

  function pickKind(k) {
    f.kind = k
    const [w, h] = kindOf(k).size
    if (!panel) { f.w = w; f.h = h }
    f.chart = k === 'app_metric' ? 'cpu' : k === 'db_metric' ? 'cpu' : k === 'node_metric' ? 'node_cpu' : ''
    errors = {}
  }
  $effect(() => { if (open && !f.chart && ['app_metric', 'db_metric', 'node_metric'].includes(f.kind)) f.chart = f.kind === 'node_metric' ? 'node_cpu' : 'cpu' })

  const needs = (k) => ({
    app_metric: ['environment', 'app', 'chart'], db_metric: ['environment', 'database', 'chart'], custom_metric: ['environment', 'app', 'chart'],
    node_metric: ['chart'], check: ['check'], slo: ['environment', 'app', 'service'], log_count: [], usage: [],
  })[k]

  function submit(e) {
    e.preventDefault()
    const errs = {}
    for (const k of needs(f.kind)) if (!f[k]) errs[k] = 'Required.'
    if (f.kind === 'log_count' && f.logFrom === 'search' && !f.search) errs.search = 'Pick a saved search, or count by filters.'
    if (f.kind === 'log_count' && f.logFrom === 'filters' && f.q.length > 200) errs.q = 'At most 200 characters.'
    if (f.title.length > 80) errs.title = 'At most 80 characters.'
    if (f.kind === 'app_metric' && edgeChartKeys.includes(f.chart) && theApp && !hasWeb) errs.chart = 'This app has no web service with a domain: no edge charts.'
    errors = errs
    if (Object.keys(errs).length) return
    const out = { kind: f.kind, ...(f.title.trim() ? { title: f.title.trim() } : {}), w: +f.w, h: +f.h } // no empty title: the saved panel has none
    const take = (...ks) => { for (const k of ks) if (f[k]) out[k] = f[k] }
    switch (f.kind) {
      case 'app_metric': take('environment', 'app', 'service', 'chart'); break
      case 'db_metric': take('environment', 'database', 'chart'); break
      case 'custom_metric': take('environment', 'app', 'chart'); break
      case 'node_metric': take('chart'); break
      case 'check': take('check'); break
      case 'slo': take('environment', 'app', 'service'); break
      case 'usage': take('environment'); break
      case 'log_count':
        if (f.logFrom === 'search') take('search')
        else {
          take('environment')
          if (f.environment) take('app')
          if (f.app) take('service')
          if (f.level || f.q.trim()) out.log = { ...(f.level ? { level: f.level } : {}), ...(f.q.trim() ? { q: f.q.trim() } : {}) }
        }
        break
    }
    onsave(out)
    open = false
  }
  const onEnv = () => { f.app = ''; f.database = ''; f.service = '' }
</script>

<Modal bind:open title={panel ? 'Change panel' : 'Add panel'} wide>
  <form id="dp-form" class="space-y-4" onsubmit={submit} novalidate>
    <Field label="Shows" id="dp-kind" hint={kindOf(f.kind).help}>
      <select id="dp-kind" class="input" value={f.kind} onchange={(e) => pickKind(e.currentTarget.value)}>
        {#each kinds as k (k.key)}
          <option value={k.key} disabled={k.admin && !isAdmin && panel?.kind !== k.key}>{k.label}{k.admin && !isAdmin ? ' (admins)' : ''}</option>
        {/each}
      </select>
    </Field>

    {#if ['app_metric', 'db_metric', 'custom_metric', 'slo', 'usage', 'log_count'].includes(f.kind) && !(f.kind === 'log_count' && f.logFrom === 'search')}
      {#if f.kind === 'log_count'}
        <div class="flex gap-1 rounded-lg border border-line bg-surface-2 p-0.5 text-[12.5px]" role="group" aria-label="Count lines of">
          {#each [['filters', 'Filters'], ['search', 'A saved search']] as [k, l] (k)}
            <button type="button" aria-pressed={f.logFrom === k} onclick={() => (f.logFrom = k)} class="flex-1 rounded-md px-2 py-1 font-medium {f.logFrom === k ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}">{l}</button>
          {/each}
        </div>
      {/if}
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Environment" id="dp-env" error={errors.environment} optional={['usage', 'log_count'].includes(f.kind)}>
          <select id="dp-env" class="input" bind:value={f.environment} onchange={onEnv} aria-invalid={!!errors.environment}>
            {#if ['usage', 'log_count'].includes(f.kind)}<option value="">All environments</option>{/if}
            {#each envs as e (e)}<option value={e}>{e}</option>{/each}
          </select>
        </Field>
        {#if f.kind === 'db_metric'}
          <Field label="Database" id="dp-db" error={errors.database} hint={f.environment && !dbs.length ? 'No databases in this environment.' : ''}>
            <select id="dp-db" class="input" bind:value={f.database} aria-invalid={!!errors.database}>
              <option value="" disabled>Choose…</option>
              {#each dbs as d (d.id)}<option value={d.name}>{d.name} ({d.kind})</option>{/each}
            </select>
          </Field>
        {:else if f.kind !== 'usage' && !(f.kind === 'log_count' && !f.environment)}
          <Field label="App" id="dp-app" error={errors.app} optional={f.kind === 'log_count'} hint={f.environment && !apps.length ? 'No apps in this environment.' : ''}>
            <select id="dp-app" class="input" bind:value={f.app} onchange={() => { f.service = ''; if (f.kind === 'custom_metric') f.chart = '' }} aria-invalid={!!errors.app}>
              <option value="" disabled={f.kind !== 'log_count'}>{f.kind === 'log_count' ? 'All apps' : 'Choose…'}</option>
              {#each apps as a (a.id)}<option value={a.name}>{a.name}</option>{/each}
            </select>
          </Field>
        {/if}
      </div>
    {/if}

    {#if f.kind === 'app_metric'}
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Chart" id="dp-chart" error={errors.chart}>
          <select id="dp-chart" class="input" bind:value={f.chart}>
            {#each appCharts as [k, l] (k)}<option value={k} disabled={theApp && !hasWeb && edgeChartKeys.includes(k)}>{l}{edgeChartKeys.includes(k) ? ' (edge)' : ''}</option>{/each}
          </select>
        </Field>
        <Field label="Service" id="dp-svc" optional hint="Only this service's line.">
          <select id="dp-svc" class="input" bind:value={f.service} disabled={!theApp}>
            <option value="">All services</option>
            {#each theApp?.services ?? [] as s (s.name)}<option value={s.name}>{s.name}</option>{/each}
          </select>
        </Field>
      </div>
    {:else if f.kind === 'db_metric'}
      <Field label="Chart" id="dp-chart" error={errors.chart}>
        <select id="dp-chart" class="input" bind:value={f.chart}>{#each dbCharts as [k, l] (k)}<option value={k}>{l}</option>{/each}</select>
      </Field>
    {:else if f.kind === 'custom_metric'}
      <Field label="Saved chart" id="dp-chart" error={errors.chart} hint={saved && !saved.length ? "This app has no saved charts: add one on its page's Custom metrics." : ''}>
        <select id="dp-chart" class="input" bind:value={f.chart} disabled={!f.app || saved === null} aria-invalid={!!errors.chart}>
          <option value="" disabled>{!f.app ? 'Choose an app first' : saved === null ? 'Loading…' : 'Choose…'}</option>
          {#each saved ?? [] as c (c.id)}<option value={c.id}>{c.title}</option>{/each}
        </select>
      </Field>
    {:else if f.kind === 'node_metric'}
      <Field label="Chart" id="dp-chart" error={errors.chart} hint="Viewers and deployers see that the panel is for admins.">
        <select id="dp-chart" class="input" bind:value={f.chart}>{#each nodeCharts as [k, l] (k)}<option value={k}>{l}</option>{/each}</select>
      </Field>
    {:else if f.kind === 'check'}
      <Field label="Uptime check" id="dp-check" error={errors.check} hint={checks && !checks.length ? 'The project has no uptime checks (Uptime page).' : ''}>
        <select id="dp-check" class="input" bind:value={f.check} disabled={checks === null} aria-invalid={!!errors.check}>
          <option value="" disabled>{checks === null ? 'Loading…' : 'Choose…'}</option>
          {#each checks ?? [] as c (c.id)}<option value={c.name}>{c.name} · {c.target}</option>{/each}
        </select>
      </Field>
    {:else if f.kind === 'slo'}
      <Field label="Service" id="dp-svc" error={errors.service} hint={f.app && slos && !sloServices.length ? 'This app has no service with objectives (slo in its settings).' : ''}>
        <select id="dp-svc" class="input" bind:value={f.service} disabled={!f.app || slos === null} aria-invalid={!!errors.service}>
          <option value="" disabled>{slos === null ? 'Loading…' : 'Choose…'}</option>
          {#each sloServices as v (v.service)}<option value={v.service}>{v.service}</option>{/each}
        </select>
      </Field>
    {:else if f.kind === 'log_count'}
      {#if f.logFrom === 'search'}
        <div class="flex gap-1 rounded-lg border border-line bg-surface-2 p-0.5 text-[12.5px]" role="group" aria-label="Count lines of">
          {#each [['filters', 'Filters'], ['search', 'A saved search']] as [k, l] (k)}
            <button type="button" aria-pressed={f.logFrom === k} onclick={() => (f.logFrom = k)} class="flex-1 rounded-md px-2 py-1 font-medium {f.logFrom === k ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}">{l}</button>
          {/each}
        </div>
        <Field label="Saved search" id="dp-search" error={errors.search} hint={searches && !searches.length ? 'No searches are shared with this project (Logs → Save, shared).' : 'Searches shared with the project.'}>
          <select id="dp-search" class="input" bind:value={f.search} disabled={searches === null} aria-invalid={!!errors.search}>
            <option value="" disabled>{searches === null ? 'Loading…' : 'Choose…'}</option>
            {#each searches ?? [] as s (s.id)}<option value={s.id}>{s.name}</option>{/each}
          </select>
        </Field>
      {:else}
        <div class="grid gap-3 sm:grid-cols-[1fr_2fr]">
          {#if f.app}
            <Field label="Service" id="dp-lsvc" optional>
              <select id="dp-lsvc" class="input" bind:value={f.service}>
                <option value="">All services</option>
                {#each theApp?.services ?? [] as s (s.name)}<option value={s.name}>{s.name}</option>{/each}
              </select>
            </Field>
          {/if}
          <Field label="Level" id="dp-level" optional>
            <select id="dp-level" class="input" bind:value={f.level}>
              <option value="">Any</option><option value="error">Errors</option><option value="warn">Warnings and worse</option><option value="info">Info and worse</option>
            </select>
          </Field>
          <Field label="Text" id="dp-q" optional error={errors.q} hint="Lines containing it, any case.">
            <input id="dp-q" class="input" bind:value={f.q} maxlength="200" placeholder="timeout" autocomplete="off" />
          </Field>
        </div>
      {/if}
    {/if}

    {#if loadErr}<p class="text-[12px] text-bad" role="alert">{loadErr}</p>{/if}

    <div class="grid gap-3 sm:grid-cols-[2fr_1fr_1fr]">
      <Field label="Title" id="dp-title" optional error={errors.title} hint="Empty: named after what it shows.">
        <input id="dp-title" class="input" bind:value={f.title} maxlength="80" autocomplete="off" />
      </Field>
      <Field label="Width" id="dp-w">
        <select id="dp-w" class="input" bind:value={f.w}>
          {#each [[3, 'Quarter'], [4, 'Third'], [6, 'Half'], [8, 'Two thirds'], [12, 'Full']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
          {#if ![3, 4, 6, 8, 12].includes(+f.w)}<option value={f.w}>{f.w} of 12</option>{/if}
        </select>
      </Field>
      <Field label="Height" id="dp-h">
        <select id="dp-h" class="input" bind:value={f.h}>
          {#each [[3, 'Short'], [4, 'Medium'], [6, 'Tall'], [8, 'Taller']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
          {#if ![3, 4, 6, 8].includes(+f.h)}<option value={f.h}>{f.h} rows</option>{/if}
        </select>
      </Field>
    </div>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="dp-form" class="btn-primary"><Icon name={panel ? 'check' : 'plus'} class="size-3.5" />{panel ? 'Apply' : 'Add panel'}</button>
  {/snippet}
</Modal>
