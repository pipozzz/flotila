<script>
  // Strength meter under a new password field: a local estimate (no
  // network, lib/password.js) with the reason. The field points at it with
  // aria-describedby="{id}"; the server's rules decide on save.
  import { strength } from '../lib/password.js'

  let { value = '', id, min = 10, personal = [] } = $props()

  const s = $derived(strength(value, { min, personal }))
  const tone = $derived(!s.ok ? 'bg-bad' : s.score <= 1 ? 'bg-warn' : s.score === 2 ? 'bg-warn' : 'bg-ok')
  const text = $derived(!s.ok ? 'text-bad' : s.score <= 2 ? 'text-warn' : 'text-ok')
</script>

<div class="mt-1.5" aria-hidden={!value}>
  <div class="flex gap-1" role="presentation">
    {#each [1, 2, 3, 4] as i (i)}
      <span class="h-1 flex-1 rounded-full {value && (s.score >= i || (i === 1 && value)) ? tone : 'bg-line'}"></span>
    {/each}
  </div>
  <p {id} class="mt-1 min-h-[1.25em] text-[12px] leading-snug" aria-live="polite">
    {#if value}<span class="font-medium {text}">{s.label}</span>{#if s.reason}<span class="text-muted"> · {s.reason}</span>{/if}
    {:else}<span class="text-faint">At least {min} characters; not a common password or one made of your name.</span>{/if}
  </p>
</div>
