<script>
  // Import from docker-compose: paste or upload a compose file, pick the
  // project and environment, convert (server side, changes nothing), read
  // the warnings, edit the resulting flotila.yaml, then plan and apply it.
  import { untrack } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import Copy from '../components/Copy.svelte'
  import Field from '../components/form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { setDraft } from '../lib/plan.js'
  import { nameError } from '../lib/forms.js'

  let { project: p0 = '', env: e0 = '' } = $props()

  const KEY = 'flotila-compose-file'
  let src = $state((() => { try { return sessionStorage.getItem(KEY) ?? '' } catch { return '' } })())
  $effect(() => { try { src ? sessionStorage.setItem(KEY, src) : sessionStorage.removeItem(KEY) } catch {} })

  // Initial values only: App remounts the page for another project/env.
  let project = $state(untrack(() => p0))
  let env = $state(untrack(() => e0) || 'production')
  let result = $state(null) // { yaml, warnings, key }
  let yaml = $state('') // editable copy of result.yaml
  let error = $state('')
  let busy = $state(false)
  let tried = $state(false)

  const proj = $derived(fleet.projects.find((p) => p.name === project))
  const errs = $derived({
    ...(nameError(project, 'Project') ? { project: nameError(project, 'Project') } : {}),
    ...(nameError(env, 'Environment') ? { env: nameError(env, 'Environment') } : {}),
  })
  const key = $derived(JSON.stringify([src, project, env]))
  const stale = $derived(!!result && result.key !== key)
  // ${VAR} left in the file: the CLI fills them, the plan page sends them as is.
  const placeholders = $derived([...new Set([...yaml.matchAll(/(?:^|[^$])\$\{([A-Za-z_][A-Za-z0-9_]*)\}/g)].map((m) => m[1]))])

  const example = `services:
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
`

  async function convert(e) {
    e?.preventDefault()
    tried = true
    if (!src.trim()) { error = 'Paste or upload a docker-compose file first.'; return }
    if (Object.keys(errs).length) return
    busy = true; error = ''
    try {
      const k = key
      const r = await api.importCompose(src, project, env)
      result = { ...r, key: k }; yaml = r.yaml
    } catch (err) { error = err.message } finally { busy = false }
  }

  async function upload(e) {
    const f = e.currentTarget.files?.[0]
    e.currentTarget.value = ''
    if (!f) return
    if (f.size > 4 << 20) { error = 'That file is over 4 MiB.'; return }
    src = await f.text(); error = ''
  }
  function download() {
    const url = URL.createObjectURL(new Blob([yaml], { type: 'application/yaml' }))
    Object.assign(document.createElement('a'), { href: url, download: 'flotila.yaml' }).click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  function plan() {
    setDraft(yaml)
    go(href.plan())
  }
  // "web: something" → service and message.
  const split = (w) => { const m = w.match(/^([a-z0-9_.-]+): (.*)$/i); return m ? [m[1], m[2]] : ['', w] }
</script>

<div class="mx-auto max-w-5xl pb-10">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    {#if proj && proj.environments.includes(env)}<a href={href.env(project, env)} class="hover:text-ink">{project} / {env}</a><Icon name="chevron" class="size-3 text-faint" />{/if}
    <span class="text-ink">Import from compose</span>
  </nav>
  <h1 class="mt-3 text-[26px] font-semibold tracking-tight">Import from docker-compose</h1>
  <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Converts a <span class="mono">docker-compose.yml</span> into a <span class="mono">flotila.yaml</span> for one environment: PostgreSQL, MySQL, MariaDB, MongoDB and Redis services become databases linked to the apps, the rest become apps. Nothing changes until you plan and apply the result.</p>

  <form class="card mt-6 overflow-hidden" onsubmit={convert} novalidate>
    <div class="grid gap-4 border-b border-line px-4 py-4 sm:grid-cols-2">
      <Field label="Project" id="ic-project" error={tried ? errs.project : ''} hint={project && !proj && !errs.project ? 'A new project: applying it needs an admin.' : ''}>
        <input id="ic-project" class="input mono" bind:value={project} list="ic-projects" autocomplete="off" spellcheck="false" placeholder="shop" aria-invalid={tried && !!errs.project} />
        <datalist id="ic-projects">{#each fleet.projects as p (p.name)}<option value={p.name}></option>{/each}</datalist>
      </Field>
      <Field label="Environment" id="ic-env" error={tried ? errs.env : ''} hint={proj && env && !errs.env && !proj.environments.includes(env) ? `New in ${project}: the plan adds it.` : ''}>
        <input id="ic-env" class="input mono" bind:value={env} list="ic-envs" autocomplete="off" spellcheck="false" placeholder="production" aria-invalid={tried && !!errs.env} />
        <datalist id="ic-envs">{#each proj?.environments ?? ['production'] as e (e)}<option value={e}></option>{/each}</datalist>
      </Field>
    </div>
    <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
      <label class="btn-ghost h-8 cursor-pointer text-[12.5px]"><Icon name="upload" class="size-3.5" />Upload file
        <input type="file" accept=".yaml,.yml,application/yaml,text/yaml" class="sr-only" onchange={upload} /></label>
      {#if !src}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (src = example)}>Load an example</button>{/if}
      {#if src}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { src = ''; result = null; yaml = ''; error = '' }}>Clear</button>{/if}
      <span class="ml-auto text-[11.5px] text-faint">compose.yaml / docker-compose.yml</span>
    </div>
    <label class="sr-only" for="ic-src">docker-compose file</label>
    <textarea id="ic-src" bind:value={src} spellcheck="false" autocomplete="off"
      placeholder={'services:\n  web:\n    image: ghcr.io/you/app:1.0\n    ports: ["3000:3000"]\n    environment:\n      DATABASE_URL: postgres://app:secret@db:5432/app\n  db:\n    image: postgres:17'}
      class="mono block h-[36vh] min-h-48 w-full resize-y bg-surface-2/40 p-4 text-[12.5px] leading-relaxed text-ink placeholder:text-faint focus:outline-none"></textarea>
    <div class="flex flex-wrap items-center gap-3 border-t border-line px-4 py-3">
      <p class="text-[12.5px] text-faint">Env files, .env and build contexts on your disk are not read: the warnings say what to fill in.</p>
      <button class="btn-primary ml-auto" disabled={busy || !src.trim()}><Icon name="code" class="size-3.5" />{busy ? 'Converting…' : result && !stale ? 'Convert again' : 'Convert'}</button>
    </div>
  </form>

  {#if error}<p role="alert" class="mt-4 rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}

  {#if result}
    <div class="mt-6 grid gap-6 {stale ? 'opacity-60' : ''}" aria-live="polite">
      {#if stale}<p class="text-[12.5px] text-warn">The compose file, project or environment changed: convert again.</p>{/if}
      <section class="card overflow-hidden" aria-labelledby="h-warn">
        <div class="flex items-center gap-2 border-b border-line px-5 py-3">
          <span class={result.warnings.length ? 'text-warn' : 'text-ok'}><Icon name={result.warnings.length ? 'alert' : 'check'} class="size-4" /></span>
          <h2 id="h-warn" class="text-[14px] font-semibold">{result.warnings.length ? `${result.warnings.length} warning${result.warnings.length === 1 ? '' : 's'}` : 'Converted without warnings'}</h2>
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
