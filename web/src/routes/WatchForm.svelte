<script>
  // New or edited image watch: which apps (label selector), which tags count
  // (policy), what then (notify or roll out at a pace), how often.
  import { untrack } from 'svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Field from '../components/form/Field.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import Choice from '../components/form/Choice.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { labelError, labelsToTags, tagsToLabels, nameError } from '../lib/forms.js'
  import { policies, actions, intervals, every } from '../lib/watches.js'
  import { toast } from '../lib/toast.svelte.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import DraftBanner from '../components/DraftBanner.svelte'

  let { id } = $props()
  const editing = !!id

  let name = $state('')
  let selLabels = $state([])
  let selProject = $state('')
  let selEnv = $state('')
  let policy = $state('minor')
  let action = $state('notify')
  let firstBatch = $state(1)
  let batchSize = $state(2)
  let waitSeconds = $state(300)
  let backup = $state(true)
  let everyMin = $state(360)
  let loading = $state(editing)
  let loadError = $state(null)

  function loadWatch() {
    loading = true; loadError = null
    return api.watch(id).then((w) => {
      name = w.name
      selLabels = labelsToTags(w.selector?.labels)
      selProject = w.selector?.project ?? ''
      selEnv = w.selector?.environment ?? ''
      policy = w.policy; action = w.action; everyMin = w.every_minutes || 360
      firstBatch = w.rollout?.first_batch || 1; batchSize = w.rollout?.batch_size || 2
      waitSeconds = w.rollout?.wait_seconds ?? 300; backup = !!w.rollout?.backup
      loading = false
    }).catch((e) => { loadError = e; loading = false })
  }
  if (editing) loadWatch()

  const envOptions = $derived([...new Set(fleet.projects.filter((p) => !selProject || p.name === selProject).flatMap((p) => p.environments))].sort())
  $effect(() => { if (selEnv && !envOptions.includes(selEnv)) selEnv = '' })
  const selector = $derived({ labels: tagsToLabels(selLabels), ...(selProject ? { project: selProject } : {}), ...(selEnv ? { environment: selEnv } : {}) })
  const guess = $derived(fleet.apps.filter((a) => Object.entries(selector.labels).every(([k, v]) => (a.labels ?? {})[k] === v)
    && (!selProject || a.project === selProject) && (!selEnv || a.environment === selEnv)))
  const allLabels = $derived([...new Set(fleet.apps.flatMap((a) => Object.entries(a.labels ?? {}).map(([k, v]) => (v ? `${k}=${v}` : k))))].sort())
  const everyOptions = $derived(intervals.includes(+everyMin) ? intervals : [...intervals, +everyMin].sort((a, b) => a - b))

  const errors = $derived({
    ...(!editing && nameError(name, 'Name') ? { name: nameError(name, 'Name') } : {}),
    ...(!selLabels.length ? { labels: 'Pick at least one label, e.g. template=ghost.' } : {}),
  })
  let tried = $state(false)
  const err = (k) => (tried ? errors[k] ?? '' : '')
  let saving = $state(false)
  let serverError = $state('')

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errors).length) return
    saving = true; serverError = ''
    const body = {
      selector: $state.snapshot(selector), policy, action, every_minutes: +everyMin,
      rollout: { first_batch: +firstBatch, batch_size: +batchSize, wait_seconds: +waitSeconds, backup },
    }
    try {
      if (!editing) {
        let exists = false
        try { await api.watch(name); exists = true } catch {}
        if (exists) { serverError = `A watch named ${name} already exists.`; return }
      }
      await api.putWatch(editing ? id : name, body)
      draft.clear()
      toast(editing ? `Saved watch ${id}` : `Watch ${name} created`)
      go(href.watch(editing ? id : name))
    } catch (e2) { serverError = e2.message } finally { saving = false }
  }
  // A draft while the form is edited (#733).
  const draft = useDraft({
    form: 'watch', id: untrack(() => id), ready: () => !loading && !loadError,
    snapshot: () => ({ name, selLabels, selProject, selEnv, policy, action, firstBatch, batchSize, waitSeconds, backup, everyMin }),
    restore: (d) => {
      const n = name
      ;({ name, selLabels, selProject, selEnv, policy, action, firstBatch, batchSize, waitSeconds, backup, everyMin } = { name, selLabels, selProject, selEnv, policy, action, firstBatch, batchSize, waitSeconds, backup, everyMin, ...d })
      if (editing) name = n
    },
  })
</script>

<form class="mx-auto max-w-4xl pb-28" onsubmit={save} novalidate {@attach draft.track}>
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.watches()} class="hover:text-ink">Watches</a><Icon name="chevron" class="size-3 text-faint" />
    {#if editing}<a href={href.watch(id)} class="hover:text-ink">{id}</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Edit</span>{:else}<span class="text-ink">New</span>{/if}
  </nav>
  <div class="mt-2">
    <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">{editing ? `Edit ${id}` : 'New watch'}</h1>
    <HelpLink class="ml-1" key="page.watches" />
  </div>
  <p class="mt-1 max-w-2xl text-muted">Checks the registry for newer tags of each matching app's image. Apps on <span class="mono">latest</span>, a digest or a Git build are skipped.</p>
  <DraftBanner {draft} kind="watch" />

  {#if !can.deployAny()}
    <p class="mt-6 text-muted">Creating and changing watches needs the deployer role.</p>
  {:else if loading}
    <Skeleton rows={3} class="mt-6" />
  {:else if loadError}
    <ErrorState error={loadError} retry={loadWatch} what="the watch" class="mt-6" />
  {:else}
    {#if serverError}
      <div role="alert" class="mt-6 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13.5px] text-bad"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{serverError}</span></div>
    {/if}

    <div class="mt-8 space-y-6">
      <section class="card p-5 sm:p-6" aria-labelledby="h-apps">
        <h2 id="h-apps" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">1</span>Which apps</h2>
        <div class="mt-5 grid gap-5">
          {#if !editing}
            <Field label="Watch name" id="w-name" error={err('name')} hint="Lowercase letters, digits and dashes, e.g. ghost-sites.">
              <input id="w-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" placeholder="ghost-sites" aria-invalid={!!err('name')} />
            </Field>
          {/if}
          <Field label="Labels" id="w-labels" error={err('labels')} hint="key=value; an app must have all of them.">
            <TagInput id="w-labels" bind:values={selLabels} lower={false} mono placeholder="template=ghost" validate={(s) => labelError(s, selLabels)} />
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
            <Field label="Project" id="w-proj" optional>
              <select id="w-proj" class="input" bind:value={selProject}>
                <option value="">Any project</option>
                {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
              </select>
            </Field>
            <Field label="Environment" id="w-env" optional>
              <select id="w-env" class="input" bind:value={selEnv}>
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
                  <li class="inline-flex max-w-full flex-wrap items-center gap-x-1.5 rounded-md border border-line bg-surface px-2 py-0.5 text-[12px]">
                    <span class="font-medium">{a.name}</span><span class="text-faint">{a.project}/{a.environment}</span><span class="mono min-w-0 break-all text-[11px] text-faint">{a.image}</span>
                  </li>
                {/each}
                {#if guess.length > 24}<li class="text-[12px] text-faint">+{guess.length - 24} more</li>{/if}
              </ul>
            {/if}
          </div>
        </div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-pol">
        <h2 id="h-pol" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">2</span>Which tags count</h2>
        <p class="mt-1 text-[13px] text-muted">Only tags of the same shape: same <span class="mono">v</span> prefix, number of parts and suffix. So <span class="mono">5.120.0-alpine</span> never becomes <span class="mono">5.121.0-rc1-alpine</span>, and a floating <span class="mono">5-alpine</span> becomes <span class="mono">6-alpine</span> only with Major.</p>
        <div class="mt-5"><Choice bind:value={policy} label="Policy" options={policies.map((p) => ({ value: p.value, title: p.title, sub: `${p.example}. ${p.hint}` }))} /></div>
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-act">
        <h2 id="h-act" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">3</span>Then</h2>
        <div class="mt-5"><Choice bind:value={action} label="Action" options={actions.map((a) => ({ value: a.value, title: a.title, sub: a.hint, icon: a.icon }))} /></div>
        {#if action === 'notify'}
          <p class="mt-4 text-[12.5px] text-muted">Pick the <b class="font-medium text-ink">Update available</b> event on a channel in <a class="text-accent hover:underline" href={href.notifications()}>Notifications</a>{can.admin() ? '' : ' (an admin can)'}.</p>
        {:else}
          <p class="mt-4 text-[12.5px] text-muted">One rollout per new tag. Non-production apps go first. A rollout that fails or is aborted is not retried for that tag until you choose Retry failed.</p>
          <div class="mt-4 grid gap-5 sm:grid-cols-3">
            <Field label="Canary" id="w-first" hint="Apps in the first batch."><Stepper id="w-first" bind:value={firstBatch} min={1} max={50} /></Field>
            <Field label="Then, at a time" id="w-size" hint="Apps per batch after it."><Stepper id="w-size" bind:value={batchSize} min={1} max={50} /></Field>
            <Field label="Pause between batches" id="w-wait" hint="After a batch is healthy."><Stepper id="w-wait" bind:value={waitSeconds} min={0} max={3600} step={30} suffix="s" /></Field>
          </div>
          <div class="mt-5 flex items-start gap-3 rounded-lg border border-line px-4 py-3">
            <Toggle id="w-backup" bind:checked={backup} label="Back up first" />
            <div>
              <label for="w-backup" class="text-[13.5px] font-medium">Back up first</label>
              <p class="mt-0.5 text-[12.5px] text-muted">Before each app changes, its linked databases are backed up. Keep this on: Ghost and most CMSs migrate the database on start.</p>
            </div>
          </div>
        {/if}
      </section>

      <section class="card p-5 sm:p-6" aria-labelledby="h-every">
        <h2 id="h-every" class="flex items-center gap-2.5 text-[16px] font-semibold"><span class="flex size-6 items-center justify-center rounded-full bg-accent/10 text-[12px] text-accent">4</span>How often</h2>
        <div class="mt-5 max-w-xs">
          <Field label="Check" id="w-every" hint="Registries rate-limit anonymous clients; a few times a day is plenty.">
            <select id="w-every" class="input" bind:value={everyMin}>
              {#each everyOptions as m (m)}<option value={m}>{every(m)}</option>{/each}
            </select>
          </Field>
        </div>
      </section>
    </div>

    <div class="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/80 backdrop-blur-xl lg:left-[260px]">
      <div class="mx-auto flex max-w-4xl items-center gap-3 px-6 py-3">
        <p class="hidden min-w-0 flex-1 truncate text-[13px] text-muted sm:block">{guess.length} {guess.length === 1 ? 'app' : 'apps'} · {policies.find((p) => p.value === policy)?.title} updates · {action === 'rollout' ? 'rolls out' : 'notifies'} {every(+everyMin)}</p>
        <a href={editing ? href.watch(id) : href.watches()} class="btn-ghost ml-auto">Cancel</a>
        <button type="submit" class="btn-primary" disabled={saving}><Icon name="check" class="size-3.5" />{saving ? 'Saving…' : editing ? 'Save' : 'Create watch'}</button>
      </div>
    </div>
  {/if}
</form>
