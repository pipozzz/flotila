<script>
  // Instance count of one service: −/+ only pick a number, the button that
  // then appears sends one PATCH {"services":{"<name>":{"count":n}}} (a
  // rolling deploy), so a stray click changes nothing.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'

  // volumes: what keeps the service at one instance: its volumes on shared
  // storage ("shared"), on a node's disk ("node") or another service's ("from").
  let { id, service, count, max = 20, volumes = '', onsaved = () => {} } = $props()
  let want = $state(null) // picked, not applied yet
  let busy = $state(false)
  let box = $state()
  let whyOpen = $state(false)
  let allowing = $state(false)
  let whyErr = $state('')
  const shown = $derived(want ?? count)
  const changed = $derived(want !== null && want !== count)
  function set(n) {
    n = Math.max(0, Math.min(max, n))
    want = n === count ? null : n
  }
  const more = () => (volumes && shown >= max ? ((whyErr = ''), (whyOpen = true)) : set(shown + 1))
  async function allow() {
    allowing = true
    whyErr = ''
    try {
      const r = await api.patchApp(id, { services: { [service]: { concurrent_volumes: true, count: 2 } } })
      whyOpen = false
      offerUndo(id, r, `${service} scaling to 2`, () => { refresh(); onsaved() })
      await Promise.all([refresh(), onsaved()])
    } catch (e) {
      if (e.held) { whyOpen = false; toast(e.message, 'ok') } else whyErr = e.message
    } finally { allowing = false }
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
    <button type="button" class="flex size-7 items-center justify-center text-muted hover:text-ink disabled:opacity-40" aria-label="More instances" disabled={busy || (shown >= max && !volumes)} onclick={more}>+</button>
  </div>
  {#if changed && !busy}
    <button type="button" class="{want === 0 ? 'btn-danger' : 'btn-primary'} h-7 px-2.5 text-[12px]" title={want === 0 ? 'No instance runs until it is scaled up again' : 'A rolling deploy with the new count'} onclick={save}>{want === 0 ? `Stop ${service}` : `Scale to ${want}`}</button>
    <button type="button" class="btn-ghost size-7 px-0" aria-label="Keep {count}" title="Keep {count}" onclick={cancel}><Icon name="x" class="size-3.5" /></button>
  {/if}
</div>

{#if volumes}
  <Modal bind:open={whyOpen} title={volumes === 'shared' ? `Run ${service} as several instances?` : `${service} runs as one instance`}>
    <div class="grid gap-3 text-[13px]">
      {#if volumes === 'shared'}
        <p class="text-muted">All instances use the same files at once, on any nodes, and a new version starts before the old one stops. Right for an app that keeps uploads and media in its volume and the rest in a database.</p>
        <p class="rounded-lg bg-warn/10 px-3 py-2 text-[12.5px] text-warn">Not for an app that keeps a database in its volume (SQLite: Uptime Kuma, Vaultwarden, PocketBase…) or that must run only once, such as Ghost: two instances can damage its data.</p>
        {#if whyErr}<p class="text-[12.5px] text-bad" role="alert">{whyErr}</p>{/if}
      {:else if volumes === 'from'}
        <p class="text-muted">It uses the volume of another service, which is on one node's disk. Only a service with volumes of its own on shared storage can run as several instances.</p>
      {:else}
        <p class="text-muted">Its volume is on the disk of one node, so no other node can start an instance with the same files. Move the volume to shared storage first (<i>Move volumes…</i> on this page, when the cluster has it), then add instances.</p>
      {/if}
    </div>
    {#snippet footer()}
      <button type="button" class="btn-ghost" onclick={() => (whyOpen = false)}>{volumes === 'shared' ? 'Cancel' : 'Close'}</button>
      {#if volumes === 'shared'}<button type="button" class="btn-primary" disabled={allowing} onclick={allow}>Allow and scale to 2</button>{/if}
    {/snippet}
  </Modal>
{/if}
