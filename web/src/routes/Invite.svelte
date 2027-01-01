<script>
  // An invite link (#/invite/<token>, from /invite/<token>): no sign-in.
  // The invitee picks a username and password (and sets up two-factor
  // sign-in when the invite asks for it) or continues with single
  // sign-on, which links that identity to the new account.
  import qrcode from 'qrcode-generator'
  import Logo from '../components/Logo.svelte'
  import Icon from '../components/Icon.svelte'
  import Copy from '../components/Copy.svelte'
  import PasswordStrength from '../components/PasswordStrength.svelte'
  import { strength } from '../lib/password.js'
  import { api, isMock } from '../lib/api.js'
  import { session } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'

  let { token } = $props()

  let inv = $state(null)
  let loadErr = $state('')
  let username = $state('')
  let password = $state('')
  let password2 = $state('')
  let code = $state('')
  let tried = $state(false)
  let busy = $state(false)
  let error = $state('')
  let codes = $state(null) // recovery codes after a 2FA acceptance
  let pending = null // the account, signed in once the codes are saved

  async function load() {
    try { inv = await api.invite(token) } catch (e) {
      loadErr = e.status === 404 ? 'This invite does not exist, was already used or has expired. Ask whoever sent it for a new one; for the first account of a new cluster, run bootstrap.sh again on the server.'
        : e.status === 429 ? 'Too many attempts, try again in a few minutes.' : e.message
    }
  }
  load()

  const userRe = /^[a-z][a-z0-9-]{1,30}$/
  const pwMin = $derived(inv?.password_min_length || 10)
  const pwCheck = $derived(strength(password, { min: pwMin, personal: [username, inv?.email] }))
  const errs = $derived({
    ...(!userRe.test(username) ? { username: '2–31 lowercase letters, digits and dashes; starts with a letter.' } : {}),
    ...(!pwCheck.ok ? { password: pwCheck.reason || `At least ${pwMin} characters.` } : {}),
    ...(password2 !== password ? { password2: 'The passwords differ.' } : {}),
    ...(inv?.require_2fa && !/^\d{6}$/.test(code.trim()) ? { code: 'The 6-digit code from your authenticator app.' } : {}),
  })
  const roleText = { admin: 'an admin', deployer: 'a deployer', viewer: 'a viewer' }

  // The QR code names the account the invitee picks.
  const otpURL = $derived.by(() => {
    if (!inv?.totp) return ''
    const issuer = new URL(inv.totp.url.replace('otpauth://', 'https://x/')).searchParams.get('issuer') || 'flotila'
    return `otpauth://totp/${encodeURIComponent(`${issuer}:${username || 'new user'}`)}?secret=${inv.totp.secret}&issuer=${encodeURIComponent(issuer)}`
  })
  function qrSvg(text) {
    const q = qrcode(0, 'M')
    q.addData(text)
    q.make()
    return q.createSvgTag({ cellSize: 4, margin: 2, scalable: true }).replace('<svg ', '<svg aria-hidden="true" ')
  }

  async function submit(e) {
    e.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    busy = true; error = ''
    try {
      const body = { username, password }
      if (inv.require_2fa) Object.assign(body, { totp_setup: inv.totp.setup, totp_code: code.trim() })
      const out = await api.acceptInvite(token, body)
      if (out.recovery_codes?.length) { codes = out.recovery_codes; pending = out.me } else done(out.me)
    } catch (err) {
      error = err.status === 404 ? 'This invite was used or has expired meanwhile.' : err.status === 429 ? 'Too many attempts, try again in a few minutes.' : err.message
    } finally { busy = false }
  }
  function done(me) {
    history.replaceState(null, '', location.pathname + location.search + '#/')
    session.me = me
    location.hash = inv.first ? href.setup('admin') : '#/'
  }
  const ssoHref = (p) => `/api/sso/${encodeURIComponent(p.name)}/login?` + new URLSearchParams({ invite: token, ...(userRe.test(username) ? { username } : {}) })
  async function mockSso(e) {
    if (!isMock) return
    e.preventDefault()
    done((await api.acceptInvite(token, { username: username || 'jana', password: 'demo-password' })).me)
  }
</script>

<div class="flex min-h-screen items-center justify-center p-6">
  <div class="animate-rise w-full max-w-md">
    <div class="mb-8 flex items-center gap-3"><Logo class="size-9" /><span class="text-lg font-semibold">flotila</span></div>
    {#if loadErr}
      <h1 class="text-2xl font-semibold tracking-tight">Invite not valid</h1>
      <p role="alert" class="mt-4 flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{loadErr}</p>
      <a href="/" class="btn-ghost mt-6 border border-line">Go to sign in</a>
    {:else if !inv}
      <div class="h-6 w-48 animate-pulse rounded bg-surface-2"></div>
      <div class="mt-3 h-4 w-72 animate-pulse rounded bg-surface-2"></div>
    {:else if codes}
      <h1 class="text-2xl font-semibold tracking-tight">Recovery codes</h1>
      <p class="mt-1.5 text-[13.5px] text-muted">If you lose your phone, each of these signs you in once instead of a code. Keep them somewhere safe: they are not shown again.</p>
      <ol class="mono mt-6 grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-xl bg-surface-2 px-5 py-4 text-[13.5px]">
        {#each codes as c (c)}<li>{c}</li>{/each}
      </ol>
      <span class="mt-3 inline-flex items-center gap-1 text-[12.5px] text-muted"><Copy text={codes.join('\n')} label="Copy codes" />Copy</span>
      <button type="button" class="btn-primary mt-6 h-10 w-full text-[14px]" onclick={() => done(pending)}>I saved them</button>
    {:else}
      <h1 class="text-2xl font-semibold tracking-tight">{inv.first ? 'Create your admin account' : 'Join flotila'}</h1>
      <p class="mt-1.5 text-[13.5px] text-muted">
        {#if inv.first}
          The first account of this cluster. Next comes the setup: two-factor sign-in, backups, your first app.
        {:else}
          <b class="font-medium text-ink">{inv.by}</b> invited you as {roleText[inv.role] ?? inv.role}{inv.projects?.length ? ` in ${inv.projects.join(', ')}` : ''}.
        {/if}
        The link works once and expires {new Date(inv.expires).toLocaleString()}.
      </p>
      {#if inv.bindings?.length || inv.teams?.length}
        <div class="mt-3 flex flex-wrap gap-1">
          {#each inv.bindings ?? [] as b (b.project)}<span class="chip mono !text-[11.5px]">{b.project}<span class="text-faint">: {b.role}</span></span>{/each}
          {#each inv.teams ?? [] as t (t)}<span class="chip !text-[11.5px]"><Icon name="users" class="size-3" />{t}</span>{/each}
        </div>
      {/if}

      <form onsubmit={submit} class="mt-8 space-y-4" novalidate>
        <div>
          <label for="iv-u" class="mb-1.5 block text-[13px] font-medium">Username</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="iv-u" class="input mono" bind:value={username} autocomplete="username" spellcheck="false" placeholder="jana" autofocus aria-invalid={tried && !!errs.username} />
          {#if tried && errs.username}<p class="mt-1.5 text-[12.5px] text-bad">{errs.username}</p>{/if}
        </div>

        {#if inv.sso?.length}
          <div class="grid gap-2">
            {#each inv.sso as p (p.name)}
              <a href={ssoHref(p)} onclick={mockSso} class="btn-ghost h-10 w-full justify-center border border-line text-[14px]">
                <Icon name={p.kind === 'github' ? 'branch' : 'shield'} class="size-4" />Continue with {p.title}
              </a>
            {/each}
            <p class="text-[12px] text-faint">Links that sign-in to the new account{userRe.test(username) ? ` ${username}` : '; without a username, one is made from your name there'}.</p>
          </div>
          <div class="flex items-center gap-3 text-[12px] text-faint"><span class="h-px flex-1 bg-line"></span>or with a password<span class="h-px flex-1 bg-line"></span></div>
        {/if}

        <div>
          <label for="iv-p" class="mb-1.5 block text-[13px] font-medium">Password</label>
          <input id="iv-p" class="input" type="password" bind:value={password} autocomplete="new-password" placeholder="{pwMin}+ characters" aria-invalid={tried && !!errs.password} aria-describedby="iv-p-strength" />
          <PasswordStrength value={password} id="iv-p-strength" min={pwMin} personal={[username, inv?.email]} />
        </div>
        <div>
          <label for="iv-p2" class="mb-1.5 block text-[13px] font-medium">Password again</label>
          <input id="iv-p2" class="input" type="password" bind:value={password2} autocomplete="new-password" aria-invalid={tried && !!errs.password2} />
          {#if tried && errs.password2}<p class="mt-1.5 text-[12.5px] text-bad">{errs.password2}</p>{/if}
        </div>

        {#if inv.require_2fa && inv.totp}
          <div class="rounded-xl border border-line p-4">
            <p class="text-[13px] font-medium">Two-factor sign-in</p>
            <p class="mt-0.5 text-[12.5px] text-muted">This invite requires it. Scan this with your authenticator app, then enter the code it shows.</p>
            <div class="mx-auto mt-3 w-40 rounded-xl bg-white p-2 [&_svg]:h-auto [&_svg]:w-full" aria-label="QR code for your authenticator app" role="img">{@html qrSvg(otpURL)}</div>
            <div class="mt-3 flex items-center gap-1 rounded-lg bg-surface-2 px-3 py-1.5">
              <code class="mono min-w-0 flex-1 break-all text-[12.5px]">{inv.totp.secret.match(/.{1,4}/g).join(' ')}</code>
              <Copy text={inv.totp.secret} label="Copy key" />
            </div>
            <label for="iv-c" class="mb-1.5 mt-3 block text-[13px] font-medium">Code</label>
            <input id="iv-c" class="input mono text-center text-[18px] tracking-[.3em]" bind:value={code} autocomplete="one-time-code" inputmode="numeric" maxlength="7" placeholder="123456" aria-invalid={tried && !!errs.code} />
            {#if tried && errs.code}<p class="mt-1.5 text-[12.5px] text-bad">{errs.code}</p>{/if}
          </div>
        {/if}

        {#if error}
          <p role="alert" class="flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{error}</p>
        {/if}
        <button class="btn-primary h-10 w-full text-[14px]" disabled={busy}>{busy ? 'Creating your account…' : 'Create account'}</button>
      </form>
    {/if}
  </div>
</div>
