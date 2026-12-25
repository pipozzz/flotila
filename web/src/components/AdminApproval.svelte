<script>
  // The two-person rule (admin): chosen dangerous admin actions wait for a
  // second admin, who approves (the request then runs as them) or rejects;
  // who asked may withdraw. Admin accounts and this setting are always
  // covered while it is on. Turning it on needs two enabled admins.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { session } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  let view = $state(null)
  let error = $state(null)
  let enabled = $state(false)
  let actions = $state([])
  let saving = $state(false)
  let requests = $state([])
  let busy = $state('')

  function show(v) {
    view = v; enabled = v.enabled; actions = [...(v.actions ?? [])]
  }
  const load = () => Promise.all([api.adminApproval(), api.adminApprovals()])
    .then(([v, l]) => { show(v); requests = l ?? []; error = null })
    .catch((e) => { error = e })
  load()

  const pending = $derived(requests.filter((a) => a.status === 'pending'))
  const decided = $derived(requests.filter((a) => a.status !== 'pending').slice(0, 5))
  const changed = $derived(view && (enabled !== view.enabled || (enabled && JSON.stringify([...actions].sort()) !== JSON.stringify([...(view.actions ?? [])].sort()))))
  const tooFew = $derived(view && enabled && !view.enabled && view.admins < 2)
  const me = $derived(session.me?.name)
  const date = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const statusTone = { approved: 'text-ok', failed: 'text-bad', rejected: 'text-muted', expired: 'text-faint' }

  function toggle(name, on) {
    actions = on ? [...new Set([...actions, name])] : actions.filter((a) => a !== name)
  }

  async function save(e) {
    e.preventDefault()
    if (tooFew) return
    saving = true
    try {
      show(await api.putAdminApproval({ enabled, actions }))
      toast(enabled ? 'Two-person rule saved' : 'Two-person rule off')
      onchange()
    } catch (x) {
      toast(x.message, x.held ? 'ok' : 'bad', x.held ? 8000 : undefined)
      if (x.held) load()
    } finally { saving = false }
  }

  async function decide(a, approve) {
    busy = a.id
    try {
      if (approve) {
        await api.approveAdminApproval(a.id)
        toast(`Approved: ${a.summary}`)
      } else {
        await api.rejectAdminApproval(a.id)
        toast(a.requested_by === me ? 'Withdrawn' : 'Rejected')
      }
      onchange()
    } catch (x) { toast(x.message, 'bad', 8000) } finally { busy = ''; load() }
  }
</script>

<section class="mt-10" aria-labelledby="h-admin-approval">
  <h2 id="h-admin-approval" class="text-[18px] font-semibold tracking-tight">Two-person rule</h2>
  <p class="mt-1 text-[13px] text-muted">Dangerous admin actions wait for a second admin, who approves or rejects them. The root token is break glass and never waits.</p>
  {#if error}<ErrorState {error} retry={load} what="the two-person rule" compact class="mt-4" />
  {:else if !view}<Skeleton rows={1} h="h-10" class="mt-4" />
  {:else}
  {#if view.suspended}
    <p class="mt-4 rounded-md border border-warn/40 bg-warn/10 px-4 py-2.5 text-[13px] text-warn" role="status">Suspended: fewer than two enabled admins, so nothing waits. Add another admin to bring it back.</p>
  {/if}
  <form class="card mt-4 grid gap-4 px-5 py-4" onsubmit={save} novalidate>
    <label class="flex items-center gap-2.5 text-[13.5px] font-medium">
      <input type="checkbox" class="size-4" bind:checked={enabled} /> Require a second admin
    </label>
    {#if enabled}
      <fieldset class="grid gap-2.5">
        <legend class="text-[13px] font-medium">Actions that wait</legend>
        {#each view.available as a (a.name)}
          <label class="flex items-start gap-2.5 text-[13px]">
            <input type="checkbox" class="mt-0.5 size-4" checked={a.always || actions.includes(a.name)} disabled={a.always}
              onchange={(e) => toggle(a.name, e.currentTarget.checked)} />
            <span>{a.title}{#if a.always}<span class="block text-[12px] text-faint">Always, while the rule is on.</span>{/if}</span>
          </label>
        {/each}
      </fieldset>
      {#if tooFew}<p class="text-[12.5px] text-bad">Needs at least two enabled admins (there {view.admins === 1 ? 'is 1' : `are ${view.admins}`}).</p>{/if}
      {#if view.enabled}<p class="text-[12px] text-faint">Changing or turning off this rule waits for another admin too.</p>{/if}
    {/if}
    <div>
      <button class="btn-primary h-9" disabled={saving || !changed || tooFew}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  </form>

  <h3 class="mt-6 text-[14px] font-medium">Waiting for a second admin</h3>
  {#if pending.length}
    <ul class="card mt-3 divide-y divide-line overflow-hidden">
      {#each pending as a (a.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-2 px-5 py-3 text-[13px]">
          <div class="min-w-0 flex-1">
            <div class="font-medium">{a.summary}</div>
            <div class="text-[12px] text-faint">asked by {a.requested_by} {ago(a.requested)} · expires {date(a.expires)} · <span class="mono">{a.id}</span></div>
          </div>
          {#if a.requested_by === me}
            <button class="btn-outline h-8" disabled={busy === a.id} onclick={() => decide(a, false)}>Withdraw</button>
          {:else}
            <button class="btn-outline h-8" disabled={busy === a.id} onclick={() => decide(a, false)}>Reject</button>
            <button class="btn-primary h-8" disabled={busy === a.id} onclick={() => decide(a, true)}>{busy === a.id ? 'Running…' : 'Approve'}</button>
          {/if}
        </li>
      {/each}
    </ul>
  {:else}
    <p class="mt-2 text-[13px] text-faint">Nothing waits.</p>
  {/if}
  {#if decided.length}
    <h3 class="mt-6 text-[14px] font-medium">Recently decided</h3>
    <ul class="card mt-3 divide-y divide-line overflow-hidden">
      {#each decided as a (a.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
          <span class="min-w-0 flex-1">{a.summary}<span class="block text-[12px] text-faint">asked by {a.requested_by}{a.decided_by ? `, ${a.status} by ${a.decided_by}` : ''} {ago(a.decided)}{a.error ? `: ${a.error}` : ''}</span></span>
          <span class="chip !text-[11px] {statusTone[a.status] ?? ''}">{a.status}</span>
        </li>
      {/each}
    </ul>
  {/if}
  {/if}
</section>
