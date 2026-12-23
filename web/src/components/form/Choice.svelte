<script>
  // Large radio cards (role=radiogroup) for a few mutually exclusive options.
  import Icon from '../Icon.svelte'
  let { value = $bindable(), options, label, disabled = false } = $props() // options: [{value,title,sub,icon,swatch}]
  let els = []
  function key(e, i) {
    const n = options.length
    const j = { ArrowRight: (i + 1) % n, ArrowDown: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, ArrowUp: (i - 1 + n) % n }[e.key]
    if (j === undefined || disabled) return
    e.preventDefault(); value = options[j].value; els[j]?.focus()
  }
</script>

<div role="radiogroup" aria-label={label} class="grid gap-3" style="grid-template-columns:repeat(auto-fit,minmax(170px,1fr))">
  {#each options as o, i (o.value)}
    {@const on = value === o.value}
    <button bind:this={els[i]} type="button" role="radio" aria-checked={on} aria-label={o.sub ? `${o.title}: ${o.sub}` : o.title} tabindex={on ? 0 : -1} {disabled}
      onclick={() => (value = o.value)} onkeydown={(e) => key(e, i)}
      class="relative flex items-start gap-3 rounded-xl border p-3.5 text-left transition-[border-color,box-shadow,background]
        {on ? 'border-accent bg-accent/[.06] glow-ring' : 'border-line bg-surface hover:border-line-strong'} disabled:cursor-not-allowed disabled:opacity-60">
      {#if o.swatch}
        <span aria-hidden="true" class="mono flex size-9 shrink-0 items-center justify-center rounded-lg text-[11px] font-bold text-white" style="background:linear-gradient(135deg,{o.swatch},color-mix(in oklab,{o.swatch} 60%,black))">{o.short}</span>
      {:else if o.icon}
        <span class="flex size-9 shrink-0 items-center justify-center rounded-lg border border-line bg-surface-2 {on ? 'text-accent' : 'text-muted'}"><Icon name={o.icon} class="size-[18px]" /></span>
      {/if}
      <span class="min-w-0">
        <span class="block text-[14px] font-medium">{o.title}</span>
        {#if o.sub}<span class="mt-0.5 block text-[12px] leading-snug text-muted">{o.sub}</span>{/if}
      </span>
      <span class="absolute right-3 top-3 flex size-4 items-center justify-center rounded-full border {on ? 'border-accent bg-accent text-accent-ink' : 'border-line-strong'}" aria-hidden="true">
        {#if on}<Icon name="check" class="size-2.5" />{/if}
      </span>
    </button>
  {/each}
</div>
