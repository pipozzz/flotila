<script>
  // Delete with a typed confirmation and an explicit choice about data.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  let { what, name, dataLabel, ondelete } = $props() // ondelete(purge) → Promise
  let open = $state(false)
  let typed = $state('')
  let purge = $state(false)
  let busy = $state(false)
  let error = $state('')
  async function run() {
    busy = true; error = ''
    try { await ondelete(purge); open = false } catch (e) { error = e.message } finally { busy = false }
  }
</script>

<section class="rounded-xl border border-bad/30 p-5" aria-labelledby="h-danger">
  <h2 id="h-danger" class="text-[14px] font-semibold text-bad">Danger zone</h2>
  <div class="mt-2 flex flex-wrap items-center justify-between gap-3">
    <p class="text-[13px] text-muted">Stops and removes this {what}. {dataLabel ? 'Data on volumes is kept unless you choose otherwise.' : ''}</p>
    <button type="button" class="btn-danger" onclick={() => { typed = ''; purge = false; error = ''; open = true }}><Icon name="x" class="size-3.5" />Delete</button>
  </div>
</section>

<Modal bind:open title="Delete {name}?">
  <p>This cannot be undone. To confirm, type <b class="mono text-ink">{name}</b>.</p>
  <input class="input mono mt-3" bind:value={typed} aria-label="Type the name to confirm" autocomplete="off" />
  {#if dataLabel}
    <label class="mt-3 flex items-start gap-2.5 text-[13px] text-ink">
      <input type="checkbox" bind:checked={purge} class="mt-0.5 size-4 accent-[var(--bad)]" />
      <span>{dataLabel}<span class="block text-[12px] text-faint">Unchecked, the data stays on its node and a new {what} with the same name picks it up again.</span></span>
    </label>
  {/if}
  {#if error}<p class="mt-3 text-[13px] text-bad" role="alert">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn h-9 bg-bad px-4 text-white hover:opacity-90" disabled={typed !== name || busy} onclick={run}>{busy ? 'Deleting…' : purge ? 'Delete with data' : 'Delete'}</button>
  {/snippet}
</Modal>
