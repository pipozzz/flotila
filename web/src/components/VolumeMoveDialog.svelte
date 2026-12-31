<script>
  // Moving the volumes of one service between a node's disk and shared
  // storage: the service stops while its files are copied.
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { onOpen } from '../lib/follow.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // svc: {name, shared}
  let { open = $bindable(false), id, svc, onsaved = () => {} } = $props()
  let empty = $state(false), replace = $state(false), error = $state(''), busy = $state(false)
  const to = $derived(svc?.shared ? 'node' : 'shared')
  onOpen(() => open, () => { empty = false; replace = false; error = '' })
  async function start(e) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await api.moveVolumes(id, { service: svc.name, to, ...(empty ? { empty } : {}), ...(replace ? { replace } : {}) })
      open = false
      toast(empty ? `${svc.name} starts on new, empty volumes` : `Moving the volumes of ${svc.name}`)
      onsaved()
    } catch (e) { error = e.message } finally { busy = false }
  }
</script>

<Modal bind:open title="Move the volumes of {svc?.name} to {to === 'shared' ? 'shared storage' : "a node's disk"}">
  <form id="vmove-form" class="grid gap-3 text-[13px]" onsubmit={start}>
    {#if empty}
      <p class="text-muted">The service starts on new, empty volumes. What is in the old ones stays behind and is not copied.</p>
    {:else}
      <p class="text-muted">The service stops while its files are copied and every copy is compared, then it starts on the new volumes and the old ones are deleted. When the copy fails, it starts again where it was.</p>
    {/if}
    {#if to === 'node'}<p class="text-muted">On a node's disk the service is tied to that node and runs as one instance.</p>
    {:else}<p class="rounded-lg bg-warn/10 px-3 py-2 text-[12.5px] text-warn">Does the app keep an SQLite database in its volume (Uptime Kuma, Vaultwarden, PocketBase…)? It will be noticeably slower here: each write goes to S3 before it counts. A node's disk suits it better.</p>{/if}
    {#if can.admin(id)}
      <label class="flex items-start gap-2"><input type="checkbox" class="mt-0.5" bind:checked={empty} /><span>Start empty, without a copy<span class="block text-[12px] text-faint">When the node with the data is lost. Restore a backup afterwards.</span></span></label>
      <label class="flex items-start gap-2"><input type="checkbox" class="mt-0.5" bind:checked={replace} /><span>Overwrite volumes left there<span class="block text-[12px] text-faint">From an earlier move or service of the same name.</span></span></label>
    {/if}
    {#if error}<p class="text-bad" role="alert">{error}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="vmove-form" class="btn-primary" disabled={busy}>{empty ? 'Start empty' : 'Move'}</button>
  {/snippet}
</Modal>
