<script>
  // Where a feature's platform component is missing (the API answered
  // 503): admins get a link to install it on the Components page.
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'

  let { what } = $props()
</script>

{#if can.admin()}
  <a class="btn-outline mt-3 inline-flex h-auto min-h-8 max-w-full whitespace-normal px-3 py-1.5 text-center text-[12.5px]" href={href.components()}>Install {what} on the Components page →</a>
{:else}
  <p class="mt-2 text-[12.5px] text-faint">An admin can install {what} on the Components page.</p>
{/if}
