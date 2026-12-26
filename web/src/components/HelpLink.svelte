<script>
  // The small "?" next to a heading that opens its docs (#798): the place's
  // entry in lib/help.js, on flotila.dev in a new tab. An unknown key draws
  // nothing; the UI build fails on one (web/docs-index.js unknownKeys).
  import Icon from './Icon.svelte'
  import { help, helpUrl } from '../lib/help.js'

  let { key, class: cls = '' } = $props()
  const h = $derived(help[key])
</script>

{#if h}
  <a class="help-link {cls}" href={helpUrl(key)} target="_blank" rel="noopener" aria-label="Help: {h.topic}" title="Help: {h.topic} (opens the docs)"><Icon name="help" class="size-[15px]" /></a>
{/if}
