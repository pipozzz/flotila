<script>
  // A banner of the app and database pages as one line (#608): an icon, a
  // summary and its actions; the details open on click, so a freeze, a
  // change waiting for an approval and a canary do not push the tabs down.
  import Icon from './Icon.svelte'

  let { tone = 'info', icon, label, summary, actions, children, open = $bindable(false), class: cls = '' } = $props()
  const uid = $props.id()
  const look = {
    warn: { box: 'border-warn/40 bg-warn/[.06]', icon: 'text-warn' },
    info: { box: 'border-info/30 bg-info/[.05]', icon: 'text-info' },
    ok: { box: 'border-ok/30 bg-ok/[.05]', icon: 'text-ok' },
    bad: { box: 'border-bad/40 bg-bad/[.05]', icon: 'text-bad' },
  }
  const t = $derived(look[tone] ?? look.info)
</script>

<section class="card mt-3 px-4 py-1.5 {t.box} {cls}" aria-label={label}>
  <div class="flex min-h-8 flex-wrap items-center gap-x-2.5 gap-y-1 text-[13px]">
    <span class={t.icon}><Icon name={icon} class="size-4" /></span>
    {#if children}
      <button type="button" class="-my-1 flex min-w-[12rem] flex-1 items-center gap-2 rounded-md py-1 text-left hover:text-ink"
        aria-expanded={open} aria-controls="{uid}-more" onclick={() => (open = !open)}>
        <span class="min-w-0 flex-1 truncate font-medium">{@render summary()}</span>
        <span class="sr-only">{open ? 'Hide details' : 'Show details'}</span>
        <Icon name="chevron" class="size-3.5 shrink-0 text-faint transition-transform {open ? 'rotate-90' : ''}" />
      </button>
    {:else}
      <span class="min-w-[12rem] flex-1 truncate font-medium">{@render summary()}</span>
    {/if}
    {#if actions}<div class="flex shrink-0 items-center gap-2">{@render actions()}</div>{/if}
  </div>
  {#if children}
    <div id="{uid}-more" hidden={!open} class="mb-1.5 mt-1.5 border-t border-line/60 pt-2 text-[13px]">{@render children()}</div>
  {/if}
</section>
