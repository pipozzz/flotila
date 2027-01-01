// Undo the last change of an app (#728): after a save the toast offers
// Undo for 15 s with the ETag the save answered, so the undo never
// overwrites a change someone made meanwhile (412: the deploy history).
import { api } from './api.js'
import { toast } from './toast.svelte.js'

// offerUndo shows message with an Undo button; after: reload the page.
export function offerUndo(id, res, message, after) {
  if (!res?.etag) { toast(message); return }
  toast(message, 'ok', 15000, { label: 'Undo', run: () => undoApp(id, res.etag, after) })
}

// undoApp undoes the app's last change (etag: what the caller saw after
// it; empty: the app as it is now).
export async function undoApp(id, etag, after) {
  try {
    const r = await api.undoApp(id, etag)
    toast(r.action === 'resume' ? 'Undone: resuming' : r.action === 'pause' ? 'Undone: pausing again' : 'Undone: deploying the earlier settings')
    for (const w of r.warnings ?? []) toast(`Policy warning: ${w}`, 'bad', 8000)
  } catch (e) {
    if (e.held) return // the approval toast says it
    toast(e.status === 412 ? 'Not undone: the app changed since. Its Deploys tab shows what changed and rolls back from there.' : `Not undone: ${e.message}`, 'bad', 8000)
  } finally { after?.() }
}

// trashed says that an app or add-on went to its project's trash, with Undo
// (restoring needs the project's admin) for 15 s. ids: one, or several in the
// order they are restored (an app after its add-ons).
export function trashed(project, ids, message, canRestore, after) {
  if (!canRestore) { toast(message); return }
  toast(message, 'ok', 15000, { label: 'Undo', run: async () => {
    try { for (const id of [ids].flat()) await api.restoreTrash(project, id); toast('Restored from the trash: starting again'); after?.() } catch (e) {
      if (!e.held) toast(`Not restored: ${e.message}`, 'bad', 8000)
    }
  } })
}
