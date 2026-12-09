<script>
  // App labels as small chips. `max` caps how many show; the rest is "+n".
  let { labels = {}, max = 0, class: cls = '' } = $props()
  const all = $derived(Object.entries(labels ?? {}))
  const shown = $derived(max ? all.slice(0, max) : all)
</script>

{#if all.length}
  <span class="inline-flex flex-wrap items-center gap-1 {cls}">
    {#each shown as [k, v] (k)}
      <span class="mono inline-flex max-w-full items-center truncate rounded-md border border-line bg-surface-2 px-1.5 py-px text-[11px] leading-[1.5] text-muted" title="{k}{v ? `=${v}` : ''}">
        <span class="text-faint">{k}</span>{#if v}<span class="text-faint">=</span><span class="text-ink">{v}</span>{/if}
      </span>
    {/each}
    {#if all.length > shown.length}<span class="text-[11px] text-faint" title={all.slice(shown.length).map(([k, v]) => (v ? `${k}=${v}` : k)).join(', ')}>+{all.length - shown.length}</span>{/if}
  </span>
{/if}
