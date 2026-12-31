<script>
  // Where a service's own volumes are (a node's disk or shared storage) and
  // moving them.
  import Icon from './Icon.svelte'
  import VolumeMoveDialog from './VolumeMoveDialog.svelte'
  import { can } from '../lib/data.svelte.js'
  import { sys } from '../lib/system.svelte.js'
  import { ago } from '../lib/format.js'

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

  let open = $state(false), svc = $state(null)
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

  <VolumeMoveDialog bind:open {id} {svc} {onsaved} />
{/if}
