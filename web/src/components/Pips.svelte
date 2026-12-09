<script>
  // Instance pips: filled = running. Text stays for screen readers and copy.
  let { running, count } = $props()
  const pips = $derived(Array.from({ length: Math.min(count, 10) }, (_, i) => i < running))
</script>

<span class="inline-flex items-center gap-2">
  <span class="flex gap-[3px]" aria-hidden="true">
    {#each pips as on}
      <span class="h-3.5 w-1.5 rounded-[2px] transition-colors {on ? 'bg-ok shadow-[0_0_8px_-1px_var(--ok)]' : 'bg-line-strong'}"></span>
    {/each}
  </span>
  <span class="mono text-xs tabular-nums {running < count ? 'text-warn' : 'text-muted'}">{running}/{count}<span class="sr-only"> instances running</span></span>
</span>
