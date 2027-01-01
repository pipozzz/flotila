<script>
  import { plural } from '../lib/plural.js'
  import DatabasePicker from './DatabasePicker.svelte'
  import ErrorState from './ErrorState.svelte'
  import { untrack } from 'svelte'
  // Backups and restore of one app or database: schedule, snapshots in the
  // restic repository, restore with typed confirmation, live restore log.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import BackupStats from './BackupStats.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { splitId, since } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // o: { kind, id, name, engine, backup, peers, editHref, summary, warn, target, showNode, restoring }
  // Snapshots of service volumes carry service: the restore stops it.
  let { o } = $props()

  let from = $state(untrack(() => o.id)) // the snapshot source; starts as this item
  let repo = $state('') // '' the first repository, 'copy' the second (backup.copy)
  let snaps = $state(null)
  let listErr = $state('')
  let listing = $state(false)
  let last = $state(null) // latest restore
  let logBox = $state()

  let pins = $state(null) // { pins, pending, max, error }: pinned backups of this item
  async function loadPins() {
    try { pins = await api.backupPins(o.kind, o.id) } catch { pins = null }
  }
  async function list() {
    if (!can.deploy(o.id) || !o.backup) return
    listing = true; listErr = ''
    loadPins()
    try { snaps = await api.backups(o.kind, o.id, from, repo) } catch (e) { listErr = e; snaps = null } finally { listing = false }
  }
  // A pinned backup still running: look again until it is pinned.
  $effect(() => {
    if (!pins?.pending?.length) return
    const t = setInterval(async () => {
      if (document.hidden) return
      const was = pins?.pending?.length ?? 0
      await loadPins()
      if ((pins?.pending?.length ?? 0) < was) list()
    }, 5000)
    return () => clearInterval(t)
  })
  const pinnedHere = $derived((pins?.pins ?? []).filter((x) => (x.repo || '') === repo).length + (pins?.pending?.length ?? 0))

  // ---- pin: a snapshot that exists (pinPick) or a new backup (pinPick null) ----
  let pinOpen = $state(false)
  let pinPick = $state(null)
  let pinNote = $state('')
  let pinBusy = $state(false)
  function askPin(s) { pinPick = s; pinNote = s?.pin?.note ?? ''; pinOpen = true }
  async function pin() {
    pinBusy = true
    try {
      if (pinPick) {
        await api.pinBackup(o.kind, o.id, pinPick.id, pinNote, repo)
        toast(`Snapshot ${pinPick.short_id} pinned: retention keeps it`)
      } else {
        await api.backupNow(o.id, o.kind, { note: pinNote })
        toast('Pinned backup started: its snapshots are pinned when it ends')
      }
      pinOpen = false
      await list()
    } catch (e) { toast(e.message, 'bad') } finally { pinBusy = false }
  }
  let unpinning = $state('')
  async function unpin(s) {
    unpinning = s.id
    try { await api.unpinBackup(o.kind, o.id, s.id, repo); toast(`Snapshot ${s.short_id} unpinned: the retention policy applies to it again`); await list() } catch (e) { toast(e.message, 'bad') } finally { unpinning = '' }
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

  // An add-on's backup in progress: said here, and the lists follow when it
  // ends (the history a little later: a loop records the run's size).
  let bk = $state(null) // GET /api/addons/{id}/backups/status
  let statsKey = $state(0)
  $effect(() => {
    const { id, kind } = o
    if (kind !== 'addons' || !o.backup) return
    let alive = true, was = false, later
    async function look() {
      if (document.hidden) return
      try {
        const r = await api.dbBackupStatus(id)
        if (!alive) return
        bk = r
        if (was && !r.running) {
          list(); statsKey++
          later = setTimeout(() => statsKey++, 45_000)
          if (r.last) toast(r.last.status === 'succeeded' ? `Backup of ${o.name} finished` : `Backup of ${o.name} failed`, r.last.status === 'succeeded' ? undefined : 'bad')
        }
        was = !!r.running
      } catch {}
    }
    untrack(look)
    const t = setInterval(look, 5000)
    return () => { alive = false; clearInterval(t); clearTimeout(later) }
  })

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
  let keepNow = $state(true) // databases: back up the current data first
  let mask = $state(false) // databases: run the source's masking rules after
  function ask(s) { pick = s; typed = ''; keepNow = true; mask = fromPeer && hasMasking; only = false; database = null; tables = null; tablesErr = null; chosen = []; tableQ = ''; target = 'rename'; replace = false; open = true }

  // ---- only these tables (postgres, mysql, mariadb) ----
  const tableKinds = ['postgres', 'mysql', 'mariadb']
  const byTable = $derived(o.kind === 'addons' && tableKinds.includes(o.engine))
  let only = $state(false)
  let database = $state(null) // the one inside the add-on they belong to; '': its main one
  let tables = $state(null) // the snapshot's tables
  let tablesErr = $state(null)
  let tablesBusy = $state(false)
  let chosen = $state([])
  let tableQ = $state('')
  let target = $state('rename') // 'rename' | 'original'
  let replace = $state(false)
  async function loadTables() {
    if (tables || tablesBusy) return
    tablesBusy = true; tablesErr = null
    const of = database
    try { tables = (await api.backupTables(o.id, pick.id, from, repo, database)).tables } catch (e) { tablesErr = e } finally { tablesBusy = false }
    if (of !== database) { tables = null; loadTables() } // another one was chosen meanwhile
  }
  let listed // the database the tables are of
  $effect(() => {
    const d = database
    if (!only || !pick || d === null) return
    untrack(() => {
      if (d !== listed) { listed = d; tables = null; tablesErr = null; chosen = [] }
      loadTables()
    })
  })
  const shownTables = $derived((tables ?? []).filter((t) => !tableQ || t.toLowerCase().includes(tableQ.toLowerCase())))
  function toggleTable(t) { chosen = chosen.includes(t) ? chosen.filter((x) => x !== t) : [...chosen, t] }
  const stampHint = 'restored_<time>'

  async function restore() {
    busy = true
    try {
      if (only) {
        const r = await api.restore(o.kind, o.id, pick.id, '', repo, '', '', { tables: chosen, target, replace: target === 'original' && replace, from, database })
        toast(`Restore of ${plural(r.tables.length, 'table')} started${r.pre_restore_tag ? '; the live tables are backed up first' : ''}`)
        open = false
        await poll()
        return
      }
      await api.restore(o.kind, o.id, pick.id, pick.node, repo, pick.service, mask ? from : '', undefined, o.kind === 'addons' && !keepNow)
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
  const latestId = $derived((snaps ?? []).filter((x) => !x.pre_restore).reduce((a, x) => (a && new Date(a.time) >= new Date(x.time) ? a : x), null)?.id)
  // Whether the snapshots' database has masking rules to run on the copy.
  let peerMasks = $state({})
  const hasMasking = $derived(o.kind === 'addons' && (fromPeer ? !!peerMasks[from] : !!o.masking))
  $effect(() => {
    const p = from
    if (o.kind === 'addons' && p !== o.id && untrack(() => peerMasks[p]) === undefined) api.db(p).then((d) => (peerMasks[p] = !!d.addon?.masking?.length)).catch(() => {})
  })
</script>

<div class="grid gap-6">
  <section class="card relative overflow-hidden p-5" aria-labelledby="h-bk-plan">
    <div class="flex flex-wrap items-start gap-4">
      <span class="flex size-10 shrink-0 items-center justify-center rounded-xl {o.backup ? 'bg-ok/10 text-ok' : 'bg-warn/10 text-warn'}"><Icon name={o.backup ? 'shield' : 'alert'} class="size-5" /></span>
      <div class="row-text">
        <h2 id="h-bk-plan" class="text-[15px] font-semibold">{o.backup ? 'Backups are on' : 'Backups are off'}</h2>
        {#if o.backup}
          <p class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-muted">
            {#if o.summary}<span>{o.summary}</span><span class="text-faint">·</span>{/if}
            <span>Schedule <code class="chip mono">{o.backup.schedule}</code></span><span class="text-faint">·</span>
            <span>keeps {o.backup.keep_daily ?? 14} daily{o.backup.keep_weekly ? `, ${o.backup.keep_weekly} weekly` : ''}{o.backup.keep_monthly ? `, ${o.backup.keep_monthly} monthly` : ''}</span>
            {#if o.backup.copy}<span class="text-faint">·</span><span class="inline-flex items-center gap-1"><Icon name="layers" class="size-3.5" />copied to the second repository</span>{/if}
          </p>
          <p role="status">{#if bk?.running}<span class="mt-2 flex items-center gap-1.5 text-[13px] text-info"><Icon name="rotate" class="size-3.5 shrink-0 animate-spin" />{bk.waiting ? `A backup waits to start: ${bk.waiting}` : 'A backup is running; its snapshot shows up below when it is done.'}</span>{/if}</p>
        {:else}
          <p class="mt-1 text-[13px] text-muted">Nothing is backed up, so there is nothing to restore. A disk failure would lose the data.</p>
        {/if}
      </div>
      {#if can.deploy(o.id) && o.backup && o.kind === 'apps'}<button type="button" class="btn-outline" onclick={backupNow} disabled={backingUp}><Icon name="upload" class="size-3.5" />{backingUp ? 'Starting…' : 'Back up now'}</button>{/if}
      {#if can.deploy(o.id)}<a href={o.editHref} class="btn-outline"><Icon name="settings" class="size-3.5" />{o.backup ? 'Change schedule' : 'Turn on backups'}</a>{/if}
    </div>
  </section>

  {#if o.backup}{#key statsKey}<BackupStats kind={o.kind} id={o.id} />{/key}{/if}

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
        {#if last.tables?.length}<span class="chip" title={last.tables.join(', ')}><Icon name="layers" class="size-3" />{last.tables.length === 1 ? last.tables[0] : `${last.tables.length} tables`}</span>{/if}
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
        {#if pins && !fromPeer}<span class="chip" title="Pinned snapshots against the project's limit (backups.max_pinned)"><Icon name="pin" class="size-3" />{pinnedHere} of {pins.max} pinned</span>{/if}
        {#if can.deploy(o.id) && !fromPeer && !repo}
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askPin(null)}><Icon name="pin" class="size-3.5" />Pinned backup</button>
        {/if}
        {#if can.deploy(o.id)}
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={list} disabled={listing}><Icon name="rotate" class="size-3.5 {listing ? 'animate-spin' : ''}" />Refresh</button>
        {/if}
      </div>
      {#if fromPeer}
        <p class="flex items-center gap-2 border-b border-line bg-info/[.06] px-5 py-2.5 text-[12.5px] text-info"><Icon name="layers" class="size-3.5" />Restoring one of these copies data from {peerLabel(from)} into {o.name}.</p>
      {/if}
      {#each (!fromPeer && pins?.pending) || [] as q (q.job)}
        <p class="flex items-center gap-2 border-b border-line bg-info/[.06] px-5 py-2.5 text-[12.5px] text-info"><Icon name="rotate" class="size-3.5 animate-spin" />A pinned backup started by {q.by} {since(q.at)} is running; its snapshots are pinned when it ends{q.note ? `: ${q.note}` : '.'}</p>
      {/each}
      {#if !fromPeer && pins?.error}
        <p class="flex items-center gap-2 border-b border-line bg-warn/[.08] px-5 py-2.5 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />{pins.error}</p>
      {/if}
      {#if !can.deploy(o.id)}
        <p class="px-5 py-6 text-[13px] text-faint">Only deployers and admins can list snapshots.</p>
      {:else if listErr}
        <ErrorState error={listErr} retry={list} what="the snapshots" compact class="m-3" />
      {:else if snaps === null}
        <p class="flex items-center gap-2 px-5 py-6 text-[13px] text-faint"><Icon name="rotate" class="size-3.5 animate-spin" />Asking the backup repository…</p>
      {:else}
        <ol class="relative divide-y divide-line">
          {#each [...snaps].sort((a, b) => new Date(b.time) - new Date(a.time)) as s (s.id)}{@const newest = s.id === latestId}
            <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3">
              <span class="relative flex size-2.5 shrink-0 rounded-full {newest ? 'bg-ok' : 'bg-line-strong'}" aria-hidden="true"></span>
              <span class="row-text">
                <span class="block text-[13.5px] font-medium">{when(s.time)}{#if newest}<span class="ml-2 rounded-md bg-ok/10 px-1.5 py-0.5 text-[11px] font-semibold text-ok">latest</span>{/if}</span>
                <span class="block text-[12px] text-faint"><span class="mono">{s.short_id}</span> · {since(s.time)}{#if o.showNode}{' '}· node <span class="mono">{s.node || 'unknown'}</span>{/if}</span>
                {#if s.pin}<span class="mt-1 block text-[12px] text-muted">{#if s.pin.note}<span class="text-ink">{s.pin.note}</span> · {/if}pinned by {s.pin.by} {since(s.pin.at)}</span>{/if}
              </span>
              {#if s.pinned || s.pin}<span class="chip text-accent" title="Pinned: the retention policy keeps this snapshot"><Icon name="pin" class="size-3" />pinned</span>{/if}
              {#if s.pre_restore}<span class="chip text-info" title="What a restore replaced, backed up just before it">pre-restore</span>{/if}
              {#if s.service}<span class="chip" title="The volumes of this service"><Icon name="layers" class="size-3" />{s.service}</span>{/if}
              {#if !fromPeer && (s.pinned || s.pin)}
                {#if can.deploy(o.id)}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askPin(s)} title="Change the note">Note</button>{/if}
                {#if can.admin(o.id)}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={unpinning === s.id} onclick={() => unpin(s)}>{unpinning === s.id ? 'Unpinning…' : 'Unpin'}</button>{/if}
              {:else if !fromPeer && can.deploy(o.id) && !s.pre_restore}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => askPin(s)}><Icon name="pin" class="size-3.5" />Pin</button>
              {/if}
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
        {#if byTable && !pick.service}
          <label class="flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={only} />
            <span>Only these tables <span class="block text-[12px] text-faint">Restore chosen tables and leave the rest of the database as it is.</span></span></label>
        {/if}
        {#if only}
          <div class="grid gap-2 rounded-xl border border-line p-3">
            <div class="empty:hidden"><DatabasePicker id={o.id} kind={o.engine} field="rs-db" bind:value={database} label /></div>
            {#if tablesBusy}
              <p class="flex items-center gap-2 text-[13px] text-faint"><Icon name="rotate" class="size-3.5 animate-spin" />Reading the tables in this backup…</p>
            {:else if tablesErr}
              <ErrorState error={tablesErr} retry={loadTables} what="the tables in this backup" compact />
            {:else if tables}
              <div class="flex items-center gap-2">
                <label class="sr-only" for="rs-tq">Filter tables</label>
                <input id="rs-tq" class="input h-8 flex-1 text-[13px]" placeholder="Filter {tables.length} tables" bind:value={tableQ} autocomplete="off" />
                <span class="text-[12px] text-faint">{chosen.length} chosen</span>
              </div>
              <ul class="max-h-48 overflow-auto rounded-lg border border-line" aria-label="Tables in the backup">
                {#each shownTables as t (t)}
                  <li><label class="flex items-center gap-2 px-3 py-1.5 text-[13px] hover:bg-surface-2"><input type="checkbox" checked={chosen.includes(t)} onchange={() => toggleTable(t)} /><span class="mono">{t}</span></label></li>
                {:else}
                  <li class="px-3 py-3 text-[12.5px] text-faint">{tables.length ? 'No table matches.' : 'The backup holds no tables.'}</li>
                {/each}
              </ul>
              <fieldset class="grid gap-1.5 text-[13px]">
                <legend class="mb-1 font-medium">Restore them</legend>
                <label class="flex items-start gap-2"><input type="radio" class="mt-0.5" bind:group={target} value="rename" />
                  <span>Next to the live tables <span class="block text-[12px] text-faint">As <span class="mono">{chosen[0] ?? 'table'}_{stampHint}</span>: copy back what you need. Columns and rows only.</span></span></label>
                <label class="flex items-start gap-2"><input type="radio" class="mt-0.5" bind:group={target} value="original" />
                  <span>Under their own names <span class="block text-[12px] text-faint">{fromPeer ? 'Into this database. ' : ''}Refused if a table exists, unless its rows are replaced.</span></span></label>
                {#if target === 'original'}
                  <label class="ml-6 flex items-start gap-2"><input type="checkbox" class="mt-0.5" bind:checked={replace} />
                    <span>Replace the rows of existing tables <span class="block text-[12px] text-faint">The live tables are backed up first (a pre-restore snapshot); their structure stays, foreign keys are not checked while the rows are loaded.</span></span></label>
                {/if}
              </fieldset>
            {/if}
          </div>
        {/if}
        <p class="flex gap-2 rounded-xl border border-warn/40 bg-warn/[.08] p-3 text-[13px] leading-relaxed"><Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" /><span>{only ? (target === 'original' && replace ? 'The rows of the chosen tables are replaced by the ones in the backup, in one transaction. Other tables are not touched.' : 'The chosen tables are created from the backup; nothing that exists is changed.') : o.warn}</span></p>
        {#if o.kind === 'addons' && !only}
          <label class="flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={keepNow} />
            <span>Back up the current data first <span class="block text-[12px] text-faint">{keepNow ? 'Shows up here as a pre-restore snapshot: restoring it undoes this.' : 'What was written since the last backup is lost.'}</span></span></label>
        {/if}
        {#if o.kind === 'addons' && !pick.service && !only && hasMasking}
          <label class="flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={mask} />
            <span>Mask the data after the restore <span class="block text-[12px] text-faint">Runs the masking rules of {from === o.id ? 'this database' : peerLabel(from)} on the restored copy.</span></span></label>
        {/if}
        <label class="text-[13px] text-muted" for="rs-confirm">To confirm, type <b class="mono text-ink">{o.name}</b></label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="rs-confirm" class="input mono -mt-2" bind:value={typed} autocomplete="off" autofocus />
      </div>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={restore} disabled={busy || typed !== o.name || (only && !chosen.length)}>{busy ? 'Starting…' : only ? `Restore ${plural(chosen.length, 'table')}` : 'Restore now'}</button>
  {/snippet}
</Modal>

<Modal bind:open={pinOpen} title={pinPick ? `Pin snapshot ${pinPick.short_id}?` : `Pinned backup of ${o.name}`}>
  {#snippet children()}
    <div class="grid gap-3 text-ink">
      <p class="text-[13px] text-muted">{pinPick ? `The snapshot of ${when(pinPick.time)}${repo === 'copy' ? ' in the second repository' : ''} is kept by the retention policy until someone unpins it.` : `A backup runs now; when it ends, its snapshots${o.backup?.copy ? ' (in both repositories)' : ''} are pinned and kept by the retention policy until someone unpins them.`}</p>
      <label class="text-[13px] font-medium" for="pin-note">Note <span class="font-normal text-faint">(why it is kept)</span></label>
      <!-- svelte-ignore a11y_autofocus -->
      <textarea id="pin-note" class="input min-h-20" maxlength="500" bind:value={pinNote} placeholder="Before the v2 migration; keep until the audit closes" autofocus></textarea>
      {#if pins}<p class="text-[12px] text-faint">{pinnedHere} of {pins.max} pinned snapshots used{(pinPick?.pinned || pinPick?.pin) ? '' : '; this one counts too'}.</p>{/if}
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (pinOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={pin} disabled={pinBusy}>{pinBusy ? 'Pinning…' : pinPick ? (pinPick.pinned || pinPick.pin ? 'Save note' : 'Pin') : 'Back up and pin'}</button>
  {/snippet}
</Modal>
