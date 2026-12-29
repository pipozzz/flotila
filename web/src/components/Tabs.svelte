<script>
  // Route-backed tabs (links), with arrow-key movement. tabs is one row of
  // pages; groups are tabs that hold pages: the open one's pages are a
  // second row (none for a tab with a single page).
  import TabRow from './TabRow.svelte'
  let { tabs = null, groups = null, active, label = 'Sections' } = $props()
  // tabs: [{key,label,icon,href}], groups: [{label,icon,pages: tabs}]
  const open = $derived(groups?.find((g) => g.pages.some((p) => p.key === active)) ?? groups?.[0])
  const top = $derived(groups ? groups.map((g) => ({ key: g.label, label: g.label, icon: g.icon, href: g.pages[0].href })) : tabs)
</script>

<TabRow tabs={top} active={groups ? open?.label : active} {label} />
{#if open?.pages.length > 1}
  <div class="mt-3"><TabRow tabs={open.pages} {active} label={`${open.label} pages`} small /></div>
{/if}
