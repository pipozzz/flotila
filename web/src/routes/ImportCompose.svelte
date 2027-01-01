<script>
  import { plural } from '../lib/plural.js'
  // Import from docker-compose, Heroku (Procfile + app.json), a Render
  // Blueprint (render.yaml) or Kubernetes manifests: paste or upload the files, pick the project
  // and environment, convert (server side, changes nothing), read the
  // warnings, edit the resulting flotila.yaml, then plan and apply it.
  import { untrack } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Copy from '../components/Copy.svelte'
  import Field from '../components/form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { setDraft } from '../lib/plan.js'
  import { nameError } from '../lib/forms.js'

  let { project: p0 = '', env: e0 = '', from: f0 = 'compose' } = $props()

  const SOURCES = [
    { id: 'compose', label: 'docker-compose', title: 'Import from docker-compose' },
    { id: 'docker-run', label: 'docker run', title: 'Import from docker run' },
    { id: 'heroku', label: 'Heroku', title: 'Import from Heroku' },
    { id: 'render', label: 'Render', title: 'Import from Render' },
    { id: 'kubernetes', label: 'Kubernetes', title: 'Import from Kubernetes' },
  ]
  const from = untrack(() => (SOURCES.some((x) => x.id === f0) ? f0 : 'compose'))
  const source = SOURCES.find((x) => x.id === from)

  // The pasted files survive a reload (per source).
  const stored = (k) => { try { return sessionStorage.getItem(k) ?? '' } catch { return '' } }
  const keep = (k, v) => { try { v ? sessionStorage.setItem(k, v) : sessionStorage.removeItem(k) } catch {} }
  const KEY = { compose: 'flotila-compose-file', 'docker-run': 'flotila-docker-run', heroku: 'flotila-heroku-procfile', render: 'flotila-render-file', kubernetes: 'flotila-k8s-file' }[from]
  let src = $state(stored(KEY)) // compose file, Procfile or render.yaml
  let appJson = $state(from === 'heroku' ? stored('flotila-heroku-appjson') : '')
  $effect(() => keep(KEY, src))
  $effect(() => { if (from === 'heroku') keep('flotila-heroku-appjson', appJson) })

  // Initial values only: App remounts the page for another project/env.
  let project = $state(untrack(() => p0))
  let env = $state(untrack(() => e0) || 'production')
  let repo = $state('')
  let result = $state(null) // { yaml, warnings, key }
  let yaml = $state('') // editable copy of result.yaml
  let error = $state('')
  let busy = $state(false)
  let tried = $state(false)
  // compose: the local files it references (env_file, configs and secrets
  // with file:), uploaded after a conversion lists them: path → text.
  let refFiles = $state({})
  let refError = $state('')

  const proj = $derived(fleet.projects.find((p) => p.name === project))
  const errs = $derived({
    // Heroku, Render and Kubernetes name the project themselves (app.json,
    // projects:, the manifests' namespace).
    ...(from === 'compose' || from === 'docker-run' || project ? (nameError(project, 'Project') ? { project: nameError(project, 'Project') } : {}) : {}),
    ...(nameError(env, 'Environment') ? { env: nameError(env, 'Environment') } : {}),
    ...(repo && from !== 'kubernetes' && !/^https:\/\/[^\s/]+\/\S+$/.test(repo) ? { repo: 'An https:// URL of the repository.' } : {}),
  })
  const filled = $derived(!!(src.trim() || appJson.trim()))
  // Round CPU and memory up to the project's nearest size preset (#834, compose only).
  let snapSizes = $state(false)
  const key = $derived(JSON.stringify([src, appJson, project, env, repo, refFiles, snapSizes]))
  const refs = $derived(from === 'compose' || from === 'docker-run' ? result?.files ?? [] : [])
  const missing = $derived(refs.filter((f) => f.required && refFiles[f.path] === undefined))
  const KIND = { env_file: 'env file', config: 'config', secret: 'secret' }
  const stale = $derived(!!result && result.key !== key)
  // ${VAR} left in the file: the CLI fills them, the plan page sends them as is.
  const placeholders = $derived([...new Set([...yaml.matchAll(/(?:^|[^$])\$\{([A-Za-z_][A-Za-z0-9_]*)\}/g)].map((m) => m[1]))])

  const examples = {
    compose: `services:
  wordpress:
    image: wordpress:6-apache
    ports: ["8080:80"]
    environment:
      WORDPRESS_DB_HOST: db
      WORDPRESS_DB_USER: wordpress
      WORDPRESS_DB_PASSWORD: \${DB_PASSWORD:-secret}
      WORDPRESS_DB_NAME: wordpress
    labels:
      traefik.http.routers.blog.rule: Host(\`blog.example.com\`)
    volumes: [wp:/var/www/html]
  db:
    image: mysql:8.4
    environment:
      MYSQL_DATABASE: wordpress
      MYSQL_USER: wordpress
      MYSQL_PASSWORD: \${DB_PASSWORD:-secret}
      MYSQL_RANDOM_ROOT_PASSWORD: "1"
    volumes: [db:/var/lib/mysql]
volumes: {wp: {}, db: {}}
`,
    'docker-run': `docker run -d --name kuma --restart=unless-stopped \\
  -p 3001:3001 -v uptime-kuma:/app/data \\
  -e TZ=Europe/Berlin --read-only --tmpfs /tmp \\
  louislam/uptime-kuma:1`,
    heroku: `web: bundle exec puma -C config/puma.rb
worker: bundle exec sidekiq
release: bin/rails db:migrate
`,
    herokuJson: `{
  "name": "shop",
  "repository": "https://github.com/acme/shop",
  "env": {
    "SECRET_KEY_BASE": { "generator": "secret" },
    "STRIPE_KEY": { "description": "From the Stripe dashboard", "required": true }
  },
  "formation": { "web": { "quantity": 2, "size": "standard-2x" } },
  "addons": ["heroku-postgresql", "heroku-redis"]
}
`,
    render: `services:
  - type: web
    name: api
    runtime: node
    repo: https://github.com/acme/shop
    buildCommand: npm ci
    startCommand: npm start
    healthCheckPath: /healthz
    domains: [api.example.com]
    envVars:
      - key: DATABASE_URL
        fromDatabase: { name: shop-db, property: connectionString }
      - key: JWT_SECRET
        generateValue: true
  - type: cron
    name: nightly
    runtime: node
    repo: https://github.com/acme/shop
    schedule: "0 3 * * *"
    startCommand: node scripts/nightly.js
databases:
  - name: shop-db
    postgresMajorVersion: "16"
`,
    kubernetes: `apiVersion: apps/v1
kind: Deployment
metadata: { name: shop, namespace: shop }
spec:
  replicas: 2
  selector: { matchLabels: { app: shop } }
  template:
    metadata: { labels: { app: shop } }
    spec:
      containers:
        - name: shop
          image: ghcr.io/acme/shop:1.4.2
          ports: [{ containerPort: 3000 }]
          env:
            - name: DATABASE_URL
              valueFrom: { secretKeyRef: { name: shop, key: DATABASE_URL } }
          readinessProbe: { httpGet: { path: /healthz, port: 3000 } }
          resources: { requests: { cpu: 250m, memory: 512Mi } }
---
apiVersion: v1
kind: Secret
metadata: { name: shop, namespace: shop }
stringData: { DATABASE_URL: "postgres://shop:secret@postgres:5432/shop" }
---
apiVersion: apps/v1
kind: StatefulSet
metadata: { name: postgres, namespace: shop }
spec:
  serviceName: postgres
  selector: { matchLabels: { app: postgres } }
  template:
    metadata: { labels: { app: postgres } }
    spec:
      containers:
        - name: postgres
          image: postgres:17
          env:
            - { name: POSTGRES_USER, value: shop }
            - { name: POSTGRES_PASSWORD, value: secret }
---
apiVersion: v1
kind: Service
metadata: { name: shop, namespace: shop }
spec: { selector: { app: shop }, ports: [{ port: 80, targetPort: 3000 }] }
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: { name: shop, namespace: shop }
spec:
  rules:
    - host: shop.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend: { service: { name: shop, port: { number: 80 } } }
`,
  }
  const placeholderText = {
    compose: 'services:\n  web:\n    image: ghcr.io/you/app:1.0\n    ports: ["3000:3000"]\n    environment:\n      DATABASE_URL: postgres://app:secret@db:5432/app\n  db:\n    image: postgres:17',
    'docker-run': 'docker run -d -p 8080:80 -v data:/data -e KEY=value ghcr.io/you/app:1.0',
    heroku: 'web: npm start\nworker: node worker.js\nrelease: npm run migrate',
    render: 'services:\n  - type: web\n    name: api\n    runtime: docker\n    repo: https://github.com/you/app\n    envVars:\n      - key: DATABASE_URL\n        fromDatabase: { name: db, property: connectionString }\ndatabases:\n  - name: db',
    kubernetes: 'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: shop\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          image: ghcr.io/you/app:1.0\n---\n# Services, Ingresses, ConfigMaps, Secrets, CronJobs…',
  }[from]
  const fileName = { compose: 'compose.yaml / docker-compose.yml', 'docker-run': 'a docker run command', heroku: 'Procfile', render: 'render.yaml', kubernetes: 'manifests (helm template output too)' }[from]

  async function convert(e) {
    e?.preventDefault()
    tried = true
    if (!filled) { error = { compose: 'Paste or upload a docker-compose file first.', 'docker-run': 'Paste a docker run command first.', heroku: 'Paste or upload a Procfile, an app.json or both first.', render: 'Paste or upload a render.yaml first.', kubernetes: 'Paste or upload Kubernetes manifests first.' }[from]; return }
    if (Object.keys(errs).length) return
    busy = true; error = ''
    try {
      const k = key
      const r = from === 'heroku' ? await api.importHeroku(src, appJson, project, env, repo)
        : from === 'render' ? await api.importRender(src, project, env, repo)
        : from === 'docker-run' ? await api.importDockerRun(src, project, env, refFiles)
        : from === 'kubernetes' ? await api.importKubernetes(src, project, env)
        : await api.importCompose(src, project, env, refFiles, snapSizes)
      if (!project && r.project) { project = r.project; result = { ...r, key } } else result = { ...r, key: k }
      yaml = r.yaml
    } catch (err) { error = err.message } finally { busy = false }
  }

  // Upload: Heroku takes both files at once (app.json by its name).
  async function upload(e) {
    const files = [...(e.currentTarget.files ?? [])]
    e.currentTarget.value = ''
    if (!files.length) return
    if (files.some((f) => f.size > 4 << 20)) { error = 'That file is over 4 MiB.'; return }
    // Kubernetes: several manifest files become one stream of documents.
    if (from === 'kubernetes') { src = (await Promise.all(files.map((f) => f.text()))).join('\n---\n'); error = ''; return }
    for (const f of files) {
      if (from === 'heroku' && /\.json$/i.test(f.name)) appJson = await f.text()
      else src = await f.text()
    }
    error = ''
  }
  // A referenced file: one for a path, or several matched by file name.
  async function uploadRef(e, path) {
    const list = [...(e.currentTarget.files ?? [])]
    e.currentTarget.value = ''
    if (!list.length) return
    refError = ''
    const next = { ...refFiles }
    for (const f of list) {
      const to = path ?? refs.find((r) => r.path.split('/').pop() === f.name)?.path
      if (!to) { refError = `${f.name}: the compose file references no file of that name.`; continue }
      if (f.size > 64 << 10) { refError = `${f.name} is over 64 KiB.`; continue }
      next[to] = await f.text()
    }
    refFiles = next
  }
  function dropRef(path) {
    const { [path]: _, ...rest } = refFiles
    refFiles = rest
  }
  function loadExample() {
    src = examples[from]
    if (from === 'heroku') appJson = examples.herokuJson
  }
  function download() {
    const url = URL.createObjectURL(new Blob([yaml], { type: 'application/yaml' }))
    Object.assign(document.createElement('a'), { href: url, download: 'flotila.yaml' }).click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  function plan() {
    setDraft(yaml, true)
    go(href.plan())
  }
  // "web: something" → service and message.
  // Kubernetes names objects as Kind/name (and a container of a workload).
  const split = (w) => { const m = w.match(/^([a-z0-9_./-]+(?: (?:init )?container [a-z0-9_.-]+| \(pod\))?): (.*)$/i); return m ? [m[1], m[2]] : ['', w] }
</script>

<div class="mx-auto max-w-5xl pb-10">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    {#if proj && proj.environments.includes(env)}<a href={href.env(project, env)} class="hover:text-ink">{project} / {env}</a><Icon name="chevron" class="size-3 text-faint" />{/if}
    <span class="text-ink">{source.title}</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">{source.title}</h1>
    <HelpLink class="ml-1" key={`import.${from}`} />
  </div>
  {#if from === 'heroku'}
    <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts a Heroku app's <span class="mono">Procfile</span> and <span class="mono">app.json</span> into a <span class="mono">flotila.yaml</span> for one environment: one app built from the repository with Railpack, a service per process type (<span class="mono">release</span> becomes the release command), Heroku Postgres and Redis add-ons linked databases. Nothing changes until you plan and apply the result.</p>
  {:else if from === 'kubernetes'}
    <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts Kubernetes manifests (for a Helm chart, the output of <span class="mono">helm template</span>) into a <span class="mono">flotila.yaml</span> for one environment: Deployments and StatefulSets become apps (or databases, for PostgreSQL, MySQL, Redis… images), Services and Ingresses their ports and domains, ConfigMaps and Secrets env and config files, CronJobs cron entries, a migration Job the release command. Nothing changes until you plan and apply the result.</p>
  {:else if from === 'render'}
    <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts a Render Blueprint (<span class="mono">render.yaml</span>) into a <span class="mono">flotila.yaml</span> for one environment: each service an app, cron jobs cron entries, Postgres and Key Value databases linked to the apps, env groups env groups. Nothing changes until you plan and apply the result.</p>
  {:else if from === 'docker-run'}
    <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts a <span class="mono">docker run</span> command (as a README shows it) into a <span class="mono">flotila.yaml</span> with one app, by the same rules as a compose file: ports, env, volumes, user, health check, resources and container options. Options that reach into the host (<span class="mono">--privileged</span>, <span class="mono">--network host</span>, devices) are dropped with a warning. Nothing changes until you plan and apply the result.</p>
  {:else}
    <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts a <span class="mono">docker-compose.yml</span> into a <span class="mono">flotila.yaml</span> for one environment: PostgreSQL, MySQL, MariaDB, MongoDB and Redis services become databases linked to the apps, the rest become apps. Nothing changes until you plan and apply the result.</p>
  {/if}
  <nav aria-label="Import from" class="mt-4 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none]">
    {#each SOURCES as x (x.id)}
      {@const sel = x.id === from}
      <a href={href.importCompose(p0, e0, x.id)} aria-current={sel ? 'page' : undefined}
        class="relative inline-flex shrink-0 items-center px-3 pb-2.5 pt-1 text-[13.5px] font-medium {sel ? 'text-ink' : 'text-muted hover:text-ink'}">
        {x.label}
        {#if sel}<span class="absolute inset-x-2 bottom-0 h-0.5 rounded-full bg-accent" style="box-shadow:0 0 12px var(--accent)"></span>{/if}
      </a>
    {/each}
  </nav>

  <form class="card mt-6 overflow-hidden" onsubmit={convert} novalidate>
    <div class="grid gap-4 border-b border-line px-4 py-4 sm:grid-cols-2">
      <Field label="Project" id="ic-project" error={tried ? errs.project : ''} hint={project && !proj && !errs.project ? 'A new project: applying it needs an admin.' : !project && from !== 'compose' && from !== 'docker-run' ? (from === 'heroku' ? "Empty: app.json's name." : from === 'kubernetes' ? "Empty: the manifests' namespace." : "Empty: the Blueprint's project.") : ''}>
        <input id="ic-project" class="input mono" bind:value={project} list="ic-projects" autocomplete="off" spellcheck="false" placeholder="shop" aria-invalid={tried && !!errs.project} />
        <datalist id="ic-projects">{#each fleet.projects as p (p.name)}<option value={p.name}></option>{/each}</datalist>
      </Field>
      <Field label="Environment" id="ic-env" error={tried ? errs.env : ''} hint={proj && env && !errs.env && !proj.environments.includes(env) ? `New in ${project}: the plan adds it.` : ''}>
        <input id="ic-env" class="input mono" bind:value={env} list="ic-envs" autocomplete="off" spellcheck="false" placeholder="production" aria-invalid={tried && !!errs.env} />
        <datalist id="ic-envs">{#each proj?.environments ?? ['production'] as e (e)}<option value={e}></option>{/each}</datalist>
      </Field>
      {#if from === 'compose'}
        <label class="flex items-center gap-2 text-[13px] sm:col-span-2"><input type="checkbox" id="ic-sizes" bind:checked={snapSizes} /> Round CPU and memory up to the nearest size preset</label>
      {/if}
      {#if from === 'heroku' || from === 'render'}
        <div class="sm:col-span-2">
          <Field label="Repository" id="ic-repo" error={tried ? errs.repo : ''} hint={from === 'heroku' ? "Optional: when app.json names no repository. Built with Railpack, like Heroku's buildpacks." : 'Optional: for services without repo (Render takes the Blueprint\'s own repository).'}>
            <input id="ic-repo" class="input mono" bind:value={repo} autocomplete="off" spellcheck="false" placeholder="https://github.com/you/app" aria-invalid={tried && !!errs.repo} />
          </Field>
        </div>
      {/if}
    </div>
    <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
      <label class="btn-ghost h-8 cursor-pointer text-[12.5px]"><Icon name="upload" class="size-3.5" />{from === 'heroku' || from === 'kubernetes' ? 'Upload files' : 'Upload file'}
        {#if from === 'heroku'}
          <input type="file" multiple class="sr-only" onchange={upload} />
        {:else if from === 'kubernetes'}
          <input type="file" multiple accept=".yaml,.yml,.json,application/yaml,text/yaml,application/json" class="sr-only" onchange={upload} />
        {:else}
          <input type="file" accept={from === 'docker-run' ? '.sh,.txt,text/plain' : '.yaml,.yml,application/yaml,text/yaml'} class="sr-only" onchange={upload} />
        {/if}</label>
      {#if !filled}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={loadExample}>Load an example</button>{/if}
      {#if filled}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { src = ''; appJson = ''; result = null; yaml = ''; error = ''; refFiles = {} }}>Clear</button>{/if}
      <span class="ml-auto text-[11.5px] text-faint">{from === 'heroku' ? 'Procfile + app.json' : fileName}</span>
    </div>
    {#if from === 'heroku'}
      <div class="grid divide-line md:grid-cols-2 md:divide-x">
        <div>
          <label class="block border-b border-line px-4 py-1.5 text-[11.5px] font-medium text-muted" for="ic-src">Procfile</label>
          <textarea id="ic-src" bind:value={src} spellcheck="false" autocomplete="off" placeholder={placeholderText}
            class="mono block h-[36vh] min-h-48 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink placeholder:text-faint focus:outline-none"></textarea>
        </div>
        <div class="border-t border-line md:border-t-0">
          <label class="block border-b border-line px-4 py-1.5 text-[11.5px] font-medium text-muted" for="ic-appjson">app.json</label>
          <textarea id="ic-appjson" bind:value={appJson} spellcheck="false" autocomplete="off" placeholder={'{\n  "name": "shop",\n  "addons": ["heroku-postgresql"]\n}'}
            class="mono block h-[36vh] min-h-48 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink placeholder:text-faint focus:outline-none"></textarea>
        </div>
      </div>
    {:else}
      <label class="sr-only" for="ic-src">{from === 'render' ? 'render.yaml' : from === 'docker-run' ? 'docker run command' : from === 'kubernetes' ? 'Kubernetes manifests' : 'docker-compose file'}</label>
      <textarea id="ic-src" bind:value={src} spellcheck="false" autocomplete="off" placeholder={placeholderText}
        class="mono block h-[36vh] min-h-48 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink placeholder:text-faint focus:outline-none"></textarea>
    {/if}
    <div class="flex flex-wrap items-center gap-3 border-t border-line px-4 py-3">
      <p class="text-[12.5px] text-faint">{from === 'docker-run' ? 'Files given with --env-file can be uploaded once it is converted. Line continuations and quotes are read like a shell does.' : from === 'compose' ? 'Files next to the compose file (env_file, configs and secrets with file:) can be uploaded once it is converted; build contexts are not read.' : from === 'kubernetes' ? 'Secret values end up in the flotila.yaml (the API hides them once applied): keep the file private.' : 'Generated secrets are generated here, so the result holds them; values asked at setup become ${NAME} placeholders.'}</p>
      <button class="btn-primary ml-auto" disabled={busy || !filled}><Icon name="code" class="size-3.5" />{busy ? 'Converting…' : result && !stale ? 'Convert again' : 'Convert'}</button>
    </div>
  </form>

  {#if error}<p role="alert" class="mt-4 rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}

  {#if result}
    <div class="mt-6 grid gap-6 {stale ? 'opacity-60' : ''}" aria-live="polite">
      {#if stale}<p class="text-[12.5px] text-warn">The file, project or environment changed: convert again.</p>{/if}
      <section class="card overflow-hidden" aria-labelledby="h-warn">
        <div class="flex items-center gap-2 border-b border-line px-5 py-3">
          <span class={result.warnings.length ? 'text-warn' : 'text-ok'}><Icon name={result.warnings.length ? 'alert' : 'check'} class="size-4" /></span>
          <h2 id="h-warn" class="text-[14px] font-semibold">{result.warnings.length ? `${plural(result.warnings.length, 'warning')}` : 'Converted without warnings'}</h2>
          <span class="ml-auto text-[12px] text-faint">what was dropped or changed</span>
        </div>
        {#if result.warnings.length}
          <ul class="max-h-80 divide-y divide-line overflow-y-auto text-[13px]">
            {#each result.warnings as w, i (i)}
              {@const [svc, msg] = split(w)}
              <li class="flex gap-3 px-5 py-2">
                <span class="mono w-28 shrink-0 truncate text-[12px] text-faint" title={svc}>{svc || 'file'}</span>
                <span class="min-w-0 flex-1 text-muted">{msg}</span>
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      {#if refs.length}
        <section class="card overflow-hidden" aria-labelledby="h-files">
          <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
            <span class={missing.length ? 'text-warn' : 'text-ok'}><Icon name={missing.length ? 'alert' : 'check'} class="size-4" /></span>
            <h2 id="h-files" class="text-[14px] font-semibold">Files the compose file references</h2>
            <span class="text-[12px] text-faint">{missing.length ? `${missing.length} not uploaded` : 'all uploaded'}</span>
            <label class="btn-ghost ml-auto h-7 cursor-pointer px-2 text-[12px]"><Icon name="upload" class="size-3.5" />Upload files
              <input type="file" multiple class="sr-only" onchange={(e) => uploadRef(e)} /></label>
          </div>
          <p class="border-b border-line px-5 py-2.5 text-[12.5px] text-muted">The server cannot read your disk: upload them here and convert again (or run <span class="mono">flotila import compose</span> next to the file, which reads them). Env files are merged under <span class="mono">environment</span>; configs and secrets become the services' <a class="text-accent hover:underline" href="https://flotila.dev/guide/config-files" target="_blank" rel="noreferrer">config files</a>. Their contents end up in the flotila.yaml: keep it private.</p>
          <ul class="divide-y divide-line text-[13px]">
            {#each refs as f (f.kind + f.path)}
              {@const have = refFiles[f.path] !== undefined}
              <li class="flex flex-wrap items-center gap-3 px-5 py-2">
                <span class="mono min-w-0 flex-1 truncate text-ink" title={f.path}>{f.path}</span>
                <span class="chip">{KIND[f.kind] ?? f.kind}</span>
                {#if f.services?.length}<span class="text-[12px] text-faint">{f.services.join(', ')}</span>{/if}
                {#if have}
                  <span class="text-[12px] {f.provided && !stale ? 'text-ok' : 'text-muted'}">{f.provided && !stale ? 'used' : 'uploaded: convert again'}</span>
                  <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => dropRef(f.path)} aria-label="Remove {f.path}">Remove</button>
                {:else}
                  <span class="text-[12px] {f.required ? 'text-warn' : 'text-faint'}">{f.required ? 'missing' : 'optional'}</span>
                  <label class="btn-ghost h-7 cursor-pointer px-2 text-[12px]"><Icon name="upload" class="size-3.5" />Upload<span class="sr-only"> {f.path}</span>
                    <input type="file" class="sr-only" onchange={(e) => uploadRef(e, f.path)} /></label>
                {/if}
              </li>
            {/each}
          </ul>
          {#if refError}<p role="alert" class="border-t border-line px-5 py-2 text-[12.5px] text-bad">{refError}</p>{/if}
          {#if stale}
            <div class="flex border-t border-line px-5 py-2.5">
              <button type="button" class="btn-primary ml-auto" disabled={busy} onclick={convert}><Icon name="code" class="size-3.5" />{busy ? 'Converting…' : 'Convert with these files'}</button>
            </div>
          {/if}
        </section>
      {/if}

      <section class="card overflow-hidden" aria-labelledby="h-yaml">
        <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-2.5">
          <h2 id="h-yaml" class="text-[14px] font-semibold">flotila.yaml</h2>
          <span class="text-[12px] text-faint">edit it here or after downloading</span>
          <span class="ml-auto flex items-center gap-1">
            <Copy text={yaml} label="Copy flotila.yaml" />
            <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={download}><Icon name="download" class="size-3.5" />flotila.yaml</button>
          </span>
        </div>
        <label class="sr-only" for="ic-yaml">flotila.yaml</label>
        <textarea id="ic-yaml" bind:value={yaml} spellcheck="false" autocomplete="off"
          class="mono block h-[48vh] min-h-56 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink focus:outline-none"></textarea>
        {#if placeholders.length}
          <p class="border-t border-warn/30 bg-warn/5 px-5 py-2.5 text-[12.5px] text-warn">
            Replace {placeholders.map((v) => '${' + v + '}').join(', ')} before planning here: the plan page sends the file as it is.
            <span class="text-muted">(<span class="mono">flotila plan</span> in a terminal fills them from its environment.)</span>
          </p>
        {/if}
        <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-3">
          <p class="text-[12.5px] text-faint">Next: see what it creates in <span class="mono text-ink">{project}/{env}</span>, then apply.</p>
          <button type="button" class="btn-primary ml-auto" disabled={stale || !yaml.trim()} onclick={plan}><Icon name="rocket" class="size-3.5" />Continue to plan</button>
        </div>
      </section>
    </div>
  {/if}
</div>
