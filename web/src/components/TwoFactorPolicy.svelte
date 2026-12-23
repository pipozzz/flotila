<script>
  // The cluster's two-factor policy (admin): require a second factor
  // (authenticator app or passkey) of every user or of roles, with a grace
  // period; who is out of policy. API tokens are not affected.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { users = [], onchange = () => {} } = $props()

  let saved = $state(null)
  let enabled = $state(false)
  let scope = $state('all') // all | admin | deployer (deployers and admins)
  let grace = $state('')
  let exemptSso = $state(false)
  let saving = $state(false)
  let error = $state(null)

  const scopes = [
    { value: 'all', label: 'Everyone' },
    { value: 'deployer', label: 'Deployers and admins' },
    { value: 'admin', label: 'Admins' },
  ]
  const rolesOf = (s) => (s === 'all' ? [] : s === 'admin' ? ['admin'] : ['admin', 'deployer'])
  const scopeOf = (r = []) => (!r.length ? 'all' : r.includes('deployer') ? 'deployer' : r.includes('admin') ? 'admin' : 'all')

  function show(p) {
    saved = p; enabled = p.enabled; scope = scopeOf(p.roles); grace = p.grace_days ? String(p.grace_days) : ''; exemptSso = p.exempt_sso
  }
  const load = () => api.twoFactorPolicy().then((p) => { show(p); error = null }).catch((e) => { error = e })
  load()

  const graceErr = $derived(grace !== '' && !(/^\d+$/.test(grace) && +grace <= 90) ? '0-90 days.' : '')
  const body = $derived({ enabled, roles: rolesOf(scope), grace_days: grace === '' ? 0 : +grace, exempt_sso: exemptSso })
  const changed = $derived(saved && (body.enabled !== saved.enabled || (enabled && (scope !== scopeOf(saved.roles) || body.grace_days !== saved.grace_days || body.exempt_sso !== saved.exempt_sso))))
  const out = $derived(users.filter((u) => ['grace', 'blocked'].includes(u.two_factor_policy?.status)))
  const date = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })

  async function save(e) {
    e.preventDefault()
    if (graceErr) return
    saving = true
    try {
      show(await api.putTwoFactorPolicy(body))
      toast(body.enabled ? 'Two-factor policy saved' : 'Two-factor policy off')
      onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-2fa-policy">
  <h2 id="h-2fa-policy" class="text-[18px] font-semibold tracking-tight">Two-factor policy</h2>
  <p class="mt-1 text-[13px] text-muted">Require an authenticator app or a passkey. After the grace period, a user without one can only set it up. API tokens are not affected.</p>
  {#if error}<ErrorState {error} retry={load} what="the two-factor policy" compact class="mt-4" />
  {:else if !saved}<Skeleton rows={1} h="h-10" class="mt-4" />
  {:else}
  <form class="card mt-4 grid gap-4 px-5 py-4" onsubmit={save} novalidate>
    <label class="flex items-center gap-2.5 text-[13.5px] font-medium">
      <input type="checkbox" class="size-4" bind:checked={enabled} /> Require two-factor sign-in
    </label>
    {#if enabled}
      <div class="grid gap-4 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div>
          <label class="block text-[13px] font-medium" for="tf-scope">Who</label>
          <select id="tf-scope" class="input mt-1.5 h-9 w-full" bind:value={scope}>
            {#each scopes as s (s.value)}<option value={s.value}>{s.label}</option>{/each}
          </select>
          <p class="mt-1 text-[12px] text-faint">By a user's highest role, including roles in projects and through teams.</p>
        </div>
        <div>
          <label class="block text-[13px] font-medium" for="tf-grace">Grace period</label>
          <div class="mt-1.5 flex items-center gap-2">
            <input id="tf-grace" class="input h-9 w-24" inputmode="numeric" placeholder="0" bind:value={grace} aria-invalid={!!graceErr} aria-describedby="tf-grace-hint" />
            <span class="text-[12.5px] text-muted">days</span>
          </div>
          <p id="tf-grace-hint" class="mt-1 text-[12px] {graceErr ? 'text-bad' : 'text-faint'}">{graceErr || 'From when the policy is turned on, or from a new account’s creation.'}</p>
        </div>
      </div>
      <label class="flex items-start gap-2.5 text-[13px]">
        <input type="checkbox" class="mt-0.5 size-4" bind:checked={exemptSso} />
        <span>Exempt single sign-on accounts<span class="block text-[12px] text-faint">Accounts without a password that only sign in through SSO: the identity provider's own MFA applies.</span></span>
      </label>
      {#if saved?.since && saved.enabled}<p class="text-[12px] text-faint">In force since {date(saved.since)}.</p>{/if}
    {/if}
    <div>
      <button class="btn-primary h-9" disabled={saving || !changed || !!graceErr}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  </form>
  {/if}

  {#if saved?.enabled}
    <h3 class="mt-6 text-[14px] font-medium">Out of policy</h3>
    {#if out.length}
      <ul class="card mt-3 divide-y divide-line overflow-hidden">
        {#each out as u (u.name)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
            <span class="font-medium">{u.name}</span><span class="text-faint">{u.role}</span>
            {#if u.two_factor_policy.status === 'blocked'}
              <span class="chip ml-auto !text-[11px] text-bad">limited to setting up 2FA</span>
            {:else}
              <span class="chip ml-auto !text-[11px] text-warn">grace until {date(u.two_factor_policy.deadline)}</span>
            {/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="mt-2 text-[13px] text-faint">Everyone the policy covers has a second factor.</p>
    {/if}
  {/if}
</section>
