<script>
  // A firing alert's runbook: an external page in a new tab (rel=noopener),
  // or a #/ address of the UI (notes). Nothing for anything else.
  import Icon from './Icon.svelte'
  import { runbookHref } from '../lib/runbooks.js'
  let { href = '', label = 'Runbook', class: cls = '' } = $props()
  const url = $derived(runbookHref(href))
  const external = $derived(url && !url.startsWith('#/'))
</script>

{#if url}
  <a class="inline-flex items-center gap-1 text-accent hover:underline {cls}" href={url}
    target={external ? '_blank' : undefined} rel={external ? 'noopener noreferrer' : undefined}><Icon name={external ? 'external' : 'link'} class="size-3.5 shrink-0" />{label}{#if external}<span class="sr-only"> (opens in a new tab)</span>{/if}</a>
{/if}
