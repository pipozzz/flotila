<script>
  // Review before saving (#744): the server's dry run of the same request
  // (api.reviewApp) shown before the save. review: { new, unchanged,
  // changes, env {added, changed, removed}, impact {kind, summary},
  // warnings, approval, freeze }. Back returns to the form; Save sends the
  // real request.
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import DeployDiff from './DeployDiff.svelte'

  let { open = $bindable(false), review = null, busy = false, saveLabel = 'Save and deploy', onsave } = $props()
  const impactTone = { none: 'text-ok', in_place: 'text-ok', restart: 'text-warn', replace: 'text-bad', unknown: 'text-muted' }
  const envCount = $derived(review ? review.env.added.length + review.env.changed.length + review.env.removed.length : 0)
  const blocked = $derived(!!review?.freeze?.blocks)
</script>

<Modal bind:open title="Review changes" wide>
  {#if review}
    <div class="grid grid-cols-[minmax(0,1fr)] gap-4 text-[13px]">
      {#if review.unchanged}
        <p class="text-muted">Nothing changes: the saved app is the same as this form.</p>
      {/if}
      {#if review.freeze}
        <p role="alert" class="flex items-start gap-2 {review.freeze.blocks ? 'text-bad' : 'text-warn'}"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{review.freeze.message}{review.freeze.blocks ? ': saving is refused until the window ends.' : ': the change waits for an approval, which checks the freeze again.'}</span></p>
      {/if}
      {#if review.approval}
        <p role="note" class="flex items-start gap-2 text-warn"><Icon name="shield" class="mt-0.5 size-3.5 shrink-0" /><span>{review.approval.message}. Saving sends it for approval; nothing deploys until then.</span></p>
      {/if}
      <section aria-labelledby="rv-deploy">
        <h3 id="rv-deploy" class="label mb-1.5">What happens</h3>
        <p class={impactTone[review.impact?.kind] ?? ''}>{review.impact?.summary}</p>
      </section>
      {#if !review.new}
        <section aria-labelledby="rv-settings">
          <h3 id="rv-settings" class="label mb-1.5">Settings</h3>
          <DeployDiff changes={review.changes} empty="No settings change." />
        </section>
      {/if}
      {#if envCount}
        <section aria-labelledby="rv-env">
          <h3 id="rv-env" class="label mb-1.5">Environment variables <span class="font-normal normal-case text-faint">(values are not shown)</span></h3>
          <ul class="flex flex-wrap gap-1.5">
            {#each review.env.added as k (k)}<li class="chip mono !text-ok" title="added">+ {k}</li>{/each}
            {#each review.env.changed as k (k)}<li class="chip mono !text-warn" title="changed">~ {k}</li>{/each}
            {#each review.env.removed as k (k)}<li class="chip mono !text-bad" title="removed">− {k}</li>{/each}
          </ul>
        </section>
      {/if}
      {#if review.warnings?.length}
        <section aria-labelledby="rv-warn">
          <h3 id="rv-warn" class="label mb-1.5">Warnings</h3>
          <ul class="list-disc space-y-1 pl-4 text-warn">
            {#each review.warnings as w}<li>{w}</li>{/each}
          </ul>
        </section>
      {/if}
    </div>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)} disabled={busy}>Back</button>
    <button type="button" class="btn-primary" onclick={onsave} disabled={busy || blocked}><Icon name="rocket" class="size-3.5" />{busy ? 'Saving…' : review?.approval ? 'Send for approval' : saveLabel}</button>
  {/snippet}
</Modal>
