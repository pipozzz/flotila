<script>
  import { plural } from '../lib/plural.js'
  // Plan from file: paste or upload flotila.yaml, see what would change
  // (+ create, ~ update, - delete), then apply exactly that plan.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Modal from '../components/Modal.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { onMount } from 'svelte'
  import Field from '../components/form/Field.svelte'
  import { sys } from '../lib/system.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { getDraft, setDraft, planNow, fileVars, actionLook, counts, needsAdmin } from '../lib/plan.js'

  let file = $state(getDraft())
  let prune = $state(false)
  let plan = $state(null) // last plan from the server
  let planKey = $state('') // file + prune it was made for
  let applied = $state(false) // plan shows an apply result (done/error per change)
  let error = $state('')
  let notice = $state('') // e.g. "state changed, here is the new plan"
  let busy = $state('') // 'plan' | 'apply' | 'load'
  let confirmOpen = $state(false)
  let fromProject = $state('')

  $effect(() => setDraft(file))
  // The file's ${NAME}: asked for here, never kept.
  let given = $state({})
  const asked = $derived(fileVars(file))
  const value = (v) => given[v.name] ?? (v.domain && sys.info?.apps_domain ? 'auto' : '')
  const vars = $derived(asked && Object.fromEntries(asked.map((v) => [v.name, value(v)])))
  const empty = $derived((asked ?? []).filter((v) => !value(v)))
  onMount(() => {
    if (!planNow() || !file.trim()) return
    if (empty.length) document.getElementById('pl-var-' + empty[0].name)?.focus()
    else doPlan()
  })
  const key = $derived(JSON.stringify([file, prune, vars]))
  const stale = $derived(!!plan && !applied && planKey !== key)
  const n = $derived(counts(plan?.changes))
  const adminOnly = $derived((plan?.changes ?? []).filter(needsAdmin))
  const blocked = $derived(!(plan ? can.deploy(plan.project) : can.deployAny()) ? 'Applying needs the deployer role.' : adminOnly.length && !can.admin(plan?.project) ? 'Project changes and deleting databases need an admin.' : '')

  async function doPlan(e) {
    e?.preventDefault()
    if (!file.trim()) { error = 'Paste or upload a flotila.yaml first.'; return }
    if (empty.length) { error = `Fill in ${empty.map((v) => v.name).join(', ')} first.`; return }
    busy = 'plan'; error = ''; notice = ''
    try {
      const k = key
      plan = await api.plan(file, prune, vars); planKey = k; applied = false
    } catch (err) { error = err.message; plan = null } finally { busy = '' }
  }

  async function doApply() {
    confirmOpen = false
    busy = 'apply'; error = ''; notice = ''
    try {
      plan = await api.apply(file, plan.plan_id, prune, vars); applied = true
      const k = plan.changes.length
      toast(`Applied ${plural(k, 'change')} to ${plan.project}`)
      refresh()
    } catch (err) {
      if (err.status === 409 && err.body?.plan) {
        plan = err.body.plan; planKey = key; applied = false
        notice = 'Something changed on the server since you planned. This is the new plan: check it and apply again.'
      } else if (err.status === 422 && err.body?.changes) {
        plan = err.body; applied = true
        error = 'Apply stopped at the first failing change. The changes marked done stay applied.'
        refresh()
      } else error = err.message
    } finally { busy = '' }
  }

  async function upload(e) {
    const f = e.currentTarget.files?.[0]
    e.currentTarget.value = ''
    if (!f) return
    if (f.size > 4 << 20) { error = 'That file is over 4 MiB.'; return }
    file = await f.text(); error = ''
  }
  async function load() {
    if (!fromProject) return
    busy = 'load'
    try { file = await api.exportProject(fromProject); error = '' } catch (err) { error = err.message } finally { busy = ''; fromProject = '' }
  }
  const linkOf = (c) => c.kind === 'app' && fleet.apps.some((a) => a.id === c.id) ? href.app(c.id)
    : c.kind === 'addon' && fleet.dbs.some((d) => d.id === c.id) ? href.db(c.id)
    : c.kind === 'notes' && fleet.apps.some((a) => a.id === c.id) ? href.app(c.id)
    : c.kind === 'notes' && fleet.dbs.some((d) => d.id === c.id) ? href.db(c.id)
    : c.kind === 'project' && fleet.projects.some((p) => p.name === c.id) ? href.project(c.id)
    : c.kind === 'env_group' && fleet.projects.some((p) => p.name === c.id.split('/')[0]) ? href.project(c.id.split('/')[0], 'env', 'env-groups')
    : c.kind === 'dashboard' && plan?.project && c.action !== 'delete' ? href.dashboards(plan.project, c.id)
    : c.kind === 'status_page' && c.action !== 'delete' ? href.statusPage(c.id)
    : c.kind === 'check' && c.action !== 'delete' ? href.check(c.id)
    : (c.kind === 'schedule' || c.kind === 'webhook') && plan?.project ? href.project(plan.project) : ''
  // env groups are project/name (every environment) or project/environment/name.
  const shortId = (c) => ['project', 'dashboard', 'alert', 'status_page', 'webhook', 'schedule'].includes(c.kind) ? c.id
    : c.kind === 'env_group' ? (c.id.split('/').length === 2 ? `${c.id.split('/')[1]} (all environments)` : c.id.split('/').slice(1).join(' / '))
    : c.id.split('--').slice(1).join(' / ')
  const kindLabel = (k) => k === 'env_group' ? 'env group' : k === 'addon' ? 'add-on' : k === 'alert' ? 'alert rule' : k === 'status_page' ? 'status page' : k === 'schedule' ? 'environment schedule' : k
</script>

<div class="mx-auto max-w-5xl pb-10">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Plan from file</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">Plan from file</h1>
    <HelpLink class="ml-1" key="page.plan" />
  </div>
  <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Paste or upload a <span class="mono">flotila.yaml</span> to see what it would change, then apply exactly that. Export a project (the <span class="text-ink">Code</span> button on its page) to start from what runs now, or <a href={href.importCompose()} class="text-accent hover:underline">import a docker-compose file</a>.</p>

  <form class="card mt-6 overflow-hidden" onsubmit={doPlan}>
    <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
      <label class="btn-ghost h-8 cursor-pointer text-[12.5px]"><Icon name="upload" class="size-3.5" />Upload file
        <input type="file" accept=".yaml,.yml,.json,application/yaml,application/json,text/yaml" class="sr-only" onchange={upload} /></label>
      <label class="sr-only" for="pl-from">Load the export of a project</label>
      <select id="pl-from" bind:value={fromProject} onchange={load} disabled={busy === 'load'} class="h-8 rounded-lg border border-line bg-surface px-2 text-[12.5px]">
        <option value="">{busy === 'load' ? 'Loading…' : 'Start from a project…'}</option>
        {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
      </select>
      {#if file}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { file = ''; plan = null; error = '' }}>Clear</button>{/if}
      <span class="ml-auto text-[11.5px] text-faint">YAML or JSON</span>
    </div>
    <label class="sr-only" for="pl-file">flotila.yaml</label>
    <textarea id="pl-file" bind:value={file} spellcheck="false" autocomplete="off"
      placeholder={'project: sites\nenvironments:\n  production:\n    apps:\n      blog:\n        image: ghost:5.120\n        services:\n          - {name: web, port: 2368}'}
      class="mono block h-[42vh] min-h-56 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink placeholder:text-faint focus:outline-none"></textarea>
    {#if asked?.length}
      <fieldset class="border-t border-line px-4 py-4">
        <legend class="float-left w-full text-[13px] font-medium">Values the file asks for</legend>
        <p class="clear-both text-[12.5px] text-muted">Each <span class="mono">{'${NAME}'}</span> in the file. They are sent with the plan, not kept in this browser.</p>
        <div class="mt-3 grid gap-4 sm:grid-cols-2">
          {#each asked as v (v.name)}
            <Field label={v.name} id="pl-var-{v.name}" hint={v.domain && sys.info?.apps_domain ? `auto: a name under ${sys.info.apps_domain}` : ''}>
              <input id="pl-var-{v.name}" class="input mono" type={v.secret ? 'password' : 'text'} autocomplete="off" spellcheck="false" bind:value={() => value(v), (x) => (given[v.name] = x)} />
            </Field>
          {/each}
        </div>
      </fieldset>
    {/if}
    <div class="flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-line px-4 py-3">
      <span class="flex items-center gap-2.5">
        <Toggle id="pl-prune" bind:checked={prune} label="Delete what the file does not name" />
        <label for="pl-prune" class="text-[13px]">Delete apps, databases and env groups the file does not name <span class="text-faint">(databases keep their data on disk)</span></label>
      </span>
      <button class="btn-primary ml-auto" disabled={busy === 'plan' || !file.trim()}><Icon name="code" class="size-3.5" />{busy === 'plan' ? 'Planning…' : plan && !stale ? 'Plan again' : 'Plan'}</button>
    </div>
  </form>

  {#if error}<p role="alert" class="mt-4 rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}
  {#if notice}<p role="status" class="mt-4 rounded-xl border border-warn/40 bg-warn/5 px-4 py-3 text-[13px] text-warn">{notice}</p>{/if}

  {#if plan}
    <section class="card mt-6 overflow-hidden {stale ? 'opacity-60' : ''}" aria-labelledby="h-plan" aria-live="polite">
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-line px-5 py-3">
        <h2 id="h-plan" class="text-[14px] font-semibold">{applied ? (plan.changes.some((c) => c.error) ? 'Partly applied to' : 'Applied to') : 'Plan for'} <span class="mono">{plan.project}</span></h2>
        {#if plan.changes.length}
          <span class="mono text-[12.5px]"><span class="text-ok">+{n.create}</span> to create · <span class="text-warn">~{n.update}</span> to update · <span class="text-bad">-{n.delete}</span> to delete</span>
        {/if}
        {#if stale}<span class="ml-auto text-[12.5px] text-warn">The file changed since this plan: plan again.</span>{/if}
      </div>
      {#if !plan.changes.length}
        <p class="flex items-center gap-2 px-5 py-5 text-[13.5px] text-muted"><span class="text-ok"><Icon name="check" /></span>No changes: {plan.project} already matches the file.</p>
      {:else}
        <ul class="mono divide-y divide-line text-[12.5px]">
          {#each plan.changes as c, i (c.kind + c.id + i)}
            {@const lk = actionLook[c.action] ?? actionLook.update}
            {@const to = linkOf(c)}
            <li class="flex flex-wrap items-start gap-x-3 gap-y-1 px-5 py-2.5">
              <span class="w-3 shrink-0 text-center font-bold {lk.tone}" aria-hidden="true">{lk.sym}</span>
              <span class="w-20 shrink-0 text-faint">{kindLabel(c.kind)}</span>
              <span class="min-w-0 flex-1">
                {#if to}<a href={to} class="font-medium text-ink hover:text-accent">{shortId(c)}</a>{:else}<span class="font-medium text-ink">{shortId(c)}</span>{/if}
                <span class="sr-only">will be {lk.label}d</span>
                {#if c.fields?.length}<span class="ml-2 inline-flex flex-wrap gap-1 align-middle">{#each c.fields as f (f)}<span class="rounded bg-surface-2 px-1.5 py-px text-[11.5px] text-muted">{f}</span>{/each}</span>{/if}
                {#if c.error}<span class="mt-1 block font-sans text-[12.5px] text-bad">{c.error}</span>{/if}
              </span>
              {#if applied}
                <span class="shrink-0 font-sans text-[12px] {c.done ? 'text-ok' : c.error ? 'text-bad' : 'text-faint'}">{c.done ? 'done' : c.error ? 'failed' : 'not run'}</span>
              {:else if needsAdmin(c)}
                <span class="shrink-0 font-sans text-[11.5px] text-faint">admin</span>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
      {#if plan.notes?.length}
        <ul class="space-y-1 border-t border-line bg-surface-2/40 px-5 py-3 text-[12.5px] text-muted">
          {#each plan.notes as note}<li class="flex gap-2"><span class="text-faint"><Icon name="alert" class="size-3.5" /></span>{note}</li>{/each}
        </ul>
      {/if}
      {#if applied}
        <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-3">
          <p class="text-[12.5px] text-faint">Builds and deploys go on by themselves; their pages show the progress.</p>
          <a class="btn-primary ml-auto" href={href.env(plan.project, fleet.projects.find((p) => p.name === plan.project)?.environments[0] ?? 'production')}>Open {plan.project}</a>
        </div>
      {/if}
      {#if !applied && plan.changes.length}
        <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-3">
          <p class="text-[12.5px] text-faint">{blocked || 'Applies in this order and stops at the first failure. Deploys start as usual.'}</p>
          <button type="button" class="btn-primary ml-auto" disabled={stale || !!blocked || busy === 'apply'} onclick={() => (confirmOpen = true)}>
            <Icon name="rocket" class="size-3.5" />{busy === 'apply' ? 'Applying…' : `Apply ${plural(plan.changes.length, 'change')}`}</button>
        </div>
      {/if}
    </section>
  {/if}
</div>

<Modal bind:open={confirmOpen} title="Apply to {plan?.project}?">
  <span class="mono"><span class="text-ok">+{n.create}</span> · <span class="text-warn">~{n.update}</span> · <span class="text-bad">-{n.delete}</span></span>
  {#if n.delete}<p class="mt-2 text-bad">{plural(n.delete, 'app')} or database{n.delete === 1 ? '' : 's'} will be deleted. Database data stays on disk.</p>{/if}
  <p class="mt-2">Updated apps redeploy. If the server state changes before this runs, nothing is applied and you get a new plan.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    <button type="button" class={n.delete ? 'btn-danger' : 'btn-primary'} onclick={doApply}>Apply</button>
  {/snippet}
</Modal>
