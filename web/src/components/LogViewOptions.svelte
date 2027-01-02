<script>
  // The log views' display options (#746): minimum level, wrap and
  // absolute/relative times. Wrap and times are remembered per browser.
  import { saveView } from '../lib/logline.js'

  let { level = $bindable(''), wrap = $bindable(false), time = $bindable('absolute'), showTime = true, showLevel = true, idp = 'lv', dense = false } = $props()
  const ctl = $derived(dense ? 'h-8 rounded-lg border border-line bg-surface px-2 text-[13px]' : 'h-7 rounded-md border border-line bg-surface px-1.5 text-[12px]')
  const save = () => saveView({ wrap, time })
</script>

<div class="inline-flex flex-wrap items-center gap-2">
  {#if showLevel}
  <label class="sr-only" for="{idp}-level">Minimum level</label>
  <select id="{idp}-level" bind:value={level} class={ctl} title="Lines without a level show only with All levels">
    <option value="">All levels</option>
    <option value="debug">Debug and up</option>
    <option value="info">Info and up</option>
    <option value="warn">Warnings and up</option>
    <option value="error">Errors only</option>
  </select>
  {/if}
  {#if showTime}
    <button type="button" class="btn-ghost {dense ? '' : 'h-7 px-2 text-[12px]'}" aria-pressed={time === 'relative'} title="Show times relative to now"
      onclick={() => { time = time === 'relative' ? 'absolute' : 'relative'; save() }}>Relative times</button>
  {/if}
  <button type="button" class="btn-ghost {dense ? '' : 'h-7 px-2 text-[12px]'}" aria-pressed={wrap} onclick={() => { wrap = !wrap; save() }}>Wrap</button>
</div>
