<script>
  // The header's bell: a button whose name carries the unread count, and a
  // panel (a native modal <dialog> under the button: focus moves in, Tab
  // stays inside, Escape or a click outside closes, focus returns to the
  // bell) with the newest items, Mark all read and See all (#/inbox).
  import { onDestroy } from 'svelte'
  import Icon from './Icon.svelte'
  import InboxList from './InboxList.svelte'
  import ErrorState from './ErrorState.svelte'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { inbox, startInbox, stopInbox, loadInbox, markAllRead } from '../lib/inbox.svelte.js'

  startInbox()
  onDestroy(stopInbox)

  let dlg = $state()
  let btn = $state()
  let open = $state(false)
  const label = $derived(inbox.unread ? `Inbox, ${inbox.unread >= 100 ? 'over 99' : inbox.unread} unread` : 'Inbox, nothing unread')
  const shownItems = $derived(inbox.items.slice(0, 12))

  function show() {
    open = true
    loadInbox()
    queueMicrotask(() => dlg?.showModal())
  }
  function hide() { dlg?.close() }
  function closed() {
    open = false
    setTimeout(() => { if (btn?.isConnected && !document.querySelector('dialog[open]')) btn.focus({ preventScroll: true }) }, 0)
  }
  const focusable = 'a[href],button:not([disabled])'
  function trap(e) {
    if (e.key !== 'Tab') return
    const all = [...dlg.querySelectorAll(focusable)].filter((x) => x.getClientRects().length)
    if (!all.length) return
    const first = all[0], last = all.at(-1)
    if (e.shiftKey && (document.activeElement === first || document.activeElement === dlg)) { e.preventDefault(); last.focus() }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
  }
  async function allRead() {
    try { await markAllRead() } catch (e) { toast(e.message, 'bad') }
  }
</script>

{#if inbox.available}
  <button bind:this={btn} type="button" class="btn-ghost relative size-8 px-0 max-sm:size-11" aria-label={label} title={label}
    aria-haspopup="dialog" aria-expanded={open} onclick={show}>
    <Icon name="bell" />
    {#if inbox.unread}
      <span aria-hidden="true" class="absolute -right-0.5 -top-0.5 max-sm:right-1 max-sm:top-1 flex h-4 min-w-4 items-center justify-center rounded-full bg-accent px-1 text-[10px] font-semibold leading-none text-accent-ink">{inbox.unread >= 100 ? '99+' : inbox.unread}</span>
    {/if}
  </button>
{/if}

<dialog bind:this={dlg} onclose={closed} onkeydown={trap} aria-labelledby={open ? "inbox-panel-title" : undefined} aria-label={open ? undefined : "Inbox"}
  onclick={(e) => e.target === dlg && hide()}
  class="fixed inset-auto right-3 top-14 m-0 w-[min(420px,calc(100vw-24px))] rounded-2xl border border-line bg-surface p-0 text-ink shadow-pop backdrop:bg-black/20">
  {#if open}
    <div class="animate-rise flex max-h-[min(640px,calc(100vh-88px))] flex-col">
      <div class="flex items-center gap-2 border-b border-line px-4 py-3">
        <h2 id="inbox-panel-title" class="flex-1 text-[15px] font-semibold">Inbox</h2>
        <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={allRead} disabled={!inbox.unread}>Mark all read</button>
        <button type="button" class="btn-ghost size-7 px-0" aria-label="Close" onclick={hide}><Icon name="x" class="size-4" /></button>
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto px-1 pb-2">
        {#if inbox.error && !inbox.items.length}
          <ErrorState error={inbox.error} retry={loadInbox} what="the inbox" class="m-3" />
        {:else if !inbox.loaded}
          <div class="space-y-2 p-3" aria-busy="true" aria-label="Loading">{#each Array(3) as _}<div class="h-12 animate-pulse rounded-lg bg-surface-2"></div>{/each}</div>
        {:else if !inbox.items.length}
          <p class="px-4 py-10 text-center text-[13px] text-muted">Nothing here yet. Your deploys, approvals waiting for you and incidents that page you show up here.</p>
        {:else}
          <InboxList items={shownItems} compact onopen={hide} />
        {/if}
      </div>
      <div class="border-t border-line px-4 py-2.5 text-[13px]">
        <a href={href.inbox()} onclick={hide} class="text-accent hover:underline">See all</a>
        <a href="{href.account()}" onclick={hide} class="float-right text-muted hover:text-ink">What shows here</a>
      </div>
    </div>
  {/if}
</dialog>
