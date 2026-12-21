<script>
  // The two-factor policy limits this session to enrolling: only setting
  // up an authenticator app or a passkey, then continue.
  import Icon from './Icon.svelte'
  import TwoFactor from './TwoFactor.svelte'
  import Passkeys from './Passkeys.svelte'
  import { session, checkSession } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let checking = $state(false)
  async function proceed() {
    checking = true
    await checkSession()
    checking = false
    if (session.me?.two_factor?.status === 'blocked') toast('No second factor yet: set up an authenticator app or a passkey first.', 'bad')
    else toast('Two-factor sign-in is set up')
  }
</script>

<div class="mx-auto max-w-3xl">
  <section class="card border-warn/40 bg-warn/5 p-6" aria-labelledby="h-2fa-required">
    <h1 id="h-2fa-required" class="flex items-center gap-2 text-[20px] font-semibold tracking-tight"><Icon name="key" class="size-5" />Set up two-factor sign-in</h1>
    <p class="mt-2 text-[13.5px] text-muted">
      The cluster's two-factor policy requires a second factor for your account{#if session.me?.two_factor?.deadline}, since {new Date(session.me.two_factor.deadline).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })}{/if}.
      Until you add an authenticator app or a passkey, this session can do nothing else. API tokens keep working.
    </p>
    <button type="button" class="btn-primary mt-4" onclick={proceed} disabled={checking}>{checking ? 'Checking…' : 'I have set it up, continue'}</button>
  </section>
  <TwoFactor />
  <Passkeys />
</div>
