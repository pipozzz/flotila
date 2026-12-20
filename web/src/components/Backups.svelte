<script>
  import { untrack } from 'svelte'
  // Backups and restore of one app or database: schedule, snapshots in the
  // restic repository, restore with typed confirmation, live restore log.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { splitId, since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // o: { kind, id, name, backup, peers, editHref, summary, warn, target, showNode, restoring }
  // Snapshots of service volumes carry service: the restore stops it.
  let { o } = $props()

  let from = $state(untrack(() => o.id)) // the snapshot source; starts as this item
  let repo = $state('') // '' the first repository, 'copy' the second (backup.copy)
  let snaps = $state(null)
  let listErr = $state('')
  let listing = $state(false)
  let last = $state(null) // latest restore
  let logBox = $state()

  async function list() {
    if (!can.deploy(o.id) || !o.backup) return
    listing = true; listErr = ''
    try { snaps = await api.backups(o.kind, o.id, from, repo) } catch (e) { listErr = e.message; snaps = null } finally { listing = false }
  }
  $effect(() => { from; repo; list() })

  const active = $derived(last?.status === 'queued' || last?.status === 'running')
  async function poll() {
    try {
      const r = await api.restoreStatus(o.kind, o.id)
      const was = last?.status
      last = r?.id ? r : null
      if ((was === 'running' || was === 'queued') && last?.status === 'succeeded') toast(`Restore of ${o.name} finished`)
      if ((was === 'running' || was === 'queued') && last?.status === 'failed') toast(`Restore of ${o.name} failed; see the log`, 'bad', 8000)
    } catch {}
  }
  $effect(() => {
    poll()
    const t = setInterval(() => { if (active && !document.hidden) poll() }, 3000)
    return () => clearInterval(t)
  })
  $effect(() => { last?.logs; if (logBox) queueMicrotask(() => (logBox.scrollTop = logBox.scrollHeight)) })

  let backingUp = $state(false)
  async function backupNow() {
    backingUp = true
    try { await api.backupNow(o.id, o.kind); toast('Backup started: the snapshot shows up here when it is done') } catch (e) { toast(e.message, 'bad') } finally { backingUp = false }
  }

  // ---- restore ----
  let pick = $state(null)
  let open = $state(false)
  let typed = $state('')
  let busy = $state(false)
  let mask = $state(false) // databases: run the source's masking rules after
  function ask(s) { pick = s; typed = ''; mask = fromPeer && o.kind === 'dbs'; open = true }
  async function restore() {
    busy = true
    try {
      await api.restore(o.kind, o.id, pick.id, pick.node, repo, pick.service, mask ? from : '')
      toast(mask ? 'Restore started; masked when it ends' : 'Restore started')
      open = false
      await poll()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const peerLabel = (p) => { const s = splitId(p); return p === o.id ? 'This database' : `${s.project} / ${s.environment} / ${s.name}` }
  const tone = { queued: 'text-faint', running: 'text-info', succeeded: 'text-ok', failed: 'text-bad' }
  const icon = { queued: 'pause', running: 'rotate', succeeded: 'check', failed: 'x' }
  const fromPeer = $derived(from !== o.id)
</script>

<div class="grid gap-6">
  <section class="card relative overflow-hidden p-5" aria-labelledby="h-bk-plan">
    <div class="flex flex-wrap items-start gap-4">
      <span class="flex size-10 shrink-0 items-center justify-center rounded-xl {o.backup ? 'bg-ok/10 text-ok' : 'bg-warn/10 text-warn'}"><Icon name={o.backup ? 'shield' : 'alert'} class="size-5" /></span>
      <div class="min-w-0 flex-1">
        <h2 id="h-bk-plan" class="text-[15px] font-semibold">{o.backup ? 'Backups are on' : 'Backups are off'}</h2>
        {#if o.backup}
          <p class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-muted">
            {#if o.summary}<span>{o.summary}</span><span class="text-faint">·</span>{/if}
            <span>Schedule <code class="chip mono">{o.backup.schedule}</code></span><span class="text-faint">·</span>
            <span>keeps {o.backup.keep_daily ?? 14} daily{o.backup.keep_weekly ? `, ${o.backup.keep_weekly} weekly` : ''}{o.backup.keep_monthly ? `, ${o.backup.keep_monthly} monthly` : ''}</span>
            {#if o.backup.copy}<span class="text-faint">·</span><span class="inline-flex items-center gap-1"><Icon name="layers" class="size-3.5" />copied to the second repository</span>{/if}
          </p>
        {:else}
          <p class="mt-1 text-[13px] text-muted">Nothing is backed up, so there is nothing to restore. A disk failure would lose the data.</p>
        {/if}
      </div>
      {#if can.deploy(o.id) && o.backup && o.kind === 'apps'}<button type="button" class="btn-outline" onclick={backupNow} disabled={backingUp}><Icon name="upload" class="size-3.5" />{backingUp ? 'Starting…' : 'Back up now'}</button>{/if}
      {#if can.deploy(o.id)}<a href={o.editHref} class="btn-outline"><Icon name="settings" class="size-3.5" />{o.backup ? 'Change schedule' : 'Turn on backups'}</a>{/if}
    </div>
  </section>

  {#if o.restoring}
    <p class="flex items-center gap-2 rounded-xl border border-info/40 bg-info/[.06] px-4 py-3 text-[13px] text-info"><Icon name="rotate" class="size-4 animate-spin" />Service {o.restoring.service} is stopped while its volumes are restored from snapshot {o.restoring.snapshot.slice(0, 8)}; it starts again when the restore ends.</p>
  {/if}
  {#if last}
    <section class="card overflow-hidden" aria-labelledby="h-rs" aria-live="polite">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-rs" class="text-[14px] font-semibold">Last restore</h2>
        <span class="inline-flex items-center gap-1.5 text-[12.5px] font-medium {tone[last.status] ?? 'text-muted'}">
          <Icon name={icon[last.status] ?? 'pause'} class="size-3.5 {last.status === 'running' ? 'animate-spin' : ''}" />{last.status}
        </span>
        <span class="mono text-[12px] text-faint">snapshot {last.snapshot?.slice(0, 8)}</span>
      </div>
      <pre bind:this={logBox} class="mono max-h-72 overflow-auto bg-[#07090d] p-4 text-[12px] leading-[1.6] text-[#c9d3df]">{last.logs || (last.status === 'queued' ? 'Waiting to start…' : 'No output.')}</pre>
    </section>
  {/if}

  {#if o.backup}
    <section class="card overflow-hidden" aria-labelledby="h-snaps">
      <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
        <h2 id="h-snaps" class="mr-auto text-[14px] font-semibold">Snapshots</h2>
        {#if o.backup.copy}
          <label class="sr-only" for="bk-repo">Repository</label>
          <select id="bk-repo" bind:value={repo} onchange={() => (from = o.id)} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
            <option value="">First repository</option><option value="copy">Second repository (copy)</option>
          </select>
        {/if}
        {#if o.peers?.length > 1 && !repo}
          <label class="sr-only" for="bk-from">Snapshots of</label>
          <select id="bk-from" bind:value={from} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
            {#each o.peers as p (p)}<option value={p}>{peerLabel(p)}</option>{/each}
          </select>
        {/if}
        {#if can.deploy(o.id)}
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={list} disabled={listing}><Icon name="rotate" class="size-3.5 {listing ? 'animate-spin' : ''}" />Refresh</button>
        {/if}
      </div>
      {#if fromPeer}
        <p class="flex items-center gap-2 border-b border-line bg-info/[.06] px-5 py-2.5 text-[12.5px] text-info"><Icon name="layers" class="size-3.5" />Restoring one of these copies data from {peerLabel(from)} into {o.name}.</p>
      {/if}
      {#if !can.deploy(o.id)}
        <p class="px-5 py-6 text-[13px] text-faint">Only deployers and admins can list snapshots.</p>
      {:else if listErr}
        <p class="px-5 py-6 text-[13px] text-bad">{listErr}</p>
      {:else if snaps === null}
        <p class="flex items-center gap-2 px-5 py-6 text-[13px] text-faint"><Icon name="rotate" class="size-3.5 animate-spin" />Asking the backup repository…</p>
      {:else}
        <ol class="relative divide-y divide-line">
          {#each [...snaps].sort((a, b) => new Date(b.time) - new Date(a.time)) as s, i (s.id)}
            <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3">
              <span class="relative flex size-2.5 shrink-0 rounded-full {i === 0 ? 'bg-ok' : 'bg-line-strong'}" aria-hidden="true"></span>
              <span class="min-w-0 flex-1">
                <span class="block text-[13.5px] font-medium">{when(s.time)}{#if i === 0}<span class="ml-2 rounded-md bg-ok/10 px-1.5 py-0.5 text-[11px] font-semibold text-ok">latest</span>{/if}</span>
                <span class="block text-[12px] text-faint"><span class="mono">{s.short_id}</span> · {since(s.time)}{#if o.showNode}{' '}· node <span class="mono">{s.node || 'unknown'}</span>{/if}</span>
              </span>
              {#if s.service}<span class="chip" title="The volumes of this service"><Icon name="layers" class="size-3" />{s.service}</span>{/if}
              {#if can.admin(o.id)}
                <button type="button" class="btn-outline h-8 text-[12.5px]" disabled={active} onclick={() => ask(s)}><Icon name="rotate" class="size-3.5" />Restore</button>
              {/if}
            </li>
          {:else}
            <li class="px-5 py-8 text-center text-[13px] text-faint">No backups yet. The first one runs at the next scheduled time.</li>
          {/each}
        </ol>
        {#if !can.admin(o.id) && snaps.length}<p class="border-t border-line px-5 py-2.5 text-[12px] text-faint">Only admins can restore.</p>{/if}
      {/if}
    </section>
  {/if}
</div>

<Modal bind:open wide title="Restore {o.name}?">
  {#snippet children()}
    {#if pick}
      <div class="grid gap-4 text-ink">
        <div class="flex items-center gap-3 rounded-xl border border-line bg-surface-2 p-3 text-[13px]">
          <span class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-surface text-accent"><Icon name="shield" class="size-4" /></span>
          <span class="min-w-0">
            <span class="block font-medium">Snapshot {pick.short_id} · {when(pick.time)}</span>
            <span class="block text-muted">{repo === 'copy' ? 'From the second repository, ' : ''}{fromPeer ? `From ${peerLabel(from)} into ${o.target}` : pick.service ? `Into the volumes of service ${pick.service}` : `Into ${o.target}`}{#if o.showNode && pick.node}{' '}on node <span class="mono">{pick.node}</span>{/if}</span>
          </span>
        </div>
        <p class="flex gap-2 rounded-xl border border-warn/40 bg-warn/[.08] p-3 text-[13px] leading-relaxed"><Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" /><span>{o.warn}</span></p>
        {#if o.kind === 'dbs' && !pick.service}
          <label class="flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={mask} />
            <span>Mask the data after the restore <span class="block text-[12px] text-faint">Runs the masking rules of {from === o.id ? 'this database' : peerLabel(from)} on the restored copy. Refused when it has none.</span></span></label>
        {/if}
        <label class="text-[13px] text-muted" for="rs-confirm">To confirm, type <b class="mono text-ink">{o.name}</b></label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="rs-confirm" class="input mono -mt-2" bind:value={typed} autocomplete="off" autofocus />
      </div>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={restore} disabled={busy || typed !== o.name}>{busy ? 'Starting…' : 'Restore now'}</button>
  {/snippet}
</Modal>
