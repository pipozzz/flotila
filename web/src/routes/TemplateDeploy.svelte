<script>
  // New from template: pick one (gallery), name the instance, fill its
  // settings, preview what it creates, deploy, land on the new app.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Field from '../components/form/Field.svelte'
  import TemplateSearch from '../components/TemplateSearch.svelte'
  import TemplateCard from '../components/TemplateCard.svelte'
  import TemplateLogo from '../components/TemplateLogo.svelte'
  import TemplateUpstream from '../components/TemplateUpstream.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import DraftBanner from '../components/DraftBanner.svelte'
  import { nameError } from '../lib/forms.js'
  import { sys } from '../lib/system.svelte.js'
  import { untrack } from 'svelte'
  import { actionLook } from '../lib/plan.js'
  import { tpl, loadTemplates, setNote, linkify, refOf, usable, sourceLabel, searchTemplates, byStars, byTitle } from '../lib/templates.svelte.js'

  let { project, env, template: tname } = $props()

  loadTemplates(true)
  // By ref ("registry:name" or a name); a bare name prefers what the server
  // would deploy: custom, a registry, then built in.
  let q = $state('')
  let sort = $state('stars')
  const sortable = $derived((tpl.list ?? []).some((x) => x.upstream?.stars))
  const found = $derived(searchTemplates(!sortable ? usable(tpl.list) : (sort === 'name' ? byTitle : byStars)(usable(tpl.list)), q))
  const t = $derived(tname ? tpl.list?.find((x) => refOf(x) === tname && !x.shadowed_by) ?? usable(tpl.list).find((x) => x.name === tname) : null)
  const proj = $derived(fleet.projects.find((p) => p.name === project))

  // Names already used in this environment (apps and databases share them).
  const taken = $derived(new Set([...fleet.apps, ...fleet.dbs].filter((x) => x.project === project && x.environment === env).map((x) => x.name)))

  let name = $state('')
  let values = $state({})
  // The template's notes with the form's values as they are typed (#608):
  // a value not given yet, or a secret one, is a placeholder named after
  // its field rather than a raw ${domain}.
  const noteParts = $derived.by(() => {
    if (!t?.notes) return []
    const out = []
    let last = 0
    for (const m of t.notes.matchAll(/\$\{([a-z_][a-z0-9_]*)\}/g)) {
      out.push({ text: t.notes.slice(last, m.index) })
      last = m.index + m[0].length
      const k = m[1], p = t.params?.find((x) => x.name === k)
      const label = k === 'name' ? 'instance name' : (p?.title || k).toLowerCase()
      const v = k === 'name' ? name.trim() : values[k]?.trim() || p?.default
      if (p?.secret) out.push({ hole: label, title: 'The value you set in the form (not shown)' })
      else if (v) out.push({ text: v })
      else if (p || k === 'name') out.push({ hole: label, title: 'Filled in from the form' })
      else out.push({ text: m[0] })
    }
    out.push({ text: t.notes.slice(last) })
    return out
  })
  let tried = $state(false)
  let busy = $state('') // 'preview' | 'deploy'
  let error = $state('')
  let nameTaken = $state('') // 409 from the server
  let result = $state(null) // { plan, notes, dry, key }
  let shown = $state({}) // secret param → visible

  // Reset the form when another template is picked.
  let formFor = ''
  $effect(() => {
    if (!t || formFor === refOf(t)) return
    formFor = refOf(t)
    values = Object.fromEntries((t.params ?? []).map((p) => [p.name, p.options?.length ? (p.default || p.options[0]) : '']))
    name = taken.has(t.name) || taken.has(`${t.name}-db`) ? '' : t.name
    result = null; error = ''; nameTaken = ''; tried = false
  })

  // The apps domain (#602): a "domain" param starts as the instance's name
  // under it (editable; replaced while it is the one filled in).
  let autoDomain = ''
  let autoTimer
  $effect(() => {
    if (!t || !sys.info?.apps_domain || !(t.params ?? []).some((p) => p.name === 'domain') || nameError(name)) return
    const n = name
    clearTimeout(autoTimer)
    autoTimer = setTimeout(async () => {
      let domain = ''
      try { ({ domain } = await api.suggestDomain(project, env, n)) } catch { return }
      const cur = untrack(() => values.domain ?? '')
      if (domain && (!cur.trim() || cur === autoDomain)) { values.domain = domain; autoDomain = domain }
    }, 300)
    return () => clearTimeout(autoTimer)
  })

  // What the instance creates, from the template's keys.
  const creates = $derived(!t ? [] : [
    ...Object.keys(t.addons ?? {}).map((k) => ({ kind: 'addon', n: k.replaceAll('${name}', name || '…') })),
    ...Object.keys(t.apps ?? {}).map((k) => ({ kind: 'app', n: k.replaceAll('${name}', name || '…') })),
  ])
  const clash = $derived(name && busy !== 'deploy' ? creates.filter((c) => taken.has(c.n)).map((c) => c.n) : [])
  const errs = $derived(!t ? {} : {
    ...(nameError(name, 'Name') ? { name: nameError(name, 'Name') } : clash.length ? { name: `Already in ${env}: ${clash.join(', ')}.` } : nameTaken ? { name: nameTaken } : {}),
    ...Object.fromEntries((t.params ?? []).filter((p) => p.required && !p.default && !p.secret && !values[p.name]?.trim()).map((p) => [p.name, `${p.title || p.name} is required.`])),
  })
  const key = $derived(JSON.stringify([tname, name, values]))
  const stale = $derived(!!result?.dry && result.key !== key)

  function body(dry) {
    const params = Object.fromEntries(Object.entries(values).map(([k, v]) => [k, v.trim()]).filter(([, v]) => v))
    return { project, environment: env, name, params, ...(dry ? { dry_run: true } : {}) }
  }

  async function run(dry) {
    tried = true
    if (Object.keys(errs).length) return
    busy = dry ? 'preview' : 'deploy'; error = ''
    const k = key
    try {
      const r = await api.deployTemplate(refOf(t), body(dry))
      if (dry) { result = { ...r, dry: true, key: k }; return }
      draft.clear()
      await refresh()
      const changes = r.plan?.changes ?? []
      const app = changes.find((c) => c.kind === 'app' && c.id.endsWith(`--${name}`)) ?? changes.find((c) => c.kind === 'app')
      toast(`${t.title} ${name} is deploying`)
      if (app) { setNote(app.id, r.notes); go(href.app(app.id)) } else result = { ...r, dry: false, key: k }
    } catch (e) {
      if (e.status === 409) { nameTaken = e.message; result = null }
      else if (e.status === 422 && e.body?.plan) { result = { ...e.body, dry: false, key: k, failed: true }; error = 'The deploy stopped at the first failing change. The changes marked done stay; delete them or fix the cause and finish by hand.'; refresh() }
      else error = e.message
    } finally { busy = '' }
  }
  $effect(() => { name; nameTaken = '' })

  const short = (id) => id.split('--').at(-1)
  const linkOf = (c) => {
    if (result?.dry) return null
    if (c.kind === 'app' && fleet.apps.some((a) => a.id === c.id)) return href.app(c.id)
    if (c.kind === 'addon' && fleet.dbs.some((d) => d.id === c.id)) return href.db(c.id)
    return null
  }

  // A draft of the settings while they are filled (#733), per template;
  // secret settings are left out (empty ones are generated).
  const draft = untrack(() => useDraft({
    form: 'template', id: `${project}/${env}/${tname ?? ''}`, ready: () => !!t && !!tname,
    secrets: 'secret settings',
    snapshot: () => ({ name, values: Object.fromEntries(Object.entries(values).filter(([k]) => !t?.params?.find((p) => p.name === k)?.secret)) }),
    restore: (d) => {
      if (typeof d.name === 'string') name = d.name
      for (const [k, v] of Object.entries(d.values ?? {})) if (typeof v === 'string' && t?.params?.some((p) => p.name === k && !p.secret)) values[k] = v
    },
  }))
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.env(project, env)} class="hover:text-ink">{project}</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.env(project, env)} class="hover:text-ink">{env}</a><Icon name="chevron" class="size-3 text-faint" />
    {#if t}<a href={href.fromTemplate(project, env)} class="hover:text-ink">Templates</a><Icon name="chevron" class="size-3 text-faint" /><span aria-current="page" class="text-ink">{t.title}</span>
    {:else}<span aria-current="page" class="text-ink">New from template</span>{/if}
  </nav>

  {#if !proj || !proj.environments.includes(env)}
    <p class="mt-6 text-muted">Environment <b>{project}/{env}</b> does not exist or you have no access to it.</p>
  {:else if !tname}
    <!-- Gallery -->
    <div class="mt-1.5 flex flex-wrap items-end justify-between gap-3">
      <div>
        <div>
          <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">New from template</h1>
          <HelpLink class="ml-1" key="page.templates" />
        </div>
        <p class="mt-1 text-muted">An app with its database in one step, labelled for rollouts. Afterwards it is an ordinary app.</p>
      </div>
      {#if can.admin()}<a href={href.templates()} class="btn-outline"><Icon name="settings" class="size-3.5" />Manage templates</a>{/if}
    </div>
    {#if tpl.error && tpl.list}<ErrorState error={tpl.error} retry={() => loadTemplates(true)} what="the templates" compact class="mt-4" />{/if}
    {#if !tpl.list}
      {#if tpl.error}<ErrorState error={tpl.error} retry={() => loadTemplates(true)} what="the templates" class="mt-6" />{:else}<Skeleton kind="cards" rows={6} h="h-44" class="mt-6" />{/if}
    {:else}
      <TemplateSearch bind:value={q} bind:sort {sortable} found={found.length} class="mt-6" />
      <ul class="mt-4 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {#each found as x, i (refOf(x))}
          <li class="animate-rise" style="animation-delay:{Math.min(i, 8) * 40}ms"><TemplateCard t={x} href={href.fromTemplate(project, env, refOf(x))} /></li>
        {/each}
      </ul>
    {/if}
  {:else if !tpl.list}
    {#if tpl.error}<ErrorState error={tpl.error} retry={() => loadTemplates(true)} what="the template" class="mt-6" />{:else}<Skeleton rows={4} class="mt-6" />{/if}
  {:else if !t}
    <p class="mt-6 text-muted">There is no template <b>{tname}</b>. <a class="text-accent hover:underline" href={href.fromTemplate(project, env)}>See all templates</a>.</p>
  {:else}
    <!-- Form -->
    <div class="mt-1.5 flex items-center gap-3">
      <TemplateLogo {t} class="size-11 text-[17px]" />
      <div class="min-w-0">
        <div>
          <h1 class="inline text-[26px] font-semibold leading-tight tracking-tight">New {t.title}</h1>
          <HelpLink class="ml-1" key="page.templates" />
        </div>
        <p class="text-muted">into <span class="mono">{project}/{env}</span> · {sourceLabel(t) === 'built-in' ? 'built in' : sourceLabel(t) === 'custom' ? 'custom template' : `from ${t.source}`}{t.version ? ` · v${t.version.replace(/^v/, '')}` : ''}</p>
      </div>
    </div>
    {#if t.description}<p class="mt-3 max-w-2xl text-[14px] text-muted">{t.description}</p>{/if}
    {#if t.upstream}<TemplateUpstream u={t.upstream} class="mt-3" />{/if}
    <DraftBanner {draft} kind="template" />

    <div class="mt-6 grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_300px]">
      <form class="card space-y-5 p-5 sm:p-6" onsubmit={(e) => { e.preventDefault(); run(true) }} novalidate {@attach draft.track}>
        <Field label="Instance name" id="tp-name" error={tried || nameTaken || clash.length ? errs.name : ''}
          hint="Names the app{Object.keys(t.addons ?? {}).length ? ' and its database' : ''}. Lowercase letters, digits and dashes.">
          <input id="tp-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" placeholder="e.g. news"
            aria-invalid={!!errs.name && (tried || !!clash.length)} aria-describedby={errs.name ? 'tp-name-err' : 'tp-name-hint'} />
        </Field>
        {#each t.params ?? [] as p (p.name)}
          {@const id = `tp-p-${p.name}`}
          {@const hint = [p.description, p.default ? `Default: ${p.default}` : '', p.secret ? 'Never shown again after deploy.' : '', p.name === 'domain' && sys.info?.apps_domain && values.domain?.endsWith('.' + sys.info.apps_domain) ? `Under the cluster's apps domain: works at once, no DNS record` : ''].filter(Boolean).join(' · ')}
          <Field label={p.title || p.name} {id} optional={!p.required || !!p.default || p.secret} error={tried ? errs[p.name] : ''} {hint}>
            {#if p.secret}
              <div class="relative">
                <input {id} class="input mono pr-10" type={shown[p.name] ? 'text' : 'password'} bind:value={values[p.name]} autocomplete="new-password" spellcheck="false"
                  placeholder="generated if empty" aria-describedby={hint ? `${id}-hint` : undefined} />
                <button type="button" class="absolute right-1 top-1/2 flex size-8 -translate-y-1/2 items-center justify-center rounded-md text-faint hover:text-ink"
                  aria-label={shown[p.name] ? 'Hide' : 'Show'} aria-pressed={!!shown[p.name]} onclick={() => (shown[p.name] = !shown[p.name])}><Icon name="eye" class="size-4" /></button>
              </div>
            {:else if p.options?.length}
              <select {id} class="input" bind:value={values[p.name]} aria-describedby={hint ? `${id}-hint` : undefined}>
                {#each p.options as o (o)}<option value={o}>{o === 'true' ? 'Yes' : o === 'false' ? 'No' : o}</option>{/each}
              </select>
            {:else}
              <input {id} class="input" bind:value={values[p.name]} autocomplete="off" spellcheck="false" placeholder={p.default ?? ''}
                aria-invalid={tried && !!errs[p.name]} aria-describedby={tried && errs[p.name] ? `${id}-err` : hint ? `${id}-hint` : undefined} />
            {/if}
          </Field>
        {/each}

        {#if error}<p role="alert" class="rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}

        <div class="flex flex-wrap items-center gap-2 border-t border-line pt-5">
          {#if !can.deploy(project)}<p class="text-[12.5px] text-faint">Deploying needs the deployer role.</p>{/if}
          <button type="submit" class="btn-outline ml-auto" disabled={!!busy}><Icon name="eye" class="size-3.5" />{busy === 'preview' ? 'Checking…' : 'Preview'}</button>
          <button type="button" class="btn-primary" disabled={!!busy || !can.deploy(project)} onclick={() => run(false)}><Icon name="rocket" class="size-3.5" />{busy === 'deploy' ? 'Deploying…' : 'Deploy'}</button>
        </div>
      </form>

      <aside class="space-y-4 lg:sticky lg:top-20">
        <section class="card p-4" aria-labelledby="h-creates">
          <h2 id="h-creates" class="label">Creates</h2>
          <ul class="mt-2 space-y-1.5 text-[13px]">
            {#each creates as c (c.kind + c.n)}
              <li class="flex items-center gap-2"><span class="text-ok" aria-hidden="true">+</span><Icon name={c.kind === 'app' ? 'box' : 'db'} class="size-3.5 text-faint" /><span class="mono min-w-0 truncate {clash.includes(c.n) ? 'text-bad' : ''}">{c.n}</span><span class="ml-auto text-[11.5px] text-faint">{c.kind}</span></li>
            {/each}
          </ul>
          <p class="mt-3 text-[12px] text-faint">Label <span class="mono">template={t.name}</span>{#if t.version}{' '}(and <span class="mono">template-version</span>){/if} on the app, so a rollout can upgrade every {t.title} at once.</p>
        </section>
        {#if t.notes}
          <section class="card p-4 text-[12.5px] text-muted" aria-labelledby="h-after">
            <h2 id="h-after" class="label">After the deploy</h2>
            <p class="mt-2">{#each noteParts as part, i (i)}{#if part.hole}<span class="rounded bg-surface-2 px-0.5 font-medium text-muted" title={part.title}>{part.hole}</span>{:else}{part.text}{/if}{/each}</p>
          </section>
        {/if}
      </aside>
    </div>

    {#if result}
      <section class="card mt-6 overflow-hidden {stale ? 'opacity-60' : ''}" aria-labelledby="h-res" aria-live="polite">
        <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
          <h2 id="h-res" class="text-[14px] font-semibold">{result.dry ? 'Preview' : result.failed ? 'Partly deployed' : 'Deployed'}</h2>
          {#if stale}<span class="ml-auto text-[12.5px] text-warn">The form changed since this preview.</span>{/if}
        </div>
        <ul class="mono divide-y divide-line text-[12.5px]">
          {#each result.plan?.changes ?? [] as c, i (c.kind + c.id + i)}
            {@const lk = actionLook[c.action] ?? actionLook.create}
            {@const to = linkOf(c)}
            <li class="flex flex-wrap items-start gap-x-3 gap-y-1 px-5 py-2.5">
              <span class="w-3 shrink-0 text-center font-bold {lk.tone}" aria-hidden="true">{lk.sym}</span>
              <span class="w-16 shrink-0 text-faint">{c.kind === 'addon' ? 'add-on' : c.kind}</span>
              <span class="min-w-0 flex-1">
                {#if to}<a href={to} class="font-medium text-ink hover:text-accent">{short(c.id)}</a>{:else}<span class="font-medium text-ink">{short(c.id)}</span>{/if}
                <span class="sr-only">{result.dry ? `will be ${lk.label}d` : ''}</span>
                {#if c.error}<span class="mt-1 block font-sans text-[12.5px] text-bad">{c.error}</span>{/if}
              </span>
              {#if !result.dry}<span class="shrink-0 font-sans text-[12px] {c.done ? 'text-ok' : c.error ? 'text-bad' : 'text-faint'}">{c.done ? 'done' : c.error ? 'failed' : 'not run'}</span>{/if}
            </li>
          {/each}
        </ul>
        {#if result.notes}
          <p class="flex gap-2 border-t border-line bg-surface-2/40 px-5 py-3 text-[13px] text-muted">
            <span class="mt-0.5 text-faint"><Icon name="alert" class="size-3.5" /></span>
            <span>{#each linkify(result.notes) as part}{#if part.url}<a href={part.url} target="_blank" rel="noopener noreferrer" class="text-accent hover:underline">{part.url}</a>{:else}{part.text}{/if}{/each}</span>
          </p>
        {/if}
        {#if result.dry}
          <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-3">
            <p class="text-[12.5px] text-faint">Secrets left empty get a new random value on deploy, not the one used for this preview.</p>
            <button type="button" class="btn-primary ml-auto" disabled={stale || !!busy || !can.deploy(project)} onclick={() => run(false)}><Icon name="rocket" class="size-3.5" />Deploy</button>
          </div>
        {/if}
      </section>
    {/if}
  {/if}
</div>
