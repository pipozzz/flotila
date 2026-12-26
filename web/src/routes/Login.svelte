<script>
  import Logo from '../components/Logo.svelte'
  import Icon from '../components/Icon.svelte'
  import Markdown from '../components/Markdown.svelte'
  import { levelTone } from '../lib/announcements.svelte.js'
  import { api, isMock } from '../lib/api.js'
  import { tick } from 'svelte'
  import { session } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { getPasskey, passkeysSupported, cancelled } from '../lib/webauthn.js'

  let mode = $state('password')
  let tokenEl = $state()
  let userEl = $state()
  let codeEl = $state()
  let token = $state('')
  // The root token restricted to break-glass use: a reason is asked for.
  let needReason = $state(false)
  let reason = $state('')
  let reasonEl = $state()
  let username = $state('')
  let password = $state('')
  // Second step of a password sign-in with 2FA on.
  let needCode = $state(false)
  let code = $state('')
  let error = $state('')
  let busy = $state(false)
  let providers = $state([])
  // A passkey offered in place of the 2FA code: {state, options}.
  let pk2fa = $state(null)
  const canPasskey = passkeysSupported()

  // A failed single sign-on comes back as /?sso_error=…
  const params = new URLSearchParams(location.search)
  if (params.has('sso_error')) {
    error = params.get('sso_error')
    params.delete('sso_error')
    history.replaceState(null, '', location.pathname + (params.size ? '?' + params : '') + location.hash)
  }
  api.sso().then((p) => (providers = p ?? [])).catch(() => {})
  // Announcements an admin marked public (#794): maintenance notices
  // before signing in.
  let notices = $state([])
  api.publicAnnouncements().then((l) => (notices = l ?? [])).catch(() => {})
  // Nobody has an account yet (a fresh install): open on the install
  // token, and go on to the Setup page once signed in.
  let firstRun = $state(false)
  api.loginHint().then(async (h) => {
    if (!h?.no_users) return
    firstRun = true; mode = 'token'; error = ''
    await tick(); tokenEl?.focus()
  }).catch(() => {})

  async function submit(e) {
    e.preventDefault()
    // The reason travels in a header: browsers send only Latin-1 there and
    // the server wants UTF-8, so plain ASCII it is.
    if (mode === 'token' && needReason && /[^\x20-\x7e]/.test(reason.trim())) {
      error = 'Write the reason in plain ASCII (no diacritics): it is sent in a request header.'
      await tick(); reasonEl?.focus()
      return
    }
    busy = true; error = ''
    try {
      session.me = mode === 'token' ? await api.tokenLogin(token.trim(), needReason ? reason.trim() : '') : await api.login(username, password, needCode ? code.trim() : undefined)
      if (firstRun && mode === 'token' && session.me?.role === 'admin') location.hash = href.setup()
    } catch (err) {
      if (mode === 'token' && err.status === 401 && err.body?.code === 'break_glass_required') {
        if (needReason) error = err.message
        needReason = true
        await tick(); reasonEl?.focus()
      } else if (mode === 'password' && err.status === 401 && err.body?.totp_required) {
        needCode = true; code = ''; pk2fa = err.body.passkey ?? null
        await tick(); codeEl?.focus()
      } else {
        error = err.status === 429 ? 'Too many attempts, try again in a few minutes.'
          : mode === 'token' ? 'That token is not valid.'
          : needCode ? 'That code is not valid. Use the newest one, or a recovery code.'
          : 'Wrong username or password.'
      }
    }
    finally { busy = false }
  }
  // offer: the 2FA step's passkey request; without one, a passwordless
  // sign-in (the browser lists this site's passkeys).
  async function passkey(offer) {
    busy = true; error = ''
    try {
      const { state, options } = offer ?? await api.passkeyLoginOptions()
      const cred = await getPasskey(options)
      session.me = await api.passkeyLogin({ ...cred, state })
    } catch (err) {
      error = cancelled(err) ? '' : err.status === 429 ? 'Too many attempts, try again in a few minutes.' : 'That passkey did not sign you in.'
    } finally { busy = false }
  }
  async function switchMode() {
    mode = mode === 'token' ? 'password' : 'token'; error = ''; needCode = false; needReason = false; reason = ''
    await tick()
    ;(mode === 'token' ? tokenEl : userEl)?.focus()
  }
  async function back() {
    needCode = false; code = ''; error = ''; pk2fa = null
    await tick(); userEl?.focus()
  }
  // The demo has no provider to go to: pretend it said yes.
  async function mockSso(e) {
    if (!isMock) return
    e.preventDefault()
    session.me = await api.login('peter', 'x')
  }
</script>

<div class="grid min-h-screen lg:grid-cols-[1.1fr_1fr]">
  <!-- Night harbour: hulls riding the swell. Pure SVG, motion off with reduced-motion. -->
  <div class="relative hidden overflow-hidden bg-[#050a10] lg:block" aria-hidden="true">
    <div class="absolute inset-0" style="background: radial-gradient(60% 50% at 30% 35%, rgb(45 212 191 / .18), transparent 70%), radial-gradient(40% 40% at 80% 80%, rgb(56 189 248 / .12), transparent 70%)"></div>
    <div class="dotgrid absolute inset-0 opacity-40" style="--dot:#13202b"></div>
    <svg class="absolute inset-x-0 bottom-0 h-[55%] w-full" viewBox="0 0 800 400" preserveAspectRatio="none">
      {#each [0, 1, 2, 3, 4] as i}
        <g style="animation: drift {28 + i * 9}s linear infinite; opacity:{0.5 - i * 0.08}">
          <path d="M0 {120 + i * 55} q50 -18 100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0"
            fill="none" stroke={i % 2 ? '#38bdf8' : '#2dd4bf'} stroke-width="1.2" />
        </g>
      {/each}
    </svg>
    <div class="absolute left-[18%] top-[44%] flex gap-10">
      {#each [0, 1, 2] as i}
        <div class="flex flex-col items-center gap-2" style="animation: bob {4 + i}s ease-in-out {i * .6}s infinite alternate">
          <div class="h-12 w-28 rounded-xl border border-white/10 bg-white/[.04] backdrop-blur-sm" style="box-shadow:0 0 40px -8px rgb(45 212 191 / .45)">
            <div class="flex h-full items-center gap-1.5 px-3">
              <span class="size-1.5 rounded-full bg-[#34d399]"></span>
              <span class="h-1.5 w-12 rounded bg-white/20"></span>
            </div>
          </div>
          <div class="h-1 w-20 rounded-full bg-[#2dd4bf]/30 blur-sm"></div>
        </div>
      {/each}
    </div>
    <div class="absolute left-12 top-12 flex items-center gap-3 text-white">
      <Logo class="size-9" />
      <span class="text-lg font-semibold tracking-tight">flotila</span>
    </div>
    <div class="absolute bottom-14 left-12 max-w-md text-white">
      <p class="text-[40px] font-semibold leading-[1.05] tracking-tight" style="text-wrap:balance">Your apps,<br /><span class="text-[#5eead4]">safe in harbour.</span></p>
      <p class="mt-4 text-[15px] text-white/55">Projects, environments, databases and deploys on Nomad. One binary, no surprises.</p>
    </div>
  </div>

  <div class="flex items-center justify-center p-6">
    <form onsubmit={submit} class="animate-rise w-full max-w-sm">
      <div class="mb-8 flex items-center gap-3 lg:hidden"><Logo class="size-9" /><span class="text-lg font-semibold">flotila</span></div>
      <h1 class="text-2xl font-semibold tracking-tight">{needCode ? 'Two-factor code' : firstRun && mode === 'token' ? 'Welcome aboard' : 'Sign in'}</h1>
      <p class="mt-1.5 text-muted">{firstRun && mode === 'token' ? 'No users yet. Sign in with the install token to set up flotila and create your admin account.' : mode === 'token' ? 'With an API token or the install token.' : needCode ? `Enter the code from your authenticator app for ${username}.` : 'Welcome back aboard.'}</p>

      {#each notices as a (a.id)}
        {@const tone = levelTone[a.level] ?? levelTone.info}
        <div role="status" class="mt-4 rounded-lg border {tone.box} p-3 text-[13px]">
          <p class="flex items-start gap-2 font-semibold {tone.text}"><Icon name={tone.icon} class="mt-0.5 size-4 shrink-0" />{a.title}</p>
          {#if a.body}<Markdown text={a.body} class="mt-1 text-ink" />{/if}
        </div>
      {/each}

      {#if providers.length && mode === 'password' && !needCode}
        <div class="mt-8 grid gap-2">
          {#each providers as p (p.name)}
            <a href="/api/sso/{encodeURIComponent(p.name)}/login" onclick={mockSso} class="btn-ghost h-10 w-full justify-center border border-line text-[14px]">
              {#if p.kind === 'github'}
                <svg viewBox="0 0 16 16" class="size-4" fill="currentColor" aria-hidden="true"><path d="M8 0a8 8 0 0 0-2.53 15.59c.4.07.55-.17.55-.38v-1.33c-2.23.48-2.7-1.07-2.7-1.07-.36-.92-.89-1.17-.89-1.17-.73-.5.06-.49.06-.49.8.06 1.23.83 1.23.83.71 1.22 1.87.87 2.33.66.07-.52.28-.87.5-1.07-1.78-.2-3.65-.89-3.65-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.6 7.6 0 0 1 4 0c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.28.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48v2.2c0 .21.15.46.55.38A8 8 0 0 0 8 0Z"/></svg>
              {:else}
                <Icon name="shield" class="size-4" />
              {/if}
              Continue with {p.title}
            </a>
          {/each}
        </div>
        <div class="mt-6 flex items-center gap-3 text-[12px] text-faint"><span class="h-px flex-1 bg-line"></span>or with a password<span class="h-px flex-1 bg-line"></span></div>
      {/if}

      {#if mode === 'token'}
        <div class="mt-8">
          <label for="t" class="mb-1.5 block text-[13px] font-medium">{firstRun ? 'Install token' : 'API token'}</label>
          <input id="t" bind:this={tokenEl} class="input mono" type="password" bind:value={token} autocomplete="off" spellcheck="false" placeholder={firstRun ? 'FLOTILA_TOKEN' : 'flt_… or FLOTILA_TOKEN'} required />
          {#if firstRun}
            <p class="mt-1.5 text-[12.5px] text-faint">The installer printed it; on the server: <code class="whitespace-nowrap">sudo cat /etc/flotila/flotila-token</code>. Kept for this browser tab only.</p>
          {:else}
            <p class="mt-1.5 text-[12.5px] text-faint">Kept for this browser tab only. On a fresh install, sign in with <code>FLOTILA_TOKEN</code> and add users.</p>
          {/if}
          {#if needReason}
            <div class="mt-4 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2.5">
              <label for="bg" class="mb-1.5 flex items-center gap-1.5 text-[13px] font-medium"><Icon name="alert" class="size-3.5 text-warn" />Break-glass reason</label>
              <input id="bg" bind:this={reasonEl} class="input" bind:value={reason} maxlength="200" autocomplete="off" placeholder="SSO is down, no admin can sign in" required />
              <p class="mt-1.5 text-[12.5px] text-muted">The root token is for emergencies only on this cluster. Your reason, address and every change are recorded, and the admins are notified.</p>
            </div>
          {/if}
        </div>
      {:else if needCode}
        <div class="mt-8">
          <label for="c" class="mb-1.5 block text-[13px] font-medium">Code</label>
          <input id="c" bind:this={codeEl} class="input mono text-center text-[18px] tracking-[.3em]" bind:value={code} autocomplete="one-time-code" inputmode="text" spellcheck="false" placeholder="123456" maxlength="11" required />
          <p class="mt-1.5 text-[12.5px] text-faint">Lost your phone? Enter one of your recovery codes (<code>xxxxx-xxxxx</code>).</p>
        </div>
      {:else}
      <div class="{providers.length ? 'mt-6' : 'mt-8'} space-y-4">
        <div>
          <label for="u" class="mb-1.5 block text-[13px] font-medium">Username</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="u" bind:this={userEl} class="input" bind:value={username} autocomplete="username" required autofocus />
        </div>
        <div>
          <label for="p" class="mb-1.5 block text-[13px] font-medium">Password</label>
          <input id="p" class="input" type="password" bind:value={password} autocomplete="current-password" required />
        </div>
      </div>
      {/if}
      {#if error}
        <p role="alert" class="mt-4 flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{error}</p>
      {/if}
      <button class="btn-primary mt-6 h-10 w-full text-[14px]" disabled={busy}>
        {busy ? 'Signing in…' : needCode ? 'Verify' : firstRun && mode === 'token' ? 'Sign in and set up' : 'Sign in'}
      </button>
      {#if needCode && pk2fa && canPasskey}
        <button type="button" onclick={() => passkey(pk2fa)} disabled={busy} class="btn-ghost mt-3 h-10 w-full justify-center border border-line text-[14px]"><Icon name="fingerprint" class="size-4" />Use a passkey instead</button>
      {:else if mode === 'password' && !needCode && canPasskey}
        <button type="button" onclick={() => passkey()} disabled={busy} class="btn-ghost mt-3 h-10 w-full justify-center border border-line text-[14px]"><Icon name="fingerprint" class="size-4" />Sign in with a passkey</button>
      {/if}
      {#if needCode}
        <button type="button" onclick={back} class="mt-4 w-full text-center text-[13px] text-muted hover:text-ink">Back</button>
      {:else}
        <button type="button" onclick={switchMode} class="mt-4 w-full text-center text-[13px] text-muted hover:text-ink">
          {mode === 'token' ? 'Sign in with a password' : 'Use an API token instead'}
        </button>
      {/if}
    </form>
  </div>
</div>

<style>
  @keyframes -global-bob { from { transform: translateY(-4px) rotate(-.6deg) } to { transform: translateY(5px) rotate(.6deg) } }
</style>
