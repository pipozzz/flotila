<script>
  // The inbox's items grouped by day (what waits first), each a link to its
  // object; opening one marks it read. compact: the header panel's version.
  import Icon from './Icon.svelte'
  import RunbookLink from './RunbookLink.svelte'
  import { ago } from '../lib/format.js'
  import { byDay, itemLabel, itemIcon, itemTone, itemName, markRead } from '../lib/inbox.svelte.js'

  let { items = [], compact = false, onopen = () => {} } = $props()
  const groups = $derived(byDay(items))
  const fullTime = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  function open(it) {
    markRead([it.id])
    onopen(it)
  }
</script>

{#each groups as g (g.label)}
  <section aria-label={g.label}>
    <h3 class="px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-faint">{g.label}</h3>
    <ul class="space-y-0.5">
      {#each g.items as it (it.id)}
        <li>
          <a href={it.link || '#/events'} onclick={() => open(it)}
            class="group flex items-start gap-3 rounded-lg px-3 py-2 hover:bg-surface-2 focus-visible:bg-surface-2 {it.read ? '' : 'bg-accent/5'}">
            <span class="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg {itemTone(it)}"><Icon name={itemIcon(it)} class="size-3.5" /></span>
            <span class="min-w-0 flex-1">
              <span class="flex items-baseline gap-2">
                <span class="truncate text-[13px] {it.read ? 'text-muted' : 'font-semibold text-ink'}">{itemLabel(it)}{#if it.resolved}<span class="font-normal text-ok"> · resolved</span>{/if}</span>
                <time datetime={it.time} title={fullTime(it.time)} class="ml-auto shrink-0 text-[11.5px] text-faint">{ago(it.time)}</time>
              </span>
              {#if itemName(it)}<span class="mono block truncate text-[12px] text-muted">{itemName(it)}</span>{/if}
              {#if it.detail}<span class="block text-[12.5px] leading-snug text-muted {compact ? 'line-clamp-2' : ''}">{it.detail}</span>{/if}
            </span>
            {#if !it.read}<span class="mt-2 size-2 shrink-0 rounded-full bg-accent"><span class="sr-only">unread</span></span>{/if}
          </a>
          {#if it.runbook && !it.resolved}<p class="pb-1 pl-13 text-[12px]"><RunbookLink href={it.runbook} label="Runbook" /></p>{/if}
        </li>
      {/each}
    </ul>
  </section>
{/each}
