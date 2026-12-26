<script>
  // What an audited API write changed (GET /api/events `changes`): paths
  // like the deploy diff, secrets only as "(changed)" or "(set)".
  let { changes = [], more = 0, class: cls = '' } = $props()
  const sign = { added: '+', removed: '−', changed: '~' }
  const tone = { added: 'text-ok', removed: 'text-bad', changed: 'text-warn' }
</script>

<ul class="mono grid gap-0.5 text-[12px] {cls}" aria-label="What changed">
  {#each changes as c (c.path)}
    <li class="flex min-w-0 flex-wrap gap-x-1.5">
      <span class="font-semibold {tone[c.kind] ?? 'text-muted'}" aria-hidden="true">{sign[c.kind] ?? '~'}</span>
      <span class="sr-only">{c.kind}</span>
      <span class="break-all text-ink">{c.path}</span>
      {#if c.kind === 'changed'}
        {#if c.from}<span class="break-all text-muted line-through">{c.from}</span><span class="text-faint" aria-hidden="true">→</span><span class="sr-only">to</span>{/if}
        <span class="break-all text-ink">{c.to}</span>
      {:else if c.kind === 'added' && c.to}
        <span class="break-all text-muted">= {c.to}</span>
      {:else if c.kind === 'removed' && c.from}
        <span class="break-all text-muted">(was {c.from})</span>
      {/if}
    </li>
  {/each}
  {#if more}<li class="text-faint">… and {more} more</li>{/if}
</ul>
