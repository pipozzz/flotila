<script>
  // The cluster's password policy (admin): the minimum length of new
  // passwords and the optional Have I Been Pwned breach check. The local
  // rules (common passwords, patterns, the username) always apply; users
  // whose last sign-in used a password they refuse are listed.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { users = [], onchange = () => {} } = $props()

  let saved = $state(null)
  let min = $state('10')
  let breached = $state(false)
  let saving = $state(false)
  let error = $state(null)

  function show(p) { saved = p; min = String(p.min_length); breached = p.check_breached; onchange(p) }
  const load = () => api.passwordPolicy().then((p) => { show(p); error = null }).catch((e) => { error = e })
  load()

  const minErr = $derived(!(/^\d+$/.test(min) && +min >= 10 && +min <= 64) ? '10-64 characters.' : '')
  const changed = $derived(saved && (+min !== saved.min_length || breached !== saved.check_breached))
  const weak = $derived(users.filter((u) => u.weak_password))

  async function save(e) {
    e.preventDefault()
    if (minErr) return
    saving = true
    try {
      show(await api.putPasswordPolicy({ min_length: +min, check_breached: breached }))
      toast('Password policy saved')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-pw-policy">
  <h2 id="h-pw-policy" class="text-[18px] font-semibold tracking-tight">Password policy</h2>
  <p class="mt-1 text-[13px] text-muted">New passwords are always checked against a built-in list of common passwords, keyboard and alphabet sequences and the user's name. Existing passwords keep working.</p>
  {#if error}<ErrorState {error} retry={load} what="the password policy" compact class="mt-4" />
  {:else if !saved}<Skeleton rows={1} h="h-10" class="mt-4" />
  {:else}
  <form class="card mt-4 grid gap-4 px-5 py-4" onsubmit={save} novalidate>
    <div>
      <label class="block text-[13px] font-medium" for="pp-min">Minimum length</label>
      <div class="mt-1.5 flex items-center gap-2">
        <input id="pp-min" class="input h-9 w-24" inputmode="numeric" bind:value={min} aria-invalid={!!minErr} aria-describedby="pp-min-hint" />
        <span class="text-[12.5px] text-muted">characters</span>
      </div>
      <p id="pp-min-hint" class="mt-1 text-[12px] {minErr ? 'text-bad' : 'text-faint'}">{minErr || '10-64. Length matters more than symbols: no composition rules apply.'}</p>
    </div>
    <label class="flex items-start gap-2.5 text-[13px]">
      <input type="checkbox" class="mt-0.5 size-4" bind:checked={breached} aria-describedby="pp-breach-hint" />
      <span><span class="font-medium">Refuse passwords found in data breaches</span>
        <span id="pp-breach-hint" class="mt-0.5 block text-[12px] text-faint">Asks Have I Been Pwned with only the first 5 characters of the password's SHA-1 hash. If it does not answer within 3 seconds, the built-in rules decide.</span></span>
    </label>
    <div class="flex items-center justify-end gap-3">
      <button class="btn-primary h-9" disabled={saving || !changed}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  </form>
  {#if weak.length}
    <p class="mt-3 text-[12.5px] text-muted"><span class="font-medium text-warn">Weak passwords:</span> {weak.map((u) => u.name).join(', ')}. They are asked to change it on their Account page.</p>
  {/if}
  {/if}
</section>
