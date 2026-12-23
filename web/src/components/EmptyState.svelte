<script>
  // Nothing here yet: what this is in one sentence and how to start (an
  // action snippet and/or a link to the guide). bare: without the card,
  // for a section inside one.
  import Icon from './Icon.svelte'

  let { icon = 'info', title, text = '', doc = '', docLabel = 'Read the guide', bare = false, children, action, class: cls = '' } = $props()
</script>

<div class="{bare ? '' : 'card'} flex flex-col items-center px-6 {bare ? 'py-8' : 'py-12'} text-center {cls}">
  <span class="flex size-11 items-center justify-center rounded-2xl bg-accent/10 text-accent"><Icon name={icon} class="size-5" /></span>
  <h2 class="mt-3 text-[15px] font-semibold">{title}</h2>
  {#if text}<p class="mt-1 max-w-md text-[13px] text-muted">{text}</p>{/if}
  {@render children?.()}
  {#if action || doc}
    <div class="mt-4 flex flex-wrap items-center justify-center gap-3">
      {@render action?.()}
      {#if doc}<a class="inline-flex items-center gap-1 text-[13px] text-accent hover:underline" href={doc} target="_blank" rel="noreferrer">{docLabel}<Icon name="external" class="size-3" /></a>{/if}
    </div>
  {/if}
</div>
