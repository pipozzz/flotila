<script>
  // A draft of this form kept from an earlier visit (lib/drafts.svelte.js,
  // #733): restore it or throw it away. Says when the record changed since
  // and which secret values the draft did not keep.
  import Icon from './Icon.svelte'
  import { ago } from '../lib/drafts.js'

  let { draft, kind = "record", class: cls = "mt-4" } = $props()
  const o = $derived(draft.offer)
</script>

{#if o}
  <section class="card {cls} border-info/30 bg-info/[.05] px-4 py-3 text-[13px]" aria-label="Unsaved draft">
    <div class="flex flex-wrap items-start gap-x-3 gap-y-2">
      <span class="mt-0.5 text-info"><Icon name="clock" class="size-4" /></span>
      <div class="min-w-[14rem] flex-1 space-y-1">
        <p class="font-medium text-ink">You have unsaved changes in this form from {ago(o.at)}.</p>
        {#if o.stale}<p class="text-warn">The {kind} was changed since then: restoring puts your draft over the current version, so check it before saving.</p>{/if}
        {#if draft.secrets}<p class="text-muted">Drafts never keep {draft.secrets}: enter them again.</p>{/if}
      </div>
      <div class="flex shrink-0 items-center gap-2">
        <button type="button" class="btn-ghost h-8" onclick={() => draft.discard()}>Discard</button>
        <button type="button" class="btn-outline h-8" onclick={() => draft.restoreDraft()}><Icon name="rotate" class="size-3.5" />Restore draft</button>
      </div>
    </div>
  </section>
{/if}
