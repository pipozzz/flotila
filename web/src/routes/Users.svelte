<script>
  // Users (admin): role, project scope, roles in single projects
  // (bindings), password, API tokens, delete; invites and teams below.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import Choice from '../components/form/Choice.svelte'
  import TagInput from '../components/form/TagInput.svelte'
  import Bindings from '../components/form/Bindings.svelte'
  import Teams from '../components/Teams.svelte'
  import Invites from '../components/Invites.svelte'
  import TokenList from '../components/TokenList.svelte'
  import TokenPolicy from '../components/TokenPolicy.svelte'
  import SessionPolicy from '../components/SessionPolicy.svelte'
  import RateLimits from '../components/RateLimits.svelte'
  import TwoFactorPolicy from '../components/TwoFactorPolicy.svelte'
  import DormancyPolicy from '../components/DormancyPolicy.svelte'
  import PasswordPolicy from '../components/PasswordPolicy.svelte'
  import PasswordStrength from '../components/PasswordStrength.svelte'
  import { strength } from '../lib/password.js'
  import Hardening from '../components/Hardening.svelte'
  import Lockdown from '../components/Lockdown.svelte'
  import AdminApproval from '../components/AdminApproval.svelte'
  import Sessions from '../components/Sessions.svelte'
  import SignIns from '../components/SignIns.svelte'
  import SsoProviders from '../components/SsoProviders.svelte'
  import { api } from '../lib/api.js'
  import { session, fleet } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { since } from '../lib/format.js'
  import { roles, segRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { tab = 'people' } = $props()
  let users = $state(null)
  let error = $state(null)
  let q = $state('')
  let tokensOf = $state(null) // username whose tokens are expanded

  let providers = $state([]) // single sign-on providers, for the link fields
  async function load() {
    try { users = await api.users(); error = null } catch (e) { error = e }
  }
  load()
  async function loadProviders() { try { providers = await api.ssoProviders() } catch {} }
  loadProviders()

  const shown = $derived((users ?? []).filter((u) => !q.trim() || u.name.includes(q.trim().toLowerCase())))
  const roleOf = (r) => roles.find((x) => x.value === r) ?? { title: r, icon: 'users' }
  const roleTone = { admin: 'text-accent bg-accent/10', deployer: 'text-info bg-info/10', viewer: 'text-muted bg-surface-2' }

  // ---- add / edit ----
  let edOpen = $state(false)
  let ed = $state(null) // { isNew, name, role, projects, password, self }
  let tried = $state(false)
  let saving = $state(false)
  const userRe = /^[a-z][a-z0-9-]{1,30}$/
  let pwMin = $state(10)
  $effect(() => { if (tab === 'people') api.passwordPolicy().then((p) => (pwMin = p.min_length || 10)).catch(() => {}) })
  const edPw = $derived(strength(ed?.password ?? '', { min: pwMin, personal: [ed?.name, ...Object.values(ed?.sso ?? {})] }))
  const edErr = $derived(!ed ? {} : {
    ...(ed.isNew && !userRe.test(ed.name) ? { name: '2–31 lowercase letters, digits and dashes; starts with a letter.' } : {}),
    ...(ed.isNew && users?.some((u) => u.name === ed.name) ? { name: 'This user already exists.' } : {}),
    ...(ed.password && !edPw.ok ? { password: edPw.reason || `At least ${pwMin} characters.` } : {}),
    ...(bindErr ? { bindings: bindErr } : {}),
  })
  let bindErr = $state('')
  function openNew() {
    ed = { isNew: true, name: '', role: 'deployer', projects: [], password: '', self: false, sso: {}, sso0: {}, bindings: [] }
    tried = false; edOpen = true
  }
  function openEdit(u) {
    ed = { isNew: false, name: u.name, role: u.role, projects: [...(u.projects ?? [])], password: '', self: u.name === session.me.name, hadPassword: u.has_password,
      totp: u.totp, passkeys: u.passkeys ?? 0, sso: { ...(u.sso ?? {}) }, sso0: { ...(u.sso ?? {}) }, bindings: (u.bindings ?? []).map((b) => ({ ...b })), teams: u.teams ?? [],
      disabled: !!u.disabled, disabled0: !!u.disabled, scim: u.scim ?? '' }
    tried = false; edOpen = true
  }
  async function saveUser(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(edErr).length) return
    saving = true
    const body = { projects: ed.role === 'admin' ? [] : ed.projects, bindings: ed.bindings }
    if (!ed.self) body.role = ed.role
    if (ed.password) body.password = ed.password
    // Only changed links; "" unlinks.
    const sso = {}
    for (const k of new Set([...Object.keys(ed.sso), ...Object.keys(ed.sso0)])) {
      const v = (ed.sso[k] ?? '').trim().toLowerCase()
      if (v !== (ed.sso0[k] ?? '')) sso[k] = v
    }
    if (Object.keys(sso).length) body.sso = sso
    if (!ed.isNew && ed.disabled !== ed.disabled0) body.disabled = ed.disabled
    try {
      await api.putUser(ed.name, body)
      toast(ed.isNew ? `Added ${ed.name}` : `Saved ${ed.name}`)
      edOpen = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  const linkNames = $derived(!ed ? [] : [...new Set([...providers.map((p) => p.name), ...Object.keys(ed.sso0)])])
  const provOf = (n) => providers.find((p) => p.name === n)

  let resetting = $state(false)
  async function resetTotp() {
    resetting = true
    try {
      await api.resetTotp(ed.name)
      toast(`Two-factor sign-in of ${ed.name} is off; they were signed out`)
      ed.totp = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { resetting = false }
  }
  async function resetPasskeys() {
    resetting = true
    try {
      await api.resetPasskeys(ed.name)
      toast(`Passkeys of ${ed.name} were removed`)
      ed.passkeys = 0
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { resetting = false }
  }
  const projectNames = $derived(fleet.projects.map((p) => p.name))
  const projectErr = (p) => !segRe.test(p) ? 'Not a valid project name.' : ''

  // ---- delete ----
  let delOpen = $state(false)
  let del = $state(null)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try {
      await api.deleteUser(del.name)
      toast(`Deleted ${del.name}`)
      if (tokensOf === del.name) tokensOf = null
      delOpen = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Users</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="row-text">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">Users</h1>
        <HelpLink class="ml-1" key="page.users" />
      </div>
      <p class="mt-1 text-[13.5px] text-muted">{tab === 'security' ? 'Rules for signing in, sessions and tokens, and the emergency switches.' : 'Who can sign in, what they may do, and which projects they see.'}</p>
    </div>
    {#if tab === 'people' && (users?.length ?? 0) > 5}
      <label class="relative">
        <span class="sr-only">Filter users</span>
        <Icon name="search" class="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-faint" />
        <input class="input h-9 w-48 pl-8" placeholder="Filter…" bind:value={q} />
      </label>
    {/if}
    {#if tab === 'people'}<button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />Add user</button>{/if}
  </div>

  {#if error && users}<ErrorState {error} retry={load} what="the users" compact class="mt-4" />{/if}

  <nav aria-label="Users sections" class="mt-5 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none]">
    {#each [['people', 'People', href.users()], ['security', 'Security', href.users('security')]] as [k, label, to] (k)}
      <a href={to} aria-current={tab === k ? 'page' : undefined} class="-mb-px border-b-2 px-3 py-2 text-[13.5px] font-medium {tab === k ? 'border-accent text-ink' : 'border-transparent text-muted hover:text-ink'}">{label}</a>
    {/each}
  </nav>

  {#if tab === 'people'}
  {#if error && !users}<ErrorState {error} retry={load} what="the users" class="mt-6" />{:else}
  <ul class="card mt-6 divide-y divide-line overflow-hidden" aria-busy={users === null}>
    {#if users === null}
      {#each [1, 2, 3] as i (i)}<li class="flex items-center gap-3 px-5 py-4"><span class="size-9 animate-pulse rounded-full bg-surface-2"></span><span class="h-3 w-40 animate-pulse rounded bg-surface-2"></span></li>{/each}
    {:else}
      {#each shown as u (u.name)}
        {@const r = roleOf(u.role)}
        {@const self = u.name === session.me.name}
        <li>
          <div class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5 md:grid md:grid-cols-[2.25rem_minmax(0,1fr)_7.5rem_minmax(0,11rem)_auto]">
            <span class="flex size-9 shrink-0 items-center justify-center rounded-full bg-gradient-to-br from-accent/80 to-info/80 text-[14px] font-semibold text-accent-ink">{u.name[0]?.toUpperCase()}</span>
            <div class="min-w-0 flex-1 basis-48 md:basis-auto">
              <p class="flex items-center gap-2 text-[14px] font-medium {u.disabled ? 'text-faint line-through' : ''}">{u.name}{#if self}<span class="chip !text-[10.5px] no-underline">you</span>{/if}
                {#if u.disabled}<span class="chip !text-[10.5px] text-bad">disabled</span>{/if}
                {#if u.scim}<span class="chip !text-[10.5px]" title="Managed by SCIM from {provOf(u.scim)?.title || u.scim}">SCIM</span>{/if}
                {#if u.two_factor_policy?.status === 'blocked'}<span class="chip !text-[10.5px] text-bad" title="The two-factor policy limits their sessions to setting up a second factor">2FA required</span>
                {:else if u.two_factor_policy?.status === 'grace'}<span class="chip !text-[10.5px] text-warn" title="No second factor; the two-factor policy's grace period ends {new Date(u.two_factor_policy.deadline).toLocaleString()}">2FA due {new Date(u.two_factor_policy.deadline).toLocaleDateString('en', { month: 'short', day: 'numeric' })}</span>{/if}
                {#if u.weak_password}<span class="chip !text-[10.5px] text-warn" title="Their last sign-in used a password the password rules refuse; they are asked to change it">weak password</span>{/if}</p>
              <p class="mt-0.5 text-[12px] text-faint">
                {[u.has_password ? (u.totp ? 'Password + 2FA' : 'Password') : Object.keys(u.sso ?? {}).length ? 'Single sign-on' : 'API tokens only',
                  ...Object.entries(u.sso ?? {}).map(([p, v]) => `${provOf(p)?.title || p}: ${v}`),
                  u.passkeys && `${u.passkeys} ${u.passkeys === 1 ? 'passkey' : 'passkeys'}`,
                  `${u.tokens} ${u.tokens === 1 ? 'token' : 'tokens'}`, u.created && `added ${since(u.created)}`].filter(Boolean).join(' · ')}
              </p>
            </div>
            <span class="inline-flex w-fit items-center gap-1.5 rounded-full px-2.5 py-1 text-[12px] font-medium {roleTone[u.role] ?? ''}"><Icon name={r.icon} class="size-3" />{r.title}</span>
            <div class="flex min-w-0 flex-wrap gap-1">
              {#if u.role === 'admin' || !u.projects?.length}
                <span class="text-[12.5px] text-faint">All projects</span>
              {:else}
                {#each u.projects as p (p)}<span class="chip mono !text-[11.5px]">{p}</span>{/each}
              {/if}
              {#each u.bindings ?? [] as b (b.project)}<span class="chip mono !text-[11.5px]" title="{roleOf(b.role).title} in {b.project}">{b.project}<span class="text-faint">: {b.role}</span></span>{/each}
              {#each u.sso_bindings ?? [] as b (b.provider + b.project)}<span class="chip mono !text-[11.5px]" title="{roleOf(b.role).title} in {b.project} from a group mapping of {provOf(b.provider)?.title || b.provider} (follows their groups at each sign-in)"><Icon name="shield" class="size-3" />{b.project}<span class="text-faint">: {b.role}</span></span>{/each}
              {#each u.teams ?? [] as t (t)}<span class="chip !text-[11.5px]" title="Member of team {t}"><Icon name="users" class="size-3" />{t}</span>{/each}
            </div>
            <div class="ml-auto flex items-center gap-1">
              <button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={tokensOf === u.name} onclick={() => (tokensOf = tokensOf === u.name ? null : u.name)}>
                <Icon name="key" class="size-3.5" />Tokens<Icon name="down" class="size-3 transition-transform {tokensOf === u.name ? 'rotate-180' : ''}" />
              </button>
              <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(u)}><Icon name="settings" class="size-3.5" />Edit</button>
              {#if self}
                <span class="size-8" aria-hidden="true"></span>
              {:else}
                <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete {u.name}" title="Delete" onclick={() => { del = u; delOpen = true }}><Icon name="x" class="size-4" /></button>
              {/if}
            </div>
          </div>
          {#if tokensOf === u.name}
            <div class="animate-rise border-t border-line bg-surface-2/50 px-5 py-4">
              <TokenList base="/api/users/{encodeURIComponent(u.name)}/tokens" onchange={load} />
            </div>
          {/if}
        </li>
      {:else}
        <li class="px-5 py-10 text-center">
          {#if users.length}
            <p class="text-[13px] text-faint">No user matches “{q}”.</p>
          {:else}
            <p class="text-[14px] font-medium">No users yet</p>
            <p class="mt-1 text-[13px] text-muted">Until you add one, only the install token can sign in.</p>
            <button type="button" class="btn-primary mt-4" onclick={openNew}><Icon name="plus" class="size-3.5" />Add the first user</button>
          {/if}
        </li>
      {/each}
    {/if}
  </ul>
  {/if}

  <Invites onchange={load} />

  <Teams users={users ?? []} onchange={load} />

  <SsoProviders bind:providers onchange={loadProviders} />
  {:else}
  <TwoFactorPolicy users={users ?? []} onchange={load} />

  <PasswordPolicy users={users ?? []} />

  <SessionPolicy />

  <TokenPolicy onchange={load} />

  <DormancyPolicy onchange={load} />

  <Hardening />

  <AdminApproval onchange={load} />

  <RateLimits />

  <Lockdown />
  {/if}
</div>

<Modal bind:open={edOpen} wide title={ed?.isNew ? 'Add user' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="user-form" class="grid gap-5 text-ink" onsubmit={saveUser} novalidate>
        {#if ed.isNew}
          <Field label="Username" id="u-name" error={tried ? edErr.name : ''} hint="Lowercase letters, digits and dashes.">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="u-name" class="input mono" bind:value={ed.name} placeholder="eva" autocomplete="off" autofocus aria-invalid={tried && !!edErr.name} />
          </Field>
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Role</p>
          <Choice bind:value={ed.role} label="Role" disabled={ed.self} options={roles.map((r) => ({ ...r }))} />
          {#if ed.self}<p class="mt-1.5 text-[12px] text-faint">You cannot change your own role.</p>{/if}
        </div>
        <Field label="Projects" id="u-proj" hint={ed.role === 'admin' ? 'Admins always see every project.' : 'Empty = every project, including ones created later.'}>
          {#if ed.role === 'admin'}
            <p class="rounded-lg border border-dashed border-line px-3 py-2 text-[13px] text-faint">All projects</p>
          {:else}
            <TagInput id="u-proj" bind:values={ed.projects} mono placeholder="shop" validate={projectErr} />
            {@const rest = projectNames.filter((p) => !ed.projects.includes(p))}
            {#if rest.length}
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each rest as p (p)}<button type="button" class="chip mono !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => (ed.projects = [...ed.projects, p])}><Icon name="plus" class="size-3" />{p}</button>{/each}
              </div>
            {/if}
          {/if}
        </Field>
        {#if ed.role !== 'admin'}
          <Field label="Roles in single projects" id="u-bind" optional error={tried ? edErr.bindings : ''}
            hint="A higher role in single projects, e.g. a viewer who deploys in one. Those projects become visible to them.{ed.teams?.length ? ` Their teams (${ed.teams.join(', ')}) add their own.` : ''}">
            <Bindings id="u-bind" bind:values={ed.bindings} bind:error={bindErr} />
          </Field>
        {/if}
        <Field label={ed.isNew ? 'Password' : 'New password'} id="u-pw" optional error={tried ? edErr.password : ''}
          hint={ed.isNew ? 'Empty = API tokens only, e.g. for CI.' : ed.hadPassword ? 'Empty = keep the current one. A new one signs them out everywhere.' : 'This user signs in with tokens only. Set one to allow sign-in.'}>
          <input id="u-pw" class="input" type="password" autocomplete="new-password" bind:value={ed.password} placeholder="{pwMin}+ characters" aria-invalid={tried && !!edErr.password} aria-describedby={ed.password ? 'u-pw-strength' : undefined} />
          {#if ed.password}<PasswordStrength value={ed.password} id="u-pw-strength" min={pwMin} personal={[ed.name, ...Object.values(ed.sso ?? {})]} />{/if}
        </Field>
        {#if linkNames.length}
          <div>
            <p class="text-[13px] font-medium">Single sign-on</p>
            <p class="mt-0.5 text-[12px] text-faint">Who this user is at each provider. Empty = not linked.</p>
            <div class="mt-2 grid gap-2">
              {#each linkNames as n (n)}
                {@const pr = provOf(n)}
                <label class="flex items-center gap-3">
                  <span class="w-28 shrink-0 truncate text-[13px] text-muted">{pr?.title || n}</span>
                  <input class="input mono h-9" bind:value={ed.sso[n]} autocomplete="off" spellcheck="false"
                    placeholder={pr?.kind === 'github' ? 'GitHub login' : 'email at the provider'} />
                </label>
              {/each}
            </div>
          </div>
        {/if}
        {#if !ed.isNew && !ed.self}
          <label class="flex flex-wrap items-center gap-3 rounded-lg border border-line px-3 py-2.5">
            <input type="checkbox" class="size-4 accent-[var(--color-bad)]" bind:checked={ed.disabled} />
            <span class="min-w-0 flex-1 text-[13px]">Disabled<span class="block text-[12px] text-faint">Cannot sign in; sessions and API tokens stop working.{ed.scim ? ` The account is managed by SCIM from ${provOf(ed.scim)?.title || ed.scim}, which may change this again.` : ''}</span></span>
          </label>
        {/if}
        {#if !ed.isNew && ed.totp}
          <div class="flex flex-wrap items-center gap-3 rounded-lg border border-line px-3 py-2.5">
            <Icon name="shield" class="size-4 text-ok" />
            <p class="min-w-0 flex-1 text-[13px]">Two-factor sign-in is on.<span class="block text-[12px] text-faint">Reset it if they lost their phone and recovery codes; they set it up again.</span></p>
            <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" onclick={resetTotp} disabled={resetting}>{resetting ? 'Resetting…' : 'Reset 2FA'}</button>
          </div>
        {/if}
        {#if !ed.isNew && ed.passkeys}
          <div class="flex flex-wrap items-center gap-3 rounded-lg border border-line px-3 py-2.5">
            <Icon name="fingerprint" class="size-4 text-ok" />
            <p class="min-w-0 flex-1 text-[13px]">{ed.passkeys} {ed.passkeys === 1 ? 'passkey' : 'passkeys'}.<span class="block text-[12px] text-faint">Remove them if a device was lost; they add new ones.</span></p>
            <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" onclick={resetPasskeys} disabled={resetting}>Remove passkeys</button>
          </div>
        {/if}
        {#if !ed.isNew}
          <details class="rounded-lg border border-line px-3 py-2.5">
            <summary class="cursor-pointer text-[13px] font-medium">Sessions</summary>
            <div class="mt-3"><Sessions base="/api/users/{encodeURIComponent(ed.name)}/sessions" own={ed.self} /></div>
          </details>
          <details class="rounded-lg border border-line px-3 py-2.5">
            <summary class="cursor-pointer text-[13px] font-medium">Sign-in history</summary>
            <div class="mt-3"><SignIns base="/api/users/{encodeURIComponent(ed.name)}/signins" /></div>
          </details>
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (edOpen = false)}>Cancel</button>
    <button type="submit" form="user-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add user' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  {#snippet children()}Their sessions and API tokens stop working right away. Apps and databases are not affected.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete user'}</button>
  {/snippet}
</Modal>
