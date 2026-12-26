<script>
  // Size presets (#834): one button per preset of the project; picking one
  // hands its numbers to onpick (the record keeps numbers). The line below
  // names the preset the current numbers match, or Custom.
  import { matchPreset, presetLabel, presetCost } from '../lib/sizes.js'
  import HelpLink from './HelpLink.svelte'
  let { id, presets = [], currency = '', cpu, mem, max = 0, onpick, label = 'Size' } = $props()
  const cur = $derived(matchPreset(presets, cpu, mem, max))
</script>

<div>
  <p class="mb-1.5 flex items-center gap-1 text-[13px] font-medium" id="{id}-label">{label} <HelpLink key="form.sizePresets" /></p>
  <div class="flex flex-wrap gap-1.5" role="radiogroup" aria-labelledby="{id}-label">
    {#each presets as p (p.name)}
      <button type="button" role="radio" aria-checked={cur?.name === p.name} onclick={() => onpick(p)} title="{presetLabel(p)}{p.monthly != null ? ` · ${presetCost(p, currency)}/month` : ''}"
        class="h-10 min-w-12 flex-1 rounded-lg border px-2 text-[13px] font-semibold uppercase transition-colors {cur?.name === p.name ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong hover:text-ink'}">{p.name}</button>
    {/each}
  </div>
  <p class="mt-1 text-[12px] text-faint" id="{id}-match">
    {#if cur}<span class="font-medium uppercase text-muted">{cur.name}</span>: {presetLabel(cur)}{#if cur.monthly != null} · about {presetCost(cur, currency)} a month per instance{/if}{#if cur.fits != null && cur.fits >= 0} · {cur.fits} more fit the quota{/if}
    {:else}Custom: the numbers below match no preset.{/if}
  </p>
</div>
