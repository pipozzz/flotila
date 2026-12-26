<script>
  import { smooth } from '../lib/theme.svelte.js'
  // New rollout: which apps (label selector), what changes (merge patch),
  // how fast (canary, batches, pause, backup). "Preview targets" asks the
  // server for a dry run; "Start" is enabled only for the previewed settings.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Field from '../components/form/Field.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import Labels from '../components/Labels.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { splitId } from '../lib/format.js'
  import { labelError, tagsToLabels, envKeyRe } from '../lib/forms.js'
  import { batches, patchSummary } from '../lib/rollouts.js'
  import { toast } from '../lib/toast.svelte.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import DraftBanner from '../components/DraftBanner.svelte'

  // ---- which apps ----
  let selLabels = $state([])
  let selProject = $state('')
  let selEnv = $state('')
  const envOptions = $derived([...new Set(fleet.projects.filter((p) => !selProject || p.name === selProject).flatMap((p) => p.environments))].sort())
  $effect(() => { if (selEnv && !envOptions.includes(selEnv)) selEnv = '' })
  const selector = $derived({
    labels: tagsToLabels(selLabels),
    ...(selProject ? { project: selProject } : {}),
    ...(selEnv ? { environment: selEnv } : {}),
  })
  // Quick local guess from the fleet list; the dry run is the real answer.
  const guess = $derived(fleet.apps.filter((a) => Object.entries(selector.labels).every(([k, v]) => (a.labels ?? {})[k] === v)
    && (!selProject || a.project === selProject) && (!selEnv || a.environment === selEnv)))
  const allLabels = $derived([...new Set(fleet.apps.flatMap((a) => Object.entries(a.labels ?? {}).map(([k, v]) => (v ? `${k}=${v}` : k))))].sort())

  // ---- what changes ----
  let image = $state('')
  let envRows = $state([])
  let raw = $state('')
  const rawParsed = $derived.by(() => {
    if (!raw.trim()) return { value: {} }
    try {
      const v = JSON.parse(raw)
      return v && typeof v === 'object' && !Array.isArray(v) ? { value: v } : { error: 'Must be a JSON object, e.g. {"services": {"web": {"count": 3}}}.' }
    } catch (e) { return { error: `Not valid JSON: ${e.message}` } }
  })
  const patch = $derived.by(() => {
    const p = structuredClone($state.snapshot(rawParsed.value ?? {}))
    if (image.trim()) p.image = image.trim()
    const rows = envRows.filter((r) => r.k)
    if (rows.length) p.env = { ...(p.env ?? {}), ...Object.fromEntries(rows.map((r) => [r.k, r.unset ? null : r.v])) }
    return p
  })

  // ---- how ----
  let firstBatch = $state(1)
  let batchSize = $state(2)
  let waitSeconds = $state(60)
  let backup = $state(true)

  // ---- validation ----
  const forbidden = ['backup', 'id', 'name', 'project', 'environment']
  const errors = $derived.by(() => {
    const e = {}
    if (!selLabels.length && !selProject) e.selector = 'Pick at least one label or a project, so a rollout never hits every app by accident.'
    if (rawParsed.error) e.raw = rawParsed.error
    else { const bad = forbidden.filter((k) => k in patch); if (bad.length) e.raw = `A rollout cannot change ${bad.join(', ')}.` }
    envRows.forEach((r, i) => { if ((r.k || r.v) && !envKeyRe.test(r.k)) e[`env${i}`] = 'Invalid variable name.' })
    if (!e.raw && !Object.keys(patch).length) e.patch = 'Set an image, a variable or something in the JSON.'
    return e
  })
  let tried = $state(false)
  const err = (k) => (tried ? errors[k] ?? '' : '')

  const body = $derived({ selector, patch, batch_size: +batchSize, first_batch: +firstBatch, wait_seconds: +waitSeconds, backup })
  const key = $derived(JSON.stringify(body))

  // ---- preview + start ----
  let preview = $state(null) // { key, targets }
  let previewing = $state(false)
  let starting = $state(false)
  let serverError = $state('')
  const fresh = $derived(preview?.key === key)
  const groups = $derived(batches(preview?.targets))
  const blocked = $derived(preview?.targets.filter((t) => t.error) ?? [])
  const prodCount = $derived(preview?.targets.filter((t) => splitId(t.id).environment === 'production').length ?? 0)

  function check() {
    tried = true
    if (!Object.keys(errors).length && !document.querySelector('#r-labels[aria-invalid="true"]')) return true
    queueMicrotask(() => document.querySelector('[aria-invalid="true"], .text-bad[role="alert"]')?.scrollIntoView({ block: 'center', behavior: smooth() }))
    return false
  }
  async function runPreview() {
    if (!check()) return
    previewing = true; serverError = ''
    const k = key
    try { const r = await api.createRollout({ ...$state.snapshot(body), dry_run: true }); preview = { key: k, targets: r.targets ?? [] } }
    catch (e) { serverError = e.message; preview = e.body?.targets ? { key: k, targets: e.body.targets } : null }
    finally { previewing = false }
    queueMicrotask(() => document.getElementById('preview')?.scrollIntoView({ block: 'start', behavior: smooth() }))
  }
  async function start() {
    if (!check() || !fresh) return
    starting = true; serverError = ''
    const k = key
    try { const r = await api.createRollout($state.snapshot(body)); draft.clear(); toast('Rollout started'); go(href.rollout(r.id)) }
    catch (e) {
      serverError = e.message
      if (e.body?.targets) { preview = { key: k, targets: e.body.targets }; queueMicrotask(() => document.getElementById('preview')?.scrollIntoView({ block: 'start', behavior: smooth() })) }
    }
    finally { starting = false }
  }
  // A draft while the form is edited (#733): variables to set and a JSON
  // patch that sets env are left out (their values are secrets); unsets stay.
  const draft = useDraft({
    form: 'rollout',
    secrets: 'variable values',
    snapshot: () => ({ selLabels, selProject, selEnv, image, firstBatch, batchSize, waitSeconds, backup,
      envRows: envRows.filter((r) => r.unset).map((r) => ({ k: r.k, v: '', unset: true })),
      raw: rawParsed.value && 'env' in rawParsed.value ? '' : raw }),
    restore: (d) => {
      ({ selLabels, selProject, selEnv, image, firstBatch, batchSize, waitSeconds, backup } = { selLabels, selProject, selEnv, image, firstBatch, batchSize, waitSeconds, backup, ...d })
      envRows = [...envRows.filter((r) => !r.unset), ...(d.envRows ?? [])]
      if (d.raw) raw = d.raw
    },
  })
</script>

<div class="mx-auto max-w-4xl pb-28" {@attach draft.track}>
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.rollouts()} class="hover:text-ink">Rollouts</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">New</span>
  </nav>
  <div class="flex items-center gap-1.5 mt-2">
    <h1 class="text-[28px] font-semibold leading-tight tracking-tight">New rollout</h1>
    <HelpLink key="page.rollouts" />
  </div>
  <p class="mt-1 max-w-2xl text-muted">Apply one change to many apps. A canary goes first, then the rest in batches; the first failure stops everything and puts that app back.</p>
  <DraftBanner {draft} kind="rollout" />

  {#if serverError}
    <div role="alert" class="mt-6 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13.5px] text-bad">
      <Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{serverError}</span>
    </div>
  {/if}

  <div class="mt-8 space-y-6">
    <!-- 1. Apps -->
    <section class="card p-5 sm:p-6" aria-labelledby="h-apps">
      <h2 id="h-apps" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">1</span>Which apps</h2>
      <p class="mt-1 text-[13px] text-muted">Every app that has all these labels. Narrow it to a project or an environment if you like.</p>
      <div class="mt-5 grid gap-5">
        <Field label="Labels" id="r-labels" error={err('selector')} hint="key=value; an app must have all of them.">
          <TagInput id="r-labels" bind:values={selLabels} lower={false} mono placeholder="template=ghost" validate={(s) => labelError(s, selLabels)} />
        </Field>
        {#if allLabels.length}
          <div class="-mt-3 flex flex-wrap items-center gap-1.5">
            <span class="text-[12px] text-faint">In use:</span>
            {#each allLabels.filter((l) => !selLabels.includes(l)).slice(0, 12) as l (l)}
              <button type="button" class="mono rounded-md border border-dashed border-line px-1.5 py-0.5 text-[11.5px] text-muted hover:border-accent hover:text-accent"
                onclick={() => { if (!labelError(l, selLabels)) selLabels = [...selLabels, l] }}>+ {l}</button>
            {/each}
          </div>
        {/if}
        <div class="grid gap-5 sm:grid-cols-2">
          <Field label="Project" id="r-proj" optional>
            <select id="r-proj" class="input" bind:value={selProject}>
              <option value="">Any project</option>
              {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
            </select>
          </Field>
          <Field label="Environment" id="r-env" optional>
            <select id="r-env" class="input" bind:value={selEnv}>
              <option value="">Any environment</option>
              {#each envOptions as e (e)}<option value={e}>{e}</option>{/each}
            </select>
          </Field>
        </div>
        <div class="rounded-lg border border-line bg-surface-2/60 px-4 py-3">
          <p class="text-[13px]"><b class="font-semibold">{guess.length}</b> {guess.length === 1 ? 'app matches' : 'apps match'} right now</p>
          {#if guess.length}
            <ul class="mt-2 flex flex-wrap gap-1.5">
              {#each guess.slice(0, 24) as a (a.id)}
                <li class="inline-flex items-center gap-1.5 rounded-md border border-line bg-surface px-2 py-0.5 text-[12px]">
                  <span class="font-medium">{a.name}</span><span class="text-faint">{a.project}/{a.environment}</span>
                </li>
              {/each}
              {#if guess.length > 24}<li class="text-[12px] text-faint">+{guess.length - 24} more</li>{/if}
            </ul>
          {/if}
        </div>
      </div>
    </section>

    <!-- 2. Change -->
    <section class="card p-5 sm:p-6" aria-labelledby="h-change">
      <h2 id="h-change" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">2</span>What changes</h2>
      <p class="mt-1 text-[13px] text-muted">Only what you set here changes; everything else in each app stays as it is.</p>
      <div class="mt-5 grid gap-5">
        <Field label="Image" id="r-image" optional hint="The new image for every app, e.g. a newer tag.">
          <input id="r-image" class="input mono" bind:value={image} placeholder="ghost:5.120" autocomplete="off" />
        </Field>

        <div>
          <p class="mb-1.5 flex items-baseline gap-2 text-[13px] font-medium">Variables<span class="text-[11.5px] font-normal text-faint">optional</span></p>
          {#if envRows.length}
            <div class="space-y-2">
              {#each envRows as r, i}
                <div class="grid grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)_auto_auto] items-center gap-2">
                  <input class="input mono" bind:value={r.k} placeholder="KEY" aria-label="Variable name" aria-invalid={!!err(`env${i}`)} />
                  <input class="input mono" bind:value={r.v} placeholder={r.unset ? 'removed' : 'value'} disabled={r.unset} aria-label="Value of {r.k}" autocomplete="off" />
                  <label class="flex items-center gap-1.5 text-[12.5px] text-muted"><input type="checkbox" bind:checked={r.unset} class="accent-[var(--bad)]" />Remove</label>
                  <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Drop this row" onclick={() => envRows.splice(i, 1)}><Icon name="x" /></button>
                  {#if err(`env${i}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(`env${i}`)}</p>{/if}
                </div>
              {/each}
            </div>
          {/if}
          <button type="button" class="btn-ghost mt-2 h-8 text-[13px]" onclick={() => envRows.push({ k: '', v: '', unset: false })}><Icon name="plus" class="size-3.5" />Set a variable</button>
          <p class="text-[12px] text-faint">Other variables of each app are kept. Values are hidden in the rollout afterwards.</p>
        </div>

        <details class="group rounded-lg border border-line" open={!!raw}>
          <summary class="flex cursor-pointer list-none items-center gap-2 px-4 py-2.5 text-[13px] font-medium">
            <Icon name="chevron" class="size-3.5 transition-transform group-open:rotate-90" />Anything else, as JSON
            <span class="font-normal text-faint">merge patch, same as editing one app</span>
          </summary>
          <div class="border-t border-line p-4">
            <textarea class="input mono min-h-28 py-2 text-[12.5px]" bind:value={raw} spellcheck="false" aria-label="Patch JSON" aria-invalid={!!err('raw')}
              placeholder={'{\n  "services": { "web": { "count": 2, "memory_mb": 512 } },\n  "labels": { "tier": "pro" }\n}'}></textarea>
            <p class="mt-1.5 text-[12px] {err('raw') ? 'text-bad' : 'text-faint'}">{err('raw') || 'Services by name, variables and labels by key, null removes. Image and variables above are merged on top.'}</p>
          </div>
        </details>

        {#if err('patch')}<p role="alert" class="text-[12.5px] text-bad">{err('patch')}</p>{/if}
        {#if Object.keys(patch).length && !rawParsed.error}
          <div class="flex flex-wrap items-center gap-1.5 text-[12.5px]">
            <span class="text-faint">Each app gets:</span>
            {#each patchSummary(patch) as s (s)}<span class="mono rounded-md bg-accent/10 px-1.5 py-0.5 text-[11.5px] text-accent">{s}</span>{/each}
          </div>
        {/if}
      </div>
    </section>

    <!-- 3. Pace -->
    <section class="card p-5 sm:p-6" aria-labelledby="h-pace">
      <h2 id="h-pace" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">3</span>How fast</h2>
      <p class="mt-1 text-[13px] text-muted">Non-production apps go first, then production. After each change flotila waits for the app's deployment to be healthy; a failed deployment shows after Nomad's progress deadline (10 min).</p>
      <div class="mt-5 grid gap-5 sm:grid-cols-3">
        <Field label="Canary" id="r-first" hint="Apps in the first batch."><Stepper id="r-first" bind:value={firstBatch} min={1} max={50} /></Field>
        <Field label="Then, at a time" id="r-size" hint="Apps per batch after it."><Stepper id="r-size" bind:value={batchSize} min={1} max={50} /></Field>
        <Field label="Pause between batches" id="r-wait" hint="After a batch is healthy.">
          <Stepper id="r-wait" bind:value={waitSeconds} min={0} max={3600} step={30} suffix="s" />
        </Field>
      </div>
      <div class="mt-5 flex items-start gap-3 rounded-lg border border-line px-4 py-3">
        <Toggle id="r-backup" bind:checked={backup} label="Back up first" />
        <div>
          <label for="r-backup" class="text-[13.5px] font-medium">Back up first</label>
          <p class="mt-0.5 text-[12.5px] text-muted">Before each app changes, its linked databases (and the app's own backup, if it has one) are backed up. A database without a backup schedule stops the rollout before anything changes. Keep this on for upgrades: Ghost and most CMSs migrate the database on start.</p>
        </div>
      </div>
    </section>

    <!-- 4. Preview -->
    <section id="preview" class="card scroll-mt-20 p-5 sm:p-6" aria-labelledby="h-prev">
      <h2 id="h-prev" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">4</span>Preview</h2>
      {#if !preview}
        <p class="mt-1 text-[13px] text-muted">See exactly which apps change, and in which batch, before anything starts.</p>
      {:else}
        <p class="mt-1 text-[13px] {fresh ? 'text-muted' : 'text-warn'}">
          {#if fresh}{preview.targets.length} {preview.targets.length === 1 ? 'app' : 'apps'} in {groups.length} {groups.length === 1 ? 'batch' : 'batches'}{prodCount ? `, ${prodCount} in production` : ''}.
          {:else}Settings changed since this preview. Preview again to start.{/if}
        </p>
        {#if fresh && blocked.length}
          <p role="alert" class="mt-3 flex items-start gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad">
            <Icon name="alert" class="mt-0.5 size-4 shrink-0" />{blocked.length} of {preview.targets.length} apps cannot take this change. Fix the change or narrow the selector; nothing starts until every app can.
          </p>
        {/if}
        <ol class="mt-4 space-y-3 {fresh ? '' : 'opacity-50'}">
          {#each groups as g (g.n)}
            <li class="rounded-lg border border-line">
              <p class="flex items-center gap-2 border-b border-line px-4 py-2 text-[12.5px] font-medium">
                Batch {g.n}{#if g.canary}<span class="rounded-md bg-accent/10 px-1.5 py-0.5 text-[11px] text-accent">canary</span>{/if}
                <span class="ml-auto font-normal text-faint">{g.targets.length}</span>
              </p>
              <ul class="flex flex-wrap gap-1.5 p-3">
                {#each g.targets as t (t.id)}
                  {@const ids = splitId(t.id)}
                  {@const a = fleet.apps.find((x) => x.id === t.id)}
                  <li class="inline-flex flex-wrap items-center gap-x-1.5 rounded-md border px-2 py-1 text-[12.5px] {t.error ? 'border-bad/40 bg-bad/5' : 'border-line bg-surface-2'}">
                    {#if t.error}<Icon name="alert" class="size-3.5 text-bad" />{/if}
                    <span class="font-medium">{ids.name}</span>
                    <span class="text-faint">{ids.project}/<span class={ids.environment === 'production' ? 'text-warn' : ''}>{ids.environment}</span></span>
                    {#if a?.image && patch.image && !t.error}<span class="mono text-[11px] text-faint">{a.image} → {patch.image}</span>{/if}
                    {#if t.error}<span class="basis-full text-[12px] text-bad">{t.error}</span>{/if}
                  </li>
                {/each}
              </ul>
            </li>
          {/each}
        </ol>
      {/if}
    </section>
  </div>

  <div class="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/80 backdrop-blur-xl lg:left-[260px]">
    <div class="mx-auto flex max-w-4xl items-center gap-3 px-6 py-3">
      <p class="hidden min-w-0 flex-1 truncate text-[13px] text-muted sm:block">
        {#if fresh && blocked.length}{blocked.length} apps cannot take this change.{:else if fresh}Ready: {preview.targets.length} apps, canary of {firstBatch}, then {batchSize} at a time.{:else}Preview the targets, then start.{/if}
      </p>
      <a href={href.rollouts()} class="btn-ghost ml-auto">Cancel</a>
      <button type="button" class="btn-outline" onclick={runPreview} disabled={previewing}><Icon name="eye" class="size-3.5" />{previewing ? 'Checking…' : 'Preview targets'}</button>
      <button type="button" class="btn-primary" onclick={start} disabled={!fresh || starting || !preview?.targets.length || blocked.length > 0}><Icon name="rollout" class="size-3.5" />{starting ? 'Starting…' : 'Start rollout'}</button>
    </div>
  </div>
</div>
