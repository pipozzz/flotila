<script>
  // Move a database to another node or node pool (#977): the dialog, and a
  // card while a move is on, stopped halfway or ended a short time ago
  // (the record's move and moves).
  import ErrorState from './ErrorState.svelte'
  import HelpLink from './HelpLink.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago, since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // to, server: the node and server a link asks for (the to-do list).
  // db: the record; node: where its server runs now; open: the dialog.
  let { id, db, node = '', noun = 'database', to = '', server = 0, open = $bindable(false), onchange = () => {} } = $props()
  // The move just started, until the record shows it: another replica of the
  // control plane may answer with the record from a moment ago.
  let begun = $state(null)
  const mv = $derived(begun && db.move?.id !== begun.id && !db.moves?.some((m) => m.id === begun.id) ? begun : db.move)
  const running = $derived(!!mv && mv.status !== 'stopped')
  const servers = $derived(1 + (db.replicas ?? 0) - (mv?.temp ?? 0))
  const pool = $derived(db.placement?.pool || 'default')
  const last = $derived(db.moves?.at(-1))
  const recent = $derived(!mv && last && Date.now() - new Date(last.finished) < 864e5)

  // Look again while it runs.
  $effect(() => {
    if (!running) return
    const t = setInterval(() => !document.hidden && onchange(), 4000)
    return () => clearInterval(t)
  })

  let pools = $state(null)
  let nodes = $state(null) // null: only the cluster's admins see them
  let loadErr = $state('')
  let how = $state('pool')
  let toPool = $state('')
  let toNode = $state('')
  let member = $state(0)
  let busy = $state(false)
  let err = $state('')
  async function load() {
    loadErr = err = ''
    try {
      const [p, c] = await Promise.all([api.pools(), can.admin() ? api.cluster().catch(() => null) : null])
      pools = p
      nodes = c?.nodes?.filter((n) => n.status === 'ready' && n.eligible && !n.drain) ?? null
      const other = pools.filter((x) => x.ready > 0 && x.name !== pool)
      how = other.length ? 'pool' : 'node'
      toPool = other.find((x) => x.databases)?.name ?? other[0]?.name ?? ''
      toNode = servers === 1 ? (nodes?.find((n) => n.name !== node)?.name ?? '') : (nodes?.[0]?.name ?? '')
      member = 0
      if (to && (!nodes || nodes.some((n) => n.name === to))) { how = 'node'; toNode = to; member = server < servers ? server : 0 }
    } catch (e) { loadErr = e }
  }
  let was = false
  $effect(() => { if (open && !was) load(); was = open })
  const choices = $derived((pools ?? []).filter((x) => x.ready > 0 && (x.name !== pool || mv)))
  const target = $derived(how === 'pool' ? { pool: toPool } : { node: toNode.trim(), ...(servers > 1 ? { member: +member } : {}) })
  const ready = $derived(how === 'pool' ? !!toPool : !!toNode.trim())

  async function start(body) {
    busy = true
    err = ''
    try {
      const goes = !!mv
      begun = (await api.moveDB(id, body))?.move ?? null
      setTimeout(() => (begun = null), 15000)
      toast(goes ? 'The move goes on' : 'The move has started')
      open = false
      onchange()
    } catch (e) { if (open) err = e.message; else toast(e.message, 'bad') } finally { busy = false }
  }
  const place = (t) => t.member != null ? `${t.member ? `db-${t.member}` : 'db'} to node ${t.node}` : t.node ? `node ${t.node}` : `pool ${t.pool}`
  const stage = { waiting: 'Waiting', backing_up: 'Backup first', moving: 'Moving the data', finishing: 'Finishing' }
</script>

{#if mv || recent}
  <section class="card p-5 lg:col-span-2" aria-labelledby="h-move">
    <div class="flex flex-wrap items-center gap-2">
      <h2 id="h-move" class="text-[14px] font-semibold">Move</h2>
      <HelpLink key="db.move" />
      {#if mv?.status === 'stopped' && can.admin(id)}
        <div class="ml-auto flex gap-2">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (open = true)}>Move elsewhere…</button>
          <button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy} onclick={() => start({})}>Continue</button>
        </div>
      {/if}
    </div>
    <div class="mt-3 text-[13px]" aria-live="polite">
      {#if running}
        <p class="flex items-center gap-2 font-medium text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{stage[mv.status] ?? mv.status}, to {place(mv.to)}</p>
        {#if mv.reason}<p class="mt-1 text-muted">Now: {mv.reason}.</p>{/if}
        <p class="mt-1 text-[12.5px] text-faint">Started {since(mv.started)} by {mv.by}. The {noun} keeps working; its settings can be changed again when the move is done.</p>
      {:else if mv}
        <p class="flex items-center gap-2 font-medium text-warn"><Icon name="alert" class="size-3.5" />Stopped halfway to {place(mv.to)}</p>
        <p class="mt-1 text-muted">{mv.reason}.</p>
        <p class="mt-1 text-[12.5px] text-faint">The {noun} runs{mv.held != null ? ', with one server fewer' : ''}, and its data is safe on the servers that run. Continue the move, or move it elsewhere, also back.</p>
      {:else if last.status === 'succeeded'}
        <p class="flex items-center gap-2 text-ok"><Icon name="check" class="size-3.5" />Moved to {place(last.to)} {ago(last.finished)}</p>
        {#if last.reason}<p class="mt-1 text-muted">{last.reason}.</p>{/if}
      {:else}
        <p class="flex items-center gap-2 text-bad"><Icon name="x" class="size-3.5" />The move to {place(last.to)} failed {ago(last.finished)}</p>
        <p class="mt-1 text-muted">{last.reason}.</p>
      {/if}
    </div>
  </section>
{/if}

<Modal bind:open title="Move {db.name}">
  <p class="text-[13px] text-muted">
    The data is copied to the new place while the {noun} keeps working{db.backup ? ', after a backup' : ''}.
    {#if servers === 1}A temporary replica takes over for the time of the move; apps lose their connection for up to half a minute, three or four times.{:else}One server moves after another; apps reconnect once, when another server takes over.{/if}
  </p>
  {#if loadErr}
    <ErrorState error={loadErr} retry={load} what="the nodes" compact class="mt-4" />
  {:else if !pools}
    <div class="mt-4 h-20 animate-pulse rounded-xl bg-surface-2"></div>
  {:else}
    <fieldset class="mt-4 space-y-3 text-[13px]">
      <legend class="sr-only">Where to</legend>
      <label class="flex items-center gap-2"><input type="radio" name="mv-how" value="pool" bind:group={how} disabled={!choices.length} />To another node pool{servers > 1 ? ' (all servers)' : ''}</label>
      {#if how === 'pool'}
        <select class="input ml-6 w-[calc(100%-1.5rem)]" aria-label="Node pool" bind:value={toPool}>
          {#each choices as p (p.name)}<option value={p.name}>{p.name} ({p.ready} {p.ready === 1 ? 'node' : 'nodes'}{p.databases ? ', for databases' : ''})</option>{/each}
        </select>
      {:else if !choices.length}
        <p class="ml-6 text-[12.5px] text-faint">Every node is in pool {pool}.</p>
      {/if}
      <label class="flex items-center gap-2"><input type="radio" name="mv-how" value="node" bind:group={how} />{servers > 1 ? 'One server to a node' : 'To a node'}</label>
      {#if how === 'node'}
        <div class="ml-6 flex flex-wrap gap-2">
          {#if servers > 1}
            <select class="input w-28" aria-label="Server" bind:value={member}>
              {#each { length: servers } as _, i (i)}<option value={i}>{i ? `db-${i}` : 'db'}</option>{/each}
            </select>
          {/if}
          {#if nodes}
            <select class="input min-w-0 flex-1" aria-label="Node" bind:value={toNode}>
              {#each nodes as n (n.id)}{#if servers > 1 || n.name !== node || mv}<option value={n.name}>{n.name} ({n.pool || 'default'})</option>{/if}{/each}
            </select>
          {:else}
            <input class="input mono min-w-0 flex-1" aria-label="Node" placeholder="node name" bind:value={toNode} autocomplete="off" spellcheck="false" />
          {/if}
        </div>
      {/if}
    </fieldset>
  {/if}
  {#if err}<p class="mt-4 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[12.5px] text-bad" role="alert">{err}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy || !pools || !ready} onclick={() => start(target)}>{busy ? 'Checking…' : 'Move'}</button>
  {/snippet}
</Modal>
