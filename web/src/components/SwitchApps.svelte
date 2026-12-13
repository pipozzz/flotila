<script>
  import { untrack } from 'svelte'
  // Point the environment's apps that use another database (links,
  // ${{db.KEY}} references, the environment's env groups) at this one.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { fleet, refresh } from '../lib/data.svelte.js'
  import { splitId } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // id: this database; peers: same-kind databases (IDs); from: the default
  // source (a restore's origin); done: called after a switch.
  let { id, name, peers, from: from0 = '', done } = $props()
  const here = $derived(splitId(id))
  const options = $derived(peers.filter((p) => p !== id && splitId(p).project === here.project && splitId(p).environment === here.environment))
  let from = $state(untrack(() => from0))
  $effect(() => { if (!options.includes(from)) from = options[0] ?? '' })

  let open = $state(false)
  let busy = $state(false)
  let result = $state(null)
  const linked = $derived(fleet.apps.filter((a) => a.project === here.project && a.environment === here.environment))
  async function run() {
    busy = true
    try {
      result = await api.switchDB(id, from)
      const errs = Object.keys(result.errors ?? {}).length
      toast(errs ? `${errs} app${errs === 1 ? '' : 's'} could not be switched` : result.apps.length ? `${result.apps.length} app${result.apps.length === 1 ? '' : 's'} now use ${name}` : `No app used ${splitId(from).name}`, errs ? 'bad' : undefined, errs ? 8000 : undefined)
      open = false
      await refresh()
      done?.()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

{#if options.length}
  <section class="card p-5" aria-labelledby="h-sw">
    <h2 id="h-sw" class="text-[14px] font-semibold">Point apps here</h2>
    <p class="mt-1 text-[13px] text-muted">Moves every app of {here.project} / {here.environment} from another database to {name}: links, <code class="mono">{'${{db.KEY}}'}</code> references and this environment's env groups. The apps redeploy. Switching back is the same, the other way round.</p>
    <div class="mt-4 flex flex-wrap items-center gap-2">
      <label class="text-[13px] text-muted" for="sw-from">From</label>
      <select id="sw-from" bind:value={from} class="h-9 rounded-lg border border-line bg-surface px-2 text-[13px]">
        {#each options as p (p)}<option value={p}>{splitId(p).name}</option>{/each}
      </select>
      <button type="button" class="btn-outline" onclick={() => (open = true)} disabled={!from}><Icon name="layers" class="size-3.5" />Point apps at {name}</button>
    </div>
    {#if result}
      <div class="mt-4 rounded-xl border border-line bg-surface-2 p-3 text-[12.5px]" aria-live="polite">
        <p>{result.apps.length ? `Switched: ${result.apps.map((a) => splitId(a).name).join(', ')}` : 'No app used that database.'}{#if result.groups.length}{' '}· groups {result.groups.join(', ')}{/if}{#if result.rollout}{' '}· rollout <span class="mono">{result.rollout}</span>{/if}</p>
        {#if result.skipped_groups.length}<p class="mt-1 text-warn">Project-wide groups {result.skipped_groups.join(', ')} reference it too and serve other environments; change them by hand.</p>{/if}
        {#each Object.entries(result.errors ?? {}) as [a, e]}<p class="mt-1 text-bad">{splitId(a).name}: {e}</p>{/each}
      </div>
    {/if}
  </section>
{/if}

<Modal bind:open wide title="Point apps at {name}?">
  {#snippet children()}
    <div class="grid gap-3 text-ink">
      <p class="text-[13px]">Apps of {here.project} / {here.environment} that use <b class="mono">{splitId(from).name}</b> switch to <b class="mono">{name}</b> and redeploy. {linked.length} app{linked.length === 1 ? '' : 's'} in this environment.</p>
      <p class="flex gap-2 rounded-xl border border-warn/40 bg-warn/[.08] p-3 text-[13px] leading-relaxed"><Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" /><span>Writes made to {splitId(from).name} from now until the apps restart are not in {name}. {splitId(from).name} itself stays; delete it once you no longer need it.</span></p>
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={run} disabled={busy}>{busy ? 'Switching…' : 'Switch apps'}</button>
  {/snippet}
</Modal>
