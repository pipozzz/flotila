<script>
  // A "⋯" menu of a page header's secondary actions (WAI-ARIA menu button):
  // the button says aria-haspopup/aria-expanded; Enter, Space or ArrowDown
  // opens it on the first item, ArrowUp on the last; arrows, Home and End move,
  // a letter jumps to the next item starting with it; Escape closes and puts
  // the focus back on the button, Tab or a click outside just closes.
  //
  // items: [{ label, icon?, onclick?, href?, target?, title?, danger?,
  //           disabled?, dialog? (opens a dialog: aria-haspopup) }], or { separator: true }; falsy entries are skipped,
  // so a list can say `cond && {...}`.
  import Icon from './Icon.svelte'

  // text/icon: a labelled trigger ("Import…") instead of the bare "⋯".
  // align: the side of the button the menu lines up with.
  let { items = [], label = 'More actions', text = '', icon = 'upload', align = 'right', class: cls = '' } = $props()
  const uid = `menu-${Math.random().toString(36).slice(2, 9)}`
  let open = $state(false)
  let btn = $state()
  let root = $state()
  let els = []
  const shown = $derived(items.filter(Boolean).filter((it, i, a) =>
    !it.separator || (i > 0 && i < a.length - 1 && !a[i - 1].separator)))
  const active = () => els.filter((e) => e?.isConnected && !e.hasAttribute('aria-disabled'))

  function show(where = 'first') {
    open = true
    queueMicrotask(() => {
      const xs = active()
      ;(where === 'last' ? xs.at(-1) : xs[0])?.focus()
    })
  }
  function close(focusButton = true) {
    open = false
    if (focusButton) btn?.focus()
  }
  function onButtonKey(e) {
    if (e.key === 'ArrowDown') { e.preventDefault(); show('first') }
    else if (e.key === 'ArrowUp') { e.preventDefault(); show('last') }
  }
  function onMenuKey(e) {
    const xs = active()
    const i = xs.indexOf(document.activeElement)
    const move = (j) => { e.preventDefault(); xs[(j + xs.length) % xs.length]?.focus() }
    if (e.key === 'ArrowDown') move(i + 1)
    else if (e.key === 'ArrowUp') move(i - 1)
    else if (e.key === 'Home') move(0)
    else if (e.key === 'End') move(xs.length - 1)
    else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close() }
    else if (e.key === 'Tab') close(false)
    else if (e.key.length === 1 && /\S/.test(e.key)) {
      const k = e.key.toLowerCase()
      const order = [...xs.slice(i + 1), ...xs.slice(0, i + 1)]
      const hit = order.find((x) => x.textContent.trim().toLowerCase().startsWith(k))
      if (hit) { e.preventDefault(); hit.focus() }
    }
  }
  function pick(e, it) {
    if (it.disabled) { e.preventDefault(); return }
    close(!it.href)
    it.onclick?.(e)
  }
  $effect(() => {
    if (!open) return
    const out = (e) => { if (root && !root.contains(e.target)) close(false) }
    document.addEventListener('pointerdown', out)
    return () => document.removeEventListener('pointerdown', out)
  })
</script>

<div bind:this={root} class="relative {cls}">
  <button bind:this={btn} type="button" id="{uid}-btn" class={text ? 'btn-ghost' : 'btn-outline w-9 px-0'} aria-label={text ? undefined : label} title={text ? undefined : label}
    aria-haspopup="menu" aria-expanded={open} aria-controls={open ? uid : undefined}
    onclick={() => (open ? close(false) : show())} onkeydown={onButtonKey}>
    {#if text}<Icon name={icon} class="size-3.5" />{text}<Icon name="down" class="size-3 text-faint" />{:else}<Icon name="more" class="size-4" />{/if}
  </button>
  {#if open}
    <div id={uid} role="menu" tabindex="-1" aria-labelledby="{uid}-btn" onkeydown={onMenuKey}
      class="animate-rise absolute {align === 'left' ? 'left-0' : 'right-0'} top-full z-[15] mt-1.5 min-w-56 rounded-xl border border-line bg-surface p-1 shadow-pop">
      {#each shown as it, i (i)}
        {#if it.separator}
          <div role="separator" class="my-1 h-px bg-line"></div>
        {:else if it.href}
          <a bind:this={els[i]} role="menuitem" tabindex="-1" href={it.href} target={it.target} rel={it.target ? 'noopener' : undefined}
            title={it.title} onclick={(e) => pick(e, it)}
            class="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left text-[13px] outline-none hover:bg-surface-2 focus-visible:bg-surface-2 focus:bg-surface-2 {it.danger ? 'text-bad' : 'text-ink'}">
            {#if it.icon}<Icon name={it.icon} class="size-3.5 shrink-0 {it.danger ? '' : 'text-muted'}" />{/if}<span class="flex-1">{it.label}</span>
          </a>
        {:else}
          <button bind:this={els[i]} type="button" role="menuitem" tabindex="-1" title={it.title}
            aria-disabled={it.disabled ? 'true' : undefined} aria-haspopup={it.dialog ? 'dialog' : undefined} aria-expanded={it.dialog ? 'false' : undefined} onclick={(e) => pick(e, it)}
            class="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left text-[13px] outline-none hover:bg-surface-2 focus:bg-surface-2 aria-disabled:cursor-not-allowed aria-disabled:opacity-50 {it.danger ? 'text-bad' : 'text-ink'}">
            {#if it.icon}<Icon name={it.icon} class="size-3.5 shrink-0 {it.danger ? '' : 'text-muted'}" />{/if}<span class="flex-1">{it.label}</span>
          </button>
        {/if}
      {/each}
    </div>
  {/if}
</div>
