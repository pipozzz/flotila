<script>
  // Route-backed tabs (links), with arrow-key movement.
  import Icon from './Icon.svelte'
  import { go } from '../lib/router.svelte.js'
  let { tabs, active, label = 'Sections' } = $props() // tabs: [{key,label,icon,href}]
  let els = []
  function key(e, i) {
    const n = tabs.length
    const j = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n }[e.key]
    if (j === undefined) return
    e.preventDefault(); go(tabs[j].href); queueMicrotask(() => els[j]?.focus())
  }
</script>

<div role="tablist" aria-label={label} class="flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none]">
  {#each tabs as t, i (t.key)}
    {@const sel = t.key === active}
    <a bind:this={els[i]} role="tab" href={t.href} aria-selected={sel} tabindex={sel ? 0 : -1} onkeydown={(e) => key(e, i)}
      class="relative inline-flex shrink-0 items-center gap-1.5 px-3 pb-2.5 pt-1 text-[13.5px] font-medium {sel ? 'text-ink' : 'text-muted hover:text-ink'}">
      <Icon name={t.icon} class="size-3.5" />{t.label}
      {#if sel}<span class="absolute inset-x-2 bottom-0 h-0.5 rounded-full bg-accent" style="box-shadow:0 0 12px var(--accent)"></span>{/if}
    </a>
  {/each}
</div>
