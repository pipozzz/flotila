<script>
  // An app's env history: every change of its env variables as a version
  // (who, when, which keys; values are never shown) and putting an
  // earlier version back, which deploys like any env change.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, onchange = () => {} } = $props()
  let open = $state(false)
  let list = $state(null)
  let error = $state('')
  let pick = $state(null) // version to restore
  let busy = $state(false)
  let dlg = $state(false)
  $effect(() => { if (!dlg) pick = null })
  const ask = (v) => { pick = v; dlg = true }

  async function load() {
    try { list = await api.envHistory(id); error = '' } catch (e) { error = e }
  }
  function toggle() { open = !open; if (open) load() }

  // What restoring `v` changes against the current keys (the newest version).
  const restoreDiff = $derived.by(() => {
    if (!pick || !list?.length) return null
    const cur = list[0].keys, to = pick.keys
    return { add: to.filter((k) => !cur.includes(k)), drop: cur.filter((k) => !to.includes(k)), keep: to.filter((k) => cur.includes(k)) }
  })

  async function restore() {
    busy = true
    try {
      await api.restoreEnv(id, pick.version)
      toast(`Env of version ${pick.version} restored; deploying`)
      dlg = false
      await load()
      onchange()
    } catch (e) {
      toast(e.message, e.held ? 'ok' : 'bad', 6000)
      if (e.held) dlg = false
    } finally { busy = false }
  }
  const full = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
</script>

<div class="mt-4 border-t border-line pt-3">
  <button type="button" class="inline-flex items-center gap-1.5 text-[12.5px] text-muted hover:text-ink" aria-expanded={open} onclick={toggle}>
    <Icon name="chevron" class="size-3 transition-transform {open ? 'rotate-90' : ''}" />History{#if list?.length}{' '}<span class="chip !text-[10.5px]">{list.length}</span>{/if}
  </button>
  {#if open}
    {#if error}<ErrorState error={error} retry={() => load()} what="the env history" compact class="mt-2" />{/if}
    <ol class="mt-2 grid gap-2" aria-busy={list === null}>
      {#if list === null}
        {#if !error}{#each [1, 2] as i (i)}<li class="h-10 animate-pulse rounded-lg bg-surface-2"></li>{/each}{/if}
      {:else}
        {#each list as v, i (v.version)}
          <li class="flex flex-wrap items-start gap-2 rounded-lg border border-line px-3 py-2">
            <span class="mono mt-0.5 text-[12px] text-faint">v{v.version}</span>
            <div class="min-w-0 flex-1 text-[12.5px]">
              <p class="text-muted"><span class="text-ink">{v.by ?? 'flotila'}</span> <time datetime={v.time} title={full(v.time)}>{ago(v.time)}</time>{#if v.restored}{' '}· restored v{v.restored}{/if}{#if v.rotated?.length}{' '}· rotated{/if}{#if i === 0}{' '}· <span class="text-ok">current</span>{/if}</p>
              <p class="mt-1 flex flex-wrap gap-1">
                {#each v.added ?? [] as k (k)}<span class="chip mono !text-[11px] text-ok" title="added">+{k}</span>{/each}
                {#each v.changed ?? [] as k (k)}<span class="chip mono !text-[11px] text-warn" title="changed">~{k}</span>{/each}
                {#each v.removed ?? [] as k (k)}<span class="chip mono !text-[11px] text-bad" title="removed">−{k}</span>{/each}
              </p>
            </div>
            {#if i > 0 && can.deploy(id)}
              <button type="button" class="btn-outline h-7 px-2.5 text-[12px]" onclick={() => ask(v)}><Icon name="rotate" class="size-3" />Restore</button>
            {/if}
          </li>
        {:else}
          <li class="text-[12.5px] text-faint">No changes recorded yet. Changes from now on are listed here (the last 30).</li>
        {/each}
      {/if}
    </ol>
  {/if}
</div>

<Modal bind:open={dlg} title="Restore env version {pick?.version}">
  {#if pick && restoreDiff}
    <p class="text-[13.5px] text-muted">The app's env variables become what they were after version {pick.version} ({pick.by ?? 'flotila'}, {full(pick.time)}). It deploys like any env change.</p>
    <ul class="mt-3 grid gap-1 text-[13px]">
      {#if restoreDiff.add.length}<li><span class="text-ok">Back:</span> <span class="mono">{restoreDiff.add.join(', ')}</span></li>{/if}
      {#if restoreDiff.drop.length}<li><span class="text-bad">Removed:</span> <span class="mono">{restoreDiff.drop.join(', ')}</span></li>{/if}
      <li class="text-muted">Values of the other keys go back to that version's.</li>
    </ul>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (dlg = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={restore}>{busy ? 'Restoring…' : 'Restore and deploy'}</button>
  {/snippet}
</Modal>
