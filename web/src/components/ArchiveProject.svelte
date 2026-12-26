<script>
  import { plural } from '../lib/plural.js'
  // Project settings, Danger zone: archive the project (server/archive.go).
  // Not archived: what an archive stops (GET .../archive's preview) and the
  // Archive dialog with a reason and keep_backups. Archived: who, when,
  // each database's state (a final backup still running) and Unarchive.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let view = $state(null)
  let error = $state('')
  async function load() {
    try { view = await api.archive(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })
  // A final backup still running: look again.
  $effect(() => {
    if (!view?.archived?.databases?.some((d) => d.status === 'backing_up')) return
    const t = setTimeout(load, 5000)
    return () => clearTimeout(t)
  })

  const pv = $derived(view?.preview)
  const running = $derived((pv?.apps ?? []).filter((a) => !a.paused))
  const instances = $derived(running.reduce((n, a) => n + a.instances, 0))
  const short = (id) => id.split('--').slice(1).join('/')
  const label = { backing_up: 'final backup running', stopped: 'stopped', running: 'running with its backups' }

  let open = $state(false)
  let reason = $state('')
  let keep = $state(false)
  let typed = $state('')
  let busy = $state(false)
  async function doArchive() {
    busy = true
    try {
      await api.archiveProject(project, { reason: reason.trim(), keep_backups: keep })
      toast(`Project ${project} archived`)
      open = false
      await Promise.all([load(), refresh()])
    } catch (e) { toast(e.message, 'bad', 8000) } finally { busy = false }
  }
  let unOpen = $state(false)
  async function doUnarchive() {
    busy = true
    try {
      const r = await api.unarchiveProject(project)
      const errs = r.unarchived?.errors ?? []
      toast(errs.length ? `Unarchived with ${plural(errs.length, 'problem')}: ${errs.join('; ')}` : `Project ${project} unarchived: databases first, then the apps`, errs.length ? 'bad' : 'ok', errs.length ? 10000 : 4000)
      unOpen = false
      await Promise.all([load(), refresh()])
    } catch (e) { toast(e.message, 'bad', 8000) } finally { busy = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-archive">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="pause" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-archive" class="text-[15px] font-semibold">Archive project</h2>
      <p class="mt-0.5 text-[13px] text-muted">Parks the whole project: every app is paused, the databases stop after a final backup (their volumes and backups stay), previews, pipelines, schedules and GitOps wait, and the project turns read-only. Unarchive starts the databases first, then the apps with their counts.</p>
    </div>
    {#if can.admin(project) && view}
      {#if view.archived}
        <button type="button" class="btn-outline h-9" disabled={busy} onclick={() => (unOpen = true)}><Icon name="play" class="size-3.5" />Unarchive…</button>
      {:else}
        <button type="button" class="btn-outline h-9 text-warn" disabled={busy || !!pv?.blocked?.length} title={pv?.blocked?.join('; ')} onclick={() => { reason = ''; keep = false; typed = ''; open = true }}><Icon name="pause" class="size-3.5" />Archive…</button>
      {/if}
    {/if}
  </div>
  {#if error}<ErrorState {error} retry={() => load()} compact class="mt-3" />{/if}
  {#if !view?.archived && pv?.blocked?.length}
    <ul class="mt-3 list-disc pl-5 text-[13px] text-warn">
      {#each pv.blocked as b}<li>Not now: {b}</li>{/each}
    </ul>
  {/if}
  {#if view?.archived?.phase === 'archiving'}
    <p class="mt-3 text-[13px] text-muted" role="status">Still archiving: pausing apps and stopping databases…</p>
  {/if}
  {#if view?.archived}
    {@const ar = view.archived}
    <div class="mt-4 rounded-lg border border-warn/40 bg-warn/[.05] px-4 py-3 text-[13px]">
      <p><b>Archived {ago(ar.at)}</b>{ar.by ? ` by ${ar.by}` : ''}{ar.reason ? ` · ${ar.reason}` : ''}{ar.keep_backups ? ' · scheduled backups kept' : ''}</p>
      <p class="mt-1 text-muted">{plural(ar.apps?.length ?? 0, 'app')} paused by the archive{Object.keys(ar.cron ?? {}).length ? `, cron suspended in ${plural(Object.keys(ar.cron).length, 'app')} paused before` : ''}.</p>
      {#if ar.databases?.length}
        <ul class="mt-2 grid gap-1">
          {#each ar.databases as d (d.id)}
            <li class="flex flex-wrap items-center gap-2"><Icon name="db" class="size-3.5 text-faint" /><span class="mono">{short(d.id)}</span>
              <span class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold {d.status === 'backing_up' ? 'bg-info/10 text-info' : d.status === 'running' ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}">{label[d.status] ?? d.status}</span>
              {#if d.error}<span class="text-[12px] text-bad">{d.error}</span>{/if}
            </li>
          {/each}
        </ul>
      {/if}
      {#each ar.errors ?? [] as e}<p class="mt-1 text-[12px] text-bad">{e}</p>{/each}
    </div>
  {:else if view?.unarchived}
    <p class="mt-3 text-[12.5px] text-faint">Last archived {ago(view.unarchived.archived_at)}, unarchived {ago(view.unarchived.at)}{view.unarchived.by ? ` by ${view.unarchived.by}` : ''}.</p>
  {/if}
</section>

<Modal bind:open title="Archive project {project}?" wide>
  {#if pv}
    <p>Archiving stops what runs and makes <b class="mono text-ink">{project}</b> read-only:</p>
    <ul class="mt-3 grid gap-1.5 text-[13px]">
      <li class="flex gap-2"><Icon name="pause" class="mt-0.5 size-3.5 shrink-0 text-warn" /><span><b>{plural(running.length, 'app')}</b> paused ({plural(instances, 'instance')}){pv.apps.length > running.length ? `; ${pv.apps.length - running.length} paused already stay paused` : ''}{pv.cron_suspended ? `, ${plural(pv.cron_suspended, 'cron entry', 'cron entries')} suspended` : ''}</span></li>
      {#each pv.databases as d (d.id)}
        <li class="flex gap-2"><Icon name="db" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>Database <span class="mono">{short(d.id)}</span> ({d.kind}) {d.backups ? (keep ? 'keeps running with its scheduled backups' : 'stops after a final backup') : 'stops'}</span></li>
      {/each}
      {#if pv.previews}<li class="flex gap-2"><Icon name="branch" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>No new preview environments</span></li>{/if}
      {#if pv.pipeline}<li class="flex gap-2"><Icon name="rollout" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>The release pipeline waits</span></li>{/if}
      {#if pv.gitops}<li class="flex gap-2"><Icon name="code" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>GitOps applies wait (plans go on)</span></li>{/if}
      {#if pv.env_schedules}<li class="flex gap-2"><Icon name="calendar" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>{plural(pv.env_schedules, 'environment schedule')} skipped</span></li>{/if}
      {#if pv.digest}<li class="flex gap-2"><Icon name="send" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>No digest, idle report or budget alerts</span></li>{/if}
    </ul>
    <p class="mt-3 text-[13px] text-muted">Volumes, backups, env and records stay; costs count only the volumes (and databases kept running).</p>
    <label class="mt-4 grid gap-1 text-[12.5px] text-muted" for="archive-reason">Reason (optional)
      <input id="archive-reason" class="input" maxlength="200" bind:value={reason} placeholder="e.g. client paused the contract" autocomplete="off" />
    </label>
    <label class="mt-3 flex items-center gap-2.5 text-[13px] text-ink">
      <Toggle bind:checked={keep} id="archive-keep" label="Keep scheduled backups" />
      <span>Keep scheduled backups<span class="block text-[12px] text-faint">Databases with backups keep running so the schedule goes on; off, they stop after one final backup.</span></span>
    </label>
    <p class="mt-4 text-[13px]">To confirm, type <b class="mono text-ink">{project}</b>.</p>
    <input class="input mono mt-2" bind:value={typed} aria-label="Type the project name to confirm" autocomplete="off" />
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn h-9 bg-warn px-4 text-white hover:opacity-90" disabled={busy || typed !== project} onclick={doArchive}>{busy ? 'Archiving…' : 'Archive project'}</button>
  {/snippet}
</Modal>

<Modal bind:open={unOpen} title="Unarchive project {project}?">
  <p>The stopped databases start first (their jobs and backups as saved), then the apps the archive paused, with the instance counts they had. Apps paused by hand or by a schedule stay paused. The project can be changed again.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (unOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={doUnarchive}>{busy ? 'Unarchiving…' : 'Unarchive'}</button>
  {/snippet}
</Modal>
