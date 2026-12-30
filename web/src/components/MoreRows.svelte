<script>
  // The footer of a long list (#550): how many rows show, and buttons for
  // the next page or all of them. Nothing when everything shows.
  import { PAGE } from '../lib/lists.svelte.js'
  let { shown, total, onmore, onall, what = 'rows', step = PAGE } = $props()
</script>

{#if total > shown}
  <div class="flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-t border-line px-4 py-2.5 text-[12.5px]">
    <span class="text-muted tabular-nums">{shown} of {total} {what}</span>
    <button type="button" class="font-medium text-accent hover:underline" onclick={onmore}>Show {Math.min(step, total - shown)} more</button>
    {#if total - shown > step}<button type="button" class="text-muted hover:text-ink hover:underline" onclick={onall}>Show all</button>{/if}
  </div>
{/if}
