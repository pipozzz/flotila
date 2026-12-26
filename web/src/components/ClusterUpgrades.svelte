<script>
  // Rolling upgrades (Cluster page): Nomad/Consul packages or a flotila
  // release, node by node through the node agents bootstrap.sh installs.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { nodes = [], onchange } = $props()

  let v = $state(null)
  let error = $state('')
  async function load() {
    try { v = await api.clusterUpgrade(); error = '' } catch (e) { error = e }
  }
  load()
  const run = $derived(v?.upgrade)
  const running = $derived(run?.state === 'running')
  $effect(() => {
    const every = running ? 3000 : 15000
    const t = setInterval(() => { if (!document.hidden) load() }, every)
    return () => clearInterval(t)
  })
  // The node table follows a running upgrade too.
  let wasRunning = false
  $effect(() => {
    if (wasRunning && !running) onchange?.()
    wasRunning = running
  })

  const live = $derived(nodes.filter((n) => n.status === 'ready'))
  const spread = (key) => [...new Set(live.map((n) => n[key]).filter(Boolean))].sort()
  const nomadNow = $derived(spread('nomad_version'))
  const consulNow = $derived(spread('consul_version'))
  const noAgent = $derived(live.filter((n) => !n.agent))

  let form = $state({ nomad: '', consul: '', version: '' })
  let filled = false
  $effect(() => {
    if (!v || filled) return
    filled = true
    form = { nomad: v.latest?.nomad || '', consul: v.latest?.consul || '', version: v.latest?.flotila || '' }
  })

  let confirm = $state(null) // {kind, ...}
  let confirmOpen = $state(false)
  let busy = $state(false)
  function ask(kind) {
    confirm = kind === 'flotila' ? { kind, version: form.version.trim().replace(/^v/, '') }
      : { kind, nomad: form.nomad.trim(), consul: form.consul.trim() }
    confirmOpen = true
  }
  async function start() {
    busy = true
    try {
      await api.startUpgrade(confirm)
      confirmOpen = false
      toast('Upgrade started')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function control(fn, msg) {
    busy = true
    try { await fn(); toast(msg); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  const title = (u) => u.kind === 'flotila' ? `flotila ${u.version}`
    : [u.nomad && `Nomad ${u.nomad}`, u.consul && `Consul ${u.consul}`].filter(Boolean).join(', ')
  const stateTone = { running: 'bg-accent/10 text-accent', done: 'bg-ok/10 text-ok', failed: 'bg-bad/10 text-bad', cancelled: 'bg-surface-2 text-muted' }
  const done = $derived(run ? run.steps.filter((s) => s.state === 'done' || s.state === 'skipped').length : 0)
</script>

<section class="card mt-4" aria-labelledby="h-upg">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-upg" class="flex-1 text-[14px] font-semibold">Upgrades</h2>
    {#if running}
      <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" disabled={busy || run.cancel}
        onclick={() => control(api.cancelUpgrade, 'Stopping after the current node')}>{run.cancel ? 'Stopping…' : 'Cancel'}</button>
    {:else if run?.state === 'failed'}
      <button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy}
        onclick={() => control(api.resumeUpgrade, 'Retrying')}><Icon name="rotate" class="size-3.5" />Retry {run.steps.find((s) => s.state === 'failed')?.name}</button>
    {/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}

  {#if run && (running || run.state === 'failed' || (run.finished && Date.now() - new Date(run.finished) < 86400000))}
    <div class="border-b border-line px-5 py-4">
      <div class="flex flex-wrap items-center gap-2 text-[13.5px]">
        <span class="font-medium">{title(run)}</span>
        <span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {stateTone[run.state]}">{run.state}</span>
        <span class="text-faint">· {done} of {run.steps.length} nodes · started {ago(run.started)}{run.by ? ` by ${run.by}` : ''}</span>
      </div>
      {#if run.error}<p class="mt-1.5 text-[13px] {run.state === 'failed' ? 'text-bad' : 'text-muted'}">{run.error}</p>{/if}
      <ol class="mt-3 space-y-1" aria-label="Nodes in upgrade order">
        {#each run.steps as s (s.node_id)}
          <li class="flex items-start gap-2.5 text-[13px]">
            <span class="mt-0.5 flex size-4 shrink-0 items-center justify-center" aria-hidden="true">
              {#if s.state === 'done'}<Icon name="check" class="size-4 text-ok" />
              {:else if s.state === 'failed'}<Icon name="alert" class="size-4 text-bad" />
              {:else if s.state === 'upgrading'}<span class="size-3 animate-spin rounded-full border-2 border-accent border-t-transparent"></span>
              {:else if s.state === 'skipped'}<span class="h-px w-2.5 bg-faint"></span>
              {:else}<span class="size-2 rounded-full border border-faint"></span>{/if}
            </span>
            <span class="mono min-w-28 font-medium {s.state === 'skipped' || s.state === 'pending' ? 'text-muted' : ''}">{s.name}</span>
            {#if s.first}<span class="rounded bg-surface-2 px-1.5 py-px text-[11px] text-muted">first node</span>{/if}
            {#if s.server}<span class="rounded bg-accent/10 px-1.5 py-px text-[11px] font-medium text-accent">server</span>{/if}
            <span class="sr-only">{s.state}</span>
            <span class="min-w-0 flex-1 {s.state === 'failed' ? 'text-bad' : 'text-faint'}">{s.message || ''}</span>
            {#if s.finished && s.started}<span class="text-[12px] text-faint">{Math.max(1, Math.round((new Date(s.finished) - new Date(s.started)) / 1000))} s</span>{/if}
          </li>
        {/each}
      </ol>
    </div>
  {/if}

  {#if !running}
    <div class="grid gap-px bg-line sm:grid-cols-2">
      <form class="bg-surface p-5" onsubmit={(e) => { e.preventDefault(); ask('hashicorp') }}>
        <p class="text-[13.5px] font-medium">Nomad and Consul</p>
        <p class="mt-0.5 text-[12.5px] text-muted">
          Running Nomad {nomadNow.join(', ') || '—'}, Consul {consulNow.join(', ') || '—'}.{#if v?.latest?.nomad}{' '}Latest: Nomad {v.latest.nomad}, Consul {v.latest.consul || '—'}.{/if}
        </p>
        <div class="mt-3 flex flex-wrap items-end gap-2">
          <label class="text-[12px] text-muted">Nomad<input class="input mono mt-1 block w-28" bind:value={form.nomad} placeholder={nomadNow.at(-1) ?? '2.1.1'} spellcheck="false" /></label>
          <label class="text-[12px] text-muted">Consul<input class="input mono mt-1 block w-28" bind:value={form.consul} placeholder={consulNow.at(-1) ?? '2.1.1'} spellcheck="false" /></label>
          <button type="submit" class="btn-primary" disabled={!form.nomad.trim() && !form.consul.trim()}>Upgrade nodes…</button>
        </div>
      </form>
      <form class="bg-surface p-5" onsubmit={(e) => { e.preventDefault(); ask('flotila') }}>
        <p class="text-[13.5px] font-medium">flotila</p>
        <p class="mt-0.5 text-[12.5px] text-muted">This control plane runs {v?.flotila_version ?? '…'}.{#if v?.latest?.flotila}{' '}Latest release: {v.latest.flotila}.{/if}{' '}Includes the edge, ACL policies and platform jobs of the release.</p>
        <div class="mt-3 flex flex-wrap items-end gap-2">
          <label class="text-[12px] text-muted">Release<input class="input mono mt-1 block w-28" bind:value={form.version} placeholder="0.5.0" spellcheck="false" /></label>
          <button type="submit" class="btn-primary" disabled={!form.version.trim()}>Upgrade flotila…</button>
        </div>
      </form>
    </div>
    {#if noAgent.length}
      <p class="border-t border-line px-5 py-3 text-[12.5px] text-warn">
        No node agent on {noAgent.map((n) => n.name).join(', ')}: upgrades need it on every node. Run bootstrap.sh v0.4.0 or newer there: the join command again, or <code class="mono">bootstrap.sh</code> without options on the first node.
      </p>
    {/if}
  {/if}
</section>

<Modal bind:open={confirmOpen} title={confirm ? `Upgrade to ${title(confirm)}?` : ''}>
  {#if confirm?.kind === 'flotila'}
    <p>The first node runs bootstrap.sh of release {confirm.version} with <code class="mono">--version</code>: the release's ACL policies, edge, autoscaler and snapshot jobs and the control plane. Then every other node runs it again, one at a time, for changes on the machine itself.</p>
    <p class="mt-2 text-[13px] text-muted">The control plane restarts on the new version partway; this page may answer slowly for a moment. Read the release notes first.</p>
  {:else if confirm}
    <p>One node at a time: servers first (the leader last), then clients. Each node installs the packages and restarts Consul and Nomad; running apps are not stopped. The next node starts once this one is ready and Raft is healthy again.</p>
    <p class="mt-2 text-[13px] text-muted">Nomad and Consul cannot go back to an older version. A failure stops the upgrade on that node.</p>
  {/if}
  {#if confirm}
    <label class="mt-3 flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={confirm.announce} /><span>Announce it to every user<span class="block text-[12px] text-muted">A banner on every page while the upgrade runs (System → Announcements).</span></span></label>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={start}>{busy ? 'Starting…' : 'Start upgrade'}</button>
  {/snippet}
</Modal>
