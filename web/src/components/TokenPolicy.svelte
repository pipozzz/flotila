<script>
  // API tokens across users (admin): the cluster's maximum lifetime for
  // new tokens, and tokens nobody used for a while, with revoke.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { since, ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  let maxDays = $state(0)
  let maxInput = $state('')
  let saving = $state(false)
  let days = $state(30)
  let unused = $state(null)
  let settingsError = $state(null)
  let settingsLoaded = $state(false)
  let error = $state(null)
  let revoke = $state(null)
  let confirmOpen = $state(false)
  let busy = $state(false)

  async function loadSettings() {
    try { maxDays = (await api.tokenSettings()).max_days ?? 0; maxInput = maxDays ? String(maxDays) : ''; settingsError = null; settingsLoaded = true } catch (e) { settingsError = e }
  }
  async function loadUnused() {
    try { unused = await api.unusedTokens(days); error = null } catch (e) { error = e }
  }
  loadSettings()
  $effect(() => { days; loadUnused() })

  const maxErr = $derived(maxInput !== '' && !(/^\d+$/.test(maxInput) && +maxInput >= 1 && +maxInput <= 3650) ? '1-3650 days, or empty for no maximum.' : '')

  async function saveMax(e) {
    e.preventDefault()
    if (maxErr) return
    saving = true
    try {
      maxDays = (await api.putTokenSettings(maxInput === '' ? 0 : +maxInput)).max_days
      toast(maxDays ? `New tokens expire within ${maxDays} days` : 'No maximum token lifetime')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  async function doRevoke() {
    busy = true
    try {
      await api.revokeToken(`/api/users/${encodeURIComponent(revoke.user)}/tokens`, revoke.id)
      toast(`Token “${revoke.name}” of ${revoke.user} revoked`)
      confirmOpen = false
      await loadUnused(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-token-policy">
  <h2 id="h-token-policy" class="text-[18px] font-semibold tracking-tight">API tokens</h2>
  <p class="mt-1 text-[13px] text-muted">How long new tokens may live, and tokens nobody has used for a while.</p>

  {#if settingsError}<ErrorState error={settingsError} retry={loadSettings} what="the token lifetime" compact class="mt-4" />
  {:else if !settingsLoaded}<Skeleton rows={1} h="h-12" class="mt-4" />
  {:else}
  <form class="card mt-4 flex flex-wrap items-end gap-3 px-5 py-4" onsubmit={saveMax} novalidate>
    <div class="min-w-0 flex-1 basis-64">
      <label class="block text-[13px] font-medium" for="tp-max">Maximum lifetime</label>
      <p class="mt-0.5 text-[12px] text-faint">When set, every new token needs an expiry within it. Tokens that exist keep theirs (or none).</p>
    </div>
    <div>
      <div class="flex items-center gap-2">
        <input id="tp-max" class="input h-9 w-24" inputmode="numeric" placeholder="none" bind:value={maxInput} aria-invalid={!!maxErr} aria-describedby={maxErr ? 'tp-max-err' : undefined} />
        <span class="text-[12.5px] text-muted">days</span>
        <button class="btn-primary h-9" disabled={saving || !!maxErr || (maxInput === '' ? 0 : +maxInput) === maxDays}>{saving ? 'Saving…' : 'Save'}</button>
      </div>
      {#if maxErr}<p id="tp-max-err" class="mt-1 text-[12px] text-bad">{maxErr}</p>{/if}
    </div>
  </form>
  {/if}

  <div class="mt-6 flex flex-wrap items-end gap-3">
    <h3 class="min-w-0 flex-1 text-[14px] font-medium">Unused tokens</h3>
    <label class="flex items-center gap-2 text-[12.5px] text-muted">Idle for at least
      <select class="input h-8 w-28" bind:value={days}>
        {#each [30, 60, 90, 180] as d (d)}<option value={d}>{d} days</option>{/each}
      </select>
    </label>
  </div>
  {#if error}<ErrorState {error} retry={loadUnused} what="the unused tokens" compact class="mt-3" />{/if}
  {#if unused === null}
    {#if !error}<Skeleton rows={2} h="h-10" label="Loading unused tokens" class="mt-3" />{/if}
  {:else}
    <ul class="card mt-3 divide-y divide-line overflow-hidden" aria-label="Unused tokens">
      {#each unused as t (t.user + '/' + t.id)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3">
          <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="key" class="size-4" /></span>
          <span class="min-w-0 flex-1 basis-56">
            <span class="block truncate text-[13.5px] font-medium">{t.name} <span class="font-normal text-muted">of {t.user}</span></span>
            <span class="block text-[12px] text-faint"><span class="mono">{t.id}</span> · created {since(t.created)} · {t.last_used ? `last used ${ago(t.last_used)}` : 'never used'}{#if t.expires_at && !t.expired}{' '}· expires {new Date(t.expires_at).toLocaleDateString()}{/if}</span>
          </span>
          <span class="chip !text-[11px] {t.expired ? 'text-bad' : ''}">{t.expired ? 'expired' : `idle ${t.idle_days} days`}</span>
          <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad hover:bg-bad/10" onclick={() => { revoke = t; confirmOpen = true }}>Revoke</button>
        </li>
      {:else}
        <li class="px-5 py-6 text-center text-[13px] text-faint">Every token was used in the last {days} days.</li>
      {/each}
    </ul>
  {/if}
  <p class="mt-2 text-[12px] text-faint">Use is recorded at most once an hour. Tokens made before flotila recorded it count from their creation.</p>
</section>

<Modal bind:open={confirmOpen} title="Revoke “{revoke?.name}” of {revoke?.user}?">
  {#snippet children()}Anything that still uses this token stops working right away.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doRevoke} disabled={busy}>{busy ? 'Revoking…' : 'Revoke token'}</button>
  {/snippet}
</Modal>
