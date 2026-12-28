<script>
  // Native <dialog>: Esc and an inert background for free. Tab and
  // Shift+Tab wrap inside (the browser would leave for its own UI), and on
  // close focus goes back to the opener or, when the opener is gone (a
  // "Set up" button replaced by "Turn off"), to the first control of the
  // nearest part of the page still there, never to <body>.
  let { open = $bindable(false), title, children, footer, wide = false, xl = false } = $props()
  const uid = $props.id()
  let dlg = $state()
  let opener = null, around = []
  $effect(() => {
    if (!dlg) return
    if (open && !dlg.open) {
      opener = document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null
      around = []
      for (let e = opener?.parentElement; e && e !== document.body; e = e.parentElement) if (e.matches('section,form,li,.card,main,nav,aside,header')) around.push(e)
      dlg.showModal()
    } else if (!open && dlg.open) dlg.close()
  })
  const focusable = 'a[href],button:not([disabled]),input:not([disabled]):not([type=hidden]),select:not([disabled]),textarea:not([disabled]),summary,[tabindex]:not([tabindex="-1"])'
  const shown = (e) => e.getClientRects().length > 0 && !e.closest('[inert],[hidden]')
  function trap(e) {
    if (e.key !== 'Tab') return
    // Of a radio group only the checked one is a tab stop.
    const stop = (e) => e.type !== 'radio' || e.checked || !dlg.querySelector(`input[type=radio][name="${CSS.escape(e.name)}"]:checked`)
    const all = [...dlg.querySelectorAll(focusable)].filter((e) => shown(e) && stop(e))
    if (!all.length) return
    const first = all[0], last = all.at(-1)
    if (e.shiftKey && (document.activeElement === first || document.activeElement === dlg)) { e.preventDefault(); last.focus() }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
  }
  function closed() {
    open = false
    const o = opener, list = around
    opener = null; around = []
    // After the page has reacted to the close (the opener may be replaced).
    setTimeout(() => {
      const a = document.activeElement
      if (a && a !== document.body && a.isConnected && !a.closest('dialog:not([open])')) return
      if (document.querySelector('dialog[open]')) return
      if (o?.isConnected && shown(o)) { o.focus({ preventScroll: true }); return }
      for (const box of list) {
        if (!box.isConnected) continue
        const el = [...box.querySelectorAll(focusable)].find(shown)
        if (el) { el.focus({ preventScroll: true }); return }
      }
      const h = document.querySelector('main h1')
      if (h) { h.tabIndex = -1; h.focus({ preventScroll: true }) }
    }, 30)
  }
</script>

<dialog bind:this={dlg} onclose={closed} onkeydown={trap} aria-labelledby={open ? `${uid}-title` : undefined} aria-label={open ? undefined : title}
  onclick={(e) => e.target === dlg && (open = false)}
  class="m-auto {xl ? 'w-[min(860px,calc(100vw-32px))]' : wide ? 'w-[min(600px,calc(100vw-32px))]' : 'w-[min(480px,calc(100vw-32px))]'} rounded-2xl border border-line bg-surface p-0 text-ink shadow-pop backdrop:bg-black/50 backdrop:backdrop-blur-sm
    max-sm:m-0 max-sm:h-dvh max-sm:max-h-none max-sm:w-full max-sm:max-w-none max-sm:rounded-none max-sm:border-0">
  {#if open}
    <!-- On a phone the dialog fills the screen: the body scrolls, the buttons stay at the bottom. -->
    <div class="animate-rise max-sm:flex max-sm:min-h-full max-sm:flex-col">
      <h2 id="{uid}-title" class="px-6 pt-6 text-[17px] font-semibold max-sm:px-4 max-sm:pt-5">{title}</h2>
      <div class="px-6 pb-2 pt-3 text-[14px] text-muted max-sm:flex-1 max-sm:px-4">{@render children()}</div>
      <div class="flex justify-end gap-2 px-6 pb-6 pt-4 max-sm:sticky max-sm:bottom-0 max-sm:flex-wrap max-sm:border-t max-sm:border-line max-sm:bg-surface max-sm:px-4 max-sm:pb-[max(1rem,env(safe-area-inset-bottom))] max-sm:pt-3">{@render footer()}</div>
    </div>
  {/if}
</dialog>
