<script>
  import { plural } from '../lib/plural.js'
  // One template in a gallery: monogram, title, what it creates.
  import Icon from './Icon.svelte'
  import { dbKind } from '../lib/format.js'
  import { tint, sourceLabel } from '../lib/templates.svelte.js'

  let { t, href = null, updates = 0, children } = $props()
  const kinds = $derived([...new Set(Object.values(t.databases ?? {}).map((d) => d.kind))])
  const apps = $derived(Object.keys(t.apps ?? {}).length)
  // Image with the params' defaults filled in (ghost:5-alpine, not ghost:${version}).
  const image = $derived((Object.values(t.apps ?? {})[0]?.image ?? '').replace(/\$\{([a-z_][a-z0-9_]*)\}/g, (m, k) => t.params?.find((p) => p.name === k)?.default || m))
</script>

{#snippet body()}
  <div class="flex items-start gap-3">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl text-[15px] font-bold uppercase text-white"
      style="background:linear-gradient(135deg, {tint(t.name)}, color-mix(in oklab, {tint(t.name)} 55%, black))" aria-hidden="true">{t.title.slice(0, 1)}</span>
    <span class="min-w-0 flex-1">
      <span class="flex items-center gap-2">
        <span class="truncate text-[15px] font-semibold">{t.title}</span>
        <span class="max-w-28 shrink-0 truncate rounded-full px-1.5 py-px text-[10.5px] font-medium {sourceLabel(t) === 'built-in' ? 'bg-surface-3 text-muted' : sourceLabel(t) === 'custom' ? 'bg-accent/10 text-accent' : 'bg-ok/10 text-ok'}"
          title={sourceLabel(t) === 'built-in' || sourceLabel(t) === 'custom' ? undefined : `From the registry ${t.source}`}>{sourceLabel(t)}</span>
      </span>
      <span class="mono block truncate text-[11.5px] text-faint" title={image}>{image}</span>
    </span>
  </div>
  {#if t.description}<p class="mt-2.5 line-clamp-2 text-[13px] text-muted">{t.description}</p>{/if}
  <div class="mt-3 flex flex-wrap gap-1.5">
    <span class="chip"><Icon name="box" class="size-3" />{plural(apps, 'app')}</span>
    {#each kinds as k (k)}<span class="chip"><Icon name="db" class="size-3" />{dbKind[k]?.label ?? k}</span>{/each}
    {#if t.version}<span class="chip mono" title="Template version">v{t.version.replace(/^v/, '')}</span>{/if}
    {#if t.params?.length}<span class="chip">{plural(t.params.length, 'setting')}</span>{/if}
    {#if updates}<span class="chip bg-accent/10 text-accent" title="Apps deployed from an older version of this template">{updates === 1 ? '1 app can update' : `${updates} apps can update`}</span>{/if}
  </div>
{/snippet}

{#if href}
  <a {href} class="card group block p-4 transition-[border-color,box-shadow,transform] hover:-translate-y-0.5 hover:border-accent/50 hover:shadow-pop">{@render body()}</a>
{:else}
  <div class="card flex w-full min-w-0 flex-col p-4">
    {@render body()}
    {#if children}<div class="mt-auto flex flex-wrap gap-2 pt-4">{@render children()}</div>{/if}
  </div>
{/if}
