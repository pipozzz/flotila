<script>
  // Number with −/+ buttons; keeps the native input for typing and arrows.
  import Icon from '../Icon.svelte'
  let { value = $bindable(0), id, label, min = 0, max = 100, step = 1, suffix = '', disabled = false } = $props()
  const clamp = (v) => Math.min(max, Math.max(min, Number.isFinite(v) ? v : min))
</script>

<div class="flex h-10 items-stretch overflow-hidden rounded-lg border border-line bg-surface focus-within:border-accent {disabled ? 'opacity-60' : ''}">
  <button type="button" class="px-3 text-muted hover:bg-surface-2 hover:text-ink disabled:opacity-40" aria-label="Decrease" disabled={disabled || value <= min} onclick={() => (value = clamp(value - step))}>−</button>
  <input {id} aria-label={label} type="number" {min} {max} {step} {disabled} bind:value onblur={() => (value = clamp(+value))}
    class="w-full min-w-0 border-x border-line bg-transparent text-center text-[15px] tabular-nums focus:outline-none [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none" />
  {#if suffix}<span class="flex items-center pr-2 text-[12px] text-faint">{suffix}</span>{/if}
  <button type="button" class="px-3 text-muted hover:bg-surface-2 hover:text-ink disabled:opacity-40" aria-label="Increase" disabled={disabled || value >= max} onclick={() => (value = clamp(value + step))}>+</button>
</div>
