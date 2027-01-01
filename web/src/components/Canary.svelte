<script>
  // A canary or blue-green version waiting for promotion (GET
  // /api/apps/{id}/canary): its new instances' health per service, the
  // share of traffic they get (changed live, no new version), how to reach
  // them on purpose (header or cookie), and promote / abort.
  import Icon from './Icon.svelte'
  import CompactBanner from './CompactBanner.svelte'
  import Modal from './Modal.svelte'
  import Stepper from './form/Stepper.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, onchange = () => {} } = $props()
  let c = $state(null)
  let busy = $state(false)
  let weights = $state({}) // service → weight being edited
  let confirm = $state('') // 'promote' | 'abort'
  let open = $state(false)

  const load = () => api.canary(id).then((v) => {
    c = v
    for (const s of v.services) if (weights[s.service] === undefined) weights[s.service] = s.weight
  }).catch(() => {})
  $effect(() => {
    load()
    const t = setInterval(() => { now = Date.now(); load() }, 5000)
    return () => clearInterval(t)
  })

  async function act(what) {
    busy = true
    try {
      c = what === 'promote' ? await api.promoteCanary(id) : await api.abortCanary(id)
      toast(what === 'promote' ? 'Promoted: the new version takes all the traffic.' : 'Aborted: the previous version stays.', 'ok')
      open = false
      onchange()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function setWeight(service) {
    busy = true
    try {
      c = await api.canaryWeight(id, service, +weights[service])
      toast(`${service}: ${weights[service]} % of the traffic to the new version`, 'ok')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // When the last service's new instances take over by themselves.
  let now = $state(Date.now())
  const promotes = $derived(c?.services?.length && c.services.every((s) => s.auto_promote_at || s.strategy === 'rolling') ? c.services.map((s) => s.auto_promote_at).filter(Boolean).sort().at(-1) : null)
  const left = $derived(promotes ? Math.max(0, Math.round((new Date(promotes) - now) / 1000)) : 0)
  const share = $derived(c?.services?.length === 1 && c.services[0].weight != null ? `${c.services[0].weight} % of the traffic` : '')
  const at = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
</script>

{#if c?.active}
  <CompactBanner tone="warn" icon="rocket" label="Version {c.version} waits for promotion">
    {#snippet summary()}Version {c.version} waits for promotion<span class="font-normal text-muted">{c.ready ? ' · new instances healthy' : ' · new instances starting'}{share ? ` · ${share}` : ''}{promotes ? left ? ` · promotes itself in ${left < 90 ? `${left} s` : `${Math.round(left / 60)} min`}` : ' · promoting' : ''}</span>{/snippet}
    {#snippet actions()}
      {#if can.deploy(id)}
        <button type="button" class="btn-outline h-7 px-2.5 text-[12.5px] hover:!text-bad" onclick={() => { confirm = 'abort'; open = true }} disabled={busy}><Icon name="x" class="size-3.5" />Abort</button>
        <button type="button" class="btn-primary h-7 px-2.5 text-[12.5px]" onclick={() => { confirm = 'promote'; open = true }} disabled={busy || !c.ready}
          title={c.ready ? '' : 'Wait until the new instances are healthy'}><Icon name="check" class="size-3.5" />Promote</button>
      {/if}
    {/snippet}
    <p class="text-[12.5px] text-muted">Reach it on purpose with the header <span class="mono">{c.header}</span> or the cookie <span class="mono">{c.cookie}</span>.</p>
    <div class="mt-2 divide-y divide-line/60 border-t border-line/60">
      {#each c.services as s (s.service)}
        <div class="flex flex-wrap items-center gap-x-5 gap-y-2 py-2.5 text-[13px]">
          <span class="w-28 font-medium">{s.service}</span>
          <span class="text-muted">{s.strategy === 'blue_green' ? 'blue-green' : s.strategy}</span>
          <span class="tabular-nums {s.unhealthy ? 'text-bad' : s.healthy >= s.desired ? 'text-ok' : 'text-muted'}">{s.healthy}/{s.desired} new healthy{s.unhealthy ? `, ${s.unhealthy} unhealthy` : ''}</span>
          {#if s.auto_promote_at}<span class="text-muted">auto promote at {at(s.auto_promote_at)}</span>
          {:else if s.auto_promote_seconds}<span class="text-faint">auto promote {s.auto_promote_seconds} s after healthy</span>{/if}
          {#if can.deploy(id)}
            <span class="ml-auto flex items-center gap-2">
              <span class="text-[12px] text-muted">traffic</span>
              <span class="w-36"><Stepper id="cw-{s.service}" label="Traffic to the new version of {s.service} in %" bind:value={weights[s.service]} min={0} max={100} step={5} suffix="%" /></span>
              <button type="button" class="btn-outline h-8 px-2.5 text-[12px]" onclick={() => setWeight(s.service)} disabled={busy || +weights[s.service] === s.weight}>Set</button>
            </span>
          {:else}
            <span class="ml-auto text-muted tabular-nums">{s.weight} % of the traffic</span>
          {/if}
        </div>
      {/each}
    </div>
  </CompactBanner>
{/if}

<Modal bind:open title={confirm === 'promote' ? `Promote version ${c?.version}?` : `Abort version ${c?.version}?`}>
  <p class="text-[13.5px] text-muted">
    {#if confirm === 'promote'}The new instances become the version and take all the traffic; the old ones stop.
    {:else}The new instances stop and the previous version keeps running. The app's settings go back to before the change (its env stays as it is).{/if}
  </p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class={confirm === 'promote' ? 'btn-primary' : 'btn-danger'} onclick={() => act(confirm)} disabled={busy}>{confirm === 'promote' ? 'Promote' : 'Abort'}</button>
  {/snippet}
</Modal>
