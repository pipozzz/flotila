<script>
  // Instance count of one service: −/+ with a short debounce, then one
  // PATCH {"services":{"<name>":{"count":n}}} (a rolling deploy).
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'

  let { id, service, count, max = 20, onsaved = () => {} } = $props()
  let want = $state(null) // pending value while the user clicks
  let busy = $state(false)
  let t
  const shown = $derived(want ?? count)
  function set(n) {
    n = Math.max(0, Math.min(max, n))
    if (n === shown) return
    want = n
    clearTimeout(t)
    t = setTimeout(save, 700)
  }
  async function save() {
    const n = want
    if (n === null || n === count) { want = null; return }
    busy = true
    try {
      const r = await api.patchApp(id, { services: { [service]: { count: n } } })
      offerUndo(id, r, n === 0 ? `${service} paused` : `${service} scaling to ${n}`, () => { refresh(); onsaved() })
      await Promise.all([refresh(), onsaved()])
    } catch (e) { toast(e.message, 'bad') } finally { want = null; busy = false }
  }
</script>

<div class="inline-flex items-center rounded-lg border border-line bg-surface" role="group" aria-label="Instances of {service}">
  <button type="button" class="flex size-7 items-center justify-center text-muted hover:text-ink disabled:opacity-40" aria-label="Fewer instances" disabled={busy || shown <= 0} onclick={() => set(shown - 1)}>−</button>
  <span class="min-w-9 px-1 text-center text-[12.5px] tabular-nums {want !== null ? 'text-accent' : ''}" aria-live="polite">
    {#if busy}<Icon name="rotate" class="inline size-3 animate-spin" />{:else}{shown}×{/if}
  </span>
  <button type="button" class="flex size-7 items-center justify-center text-muted hover:text-ink disabled:opacity-40" aria-label="More instances" disabled={busy || shown >= max} onclick={() => set(shown + 1)}>+</button>
</div>
