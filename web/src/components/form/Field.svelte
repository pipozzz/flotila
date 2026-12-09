<script>
  // Label + control + hint/error, wired with ids for screen readers.
  let { label, id, hint = '', error = '', optional = false, children } = $props()
</script>

<div class="min-w-0">
  <label for={id} class="mb-1.5 flex items-baseline gap-2 text-[13px] font-medium text-ink">
    {label}{#if optional}<span class="text-[11.5px] font-normal text-faint">optional</span>{/if}
  </label>
  {@render children()}
  {#if error}
    <p id="{id}-err" class="mt-1.5 text-[12px] text-bad">{error}</p>
  {:else if hint}
    <p id="{id}-hint" class="mt-1.5 text-[12px] leading-snug text-faint">{hint}</p>
  {/if}
</div>
