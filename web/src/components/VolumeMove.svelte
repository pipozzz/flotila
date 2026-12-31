<script>
  // Where a service's own volumes are (a node's disk or shared storage) and
  // moving them: the service stops while its files are copied.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { sys } from '../lib/system.svelte.js'
  import { ago } from '../lib/format.js'
  import { onOpen } from '../lib/follow.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, app, onsaved = () => {}, class: cls = '' } = $props()

  const own = $derived((app?.services ?? []).filter((s) => s.volumes?.some((v) => !v.from))
    .map((s) => ({ name: s.name, volumes: s.volumes.filter((v) => !v.from).map((v) => v.name), shared: s.volumes.some((v) => v.storage === 'shared') })))
  const move = $derived(app?.volume_move)
  const usable = $derived(sys.info?.features?.shared_storage === true)
  const shown = $derived(own.length && (usable || own.some((s) => s.shared) || move))
  const place = (to) => (to === 'shared' ? 'shared storage' : "a node's disk")

  // The page itself polls slowly; the copy is followed here.
  $effect(() => {
    if (move?.status !== 'copying') return
    const t = setInterval(() => !document.hidden && onsaved(), 3000)
    return () => clearInterval(t)
  })

  let open = $state(false), svc = $state(null), empty = $state(false), replace = $state(false), error = $state(''), busy = $state(false)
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

{#if shown}
  <section class="card {cls}" aria-labelledby="h-vmove-{id}">
    <div class="border-b border-line px-5 py-3"><h2 id="h-vmove-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="layers" class="size-4 text-muted" />Where the volumes are</h2></div>
    <ul class="divide-y divide-line">
      {#each own as s (s.name)}
        {@const m = move?.service === s.name ? move : null}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
          <div class="min-w-0 flex-1 text-[13px]">
            <p><span class="font-medium">{s.name}</span> <span class="mono text-[12px] text-faint">{s.volumes.join(', ')}</span></p>
            {#if m?.status === 'copying'}
              <p class="text-[12.5px] text-warn" role="status">Copying to {place(m.to)}, started {ago(m.started)}. The service is stopped until it is done.</p>
            {:else}
              <p class="text-[12.5px] text-muted">{s.shared ? 'On shared storage: when its node is lost, it starts on another one with its data.' : "On a node's disk: it runs only there."}</p>
              {#if m?.status === 'failed'}<p class="mt-1 break-words text-[12.5px] text-bad">The last move failed {ago(m.finished)} and nothing changed: {m.error}</p>{/if}
            {/if}
          </div>
          {#if can.deploy(id) && move?.status !== 'copying' && (s.shared || usable)}
            <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={() => { svc = s; open = true }} aria-label="Move the volumes of {s.name}">Move volumes…</button>
          {/if}
        </li>
      {/each}
    </ul>
  </section>

  <Modal bind:open title="Move the volumes of {svc?.name} to {place(to)}">
    <form id="vmove-form" class="grid gap-3 text-[13px]" onsubmit={start}>
      {#if empty}
        <p class="text-muted">The service starts on new, empty volumes. What is in the old ones stays behind and is not copied.</p>
      {:else}
        <p class="text-muted">The service stops while its files are copied and every copy is compared, then it starts on the new volumes and the old ones are deleted. When the copy fails, it starts again where it was.</p>
      {/if}
      {#if to === 'node'}<p class="text-muted">On a node's disk the service is tied to that node.</p>{/if}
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
{/if}
