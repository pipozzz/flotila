<script>
  // Native <dialog>: focus trap, Esc and inert background for free.
  let { open = $bindable(false), title, children, footer, wide = false, xl = false } = $props()
  let dlg = $state()
  $effect(() => {
    if (!dlg) return
    if (open && !dlg.open) dlg.showModal()
    else if (!open && dlg.open) dlg.close()
  })
</script>

<dialog bind:this={dlg} onclose={() => (open = false)} aria-labelledby="dlg-title"
  onclick={(e) => e.target === dlg && (open = false)}
  class="m-auto {xl ? 'w-[min(860px,calc(100vw-32px))]' : wide ? 'w-[min(600px,calc(100vw-32px))]' : 'w-[min(480px,calc(100vw-32px))]'} rounded-2xl border border-line bg-surface p-0 text-ink shadow-pop backdrop:bg-black/50 backdrop:backdrop-blur-sm">
  {#if open}
    <div class="animate-rise">
      <h2 id="dlg-title" class="px-6 pt-6 text-[17px] font-semibold">{title}</h2>
      <div class="px-6 pb-2 pt-3 text-[14px] text-muted">{@render children()}</div>
      <div class="flex justify-end gap-2 px-6 pb-6 pt-4">{@render footer()}</div>
    </div>
  {/if}
</dialog>
