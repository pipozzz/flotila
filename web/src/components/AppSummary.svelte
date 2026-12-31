<script>
  // The first thing on an app's Overview: where it lives (domains), whether
  // it runs (instances per service), the last deploy, the databases it
  // talks to and how many env keys it has, each linking to the detail.
  import Icon from './Icon.svelte'
  import Pips from './Pips.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { dbKind, ago } from '../lib/format.js'

  let { id, app = null, sum = null, envKeys = [], serviceEnvKeys = {}, class: cls = '' } = $props()

  let last = $state(undefined) // undefined: loading, null: none recorded, false: not readable
  $effect(() => {
    let alive = true
    api.appDeploys(id).then((ds) => { if (alive) last = ds.find((d) => d.current) ?? ds[0] ?? null }).catch(() => { if (alive) last = false })
    return () => { alive = false }
  })

  // Domains with the service's path (path routing), at most a few shown.
  const domains = $derived((app?.services ?? []).flatMap((s) => (s.domains ?? []).map((d) => ({ host: d, path: s.path ?? '' }))))
  const services = $derived((app?.services ?? []).map((s) => {
    const live = sum?.services?.find((x) => x.name === s.name)
    return { name: s.name, running: (live?.running ?? 0) - (live?.unhealthy ?? 0), count: live?.count ?? (app?.paused ? 0 : s.count ?? 1), asleep: !!app?.sleeping?.[s.name] }
  }))
  const keys = $derived(envKeys.length + Object.values(serviceEnvKeys ?? {}).reduce((n, ks) => n + (ks?.length ?? 0), 0))
  const shortImage = (s) => (s ?? '').split('/').pop()
</script>

<dl aria-label="Summary" class="card grid gap-x-6 gap-y-4 p-4 text-[13px] grid-cols-2 lg:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1.3fr)_minmax(0,1fr)_auto] {cls}">
  <div class="col-span-2 min-w-0 lg:col-span-1">
    <dt class="label mb-1.5">Domains</dt>
    <dd class="min-w-0">
    {#each domains.slice(0, 3) as d (d.host + d.path)}
      <a class="flex min-w-0 items-center gap-1.5 text-accent hover:underline" href="https://{d.host}{d.path}" target="_blank" rel="noopener"><Icon name="globe" class="size-3.5 shrink-0" /><span class="truncate">{d.host}{d.path}</span></a>
    {:else}
      <p class="text-faint">No domain{#if (app?.services ?? []).some((s) => s.port)}: <a class="text-accent hover:underline" href={href.editApp(id)}>add one</a>{/if}</p>
    {/each}
    {#if domains.length > 3}<p class="mt-0.5 text-[12px] text-faint">+{domains.length - 3} more below</p>{/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Instances</dt>
    <dd class="min-w-0">
    {#each services as s (s.name)}
      <p class="flex items-center gap-2"><span class="mono min-w-0 truncate">{s.name}</span>{#if s.asleep}<span class="text-[12px] text-info">asleep</span>{:else}<Pips running={s.running} count={s.count} />{/if}</p>
    {:else}
      <p class="text-faint">—</p>
    {/each}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Last deploy</dt>
    <dd class="min-w-0">
    {#if last === undefined}
      <p class="h-4 w-32 animate-pulse rounded bg-surface-2"></p>
    {:else if last}
      <a class="block min-w-0 hover:text-accent" href={href.app(id, 'deploys')}>
        <span class="block">{ago(last.time)}{#if last.by} by <span class="font-medium">{last.by}</span>{/if}</span>
        <span class="mono block truncate text-[12px] text-muted" title={last.image}>{#if last.commit}{last.commit.slice(0, 7)}{#if last.build}{" · "}build #{last.build}{/if}{:else}{shortImage(last.image)}{/if}</span>
      </a>
    {:else if last === null}
      <p class="text-faint">None recorded yet</p>
    {:else}
      <a class="text-faint hover:text-accent" href={href.app(id, 'deploys')}>See Deploys</a>
    {/if}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Add-ons</dt>
    <dd class="min-w-0">
    {#each app?.addons ?? [] as l, i (i)}
      {@const k = dbKind[l.kind] ?? { short: '?', color: '#64748b', label: l.kind }}
      <a class="flex min-w-0 items-center gap-1.5 hover:text-accent" href={href.db(l.addon)}>
        <span aria-hidden="true" class="mono flex size-4 shrink-0 items-center justify-center rounded text-[8.5px] font-bold text-white" style="background:{k.color}">{k.short}</span>
        <span class="truncate">{l.name}{l.database ? `/${l.database}` : ''}</span><span class="sr-only"> ({k.label})</span>
      </a>
    {:else}
      <p class="text-faint">None</p>
    {/each}
    </dd>
  </div>

  <div class="min-w-0">
    <dt class="label mb-1.5">Env</dt>
    <dd class="min-w-0">
    <a class="whitespace-nowrap hover:text-accent" href={href.app(id, 'config')}><span class="font-medium tabular-nums">{keys}</span> {keys === 1 ? 'key' : 'keys'}</a>
    </dd>
  </div>
</dl>
