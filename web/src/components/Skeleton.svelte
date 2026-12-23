<script>
  // The loading pattern: grey blocks in the shape of what comes, so the
  // page does not jump when it arrives. rows: list rows in a card; cards: a
  // grid of tiles; lines: text lines without a card. h: each block's height.
  let { rows = 3, kind = 'rows', h = 'h-12', cols = 'sm:grid-cols-2 lg:grid-cols-3', label = 'Loading', class: cls = '' } = $props()
  const n = $derived(Array.from({ length: rows }, (_, i) => i))
</script>

<div aria-busy="true" role="status" aria-label={label} class={cls}>
  <span class="sr-only">{label}…</span>
  {#if kind === 'cards'}
    <div class="grid gap-4 {cols}">{#each n as i (i)}<div class="{h} animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
  {:else if kind === 'lines'}
    <div class="space-y-2">{#each n as i (i)}<div class="h-4 animate-pulse rounded bg-surface-2" style="width:{[92, 78, 85, 64][i % 4]}%"></div>{/each}</div>
  {:else}
    <div class="card space-y-3 p-5">{#each n as i (i)}<div class="{h} animate-pulse rounded-lg bg-surface-2"></div>{/each}</div>
  {/if}
</div>
