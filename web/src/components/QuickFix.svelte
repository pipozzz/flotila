<script>
  // One button that applies a change the server offers (internal/server/
  // fixes.go): a PATCH of the app or an undo of its last change, sent as
  // the user, with Undo in the toast.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { splitId } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo, undoApp } from '../lib/undo.js'

  let { fix, ondone = () => {}, class: cls = '' } = $props()
  let busy = $state(false)

  async function apply() {
    busy = true
    try {
      if (fix.action === 'undo') { await undoApp(fix.app, '', ondone); return }
      const r = await api.patchApp(fix.app, fix.patch)
      offerUndo(fix.app, r, `${splitId(fix.app).name}: deploying the change`, ondone)
      for (const w of r?.warnings ?? []) toast(w, 'bad', 8000)
      ondone()
    } catch (e) {
      toast(e.message, e.held ? 'ok' : 'bad', 8000)
    } finally { busy = false }
  }
</script>

{#if can.deploy(splitId(fix.app).project)}
  <button type="button" class="btn-outline h-auto min-h-7 px-2.5 py-1 text-left text-[12.5px] {cls}" disabled={busy} onclick={apply}><Icon name={fix.action === 'undo' ? 'rotate' : 'check'} class="size-3.5 shrink-0" />{busy ? 'Applying…' : fix.label}</button>
{/if}
