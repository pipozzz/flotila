<script module>
  // Bring a setting into view: open the <details> around it, scroll to it,
  // focus it and flash its box for a moment.
  export function reveal(target) {
    const el = document.getElementById(target)
    if (!el) return false
    for (let d = el.closest('details'); d; d = d.parentElement?.closest('details')) d.open = true
    const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    el.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' })
    el.focus({ preventScroll: true })
    const box = el.matches('input, select, textarea, button') ? el.parentElement : el
    box?.classList.add('setting-hit')
    setTimeout(() => box?.classList.remove('setting-hit'), 1800)
    return true
  }
</script>

<script>
  // A search box inside a long form: type a few letters of a setting's
  // label (or a keyword), pick a match, and the form opens its group,
  // scrolls to it and focuses it. items: [{ key, label, where, keywords,
  // target }]; onpick(item) opens what holds it before the reveal.
  import { tick } from 'svelte'
  import Icon from '../Icon.svelte'
  let { items, onpick, id = 'setting-search', label = 'Find a setting', placeholder = 'Find a setting: CORS, GPU, rate limit…' } = $props()
  let q = $state('')
  let active = $state(0)
  let focused = $state(false)
  const norm = (s) => (s ?? '').toLowerCase()
  const results = $derived.by(() => {
    const t = norm(q.trim())
    if (!t) return []
    const words = t.split(/\s+/)
    const out = []
    for (const it of items) {
      const l = norm(it.label)
      const hay = `${l} ${norm(it.where)} ${norm(it.keywords)}`
      if (!words.every((w) => hay.includes(w))) continue
      out.push([l === t ? 0 : l.startsWith(t) ? 1 : l.includes(t) ? 2 : ` ${l}`.includes(` ${words[0]}`) ? 3 : 4, it])
    }
    return out.sort((a, b) => a[0] - b[0]).slice(0, 8).map(([, it]) => it)
  })
  const open = $derived(focused && q.trim() !== '')
  async function pick(it) {
    q = ''
    await onpick?.(it)
    await tick()
    reveal(it.target)
  }
  function key(e) {
    if (e.key === 'ArrowDown' && results.length) { e.preventDefault(); active = (active + 1) % results.length }
    else if (e.key === 'ArrowUp' && results.length) { e.preventDefault(); active = (active - 1 + results.length) % results.length }
    else if (e.key === 'Enter') { e.preventDefault(); if (results[active]) pick(results[active]) } // never submits the form
    else if (e.key === 'Escape' && q) { e.preventDefault(); e.stopPropagation(); q = '' }
  }
</script>

<div class="relative">
  <label for={id} class="sr-only">{label}</label>
  <span class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-faint"><Icon name="search" class="size-4" /></span>
  <input {id} type="text" class="input h-9 pl-9 text-[13.5px]" bind:value={q} {placeholder} autocomplete="off" spellcheck="false" maxlength="60"
    role="combobox" aria-expanded={open} aria-controls="{id}-list" aria-autocomplete="list" aria-activedescendant={open && results.length ? `${id}-${active}` : undefined}
    oninput={() => (active = 0)} onkeydown={key} onfocus={() => (focused = true)} onblur={() => (focused = false)} />
  <p class="sr-only" aria-live="polite">{q.trim() ? `${results.length || 'No'} setting${results.length === 1 ? '' : 's'} found` : ''}</p>
  {#if open}
    <div id="{id}-list" role="listbox" aria-label="Settings" class="absolute left-0 top-full z-30 mt-1 max-h-80 w-full min-w-72 overflow-y-auto rounded-xl border border-line bg-surface p-1 shadow-pop">
      {#each results as it, i (it.key)}
        <div id="{id}-{i}" role="option" aria-selected={i === active} tabindex="-1"
          onmousedown={(e) => { e.preventDefault(); pick(it) }} onmousemove={() => (active = i)} onkeydown={() => {}}
          class="flex cursor-pointer items-baseline gap-2 rounded-lg px-2.5 py-1.5 {i === active ? 'bg-surface-2' : ''}">
          <span class="min-w-0 flex-1">
            <span class="block truncate text-[13px] text-ink">{it.label}</span>
            {#if it.where}<span class="block truncate text-[11.5px] text-faint">{it.where}</span>{/if}
          </span>
          {#if i === active}<span class="text-[11px] text-faint" aria-hidden="true">↵</span>{/if}
        </div>
      {:else}
        <p class="px-3 py-3 text-[12.5px] text-muted">No setting matches “{q.trim()}”.</p>
      {/each}
    </div>
  {/if}
</div>
