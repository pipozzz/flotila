<script>
  // Cluster → Maintenance (admin): scheduled node maintenance windows. At
  // the start the node is drained (ineligible), at the end (or "End now")
  // eligible again; node_down is muted meanwhile. schedule(node) opens the
  // dialog from the node table.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toLocalInput, fromLocalInput, when } from '../lib/oncall.js'
  import { toast } from '../lib/toast.svelte.js'

  let { nodes = [], windows = $bindable([]), onchange = () => {} } = $props()

  let error = $state('')
  const load = () => api.nodeMaintenance().then((r) => { windows = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })

  const open = $derived(windows.filter((w) => w.status === 'active' || w.status === 'scheduled'))
  const recent = $derived(windows.filter((w) => w.status !== 'active' && w.status !== 'scheduled').sort((a, b) => (b.ended || b.created).localeCompare(a.ended || a.created)).slice(0, 5))
  let showRecent = $state(false)

  const tone = (w) => w.status === 'active' ? 'bg-warn/10 text-warn' : w.status === 'scheduled' ? 'bg-info/10 text-info' : w.status === 'failed' ? 'bg-bad/10 text-bad' : 'bg-surface-2 text-muted'
  const hours = (w) => { const m = Math.round((Date.parse(w.end) - Date.parse(w.start)) / 60000); return m % 60 ? `${m} min` : `${m / 60} h` }

  // ---- the dialog ----
  let dlgOpen = $state(false)
  let node = $state(null)
  let f = $state({ now: true, start: '', duration: '2h', reason: '', deadline: 600, force: false, announce: false })
  let saving = $state(false)
  let formError = $state('')
  const others = $derived(node ? nodes.filter((o) => o.id !== node.id && o.pool === node.pool && o.status === 'ready' && o.eligible && !o.drain).length : 0)
  export function schedule(n) {
    node = n
    f = { now: false, start: toLocalInput(new Date(Date.now() + 3600000).toISOString()), duration: '2h', reason: '', deadline: 600, force: false, announce: false }
    formError = ''
    dlgOpen = true
  }
  async function save(e) {
    e?.preventDefault()
    saving = true
    formError = ''
    try {
      const body = { duration: f.duration, reason: f.reason.trim(), deadline_seconds: +f.deadline, force: f.force, announce: f.announce }
      if (!f.now) body.start = fromLocalInput(f.start)
      const w = await api.addNodeMaintenance(node.id, body)
      dlgOpen = false
      toast(f.now ? `${node.name}: maintenance starts within 30 s` : `${node.name}: maintenance scheduled for ${when(w.start)}`)
      await load()
      onchange()
    } catch (err) { formError = err.message } finally { saving = false }
  }

  let busy = $state('')
  async function act(w, what, fn, msg) {
    busy = w.id + what
    try { await fn(); toast(msg); await load(); onchange() } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-maint">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-maint" class="text-[14px] font-semibold">Maintenance</h2>
    <span class="mr-auto text-[12px] text-faint">Windows drain a node and bring it back; node_down alerts are muted meanwhile. Schedule one from a node's ⋯ menu.</span>
    {#if recent.length}<button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={showRecent} onclick={() => (showRecent = !showRecent)}>{showRecent ? 'Hide' : 'Show'} past windows</button>{/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if open.length || (showRecent && recent.length)}
    <table class="w-full text-left text-[13px]">
      <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
        <tr><th class="px-5 py-2.5 font-medium">Node</th><th class="px-5 py-2.5 font-medium">Window</th><th class="px-5 py-2.5 font-medium">Status</th><th class="px-5 py-2.5 font-medium">Reason</th><th class="px-5 py-2.5"><span class="sr-only">Actions</span></th></tr>
      </thead>
      <tbody class="divide-y divide-line">
        {#each [...open, ...(showRecent ? recent : [])] as w (w.id)}
          <tr class="align-top">
            <td class="mono whitespace-nowrap px-5 py-2.5 font-medium">{w.node_name}</td>
            <td class="whitespace-nowrap px-5 py-2.5">{when(w.start)} → {when(w.end)}<p class="mt-0.5 text-[11.5px] text-faint">{hours(w)} · drain deadline {w.deadline_seconds ? `${Math.round(w.deadline_seconds / 60)} min` : 'none'}{w.force ? ' · forced' : ''}</p></td>
            <td class="px-5 py-2.5">
              <span class="rounded-full px-2 py-0.5 text-[11.5px] font-medium {tone(w)}">{w.status}</span>
              {#if w.waiting}<p class="mt-1 text-[11.5px] text-warn">{w.waiting}</p>{/if}
              {#if w.error}<p class="mt-1 max-w-72 text-[11.5px] {w.status === 'failed' ? 'text-bad' : 'text-warn'}">{w.error}</p>{/if}
              {#if w.status === 'active' && !w.applied}<p class="mt-1 text-[11.5px] text-faint">draining…</p>{/if}
              {#if w.ended}<p class="mt-1 text-[11.5px] text-faint">{w.status === 'cancelled' ? 'cancelled' : 'ended'} {ago(w.ended)}{w.ended_by && w.ended_by !== 'schedule' ? ` by ${w.ended_by}` : ''}</p>{/if}
            </td>
            <td class="max-sm:min-w-52 px-5 py-2.5 text-muted">{w.reason || '—'}<p class="mt-0.5 text-[11.5px] text-faint">by {w.by}</p></td>
            <td class="px-5 py-2.5">
              <div class="flex justify-end gap-1 whitespace-nowrap">
                {#if w.status === 'active'}
                  <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" disabled={!!busy} onclick={() => act(w, 'end', () => api.endNodeMaintenance(w.id), `${w.node_name} is eligible again`)}>End now</button>
                {:else if w.status === 'scheduled'}
                  <button type="button" class="btn-ghost h-8 text-[12.5px] hover:!text-bad" disabled={!!busy} onclick={() => act(w, 'cancel', () => api.deleteNodeMaintenance(w.id), 'Maintenance cancelled')}>Cancel</button>
                {:else}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={!!busy} aria-label="Remove the record" onclick={() => act(w, 'rm', () => api.deleteNodeMaintenance(w.id), 'Removed')}><Icon name="x" class="size-3.5" /></button>
                {/if}
              </div>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {:else if !error}
    <p class="px-5 py-4 text-[13px] text-muted">No maintenance scheduled.</p>
  {/if}
</section>

<Modal bind:open={dlgOpen} title="Maintenance of {node?.name}" wide>
  {#snippet children()}
    <form id="nm-form" class="grid gap-4 text-ink" onsubmit={save}>
      <p class="text-[13px] text-muted">At the start flotila drains the node: its app instances move to other nodes (the edge and other platform services stay) and it takes no new ones. When the window ends it is eligible again. Alerts that the node is down are muted meanwhile.</p>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Start" id="nm-start" hint={f.now ? 'Within 30 seconds.' : 'In your browser’s time.'}>
          <div class="flex items-center gap-2">
            <input id="nm-start" type="datetime-local" class="input min-w-0 flex-1" bind:value={f.start} disabled={f.now} />
            <label class="flex items-center gap-1.5 whitespace-nowrap text-[12.5px]"><input type="checkbox" bind:checked={f.now} />Now</label>
          </div>
        </Field>
        <Field label="Duration" id="nm-dur">
          <select id="nm-dur" class="input" bind:value={f.duration}>
            {#each [['30m', '30 minutes'], ['1h', '1 hour'], ['2h', '2 hours'], ['4h', '4 hours'], ['8h', '8 hours'], ['24h', '1 day'], ['72h', '3 days']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
          </select>
        </Field>
      </div>
      <Field label="Reason" id="nm-reason" optional hint="Shown here and in node_maintenance notifications.">
        <input id="nm-reason" class="input" maxlength="200" bind:value={f.reason} placeholder="kernel update and reboot" />
      </Field>
      <Field label="Stop what is left after" id="nm-deadline">
        <select id="nm-deadline" class="input w-56" bind:value={f.deadline}>
          <option value={600}>10 minutes</option><option value={1800}>30 minutes</option><option value={3600}>1 hour</option><option value={0}>Now (stop everything)</option>
        </select>
      </Field>
      <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={f.announce} /><span>Announce it to every user<span class="block text-[12px] text-muted">A banner on every page from now until the window ends (System → Announcements).</span></span></label>
      {#if node && others === 0}
        <div class="rounded-lg border border-warn/40 bg-warn/5 p-3 text-[13px]">
          <p class="text-warn">No other eligible node in pool <span class="mono">{node.pool}</span>: its apps would have nowhere to run during the window.</p>
          <label class="mt-2 flex items-center gap-2"><input type="checkbox" bind:checked={f.force} />Drain it anyway</label>
        </div>
      {/if}
      {#if node?.server}<p class="text-[13px] text-warn">This node is also a Nomad server: it keeps voting in Raft while drained.</p>{/if}
      {#if formError}<p role="alert" class="text-[13px] text-bad">{formError}</p>{/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (dlgOpen = false)}>Cancel</button>
    <button type="submit" form="nm-form" class="btn-primary" disabled={saving || (others === 0 && !f.force)}>{saving ? 'Saving…' : f.now ? 'Start maintenance' : 'Schedule'}</button>
  {/snippet}
</Modal>
