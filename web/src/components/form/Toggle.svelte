<script>
  let { checked = $bindable(false), id, label, disabled = false } = $props()
</script>
<button type="button" role="switch" {id} aria-checked={checked} aria-label={label} {disabled} onclick={() => (checked = !checked)}
  class="relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 {checked ? 'bg-accent' : 'bg-line-strong'}">
  <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {checked ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
</button>
