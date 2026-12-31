<script>
  // Templates: everyone sees them and can start one in an environment;
  // admins add, edit and delete their own (built-ins and registry ones are
  // read-only) and manage the registries.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Copy from '../components/Copy.svelte'
  import TemplateSearch from '../components/TemplateSearch.svelte'
  import TemplateCard from '../components/TemplateCard.svelte'
  import TemplateRegistries from '../components/TemplateRegistries.svelte'
  import Field from '../components/form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { nameError } from '../lib/forms.js'
  import { tpl, loadTemplates, templateYAML, exampleTemplate, sourceName, sourceLabel, refOf, searchTemplates, byStars, byTitle, repoHost } from '../lib/templates.svelte.js'

  // deploy: a template ref from the address (#/templates?deploy=official:ghost),
  // as the registry's website links it: Use… opens for it once the list is in.
  let { deploy = '' } = $props()

  loadTemplates(true)
  // Apps deployed from a template whose newer version the check found.
  let tmplUpdates = $state([])
  api.templateUpdates().then((r) => (tmplUpdates = r.filter((u) => u.available))).catch(() => {})
  // A bare ref finds what the server finds: custom, then a registry's,
  // then built in.
  function cardOf(ref) {
    const list = tpl.list ?? []
    if (ref.includes(':')) return list.find((t) => refOf(t) === ref)
    return list.find((t) => t.name === ref && sourceLabel(t) === 'custom')
      ?? list.find((t) => t.name === ref && !['built-in', 'custom'].includes(sourceLabel(t)))
      ?? list.find((t) => t.name === ref && sourceLabel(t) === 'built-in')
  }
  const updatesOf = (t) => tmplUpdates.filter((u) => cardOf(u.ref) === t).length
  const builtinsAll = $derived((tpl.list ?? []).filter((t) => sourceLabel(t) === 'built-in'))
  const builtins = $derived(builtinsAll.filter((t) => !t.shadowed_by))
  const replaced = $derived(builtinsAll.filter((t) => t.shadowed_by))
  const custom = $derived((tpl.list ?? []).filter((t) => sourceLabel(t) === 'custom'))
  // Registry templates grouped by registry, in the server's order.
  const fromRegs = $derived(Object.entries(Object.groupBy((tpl.list ?? []).filter((t) => !['built-in', 'custom'].includes(sourceLabel(t))), (t) => t.source)))

  // ---- search ----
  let q = $state('')
  let sort = $state('stars')
  const sortable = $derived((tpl.list ?? []).some((t) => t.upstream?.stars))
  const searching = $derived(!!q.trim())
  const shown = $derived({
    custom: searchTemplates(custom, q), builtins: searchTemplates(builtins, q),
    regs: fromRegs.map(([reg, list]) => [reg, searchTemplates(sort === 'name' || !sortable ? byTitle(list) : byStars(list), q)]).filter(([, list]) => list.length),
  })
  const found = $derived(shown.custom.length + shown.builtins.length + shown.regs.reduce((n, [, list]) => n + list.length, 0))

  // ---- use: pick where ----
  let useOf = $state(null)
  let useOpen = $state(false)
  let where = $state('')
  const targets = $derived(fleet.projects.flatMap((p) => p.environments.map((e) => `${p.name}/${e}`)))
  // No environment to pick yet: an admin makes the first project right here.
  const noTarget = $derived(fleet.loaded && !targets.length)
  let newProj = $state('')
  let newEnv = $state('production')
  let useTried = $state(false)
  let creating = $state(false)
  let useError = $state('')
  const useErrs = $derived({
    project: nameError(newProj, 'Project name') || (fleet.projects.some((p) => p.name === newProj) ? 'This project exists.' : ''),
    env: nameError(newEnv, 'Environment'),
  })
  function openUse(t) {
    useOf = t; where = targets[0] ?? ''
    newProj = ''; newEnv = 'production'; useTried = false; useError = ''
    useOpen = true
  }
  // Opened from a link before the projects were loaded.
  $effect(() => { if (useOpen && !where && targets.length) where = targets[0] })
  // The ref as given, else a registry template of that name from a registry
  // named otherwise; never a built-in or custom one for a registry ref.
  function findRef(ref) {
    const list = tpl.list ?? []
    const exact = list.find((t) => refOf(t) === ref)
    if (exact || !ref.includes(':')) return exact
    const name = ref.slice(ref.indexOf(':') + 1)
    return list.find((t) => t.name === name && !['built-in', 'custom'].includes(sourceLabel(t)))
  }
  let missing = $state('')
  // A registry this cluster has but without that template: refresh it; the
  // official one missing: add it.
  const missingHint = $derived.by(() => {
    const reg = missing.includes(':') ? missing.slice(0, missing.indexOf(':')) : ''
    if (!reg) return ''
    if ((tpl.list ?? []).some((t) => t.source === reg)) return can.admin() ? ` Refresh the registry ${reg} under Registries below: the template may be newer than its last refresh.` : ''
    if (reg === 'official') return can.admin() ? ' Add the official registry under Registries below, then open the link again.' : ' An admin can add the official registry.'
    return ''
  })
  let handled = ''
  $effect(() => {
    if (!deploy || !tpl.list || handled === deploy) return
    handled = deploy
    const t = findRef(deploy)
    missing = t ? '' : deploy
    if (t && can.deployAny()) openUse(t)
  })
  function useIn(p, e) { useOpen = false; go(href.fromTemplate(p, e, refOf(useOf))) }
  async function doUse(ev) {
    ev?.preventDefault()
    if (!noTarget) { if (where) useIn(...where.split('/')); return }
    useTried = true
    if (creating || useErrs.project || useErrs.env) return
    const p = newProj, e = newEnv
    creating = true; useError = ''
    try {
      await api.putProject(p, { environments: [e] })
      await refresh()
      toast(`Project ${p} created`)
      useIn(p, e)
    } catch (err) { useError = err.message } finally { creating = false }
  }

  // ---- view / edit ----
  let edOpen = $state(false)
  let ed = $state(null) // { mode: 'view'|'new'|'edit', name, src }
  let edError = $state('')
  let saving = $state(false)
  const srcName = $derived(ed ? sourceName(ed.src) : '')
  function openView(t) { ed = { mode: 'view', name: t.name, ref: refOf(t), title: t.title, source: sourceLabel(t), src: templateYAML(t) }; edError = ''; edOpen = true }
  function openNew(from) {
    const src = from ? templateYAML({ ...from, name: `${from.name}-custom`, title: `${from.title} (custom)` }) : exampleTemplate
    ed = { mode: 'new', name: '', src }; edError = ''; edOpen = true
  }
  async function openEdit(t) {
    // The list may be older than the store: edit what GET returns now.
    let cur = t
    try { cur = await api.template(t.name) } catch {}
    ed = { mode: 'edit', name: t.name, src: templateYAML(cur) }; edError = ''; edOpen = true
  }
  async function save() {
    edError = ''
    const n = srcName
    if (!n) { edError = 'The template needs a top-level name: line.'; return }
    if (ed.mode === 'edit' && n !== ed.name) { edError = `Renaming is not supported here: keep name: ${ed.name}, or add a new template.`; return }
    if (ed.mode === 'new' && custom.concat(builtinsAll).some((t) => t.name === n)) { edError = `A template named ${n} already exists.`; return }
    saving = true
    try {
      await api.putTemplate(n, ed.src)
      toast(ed.mode === 'new' ? `Added template ${n}` : `Saved template ${n}`)
      edOpen = false
      loadTemplates(true)
    } catch (e) { edError = e.message } finally { saving = false }
  }
  function onKey(e) {
    // Tab indents in the editor (Esc then Tab leaves it).
    if (e.key !== 'Tab' || e.shiftKey || ed.mode === 'view') return
    e.preventDefault()
    const el = e.currentTarget, a = el.selectionStart
    ed.src = ed.src.slice(0, a) + '  ' + ed.src.slice(el.selectionEnd)
    queueMicrotask(() => el.setSelectionRange(a + 2, a + 2))
  }

  // ---- delete ----
  let delOf = $state(null)
  let delOpen = $state(false)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try { await api.deleteTemplate(delOf.name); toast(`Deleted template ${delOf.name}`); delOpen = false; loadTemplates(true) }
    catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
</script>

<div class="mx-auto max-w-5xl">
  <div class="flex flex-wrap items-end justify-between gap-3">
    <div>
      <div>
        <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">Templates</h1>
        <HelpLink class="ml-1" key="page.templates" />
      </div>
      <p class="mt-1 max-w-2xl text-muted">An app with its database in one step. Start one from an environment with <b class="font-medium text-ink">From template</b>, or here.</p>
    </div>
    {#if can.admin()}<button type="button" class="btn-primary" onclick={() => openNew()}><Icon name="plus" class="size-3.5" />New template</button>{/if}
  </div>
  {#if missing}
    <div class="mt-4 rounded-xl border border-warn/40 bg-warn/10 p-4 text-[13px]" role="status">
      <p>The template <span class="mono">{missing}</span> is not in this cluster.{missingHint}</p>
    </div>
  {/if}
  {#if tmplUpdates.length}
    <section class="mt-4 rounded-xl border border-accent/30 bg-accent/[.06] p-4 text-[13px]" aria-labelledby="h-tmpl-updates">
      <h2 id="h-tmpl-updates" class="font-medium">Template updates · {tmplUpdates.length}</h2>
      <p class="mt-0.5 text-muted">Apps deployed from an older version of their template. Open one to review what the update changes.</p>
      <ul class="mt-2 flex flex-wrap gap-2">
        {#each tmplUpdates as u (u.app)}
          <li><a class="chip hover:border-accent/50" href={href.app(u.app)}><span class="mono">{u.app}</span><span class="text-muted">{u.template} {u.version || '–'} → {u.available === 'changed' ? 'changed' : u.available}</span></a></li>
        {/each}
      </ul>
    </section>
  {/if}
  {#if tpl.error && tpl.list}<ErrorState error={tpl.error} retry={() => loadTemplates(true)} what="the templates" compact class="mt-4" />{/if}

  {#if !tpl.list}
    {#if tpl.error}<ErrorState error={tpl.error} retry={() => loadTemplates(true)} what="the templates" class="mt-6" />{:else}<Skeleton kind="cards" rows={6} h="h-44" class="mt-6" />{/if}
  {:else}
    {#snippet grid(list)}
      <ul class="mt-3 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {#each list as t (refOf(t))}
          <li class="flex">
            <TemplateCard {t} updates={updatesOf(t)}>
              {#if can.deployAny()}<button type="button" class="btn-primary h-8 px-3 text-[12.5px]" onclick={() => openUse(t)}><Icon name="rocket" class="size-3.5" />Use…</button>{/if}
              {#if can.admin() && sourceLabel(t) === 'custom'}
                <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" onclick={() => openEdit(t)}>Edit</button>
                <button type="button" class="btn-ghost ml-auto size-8 px-0 text-faint hover:text-bad" aria-label="Delete {t.title}" title="Delete" onclick={() => { delOf = t; delOpen = true }}><Icon name="x" class="size-4" /></button>
              {:else}
                <button type="button" class="btn-ghost h-8 px-3 text-[12.5px]" onclick={() => openView(t)}><Icon name="code" class="size-3.5" />Source</button>
              {/if}
              {#if t.upstream?.repo}<a class="btn-ghost h-8 px-3 text-[12.5px]" href={t.upstream.repo} target="_blank" rel="noreferrer" aria-label="{t.title} on {repoHost(t.upstream.repo)}"><Icon name="external" class="size-3.5" />{repoHost(t.upstream.repo)}</a>{/if}
            </TemplateCard>
          </li>
        {/each}
      </ul>
    {/snippet}

    <TemplateSearch bind:value={q} bind:sort {sortable} {found} class="mt-6" />

    {#if !searching || shown.custom.length}
    <section class="mt-8" aria-labelledby="h-custom">
      <h2 id="h-custom" class="label">Custom · {shown.custom.length}</h2>
      {#if custom.length}
        {@render grid(shown.custom)}
      {:else}
        <div class="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-dashed border-line-strong p-4">
          <p class="text-[13px] text-muted">No custom templates yet.{can.admin() ? ' Write one in YAML, or copy a built-in one from its source.' : ' An admin can add them.'}</p>
          {#if can.admin()}<button type="button" class="btn-outline" onclick={() => openNew()}><Icon name="plus" class="size-3.5" />New template</button>{/if}
        </div>
      {/if}
    </section>
    {/if}

    {#each shown.regs as [reg, list] (reg)}
      <section class="mt-8" aria-labelledby="h-reg-{reg}">
        <h2 id="h-reg-{reg}" class="label">From {reg} · {list.length}</h2>
        {@render grid(list)}
      </section>
    {/each}

    {#if !searching || shown.builtins.length}
    <section class="mt-8" aria-labelledby="h-builtin">
      <h2 id="h-builtin" class="label">Built in · {shown.builtins.length}</h2>
      {#if replaced.length && !searching}<p class="mt-1 text-[12.5px] text-faint">Replaced by registry templates of the same name: {replaced.map((t) => `${t.title} (${t.shadowed_by})`).join(', ')}. They come back when the registry is removed.</p>{/if}
      {#if shown.builtins.length}{@render grid(shown.builtins)}{/if}
    </section>
    {/if}
  {/if}

  <TemplateRegistries onchange={() => loadTemplates(true)} />
</div>

<Modal bind:open={useOpen} title="Use {useOf?.title}">
  {#if noTarget && can.admin()}
    <form id="tu-form" class="grid gap-4 text-ink" onsubmit={doUse} novalidate>
      <p class="text-[13px] text-muted">Apps live in an environment of a project. There is none yet, so name the first one.</p>
      <Field label="Project" id="tu-project" error={useTried ? useErrs.project : ''} hint="Part of every app's address, e.g. shop.">
        <!-- svelte-ignore a11y_autofocus -->
        <input id="tu-project" class="input mono" bind:value={newProj} placeholder="shop" autocomplete="off" spellcheck="false" autofocus
          aria-invalid={useTried && !!useErrs.project} aria-describedby={useTried && useErrs.project ? 'tu-project-err' : 'tu-project-hint'} />
      </Field>
      <Field label="Environment" id="tu-env" error={useTried ? useErrs.env : ''} hint="More can be added in the project's settings.">
        <input id="tu-env" class="input mono" bind:value={newEnv} autocomplete="off" spellcheck="false"
          aria-invalid={useTried && !!useErrs.env} aria-describedby={useTried && useErrs.env ? 'tu-env-err' : 'tu-env-hint'} />
      </Field>
      {#if useError}<p role="alert" class="text-[12.5px] text-bad">{useError}</p>{/if}
    </form>
  {:else if noTarget}
    <p>There is no project you can deploy to yet. Ask an admin to create one or to give you access.</p>
  {:else}
    <form id="tu-form" onsubmit={doUse}>
      <label for="tu-where" class="mb-1.5 block text-[13px] font-medium text-ink">Environment</label>
      <select id="tu-where" class="input" bind:value={where}>
        {#each fleet.projects as p (p.name)}
          <optgroup label={p.name}>{#each p.environments as e (e)}<option value="{p.name}/{e}">{p.name} / {e}</option>{/each}</optgroup>
        {/each}
      </select>
    </form>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (useOpen = false)}>{noTarget && !can.admin() ? 'Close' : 'Cancel'}</button>
    {#if !noTarget}
      <button type="submit" form="tu-form" class="btn-primary" disabled={!where}>Continue</button>
    {:else if can.admin()}
      <button type="submit" form="tu-form" class="btn-primary" disabled={creating}>{creating ? 'Creating…' : 'Create project and continue'}</button>
    {/if}
  {/snippet}
</Modal>

<Modal bind:open={edOpen} xl title={ed?.mode === 'new' ? 'New template' : ed?.mode === 'edit' ? `Edit ${ed?.name}` : `${ed?.title ?? ''} (${ed?.source === 'built-in' ? 'built in' : `from ${ed?.source}`})`}>
  {#if ed}
    {#if ed.mode === 'view'}
      <p class="mb-2 text-[13px]">{ed.source === 'built-in' ? 'Built-in' : 'Registry'} templates are read-only. To change one, start a custom template from it.{#if ed.source !== 'built-in'}{' '}Deploy it as <span class="mono">{ed.ref}</span>.{/if}</p>
    {:else}
      <p class="mb-2 text-[13px]">A fragment of a <span class="mono">flotila.yaml</span> environment with <span class="mono">${'{'}param{'}'}</span> placeholders; <span class="mono">${'{'}name{'}'}</span> is the instance name. Secret params get a random value when left empty (64 hex characters, or <span class="mono">length</span> of them). Built-in names are reserved.</p>
    {/if}
    <label for="tp-src" class="sr-only">Template source (YAML)</label>
    <textarea id="tp-src" class="input mono h-[min(52vh,460px)] w-full resize-y py-2.5 text-[12.5px] leading-relaxed" spellcheck="false"
      readonly={ed.mode === 'view'} bind:value={ed.src} onkeydown={onKey} aria-describedby={edError ? 'tp-src-err' : undefined}></textarea>
    {#if edError}<p id="tp-src-err" role="alert" class="mt-2 text-[12.5px] text-bad">{edError}</p>{/if}
  {/if}
  {#snippet footer()}
    {#if ed?.mode === 'view'}
      <span class="mr-auto"><Copy text={ed.src} label="Copy source" /></span>
      {#if can.admin()}<button type="button" class="btn-outline" onclick={() => openNew(tpl.list.find((t) => refOf(t) === ed.ref))}>Copy as custom…</button>{/if}
      <button type="button" class="btn-primary" onclick={() => (edOpen = false)}>Close</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (edOpen = false)}>Cancel</button>
      <button type="button" class="btn-primary" disabled={saving} onclick={save}>{saving ? 'Saving…' : ed?.mode === 'new' ? 'Add template' : 'Save'}</button>
    {/if}
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete template {delOf?.name}?">
  <p>Apps already deployed from it stay as they are (and keep the label <span class="mono">template={delOf?.name}</span>).</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={deleting} onclick={doDelete}>{deleting ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
