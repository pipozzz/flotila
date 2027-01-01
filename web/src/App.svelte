<script>
  import { onMount, untrack } from 'svelte'
  import Logo from './components/Logo.svelte'
  import Icon from './components/Icon.svelte'
  import Health from './components/Health.svelte'
  import ThemeToggle from './components/ThemeToggle.svelte'
  import CommandPalette from './components/CommandPalette.svelte'
  import Toasts from './components/Toasts.svelte'
  import LeaveGuard from './components/LeaveGuard.svelte'
  import TwoFactorRequired from './components/TwoFactorRequired.svelte'
  import ReauthDialog from './components/ReauthDialog.svelte'
  import LockdownBanner from './components/LockdownBanner.svelte'
  import AnnouncementBanner from './components/AnnouncementBanner.svelte'
  import { loadAnnouncements, stopAnnouncements } from './lib/announcements.svelte.js'
  import WhatsNew from './components/WhatsNew.svelte'
  import { whatsNew, checkWhatsNew, loadUpdate, showWhatsNew } from './lib/whatsnew.svelte.js'
  import { loadLockdown, stopLockdown } from './lib/lockdown.svelte.js'
  import ErrorState from './components/ErrorState.svelte'
  import Login from './routes/Login.svelte'
  import Invite from './routes/Invite.svelte'
  import Overview from './routes/Overview.svelte'
  import Users from './routes/Users.svelte'
  import Account from './routes/Account.svelte'
  import Inbox from './routes/Inbox.svelte'
  import InboxBell from './components/InboxBell.svelte'
  import CliAuth from './routes/CliAuth.svelte'
  import Notifications from './routes/Notifications.svelte'
  import LogSearch from './routes/LogSearch.svelte'
  import Traces from './routes/Traces.svelte'
  import Rollouts from './routes/Rollouts.svelte'
  import Rollout from './routes/Rollout.svelte'
  import RolloutForm from './routes/RolloutForm.svelte'
  import Plan from './routes/Plan.svelte'
  import ImportCompose from './routes/ImportCompose.svelte'
  import Templates from './routes/Templates.svelte'
  import System from './routes/System.svelte'
  import Setup from './routes/Setup.svelte'
  import Watches from './routes/Watches.svelte'
  import Uptime from './routes/Uptime.svelte'
  import Oncall from './routes/Oncall.svelte'
  import Incidents from './routes/Incidents.svelte'
  import Incident from './routes/Incident.svelte'
  import Events from './routes/Events.svelte'
  import Approvals from './routes/Approvals.svelte'
  import Access from './routes/Access.svelte'
  import { approvals } from './lib/approvals.svelte.js'
  import Security from './routes/Security.svelte'
  import Components from './routes/Components.svelte'
  import CheckDetail from './routes/CheckDetail.svelte'
  import StatusPage from './routes/StatusPage.svelte'
  import WatchDetail from './routes/WatchDetail.svelte'
  import WatchForm from './routes/WatchForm.svelte'
  import Autoscaling from './routes/Autoscaling.svelte'
  import Cluster from './routes/Cluster.svelte'
  import Edge from './routes/Edge.svelte'
  import Storage from './routes/Storage.svelte'
  import AutoscalingGroup from './routes/AutoscalingGroup.svelte'
  import AutoscalingForm from './routes/AutoscalingForm.svelte'
  import TemplateDeploy from './routes/TemplateDeploy.svelte'
  import DeployRepo from './routes/DeployRepo.svelte'
  import Project from './routes/Project.svelte'
  import Dashboards from './routes/Dashboards.svelte'
  import Tv from './routes/Tv.svelte'
  import Environment from './routes/Environment.svelte'
  import AppDetail from './routes/AppDetail.svelte'
  import DbDetail from './routes/DbDetail.svelte'
  import AppForm from './routes/AppForm.svelte'
  import DbForm from './routes/DbForm.svelte'
  import { api, isMock } from './lib/api.js'
  import { isDemo } from './lib/demo.js'
  import DemoBar from './components/DemoBar.svelte'
  import { session, fleet, can, checkSession, startPolling, stopPolling, refresh, inEnv } from './lib/data.svelte.js'
  import { sys, loadSystem } from './lib/system.svelte.js'
  import { loadSetup } from './lib/setup.svelte.js'
  import { route, href } from './lib/router.svelte.js'
  import { appHealth, dbHealth } from './lib/format.js'
  import { applyTheme } from './lib/theme.svelte.js'
  import { navSections, allowed, setUp, sectionOf, loadCollapsed, saveCollapsed, loadShowAll, saveShowAll } from './lib/nav.js'
  import { pins, loadPins, recents, remember, pinUrl, pinLabel, pinIcon } from './lib/pins.svelte.js'
  import { startDesktop, stopDesktop } from './lib/desktopnotify.svelte.js'

  let paletteOpen = $state(false)
  let navOpen = $state(false)
  let now = $state(Date.now())

  // Sign-in at the edge sends people here as /?next=/_flotila/auth/start?…
  // when they have no session (and a sign_in status page as
  // /?next=/status/<page>/_auth/start): back there once signed in (kept
  // across a single sign-on round trip; a members-only share link as
  // /?next=/s/<token>).
  {
    const q = new URLSearchParams(location.search)
    const next = q.get('next')
    if (next?.startsWith('/_flotila/auth/start?') || /^\/status\/[a-z0-9-]+\/_auth\/start(\?domain=1)?$/.test(next ?? '') || /^\/s\/fsh_[0-9a-f]{40}$/.test(next ?? '')) sessionStorage.setItem('flotila_next', next)
    if (q.has('next')) { q.delete('next'); history.replaceState(null, '', location.pathname + (q.size ? '?' + q : '') + location.hash) }
  }
  $effect(() => {
    const next = !isDemo && session.me && sessionStorage.getItem('flotila_next')
    if (next) { sessionStorage.removeItem('flotila_next'); location.replace(next) }
  })

  onMount(() => {
    applyTheme()
    checkSession()
    const t = setInterval(() => (now = Date.now()), 1000)
    return () => clearInterval(t)
  })
  // The two-factor policy: limited to enrolling (blocked), or a grace period.
  const twoFactor = $derived(session.me?.two_factor)
  const blocked = $derived(twoFactor?.status === 'blocked')
  $effect(() => { if (session.me && !blocked) startPolling(); else stopPolling() })
  $effect(() => { route.current; navOpen = false })
  // Narrow screens: the sidebar is off screen until opened, and then out of
  // the tab order (inert); opening it moves focus in, Escape closes it and
  // focus goes back to the menu button.
  let wide = $state(true)
  let menuBtn = $state(), asideEl = $state()
  $effect(() => {
    const mq = matchMedia('(min-width: 1024px)')
    const f = () => (wide = mq.matches)
    f(); mq.addEventListener('change', f)
    return () => mq.removeEventListener('change', f)
  })
  function openNav() {
    navOpen = true
    queueMicrotask(() => asideEl?.querySelector('nav a, nav button')?.focus())
  }
  function closeNav() {
    navOpen = false
    queueMicrotask(() => menuBtn?.focus())
  }

  async function logout() {
    try { await api.logout() } catch {}
    session.me = null
    sysAt = 0
  }

  // Worst health per environment, for the sidebar dots.
  const rank = { down: 5, degraded: 4, deploying: 3, updating: 3, building: 2, stopped: 1, healthy: 0 }
  function envHealth(p, e) {
    const { apps, dbs } = inEnv(p, e)
    const hs = [...apps.map(appHealth), ...dbs.map(dbHealth)]
    if (!hs.length) return null
    return hs.reduce((w, h) => (rank[h] > rank[w] ? h : w), 'healthy')
  }
  const cur = $derived(route.current)
  // Pages for admins (of the project, for its settings) and the rollout
  // form for deployers: anyone else is told which role it takes instead of
  // landing on the overview.
  const adminPages = ['users', 'cluster', 'components', 'edge', 'storage', 'groups', 'group', 'groupForm', 'system', 'setup', 'notifications', 'project']
  const needRole = $derived(adminPages.includes(cur.name) && !can.admin(cur.name === 'project' ? cur.project : undefined) ? 'admin'
    : cur.name === 'rolloutForm' && !can.deployAny() ? 'deployer' : '')
  // The admins' "No backups" banner, hidden for this browser session.
  let noBackupsHidden = $state(sessionStorage.getItem('flotila-no-backups-hidden') === '1')
  const curProject = $derived(cur.project ?? (cur.id ? cur.id.split('--')[0] : null))
  const ago = $derived(fleet.updated ? Math.max(0, Math.round((now - fleet.updated) / 1000)) : null)

  // Pinned items (per user, on the server) and recently opened ones (this
  // browser): read once per account; an app, database or environment page
  // opened is remembered as recent once it is known to the fleet.
  $effect(() => { const n = session.me?.name; if (n && !blocked) untrack(() => loadPins(n)) })
  // Desktop notifications (#800): only for a user account (not the install token).
  $effect(() => {
    const n = (session.me?.via === 'session' || session.me?.via === 'token') && !blocked ? session.me.name : ''
    untrack(() => (n ? startDesktop(n) : stopDesktop()))
  })
  // Lockdown (lockdown.svelte.js): read for whoever signs in, polled.
  $effect(() => { const on = !!session.me?.name && !blocked; untrack(() => (on ? loadLockdown() : stopLockdown())) })
  // Announcements (announcements.svelte.js): banners admins publish, polled.
  $effect(() => { const on = !!session.me?.name && !blocked; untrack(() => (on ? loadAnnouncements() : stopAnnouncements())) })
  // What's new once after an upgrade; admins see a newer release in the footer.
  $effect(() => { const n = session.me?.name; if (n && !blocked) untrack(() => { checkWhatsNew(); if (can.admin()) loadUpdate() }) })
  $effect(() => {
    const c = cur, loaded = fleet.loaded
    if (!loaded) return
    untrack(() => {
      if (c.name === 'app' || c.name === 'db') {
        const x = (c.name === 'app' ? fleet.apps : fleet.dbs).find((a) => a.id === c.id)
        if (x) remember({ type: c.name === 'app' ? 'app' : 'addon', id: x.id, title: x.name, subtitle: `${x.project}/${x.environment}`, url: c.name === 'app' ? href.app(x.id) : href.db(x.id) })
      } else if (c.name === 'env' && c.env && fleet.projects.some((p) => p.name === c.project && p.environments.includes(c.env))) {
        remember({ type: 'environment', id: `${c.project}/${c.env}`, title: c.env, subtitle: c.project, url: href.env(c.project, c.env) })
      }
    })
  })
  const envOf = (p) => fleet.projects.find((x) => x.name === p)?.environments?.[0]
  // A pin whose object is gone (once the lists are read): shown struck out, to unpin.
  function pinGone(p) {
    if (!fleet.loaded) return false
    if (p.type === 'app') return !fleet.apps.some((a) => a.id === p.id)
    if (p.type === 'addon') return !fleet.dbs.some((d) => d.id === p.id)
    if (p.type === 'project') return !fleet.projects.some((x) => x.name === p.id)
    if (p.type === 'environment') { const [a, b] = p.id.split('/'); return !fleet.projects.some((x) => x.name === a && x.environments.includes(b)) }
    return false
  }
  const pinHealth = (p) => p.type === 'app' ? fleet.apps.find((a) => a.id === p.id) : p.type === 'addon' ? fleet.dbs.find((d) => d.id === p.id) : null
  // The page open now as the URL a pin or a recent item has.
  const hereURL = $derived(cur.name === 'app' ? href.app(cur.id) : cur.name === 'db' ? href.db(cur.id)
    : cur.name === 'env' ? href.env(cur.project, cur.env ?? envOf(cur.project)) : cur.name === 'dashboards' && cur.id ? href.dashboards(cur.project, cur.id) : '')
  const recentShown = $derived(recents.items.filter((r) => !pins.items.some((p) => p.type === r.type && p.id === r.id) && r.url !== hereURL).slice(0, 5))

  // Sidebar sections: collapsed ones kept per browser; the section of the
  // page open now (and the projects while in one) opens by itself.
  let collapsed = $state(loadCollapsed())
  function toggleSection(id) {
    collapsed = collapsed.includes(id) ? collapsed.filter((x) => x !== id) : [...collapsed, id]
    saveCollapsed(collapsed)
  }
  $effect(() => {
    const id = sectionOf(cur) ?? (curProject ? 'projects' : null)
    untrack(() => { if (id && collapsed.includes(id)) { collapsed = collapsed.filter((x) => x !== id); saveCollapsed(collapsed) } })
  })
  // Pages left out because their part is not set up or has nothing yet (in the palette).
  // The sidebar's last button shows them too.
  let showAll = $state(loadShowAll())
  function toggleAll() { showAll = !showAll; saveShowAll(showAll) }
  const hidden = $derived(navSections.flatMap((sec) => sec.items.filter((it) => allowed(sec, it) && !it.quiet && !setUp(it) && (showAll || !it.match(cur)))))
  const hiddenCount = $derived(hidden.length)
  const hiddenTitles = $derived(hidden.map((it) => it.title).join(', '))
  // What is set up changes rarely: read again on navigation, at most once a minute.
  // Read at once for another account (a session that ended without
  // "Sign out" does not reset sysAt).
  let sysAt = 0, sysFor = ''
  $effect(() => {
    route.current
    const who = session.me?.name
    if (who && !blocked && (who !== sysFor || Date.now() - sysAt > 60000)) { sysFor = who; sysAt = Date.now(); loadSystem(); if (can.admin()) loadSetup() }
  })
</script>

{#snippet sectionHead(id, title, count, badges = [])}
  {@const open = !collapsed.includes(id)}
  <h2 class="mt-5 mb-1">
    <button type="button" aria-expanded={open} aria-controls="nav-{id}" onclick={() => toggleSection(id)}
      class="label group flex w-full items-center gap-1.5 rounded-md px-2.5 py-1 text-left hover:text-ink">
      <span class="flex-1">{title}{#if count && !open}<span class="ml-1 normal-case tracking-normal">· {count}</span>{/if}</span>
      {#if !open}
        {#each badges as b}<span class="rounded-full px-1.5 text-[10.5px] font-semibold normal-case tracking-normal {b.tone === 'ok' ? 'bg-ok/15 text-ok' : 'bg-info/15 text-info'}" title={b.title}>{b.n}</span>{/each}
      {/if}
      <span class="opacity-60 transition-transform group-hover:opacity-100 {open ? '' : '-rotate-90'}"><Icon name="down" class="size-3.5" /></span>
    </button>
  </h2>
{/snippet}

<svelte:window onkeydown={(e) => { if (e.key === 'Escape' && navOpen && !wide && !document.querySelector('dialog[open],[role=dialog][aria-modal=true]')) closeNav() }} />

<a href="#main" class="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[70] focus:rounded-lg focus:bg-surface focus:px-3 focus:py-2 focus:shadow-pop">Skip to content</a>

{#if isDemo && (!session.me || cur.name === 'invite')}<DemoBar />{/if}
{#if !session.checked}
  <div class="flex min-h-screen items-center justify-center"><Logo class="size-10 animate-pulse" /></div>
{:else if cur.name === 'invite'}
  <Invite token={cur.token} />
{:else if !session.me}
  <Login />
{:else if cur.name === 'tv' && !blocked}
  {#snippet tv()}<Tv project={cur.project} id={cur.id} rotate={cur.rotate} every={cur.every} light={cur.theme === 'light'} />{/snippet}
  {#key `${cur.project}/${cur.id}/${cur.rotate.join(',')}/${cur.every}/${cur.theme}`}
    <!-- The demo's line stays above the full-screen page: the transform makes its `fixed` mean this box. -->
    {#if isDemo}<div class="flex h-screen flex-col"><DemoBar /><div class="min-h-0 flex-1 [transform:translateZ(0)]">{@render tv()}</div></div>{:else}{@render tv()}{/if}
  {/key}
{:else}
  <div class="flex min-h-screen">
    <aside bind:this={asideEl} id="sidebar" inert={!wide && !navOpen} class="fixed inset-y-0 left-0 z-40 flex w-[260px] flex-col border-r border-line bg-surface transition-transform duration-200 lg:sticky lg:top-0 lg:h-screen lg:translate-x-0 {navOpen ? 'translate-x-0 shadow-pop' : '-translate-x-full'}" aria-label="Navigation">
      <div class="flex h-14 items-center gap-2.5 px-4">
        <Logo />
        <span class="text-[15px] font-semibold tracking-tight">flotila</span>
        {#if isMock}<span class="chip ml-auto !text-[10px]">demo</span>{/if}
      </div>
      <div class="px-3">
        <button type="button" onclick={() => (paletteOpen = true)} class="flex h-9 w-full items-center gap-2 rounded-lg border border-line bg-surface-2 px-2.5 text-[13px] text-faint transition-colors hover:border-line-strong hover:text-muted">
          <Icon name="search" /> Search…
          <kbd class="mono ml-auto rounded border border-line bg-surface px-1.5 text-[10.5px]">⌘K</kbd>
        </button>
      </div>
      <nav class="mt-3 flex-1 overflow-y-auto px-3 pb-4" aria-label="Main">
        <a href={href.overview()} aria-current={cur.name === 'overview' ? 'page' : undefined}
          class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'overview' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="grid" /> Overview
        </a>
        {#if pins.items.length}
          {@render sectionHead('pinned', 'Pinned', pins.items.length)}
          <ul id="nav-pinned" class="space-y-0.5" hidden={collapsed.includes('pinned')}>
            {#each pins.items as p (p.type + '/' + p.id)}
              {@const [title, sub] = pinLabel(p)}
              {@const url = pinUrl(p, envOf)}
              {@const gone = pinGone(p)}
              {@const x = pinHealth(p)}
              <li>
                <a href={url} aria-current={hereURL === url ? 'page' : undefined} title={gone ? `${title}: no longer exists (unpin it from the command palette)` : sub ? `${title} · ${sub}` : title}
                  class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {hereURL === url ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
                  <Icon name={pinIcon(p.type)} /> <span class="min-w-0 flex-1 truncate {gone ? 'line-through opacity-60' : ''}">{title}{#if sub}<span class="ml-1.5 text-[11.5px] text-faint">{sub}</span>{/if}</span>
                  {#if x}<Health health={p.type === 'app' ? appHealth(x) : dbHealth(x)} label={false} />{/if}
                </a>
              </li>
            {/each}
          </ul>
        {/if}
        {#if recentShown.length}
          {@render sectionHead('recent', 'Recent', recentShown.length)}
          <ul id="nav-recent" class="space-y-0.5" hidden={collapsed.includes('recent')}>
            {#each recentShown as r (r.type + '/' + r.id)}
              <li>
                <a href={r.url} title={r.subtitle ? `${r.title} · ${r.subtitle}` : r.title}
                  class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] text-muted hover:bg-surface-2 hover:text-ink">
                  <Icon name={pinIcon(r.type)} /> <span class="min-w-0 flex-1 truncate">{r.title}{#if r.subtitle}<span class="ml-1.5 text-[11.5px] text-faint">{r.subtitle}</span>{/if}</span>
                </a>
              </li>
            {/each}
          </ul>
        {/if}
        {@render sectionHead('projects', 'Projects', fleet.projects.length || null)}
        <ul id="nav-projects" class="space-y-0.5" hidden={collapsed.includes('projects')}>
          {#each fleet.projects as p (p.name)}
            {@const open = curProject === p.name}
            <li>
              <a href={href.env(p.name, p.environments[0])}
                class="group flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {open ? 'font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
                <span class="flex size-5 shrink-0 items-center justify-center rounded-md text-[10px] font-semibold uppercase {open ? 'bg-accent text-accent-ink' : 'bg-surface-3 text-muted'}">{p.name[0]}</span>
                <span class="flex-1 truncate" title={p.name}>{p.name}</span>
                <span class="text-faint transition-transform {open ? 'rotate-90' : ''}"><Icon name="chevron" class="size-3.5" /></span>
              </a>
              {#if open}
                <ul class="relative ml-[21px] mt-0.5 space-y-0.5 border-l border-line pl-2.5">
                  {#each p.environments as e (e)}
                    {@const here = cur.name === 'env' && cur.project === p.name && (cur.env ?? p.environments[0]) === e}
                    {@const h = envHealth(p.name, e)}
                    <li>
                      <a href={href.env(p.name, e)} aria-current={here ? 'page' : undefined}
                        class="flex items-center gap-2 rounded-md px-2 py-1 text-[13px] {here ? 'bg-surface-2 text-ink' : 'text-muted hover:text-ink'}">
                        <span class="flex-1 truncate" title={e}>{e}</span>
                        {#if h}<Health health={h} label={false} />{/if}
                      </a>
                    </li>
                  {/each}
                  <li>
                    <a href={href.dashboards(p.name)} aria-current={cur.name === 'dashboards' && cur.project === p.name ? 'page' : undefined}
                      class="flex items-center gap-2 rounded-md px-2 py-1 text-[13px] {cur.name === 'dashboards' && cur.project === p.name ? 'bg-surface-2 text-ink' : 'text-muted hover:text-ink'}">
                      <Icon name="chart" class="size-3.5" /><span class="flex-1 truncate">Dashboards</span>
                    </a>
                  </li>
                </ul>
              {/if}
            </li>
          {:else}
            <li class="px-2.5 py-1 text-[12.5px] leading-snug text-faint">
              {#if !fleet.loaded}<span class="block h-3 w-28 animate-pulse rounded bg-surface-2" aria-label="Loading projects"></span>
              {:else}No projects yet.{#if can.admin()}{' '}<a href={href.overview()} class="text-accent hover:underline">Create one</a> on the overview.{/if}{/if}
            </li>
          {/each}
        </ul>
        {#each navSections as sec (sec.id)}
          {@const items = sec.items.filter((it) => allowed(sec, it) && (setUp(it) || it.match(cur) || showAll && !it.quiet))}
          {#if items.length}
            {@const badges = items.map((it) => it.badge?.()).filter(Boolean)}
            {@render sectionHead(sec.id, sec.title, null, badges)}
            <ul id="nav-{sec.id}" class="space-y-0.5" hidden={collapsed.includes(sec.id)}>
              {#each items as it (it.id)}
                {@const here = it.match(cur)}
                {@const b = it.badge?.()}
                <li>
                  <a href={it.to()} aria-current={here ? 'page' : undefined}
                    class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {here ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
                    <Icon name={it.icon} /> <span class="flex-1 truncate">{it.title}</span>
                    {#if !setUp(it) && !it.quiet}<span class="text-[11px] text-faint" title="{it.empty ? 'Nothing here yet' : 'Not set up yet'}">{it.empty ? 'none yet' : 'not set up'}</span>{/if}
                    {#if b}<span class="rounded-full px-1.5 text-[11px] font-semibold {b.tone === 'ok' ? 'bg-ok/15 text-ok' : 'bg-info/15 text-info'}" title={b.title}>{b.n}</span>{/if}
                  </a>
                </li>
              {/each}
            </ul>
          {/if}
        {/each}
        {#if hiddenCount}
          <p class="mt-4 px-2.5 text-[11.5px] leading-snug text-faint">
            <button type="button" class="text-left hover:text-ink" onclick={toggleAll} title="{hiddenTitles}: not set up or empty yet">{showAll ? 'Hide' : 'Show'} {hiddenCount} {showAll ? 'unused' : 'more'} {hiddenCount === 1 ? 'page' : 'pages'}</button>
          </p>
        {/if}
      </nav>
      <!-- The release line sits inside the bordered footer, so the scrolled
           nav ends at the border instead of running into it. -->
      <div class="border-t border-line p-3 pt-2">
        {#if sys.info}
          {@const label = `flotila ${sys.info.version} · schema v${sys.info.stored_schema}`}
          <p class="truncate px-1.5 pb-1.5 text-[11px] text-faint">
            {#if can.admin()}<a href={href.system()} class="mono hover:text-ink" title="Release and data schema">{label}</a>{:else}<button type="button" class="mono hover:text-ink" onclick={() => showWhatsNew()} title="Release and data schema: what's new in this release">{label}</button>{/if}
          </p>
          {#if can.admin() && whatsNew.update?.available}
            <p class="truncate px-1.5 pb-1.5 text-[11px]"><a href={href.system()} class="font-medium text-info hover:underline" title="A newer flotila release is out: what it needs on the System page">{whatsNew.update.latest.version} available</a></p>
          {/if}
        {/if}
        <div class="flex items-center gap-2.5 rounded-lg px-1.5 py-1">
          <a href={href.account()} title="Account and API tokens" aria-current={cur.name === 'account' ? 'page' : undefined}
            class="-m-1 flex min-w-0 flex-1 items-center gap-2.5 rounded-lg p-1 hover:bg-surface-2 {cur.name === 'account' ? 'bg-surface-2' : ''}">
          <span class="flex size-8 items-center justify-center rounded-full bg-gradient-to-br from-accent to-info text-[13px] font-semibold text-accent-ink">{session.me.name[0]?.toUpperCase()}</span>
          <span class="min-w-0 flex-1 leading-tight">
            <span class="block truncate text-[13px] font-medium">{session.me.name}</span>
            <span class="block truncate text-[11.5px] text-faint" title={session.me.projects?.length ? `Only ${session.me.projects.join(', ')}` : ''}>{({ admin: 'Admin', deployer: 'Deployer', viewer: 'Read only' })[session.me.role] ?? session.me.role}{session.me.projects?.length ? ` · ${session.me.projects.join(', ')}` : ''}</span>
          </span>
          </a>
          <ThemeToggle />
          <button type="button" onclick={logout} class="btn-ghost size-8 px-0" aria-label="Sign out" title="Sign out"><Icon name="logout" /></button>
        </div>
      </div>
    </aside>
    {#if navOpen}
      <button type="button" aria-label="Close menu" tabindex="-1" class="fixed inset-0 z-30 bg-black/40 backdrop-blur-[2px] lg:hidden" onclick={closeNav}></button>
    {/if}

    <div class="flex min-w-0 flex-1 flex-col">
      {#if isDemo}<DemoBar />{/if}
      <header class="sticky top-0 z-20 flex h-14 items-center gap-3 border-b border-line bg-bg/75 px-4 backdrop-blur-xl sm:px-6">
        <button bind:this={menuBtn} type="button" class="btn-ghost size-8 px-0 max-sm:size-11 lg:hidden" aria-label="Open menu" aria-expanded={navOpen} aria-controls="sidebar" onclick={openNav}>
          <Icon name="menu" />
        </button>
        <div class="flex-1"></div>
        <span class="hidden items-center gap-2 text-xs text-faint sm:inline-flex" aria-live="off">
          {#if sys.readOnly}
            <span class="inline-flex items-center gap-1.5 text-warn"><span class="size-2 animate-pulse rounded-full bg-warn"></span>Read-only</span>
          {:else if fleet.error}
            <span class="text-bad">Connection lost</span>
          {:else}
            <span class="relative flex size-2"><span class="animate-ping-soft absolute inset-0 rounded-full bg-ok"></span><span class="relative size-2 rounded-full bg-ok"></span></span>
            {ago !== null ? `Live · ${ago}s ago` : 'Live'}
          {/if}
        </span>
        <button type="button" onclick={() => (paletteOpen = true)} class="btn-ghost max-sm:min-w-11 lg:hidden" aria-label="Search"><Icon name="search" /></button>
        <InboxBell />
      </header>

      <LockdownBanner />
      <AnnouncementBanner />
      {#if sys.readOnly}
        <div role="status" class="border-b border-warn/30 bg-warn/10 px-4 py-2.5 text-[13px] sm:px-6 lg:px-10">
          <p class="mx-auto flex max-w-[1400px] flex-wrap items-center gap-x-2 gap-y-1">
            <span class="text-warn"><Icon name="alert" class="size-4" /></span>
            {#if /knows v\d/.test(sys.readOnly)}
              <b class="font-semibold">This flotila is older than its data: changes are paused.</b>
              <span class="text-muted">Everything can be viewed. Upgrade this replica, or restore a backup to go back. <span class="text-faint">({sys.readOnly})</span></span>
            {:else}
              <b class="font-semibold">Flotila is being updated: changes are paused.</b>
              <span class="text-muted">Everything can be viewed; saving works again in a moment. <span class="text-faint">({sys.readOnly})</span></span>
            {/if}
            {#if can.admin()}<a href={href.system()} class="ml-auto text-accent hover:underline">System</a>{/if}
          </p>
        </div>
      {/if}
      {#if can.admin() && sys.info?.backup_repository === false && !noBackupsHidden && cur.name !== 'system' && cur.name !== 'setup'}
        <div role="alert" class="border-b border-bad/30 bg-bad/10 px-4 py-2 text-[13px] sm:px-6 lg:px-10">
          <p class="mx-auto flex max-w-[1400px] flex-wrap items-center gap-2">
            <span class="text-bad"><Icon name="alert" class="size-4" /></span>
            <b class="font-semibold">No backups: no backup repository is set up.</b>
            <span class="text-muted">Scheduled database and volume backups fail until there is one.</span>
            <a href={href.system()} class="ml-auto text-accent hover:underline">Set it up</a>
            <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => { noBackupsHidden = true; sessionStorage.setItem('flotila-no-backups-hidden', '1') }}>Hide for now</button>
          </p>
        </div>
      {/if}
      {#if twoFactor?.status === 'grace'}
        <div class="border-b border-warn/30 bg-warn/10 px-4 py-2 text-[13px] sm:px-6 lg:px-10">
          <p class="flex flex-wrap items-center gap-2">
            <b class="font-semibold">Set up two-factor sign-in by {new Date(twoFactor.deadline).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })}.</b>
            <span class="text-muted">The cluster's policy requires it; after that this account can only set it up.</span>
            <a href={href.account()} class="ml-auto text-accent hover:underline">Account</a>
          </p>
        </div>
      {/if}
      <main id="main" class="mx-auto w-full max-w-[1400px] flex-1 px-4 py-6 sm:px-6 lg:px-10 lg:py-8">
        {#if blocked}
          <TwoFactorRequired />
        {:else if !fleet.loaded && fleet.error}
          <ErrorState error={fleet.error} retry={refresh} what="projects, apps and databases" />
        {:else if needRole && session.me}
          <ErrorState error={{ status: 403, message: `role "${(cur.project && session.me.project_roles?.[cur.project]) || session.me.role || 'viewer'}" cannot do this (needs ${needRole})` }} />
        {:else if !fleet.loaded}
          <div class="space-y-6" aria-busy="true" aria-label="Loading">
            <div class="h-8 w-64 animate-pulse rounded-lg bg-surface-2"></div>
            <div class="grid gap-4 sm:grid-cols-4">{#each Array(4) as _}<div class="h-24 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
            <div class="grid gap-4 lg:grid-cols-3">{#each Array(3) as _}<div class="h-48 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
          </div>
        {:else if cur.name === 'env'}
          {#key cur.project + '/' + cur.env}<Environment project={cur.project} env={cur.env} query={cur.query} />{/key}
        {:else if cur.name === 'app'}
          {#key cur.id}<AppDetail id={cur.id} tab={cur.tab} note={cur.note} />{/key}
        {:else if cur.name === 'appForm'}
          {#key cur.id ?? cur.project + '/' + cur.env}<AppForm id={cur.id} project={cur.project} env={cur.env} section={cur.section} />{/key}
        {:else if cur.name === 'dbForm'}
          {#key cur.id ?? cur.project + '/' + cur.env + cur.kind}<DbForm id={cur.id} project={cur.project} env={cur.env} kind={cur.kind} section={cur.section} />{/key}
        {:else if cur.name === 'users' && can.admin()}
          <Users tab={cur.tab} />
        {:else if cur.name === 'rollouts'}
          <Rollouts />
        {:else if cur.name === 'rollout'}
          {#key cur.id}<Rollout id={cur.id} />{/key}
        {:else if cur.name === 'plan'}
          <Plan />
        {:else if cur.name === 'importCompose'}
          {#key (cur.project ?? '') + '/' + (cur.env ?? '') + '/' + cur.from}<ImportCompose project={cur.project} env={cur.env} from={cur.from} />{/key}
        {:else if cur.name === 'cluster' && can.admin()}
          <Cluster />
        {:else if cur.name === 'components' && can.admin()}
          <Components />
        {:else if cur.name === 'edge' && can.admin()}
          <Edge />
        {:else if cur.name === 'storage' && can.admin()}
          <Storage />
        {:else if cur.name === 'groups' && can.admin()}
          <Autoscaling />
        {:else if cur.name === 'group' && can.admin()}
          {#key cur.id}<AutoscalingGroup id={cur.id} />{/key}
        {:else if cur.name === 'groupForm' && can.admin()}
          {#key cur.id ?? 'new'}<AutoscalingForm id={cur.id} />{/key}
        {:else if cur.name === 'uptime'}
          <Uptime />
        {:else if cur.name === 'oncall'}
          <Oncall />
        {:else if cur.name === 'incidents'}
          {#key JSON.stringify(cur.query)}<Incidents query={cur.query} />{/key}
        {:else if cur.name === 'incident'}
          {#key cur.id}<Incident id={cur.id} />{/key}
        {:else if cur.name === 'security'}
          <Security />
        {:else if cur.name === 'approvals'}
          <Approvals />
        {:else if cur.name === 'access'}
          <Access />
        {:else if cur.name === 'events'}
          {#key JSON.stringify(cur.query)}<Events query={cur.query} />{/key}
        {:else if cur.name === 'check'}
          {#key cur.id}<CheckDetail id={cur.id} />{/key}
        {:else if cur.name === 'statusPage'}
          {#key cur.id}<StatusPage name={cur.id} />{/key}
        {:else if cur.name === 'watches'}
          <Watches />
        {:else if cur.name === 'watch'}
          {#key cur.id}<WatchDetail id={cur.id} />{/key}
        {:else if cur.name === 'watchForm'}
          {#key cur.id ?? 'new'}<WatchForm id={cur.id} />{/key}
        {:else if cur.name === 'system' && can.admin()}
          <System />
        {:else if cur.name === 'setup' && can.admin()}
          <Setup step={cur.step} />
        {:else if cur.name === 'templates'}
          <Templates deploy={cur.deploy} />
        {:else if cur.name === 'deployRepo'}
          {#key cur.repo + '/' + cur.ref + '/' + cur.path}<DeployRepo repo={cur.repo} ref={cur.ref} path={cur.path} project={cur.project} env={cur.env} />{/key}
        {:else if cur.name === 'tplDeploy'}
          {#key cur.project + '/' + cur.env + '/' + (cur.template ?? '')}<TemplateDeploy project={cur.project} env={cur.env} template={cur.template} />{/key}
        {:else if cur.name === 'rolloutForm' && can.deployAny()}
          <RolloutForm />
        {:else if cur.name === 'logs'}
          {#key JSON.stringify(cur.query)}<LogSearch query={cur.query} />{/key}
        {:else if cur.name === 'traces'}
          {#key JSON.stringify(cur.query)}<Traces query={cur.query} />{/key}
        {:else if cur.name === 'notifications' && can.admin()}
          <Notifications />
        {:else if cur.name === 'dashboards'}
          {#key cur.project}<Dashboards project={cur.project} id={cur.id} />{/key}
        {:else if cur.name === 'project' && can.admin(cur.project)}
          {#key cur.project}<Project project={cur.project} section={cur.section} card={cur.card} app={cur.app} copy={cur.copy} all={cur.all} />{/key}
        {:else if cur.name === 'account'}
          <Account />
        {:else if cur.name === 'inbox'}
          <Inbox />
        {:else if cur.name === 'cliAuth'}
          {#key cur.code}<CliAuth code={cur.code} />{/key}
        {:else if cur.name === 'db'}
          {#key cur.id}<DbDetail id={cur.id} tab={cur.tab} note={cur.note} move={cur.move} member={cur.member} />{/key}
        {:else}
          <Overview />
        {/if}
      </main>
    </div>
  </div>
  <CommandPalette bind:open={paletteOpen} onlogout={logout} />
  <LeaveGuard />
{/if}
<ReauthDialog />
<WhatsNew />
<Toasts />
