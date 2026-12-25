<script>
  import { smooth } from '../../lib/theme.svelte.js'
  // Chips editor: Enter, comma or space adds; Backspace on empty removes last.
  import Icon from '../Icon.svelte'
  let { values = $bindable([]), id, placeholder = '', validate = () => '', mono = false, lower = true, max = 0 } = $props()
  let draft = $state('')
  let err = $state('')
  let inputEl = $state()

  // A half-typed value must not be dropped silently: on submit of the
  // surrounding form, add it, and if it is invalid stop the submit here.
  $effect(() => {
    const form = inputEl?.closest('form')
    if (!form) return
    const guard = (e) => {
      if (draft.trim()) add()
      if (err) { e.preventDefault(); e.stopImmediatePropagation(); inputEl.focus(); inputEl.scrollIntoView({ block: 'center', behavior: smooth() }) }
    }
    form.addEventListener('submit', guard, true)
    return () => form.removeEventListener('submit', guard, true)
  })

  function add() {
    const parts = draft.split(/[\s,]+/).map((s) => (lower ? s.trim().toLowerCase() : s.trim())).filter(Boolean)
    // Keep the valid ones; leave the first invalid one (and the rest) to fix.
    for (let i = 0; i < parts.length; i++) {
      const e = (max && values.length >= max ? `At most ${max}.` : '') || validate(parts[i])
      if (e) { err = e; draft = parts.slice(i).join(', '); return }
      if (!values.includes(parts[i])) values = [...values, parts[i]]
    }
    draft = ''; err = ''
  }
  function key(e) {
    if (e.key === 'Enter' || e.key === ',' || e.key === ' ') { e.preventDefault(); add() }
    else if (e.key === 'Backspace' && !draft && values.length) values = values.slice(0, -1)
  }
</script>

<div class="flex min-h-10 flex-wrap items-center gap-1.5 rounded-lg border bg-surface px-2 py-1.5 transition-shadow focus-within:border-accent focus-within:shadow-[0_0_0_4px_rgb(var(--glow)/.15)] {err ? 'border-bad' : 'border-line'}">
  {#each values as v, i (v)}
    <span class="inline-flex items-center gap-1 rounded-md bg-surface-3 py-0.5 pl-2 pr-1 text-[13px] {mono ? 'mono' : ''}">
      {v}
      <button type="button" class="rounded p-0.5 text-faint hover:bg-surface-2 hover:text-ink" aria-label="Remove {v}" onclick={() => (values = values.filter((_, j) => j !== i))}><Icon name="x" class="size-3" /></button>
    </span>
  {/each}
  <input {id} bind:this={inputEl} bind:value={draft} onkeydown={key} onblur={() => draft && add()} placeholder={values.length ? '' : placeholder}
    class="min-w-[140px] flex-1 bg-transparent px-1 text-[15px] placeholder:text-faint focus:outline-none {mono ? 'mono' : ''}" aria-invalid={!!err} />
</div>
{#if err}<p class="mt-1.5 text-[12px] text-bad" role="alert">{err}</p>{/if}
