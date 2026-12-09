<script>
  // Status dot + label. Live states pulse; never color alone.
  import { healthLabel, healthTone } from '../lib/format.js'
  let { health, label = true, size = 'sm' } = $props()
  const tone = $derived(healthTone[health] ?? 'muted')
  const color = { ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', info: 'bg-info', muted: 'bg-faint' }
  const text = { ok: 'text-ok', warn: 'text-warn', bad: 'text-bad', info: 'text-info', muted: 'text-muted' }
  const pulse = $derived(tone === 'ok' || tone === 'info' || tone === 'bad')
</script>

<span class="inline-flex items-center gap-2 {size === 'lg' ? 'text-sm' : 'text-xs'} font-medium {label ? text[tone] : ''}">
  <span class="relative inline-flex {size === 'lg' ? 'size-2.5' : 'size-2'}" aria-hidden="true">
    {#if pulse}<span class="animate-ping-soft absolute inset-0 rounded-full {color[tone]}"></span>{/if}
    <span class="relative inline-flex size-full rounded-full {color[tone]}"></span>
  </span>
  {#if label}{healthLabel[health] ?? health}{:else}<span class="sr-only">{healthLabel[health] ?? health}</span>{/if}
</span>
