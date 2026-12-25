<script>
  // Leaving a form with unsaved changes (#733): the router undid the hash
  // change and holds its target in leave.pending until this asks. The
  // changes stay as a draft in this browser either way.
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { leave, leaveNow, stay } from '../lib/router.svelte.js'
</script>

<Modal bind:open={() => !!leave.pending, (v) => { if (!v) stay() }} title="Leave without saving?">
  <div class="flex items-start gap-3">
    <Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" />
    <p>This form has changes that are <b class="font-semibold text-ink">not saved</b>. They are kept as a draft in this browser for 7 days and offered when you open the form again, without secret values.</p>
  </div>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => stay()}>Stay</button>
    <button type="button" class="btn-primary" onclick={() => leaveNow()}>Leave</button>
  {/snippet}
</Modal>
