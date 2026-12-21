<script>
  // Changes of this app or database waiting for an approval (protected
  // environment); decided on the Approvals page.
  import Icon from './Icon.svelte'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { pendingFor } from '../lib/approvals.svelte.js'

  let { id } = $props()
  const waiting = $derived(pendingFor(id))
</script>

{#if waiting.length}
  <section class="card mt-6 flex flex-wrap items-start gap-3 border-info/30 bg-info/[.05] px-5 py-3" aria-label="Changes waiting for an approval">
    <span class="mt-0.5 text-info"><Icon name="clock" class="size-4" /></span>
    <div class="min-w-0 flex-1 text-[13px]">
      <p class="font-medium">{waiting.length === 1 ? 'A change waits' : `${waiting.length} changes wait`} for an approval (protected environment)</p>
      <ul class="mt-1 grid gap-0.5 text-muted">
        {#each waiting as a (a.id)}
          <li>{a.summary}{#if a.fields?.length} <span class="mono text-[12px]">({a.fields.join(', ')})</span>{/if}, asked by {a.requested_by} {ago(a.requested)}{#if (a.required ?? 1) > 1}; {a.approvals?.length ?? 0} of {a.required} approvals{#if a.approvals?.length} ({a.approvals.map((v) => v.user).join(', ')}){/if}{/if}</li>
        {/each}
      </ul>
    </div>
    <a class="btn-outline h-8 text-[12.5px]" href={href.approvals()}>Review</a>
  </section>
{/if}
