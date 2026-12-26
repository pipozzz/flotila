<script>
  import { plural } from '../lib/plural.js'
  // Delete with a typed confirmation and an explicit choice about data.
  // trashDays > 0: the delete moves it to the project's trash (restorable
  // in project settings); canSkip (admins) may delete it for good at once.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import DeleteImpact from './DeleteImpact.svelte'
  // preview(purge, final) → Promise of the delete's dry run (#828), shown in the dialog.
  let { what, name, dataLabel, ondelete, preview = null, trashDays = 0, canSkip = false } = $props() // ondelete(purge, final) → Promise
  let refused = $state(false)
  let open = $state(false)
  let typed = $state('')
  let purge = $state(false)
  let final = $state(false)
  const trashed = $derived(trashDays > 0 && !final)
  let busy = $state(false)
  let error = $state('')
  async function run() {
    busy = true; error = ''
    try { await ondelete(purge, trashDays > 0 && final); open = false } catch (e) { error = e.message } finally { busy = false }
  }
</script>

<section class="rounded-xl border border-bad/30 p-5" aria-labelledby="h-danger">
  <h2 id="h-danger" class="text-[14px] font-semibold text-bad">Danger zone</h2>
  <div class="mt-2 flex flex-wrap items-center justify-between gap-3">
    <p class="text-[13px] text-muted">Stops and removes this {what}. {trashDays > 0 ? `It stays in the project's trash for ${plural(trashDays, 'day')}, restorable in project settings.` : ''} {dataLabel ? 'Data on volumes is kept unless you choose otherwise.' : ''}</p>
    <button type="button" class="btn-danger" onclick={() => { typed = ''; purge = false; final = false; error = ''; refused = false; open = true }}><Icon name="x" class="size-3.5" />Delete</button>
  </div>
</section>

<Modal bind:open title="Delete {name}?">
  <p>{trashed ? `It goes to the project's trash for ${plural(trashDays, 'day')} (Project settings → Danger zone), then it is purged.` : 'This cannot be undone.'} To confirm, type <b class="mono text-ink">{name}</b>.</p>
  <input class="input mono mt-3" bind:value={typed} aria-label="Type the name to confirm" autocomplete="off" />
  {#if dataLabel}
    <label class="mt-3 flex items-start gap-2.5 text-[13px] text-ink">
      <input type="checkbox" bind:checked={purge} class="mt-0.5 size-4 accent-[var(--bad)]" />
      <span>{dataLabel}<span class="block text-[12px] text-faint">Unchecked, the data stays on its node and a new {what} with the same name picks it up again.</span></span>
    </label>
  {/if}
  {#if trashDays > 0 && canSkip}
    <label class="mt-3 flex items-start gap-2.5 text-[13px] text-ink">
      <input type="checkbox" bind:checked={final} class="mt-0.5 size-4 accent-[var(--bad)]" />
      <span>Delete for good now<span class="block text-[12px] text-faint">Skip the trash: it cannot be restored.</span></span>
    </label>
  {/if}
  {#if preview && open}
    <DeleteImpact key="{purge}-{final}" load={() => preview(purge, trashDays > 0 && final)} onresult={(r) => (refused = r === undefined || !!r?.refused)} />
  {/if}
  {#if error}<p class="mt-3 text-[13px] text-bad" role="alert">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn h-9 bg-bad px-4 text-white hover:opacity-90" disabled={typed !== name || busy || refused} onclick={run}>{busy ? 'Deleting…' : trashed ? 'Move to trash' : purge ? 'Delete with data' : 'Delete'}</button>
  {/snippet}
</Modal>
