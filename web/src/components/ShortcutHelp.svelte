<script>
  // "?": every keyboard shortcut (lib/shortcuts.js) in a dialog; Modal
  // keeps focus inside and closes on Escape.
  import Modal from './Modal.svelte'
  import { shortcuts } from '../lib/shortcuts.js'

  let { open = $bindable(false) } = $props()
  const mac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
  const groups = [...new Set(shortcuts.map((s) => s.group))].map((g) => ({ name: g, items: shortcuts.filter((s) => s.group === g) }))
  const keysOf = (s) => (!mac && s.alt ? s.alt : s.keys)
</script>

<Modal bind:open title="Keyboard shortcuts" wide>
  <div class="grid gap-5">
    {#each groups as g (g.name)}
      <section aria-labelledby="sc-{g.name.replaceAll(' ', '-')}">
        <h3 id="sc-{g.name.replaceAll(' ', '-')}" class="label mb-1.5">{g.name}</h3>
        <dl class="grid gap-1.5">
          {#each g.items as s (s.label)}
            <div class="flex items-center gap-3 text-[13.5px]">
              <dt class="flex w-24 shrink-0 items-center gap-1">
                {#each keysOf(s) as k, i (i)}
                  {#if i && s.keys[0] === 'g'}<span class="text-[11px] text-faint">then</span>{/if}
                  <kbd class="mono min-w-6 rounded border border-line bg-surface-2 px-1.5 py-0.5 text-center text-[12px] text-ink">{k}</kbd>
                {/each}
              </dt>
              <dd class="text-ink">{s.label}</dd>
            </div>
          {/each}
        </dl>
      </section>
    {/each}
    <p class="text-[12.5px]">Shortcuts are off while you type in a field.</p>
  </div>
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (open = false)}>Close</button>
  {/snippet}
</Modal>
