<script>
  // Step-up re-authentication (#704): a sensitive action (API tokens, the
  // second factor, policies, users, purges, database credentials…) of a
  // session that has not confirmed who it is lately answers 403
  // reauth_required. The API client (lib/api.js) asks here: the password
  // (and the code), a passkey, or single sign-on; confirmed, the request
  // goes again once. Single sign-on leaves the page and comes back to it
  // (?reauth=ok): the action is then done again by hand.
  import { tick } from 'svelte'
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { api, setReauthHandler } from '../lib/api.js'
  import { getPasskey, passkeysSupported, cancelled } from '../lib/webauthn.js'
  import { toast } from '../lib/toast.svelte.js'

  let open = $state(false)
  let status = $state(null)
  let minutes = $state(10)
  let password = $state('')
  let code = $state('')
  let needCode = $state(false)
  let busy = $state(false)
  let error = $state('')
  let pwEl = $state()
  let codeEl = $state()
  let resolve = null
  const canPasskey = passkeysSupported()

  // Back from a single sign-on confirmation (or its failure).
  {
    const params = new URLSearchParams(location.search)
    if (params.has('reauth')) {
      if (params.get('reauth') === 'ok') toast('Confirmed. Do the action again.', 'ok', 5000)
      params.delete('reauth')
      if (params.has('sso_error')) { toast(params.get('sso_error'), 'bad', 6000); params.delete('sso_error') }
      history.replaceState(null, '', location.pathname + (params.size ? '?' + params : '') + location.hash)
    }
  }

  setReauthHandler(async (info) => {
    if (resolve) return false
    minutes = info?.minutes ?? 10
    password = ''; code = ''; error = ''; busy = false
    status = null
    try { status = await api.reauthStatus() } catch {}
    needCode = !!status?.totp
    open = true
    await tick(); (status?.password === false ? null : pwEl)?.focus()
    return new Promise((r) => (resolve = r))
  })

  function done(ok) {
    const r = resolve
    resolve = null
    open = false
    r?.(ok)
  }
  // Esc or a click outside closes the dialog: the action is not done.
  $effect(() => { if (!open && resolve) done(false) })

  async function confirmPassword(e) {
    e.preventDefault()
    busy = true; error = ''
    try {
      await api.reauth(needCode ? { password, code: code.trim() } : { password })
      done(true)
    } catch (err) {
      if (err.status === 401 && err.body?.totp_required) {
        needCode = true; error = ''
        await tick(); codeEl?.focus()
      } else error = err.status === 429 ? 'Too many attempts, try again in a few minutes.' : err.message
    } finally { busy = false }
  }

  async function confirmPasskey() {
    busy = true; error = ''
    try {
      const { state, options } = await api.reauthPasskeyOptions()
      const cred = await getPasskey(options)
      await api.reauth({ passkey: { ...cred, state } })
      done(true)
    } catch (err) {
      error = cancelled(err) ? '' : err.status === 429 ? 'Too many attempts, try again in a few minutes.' : err.status === 401 ? 'That passkey did not confirm you.' : err.message
    } finally { busy = false }
  }

  const ssoHref = (name) => `/api/sso/${encodeURIComponent(name)}/login?reauth=1&return=${encodeURIComponent(location.hash || '#/')}`
</script>

<Modal bind:open title="Confirm it’s you">
  <form id="reauth-form" onsubmit={confirmPassword} class="space-y-4">
    <p class="flex items-start gap-2 text-[13px]"><Icon name="shieldCheck" class="mt-0.5 size-4 shrink-0 text-accent" />This is a sensitive action. Confirm who you are to go on; it then works without asking for {minutes} minutes.</p>
    {#if status?.password !== false}
      <div>
        <label for="reauth-pw" class="mb-1.5 block text-[13px] font-medium">Password</label>
        <input id="reauth-pw" bind:this={pwEl} class="input" type="password" bind:value={password} autocomplete="current-password" required disabled={busy} />
      </div>
      {#if needCode}
        <div>
          <label for="reauth-code" class="mb-1.5 block text-[13px] font-medium">Code from your authenticator app</label>
          <input id="reauth-code" bind:this={codeEl} class="input mono" bind:value={code} autocomplete="one-time-code" spellcheck="false" placeholder="123456" maxlength="11" required disabled={busy} aria-describedby="reauth-code-help" />
          <p id="reauth-code-help" class="mt-1.5 text-[12.5px] text-faint">Or one of your recovery codes (<code>xxxxx-xxxxx</code>).</p>
        </div>
      {/if}
    {/if}
    {#if (status?.passkey && canPasskey) || status?.sso?.length}
      <div class="flex flex-wrap gap-2">
        {#if status?.passkey && canPasskey}
          <button type="button" class="btn-outline" onclick={confirmPasskey} disabled={busy}><Icon name="fingerprint" class="size-3.5" />Use a passkey</button>
        {/if}
        {#each status?.sso ?? [] as p (p.name)}
          <a class="btn-outline" href={ssoHref(p.name)}>Continue with {p.title}</a>
        {/each}
      </div>
      {#if status?.sso?.length}<p class="text-[12.5px] text-faint">Single sign-on leaves this page and brings you back; then do the action again.</p>{/if}
    {/if}
    {#if error}
      <p role="alert" class="flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{error}</p>
    {/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => done(false)} disabled={busy}>Cancel</button>
    {#if status?.password !== false}
      <button type="submit" form="reauth-form" class="btn-primary" disabled={busy}>{busy ? 'Checking…' : 'Confirm'}</button>
    {/if}
  {/snippet}
</Modal>
