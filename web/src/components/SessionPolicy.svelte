<script>
  // The cluster's session policy (admin): an idle timeout and an absolute
  // lifetime for browser sessions, and the step-up window of sensitive
  // actions (reauth_minutes, 0 = off). API tokens are not affected.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let saved = $state(null)
  let idle = $state('')
  let maxH = $state('')
  let reauth = $state('')
  let saving = $state(false)
  let error = $state(null)

  function show(p) { saved = p; idle = p.idle_minutes ? String(p.idle_minutes) : ''; maxH = p.max_hours ? String(p.max_hours) : ''; reauth = String(p.reauth_minutes ?? 10) }
  const load = () => api.sessionPolicy().then((p) => { show(p); error = null }).catch((e) => { error = e })
  load()

  const idleErr = $derived(idle !== '' && !(/^\d+$/.test(idle) && +idle >= 15 && +idle <= 720) ? '15-720 minutes, or empty for none.' : '')
  const maxErr = $derived(maxH !== '' && !(/^\d+$/.test(maxH) && +maxH >= 1 && +maxH <= 12) ? '1-12 hours, or empty for the default 12.' : '')
  const reauthErr = $derived(!(/^\d+$/.test(reauth) && +reauth <= 720) ? '0 (off) or 1-720 minutes.' : '')
  const body = $derived({ idle_minutes: idle === '' ? 0 : +idle, max_hours: maxH === '' ? 0 : +maxH, reauth_minutes: +reauth })
  const changed = $derived(saved && (body.idle_minutes !== saved.idle_minutes || body.max_hours !== saved.max_hours || body.reauth_minutes !== (saved.reauth_minutes ?? 10)))

  async function save(e) {
    e.preventDefault()
    if (idleErr || maxErr || reauthErr) return
    saving = true
    try {
      show(await api.putSessionPolicy(body))
      toast('Session policy saved')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-session-policy">
  <h2 id="h-session-policy" class="text-[18px] font-semibold tracking-tight">Session policy</h2>
  <p class="mt-1 text-[13px] text-muted">How long browser sessions last. API tokens are not sessions: use their expiry and allowed addresses.</p>
  {#if error}<ErrorState {error} retry={load} what="the session policy" compact class="mt-4" />
  {:else if !saved}<Skeleton rows={1} h="h-16" class="mt-4" />
  {:else}
  <form class="card mt-4 grid gap-4 px-5 py-4 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-start" onsubmit={save} novalidate>
    <div>
      <label class="block text-[13px] font-medium" for="sp-idle">Idle timeout</label>
      <div class="mt-1.5 flex items-center gap-2">
        <input id="sp-idle" class="input h-9 w-24" inputmode="numeric" placeholder="none" bind:value={idle} aria-invalid={!!idleErr} aria-describedby="sp-idle-hint" />
        <span class="text-[12.5px] text-muted">minutes</span>
      </div>
      <p id="sp-idle-hint" class="mt-1 text-[12px] {idleErr ? 'text-bad' : 'text-faint'}">{idleErr || 'A session unused this long ends. Activity is recorded every 5 minutes; an open tab counts.'}</p>
    </div>
    <div>
      <label class="block text-[13px] font-medium" for="sp-max">Lifetime</label>
      <div class="mt-1.5 flex items-center gap-2">
        <input id="sp-max" class="input h-9 w-24" inputmode="numeric" placeholder="12" bind:value={maxH} aria-invalid={!!maxErr} aria-describedby="sp-max-hint" />
        <span class="text-[12.5px] text-muted">hours</span>
      </div>
      <p id="sp-max-hint" class="mt-1 text-[12px] {maxErr ? 'text-bad' : 'text-faint'}">{maxErr || 'A session ends this long after sign-in (default 12 hours).'}</p>
    </div>
    <div>
      <label class="block text-[13px] font-medium" for="sp-reauth">Confirm sensitive actions</label>
      <div class="mt-1.5 flex items-center gap-2">
        <input id="sp-reauth" class="input h-9 w-24" inputmode="numeric" placeholder="10" bind:value={reauth} aria-invalid={!!reauthErr} aria-describedby="sp-reauth-hint" />
        <span class="text-[12.5px] text-muted">minutes</span>
      </div>
      <p id="sp-reauth-hint" class="mt-1 text-[12px] {reauthErr ? 'text-bad' : 'text-faint'}">{reauthErr || 'Tokens, 2FA, policies, users, purges and database credentials need a sign-in or confirmation this recent (0 = off).'}</p>
    </div>
    <div class="sm:pt-6">
      <button class="btn-primary h-9" disabled={saving || !changed || !!idleErr || !!maxErr || !!reauthErr}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  </form>
  {/if}
  <p class="mt-2 text-[12px] text-faint">Sessions past it get signed out on their next request, on every replica within 30 seconds.</p>
</section>
