<script>
  import DeployDiff from '../components/DeployDiff.svelte'
  import CommentThread from '../components/CommentThread.svelte'
  // Changes waiting in protected environments (deploy approvals): approve
  // (applies the change as it was asked for), reject, or withdraw your own.
  import { onDestroy } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { session, can, refresh } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { approvals as shared, loadApprovals } from '../lib/approvals.svelte.js'

  let list = $state(null)
  let error = $state(null)
  let busy = $state('')
  let comments = $state({})
  let talk = $state({}) // approval ID → its comment thread is open

  async function load() {
    try { list = await api.approvals(); error = null } catch (e) { error = e }
  }
  load()
  const timer = setInterval(() => { if (!document.hidden) load() }, 15000)
  onDestroy(() => clearInterval(timer))

  const pending = $derived((list ?? []).filter((a) => a.status === 'pending'))
  const decided = $derived((list ?? []).filter((a) => a.status !== 'pending'))
  const mine = (a) => a.requested_by === session.me?.name
  const mayDecide = (a) => !mine(a) && (can.admin(a.project) || (a.approvers && (session.me?.teams ?? []).includes(a.approvers)))
  // Required approvals (two-person rule): who approved so far, what is missing.
  const votes = (a) => a.approvals ?? []
  const approvedByMe = (a) => votes(a).some((v) => v.user === session.me?.name)
  const required = (a) => Math.max(1, a.required ?? 1)

  async function decide(a, how) {
    busy = a.id
    try {
      const comment = comments[a.id]?.trim() || undefined
      if (how === 'approve') {
        const r = await api.approve(a.id, comment, a.stale)
        if (r?.status === 'partially approved') toast(`Approved ${r.approvals} of ${r.required}: ${r.missing === 1 ? 'one more approval' : `${r.missing} more approvals`} needed`)
        else {
          toast(`Approved and applied: ${a.summary}`)
          refresh()
        }
      } else {
        await api.rejectApproval(a.id, comment)
        toast(mine(a) ? `Withdrawn: ${a.summary}` : `Rejected: ${a.summary}`)
      }
    } catch (e) {
      // Stale meanwhile: the reload shows it, approving again needs a second look.
      toast(e.body?.stale ? `${e.message}.` : e.message, 'bad', 6000)
    } finally {
      busy = ''
      await load()
      loadApprovals()
    }
  }

  const tone = { approved: 'text-ok bg-ok/10', failed: 'text-bad bg-bad/10', rejected: 'text-warn bg-warn/10', expired: 'text-muted bg-surface-2' }
  const kindIcon = { app: 'box', database: 'database', rollout: 'rollout', release: 'rocket', build: 'hammer', env_group: 'key' }
  const targetHref = (a) => (a.kind === 'database' ? href.db(a.target) : ['app', 'release', 'build'].includes(a.kind) && a.action !== 'create' ? href.app(a.target) : null)
  const fullTime = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  $effect(() => { if (list) shared.pending = pending.length })
  // What a waiting app change or pushed build would change (loaded on demand).
  let diffs = $state({})
  async function toggleDiff(a) {
    if (diffs[a.id]) { delete diffs[a.id]; return }
    diffs[a.id] = { loading: true }
    try { diffs[a.id] = await api.approvalDiff(a.id) } catch (e) { diffs[a.id] = { error: e.message } }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Approvals</span>
  </nav>
  <div class="mt-3">
    <h1 class="inline text-[26px] font-semibold tracking-tight">Approvals</h1>
    <HelpLink class="ml-1" key="page.approvals" />
  </div>
  <p class="mt-1 max-w-3xl text-[13.5px] text-muted">
    Changes deployers asked for in protected environments. Approving one applies it exactly as it was asked for; a pending change expires after 7 days.
    Project admins (and the environment's approvers team) decide; nobody approves their own change. An environment can require two or three approvals from different people:
    the last one applies the change, any rejection ends it.
    {#if can.admin()}Protect an environment in the project's settings.{/if}
  </p>

  {#if error && list}<ErrorState {error} retry={load} what="the approvals" compact class="mt-4" />{/if}

  {#if error && !list}<ErrorState {error} retry={load} what="the approvals" class="mt-6" />{:else}
  <h2 class="label mt-6">Waiting {#if pending.length}<span class="chip ml-1 !text-[10.5px]">{pending.length}</span>{/if}</h2>
  <ul class="card mt-2 divide-y divide-line overflow-hidden" aria-busy={list === null}>
    {#if list === null}
      {#each [1, 2] as i (i)}<li class="h-20 animate-pulse"></li>{/each}
    {:else}
      {#each pending as a (a.id)}
        <li class="px-4 py-3.5">
          <div class="flex flex-wrap items-start gap-3">
            <span class="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-info/10 text-info"><Icon name={kindIcon[a.kind] ?? 'settings'} class="size-4" /></span>
            <div class="min-w-0 flex-1">
              <p class="text-[14px] font-medium">
                {#if targetHref(a)}<a class="hover:text-accent" href={targetHref(a)}>{a.summary}</a>{:else}{a.summary}{/if}
              </p>
              <p class="mt-0.5 text-[12.5px] text-muted">
                <span class="mono">{a.project}/{a.environment}</span> · asked by <span class="text-ink">{a.requested_by}</span>
                <time datetime={a.requested} title={fullTime(a.requested)}>{ago(a.requested)}</time>
                {#if a.expires} · expires <time datetime={a.expires} title={fullTime(a.expires)}>{new Date(a.expires).toLocaleDateString('en', { month: 'short', day: 'numeric' })}</time>{/if}
                {#if a.approvers} · approvers: admins, team <span class="mono">{a.approvers}</span>{/if}
              </p>
              {#if required(a) > 1}
                <p class="mt-1.5 flex flex-wrap items-center gap-1.5 text-[12.5px]" aria-label="Approvals {votes(a).length} of {required(a)}">
                  <span class="flex gap-0.5" aria-hidden="true">{#each Array(required(a)) as _, i (i)}<span class="h-1.5 w-4 rounded-full {i < votes(a).length ? 'bg-ok' : 'bg-surface-2 ring-1 ring-line'}"></span>{/each}</span>
                  <span class="font-medium">{votes(a).length} of {required(a)} approvals</span>
                  {#each votes(a) as v (v.user)}
                    <span class="chip !text-[11px]" title={fullTime(v.at) + (v.comment ? ` · “${v.comment}”` : '')}><Icon name="check" class="size-3 text-ok" />{v.user}</span>
                  {/each}
                  {#if a.missing}<span class="text-muted">· {a.missing} more needed{#if approvedByMe(a)}, from someone else{/if}</span>{/if}
                </p>
              {/if}
              {#if a.fields?.length}
                <p class="mt-1.5 flex flex-wrap gap-1">{#each a.fields as f (f)}<span class="chip mono !text-[11px]">{f}</span>{/each}</p>
              {/if}
              {#if (a.kind === 'app' || a.kind === 'build') && a.action !== 'create' && a.action !== 'delete'}
                <button type="button" class="mt-1.5 text-[12.5px] text-accent hover:underline" aria-expanded={!!diffs[a.id]} onclick={() => toggleDiff(a)}>{diffs[a.id] ? 'Hide changes' : 'Show changes'}</button>
                {#if diffs[a.id]?.error}<p class="mt-1 text-[12.5px] text-bad">{diffs[a.id].error}</p>
                {:else if diffs[a.id]?.loading}<p class="mt-1 text-[12.5px] text-faint">Loading…</p>
                {:else if diffs[a.id]}<div class="mt-2"><DeployDiff changes={diffs[a.id].changes ?? []} commits={diffs[a.id].commits} /></div>{/if}
              {/if}
              <button type="button" class="mt-1.5 text-[12.5px] text-accent hover:underline" aria-expanded={!!talk[a.id]} onclick={() => (talk[a.id] = !talk[a.id])}><Icon name="message" class="mr-1 inline size-3" />{talk[a.id] ? 'Hide discussion' : 'Discuss'}</button>
              {#if talk[a.id]}<CommentThread kind="approval" tid={a.id} title="Discussion" class="mt-2" />{/if}
              {#if a.stale}
                <p class="mt-1.5 flex items-start gap-1.5 text-[12.5px] text-warn">
                  <Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />
                  <span>Changed since it was asked for. Approving applies the request as it was and can undo the newer change; check the {a.kind === 'database' ? 'database' : a.kind === 'env_group' ? 'env group' : 'app'} first.</span>
                </p>
              {/if}
            </div>
            {#if mayDecide(a) || mine(a)}
              <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
                <input class="input h-8 w-full text-[12.5px] sm:w-52" placeholder="Comment (optional)" aria-label="Comment on {a.summary}" bind:value={comments[a.id]} maxlength="500" />
                {#if mayDecide(a)}
                  <button type="button" class="btn-primary h-8 max-sm:h-11 max-sm:flex-1" disabled={busy === a.id || approvedByMe(a)} title={approvedByMe(a) ? 'You approved it already: another approver gives the next approval' : undefined} onclick={() => decide(a, 'approve')}><Icon name="check" class="size-3.5" />{approvedByMe(a) ? 'Approved' : a.stale && a.missing <= 1 ? 'Approve anyway' : 'Approve'}</button>
                  <button type="button" class="btn-danger h-8 max-sm:h-11 max-sm:flex-1" disabled={busy === a.id} onclick={() => decide(a, 'reject')}>Reject</button>
                {:else}
                  <button type="button" class="btn-outline h-8 max-sm:h-11 max-sm:flex-1" disabled={busy === a.id} onclick={() => decide(a, 'reject')}>Withdraw</button>
                {/if}
              </div>
            {/if}
          </div>
        </li>
      {:else}
        <li class="flex flex-col items-center gap-2 px-6 py-10 text-center">
          <span class="flex size-11 items-center justify-center rounded-xl bg-surface-2 text-muted"><Icon name="check" class="size-5" /></span>
          <p class="text-[15px] font-medium">Nothing waits for an approval</p>
          <p class="max-w-sm text-[13px] text-muted">When a deployer changes a protected environment, the change shows up here instead of being applied.</p>
          <a class="inline-flex items-center gap-1 text-[13px] text-accent hover:underline" href="https://flotila.dev/guide/approvals" target="_blank" rel="noreferrer">How approvals work<Icon name="external" class="size-3" /></a>
        </li>
      {/each}
    {/if}
  </ul>
  {/if}

  {#if decided.length}
    <h2 class="label mt-8">Decided in the last 30 days</h2>
    <ul class="card mt-2 divide-y divide-line overflow-hidden">
      {#each decided as a (a.id)}
        <li class="flex flex-wrap items-start gap-3 px-4 py-3">
          <span class="mt-0.5 rounded-md px-1.5 py-0.5 text-[11.5px] font-medium {tone[a.status]}">{a.status}</span>
          <div class="min-w-0 flex-1">
            <p class="text-[13.5px]">{a.summary} <span class="mono text-[12px] text-muted">{a.project}/{a.environment}</span></p>
            <p class="mt-0.5 text-[12.5px] text-muted">
              asked by {a.requested_by}{#if a.decided_by}{' '}· {a.status === 'rejected' && a.decided_by === a.requested_by ? 'withdrawn' : a.status} by {(a.status === 'approved' || a.status === 'failed') && votes(a).length > 1 ? votes(a).map((v) => v.user).join(', ') : a.decided_by}{/if}
              {#if a.status === 'rejected' && votes(a).length} · after {votes(a).length} of {required(a)} approvals ({votes(a).map((v) => v.user).join(', ')}){/if}
              {#if a.comment && a.comment !== 'withdrawn'} · “{a.comment}”{/if}
            </p>
            {#if a.error}<p class="mt-0.5 break-words text-[12.5px] text-bad">{a.error}</p>{/if}
            <button type="button" class="mt-1 text-[12px] text-accent hover:underline" aria-expanded={!!talk[a.id]} onclick={() => (talk[a.id] = !talk[a.id])}>{talk[a.id] ? 'Hide discussion' : 'Discussion'}</button>
            {#if talk[a.id]}<CommentThread kind="approval" tid={a.id} title="Discussion" class="mt-2" />{/if}
          </div>
          {#if a.decided}<time class="shrink-0 text-[12px] text-faint" datetime={a.decided} title={fullTime(a.decided)}>{ago(a.decided)}</time>{/if}
        </li>
      {/each}
    </ul>
  {/if}
</div>
