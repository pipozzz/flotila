<script>
  // A folded group of advanced settings in a form: a real button with
  // aria-expanded, a chip counting what is set inside (the names in its
  // title) and an error mark while a field inside has one. The content stays
  // in the DOM when folded (hidden), so the form's search can reach it.
  // help: a lib/help.js key, a "?" link to the docs beside the button.
  import Icon from '../Icon.svelte'
  import HelpLink from '../HelpLink.svelte'
  let { id, title, sub = '', icon = 'settings', set = [], error = false, open = $bindable(false), cols = true, divided = false, help = '', children } = $props()
</script>

<div class="min-w-0 rounded-lg border border-line bg-surface {open ? '' : 'hover:border-line-strong'}" data-group={id}>
  <h3 class="m-0 flex items-center">
    <button type="button" id="{id}-btn" class="flex min-w-0 flex-1 items-center gap-3 rounded-lg px-4 py-3 text-left" aria-expanded={open} aria-controls="{id}-body" onclick={() => (open = !open)}>
      <span class="flex size-7 shrink-0 items-center justify-center rounded-md border border-line bg-surface-2 {set.length ? 'text-accent' : 'text-muted'}"><Icon name={icon} class="size-3.5" /></span>
      <span class="min-w-0 flex-1">
        <span class="block text-[13.5px] font-medium text-ink">{title}</span>
        {#if sub}<span class="block truncate text-[12px] text-faint" title={sub}>{sub}</span>{/if}
      </span>
      {#if error}<span class="flex items-center gap-1 text-[11.5px] font-medium text-bad"><Icon name="alert" class="size-3" />error</span>{/if}
      {#if set.length}<span class="shrink-0 rounded-full bg-accent/15 px-2 py-0.5 text-[11px] font-medium text-accent" title="Set: {set.join(', ')}">{set.length} set</span>{/if}
      <span class="shrink-0 text-faint transition-transform {open ? 'rotate-90' : ''}" aria-hidden="true"><Icon name="chevron" /></span>
    </button>
    {#if help}<HelpLink key={help} class="mr-3" />{/if}
  </h3>
  <div id="{id}-body" role="region" aria-labelledby="{id}-btn" hidden={!open} class="border-t border-line p-4 {cols ? 'grid gap-5 sm:grid-cols-2' : 'grid gap-5'} {divided ? '[&>*+*]:border-t [&>*+*]:border-line [&>*+*]:pt-5' : ''}">
    {@render children()}
  </div>
</div>
