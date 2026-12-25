<script>
  // Log search page: a project's exclusion filters. Lines of its apps that
  // match a rule are dropped (or sampled) by the log collector before
  // central logs and log drains. Each rule shows the lines it dropped in
  // the last hour; admins of the project add, edit, try and remove rules
  // (the whole list is saved at once). The card also holds the project's
  // masking of secret env values in its apps' output (logs.mask_secrets,
  // on by default; admins turn it off for debugging).
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  let data = $state(null)
  let loadError = $state('')
  async function load() {
    const p = project
    try {
      const r = await api.logExclusions(p)
      if (p === project) { data = r; loadError = '' }
    } catch (e) { if (p === project) { loadError = e; data ??= null } }
  }
  $effect(() => { project; data = null; loadError = ''; load() })

  const admin = $derived(can.admin(project))
  const rules = $derived(data?.exclude ?? [])
  const max = $derived(data?.max ?? 20)
  const envs = $derived(fleet.projects.find((p) => p.name === project)?.environments ?? [])
  const n = (x) => Intl.NumberFormat().format(x ?? 0)
  const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  const scope = (r) => [r.environment, r.app, r.service ? `service ${r.service}` : '', r.stream].filter(Boolean).join(' · ') || 'all apps'
  const plain = (r) => ({ environment: r.environment || undefined, app: r.app || undefined, service: r.service || undefined, stream: r.stream || undefined,
    contains: r.contains || undefined, regex: r.regex || undefined, sample: r.sample || undefined, note: r.note || undefined })

  // The rule dialog.
  let open = $state(false)
  let ed = $state(null)
  let at = $state(-1) // index edited, -1: new
  let tried = $state(false)
  let saving = $state(false)
  let preview = $state(null)
  let previewing = $state(false)
  let serverErr = $state('')
  const appsOf = $derived(ed ? [...fleet.apps, ...fleet.dbs].filter((a) => a.project === project && (!ed.environment || a.environment === ed.environment)).map((a) => a.name).filter((x, i, l) => l.indexOf(x) === i).sort() : [])
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.app && !segRe.test(ed.app)) e.app = 'An app name: lowercase letters, digits and dashes.'
    if (ed.service && !segRe.test(ed.service)) e.service = 'A service name: lowercase letters, digits and dashes.'
    if (!ed.pattern) e.pattern = ed.kind === 'regex' ? 'The expression lines to drop match.' : 'The text lines to drop contain.'
    else if (ed.pattern.length > 500) e.pattern = 'At most 500 characters.'
    else if (/[\u0000-\u001f]/.test(ed.pattern)) e.pattern = 'No tabs or line breaks (use \\t in a regex).'
    if (ed.sampling && (!Number.isInteger(+ed.sample) || +ed.sample < 2 || +ed.sample > 100000)) e.sample = 'A whole number, 2-100000.'
    if (ed.note.length > 200) e.note = 'At most 200 characters.'
    return e
  })
  const rule = () => plain({ environment: ed.environment, app: ed.app.trim(), service: ed.service.trim(), stream: ed.stream,
    [ed.kind]: ed.pattern, sample: ed.sampling ? +ed.sample : 0, note: ed.note.trim() })

  function openNew() {
    ed = { environment: '', app: '', service: '', stream: '', kind: 'contains', pattern: '', sampling: false, sample: 10, note: '' }
    at = -1; tried = false; preview = null; serverErr = ''; open = true
  }
  function openEdit(r, i) {
    ed = { environment: r.environment ?? '', app: r.app ?? '', service: r.service ?? '', stream: r.stream ?? '', kind: r.regex ? 'regex' : 'contains',
      pattern: r.regex ?? r.contains ?? '', sampling: !!r.sample, sample: r.sample || 10, note: r.note ?? '' }
    at = i; tried = false; preview = null; serverErr = ''; open = true
  }
  async function tryRule() {
    tried = true
    if (Object.keys(errs).length) return
    previewing = true; serverErr = ''
    try { preview = await api.previewLogExclusion(project, rule()) } catch (e) { serverErr = e.message; preview = null } finally { previewing = false }
  }
  async function putAll(list, done) {
    saving = true
    try {
      await api.putLogExclusions(project, list)
      toast(done)
      await load()
      return true
    } catch (e) { serverErr = e.message; toast(e.message, 'bad'); return false } finally { saving = false }
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    serverErr = ''
    const list = rules.map(plain)
    if (at < 0) list.push(rule()); else list[at] = rule()
    if (await putAll(list, `${at < 0 ? 'Added the rule' : 'Saved the rule'} · the collectors restart with it`)) open = false
  }

  const masked = $derived(data?.mask_secrets !== false)
  let masking = $state(false)
  async function toggleMask() {
    const next = !masked
    masking = true
    try {
      await api.putLogExclusions(project, rules.map(plain), { mask_secrets: next })
      toast(next ? 'Secret values are masked again' : 'Secret values are shown unmasked: turn masking back on when done', next ? 'ok' : 'bad')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { masking = false }
  }

  let del = $state(null)
  let delOpen = $state(false)
  async function remove() {
    const list = rules.filter((r) => r.id !== del.id).map(plain)
    if (await putAll(list, 'Removed the rule')) delOpen = false
  }
</script>

<details class="card mt-4 overflow-hidden" open={!!rules.length}>
  <summary class="flex cursor-pointer items-center gap-2 px-4 py-2.5 text-[13px] font-medium">
    <Icon name="eye" class="size-3.5 text-faint" />Exclusion filters
    <span class="text-[12px] font-normal text-faint">{data ? `${rules.length} in ${project}` : '…'}</span>
    {#if admin}
      <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px]" disabled={!data || rules.length >= max} title={rules.length >= max ? `At most ${max} rules a project` : `Drop lines of ${project} before they are stored`}
        onclick={(e) => { e.preventDefault(); openNew() }}><Icon name="plus" class="size-3.5" />Add rule</button>
    {:else}
      <span class="ml-auto text-[11.5px] font-normal text-faint" title="Only an admin of {project} changes them">read-only</span>
    {/if}
  </summary>
  <p class="border-t border-line px-4 py-2 text-[12px] text-faint">Lines of {project}’s apps that match a rule are dropped by the log collector before central logs and log drains: they are never stored or shipped. <a class="text-accent hover:underline" href="https://flotila.dev/guide/logs#exclusion-filters" target="_blank" rel="noopener">How rules match</a></p>
  {#if data}
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-4 py-2 text-[12.5px] {masked ? '' : 'bg-warn/10'}">
      <Icon name="lock" class="size-3.5 shrink-0 {masked ? 'text-ok' : 'text-warn'}" />
      <span class="min-w-0 flex-1 basis-64">{#if masked}Secret env values the apps print are shown as <span class="mono">••••KEY</span> in logs, build output, runs, cron runs and recordings.{:else}Masking is off: the apps’ output shows secret env values as printed.{/if}
        <a class="text-accent hover:underline" href="https://flotila.dev/guide/logs#masked-secrets" target="_blank" rel="noopener">What is masked</a></span>
      {#if admin}
        <label class="flex shrink-0 items-center gap-1.5"><input type="checkbox" checked={masked} disabled={masking} onchange={toggleMask} />Mask secret values</label>
      {/if}
    </div>
  {/if}
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  {#if data && data.collector !== 'ok' && rules.length}
    <p role="alert" class="flex items-center gap-1.5 border-t border-line bg-warn/10 px-4 py-2 text-[12.5px] text-warn">
      <Icon name="alert" class="size-3.5 shrink-0" />
      {data.collector === 'missing' ? 'The log collector is not installed, so nothing is filtered.' : 'The log collector runs an older job file that ignores these rules: reinstall it on'}
      <a class="font-medium underline" href={href.components()}>Components</a>
    </p>
  {/if}
  {#if data === null && !loadError}
    <Skeleton kind="lines" rows={2} class="border-t border-line px-4 py-3" />
  {:else if rules.length}
    <ul class="divide-y divide-line border-t border-line">
      {#each rules as r, i (r.id)}
        {@const st = r.status}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 text-[13px]">
          <div class="min-w-0 flex-1 basis-72">
            <p class="flex min-w-0 items-center gap-2">
              <span class="shrink-0 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{r.regex ? 'regex' : 'contains'}</span>
              <span class="mono min-w-0 truncate" title={r.regex ?? r.contains}>{r.regex ?? r.contains}</span>
              {#if r.sample}<span class="shrink-0 rounded-full border border-line px-2 py-0.5 text-[11px] text-muted" title="Keeps one in {n(r.sample)} matching lines">keep 1 in {n(r.sample)}</span>{/if}
            </p>
            <p class="mt-0.5 truncate text-[12px] text-faint" title={r.note || scope(r)}>{scope(r)}{r.note ? ` · ${r.note}` : ''}</p>
          </div>
          <span class="flex items-center gap-1.5 text-[12px] {st?.dropped ? 'text-ink' : 'text-faint'}"
            title={st ? `Reported by ${st.nodes} ${st.nodes === 1 ? 'collector' : 'collectors'}${st.last_seen ? `, last at ${new Date(st.last_seen).toLocaleString()}` : ''}` : data.status_error ? `Counters unavailable: ${data.status_error}` : 'No line dropped in the last hour'}>
            <Icon name={st?.dropped ? 'check' : 'clock'} class="size-3.5 {st?.dropped ? 'text-ok' : 'text-faint'}" />
            {#if st}{n(st.dropped)} dropped · last hour{#if st.last_seen}<span class="text-faint"> · {ago(st.last_seen)}</span>{/if}{:else}none dropped · last hour{/if}
          </span>
          {#if admin}
            <span class="ml-auto flex items-center gap-1">
              <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => openEdit(r, i)}>Edit</button>
              <button type="button" class="btn-ghost size-7 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove the rule {r.regex ?? r.contains}" title="Remove" onclick={() => { del = r; delOpen = true }}><Icon name="x" class="size-3.5" /></button>
            </span>
          {/if}
        </li>
      {/each}
    </ul>
  {:else if data}
    <p class="border-t border-line px-4 py-3 text-[12.5px] text-faint">No filters: every line of {project} is kept. {admin ? 'Add a rule to drop health checks, probes or chatty debug lines.' : 'An admin of the project can add rules.'}</p>
  {/if}
</details>

<Modal bind:open title={at < 0 ? `Exclusion filter for ${project}` : 'Edit the exclusion filter'} wide>
  {#if ed}
    <form class="grid gap-4" onsubmit={save} novalidate>
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Environment" id="lx-env" optional>
          <select id="lx-env" class="input" bind:value={ed.environment} onchange={() => (preview = null)}>
            <option value="">All</option>{#each envs as e (e)}<option value={e}>{e}</option>{/each}
          </select>
        </Field>
        <Field label="App or database" id="lx-app" optional error={tried ? errs.app : ''}>
          <input id="lx-app" class="input mono" list="lx-apps" bind:value={ed.app} placeholder="all" maxlength="30" />
          <datalist id="lx-apps">{#each appsOf as a (a)}<option value={a}></option>{/each}</datalist>
        </Field>
        <Field label="Service" id="lx-svc" optional error={tried ? errs.service : ''}>
          <input id="lx-svc" class="input mono" bind:value={ed.service} placeholder="all" maxlength="30" />
        </Field>
        <Field label="Stream" id="lx-stream">
          <select id="lx-stream" class="input" bind:value={ed.stream}>
            <option value="">stdout and stderr</option><option value="stdout">stdout</option><option value="stderr">stderr</option>
          </select>
        </Field>
      </div>
      <fieldset class="grid gap-2">
        <legend class="mb-1.5 text-[13px] font-medium text-ink">Lines that</legend>
        <div class="flex gap-4 text-[13px] text-ink">
          <label class="inline-flex items-center gap-1.5"><input type="radio" bind:group={ed.kind} value="contains" />contain this text</label>
          <label class="inline-flex items-center gap-1.5"><input type="radio" bind:group={ed.kind} value="regex" />match a regular expression</label>
        </div>
        <Field label={ed.kind === 'regex' ? 'Regular expression' : 'Text'} id="lx-pat" error={tried ? errs.pattern || serverErr : ''}
          hint={ed.kind === 'regex' ? 'RE2 syntax, searched anywhere in the line; (?i) ignores case. Escape a literal { as \\{.' : 'Case-sensitive, anywhere in the line.'}>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="lx-pat" class="input mono" bind:value={ed.pattern} maxlength="500" autofocus
            placeholder={ed.kind === 'regex' ? '^\\S+ "GET /(healthz|ready)' : 'GET /healthz'} oninput={() => { preview = null; serverErr = '' }} />
        </Field>
      </fieldset>
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Matching lines" id="lx-sample" error={tried ? errs.sample : ''} hint={ed.sampling ? 'Keeps one of every N matching lines, drops the rest.' : 'None of them is stored.'}>
          <div class="flex items-center gap-2">
            <select id="lx-sample" class="input" bind:value={ed.sampling}>
              <option value={false}>Drop all</option><option value={true}>Keep a sample</option>
            </select>
            {#if ed.sampling}<span class="shrink-0 text-[13px] text-muted">1 in</span><input class="input w-28" type="number" min="2" max="100000" aria-label="Keep one in" bind:value={ed.sample} />{/if}
          </div>
        </Field>
        <Field label="Note" id="lx-note" optional error={tried ? errs.note : ''}>
          <input id="lx-note" class="input" bind:value={ed.note} maxlength="200" placeholder="Load balancer health checks" />
        </Field>
      </div>
      <div class="rounded-lg border border-line px-3 py-2.5 text-[12.5px]">
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={tryRule} disabled={previewing}><Icon name="search" class="size-3.5" />{previewing ? 'Trying…' : 'Try on recent lines'}</button>
          {#if preview?.error}<span class="text-warn">Central logs: {preview.error}</span>
          {:else if preview}<span class="{preview.matched ? 'text-ink' : 'text-muted'}">Matches <b>{n(preview.matched)}</b> of the last {n(preview.checked)} lines in its scope (last hour){ed.sampling && preview.matched ? `; about ${n(Math.round(preview.matched * (1 - 1 / ed.sample)))} would be dropped` : ''}.</span>
          {:else}<span class="text-faint">Shows how many of the newest lines this rule would drop.</span>{/if}
        </div>
        {#if preview?.examples?.length}
          <ul class="mono mt-2 grid gap-1 text-[11.5px] text-muted">
            {#each preview.examples as x, i (i)}<li class="truncate" title={x}>{x}</li>{/each}
          </ul>
        {/if}
      </div>
    </form>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={save} disabled={saving}>{saving ? 'Saving…' : at < 0 ? 'Add rule' : 'Save rule'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove this exclusion filter?">
  <p>Lines matching <span class="mono text-ink">{del?.regex ?? del?.contains}</span> ({del ? scope(del) : ''}) are stored and shipped to drains again once the collectors restart.</p>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove} disabled={saving}>Remove</button>
  {/snippet}
</Modal>
