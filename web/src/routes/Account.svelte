<script>
  // Own account: who am I, appearance, change password, on-call contact methods,
  // personal notifications, personal API tokens, the API's description.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Field from '../components/form/Field.svelte'
  import TokenList from '../components/TokenList.svelte'
  import ShareLinks from '../components/ShareLinks.svelte'
  import Copy from '../components/Copy.svelte'
  import TwoFactor from '../components/TwoFactor.svelte'
  import Passkeys from '../components/Passkeys.svelte'
  import Sessions from '../components/Sessions.svelte'
  import SignIns from '../components/SignIns.svelte'
  import McpConnect from '../components/McpConnect.svelte'
  import OpenApiDownload from '../components/OpenApiDownload.svelte'
  import Contacts from '../components/Contacts.svelte'
  import OncallCalendar from '../components/OncallCalendar.svelte'
  import SlackLink from '../components/SlackLink.svelte'
  import NotifyPrefs from '../components/NotifyPrefs.svelte'
  import DesktopNotify from '../components/DesktopNotify.svelte'
  import Appearance from '../components/Appearance.svelte'
  import InstallApp from '../components/InstallApp.svelte'
  import PasswordStrength from '../components/PasswordStrength.svelte'
  import { strength } from '../lib/password.js'
  import { api } from '../lib/api.js'
  import { session } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { roles } from '../lib/forms.js'

  const me = $derived(session.me)
  const hasAccount = $derived(me.via === 'session' || me.via === 'token')
  let current = $state('')
  let next = $state('')
  let again = $state('')
  let tried = $state(false)
  let saving = $state(false)
  let pwMin = $state(10)
  // The CLI release this control plane asks for (GET /api/system "cli"), for `flotila upgrade`.
  let cliVersion = $state('')
  api.system().then((v) => { cliVersion = v.cli?.recommended ?? '' }).catch(() => {})
  const cliInstall = 'curl -fsSL https://flotila.dev/cli.sh | sh'
  if (session.me?.via === 'session') api.passwordPolicy().then((p) => { pwMin = p.min_length || 10 }).catch(() => {})
  const nextCheck = $derived(strength(next, { min: pwMin, personal: [me.name] }))
  const errs = $derived({
    current: current ? '' : 'Enter your current password.',
    next: nextCheck.ok ? (next === current ? 'Choose a password other than the current one.' : '') : nextCheck.reason || `At least ${pwMin} characters.`,
    again: !again ? 'Repeat the new password.' : again === next ? '' : 'The passwords do not match.',
  })

  async function save(e) {
    e.preventDefault()
    tried = true
    if (errs.current || errs.next || errs.again) return
    saving = true
    try {
      await api.changePassword(current, next)
      toast('Password changed. Your other sessions were signed out.')
      current = next = again = ''; tried = false
      if (session.me) session.me.weak_password = false
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  const role = $derived(roles.find((r) => r.value === me.role))
</script>

<div class="mx-auto max-w-3xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Account</span>
  </nav>

  <section class="card relative mt-4 overflow-hidden p-6">
    <div class="dotgrid pointer-events-none absolute inset-0 opacity-60"></div>
    <div class="relative flex flex-wrap items-center gap-4">
      <span class="flex size-14 items-center justify-center rounded-2xl bg-gradient-to-br from-accent to-info text-[22px] font-semibold text-accent-ink shadow-pop">{me.name[0]?.toUpperCase()}</span>
      <div class="min-w-0 flex-1">
        <div>
          <h1 class="inline text-[22px] font-semibold tracking-tight">{me.name}</h1>
          <HelpLink class="ml-1" key="page.account" />
        </div>
        <p class="mt-0.5 flex flex-wrap items-center gap-2 text-[13px] text-muted">
          <span class="chip"><Icon name={role?.icon ?? 'users'} class="size-3" />{role?.title ?? me.role}</span>
          {#if me.via === 'root'}<span>Install token: full access, no account</span>
          {:else if me.via === 'token'}<span>Signed in with an API token</span>
          {:else if me.projects?.length}<span>Projects: {me.projects.join(', ')}</span>
          {:else}<span>All projects</span>{/if}
        </p>
      </div>
    </div>
    {#if role}<p class="relative mt-4 text-[13px] text-muted">{role.sub}.</p>{/if}
  </section>

  <Appearance />
  <InstallApp />

  {#if me.via === 'session'}
    {#if me.weak_password}
      <div role="status" class="mt-6 flex items-start gap-3 rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-[13px]">
        <Icon name="alert" class="mt-0.5 size-4 shrink-0 text-warn" />
        <p><span class="font-medium">Your password is easy to guess.</span> It is common, a pattern or made of your name, so the password rules would no longer accept it. <button type="button" class="font-medium text-accent underline-offset-2 hover:underline" onclick={() => document.getElementById('pw-cur')?.focus()}>Choose a new one below</button>.</p>
      </div>
    {/if}
    <form class="card mt-6 p-6" onsubmit={save} novalidate aria-labelledby="h-pw">
      <h2 id="h-pw" class="text-[15px] font-semibold">Change password</h2>
      <p class="mt-1 text-[13px] text-muted">Your other sessions are signed out when you change it.</p>
      <input type="text" autocomplete="username" value={me.name} hidden readonly />
      <div class="mt-5 grid gap-4 sm:grid-cols-3">
        <Field label="Current password" id="pw-cur" error={tried ? errs.current : ''}>
          <input id="pw-cur" class="input" type="password" autocomplete="current-password" bind:value={current} aria-invalid={tried && !!errs.current} />
        </Field>
        <Field label="New password" id="pw-new" error={tried ? errs.next : ''}>
          <input id="pw-new" class="input" type="password" autocomplete="new-password" bind:value={next} aria-invalid={(tried || !!next) && !!errs.next} aria-describedby="pw-new-strength" />
          <PasswordStrength value={next} id="pw-new-strength" min={pwMin} personal={[me.name]} />
        </Field>
        <Field label="Repeat new password" id="pw-again" error={tried || again ? errs.again : ''}>
          <input id="pw-again" class="input" type="password" autocomplete="new-password" bind:value={again} aria-invalid={(tried || !!again) && !!errs.again} />
        </Field>
      </div>
      <div class="mt-5 flex justify-end"><button class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Change password'}</button></div>
    </form>
    <TwoFactor />
    <Passkeys />
  {/if}

  {#if hasAccount}
    <Contacts />
    <OncallCalendar />
    <SlackLink />
    <NotifyPrefs />
    <DesktopNotify />
  {/if}

  {#if hasAccount}
    <section class="card mt-6 p-6" aria-labelledby="h-sess">
      <h2 id="h-sess" class="text-[15px] font-semibold">Sessions</h2>
      <p class="mb-4 mt-1 text-[13px] text-muted">Browsers signed in to your account. Revoke one you do not recognise, then change your password.</p>
      <Sessions />
    </section>
    <section class="card mt-6 p-6" aria-labelledby="h-signins">
      <h2 id="h-signins" class="text-[15px] font-semibold">Sign-in history</h2>
      <p class="mb-4 mt-1 text-[13px] text-muted">Sign-ins and failed attempts of the last 90 days. A sign-in from a new device is emailed to you when you have an email contact method.</p>
      <SignIns />
    </section>
  {/if}

  <section class="card mt-6 p-6" aria-labelledby="h-tok">
    <h2 id="h-tok" class="text-[15px] font-semibold">API tokens</h2>
    {#if hasAccount}
      <p class="mb-4 mt-1 text-[13px] text-muted">For the CLI, CI and scripts. Up to 20 per user.</p>
      <TokenList base="/api/me/tokens" />
      <div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]">
        <p class="font-medium">Command line</p>
        <p class="mt-0.5 text-muted">Deploys, tails logs and opens a shell from a terminal (<a class="text-accent hover:underline" href="https://flotila.dev/guide/cli" target="_blank" rel="noopener">CLI guide</a>). Install the CLI:</p>
        <p class="mono mt-1 flex items-center gap-1 break-all">{cliInstall}<Copy text={cliInstall} label="Copy the install command" /></p>
        <p class="mt-1.5 text-muted">Then sign in and approve the code it shows here in the browser:</p>
        <p class="mono mt-1 flex items-center gap-1 break-all">flotila login {location.origin}<Copy text={`flotila login ${location.origin}`} label="Copy command" /></p>
        <p class="mt-1.5 text-muted">Already installed? This updates it{cliVersion ? ` to ${cliVersion}, the release this control plane runs` : ''}, checked against the release's checksums:</p>
        <p class="mono mt-1 flex items-center gap-1 break-all">flotila upgrade<Copy text="flotila upgrade" label="Copy the upgrade command" /></p>
      </div>
      <McpConnect />
    {:else}
      <p class="mt-1 text-[13px] text-muted">The install token has no account, so it has no personal tokens. {#if me.role === 'admin'}<a class="text-accent hover:underline" href={href.users()}>Create a user</a> and sign in as them.{/if}</p>
    {/if}
    <OpenApiDownload />
  </section>
  {#if hasAccount}<ShareLinks />{/if}
</div>
