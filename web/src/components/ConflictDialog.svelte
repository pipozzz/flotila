<script>
  // A save answered 412 (If-Match): somebody changed the record since this
  // form loaded it. The user reloads (their edits are dropped), overwrites
  // (saves their version over the other change) or goes back to editing.
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'

  // partial: the form saves only the fields it changed (project settings):
  // "Save my change" applies them over the current version.
  let { open = $bindable(false), kind = 'app', name = '', busy = false, partial = false, onreload, onoverwrite } = $props()
</script>

<Modal bind:open title="{kind[0].toUpperCase() + kind.slice(1)} changed while you were editing">
  <div class="flex items-start gap-3">
    <Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" />
    <div class="space-y-2">
      <p>Somebody else saved <b class="font-semibold text-ink">{name}</b> after you opened this form, so your changes were <b class="font-semibold text-ink">not saved</b>.</p>
      <ul class="list-disc space-y-1 pl-4 text-[13px]">
        <li><b class="font-medium text-ink">Reload</b> shows the current {kind}; your edits in this form are discarded.</li>
        {#if partial}
          <li><b class="font-medium text-ink">Save my change</b> applies just what you changed here on top of the current version.</li>
        {:else}
          <li><b class="font-medium text-ink">Overwrite</b> saves your version as it is, replacing the other change.</li>
        {/if}
      </ul>
    </div>
  </div>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)} disabled={busy}>Keep editing</button>
    <button type="button" class="btn-outline" onclick={onreload} disabled={busy}><Icon name="rotate" class="size-3.5" />Reload</button>
    <button type="button" class={partial ? 'btn-primary' : 'btn-danger'} onclick={onoverwrite} disabled={busy}>{busy ? 'Saving…' : partial ? 'Save my change' : 'Overwrite'}</button>
  {/snippet}
</Modal>
