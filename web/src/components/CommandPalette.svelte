<script>
  // ⌘K / Ctrl+K: jump anywhere, run quick actions. ARIA combobox + listbox.
  import Icon from './Icon.svelte'
  import Health from './Health.svelte'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { appHealth, dbHealth, dbKind } from '../lib/format.js'
  import { setTheme } from '../lib/theme.svelte.js'

  let { open = $bindable(false), onlogout } = $props()
  let q = $state('')
  let active = $state(0)
  let input = $state()
  let listEl = $state()

  const items = $derived.by(() => {
    const out = [
      { group: 'Navigation', icon: 'grid', title: 'Fleet overview', run: () => go(href.overview()) },
      { group: 'Navigation', icon: 'rollout', title: 'Rollouts', run: () => go(href.rollouts()) },
      ...(can.deployAny() ? [{ group: 'Navigation', icon: 'plus', title: 'New rollout', run: () => go(href.newRollout()) }] : []),
      { group: 'Navigation', icon: 'code', title: 'Plan from file (flotila.yaml)', run: () => go(href.plan()) },
      { group: 'Navigation', icon: 'upload', title: 'Import from docker-compose', run: () => go(href.importCompose()) },
      { group: 'Navigation', icon: 'eye', title: 'Image watches', run: () => go(href.watches()) },
      { group: 'Navigation', icon: 'globe', title: 'Uptime checks and status pages', run: () => go(href.uptime()) },
      { group: 'Navigation', icon: 'bell', title: 'On-call schedules and incidents', run: () => go(href.oncall()) },
      { group: 'Navigation', icon: 'list', title: 'Events: deploys, builds, alerts, changes', run: () => go(href.events()) },
      { group: 'Navigation', icon: 'alert', title: 'Security: image vulnerabilities', run: () => go(href.security()) },
      ...(can.deployAny() ? [{ group: 'Navigation', icon: 'plus', title: 'New watch', run: () => go(href.newWatch()) }] : []),
      { group: 'Navigation', icon: 'template', title: 'Templates', run: () => go(href.templates()) },
      ...(can.admin() ? [{ group: 'Navigation', icon: 'users', title: 'Users', run: () => go(href.users()) }, { group: 'Navigation', icon: 'bell', title: 'Notifications', run: () => go(href.notifications()) }, { group: 'Navigation', icon: 'shield', title: 'Edge: nodes, certificates, routes, CrowdSec', run: () => go(href.edge()) }, { group: 'Navigation', icon: 'box', title: 'Components: edge, logs, tracing, autoscaler, registry, snapshots', run: () => go(href.components()) }, { group: 'Navigation', icon: 'layers', title: 'System: release, schema, backups', run: () => go(href.system()) }] : []),
      ...(fleet.projects.filter((p) => can.admin(p.name)).map((p) => ({ group: 'Navigation', icon: 'settings', title: `Project settings: ${p.name}`, run: () => go(href.project(p.name)) }))),
      { group: 'Navigation', icon: 'key', title: 'Account and API tokens', run: () => go(href.account()) },
    ]
    for (const p of fleet.projects)
      for (const e of p.environments)
        out.push({ group: 'Environments', icon: 'layers', title: `${p.name} / ${e}`, hint: `${p.apps?.[e] ?? 0} apps`, run: () => go(href.env(p.name, e)) })
    for (const a of fleet.apps)
      out.push({ group: 'Apps', icon: 'box', title: a.name, sub: `${a.project} / ${a.environment}`, health: appHealth(a), run: () => go(href.app(a.id)) })
    for (const d of fleet.dbs)
      out.push({ group: 'Databases', icon: 'db', title: d.name, sub: `${dbKind[d.kind]?.label ?? d.kind} · ${d.project} / ${d.environment}`, health: dbHealth(d), run: () => go(href.db(d.id)) })
    for (const p of fleet.projects)
      for (const e of p.environments) {
        out.push({ group: 'Create', icon: 'plus', title: `New app in ${p.name} / ${e}`, run: () => go(href.newApp(p.name, e)) })
        out.push({ group: 'Create', icon: 'db', title: `New database in ${p.name} / ${e}`, run: () => go(href.newDB(p.name, e)) })
        out.push({ group: 'Create', icon: 'upload', title: `Import docker-compose into ${p.name} / ${e}`, run: () => go(href.importCompose(p.name, e)) })
      }
    for (const a of fleet.apps)
      out.push({ group: 'Logs', icon: 'logs', title: `Logs: ${a.name}`, sub: `${a.project} / ${a.environment}`, run: () => go(href.app(a.id, 'logs')) })
      if (can.deploy(a.id)) out.push({ group: 'Logs', icon: 'terminal', title: `Shell: ${a.name}`, sub: `${a.project} / ${a.environment}`, run: () => go(href.app(a.id, 'shell')) })
    out.push(
      { group: 'Actions', icon: 'sun', title: 'Light theme', run: () => setTheme('light') },
      { group: 'Actions', icon: 'moon', title: 'Dark theme', run: () => setTheme('dark') },
      { group: 'Actions', icon: 'monitor', title: 'System theme', run: () => setTheme('system') },
      { group: 'Actions', icon: 'logout', title: 'Sign out', run: () => onlogout?.() },
    )
    return out
  })

  // Subsequence match, scored: prefix > word start > anywhere.
  function score(item, query) {
    const hay = `${item.title} ${item.sub ?? ''}`.toLowerCase()
    if (!query) return 1
    if (hay.startsWith(query)) return 100
    const i = hay.indexOf(query)
    if (i >= 0) return 60 - Math.min(i, 30) + (hay[i - 1] === ' ' || hay[i - 1] === '/' ? 20 : 0)
    let j = 0
    for (const c of hay) if (c === query[j]) j++
    return j === query.length ? 10 : 0
  }
  const results = $derived.by(() => {
    const query = q.trim().toLowerCase()
    const r = items.map((it) => ({ it, s: score(it, query) })).filter((x) => x.s > 0)
    if (query) r.sort((a, b) => b.s - a.s)
    else return r.filter((x) => x.it.group !== 'Logs' && x.it.group !== 'Create').slice(0, 40).map((x) => x.it)
    return r.slice(0, 40).map((x) => x.it)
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
  $effect(() => {
    if (open) { q = ''; queueMicrotask(() => input?.focus()) }
  })
  $effect(() => {
    listEl?.querySelector(`[data-i="${active}"]`)?.scrollIntoView({ block: 'nearest' })
  })

  function run(it) { open = false; it.run() }
  function key(e) {
    if (e.key === 'ArrowDown') { e.preventDefault(); active = (active + 1) % results.length }
    else if (e.key === 'ArrowUp') { e.preventDefault(); active = (active - 1 + results.length) % results.length }
    else if (e.key === 'Enter' && results[active]) { e.preventDefault(); run(results[active]) }
    else if (e.key === 'Escape') { open = false }
  }
</script>

<svelte:window onkeydown={(e) => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); open = !open }
  else if (e.key === '/' && !open && !/INPUT|TEXTAREA|SELECT/.test(document.activeElement?.tagName)) { e.preventDefault(); open = true }
}} />

{#if open}
  <div class="fixed inset-0 z-50 flex items-start justify-center bg-black/40 p-4 pt-[12vh] backdrop-blur-sm" role="presentation"
    onmousedown={(e) => e.target === e.currentTarget && (open = false)}>
    <div class="animate-rise w-full max-w-xl overflow-hidden rounded-2xl border border-line bg-surface shadow-pop" role="dialog" aria-modal="true" aria-label="Command palette">
      <div class="flex items-center gap-3 border-b border-line px-4">
        <span class="text-faint"><Icon name="search" class="size-[18px]" /></span>
        <input bind:this={input} bind:value={q} onkeydown={key} placeholder="Search apps, databases, environments or actions…"
          class="h-14 flex-1 bg-transparent text-[16px] text-ink placeholder:text-faint focus:outline-none"
          role="combobox" aria-expanded="true" aria-controls="cmdk-list" aria-activedescendant="cmdk-{active}" aria-autocomplete="list" />
        <kbd class="rounded border border-line px-1.5 py-0.5 text-[11px] text-faint">esc</kbd>
      </div>
      <div bind:this={listEl} id="cmdk-list" role="listbox" aria-label="Results" class="max-h-[50vh] overflow-y-auto p-2">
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
              {#if it.hint}<span class="text-xs text-faint">{it.hint}</span>{/if}
              {#if i === active}<span class="text-faint"><Icon name="chevron" /></span>{/if}
            </div>
          {/each}
        {:else}
          <p class="px-3 py-10 text-center text-sm text-muted">Nothing found for “{q}”.</p>
        {/each}
      </div>
      <div class="flex items-center gap-4 border-t border-line px-4 py-2 text-[11px] text-faint">
        <span><kbd class="mono">↑↓</kbd> navigate</span><span><kbd class="mono">↵</kbd> open</span><span class="ml-auto">flotila</span>
      </div>
    </div>
  </div>
{/if}
