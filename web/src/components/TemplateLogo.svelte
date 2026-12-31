<script>
  // A template's logo from its registry, or its first letter in its colour.
  // The logo comes through the control plane; one that does not load gives
  // way to the letter.
  import { tint } from '../lib/templates.svelte.js'
  let { t, class: cls = 'size-10 text-[15px]' } = $props()
  let failed = $state('')
  const logo = $derived(t.upstream?.logo && t.upstream.logo !== failed ? t.upstream.logo : '')
</script>

{#if logo}
  <!-- White in both themes: logos are drawn for a light page. -->
  <span class="flex shrink-0 items-center justify-center rounded-xl border border-line bg-white p-1 {cls}" aria-hidden="true">
    <img src={logo} alt="" loading="lazy" decoding="async" class="size-full object-contain" onerror={() => (failed = logo)} />
  </span>
{:else}
  <span class="flex shrink-0 items-center justify-center rounded-xl font-bold uppercase text-white {cls}"
    style="background:linear-gradient(135deg, {tint(t.name)}, color-mix(in oklab, {tint(t.name)} 55%, black))" aria-hidden="true">{t.title.slice(0, 1)}</span>
{/if}
