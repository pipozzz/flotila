<script>
  // Cluster → Node pools (admin): move what runs to the emptier nodes. The
  // dialog shows the moves flotila proposes and the load per node before
  // and after; once started, the progress of the run under way.
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { plural } from '../lib/plural.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()
  let open = $state(false)
  let v = $state(null)
  let error = $state('')
  let busy = $state(false)
  const run = $derived(v?.run)
  const running = $derived(run?.status === 'running')
  const load = () => api.rebalance().then((r) => { v = r; error = '' }).catch((e) => (error = e.message))
  load()
  $effect(() => {
    if (!running) return
    const t = setInterval(async () => {
      if (document.hidden) return
      await load()
      if (v?.run?.status !== 'running') onchange()
    }, 4000)
    return () => clearInterval(t)
  })
  function show() { open = true; load() }
  async function act(fn, done) {
    busy = true
    try { await fn(); if (done) toast(done); error = '' }
    catch (e) { error = e.message }
    finally { busy = false }
    const kept = error
    await load()
    error ||= kept
  }
  const start = () => act(() => api.startRebalance(v.moves.map((m) => m.id)))
  const stop = () => act(api.stopRebalance, 'Stops after the move under way')
  const how = { redeploy: 'the new instance starts before the old one stops', stop: 'the other instances serve meanwhile', data: 'pauses while its data is copied' }
  const word = { pending: 'waits', moving: 'moving…', done: 'moved', skipped: 'stayed', failed: 'failed', cancelled: 'not moved' }
  const tone = { moving: 'text-accent', done: 'text-ok', failed: 'text-bad', skipped: 'text-warn' }
  const finished = $derived(run?.steps.filter((s) => s.status === 'done').length ?? 0)
  const bar = (p) => (p >= 85 ? 'bg-warn' : 'bg-accent')
</script>

{#if v && v.nodes.length > 1}
  <div class="flex flex-wrap items-center gap-2.5 border-t border-line px-5 py-3 text-[13px]">
    <span class="font-medium">Running instances</span>
    <button id="rebalance" type="button" class="btn-outline" onclick={show}>{running ? 'Show progress' : 'Rebalance…'}</button>
    <span class="min-w-0 flex-1 basis-64 text-[12px] text-faint" role="status">
      {#if running}Moving {finished + 1 > run.steps.length ? run.steps.length : finished + 1} of {run.steps.length}…
      {:else if v.moves.length}{plural(v.moves.length, 'move')} would even out the nodes.
      {:else}The nodes are as even as their instances allow.{/if}
    </span>
  </div>
{/if}

<Modal bind:open title="Rebalance the nodes" wide>
  {#snippet children()}
    <div class="grid gap-4 text-[13px] text-ink">
      {#if running || (run?.status === 'failed' && !v?.moves.length)}
        <p class="text-muted">{running ? 'One after the other; it stops at the first failure. You can close this window.' : 'The last rebalance failed.'}</p>
        {@render moves(run.steps, true)}
      {:else if v}
        <p class="text-muted">Nomad leaves running instances where they are, even when emptier nodes join. These moves even them out, one after the other. Databases, services with volumes and the build registry stay with their data.</p>
        <dl class="grid grid-cols-[auto_1fr_auto] items-center gap-x-3 gap-y-1.5" aria-label="Reserved per node, now and after">
          {#each v.nodes as n (n.id)}
            <dt class="mono text-[12px]">{n.name}</dt>
            <dd class="h-1.5 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {bar(n.after)}" style="width: {Math.min(100, n.after)}%"></span></dd>
            <dd class="mono text-right text-[12px] text-muted">{Math.round(n.now)}%{#if Math.round(n.now) !== Math.round(n.after)} → <span class="text-ink">{Math.round(n.after)}%</span>{/if}</dd>
          {/each}
        </dl>
        {#if v.moves.length}{@render moves(v.moves, false)}
        {:else}<p>Nothing to move: the nodes are as even as their instances allow.</p>{/if}
        {#each v.notes as n (n)}<p class="text-warn">{n}</p>{/each}
        {#if v.moves.length && !v.spread}<p class="text-warn">First set New instances to “spread over the nodes”: Nomad now fills the fullest node and would undo this.</p>{/if}
        {#if v.moves.length && run?.status === 'failed'}<p class="text-bad">The last run failed: {run.steps.find((s) => s.status === 'failed')?.detail}</p>{/if}
      {/if}
      {#if error}<p role="alert" class="text-bad">{error}</p>{/if}
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    {#if running}<button type="button" class="btn-ghost" disabled={busy || run.stopping} onclick={stop}>{run.stopping ? 'Stopping…' : 'Stop'}</button>
    {:else if v?.moves.length}<button type="button" class="btn-primary" disabled={busy || !v.spread} onclick={start}>{busy ? 'Starting…' : `Move ${plural(v.moves.length, 'instance')}`}</button>{/if}
  {/snippet}
</Modal>

{#snippet moves(list, state)}
  <ol class="divide-y divide-line rounded-lg border border-line">
    {#each list as m (m.id)}
      <li class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 px-3 py-2">
        <span class="font-medium">{m.app ? m.label.split('--').join('/') : m.label}</span>
        <span class="mono text-[12px] text-muted">{m.from} → {m.to}</span>
        {#if state}<span class="ml-auto text-[12px] {tone[m.status] ?? 'text-faint'}">{word[m.status]}</span>{/if}
        <span class="w-full text-[12px] text-faint">{state && m.detail ? m.detail : how[m.how]}</span>
      </li>
    {/each}
  </ol>
{/snippet}
