<script>
  // The deploy button (#750): #/new?repo=<url>[&ref=][&path=]. The server
  // reads the repository (through a connection that sees it, or publicly)
  // and works out the stack like flotila init: Dockerfile or Railpack, the
  // port, a database the code expects. A flotila.yaml next to the code
  // wins: a project file goes to plan and apply, an app's repository
  // config becomes the app's config_path. One click creates the project
  // (admins), the database and the app; the app's first build starts.
  import { untrack } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Copy from '../components/Copy.svelte'
  import Field from '../components/form/Field.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { setDraft } from '../lib/plan.js'
  import { nameError } from '../lib/forms.js'
  import { dbKind } from '../lib/format.js'
  import { sys } from '../lib/system.svelte.js'
  import { badgeSnippets, stackLabel, viaLabel } from '../lib/deploybutton.js'

  let { repo: r0 = '', ref: ref0 = '', path: path0 = '', project: p0 = '', env: e0 = '' } = $props()

  let repoIn = $state(untrack(() => r0))
  let refIn = $state(untrack(() => ref0))
  let pathIn = $state(untrack(() => path0))
  let found = $state(null) // GET /api/detect's answer
  let detectErr = $state(null)
  let detecting = $state(false)

  let project = $state(untrack(() => p0))
  let env = $state(untrack(() => e0) || 'production')
  let name = $state('')
  let port = $state(8080)
  let domain = $state('')
  let withDB = $state(true)
  let useConfig = $state(true) // a project file in the repository: plan it
  let tried = $state(false)
  let busy = $state(false)
  let error = $state('')

  async function detect(e) {
    e?.preventDefault()
    if (!repoIn.trim()) return
    detecting = true; detectErr = null; found = null; error = ''
    try {
      const q = { repo: repoIn.trim() }
      if (refIn.trim()) q.ref = refIn.trim()
      if (pathIn.trim()) q.path = pathIn.trim()
      const d = await api.detectRepo(q)
      found = d
      name = d.name
      if (!untrack(() => project)) project = fleet.projects.some((p) => p.name === d.name) || can.admin() ? d.name : (fleet.projects[0]?.name ?? d.name)
      port = d.app?.services?.[0]?.port ?? d.stack.port
      withDB = !!d.database
      useConfig = d.config?.kind === 'project'
      // Keep the address bar shareable: #/new?repo=… opens this again.
      const h = '#/new?' + new URLSearchParams(q).toString()
      if (location.hash !== h) history.replaceState(null, '', h)
    } catch (err) {
      detectErr = err
    } finally { detecting = false }
  }
  if (untrack(() => r0)) detect()

  const proj = $derived(fleet.projects.find((p) => p.name === project))
  const newProject = $derived(!!project && !proj)
  const dbName = $derived(`${name}-db`)
  const taken = $derived(new Set([...fleet.apps, ...fleet.dbs].filter((x) => x.project === project && x.environment === env).map((x) => x.name)))
  const errs = $derived({
    ...(nameError(project, 'Project') ? { project: nameError(project, 'Project') } : newProject && !can.admin() ? { project: 'A new project needs an admin: pick one of yours.' } : {}),
    ...(nameError(env, 'Environment') ? { env: nameError(env, 'Environment') } : proj && !proj.environments.includes(env) ? { env: `${project} has no environment ${env} (add it in the project's settings).` } : {}),
    ...(nameError(name, 'Name') ? { name: nameError(name, 'Name') } : taken.has(name) ? { name: `${name} exists in ${project}/${env}.` } : {}),
    ...(!(port >= 1 && port <= 65535) ? { port: 'A port from 1 to 65535.' } : {}),
    ...(domain && !/^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/.test(domain.trim()) ? { domain: 'A domain name like shop.example.com.' } : {}),
  })
  const canCreate = $derived(newProject ? can.admin() : can.deploy(project))

  // The apps domain (#602) gives a name that works at once.
  let autoDomain = ''
  let timer
  $effect(() => {
    if (!found || !sys.info?.apps_domain || !proj || nameError(name) || !proj.environments.includes(env)) return
    const [p, e, n] = [project, env, name]
    clearTimeout(timer)
    timer = setTimeout(async () => {
      let d = ''
      try { ({ domain: d } = await api.suggestDomain(p, e, n)) } catch { return }
      const cur = untrack(() => domain)
      if (d && (!cur.trim() || cur === autoDomain)) { domain = d; autoDomain = d }
    }, 300)
    return () => clearTimeout(timer)
  })

  async function planConfig() {
    tried = true
    if (errs.project || errs.env) return
    busy = true; error = ''
    try {
      const q = { repo: found.repo, ref: found.ref, project, environment: env }
      if (found.path) q.path = found.path
      const d = await api.detectRepo(q)
      if (!d.config?.file) throw new Error(d.config?.error || 'The repository has no project file any more.')
      setDraft(d.config.file, true)
      go(href.plan())
    } catch (err) { error = err.message } finally { busy = false }
  }

  async function create(e) {
    e.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    busy = true; error = ''
    const appID = `${project}--${env}--${name}`
    const dbID = `${project}--${env}--${dbName}`
    try {
      if (newProject) {
        await api.putProject(project, { description: '', environments: [env] })
      }
      if (withDB && found.database && !taken.has(dbName)) {
        await api.putDB(dbID, { kind: found.database.kind, ...(dbKind[found.database.kind]?.noBackup ? {} : { backup: { schedule: '0 3 * * *', keep_daily: 14 } }) })
      }
      const body = $state.snapshot(found.app)
      body.services[0].port = Number(port)
      if (domain.trim()) body.services[0].domains = [domain.trim()]
      if (withDB && found.database) body.addons = [{ addon: dbID }]
      await api.putApp(appID, body)
      await refresh()
      toast(`${name} is building from ${found.repo.replace(/^https:\/\//, '')}`)
      go(href.app(appID))
    } catch (err) {
      error = err.message
      refresh()
    } finally { busy = false }
  }

  const snippets = $derived(found ? badgeSnippets(found.repo, found.path, location.origin) : null)
</script>

<div class="mx-auto max-w-5xl pb-10">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <span class="text-ink" aria-current="page">Deploy a repository</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">Deploy a repository</h1>
    <HelpLink class="ml-1" key="page.deployRepo" />
  </div>
  <p class="mt-1 max-w-2xl text-[13.5px] text-muted">flotila reads the repository's files (nothing from it runs here) and works out how to build and run it: its Dockerfile or Railpack, the port, a database the code expects. A <span class="mono">flotila.yaml</span> next to the code wins.</p>

  <form class="card mt-6 p-4" onsubmit={detect} novalidate>
    <div class="grid gap-4 sm:grid-cols-[minmax(0,1fr)_160px_200px_auto] sm:items-end">
      <Field label="Repository" id="dr-repo">
        <input id="dr-repo" class="input mono" bind:value={repoIn} autocomplete="off" spellcheck="false" placeholder="https://github.com/you/app" aria-describedby="dr-repo-about" />
      </Field>
      <Field label="Branch" id="dr-ref" optional>
        <input id="dr-ref" class="input mono" bind:value={refIn} autocomplete="off" spellcheck="false" placeholder="default" />
      </Field>
      <Field label="Directory" id="dr-path" optional>
        <input id="dr-path" class="input mono" bind:value={pathIn} autocomplete="off" spellcheck="false" placeholder="root" />
      </Field>
      <button type="submit" class="btn-primary" disabled={detecting || !repoIn.trim()}><Icon name="search" class="size-3.5" />{detecting ? 'Reading…' : 'Detect'}</button>
    </div>
    <p id="dr-repo-about" class="mt-2 text-[12px] text-faint">An https URL on GitHub, GitLab or Gitea/Forgejo (or <span class="mono">git@host:owner/name</span>). Private repositories are read through a GitHub App or git connection that can see them.</p>
  </form>

  {#if !can.deployAny()}
    <p class="mt-6 text-[13px] text-muted">Deploying a repository needs the deployer role in a project.</p>
  {:else if detecting}
    <Skeleton rows={4} class="mt-6" />
  {:else if detectErr}
    <ErrorState error={detectErr} retry={() => detect()} what="the repository" class="mt-6" />
  {:else if found}
    <div class="mt-6 grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_320px]">
      <div class="space-y-6">
        <section class="card p-5" aria-labelledby="h-found">
          <h2 id="h-found" class="text-[15px] font-semibold">What flotila found</h2>
          <dl class="mt-3 grid gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[140px_minmax(0,1fr)]">
            <dt class="text-muted">Repository</dt>
            <dd class="mono min-w-0 truncate"><a href={found.repo} target="_blank" rel="noopener noreferrer" class="hover:text-accent">{found.repo.replace(/^https:\/\//, '')}</a>{found.path ? ` / ${found.path}` : ''} <span class="text-faint">@ {found.ref}</span></dd>
            <dt class="text-muted">Read</dt>
            <dd>{viaLabel(found)}</dd>
            <dt class="text-muted">Stack</dt>
            <dd><span class="chip">{stackLabel(found.stack)}</span> <span class="text-muted">port {found.stack.port}</span></dd>
            <dt class="text-muted">Database</dt>
            <dd>{#if found.database}<span class="chip">{found.database.kind}</span> <span class="text-muted">{found.database.why}</span>{:else}<span class="text-faint">{found.config?.kind === 'project' ? 'see the project file' : 'none expected'}</span>{/if}</dd>
            <dt class="text-muted">Files read</dt>
            <dd class="mono text-[12.5px] text-muted">{found.files.length ? found.files.join(', ') : 'none of the known ones'}</dd>
          </dl>
          {#each found.notes ?? [] as n (n)}
            <p class="mt-3 flex gap-2 text-[12.5px] text-muted"><Icon name="info" class="mt-0.5 size-3.5 shrink-0 text-faint" />{n}</p>
          {/each}
          {#if found.config?.error}
            <p class="mt-3 flex gap-2 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span><span class="mono">{found.config.path}</span> is not used: {found.config.error}</span></p>
          {/if}
        </section>

        {#if found.config?.kind === 'project'}
          <section class="card border-accent/40 p-5" aria-labelledby="h-config">
            <h2 id="h-config" class="text-[15px] font-semibold">The repository has a project file</h2>
            <p class="mt-1 text-[13px] text-muted"><span class="mono">{found.config.path}</span> describes its apps and databases. Planning it shows exactly what it creates before anything changes.</p>
            <label class="mt-3 flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={useConfig} /> Use the file (recommended)</label>
          </section>
        {/if}

        <form class="card space-y-5 p-5 sm:p-6" onsubmit={useConfig && found.config?.kind === 'project' ? (e) => { e.preventDefault(); planConfig() } : create} novalidate>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Project" id="dr-project" error={tried ? errs.project : ''} hint={newProject && can.admin() && !errs.project ? 'A new project, created with this environment.' : ''}>
              <input id="dr-project" class="input mono" bind:value={project} list="dr-projects" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.project} />
              <datalist id="dr-projects">{#each fleet.projects as p (p.name)}<option value={p.name}></option>{/each}</datalist>
            </Field>
            <Field label="Environment" id="dr-env" error={tried ? errs.env : ''}>
              <input id="dr-env" class="input mono" bind:value={env} list="dr-envs" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.env} />
              <datalist id="dr-envs">{#each proj?.environments ?? ['production'] as x (x)}<option value={x}></option>{/each}</datalist>
            </Field>
          </div>
          {#if !(useConfig && found.config?.kind === 'project')}
            <div class="grid gap-4 sm:grid-cols-[minmax(0,1fr)_140px]">
              <Field label="App name" id="dr-name" error={tried ? errs.name : ''}>
                <input id="dr-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
              </Field>
              <Field label="Port" id="dr-port" error={tried ? errs.port : ''} hint="Where it listens.">
                <input id="dr-port" class="input mono" type="number" min="1" max="65535" bind:value={port} aria-invalid={tried && !!errs.port} />
              </Field>
            </div>
            <Field label="Domain" id="dr-domain" optional error={tried ? errs.domain : ''} hint={sys.info?.apps_domain && domain.endsWith('.' + sys.info.apps_domain) ? "Under the cluster's apps domain: works at once, no DNS record." : 'Point its DNS at the edge; empty: none yet.'}>
              <input id="dr-domain" class="input mono" bind:value={domain} autocomplete="off" spellcheck="false" placeholder="shop.example.com" aria-invalid={tried && !!errs.domain} />
            </Field>
            {#if found.database}
              <label class="flex items-start gap-2 text-[13px]">
                <input type="checkbox" class="mt-0.5" bind:checked={withDB} />
                <span>Create a {found.database.kind} database <span class="mono">{dbName}</span> and link it{#if taken.has(dbName)} (it exists: linked){/if}<span class="block text-[12px] text-faint">The app gets <span class="mono">{found.database.env_var}</span>.</span></span>
              </label>
            {/if}
          {/if}

          {#if error}<p role="alert" class="rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}

          <div class="flex flex-wrap items-center gap-2 border-t border-line pt-5">
            {#if !canCreate && project && !errs.project}<p class="text-[12.5px] text-faint">Deploying needs the deployer role in {project}.</p>{/if}
            {#if useConfig && found.config?.kind === 'project'}
              <button type="submit" class="btn-primary ml-auto" disabled={busy}><Icon name="list" class="size-3.5" />{busy ? 'Reading…' : 'Continue to plan'}</button>
            {:else}
              <button type="submit" class="btn-primary ml-auto" disabled={busy || !canCreate}><Icon name="rocket" class="size-3.5" />{busy ? 'Creating…' : 'Deploy'}</button>
            {/if}
          </div>
        </form>
      </div>

      <aside class="space-y-4 lg:sticky lg:top-20">
        {#if !(useConfig && found.config?.kind === 'project')}
          <section class="card p-4" aria-labelledby="h-creates">
            <h2 id="h-creates" class="label">Creates</h2>
            <ul class="mt-2 space-y-1.5 text-[13px]">
              {#if newProject}<li class="flex items-center gap-2"><span class="text-ok" aria-hidden="true">+</span><Icon name="layers" class="size-3.5 text-faint" /><span class="mono min-w-0 truncate">{project}</span><span class="ml-auto text-[11.5px] text-faint">project</span></li>{/if}
              {#if withDB && found.database && !taken.has(dbName)}<li class="flex items-center gap-2"><span class="text-ok" aria-hidden="true">+</span><Icon name="db" class="size-3.5 text-faint" /><span class="mono min-w-0 truncate">{dbName}</span><span class="ml-auto text-[11.5px] text-faint">{found.database.kind}</span></li>{/if}
              <li class="flex items-center gap-2"><span class="text-ok" aria-hidden="true">+</span><Icon name="box" class="size-3.5 text-faint" /><span class="mono min-w-0 truncate">{name || '…'}</span><span class="ml-auto text-[11.5px] text-faint">app</span></li>
            </ul>
            <p class="mt-3 text-[12px] text-faint">The app builds from <span class="mono">{found.ref}</span>{found.connection ? '; pushes build it again through the connection' : ''}.</p>
          </section>
        {/if}
        <section class="card p-4" aria-labelledby="h-badge">
          <h2 id="h-badge" class="label">Deploy button for the README</h2>
          <p class="mt-2 text-[12px] text-muted">Readers open it on their own flotila: the button asks for its address.</p>
          <img src={snippets.image} alt="Deploy to flotila" class="mt-3 h-7" />
          {#each [['Markdown', snippets.markdown], ['HTML', snippets.html]] as [label, text] (label)}
            <div class="mt-3">
              <div class="flex items-center justify-between"><span class="text-[11.5px] font-medium text-muted">{label}</span><Copy {text} label="Copy {label}" /></div>
              <pre class="mono mt-1 max-h-28 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-surface-2/60 p-2 text-[11px] text-muted">{text}</pre>
            </div>
          {/each}
          <div class="mt-3">
            <div class="flex items-center justify-between"><span class="text-[11.5px] font-medium text-muted">This cluster</span><Copy text={snippets.direct} label="Copy this cluster's link" /></div>
            <pre class="mono mt-1 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-surface-2/60 p-2 text-[11px] text-muted">{snippets.direct}</pre>
          </div>
        </section>
      </aside>
    </div>
  {:else}
    <p class="mt-6 text-[13px] text-faint">Paste a repository's address, or open a "Deploy to flotila" button from a README.</p>
  {/if}
</div>
