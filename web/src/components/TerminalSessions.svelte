<script>
  // Terminal sessions (admins): every terminal is recorded into the
  // central logs while they run; the list comes from the event log
  // (terminal_session), a recording plays in xterm.js.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import RecordingPlayer from './RecordingPlayer.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'
  import { paged } from '../lib/lists.svelte.js'
  import MoreRows from './MoreRows.svelte'

  const page = paged(10)

  let list = $state(null)
  let set = $state(null)
  let error = $state('')
  let project = $state('')
  let days = $state(30)
  const load = () => Promise.all([api.recordings(project), api.recordingSettings()])
    .then(([l, s]) => { list = l.recordings; set = s; days = s.retention_days; error = '' })
    .catch((e) => (error = e))
  $effect(() => { project; load() })
  const projects = $derived([...new Set((list ?? []).map((r) => r.project).filter(Boolean))].sort())

  let open = $state(false)
  let playing = $state(null)
  let cast = $state('')
  async function play(r) {
    playing = r; cast = ''; open = true
    try { cast = await api.recording(r.id) } catch (e) { toast(e.message, 'bad'); open = false }
  }
  async function download(r) {
    try {
      const text = await api.recording(r.id)
      const a = Object.assign(document.createElement('a'), { href: URL.createObjectURL(new Blob([text], { type: 'application/x-asciicast' })), download: `${r.id}.cast` })
      a.click(); URL.revokeObjectURL(a.href)
    } catch (e) { toast(e.message, 'bad') }
  }
  async function saveDays(e) {
    e.preventDefault()
    try { set = await api.putRecordingSettings({ retention_days: +days }); toast('Retention saved'); load() } catch (err) { toast(err.message, 'bad') }
  }
  const dur = (s) => (s >= 3600 ? `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min` : s >= 60 ? `${Math.floor(s / 60)} min ${s % 60} s` : `${s} s`)
  const short = (id) => id.split('--').slice(2).join('/') || id
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-ts">
  <div class="flex flex-wrap items-start gap-4 border-b border-line p-5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="terminal" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-ts" class="text-[15px] font-semibold">Terminal sessions</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">Every terminal (the app and database terminals, <code class="mono">flotila exec</code>, interactive runs) is recorded, input and output, into the central logs. A project can refuse terminals that cannot be recorded.</p>
      {#if set}
        <p class="mt-1 text-[12px] {set.recording ? 'text-ok' : 'text-warn'}">{set.recording ? 'Recording: on' : `Recording: off. ${set.recording_error ?? ''} Install Central logs on the Components page.`}</p>
      {/if}
    </div>
    {#if set}
      <form class="flex items-end gap-2" onsubmit={saveDays}>
        <label class="text-[12px] text-muted" for="ts-days">Keep (days)<input id="ts-days" class="input mt-1 w-24 mono" type="number" min="1" max="3650" bind:value={days} /></label>
        <button class="btn-ghost h-9 border border-line" disabled={+days === set.retention_days}>Save</button>
      </form>
    {/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if list}
    <div class="flex items-center gap-2 px-5 pt-3 text-[12.5px]">
      <label for="ts-project" class="text-muted">Project</label>
      <select id="ts-project" class="h-8 rounded-lg border border-line bg-surface px-2" bind:value={project}>
        <option value="">All</option>
        {#each projects as p (p)}<option value={p}>{p}</option>{/each}
      </select>
    </div>
    <ul class="mt-2 divide-y divide-line">
      {#each list.slice(0, page.limit) as r (r.id || r.time)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-2.5 text-[13px]">
          <span class="w-28 shrink-0 text-muted" title={new Date(r.time).toLocaleString()}>{ago(r.time)}</span>
          <span class="font-medium">{r.user}</span>
          {#if r.target}<span class="mono">{short(r.target)}</span>{/if}
          {#if r.project}<span class="text-faint">{r.project}</span>{/if}
          <span class="tabular-nums text-muted">{dur(r.duration_s)}</span>
          <span class="min-w-0 flex-1 truncate text-[12px] text-faint" title={r.detail}>{r.detail}</span>
          {#if r.id}
            <button type="button" class="btn-ghost h-7 border border-line text-[12px]" onclick={() => play(r)}><Icon name="play" class="size-3" />Play</button>
            <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => download(r)} aria-label="Download {r.id}.cast"><Icon name="download" class="size-3.5" /></button>
          {:else}
            <span class="text-[12px] text-warn">not recorded</span>
          {/if}
        </li>
      {:else}
        <li class="px-5 py-6 text-center text-[13px] text-muted">No terminal sessions in the last {set?.retention_days ?? 30} days.</li>
      {/each}
    </ul>
    <MoreRows shown={Math.min(page.limit, list.length)} total={list.length} what="sessions" step={10} onmore={page.more} onall={() => page.all(list.length)} />
  {:else if !error}
    <div class="m-5 h-16 animate-pulse rounded-lg bg-surface-2"></div>
  {/if}
</section>

<Modal bind:open title={playing ? `${playing.user} in ${short(playing.target)}` : 'Recording'} xl>
  {#if cast}<RecordingPlayer {cast} />{:else}<div class="h-64 animate-pulse rounded-lg bg-surface-2"></div>{/if}
</Modal>
