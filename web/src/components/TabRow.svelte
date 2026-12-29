<script>
  // One row of Tabs: underlined, or small pills (a tab's pages).
  import Icon from './Icon.svelte'
  import { go } from '../lib/router.svelte.js'
  let { tabs, active, label = 'Sections', small = false } = $props() // tabs: [{key,label,icon,href}]
  let els = []
  let bar = $state()
  // A narrow screen shows only some tabs: keep the open one in view without
  // moving the page (the bar scrolls sideways on its own).
  $effect(() => {
    const el = els[tabs.findIndex((t) => t.key === active)]
    if (!bar || !el || bar.scrollWidth <= bar.clientWidth) return
    const l = el.getBoundingClientRect().left - bar.getBoundingClientRect().left + bar.scrollLeft, r = l + el.offsetWidth
    if (l < bar.scrollLeft) bar.scrollLeft = l - 16
    else if (r > bar.scrollLeft + bar.clientWidth) bar.scrollLeft = r - bar.clientWidth + 16
  })
  function key(e, i) {
    const n = tabs.length
    const j = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n }[e.key]
    if (j === undefined) return
    e.preventDefault(); go(tabs[j].href); queueMicrotask(() => els[j]?.focus())
  }
</script>

<div bind:this={bar} role="tablist" aria-label={label} class="flex gap-1 overflow-x-auto overflow-y-hidden [scrollbar-width:none] {small ? '' : 'border-b border-line'}">
  {#each tabs as t, i (t.key)}
    {@const sel = t.key === active}
    <a bind:this={els[i]} role="tab" href={t.href} aria-selected={sel} tabindex={sel ? 0 : -1} onkeydown={(e) => key(e, i)}
      class="relative inline-flex shrink-0 items-center gap-1.5 px-3 font-medium max-sm:min-h-11 {small ? `h-8 rounded-lg text-[12.5px] ${sel ? 'bg-accent/10 text-accent' : 'text-muted hover:text-ink'}` : `pb-2.5 pt-1 text-[13.5px] ${sel ? 'text-ink' : 'text-muted hover:text-ink'}`}">
      {#if !small}<Icon name={t.icon} class="size-3.5" />{/if}{t.label}
      {#if sel && !small}<span class="absolute inset-x-2 bottom-0 h-0.5 rounded-full bg-accent" style="box-shadow:0 0 12px var(--accent)"></span>{/if}
    </a>
  {/each}
</div>
