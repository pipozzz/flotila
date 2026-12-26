<script>
  // Just-in-time access: ask for a higher role in a project for some hours
  // (the project's access policy), the requests waiting for you, the
  // elevations in force with revoke, and the history.
  import { onDestroy } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { fleet, session, refresh, checkSession } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let list = $state(null)
  let error = $state(null)
  let busy = $state('')
  let notes = $state({})

  async function load() {
    try { list = (await api.access()).requests; error = null } catch (e) { error = e }
  }
  load()
  const timer = setInterval(() => { if (!document.hidden) load() }, 15000)
  onDestroy(() => clearInterval(timer))

  const me = $derived(session.me?.name)
  const waiting = $derived((list ?? []).filter((a) => a.state === 'pending'))
  const active = $derived((list ?? []).filter((a) => a.state === 'approved'))
  const done = $derived((list ?? []).filter((a) => a.state !== 'pending' && a.state !== 'approved'))

  // The request form: projects with an access policy.
  const open = $derived(fleet.projects.filter((p) => p.access))
  let project = $state('')
  let role = $state('admin')
  let hours = $state(1)
  let reason = $state('')
  let breakGlass = $state(false)
  let sending = $state(false)
  const pol = $derived(open.find((p) => p.name === project)?.access)
  $effect(() => { if (!project && open.length) project = open[0].name })
  $effect(() => { if (pol && hours > pol.max_hours) hours = pol.max_hours })
  $effect(() => { if (pol && !pol.break_glass) breakGlass = false })

  async function ask(ev) {
    ev.preventDefault()
    sending = true
    try {
      const r = await api.requestAccess({ project, role, hours: +hours, reason: reason.trim(), break_glass: breakGlass || undefined })
      toast(r.state === 'approved' ? `${role} in ${project} until ${time(r.until)} (break glass, notified)` : `Asked for ${role} in ${project}`)
      reason = ''; breakGlass = false
      if (r.state === 'approved') { checkSession(); refresh() }
    } catch (e) { toast(e.message, 'bad', 6000) } finally { sending = false; load() }
  }

  async function act(a, how) {
    busy = a.id
    try {
      await api.accessAction(a.id, how, notes[a.id]?.trim() || undefined)
      toast({ approve: 'Approved', reject: 'Rejected', revoke: 'Revoked', cancel: 'Cancelled' }[how] + (a.kind === 'session' ? `: ${a.user}, sessions in ${a.target}` : `: ${a.user} as ${a.role} in ${a.project}`))
      if (a.user === me) { checkSession(); refresh() }
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = ''; load() }
  }

  const time = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const tone = { approved: 'text-ok bg-ok/10', rejected: 'text-warn bg-warn/10', revoked: 'text-muted bg-surface-2', cancelled: 'text-muted bg-surface-2', expired: 'text-muted bg-surface-2' }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Access</span>
  </nav>
  <div class="flex items-center gap-1.5 mt-3">
    <h1 class="text-[26px] font-semibold tracking-tight">Just-in-time access</h1>
    <HelpLink key="page.access" />
  </div>
  <p class="mt-1 max-w-3xl text-[13.5px] text-muted">
    Ask for a higher role in a project for a few hours, with a reason. An admin of the project (or its approvers team) approves it, and the role ends by itself.
    Nobody approves their own request; break glass, where a project allows it, is in force at once and notified.
  </p>
  {#if error}<ErrorState {error} retry={load} what="the access requests" compact class="mt-4" />{/if}

  <section class="card mt-6 p-5" aria-labelledby="h-ask">
    <h2 id="h-ask" class="text-[14px] font-semibold">Ask for access</h2>
    {#if !open.length}
      <p class="mt-2 text-[13px] text-muted">No project you can see takes access requests. An admin turns them on in the project's settings (Just-in-time access).</p>
    {:else}
      <form class="mt-3 grid gap-4 sm:grid-cols-4" onsubmit={ask}>
        <label class="block"><span class="label">Project</span>
          <select class="input mt-1.5" bind:value={project}>{#each open as p (p.name)}<option value={p.name}>{p.name}</option>{/each}</select></label>
        <label class="block"><span class="label">Role</span>
          <select class="input mt-1.5" bind:value={role}><option value="deployer">deployer</option><option value="admin">admin</option></select></label>
        <label class="block"><span class="label">Hours</span>
          <input class="input mt-1.5" type="number" min="1" max={pol?.max_hours ?? 8} bind:value={hours} />
          <span class="mt-1 block text-[11.5px] text-faint">at most {pol?.max_hours ?? '…'}</span></label>
        <label class="block sm:col-span-4"><span class="label">Reason</span>
          <input class="input mt-1.5" bind:value={reason} maxlength="500" required placeholder="What you need it for, e.g. rotate the production database" /></label>
        <div class="flex flex-wrap items-center gap-4 sm:col-span-4">
          {#if pol?.break_glass}
            <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={breakGlass} /> Break glass: in force now, without an approval (notified)</label>
          {/if}
          <button type="submit" class="ml-auto {breakGlass ? 'btn-danger' : 'btn-primary'}" disabled={sending || !reason.trim()}><Icon name="key" class="size-3.5" />{breakGlass ? 'Break glass' : 'Ask'}</button>
        </div>
      </form>
    {/if}
  </section>

  <!-- A role, or (kind session) terminals, file copies, proxies and console
       writes in one app or database of a protected environment. -->
  {#snippet asks(a, long)}
    {#if a.kind === 'session'}sessions in <span class="mono">{a.target}</span>{#if long}{' '}for {a.minutes < 60 ? `${a.minutes} min` : `${a.minutes / 60} h`}{/if}
    {:else}as <span class="mono">{a.role}</span> in <span class="mono">{a.project}</span>{#if long}{' '}for {a.hours} h{/if}{/if}
  {/snippet}

  <h2 class="label mt-6">Waiting {#if waiting.length}<span class="chip ml-1 !text-[10.5px]">{waiting.length}</span>{/if}</h2>
  <ul class="card mt-2 divide-y divide-line overflow-hidden" aria-busy={list === null}>
    {#each waiting as a (a.id)}
      <li class="flex flex-wrap items-start gap-3 px-4 py-3.5">
        <div class="min-w-0 flex-1">
          <p class="text-[14px] font-medium"><span class="text-ink">{a.user}</span> {@render asks(a, true)}</p>
          <p class="mt-0.5 text-[13px]">{a.reason}</p>
          <p class="mt-0.5 text-[12px] text-muted">asked <time datetime={a.created} title={time(a.created)}>{ago(a.created)}</time></p>
        </div>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          {#if a.can_decide}
            <input class="input h-8 w-full text-[12.5px] sm:w-48" placeholder="Note (optional)" aria-label="Note for {a.user}" bind:value={notes[a.id]} maxlength="500" />
            <button type="button" class="btn-primary h-8" disabled={busy === a.id} onclick={() => act(a, 'approve')}><Icon name="check" class="size-3.5" />Approve</button>
            <button type="button" class="btn-danger h-8" disabled={busy === a.id} onclick={() => act(a, 'reject')}>Reject</button>
          {:else if a.user === me}
            <button type="button" class="btn-outline h-8" disabled={busy === a.id} onclick={() => act(a, 'cancel')}>Cancel</button>
          {/if}
        </div>
      </li>
    {:else}
      <li class="px-4 py-6 text-center text-[13px] text-faint">{#if list === null}{#if error}Not loaded (above).{:else}<Skeleton kind="lines" rows={2} />{/if}{:else}No request waits. Ask above, or an admin of a project decides requests here.{/if}</li>
    {/each}
  </ul>

  <h2 class="label mt-6">In force</h2>
  <ul class="card mt-2 divide-y divide-line overflow-hidden">
    {#each active as a (a.id)}
      <li class="flex flex-wrap items-center gap-3 px-4 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg {a.break_glass ? 'bg-bad/10 text-bad' : 'bg-ok/10 text-ok'}"><Icon name="key" class="size-4" /></span>
        <div class="min-w-0 flex-1">
          <p class="text-[13.5px] font-medium">{a.user} {@render asks(a, false)}{#if a.break_glass}<span class="chip ml-2 !text-[10.5px] text-bad">break glass</span>{/if}</p>
          <p class="text-[12px] text-muted">until {time(a.until)}{#if !a.break_glass}{' '}· approved by {a.decided_by}{/if} · {a.reason}</p>
        </div>
        {#if a.can_decide || a.user === me}
          <button type="button" class="btn-outline h-8" disabled={busy === a.id} onclick={() => act(a, 'revoke')}>{a.user === me ? 'End now' : 'Revoke'}</button>
        {/if}
      </li>
    {:else}
      <li class="px-4 py-6 text-center text-[13px] text-faint">No elevation in force.</li>
    {/each}
  </ul>

  {#if done.length}
    <h2 class="label mt-6">History (30 days)</h2>
    <ul class="card mt-2 divide-y divide-line overflow-hidden">
      {#each done as a (a.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 text-[12.5px]">
          <span class="rounded-md px-1.5 py-0.5 text-[11px] font-medium {tone[a.state] ?? ''}">{a.state}</span>
          <span>{a.user} {@render asks(a, true)}</span>
          <span class="text-muted">{a.reason}</span>
          <span class="ml-auto text-faint" title={time(a.created)}>{ago(a.created)}{#if a.decided_by && !a.break_glass}{' '}· {a.decided_by}{/if}{#if a.note}: {a.note}{/if}</span>
        </li>
      {/each}
    </ul>
  {/if}
</div>
