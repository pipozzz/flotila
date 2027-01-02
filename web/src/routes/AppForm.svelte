<script>
  import { smooth } from '../lib/theme.svelte.js'
  import { plural } from '../lib/plural.js'
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import { untrack, tick } from 'svelte'
  // Create or edit an app: source, services, cron jobs, databases, env, backup.
  // Saving PUTs the whole definition; the platform deploys (or builds) it.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ConflictDialog from '../components/ConflictDialog.svelte'
  import ShowAsCode from '../components/ShowAsCode.svelte'
  import ReviewChanges from '../components/ReviewChanges.svelte'
  import FitCheck from '../components/FitCheck.svelte'
  import CommandInput from '../components/form/CommandInput.svelte'
  import Field from '../components/form/Field.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Stepper from '../components/form/Stepper.svelte'
  import AutoSizeFields from '../components/form/AutoSizeFields.svelte'
  import { autoSizeForm, autoSizeBody, autoSizeError } from '../lib/autosize.js'
  import Choice from '../components/form/Choice.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import ScaleMetricFields from '../components/ScaleMetricFields.svelte'
  import ContainerFields from '../components/ContainerFields.svelte'
  import { containerState, containerBody, containerError } from '../lib/container.js'
  import FormGroup from '../components/form/FormGroup.svelte'
  import { stackLabel } from '../lib/deploybutton.js'
  import SettingSearch from '../components/form/SettingSearch.svelte'
  import { api } from '../lib/api.js'
  import { sys } from '../lib/system.svelte.js'
  import { fleet, refresh, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import InstallRegistry from '../components/InstallRegistry.svelte'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'
  import { useDraft } from '../lib/drafts.svelte.js'
  import { maxKey } from '../lib/drafts.js'
  import DraftBanner from '../components/DraftBanner.svelte'
  import { dbKind, dbDefaults, linkCompanions, splitId } from '../lib/format.js'
  import { linkEnv } from '../lib/dblinks.js'
  import { isSSHRepo } from '../lib/deploykeys.js'
  import RefPicker from '../components/RefPicker.svelte'
  import RefWarn from '../components/RefWarn.svelte'
  import { loadRefs } from '../lib/refs.js'
  import { credentialKind, namedSecret, secretKeyRe } from '../lib/credentials.js'
  import { labelsToTags, tagsToLabels, labelError, ipError, authUserRe, maxLabels, nameError, domainError, segRe, volNameRe, filePathRe, envKeyRe, parseCommand, formatCommand, parseEnv, schedules } from '../lib/forms.js'
  import SizePresetPicker from '../components/SizePresetPicker.svelte'
  import { defaultPresets, loadPresets } from '../lib/sizes.js'
  import EnvSchemaEditor from '../components/EnvSchemaEditor.svelte'
  import { schemaRows, schemaFromRows } from '../lib/envschema.js'

  let { id: idProp = null, project: newProject = null, env: newEnv = null, section: sectionProp = '' } = $props()
  // App.svelte keys this form by route, so a different target remounts it:
  // read the props once.
  const { id, where } = untrack(() => ({
    id: idProp,
    where: idProp ? splitId(idProp) : { project: newProject, environment: newEnv },
  }))
  const editing = !!id
  // What env values and config files may reference (#648): the picker's
  // list and the check of references typed by hand.
  let refs = $state(null)
  let lastEnvRow = $state(0) // the env value the picker inserts into: the last one focused
  if (where.project && where.environment) loadRefs(where.project, where.environment).then((r) => (refs = r)).catch(() => {})
  // ?section= (the Settings tab's Edit links): scrolled to and focused once
  // the app is loaded.
  let focusSection = untrack(() => sectionProp)
  // Deploy verification (#864): HTTP requests only for web services; other
  // services verify by watching alerts alone.
  const vfReq = (s) => s.vf.req && s.web && !s.tcp
  const vfAlerts = (s) => s.vf.alerts || !(s.web && !s.tcp)

  function showSection() {
    const el = focusSection && document.getElementById('sec-' + focusSection)
    focusSection = ''
    if (!el) return
    el.scrollIntoView({ block: 'start' })
    el.querySelector('h2')?.focus({ preventScroll: true })
  }

  let loading = $state(editing)
  let loadError = $state(null)
  let saving = $state(false)
  let serverError = $state('')
  let tried = $state(false)
  // A new app starts with the few settings every app needs; all: every
  // setting (an edit always, or once asked for).
  let all = $state(editing)
  // What the short form shows: the errors and the settings of the search.
  const inShort = /^(name|image|repo|fromApp|site|siteDir|s0\.(port|tcp|udp)|link\..*|env\d+)$/
  const shortTargets = /^(f-(name|image|from|repo|ref|builder)|s\d+-(port|tcp|udp|dom)|h-dbs|h-env)$/
  // The app's ETag when the form was filled: the save sends it as
  // If-Match, and a 412 (saved by somebody else meanwhile) opens the
  // conflict dialog.
  let etag = ''
  let conflict = $state(false)

  // ---- form state ----
  let name = $state('')
  let mode = $state('image') // image | git | upload | follow
  // follow: the git app whose builds this app deploys (source.from_app).
  let fromApp = $state('')
  const buildApps = $derived(fleet.apps.filter((a) => a.project === where.project && a.builds && a.id !== id))
  let image = $state('')
  // What the image's config says (GET /api/images/inspect), offered to fill the form.
  let imgInfo = $state(null), imgErr = $state(''), imgApplied = $state(''), imgFor = ''
  // An image that is an add-on's own: running it as an app has no password,
  // backups or links.
  const imgKinds = { postgres: 'postgres', postgresql: 'postgres', pgvector: 'postgres', mysql: 'mysql', mariadb: 'mariadb', mongo: 'mongodb', redis: 'redis', valkey: 'valkey', clickhouse: 'clickhouse', 'clickhouse-server': 'clickhouse', rabbitmq: 'rabbitmq', nats: 'nats', meilisearch: 'meilisearch', qdrant: 'qdrant', redpanda: 'redpanda' }
  const addonKind = $derived(editing ? '' : imgKinds[image.trim().split('@')[0].split('/').pop().split(':')[0]] ?? '')
  async function inspectImg() {
    const ref = image.trim()
    if (mode !== 'image' || !ref || ref === imgFor || !/^[a-z0-9][A-Za-z0-9._/:@+-]*$/.test(ref)) return
    imgFor = ref; imgErr = ''; imgApplied = ''
    try {
      const r = await api.inspectImage(ref, where.project)
      if (image.trim() !== ref) return
      imgInfo = r
      if (!all) autoImg(ref)
    } catch (e) {
      if (image.trim() === ref) { imgInfo = null; imgErr = e.message }
    }
  }
  // Apply fills only what is still at its default: the first service's port,
  // volumes it does not have yet (filled from the image), the health path.
  function applyImg() {
    const h = imgInfo?.hints
    const s = services[0]
    if (!h || !s) return
    const done = []
    if (h.port && s.web && !s.tcp && (+s.port === 8080 || !s.port) && +s.port !== h.port) { s.port = h.port; done.push(`port ${h.port}`) }
    for (const path of h.volumes ?? []) {
      if (s.volumes.some((v) => v.path === path)) continue
      let name = path.split('/').filter(Boolean).pop()?.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'data'
      if (!/^[a-z]/.test(name)) name = 'v-' + name
      for (let n = 2, b = name; s.volumes.some((v) => v.name === name); n++) name = `${b}-${n}`
      s.volumes.push({ name, path, uid: h.uid && h.uid > 0 ? h.uid : '', from: '', seed: true })
      done.push(`volume ${path}`)
    }
    if (oneOnly(s) && s.count > 1) s.count = 1
    if (h.health_path && !s.hc.on && s.health_path === '/' && h.health_path !== '/' && (!h.health_port || h.health_port === +s.port)) { s.health_path = h.health_path; done.push(`health check ${h.health_path}`) }
    imgApplied = done.length ? `Filled in: ${done.join(', ')}.` : 'Nothing to fill in: the form already has these.'
  }
  // The short form fills the image's settings in by itself; what an earlier
  // image filled in goes first. volumes (paths), port and health as filled.
  let imgAuto = null
  function autoImg(ref) {
    const s = services[0]
    if (!s) return
    if (imgAuto) {
      s.volumes = s.volumes.filter((v) => !imgAuto.volumes.includes(v.path))
      if (+s.port === imgAuto.port) s.port = 8080
      if (s.health_path === imgAuto.health) s.health_path = '/'
    }
    const before = s.volumes.map((v) => v.path), port = +s.port, health = s.health_path
    applyImg()
    imgAuto = { port: +s.port !== port ? +s.port : 0, health: s.health_path !== health ? s.health_path : '', volumes: s.volumes.map((v) => v.path).filter((p) => !before.includes(p)) }
    suggestName(ref.split('@')[0].split('/').pop().split(':')[0])
  }
  // The name of a new app, while nobody typed one.
  let autoName = ''
  function suggestName(from) {
    const n = (from ?? '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^[^a-z]+|-+$/g, '').slice(0, 30).replace(/-+$/, '')
    if (!editing && n && (!name.trim() || name === autoName) && !fleet.apps.some((a) => a.project === where.project && a.environment === where.environment && a.name === n)) name = autoName = n
  }
  // What the repository says (GET /api/detect, the deploy button's): the
  // port, the stack and a database the code expects. Silent when it cannot
  // be read; the build finds out.
  let repoInfo = $state(null), repoFor = '', repoPort = 0
  $effect(() => {
    const [url, ref, dir] = [src.repo.trim(), src.ref.trim(), src.context.trim()]
    if (all || mode !== 'git' || !/^https:\/\/[^/]+\/[^/]+\/\S+$/.test(url)) { if (mode !== 'git') { repoInfo = null; repoFor = '' } return }
    const key = [url, ref, dir].join(' ')
    if (key === repoFor) return
    const t = setTimeout(async () => {
      repoFor = key; repoInfo = null
      try {
        const d = await api.detectRepo({ repo: url, ...(ref ? { ref } : {}), ...(dir ? { path: dir } : {}) })
        if (repoFor !== key) return
        repoInfo = d
        suggestName(d.name)
        const s = services[0], port = d.app?.services?.[0]?.port ?? d.stack?.port
        const st = d.stack?.static
        if (d.stack?.builder === 'static' && st && src.builder === 'auto') {
          src.builder = 'static'
          site = { ...site, dir: st.dir ?? '', command: st.command ?? '', spa: !!st.spa }
        }
        if (s?.web && !s.tcp && port && (+s.port === 8080 || +s.port === repoPort)) s.port = repoPort = port
      } catch { /* the build says what is wrong */ }
    }, 600)
    return () => clearTimeout(t)
  })
  // conn: "gh:<name>" (GitHub App), "git:<name>" (GitLab/Gitea connection) or "" (any URL).
  let src = $state({ repo: '', ref: '', builder: 'auto', dockerfile: '', context: '', config_path: '', token: '', conn: '', cache: true, keep_images: '', build_args: '', build_secrets: [], watch_paths: '', platforms: [], base_updates: id ? 'off' : 'notify', secret_scan: 'warn', secret_scan_ignore: '', known_hosts: '' })
  // Static site (builder static): output dir, build command and image, SPA fallback, redirects as lines "from to [code]".
  let site = $state({ dir: '', command: '', image: '', spa: false, redirects: '' })
  const redirectLine = (l) => l.trim().split(/\s+/)
  // Build arguments: NAME=value per line (the value may hold = and spaces).
  function parseBuildArgs(text) {
    const out = {}
    for (const line of (text ?? '').split('\n')) {
      if (!line.trim()) continue
      const i = line.indexOf('=')
      out[(i < 0 ? line : line.slice(0, i)).trim()] = i < 0 ? '' : line.slice(i + 1)
    }
    return out
  }
  function buildArgsError(text) {
    const names = Object.keys(parseBuildArgs(text))
    const bad = names.find((k) => !envKeyRe.test(k))
    if (bad) return `“${bad}” is not a valid name (letters, digits, _).`
    if (names.length > 50) return 'At most 50 build arguments.'
    return ''
  }
  function parseRedirects(text) {
    return text.split('\n').filter((l) => l.trim()).map((l) => { const [from, to, code] = redirectLine(l); return { from, to, ...(code ? { code: +code } : {}) } })
  }
  let hadSource = $state(false)

  // Connections (GitHub Apps, GitLab/Gitea): pick a repository and branch from a list.
  let ghApps = $state([])
  let gitConns = $state([])
  let repos = $state(null) // null: not loaded
  let branches = $state(null)
  let repoError = $state('')
  const ghConnected = $derived(ghApps.filter((g) => !g.pending))
  const forgeTitle = { gitlab: 'GitLab', gitea: 'Gitea' }
  const connOptions = $derived([
    ...ghConnected.map((g) => ({ value: 'gh:' + g.name, label: `GitHub · ${g.name}${g.installations.length ? ` (${g.installations.map((i) => i.account).join(', ')})` : ''}` })),
    ...gitConns.map((c) => ({ value: 'git:' + c.name, label: `${forgeTitle[c.kind] ?? c.kind} · ${c.name} (${c.url.replace(/^https?:\/\//, '')})` })),
  ])
  const connKind = $derived(src.conn.split(':')[0])
  const connName = $derived(src.conn.slice(src.conn.indexOf(':') + 1))
  const connTitle = $derived(connKind === 'gh' ? 'GitHub' : forgeTitle[gitConns.find((c) => c.name === connName)?.kind] ?? 'the git host')
  const stripGit = (u) => u.replace(/\.git$/, '')
  let defaultsSet = false
  function pickDefaultConn() {
    if (editing || src.conn || defaultsSet) return
    const gh = ghApps.find((g) => !g.pending && g.installations.length)
    if (gh) src.conn = 'gh:' + gh.name
    else if (gitConns.length) src.conn = 'git:' + gitConns[0].name
  }
  // Node pools for the placement pickers.
  let pools = $state([])
  api.pools().then((ps) => { pools = ps }).catch(() => {})
  // Platforms of multi-platform builds (app.PlatformArch's keys; at most 4).
  const platformList = ['linux/amd64', 'linux/arm64', 'linux/arm/v7', 'linux/arm/v6', 'linux/386', 'linux/ppc64le', 'linux/s390x', 'linux/riscv64']
  const archOf = { 'linux/amd64': 'amd64', 'linux/arm64': 'arm64', 'linux/arm/v7': 'arm', 'linux/arm/v6': 'arm', 'linux/386': '386', 'linux/ppc64le': 'ppc64le', 'linux/s390x': 's390x', 'linux/riscv64': 'riscv64' }
  // The nodes' architectures per pool, and selected platforms no node runs
  // (the save is refused while every service's pool lacks them).
  const nodeArchs = $derived(pools.filter((p) => p.archs?.length).map((p) => `${p.archs.join(', ')} (${p.name})`).join('; '))
  const noNode = $derived.by(() => {
    const have = new Set(pools.flatMap((p) => p.archs ?? []))
    return have.size > 0 && src.platforms.length > 0 && !src.platforms.some((p) => have.has(archOf[p])) ? 'No node runs any of these platforms.' : ''
  })
  Promise.all([
    api.githubApps().then((gs) => { ghApps = gs }).catch(() => {}),
    api.gitConnections().then((cs) => { gitConns = cs }).catch(() => {}),
  ]).then(() => { pickDefaultConn(); defaultsSet = true })
  $effect(() => {
    const c = src.conn
    if (!c) return
    repos = null; repoError = ''
    const load = c.startsWith('gh:') ? api.githubRepos(c.slice(3)) : api.gitRepos(c.slice(4))
    load.then((rs) => { if (src.conn === c) repos = rs }).catch((e) => { repoError = e.message; repos = [] })
  })
  const selRepo = $derived(repos?.find((r) => stripGit(r.clone_url) === src.repo.trim()))
  $effect(() => {
    const c = src.conn, full = selRepo?.full_name
    branches = null
    if (!c || !full) return
    const load = c.startsWith('gh:') ? api.githubBranches(c.slice(3), full) : api.gitBranches(c.slice(4), full)
    load.then((bs) => { if (src.conn === c && selRepo?.full_name === full) branches = bs }).catch(() => { branches = [] })
  })
  // Git over SSH (#832): the app's deploy key clones; the branch picker
  // reads the saved repository's branches with it.
  const sshRepo = $derived(mode === 'git' && !src.conn && isSSHRepo(src.repo.trim()))
  let savedRepo = $state('')
  let sshBranches = $state([])
  $effect(() => {
    if (!editing || !sshRepo || src.repo.trim() !== savedRepo) { sshBranches = []; return }
    api.deployKeyBranches(id).then((bs) => { sshBranches = bs }).catch(() => { sshBranches = [] })
  })
  function pickRepo(url) {
    src.repo = url
    const r = repos?.find((x) => stripGit(x.clone_url) === url)
    if (r) src.ref = r.default_branch
  }
  let seq = 0
  const pageCodes = ['502', '503', '504']
  // Response headers (app/headers.go): what the API accepts.
  const hdrNameRe = /^[A-Za-z0-9][A-Za-z0-9-]{0,63}$/
  const hdrValueRe = /^[ !#-[\]-z|~]*$/
  const hdrFixed = ['connection', 'keep-alive', 'proxy-authenticate', 'proxy-authorization', 'proxy-connection', 'te', 'trailer', 'transfer-encoding', 'upgrade', 'content-length', 'content-encoding', 'date']
  // CORS (app/cors.go): an origin is a scheme and a host (an optional "*." first label) and port.
  const corsOriginRe = /^https?:\/\/(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?(:[0-9]{1,5})?$/
  const corsDefaultMethods = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE']
  // Country codes from the form's text: upper case, without repeats.
  const geoCodes = (t) => [...new Set(t.toUpperCase().split(/[\s,]+/).filter(Boolean))]
  // Limits (app/limits.go): a size as Caddy reads it, SI (KB) or binary (KiB).
  const limSizeRe = /^\d{1,12}\s*([kmg]i?b|b)?$/i
  const limDurRe = /^(\d+(\.\d+)?(ms|s|m|h))+$/
  // Redirects and rewrites (app/redirects.go): from is a path or a prefix ending in *; to may use {path} once.
  const ruleFromRe = /^\/[A-Za-z0-9._~!$&'()+,;=:@/-]*\*?$/
  const redirToRe = /^(\/|https?:\/\/[A-Za-z0-9.-]+(:[0-9]{1,5})?(\/|$))[A-Za-z0-9._~!$&'()*+,;=:@%/?#-]*$/
  const rewriteToRe = /^\/[A-Za-z0-9._~!$&'()+,;=:@/-]*$/
  const redirCodes = [301, 302, 307, 308]
  const referrerPolicies = ['no-referrer', 'no-referrer-when-downgrade', 'origin', 'origin-when-cross-origin', 'same-origin', 'strict-origin', 'strict-origin-when-cross-origin', 'unsafe-url']
  const pageHint = { 502: 'the app answered with something invalid', 503: 'no instance is healthy or reachable', 504: 'the app took too long' }
  // A TCP / UDP service's public ports: an empty number input is off.
  // "auto" asks the save for a free port of the range (templates use it).
  const portSet = (p) => p !== null && p !== undefined && p !== ''
  const isAutoPort = (p) => String(p).trim().toLowerCase() === 'auto'
  const edgePortOk = (p) => isAutoPort(p) || (/^\d+$/.test(String(p).trim()) && +p >= 10000 && +p <= 10999)
  const edgePortBody = (p) => isAutoPort(p) ? 'auto' : +p
  const fixedPorts = (ps) => ps.filter((p) => portSet(p) && !isAutoPort(p)).map(Number)
  const edgePorts = (x) => fixedPorts([x.tcp ? x.tcp_port : null, x.tcp ? x.udp_port : null, ...(x.xp ?? []).flatMap((p) => [p.tcp, p.udp])])
  const xpNameRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  // autoscale.metric as form state (ScaleMetricFields) and back.
  const metricState = (m) => ({ kind: m?.queue ? 'queue' : m?.query ? 'query' : 'off', target: m?.target ?? 10,
    metric: m?.query?.metric ?? '', func: m?.query?.func ?? 'avg', quantile: m?.query?.quantile ?? 0.95, window: m?.query?.window_seconds ?? 0,
    service: m?.query?.service ?? '', labels: Object.entries(m?.query?.labels ?? {}).map(([k, v]) => `${k}=${v}`).join(', '),
    database: m?.queue?.addon ?? '', queue: m?.queue?.name ?? '' })
  const metricLabels = (t) => Object.fromEntries(t.split(',').map((x) => x.trim()).filter(Boolean).map((x) => [x.split('=')[0].trim(), x.slice(x.indexOf('=') + 1).trim()]))
  const metricBody = (m) => m.kind === 'off' ? {} : { metric: { target: +m.target, ...(m.kind === 'queue' ? { queue: { addon: m.database, name: m.queue.trim() } } : {
    query: { metric: m.metric.trim(), func: m.func, ...(m.func === 'histogram_quantile' ? { quantile: +m.quantile } : {}), ...(+m.window ? { window_seconds: +m.window } : {}),
      ...(m.service ? { service: m.service } : {}), ...(m.labels.trim() ? { labels: metricLabels(m.labels) } : {}) } }) } }
  // stored: a service of the saved app (else new: no_new_privileges on).
  const svc = (s = {}, stored = false) => ({
    key: ++seq, name: s.name ?? '', web: s.port ? true : s.name === undefined, port: s.port ?? 8080,
    count: s.count ?? ((s.volumes ?? []).length && !s.concurrent_volumes ? 1 : 2), conc: !!s.concurrent_volumes, domains: s.domains ?? [], health_path: s.health_path ?? '/', start_timeout: s.start_timeout ?? '',
    cpu: s.cpu ?? 200, memory_mb: s.memory_mb ?? 256, command: formatCommand(s.command), entrypoint: formatCommand(s.entrypoint),
    asz: { on: !!s.auto_size, ...autoSizeForm(s.auto_size, s.cpu ?? 200, s.memory_mb ?? 256) },
    memmax: { on: !!s.memory_max_mb, mb: s.memory_max_mb || Math.max(512, (s.memory_mb ?? 256) * 2) },
    gpu: { on: !!s.gpu, count: s.gpu?.count ?? 1, vendor: s.gpu?.vendor ?? '', model: s.gpu?.model ?? '' },
    disk: { on: !!s.disk_mb, mb: s.disk_mb || 1024 },
    // Graceful shutdown (shutdown): empty fields keep Nomad's defaults.
    sd: { on: !!s.shutdown, timeout: s.shutdown?.timeout ?? '', signal: s.shutdown?.signal ?? '', delay: s.shutdown?.delay ?? '' },
    volumes: (s.volumes ?? []).map((v) => ({ ...v, uid: v.uid ?? '', from: v.from ?? '' })), open: true,
    // Where its own volumes are: fixed once the saved service has some.
    vstore: { fixed: stored && (s.volumes ?? []).some((v) => !v.from), on: (s.volumes ?? []).find((v) => !v.from)?.storage || (stored && (s.volumes ?? []).some((v) => !v.from) ? 'node' : '') },
    grp: { edge: false, scaling: false, deploy: false, health: false, runtime: false, files: false, placement: false }, // folded groups open (svcGroups)
    redirect_from: s.redirect_from ?? [], allow_ips: s.allow_ips ?? [], path: s.path ?? '', strip: !!s.strip_prefix,
    waf: { mode: s.waf?.mode ?? '', paranoia: s.waf?.paranoia || 1, exclude: (s.waf?.exclude ?? []).map(String) },
    rl: { on: !!s.rate_limit, requests: s.rate_limit?.requests ?? 100, per: s.rate_limit?.per ?? '1m', paths: s.rate_limit?.paths ?? [] },
    tcp: !!(s.tcp_port || s.udp_port), tcp_port: s.tcp_port ?? (s.udp_port ? null : 'auto'), udp_port: s.udp_port ?? null,
    // Extra ports (extra_ports): name, container port, optional public TCP/UDP ports.
    xp: (s.extra_ports ?? []).map((p) => ({ key: ++seq, name: p.name ?? '', port: p.port ?? '', tcp: p.tcp_port ?? '', udp: p.udp_port ?? '' })),
    pl: { pool: s.placement?.pool ?? '', prefer: !!s.placement?.prefer, spread: s.placement?.spread ?? '' },
    sleep: { on: !!s.sleep_after, after: s.sleep_after ?? '30m' },
    // mode global (app/global.go): one instance on every eligible node.
    global: s.mode === 'global',
    maint: { on: !!s.maintenance?.enabled, message: s.maintenance?.message ?? '', allow_ips: s.maintenance?.allow_ips ?? [] },
    pages: { 502: s.error_pages?.['502'] ?? '', 503: s.error_pages?.['503'] ?? '', 504: s.error_pages?.['504'] ?? '' },
    sso: { on: !!s.sign_in, teams: s.sign_in?.teams ?? [], users: s.sign_in?.users ?? [] },
    hdr: { set: Object.entries(s.headers?.set ?? {}).map(([name, value]) => ({ key: ++seq, name, value })), remove: s.headers?.remove ?? [],
      sec: { on: !!s.headers?.security, hsts: s.headers?.security?.hsts_max_age || 31536000, sub: !!s.headers?.security?.include_subdomains,
        frame: s.headers?.security?.frame_options || 'SAMEORIGIN', ref: s.headers?.security?.referrer_policy || 'strict-origin-when-cross-origin' } },
    cors: { on: !!s.cors, origins: s.cors?.origins ?? [], methods: s.cors?.methods ?? [], headers: s.cors?.headers ?? [], expose: s.cors?.expose ?? [],
      credentials: !!s.cors?.credentials, max_age: s.cors?.max_age || 600 },
    cache: { on: !!s.cache?.enabled, ttl: s.cache?.ttl ?? '', exclude: s.cache?.exclude ?? [] },
    lim: { on: !!s.limits, max_body: s.limits?.max_body ?? '', dial: s.limits?.dial_timeout ?? '', read: s.limits?.read_timeout ?? '', write: s.limits?.write_timeout ?? '' },
    mtls: { on: !!s.client_auth, mode: s.client_auth?.mode || 'require', ca: s.client_auth?.ca ?? '' },
    // Country rules (app/geo.go): allow or deny ISO 3166-1 alpha-2 codes.
    geo: { on: !!s.geo, mode: s.geo?.deny?.length ? 'deny' : 'allow', codes: (s.geo?.deny?.length ? s.geo.deny : s.geo?.allow ?? []).join(' ') },
    redirs: (s.redirects ?? []).map((r) => ({ key: ++seq, from: r.from, to: r.to, code: r.code || 301 })),
    rewrites: (s.rewrites ?? []).map((r) => ({ key: ++seq, from: r.from, to: r.to })),
    auth: (s.basic_auth ?? []).map((u) => ({ key: ++seq, user: u.user, password: '', hash: u.password_hash ?? '' })),
    auto: !!s.autoscale,
    sched: (s.schedule ?? []).map((en) => ({ key: ++seq, cron: en.cron, off: en.count === 0, count: en.count ?? 1, min: en.min ?? 1, max: en.max ?? 2 })),
    sched_tz: s.schedule_time_zone ?? '',
    as: { min: s.autoscale?.min ?? 2, max: s.autoscale?.max ?? 6, cpu: s.autoscale?.cpu_percent ?? (s.autoscale ? 0 : 70),
      mem: s.autoscale?.memory_percent ?? 0, rps: s.autoscale?.requests_per_second ?? 0, cooldown: s.autoscale?.cooldown_seconds ?? 120,
      metric: metricState(s.autoscale?.metric) },
    dep: { strategy: s.deploy?.strategy || 'rolling', weight: s.deploy?.weight ?? (s.deploy?.strategy === 'blue_green' ? 0 : 10),
      auto: !!s.deploy?.auto_promote_seconds, after: s.deploy?.auto_promote_seconds ?? 600 },
    vf: { on: !!s.verify, path: s.verify?.path ?? '/', status: s.verify?.status ?? '', body: s.verify?.body ?? '',
      for: s.verify?.for ?? '1m', every: s.verify?.every ?? '10s', failures: s.verify?.failures ?? 3, rollback: s.verify?.on_failure !== 'notify',
      // req: HTTP checks (a path); alerts: watch the app's alerts after the deploy.
      req: !s.verify || !!s.verify.path, alerts: !!s.verify?.alerts, aWindow: s.verify?.alerts?.window ?? '10m',
      aKinds: (s.verify?.alerts?.kinds ?? []).join(', '), aRollback: s.verify?.alerts?.action !== 'notify' },
    // depends_on: "service:web" / "database:main" / "app:api.web" (another
    // app's service; "app:api" for its first service with a port) -> condition
    after: Object.fromEntries((s.depends_on ?? []).map((d) => [d.addon ? `database:${d.addon}` : d.app ? `app:${d.app}${d.service ? '.' + d.service : ''}` : `service:${d.service}`, d.condition || 'healthy'])),
    // Config files; a stored secret's content is never returned (hash only).
    files: (s.files ?? []).map((f) => ({ key: ++seq, path: f.path, content: f.content ?? '', mode: f.mode ?? '', secret: !!f.secret,
      stored: f.secret ? (f.content_sha256 ?? '') : '' })),
    // The service's own env (over the app's): values are never returned,
    // so an edited service keeps its keys unless replaced or removed.
    senv: { keys: [], mode: 'replace', text: '' },
    // Sidecar, init and post_stop tasks (sidecars); env as KEY=value lines.
    sc: (s.sidecars ?? []).map((x) => ({ key: ++seq, name: x.name, image: x.image ?? '', command: formatCommand(x.command), entrypoint: formatCommand(x.entrypoint), lifecycle: x.lifecycle || 'sidecar',
      env: Object.entries(x.env ?? {}).map(([k, v]) => `${k}=${v}`).join('\n'), inherit: x.inherit_env ?? !x.image, cpu: x.cpu ?? 100, memory_mb: x.memory_mb ?? 128,
      ctr: containerState(x.container) })),
    // Docker options of the app task (container).
    ctr: containerState(s.container, !stored),
    // A custom health check (health): type, timing, restarts.
    hc: { on: !!s.health, type: s.health ? (s.health.type || 'http') : (s.port || s.name === undefined ? 'http' : 'command'), path: s.health?.path ?? s.health_path ?? '/',
      headers: Object.entries(s.health?.headers ?? {}).map(([k, v]) => `${k}: ${v}`).join('\n'), host: s.health?.host ?? '',
      grpc: s.health?.grpc_service ?? '', command: formatCommand(s.health?.command), interval: s.health?.interval ?? '10s',
      timeout: s.health?.timeout ?? '3s', failures: s.health?.failures ?? '', grace: s.health?.grace ?? '' },
    mx: { on: !!s.metrics, port: s.metrics?.port ?? '', path: s.metrics?.path ?? '/metrics', interval: s.metrics?.interval ?? '30s' },
    slo: { on: !!s.slo, window: s.slo?.window ?? '7d', availOn: s.slo ? !!s.slo.availability : true, avail: s.slo?.availability ?? 99.9,
      latOn: !!s.slo?.latency, pct: s.slo?.latency?.percentile ?? 95, ms: s.slo?.latency?.ms ?? 500 },
  })
  // What a service can start after: other services with a port (they
  // register in Consul), services with a port of the environment's other
  // apps, and the linked databases, by name.
  const dbShort = (id) => id.split('--').pop()
  const envApps = $derived(fleet.apps.filter((a) => a.project === where.project && a.environment === where.environment && a.id !== id && a.name !== name.trim())
    .toSorted((a, b) => a.name.localeCompare(b.name)))
  // Other apps' services are picked from a list (an environment may have
  // many); the chosen ones show as chips. A stored wait the list does not
  // show (an app's first service: "app:api", an app not loaded) is kept.
  const appServices = $derived(envApps.flatMap((a) => (a.services ?? []).filter((v) => v.port).map((v) => `${a.name}.${v.name}`)))
  const appOptions = (s) => appServices.filter((n) => !(`app:${n}` in s.after))
  const depTargets = (s) => [
    ...services.filter((o) => o !== s && o.web && o.name).map((o) => ({ key: `service:${o.name}`, kind: 'service', name: o.name })),
    ...Object.entries(links).filter(([, l]) => l.on || l.ro?.on).map(([db]) => ({ key: `database:${dbShort(db)}`, kind: 'database', name: dbShort(db) })),
    ...Object.keys(s.after).filter((k) => k.startsWith('app:')).map((k) => ({ key: k, kind: 'app', name: k.slice(4) })),
  ]
  // A service that, following "start after", comes back to itself.
  const dependsCycle = (start) => {
    const next = (s) => Object.entries(s.after).filter(([k, c]) => c && k.startsWith('service:')).map(([k]) => services.find((o) => o.name === k.slice(8) && o.web)).filter(Boolean)
    const seen = new Set()
    const walk = (s) => next(s).some((o) => o === start || (!seen.has(o) && (seen.add(o), walk(o))))
    return walk(start)
  }
  // Other services of the app with volumes of their own: what a volume can
  // be shared from (one volume, both services on its node).
  // On shared storage a volume is mounted by one service at a time.
  const sharedOn = $derived(sys.info?.features?.shared_storage === true)
  const storageOf = (s) => s.vstore.on || (sharedOn ? 'shared' : 'node')
  // Several instances may use its volumes: only on shared storage, when allowed.
  const together = (s) => s.conc && storageOf(s) === 'shared' && s.volumes.some((v) => !v.from)
  const oneOnly = (s) => s.volumes.length > 0 && !together(s)
  const sharable = (s) => services.filter((o) => o !== s && o.name && storageOf(o) !== 'shared').map((o) => ({ name: o.name, vols: o.volumes.filter((v) => !v.from && v.name).map((v) => v.name) })).filter((o) => o.vols.length)
  const latencyBounds = [5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000]
  const strategies = [
    { key: 'rolling', label: 'Rolling', help: 'One new instance at a time; each one takes over once healthy.' },
    { key: 'canary', label: 'Canary', help: 'One new instance next to the old ones gets a share of the traffic until you promote or abort it.' },
    { key: 'blue_green', label: 'Blue-green', help: 'A full set of new instances, reachable with the canary header or cookie; promote switches all traffic at once.' },
  ]
  let services = $state([svc({ name: 'web', port: 8080, count: 2 })])
  // open: a saved entry starts folded (its schedule and command on one line).
  const cronRow = (c = {}) => ({
    open: !c.command,
    key: ++seq, name: c.name ?? '', schedule: c.schedule ?? '0 3 * * *', time_zone: c.time_zone ?? '',
    command: formatCommand(c.command), entrypoint: formatCommand(c.entrypoint), cpu: c.cpu ?? 200, memory_mb: c.memory_mb ?? 256, on: !c.suspended,
    max_duration: c.max_duration ?? '', grace: c.grace ?? '',
    after: (c.after ?? []).map((x) => ({ key: ++seq, entry: x.entry, on: x.on || 'success' })),
  })
  // A Go duration ("90s", "1h30m") in seconds; NaN when it is not one.
  const durSecs = (v) => {
    const m = v.trim().match(/^((\d+(\.\d+)?)(h|m|s))+$/) ? [...v.trim().matchAll(/(\d+(?:\.\d+)?)(h|m|s)/g)] : null
    return m ? m.reduce((t, x) => t + +x[1] * { h: 3600, m: 60, s: 1 }[x[2]], 0) : NaN
  }
  let cron = $state([])
  let release = $state('')
  let links = $state({}) // dbId -> { on, env, parts: {host: 'DB_HOST', …}, adv }
  // A database created on save before the app and linked to it (#603), or
  // null: { kind, version, name, env }.
  let newDb = $state(null)
  let savingStep = $state('') // what save() is doing now, for the button
  const linkedEnvs = () => Object.entries(links).filter(([, l]) => l.on).map(([, l]) => l.env.trim())
  function addNewDb() {
    const taken = new Set(fleet.dbs.filter((d) => d.project === where.project && d.environment === where.environment).map((d) => d.name))
    const nm = ['db', 'main', 'data'].find((n) => !taken.has(n)) ?? `db${taken.size + 1}`
    newDb = { kind: 'postgres', version: '', name: nm, env: linkEnv({ name: nm, kind: 'postgres' }, linkedEnvs()) }
    tick().then(() => document.getElementById('nd-kind')?.focus())
  }
  function newDbKind(kind) {
    const was = dbKind[newDb.kind]?.env
    newDb.kind = kind
    if (!newDb.env.trim() || newDb.env === was || newDb.env.endsWith('_' + was)) newDb.env = linkEnv({ name: newDb.name, kind }, linkedEnvs())
  }
  // Parts of a connection for apps that do not read a URL (env_parts).
  const linkParts = [
    { k: 'host', hint: 'DB_HOST' }, { k: 'port', hint: 'DB_PORT' }, { k: 'hostport', hint: 'DB_HOSTPORT' },
    { k: 'user', hint: 'DB_USER' }, { k: 'password', hint: 'DB_PASSWORD' }, { k: 'database', hint: 'DB_NAME' },
    // ClickHouse's native TCP protocol (its own service, port 9000 inside).
    { k: 'native_hostport', hint: 'CLICKHOUSE_NATIVE_HOSTPORT', kinds: ['clickhouse'] },
  ]
  const noParts = () => Object.fromEntries(linkParts.map((p) => [p.k, '']))
  // DATABASE_URL → DATABASE_REPLICA_URL: the read-only link's default name.
  // Engines with a user of the app's own per link (role).
  const roleKinds = ['postgres', 'mysql', 'mariadb']
  const replicaEnv = (env) => (env.endsWith('_URL') ? env.slice(0, -4) : env) + '_REPLICA_URL'
  let envKeys = $state([])
  let envMode = $state('replace') // keep | replace | clear
  let envRows = $state([{ k: '', v: '' }])
  // Env groups of the project the app takes, in order (a later one wins).
  let envGroups = $state([])
  let groupsAvail = $state([])
  api.envGroups(where.project).then((gs) => {
    const names = gs.filter((g) => !g.environment || g.environment === where.environment).map((g) => g.name)
    groupsAvail = [...new Set(names)]
  }).catch(() => {})
  // Env keys that are (not) secrets whatever the patterns and the
  // credential detection say (#753).
  let secretKeys = $state([])
  let notSecretKeys = $state([])
  let schema = $state([]) // env_schema rows (lib/envschema.js)
  const credHint = (k, v) => (k && !namedSecret(k) && !secretKeys.includes(k) && !notSecretKeys.includes(k) ? credentialKind(v) : '')
  const secretKeyError = (k, list, other) => !secretKeyRe.test(k) ? 'An env key, or service:KEY.' : list.includes(k) ? 'Already listed.' : other.includes(k) ? 'Listed in the other list.' : ''
  const toggleGroup = (g) => { envGroups = envGroups.includes(g) ? envGroups.filter((x) => x !== g) : [...envGroups, g] }
  let backup = $state({ kind: '', source: '', schedule: '0 3 * * *', keep_daily: 14, drill: '' })
  let hadBackup = $state(false)
  let labels = $state([])

  const envDbs = $derived(fleet.dbs.filter((d) => d.project === where.project && d.environment === where.environment))
  // Linked databases a service can scale on (autoscale.metric.queue).
  const queueDbs = $derived(Object.entries(links).filter(([, l]) => l.on).map(([id]) => envDbs.find((d) => d.id === id) ?? fleet.dbs.find((d) => d.id === id))
    .filter((d) => d && ['redis', 'valkey', 'rabbitmq'].includes(d.kind)).map((d) => ({ name: dbShort(d.id), kind: d.kind })))
  $effect(() => {
    for (const d of envDbs) if (!(d.id in links)) links[d.id] = { on: false, env: dbKind[d.kind]?.env ?? 'DATABASE_URL', parts: noParts(), adv: false, pooled: false, role: '', database: '', more: [], ro: { on: false, env: replicaEnv(dbKind[d.kind]?.env ?? 'DATABASE_URL') } }
  })

  let cas = $state({}) // the saved client_auth CAs' facts per service (GET client_cas)
  function loadApp() {
    loading = true; loadError = null
    for (const k of Object.keys(links)) links[k] = { ...links[k], on: false, role: '', database: '', more: [], ro: { ...links[k].ro, on: false } } // a reload starts from the stored links
    api.app(id).then(({ app: a, env_keys, service_env_keys, etag: et, client_cas }) => {
      etag = et ?? ''
      cas = client_cas ?? {}
      name = a.name
      labels = labelsToTags(a.labels)
      mode = a.source ? (a.source.from_app ? 'follow' : a.source.upload ? 'upload' : 'git') : 'image'
      fromApp = a.source?.from_app ?? ''
      hadSource = !!a.source
      image = a.source ? '' : a.image
      if (a.source?.static) site = { dir: a.source.static.dir ?? '', command: a.source.static.command ?? '', image: a.source.static.image ?? '', spa: !!a.source.static.spa, redirects: (a.source.static.redirects ?? []).map((r) => `${r.from} ${r.to}${r.code && r.code !== 301 ? ' ' + r.code : ''}`).join('\n') }
      if (a.source && !a.source.from_app) savedRepo = a.source.repo ?? ''
      if (a.source && !a.source.from_app) src = { repo: a.source.repo ?? '', ref: a.source.ref ?? '', builder: a.source.builder || 'auto', dockerfile: a.source.dockerfile ?? '', context: a.source.context ?? '', config_path: a.source.config_path ?? '', cache: a.source.cache !== false, keep_images: a.source.keep_images ? String(a.source.keep_images) : '', build_args: Object.entries(a.source.build_args ?? {}).map(([k, v]) => `${k}=${v}`).join('\n'), build_secrets: [...(a.source.build_secrets ?? [])], platforms: [...(a.source.platforms ?? [])], watch_paths: (a.source.watch_paths ?? []).join('\n'), base_updates: a.source.base_updates || 'off', secret_scan: a.source.secret_scan?.mode || 'warn', secret_scan_ignore: (a.source.secret_scan?.ignore ?? []).join('\n'), known_hosts: a.source.known_hosts ?? '', token: '', conn: a.source.github ? 'gh:' + a.source.github : a.source.git ? 'git:' + a.source.git : '' }
      services = a.services.map((s) => {
        const keys = service_env_keys?.[s.name] ?? []
        return withGroups({ ...svc(s, true), web: !!s.port, open: a.services.length < 3, senv: { keys, mode: keys.length ? 'keep' : 'replace', text: '' } })
      })
      cron = (a.cron ?? []).map(cronRow)
      release = formatCommand(a.release)
      // The primary's links first: a replica's link shows next to its own.
      for (const l of [...(a.addons ?? [])].sort((x, y) => !!x.replica - !!y.replica)) {
        const cur = links[l.addon]
        // The form edits one link per add-on; others (say, a second
        // database inside it) are kept as they are.
        if (cur && (l.replica ? cur.ro?.on || (cur.on && (cur.database ?? '') !== (l.database ?? '')) : cur.on)) {
          const { name: _n, kind: _k, ...rest } = l
          links[l.addon].more = [...(cur.more ?? []), rest]
          continue
        }
        const env = l.env || (dbKind[l.kind]?.env ?? 'DATABASE_URL')
        if (l.replica) { // the read-only endpoint, next to (or without) the primary's link
          links[l.addon] ??= { on: false, env: dbKind[l.kind]?.env ?? 'DATABASE_URL', parts: noParts(), adv: false, role: '', database: '', more: [] }
          links[l.addon].ro = { on: true, env }
          if (l.role) links[l.addon].role = l.role
          if (l.database) links[l.addon].database = l.database
          continue
        }
        const parts = { ...noParts(), ...(l.env_parts ?? {}) }
        links[l.addon] = { on: true, env, parts, adv: Object.values(parts).some(Boolean), pooled: !!l.pooled, role: l.role ?? '', database: l.database ?? '', more: cur?.more ?? [], ro: links[l.addon]?.ro ?? { on: false, env: replicaEnv(env) } }
      }
      envKeys = env_keys ?? []
      envGroups = a.env_groups ?? []
      secretKeys = a.secret_keys ?? []
      notSecretKeys = a.not_secret_keys ?? []
      schema = schemaRows(a.env_schema)
      envMode = envKeys.length ? 'keep' : 'replace'
      srcOpen = { build: srcSet('build').length > 0, release: srcSet('release').length > 0 }
      if (a.backup) { hadBackup = true; backup = { kind: a.backup.kind, source: '', schedule: a.backup.schedule, keep_daily: a.backup.keep_daily ?? 14, drill: a.backup.drill?.schedule ?? '' } }
      loading = false
      if (focusSection) tick().then(showSection)
    }).catch((e) => { loadError = e; loading = false })
  }
  if (editing) loadApp()

  // The apps domain (#602): a new app's web services start with their
  // name under the cluster's apps domain, e.g. web-production-shop.apps.example.com
  // (asked from the API: a name another app took gets a hash). It stays
  // editable; a name the user removed is not filled in again.
  const autoDomains = {} // service key -> the name filled in
  let autoTimer
  $effect(() => {
    if (editing || !sys.info?.apps_domain || nameError(name)) return
    const n = name, want = services.filter((s) => s.web && !s.tcp).map((s) => [s.key, s.name || 'web'])
    clearTimeout(autoTimer)
    autoTimer = setTimeout(async () => {
      for (const [key, svcName] of want) {
        if (!segRe.test(svcName)) continue
        let domain = ''
        try { ({ domain } = await api.suggestDomain(where.project, where.environment, n, svcName)) } catch { continue }
        const s = untrack(() => services.find((x) => x.key === key))
        if (!s || !domain) continue
        const prev = autoDomains[key]
        if ((!prev && !s.domains.length) || (prev && s.domains.length === 1 && s.domains[0] === prev)) { s.domains = [domain]; autoDomains[key] = domain }
      }
    }, 300)
    return () => clearTimeout(autoTimer)
  })
  const isAuto = (s) => !!sys.info?.apps_domain && s.domains.some((d) => d.endsWith('.' + sys.info.apps_domain))

  // ---- validation ----
  // The name offered for an app's own database: the app's, unless it is
  // the add-on's main one.
  function innerName(app, main) {
    const n = (String(app || 'app').toLowerCase().replace(/[^a-z0-9_]/g, '_').replace(/^[^a-z]+/, '') || 'app').slice(0, 44)
    return n === main ? `${n}_app` : n
  }
  // A link's own user and database; a database of its own always has a user.
  function linkUser(db, l) {
    if (!roleKinds.includes(envDbs.find((d) => d.id === db)?.kind)) return { role: '', database: '' }
    const database = l.ownDb || l.database ? (l.database ?? '').trim() : ''
    return { role: l.role || (database ? 'owner' : ''), database }
  }
  const errors = $derived.by(() => {
    const e = {}
    for (const [db, l] of Object.entries(links)) {
      const d = envDbs.find((x) => x.id === db)
      if (!d || !roleKinds.includes(d.kind) || !(l.on || l.ro?.on) || !(l.ownDb || l.database)) continue
      const n = (l.database ?? '').trim()
      if (!/^[a-z][a-z0-9_]{0,47}$/.test(n)) e[`link.${db}.database`] = 'A lowercase letter, then lowercase letters, digits or _.'
      else if (n === d.name) e[`link.${db}.database`] = "That is the add-on's main database."
    }
    if (!editing) { const n = nameError(name); if (n) e.name = n }
    if (mode === 'image' && !image.trim()) e.image = 'Enter an image, e.g. ghcr.io/acme/web:1.4.2.'
    if (mode === 'git' && src.conn && !src.repo.trim()) e.repo = 'Pick a repository.'
    else if (mode === 'git' && !/^https:\/\/\S+$/.test(src.repo.trim()) && !isSSHRepo(src.repo.trim())) e.repo = 'The repository must be an https URL or an SSH address (git@host:org/repo.git).'
    if (mode === 'follow' && !fromApp) e.fromApp = buildApps.length ? 'Pick the app whose builds to deploy.' : 'No app of this project builds from Git yet.'
    if ((mode === 'git' || mode === 'upload') && src.builder === 'static') {
      const bad = site.redirects.split('\n').findIndex((l) => {
        if (!l.trim()) return false
        const [from, to, code, extra] = redirectLine(l)
        return extra !== undefined || !/^\/\S*$/.test(from) || !to || !/^(\/|https?:\/\/)\S*$/.test(to) || (code && !['301', '302', '307', '308'].includes(code))
      })
      if (bad >= 0) e.site = `Redirect line ${bad + 1}: "/from /to" or "/from https://… 302" (codes 301, 302, 307, 308).`
      if (site.dir.includes('..')) e.siteDir = 'A directory inside the repository.'
    }
    if (!services.length) e.services = 'An app needs at least one service.'
    else if (services.some((s) => s.global) && !services.every((s) => s.global)) e.services = 'Run every service of the app on every node, or none: put a per-node service in an app of its own.'
    const seen = new Set()
    services.forEach((s, i) => {
      const n = nameError(s.name, 'Service name')
      if (n) e[`s${i}.name`] = n
      else if (seen.has(s.name)) e[`s${i}.name`] = 'This service name is already used.'
      seen.add(s.name)
      if (s.web && !(s.port >= 1 && s.port <= 65535)) e[`s${i}.port`] = 'Port 1–65535.'
      if (s.dep.strategy !== 'rolling' && !oneOnly(s) && (+s.dep.weight < 0 || +s.dep.weight > 100)) e[`s${i}.dep`] = 'Traffic share: 0–100 %.'
      else if (s.dep.strategy !== 'rolling' && !oneOnly(s) && s.dep.auto && !(+s.dep.after >= 30 && +s.dep.after <= 86400)) e[`s${i}.dep`] = 'Promote after 30 s to 1 day.'
      if (s.mx.on && !s.web && !(+s.mx.port >= 1 && +s.mx.port <= 65535)) e[`s${i}.mx`] = 'A worker has no port of its own: say where the metrics listen.'
      else if (s.mx.on && s.mx.port !== '' && !(+s.mx.port >= 1 && +s.mx.port <= 65535)) e[`s${i}.mx`] = 'Port: 1–65535 (empty = the service\'s port).'
      else if (s.mx.on && !s.mx.path.trim().startsWith('/')) e[`s${i}.mx`] = 'The path starts with /, e.g. /metrics.'
      const hc = s.hc
      if (hc.on) {
        const dur = (v) => (/^(\d+[hms])+$/.test(v) ? [...v.matchAll(/(\d+)([hms])/g)].reduce((t, m) => t + +m[1] * { h: 3600, m: 60, s: 1 }[m[2]], 0) : NaN)
        if (!s.web && hc.type !== 'command') e[`s${i}.hc`] = 'A worker has no port: use a command check.'
        else if (hc.type === 'command' && !parseCommand(hc.command).length) e[`s${i}.hc`] = 'Enter the command to run in the container.'
        else if (hc.type === 'http' && !/^\/\S*$/.test(hc.path.trim())) e[`s${i}.hc`] = 'The path starts with /, e.g. /healthz.'
        else if (hc.type === 'http' && hc.headers.split('\n').some((l) => l.trim() && !/^[A-Za-z0-9-]{1,64}:\s*\S/.test(l.trim()))) e[`s${i}.hc`] = 'Headers: one "Name: value" per line.'
        else if (!(dur(hc.timeout) < dur(hc.interval))) e[`s${i}.hc`] = 'The timeout must be shorter than the interval.'
        else if (hc.failures !== '' && !(+hc.failures >= 1 && +hc.failures <= 20)) e[`s${i}.hc`] = 'Restart after 1–20 failed checks (empty = never).'
      }
      if (s.vf.on && !vfReq(s) && !vfAlerts(s)) e[`s${i}.vf`] = 'Choose the requests, the alerts or both.'
      else if (s.vf.on && vfAlerts(s) && s.vf.aKinds.split(/[\s,]+/).filter(Boolean).some((k) => !/^[A-Za-z0-9_.-]{1,64}$/.test(k))) e[`s${i}.vf`] = 'Alert kinds: names like error_rate or a rule name, separated by commas.'
      else if (s.vf.on && vfReq(s) && !s.vf.path.startsWith('/')) e[`s${i}.vf`] = 'The path starts with /, e.g. /healthz.'
      else if (s.vf.on && vfReq(s) && s.vf.status !== '' && !(+s.vf.status >= 100 && +s.vf.status <= 599)) e[`s${i}.vf`] = 'Status: an HTTP status, 100–599 (empty = any 2xx or 3xx).'
      if (s.web && !s.tcp && s.slo.on && !s.slo.availOn && !s.slo.latOn) e[`s${i}.slo`] = 'Pick availability, latency or both.'
      else if (s.web && !s.tcp && s.slo.on && !(s.domains ?? []).length) e[`s${i}.slo`] = 'Objectives are measured at the edge: give the service a domain.'
      // TCP and UDP ports share one range: a port belongs to one service.
      const taken = (p) => !isAutoPort(p) && services.some((x, k) => k < i && x.web && edgePorts(x).includes(+p))
      if (s.web && s.tcp) {
        if (!portSet(s.tcp_port) && !portSet(s.udp_port)) e[`s${i}.tcp`] = 'Give a TCP port, a UDP port or both.'
        else if (portSet(s.tcp_port) && !edgePortOk(s.tcp_port)) e[`s${i}.tcp`] = 'Public port 10000–10999, or auto.'
        else if (portSet(s.tcp_port) && taken(s.tcp_port)) e[`s${i}.tcp`] = 'Another service uses this port.'
        if (portSet(s.udp_port) && !edgePortOk(s.udp_port)) e[`s${i}.udp`] = 'Public port 10000–10999, or auto.'
        else if (portSet(s.udp_port) && !isAutoPort(s.udp_port) && +s.udp_port === +s.tcp_port && portSet(s.tcp_port)) e[`s${i}.udp`] = 'TCP and UDP need different public ports.'
        else if (portSet(s.udp_port) && taken(s.udp_port)) e[`s${i}.udp`] = 'Another service uses this port.'
      }
      if (s.web) {
        const own = s.tcp ? fixedPorts([s.tcp_port, s.udp_port]) : []
        s.xp.forEach((p, j) => {
          const k = `s${i}.xp${j}`
          if (!xpNameRe.test(p.name) || p.name.length > 20) e[k] = 'Name: lowercase letters, digits and single dashes, at most 20 characters.'
          else if (s.xp.some((q, m) => m < j && q.name === p.name)) e[k] = 'Another extra port has this name.'
          else if (!(Number.isInteger(+p.port) && +p.port >= 1 && +p.port <= 65535) || p.port === '') e[k] = 'Port: 1–65535.'
          else if (+p.port === +s.port || s.xp.some((q, m) => m < j && +q.port === +p.port)) e[k] = 'The service or another extra port listens there.'
          else if ([p.tcp, p.udp].some((x) => portSet(x) && !edgePortOk(x))) e[k] = 'Public ports: 10000–10999, or auto.'
          else if (portSet(p.tcp) && portSet(p.udp) && !isAutoPort(p.tcp) && +p.tcp === +p.udp) e[k] = 'TCP and UDP need different public ports.'
          else if ([p.tcp, p.udp].some((x) => portSet(x) && !isAutoPort(x) && (taken(x) || own.includes(+x) || s.xp.some((q, m) => m < j && fixedPorts([q.tcp, q.udp]).includes(+x))))) e[k] = 'Another service or port uses this public port.'
        })
        if (s.xp.length > 10) e[`s${i}.xps`] = 'At most 10 extra ports.'
      }
      if (oneOnly(s) && s.count > 1) e[`s${i}.count`] = 'A service with volumes runs as one instance.'
      if (s.global) {
        const no = [s.auto && 'autoscaling', s.sched.length && 'scheduled scaling', s.web && s.sleep.on && 'sleeping', s.dep.strategy !== 'rolling' && s.dep.strategy.replace('_', '-'),
          s.vf.on && 'verification', s.volumes.length && 'volumes', s.pl.pool && s.pl.prefer && 'a preferred pool', s.pl.spread && 'spread'].filter(Boolean)
        if (no.length) e[`s${i}.count`] = `A service on every node cannot use ${no.join(', ')}.`
      }
      if (s.gpu.on && !(Number.isInteger(+s.gpu.count) && +s.gpu.count >= 1 && +s.gpu.count <= 8)) e[`s${i}.gpu`] = '1 to 8 GPUs per instance.'
      else if (s.gpu.on && s.gpu.vendor.trim() && !/^[a-z0-9][a-z0-9_-]{0,31}$/.test(s.gpu.vendor.trim().toLowerCase())) e[`s${i}.gpu`] = 'Vendor: letters, digits, - and _ (e.g. nvidia).'
      else if (s.gpu.on && (s.gpu.model.length > 100 || /["\\]/.test(s.gpu.model))) e[`s${i}.gpu`] = 'Model: up to 100 characters, no quotes or backslashes.'
      if (s.disk.on && !(Number.isInteger(+s.disk.mb) && +s.disk.mb >= 10 && +s.disk.mb <= 1048576)) e[`s${i}.disk`] = '10 MB to 1 TiB.'
      if (containerError(s.ctr)) e[`s${i}.ctr`] = containerError(s.ctr)
      if (s.sd.on && s.sd.timeout.trim() && !(durSecs(s.sd.timeout) >= 1 && durSecs(s.sd.timeout) <= 1800)) e[`s${i}.sdt`] = 'A duration from 1s to 30m, like 30s.'
      if (s.sd.on && s.sd.delay.trim() && !(durSecs(s.sd.delay) >= 0 && durSecs(s.sd.delay) <= 300)) e[`s${i}.sdd`] = 'A duration from 0s to 5m, like 5s.'
      if (s.asz.on) {
        const why = s.memmax.on ? 'Not together with a memory limit above the reservation.' : s.auto && (+s.as.cpu || +s.as.mem) ? 'Not together with autoscaling on CPU or memory.' : autoSizeError(s.asz, s.cpu, s.memory_mb)
        if (why) e[`s${i}.asz`] = why
      }
      if (s.memmax.on && !(Number.isInteger(+s.memmax.mb) && +s.memmax.mb >= +s.memory_mb && +s.memmax.mb <= 65536)) e[`s${i}.memmax`] = 'At least the memory reserved, at most 65536 MB.'
      if (s.web && !s.tcp && s.sleep.on && !s.domains.length) e[`s${i}.sleep`] = 'Sleeping needs a domain: a request to it wakes the service.'
      const sp = s.web && !s.tcp ? s.path.trim() : ''
      if (sp && sp !== '/') {
        if (!s.domains.length) e[`s${i}.path`] = 'A path is a part of the service\'s domains: add a domain.'
        else if (sp.length > 100 || !/^(\/[A-Za-z0-9._~-]+)+$/.test(sp) || sp.split('/').some((x) => x === '.' || x === '..')) e[`s${i}.path`] = 'A prefix like /api: starts with /, no trailing /, letters, digits and . _ ~ - between the slashes.'
        else if (/^\/_flotila(\/|$)/i.test(sp)) e[`s${i}.path`] = '/_flotila is the edge\'s own.'
        else if (s.sso.on || s.sleep.on || s.slo.on || s.redirect_from.length || (s.auto && +s.as.rps > 0)) e[`s${i}.path`] = 'Sign-in, sleeping, objectives, redirects and requests-per-second autoscaling work per domain: keep them on the service without a path.'
        else if (services.some((x, k) => k < i && x.web && !x.tcp && x.path.trim().toLowerCase() === sp.toLowerCase() && x.domains.some((d) => s.domains.includes(d)))) e[`s${i}.path`] = 'Another service has this path on the same domain.'
      } else if (s.web && !s.tcp && services.some((x, k) => k < i && x.web && !x.tcp && ['', '/'].includes(x.path.trim()) && x.domains.some((d) => s.domains.includes(d)))) e[`s${i}.path`] = 'Another service has this domain without a path: give one of them a path.'
      s.sched.forEach((en, j) => {
        if (en.cron.trim().split(/\s+/).length !== 5) e[`s${i}.sc${j}`] = 'Cron: five fields, minute hour day month weekday.'
        else if (s.sched.some((x, k) => k < j && x.cron.trim().replace(/\s+/g, ' ') === en.cron.trim().replace(/\s+/g, ' '))) e[`s${i}.sc${j}`] = 'The same time twice.'
        else if (s.auto && !en.off && !(+en.min >= 1 && +en.max >= +en.min && +en.max <= 100)) e[`s${i}.sc${j}`] = 'Minimum 1 to maximum 100.'
      })
      if (s.web && !s.tcp) s.auth.forEach((u, j) => {
        if (!authUserRe.test(u.user)) e[`s${i}.a${j}`] = 'User: letters, digits and . _ @ + -'
        else if (s.auth.some((x, k) => k < j && x.user === u.user)) e[`s${i}.a${j}`] = 'This user is already listed.'
        else if (!u.password && !u.hash) e[`s${i}.a${j}`] = 'Set a password.'
        else if (u.password && (u.password.length < 8 || u.password.length > 72)) e[`s${i}.a${j}`] = 'The password needs 8 to 72 characters.'
      })
      if (s.web && !s.tcp && s.sso.on && s.auth.length) e[`s${i}.access`] = 'Sign-in and basic auth cannot both be on: pick one.'
      else if (s.web && !s.tcp && !s.domains.length && (s.auth.length || s.allow_ips.length || s.redirect_from.length || s.rl.on || s.waf.mode || s.sso.on)) e[`s${i}.access`] = 'Access rules apply at the edge: add a domain.'
      if (s.web && !s.tcp && s.rl.on && !(+s.rl.requests >= 1 && +s.rl.requests <= 1000000)) e[`s${i}.rl`] = 'Requests: 1 to 1,000,000.'
      if (s.web && !s.tcp && !s.domains.length && (s.maint.on || pageCodes.some((c) => s.pages[c].trim()))) e[`s${i}.pages`] = 'The edge serves these pages: add a domain.'
      else if (s.web && !s.tcp && [s.maint.message, ...pageCodes.map((c) => s.pages[c])].some((m) => m.trim().length > 300)) e[`s${i}.pages`] = 'A message has at most 300 characters.'
      if (s.web && !s.tcp) {
        const h = s.hdr
        h.set.forEach((x, j) => {
          const n = x.name.trim().toLowerCase()
          if (!hdrNameRe.test(x.name.trim())) e[`s${i}.h${j}`] = 'Name: letters, digits and dashes.'
          else if (hdrFixed.includes(n) || n.startsWith('x-flotila-')) e[`s${i}.h${j}`] = 'This header cannot be changed at the edge.'
          else if (n === 'set-cookie') e[`s${i}.h${j}`] = 'Set-Cookie can only be removed at the edge.'
          else if (h.set.some((y, k) => k < j && y.name.trim().toLowerCase() === n)) e[`s${i}.h${j}`] = 'This header is already listed.'
          else if (h.remove.some((r) => r.toLowerCase() === n)) e[`s${i}.h${j}`] = 'This header is also removed.'
          else if (!x.value.trim()) e[`s${i}.h${j}`] = 'Set a value (or remove the header below).'
          else if (!hdrValueRe.test(x.value.trim()) || x.value.trim().length > 400) e[`s${i}.h${j}`] = 'Value: up to 400 printable ASCII characters, no " \\ { }.'
        })
        if (h.set.length + h.remove.length > 20) e[`s${i}.hdr`] = 'At most 20 headers set and removed together.'
        else if (!s.domains.length && (h.set.length || h.remove.length || h.sec.on)) e[`s${i}.hdr`] = 'Response headers apply at the edge: add a domain.'
        else if (h.sec.on && !(+h.sec.hsts >= 1 && +h.sec.hsts <= 63072000)) e[`s${i}.hdr`] = 'HSTS max-age: 1 to 63072000 seconds.'
        const c = s.cors
        if (c.on) {
          if (!s.domains.length) e[`s${i}.cors`] = 'CORS applies at the edge: add a domain.'
          else if (!c.origins.length) e[`s${i}.cors`] = 'Add at least one origin (* for any).'
          else if (c.origins.includes('*') && c.origins.length > 1) e[`s${i}.cors`] = '* allows any origin and goes alone.'
          else if (c.origins.includes('*') && c.credentials) e[`s${i}.cors`] = 'Credentials cannot be allowed for any origin: list the origins.'
          else if (!(+c.max_age >= 1 && +c.max_age <= 86400)) e[`s${i}.cors`] = 'Max age: 1 to 86400 seconds.'
          else if ([...h.set.map((x) => x.name.trim()), ...h.remove].some((n) => /^(access-control-|vary$)/i.test(n))) e[`s${i}.cors`] = 'Access-Control-* and Vary are set by CORS: drop them from the response headers.'
        }
        const l = s.lim
        if (l.on) {
          if (!s.domains.length) e[`s${i}.lim`] = 'Limits apply at the edge: add a domain.'
          else if (!l.max_body.trim() && !l.dial.trim() && !l.read.trim() && !l.write.trim()) e[`s${i}.lim`] = 'Set a body limit or a timeout (or turn limits off).'
          else if (l.max_body.trim() && !limSizeRe.test(l.max_body.trim())) e[`s${i}.lim`] = 'Max body: a number and a unit, like 10MB or 512KiB (1KiB to 10GiB).'
          else if ([l.dial, l.read, l.write].some((v) => v.trim() && !limDurRe.test(v.trim()))) e[`s${i}.lim`] = 'Timeouts: durations like 500ms, 30s, 5m or 1h.'
        }
        if (s.cache.on) {
          if (!s.domains.length) e[`s${i}.cache`] = 'The cache is at the edge: add a domain.'
          else if (s.mtls.on) e[`s${i}.cache`] = 'Not with client certificates: responses may depend on the certificate.'
          else if (s.cache.ttl.trim() && !/^(\d+d|(\d+(\.\d+)?(h|m|s))+)$/.test(s.cache.ttl.trim())) e[`s${i}.cache`] = 'TTL: a duration like 30s, 5m, 1h or 7d (1s to 7d).'
        }
        const gc = geoCodes(s.geo.codes)
        if (s.geo.on) {
          if (!s.domains.length) e[`s${i}.geo`] = 'Country rules apply at the edge: add a domain.'
          else if (!gc.length) e[`s${i}.geo`] = 'List at least one country code (or turn country rules off).'
          else if (gc.some((c) => !/^[A-Z]{2}$/.test(c))) e[`s${i}.geo`] = 'Country codes are two letters (ISO 3166-1 alpha-2), like DE or US.'
        }
        const m = s.mtls
        if (m.on) {
          if (!s.domains.length) e[`s${i}.mtls`] = 'Client certificates are checked by the edge: add a domain.'
          else if (/PRIVATE KEY/.test(m.ca)) e[`s${i}.mtls`] = 'Only the CA certificates belong here, never a private key.'
          else if (!m.ca.includes('-----BEGIN CERTIFICATE-----')) e[`s${i}.mtls`] = 'Paste the PEM certificate of the CA that issues your client certificates.'
          else if (m.ca.length > 32768) e[`s${i}.mtls`] = 'At most 32 KiB of PEM (10 CA certificates).'
        }
        const ruleErr = (r, toRe, toHint, earlier) => {
          const from = r.from.trim(), to = r.to.trim(), rest = to.replace('{path}', '')
          if (!ruleFromRe.test(from)) return 'From: a path like /old or a prefix like /blog/* (no spaces, %, quotes or braces).'
          if (/^\/_flotila(\/|\*|$)/i.test(from)) return '/_flotila is the edge\'s own.'
          if (s.path.trim() && s.path.trim() !== '/' && !(from.toLowerCase().replace(/\*$/, '') + '/').startsWith(s.path.trim().toLowerCase() + '/')) return `The service gets only ${s.path.trim()} and below: start from with it.`
          if (earlier.some((y) => y.from.trim().toLowerCase() === from.toLowerCase())) return 'An earlier rule has this from.'
          if (!to || !toRe.test(rest)) return toHint
          if (rest !== to && !from.endsWith('*')) return '{path} needs a from ending in * (it is what the * matched).'
          return ''
        }
        s.redirs.forEach((r, j) => {
          const m = ruleErr(r, redirToRe, 'To: a path like /new or an http(s):// URL; braces only as {path}.', s.redirs.slice(0, j))
          if (m) e[`s${i}.rd${j}`] = m
          else if (!r.from.trim().endsWith('*') && r.from.trim().toLowerCase() === r.to.trim().toLowerCase()) e[`s${i}.rd${j}`] = 'This redirects to itself.'
        })
        s.rewrites.forEach((r, j) => {
          const m = ruleErr(r, rewriteToRe, 'To: a path like /new (no query, %, * or braces other than {path}).', s.rewrites.slice(0, j))
          if (m) e[`s${i}.rw${j}`] = m
        })
        if (s.redirs.length + s.rewrites.length > 100) e[`s${i}.rules`] = 'At most 100 redirects and rewrites together.'
        else if (!s.domains.length && (s.redirs.length || s.rewrites.length)) e[`s${i}.rules`] = 'Redirects and rewrites apply at the edge: add a domain.'
      }
      if (s.auto && !oneOnly(s)) {
        const rps = s.web && !s.tcp && s.domains.length ? +s.as.rps : 0
        if (!(+s.as.min >= 1 && +s.as.max >= +s.as.min)) e[`s${i}.auto`] = 'At least 1 instance, and max at least min.'
        else if (!+s.as.cpu && !+s.as.mem && !rps && s.as.metric.kind === 'off') e[`s${i}.auto`] = 'Set at least one target: CPU, memory, requests per second or a custom metric.'
        const m = s.as.metric
        if (m.kind !== 'off' && !(+m.target > 0)) e[`s${i}.am`] = 'The target per instance is a number above 0.'
        else if (m.kind === 'query' && !/^[a-zA-Z_:][a-zA-Z0-9_:]*$/.test(m.metric.trim())) e[`s${i}.am`] = 'Metric: a Prometheus metric name (letters, digits, _ and :).'
        else if (m.kind === 'query' && m.func === 'histogram_quantile' && !m.metric.trim().endsWith('_bucket')) e[`s${i}.am`] = 'A quantile reads a histogram\'s buckets: a metric named <name>_bucket.'
        else if (m.kind === 'query' && m.func === 'histogram_quantile' && !(+m.quantile > 0 && +m.quantile < 1)) e[`s${i}.am`] = 'Quantile: above 0 and below 1, e.g. 0.95.'
        else if (m.kind === 'query' && +m.window && !(+m.window >= 60 && +m.window <= 86400)) e[`s${i}.am`] = 'Window: 60 to 86400 seconds, or 0 for the default.'
        else if (m.kind === 'query' && m.labels.trim() && m.labels.split(',').some((x) => x.trim() && !/^[a-zA-Z_][a-zA-Z0-9_]*=/.test(x.trim()))) e[`s${i}.am`] = 'Labels: name=value, comma separated.'
        else if (m.kind === 'query' && !services.some((x) => x.mx.on)) e[`s${i}.am`] = 'No service exposes metrics: turn on Metrics on a service first.'
        else if (m.kind === 'queue' && !queueDbs.some((d) => d.name === m.database)) e[`s${i}.am`] = 'Pick a linked redis, valkey or rabbitmq database.'
        else if (m.kind === 'queue' && !/^[A-Za-z0-9._:/@{}#+-]{1,200}$/.test(m.queue.trim())) e[`s${i}.am`] = 'Queue: the redis key or rabbitmq queue (letters, digits and . _ : / @ { } # + -).'
      }
      if (dependsCycle(s)) e[`s${i}.deps`] = 'These services would wait for each other forever: remove one of the waits.'
      s.volumes.forEach((v, j) => {
        if (!v.from && storageOf(s) === 'shared' && v.size_gb && !(Number.isInteger(+v.size_gb) && +v.size_gb >= 1 && +v.size_gb <= 100000)) e[`s${i}.v${j}`] = 'Size limit: 1–100000 GB, or empty for none.'
        if (!volNameRe.test(v.name)) e[`s${i}.v${j}`] = 'Volume name: lowercase letters, digits, dashes.'
        else if (!/^\/\S*$/.test(v.path)) e[`s${i}.v${j}`] = 'The path must be absolute (/app/data).'
        else if (v.from) {
          const o = services.find((x) => x !== s && x.name === v.from)
          if (!o) e[`s${i}.v${j}`] = `No service ${v.from} in this app.`
          else if (!o.volumes.some((x) => x.name === v.name && !x.from)) e[`s${i}.v${j}`] = `Service ${v.from} has no volume ${v.name} of its own: share one it has.`
        }
      })
      const filePaths = new Set()
      let fileBytes = 0
      s.files.forEach((f, j) => {
        const p = f.path.trim(), size = new TextEncoder().encode(f.content).length
        fileBytes += size
        const inside = (a, b) => a === b || a.startsWith(b.replace(/\/$/, '') + '/')
        if (!filePathRe.test(p) || p.split('/').some((x) => x === '.' || x === '..')) e[`s${i}.f${j}`] = 'An absolute path: letters, digits and . _ @ + = - (/etc/nginx/nginx.conf).'
        else if (['/alloc', '/local', '/secrets', '/proc', '/sys', '/dev'].some((d) => inside(p, d))) e[`s${i}.f${j}`] = 'Not under /alloc, /local, /secrets, /proc, /sys or /dev.'
        else if ([...filePaths].some((q) => inside(p, q) || inside(q, p))) e[`s${i}.f${j}`] = 'Another file has this path (or a directory of it).'
        else if (s.volumes.some((v) => v.path && (inside(p, v.path) || inside(v.path, p)))) e[`s${i}.f${j}`] = 'The path is inside a volume (or holds one).'
        else if (f.mode && !/^0?[0-7]{3}$/.test(f.mode)) e[`s${i}.f${j}`] = 'Mode: octal, like 0644.'
        else if (size > 32 * 1024) e[`s${i}.f${j}`] = 'At most 32 KiB per file.'
        else if (f.secret && !f.content && !f.stored) e[`s${i}.f${j}`] = 'Enter the content of the secret file.'
        filePaths.add(p)
      })
      if (s.files.length > 20) e[`s${i}.files`] = 'At most 20 files per service.'
      else if (fileBytes > 48 * 1024) e[`s${i}.files`] = 'At most 48 KiB of files per service together.'
      const scNames = new Set()
      s.sc.forEach((x, j) => {
        const n = x.name.trim()
        if (!segRe.test(n) || n.length > 20) e[`s${i}.sx${j}`] = 'Name: lowercase letters, digits and dashes, at most 20 characters.'
        else if (n === 'app' || n === 'depends-on') e[`s${i}.sx${j}`] = `“${n}” is reserved: pick another name.`
        else if (scNames.has(n)) e[`s${i}.sx${j}`] = 'Another task of this service has this name.'
        else if (x.image.trim() && !/^[a-z0-9][A-Za-z0-9._/:@+-]*$/.test(x.image.trim())) e[`s${i}.sx${j}`] = 'An image like busybox:1.37 or ghcr.io/org/tool:1.2, or empty for the app\'s image.'
        else if (parseEnv(x.env).some((r) => !envKeyRe.test(r.k))) e[`s${i}.sx${j}`] = 'Env: KEY=value lines; keys of letters, digits and _.'
        else if (!(+x.cpu >= 10) || !(+x.memory_mb >= 16)) e[`s${i}.sx${j}`] = 'At least 10 MHz and 16 MB.'
        else if (containerError(x.ctr)) e[`s${i}.sx${j}`] = containerError(x.ctr)
        scNames.add(n)
      })
      if (s.sc.length > 5) e[`s${i}.scs`] = 'At most 5 tasks per service.'
      if (s.senv.mode === 'replace' && parseEnv(s.senv.text).some((r) => !envKeyRe.test(r.k))) e[`s${i}.senv`] = 'KEY=value lines; keys of letters, digits and _, not starting with a digit.'
    })
    const seenCron = new Set()
    cron.forEach((c, i) => {
      const n = nameError(c.name, 'Name')
      if (n) e[`c${i}.name`] = n
      else if (seenCron.has(c.name)) e[`c${i}.name`] = 'This name is already used.'
      seenCron.add(c.name)
      if (!(c.after.length && !c.schedule.trim()) && c.schedule.trim().split(/\s+/).length !== 5) e[`c${i}.schedule`] = c.after.length ? 'Five fields, or empty to run only after the entries below.' : 'Five fields: minute hour day month weekday.'
      const ups = c.after.map((x) => x.entry)
      if (ups.some((x) => !x)) e[`c${i}.after`] = 'Choose an entry.'
      else if (ups.includes(c.name)) e[`c${i}.after`] = 'An entry cannot run after itself.'
      else if (new Set(ups).size !== ups.length) e[`c${i}.after`] = 'An entry is listed twice.'
      else if (ups.some((x) => !cron.some((o) => o.name === x))) e[`c${i}.after`] = 'Not a cron entry of this app.'
      if (c.after.length && !c.schedule.trim() && c.grace.trim()) e[`c${i}.grace`] = 'Grace needs a schedule.'
      if (!parseCommand(c.command).length) e[`c${i}.command`] = 'Enter the command to run.'
      const md = durSecs(c.max_duration), gr = durSecs(c.grace)
      if (c.max_duration.trim() && !(md >= 10 && md <= 168 * 3600)) e[`c${i}.max`] = 'A duration from 10s to 168h, e.g. 30m.'
      if (c.grace.trim() && !(gr >= 60 && gr <= 168 * 3600)) e[`c${i}.grace`] = 'A duration from 1m to 168h, e.g. 10m.'
    })
    if (mode === 'git' || mode === 'upload') {
      const ba = buildArgsError(src.build_args)
      if (ba) e.buildArgs = ba
      const dup = src.build_secrets.find((k) => k in parseBuildArgs(src.build_args))
      if (dup) e.buildSecrets = `${dup} is also a build argument.`
      else if (envMode !== 'clear' && !envGroups.length) {
        const keys = new Set(envMode === 'replace' ? envRows.map((r) => r.k) : envKeys)
        const miss = src.build_secrets.filter((k) => !keys.has(k))
        if (miss.length) e.buildSecrets = `Not in the app's variables: ${miss.join(', ')}.`
      } else if (envMode === 'clear' && src.build_secrets.length) e.buildSecrets = 'The variables are cleared: no value to give the build.'
    }
    if (envMode === 'replace') envRows.forEach((r, i) => {
      if ((r.k || r.v) && !envKeyRe.test(r.k)) e[`env${i}`] = 'Invalid variable name.'
    })
    for (const [db, l] of Object.entries(links)) if (l.on) for (const p of linkParts) {
      const v = l.parts[p.k].trim()
      if (v && !envKeyRe.test(v)) e[`link.${db}.${p.k}`] = `“${v}” is not a valid variable name.`
    }
    if (newDb) {
      const n = nameError(newDb.name)
      if (n) e['link.new.name'] = n
      else if (envDbs.some((d) => d.name === newDb.name)) e['link.new.name'] = 'A database of this name exists in this environment: link it above.'
      else if (newDb.kind === 's3' && newDb.name.length < 3) e['link.new.name'] = 'A bucket name needs at least 3 characters.'
      if (!envKeyRe.test(newDb.env.trim())) e['link.new.env'] = 'Invalid variable name.'
      else if (linkedEnvs().includes(newDb.env.trim())) e['link.new.env'] = 'Another linked database uses this variable.'
    }
    if (backup.kind && backup.kind !== 'volumes' && !backup.source.trim() && !(hadBackup && editing)) e.bsource = 'Enter what to back up.'
    if (backup.kind === 'volumes' && !services.some((s) => s.volumes?.length)) e.bsource = 'No service has a volume: add one, or back up something else.'
    return e
  })
  const sectionErr = $derived({
    source: ['name', 'image', 'repo', 'fromApp', 'buildArgs', 'buildSecrets'].some((k) => errors[k]),
    services: Object.keys(errors).some((k) => k === 'services' || /^s\d/.test(k)),
    cron: Object.keys(errors).some((k) => /^c\d/.test(k)),
    env: Object.keys(errors).some((k) => k.startsWith('env')),
    dbs: Object.keys(errors).some((k) => k.startsWith('link.')),
    backup: !!errors.bsource,
  })
  const err = (k) => (tried ? errors[k] ?? '' : '')

  // ---- save ----
  function body() {
    const b = {}
    if (!editing) Object.assign(b, { project: where.project, environment: where.environment, name })
    if (mode === 'image') b.image = image.trim()
    else if (mode === 'follow') b.source = { from_app: fromApp }
    else {
      b.source = mode === 'upload'
        ? { upload: true, builder: src.builder, dockerfile: src.dockerfile.trim(), context: src.context.trim() }
        : { repo: src.repo.trim(), ref: src.ref.trim(), builder: src.builder, dockerfile: src.dockerfile.trim(), context: src.context.trim(), config_path: src.config_path.trim() }
      if (!src.cache) b.source.cache = false
      if (+src.keep_images > 0) b.source.keep_images = +src.keep_images
      const wp = mode === 'git' ? src.watch_paths.split('\n').map((l) => l.trim()).filter(Boolean) : []
      if (wp.length) b.source.watch_paths = wp
      const bargs = parseBuildArgs(src.build_args)
      if (Object.keys(bargs).length) b.source.build_args = bargs
      if (src.build_secrets.length) b.source.build_secrets = [...src.build_secrets]
      if (src.platforms.length) b.source.platforms = [...src.platforms]
      if (src.base_updates !== 'off' && !(mode === 'upload' && src.base_updates === 'rebuild')) b.source.base_updates = src.base_updates
      const ssIgnore = src.secret_scan_ignore.split('\n').map((l) => l.trim()).filter(Boolean)
      if (src.secret_scan !== 'warn' || ssIgnore.length) b.source.secret_scan = { ...(src.secret_scan !== 'warn' ? { mode: src.secret_scan } : {}), ...(ssIgnore.length ? { ignore: ssIgnore } : {}) }
      if (src.builder === 'static') {
        b.source.static = { dir: site.dir.trim(), spa: site.spa, redirects: parseRedirects(site.redirects) }
        if (site.command.trim()) Object.assign(b.source.static, { command: site.command.trim(), ...(site.image.trim() ? { image: site.image.trim() } : {}) })
      }
      if (mode === 'upload') { /* no repository */ }
      else if (connKind === 'gh') b.source.github = connName
      else if (connKind === 'git') b.source.git = connName
      else if (sshRepo) { if (src.known_hosts.trim()) b.source.known_hosts = src.known_hosts.trim() + '\n' }
      else if (src.token) b.source.token = src.token
    }
    b.services = services.map((s) => {
      const o = { name: s.name, count: s.global ? 1 : +s.count, cpu: +s.cpu, memory_mb: +s.memory_mb, ...(s.global ? { mode: 'global' } : {}) }
      if (s.asz.on) o.auto_size = autoSizeBody(s.asz)
      if (s.memmax.on && +s.memmax.mb > +s.memory_mb) o.memory_max_mb = +s.memmax.mb
      if (s.gpu.on) o.gpu = { count: +s.gpu.count, ...(s.gpu.vendor.trim() ? { vendor: s.gpu.vendor.trim().toLowerCase() } : {}), ...(s.gpu.model.trim() ? { model: s.gpu.model.trim() } : {}) }
      if (s.disk.on) o.disk_mb = +s.disk.mb
      if (containerBody(s.ctr)) o.container = containerBody(s.ctr)
      if (s.sd.on) {
        const sd = Object.fromEntries([['timeout', s.sd.timeout.trim()], ['signal', s.sd.signal], ['delay', s.sd.delay.trim()]].filter(([, v]) => v))
        if (Object.keys(sd).length) o.shutdown = sd
      }
      const cmd = parseCommand(s.command)
      if (cmd.length) o.command = cmd
      const ep = parseCommand(s.entrypoint)
      if (ep.length) o.entrypoint = ep
      if (s.start_timeout) o.start_timeout = s.start_timeout
      const hc = s.hc
      if (hc.on) {
        const type = s.web ? hc.type : 'command'
        const h = { ...(type !== 'http' ? { type } : {}) }
        if (type === 'http') {
          h.path = hc.path.trim() || '/'
          const hs = Object.fromEntries(hc.headers.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => { const at = l.indexOf(':'); return [l.slice(0, at).trim(), l.slice(at + 1).trim()] }))
          if (Object.keys(hs).length) h.headers = hs
          if (hc.host.trim()) h.host = hc.host.trim()
        }
        if (type === 'grpc' && hc.grpc.trim()) h.grpc_service = hc.grpc.trim()
        if (type === 'command') h.command = parseCommand(hc.command)
        if (hc.interval !== '10s') h.interval = hc.interval
        if (hc.timeout !== '3s') h.timeout = hc.timeout
        if (hc.failures !== '') { h.failures = +hc.failures; if (hc.grace) h.grace = hc.grace }
        o.health = h
      }
      if (s.mx.on) o.metrics = { ...(s.mx.port !== '' && +s.mx.port !== (s.web ? +s.port : 0) ? { port: +s.mx.port } : {}),
        ...(s.mx.path.trim() && s.mx.path.trim() !== '/metrics' ? { path: s.mx.path.trim() } : {}), ...(s.mx.interval !== '30s' ? { interval: s.mx.interval } : {}) }
      const valid = new Set(depTargets(s).map((t) => t.key))
      const deps = Object.entries(s.after).filter(([k, c]) => c && valid.has(k)).map(([k, c]) => {
        const [kind, n] = k.split(':')
        const cond = c === 'started' ? { condition: 'started' } : {}
        if (kind === 'app') {
          const [a, v] = n.split('.')
          return { app: a, ...(v ? { service: v } : {}), ...cond }
        }
        return { [kind === 'database' ? 'addon' : kind]: n, ...cond }
      })
      if (deps.length) o.depends_on = deps
      if (s.pl.pool || s.pl.spread) o.placement = { ...(s.pl.pool ? { pool: s.pl.pool } : {}), ...(s.pl.pool && s.pl.prefer ? { prefer: true } : {}), ...(s.pl.spread ? { spread: s.pl.spread } : {}) }
      if (s.web && s.xp.length) o.extra_ports = s.xp.map((p) => ({ name: p.name, port: +p.port,
        ...(portSet(p.tcp) ? { tcp_port: edgePortBody(p.tcp) } : {}), ...(portSet(p.udp) ? { udp_port: edgePortBody(p.udp) } : {}) }))
      if (s.web && s.tcp) {
        o.port = +s.port
        if (portSet(s.tcp_port)) o.tcp_port = edgePortBody(s.tcp_port)
        if (portSet(s.udp_port)) o.udp_port = edgePortBody(s.udp_port)
        if (s.allow_ips.length) o.allow_ips = s.allow_ips
      } else if (s.web) {
        o.port = +s.port; o.health_path = s.health_path || '/'
        if (s.domains.length) o.domains = s.domains
        if (s.domains.length && s.path.trim() && s.path.trim() !== '/') {
          o.path = s.path.trim()
          if (s.strip) o.strip_prefix = true
        }
        if (s.redirect_from.length) o.redirect_from = s.redirect_from
        if (s.rl.on) o.rate_limit = { requests: +s.rl.requests, per: s.rl.per, ...(s.rl.paths.length ? { paths: s.rl.paths } : {}) }
        if (s.waf.mode) o.waf = { mode: s.waf.mode, ...(+s.waf.paranoia > 1 ? { paranoia: +s.waf.paranoia } : {}), ...(s.waf.exclude.length ? { exclude: s.waf.exclude.map(Number) } : {}) }
        if (s.allow_ips.length) o.allow_ips = s.allow_ips
        if (s.sso.on) o.sign_in = { ...(s.sso.teams.length ? { teams: s.sso.teams } : {}), ...(s.sso.users.length ? { users: s.sso.users } : {}) }
        // A new password, or the stored hash (the API never returns passwords).
        if (s.auth.length) o.basic_auth = s.auth.map((u) => (u.password ? { user: u.user, password: u.password } : { user: u.user, password_hash: u.hash }))
        const m = s.maint
        if (m.on || m.message.trim() || m.allow_ips.length) o.maintenance = { enabled: m.on, ...(m.message.trim() ? { message: m.message.trim() } : {}), ...(m.allow_ips.length ? { allow_ips: m.allow_ips } : {}) }
        const pages = Object.fromEntries(pageCodes.filter((c) => s.pages[c].trim()).map((c) => [c, s.pages[c].trim()]))
        if (Object.keys(pages).length) o.error_pages = pages
        if (s.sleep.on) o.sleep_after = s.sleep.after
        const h = s.hdr
        if (h.set.length || h.remove.length || h.sec.on) {
          o.headers = {}
          if (h.set.length) o.headers.set = Object.fromEntries(h.set.map((x) => [x.name.trim(), x.value.trim()]))
          if (h.remove.length) o.headers.remove = h.remove
          if (h.sec.on) o.headers.security = { ...(+h.sec.hsts !== 31536000 ? { hsts_max_age: +h.sec.hsts } : {}), ...(h.sec.sub ? { include_subdomains: true } : {}),
            ...(h.sec.frame !== 'SAMEORIGIN' ? { frame_options: h.sec.frame } : {}), ...(h.sec.ref !== 'strict-origin-when-cross-origin' ? { referrer_policy: h.sec.ref } : {}) }
        }
        const c = s.cors
        if (c.on) o.cors = { origins: c.origins, ...(c.methods.length ? { methods: c.methods } : {}), ...(c.headers.length ? { headers: c.headers } : {}),
          ...(c.expose.length ? { expose: c.expose } : {}), ...(c.credentials ? { credentials: true } : {}), ...(+c.max_age !== 600 ? { max_age: +c.max_age } : {}) }
        const l = s.lim
        if (l.on) {
          const lim = { max_body: l.max_body.trim(), dial_timeout: l.dial.trim(), read_timeout: l.read.trim(), write_timeout: l.write.trim() }
          o.limits = Object.fromEntries(Object.entries(lim).filter(([, v]) => v))
        }
        if (s.cache.on || s.cache.ttl.trim() || s.cache.exclude.length) o.cache = { enabled: s.cache.on, ...(s.cache.ttl.trim() ? { ttl: s.cache.ttl.trim() } : {}), ...(s.cache.exclude.length ? { exclude: s.cache.exclude } : {}) }
        if (s.geo.on) o.geo = { [s.geo.mode]: geoCodes(s.geo.codes) }
        if (s.mtls.on) o.client_auth = { ...(s.mtls.mode !== 'require' ? { mode: s.mtls.mode } : {}), ca: s.mtls.ca.trim() + '\n' }
        if (s.redirs.length) o.redirects = s.redirs.map((r) => ({ from: r.from.trim(), to: r.to.trim(), ...(+r.code !== 301 ? { code: +r.code } : {}) }))
        if (s.rewrites.length) o.rewrites = s.rewrites.map((r) => ({ from: r.from.trim(), to: r.to.trim() }))
        const so = s.slo
        if (so.on && (so.availOn || so.latOn)) o.slo = { ...(so.window !== '7d' ? { window: so.window } : {}), ...(so.availOn ? { availability: +so.avail } : {}),
          ...(so.latOn ? { latency: { percentile: +so.pct, ms: +so.ms } } : {}) }
      }
      // Verification: requests for web services, alerts for any (#864).
      const v = s.vf, vreq = vfReq(s)
      if (!oneOnly(s) && v.on && (vreq || vfAlerts(s))) {
        o.verify = vreq ? { path: v.path, ...(v.status !== '' ? { status: +v.status } : {}), ...(v.body.trim() ? { body: v.body.trim() } : {}),
          for: v.for, every: v.every, failures: +v.failures, ...(v.rollback ? {} : { on_failure: 'notify' }) } : {}
        const kinds = v.aKinds.split(/[\s,]+/).filter(Boolean)
        if (vfAlerts(s)) o.verify.alerts = { ...(v.aWindow !== '10m' ? { window: v.aWindow } : {}), ...(kinds.length ? { kinds } : {}), ...(v.aRollback ? {} : { action: 'notify' }) }
      }
      if (!oneOnly(s) && s.dep.strategy !== 'rolling') {
        o.deploy = { strategy: s.dep.strategy, ...(s.web && !s.tcp ? { weight: +s.dep.weight } : {}), ...(s.dep.auto ? { auto_promote_seconds: +s.dep.after } : {}) }
      }
      // A stored secret sent without content keeps it.
      if (s.files.length) o.files = s.files.map((f) => ({ path: f.path.trim(), ...(f.mode ? { mode: f.mode } : {}), ...(f.secret ? { secret: true } : {}),
        ...(f.secret && f.stored && !f.content ? {} : { content: f.content }) }))
      // The service's env: left out keeps the stored one (by name).
      if (s.senv.mode === 'clear') o.env = {}
      else if (s.senv.mode === 'replace') o.env = Object.fromEntries(parseEnv(s.senv.text).map((r) => [r.k, r.v]))
      if (s.sc.length) o.sidecars = s.sc.map((x) => {
        const cmd = parseCommand(x.command), ep = parseCommand(x.entrypoint), env = Object.fromEntries(parseEnv(x.env).map((r) => [r.k, r.v]))
        const img = x.image.trim()
        // No image: the app's; inherit_env defaults to true then (#674).
        return { name: x.name.trim(), ...(img ? { image: img } : {}), ...(ep.length ? { entrypoint: ep } : {}), ...(cmd.length ? { command: cmd } : {}), ...(x.lifecycle !== 'sidecar' ? { lifecycle: x.lifecycle } : {}),
          ...(Object.keys(env).length ? { env } : {}), ...(x.inherit !== !img ? { inherit_env: x.inherit } : {}), cpu: +x.cpu, memory_mb: +x.memory_mb,
          ...(containerBody(x.ctr) ? { container: containerBody(x.ctr) } : {}) }
      })
      if (together(s)) o.concurrent_volumes = true
      if (s.volumes.length) o.volumes = s.volumes.map((v) => ({ name: v.name, path: v.path, ...(v.read_only ? { read_only: true } : {}), ...(v.from ? { from: v.from } : { ...(+v.uid ? { uid: +v.uid } : {}), ...(v.seed ? { seed: true } : {}), ...(storageOf(s) === 'shared' || sharedOn ? { storage: storageOf(s) } : {}), ...(storageOf(s) === 'shared' && +v.size_gb ? { size_gb: +v.size_gb } : {}) }) }))
      else if (s.auto) {
        const a = s.as, rps = s.web && !s.tcp && s.domains.length ? +a.rps : 0
        o.autoscale = { min: +a.min, max: +a.max, cooldown_seconds: +a.cooldown,
          ...(+a.cpu ? { cpu_percent: +a.cpu } : {}), ...(+a.mem ? { memory_percent: +a.mem } : {}), ...(rps ? { requests_per_second: rps } : {}), ...metricBody(a.metric) }
      }
      if (!oneOnly(s) && s.sched.length) {
        o.schedule = s.sched.map((en) => ({ cron: en.cron.trim().replace(/\s+/g, ' '),
          ...(s.auto ? (en.off ? { count: 0 } : { min: +en.min, max: +en.max }) : { count: en.off ? 0 : +en.count }) }))
        if (s.sched_tz.trim()) o.schedule_time_zone = s.sched_tz.trim()
      }
      return o
    })
    b.cron = cron.map((c) => ({
      name: c.name, schedule: c.schedule.trim().replace(/\s+/g, ' '), command: parseCommand(c.command),
      ...(parseCommand(c.entrypoint).length ? { entrypoint: parseCommand(c.entrypoint) } : {}),
      cpu: +c.cpu, memory_mb: +c.memory_mb, ...(c.time_zone.trim() ? { time_zone: c.time_zone.trim() } : {}), ...(c.on ? {} : { suspended: true }),
      ...(c.max_duration.trim() ? { max_duration: c.max_duration.trim() } : {}), ...(c.grace.trim() ? { grace: c.grace.trim() } : {}),
      ...(c.after.length ? { after: c.after.map((x) => ({ entry: x.entry, on: x.on })) } : {}),
    }))
    b.release = parseCommand(release)
    b.labels = tagsToLabels(labels)
    b.addons = Object.entries(links).filter(([, l]) => l.on).map(([db, l]) => {
      const parts = Object.fromEntries(Object.entries(l.parts).map(([k, v]) => [k, v.trim()]).filter(([, v]) => v))
      const { role, database } = linkUser(db, l)
      const pooled = !role && !database && l.pooled && envDbs.find((d) => d.id === db)?.pooler
      return { addon: db, env: l.env.trim(), ...(Object.keys(parts).length ? { env_parts: parts } : {}), ...(pooled ? { pooled: true } : {}), ...(role ? { role } : {}), ...(database ? { database } : {}) }
    })
    for (const [db, l] of Object.entries(links)) {
      const { role, database } = linkUser(db, l)
      if (l.ro?.on && envDbs.find((d) => d.id === db)?.replicas) b.addons.push({ addon: db, env: l.ro.env.trim(), replica: true, ...(role ? { role } : {}), ...(database ? { database } : {}) })
      if (l.on || l.ro?.on) b.addons.push(...(l.more ?? []))
    }
    b.env_groups = envGroups
    b.secret_keys = secretKeys
    b.not_secret_keys = notSecretKeys
    b.env_schema = schemaFromRows(schema)
    if (envMode === 'clear') b.env = {}
    else if (envMode === 'replace') b.env = Object.fromEntries(envRows.filter((r) => r.k).map((r) => [r.k, r.v]))
    b.backup = backup.kind ? { kind: backup.kind, ...(backup.kind === 'volumes' ? {} : { source: backup.source.trim() }), schedule: backup.schedule.trim() || '0 3 * * *', keep_daily: +backup.keep_daily || 14, ...(backup.kind === 'volumes' && backup.drill.trim() ? { drill: { schedule: backup.drill.trim() } } : {}) } : null
    return $state.snapshot(b) // plain data, no reactive proxies
  }

  // Editing: the save is reviewed first, from the server's dry run of the
  // same request (ReviewChanges); its Save calls save(null, true).
  let review = $state(null), reviewOpen = $state(false)
  async function save(e, reviewed = false) {
    e?.preventDefault()
    tried = true; serverError = ''
    if (Object.keys(errors).length) {
      // Unfold every service and group that holds an error, then scroll to the first.
      if (Object.keys(errors).some((k) => !inShort.test(k))) all = true
      services.forEach((s, i) => {
        for (const g of svcGroups) if (groupErr(i, g.key)) { s.open = true; s.grp[g.key] = true }
        if (errors[`s${i}.name`] || errors[`s${i}.port`] || errors[`s${i}.tcp`] || errors[`s${i}.udp`] || errors[`s${i}.count`]) s.open = true
      })
      cron.forEach((c, i) => { if (Object.keys(errors).some((k) => k.startsWith(`c${i}.`))) c.open = true })
      if (errors.buildArgs || errors.buildSecrets) srcOpen.build = true
      tick().then(() => document.querySelector('[aria-invalid="true"], .text-bad[role="alert"], .text-bad[id$="-err"]')?.scrollIntoView({ block: 'center', behavior: smooth() }))
      return
    }
    saving = true
    const target = id ?? `${where.project}--${where.environment}--${name}`
    if (editing && !reviewed && !newDb) {
      savingStep = 'Reviewing…'
      try {
        review = await api.reviewApp(target, body(), etag || undefined)
        conflict = false; reviewOpen = true
      } catch (e) {
        if (e.conflict) { conflict = true; return }
        serverError = e.message
        window.scrollTo({ top: 0, behavior: smooth() })
      } finally { saving = false; savingStep = '' }
      return
    }
    // A new database first, the way flotila init does it: once its record
    // exists (it need not run yet) the app is saved with the link. When
    // the database cannot be created the app is not saved.
    if (newDb && !(await createNewDb())) { saving = false; savingStep = ''; return }
    try {
      savingStep = ''
      const r = await api.putApp(target, body(), editing ? etag || undefined : undefined)
      conflict = false; reviewOpen = false
      draft.clear()
      const msg = r?.waiting === 'deploy_key' ? 'Saved: add the deploy key to the repository, then press Deploy' : r?.waiting === 'upload' ? 'Saved: the first flotila deploy -dir builds and deploys it' : r?.waiting === 'build' ? `Saved: the first build of ${r.from_app} deploys here too` : r?.build_id ? 'Saved, starting build…' : editing ? 'Saved, deploying…' : 'App created, deploying…'
      if (editing && !r?.build_id) offerUndo(target, r, msg, refresh); else toast(msg)
      for (const w of r?.warnings ?? []) toast(/^(backups|env|volumes): /.test(w) ? w.replace(/^\w+: /, '') : w.startsWith('capacity: ') ? `Capacity: ${w.slice(10)}` : `Policy warning: ${w}`, 'bad', 8000)
      await refresh()
      go(href.app(target, r?.build_id || r?.waiting === 'deploy_key' ? 'builds' : 'overview'))
    } catch (e) {
      reviewOpen = false
      if (e.conflict) { conflict = true; return }
      conflict = false
      serverError = e.message
      window.scrollTo({ top: 0, behavior: smooth() })
    } finally { saving = false; savingStep = '' }
  }
  // createNewDb creates the database of newDb and turns it into an ordinary
  // link of the form (so a failed app save does not create it twice).
  async function createNewDb() {
    const nd = $state.snapshot(newDb)
    const dbId = `${where.project}--${where.environment}--${nd.name}`
    savingStep = `Creating ${dbKind[nd.kind]?.service ? 'service' : 'database'} ${nd.name}…`
    try {
      const b = { kind: nd.kind, project: where.project, environment: where.environment, name: nd.name }
      if (nd.version.trim()) b.version = nd.version.trim()
      if (!dbKind[nd.kind]?.noBackup) b.backup = { schedule: '0 3 * * *', keep_daily: 14 }
      const res = await api.putDB(dbId, b)
      if (res?.approval) {
        serverError = `The database ${nd.name} waits for an approval (protected environment), so the app was not saved. Save the app once the database is approved, or without it.`
        newDb = null
        window.scrollTo({ top: 0, behavior: smooth() })
        return false
      }
      for (const w of res?.warnings ?? []) toast(/^(backups|env|volumes): /.test(w) ? w.replace(/^\w+: /, '') : w.startsWith('capacity: ') ? `Capacity: ${w.slice(10)}` : `Policy warning: ${w}`, 'bad', 8000)
      toast(`Created ${nd.name}; saving the app…`)
      await refresh()
      links[dbId] = { on: true, env: nd.env.trim(), parts: noParts(), adv: false, pooled: false, role: '', database: '', more: [], ro: { on: false, env: replicaEnv(nd.env.trim()) } }
      newDb = null
      return true
    } catch (e) {
      serverError = `Could not create the database ${nd.name}, so the app was not saved: ${e.message}`
      window.scrollTo({ top: 0, behavior: smooth() })
      return false
    }
  }
  // Overwrite: save again against the version stored now.
  function overwrite() {
    api.app(id).then((d) => { etag = d.etag ?? ''; save() }).catch((e) => { conflict = false; serverError = e.message })
  }
  function reload() {
    conflict = false; tried = false; serverError = ''
    draft.reset()
    loadApp()
    toast(`Reloaded ${name}: the form shows the current version`)
  }

  // ---- helpers ----
  function addService() {
    const n = services.some((s) => s.name === 'worker') ? '' : 'worker'
    services.push({ ...svc({ name: n, count: 1 }), web: false })
  }

  // ---- folded groups and the search ----
  // A service shows its basic settings (name, type, port, domains, health
  // path, instances, size, command); the rest is folded into these groups,
  // named like the guide's chapters. A group opens by itself when the
  // stored app sets something in it.
  const svcGroups = [
    { key: 'edge', title: 'Edge', icon: 'globe', when: (s) => s.web, sub: (s) => s.tcp ? 'Extra ports, IP allowlist' : 'Extra ports, path, access, headers, CORS, limits, cache, countries, client certificates, redirects, maintenance, sleeping' },
    { key: 'scaling', title: 'Scaling', icon: 'scale', when: (s) => !oneOnly(s), sub: () => 'Autoscaling, scheduled instance counts' },
    { key: 'deploy', title: 'Deploy', icon: 'rocket', when: () => true, sub: (s) => [s.web && !s.tcp ? 'Start timeout' : '', oneOnly(s) ? '' : 'canary and blue-green', s.web && !s.tcp && !oneOnly(s) ? 'verification' : '', 'start order, graceful shutdown'].filter(Boolean).join(', ').replace(/^./, (c) => c.toUpperCase()) },
    { key: 'health', title: 'Health and metrics', icon: 'activity', when: () => true, sub: (s) => `Health check types, Prometheus metrics${s.web && !s.tcp && !oneOnly(s) ? ', service level objectives' : ''}` },
    { key: 'runtime', title: 'Runtime', icon: 'cpu', when: () => true, sub: () => 'Self-adjusting size, memory burst, GPUs, ephemeral disk, container options, service env, sidecar and init tasks' },
    { key: 'files', title: 'Volumes and files', icon: 'layers', when: () => true, sub: () => 'Persistent volumes, config files' },
    { key: 'placement', title: 'Placement', icon: 'server', when: () => true, sub: () => 'Node pool, spreading instances' },
  ]
  const groupTitle = Object.fromEntries(svcGroups.map((g) => [g.key, g.title]))
  // What a group of a service sets (names for the chip's title).
  function groupSet(s, g) {
    const out = []
    const add = (on, l) => { if (on) out.push(l) }
    const page = s.web && !s.tcp
    if (g === 'edge') {
      add(s.web && s.xp.length, 'extra ports')
      if (s.web && s.tcp) add(s.allow_ips.length, 'IP allowlist')
      else if (s.web) {
        add(s.path.trim() && s.path.trim() !== '/', 'path'); add(s.redirect_from.length, 'redirect from'); add(s.allow_ips.length, 'IP allowlist')
        add(s.rl.on, 'rate limit'); add(s.waf.mode, 'firewall'); add(s.sso.on, 'sign-in'); add(s.auth.length, 'basic auth')
        add(s.maint.on || s.maint.message.trim() || s.maint.allow_ips.length, 'maintenance'); add(pageCodes.some((c) => s.pages[c].trim()), 'error pages')
        add(s.hdr.set.length || s.hdr.remove.length || s.hdr.sec.on, 'response headers'); add(s.cors.on, 'CORS'); add(s.lim.on, 'limits'); add(s.cache.on, 'cache')
        add(s.geo.on, 'countries'); add(s.mtls.on, 'client certificates'); add(s.redirs.length || s.rewrites.length, 'redirects and rewrites'); add(s.sleep.on, 'sleep when idle')
      }
    } else if (g === 'scaling') { add(s.auto, 'autoscale'); add(s.sched.length, 'schedule') }
    else if (g === 'deploy') {
      add(page && s.start_timeout, 'start timeout'); add(!oneOnly(s) && s.dep.strategy !== 'rolling', s.dep.strategy.replace('_', '-'))
      add(page && !oneOnly(s) && s.vf.on, 'verification'); add(Object.values(s.after).some(Boolean), 'start after'); add(s.sd.on, 'graceful shutdown')
    } else if (g === 'health') { add(s.hc.on, 'custom health check'); add(s.mx.on, 'metrics'); add(page && !oneOnly(s) && s.slo.on, 'objectives') }
    else if (g === 'runtime') {
      add(s.asz.on, 'self-adjusting size'); add(s.memmax.on, 'memory burst'); add(s.gpu.on, 'GPUs'); add(s.disk.on, 'ephemeral disk'); add(s.ctr.on, 'container options')
      add(s.senv.keys.length || (s.senv.mode === 'replace' && s.senv.text.trim()), 'service env'); add(s.sc.length, 'sidecar tasks')
    } else if (g === 'files') { add(s.volumes.length, 'volumes'); add(s.files.length, 'config files') }
    else if (g === 'placement') { add(s.pl.pool, 'node pool'); add(s.pl.spread, 'spreading') }
    return out
  }
  // Error keys (s<i>.<key>) per group.
  const groupErrRe = {
    edge: /^(path|access|a\d+|rl|pages|hdr|h\d+|cors|lim|cache|mtls|rules|rd\d+|rw\d+|sleep)$/, scaling: /^(auto|am|sc\d+)$/, deploy: /^(dep|vf|deps|sdd|sdt)$/,
    health: /^(hc|mx|slo)$/, runtime: /^(asz|memmax|gpu|disk|ctr|senv|sx\d+|scs)$/, files: /^(v\d+|f\d+|files)$/, placement: /^$/,
  }
  const groupErr = (i, g) => Object.keys(errors).some((k) => k.startsWith(`s${i}.`) && groupErrRe[g].test(k.slice(`s${i}.`.length)))
  // FormGroup's props for a group of a service.
  const gp = (s, i, key) => {
    const g = svcGroups.find((x) => x.key === key)
    return { id: `s${s.key}-g-${key}`, title: g.title, icon: g.icon, sub: g.sub(s), set: groupSet(s, key), error: tried && groupErr(i, key), help: `svc.${key}` }
  }
  function withGroups(s) {
    s.grp = Object.fromEntries(svcGroups.map((g) => [g.key, g.when(s) && groupSet(s, g.key).length > 0]))
    return s
  }
  // The source's folded groups: build settings, release command and labels.
  let srcOpen = $state({ build: false, release: false })
  function srcSet(g) {
    const out = []
    const add = (on, l) => { if (on) out.push(l) }
    if (g === 'build') {
      add(src.builder !== 'railpack' && src.builder !== 'static' && src.dockerfile.trim(), 'Dockerfile'); add(src.context.trim(), 'context')
      add(mode === 'git' && src.config_path.trim(), 'config file'); add(mode === 'git' && src.watch_paths.trim(), 'watch paths'); add(src.keep_images !== '', 'images to keep')
      add(src.build_args.trim(), 'build arguments'); add(src.build_secrets.length, 'build secrets'); add(src.platforms.length, 'platforms'); add(!src.cache, 'no cache'); add(src.base_updates !== 'off', 'base image updates'); add(src.secret_scan !== 'warn' || src.secret_scan_ignore.trim(), 'secret scan')
    } else { add(release.trim(), 'release command'); add(labels.length, 'labels') }
    return out
  }
  // Every setting the search finds: [label, group, target id suffix, keywords, when].
  const svcSettings = [
    ['Service name', '', 'name', 'rename'],
    ['Port', '', 'port', 'listen', (s) => s.web],
    ['Public TCP port', '', 'tcp', 'tcp edge port', (s) => s.web && s.tcp],
    ['Public UDP port', '', 'udp', 'udp edge port', (s) => s.web && s.tcp],
    ['Health check path', '', 'hp', 'health path readiness', (s) => s.web && !s.tcp && !s.hc.on],
    ['Domains', '', 'dom', 'domain hostname https tls', (s) => s.web && !s.tcp],
    ['Instances', '', 'count', 'count replicas scale', () => true],
    ['CPU', '', 'cpu', 'size mhz resources', () => true],
    ['Memory', '', 'mem', 'size mb ram resources', () => true],
    ['Command', '', 'cmd', 'cmd entrypoint args', () => true],
    ['Adjust the size automatically', 'runtime', 'asz', 'auto size rightsizing memory cpu oom self-adjusting', () => true],
    ['Path prefix', 'edge', 'path', 'path routing strip prefix', (s) => s.web && !s.tcp && s.domains.length],
    ['Redirect from', 'edge', 'redir', 'www redirect domains', (s) => s.web && !s.tcp],
    ['Allow only from', 'edge', 'ips', 'ip allowlist cidr access', (s) => s.web && !s.tcp],
    ['Allow only from', 'edge', 'tips', 'ip allowlist cidr access', (s) => s.web && s.tcp],
    ['Rate limit', 'edge', 'rl', 'throttle 429 requests', (s) => s.web && !s.tcp],
    ['Web application firewall', 'edge', 'waf', 'waf owasp crs coraza', (s) => s.web && !s.tcp],
    ['Sign in with flotila', 'edge', 'sso', 'sso login auth users teams', (s) => s.web && !s.tcp],
    ['Basic auth', 'edge', 'authadd', 'password user login', (s) => s.web && !s.tcp],
    ['Maintenance mode', 'edge', 'maint', 'maintenance page 503 downtime', (s) => s.web && !s.tcp],
    ['Error pages', 'edge', 'p502', '502 503 504 error page', (s) => s.web && !s.tcp],
    ['Security headers', 'edge', 'hsec', 'hsts nosniff referrer x-frame-options', (s) => s.web && !s.tcp],
    ['Response headers', 'edge', 'hdradd', 'set remove header cache-control', (s) => s.web && !s.tcp],
    ['CORS', 'edge', 'cors', 'cross-origin origins preflight', (s) => s.web && !s.tcp],
    ['Limits and timeouts', 'edge', 'lim', 'body size upload 413 read write timeout', (s) => s.web && !s.tcp],
    ['Countries', 'edge', 'geo', 'country geo geoblocking allow deny', (s) => s.web && !s.tcp],
    ['Client certificates', 'edge', 'mtls', 'mtls mutual tls ca certificate', (s) => s.web && !s.tcp],
    ['Redirects and rewrites', 'edge', 'rdadd', 'redirect rewrite path rules', (s) => s.web && !s.tcp],
    ['Sleep when idle', 'edge', 'sleep', 'scale to zero idle wake', (s) => s.web && !s.tcp],
    ['Autoscale', 'scaling', 'auto', 'autoscaling min max target cpu memory requests queue metric', (s) => !oneOnly(s)],
    ['Scheduled scaling', 'scaling', 'schadd', 'schedule cron night weekend instances', (s) => !oneOnly(s)],
    ['Start timeout', 'deploy', 'st', 'deadline first deploy', (s) => s.web && !s.tcp],
    ['Deploy strategy', 'deploy', 'strat', 'canary blue-green rolling new versions promote', (s) => !oneOnly(s)],
    ['Verify after deploy', 'deploy', 'vf', 'verification rollback check alerts', (s) => !oneOnly(s)],
    ['Start after', 'deploy', 'after', 'depends on start order wait', (s) => depTargets(s).length || Object.keys(s.after).length || appOptions(s).length],
    ['Graceful shutdown', 'deploy', 'sd', 'kill signal sigterm sigquit stop timeout delay drain', () => true],
    ['Custom health check', 'health', 'hc', 'health check http tcp grpc command restart', () => true],
    ['Prometheus metrics', 'health', 'mx', 'metrics scrape exporter', () => true],
    ['Service level objectives', 'health', 'slo', 'slo error budget availability latency', (s) => s.web && !s.tcp && !oneOnly(s)],
    ['Burst above the reserved memory', 'runtime', 'mmx', 'memory limit max oversubscription', () => true],
    ['GPUs', 'runtime', 'gpu', 'gpu nvidia cuda device', () => true],
    ['Ephemeral disk', 'runtime', 'disk', 'disk scratch space', () => true],
    ['Container options', 'runtime', 'ctr', 'user uid gid working dir workdir init tini hostname shm shared memory tmpfs ulimit nofile memlock extra hosts', () => true],
    ['Service env', 'runtime', 'senv', 'environment variables per service', () => true],
    ['Sidecar and init tasks', 'runtime', 'scadd', 'sidecar init post stop task proxy', () => true],
    ['Persistent volumes', 'files', 'voladd', 'volume storage data disk', () => true],
    ['Config files', 'files', 'fileadd', 'file config mount nginx', () => true],
    ['Node pool', 'placement', 'pool', 'placement pool nodes', () => true],
    ['Spread instances', 'placement', 'spr', 'spread zone nodes', () => true],
  ]
  const searchItems = $derived.by(() => {
    const out = [
      { key: 'name', label: 'Name', where: 'Source', target: 'f-name', keywords: 'app name' },
      ...(mode === 'image' ? [{ key: 'image', label: 'Image', where: 'Source', target: 'f-image', keywords: 'docker tag registry' }] : []),
      ...(mode === 'follow' ? [{ key: 'from', label: 'Builds of', where: 'Source', target: 'f-from', keywords: 'follow app' }] : []),
      ...(mode === 'git' ? [{ key: 'repo', label: 'Repository', where: 'Source', target: 'f-repo', keywords: 'git url' }, { key: 'ref', label: 'Branch', where: 'Source', target: 'f-ref', keywords: 'git ref tag' }] : []),
    ]
    if (mode === 'git' || mode === 'upload') {
      out.push({ key: 'builder', label: 'Builder', where: 'Source', target: 'f-builder', keywords: 'dockerfile railpack static site' })
      const b = (key, label, target, keywords) => out.push({ key, label, where: 'Source · Build settings', target, keywords, src: 'build' })
      if (src.builder !== 'railpack' && src.builder !== 'static') b('df', 'Dockerfile', 'f-df', 'dockerfile path')
      b('ctx', 'Context directory', 'f-ctx', 'build context monorepo')
      if (mode === 'git') { b('cfg', 'Config file in the repository', 'f-cfg', 'flotila.yaml config path'); b('watch', 'Watch paths', 'f-watch', 'monorepo globs push') }
      b('keep', 'Build images to keep', 'f-keep', 'retention registry')
      b('bargs', 'Build arguments', 'f-bargs', 'build-arg arg')
      b('bsec', 'Build secrets', 'f-bsec', 'secret npm token')
      b('plat', 'Platforms', 'f-plat', 'arm64 amd64 multi-platform architecture')
      b('cache', 'Reuse the build cache', 'f-cache', 'cache no-cache layers')
    }
    out.push({ key: 'release', label: 'Release command', where: 'Source · Release and labels', target: 'f-release', keywords: 'migrations migrate', src: 'release' })
    out.push({ key: 'labels', label: 'Labels', where: 'Source · Release and labels', target: 'f-labels', keywords: 'label rollouts', src: 'release' })
    for (const s of services) {
      for (const [label, g, t, keywords, when] of svcSettings) {
        if (when && !when(s)) continue
        out.push({ key: `${s.key}:${t}`, label, keywords, target: `s${s.key}-${t}`, svc: s.key, grp: g,
          where: `Service ${s.name || 'new'}${g ? ` · ${groupTitle[g]}` : ''}` })
      }
    }
    out.push(
      { key: 'cron', label: 'Cron jobs', where: 'Cron jobs', target: 'f-cronadd', keywords: 'cron schedule periodic job' },
      { key: 'addons', label: 'Add-ons', where: 'Add-ons', target: 'h-dbs', keywords: 'add-on addon database service link postgres redis DATABASE_URL' },
      { key: 'env', label: 'Environment variables', where: 'Variables', target: 'h-env', keywords: 'env secrets variables' },
      { key: 'envg', label: 'Env groups', where: 'Variables', target: 'h-env', keywords: 'env group shared' },
      { key: 'backup', label: 'Backup', where: 'Backup', target: 'h-bk', keywords: 'backup restic' },
    )
    return out
  })
  function pickSetting(it) {
    if (!shortTargets.test(it.target)) all = true
    if (it.src) srcOpen[it.src] = true
    if (it.svc) {
      const s = services.find((x) => x.key === it.svc)
      if (s) { s.open = true; if (it.grp) s.grp[it.grp] = true }
    }
  }
  function pasteEnv(e, i) {
    const t = e.clipboardData?.getData('text') ?? ''
    if (!t.includes('\n') && !/^[^=\s]+=/.test(t)) return
    const rows = parseEnv(t)
    if (!rows.length) return
    e.preventDefault()
    envRows.splice(i, envRows[i].k || envRows[i].v ? 0 : 1, ...rows)
    toast(`Pasted ${rows.length} variables`)
  }
  // Size presets (#834): the project's, with costs; a pick sets the numbers.
  let sizeInfo = $state({ presets: defaultPresets, currency: '' })
  loadPresets(where.project ?? '').then((r) => { sizeInfo = r })
  function pickSize(s, p) {
    s.cpu = p.cpu
    s.memory_mb = p.memory_mb
    const burst = p.memory_max_mb > p.memory_mb && (sizeInfo.memory_oversubscription ?? sys.info?.memory_oversubscription) === true
    s.memmax = burst ? { on: true, mb: p.memory_max_mb } : { ...s.memmax, on: false }
  }
  const back = editing ? href.app(id) : href.env(where.project, where.environment)

  const sections = $derived([
    { id: 'sec-source', label: 'Source', key: 'source', icon: 'box' },
    { id: 'sec-services', label: 'Services', key: 'services', icon: 'layers' },
    { id: 'sec-cron', label: 'Cron jobs', key: 'cron', icon: 'clock' },
    { id: 'sec-dbs', label: 'Add-ons', key: 'addons', icon: 'db' },
    { id: 'sec-env', label: 'Variables', key: 'env', icon: 'key' },
    { id: 'sec-backup', label: 'Backup', key: 'backup', icon: 'shield' },
  ].filter((s) => all || !['cron', 'backup'].includes(s.key)))

  // A draft of the form while it is edited (#733). Never secret values:
  // env values (the app's and each service's), basic auth passwords, the
  // clone token, secret config files' contents and the backup source (a
  // database URL with its password) stay out and keep what the form has.
  const draft = useDraft({
    form: 'app', id: id ?? `new:${where.project}/${where.environment}`, etag: () => etag, ready: () => !loading && !loadError,
    secrets: 'environment variables, passwords, tokens or secret file contents',
    snapshot: () => ({
      name, mode, fromApp, image, release, labels, envGroups, newDb, cron, site, secretKeys, notSecretKeys, schema,
      // Parts as pairs: their "password" key is a variable name, not a secret.
      links: Object.fromEntries(Object.entries(links).map(([db, l]) => [db, { ...l, parts: Object.entries(l.parts ?? {}) }])),
      src: { ...src, token: '' },
      backup: { ...backup, source: '' },
      services: services.map(({ open, grp, senv, ...s }) => ({
        ...s,
        auth: s.auth.map((u) => ({ ...u, password: '' })),
        files: s.files.map((f) => (f.secret ? { ...f, content: '' } : f)),
      })),
    }),
    restore: (d) => {
      all = true // it may hold settings the short form does not show
      ({ name, mode, fromApp, image, release, labels, envGroups, newDb, cron, site, secretKeys, notSecretKeys, schema } = { name, mode, fromApp, image, release, labels, envGroups, newDb, cron, site, secretKeys, notSecretKeys, schema, ...d })
      if (d.links) links = Object.fromEntries(Object.entries(d.links).map(([db, l]) => [db, { ...l, parts: { ...noParts(), ...Object.fromEntries(Array.isArray(l.parts) ? l.parts : []) } }]))
      src = { ...src, ...d.src, token: src.token }
      backup = { ...backup, ...d.backup, source: backup.source }
      if (Array.isArray(d.services)) {
        const env = Object.fromEntries(services.map((s) => [s.name, s.senv]))
        services = d.services.map((s) => withGroups({ ...svc({ name: '' }), ...s, open: true, senv: env[s.name] ?? { keys: [], mode: 'replace', text: '' } }))
      }
      seq = Math.max(seq, maxKey(d)) // rows added later get new keys
    },
  })
</script>

{#snippet nameField()}
          <Field label="Name" id="f-name" error={err('name')} hint={editing ? 'The name is part of the app address and cannot change.' : `Address: ${where.project}--${where.environment}--${name || '…'}`}>
            <input id="f-name" class="input mono" bind:value={name} readonly={editing} maxlength="30" placeholder="web" autocomplete="off" aria-invalid={!!err('name')} />
          </Field>
{/snippet}

{#if loadError}
  <ErrorState error={loadError} retry={loadApp} what="the app" />
{:else if loading}
  <Skeleton rows={4} h="h-14" />
{:else}
<form onsubmit={save} novalidate class="pb-24" {@attach draft.track}>
  <div class="animate-rise">
    <nav aria-label="Breadcrumb" class="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
      <a href={href.overview()} class="hover:text-ink">Projects</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(where.project, where.environment)} class="hover:text-ink">{where.project}</a><Icon name="chevron" class="size-3 text-faint" />
      <a href={href.env(where.project, where.environment)} class="hover:text-ink">{where.environment}</a><Icon name="chevron" class="size-3 text-faint" />
      <span aria-current="page" class="text-ink">{editing ? `${name} · edit` : 'new app'}</span>
    </nav>
    <div class="mt-2">
      <h1 class="inline text-[28px] font-semibold leading-tight tracking-tight">{editing ? `Edit ${name}` : 'New app'}</h1>
      <HelpLink class="ml-1" key="page.app" />
    </div>
    <p class="mt-1 text-muted">{editing ? 'Saving redeploys the app with the new configuration.' : `In ${where.project} / ${where.environment}. It deploys as soon as you save.`}</p>
  </div>
  <DraftBanner {draft} kind="app" />

  {#if serverError}
    <div role="alert" class="animate-rise mt-6 flex items-start gap-3 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13.5px] text-bad">
      <Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span><b class="font-semibold">Could not save.</b> {serverError}</span>
    </div>
  {/if}

  <div class="mt-8 grid grid-cols-[minmax(0,1fr)] gap-8 lg:grid-cols-[200px_minmax(0,1fr)]">
    <div class="lg:sticky lg:top-20 lg:self-start">
      <SettingSearch items={searchItems} onpick={pickSetting} id="app-setting-search" placeholder="Find a setting…" />
      <p class="mt-1.5 hidden text-[11.5px] leading-snug text-faint lg:block">Type part of a name, e.g. CORS or GPU: its group opens and the field gets focus.</p>
    <nav aria-label="Form sections" class="mt-4 hidden lg:block">
      <ul class="space-y-0.5">
        {#each sections as s}
          <li><a href="#{s.id}" onclick={(e) => { e.preventDefault(); document.getElementById(s.id)?.scrollIntoView({ behavior: smooth(), block: 'start' }) }}
            class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] text-muted hover:bg-surface-2 hover:text-ink">
            <Icon name={s.icon} class="size-3.5" /><span class="flex-1">{s.label}</span>
            {#if tried && sectionErr[s.key]}<span class="size-1.5 rounded-full bg-bad" aria-label="has errors"></span>{/if}
          </a></li>
        {/each}
      </ul>
    </nav>
    </div>

    <div class="min-w-0 space-y-6">
      <!-- Source -->
      <section id="sec-source" class="card scroll-mt-20 p-5 sm:p-6" aria-labelledby="h-source">
        <div>
          <h2 id="h-source" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Source</h2>
          <HelpLink class="ml-1" key="app.source" />
        </div>
        <p class="mt-1 text-[13px] text-muted">A ready image from a registry, or a build from a Git repository on every push.</p>
        <div class="mt-5 grid gap-5">
          {#if editing}{@render nameField()}{/if}
          <Choice label="Deploy from" pairs bind:value={mode} options={[
            { value: 'image', title: 'Docker image', sub: 'From any registry', icon: 'box' },
            { value: 'git', title: 'Git repository', sub: ghConnected.length ? 'Builds on every push' : 'BuildKit build, webhook', icon: 'branch' },
            { value: 'upload', title: 'Local directory', sub: 'flotila deploy -dir', icon: 'upload' },
            { value: 'follow', title: "Another app's builds", sub: 'A git app of this project', icon: 'layers' },
          ]} />
          {#if mode === 'image'}
            <Field label="Image" id="f-image" error={err('image')} hint="Prefer a specific tag over :latest, so rollbacks know where to go.">
              <input id="f-image" class="input mono" bind:value={image} onchange={inspectImg} placeholder="ghcr.io/acme/web:1.4.2" autocomplete="off" aria-invalid={!!err('image')} />
            </Field>
            {#if imgInfo && image.trim() === imgFor}
              <div class="mt-2 flex flex-wrap items-center gap-2 rounded-lg border border-line bg-surface-2 px-3 py-2 text-[12.5px]" id="f-image-facts" role="status">
                <Icon name="box" class="size-3.5 text-faint" />
                <span class="text-muted">From the image:</span>
                <span>{imgInfo.hints.summary.join(' · ') || 'no ports, volumes or user set'}</span>
                {#if imgInfo.hints.runs_as_root}<span class="text-faint" title="The image does not set a USER. Container options can run it as another user.">(no USER in the image)</span>{/if}
                {#if imgInfo.hints.port || imgInfo.hints.volumes?.length || imgInfo.hints.health_path}
                  <button type="button" class="btn-ghost ml-auto h-7 text-[12px]" id="f-image-apply" hidden={!all} onclick={applyImg}>Apply</button>
                {/if}
                {#if imgApplied}<span class="w-full text-faint">{imgApplied}</span>{/if}
              </div>
            {:else if imgErr && image.trim() === imgFor}
              <p class="mt-2 text-[12.5px] text-faint" id="f-image-facts">Could not read the image's settings: {imgErr}. You can still save; the cluster pulls it with its own credentials.</p>
            {/if}
            {#if addonKind}
              <p class="mt-2 flex gap-2 rounded-lg bg-info/[.07] px-3 py-2.5 text-[13px]" data-testid="image-addon"><Icon name="db" class="mt-0.5 size-4 shrink-0 text-info" /><span>{dbKind[addonKind].label} is also an add-on: flotila makes its password{dbKind[addonKind].noBackup ? '' : ', backs it up'} and links it to your apps. <a class="text-accent hover:underline" href={href.newDB(where.project, where.environment, addonKind)}>Create it as an add-on</a></span></p>
            {/if}
          {:else if mode === 'follow'}
            <Field label="Builds of" id="f-from" error={err('fromApp')} hint="Each successful build of that app is deployed here too: one build for a worker next to its web app, or for staging and production. Freezes and approvals of this environment apply; this app has no builds of its own.">
              <select id="f-from" class="input mono" bind:value={fromApp} aria-invalid={!!err('fromApp')}>
                <option value="" disabled>{buildApps.length ? 'Pick a git app' : 'No git app in this project'}</option>
                {#if fromApp && !buildApps.some((a) => a.id === fromApp)}<option value={fromApp}>{fromApp}</option>{/if}
                {#each buildApps as a (a.id)}<option value={a.id}>{a.environment}/{a.name}</option>{/each}
              </select>
            </Field>
          {:else}
            {#if sys.info?.features?.builds === false}
              <div class="rounded-lg border border-bad/40 bg-bad/5 p-3 text-[12.5px] text-bad">
                <p role="alert" class="flex items-start gap-2"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>Builds are off: this cluster has no build registry to push images to, so saving is refused. {#if can.admin()}Install it here (bootstrap.sh installs it unless run with <code class="mono">--no-registry</code>):{:else}Ask an admin to install the Build registry on the Components page.{/if}</span></p>
                {#if can.admin()}<InstallRegistry />{/if}
              </div>
            {/if}
            <div class="grid gap-5 sm:grid-cols-2">
              {#if mode === 'git' && connOptions.length}
                <div class="sm:col-span-2">
                  <Field label="Connection" id="f-gh" hint={src.conn ? `Pushes build automatically and ${connTitle} shows the build as a commit status; pull and merge requests get previews when the project has them on.` : 'Any https or SSH (deploy key) Git host; set up its webhook yourself (shown on the app after saving).'}>
                    <select id="f-gh" class="input" bind:value={src.conn} onchange={() => { src.repo = ''; src.token = '' }}>
                      {#each connOptions as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
                      <option value="">Another Git URL</option>
                    </select>
                  </Field>
                </div>
              {/if}
              {#if mode === 'upload'}
                <p class="flex items-start gap-2 rounded-lg bg-surface-2 px-3.5 py-3 text-[13px] text-muted sm:col-span-2"><Icon name="upload" class="mt-0.5 size-4 shrink-0" /><span>No repository: the app is built from a directory you upload, with <code class="mono">flotila deploy -a {where.project}/{where.environment}/{name || 'NAME'} -dir .</code> (or set up with <code class="mono">flotila init</code>). Nothing is built until the first upload; add <code class="mono">-watch</code> to deploy again after every change.</span></p>
              {:else if src.conn}
                <div class="sm:col-span-2">
                  <Field label="Repository" id="f-repo" error={err('repo') || repoError} hint={repos && !repos.length && !repoError ? (connKind === 'gh' ? 'The app sees no repositories: install it on an account under System → GitHub.' : 'The connection\'s token sees no repositories.') : connKind === 'git' ? 'Saving adds flotila\'s webhook to the repository.' : ''}>
                    <select id="f-repo" class="input mono" value={src.repo} onchange={(e) => pickRepo(e.currentTarget.value)} disabled={repos === null} aria-invalid={!!err('repo')}>
                      <option value="" disabled>{repos === null ? 'Loading repositories…' : 'Pick a repository'}</option>
                      {#if src.repo && repos && !selRepo}<option value={src.repo}>{src.repo} (not visible to the connection)</option>{/if}
                      {#each repos ?? [] as r (r.full_name)}<option value={stripGit(r.clone_url)}>{r.full_name}{r.private ? ' · private' : ''}</option>{/each}
                    </select>
                  </Field>
                </div>
                <Field label="Branch" id="f-ref" hint={selRepo ? `Default branch: ${selRepo.default_branch}.` : ''}>
                  <select id="f-ref" class="input mono" bind:value={src.ref} disabled={!branches}>
                    {#if !branches}<option value={src.ref}>{src.ref || '…'}</option>{/if}
                    {#each branches ?? [] as b (b)}<option value={b}>{b}</option>{/each}
                    {#if branches && src.ref && !branches.includes(src.ref)}<option value={src.ref}>{src.ref}</option>{/if}
                  </select>
                </Field>
              {:else}
                <div class="sm:col-span-2">
                  <Field label="Repository" id="f-repo" error={err('repo')}>
                    <input id="f-repo" class="input mono" bind:value={src.repo} placeholder="https://github.com/acme/web or git@bitbucket.org:acme/web.git" autocomplete="off" aria-invalid={!!err('repo')} />
                  </Field>
                </div>
                <Field label="Branch or tag" id="f-ref" optional hint={sshBranches.length ? `${sshBranches.length} branches read over SSH. Defaults to main.` : 'Defaults to main.'}>
                  <input id="f-ref" class="input mono" bind:value={src.ref} placeholder="main" list={sshBranches.length ? 'f-ref-branches' : undefined} autocomplete="off" />
                  {#if sshBranches.length}<datalist id="f-ref-branches">{#each sshBranches as b (b)}<option value={b}></option>{/each}</datalist>{/if}
                </Field>
              {/if}
              <Field label="Builder" id="f-builder" hint={src.builder === 'auto' ? 'The Dockerfile if the repository has one, Railpack otherwise.' : src.builder === 'railpack' ? 'Detects the language; the app listens on $PORT.' : src.builder === 'static' ? 'Files served by Caddy: compressed, hashed assets cached, no server code.' : ''}>
                <select id="f-builder" class="input" bind:value={src.builder}>
                  <option value="auto">Auto</option>
                  <option value="dockerfile">Dockerfile</option>
                  <option value="railpack">Railpack (no Dockerfile)</option>
                  <option value="static">Static site</option>
                </select>
              </Field>
              {#if src.builder === 'static'}
                <Field label="Build command" id="f-scmd" optional hint="Runs in the repository before the files are copied, e.g. npm ci && npm run build. Empty: serve the files as they are.">
                  <input id="f-scmd" class="input mono" bind:value={site.command} placeholder="npm ci && npm run build" autocomplete="off" />
                </Field>
                <Field label="Output directory" id="f-sdir" optional error={err('siteDir')} hint="The files to serve, e.g. dist, build or public.">
                  <input id="f-sdir" class="input mono" bind:value={site.dir} placeholder="dist" autocomplete="off" />
                </Field>
                {#if site.command.trim()}
                  <Field label="Build image" id="f-simg" optional hint="The image the command runs in.">
                    <input id="f-simg" class="input mono" bind:value={site.image} placeholder="node:22-alpine" autocomplete="off" />
                  </Field>
                {/if}
                <div class="flex items-center sm:col-span-2">
                  <Toggle id="f-spa" bind:checked={site.spa} label="Single-page app: unknown paths get index.html (client-side routing); otherwise 404.html" />
                </div>
                <div class="sm:col-span-2">
                  <Field label="Redirects" id="f-sred" optional error={err('site')} hint="One per line: /from /to, or /prefix/* https://example.com/ 302. Default code 301.">
                    <textarea id="f-sred" class="input mono min-h-16 py-2" rows="3" bind:value={site.redirects} placeholder="/old-page /new-page"></textarea>
                  </Field>
                </div>
              {/if}
              {#if sshRepo}
                <div class="sm:col-span-2 space-y-3">
                  <p class="flex items-start gap-2 rounded-lg bg-surface-2 px-3.5 py-3 text-[13px] text-muted"><Icon name="key" class="mt-0.5 size-4 shrink-0" /><span>Git over SSH: flotila makes a deploy key for this app when you save it. Add its public half to the repository with read access (the Builds tab shows it with the steps for your git host){editing ? '' : ', then press Deploy: a new app does not build before that'}.</span></p>
                  <Field label="Host keys (known_hosts)" id="f-kh" optional hint="Lines as ssh-keyscan prints them, e.g. ssh-keyscan bitbucket.org. Empty: the first fetch pins the key the host presents; compare its fingerprint on the Builds tab. Host keys are always checked strictly.">
                    <textarea id="f-kh" class="input mono min-h-16 py-2 text-[12px]" rows="3" bind:value={src.known_hosts} placeholder="bitbucket.org ssh-ed25519 AAAA…"></textarea>
                  </Field>
                </div>
              {:else if mode === 'git' && !src.conn}
                <Field label="Access token" id="f-tok" optional hint={hadSource ? 'Leave empty to keep the current one.' : 'For private repositories.'}>
                  <input id="f-tok" class="input mono" type="password" bind:value={src.token} autocomplete="off" placeholder={hadSource ? 'unchanged' : ''} />
                </Field>
              {/if}
              <div class="sm:col-span-2">
                {#if all}
                <FormGroup id="g-build" title="Build settings" icon="hammer" sub="Dockerfile, context, config file, watch paths, arguments and secrets, platforms, cache" set={srcSet('build')} help="app.build" error={tried && !!(errors.buildArgs || errors.buildSecrets)} bind:open={srcOpen.build}>
                  {#if src.builder !== 'static' && src.builder !== 'railpack'}
                    <Field label="Dockerfile" id="f-df" optional><input id="f-df" class="input mono" bind:value={src.dockerfile} placeholder="Dockerfile" /></Field>
                  {/if}
                  <Field label="Context directory" id="f-ctx" optional><input id="f-ctx" class="input mono" bind:value={src.context} placeholder="." /></Field>
                  {#if mode === 'git'}
                  <Field label="Config file in the repository" id="f-cfg" optional hint="Services, cron, release and env from this file are applied with each build (flotila.yaml format, app part). Domains stay here.">
                    <input id="f-cfg" class="input mono" bind:value={src.config_path} placeholder="flotila.yaml" />
                  </Field>
                  <div class="sm:col-span-2">
                    <Field label="Watch paths" id="f-watch" optional hint="One glob per line from the repository root; ** spans directories, ! excludes. A push builds only when a changed file matches. Empty: every push builds. Manual builds always build.">
                      <textarea id="f-watch" class="input mono min-h-16 py-2" rows="3" bind:value={src.watch_paths} placeholder={'services/api/**\nlibs/shared/**\n!**/*.md'}></textarea>
                    </Field>
                  </div>
                  {/if}
                  <Field label="Base image updates" id="f-baseup" hint="Each build records the images its Dockerfile starts from. Every 6 hours flotila looks for newer digests of their tags: notify tells the project's channels, rebuild also builds the branch again (at most once a day).">
                    <select id="f-baseup" class="input" bind:value={src.base_updates}>
                      <option value="off">Off</option>
                      <option value="notify">Notify</option>
                      {#if mode !== 'upload'}<option value="rebuild">Rebuild and notify</option>{/if}
                    </select>
                  </Field>
                  <Field label="Secret scan" id="f-sscan" hint="Each build scans the repository for committed credentials (cloud keys, tokens, private keys, high-entropy values) before it builds. Warn reports them, block fails the build. Values are never shown or stored: a hash and the first 4 characters.">
                    <select id="f-sscan" class="input" bind:value={src.secret_scan}>
                      <option value="warn">Warn</option>
                      <option value="block">Block the build</option>
                      <option value="off">Off</option>
                    </select>
                  </Field>
                  {#if src.secret_scan !== 'off'}
                  <div class="sm:col-span-2">
                    <Field label="Secret scan: ignore" id="f-sscan-ign" optional hint="One per line: a path glob (** spans directories, a name without / matches anywhere, dir/ a directory) or a finding's hash (16 hex digits, from the Builds tab) for a false positive.">
                      <textarea id="f-sscan-ign" class="input mono min-h-16 py-2" rows="2" bind:value={src.secret_scan_ignore} placeholder={'testdata/\n3f2a9c1e0b7d4a55'}></textarea>
                    </Field>
                  </div>
                  {/if}
                  <Field label="Build images to keep" id="f-keep" optional hint="The newest kept in the build registry; images in use (the live one, deploys you can roll back to, previews) always stay. Empty: the cluster default.">
                    <input id="f-keep" class="input mono" type="number" min="1" max="1000" bind:value={src.keep_images} placeholder="20" />
                  </Field>
                  <div class="sm:col-span-2">
                    <Field label="Build arguments" id="f-bargs" optional error={err('buildArgs')} hint="NAME=value, one per line: --build-arg for a Dockerfile (ARG NAME), variables for Railpack. Plain values, shown in deploy diffs; use build secrets for credentials.">
                      <textarea id="f-bargs" class="input mono min-h-16 py-2" rows="3" bind:value={src.build_args} placeholder="NODE_VERSION=22"></textarea>
                    </Field>
                  </div>
                  <div class="sm:col-span-2">
                    <Field label="Build secrets" id="f-bsec" optional error={err('buildSecrets')} hint="Names of this app's variables given to the build as BuildKit secrets: RUN --mount=type=secret,id=NAME in a Dockerfile. Never stored in the image or printed in the build log.">
                      <TagInput id="f-bsec" bind:values={src.build_secrets} lower={false} max={50} mono placeholder="NPM_TOKEN" validate={(k) => !envKeyRe.test(k) ? 'Letters, digits and _, not starting with a digit.' : k === 'GIT_AUTH_TOKEN' ? 'Reserved for the clone token.' : src.build_secrets.includes(k) ? 'Already listed.' : ''} />
                    </Field>
                  </div>
                  <div class="sm:col-span-2">
                    <Field label="Platforms" id="f-plat" optional error={noNode} hint="Build one image for each (an image index); the app then runs only on nodes of these architectures. Platforms the build node does not run need QEMU on it. None: the build node's own platform.{nodeArchs ? ` Your nodes: ${nodeArchs}.` : ''}">
                      <div id="f-plat" tabindex="-1" class="flex flex-wrap gap-x-4 gap-y-1.5 pt-1">
                        {#each platformList as p (p)}
                          <label class="mono flex items-center gap-1.5 text-[12.5px]"><input type="checkbox" class="accent-accent" checked={src.platforms.includes(p)} disabled={!src.platforms.includes(p) && src.platforms.length >= 4}
                            onchange={(ev) => { src.platforms = ev.currentTarget.checked ? [...src.platforms, p] : src.platforms.filter((x) => x !== p) }} />{p}</label>
                        {/each}
                      </div>
                    </Field>
                  </div>
                  <label class="flex items-center gap-2 text-[12.5px] sm:col-span-2"><input id="f-cache" type="checkbox" bind:checked={src.cache} class="accent-accent" />Reuse the build cache <span class="text-faint">(layers stored in the build registry; unchanged steps are not built again)</span></label>
                </FormGroup>
                {/if}
              </div>
            </div>
          {/if}
          {#if !all && mode === 'git' && repoInfo}
            <div class="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-surface-2 px-3 py-2 text-[12.5px]" id="f-repo-facts" role="status">
              <Icon name="branch" class="size-3.5 text-faint" />
              <span class="text-muted">From the repository:</span>
              <span>{[stackLabel(repoInfo.stack), repoInfo.stack?.builder !== 'static' && +services[0]?.port === repoPort ? `port ${repoPort}` : ''].filter(Boolean).join(' · ')}</span>
              {#if repoInfo.database && !newDb && !Object.values(links).some((l) => l.on)}
                <span class="text-muted">· expects {dbKind[repoInfo.database.kind]?.label ?? repoInfo.database.kind}</span>
                <button type="button" class="btn-outline ml-auto h-7 text-[12px]" id="f-repo-db" onclick={() => { addNewDb(); newDbKind(repoInfo.database.kind) }}>Add the database</button>
              {/if}
            </div>
          {/if}
          {#if !editing}{@render nameField()}{/if}
          {#if all}
          <FormGroup id="g-release" title="Release and labels" icon="play" sub="A command before each new image, labels for rollouts" set={srcSet('release')} help="app.release" bind:open={srcOpen.release}>
            <Field label="Release command" id="f-release" optional hint="Runs once for every new image before it is deployed (e.g. database migrations), with this app's variables and databases. If it fails, the running version stays.">
              <CommandInput id="f-release" bind:value={release} placeholder="bin/rails db:migrate" />
            </Field>
            <Field label="Labels" id="f-labels" optional hint="key=value, e.g. template=ghost or team=web. Rollouts pick apps by label. Up to {maxLabels}.">
              <TagInput id="f-labels" bind:values={labels} lower={false} max={maxLabels} mono placeholder="template=ghost" validate={(s) => labelError(s, labels)} />
            </Field>
          </FormGroup>
          {/if}
        </div>
      </section>

      <!-- Services -->
      <section id="sec-services" class="scroll-mt-20" aria-labelledby="h-svc">
        <div class="flex items-end justify-between gap-3">
          <div>
            <div>
              <h2 id="h-svc" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Services</h2>
              <HelpLink class="ml-1" key="app.services" />
            </div>
            <p class="mt-1 text-[13px] text-muted">Every service runs the same image with the same variables, e.g. web and worker.</p>
          </div>
          <button type="button" class="btn-outline shrink-0" onclick={() => { all = true; addService() }}><Icon name="plus" class="size-3.5" />Add service</button>
        </div>
        {#if err('services')}<p class="mt-2 text-[12px] text-bad" role="alert">{err('services')}</p>{/if}
        <div class="mt-4 space-y-4">
          {#each services as s, i (s.key)}
            <article class="card animate-rise overflow-hidden">
              <div class="flex items-center gap-3 px-5 py-3.5">
                <button type="button" class="flex min-w-0 flex-1 items-center gap-3 text-left" aria-expanded={s.open} onclick={() => (s.open = !s.open)}>
                  <span class="flex size-8 items-center justify-center rounded-lg border border-line bg-surface-2 {s.web ? 'text-accent' : 'text-info'}"><Icon name={s.tcp && s.web ? 'terminal' : s.web ? 'globe' : 'cpu'} /></span>
                  <span class="min-w-0">
                    <span class="block truncate text-[14.5px] font-semibold">{s.name || 'new service'}</span>
                    <span class="block text-[12px] text-faint">{s.web && s.tcp ? `${[portSet(s.tcp_port) ? `TCP :${s.tcp_port}` : '', portSet(s.udp_port) ? `UDP :${s.udp_port}` : ''].filter(Boolean).join(' + ')} → :${s.port}` : s.web ? `HTTP :${s.port}` : 'worker'} · {s.global ? 'every node' : `${s.count}×`} · {s.cpu} MHz · {s.memory_mb}{s.memmax.on && +s.memmax.mb > +s.memory_mb ? `–${s.memmax.mb}` : ''} MB{s.gpu.on ? ` · ${s.gpu.count} GPU` : ''}{s.volumes.length ? ` · ${s.volumes.length} volume` : ''}</span>
                  </span>
                  {#if tried && Object.keys(errors).some((k) => k.startsWith(`s${i}.`))}<span class="ml-1 size-1.5 rounded-full bg-bad"></span>{/if}
                  <span class="ml-auto text-faint transition-transform {s.open ? 'rotate-90' : ''}"><Icon name="chevron" /></span>
                </button>
                {#if services.length > 1}
                  <button type="button" class="btn-ghost size-8 px-0 hover:!text-bad" aria-label="Remove service {s.name}" onclick={() => services.splice(i, 1)}><Icon name="x" /></button>
                {/if}
              </div>
              {#if s.open}
                <div class="grid gap-5 border-t border-line p-5 sm:grid-cols-2">
                  {#if all}
                  <Field label="Service name" id="s{s.key}-name" error={err(`s${i}.name`)}>
                    <input id="s{s.key}-name" class="input mono" bind:value={s.name} maxlength="30" placeholder="web" aria-invalid={!!err(`s${i}.name`)} />
                  </Field>
                  {/if}
                  <div>
                    <p class="mb-1.5 text-[13px] font-medium">Type</p>
                    <div class="flex h-10 rounded-lg border border-line bg-surface p-0.5" role="radiogroup" aria-label="Service type">
                      {#each [[true, false, 'Web (HTTP)', 'globe'], [true, true, 'TCP / UDP', 'terminal'], [false, false, 'Worker', 'cpu']] as [w, t, l, ic]}
                        {@const on = s.web === w && (!w || s.tcp === t)}
                        <button type="button" role="radio" aria-checked={on} onclick={() => { s.web = w; s.tcp = t }}
                          class="inline-flex flex-1 items-center justify-center gap-1.5 rounded-md text-[13px] font-medium {on ? 'bg-surface-3 text-ink' : 'text-muted hover:text-ink'}"><Icon name={ic} class="size-3.5" />{l}</button>
                      {/each}
                    </div>
                  </div>
                  {#if s.web && s.tcp}
                    <Field label="Port" id="s{s.key}-port" error={err(`s${i}.port`)} hint="Where the service listens."><input id="s{s.key}-port" class="input mono" type="number" min="1" max="65535" bind:value={s.port} aria-invalid={!!err(`s${i}.port`)} /></Field>
                    <Field label="Public TCP port" id="s{s.key}-tcp" error={err(`s${i}.tcp`)} optional hint="Every edge node forwards it here, plain TCP. 10000–10999, one service per port in the cluster; auto takes a free one at save.">
                      <input id="s{s.key}-tcp" class="input mono" inputmode="numeric" bind:value={s.tcp_port} placeholder="none" aria-invalid={!!err(`s${i}.tcp`)} />
                    </Field>
                    <Field label="Public UDP port" id="s{s.key}-udp" error={err(`s${i}.udp`)} optional hint="UDP datagrams (DNS, game servers, WireGuard) from every edge node; not the TCP port's number. auto takes a free one.">
                      <input id="s{s.key}-udp" class="input mono" inputmode="numeric" bind:value={s.udp_port} placeholder="none" aria-invalid={!!err(`s${i}.udp`)} />
                    </Field>
                  {:else if s.web}
                    <Field label="Port" id="s{s.key}-port" error={err(`s${i}.port`)}><input id="s{s.key}-port" class="input mono" type="number" min="1" max="65535" bind:value={s.port} aria-invalid={!!err(`s${i}.port`)} /></Field>
                    {#if all && !s.hc.on}<Field label="Health check" id="s{s.key}-hp" hint="A path that returns 2xx once the service is ready. Other check types: Custom health check under Health and metrics."><input id="s{s.key}-hp" class="input mono" bind:value={s.health_path} placeholder="/" /></Field>{/if}
                    <div class="sm:col-span-2">
                      <Field label="Domains" id="s{s.key}-dom" optional hint={isAuto(s) ? `Names under the cluster's apps domain (${sys.info.apps_domain}) work at once: no DNS record, the edge gets the certificate. Add your own domain too, or instead.` : 'Enter or comma adds a domain. The edge (Caddy) handles HTTPS certificates.'}>
                        <TagInput id="s{s.key}-dom" bind:values={s.domains} placeholder="app.example.com" validate={domainError} mono />
                      </Field>
                    </div>
                  {/if}
                  {#if all}
                  <Field label="Instances" id={s.global ? `s${s.key}-global` : `s${s.key}-count`} error={err(`s${i}.count`)} hint={s.global ? 'One on every eligible node of its pool (log shippers, node exporters). No host access: it runs like any other service.' : oneOnly(s) ? storageOf(s) === 'shared' ? 'With volumes it runs one instance. For more: Allow several instances, under its volumes.' : 'With volumes it runs one instance, on the node holding the data.' : s.auto ? 'Only for the first deploy; then the autoscaler sets it.' : '2+ for high availability, 0 = paused.'}>
                    {#if !s.global}<Stepper id="s{s.key}-count" bind:value={s.count} min={0} max={oneOnly(s) ? 1 : 100} />{/if}
                    <label class="mt-1.5 flex items-center gap-2 text-[13px]"><input type="checkbox" id="s{s.key}-global" bind:checked={s.global} /> Run on every node</label>
                  </Field>
                  {/if}
                  <SizePresetPicker id="s{s.key}-size" presets={sizeInfo.presets} currency={sizeInfo.currency} cpu={s.cpu} mem={s.memory_mb} max={s.memmax.on ? s.memmax.mb : 0} onpick={(p) => pickSize(s, p)} label="Service size" />
                  {#if all}
                  <Field label="CPU" id="s{s.key}-cpu"><Stepper id="s{s.key}-cpu" bind:value={s.cpu} min={10} max={16000} step={100} suffix="MHz" /></Field>
                  <Field label="Memory" id="s{s.key}-mem" hint={s.memmax.on ? 'Reserved: what scheduling, quotas and costs count.' : ''}><Stepper id="s{s.key}-mem" bind:value={s.memory_mb} min={16} max={65536} step={128} suffix="MB" /></Field>
                  <div class="sm:col-span-2">
                    <Field label="Command" id="s{s.key}-cmd" optional hint={s.entrypoint.trim() ? 'The arguments of the entrypoint (the image\'s CMD is dropped).' : 'Empty = the image\'s CMD. The entrypoint stays.'}>
                      <CommandInput id="s{s.key}-cmd" bind:value={s.command} placeholder={s.web ? '' : 'bundle exec sidekiq'} />
                    </Field>
                  </div>
                  <div class="sm:col-span-2">
                    <Field label="Entrypoint" id="s{s.key}-ep" optional hint="Empty = the image's ENTRYPOINT. Set it when the image's entrypoint is the program itself, e.g. sh -c with the script as the command.">
                      <CommandInput id="s{s.key}-ep" bind:value={s.entrypoint} placeholder="sh -c" />
                    </Field>
                  </div>
                  <div class="grid gap-2.5 sm:col-span-2">
                    <p class="label">More settings</p>
                    {#if s.web}
                    <FormGroup {...gp(s, i, 'edge')} bind:open={s.grp.edge}>
                      <div class="sm:col-span-2">
                        <div class="mb-1.5 flex items-center justify-between">
                          <p class="text-[13px] font-medium">Extra ports <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                          <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-xpadd" onclick={() => s.xp.push({ key: ++seq, name: '', port: '', tcp: '', udp: '' })}><Icon name="plus" class="size-3" />Port</button>
                        </div>
                        {#each s.xp as p, j (p.key)}
                          <div class="mb-2 grid grid-cols-[minmax(0,1fr)_90px_90px_90px_auto] items-start gap-2">
                            <input class="input mono" bind:value={p.name} maxlength="20" placeholder="smtp" aria-label="Extra port name" aria-invalid={!!err(`s${i}.xp${j}`)} autocomplete="off" />
                            <input class="input mono" type="number" min="1" max="65535" bind:value={p.port} placeholder="1025" aria-label="Port in the container" title="Where the app listens" />
                            <input class="input mono" inputmode="numeric" bind:value={p.tcp} placeholder="TCP" aria-label="Public TCP port of {p.name || 'the extra port'}" title="Public TCP port at the edge: 10000–10999 or auto (empty = inside the cluster only)" />
                            <input class="input mono" inputmode="numeric" bind:value={p.udp} placeholder="UDP" aria-label="Public UDP port of {p.name || 'the extra port'}" title="Public UDP port at the edge: 10000–10999 or auto (empty = none)" />
                            <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove extra port" onclick={() => s.xp.splice(j, 1)}><Icon name="x" /></button>
                            {#if err(`s${i}.xp${j}`)}<p class="col-span-5 -mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.xp${j}`)}</p>{/if}
                          </div>
                        {:else}
                          <p class="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-faint">One port only. An app that also listens elsewhere (SMTP next to a web UI, an RTMP ingest) gets an extra port: other apps reach it as <span class="mono">{'${{'}app.{s.name || 'web'}--name.HOSTPORT{'}}'}</span>, and a public TCP or UDP port publishes it at the edge.</p>
                        {/each}
                        {#if err(`s${i}.xps`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.xps`)}</p>{/if}
                      </div>
                      {#if s.tcp}
                          <div class="sm:col-span-2">
                            <Field label="Allow only from" id="s{s.key}-tips" optional hint="IP addresses or CIDR ranges; the edge closes other connections. Empty = everyone.">
                              <TagInput id="s{s.key}-tips" bind:values={s.allow_ips} placeholder="203.0.113.0/24" validate={ipError} mono max={30} />
                            </Field>
                          </div>
                      {:else}
                        {#if !s.domains.length}
                          <p class="text-[12.5px] text-muted sm:col-span-2">These apply at the edge on the service's domains: add a domain first.</p>
                        {/if}
                          {#if s.domains.length}
                            <Field label="Path" id="s{s.key}-path" optional error={err(`s${i}.path`)} hint="Only this prefix of the domains, e.g. /api (and everything below it). Other services of this app or other apps of the project can share the domains at other paths; the longest prefix wins and a service without a path gets the rest.">
                              <input id="s{s.key}-path" class="input mono" bind:value={s.path} placeholder="/ (the whole domain)" aria-invalid={!!err(`s${i}.path`)} />
                            </Field>
                            <div class="flex items-end pb-2">
                              <label class="flex items-center gap-2 text-[12.5px]" class:opacity-50={!s.path.trim() || s.path.trim() === '/'}><input type="checkbox" bind:checked={s.strip} disabled={!s.path.trim() || s.path.trim() === '/'} /> Strip the prefix (the service gets <span class="mono">{(s.path.trim() || '/api')}/users</span> as <span class="mono">/users</span>)</label>
                            </div>
                          {/if}
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={!!(s.auth.length || s.allow_ips.length || s.redirect_from.length || s.rl.on || s.waf.mode || s.sso.on)}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Access <span class="text-[12px] font-normal text-faint">redirects, IP allowlist, rate limit, firewall, sign-in, basic auth</span></summary>
                            {#if err(`s${i}.access`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.access`)}</p>{/if}
                            <div class="mt-3 grid gap-4">
                              <Field label="Redirect from" id="s{s.key}-redir" optional hint={`These domains answer with a permanent redirect (308) to ${s.domains[0] ?? 'the first domain'}, path kept.`}>
                                <TagInput id="s{s.key}-redir" bind:values={s.redirect_from} placeholder="www.example.com" validate={domainError} mono max={10} />
                              </Field>
                              <Field label="Allow only from" id="s{s.key}-ips" optional hint="IP addresses or CIDR ranges; everyone else gets 403 at the edge. Empty = everyone. Behind a CDN, set the edge's TRUSTED_PROXIES.">
                                <TagInput id="s{s.key}-ips" bind:values={s.allow_ips} placeholder="203.0.113.0/24" validate={ipError} mono max={30} />
                              </Field>
                              <div>
                                <div class="flex items-start gap-3">
                                  <Toggle id="s{s.key}-rl" bind:checked={s.rl.on} label="Rate limit" />
                                  <div class="min-w-0">
                                    <label for="s{s.key}-rl" class="text-[13px] font-medium">Rate limit</label>
                                    <p class="mt-0.5 text-[12px] text-muted">Requests per client IP; over the limit the edge answers 429 with Retry-After. Each edge node counts on its own.</p>
                                  </div>
                                </div>
                                {#if s.rl.on}
                                  {#if err(`s${i}.rl`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.rl`)}</p>{/if}
                                  <div class="mt-3 grid gap-4 sm:grid-cols-[10rem_10rem_minmax(0,1fr)]">
                                    <Field label="Requests" id="s{s.key}-rln"><Stepper id="s{s.key}-rln" bind:value={s.rl.requests} min={1} max={1000000} step={10} /></Field>
                                    <Field label="Per" id="s{s.key}-rlw">
                                      <select id="s{s.key}-rlw" class="input" bind:value={s.rl.per}>
                                        {#each [...new Set(['1s', '10s', '1m', '10m', '1h', s.rl.per])] as v (v)}<option value={v}>{{ '1s': 'second', '10s': '10 seconds', '1m': 'minute', '10m': '10 minutes', '1h': 'hour' }[v] ?? v}</option>{/each}
                                      </select>
                                    </Field>
                                    <Field label="Only paths" id="s{s.key}-rlp" optional hint="Empty = every path. E.g. /api/*, /login.">
                                      <TagInput id="s{s.key}-rlp" bind:values={s.rl.paths} placeholder="/api/*" mono max={10} validate={(p) => (/^(\*|\/)[A-Za-z0-9._~!$&'()+,;=:@%/*-]{0,199}$/.test(p) && !p.replace(/^\*|\*$/g, '').includes('*') ? '' : 'A path like /api/* or /login.')} />
                                    </Field>
                                  </div>
                                {/if}
                              </div>
                              <div>
                                <p class="text-[13px] font-medium">Web application firewall <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                                <p class="mt-0.5 text-[12px] text-muted">The OWASP Core Rule Set at the edge. Start with <b>Detect</b>, look at the matches on the Edge page, exclude rules that misfire, then switch to <b>Block</b> (403).</p>
                                <div class="mt-3 grid gap-4 sm:grid-cols-[10rem_10rem_minmax(0,1fr)]">
                                  <Field label="Mode" id="s{s.key}-waf">
                                    <select id="s{s.key}-waf" class="input" bind:value={s.waf.mode}>
                                      <option value="">Off</option><option value="detect">Detect (log only)</option><option value="block">Block</option>
                                    </select>
                                  </Field>
                                  {#if s.waf.mode}
                                    <Field label="Paranoia level" id="s{s.key}-wafp" hint="Higher catches more and misfires more.">
                                      <select id="s{s.key}-wafp" class="input" bind:value={s.waf.paranoia}>
                                        {#each [1, 2, 3, 4] as v (v)}<option value={v}>{v}{v === 1 ? ' (default)' : ''}</option>{/each}
                                      </select>
                                    </Field>
                                    <Field label="Exclude rules" id="s{s.key}-wafx" optional hint="Rule IDs that misfire for this app, e.g. 942100.">
                                      <TagInput id="s{s.key}-wafx" bind:values={s.waf.exclude} placeholder="942100" mono max={100} validate={(v) => (/^[1-9][0-9]{0,6}$/.test(v) ? '' : 'A rule ID, e.g. 942100.')} />
                                    </Field>
                                  {/if}
                                </div>
                              </div>
                              <div>
                                <div class="flex items-start gap-3">
                                  <Toggle id="s{s.key}-sso" bind:checked={s.sso.on} label="Sign in with flotila" />
                                  <div class="min-w-0">
                                    <label for="s{s.key}-sso" class="text-[13px] font-medium">Sign in with flotila</label>
                                    <p class="mt-0.5 text-[12px] text-muted">Only flotila users who can see this project get through the edge (with your sign-in method, 2FA and SSO). The app gets the user in the <span class="mono">X-Flotila-User</span> header.</p>
                                  </div>
                                </div>
                                {#if s.sso.on}
                                  <div class="mt-3 grid gap-4 sm:grid-cols-2">
                                    <Field label="Only teams" id="s{s.key}-ssot" optional hint="Empty with no users = everyone in the project.">
                                      <TagInput id="s{s.key}-ssot" bind:values={s.sso.teams} placeholder="ops" mono max={50} validate={(v) => (/^[a-z][a-z0-9-]{1,30}$/.test(v) ? '' : 'A team name: lowercase letters, digits, -.')} />
                                    </Field>
                                    <Field label="Only users" id="s{s.key}-ssou" optional hint="Admins always get through.">
                                      <TagInput id="s{s.key}-ssou" bind:values={s.sso.users} placeholder="ann" mono max={50} validate={(v) => (/^[a-z][a-z0-9-]{1,30}$/.test(v) ? '' : 'A user name: lowercase letters, digits, -.')} />
                                    </Field>
                                  </div>
                                {/if}
                              </div>
                              <div>
                                <div class="mb-1.5 flex items-center justify-between">
                                  <p class="text-[13px] font-medium">Basic auth <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                                  <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-authadd" onclick={() => s.auth.push({ key: ++seq, user: '', password: '', hash: '' })}><Icon name="plus" class="size-3" />User</button>
                                </div>
                                {#each s.auth as u, j (u.key)}
                                  <div class="mb-2 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-start gap-2">
                                    <input class="input mono" bind:value={u.user} placeholder="user" aria-label="User" autocomplete="off" aria-invalid={!!err(`s${i}.a${j}`)} />
                                    <input class="input" type="password" bind:value={u.password} placeholder={u.hash ? 'unchanged' : 'password'} aria-label="Password for {u.user || 'the user'}" autocomplete="new-password" />
                                    <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove user {u.user}" onclick={() => s.auth.splice(j, 1)}><Icon name="x" /></button>
                                    {#if err(`s${i}.a${j}`)}<p class="col-span-3 -mt-1 text-[12px] text-bad">{err(`s${i}.a${j}`)}</p>{/if}
                                  </div>
                                {:else}
                                  <p class="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-faint">No password: anyone who can reach the domain can open it.</p>
                                {/each}
                              </div>
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={!!(s.maint.on || pageCodes.some((c) => s.pages[c]))}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Maintenance & error pages <span class="text-[12px] font-normal text-faint">what the edge shows instead of the app</span>{#if s.maint.on}<span class="ml-2 rounded-full bg-warn/15 px-2 py-0.5 text-[11px] font-medium text-warn">maintenance on</span>{/if}</summary>
                            {#if err(`s${i}.pages`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.pages`)}</p>{/if}
                            <div class="mt-3 grid gap-4">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-maint" bind:checked={s.maint.on} label="Maintenance" />
                                <div>
                                  <label for="s{s.key}-maint" class="text-[13.5px] font-medium">Maintenance</label>
                                  <p class="mt-0.5 text-[12.5px] text-muted">The edge answers every request with a maintenance page (503) and does not proxy to the app. Instances keep running; switching it does not restart them.</p>
                                </div>
                              </div>
                              <Field label="Message" id="s{s.key}-mmsg" optional hint="Plain text, up to 300 characters. Empty: a generic message.">
                                <textarea id="s{s.key}-mmsg" class="input min-h-16 py-2" rows="2" maxlength="300" bind:value={s.maint.message} placeholder="We are doing some maintenance. Please try again in a few minutes."></textarea>
                              </Field>
                              <Field label="Still let through" id="s{s.key}-mips" optional hint="IP addresses or CIDR ranges that reach the app during maintenance (your office, to check it).">
                                <TagInput id="s{s.key}-mips" bind:values={s.maint.allow_ips} placeholder="203.0.113.0/24" validate={ipError} mono max={30} />
                              </Field>
                              <div>
                                <p class="mb-1.5 text-[13px] font-medium">Error pages <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                                <p class="mb-2 text-[12.5px] text-muted">A message on the edge's own page when it cannot get an answer from the app; empty keeps the default. Errors the app returns itself pass through unchanged.</p>
                                <div class="grid gap-2">
                                  {#each pageCodes as c (c)}
                                    <div class="grid grid-cols-[3.5rem_minmax(0,1fr)] items-center gap-2">
                                      <label for="s{s.key}-p{c}" class="mono text-[12.5px] text-muted" title={pageHint[c]}>{c}</label>
                                      <input id="s{s.key}-p{c}" class="input" maxlength="300" bind:value={s.pages[c]} placeholder={pageHint[c]} />
                                    </div>
                                  {/each}
                                </div>
                              </div>
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={!!(s.hdr.set.length || s.hdr.remove.length || s.hdr.sec.on)}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Response headers <span class="text-[12px] font-normal text-faint">set or remove headers at the edge, security preset</span></summary>
                            {#if err(`s${i}.hdr`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.hdr`)}</p>{/if}
                            <div class="mt-3 grid gap-4">
                              <div>
                                <div class="flex items-start gap-3">
                                  <Toggle id="s{s.key}-hsec" bind:checked={s.hdr.sec.on} label="Security headers" />
                                  <div class="min-w-0">
                                    <label for="s{s.key}-hsec" class="text-[13px] font-medium">Security headers</label>
                                    <p class="mt-0.5 text-[12px] text-muted"><span class="mono">Strict-Transport-Security</span>, <span class="mono">X-Content-Type-Options: nosniff</span>, <span class="mono">Referrer-Policy</span> and <span class="mono">X-Frame-Options</span>, each only when the app does not send it. Headers set below win.</p>
                                  </div>
                                </div>
                                {#if s.hdr.sec.on}
                                  <div class="mt-3 grid gap-4 sm:grid-cols-3">
                                    <Field label="HSTS max-age" id="s{s.key}-hsts" hint="Seconds; 31536000 = a year.">
                                      <input id="s{s.key}-hsts" class="input mono" type="number" min="1" max="63072000" bind:value={s.hdr.sec.hsts} />
                                    </Field>
                                    <Field label="Frame options" id="s{s.key}-hfo">
                                      <select id="s{s.key}-hfo" class="input" bind:value={s.hdr.sec.frame}><option value="SAMEORIGIN">SAMEORIGIN</option><option value="DENY">DENY</option></select>
                                    </Field>
                                    <Field label="Referrer policy" id="s{s.key}-hrp">
                                      <select id="s{s.key}-hrp" class="input" bind:value={s.hdr.sec.ref}>
                                        {#each referrerPolicies as v (v)}<option value={v}>{v}</option>{/each}
                                      </select>
                                    </Field>
                                    <label class="flex items-center gap-2 text-[12.5px] sm:col-span-3"><input type="checkbox" bind:checked={s.hdr.sec.sub} /> HSTS for subdomains too (<span class="mono">includeSubDomains</span>)</label>
                                  </div>
                                {/if}
                              </div>
                              <div>
                                <div class="mb-1.5 flex items-center justify-between">
                                  <p class="text-[13px] font-medium">Set <span class="text-[11.5px] font-normal text-faint">replaces the app's own value</span></p>
                                  <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-hdradd" onclick={() => s.hdr.set.push({ key: ++seq, name: '', value: '' })}><Icon name="plus" class="size-3" />Header</button>
                                </div>
                                {#each s.hdr.set as x, j (x.key)}
                                  <div class="mb-2 grid grid-cols-[minmax(0,14rem)_minmax(0,1fr)_auto] items-start gap-2">
                                    <input class="input mono" bind:value={x.name} placeholder="Cache-Control" aria-label="Header name" autocomplete="off" aria-invalid={!!err(`s${i}.h${j}`)} />
                                    <input class="input mono" bind:value={x.value} placeholder="public, max-age=3600" aria-label="Value of {x.name || 'the header'}" autocomplete="off" maxlength="400" />
                                    <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove header {x.name}" onclick={() => s.hdr.set.splice(j, 1)}><Icon name="x" /></button>
                                    {#if err(`s${i}.h${j}`)}<p class="col-span-3 -mt-1 text-[12px] text-bad">{err(`s${i}.h${j}`)}</p>{/if}
                                  </div>
                                {/each}
                              </div>
                              <Field label="Remove" id="s{s.key}-hrm" optional hint="Headers dropped from every response, e.g. Server, X-Powered-By.">
                                <TagInput id="s{s.key}-hrm" bind:values={s.hdr.remove} placeholder="X-Powered-By" mono max={20} validate={(v) => (!hdrNameRe.test(v) ? 'Letters, digits and dashes.' : hdrFixed.includes(v.toLowerCase()) || v.toLowerCase().startsWith('x-flotila-') ? 'This header cannot be changed at the edge.' : '')} />
                              </Field>
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={s.cors.on}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">CORS <span class="text-[12px] font-normal text-faint">cross-origin requests answered at the edge</span></summary>
                            {#if err(`s${i}.cors`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.cors`)}</p>{/if}
                            <div class="mt-3 grid gap-4">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-cors" bind:checked={s.cors.on} label="CORS" />
                                <div class="min-w-0">
                                  <label for="s{s.key}-cors" class="text-[13px] font-medium">Allow cross-origin requests</label>
                                  <p class="mt-0.5 text-[12px] text-muted">The edge answers preflight <span class="mono">OPTIONS</span> requests itself (they never reach the app) and adds <span class="mono">Access-Control-Allow-Origin</span> for an allowed origin, replacing the app's own CORS headers. Responses vary by <span class="mono">Origin</span>.</p>
                                </div>
                              </div>
                              {#if s.cors.on}
                                <Field label="Allowed origins" id="s{s.key}-corso" hint="https://app.example.com, https://*.example.com (one label), http://localhost:3000, or * for any origin.">
                                  <TagInput id="s{s.key}-corso" bind:values={s.cors.origins} placeholder="https://app.example.com" mono max={20}
                                    validate={(v) => { const o = v.trim().toLowerCase().replace(/\/+$/, ''); return o === '*' || corsOriginRe.test(o) ? '' : 'A scheme and host, like https://app.example.com (no path).' }} />
                                </Field>
                                <div class="grid gap-4 sm:grid-cols-2">
                                  <Field label="Methods" id="s{s.key}-corsm" optional hint="Default: {corsDefaultMethods.join(', ')}.">
                                    <TagInput id="s{s.key}-corsm" bind:values={s.cors.methods} placeholder="GET" mono max={10} validate={(v) => (/^[A-Za-z]{1,20}$/.test(v.trim()) ? '' : 'A method name, like GET.')} />
                                  </Field>
                                  <Field label="Request headers" id="s{s.key}-corsh" optional hint="Headers a request may send; default: whatever the browser asks for.">
                                    <TagInput id="s{s.key}-corsh" bind:values={s.cors.headers} placeholder="Content-Type" mono max={20} validate={(v) => (hdrNameRe.test(v.trim()) ? '' : 'Letters, digits and dashes.')} />
                                  </Field>
                                  <Field label="Exposed headers" id="s{s.key}-corse" optional hint="Response headers scripts may read.">
                                    <TagInput id="s{s.key}-corse" bind:values={s.cors.expose} placeholder="X-Request-Id" mono max={20} validate={(v) => (hdrNameRe.test(v.trim()) ? '' : 'Letters, digits and dashes.')} />
                                  </Field>
                                  <Field label="Preflight max age" id="s{s.key}-corsa" hint="Seconds a browser caches the answer (at most 86400).">
                                    <input id="s{s.key}-corsa" class="input mono" type="number" min="1" max="86400" bind:value={s.cors.max_age} />
                                  </Field>
                                </div>
                                <label class="flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={s.cors.credentials} /> Allow credentials (cookies, <span class="mono">Authorization</span>); not with <span class="mono">*</span></label>
                              {/if}
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={s.lim.on}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Limits and timeouts <span class="text-[12px] font-normal text-faint">request body size and proxy timeouts at the edge</span></summary>
                            {#if err(`s${i}.lim`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.lim`)}</p>{/if}
                            <div class="mt-3 grid gap-3">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-lim" bind:checked={s.lim.on} label="Limits" />
                                <div>
                                  <label for="s{s.key}-lim" class="text-[13px] font-medium">Limit request bodies and proxy timeouts</label>
                                  <p class="mt-0.5 text-[12px] text-muted">A larger body is answered <span class="mono">413</span> by the edge. Timeouts are waits between reads or writes, not for a whole request; empty keeps the edge's default (1s to connect, no read or write timeout).</p>
                                </div>
                              </div>
                              {#if s.lim.on}
                                <div class="grid gap-3 sm:grid-cols-2">
                                  <Field label="Max request body" id="s{s.key}-limb" optional hint="10MB, 512KiB, 1GB (1KiB to 10GiB).">
                                    <input id="s{s.key}-limb" class="input mono" bind:value={s.lim.max_body} placeholder="10MB" />
                                  </Field>
                                  <Field label="Connect timeout" id="s{s.key}-limd" optional hint="Before trying another instance (100ms to 1m, default 1s).">
                                    <input id="s{s.key}-limd" class="input mono" bind:value={s.lim.dial} placeholder="1s" />
                                  </Field>
                                  <Field label="Read timeout" id="s{s.key}-limr" optional hint="Longest wait for the app's response or its next part (1s to 24h); a response not started by then is a 504.">
                                    <input id="s{s.key}-limr" class="input mono" bind:value={s.lim.read} placeholder="60s" />
                                  </Field>
                                  <Field label="Write timeout" id="s{s.key}-limw" optional hint="Longest wait to send the next part of the request to the app (1s to 24h).">
                                    <input id="s{s.key}-limw" class="input mono" bind:value={s.lim.write} placeholder="60s" />
                                  </Field>
                                </div>
                              {/if}
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={s.cache.on}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">HTTP cache <span class="text-[12px] font-normal text-faint">responses kept at the edge</span> <HelpLink class="ml-1" key="svc.cache" /></summary>
                            {#if err(`s${i}.cache`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.cache`)}</p>{/if}
                            <div class="mt-3 grid gap-3">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-cache" bind:checked={s.cache.on} label="HTTP cache" />
                                <div>
                                  <label for="s{s.key}-cache" class="text-[13px] font-medium">Cache responses at the edge</label>
                                  <p class="mt-0.5 text-[12px] text-muted">GET and HEAD requests without cookies or credentials. The app's <span class="mono">Cache-Control</span> decides (never <span class="mono">no-store</span>, <span class="mono">private</span> or responses with <span class="mono">Set-Cookie</span>); up to 1 MiB a response. Every deploy starts with an empty cache. Responses say <span class="mono">X-Flotila-Cache: HIT</span>, <span class="mono">MISS</span> or <span class="mono">BYPASS</span>.</p>
                                </div>
                              </div>
                              {#if s.cache.on}
                                <div class="grid gap-3 sm:grid-cols-2">
                                  <Field label="Default TTL" id="s{s.key}-cachet" optional hint="For responses that set no max-age or Expires (1s to 7d, default 5m).">
                                    <input id="s{s.key}-cachet" class="input mono" bind:value={s.cache.ttl} placeholder="5m" />
                                  </Field>
                                  <Field label="Never cache" id="s{s.key}-cachex" optional hint="Paths like /api/*, /login, *.json. Exclude downloads and streams: the edge holds a response in memory while it caches it.">
                                    <TagInput id="s{s.key}-cachex" bind:values={s.cache.exclude} placeholder="/api/*" mono max={10} validate={(p) => (/^(\*|\/)[A-Za-z0-9._~!$&'()+,;=:@%/*-]{0,199}$/.test(p) && !p.replace(/^\*|\*$/g, '').includes('*') ? '' : 'A path like /api/* or /login.')} />
                                  </Field>
                                </div>
                              {/if}
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={s.geo.on}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Countries <span class="text-[12px] font-normal text-faint">serve or refuse clients by country at the edge</span></summary>
                            {#if err(`s${i}.geo`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.geo`)}</p>{/if}
                            <div class="mt-3 grid gap-3">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-geo" bind:checked={s.geo.on} label="Country rules" />
                                <div>
                                  <label for="s{s.key}-geo" class="text-[13px] font-medium">Limit by the client's country</label>
                                  <p class="mt-0.5 text-[12px] text-muted">Other clients get <span class="mono">403</span>. The country comes from the client's IP in the edge's country database, which an admin sets on the Edge page; addresses the database does not know are refused by an allow list.</p>
                                </div>
                              </div>
                              {#if s.geo.on}
                                <fieldset class="grid gap-2">
                                  <legend class="label mb-1">Rule</legend>
                                  <label class="flex items-start gap-2 text-[12.5px]"><input type="radio" class="mt-0.5" bind:group={s.geo.mode} value="allow" /><span><span class="font-medium">Allow only</span> <span class="text-muted">: serve these countries, refuse the rest.</span></span></label>
                                  <label class="flex items-start gap-2 text-[12.5px]"><input type="radio" class="mt-0.5" bind:group={s.geo.mode} value="deny" /><span><span class="font-medium">Deny</span> <span class="text-muted">: refuse these countries, serve the rest.</span></span></label>
                                </fieldset>
                                <Field label="Country codes" id="s{s.key}-geoc" hint="ISO 3166-1 alpha-2, separated by spaces: DE AT CH.">
                                  <input id="s{s.key}-geoc" class="input mono" bind:value={s.geo.codes} placeholder="DE AT CH" autocomplete="off" />
                                </Field>
                              {/if}
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={s.mtls.on}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Client certificates <span class="text-[12px] font-normal text-faint">mutual TLS at the edge</span></summary>
                            {#if err(`s${i}.mtls`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.mtls`)}</p>{/if}
                            <div class="mt-3 grid gap-3">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-mtls" bind:checked={s.mtls.on} label="Client certificates" />
                                <div>
                                  <label for="s{s.key}-mtls" class="text-[13px] font-medium">Ask clients for a certificate from your CA</label>
                                  <p class="mt-0.5 text-[12px] text-muted">The edge verifies it in the TLS handshake and passes the verified one to the app as <span class="mono">X-Client-Cert-Subject</span>, <span class="mono">X-Client-Cert-Issuer</span> and <span class="mono">X-Client-Cert-Fingerprint</span>; whatever a client sends under these names is removed. It applies to whole domains: every service on a domain needs the same setting.</p>
                                </div>
                              </div>
                              {#if s.mtls.on}
                                <fieldset class="grid gap-2">
                                  <legend class="label mb-1">Mode</legend>
                                  <label class="flex items-start gap-2 text-[12.5px]"><input type="radio" class="mt-0.5" bind:group={s.mtls.mode} value="require" /><span><span class="font-medium">Require</span> <span class="text-muted">: no connection without a certificate your CA issued.</span></span></label>
                                  <label class="flex items-start gap-2 text-[12.5px]"><input type="radio" class="mt-0.5" bind:group={s.mtls.mode} value="verify_if_given" /><span><span class="font-medium">Verify if given</span> <span class="text-muted">: a certificate is verified when sent, but requests without one reach the app too.</span></span></label>
                                </fieldset>
                                {#if s.mtls.mode === 'verify_if_given'}
                                  <p class="flex items-start gap-1.5 rounded-md bg-warn/10 px-3 py-2 text-[12px] text-warn" role="note"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />The app must check <span class="mono">X-Client-Cert-Subject</span> itself: a request without a certificate arrives without it.</p>
                                {/if}
                                <div>
                                  <div class="mb-1 flex items-center gap-2">
                                    <label class="label" for="s{s.key}-mtlsca">CA certificates (PEM)</label>
                                    <label class="btn-ghost ml-auto h-7 cursor-pointer text-[12px]"><Icon name="upload" class="size-3.5" />Choose file
                                      <input type="file" accept=".pem,.crt,.cer,text/plain" class="sr-only" onchange={async (ev) => { const f = ev.currentTarget.files?.[0]; if (f) { s.mtls.ca = f.size > 32768 ? s.mtls.ca : await f.text(); if (f.size > 32768) toast(`${f.name} is over 32 KiB`, 'bad') } ev.currentTarget.value = '' }} /></label>
                                  </div>
                                  <textarea id="s{s.key}-mtlsca" bind:value={s.mtls.ca} spellcheck="false" autocomplete="off" aria-invalid={!!err(`s${i}.mtls`)}
                                    placeholder={'-----BEGIN CERTIFICATE-----\n(the CA that issues your client certificates)\n-----END CERTIFICATE-----'}
                                    class="input mono h-32 resize-y py-2 text-[12px] leading-snug"></textarea>
                                  <p class="mt-1 text-[12px] text-faint">1 to 10 CA certificates, no keys. Several CAs: paste them one after another; rotate by adding the new CA before the old one expires.</p>
                                </div>
                                {#if cas?.[s.name]?.length}
                                  <ul class="grid gap-1 text-[12px] text-muted" aria-label="Saved CA certificates">
                                    {#each cas[s.name] as c (c.fingerprint)}
                                      <li class="flex flex-wrap items-center gap-x-2"><Icon name="lock" class="size-3.5 text-faint" /><span class="mono truncate" title={c.subject}>{c.subject}</span>
                                        <span class:text-warn={c.days_left < 14} title={new Date(c.not_after).toLocaleString()}>{c.days_left < 0 ? 'expired' : `until ${new Date(c.not_after).toLocaleDateString()}`}</span>
                                        <span class="mono text-faint" title="SHA-256 {c.fingerprint}">{c.fingerprint.slice(0, 16)}</span></li>
                                    {/each}
                                  </ul>
                                {/if}
                              {/if}
                            </div>
                          </details>
                          <details class="rounded-lg border border-line px-4 py-3 sm:col-span-2" open={!!(s.redirs.length || s.rewrites.length)}>
                            <summary class="cursor-pointer text-[13.5px] font-medium">Redirects and rewrites <span class="text-[12px] font-normal text-faint">path rules at the edge</span></summary>
                            {#if err(`s${i}.rules`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.rules`)}</p>{/if}
                            <p class="mt-2 text-[12px] text-muted">Paths as the visitor sends them{s.path.trim() ? `, starting with ${s.path.trim()}` : ''}, matched without regard to case; a prefix ends in <span class="mono">*</span> and <span class="mono">{'{path}'}</span> in the target is what it matched. They run after the access rules: redirects first (the first match answers), then the rewrites in order, then the request goes to the app.</p>
                            <div class="mt-3 grid gap-4">
                              <div>
                                <div class="mb-1.5 flex items-center justify-between">
                                  <p class="text-[13px] font-medium">Redirects <span class="text-[11.5px] font-normal text-faint">answered by the edge</span></p>
                                  <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-rdadd" onclick={() => s.redirs.push({ key: ++seq, from: '', to: '', code: 301 })}><Icon name="plus" class="size-3" />Redirect</button>
                                </div>
                                {#each s.redirs as r, j (r.key)}
                                  <div class="mb-2 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_6rem_auto] items-start gap-2">
                                    <input class="input mono" bind:value={r.from} placeholder="/blog/*" aria-label="Redirect from" autocomplete="off" maxlength="200" aria-invalid={!!err(`s${i}.rd${j}`)} />
                                    <input class="input mono" bind:value={r.to} placeholder="https://blog.example.com/{'{path}'}" aria-label="Redirect to" autocomplete="off" maxlength="300" />
                                    <select class="input" bind:value={r.code} aria-label="Status code">{#each redirCodes as c (c)}<option value={c}>{c}</option>{/each}</select>
                                    <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove redirect {r.from}" onclick={() => s.redirs.splice(j, 1)}><Icon name="x" /></button>
                                    {#if err(`s${i}.rd${j}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(`s${i}.rd${j}`)}</p>{/if}
                                  </div>
                                {/each}
                              </div>
                              <div>
                                <div class="mb-1.5 flex items-center justify-between">
                                  <p class="text-[13px] font-medium">Rewrites <span class="text-[11.5px] font-normal text-faint">the app gets another path, the query stays</span></p>
                                  <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => s.rewrites.push({ key: ++seq, from: '', to: '' })}><Icon name="plus" class="size-3" />Rewrite</button>
                                </div>
                                {#each s.rewrites as r, j (r.key)}
                                  <div class="mb-2 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-start gap-2">
                                    <input class="input mono" bind:value={r.from} placeholder="/v1/*" aria-label="Rewrite from" autocomplete="off" maxlength="200" aria-invalid={!!err(`s${i}.rw${j}`)} />
                                    <input class="input mono" bind:value={r.to} placeholder="/api/v1/{'{path}'}" aria-label="Rewrite to" autocomplete="off" maxlength="300" />
                                    <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove rewrite {r.from}" onclick={() => s.rewrites.splice(j, 1)}><Icon name="x" /></button>
                                    {#if err(`s${i}.rw${j}`)}<p class="col-span-3 -mt-1 text-[12px] text-bad">{err(`s${i}.rw${j}`)}</p>{/if}
                                  </div>
                                {/each}
                              </div>
                            </div>
                          </details>
                          <div class="rounded-lg border border-line px-4 py-3 sm:col-span-2">
                            <div class="flex items-start justify-between gap-4">
                              <div>
                                <p class="text-[13.5px] font-medium">Sleep when idle</p>
                                <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">With no requests at the edge for this long, the service scales to 0. The first request to one of its domains wakes it: the visitor sees a "waking up" page for the few seconds it takes to start. For previews and rarely used apps; needs the app autoscaling component (the edge's request metrics).</p>
                              </div>
                              <Toggle id="s{s.key}-sleep" bind:checked={s.sleep.on} label="Sleep when idle" />
                            </div>
                            {#if s.sleep.on}
                              <div class="mt-3 max-w-xs">
                                <Field label="Sleep after" id="s{s.key}-sleepa" error={err(`s${i}.sleep`)}>
                                  <select id="s{s.key}-sleepa" class="input" bind:value={s.sleep.after}>
                                    {#each [...new Set(['15m', '30m', '1h', '2h', '6h', '24h', s.sleep.after])] as v (v)}<option value={v}>{v.replace(/m$/, ' minutes').replace(/h$/, ' hours').replace(/^1 hours$/, '1 hour')}</option>{/each}
                                  </select>
                                </Field>
                              </div>
                            {/if}
                          </div>
                      {/if}
                    </FormGroup>
                    {/if}
                    {#if !oneOnly(s)}
                    <FormGroup {...gp(s, i, 'scaling')} bind:open={s.grp.scaling}>
                      <div class="rounded-lg border border-line px-4 py-3 sm:col-span-2">
                        <div class="flex items-start gap-3">
                          <Toggle id="s{s.key}-auto" bind:checked={s.auto} label="Autoscale" />
                          <div>
                            <label for="s{s.key}-auto" class="text-[13.5px] font-medium">Autoscale</label>
                            <p class="mt-0.5 text-[12.5px] text-muted">The Nomad Autoscaler keeps the instances between a minimum and a maximum, adding them when the average per instance goes above a target and removing them when it falls below. With several targets the busiest one wins.</p>
                          </div>
                        </div>
                        {#if s.auto}
                          {#if err(`s${i}.auto`)}<p class="mt-3 text-[12px] text-bad" role="alert">{err(`s${i}.auto`)}</p>{/if}
                          <div class="mt-4 grid gap-4 sm:grid-cols-3">
                            <Field label="Minimum" id="s{s.key}-amin"><Stepper id="s{s.key}-amin" bind:value={s.as.min} min={1} max={100} /></Field>
                            <Field label="Maximum" id="s{s.key}-amax"><Stepper id="s{s.key}-amax" bind:value={s.as.max} min={+s.as.min || 1} max={100} /></Field>
                            <Field label="Cooldown" id="s{s.key}-acool" hint="Wait at least this long between two changes of the count."><Stepper id="s{s.key}-acool" bind:value={s.as.cooldown} min={30} max={86400} step={30} suffix="s" /></Field>
                            <Field label="CPU target" id="s{s.key}-acpu" hint="Average per instance, in % of its reserved CPU; above it adds instances. 0 = off."><Stepper id="s{s.key}-acpu" bind:value={s.as.cpu} min={0} max={100} step={5} suffix="%" /></Field>
                            <Field label="Memory target" id="s{s.key}-amem" hint="Average per instance, in % of its reserved memory. 0 = off."><Stepper id="s{s.key}-amem" bind:value={s.as.mem} min={0} max={100} step={5} suffix="%" /></Field>
                            {#if s.web && !s.tcp}
                              <Field label="Requests per second" id="s{s.key}-arps" hint={s.domains.length ? 'Average per instance, counted at the edge. 0 = off.' : 'Needs a domain: counted at the edge.'}>
                                <Stepper id="s{s.key}-arps" bind:value={s.as.rps} min={0} max={100000} step={5} suffix="/s" disabled={!s.domains.length} />
                              </Field>
                            {/if}
                          </div>
                          <ScaleMetricFields bind:m={s.as.metric} id="s{s.key}" metricServices={services.filter((x) => x.mx.on).map((x) => x.name)} {queueDbs} error={err(`s${i}.am`)} />
                        {/if}
                      </div>
                      <div class="rounded-lg border border-line px-4 py-3 sm:col-span-2">
                        <div class="flex items-start justify-between gap-3">
                          <div>
                            <p class="text-[13.5px] font-medium">Schedule<HelpLink key="svc.schedule" class="-my-1 ml-0.5" /></p>
                            <p class="mt-0.5 text-[12.5px] text-muted">{s.auto ? 'Change the minimum and maximum at set times' : 'Change the instance count at set times'}, e.g. none at night and on weekends. The entry whose time passed last is in force; deploys keep it.</p>
                          </div>
                          <button type="button" class="btn-ghost h-7 shrink-0 text-[12px]" id="s{s.key}-schadd" onclick={() => s.sched.push({ key: ++seq, cron: s.sched.length ? '0 7 * * 1-5' : '0 20 * * 1-5', off: !s.sched.length, count: Math.max(+s.count, 1), min: +s.as.min || 1, max: +s.as.max || 2 })}><Icon name="plus" class="size-3" />Entry</button>
                        </div>
                        {#if s.sched.length}
                          <div class="mt-3 grid gap-2">
                            {#each s.sched as en, j (en.key)}
                              <div class="flex flex-wrap items-center gap-2">
                                <input class="input mono w-40" bind:value={en.cron} placeholder="0 20 * * 1-5" aria-label="Cron" aria-invalid={!!err(`s${i}.sc${j}`)} autocomplete="off" />
                                <label class="flex items-center gap-1.5 text-[12.5px] text-muted"><input type="checkbox" bind:checked={en.off} />None</label>
                                {#if !en.off}
                                  {#if s.auto}
                                    <div class="w-32"><Stepper id="s{s.key}-sc{j}-min" bind:value={en.min} min={1} max={100} /></div><span class="text-[12px] text-faint">to</span>
                                    <div class="w-32"><Stepper id="s{s.key}-sc{j}-max" bind:value={en.max} min={+en.min || 1} max={100} /></div>
                                  {:else}
                                    <div class="w-32"><Stepper id="s{s.key}-sc{j}-n" bind:value={en.count} min={0} max={100} /></div><span class="text-[12px] text-faint">instances</span>
                                  {/if}
                                {/if}
                                <button type="button" class="btn-ghost ml-auto size-7 px-0 text-faint hover:text-bad" aria-label="Remove entry" onclick={() => s.sched.splice(j, 1)}><Icon name="x" class="size-3.5" /></button>
                                {#if err(`s${i}.sc${j}`)}<p class="w-full text-[12px] text-bad">{err(`s${i}.sc${j}`)}</p>{/if}
                              </div>
                            {/each}
                            <div class="mt-1 max-w-72">
                              <Field label="Time zone" id="s{s.key}-sctz" optional hint="IANA name; empty = UTC.">
                                <input id="s{s.key}-sctz" class="input mono" bind:value={s.sched_tz} placeholder="Europe/Bratislava" autocomplete="off" />
                              </Field>
                            </div>
                          </div>
                        {/if}
                      </div>
                    </FormGroup>
                    {/if}
                    <FormGroup {...gp(s, i, 'deploy')} bind:open={s.grp.deploy}>
                    {#if s.web && !s.tcp}
                        <Field label="Start timeout" id="s{s.key}-st" hint="How long an instance may take to pass its check (image pull included). A first deploy gets at least 10 minutes.">
                          <select id="s{s.key}-st" class="input" bind:value={s.start_timeout}>
                            <option value="">3 minutes (default)</option>
                            {#each ['5m', '10m', '15m', '20m', '30m'].concat(s.start_timeout && !['5m', '10m', '15m', '20m', '30m'].includes(s.start_timeout) ? [s.start_timeout] : []) as v (v)}<option value={v}>{v.endsWith('m') ? `${parseInt(v)} minutes` : v}</option>{/each}
                          </select>
                        </Field>
                    {/if}
                    {#if !oneOnly(s)}
                      <div class="rounded-lg border border-line px-4 py-3 sm:col-span-2">
                        <p class="text-[13.5px] font-medium">New versions<HelpLink key="svc.deploy" class="-my-1 ml-0.5" /></p>
                        <div class="mt-2 flex flex-wrap gap-1.5" id="s{s.key}-strat" tabindex="-1" role="radiogroup" aria-label="Deploy strategy of {s.name || 'the service'}">
                          {#each strategies as st (st.key)}
                            <button type="button" role="radio" aria-checked={s.dep.strategy === st.key}
                              onclick={() => { if (s.dep.strategy !== st.key) s.dep.weight = st.key === 'blue_green' ? 0 : 10; s.dep.strategy = st.key }}
                              class="h-8 rounded-lg border px-3 text-[12.5px] font-medium transition-colors {s.dep.strategy === st.key ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong hover:text-ink'}">{st.label}</button>
                          {/each}
                        </div>
                        <p class="mt-1.5 text-[12.5px] text-muted">{strategies.find((x) => x.key === s.dep.strategy)?.help}</p>
                        {#if s.dep.strategy !== 'rolling'}
                          {#if err(`s${i}.dep`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.dep`)}</p>{/if}
                          <div class="mt-3 grid gap-4 sm:grid-cols-3">
                            {#if s.web && !s.tcp}
                              <Field label="Traffic to the new version" id="s{s.key}-dw" hint="Share of the requests the new version gets until it is promoted; 0 = only requests with the canary header or cookie. Change it live on the app's page.">
                                <Stepper id="s{s.key}-dw" bind:value={s.dep.weight} min={0} max={100} step={5} suffix="%" />
                              </Field>
                            {/if}
                            <div class="sm:col-span-2">
                              <div class="flex items-start gap-3">
                                <Toggle id="s{s.key}-da" bind:checked={s.dep.auto} label="Promote automatically" />
                                <div class="min-w-0">
                                  <label for="s{s.key}-da" class="text-[13px] font-medium">Promote automatically</label>
                                  <p class="mt-0.5 text-[12px] text-muted">After the new instances have been healthy this long with no alert of the app firing; an alert meanwhile aborts.</p>
                                  {#if s.dep.auto}<div class="mt-2 max-w-48"><Stepper id="s{s.key}-dafter" bind:value={s.dep.after} min={30} max={86400} step={60} suffix="s" /></div>{/if}
                                </div>
                              </div>
                            </div>
                          </div>
                        {/if}
                        {#if !oneOnly(s)}
                          <div class="mt-4 flex items-start gap-3 border-t border-line pt-3">
                            <Toggle id="s{s.key}-vf" bind:checked={s.vf.on} label="Verify after deploy" />
                            <div class="min-w-0 flex-1">
                              <label for="s{s.key}-vf" class="text-[13px] font-medium">Verify after deploy</label><HelpLink key="svc.verify" class="-my-1 ml-0.5" />
                              <p class="mt-0.5 text-[12px] text-muted">Once a new version passes its health checks, flotila requests a path on every new instance, at the interval and for the time set below, and can watch the app's alerts. Too many failed rounds in a row, or an alert that starts firing, roll the app back to the settings of the previous deploy (or only notify).</p>
                              {#if s.vf.on}
                                {#if err(`s${i}.vf`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.vf`)}</p>{/if}
                                {#if s.web && !s.tcp}<label class="mt-3 flex items-center gap-2 text-[12.5px] font-medium"><input type="checkbox" bind:checked={s.vf.req} class="accent-accent" />Request a path on the new instances</label>{/if}
                                {#if vfReq(s)}
                                <div class="mt-3 grid gap-3 sm:grid-cols-3">
                                  <Field label="Path" id="s{s.key}-vfp"><input id="s{s.key}-vfp" class="input mono" bind:value={s.vf.path} placeholder="/healthz" autocomplete="off" /></Field>
                                  <Field label="Status" id="s{s.key}-vfs" optional hint="Empty = any 2xx or 3xx."><input id="s{s.key}-vfs" class="input mono" inputmode="numeric" bind:value={s.vf.status} placeholder="200" autocomplete="off" /></Field>
                                  <Field label="Body contains" id="s{s.key}-vfb" optional><input id="s{s.key}-vfb" class="input mono" bind:value={s.vf.body} placeholder={'"status":"ok"'} autocomplete="off" /></Field>
                                  <Field label="For" id="s{s.key}-vff">
                                    <select id="s{s.key}-vff" class="input" bind:value={s.vf.for}>
                                      {#each ['30s', '1m', '2m', '5m', '10m', '30m'].concat(['30s', '1m', '2m', '5m', '10m', '30m'].includes(s.vf.for) ? [] : [s.vf.for]) as d (d)}<option value={d}>{d}</option>{/each}
                                    </select>
                                  </Field>
                                  <Field label="Every" id="s{s.key}-vfe">
                                    <select id="s{s.key}-vfe" class="input" bind:value={s.vf.every}>
                                      {#each ['5s', '10s', '30s', '1m'].concat(['5s', '10s', '30s', '1m'].includes(s.vf.every) ? [] : [s.vf.every]) as d (d)}<option value={d}>{d}</option>{/each}
                                    </select>
                                  </Field>
                                  <Field label="Failed rounds in a row" id="s{s.key}-vfn"><Stepper id="s{s.key}-vfn" bind:value={s.vf.failures} min={1} max={20} step={1} /></Field>
                                </div>
                                <label class="mt-3 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={s.vf.rollback} class="accent-accent" />Roll back on failure (otherwise only notify)</label>
                                {/if}
                                {#if s.web && !s.tcp}
                                  <label class="mt-4 flex items-center gap-2 text-[12.5px] font-medium"><input type="checkbox" bind:checked={s.vf.alerts} class="accent-accent" />Watch alerts after the deploy<HelpLink key="svc.verifyAlerts" class="-my-1" /></label>
                                {:else}
                                  <p class="mt-3 text-[12.5px] font-medium">Watch alerts after the deploy<HelpLink key="svc.verifyAlerts" class="-my-1 ml-0.5" /></p>
                                {/if}
                                {#if vfAlerts(s)}
                                  <p class="mt-1 text-[12px] text-muted">An alert about this app or service that starts firing in the window, and was not already pending or firing before the deploy, fails it.</p>
                                  <div class="mt-3 grid gap-3 sm:grid-cols-3">
                                    <Field label="Window" id="s{s.key}-vaw">
                                      <select id="s{s.key}-vaw" class="input" bind:value={s.vf.aWindow}>
                                        {#each ['5m', '10m', '15m', '30m', '1h', '2h'].concat(['5m', '10m', '15m', '30m', '1h', '2h'].includes(s.vf.aWindow) ? [] : [s.vf.aWindow]) as d (d)}<option value={d}>{d}</option>{/each}
                                      </select>
                                    </Field>
                                    <div class="sm:col-span-2"><Field label="Alert kinds or rule names" id="s{s.key}-vak" optional hint="Empty = error_rate, latency_high, crash_loop, service_down."><input id="s{s.key}-vak" class="input mono" bind:value={s.vf.aKinds} placeholder="error_rate, crash_loop" autocomplete="off" /></Field></div>
                                  </div>
                                  <label class="mt-3 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={s.vf.aRollback} class="accent-accent" />Roll back when one fires (otherwise only notify)</label>
                                {/if}
                              {/if}
                            </div>
                          </div>
                        {/if}
                      </div>
                    {/if}
                    {#if depTargets(s).length || Object.keys(s.after).length || appOptions(s).length}
                      {@const targets = depTargets(s)}
                      {@const more = appOptions(s)}
                      <div id="s{s.key}-after" tabindex="-1" class="sm:col-span-2">
                        <p class="mb-1 text-[13px] font-medium">Start after <span class="text-[11.5px] font-normal text-faint">optional</span><HelpLink key="svc.startOrder" class="-my-1 ml-0.5" /></p>
                        <p class="mb-2 text-[12px] text-muted">Each instance waits for these before it starts, up to the start timeout: this app's services, other apps' services of this environment (<span class="mono">app.service</span>) and linked databases. Only services with a port register to be waited for.</p>
                        <div class="flex flex-wrap gap-2">
                          {#each targets as t (t.key)}
                            {@const on = !!s.after[t.key]}
                            <div class="flex h-9 items-center rounded-lg border {on ? 'border-accent bg-accent/10' : 'border-line'}">
                              <button type="button" aria-pressed={on} onclick={() => { if (on) delete s.after[t.key]; else s.after[t.key] = 'healthy' }}
                                class="inline-flex h-full items-center gap-1.5 px-3 text-[12.5px] font-medium {on ? 'text-accent' : 'text-muted hover:text-ink'}">
                                <Icon name={t.kind === 'database' ? 'db' : t.kind === 'app' ? 'box' : 'globe'} class="size-3.5" /><span class="mono">{t.name}</span>
                              </button>
                              {#if on}
                                <select class="mr-1 h-7 rounded-md border-0 bg-transparent pr-6 text-[12px] text-ink" bind:value={s.after[t.key]} aria-label="Wait until {t.name} is">
                                  <option value="healthy">healthy</option><option value="started">started</option>
                                </select>
                              {/if}
                            </div>
                          {:else}
                            {#if !more.length}<p class="text-[12px] text-faint">Nothing to wait for: link a database or add a web service.</p>{/if}
                          {/each}
                          {#if more.length}
                            <select class="input h-9 w-auto max-w-full text-[12.5px]" aria-label="Wait for a service of another app"
                              value="" onchange={(e) => { if (e.currentTarget.value) s.after[`app:${e.currentTarget.value}`] = 'healthy'; e.currentTarget.value = '' }}>
                              <option value="">Another app's service…</option>
                              {#each more as n (n)}<option value={n}>{n}</option>{/each}
                            </select>
                          {/if}
                        </div>
                        {#if err(`s${i}.deps`)}<p class="mt-1.5 text-[12px] text-bad" role="alert">{err(`s${i}.deps`)}</p>{/if}
                      </div>
                    {/if}
                    <div class="sm:col-span-2">
                      <div class="flex items-start gap-3">
                        <Toggle id="s{s.key}-sd" bind:checked={s.sd.on} label="Graceful shutdown" />
                        <div class="min-w-0">
                          <label for="s{s.key}-sd" class="text-[13px] font-medium">Graceful shutdown</label><HelpLink key="svc.shutdown" class="-my-1 ml-0.5" />
                          <p class="mt-0.5 text-[12px] text-muted">When an instance stops it leaves the edge, waits the delay, gets the signal and is killed after the timeout. For workers that finish their job and servers that drain requests.</p>
                        </div>
                      </div>
                      {#if s.sd.on}
                        <div class="mt-3 grid gap-4 sm:grid-cols-3">
                          <Field label="Delay" id="s{s.key}-sdd" optional error={err(`s${i}.sdd`)} hint={s.web && !s.tcp ? 'Out of the edge before the signal, so in-flight requests finish. 0s–5m.' : 'Wait before the signal. 0s–5m.'}>
                            <input id="s{s.key}-sdd" class="input mono" bind:value={s.sd.delay} placeholder="none" autocomplete="off" aria-invalid={!!err(`s${i}.sdd`)} />
                          </Field>
                          <Field label="Signal" id="s{s.key}-sds" hint="nginx and php-fpm drain on SIGQUIT.">
                            <select id="s{s.key}-sds" class="input mono" bind:value={s.sd.signal}>
                              <option value="">SIGTERM (default)</option>
                              {#each (s.sd.signal === 'SIGTERM' ? ['SIGTERM'] : []).concat(['SIGINT', 'SIGQUIT', 'SIGHUP', 'SIGUSR1', 'SIGUSR2', 'SIGWINCH']) as sig (sig)}<option value={sig}>{sig}</option>{/each}
                            </select>
                          </Field>
                          <Field label="Timeout" id="s{s.key}-sdt" optional error={err(`s${i}.sdt`)} hint="Time to exit after the signal before a kill. 1s–30m; Nomad clients allow 30s unless raised.">
                            <input id="s{s.key}-sdt" class="input mono" bind:value={s.sd.timeout} placeholder="5s" autocomplete="off" aria-invalid={!!err(`s${i}.sdt`)} />
                          </Field>
                        </div>
                      {/if}
                    </div>
                    </FormGroup>
                    <FormGroup {...gp(s, i, 'health')} bind:open={s.grp.health}>
                    <div class="flex items-start gap-3 sm:col-span-2">
                      <Toggle id="s{s.key}-hc" bind:checked={s.hc.on} label="Custom health check" />
                      <div class="min-w-0 flex-1">
                        <label for="s{s.key}-hc" class="text-[13px] font-medium">Custom health check</label><HelpLink key="svc.health" class="-my-1 ml-0.5" />
                        <p class="mt-0.5 text-[12px] text-muted">{s.web ? (s.tcp ? (portSet(s.tcp_port) ? 'Instead of a TCP connect' : 'UDP has no check by default (healthy while running)') : 'Instead of a GET on the health path') : 'A worker has none by default'}: HTTP with headers, TCP, gRPC health or a command in the container. The edge routes only to instances that pass, and a deploy waits for them.</p>
                        {#if s.hc.on}
                          {#if err(`s${i}.hc`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.hc`)}</p>{/if}
                          <div class="mt-3 grid gap-3 sm:grid-cols-3">
                            <Field label="Type" id="s{s.key}-hct">
                              <select id="s{s.key}-hct" class="input" bind:value={s.hc.type} disabled={!s.web}>
                                {#each (s.web ? [['http', 'HTTP'], ['tcp', 'TCP connect'], ['grpc', 'gRPC health'], ['command', 'Command']] : [['command', 'Command']]) as [v, l] (v)}<option value={v}>{l}</option>{/each}
                              </select>
                            </Field>
                            {#if s.web && s.hc.type === 'http'}
                              <Field label="Path" id="s{s.key}-hcp" hint="Any 2xx passes."><input id="s{s.key}-hcp" class="input mono" bind:value={s.hc.path} placeholder="/healthz" autocomplete="off" /></Field>
                              <Field label="Host" id="s{s.key}-hch" optional><input id="s{s.key}-hch" class="input mono" bind:value={s.hc.host} placeholder="app.example.com" autocomplete="off" /></Field>
                              <div class="sm:col-span-3">
                                <Field label="Headers" id="s{s.key}-hchd" optional hint="One Name: value per line. X-Forwarded-Proto: https is sent unless set here.">
                                  <textarea id="s{s.key}-hchd" class="input mono min-h-16 py-2" rows="2" bind:value={s.hc.headers} placeholder="Authorization: Bearer health-only"></textarea>
                                </Field>
                              </div>
                            {:else if s.web && s.hc.type === 'grpc'}
                              <div class="sm:col-span-2"><Field label="gRPC service" id="s{s.key}-hcg" optional hint="Empty = the server as a whole."><input id="s{s.key}-hcg" class="input mono" bind:value={s.hc.grpc} placeholder="my.pkg.Service" autocomplete="off" /></Field></div>
                            {:else if !s.web || s.hc.type === 'command'}
                              <div class="sm:col-span-2"><Field label="Command" id="s{s.key}-hcc" hint="Runs in the container without a shell; exit 0 is healthy. sh -c &quot;…&quot; for a shell."><CommandInput id="s{s.key}-hcc" bind:value={s.hc.command} placeholder="pg_isready -h localhost" /></Field></div>
                            {/if}
                            <Field label="Every" id="s{s.key}-hci">
                              <select id="s{s.key}-hci" class="input" bind:value={s.hc.interval}>
                                {#each ['5s', '10s', '15s', '30s', '1m', '2m', '5m'].concat(['5s', '10s', '15s', '30s', '1m', '2m', '5m'].includes(s.hc.interval) ? [] : [s.hc.interval]) as d (d)}<option value={d}>{d}</option>{/each}
                              </select>
                            </Field>
                            <Field label="Timeout" id="s{s.key}-hcto">
                              <select id="s{s.key}-hcto" class="input" bind:value={s.hc.timeout}>
                                {#each ['1s', '2s', '3s', '5s', '10s', '30s'].concat(['1s', '2s', '3s', '5s', '10s', '30s'].includes(s.hc.timeout) ? [] : [s.hc.timeout]) as d (d)}<option value={d}>{d}</option>{/each}
                              </select>
                            </Field>
                            <Field label="Restart after" id="s{s.key}-hcf" optional hint="Failed checks in a row before the instance is restarted. Empty = never restarted: it only leaves the edge's rotation until it passes again.">
                              <input id="s{s.key}-hcf" class="input mono" inputmode="numeric" bind:value={s.hc.failures} placeholder="3" autocomplete="off" />
                            </Field>
                            {#if s.hc.failures !== ''}
                              <Field label="Grace" id="s{s.key}-hcgr" hint="After a start or restart, failed checks do not count for this long (slow boots).">
                                <select id="s{s.key}-hcgr" class="input" bind:value={s.hc.grace}>
                                  <option value="">30s (default)</option>
                                  {#each ['0s', '10s', '1m', '2m', '5m', '10m'].concat(['', '0s', '10s', '1m', '2m', '5m', '10m'].includes(s.hc.grace) ? [] : [s.hc.grace]) as d (d)}<option value={d}>{d}</option>{/each}
                                </select>
                              </Field>
                            {/if}
                          </div>
                        {/if}
                      </div>
                    </div>
                    <div class="flex items-start gap-3 sm:col-span-2">
                      <Toggle id="s{s.key}-mx" bind:checked={s.mx.on} label="Prometheus metrics" />
                      <div class="min-w-0 flex-1">
                        <label for="s{s.key}-mx" class="text-[13px] font-medium">Prometheus metrics</label><HelpLink key="svc.metrics" class="-my-1 ml-0.5" />
                        <p class="mt-0.5 text-[12px] text-muted">The cluster's Prometheus scrapes the service's metrics endpoint; chart them and alert on them on the Metrics tab. Needs the Autoscaler and metrics component.</p>
                        {#if s.mx.on}
                          {#if err(`s${i}.mx`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.mx`)}</p>{/if}
                          <div class="mt-3 grid gap-3 sm:grid-cols-3">
                            <Field label="Port" id="s{s.key}-mxp" optional={s.web} hint={s.web ? `Empty = the service's port (${s.port}).` : 'The container port of the metrics.'}>
                              <input id="s{s.key}-mxp" class="input mono" inputmode="numeric" bind:value={s.mx.port} placeholder={s.web ? String(s.port) : '9100'} autocomplete="off" />
                            </Field>
                            <Field label="Path" id="s{s.key}-mxpa"><input id="s{s.key}-mxpa" class="input mono" bind:value={s.mx.path} placeholder="/metrics" autocomplete="off" /></Field>
                            <Field label="Every" id="s{s.key}-mxi">
                              <select id="s{s.key}-mxi" class="input" bind:value={s.mx.interval}>
                                {#each ['10s', '15s', '30s', '1m', '2m', '5m'].concat(['10s', '15s', '30s', '1m', '2m', '5m'].includes(s.mx.interval) ? [] : [s.mx.interval]) as d (d)}<option value={d}>{d}</option>{/each}
                              </select>
                            </Field>
                          </div>
                        {/if}
                      </div>
                    </div>
                    {#if s.web && !s.tcp && !oneOnly(s)}
                      <div class="flex items-start gap-3 sm:col-span-2">
                        <Toggle id="s{s.key}-slo" bind:checked={s.slo.on} label="Service level objectives" />
                        <div class="min-w-0 flex-1">
                          <label for="s{s.key}-slo" class="text-[13px] font-medium">Service level objectives</label><HelpLink key="svc.slo" class="-my-1 ml-0.5" />
                          <p class="mt-0.5 text-[12px] text-muted">Measured at the edge on the service's domains. The error budget is what the objective leaves; the SLO alerts fire when it burns too fast. Shown on the Metrics tab.</p>
                          {#if s.slo.on}
                            {#if err(`s${i}.slo`)}<p class="mt-2 text-[12px] text-bad" role="alert">{err(`s${i}.slo`)}</p>{/if}
                            <div class="mt-3 grid gap-3 sm:grid-cols-3">
                              <Field label="Window" id="s{s.key}-slow">
                                <select id="s{s.key}-slow" class="input" bind:value={s.slo.window}><option value="7d">7 days</option><option value="28d">28 days</option></select>
                              </Field>
                              <div class="sm:col-span-2">
                                <label class="flex items-center gap-2 text-[12.5px] font-medium"><input type="checkbox" bind:checked={s.slo.availOn} class="accent-accent" />Availability (no 5xx)</label>
                                {#if s.slo.availOn}
                                  <select class="input mt-1.5 max-w-40" bind:value={s.slo.avail} aria-label="Availability objective">
                                    {#each [99, 99.5, 99.9, 99.95, 99.99].concat([99, 99.5, 99.9, 99.95, 99.99].includes(s.slo.avail) ? [] : [s.slo.avail]) as a (a)}<option value={a}>{a}%</option>{/each}
                                  </select>
                                {/if}
                              </div>
                              <div class="sm:col-span-3">
                                <label class="flex items-center gap-2 text-[12.5px] font-medium"><input type="checkbox" bind:checked={s.slo.latOn} class="accent-accent" />Latency</label>
                                {#if s.slo.latOn}
                                  <div class="mt-1.5 flex flex-wrap items-center gap-2 text-[12.5px]">
                                    <select class="input w-24" bind:value={s.slo.pct} aria-label="Percentile"><option value={95}>p95</option><option value={99}>p99</option>{#if ![95, 99].includes(s.slo.pct)}<option value={s.slo.pct}>p{s.slo.pct}</option>{/if}</select>
                                    under
                                    <select class="input w-32" bind:value={s.slo.ms} aria-label="Milliseconds">{#each latencyBounds as b (b)}<option value={b}>{b >= 1000 ? `${b / 1000} s` : `${b} ms`}</option>{/each}</select>
                                  </div>
                                {/if}
                              </div>
                            </div>
                            {#if !s.slo.availOn && !s.slo.latOn}<p class="mt-2 text-[12px] text-warn">Pick availability, latency or both.</p>{/if}
                          {/if}
                        </div>
                      </div>
                    {/if}
                    </FormGroup>
                    <FormGroup {...gp(s, i, 'runtime')} bind:open={s.grp.runtime}>
                    <div class="sm:col-span-2">
                      <div class="flex items-start gap-3">
                        <Toggle id="s{s.key}-asz" bind:checked={s.asz.on} label="Adjust the size automatically" />
                        <div class="min-w-0">
                          <label for="s{s.key}-asz" class="text-[13px] font-medium">Adjust the size automatically</label>
                          <p class="mt-0.5 text-[12px] text-muted">flotila raises the memory when an instance runs out of it, and fits memory and CPU to the use at most once a day. A smaller size that fails is undone. Each change is a deploy.{#if oneOnly(s)}{' '}A service with volumes is only raised, after it ran out of memory.{/if}</p>
                        </div>
                      </div>
                      {#if s.asz.on}<div class="mt-3"><AutoSizeFields bind:v={s.asz} id="s{s.key}-asz" error={err(`s${i}.asz`)} /></div>{/if}
                    </div>
                    <div class="sm:col-span-2">
                      <div class="flex items-start gap-3">
                        <Toggle id="s{s.key}-mmx" bind:checked={s.memmax.on} label="Burst above the reserved memory" />
                        <div class="min-w-0">
                          <label for="s{s.key}-mmx" class="text-[13px] font-medium">Burst above the reserved memory</label>
                          <p class="mt-0.5 text-[12px] text-muted">An instance may use up to a limit when its node has memory to spare (Nomad's memory oversubscription). Above the reservation it is the first killed when the node runs short.</p>
                        </div>
                      </div>
                      {#if s.memmax.on}
                        <div class="mt-3 grid gap-4 sm:grid-cols-[14rem_minmax(0,1fr)]">
                          <Field label="Memory limit" id="s{s.key}-mmxv" error={err(`s${i}.memmax`)}><Stepper id="s{s.key}-mmxv" bind:value={s.memmax.mb} min={16} max={65536} step={128} suffix="MB" /></Field>
                        </div>
                        {#if sys.info?.memory_oversubscription === false}
                          <p class="mt-2 text-[12px] text-warn" role="note">Memory oversubscription is off in this cluster's Nomad scheduler, so saving is refused. An operator turns it on with <code class="mono">nomad operator scheduler set-config -memory-oversubscription=true</code>.</p>
                        {/if}
                      {/if}
                    </div>
                    <div class="sm:col-span-2">
                      <div class="flex items-start gap-3">
                        <Toggle id="s{s.key}-gpu" bind:checked={s.gpu.on} label="GPUs" />
                        <div class="min-w-0">
                          <label for="s{s.key}-gpu" class="text-[13px] font-medium">GPUs</label>
                          <p class="mt-0.5 text-[12px] text-muted">Each instance gets GPUs from a node whose device plugin advertises them (Cluster page). Saving is refused when no ready node has enough.</p>
                        </div>
                      </div>
                      {#if s.gpu.on}
                        <div class="mt-3 grid gap-4 sm:grid-cols-3">
                          <Field label="Per instance" id="s{s.key}-gpun" error={err(`s${i}.gpu`)}><Stepper id="s{s.key}-gpun" bind:value={s.gpu.count} min={1} max={8} suffix="GPU" /></Field>
                          <Field label="Vendor" id="s{s.key}-gpuv" optional hint="Empty = any."><input id="s{s.key}-gpuv" class="input mono" bind:value={s.gpu.vendor} placeholder="nvidia" autocomplete="off" /></Field>
                          <Field label="Model" id="s{s.key}-gpum" optional hint="Part of the name, e.g. A100."><input id="s{s.key}-gpum" class="input" bind:value={s.gpu.model} placeholder="any" autocomplete="off" /></Field>
                        </div>
                      {/if}
                    </div>
                    <div class="sm:col-span-2">
                      <div class="flex items-start gap-3">
                        <Toggle id="s{s.key}-disk" bind:checked={s.disk.on} label="Ephemeral disk" />
                        <div class="min-w-0">
                          <label for="s{s.key}-disk" class="text-[13px] font-medium">Ephemeral disk</label>
                          <p class="mt-0.5 text-[12px] text-muted">Scratch space and logs of each instance, lost when it moves. Default: Nomad's 300 MB.</p>
                        </div>
                      </div>
                      {#if s.disk.on}
                        <div class="mt-3 grid gap-4 sm:grid-cols-[14rem_minmax(0,1fr)]">
                          <Field label="Disk" id="s{s.key}-diskv" error={err(`s${i}.disk`)}><Stepper id="s{s.key}-diskv" bind:value={s.disk.mb} min={10} max={1048576} step={512} suffix="MB" /></Field>
                        </div>
                      {/if}
                    </div>
                    <div id="s{s.key}-senv" tabindex="-1" class="sm:col-span-2">
                      <p class="mb-1.5 text-[13px] font-medium">Service env <span class="text-[11.5px] font-normal text-faint">optional · over the app's variables, for this service only</span></p>
                      {#if s.senv.keys.length}
                        <div class="flex flex-wrap items-center gap-1.5">
                          {#each s.senv.keys as k (k)}<span class="chip mono"><Icon name="key" class="size-3" />{k}</span>{/each}
                        </div>
                        <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="What to do with the env of {s.name || 'the service'}">
                          {#each [['keep', 'Keep'], ['replace', 'Replace all'], ['clear', 'Remove all']] as [m, l]}
                            <button type="button" role="radio" aria-checked={s.senv.mode === m}
                              onclick={() => { s.senv.mode = m; if (m === 'replace' && !s.senv.text.trim()) s.senv.text = s.senv.keys.map((k) => `${k}=`).join('\n') }}
                              class="h-7 rounded-lg border px-2.5 text-[12.5px] font-medium {s.senv.mode === m ? (m === 'clear' ? 'border-bad bg-bad/10 text-bad' : 'border-accent bg-accent/10 text-accent') : 'border-line text-muted hover:text-ink'}">{l}</button>
                          {/each}
                        </div>
                      {/if}
                      {#if s.senv.mode === 'replace'}
                        {#if s.senv.keys.length}<p class="mt-2 text-[12px] text-warn">Saving replaces this service's variables with the ones below. Values are never returned, so fill them in.</p>{/if}
                        <textarea id="senv-{s.key}" class="input mono mt-2 min-h-14 py-2 text-[12px]" rows="2" bind:value={s.senv.text} spellcheck="false" aria-label="Env of service {s.name || 'the service'}" aria-invalid={!!err(`s${i}.senv`)}
                          placeholder="QUEUE=critical&#10;WORKER_CONCURRENCY=10&#10;(may reference ${'{{'}api.URL{'}}'}, ${'{{'}db.URL{'}}'} or a secret store; secret like the app's env)"></textarea>
                        <RefWarn value={s.senv.text} {refs} self={name} lines />
                        <div class="mt-1"><RefPicker project={where.project} environment={where.environment} self={name} target="senv-{s.key}" oninsert={(v) => (s.senv.text = v)} /></div>
                      {:else if s.senv.mode === 'clear'}
                        <p class="mt-2 text-[12.5px] text-bad">After saving, this service runs with the app's variables only.</p>
                      {/if}
                      {#if err(`s${i}.senv`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.senv`)}</p>{/if}
                    </div>
                    <ContainerFields bind:st={s.ctr} id="s{s.key}-ctr" error={err(`s${i}.ctr`)} />
                    <div class="sm:col-span-2">
                      <div class="mb-1.5 flex items-center justify-between">
                        <p class="text-[13px] font-medium">Sidecar and init tasks <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                        <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-scadd" disabled={s.sc.length >= 5} onclick={() => s.sc.push({ key: ++seq, name: '', image: '', command: '', lifecycle: 'sidecar', env: '', inherit: true, cpu: 100, memory_mb: 128, ctr: containerState() })}><Icon name="plus" class="size-3" />Task</button>
                      </div>
                      {#each s.sc as x, j (x.key)}
                        <div class="mb-2 rounded-lg border border-line p-2.5">
                          <div class="grid grid-cols-[minmax(0,0.8fr)_minmax(0,1.4fr)_minmax(0,0.9fr)_auto] items-center gap-2">
                            <input class="input mono" bind:value={x.name} placeholder="proxy" aria-label="Task name" aria-invalid={!!err(`s${i}.sx${j}`)} autocomplete="off" />
                            <input class="input mono" bind:value={x.image} placeholder="the app's image" title="Empty: the app's image (its env too, unless unchecked below)" aria-label="Image of {x.name || 'the task'}" autocomplete="off" />
                            <select class="input" bind:value={x.lifecycle} aria-label="Lifecycle of {x.name || 'the task'}">
                              <option value="sidecar">sidecar: runs next to the app</option>
                              <option value="init">init: runs before, must exit 0</option>
                              <option value="post_stop">post stop: runs after it stops</option>
                            </select>
                            <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove task" onclick={() => s.sc.splice(j, 1)}><Icon name="x" /></button>
                          </div>
                          <div class="mt-2 grid grid-cols-[minmax(0,1fr)_90px_90px] items-center gap-2">
                            <CommandInput bind:value={x.command} placeholder="Command (default: the image's), e.g. sh -c 'cp /seed/* /alloc/data/'" aria-label="Command of {x.name || 'the task'}" />
                            <input class="input mono" type="number" min="10" bind:value={x.cpu} aria-label="CPU (MHz)" title="CPU reserved (MHz)" />
                            <input class="input mono" type="number" min="16" bind:value={x.memory_mb} aria-label="Memory (MB)" title="Memory reserved and its limit (MB)" />
                          </div>
                          <CommandInput class="mt-2" bind:value={x.entrypoint} placeholder="Entrypoint (default: the image's), e.g. sh -c" aria-label="Entrypoint of {x.name || 'the task'}" />
                          <textarea class="input mono mt-2 min-h-14 py-2 text-[12px]" rows="2" bind:value={x.env} spellcheck="false" aria-label="Env of {x.name || 'the task'}"
                            placeholder="KEY=value lines: the task's own env, stored in the app's spec (not secret)"></textarea>
                          <label class="mt-1.5 flex items-center gap-1.5 text-[12.5px] text-muted"><input type="checkbox" bind:checked={x.inherit} class="accent-accent" />Also the service's env: the app's env, env groups and database links (secrets stay in Nomad variables)</label>
                          <ContainerFields bind:st={x.ctr} id="s{s.key}-sx{x.key}-ctr" compact />
                          {#if err(`s${i}.sx${j}`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.sx${j}`)}</p>{/if}
                        </div>
                      {:else}
                        <p class="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-faint">No extra tasks: a proxy, a log shipper or an exporter can run next to the app, and an init task (in the app's image when no image is given, e.g. migrations) can prepare /alloc before it starts. They share localhost and /alloc with the app.</p>
                      {/each}
                      {#if err(`s${i}.scs`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.scs`)}</p>{/if}
                    </div>
                    </FormGroup>
                    <FormGroup {...gp(s, i, 'files')} bind:open={s.grp.files}>
                    <div class="sm:col-span-2">
                      <div class="mb-1.5 flex items-center justify-between">
                        <p class="text-[13px] font-medium">Persistent volumes <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                        <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-voladd" onclick={() => { s.volumes.push({ name: '', path: '', uid: '', from: '' }); if (oneOnly(s)) s.count = Math.min(s.count, 1) }}><Icon name="plus" class="size-3" />Volume</button>
                      </div>
                      {#if s.volumes.some((v) => !v.from) && (sharedOn || storageOf(s) === 'shared')}
                        <div class="mb-3">
                          {#if s.vstore.fixed}
                            <p class="text-[12.5px] text-muted">{storageOf(s) === 'shared' ? 'On shared storage: when its node is lost, the service starts on another one with its data.' : 'On a node\'s disk: the service runs only there.'} To change it, use Move volumes on the app's page.</p>
                          {:else}
                            <Field label="Storage" id="s{s.key}-vstore" hint={storageOf(s) === 'shared' ? 'Not tied to a node: when its node is lost, the service starts on another one with its data. Small writes are slower than on a disk: keep an app with an SQLite database on a node.' : 'Fast, but tied to one node: when it is lost, the service waits for it.'}>
                              <select id="s{s.key}-vstore" class="input" value={storageOf(s)} onchange={(e) => { s.vstore.on = e.currentTarget.value; if (oneOnly(s)) s.count = Math.min(s.count, 1) }}>
                                <option value="shared">Shared storage</option>
                                <option value="node">A node's disk</option>
                              </select>
                            </Field>
                          {/if}
                          {#if storageOf(s) === 'shared'}
                            <label class="mt-2 flex items-start gap-2 text-[13px]"><input type="checkbox" id="s{s.key}-conc" class="mt-0.5" bind:checked={s.conc} onchange={() => { if (oneOnly(s)) s.count = Math.min(s.count, 1) }} />
                              <span>Allow several instances <span class="block text-[12px] text-muted">They use the same files at once, on any nodes, and a new version starts before the old one stops. Right for uploads and media.</span></span></label>
                            {#if s.conc}<p class="mt-1.5 rounded-lg bg-warn/10 px-3 py-2 text-[12.5px] text-warn">Not for an app that keeps a database in its volume (SQLite: Uptime Kuma, Vaultwarden, PocketBase…) or that must run only once, such as Ghost: two instances can damage its data.</p>{/if}
                          {/if}
                        </div>
                      {/if}
                      {#each s.volumes as v, j}
                        <div class="mb-2 grid grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)_80px_auto] items-start gap-2">
                          <input class="input mono" bind:value={v.name} placeholder="uploads" aria-label="Volume name" aria-invalid={!!err(`s${i}.v${j}`)} />
                          <input class="input mono" bind:value={v.path} placeholder="/app/uploads" aria-label="Path in the container" />
                          <input class="input mono" type="number" min="0" bind:value={v.uid} placeholder="uid" aria-label="Owner UID" title={v.from ? `The owner's (${v.from}) uid applies` : 'UID owning the directory (for images running as non-root)'} disabled={!!v.from} />
                          <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove volume" onclick={() => s.volumes.splice(j, 1)}><Icon name="x" /></button>
                          {#if !v.from}
                          <label class="col-span-4 -mt-1 flex items-center gap-2 text-[12.5px] text-muted" title="Like a Docker named volume: copies what the image has at this path into the volume whenever the volume is empty when an instance starts. The image needs sh and cp.">
                            <input type="checkbox" bind:checked={v.seed} /> Fill from the image when empty
                          </label>
                          {/if}
                          <div class="col-span-4 -mt-1 flex flex-wrap items-center gap-x-5 gap-y-1 text-[12.5px] text-muted">
                            <label class="flex items-center gap-2" title="The service gets an error when it writes to the volume."><input type="checkbox" bind:checked={v.read_only} /> Read-only</label>
                            {#if !v.from && storageOf(s) === 'shared'}
                              <label class="flex items-center gap-2" title="Writes fail with “no space left on device” once the volume holds this much. Empty: no limit.">Size limit <input class="input h-7 w-24 py-0 text-[12px]" type="number" min="1" max="100000" bind:value={v.size_gb} placeholder="none" /> GB</label>
                            {/if}
                          </div>
                          {#if sharable(s).length || v.from}
                            <label class="col-span-4 -mt-1 flex items-center gap-2 text-[12px] text-muted">
                              <span>Shared from</span>
                              <select class="input h-7 w-auto py-0 text-[12px]" bind:value={v.from} onchange={() => { if (v.from) { v.uid = ''; const o = sharable(s).find((x) => x.name === v.from); if (o && !o.vols.includes(v.name)) v.name = o.vols[0] } }} aria-label="Shared from another service">
                                <option value="">no one: this service's own volume</option>
                                {#each sharable(s) as o}<option value={o.name}>service {o.name}</option>{/each}
                                {#if v.from && !sharable(s).some((o) => o.name === v.from)}<option value={v.from}>service {v.from}</option>{/if}
                              </select>
                              {#if v.from}<span class="text-faint">mounts {v.from}'s volume {v.name}; both run on its node</span>{/if}
                            </label>
                          {/if}
                          {#if err(`s${i}.v${j}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(`s${i}.v${j}`)}</p>{/if}
                        </div>
                      {:else}
                        <p class="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-faint">No volumes: the service is stateless and can run on any node.</p>
                      {/each}
                    </div>
                    <div class="sm:col-span-2">
                      <div class="mb-1.5 flex items-center justify-between">
                        <p class="text-[13px] font-medium">Config files <span class="text-[11.5px] font-normal text-faint">optional</span></p>
                        <button type="button" class="btn-ghost h-7 text-[12px]" id="s{s.key}-fileadd" onclick={() => s.files.push({ key: ++seq, path: '', content: '', mode: '', secret: false, stored: '' })}><Icon name="plus" class="size-3" />File</button>
                      </div>
                      {#each s.files as f, j (f.key)}
                        <div class="mb-2 rounded-lg border border-line p-2.5">
                          <div class="grid grid-cols-[minmax(0,1fr)_80px_auto_auto] items-center gap-2">
                            <input class="input mono" bind:value={f.path} placeholder="/etc/nginx/conf.d/default.conf" aria-label="Path in the container" aria-invalid={!!err(`s${i}.f${j}`)} autocomplete="off" />
                            <input class="input mono" bind:value={f.mode} placeholder="0644" aria-label="Mode" title="Octal permissions (default 0644)" autocomplete="off" />
                            <label class="flex items-center gap-1.5 text-[12.5px] text-muted" title="The content is never shown again"><input type="checkbox" bind:checked={f.secret} class="accent-accent" />Secret</label>
                            <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove file" onclick={() => s.files.splice(j, 1)}><Icon name="x" /></button>
                          </div>
                          <textarea id="fc-{f.key}" class="input mono mt-2 min-h-24 py-2 text-[12px]" rows="6" bind:value={f.content} spellcheck="false" aria-label="Content of {f.path || 'the file'}"
                            placeholder={f.stored ? `Stored (${f.stored}); leave empty to keep it.` : 'The file\'s text. ${{api.URL}}, ${{api.HOSTPORT}}, ${{db.URL}} and ${{secret:store:path#key}} are resolved; {{ }} stays as written.'}></textarea>
                          <RefWarn value={f.content} {refs} self={name} where="file" />
                          <div class="mt-1"><RefPicker project={where.project} environment={where.environment} self={name} where="file" target="fc-{f.key}" oninsert={(v) => (f.content = v)} /></div>
                          {#if err(`s${i}.f${j}`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.f${j}`)}</p>{/if}
                        </div>
                      {:else}
                        <p class="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-faint">No config files: nginx.conf, a Prometheus config or app.yaml can live here instead of in the image. Mounted read-only; a change is a new deploy.</p>
                      {/each}
                      {#if err(`s${i}.files`)}<p class="mt-1 text-[12px] text-bad" role="alert">{err(`s${i}.files`)}</p>{/if}
                    </div>
                    </FormGroup>
                    <FormGroup {...gp(s, i, 'placement')} bind:open={s.grp.placement}>
                    <Field label="Node pool" id="s{s.key}-pool" hint={s.volumes.length && editing ? 'A service with volumes keeps its pool.' : 'Required: only nodes of this pool. Preferred: this pool while it has room, else the default pool. Nodes join a pool with bootstrap.sh --node-pool or an autoscaling group.'}>
                      <div class="flex gap-2">
                        <select id="s{s.key}-pool" class="input min-w-0 flex-1" bind:value={s.pl.pool}>
                          <option value="">default</option>
                          {#each pools.filter((p) => p.name !== 'default').concat(s.pl.pool && !pools.some((p) => p.name === s.pl.pool) ? [{ name: s.pl.pool, ready: 0 }] : []) as p (p.name)}
                            <option value={p.name}>{p.name} · {plural(p.ready, 'node')}{p.autoscaling_groups ? ' + autoscaling' : ''}</option>
                          {/each}
                        </select>
                        {#if s.pl.pool}
                          <select class="input w-32" bind:value={s.pl.prefer} aria-label="Required or preferred">
                            <option value={false}>required</option><option value={true}>preferred</option>
                          </select>
                        {/if}
                      </div>
                    </Field>
                    <Field label="Spread instances" id="s{s.key}-spr" hint="Instances go to different nodes by default, so one node going down takes few of them; or across the values of a node meta key such as zone.">
                      <select id="s{s.key}-spr" class="input" bind:value={s.pl.spread}>
                        <option value="">across nodes</option>
                        <option value="zone">across zones (meta zone)</option>
                        {#if s.pl.spread && !['zone', 'none'].includes(s.pl.spread)}<option value={s.pl.spread}>across meta {s.pl.spread}</option>{/if}
                        <option value="none">no spreading</option>
                      </select>
                    </Field>
                    </FormGroup>
                  </div>
                  {/if}
                </div>
              {/if}
            </article>
          {/each}
        </div>
      </section>

      {#if all}
      <!-- Cron -->
      <section id="sec-cron" class="scroll-mt-20" aria-labelledby="h-cron">
        <div class="flex items-end justify-between gap-3">
          <div>
            <div>
              <h2 id="h-cron" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Cron jobs</h2>
              <HelpLink class="ml-1" key="app.cron" />
            </div>
            <p class="mt-1 text-[13px] text-muted">Commands on a schedule, with this app's image, variables and databases. A failed run is not retried.</p>
          </div>
          <button type="button" id="f-cronadd" class="btn-outline shrink-0" onclick={() => cron.push(cronRow({ name: cron.some((c) => c.name === 'cleanup') ? '' : 'cleanup' }))}><Icon name="plus" class="size-3.5" />Add cron job</button>
        </div>
        <div class="mt-4 space-y-4">
          {#each cron as c, i (c.key)}
            <article class="card animate-rise">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-2 px-5 py-3.5">
                <button type="button" class="flex min-w-0 flex-1 items-center gap-3 text-left max-sm:basis-full" aria-expanded={c.open} onclick={() => (c.open = !c.open)}>
                  <span class="flex size-8 shrink-0 items-center justify-center rounded-lg border border-line bg-surface-2 {c.on ? 'text-accent' : 'text-faint'}"><Icon name="clock" /></span>
                  <span class="min-w-0">
                    <span class="block truncate text-[14.5px] font-semibold">{c.name || 'new cron job'}</span>
                    {#if !c.open}<span class="mono block truncate text-[12px] text-faint">{c.schedule || `after ${c.after.map((x) => x.entry).join(', ')}`} · {c.command}</span>{/if}
                  </span>
                  {#if tried && Object.keys(errors).some((k) => k.startsWith(`c${i}.`))}<span class="ml-1 size-1.5 shrink-0 rounded-full bg-bad" role="img" aria-label="has errors"></span>{/if}
                  <span class="ml-auto text-faint transition-transform {c.open ? 'rotate-90' : ''}"><Icon name="chevron" /></span>
                </button>
                <Toggle bind:checked={c.on} label="Run {c.name || 'the cron job'} on schedule" />
                <span class="w-16 text-[12.5px] text-muted max-sm:flex-1">{c.on ? 'On' : 'Suspended'}</span>
                <button type="button" class="btn-ghost size-8 px-0 hover:!text-bad" aria-label="Remove cron job {c.name}" onclick={() => cron.splice(i, 1)}><Icon name="x" /></button>
              </div>
              {#if c.open}
              <div class="grid gap-5 border-t border-line p-5 sm:grid-cols-2">
                <Field label="Name" id="c{c.key}-name" error={err(`c${i}.name`)}>
                  <input id="c{c.key}-name" class="input mono" bind:value={c.name} maxlength="30" placeholder="cleanup" aria-invalid={!!err(`c${i}.name`)} />
                </Field>
                <Field label="Time zone" id="c{c.key}-tz" optional hint="IANA name, e.g. Europe/Bratislava. Default UTC.">
                  <input id="c{c.key}-tz" class="input mono" bind:value={c.time_zone} placeholder="UTC" autocomplete="off" />
                </Field>
                <div class="sm:col-span-2">
                  <Field label="Schedule" id="c{c.key}-sch" error={err(`c${i}.schedule`)} hint={c.after.length ? 'Cron, or empty: the entry then runs only after the entries below.' : 'Cron: minute hour day month weekday.'}>
                    <input id="c{c.key}-sch" class="input mono" bind:value={c.schedule} placeholder="0 3 * * *" aria-invalid={!!err(`c${i}.schedule`)} />
                    <div class="mt-2 flex flex-wrap gap-1.5">
                      {#each [{ label: 'Every 15 min', cron: '*/15 * * * *' }, ...schedules] as sc}<button type="button" class="chip hover:text-ink {c.schedule === sc.cron ? '!border-accent !text-accent' : ''}" onclick={() => (c.schedule = sc.cron)}>{sc.label}</button>{/each}
                    </div>
                  </Field>
                </div>
                <div class="sm:col-span-2">
                  <Field label="Runs after" id="c{c.key}-after" optional error={err(`c${i}.after`)} hint="Runs once after each run of these entries ends (a chain: import → aggregate → report).">
                    <div class="space-y-2">
                      {#each c.after as x, j (x.key)}
                        <div class="flex flex-wrap items-center gap-2">
                          <select id={j === 0 ? `c${c.key}-after` : undefined} class="input mono w-44" bind:value={x.entry} aria-label="Upstream entry {j + 1}" aria-invalid={!!err(`c${i}.after`)}>
                            <option value="">entry…</option>
                            {#each cron.filter((o) => o.name && o.key !== c.key) as o (o.key)}<option value={o.name}>{o.name}</option>{/each}
                          </select>
                          <select class="input w-40" bind:value={x.on} aria-label="When {x.entry || 'it'} ends">
                            <option value="success">succeeded</option>
                            <option value="failure">failed</option>
                            <option value="always">ended either way</option>
                          </select>
                          <button type="button" class="btn-ghost size-8 px-0 hover:!text-bad" aria-label="Remove upstream entry {x.entry}" onclick={() => c.after.splice(j, 1)}><Icon name="x" /></button>
                        </div>
                      {/each}
                      {#if cron.length > 1 && c.after.length < 10}
                        <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => c.after.push({ key: ++seq, entry: '', on: 'success' })}><Icon name="plus" class="size-3" />Run after another entry</button>
                      {:else if cron.length < 2}
                        <p class="text-[12.5px] text-faint">Add another cron job to chain them.</p>
                      {/if}
                    </div>
                  </Field>
                </div>
                <div class="sm:col-span-2">
                  <Field label="Command" id="c{c.key}-cmd" error={err(`c${i}.command`)} hint="Runs instead of the image's CMD (the entrypoint stays).">
                    <CommandInput id="c{c.key}-cmd" bind:value={c.command} placeholder="bin/rails db:cleanup" aria-invalid={!!err(`c${i}.command`)} />
                  </Field>
                </div>
                <div class="sm:col-span-2">
                  <Field label="Entrypoint" id="c{c.key}-ep" optional hint="Empty = the first service's entrypoint, or the image's.">
                    <CommandInput id="c{c.key}-ep" bind:value={c.entrypoint} placeholder="sh -c" />
                  </Field>
                </div>
                <Field label="CPU" id="c{c.key}-cpu"><Stepper id="c{c.key}-cpu" bind:value={c.cpu} min={10} max={16000} step={100} suffix="MHz" /></Field>
                <Field label="Memory" id="c{c.key}-mem"><Stepper id="c{c.key}-mem" bind:value={c.memory_mb} min={16} max={65536} step={128} suffix="MB" /></Field>
                <Field label="Max duration" id="c{c.key}-max" optional error={err(`c${i}.max`)} hint="A run taking longer raises the cron_slow alert.">
                  <input id="c{c.key}-max" class="input mono" bind:value={c.max_duration} placeholder="30m" autocomplete="off" aria-invalid={!!err(`c${i}.max`)} />
                </Field>
                <Field label="Grace" id="c{c.key}-grace" optional error={err(`c${i}.grace`)} hint="No run started this long after a scheduled time raises cron_missed.">
                  <input id="c{c.key}-grace" class="input mono" bind:value={c.grace} placeholder="10m" autocomplete="off" aria-invalid={!!err(`c${i}.grace`)} />
                </Field>
              </div>
              {/if}
            </article>
          {:else}
            <p class="rounded-xl border border-dashed border-line px-4 py-3 text-[13px] text-faint">No cron jobs. Add one for cleanups, reports or syncs on a schedule.</p>
          {/each}
        </div>
      </section>
      {/if}

      <!-- Databases -->
      <section id="sec-dbs" class="card scroll-mt-20 p-5 sm:p-6" aria-labelledby="h-dbs">
        <div>
          <h2 id="h-dbs" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Add-ons</h2>
          <HelpLink class="ml-1" key="app.databases" />
        </div>
        <p class="mt-1 text-[13px] text-muted">The URL with the password is injected as a variable into every service. Only databases from this environment.</p>
        <div class="mt-4 grid grid-cols-[minmax(0,1fr)] gap-2 sm:grid-cols-2 min-[1400px]:grid-cols-3">
          {#each envDbs as d (d.id)}
            {@const k = dbKind[d.kind] ?? { short: '?', color: '#64748b', label: d.kind }}
            {@const l = links[d.id]}
            {#if l}
              <div class="flex flex-wrap items-center gap-3 rounded-xl border px-3 transition-colors {l.on ? 'border-accent/50 bg-accent/[.04]' : 'border-line'} {l.on || l.ro?.on ? 'col-span-full py-3' : 'py-2'}">
                <Toggle bind:checked={l.on} label="Link {d.name}" />
                <span aria-hidden="true" class="mono flex size-8 items-center justify-center rounded-lg text-[11px] font-bold text-white" style="background:{k.color}">{k.short}</span>
                <span class="min-w-0 flex-1"><span class="block truncate text-[14px] font-medium">{d.name}</span><span class="block truncate text-[12px] text-faint" title="{k.label} {d.version}">{k.label} {d.version}</span></span>
                {#if l.on}
                  <label class="sr-only" for="dbenv-{d.id}">Variable for {d.name}</label>
                  <input id="dbenv-{d.id}" class="input mono h-9 w-48 text-[13px]" bind:value={l.env} />
                  <button type="button" class="btn-ghost h-9 px-2 text-[12.5px]" aria-expanded={l.adv} aria-controls="dbparts-{d.id}" onclick={() => (l.adv = !l.adv)}>
                    Parts{#if Object.values(l.parts).some((v) => v.trim())}{' '}<span class="rounded-full bg-accent/15 px-1.5 text-[11px] text-accent">{Object.values(l.parts).filter((v) => v.trim()).length}</span>{/if}
                    <Icon name="down" class="size-3.5 transition-transform {l.adv ? 'rotate-180' : ''}" /></button>
                  {@const comp = linkCompanions(d.kind, l.env.trim())}
                  {#if comp.length}<p class="basis-full text-[12px] text-faint">Also sets <span class="mono">{comp.join(', ')}</span>.</p>{/if}
                {/if}
                {#if roleKinds.includes(d.kind) && (l.on || l.ro?.on)}
                  {@const own = !!(l.ownDb || l.database)}
                  {@const de = err(`link.${d.id}.database`)}
                  <div class="flex basis-full flex-wrap items-center gap-3 border-t border-line pt-3">
                    <label for="dbdb-{d.id}" class="w-16 text-[13px] font-medium">Database</label>
                    <select id="dbdb-{d.id}" class="input h-9 w-56 text-[13px]" value={own ? 'own' : ''} onchange={(e) => {
                      l.ownDb = e.currentTarget.value === 'own'
                      l.database = l.ownDb ? innerName(name, d.name) : ''
                      if (l.ownDb) { l.pooled = false; l.role ||= 'owner' }
                    }}>
                      <option value="">Main ({d.name})</option>
                      <option value="own">One inside the add-on</option>
                    </select>
                    {#if own}
                      <label class="sr-only" for="dbdbn-{d.id}">Name of the database inside {d.name}</label>
                      <input id="dbdbn-{d.id}" class="input mono h-9 w-48 text-[13px]" bind:value={l.database} maxlength="48" autocomplete="off" spellcheck="false"
                        aria-invalid={!!de} aria-describedby={de ? `dbdbn-${d.id}-err` : undefined} />
                      <span class="min-w-48 flex-1 text-[12.5px] text-muted">Made when you save, closed to apps that do not link to it. Give another app the same name to share it.</span>
                      {#if de}<p id="dbdbn-{d.id}-err" class="basis-full text-[12px] text-bad">{de}</p>{/if}
                    {/if}
                  </div>
                  <div class="flex basis-full flex-wrap items-center gap-3">
                    <label for="dbrole-{d.id}" class="w-16 text-[13px] font-medium">User</label>
                    <select id="dbrole-{d.id}" class="input h-9 w-56 text-[13px]" bind:value={l.role} onchange={() => { if (l.role) l.pooled = false }}>
                      {#if !own}<option value="">Shared (full access)</option>{/if}
                      <option value="owner">Own user: owner</option>
                      <option value="readwrite">Own user: read and write</option>
                      <option value="readonly">Own user: read only</option>
                    </select>
                    <span class="min-w-48 flex-1 text-[12.5px] text-muted">{l.role === 'owner' ? 'Creates and changes tables (migrations); owns them. One owner per database.' : l.role === 'readwrite' ? 'Reads and writes rows; cannot change the schema.' : l.role === 'readonly' ? 'Only reads: for reports and dashboards.' : 'The database\'s own user, like every app with the shared user.'}</span>
                  </div>
                  {#if l.more?.length}
                    <p class="basis-full text-[12.5px] text-faint">Also linked, kept as it is: {#each l.more as x, i (i)}{i ? ', ' : ''}<span class="mono">{x.env || 'DATABASE_URL'}</span>{x.database ? ` (database ${x.database})` : ''}{/each}. Change it in flotila.yaml or the API.</p>
                  {/if}
                {/if}
                {#if d.pooler && l.on && !l.role}
                  <div class="flex basis-full flex-wrap items-center gap-3 border-t border-line pt-3">
                    <Toggle bind:checked={l.pooled} label="Through the pooler of {d.name}" />
                    <span class="min-w-48 flex-1 text-[12.5px] text-muted">Through the pooler (PgBouncer): for many short connections. In transaction mode, session state does not carry over between transactions.</span>
                  </div>
                {/if}
                {#if d.replicas && (l.on || l.ro?.on)}
                  <div class="flex basis-full flex-wrap items-center gap-3 border-t border-line pt-3">
                    <Toggle bind:checked={l.ro.on} label="Read-only URL of {d.name}" />
                    <span class="min-w-48 flex-1 text-[12.5px] text-muted">Read-only URL: a streaming replica, for reports and heavy reads.</span>
                    {#if l.ro.on}
                      <label class="sr-only" for="dbro-{d.id}">Variable for the replicas of {d.name}</label>
                      <input id="dbro-{d.id}" class="input mono h-9 w-48 text-[13px]" bind:value={l.ro.env} />
                    {/if}
                  </div>
                {/if}
                {#if l.on}
                  {#if l.adv}
                    <div id="dbparts-{d.id}" class="basis-full border-t border-line pt-3">
                      <p class="text-[12.5px] text-muted">For apps that do not read a URL: put parts of the connection into their own variables, next to <span class="mono">{l.env || 'the URL'}</span>. Leave empty what the app does not need.</p>
                      <div class="mt-3 grid gap-x-3 gap-y-2 sm:grid-cols-2 lg:grid-cols-3">
                        {#each linkParts.filter((p) => !p.kinds || p.kinds.includes(d.kind)) as p (p.k)}
                          {@const eid = `dbpart-${d.id}-${p.k}`}
                          {@const e = err(`link.${d.id}.${p.k}`)}
                          <div>
                            <label for={eid} class="mb-1 block text-[12px] font-medium text-muted">{p.k}</label>
                            <input id={eid} class="input mono h-9 text-[13px]" bind:value={l.parts[p.k]} placeholder={p.hint} autocomplete="off" spellcheck="false"
                              aria-invalid={!!e} aria-describedby={e ? `${eid}-err` : undefined} />
                            {#if e}<p id="{eid}-err" class="mt-1 text-[11.5px] text-bad">{e}</p>{/if}
                          </div>
                        {/each}
                      </div>
                    </div>
                  {/if}
                {/if}
              </div>
            {/if}
          {:else}
            {#if !newDb}<p class="col-span-full rounded-xl border border-dashed border-line-strong px-4 py-3 text-[13px] text-muted">There is no database in this environment yet. Add one here: it is created when you save, before the app.</p>{/if}
          {/each}
          {#if newDb}
            {@const nk = dbKind[newDb.kind]}
            {@const comp = linkCompanions(newDb.kind, newDb.env.trim())}
            <div class="col-span-full rounded-xl border border-accent/50 bg-accent/[.04] p-3" role="group" aria-labelledby="nd-title">
              <div class="flex items-center gap-3">
                <span aria-hidden="true" class="mono flex size-8 items-center justify-center rounded-lg text-[11px] font-bold text-white" style="background:{nk?.color ?? '#64748b'}">{nk?.short ?? '?'}</span>
                <div class="min-w-0 flex-1"><h3 id="nd-title" class="text-[14px] font-medium">New {nk?.service ? 'service' : 'database'}</h3><p class="text-[12px] text-faint">Created when you save, before the app{nk?.noBackup ? '' : ', with daily backups'}; change it later on its page.</p></div>
                <button type="button" class="btn-ghost h-8 px-2 text-[12.5px]" onclick={() => (newDb = null)} aria-label="Remove the new add-on"><Icon name="x" class="size-3.5" /></button>
              </div>
              <div class="mt-3 grid gap-x-3 gap-y-2 sm:grid-cols-2 lg:grid-cols-4">
                <div>
                  <label for="nd-kind" class="mb-1 block text-[12px] font-medium text-muted">Engine</label>
                  <select id="nd-kind" class="input h-9 text-[13px]" value={newDb.kind} onchange={(e) => newDbKind(e.currentTarget.value)}>
                    {#each Object.entries(dbKind) as [kk, v] (kk)}<option value={kk}>{v.label}</option>{/each}
                  </select>
                </div>
                <div>
                  <label for="nd-ver" class="mb-1 block text-[12px] font-medium text-muted">Version <span class="font-normal text-faint">optional</span></label>
                  <input id="nd-ver" class="input mono h-9 text-[13px]" bind:value={newDb.version} placeholder={dbDefaults[newDb.kind]?.version} autocomplete="off" spellcheck="false" />
                </div>
                <div>
                  <label for="nd-name" class="mb-1 block text-[12px] font-medium text-muted">Database name</label>
                  <input id="nd-name" class="input mono h-9 text-[13px]" bind:value={newDb.name} maxlength="30" autocomplete="off" spellcheck="false"
                    aria-invalid={!!err('link.new.name')} aria-describedby={err('link.new.name') ? 'nd-name-err' : undefined} />
                  {#if err('link.new.name')}<p id="nd-name-err" class="mt-1 text-[11.5px] text-bad">{err('link.new.name')}</p>{/if}
                </div>
                <div>
                  <label for="nd-env" class="mb-1 block text-[12px] font-medium text-muted">Variable</label>
                  <input id="nd-env" class="input mono h-9 text-[13px]" bind:value={newDb.env} autocomplete="off" spellcheck="false"
                    aria-invalid={!!err('link.new.env')} aria-describedby={err('link.new.env') ? 'nd-env-err' : undefined} />
                  {#if err('link.new.env')}<p id="nd-env-err" class="mt-1 text-[11.5px] text-bad">{err('link.new.env')}</p>{/if}
                </div>
              </div>
              {#if comp.length}<p class="mt-2 text-[12px] text-faint">Also sets <span class="mono">{comp.join(', ')}</span>.</p>{/if}
            </div>
          {:else}
            <button type="button" class="btn-outline col-span-full h-9 justify-self-start" onclick={addNewDb}><Icon name="plus" class="size-3.5" />New add-on</button>
          {/if}
        </div>
      </section>

      <!-- Env -->
      <section id="sec-env" class="card scroll-mt-20 p-5 sm:p-6" aria-labelledby="h-env">
        <div>
          <h2 id="h-env" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Environment variables</h2>
          <HelpLink class="ml-1" key="app.env" />
        </div>
        <p class="mt-1 text-[13px] text-muted">Stored encrypted; values are not shown again after saving.{#if envMode === 'replace'} <b class="font-medium">Insert reference</b> takes a value from a database, another app or a secret store.{/if}</p>
        {#if groupsAvail.length || envGroups.length}
          <div class="mt-4">
            <p class="text-[13px] font-medium">Env groups</p>
            <p class="mt-0.5 text-[12.5px] text-muted">Shared variables of the project (<a class="text-accent hover:underline" href={href.project(where.project, 'env', 'env-groups')}>project settings</a>). The app's own variables win; of two groups, the later one.</p>
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each [...new Set([...envGroups, ...groupsAvail])] as g (g)}
                {@const n = envGroups.indexOf(g)}
                <button type="button" aria-pressed={n >= 0} onclick={() => toggleGroup(g)}
                  class="flex h-8 items-center gap-1.5 rounded-lg border px-3 text-[13px] font-medium {n >= 0 ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">
                  {#if n >= 0}<span class="text-[11px] tabular-nums">{n + 1}</span>{:else}<Icon name="plus" class="size-3" />{/if}<span class="mono">{g}</span>
                  {#if !groupsAvail.includes(g)}<span class="text-[11px] text-bad">missing</span>{/if}
                </button>
              {/each}
            </div>
          </div>
        {/if}
        {#if editing && envKeys.length}
          <div class="mt-4 flex flex-wrap gap-1.5">{#each envKeys as k}<span class="chip mono"><Icon name="key" class="size-3" />{k}</span>{/each}</div>
          <div class="mt-4 flex flex-wrap gap-1.5" role="radiogroup" aria-label="What to do with variables">
            {#each [['keep', 'Keep'], ['replace', 'Replace all'], ['clear', 'Remove all']] as [m, l]}
              <button type="button" role="radio" aria-checked={envMode === m}
                onclick={() => { envMode = m; if (m === 'replace' && !envRows.some((r) => r.k)) envRows = envKeys.map((k) => ({ k, v: '' })) }}
                class="h-8 rounded-lg border px-3 text-[13px] font-medium {envMode === m ? (m === 'clear' ? 'border-bad bg-bad/10 text-bad' : 'border-accent bg-accent/10 text-accent') : 'border-line text-muted hover:text-ink'}">{l}</button>
            {/each}
          </div>
        {/if}
        {#if envMode === 'replace'}
          {#if editing && envKeys.length}<p class="mt-3 text-[12.5px] text-warn">Saving replaces all variables with the ones below. The API never returns values, so fill them in.</p>{/if}
          <div class="mt-4 space-y-2">
            {#each envRows as r, i}
              <div class="grid grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)_auto] gap-2">
                <input class="input mono" bind:value={r.k} placeholder="KEY" aria-label="Variable name" onpaste={(e) => pasteEnv(e, i)} aria-invalid={!!err(`env${i}`)} />
                <input id="envv-{i}" class="input mono" onfocus={() => (lastEnvRow = i)} bind:value={r.v} placeholder="value" aria-label="Value of {r.k}" autocomplete="off" />
                <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove variable" onclick={() => (envRows.length > 1 ? envRows.splice(i, 1) : (envRows[0] = { k: '', v: '' }))}><Icon name="x" /></button>
                {#if err(`env${i}`)}<p class="col-span-3 -mt-1 text-[12px] text-bad">{err(`env${i}`)}</p>{/if}
                {#if r.v?.includes('${{')}<div class="col-span-3 -mt-1"><RefWarn value={r.v} {refs} self={name} /></div>{/if}
                {#if credHint(r.k, r.v)}
                  <p class="col-span-3 -mt-1 flex flex-wrap items-center gap-x-2 text-[12px] text-warn"><Icon name="key" class="size-3" />Looks like {credHint(r.k, r.v)}: treated as a secret (masked in output, stale secret reminders).
                    <button type="button" class="font-medium underline" onclick={() => (secretKeys = [...secretKeys, r.k])}>Confirm</button>
                    <button type="button" class="font-medium underline" onclick={() => (notSecretKeys = [...notSecretKeys, r.k])}>Not a secret</button></p>
                {/if}
              </div>
            {/each}
          </div>
          <div class="mt-3 flex flex-wrap items-center gap-3">
            <button type="button" class="btn-ghost" onclick={() => envRows.push({ k: '', v: '' })}><Icon name="plus" class="size-3.5" />Variable</button>
            <RefPicker project={where.project} environment={where.environment} self={name} target="envv-{lastEnvRow}" label="Insert reference" oninsert={(v) => { if (envRows[lastEnvRow]) envRows[lastEnvRow].v = v }} />
            <span class="text-[12px] text-faint">Tip: paste a whole <code class="mono">.env</code> into a KEY field.</span>
          </div>
        {:else if envMode === 'clear'}
          <p class="mt-3 text-[13px] text-bad">After saving, the app will have no variables of its own.</p>
        {/if}
        {#if all || secretKeys.length || notSecretKeys.length}<div class="mt-5 grid gap-5 sm:grid-cols-2">
          <Field label="Secret keys" id="f-seck" hint="Always secrets: masked in output and in stale secret reminders. KEY, or service:KEY.">
            <TagInput id="f-seck" bind:values={secretKeys} lower={false} max={200} mono placeholder="PUBLIC_ID" validate={(k) => secretKeyError(k, secretKeys, notSecretKeys)} />
          </Field>
          <Field label="Not secret keys" id="f-nseck" hint="Never secrets, though a pattern names them or the value looks like a credential.">
            <TagInput id="f-nseck" bind:values={notSecretKeys} lower={false} max={200} mono placeholder="DEMO_TOKEN" validate={(k) => secretKeyError(k, notSecretKeys, secretKeys)} />
          </Field>
        </div>{/if}
        {#if all}<div class="mt-5" id="sec-env-schema">
          <p class="text-[13px] font-medium">Env schema</p>
          <p class="mt-0.5 mb-2 text-[12.5px] text-muted">Keys the app needs and their formats, checked on every save. A save that leaves a required key missing is refused; an invalid value is a warning. Values from references and links are checked for presence only.</p>
          <EnvSchemaEditor bind:rows={schema} />
        </div>{/if}
      </section>

      {#if all}
      <!-- Backup -->
      <section id="sec-backup" class="card scroll-mt-20 p-5 sm:p-6" aria-labelledby="h-bk">
        <div>
          <h2 id="h-bk" tabindex="-1" class="inline text-[16px] font-semibold focus:outline-none">Backup</h2>
          <HelpLink class="ml-1" key="app.backup" />
        </div>
        <p class="mt-1 text-[13px] text-muted">The services' volumes, or data outside flotila. Databases created in flotila have their own backups.</p>
        <div class="mt-4">
          <Choice label="What to back up" pairs bind:value={backup.kind} options={[
            { value: '', title: 'Nothing', sub: 'No backup', icon: 'x' },
            { value: 'volumes', title: 'Service volumes', sub: 'Every volume via restic', icon: 'shield' },
            { value: 'postgres', title: 'External Postgres', sub: 'pg_dump via URL', icon: 'db' },
            { value: 'volume', title: 'Host directory', sub: 'Files via restic', icon: 'layers' },
          ]} />
        </div>
        {#if backup.kind && sys.info?.backup_repository === false}
          <p role="alert" class="mt-4 flex items-start gap-2 rounded-lg border border-bad/40 bg-bad/5 p-3 text-[12.5px] text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>No backup repository is set up, so this backup fails until there is one. {#if can.admin()}<a class="font-medium underline" href={href.system()}>Set it up on the System page</a>.{:else}Ask an admin to set it up on the System page.{/if}</span></p>
        {/if}
        {#if backup.kind}
          <div class="mt-5 grid gap-5 sm:grid-cols-2">
            {#if backup.kind === 'volumes'}
              <p class="text-[12.5px] text-muted sm:col-span-2 {err('bsource') ? '!text-bad' : ''}">{err('bsource') || 'Each service with volumes is backed up on its node while it runs (one snapshot per service). A restore stops the service, replaces its volumes and starts it again.'}</p>
            {:else}
            <div class="sm:col-span-2">
              <Field label={backup.kind === 'postgres' ? 'Postgres URL' : 'Host path'} id="f-bsrc" error={err('bsource')} hint={hadBackup ? 'Leave empty to keep it (the value is never shown).' : ''}>
                <input id="f-bsrc" class="input mono" type={backup.kind === 'postgres' ? 'password' : 'text'} bind:value={backup.source} autocomplete="off"
                  placeholder={hadBackup ? 'unchanged' : backup.kind === 'postgres' ? 'postgres://user:pass@host/db' : '/srv/data'} aria-invalid={!!err('bsource')} />
              </Field>
            </div>
            {/if}
            <Field label="Schedule" id="f-bsch" hint="Cron expression in UTC.">
              <input id="f-bsch" class="input mono" bind:value={backup.schedule} placeholder="0 3 * * *" />
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each schedules as sc}<button type="button" class="chip hover:text-ink {backup.schedule === sc.cron ? '!border-accent !text-accent' : ''}" onclick={() => (backup.schedule = sc.cron)}>{sc.label}</button>{/each}
              </div>
            </Field>
            <Field label="Keep daily backups" id="f-bkeep"><Stepper id="f-bkeep" bind:value={backup.keep_daily} min={1} max={365} suffix="days" /></Field>
            {#if backup.kind === 'volumes'}
              <Field label="Restore drill schedule" id="f-bdrill" hint="Cron. Restores the latest snapshots into a scratch directory and compares them; empty: no drill.">
                <input id="f-bdrill" class="input mono" bind:value={backup.drill} placeholder="none" />
                <div class="mt-2 flex flex-wrap gap-1.5">
                  {#each [{ label: 'Weekly (Sunday 5:00)', cron: '0 5 * * 0' }, { label: 'Off', cron: '' }] as sc}<button type="button" class="chip hover:text-ink {backup.drill === sc.cron ? '!border-accent !text-accent' : ''}" onclick={() => (backup.drill = sc.cron)}>{sc.label}</button>{/each}
                </div>
              </Field>
            {/if}
          </div>
        {/if}
      </section>
      {/if}
      {#if !all}
        <div class="flex flex-wrap items-center gap-3 rounded-2xl border border-dashed border-line-strong px-5 py-4">
          <p class="row-text text-[13px] text-muted">That is all most apps need. Instances, health checks, commands, volumes, cron jobs, backups and more have good defaults and can be set now or later.</p>
          <button type="button" class="btn-outline" id="f-all" onclick={() => (all = true)}><Icon name="settings" class="size-3.5" />Show all settings</button>
        </div>
      {/if}
    </div>
  </div>

  <div class="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/80 backdrop-blur-xl lg:left-[260px]">
    <div class="mx-auto flex max-w-[1400px] flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 sm:px-6 lg:px-10">
      {#if tried && Object.keys(errors).length}
        <span class="flex items-center gap-1.5 text-[13px] text-bad"><Icon name="alert" class="size-3.5" />Fix {Object.keys(errors).length} {Object.keys(errors).length === 1 ? 'error' : 'errors'}</span>
      {:else}
        <span class="hidden text-[13px] text-faint sm:block">{mode === 'git' ? 'Saving starts a build, then deploys it.' : mode === 'follow' ? "Saving deploys that app's current build." : mode === 'upload' ? 'Saving creates the app; the first upload builds and deploys it.' : 'Saving deploys the app (rolling update).'}</span>
      {/if}
      <FitCheck id={() => id ?? (name ? `${where.project}--${where.environment}--${name}` : '')} spec={body} off={Object.keys(errors).length > 0 || mode === 'upload'} />
      <ShowAsCode kind="app" id={() => id ?? `${where.project}--${where.environment}--${name}`} spec={body} class="btn-ghost ml-auto" />
      <a href={back} class="btn-ghost">Cancel</a>
      <button type="submit" class="btn-primary h-9 px-4 max-sm:flex-1" disabled={saving}>
        <Icon name="rocket" class="size-3.5" />{saving ? (savingStep || 'Saving…') : editing && !newDb ? 'Review and deploy' : editing ? 'Save and deploy' : 'Create and deploy'}
      </button>
    </div>
  </div>
</form>
<ConflictDialog bind:open={conflict} kind="app" {name} busy={saving} onreload={reload} onoverwrite={overwrite} />
<ReviewChanges bind:open={reviewOpen} {review} busy={saving} onsave={() => save(null, true)} />
{/if}
