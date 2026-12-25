<script>
  // Pin or unpin an item for the signed-in user (GET/PUT /api/me/prefs):
  // pinned items show at the top of the sidebar and in the command
  // palette, in every browser. Hidden without a user account (the install
  // token has no preferences).
  import Icon from './Icon.svelte'
  import { pins, isPinned, togglePin } from '../lib/pins.svelte.js'

  // type: app | database | project | environment | dashboard | log_search;
  // label: what the button's name calls it ("app web").
  let { type, id, title = '', label = '', small = false, class: cls = '' } = $props()
  const on = $derived(isPinned(type, id))
  let busy = $state(false)
  async function toggle() {
    busy = true
    try { await togglePin({ type, id, title }) } finally { busy = false }
  }
</script>

{#if pins.available}
  <button type="button" class="inline-flex {small ? 'size-7' : 'size-8'} shrink-0 items-center justify-center rounded-lg transition-colors hover:bg-surface-2 {on ? 'text-accent' : 'text-faint hover:text-ink'} {cls}"
    aria-pressed={on} aria-label="{on ? 'Unpin' : 'Pin'} {label || title || id}" title={on ? 'Pinned: in the sidebar and the command palette. Click to unpin' : 'Pin to the sidebar and the command palette'}
    disabled={busy} onclick={toggle}>
    <Icon name="pin" class="{small ? 'size-3.5' : 'size-4'} {on ? 'fill-current' : ''}" />
  </button>
{/if}
