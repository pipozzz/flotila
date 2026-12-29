<script>
  import { plural } from '../lib/plural.js'
  // Project settings: the trash. A deleted app or database stays here for
  // the project's trash_days (default 7, 0: deletes are final): stopped,
  // its record, env, files, volumes and backups kept. Restore brings it
  // back (domains and edge ports re-checked), Purge removes it for good.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { ago, dbNoun, isService } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(trash_days, message)
  const project = $derived(p.name)
  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = (await api.trash(project)).items ?? []; error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  let days = $state(7)
  follow(() => p.trash_days ?? 7, (v) => { days = v })
  const changed = $derived(Number(days) !== (p.trash_days ?? 7))
  let saving = $state(false)
  async function saveDays(e) {
    e.preventDefault()
    const n = Number(days)
    if (!(Number.isInteger(n) && n >= 0 && n <= 90)) { toast('Trash: 0-90 days', 'bad'); return }
    saving = true
    try { await save(n, n === 0 ? 'Deletes are final now (no trash)' : `Deleted apps and databases stay ${plural(n, 'day')} in the trash`) }
    catch (x) { toast(x.message, 'bad', 6000) } finally { saving = false }
  }

  let busy = $state('')
  async function restore(e) {
    busy = e.id
    try { await api.restoreTrash(project, e.id); toast(`${e.kind === 'addon' ? (isService(e.addon_kind) ? 'Service' : 'Database') : 'App'} ${e.name} restored`); await Promise.all([load(), refresh()]) }
    catch (x) { toast(x.message, 'bad', 8000) } finally { busy = '' }
  }
  let del = $state(null)
  let delOpen = $state(false)
  let withData = $state(false)
  async function purge() {
    const e = del
    busy = e.id
    try { await api.purgeTrash(project, e.id, withData); toast(`${e.name} purged`); delOpen = false; await load() }
    catch (x) { toast(x.message, 'bad', 8000) } finally { busy = '' }
  }
  const left = (t) => {
    const h = Math.max(0, Math.round((new Date(t) - Date.now()) / 3600e3))
    return h >= 48 ? `${Math.round(h / 24)} days left` : `${h} h left`
  }
  const what = (e) => (e.kind === 'addon' ? `${e.addon_kind ?? 'database'} ${e.version ?? ''}`.trim() : e.image || 'app')
</script>

<section class="card mt-6 p-5" aria-labelledby="h-trash">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-bad/10 text-bad"><Icon name="rotate" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div>
        <h2 id="h-trash" class="inline text-[15px] font-semibold">Trash</h2>
        <HelpLink class="ml-1" key="card.trash" />
      </div>
      <p class="mt-0.5 text-[13px] text-muted">A deleted app or database stays here, stopped, with its env, files, volumes and backups, until it is purged. Restore brings it back as it was; its domains and edge ports must still be free.</p>
    </div>
    <form class="flex items-end gap-2" onsubmit={saveDays} novalidate>
      <label class="grid gap-1 text-[12px] text-muted" for="trash-days">Days kept (0: off)
        <input id="trash-days" type="number" min="0" max="90" class="input h-9 w-24" bind:value={days} disabled={!can.admin(project)} />
      </label>
      {#if can.admin(project)}<button type="submit" class="btn-outline h-9" disabled={saving || !changed}>{saving ? 'Saving…' : 'Save'}</button>{/if}
    </form>
  </div>

  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if list?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as e (e.id)}
        <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <span class="flex size-8 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name={e.kind === 'addon' ? 'db' : 'box'} class="size-4" /></span>
          <div class="min-w-0 flex-1">
            <p class="truncate text-[13.5px]"><span class="mono font-medium">{e.environment}/{e.name}</span> <span class="text-faint">· {what(e)}</span>
              {#if e.status === 'failed'}<span class="ml-1 rounded-md bg-bad/10 px-1.5 py-0.5 text-[11px] font-semibold text-bad" title={e.error}>purge failed</span>{:else if e.status !== 'trashed'}<span class="ml-1 rounded-md bg-warn/10 px-1.5 py-0.5 text-[11px] font-semibold text-warn">{e.status}…</span>{/if}
            </p>
            <p class="text-[12px] text-faint">Deleted {ago(e.deleted)}{e.deleted_by ? ` by ${e.deleted_by}` : ''} · purged {new Date(e.expires).toLocaleDateString()} ({left(e.expires)}){e.purge_data ? ' with its data' : ''}{e.domains?.length ? ` · ${e.domains.join(', ')}` : ''}</p>
          </div>
          {#if can.admin(project)}
            <div class="flex items-center gap-1">
              <button type="button" class="btn-outline h-8 text-[12.5px]" disabled={!!busy} onclick={() => restore(e)} aria-label="Restore {e.name}"><Icon name="rotate" class="size-3.5" />{busy === e.id ? 'Restoring…' : 'Restore'}</button>
              <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={!!busy} onclick={() => { del = e; withData = !!e.purge_data; delOpen = true }} aria-label="Purge {e.name}"><Icon name="x" class="size-3.5" />Purge</button>
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {:else if list}
    <p class="mt-4 text-[13px] text-muted">{(p.trash_days ?? 7) === 0 ? 'The trash is off: deleting an app or database is final.' : 'The trash is empty.'}</p>
  {/if}
</section>

<Modal bind:open={delOpen} title="Purge {del?.name ?? ''}?">
  <p>The {del?.kind === 'addon' ? dbNoun(del?.addon_kind) : 'app'} is removed for good: its record, env, files and link variables. This cannot be undone.</p>
  <label class="mt-3 flex items-start gap-2.5 text-[13px] text-ink">
    <input type="checkbox" bind:checked={withData} class="mt-0.5 size-4 accent-[var(--bad)]" />
    <span>Also delete the data on volumes<span class="block text-[12px] text-faint">Unchecked, the data stays on its node and a new {del?.kind === 'addon' ? dbNoun(del?.addon_kind) : 'app'} with the same name picks it up again.</span></span>
  </label>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn h-9 bg-bad px-4 text-white hover:opacity-90" disabled={!!busy} onclick={purge}>{busy ? 'Purging…' : withData ? 'Purge with data' : 'Purge'}</button>
  {/snippet}
</Modal>
