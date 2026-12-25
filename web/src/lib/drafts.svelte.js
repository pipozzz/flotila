// Form drafts (#733): useDraft keeps a long form's state in localStorage
// while it is edited and offers it back when the form opens again
// (DraftBanner), and guards leaving the form with unsaved changes (a hash
// change asks through LeaveGuard, closing or reloading the tab through
// beforeunload). Call it while the form component initialises:
//
//   const draft = useDraft({
//     form: 'app', id,                 // the key: form + record id (none for a new one)
//     etag: () => etag,                // the record's ETag when the form was filled; left out,
//                                      // a fingerprint of the form as it was filled stands in
//     ready: () => !loading,           // the form shows what it will edit
//     snapshot: () => ({ name, ... }), // plain data WITHOUT secret values
//     restore: (d) => { ... },         // put a snapshot back into the form
//     secrets: 'env values',           // what the draft leaves out, for the banner
//     keep: (hash) => bool,            // addresses that stay in the form (default: the same path)
//   })
//   <form {@attach draft.track}> ... <DraftBanner {draft} />
//   draft.clear() after a successful save, draft.reset() after a reload.
//
// The form counts as changed only once the user typed or clicked in it:
// until then the baseline follows the snapshot, so defaults filled in
// after loading (lists, connections) are not taken for an edit.
import { onDestroy, tick, untrack } from 'svelte'
import { draftKey, saveDraft, loadDraft, clearDraft, pruneDrafts, isStale, scrub, samePage, fingerprint } from './drafts.js'
import { guardLeave } from './router.svelte.js'

const store = (() => { try { return window.localStorage } catch { return null } })()
let pruned = false

export function useDraft({ form, id = '', etag = null, ready = () => true, snapshot, restore, secrets = '', keep = null }) {
  if (!pruned && store) { pruned = true; pruneDrafts(store) }
  const key = draftKey(form, id)
  const here = location.hash
  keep ??= (next) => samePage(next, here)
  const st = $state({ offer: null, dirty: false, started: false, secrets })
  let baseline = null, touched = false, timer = 0, pending = false
  const now = () => JSON.stringify(scrub(snapshot()))
  let filled = ''
  const tag = () => (etag ? etag() || '' : id && filled ? fingerprint(filled) : '')

  function write() {
    clearTimeout(timer); timer = 0
    if (!pending || !store) return
    pending = false
    if (st.dirty) saveDraft(store, key, { data: JSON.parse(now()), etag: tag() })
    else clearDraft(store, key)
  }

  // Ready: take the baseline and look for a draft that differs from it.
  // Not ready again (a modal closed, the form reloading): what is pending
  // is written and the next ready starts over.
  $effect(() => {
    const r = !!ready()
    untrack(() => {
      if (r && !st.started) {
        touched = false; st.dirty = false; st.offer = null
        baseline = filled = now()
        const d = store && loadDraft(store, key)
        if (d && JSON.stringify(d.data) !== baseline) st.offer = { at: d.at, stale: isStale(d, tag()), data: d.data }
        st.started = true
      } else if (!r && st.started) {
        write()
        st.started = false; st.dirty = false; st.offer = null
      }
    })
  })
  // Every change: compare with the baseline and save (debounced) unless a
  // draft is still offered (saving would replace it before it is answered).
  $effect(() => {
    if (!st.started) return
    const cur = now()
    untrack(() => {
      if (!touched) { baseline = cur; return }
      st.dirty = cur !== baseline
      if (st.offer) return
      pending = true
      clearTimeout(timer)
      timer = setTimeout(write, 600)
    })
  })

  const touch = () => { touched = true }
  function clear() {
    touched = false; pending = false; clearTimeout(timer); timer = 0
    st.dirty = false; st.offer = null
    if (st.started) baseline = now()
    if (store) clearDraft(store, key)
  }
  // An attachment for the form: typing, choosing and clicking in it count
  // as editing.
  function track(node) {
    const click = (e) => { if (e.target instanceof Element && e.target.closest('button,[role=button],[role=switch],[role=checkbox],[role=radio],[role=option],[role=menuitem]')) touch() }
    node.addEventListener('input', touch)
    node.addEventListener('change', touch)
    node.addEventListener('click', click)
    return () => { node.removeEventListener('input', touch); node.removeEventListener('change', touch); node.removeEventListener('click', click) }
  }

  const unguard = guardLeave((next) => {
    if (!st.dirty || keep(next)) return false
    write()
    return true
  })
  const unload = (e) => {
    if (!st.dirty) return
    write()
    e.preventDefault()
    e.returnValue = ''
  }
  addEventListener('beforeunload', unload)
  onDestroy(() => {
    write()
    unguard()
    removeEventListener('beforeunload', unload)
  })

  return {
    get offer() { return st.offer },
    get dirty() { return st.dirty },
    get secrets() { return st.secrets },
    track,
    touch,
    // Put the offered draft into the form. Applied again after a tick:
    // effects of the form (defaults per kind) may overwrite a field first.
    async restoreDraft() {
      if (!st.offer) return
      const d = $state.snapshot(st.offer.data)
      st.offer = null
      touched = true
      restore(structuredClone(d))
      await tick()
      restore(structuredClone(d))
      pending = true
      write()
    },
    discard() {
      st.offer = null
      if (store) clearDraft(store, key)
    },
    // After a successful save, or after the form was filled again from
    // the server (conflict reload): nothing is edited, the draft is gone.
    clear,
    reset: clear,
  }
}
