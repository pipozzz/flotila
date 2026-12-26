<script>
  // Account → Install as an app (#833): the browser's install prompt when it
  // offered one, else how to add flotila from the browser's menu.
  import HelpLink from './HelpLink.svelte'
  import { pwa, install } from '../lib/pwa.svelte.js'
  import { installHint } from '../lib/pwa.js'
  import { toast } from '../lib/toast.svelte.js'

  const hint = $derived(installHint({
    standalone: pwa.standalone, prompt: !!pwa.prompt,
    ua: typeof navigator === 'undefined' ? '' : navigator.userAgent,
    secure: typeof window === 'undefined' || window.isSecureContext !== false,
  }))

  async function go() {
    try { if (await install()) toast('flotila installed') } catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="card mt-6 p-6" aria-labelledby="h-install">
  <h2 id="h-install" class="flex items-center gap-1.5 text-[15px] font-semibold">Install as an app <HelpLink key="ui.install" /></h2>
  <p class="mt-1 text-[13px] text-muted">flotila on your phone's home screen or in your dock, in its own window: quick to open for an alert or an approval. It updates itself with each release, and shows an offline page when the control plane cannot be reached.</p>
  <div class="mt-4 text-[13px]" role="status">
    {#if hint === 'installed'}
      <p>You are using the installed app.</p>
    {:else if hint === 'prompt'}
      <button type="button" class="btn-primary" onclick={go}>Install flotila</button>
    {:else if hint === 'ios'}
      <p>In Safari, tap <span class="font-medium">Share</span>, then <span class="font-medium">Add to Home Screen</span>.</p>
    {:else if hint === 'insecure'}
      <p class="text-warn">Browsers install apps only over https: open flotila at its https address.</p>
    {:else}
      <p>Use your browser's menu: <span class="font-medium">Install flotila</span> (Chrome, Edge) or <span class="font-medium">Add to Home screen</span> (Android). Firefox on a computer cannot install web apps.</p>
    {/if}
  </div>
</section>
