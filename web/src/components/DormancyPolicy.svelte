<script>
  // The dormant accounts and unused tokens policy (admin): disable
  // accounts without activity and revoke tokens nobody uses, after a
  // warning to the owner. The preview shows what the form's values would
  // act on now, before saving; the last actions below it.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  let saved = $state(null)
  let users = $state('')
  let tokens = $state('')
  let warn = $state('7')
  let managed = $state(false)
  let exemptUsers = $state('')
  let exemptTokens = $state('')
  let saving = $state(false)
  let error = $state(null)
  let preview = $state(null)
  let previewErr = $state('')

  const num = (v) => (v ? String(v) : '')
  const list = (s) => [...new Set(s.split(/[\s,]+/).filter(Boolean))].sort()
  function show(p) {
    saved = p; users = num(p.users_days); tokens = num(p.tokens_days); warn = String(p.warn_days || 7); managed = !!p.include_managed
    exemptUsers = (p.exempt_users ?? []).join(', '); exemptTokens = (p.exempt_tokens ?? []).join(', ')
  }
  const load = () => api.dormancyPolicy().then((p) => { show(p); error = null }).catch((e) => { error = e })
  load()

  const daysErr = (v) => (v !== '' && !(/^\d+$/.test(v) && (+v === 0 || (+v >= 7 && +v <= 3650))) ? 'Blank (off) or 7-3650 days.' : '')
  const usersErr = $derived(daysErr(users))
  const tokensErr = $derived(daysErr(tokens))
  const warnErr = $derived(!/^\d+$/.test(warn) || +warn < 1 || +warn > 90 ? '1-90 days.'
    : [users, tokens].some((v) => v !== '' && +v > 0 && +warn >= +v) ? 'Shorter than the periods above.' : '')
  const invalid = $derived(!!(usersErr || tokensErr || warnErr))
  const body = $derived({
    users_days: users === '' ? 0 : +users, tokens_days: tokens === '' ? 0 : +tokens, warn_days: +warn,
    include_managed: managed, exempt_users: list(exemptUsers), exempt_tokens: list(exemptTokens),
  })
  const changed = $derived(saved && JSON.stringify(body) !== JSON.stringify({
    users_days: saved.users_days, tokens_days: saved.tokens_days, warn_days: saved.warn_days,
    include_managed: !!saved.include_managed, exempt_users: saved.exempt_users ?? [], exempt_tokens: saved.exempt_tokens ?? [],
  }))
  const on = $derived(body.users_days > 0 || body.tokens_days > 0)

  // The preview follows the form (debounced); exempt lists apply once saved.
  let timer
  $effect(() => {
    const q = { users_days: body.users_days, tokens_days: body.tokens_days, warn_days: body.warn_days, include_managed: body.include_managed }
    if (!saved || invalid) return
    clearTimeout(timer)
    timer = setTimeout(() => {
      api.dormancyPreview(q).then((r) => { preview = r.items; previewErr = '' }).catch((e) => { previewErr = e.message })
    }, 300)
    return () => clearTimeout(timer)
  })

  const day = (t) => new Date(t).toLocaleDateString('en', { dateStyle: 'medium' })
  const label = (it) => (it.kind === 'token' ? `${it.user} / ${it.token_name}` : it.user)
  const act = (it) => (it.kind === 'token' ? 'revoke' : 'disable')
  function statusText(it) {
    switch (it.status) {
      case 'warn': return `warn now, ${act(it)} ${day(it.due)}`
      case 'warned': return `warned ${day(it.warned)}, ${act(it)} ${day(it.due)}`
      case 'act': return `${act(it)} on the next run`
      default: return `kept: ${it.reason}`
    }
  }
  const tone = (s) => (s === 'act' ? 'text-bad' : s === 'kept' ? 'text-faint' : 'text-warn')

  async function save(e) {
    e.preventDefault()
    if (invalid) return
    saving = true
    try {
      show(await api.putDormancyPolicy(body))
      toast(on ? 'Dormancy policy saved' : 'Dormancy policy off')
      onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-dormancy">
  <h2 id="h-dormancy" class="text-[18px] font-semibold tracking-tight">Dormant accounts and unused tokens</h2>
  <p class="mt-1 text-[13px] text-muted">Disable accounts nobody signs in with and revoke API tokens nobody uses. The owner is warned first (inbox, email, <code>account_dormant</code>/<code>token_dormant</code> events); the last enabled admin and the root token are never touched.</p>
  {#if error}<ErrorState {error} retry={load} what="the dormancy policy" compact class="mt-4" />
  {:else if !saved}<Skeleton rows={1} h="h-10" class="mt-4" />
  {:else}
  <form class="card mt-4 grid gap-4 px-5 py-4" onsubmit={save} novalidate>
    <div class="grid gap-4 sm:grid-cols-3">
      <div>
        <label class="block text-[13px] font-medium" for="dm-users">Disable accounts idle for</label>
        <div class="mt-1.5 flex items-center gap-2">
          <input id="dm-users" class="input h-9 w-24" inputmode="numeric" placeholder="off" bind:value={users} aria-invalid={!!usersErr} aria-describedby="dm-users-hint" />
          <span class="text-[12.5px] text-muted">days</span>
        </div>
        <p id="dm-users-hint" class="mt-1 text-[12px] {usersErr ? 'text-bad' : 'text-faint'}">{usersErr || 'No sign-in or token use.'}</p>
      </div>
      <div>
        <label class="block text-[13px] font-medium" for="dm-tokens">Revoke tokens unused for</label>
        <div class="mt-1.5 flex items-center gap-2">
          <input id="dm-tokens" class="input h-9 w-24" inputmode="numeric" placeholder="off" bind:value={tokens} aria-invalid={!!tokensErr} aria-describedby="dm-tokens-hint" />
          <span class="text-[12.5px] text-muted">days</span>
        </div>
        <p id="dm-tokens-hint" class="mt-1 text-[12px] {tokensErr ? 'text-bad' : 'text-faint'}">{tokensErr || 'From creation if never used.'}</p>
      </div>
      <div>
        <label class="block text-[13px] font-medium" for="dm-warn">Warn the owner</label>
        <div class="mt-1.5 flex items-center gap-2">
          <input id="dm-warn" class="input h-9 w-24" inputmode="numeric" bind:value={warn} aria-invalid={!!warnErr} aria-describedby="dm-warn-hint" />
          <span class="text-[12.5px] text-muted">days before</span>
        </div>
        <p id="dm-warn-hint" class="mt-1 text-[12px] {warnErr ? 'text-bad' : 'text-faint'}">{warnErr || 'A warning always comes first.'}</p>
      </div>
    </div>
    <label class="flex items-start gap-2.5 text-[13px]">
      <input type="checkbox" class="mt-0.5 size-4" bind:checked={managed} />
      <span>Include accounts managed by single sign-on<span class="block text-[12px] text-faint">SCIM-provisioned or SSO without a password; otherwise the identity provider decides about them.</span></span>
    </label>
    <div class="grid gap-4 sm:grid-cols-2">
      <div>
        <label class="block text-[13px] font-medium" for="dm-exu">Exempt accounts</label>
        <input id="dm-exu" class="input mt-1.5 h-9 w-full" placeholder="breakglass, ci-bot" bind:value={exemptUsers} />
      </div>
      <div>
        <label class="block text-[13px] font-medium" for="dm-ext">Exempt tokens (IDs)</label>
        <input id="dm-ext" class="input mt-1.5 h-9 w-full" placeholder="0a1b2c3d4e" bind:value={exemptTokens} />
      </div>
    </div>
    <div class="flex flex-wrap items-center gap-3">
      <button class="btn-primary h-9" disabled={saving || !changed || invalid}>{saving ? 'Saving…' : 'Save'}</button>
      {#if saved.checked}<span class="text-[12px] text-faint">Last applied {day(saved.checked)}</span>{/if}
    </div>
  </form>

  {#if on}
    <h3 class="mt-6 text-[14px] font-medium">{changed ? 'With these settings' : 'Now'}</h3>
    {#if previewErr}<p class="mt-2 text-[13px] text-bad">{previewErr}</p>
    {:else if preview === null}<Skeleton rows={2} h="h-8" class="mt-3" />
    {:else if preview.length}
      <ul class="card mt-3 divide-y divide-line overflow-hidden">
        {#each preview as it (it.kind + it.user + (it.token ?? ''))}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
            <span class="chip !text-[11px]">{it.kind === 'token' ? 'token' : 'account'}</span>
            <span class="font-medium">{label(it)}</span>
            <span class="text-faint">idle {it.idle_days} days</span>
            <span class="chip ml-auto !text-[11px] {tone(it.status)}">{statusText(it)}</span>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="mt-2 text-[13px] text-faint">No account or token is idle long enough to be warned.</p>
    {/if}
  {/if}

  {#if saved.actions?.length}
    <h3 class="mt-6 text-[14px] font-medium">Recent actions</h3>
    <ul class="card mt-3 divide-y divide-line overflow-hidden">
      {#each saved.actions.slice(0, 10) as a (a.time + a.user + (a.token ?? ''))}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
          <span class="font-medium">{a.kind === 'token' ? `${a.user} / ${a.token_name}` : a.user}</span>
          <span class="text-faint">{a.kind === 'token' ? 'token revoked' : 'account disabled'} after {a.idle_days} days</span>
          <span class="ml-auto text-[12px] text-faint">{day(a.time)}</span>
        </li>
      {/each}
    </ul>
  {/if}
  {/if}
</section>
