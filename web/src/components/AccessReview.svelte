<script>
  // Project settings → Deploy safety: the access review. One list of who
  // can touch the project (users and how, teams, API tokens, CI trust
  // rules, deploy hooks, pending invites, elevations in force) with flags
  // to filter on, revoking selected rows through their own routes after one
  // confirmation, a CSV export and a "reviewed" mark with an optional
  // reminder interval (GET/POST/PUT /api/projects/{p}/access-review…).
  import { plural } from '../lib/plural.js'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  const flagInfo = {
    admin: { label: 'Admin', tone: 'text-info', help: 'Admin in the project' },
    unused_90d: { label: 'Unused 90 days', tone: 'text-warn', help: 'Not used for 90 days' },
    never_expires: { label: 'Never expires', tone: 'text-warn', help: 'A token without an expiry, or a deploy hook' },
    no_2fa: { label: 'No 2FA', tone: 'text-bad', help: 'Signs in with a password without TOTP or a passkey' },
    broad: { label: 'Broad', tone: 'text-warn', help: 'A token with neither a project limit nor scopes' },
    disabled: { label: 'Disabled', tone: 'text-faint', help: 'A disabled account, or a token of one' },
    sso_managed: { label: 'SSO', tone: 'text-muted', help: 'Managed by single sign-on or SCIM' },
    expired: { label: 'Expired', tone: 'text-faint', help: 'A token past its expiry' },
  }
  const kindLabel = { user: 'User', team: 'Team', token: 'API token', ci_trust: 'CI trust rule', deploy_hook: 'Deploy hook', invite: 'Invite', elevation: 'Elevation' }

  let rev = $state(null)
  let err = $state(null)
  let flag = $state('')
  let kind = $state('')
  let q = $state('')
  let picked = $state({})
  let every = $state(0)
  let confirmOpen = $state(false)
  let results = $state(null)
  let busy = $state(false)
  let attestOpen = $state(false)
  let note = $state('')

  const keyOf = (r) => `${r.kind}|${r.id}`
  async function load() {
    try {
      rev = await api.accessReview(project)
      every = rev.every_days
      err = null
      const keep = {}
      for (const r of rev.rows) if (picked[keyOf(r)] && r.revoke) keep[keyOf(r)] = true
      picked = keep
    } catch (x) { err = x }
  }
  $effect(() => { void project; rev = null; load() })

  const editable = $derived(can.admin(project))
  const shown = $derived((rev?.rows ?? []).filter((r) => (!flag || r.flags.includes(flag)) && (!kind || r.kind === kind)
    && (!q || [r.name, r.id, r.owner, r.app, ...(r.via ?? [])].some((v) => v && v.toLowerCase().includes(q.toLowerCase())))))
  const selected = $derived((rev?.rows ?? []).filter((r) => picked[keyOf(r)] && r.revoke))
  const selectable = $derived(shown.filter((r) => r.revoke))
  const allPicked = $derived(selectable.length > 0 && selectable.every((r) => picked[keyOf(r)]))
  function toggleAll() {
    const on = !allPicked
    const next = { ...picked }
    for (const r of selectable) next[keyOf(r)] = on
    picked = next
  }
  const flagged = $derived((rev?.rows ?? []).filter((r) => r.flags.length).length)
  const date = (t) => (t ? new Date(t).toLocaleDateString('en', { dateStyle: 'medium' }) : '')

  async function revoke() {
    busy = true
    const out = []
    // One at a time: several bindings of one user or team must not race.
    for (const r of selected) {
      try { await api.accessRevoke(r.revoke); out.push({ key: keyOf(r), r, ok: true }) } catch (x) { out.push({ key: keyOf(r), r, ok: false, error: x.message }) }
    }
    results = out
    busy = false
    const bad = out.filter((x) => !x.ok).length
    toast(bad ? `${bad} of ${out.length} failed` : `${out.length} revoked`, bad ? 'bad' : 'ok')
    await load()
  }
  function openConfirm() { results = null; confirmOpen = true }

  async function attest() {
    busy = true
    try {
      await api.attestAccessReview(project, note.trim())
      toast('Marked as reviewed')
      attestOpen = false
      note = ''
      await load()
    } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  async function saveEvery(e) {
    e.preventDefault()
    const n = Number(every)
    if (!(n === 0 || (Number.isInteger(n) && n >= 7 && n <= 730))) { toast('Remind after 7-730 days, or 0 for off', 'bad'); return }
    try { await api.accessReviewSettings(project, n); toast(n ? `Reminder after ${n} days without a review` : 'Review reminders off'); await load() } catch (x) { toast(x.message, 'bad', 6000) }
  }
  async function exportCSV() {
    try { await api.downloadAccessReview(project) } catch (x) { toast(x.message, 'bad') }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-access-review">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="users" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-access-review" class="text-[15px] font-semibold">Access review</h2>
      <p class="mt-0.5 text-[13px] text-muted">Everyone and everything that can touch this project: users and how they got access, teams, API tokens, CI trust rules, deploy hooks, pending invites and just-in-time elevations, flagged for what a review looks for. Select rows to take their access away (each through its usual route, as you), export the list as CSV and mark the project as reviewed.</p>
    </div>
  </div>

  {#if err}
    <ErrorState error={err} retry={load} what="the access review" compact class="mt-4" />
  {:else if !rev}
    <Skeleton rows={4} h="h-9" cols="" class="mt-4" label="Loading the access review" />
  {:else}
    <div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border border-line px-3 py-2.5 text-[12.5px]">
      <span class={rev.overdue ? 'font-medium text-warn' : 'text-muted'}>
        {#if rev.last_review}Last reviewed {ago(rev.last_review.at)} by <span class="font-medium text-ink">{rev.last_review.by}</span>{#if rev.last_review.note}{' '}<span class="text-faint">({rev.last_review.note})</span>{/if}{:else}Never reviewed{/if}{#if rev.overdue}: review overdue{:else if rev.due_at}; next due {date(rev.due_at)}{/if}
      </span>
      <span class="text-muted">{plural(rev.rows.length, 'entry', 'entries')}, {flagged} flagged</span>
      <span class="ml-auto flex flex-wrap gap-2">
        <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={exportCSV}><Icon name="download" class="size-3.5" />Export CSV</button>
        {#if editable}<button type="button" class="btn-primary h-8 px-3 text-[12.5px]" onclick={() => (attestOpen = true)}><Icon name="stamp" class="size-3.5" />Mark as reviewed</button>{/if}
      </span>
    </div>

    <div class="mt-3 flex flex-wrap items-center gap-1.5" role="group" aria-label="Filter by flag">
      <button type="button" class="chip !text-[12px] {flag === '' ? 'ring-1 ring-accent' : ''}" aria-pressed={flag === ''} onclick={() => (flag = '')}>All {rev.rows.length}</button>
      {#each Object.entries(flagInfo) as [f, info] (f)}
        {#if rev.counts[f]}
          <button type="button" class="chip !text-[12px] {flag === f ? 'ring-1 ring-accent' : ''}" aria-pressed={flag === f} title={info.help} onclick={() => (flag = flag === f ? '' : f)}>
            <span class={info.tone}>{info.label}</span> {rev.counts[f]}
          </button>
        {/if}
      {/each}
    </div>
    <div class="mt-2 flex flex-wrap gap-2">
      <select class="input h-8 w-44 text-[12.5px]" bind:value={kind} aria-label="Filter by kind">
        <option value="">Every kind</option>
        {#each Object.entries(kindLabel) as [k, l] (k)}{#if rev.kinds[k]}<option value={k}>{l} ({rev.kinds[k]})</option>{/if}{/each}
      </select>
      <input class="input h-8 min-w-0 flex-1 text-[12.5px]" type="search" placeholder="Search names, owners, how" bind:value={q} aria-label="Search the access review" />
    </div>

    {#if shown.length === 0}
      <p class="mt-3 text-[12.5px] text-muted">{rev.rows.length ? 'Nothing matches the filters.' : 'Nobody has access to this project but cluster admins.'}</p>
    {:else}
      <div class="mt-3 overflow-x-auto rounded-lg border border-line">
        <table class="w-full text-left text-[12.5px]">
          <thead class="bg-surface-2 text-[11.5px] text-muted">
            <tr>
              <th class="w-8 px-3 py-2"><input type="checkbox" checked={allPicked} disabled={!selectable.length} onchange={toggleAll} aria-label="Select every row that can be revoked" /></th>
              <th class="px-2 py-2 font-medium">Who</th>
              <th class="px-2 py-2 font-medium">Role</th>
              <th class="px-2 py-2 font-medium">How</th>
              <th class="px-2 py-2 font-medium">Last used</th>
              <th class="px-2 py-2 font-medium">Flags</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each shown as r (keyOf(r))}
              <tr class="align-top">
                <td class="px-3 py-2">
                  {#if r.revoke}<input type="checkbox" bind:checked={picked[keyOf(r)]} aria-label="Select {kindLabel[r.kind]} {r.name}" />{/if}
                </td>
                <td class="px-2 py-2">
                  <span class="mono font-medium">{r.name}</span>
                  <span class="block text-[11.5px] text-faint">{kindLabel[r.kind] ?? r.kind}{#if r.owner && r.kind !== 'user'}{` · ${r.kind === 'token' ? 'of' : 'by'} ${r.owner}`}{/if}{#if r.app}{` · ${r.app.replaceAll('--', '/')}`}{/if}</span>
                </td>
                <td class="px-2 py-2"><span class="chip !text-[11px]">{r.role}</span></td>
                <td class="px-2 py-2 text-muted">
                  {r.via.join('; ')}
                  {#if r.scopes?.length}<span class="block text-[11.5px]">scopes {r.scopes.join(', ')}</span>{/if}
                  {#if r.projects?.length && r.kind !== 'user'}<span class="block text-[11.5px]">projects {r.projects.join(', ')}</span>{/if}
                  {#if r.allow_ips?.length}<span class="block text-[11.5px]">from {r.allow_ips.join(', ')}</span>{/if}
                  {#if r.members}<span class="block text-[11.5px]">members {r.members.join(', ') || 'none'}</span>{/if}
                  {#if r.expires}<span class="block text-[11.5px]">{Date.parse(r.expires) > Date.now() ? 'until' : 'expired'} {date(r.expires)}</span>{/if}
                  {#if r.detail}<span class="block text-[11.5px] text-faint">{r.detail}</span>{/if}
                </td>
                <td class="whitespace-nowrap px-2 py-2 text-muted">{r.last_used ? ago(r.last_used) : r.kind === 'user' || r.kind === 'token' || r.kind === 'ci_trust' || r.kind === 'deploy_hook' ? 'never' : ''}</td>
                <td class="px-2 py-2">
                  <span class="flex flex-wrap gap-1">
                    {#each r.flags as f (f)}<span class="chip !text-[11px] {flagInfo[f]?.tone ?? ''}" title={flagInfo[f]?.help}>{flagInfo[f]?.label ?? f}</span>{/each}
                  </span>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}

    {#if selected.length}
      <div role="toolbar" aria-label="Access review actions" class="sticky bottom-4 z-10 mt-3 flex flex-wrap items-center gap-2 rounded-xl border border-line bg-surface px-3 py-2 shadow-pop">
        <span class="mr-1 text-[13px] font-medium">{selected.length} selected</span>
        <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px] text-bad" onclick={openConfirm}><Icon name="x" class="size-3.5" />Revoke…</button>
        <button type="button" class="btn-ghost ml-auto h-8 px-2.5 text-[12.5px]" onclick={() => (picked = {})}>Clear</button>
      </div>
    {/if}

    {#if editable}
      <form class="mt-4 flex flex-wrap items-end gap-3 border-t border-line pt-3" onsubmit={saveEvery} novalidate>
        <label class="grid gap-1 text-[12px] text-muted" for="ar-every">Remind when not reviewed for (days, 0 = off)
          <input id="ar-every" type="number" min="0" max="730" class="input h-9 w-32" bind:value={every} />
        </label>
        <p class="min-w-48 flex-1 text-[12px] text-faint">Sends <code class="mono">access_review_due</code> to the notification channels and adds a line to the digest once a review is overdue.</p>
        <button class="btn-ghost h-9" disabled={Number(every) === rev.every_days}>Save</button>
      </form>
    {/if}
  {/if}
</section>

<Modal bind:open={confirmOpen} wide title={results ? 'Revoked' : `Revoke access: ${selected.length} ${selected.length === 1 ? 'row' : 'rows'}`}>
  {#snippet children()}
    <div class="grid gap-3 text-ink">
      {#if results}
        <ul class="divide-y divide-line rounded-lg border border-line">
          {#each results as x (x.key)}
            <li class="px-3 py-2 text-[12.5px]">
              <span class="mono font-medium">{x.r.name}</span> <span class="text-faint">{kindLabel[x.r.kind]}</span>
              {' '}<span class="font-semibold {x.ok ? 'text-ok' : 'text-bad'}">{x.ok ? 'done' : 'failed'}</span>
              {#if x.error}<span class="block text-bad">{x.error}</span>{/if}
            </li>
          {/each}
        </ul>
      {:else}
        <p class="text-[13px] text-muted">Each row's access is taken away through its usual route, as you, and recorded in the audit log. This cannot be undone here: a revoked token or a deleted hook is gone for good.</p>
        <ul class="divide-y divide-line rounded-lg border border-line">
          {#each selected as r (keyOf(r))}
            <li class="flex flex-wrap items-baseline gap-2 px-3 py-2 text-[12.5px]">
              <span class="font-medium">{r.revoke.label}</span>
              <span class="mono">{r.name}</span>
              <span class="text-faint">{kindLabel[r.kind]}{#if r.owner && r.kind === 'token'}{` of ${r.owner}`}{/if}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>{results ? 'Close' : 'Cancel'}</button>
    {#if !results}<button type="button" class="btn-danger" disabled={busy || !selected.length} onclick={revoke}>{busy ? 'Revoking…' : `Revoke ${selected.length}`}</button>{/if}
  {/snippet}
</Modal>

<Modal bind:open={attestOpen} title="Mark as reviewed">
  {#snippet children()}
    <div class="grid gap-3 text-ink">
      <p class="text-[13px] text-muted">Records that you reviewed this project's access now ({plural(rev?.rows.length ?? 0, 'entry', 'entries')}, {flagged} flagged). The last 20 reviews are kept.</p>
      <label class="grid gap-1 text-[12px] text-muted" for="ar-note">Note (optional)
        <textarea id="ar-note" class="input min-h-20 py-2 text-[13px]" maxlength="1000" bind:value={note} placeholder="What was checked or removed"></textarea>
      </label>
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (attestOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={attest}>{busy ? 'Saving…' : 'Mark as reviewed'}</button>
  {/snippet}
</Modal>
