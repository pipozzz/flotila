<script>
  // ⌘K / Ctrl+K: jump anywhere, run quick actions. ARIA combobox + listbox.
  // Typed text is searched on the server (GET /api/search: everything the
  // caller can see, ranked); pages and actions are matched here. Opened
  // results are kept as recent items in localStorage. A group at the top
  // acts on the page open now (an app, a database, an environment or a
  // project); "." opens the palette with that group alone. The window's
  // other shortcuts (lib/shortcuts.js: "g o", "g l", …, "?") live here too.
  import { isDemo } from '../lib/demo.js'
  import Icon from './Icon.svelte'
  import Health from './Health.svelte'
  import Modal from './Modal.svelte'
  import { fleet, can, refresh } from '../lib/data.svelte.js'
  import ShortcutHelp from './ShortcutHelp.svelte'
  import { href, go, route } from '../lib/router.svelte.js'
  import { pageContext, jump, typing, dialogOpen } from '../lib/shortcuts.js'
  import { appHealth, dbHealth, dbKind, dbNoun, ago } from '../lib/format.js'
  import { theme, setTheme, setAppearance, smooth, isHighContrast } from '../lib/theme.svelte.js'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { navSections, allowed, setUp } from '../lib/nav.js'
  import { settingsPages } from '../lib/projectSettings.js'
  import { showWhatsNew } from '../lib/whatsnew.svelte.js'
  import { pins, isPinned, togglePin, recents, remember, forgetRecent, reloadRecent, pinUrl, pinLabel } from '../lib/pins.svelte.js'
  import { docsUrl } from '../lib/help.js'

  let { open = $bindable(false), onlogout } = $props()
  let q = $state('')
  let ctxOnly = $state(false) // opened with "." : this page's actions only
  let helpOpen = $state(false)
  let active = $state(0)
  let input = $state()
  let listEl = $state()

  // Server results of the last answered query; a newer query keeps them
  // until its own answer (no flicker while typing).
  let remote = $state({ q: '', results: [], failed: false })
  let searching = $state(false)
  let seq = 0
  $effect(() => {
    const query = q.trim()
    if (!open || !query) { searching = false; return }
    const n = ++seq
    searching = true
    const t = setTimeout(() => {
      api.search(query.slice(0, 100), 30)
        .then((r) => { if (n === seq) remote = { q: query, results: r?.results ?? [], failed: false } })
        .catch(() => { if (n === seq) remote = { q: query, results: [], failed: true } })
        .finally(() => { if (n === seq) searching = false })
    }, 150)
    return () => clearTimeout(t)
  })

  // The docs index (titles, headings, first sentences of docs/guide and
  // docs/reference, built with the UI: web/docs-index.js), loaded the
  // first time the palette opens; results open flotila.dev in a new tab.
  // Without it (a failed chunk) the palette works as before.
  let docs = $state([])
  let docsAsked = false
  function loadDocs() {
    if (docsAsked) return
    docsAsked = true
    import('virtual:docs-index').then((m) => { docs = m.default ?? [] }).catch(() => {})
  }
  function docResults(query) {
    if (query.length < 2 || !docs.length) return []
    const words = query.split(/\s+/).filter(Boolean)
    const rank = (text, ctx) => {
      const s = score(text, query)
      if (s > 10) return s
      const hay = `${ctx} ${text}`.toLowerCase()
      return words.length > 1 && words.every((w) => hay.includes(w)) ? 25 : 0
    }
    const out = []
    for (const p of docs) {
      const ps = rank(p.t, '')
      if (ps) out.push({ s: ps + 5, title: p.t, sub: p.s || 'flotila.dev', doc: p.p })
      for (const [id, text] of p.h) {
        const hs = rank(text, p.t)
        if (hs) out.push({ s: hs, title: text, sub: p.t, doc: `${p.p}#${id}` })
      }
    }
    return out.sort((a, b) => b.s - a.s).slice(0, 6).map((d) => ({
      group: 'Docs', icon: 'help', title: d.title, sub: `flotila.dev · ${d.sub}`,
      run: () => window.open(docsUrl(d.doc), '_blank', 'noopener'),
    }))
  }

  // Recent items (newest first, per browser) and pins (per user, on the
  // server): lib/pins.svelte.js, shared with the sidebar.
  const recent = $derived(recents.items)

  const types = {
    app: { group: 'Apps', icon: 'box' },
    addon: { group: 'Add-ons', icon: 'db' },
    project: { group: 'Projects', icon: 'grid' },
    environment: { group: 'Environments', icon: 'layers' },
    service: { group: 'Services', icon: 'cpu' },
    domain: { group: 'Domains', icon: 'globe' },
    status_page: { group: 'Status pages', icon: 'list' },
    check: { group: 'Uptime checks', icon: 'clock' },
    note: { group: 'Notes', icon: 'list' },
    team: { group: 'Teams', icon: 'users' },
    user: { group: 'Users', icon: 'users' },
  }
  const appOf = (id) => fleet.apps.find((a) => a.id === id)
  const dbOf = (id) => fleet.dbs.find((d) => d.id === id)
  // An entity (a search result or a recent one) as a palette item.
  function entity(r, group) {
    const t = types[r.type] ?? { group: 'Results', icon: 'search' }
    const a = r.type === 'app' && appOf(r.id), d = r.type === 'addon' && dbOf(r.id)
    return { group: group ?? t.group, icon: t.icon, title: r.title, sub: r.subtitle, entity: r,
      health: a ? appHealth(a) : d ? dbHealth(d) : undefined, run: () => { remember(r); go(r.url) } }
  }

  // A confirmation (or one value: a count, KEY=value) for an action
  // started from the palette, in a Modal: { title, text, detail, confirm,
  // icon, danger, input: { label, value, type, min, max, hint },
  // check(value) → error, run(value) }. loading while it is read.
  let ask = $state(null)
  let askOpen = $state(false)
  let askValue = $state('')
  let askError = $state('')
  let busy = $state(false)
  function confirmThen(a) { ask = a; askValue = a.input?.value ?? ''; askError = ''; askOpen = true }
  async function confirmAsk(e) {
    e?.preventDefault()
    const a = ask
    if (!a?.run || busy) return
    const v = a.input?.type === 'number' ? String(askValue ?? '').trim() : String(askValue ?? '')
    askError = a.check?.(v) ?? ''
    if (askError) return
    busy = true
    try {
      await a.run(v)
      askOpen = false
    } catch (err) {
      if (err.held) askOpen = false
      else askError = err.message
    } finally { busy = false }
  }
  const redeployAsk = (r) => ({
    title: `Redeploy ${r.title}?`, icon: 'rotate', confirm: 'Redeploy',
    text: 'Every instance is replaced, one by one, like a deploy of the same settings; an image tagged latest is pulled again.', detail: r.id,
    run: async () => {
      await api.patchApp(r.id, { restarted: new Date().toISOString() })
      toast(`Redeploy of ${r.title} started`)
      go(href.app(r.id, 'deploys'))
    },
  })
  // Go to a page, then focus (and show) a heading of it when it has one.
  function goFocus(to, focus) {
    go(to)
    if (!focus) return
    let tries = 0
    const step = () => {
      const h = document.getElementById(focus)
      if (!h) { if (++tries < 40) setTimeout(step, 50); return }
      h.tabIndex = -1; h.focus({ preventScroll: true }); h.scrollIntoView({ block: 'start', behavior: smooth() })
    }
    setTimeout(step, 60)
  }
  const consoleKinds = ['postgres', 'mysql', 'mariadb', 'redis', 'valkey']
  // Quick actions for the best app and database results.
  function actionsFor(results) {
    const out = []
    for (const r of results.filter((x) => x.type === 'app').slice(0, 2)) {
      out.push({ group: 'Quick actions', icon: 'logs', title: `Logs: ${r.title}`, sub: r.subtitle, run: () => { remember(r); go(href.app(r.id, 'logs')) } })
      if (can.deploy(r.id)) {
        out.push({ group: 'Quick actions', icon: 'rotate', title: `Redeploy: ${r.title}`, sub: 'replace every instance, like a deploy', run: () => confirmThen(redeployAsk(r)) })
        out.push({ group: 'Quick actions', icon: 'terminal', title: `Shell: ${r.title}`, sub: r.subtitle, run: () => { remember(r); go(href.app(r.id, 'shell')) } })
      }
    }
    for (const r of results.filter((x) => x.type === 'addon').slice(0, 2))
      if (consoleKinds.includes(dbOf(r.id)?.kind) && can.deploy(r.id))
        out.push({ group: 'Quick actions', icon: 'code', title: `SQL console: ${r.title}`, sub: r.subtitle, run: () => { remember(r); go(href.db(r.id, 'console')) } })
    return out
  }

  // ---- this page's actions ----
  const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
  const path = (id) => id.replaceAll('--', '/')
  // Roll back: the newest deploy before the current one with another image
  // (deploy history), as its build for a git app, else its image.
  async function rollbackAsk(a) {
    const name = a?.name ?? path(ctx.id), id = ctx.id
    confirmThen({ title: `Roll back ${name}?`, icon: 'rotate', loading: true, text: 'Reading the deploy history…' })
    const mine = ask
    try {
      const list = await api.appDeploys(id)
      if (ask !== mine) return // another action asked since
      const i = Math.max(0, list.findIndex((d) => d.current))
      const cur = list[i]
      const prev = list.slice(i + 1).find((d) => d.image && d.image !== cur?.image)
      const git = !!a?.builds
      if (!prev || (git && !prev.build)) {
        ask = { title: `Roll back ${name}?`, icon: 'rotate', text: git ? 'No earlier deploy of another build is recorded. The Deploys tab lists what each deploy changed.' : 'No earlier deploy with another image is recorded. The Deploys tab lists what each deploy changed.' }
        return
      }
      ask = {
        title: `Roll back ${name}?`, icon: 'rotate', confirm: 'Roll back', danger: true,
        text: `Goes back to deploy #${prev.seq} from ${ago(prev.time)}${prev.by ? ` by ${prev.by}` : ''}${git ? ` (build #${prev.build})` : ''}: every instance is replaced with its image. Other settings stay as they are now.`,
        detail: prev.image,
        run: async () => {
          if (git) await api.deploy(id, prev.build)
          else await api.patchApp(id, { image: prev.image })
          toast(`Rolling ${name} back to deploy #${prev.seq}`)
          go(href.app(id, 'deploys'))
        },
      }
    } catch (e) {
      if (ask === mine) ask = { title: `Roll back ${name}?`, icon: 'rotate', text: e.message }
    }
  }
  const ctx = $derived(pageContext(route.current))
  // Pin or unpin the page's object (sidebar and palette, every browser).
  const pinItem = (group, type, id, title, what) => pins.available && ({ group, icon: 'pin',
    title: isPinned(type, id) ? `Unpin this ${what}` : `Pin this ${what}`, sub: isPinned(type, id) ? 'take it out of the sidebar' : 'keep it at the top of the sidebar',
    run: () => togglePin({ type, id, title }) })
  const context = $derived.by(() => {
    const out = []
    const pin = (...a) => { const it = pinItem(...a); if (it) out.push(it) }
    if (ctx.kind === 'app') {
      const a = ctx.app, id = ctx.id, name = a?.name ?? path(id), group = `This app: ${name}`
      const it = (icon, title, run, sub) => out.push({ group, icon, title, sub, run })
      const tab = (icon, title, t, focus) => it(icon, title, () => goFocus(href.app(id, t), focus))
      pin(group, 'app', id, name, 'app')
      if (can.deploy(id)) {
        if (!a?.from_app) it('rotate', 'Roll back to the previous deploy', () => rollbackAsk(a), 'confirm first: the previous image, settings stay')
        it('rotate', 'Redeploy', () => confirmThen(redeployAsk({ id, title: name })), 'replace every instance, like a deploy')
        it('rotate', 'Restart', () => confirmThen({
          title: `Restart ${name}?`, icon: 'rotate', confirm: 'Restart', danger: true,
          text: 'Every running instance is restarted in place with the same version; nothing is deployed. Requests can fail while an instance restarts.', detail: id,
          run: async () => { await api.restartApp(id); toast(`Restarting ${name}`) },
        }), 'restart the instances in place')
        if (a?.paused) it('play', 'Resume', async () => {
          try { await api.resumeApp(id); toast(`Resuming ${name}`); refresh() } catch (e) { if (!e.held) toast(e.message, 'bad') }
        }, 'start the services with the counts they had')
        else it('pause', 'Pause', () => confirmThen({
          title: `Pause ${name}?`, icon: 'pause', confirm: 'Pause', danger: true,
          text: 'Every service is scaled to 0 and its domains show the maintenance page until you resume it. Volumes, databases and backups stay. (To suspend its cron jobs too, use Pause on the app page.)', detail: id,
          run: async () => { await api.pauseApp(id, false); toast(`${name} paused`); refresh() },
        }), 'scale every service to 0 until resumed')
        for (const sv of a?.services ?? []) it('scale', `Scale ${sv.name}…`, () => confirmThen({
          title: `Scale ${sv.name}`, icon: 'scale', confirm: 'Scale',
          text: `How many instances of ${sv.name} should run? A rolling deploy changes the count; autoscaling, if on, keeps its own bounds.`,
          input: { label: 'Instances', type: 'number', min: 0, max: 100, value: String(sv.count ?? 1) },
          check: (v) => (/^\d+$/.test(v) && +v <= 100 ? '' : 'A whole number from 0 to 100.'),
          run: async (v) => {
            await api.patchApp(id, { services: { [sv.name]: { count: +v } } })
            toast(`${name}: ${sv.name} scaled to ${v}`); refresh()
          },
        }), `${sv.running ?? 0} of ${sv.count ?? 0} running`)
        it('key', 'Set an env variable…', () => confirmThen({
          title: `Set an env variable of ${name}`, icon: 'key', confirm: 'Set and deploy',
          text: 'One change of the app\'s env (other keys stay), then a rolling deploy. The value is never shown again.',
          input: { label: 'KEY=value', type: 'text', value: '', placeholder: 'FEATURE_X=on', hint: 'Letters, digits and _ in the key; everything after the first = is the value.' },
          check: (v) => {
            const k = v.split('=', 1)[0].trim()
            if (!v.includes('=')) return 'Write it as KEY=value.'
            return ENV_KEY.test(k) ? '' : 'The key: a letter or _ first, then letters, digits or _ (64 at most).'
          },
          run: async (v) => {
            const i = v.indexOf('='), k = v.slice(0, i).trim()
            await api.patchApp(id, { env: { [k]: v.slice(i + 1) } })
            toast(`${k} set on ${name}: deploying`)
          },
        }), 'KEY=value, one change')
      }
      for (const d of (a?.domains ?? []).slice(0, 3)) {
        const url = `https://${d}`
        if (!isDemo) it('globe', `Open ${url}`, () => window.open(url, '_blank', 'noopener'))
        it('copy', `Copy ${url}`, async () => {
          try { await navigator.clipboard.writeText(url); toast('URL copied') } catch { toast('Copying is not allowed here', 'bad') }
        })
      }
      tab('logs', 'Logs', 'logs')
      tab('alert', 'Diagnose', 'diagnose')
      tab('rollout', 'Deploys', 'deploys')
      tab('activity', 'Activity', 'activity')
      tab('alert', 'Errors', 'errors')
      if (can.deploy(id)) tab('terminal', 'Shell', 'shell')
      if (a?.builds) tab('hammer', 'Builds', 'builds')
      tab('chart', 'Metrics', 'overview', 'h-m')
      tab('settings', 'Settings', 'config')
      if (can.deploy(id)) it('settings', 'Edit', () => go(href.editApp(id)), 'image, services, domains, env')
    } else if (ctx.kind === 'db') {
      const d = ctx.db, id = ctx.id, name = d?.name ?? path(id), kind = d?.kind, group = `This ${dbNoun(kind)}: ${name}`
      const it = (icon, title, run, sub) => out.push({ group, icon, title, sub, run })
      pin(group, 'addon', id, name, dbNoun(kind))
      const copy = (cmd, what) => async () => {
        try { await navigator.clipboard.writeText(cmd); toast(`${what} copied`) } catch { toast('Copying is not allowed here', 'bad') }
      }
      const tunnel = `flotila proxy ${path(id)}`
      it('copy', 'Copy the connection command', copy(tunnel, 'Command'), `${tunnel}: a local port tunnelled to it`)
      if (['postgres', 'mysql', 'mariadb'].includes(kind)) {
        const c = `flotila addon connect ${path(id)}`
        it('copy', 'Copy the command for a temporary login', copy(c, 'Command'), `${c}: your own user for a while`)
      }
      if (consoleKinds.includes(kind) && can.deploy(id)) it('code', 'SQL console', () => go(href.db(id, 'console')))
      const backups = !dbKind[kind]?.noBackup
      if (backups && d?.backup && can.deploy(id)) it('upload', 'Back up now', async () => {
        try { await api.backupNow(id); toast('Backup started: the snapshot shows up in Backups when it is done') } catch (e) { toast(e.message, 'bad') }
      }, 'a snapshot now, besides the schedule')
      if (backups) it('shield', 'Backups', () => go(href.db(id, 'backups')), 'snapshots and restore')
      it('logs', 'Logs', () => go(href.db(id, 'logs')))
      if (can.deploy(id)) it('settings', 'Edit', () => go(href.editDB(id)), 'version, resources, backups, settings')
    } else if (ctx.kind === 'env' || ctx.kind === 'project') {
      const p = fleet.projects.find((x) => x.name === ctx.project)
      const envs = ctx.kind === 'env' ? [ctx.env] : p?.environments ?? []
      if (ctx.kind === 'env') pin(`This environment: ${ctx.project} / ${ctx.env}`, 'environment', `${ctx.project}/${ctx.env}`, ctx.env, 'environment')
      else pin(`This project: ${ctx.project}`, 'project', ctx.project, ctx.project, 'project')
      if (can.deploy(ctx.project))
        for (const e of envs) {
          const group = ctx.kind === 'env' ? `This environment: ${ctx.project} / ${e}` : `This project: ${ctx.project}`
          const where = ctx.kind === 'env' ? 'here' : `in ${e}`
          out.push({ group, icon: 'plus', title: `New app ${where}`, run: () => go(href.newApp(ctx.project, e)) })
          out.push({ group, icon: 'db', title: `New add-on ${where}`, run: () => go(href.newDB(ctx.project, e)) })
          out.push({ group, icon: 'template', title: `From a template ${where}`, run: () => go(href.fromTemplate(ctx.project, e)) })
        }
      if (ctx.kind === 'env' && can.admin(ctx.project)) out.push({ group: `This environment: ${ctx.project} / ${ctx.env}`, icon: 'settings', title: 'Project settings', run: () => go(href.project(ctx.project)) })
    }
    return out
  })

  // Pages and actions matched in the browser.
  const pages = $derived.by(() => {
    const nav = (icon, title, to) => ({ group: 'Go to', icon, title, run: () => go(to) })
    // The sidebar's pages (lib/nav.js), also those it leaves out because
    // their part is not set up, plus pages only reached from elsewhere.
    const extra = {
      rollouts: can.deployAny() ? [nav('plus', 'New rollout', href.newRollout())] : [],
      watches: can.deployAny() ? [nav('plus', 'New watch', href.newWatch())] : [],
      templates: [
        nav('code', 'Plan from file (flotila.yaml)', href.plan()),
        nav('branch', 'Deploy a git repository (detect its stack)', href.deployRepo()),
        nav('upload', 'Import from docker-compose', href.importCompose()),
        nav('upload', 'Import from a docker run command', href.importCompose('', '', 'docker-run')),
        nav('upload', 'Import from Heroku (Procfile, app.json)', href.importCompose('', '', 'heroku')),
        nav('upload', 'Import from Render (render.yaml)', href.importCompose('', '', 'render')),
        nav('upload', 'Import from Kubernetes (manifests, helm template)', href.importCompose('', '', 'kubernetes')),
      ],
    }
    const out = [nav('grid', 'Fleet overview', href.overview())]
    for (const sec of navSections)
      for (const it of sec.items) {
        if (!allowed(sec, it)) continue
        out.push({ ...nav(it.icon, it.find ?? it.title, it.to()), ...(setUp(it) || it.quiet ? {} : { sub: it.empty ? 'none yet (not in the sidebar)' : 'not set up yet (not in the sidebar)' }) })
        out.push(...(extra[it.id] ?? []))
      }
    out.push(
      ...fleet.projects.filter((p) => can.admin(p.name)).map((p) => nav('settings', `Project settings: ${p.name}`, href.project(p.name))),
      nav('key', 'Account and API tokens', href.account()),
      nav('bell', 'Inbox', href.inbox()),
      // Sections and cards of project settings: found by typing only.
      ...settingsPages(fleet.projects.filter((p) => can.admin(p.name)).map((p) => p.name)),
    )
    for (const p of fleet.projects)
      for (const e of p.environments)
        if (can.deploy(p.name)) {
          out.push({ group: 'Create', icon: 'plus', title: `New app in ${p.name} / ${e}`, run: () => go(href.newApp(p.name, e)) })
          out.push({ group: 'Create', icon: 'db', title: `New add-on in ${p.name} / ${e}`, run: () => go(href.newDB(p.name, e)) })
          out.push({ group: 'Create', icon: 'upload', title: `Import docker-compose into ${p.name} / ${e}`, run: () => go(href.importCompose(p.name, e)) })
        }
    out.push(
      { group: 'Actions', icon: 'sun', title: 'Light theme', run: () => setTheme('light') },
      { group: 'Actions', icon: 'moon', title: 'Dark theme', run: () => setTheme('dark') },
      { group: 'Actions', icon: 'monitor', title: 'System theme', run: () => setTheme('system') },
      isHighContrast()
        ? { group: 'Actions', icon: 'eye', title: 'High contrast off', run: () => setAppearance({ contrast: 'normal' }) }
        : { group: 'Actions', icon: 'eye', title: 'High contrast on', run: () => setAppearance({ contrast: 'high' }) },
      theme.motion === 'reduce'
        ? { group: 'Actions', icon: 'activity', title: 'Allow motion (follow the system)', run: () => setAppearance({ motion: 'system' }) }
        : { group: 'Actions', icon: 'activity', title: 'Reduce motion', run: () => setAppearance({ motion: 'reduce' }) },
      ...(recent.length ? [{ group: 'Actions', icon: 'x', title: 'Clear recent items', run: forgetRecent }] : []),
      { group: 'Actions', icon: 'info', title: 'Keyboard shortcuts', sub: 'press ? anywhere', run: () => { helpOpen = true } },
      { group: 'Actions', icon: 'info', title: "What's new", sub: 'release notes of this release', run: () => showWhatsNew() },
      { group: 'Actions', icon: 'logout', title: 'Sign out', run: () => onlogout?.() },
    )
    return out
  })

  // Until the server answers (or when it cannot), the fleet's own apps,
  // databases and environments stand in.
  function localEntities(query) {
    const out = []
    for (const p of fleet.projects)
      for (const e of p.environments)
        out.push({ type: 'environment', id: `${p.name}/${e}`, title: `${p.name} / ${e}`, subtitle: 'environment', url: href.env(p.name, e) })
    for (const a of fleet.apps) out.push({ type: 'app', id: a.id, title: a.name, subtitle: `${a.project} / ${a.environment}`, url: href.app(a.id) })
    for (const d of fleet.dbs) out.push({ type: 'addon', id: d.id, title: d.name, subtitle: `${dbKind[d.kind]?.label ?? d.kind} · ${d.project} / ${d.environment}`, url: href.db(d.id) })
    return out.map((r) => ({ r, s: score(r.title, query) })).filter((x) => x.s > 0).sort((a, b) => b.s - a.s).slice(0, 20).map((x) => x.r)
  }

  // Subsequence match, scored: prefix > word start > anywhere.
  function score(title, query) {
    const hay = title.toLowerCase()
    if (!query) return 1
    if (hay.startsWith(query)) return 100
    const i = hay.indexOf(query)
    if (i >= 0) return 60 - Math.min(i, 30) + (/[\s/:(-]/.test(hay[i - 1]) ? 20 : 0)
    let j = 0
    for (const c of hay) if (c === query[j]) j++
    return j === query.length ? 10 : 0
  }

  const tail = ['Quick actions', 'Go to', 'Docs', 'Create', 'Actions']
  // Pinned items as palette entries (the page they open).
  const envOf = (p) => fleet.projects.find((x) => x.name === p)?.environments?.[0]
  const pinTypes = { log_search: { icon: 'logs' }, dashboard: { icon: 'chart' } }
  const pinned = $derived(pins.items.map((p) => {
    const [title, subtitle] = pinLabel(p)
    const r = { type: p.type, id: p.id, title, subtitle, url: pinUrl(p, envOf) }
    const e = entity(r, 'Pinned')
    return pinTypes[p.type] ? { ...e, icon: pinTypes[p.type].icon } : e
  }))
  const results = $derived.by(() => {
    const query = q.trim().toLowerCase()
    const here = query ? context.filter((it) => score(it.title, query) > 0) : context
    let list
    if (ctxOnly) list = here
    else if (!query) {
      list = [...here, ...pinned, ...recent.filter((r) => !isPinned(r.type, r.id)).map((r) => entity(r, 'Recent')), ...pages.filter((p) => p.group !== 'Create' && p.group !== 'Project settings')]
    } else {
      const found = remote.q.toLowerCase() === query && !remote.failed ? remote.results : localEntities(query)
      const local = pages.map((it) => ({ it, s: score(it.title, query) })).filter((x) => x.s > 0).sort((a, b) => b.s - a.s)
      const perGroup = {}
      list = [...here, ...pinned.filter((it) => score(it.title, query) > 0), ...found.map((r) => entity(r)), ...actionsFor(found),
        ...local.filter(({ it }) => (perGroup[it.group] = (perGroup[it.group] ?? 0) + 1) <= 8).map((x) => x.it), ...docResults(query)]
    }
    // One block per group: this page's actions first, result groups in the
    // order of their best match (the server ranks), then actions and pages.
    const head = context[0]?.group
    const rank = (g) => (g === head ? -1 : tail.includes(g) ? 1000 + tail.indexOf(g) : list.findIndex((it) => it.group === g))
    return list.map((it, i) => ({ it, i })).sort((a, b) => rank(a.it.group) - rank(b.it.group) || a.i - b.i).map((x) => x.it).slice(0, 60)
  })
  const grouped = $derived.by(() => {
    const g = []
    results.forEach((it, i) => {
      if (!g.length || g.at(-1).name !== it.group) g.push({ name: it.group, items: [] })
      g.at(-1).items.push({ it, i })
    })
    return g
  })

  $effect(() => { q; active = 0 })
  // Focus back where it was on close (the opener), or on the heading of
  // the page a result opened; never left on <body>.
  let opener = null, openedAt = '', wasOpen = false
  $effect(() => {
    if (open) {
      const a = document.activeElement
      opener = a instanceof HTMLElement && a !== document.body ? a : null
      openedAt = location.hash
      wasOpen = true
      q = ''; reloadRecent(); loadDocs(); queueMicrotask(() => input?.focus())
    } else if (wasOpen) { wasOpen = false; ctxOnly = false; restoreFocus() }
  })
  function restoreFocus() {
    const o = opener, at = openedAt
    opener = null
    let tries = 0
    const step = () => {
      const a = document.activeElement
      if (a && a !== document.body) return
      if (location.hash === at && o?.isConnected) { o.focus({ preventScroll: true }); return }
      const h = document.querySelector('main h1')
      if (h) { h.tabIndex = -1; h.focus({ preventScroll: true }) } else if (++tries < 20) setTimeout(step, 50)
    }
    setTimeout(step, 30)
  }
  // Only the field takes focus inside (results are picked with arrows).
  const trap = (e) => { if (e.key === 'Tab') { e.preventDefault(); input?.focus() } }
  $effect(() => {
    listEl?.querySelector(`[data-i="${active}"]`)?.scrollIntoView({ block: 'nearest' })
  })

  function run(it) { open = false; it.run() }
  function key(e) {
    // Backspace in an empty field leaves "this page only".
    if (ctxOnly && e.key === 'Backspace' && !q) { e.preventDefault(); ctxOnly = false; return }
    if (!results.length) { if (e.key === 'Escape') open = false; return }
    if (e.key === 'ArrowDown') { e.preventDefault(); active = (active + 1) % results.length }
    else if (e.key === 'ArrowUp') { e.preventDefault(); active = (active - 1 + results.length) % results.length }
    else if (e.key === 'Home' && e.ctrlKey) { e.preventDefault(); active = 0 }
    else if (e.key === 'End' && e.ctrlKey) { e.preventDefault(); active = results.length - 1 }
    else if (e.key === 'Enter' && results[active]) { e.preventDefault(); run(results[active]) }
    else if (e.key === 'Escape') { open = false }
  }
  const typeLabel = (t) => t.replace('_', ' ')

  // The window's shortcuts (lib/shortcuts.js). "g" waits a second for the
  // second key. None while typing, with a modifier, or under a dialog.
  let gAt = 0
  function globalKey(e) {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === 'k') {
      // Not over a native modal dialog: the palette would sit under it.
      if (!document.querySelector('dialog[open]')) { e.preventDefault(); ctxOnly = false; open = !open }
      return
    }
    if (open || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing || typing() || dialogOpen()) { gAt = 0; return }
    const g = gAt && Date.now() - gAt < 1000
    gAt = 0
    if (g) {
      const j = jump(e.key.toLowerCase(), route.current)
      if (j) { e.preventDefault(); goFocus(j.to, j.focus) }
      return
    }
    if (e.key === 'g') { gAt = Date.now(); return }
    if (e.key === '/') { e.preventDefault(); ctxOnly = false; open = true }
    else if (e.key === '.') { e.preventDefault(); ctxOnly = context.length > 0; open = true }
    else if (e.key === '?') { e.preventDefault(); helpOpen = true }
  }
</script>

<svelte:window onkeydown={globalKey} />

{#if open}
  <div class="fixed inset-0 z-50 flex items-start justify-center bg-black/40 p-4 pt-[12vh] backdrop-blur-sm max-sm:p-0" role="presentation"
    onmousedown={(e) => e.target === e.currentTarget && (open = false)}>
    <div class="animate-rise w-full max-w-xl overflow-hidden rounded-2xl border border-line bg-surface shadow-pop max-sm:h-dvh max-sm:max-w-none max-sm:rounded-none max-sm:border-0" role="dialog" aria-modal="true" aria-label="Command palette" tabindex="-1" onkeydown={trap}>
      <div class="flex items-center gap-3 border-b border-line px-4">
        <span class="text-faint"><Icon name="search" class="size-[18px]" /></span>
        {#if ctxOnly}<button type="button" tabindex="-1" class="chip shrink-0 !text-accent" title="Search everything (Backspace)" onclick={() => { ctxOnly = false; input?.focus() }}>{context[0]?.group}<Icon name="x" class="size-3" /></button>{/if}
        <input bind:this={input} bind:value={q} onkeydown={key} placeholder={ctxOnly ? 'Actions for this page…' : 'Search apps, databases, domains, checks, actions or docs…'} maxlength="100"
          class="h-14 flex-1 bg-transparent text-[16px] text-ink placeholder:text-faint focus:outline-none"
          role="combobox" aria-expanded="true" aria-controls="cmdk-list" aria-activedescendant={results.length ? `cmdk-${active}` : undefined} aria-autocomplete="list" />
        {#if searching}<span class="text-[11px] text-faint" aria-live="polite">searching…</span>{/if}
        <kbd class="rounded border border-line px-1.5 py-0.5 text-[11px] text-faint">esc</kbd>
      </div>
      <div bind:this={listEl} id="cmdk-list" role="listbox" aria-label="Results" class="max-h-[50vh] overflow-y-auto p-2 max-sm:max-h-[calc(100dvh-4rem)]">
        {#each grouped as g (g.name)}
          <div role="presentation" class="px-2 pb-1 pt-2 label">{g.name}</div>
          {#each g.items as { it, i } (i)}
            <div id="cmdk-{i}" data-i={i} role="option" aria-selected={i === active} tabindex="-1"
              onmousemove={() => (active = i)} onclick={() => run(it)} onkeydown={() => {}}
              class="flex cursor-pointer items-center gap-3 rounded-lg px-2.5 py-2 {i === active ? 'bg-surface-2' : ''}">
              <span class="flex size-7 items-center justify-center rounded-md border border-line bg-surface-2 text-muted {i === active ? 'text-accent' : ''}"><Icon name={it.icon} /></span>
              <span class="min-w-0 flex-1">
                <span class="block truncate text-[13.5px] text-ink">{it.title}</span>
                {#if it.sub}<span class="block truncate text-xs text-faint">{it.sub}</span>{/if}
              </span>
              {#if it.health}<Health health={it.health} label={false} />{/if}
              {#if it.entity && it.group === 'Recent'}<span class="text-xs text-faint">{typeLabel(it.entity.type)}</span>{/if}
              {#if i === active}<span class="text-faint"><Icon name="chevron" /></span>{/if}
            </div>
          {/each}
        {:else}
          <p class="px-3 py-10 text-center text-sm text-muted">{ctxOnly ? `No action of this page matches “${q}”.` : searching ? 'Searching…' : `Nothing found for “${q}”.`}</p>
        {/each}
      </div>
      <div class="flex items-center gap-4 border-t border-line px-4 py-2 text-[11px] text-faint">
        <span><kbd class="mono">↑↓</kbd> navigate</span><span><kbd class="mono">↵</kbd> open</span><span><kbd class="mono">/</kbd> or <kbd class="mono">⌘K</kbd> anywhere</span><span><kbd class="mono">.</kbd> this page</span>
        <button type="button" tabindex="-1" class="ml-auto hover:text-ink" onclick={() => { open = false; helpOpen = true }}><kbd class="mono">?</kbd> all shortcuts</button>
      </div>
    </div>
  </div>
{/if}

<Modal bind:open={askOpen} title={ask?.title ?? ''}>
  {#if ask}
    <form id="cmdk-ask" onsubmit={confirmAsk} novalidate>
      <p>{ask.text}</p>
      {#if ask.detail}<p class="mono mt-2 break-all text-[12.5px] text-ink">{ask.detail}</p>{/if}
      {#if ask.input}
        <label class="mt-3 block text-[12.5px] font-medium text-ink" for="cmdk-ask-input">{ask.input.label}</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="cmdk-ask-input" class="input mt-1 w-full {ask.input.type === 'text' ? 'mono' : ''}" type={ask.input.type} min={ask.input.min} max={ask.input.max}
          placeholder={ask.input.placeholder} bind:value={askValue} autocomplete="off" spellcheck="false" autofocus
          aria-invalid={askError ? 'true' : undefined} aria-describedby={askError ? 'cmdk-ask-err' : ask.input.hint ? 'cmdk-ask-hint' : undefined} />
        {#if ask.input.hint && !askError}<p id="cmdk-ask-hint" class="mt-1 text-[12px] text-faint">{ask.input.hint}</p>{/if}
      {/if}
      {#if askError}<p id="cmdk-ask-err" class="mt-2 text-[12.5px] text-bad" role="alert">{askError}</p>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (askOpen = false)}>{ask?.run ? 'Cancel' : 'Close'}</button>
    {#if ask?.run}
      <button type="submit" form="cmdk-ask" class={ask.danger ? 'btn-danger' : 'btn-primary'} disabled={busy}><Icon name={ask.icon ?? 'check'} class="size-3.5" />{busy ? 'Working…' : ask.confirm}</button>
    {/if}
  {/snippet}
</Modal>

<ShortcutHelp bind:open={helpOpen} />
