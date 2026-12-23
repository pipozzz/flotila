<script>
  import Icon from '../components/Icon.svelte'
  import Health from '../components/Health.svelte'
  import NewProject from '../components/NewProject.svelte'
  import SLOList from '../components/SLOList.svelte'
  import SetupChecklist from '../components/SetupChecklist.svelte'
  import Copy from '../components/Copy.svelte'
  import { fleet, session, can, inEnv } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { appHealth, dbHealth, healthTone, dbKind } from '../lib/format.js'

  const instances = $derived(fleet.apps.flatMap((a) => a.services))
  const running = $derived(instances.reduce((n, s) => n + s.running, 0))
  const desired = $derived(instances.reduce((n, s) => n + s.count, 0))
  const healthyApps = $derived(fleet.apps.filter((a) => appHealth(a) === 'healthy').length)
  const toneRank = { bad: 0, warn: 1, info: 2 } // the worst first
  const attention = $derived([
    ...fleet.apps.map((a) => ({ kind: 'app', x: a, h: appHealth(a) })),
    ...fleet.dbs.map((d) => ({ kind: 'db', x: d, h: dbHealth(d) })),
  ].filter((r) => r.h !== 'healthy').toSorted((a, b) => (toneRank[healthTone[a.h]] ?? 3) - (toneRank[healthTone[b.h]] ?? 3)))
  const bad = $derived(attention.filter((r) => healthTone[r.h] === 'bad' || healthTone[r.h] === 'warn').length)

  const hour = new Date().getHours()
  const greet = hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening'

  function envStats(p, e) {
    const { apps, dbs } = inEnv(p.name, e)
    const hs = [...apps.map(appHealth), ...dbs.map(dbHealth)]
    return { apps, dbs, hs }
  }
  // Needs attention: the first few, the rest on demand (a big fleet can
  // have dozens at once).
  let attentionAll = $state(false)
  const attentionShown = $derived(attentionAll ? attention : attention.slice(0, 8))
  const tone = { ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', info: 'bg-info', muted: 'bg-line-strong' }
  // Nothing here yet: a guide instead of 0/0 cards.
  const empty = $derived(fleet.projects.length === 0)
  const cli = 'curl -fsSL https://flotila.dev/cli.sh | sh'
</script>

{#if empty}
<div class="animate-rise">
  <p class="text-[13px] text-muted">{greet}, {session.me.name}</p>
  <h1 class="mt-1 text-[28px] font-semibold leading-tight tracking-tight sm:text-[32px]" style="text-wrap:balance">Welcome aboard. Nothing runs here yet.</h1>
  <p class="mt-2 max-w-2xl text-[14px] text-muted">{can.admin() ? 'Start with an app: a ready-made one from a template or any Docker image. flotila makes a project for it, with environments such as production and staging.' : 'No project is shared with you yet. Ask an admin to create one or to give you access; meanwhile, set up the command line.'}</p>
</div>

{#if can.admin()}<SetupChecklist />{/if}

<section aria-label="Get started" class="mt-7 grid gap-4 md:grid-cols-3">
  <article class="card animate-rise flex flex-col p-5" style="animation-delay:60ms">
    <span class="flex size-10 items-center justify-center rounded-xl bg-accent/15 text-accent"><Icon name="rocket" class="size-5" /></span>
    <h2 class="mt-3 text-[15px] font-semibold">Deploy your first app</h2>
    <p class="mt-1 flex-1 text-[13px] text-muted">A template or a Docker image, into a new project, with an address under the apps domain when the cluster has one.</p>
    <div class="mt-4 flex flex-wrap items-center gap-2">
      {#if can.admin()}<a href={href.setup('first_app')} class="btn-primary h-8 text-[12.5px]"><Icon name="rocket" class="size-3.5" />Deploy an app</a><NewProject />{:else}<span class="text-[12.5px] text-faint">Projects are created by admins.</span>{/if}
    </div>
  </article>
  <article class="card animate-rise flex flex-col p-5" style="animation-delay:110ms">
    <span class="flex size-10 items-center justify-center rounded-xl bg-info/15 text-info"><Icon name="template" class="size-5" /></span>
    <h2 class="mt-3 text-[15px] font-semibold">From a template</h2>
    <p class="mt-1 flex-1 text-[13px] text-muted">Ghost, WordPress, n8n, Plausible, Umami, Grafana and more, with their database, in one step. Or flotila's demo app, to see every feature at work.</p>
    <div class="mt-4 flex flex-wrap items-center gap-2"><a href={href.templates()} class="btn-outline h-8 text-[12.5px]"><Icon name="template" class="size-3.5" />Browse templates</a>{#if can.admin()}<a href={href.setup('first_app')} class="btn-ghost h-8 text-[12.5px]" title="flotila's demo app: a guestbook with Postgres, a Redis queue and a worker">Try the demo app</a>{/if}</div>
  </article>
  <article class="card animate-rise flex flex-col p-5" style="animation-delay:160ms">
    <span class="flex size-10 items-center justify-center rounded-xl bg-surface-3 text-ink"><Icon name="terminal" class="size-5" /></span>
    <h2 class="mt-3 text-[15px] font-semibold">Install the CLI</h2>
    <p class="mt-1 flex-1 text-[13px] text-muted">Deploy, follow logs and open a shell from your laptop or CI. Then <code class="mono text-[12px]">flotila login {location.origin}</code>.</p>
    <div class="mt-4 flex items-center gap-2 rounded-lg border border-line bg-surface-2 px-3 py-1.5">
      <code class="mono min-w-0 flex-1 truncate text-[12px]" title={cli}>{cli}</code>
      <Copy text={cli} label="Copy the install command" />
    </div>
  </article>
</section>
{:else}

<div class="animate-rise">
  <p class="text-[13px] text-muted">{greet}, {session.me.name}</p>
  <h1 class="mt-1 text-[28px] font-semibold leading-tight tracking-tight sm:text-[32px]" style="text-wrap:balance">
    {#if bad === 0}The whole fleet is healthy.{:else}{bad} {bad === 1 ? 'thing needs' : 'things need'} your attention.{/if}
  </h1>
</div>

{#if can.admin()}<SetupChecklist />{/if}

<div class="mt-7 grid grid-cols-2 gap-3 lg:grid-cols-4">
  {#each [
    { label: 'Healthy apps', value: healthyApps, of: fleet.apps.length, icon: 'box' },
    { label: 'Running instances', value: running, of: desired, icon: 'layers' },
    { label: 'Databases', value: fleet.dbs.filter((d) => dbHealth(d) === 'healthy').length, of: fleet.dbs.length, icon: 'db' },
    { label: 'Projects', value: fleet.projects.length, of: null, icon: 'grid', sub: `${fleet.projects.reduce((n, p) => n + p.environments.length, 0)} environments` },
  ] as s, i}
    <div class="card animate-rise relative overflow-hidden p-4" style="animation-delay:{i * 50}ms">
      <div class="flex items-center justify-between text-muted">
        <span class="text-[12.5px]">{s.label}</span>
        <span class="text-faint"><Icon name={s.icon} /></span>
      </div>
      <p class="mt-3 flex items-baseline gap-1.5">
        <span class="text-[30px] font-semibold leading-none tracking-tight tabular-nums">{s.value}</span>
        {#if s.of !== null}<span class="text-[15px] text-faint tabular-nums">/ {s.of}</span>{/if}
      </p>
      {#if s.of}
        <div class="mt-3 h-1 overflow-hidden rounded-full bg-surface-3">
          <div class="h-full rounded-full {s.value < s.of ? 'bg-warn' : 'bg-accent'} transition-[width] duration-700" style="width:{(s.value / s.of) * 100}%"></div>
        </div>
      {:else}
        <p class="mt-3 text-xs text-faint">{s.sub}</p>
      {/if}
    </div>
  {/each}
</div>

<div class="mt-8 grid gap-6 xl:grid-cols-[minmax(0,1fr)_360px]">
  <section aria-labelledby="h-projects">
    <div class="mb-3 flex items-center justify-between">
      <h2 id="h-projects" class="text-[15px] font-semibold">Projects</h2>
      {#if can.admin()}<NewProject />{/if}
    </div>
    <div class="grid gap-4 md:grid-cols-2">
      {#each fleet.projects as p, i (p.name)}
        <article class="card animate-rise group flex flex-col p-0 transition-[border-color,box-shadow] hover:border-line-strong hover:shadow-pop" style="animation-delay:{120 + Math.min(i, 8) * 60}ms">
          <a href={href.env(p.name, p.environments[0])} class="flex items-start gap-3 p-4 pb-3">
            <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-gradient-to-br from-accent/25 to-info/20 text-[15px] font-semibold uppercase text-accent ring-1 ring-inset ring-accent/25">{p.name[0]}</span>
            <span class="min-w-0 flex-1">
              <span class="block text-[15px] font-semibold group-hover:text-accent">{p.name}</span>
              <span class="block truncate text-[13px] text-muted">{p.description || 'No description'}</span>
            </span>
            <span class="text-faint transition-transform group-hover:translate-x-0.5"><Icon name="chevron" /></span>
          </a>
          <ul class="mt-auto divide-y divide-line border-t border-line">
            {#each p.environments as e (e)}
              {@const st = envStats(p, e)}
              <li>
                <a href={href.env(p.name, e)} class="flex items-center gap-3 px-4 py-2.5 text-[13px] hover:bg-surface-2/60">
                  <span class="w-24 truncate font-medium">{e}</span>
                  <span class="flex flex-1 gap-[3px]" aria-hidden="true">
                    {#each st.hs as h}<span class="h-2 w-3.5 rounded-[3px] {tone[healthTone[h]]}"></span>{/each}
                    {#if !st.hs.length}<span class="text-xs text-faint">empty</span>{/if}
                  </span>
                  {#if st.apps.some((a) => a.paused)}<span class="chip" title="Paused apps: scaled to 0 until resumed"><Icon name="pause" class="size-3" />{st.apps.filter((a) => a.paused).length} paused</span>{/if}
                  <span class="text-xs text-faint tabular-nums">{st.apps.length} app · {st.dbs.length} db</span>
                </a>
              </li>
            {/each}
          </ul>
        </article>
      {/each}
    </div>
  </section>

  <section aria-labelledby="h-attn" class="xl:sticky xl:top-20 xl:self-start">
    <h2 id="h-attn" class="mb-3 text-[15px] font-semibold">Needs attention</h2>
    <div class="card overflow-hidden">
      {#if attention.length === 0}
        <div class="flex flex-col items-center gap-2 px-6 py-10 text-center">
          <span class="flex size-10 items-center justify-center rounded-full bg-ok/15 text-ok"><Icon name="check" class="size-5" /></span>
          <p class="text-[13px] text-muted">Everything is running as it should.</p>
        </div>
      {:else}
        <ul class="divide-y divide-line">
          {#each attentionShown as r (r.x.id)}
            <li>
              <a href={r.kind === 'app' ? href.app(r.x.id) : href.db(r.x.id)} class="flex items-center gap-3 px-4 py-3 hover:bg-surface-2/60">
                <span class="flex size-8 items-center justify-center rounded-lg border border-line bg-surface-2 text-muted"><Icon name={r.kind === 'app' ? 'box' : 'db'} /></span>
                <span class="min-w-0 flex-1">
                  <span class="block truncate text-[13.5px] font-medium">{r.x.name}</span>
                  <span class="block truncate text-xs text-faint">{r.x.project} / {r.x.environment}{r.kind === 'db' ? ' · ' + (dbKind[r.x.kind]?.label ?? r.x.kind) : ''}</span>
                </span>
                <Health health={r.h} />
              </a>
            </li>
          {/each}
        </ul>
        {#if attention.length > 8}
          <button type="button" class="w-full border-t border-line px-4 py-2.5 text-[12.5px] font-medium text-accent hover:bg-surface-2/60" onclick={() => (attentionAll = !attentionAll)}>
            {attentionAll ? 'Show the first 8' : `Show all ${attention.length}`}
          </button>
        {/if}
      {/if}
    </div>
    <SLOList />
  </section>
</div>
{/if}
