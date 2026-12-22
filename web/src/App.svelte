<script>
  import { onMount } from 'svelte'
  import Logo from './components/Logo.svelte'
  import Icon from './components/Icon.svelte'
  import Health from './components/Health.svelte'
  import ThemeToggle from './components/ThemeToggle.svelte'
  import CommandPalette from './components/CommandPalette.svelte'
  import Toasts from './components/Toasts.svelte'
  import TwoFactorRequired from './components/TwoFactorRequired.svelte'
  import Login from './routes/Login.svelte'
  import Invite from './routes/Invite.svelte'
  import Overview from './routes/Overview.svelte'
  import Users from './routes/Users.svelte'
  import Account from './routes/Account.svelte'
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
  import AutoscalingGroup from './routes/AutoscalingGroup.svelte'
  import AutoscalingForm from './routes/AutoscalingForm.svelte'
  import TemplateDeploy from './routes/TemplateDeploy.svelte'
  import Project from './routes/Project.svelte'
  import Dashboards from './routes/Dashboards.svelte'
  import Environment from './routes/Environment.svelte'
  import AppDetail from './routes/AppDetail.svelte'
  import DbDetail from './routes/DbDetail.svelte'
  import AppForm from './routes/AppForm.svelte'
  import DbForm from './routes/DbForm.svelte'
  import { api, isMock } from './lib/api.js'
  import { session, fleet, can, checkSession, startPolling, stopPolling } from './lib/data.svelte.js'
  import { sys, loadSystem } from './lib/system.svelte.js'
  import { route, href } from './lib/router.svelte.js'
  import { appHealth, dbHealth } from './lib/format.js'
  import { applyTheme } from './lib/theme.svelte.js'

  let paletteOpen = $state(false)
  let navOpen = $state(false)
  let now = $state(Date.now())

  // Sign-in at the edge sends people here as /?next=/_flotila/auth/start?…
  // when they have no session (and a sign_in status page as
  // /?next=/status/<page>/_auth/start): back there once signed in (kept
  // across a single sign-on round trip).
  {
    const q = new URLSearchParams(location.search)
    const next = q.get('next')
    if (next?.startsWith('/_flotila/auth/start?') || /^\/status\/[a-z0-9-]+\/_auth\/start(\?domain=1)?$/.test(next ?? '')) sessionStorage.setItem('flotila_next', next)
    if (q.has('next')) { q.delete('next'); history.replaceState(null, '', location.pathname + (q.size ? '?' + q : '') + location.hash) }
  }
  $effect(() => {
    const next = session.me && sessionStorage.getItem('flotila_next')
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
  $effect(() => { if (session.me && !blocked) loadSystem() })
  $effect(() => { route.current; navOpen = false })

  async function logout() {
    try { await api.logout() } catch {}
    session.me = null
  }

  // Worst health per environment, for the sidebar dots.
  const rank = { down: 5, degraded: 4, deploying: 3, building: 2, stopped: 1, healthy: 0 }
  function envHealth(p, e) {
    const hs = [...fleet.apps.filter((a) => a.project === p && a.environment === e).map(appHealth),
      ...fleet.dbs.filter((d) => d.project === p && d.environment === e).map(dbHealth)]
    if (!hs.length) return null
    return hs.reduce((w, h) => (rank[h] > rank[w] ? h : w), 'healthy')
  }
  const cur = $derived(route.current)
  // The admins' "No backups" banner, hidden for this browser session.
  let noBackupsHidden = $state(sessionStorage.getItem('flotila-no-backups-hidden') === '1')
  const curProject = $derived(cur.project ?? (cur.id ? cur.id.split('--')[0] : null))
  const ago = $derived(fleet.updated ? Math.max(0, Math.round((now - fleet.updated) / 1000)) : null)
</script>

<a href="#main" class="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[70] focus:rounded-lg focus:bg-surface focus:px-3 focus:py-2 focus:shadow-pop">Skip to content</a>

{#if !session.checked}
  <div class="flex min-h-screen items-center justify-center"><Logo class="size-10 animate-pulse" /></div>
{:else if cur.name === 'invite'}
  <Invite token={cur.token} />
{:else if !session.me}
  <Login />
{:else}
  <div class="flex min-h-screen">
    <aside class="fixed inset-y-0 left-0 z-40 flex w-[260px] flex-col border-r border-line bg-surface transition-transform duration-200 lg:sticky lg:top-0 lg:h-screen lg:translate-x-0 {navOpen ? 'translate-x-0 shadow-pop' : '-translate-x-full'}" aria-label="Navigation">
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
      <nav class="mt-4 flex-1 overflow-y-auto px-3 pb-4">
        <a href={href.overview()} aria-current={cur.name === 'overview' ? 'page' : undefined}
          class="flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'overview' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="grid" /> Overview
        </a>
        <a href={href.rollouts()} aria-current={cur.name.startsWith('rollout') ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name.startsWith('rollout') ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="rollout" /> Rollouts
        </a>
        <a href={href.watches()} aria-current={cur.name.startsWith('watch') ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name.startsWith('watch') ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="eye" /> Watches
        </a>
        <a href={href.uptime()} aria-current={cur.name === 'uptime' || cur.name === 'check' || cur.name === 'statusPage' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'uptime' || cur.name === 'check' || cur.name === 'statusPage' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="globe" /> Uptime
        </a>
        <a href={href.oncall()} aria-current={cur.name === 'oncall' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'oncall' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="bell" /> On-call
        </a>
        <a href={href.incidents()} aria-current={cur.name === 'incidents' || cur.name === 'incident' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'incidents' || cur.name === 'incident' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="alert" /> Incidents
        </a>
        <a href={href.approvals()} aria-current={cur.name === 'approvals' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'approvals' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="check" /> Approvals
          {#if approvals.pending}<span class="ml-auto rounded-full bg-info/15 px-1.5 text-[11px] font-semibold text-info" title="{approvals.pending} waiting">{approvals.pending}</span>{/if}
        </a>
        <a href={href.access()} aria-current={cur.name === 'access' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'access' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="key" /> Access
          {#if session.me?.elevations?.length}<span class="ml-auto rounded-full bg-ok/15 px-1.5 text-[11px] font-semibold text-ok" title="elevated access in force">{session.me.elevations.length}</span>{/if}
        </a>
        <a href={href.events()} aria-current={cur.name === 'events' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'events' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="list" /> Events
        </a>
        <a href={href.security()} aria-current={cur.name === 'security' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'security' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="alert" /> Security
        </a>
        <a href={href.logs()} aria-current={cur.name === 'logs' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'logs' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="logs" /> Logs
        </a>
        <a href={href.traces()} aria-current={cur.name === 'traces' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'traces' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="trace" /> Traces
        </a>
        <a href={href.templates()} aria-current={cur.name === 'templates' ? 'page' : undefined}
          class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'templates' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
          <Icon name="template" /> Templates
        </a>
        {#if can.admin()}
          <a href={href.users()} aria-current={cur.name === 'users' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'users' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="users" /> Users
          </a>
          <a href={href.notifications()} aria-current={cur.name === 'notifications' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'notifications' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="bell" /> Notifications
          </a>
          <a href={href.cluster()} aria-current={cur.name === 'cluster' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'cluster' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="monitor" /> Cluster
          </a>
          <a href={href.edge()} aria-current={cur.name === 'edge' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'edge' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="shield" /> Edge
          </a>
          <a href={href.components()} aria-current={cur.name === 'components' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'components' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="box" /> Components
          </a>
          <a href={href.groups()} aria-current={cur.name.startsWith('group') ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name.startsWith('group') ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="cpu" /> Autoscaling
          </a>
          <a href={href.system()} aria-current={cur.name === 'system' ? 'page' : undefined}
            class="mt-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {cur.name === 'system' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
            <Icon name="layers" /> System
          </a>
        {/if}
        <p class="label mt-6 mb-1.5 px-2.5">Projects</p>
        <ul class="space-y-0.5">
          {#each fleet.projects as p (p.name)}
            {@const open = curProject === p.name}
            <li>
              <a href={href.env(p.name, p.environments[0])}
                class="group flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13.5px] {open ? 'font-medium text-ink' : 'text-muted hover:bg-surface-2 hover:text-ink'}">
                <span class="flex size-5 items-center justify-center rounded-md text-[10px] font-semibold uppercase {open ? 'bg-accent text-accent-ink' : 'bg-surface-3 text-muted'}">{p.name[0]}</span>
                <span class="flex-1 truncate">{p.name}</span>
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
                        <span class="flex-1 truncate">{e}</span>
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
          {/each}
        </ul>
      </nav>
      {#if sys.info}
        {@const label = `flotila ${sys.info.version} · schema v${sys.info.stored_schema}`}
        <p class="px-5 pb-2 text-[11px] text-faint">
          {#if can.admin()}<a href={href.system()} class="mono hover:text-ink" title="Release and data schema">{label}</a>{:else}<span class="mono" title="Release and data schema">{label}</span>{/if}
        </p>
      {/if}
      <div class="border-t border-line p-3">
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
      <button type="button" aria-label="Close menu" class="fixed inset-0 z-30 bg-black/40 backdrop-blur-[2px] lg:hidden" onclick={() => (navOpen = false)}></button>
    {/if}

    <div class="flex min-w-0 flex-1 flex-col">
      <header class="sticky top-0 z-20 flex h-14 items-center gap-3 border-b border-line bg-bg/75 px-4 backdrop-blur-xl sm:px-6">
        <button type="button" class="btn-ghost size-8 px-0 lg:hidden" aria-label="Open menu" aria-expanded={navOpen} onclick={() => (navOpen = true)}>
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
            Live{#if ago !== null} · {ago}s ago{/if}
          {/if}
        </span>
        <button type="button" onclick={() => (paletteOpen = true)} class="btn-ghost lg:hidden" aria-label="Search"><Icon name="search" /></button>
      </header>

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
      {#if can.admin() && sys.info?.backup_repository === false && !noBackupsHidden && cur.name !== 'system'}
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
        {:else if !fleet.loaded}
          <div class="space-y-6" aria-busy="true" aria-label="Loading">
            <div class="h-8 w-64 animate-pulse rounded-lg bg-surface-2"></div>
            <div class="grid gap-4 sm:grid-cols-4">{#each Array(4) as _}<div class="h-24 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
            <div class="grid gap-4 lg:grid-cols-3">{#each Array(3) as _}<div class="h-48 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
          </div>
        {:else if cur.name === 'env'}
          {#key cur.project + '/' + cur.env}<Environment project={cur.project} env={cur.env} />{/key}
        {:else if cur.name === 'app'}
          {#key cur.id}<AppDetail id={cur.id} tab={cur.tab} />{/key}
        {:else if cur.name === 'appForm'}
          {#key cur.id ?? cur.project + '/' + cur.env}<AppForm id={cur.id} project={cur.project} env={cur.env} />{/key}
        {:else if cur.name === 'dbForm'}
          {#key cur.id ?? cur.project + '/' + cur.env}<DbForm id={cur.id} project={cur.project} env={cur.env} />{/key}
        {:else if cur.name === 'users' && can.admin()}
          <Users />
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
        {:else if cur.name === 'templates'}
          <Templates />
        {:else if cur.name === 'tplDeploy'}
          {#key cur.project + '/' + cur.env}<TemplateDeploy project={cur.project} env={cur.env} template={cur.template} />{/key}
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
          {#key cur.project}<Project project={cur.project} />{/key}
        {:else if cur.name === 'account'}
          <Account />
        {:else if cur.name === 'db'}
          {#key cur.id}<DbDetail id={cur.id} tab={cur.tab} />{/key}
        {:else}
          <Overview />
        {/if}
      </main>
    </div>
  </div>
  <CommandPalette bind:open={paletteOpen} onlogout={logout} />
{/if}
<Toasts />
