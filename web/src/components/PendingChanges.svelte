<script>
  // Changes of this app or database waiting for an approval (protected
  // environment); decided on the Approvals page.
  import CompactBanner from './CompactBanner.svelte'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { pendingFor } from '../lib/approvals.svelte.js'

  let { id } = $props()
  const waiting = $derived(pendingFor(id))
</script>

{#if waiting.length}
  <CompactBanner icon="clock" label="Changes waiting for an approval">
    {#snippet summary()}{waiting.length === 1 ? 'A change waits' : `${waiting.length} changes wait`} for an approval (protected environment){/snippet}
    {#snippet actions()}<a class="btn-outline h-7 px-2.5 text-[12.5px]" href={href.approvals()}>Review</a>{/snippet}
    <ul class="grid gap-0.5 text-muted">
      {#each waiting as a (a.id)}
        <li>{a.summary}{#if a.fields?.length}{' '}<span class="mono text-[12px]">({a.fields.join(', ')})</span>{/if}, asked by {a.requested_by} {ago(a.requested)}{#if (a.required ?? 1) > 1}; {a.approvals?.length ?? 0} of {a.required} approvals{#if a.approvals?.length}{' '}({a.approvals.map((v) => v.user).join(', ')}){/if}{/if}</li>
      {/each}
    </ul>
  </CompactBanner>
{/if}
