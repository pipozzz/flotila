<script>
  import { plural } from '../lib/plural.js'
  // Alert rules (admin): what is firing, the rules with their thresholds,
  // scope and channels, silences, and the history of fired/resolved alerts.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import ShowAsCode from './ShowAsCode.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import RunbookLink from './RunbookLink.svelte'
  import { runbookError } from '../lib/runbooks.js'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { channels = [] } = $props() // channel names, for the rule form

  let a = $state(null)
  // Escalation policies (on-call) a rule can page with.
  let policies = $state([])
  api.oncallPolicies().then((p) => (policies = p)).catch(() => {})
  let hist = $state([])
  let error = $state('')
  async function load() {
    try {
      ;[a, hist] = await Promise.all([api.alerts(), api.alertHistory()])
      error = ''
    } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => !document.hidden && load(), 20000)
    return () => clearInterval(t)
  })

  const kind = (k) => a?.kinds.find((x) => x.kind === k) ?? { kind: k, title: k }
  const unitLabel = { percent: '%', ms: 'ms', s: 's', count: 'times', burn: '× budget', GB: 'GB' }
  const threshold = (r) => (r.metric ? `${r.metric.below ? '<' : '≥'} ${r.threshold}` : kind(r.kind).unit ? `≥ ${r.threshold}${unitLabel[kind(r.kind).unit] === '%' ? '%' : ' ' + unitLabel[kind(r.kind).unit]}${r.growth ? ' a day' : ''}` : '')
  // Built-in rules nobody changed are folded: the table shows yours.
  let showBuiltin = $state(false)
  const untouched = (r) => r.builtin && !r.modified && !r.disabled && !silenceOf(r.name)
  const own = $derived((a?.rules ?? []).filter((r) => !untouched(r)))
  const rules = $derived(showBuiltin ? [...own, ...a.rules.filter(untouched)] : own)
  const dur = (s) => (!s ? 'at once' : s % 3600 === 0 ? `${s / 3600} h` : s % 60 === 0 ? `${s / 60} min` : `${s} s`)
  const scope = (r) => [r.project, r.environment, r.app, r.log?.service ?? r.metric?.service].filter(Boolean).join(' / ') || (kind(r.kind).scoped ? 'everything' : 'all nodes')
  // A log rule's lines, e.g. "“timeout” · error+ · 5 min".
  const logDesc = (l) => [l.text ? `“${l.text}”` : '', l.level ? `${l.level}+` : '', `in ${dur(l.window_seconds)}`].filter(Boolean).join(' · ')
  // A metric rule's query, e.g. "rate of jobs_failed_total {queue=mail} · 5 min".
  const metricDesc = (m) => [`${m.func === 'histogram_quantile' ? `p${m.quantile * 100} of ${m.metric.replace(/_bucket$/, '')}` : `${m.func} of ${m.metric}`}${Object.keys(m.labels ?? {}).length ? ` {${Object.entries(m.labels).map(([k, v]) => `${k}=${v}`).join(', ')}}` : ''}${m.by ? ` by ${m.by}` : ''}`,
    `over ${dur(m.window_seconds || 300)}`].join(' · ')
  // "a=1, b=2" as labels.
  const parseLabels = (t) => Object.fromEntries(t.split(',').map((x) => x.trim()).filter(Boolean).map((x) => { const i = x.indexOf('='); return i < 0 ? [x, ''] : [x.slice(0, i).trim(), x.slice(i + 1).trim()] }))
  const show = (name) => (name ?? '').replace(/--/g, '/')
  const until = (t) => new Date(t).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  const silenceOf = (rule, key) => a?.silences.find((m) => (key ? m.key === key : m.rule === rule))

  // ---- silences ----
  let busy = $state('')
  async function mute(body, label) {
    busy = label
    try { await api.addSilence(body); toast(`Muted ${label}`); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function unmute(m) {
    busy = m.id
    try { await api.deleteSilence(m.id); toast('Silence ended'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const muteFor = [[60, '1 h'], [240, '4 h'], [1440, '1 day'], [10080, '7 days']]
  let muteOpen = $state(false)
  let muteOf = $state(null) // {rule} | {key, label}
  let muteMin = $state(60)
  let muteWhy = $state('')
  function askMute(target) { muteOf = target; muteMin = 60; muteWhy = ''; muteOpen = true }
  function doMute() {
    muteOpen = false
    mute({ ...(muteOf.key ? { key: muteOf.key } : { rule: muteOf.rule }), minutes: +muteMin, reason: muteWhy.trim() }, muteOf.label)
  }

  // ---- rule form ----
  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const nameRe = /^[a-z][a-z0-9_-]{0,39}$/
  const edKind = $derived(ed ? kind(ed.kind) : null)
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && !nameRe.test(ed.name) ? { name: 'Lowercase letters, digits, dashes and underscores; starts with a letter.' } : {}),
    ...(ed.isNew && a?.rules.some((r) => r.name === ed.name) ? { name: 'A rule with this name exists.' } : {}),
    ...(edKind?.unit && ed.kind !== 'metric' && !(+ed.threshold > 0) ? { threshold: 'Above 0.' } : {}),
    ...(ed.kind === 'metric' && (ed.threshold === '' || !Number.isFinite(+ed.threshold)) ? { threshold: 'A number.' } : {}),
    ...(ed.kind === 'metric' && !/^[a-zA-Z_:][a-zA-Z0-9_:]*$/.test(ed.mx.metric) ? { mxMetric: 'A metric name, e.g. jobs_failed_total.' } : {}),
    ...(ed.kind === 'metric' && (!ed.project || !ed.environment || !ed.app) ? { project: 'A metric rule reads one app: pick its project, environment and app.' } : {}),
    ...(ed.kind === 'metric' && ed.mx.window !== '' && !(+ed.mx.window >= 1 && +ed.mx.window <= 1440) ? { mxWindow: '1 to 1440 minutes.' } : {}),
    ...(ed.kind === 'metric' && Object.keys(parseLabels(ed.mx.labels)).some((k) => !/^[a-zA-Z_][a-zA-Z0-9_]*$/.test(k) || k.startsWith('__') || k.startsWith('flotila_')) ? { mxLabels: 'name=value, separated by commas (not flotila_* or __*).' } : {}),
    ...(ed.kind === 'metric' && ed.isNew && ed.name === 'metric' ? { name: 'Pick a name of its own.' } : {}),
    ...(edKind?.unit === 'percent' && +ed.threshold > 100 ? { threshold: 'At most 100%.' } : {}),
    ...(!(+ed.minutes >= 0 && +ed.minutes <= 1440) ? { minutes: '0 to 1440 minutes.' } : {}),
    ...((ed.environment || ed.app) && !ed.project ? { project: 'An environment or app needs its project.' } : {}),
    ...(runbookError(ed.runbook, edKind?.scoped) ? { runbook: runbookError(ed.runbook, edKind?.scoped) } : {}),
    ...(ed.kind === 'log_match' && !ed.logText.trim() && !ed.logLevel ? { log: 'A text or a level: otherwise every line counts.' } : {}),
    ...(ed.kind === 'log_match' && !(+ed.logWindow >= 1 && +ed.logWindow <= 1440) ? { logWindow: '1 to 1440 minutes.' } : {}),
    ...(ed.kind === 'log_match' && ed.logService && !ed.app ? { logService: 'A service needs the app.' } : {}),
    ...(ed.kind === 'log_match' && ed.isNew && ed.name === 'log_match' ? { name: 'Pick a name of its own.' } : {}),
  })
  function openNew() {
    const k = a.kinds.find((x) => x.kind === 'memory_high') ?? a.kinds[0]
    ed = { isNew: true, builtin: false, name: '', kind: k.kind, threshold: k.default_threshold ?? '', minutes: k.default_for_seconds / 60, enabled: true, project: '', environment: '', app: '', channels: [], logText: '', logLevel: '', logService: '', logWindow: 5, escalation: '', growth: false, runbook: '', mx: metricForm(null) }
    tried = false; open = true
  }
  function openEdit(r) {
    ed = { isNew: false, builtin: r.builtin, name: r.name, kind: r.kind, threshold: r.threshold ?? '', minutes: r.for_seconds / 60, enabled: !r.disabled,
      project: r.project ?? '', environment: r.environment ?? '', app: r.app ?? '', channels: [...(r.channels ?? [])],
      logText: r.log?.text ?? '', logLevel: r.log?.level ?? '', logService: r.log?.service ?? '', logWindow: (r.log?.window_seconds ?? 300) / 60, escalation: r.escalation ?? '', growth: !!r.growth, runbook: r.runbook ?? '', runbookDefault: r.runbook_default ?? '', mx: metricForm(r.metric) }
    tried = false; open = true
  }
  function metricForm(m) {
    return { metric: m?.metric ?? '', func: m?.func ?? 'rate', quantile: m?.quantile ?? 0.95, window: m?.window_seconds ? String(m.window_seconds / 60) : '',
      service: m?.service ?? '', by: m?.by ?? '', labels: Object.entries(m?.labels ?? {}).map(([k, v]) => `${k}=${v}`).join(', '), below: !!m?.below }
  }
  function pickKind(k) {
    const d = kind(k)
    ed.kind = k; ed.threshold = d.default_threshold ?? ''; ed.minutes = d.default_for_seconds / 60
    if (!d.scoped) { ed.project = ''; ed.environment = ''; ed.app = '' }
  }
  // A rule's runbook in the table: notes as written, a URL by its host.
  const rbShort = (v) => { if (v.startsWith('notes')) return v; try { return new URL(v).host } catch { return v } }
  const toggleChan = (c) => (ed.channels = ed.channels.includes(c) ? ed.channels.filter((x) => x !== c) : [...ed.channels, c])
  function ruleBody() {
    const body = { kind: ed.kind, for_seconds: Math.round(+ed.minutes * 60), disabled: !ed.enabled, channels: ed.channels, escalation: ed.escalation, runbook: ed.runbook.trim() }
    if (edKind.unit) body.threshold = +ed.threshold
    if (ed.kind === 'metric') {
      const m = ed.mx, labels = parseLabels(m.labels)
      body.metric = { metric: m.metric.trim(), func: m.func, ...(m.func === 'histogram_quantile' ? { quantile: +m.quantile } : {}),
        ...(m.window !== '' ? { window_seconds: Math.round(+m.window * 60) } : {}), ...(m.service.trim() ? { service: m.service.trim() } : {}),
        ...(m.by.trim() ? { by: m.by.trim() } : {}), ...(Object.keys(labels).length ? { labels } : {}), ...(m.below ? { below: true } : {}) }
    }
    if (edKind.scoped) Object.assign(body, { project: ed.project, environment: ed.environment, app: ed.app })
    if (ed.kind === 'volume_high' && ed.growth) body.growth = true
    if (ed.kind === 'log_match') body.log = { text: ed.logText.trim(), level: ed.logLevel, service: ed.logService.trim(), window_seconds: Math.round(+ed.logWindow * 60) }
    return body
  }
  async function save(ev) {
    ev?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = ruleBody()
    try {
      await api.putAlertRule(ed.name, body)
      toast(ed.isNew ? `Rule ${ed.name} added` : `Saved ${ed.name}`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    delOpen = false
    try { await api.deleteAlertRule(del.name); toast(del.builtin ? `${del.name} back to its defaults` : `Deleted ${del.name}`); await load() }
    catch (e) { toast(e.message, 'bad') }
  }
  const projectNames = $derived(fleet.projects.map((p) => p.name))
  const envNames = $derived(fleet.projects.find((p) => p.name === ed?.project)?.environments?.map((e) => e.name ?? e) ?? [])
</script>

<section class="mt-10" aria-labelledby="h-alerts">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-alerts" class="text-[18px] font-semibold tracking-tight">Alerts</h2>
      <p class="mt-1 text-[13px] text-muted">Conditions sent once they last their time, and again when they clear: to the channels subscribed to the alert, or to the channels a rule names.</p>
    </div>
    <button type="button" class="btn-outline" onclick={openNew} disabled={!a}><Icon name="plus" class="size-3.5" />Add rule</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}

  {#if a}
    <!-- Firing -->
    <div class="mt-4 card overflow-hidden">
      <h3 class="border-b border-line px-5 py-3 text-[14px] font-semibold">Firing <span class="ml-1 font-normal text-faint">{a.firing.length}</span>
        {#if a.pending.length}<span class="ml-2 text-[12px] font-normal text-faint">· {a.pending.length} pending</span>{/if}</h3>
      {#each a.firing as f (f.key)}
        {@const m = silenceOf(null, f.key) ?? silenceOf(f.rule)}
        <div class="flex flex-wrap items-start gap-x-4 gap-y-2 border-b border-line px-5 py-3 last:border-0">
          <span class="mt-0.5 inline-flex items-center gap-1.5 rounded-md bg-warn/10 px-1.5 py-0.5 text-[11.5px] font-medium text-warn"><Icon name="alert" class="size-3" />{kind(f.kind).title}</span>
          <div class="min-w-0 flex-1 basis-64">
            <p class="text-[13.5px] font-medium">{show(f.name)} <span class="ml-1 text-[12px] font-normal text-faint">since {ago(f.since)} · rule {f.rule}</span></p>
            <p class="mt-0.5 text-[12.5px] text-muted">{f.detail}</p>
            {#if f.runbook}<RunbookLink href={f.runbook} class="mt-1 text-[12.5px]" />{/if}
          </div>
          {#if m}
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => unmute(m)} disabled={busy === m.id}>Muted until {until(m.until)} · Unmute</button>
          {:else}
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askMute({ key: f.key, label: `${kind(f.kind).title} of ${show(f.name)}` })}><Icon name="pause" class="size-3.5" />Mute</button>
          {/if}
        </div>
      {:else}
        <p class="flex items-center gap-2 px-5 py-4 text-[13px] text-muted"><Icon name="check" class="size-4 text-ok" />Nothing is firing.</p>
      {/each}
    </div>

    <!-- Rules -->
    <div class="mt-4 card overflow-x-auto">
      <h3 class="border-b border-line px-5 py-3 text-[14px] font-semibold">Rules</h3>
      <table class="w-full text-left text-[13px] {rules.length ? '' : 'hidden'}">
        <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-5 py-2.5 font-medium">Rule</th><th class="px-5 py-2.5 font-medium">When</th><th class="px-5 py-2.5 font-medium">Scope</th><th class="px-5 py-2.5 font-medium">Sent to</th><th class="px-5 py-2.5"><span class="sr-only">Actions</span></th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each rules as r (r.name)}
            {@const m = silenceOf(r.name)}
            <tr class="align-top {r.disabled ? 'opacity-60' : ''}">
              <td class="px-5 py-3">
                <p class="mono font-medium">{r.name}</p>
                <p class="mt-0.5 text-[12px] text-faint">{kind(r.kind).title}{r.builtin ? (r.modified ? ' · built-in, changed' : ' · built-in') : ''}{r.disabled ? ' · off' : ''}{m ? ` · muted until ${until(m.until)}` : ''}</p>
              </td>
              <td class="px-5 py-3 text-muted">{threshold(r)} <span class="text-faint">{r.log ? logDesc(r.log) : r.metric ? metricDesc(r.metric) : r.for_seconds ? `for ${dur(r.for_seconds)}` : 'at once'}</span></td>
              <td class="px-5 py-3 text-muted">{scope(r)}</td>
              <td class="px-5 py-3 text-muted">{r.channels?.length ? r.channels.join(', ') : 'subscribed channels'}{#if r.escalation}<span class="mt-0.5 block text-[12px] text-faint"><Icon name="bell" class="mr-1 inline size-3" />pages {r.escalation.replace('--', '/')}</span>{/if}
                {#if r.runbook}<span class="mt-0.5 block text-[12px] text-faint" title={r.runbook}>runbook: {rbShort(r.runbook)}</span>{/if}</td>
              <td class="whitespace-nowrap px-5 py-2 text-right">
                {#if m}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => unmute(m)} disabled={busy === m.id}>Unmute</button>
                {:else if !r.disabled}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askMute({ rule: r.name, label: `rule ${r.name}` })}><Icon name="pause" class="size-3.5" />Mute</button>
                {/if}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(r)}><Icon name="settings" class="size-3.5" />Edit</button>
                {#if !r.builtin || r.modified}
                  <button type="button" class="btn-ghost h-8 text-[12.5px] text-faint hover:text-bad" onclick={() => { del = r; delOpen = true }}>{r.builtin ? 'Reset' : 'Delete'}</button>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
      {#if a.rules.length > own.length}
        <button type="button" class="flex w-full items-center gap-1.5 border-t border-line px-5 py-3 text-left text-[12.5px] font-medium text-muted hover:text-ink" aria-expanded={showBuiltin} onclick={() => (showBuiltin = !showBuiltin)}>
          <Icon name={showBuiltin ? 'down' : 'chevron'} class="size-3.5" />{plural(a.rules.length - own.length, 'built-in rule')} with the default settings
        </button>
      {/if}
    </div>

    <!-- History -->
    <details class="mt-4 card overflow-hidden">
      <summary class="cursor-pointer px-5 py-3 text-[14px] font-semibold">History <span class="ml-1 font-normal text-faint">last {hist.length}</span></summary>
      <ul class="divide-y divide-line border-t border-line">
        {#each hist as h, i (i)}
          <li class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 px-5 py-2 text-[12.5px]">
            <span class="w-28 shrink-0 text-faint tabular-nums" title={new Date(h.time).toLocaleString()}>{ago(h.time)}</span>
            <span class="inline-flex w-20 items-center gap-1 font-medium {h.resolved ? 'text-ok' : 'text-warn'}"><Icon name={h.resolved ? 'check' : 'alert'} class="size-3" />{h.resolved ? 'Resolved' : 'Fired'}</span>
            <span class="font-medium">{kind(h.kind).title}</span>
            <span class="mono text-muted">{show(h.name)}</span>
            {#if h.silenced}<span class="rounded bg-surface-2 px-1.5 text-[11px] text-faint">muted</span>{/if}
            <span class="basis-full pl-[calc(7rem+0.75rem)] text-faint">{h.detail}</span>
          </li>
        {:else}
          <li class="px-5 py-4 text-[13px] text-faint">No alert has fired yet.</li>
        {/each}
      </ul>
    </details>
  {:else if !error}
    <div class="mt-4 card h-32 animate-pulse"></div>
  {/if}
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add alert rule' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="rule-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="r-name" error={tried ? errs.name : ''} hint="e.g. shop-memory">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="r-name" class="input mono" bind:value={ed.name} autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Alert</p>
          <div class="flex flex-wrap gap-2" role="radiogroup" aria-label="Alert kind">
            {#each a.kinds as k (k.kind)}
              <button type="button" role="radio" aria-checked={ed.kind === k.kind} disabled={!ed.isNew} onclick={() => pickKind(k.kind)}
                class="rounded-full border px-3 py-1.5 text-[12.5px] disabled:cursor-not-allowed {ed.kind === k.kind ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'} {!ed.isNew && ed.kind !== k.kind ? 'opacity-50' : ''}">{k.title}</button>
            {/each}
          </div>
          <p class="mt-1.5 text-[12px] text-faint">{edKind.help}{edKind.metrics ? ' Needs the Prometheus of app autoscaling.' : ''}</p>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          {#if edKind.unit}
            <Field label="Threshold ({ed.kind === 'metric' ? 'the metric\'s unit' : ed.kind === 'log_match' ? 'lines' : ed.kind === 'check_down' ? 'failed runs' : ed.kind === 'volume_high' && ed.growth ? 'GB a day' : edKind.unit === 'count' ? 'crashes' : edKind.unit === 's' ? 'seconds' : edKind.unit})" id="r-th" error={tried ? errs.threshold : ''}>
              <input id="r-th" class="input mono" type="number" min={ed.kind === 'metric' ? undefined : 0} step="any" bind:value={ed.threshold} aria-invalid={tried && !!errs.threshold} />
            </Field>
          {/if}
          <Field label="For (minutes)" id="r-for" error={tried ? errs.minutes : ''} hint="How long it must last before it is sent; 0 = at once.">
            <input id="r-for" class="input mono" type="number" min="0" step="1" bind:value={ed.minutes} aria-invalid={tried && !!errs.minutes} />
          </Field>
        </div>
        {#if edKind.scoped}
          <div class="grid gap-4 sm:grid-cols-3">
            <Field label="Project" id="r-proj" optional error={tried ? errs.project : ''} hint="Empty = every project.">
              <select id="r-proj" class="input" bind:value={ed.project} onchange={() => { ed.environment = ''; ed.app = '' }}>
                <option value="">All projects</option>
                {#each projectNames as p (p)}<option value={p}>{p}</option>{/each}
              </select>
            </Field>
            <Field label="Environment" id="r-env" optional>
              <select id="r-env" class="input" bind:value={ed.environment} disabled={!ed.project}>
                <option value="">All</option>
                {#each envNames as e (e)}<option value={e}>{e}</option>{/each}
              </select>
            </Field>
            <Field label="App or database" id="r-app" optional hint="Its name, e.g. web.">
              <input id="r-app" class="input mono" bind:value={ed.app} disabled={!ed.project} placeholder="all" />
            </Field>
          </div>
        {/if}
        {#if ed.kind === 'volume_high'}
          <label class="flex items-center gap-2 text-[13px]">
            <input type="checkbox" bind:checked={ed.growth} disabled={ed.builtin} />
            Growth: the threshold is what a volume grows by a day, not its size
          </label>
        {/if}
        {#if ed.kind === 'metric'}
          <fieldset class="grid gap-4 rounded-xl border border-line p-4">
            <legend class="px-1 text-[13px] font-medium">Metric of the app</legend>
            <p class="-mt-1 text-[12px] text-faint">From the app's own metrics endpoint (a service's Prometheus metrics). The query only reads the app picked below.</p>
            <div class="grid gap-4 sm:grid-cols-2">
              <Field label="Metric" id="r-mm" error={tried ? errs.mxMetric : ''} hint="As the app exposes it, e.g. jobs_failed_total.">
                <input id="r-mm" class="input mono" bind:value={ed.mx.metric} autocomplete="off" />
              </Field>
              <Field label="Function" id="r-mf">
                <select id="r-mf" class="input" bind:value={ed.mx.func}>
                  <option value="rate">rate (per second)</option><option value="avg">avg</option><option value="sum">sum</option>
                  <option value="max">max</option><option value="min">min</option><option value="histogram_quantile">quantile (histogram)</option>
                </select>
              </Field>
              {#if ed.mx.func === 'histogram_quantile'}
                <Field label="Quantile" id="r-mq">
                  <select id="r-mq" class="input" bind:value={ed.mx.quantile}>{#each [0.5, 0.9, 0.95, 0.99] as q (q)}<option value={q}>p{q * 100}</option>{/each}</select>
                </Field>
              {/if}
              <Field label="Over (minutes)" id="r-mw" optional error={tried ? errs.mxWindow : ''} hint="Empty = 5 minutes.">
                <input id="r-mw" class="input mono" type="number" min="1" max="1440" bind:value={ed.mx.window} placeholder="5" />
              </Field>
              <Field label="Service" id="r-ms" optional hint="Of the app, e.g. worker.">
                <input id="r-ms" class="input mono" bind:value={ed.mx.service} placeholder="all" autocomplete="off" />
              </Field>
              <Field label="Labels" id="r-ml" optional error={tried ? errs.mxLabels : ''} hint="e.g. queue=mail, status=failed">
                <input id="r-ml" class="input mono" bind:value={ed.mx.labels} autocomplete="off" />
              </Field>
              <Field label="One alert per" id="r-mb" optional hint="A label: each of its values alerts on its own.">
                <input id="r-mb" class="input mono" bind:value={ed.mx.by} placeholder="(one alert)" autocomplete="off" />
              </Field>
            </div>
            <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={ed.mx.below} />Fire below the threshold (not at or above it)</label>
          </fieldset>
        {/if}
        {#if ed.kind === 'log_match'}
          <fieldset class="grid gap-4 rounded-xl border border-line p-4">
            <legend class="px-1 text-[13px] font-medium">Log lines to count</legend>
            <p class="-mt-1 text-[12px] text-faint">From central logs, of the apps and databases in the scope below. {tried && errs.log ? '' : 'At least a text or a level.'}{#if tried && errs.log}<span class="text-bad">{errs.log}</span>{/if}</p>
            <div class="grid gap-4 sm:grid-cols-2">
              <Field label="Containing" id="r-ltext" optional hint="Any case, e.g. connection refused.">
                <input id="r-ltext" class="input mono" bind:value={ed.logText} maxlength="200" autocomplete="off" />
              </Field>
              <Field label="Level" id="r-llevel" optional>
                <select id="r-llevel" class="input" bind:value={ed.logLevel}>
                  <option value="">Any</option><option value="error">Error</option><option value="warn">Warning or worse</option><option value="info">Info or worse</option>
                </select>
              </Field>
              <Field label="Within (minutes)" id="r-lwin" error={tried ? errs.logWindow : ''} hint="Lines are counted over this window.">
                <input id="r-lwin" class="input mono" type="number" min="1" max="1440" bind:value={ed.logWindow} />
              </Field>
              <Field label="Service" id="r-lsvc" optional error={tried ? errs.logService : ''} hint="Of the app above, e.g. worker.">
                <input id="r-lsvc" class="input mono" bind:value={ed.logService} disabled={!ed.app} placeholder="all" />
              </Field>
            </div>
          </fieldset>
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Send to</p>
          <div class="flex flex-wrap gap-2" role="group" aria-label="Channels">
            {#each channels as c (c)}
              {@const on = ed.channels.includes(c)}
              <button type="button" aria-pressed={on} onclick={() => toggleChan(c)}
                class="inline-flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-[12.5px] {on ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}"><Icon name={on ? 'check' : 'plus'} class="size-3" />{c}</button>
            {:else}
              <p class="text-[12.5px] text-faint">No channels yet.</p>
            {/each}
          </div>
          <p class="mt-1.5 text-[12px] text-faint">{ed.channels.length ? 'Only these channels, whatever alerts they subscribe to.' : 'None picked: every channel subscribed to this alert (and its project).'}</p>
        </div>
        <Field label="Runbook" id="r-runbook" optional error={tried ? errs.runbook : ''}
          hint={edKind?.scoped ? 'What to do when it fires: an http(s) URL, or notes#<heading> for a heading of the firing app\'s or database\'s notes (the # beside a heading copies it). Empty: this alert\'s section of the runbooks guide.' : 'What to do when it fires: an http(s) URL. Empty: this alert\'s section of the runbooks guide.'}>
          <input id="r-runbook" class="input" bind:value={ed.runbook} maxlength="300" autocomplete="off" spellcheck="false"
            placeholder={ed.runbookDefault || `https://flotila.dev/guide/runbooks#${ed.kind.replaceAll('_', '-')}`} />
        </Field>
        <Field label="Escalation policy" id="r-esc" optional hint={ed.escalation ? 'Pages on-call people until someone acknowledges; the channels above get it too.' : 'None: only the channels above.'}>
          <select id="r-esc" class="input" bind:value={ed.escalation}>
            <option value="">None</option>
            {#each policies.filter((p) => !ed.project || p.project === ed.project) as p (p.id)}<option value={p.id}>{p.project} / {p.name}</option>{/each}
          </select>
        </Field>
        <div class="flex items-center gap-3">
          <Toggle id="r-on" bind:checked={ed.enabled} label="Rule on" />
          <label for="r-on" class="text-[13px]">{ed.enabled ? 'On' : 'Off: not checked'}</label>
        </div>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if ed}<ShowAsCode kind="alert_rule" id={() => ed.name} spec={ruleBody} class="btn-ghost mr-auto" />{/if}
    <button type="submit" form="rule-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add rule' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={muteOpen} title="Mute {muteOf?.label ?? ''}">
  {#snippet children()}
    <div class="grid gap-4 text-ink">
      <p class="text-[13px] text-muted">It is still tracked and kept in the history, but nothing is sent until the silence ends{muteOf?.key ? '' : ', for every alert of this rule'}.</p>
      <div class="flex flex-wrap gap-2" role="radiogroup" aria-label="Duration">
        {#each muteFor as [m, label] (m)}
          <button type="button" role="radio" aria-checked={muteMin === m} onclick={() => (muteMin = m)}
            class="rounded-full border px-3 py-1.5 text-[12.5px] {muteMin === m ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">{label}</button>
        {/each}
      </div>
      <Field label="Reason" id="m-why" optional>
        <input id="m-why" class="input" bind:value={muteWhy} maxlength="300" placeholder="maintenance" />
      </Field>
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (muteOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={doMute}>Mute</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title={del?.builtin ? `Reset ${del?.name}?` : `Delete ${del?.name}?`}>
  {#snippet children()}{del?.builtin ? 'Its threshold, time, scope and channels go back to the defaults.' : 'Its alerts resolve and nothing more is sent for it.'}{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>{del?.builtin ? 'Reset' : 'Delete rule'}</button>
  {/snippet}
</Modal>
