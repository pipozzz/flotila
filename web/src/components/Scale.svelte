<script>
  // Instance count of one service: −/+ only pick a number, the button that
  // then appears sends one PATCH {"services":{"<name>":{"count":n}}} (a
  // rolling deploy), so a stray click changes nothing.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'

  let { id, service, count, max = 20, onsaved = () => {} } = $props()
  let want = $state(null) // picked, not applied yet
  let busy = $state(false)
  let box = $state()
  const shown = $derived(want ?? count)
  const changed = $derived(want !== null && want !== count)
  function set(n) {
    n = Math.max(0, Math.min(max, n))
    want = n === count ? null : n
  }
  function cancel() { want = null; box?.focus() }
  function onkeydown(e) { if (e.key === 'Escape' && changed && !busy) { e.stopPropagation(); cancel() } }
  async function save() {
    const n = want
    if (!changed || busy) return
    busy = true
    box?.focus()
    try {
      const r = await api.patchApp(id, { services: { [service]: { count: n } } })
      offerUndo(id, r, n === 0 ? `${service} stopped` : `${service} scaling to ${n}`, () => { refresh(); onsaved() })
      await Promise.all([refresh(), onsaved()])
    } catch (e) { toast(e.message, e.held ? 'ok' : 'bad') } finally { want = null; busy = false }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div bind:this={box} tabindex="-1" class="inline-flex flex-wrap items-center gap-1.5 outline-none" role="group" aria-label="Instances of {service}" {onkeydown}>
  <div class="inline-flex items-center rounded-lg border bg-surface {changed ? 'border-accent' : 'border-line'}">
    <button type="button" class="flex size-7 items-center justify-center text-muted hover:text-ink disabled:opacity-40" aria-label="Fewer instances" disabled={busy || shown <= 0} onclick={() => set(shown - 1)}>−</button>
    <span class="min-w-9 px-1 text-center text-[12.5px] tabular-nums {changed ? 'text-accent' : ''}" aria-live="polite">
      {#if busy}<Icon name="rotate" class="inline size-3 animate-spin" />{:else}{shown}×{/if}
    </span>
    <button type="button" class="flex size-7 items-center justify-center text-muted hover:text-ink disabled:opacity-40" aria-label="More instances" disabled={busy || shown >= max} onclick={() => set(shown + 1)}>+</button>
  </div>
  {#if changed && !busy}
    <button type="button" class="{want === 0 ? 'btn-danger' : 'btn-primary'} h-7 px-2.5 text-[12px]" title={want === 0 ? 'No instance runs until it is scaled up again' : 'A rolling deploy with the new count'} onclick={save}>{want === 0 ? `Stop ${service}` : `Scale to ${want}`}</button>
    <button type="button" class="btn-ghost size-7 px-0" aria-label="Keep {count}" title="Keep {count}" onclick={cancel}><Icon name="x" class="size-3.5" /></button>
  {/if}
</div>
