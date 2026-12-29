// Forms and data that is polled. The fleet and most pages are read again
// every few seconds, and each read makes new objects: an effect that fills
// a form from them would empty it under the user's hands. These two fill it
// only when they should. Call them while a component is set up.
import { untrack } from 'svelte'

// onOpen runs fn each time isOpen() turns true, never while it stays true.
export function onOpen(isOpen, fn) {
  const open = $derived(!!isOpen())
  $effect(() => { if (open) untrack(fn) })
}

// follow calls set(value) at the start and when the value (compared as
// JSON) changed.
export function follow(get, set) {
  const key = $derived(JSON.stringify(get()) ?? '')
  $effect(() => { key; untrack(() => set(get())) })
}
