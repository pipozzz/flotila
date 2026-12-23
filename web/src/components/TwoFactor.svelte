<script>
  // Own two-factor sign-in: set up with an authenticator app, recovery codes,
  // turn off. Only for a password session (the API refuses tokens).
  import ErrorState from './ErrorState.svelte'
  import qrcode from 'qrcode-generator'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let status = $state(null) // {enabled, recovery_left, has_password}
  let loadError = $state(null)
  async function load() { try { status = await api.totp(); loadError = null } catch (e) { loadError = e } }
  load()

  // step: 'scan' → 'codes'
  let open = $state(false)
  let step = $state('scan')
  let setup = $state(null) // {secret, url}
  let code = $state('')
  let busy = $state(false)
  let err = $state('')
  let codes = $state([])

  function qrSvg(text) {
    const q = qrcode(0, 'M')
    q.addData(text)
    q.make()
    // The wrapper is the image (role=img with a label); the svg is its picture.
    return q.createSvgTag({ cellSize: 4, margin: 2, scalable: true }).replace('<svg ', '<svg aria-hidden="true" ')
  }

  async function start() {
    busy = true; err = ''; code = ''
    try { setup = await api.totpSetup(); step = 'scan'; open = true } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function confirm(e) {
    e?.preventDefault()
    if (!code.trim()) return
    busy = true; err = ''
    try {
      codes = (await api.totpConfirm(code.trim())).recovery_codes
      step = 'codes'
      await load()
    } catch (e) { err = e.message } finally { busy = false }
  }

  // turn off / new recovery codes: both ask for a current code
  let askOpen = $state(false)
  let ask = $state('') // 'disable' | 'recovery'
  let askCode = $state('')
  function openAsk(what) { ask = what; askCode = ''; err = ''; askOpen = true }
  async function submitAsk(e) {
    e?.preventDefault()
    if (!askCode.trim()) return
    busy = true; err = ''
    try {
      if (ask === 'disable') {
        await api.totpDisable(askCode.trim())
        toast('Two-factor sign-in is off')
        askOpen = false
      } else {
        codes = (await api.totpRecovery(askCode.trim())).recovery_codes
        askOpen = false; step = 'codes'; open = true
      }
      await load()
    } catch (e) { err = e.message } finally { busy = false }
  }

  const codesText = $derived(codes.join('\n'))
  function download() {
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([`flotila recovery codes (${location.host})\nEach works once.\n\n${codesText}\n`], { type: 'text/plain' }))
    a.download = 'flotila-recovery-codes.txt'
    a.click()
    URL.revokeObjectURL(a.href)
  }
</script>

<section class="card mt-6 p-6" aria-labelledby="h-2fa">
  <div class="flex flex-wrap items-start gap-4">
    <div class="min-w-0 flex-1">
      <h2 id="h-2fa" class="flex items-center gap-2 text-[15px] font-semibold">
        Two-factor sign-in
        {#if status?.enabled}<span class="chip !text-[11px] text-ok"><Icon name="shield" class="size-3" />On</span>{/if}
      </h2>
      <p class="mt-1 text-[13px] text-muted">
        {#if status === null}{loadError ? '' : '…'}
        {:else if status.enabled}
          A code from your authenticator app is needed after your password.
          {status.recovery_left} recovery {status.recovery_left === 1 ? 'code' : 'codes'} left.
        {:else}
          Ask for a code from an authenticator app (1Password, Google Authenticator, Aegis…) after your password. API tokens and single sign-on are not affected.
        {/if}
      </p>
    </div>
    {#if status && !status.enabled}
      <button type="button" class="btn-primary" onclick={start} disabled={busy || !status.has_password}><Icon name="shield" class="size-3.5" />Set up</button>
    {:else if status?.enabled}
      <div class="flex gap-2">
        <button type="button" class="btn-ghost border border-line" onclick={() => openAsk('recovery')}>New recovery codes</button>
        <button type="button" class="btn-ghost border border-line text-bad hover:bg-bad/10" onclick={() => openAsk('disable')}>Turn off</button>
      </div>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={load} what="your two-factor settings" compact class="mt-3" />{/if}
  {#if status && !status.enabled && !status.has_password}
    <p class="mt-3 text-[12.5px] text-faint">Your account has no password (single sign-on or tokens only), so there is nothing to add a second factor to.</p>
  {/if}
</section>

<Modal bind:open title={step === 'scan' ? 'Set up two-factor sign-in' : 'Recovery codes'}>
  {#snippet children()}
    {#if step === 'scan' && setup}
      <form id="totp-form" onsubmit={confirm} class="grid gap-4 text-ink">
        <p class="text-[13px] text-muted">Scan this with your authenticator app, then enter the 6-digit code it shows.</p>
        <div class="mx-auto w-48 rounded-xl bg-white p-2 [&_svg]:h-auto [&_svg]:w-full" aria-label="QR code for your authenticator app" role="img">{@html qrSvg(setup.url)}</div>
        <div>
          <p class="text-[12px] text-faint">Can't scan? Enter this key:</p>
          <div class="mt-1 flex items-center gap-1 rounded-lg bg-surface-2 px-3 py-1.5">
            <code class="mono min-w-0 flex-1 break-all text-[12.5px]">{setup.secret.match(/.{1,4}/g).join(' ')}</code>
            <Copy text={setup.secret} label="Copy key" />
          </div>
        </div>
        <div>
          <label for="totp-code" class="mb-1.5 block text-[13px] font-medium">Code</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="totp-code" class="input mono text-center text-[18px] tracking-[.3em]" bind:value={code} autocomplete="one-time-code" inputmode="numeric" maxlength="7" placeholder="123456" autofocus aria-invalid={!!err} />
          {#if err}<p role="alert" class="mt-1.5 text-[12.5px] text-bad">{err}</p>{/if}
        </div>
      </form>
    {:else if step === 'codes'}
      <div class="grid gap-4 text-ink">
        <p class="text-[13px] text-muted">If you lose your phone, each of these signs you in once instead of a code. Keep them somewhere safe: they are not shown again.</p>
        <ol class="mono grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-xl bg-surface-2 px-5 py-4 text-[13.5px]">
          {#each codes as c (c)}<li>{c}</li>{/each}
        </ol>
        <div class="flex gap-2">
          <button type="button" class="btn-ghost border border-line" onclick={download}><Icon name="download" class="size-3.5" />Download</button>
          <span class="inline-flex items-center gap-1 text-[12.5px] text-muted"><Copy text={codesText} label="Copy codes" />Copy</span>
        </div>
      </div>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if step === 'scan'}
      <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
      <button type="submit" form="totp-form" class="btn-primary" disabled={busy || !code.trim()}>{busy ? 'Checking…' : 'Turn on'}</button>
    {:else}
      <button type="button" class="btn-primary" onclick={() => (open = false)}>I saved them</button>
    {/if}
  {/snippet}
</Modal>

<Modal bind:open={askOpen} title={ask === 'disable' ? 'Turn off two-factor sign-in?' : 'New recovery codes'}>
  {#snippet children()}
    <form id="totp-ask" onsubmit={submitAsk} class="grid gap-3 text-ink">
      <p class="text-[13px] text-muted">
        {ask === 'disable' ? 'Your password alone will sign you in again. Confirm with a current code (or a recovery code).' : 'The old recovery codes stop working. Confirm with a current code from your app.'}
      </p>
      <!-- svelte-ignore a11y_autofocus -->
      <input class="input mono text-center text-[18px] tracking-[.3em]" bind:value={askCode} autocomplete="one-time-code" maxlength="11" placeholder="123456" aria-label="Code" autofocus aria-invalid={!!err} />
      {#if err}<p role="alert" class="text-[12.5px] text-bad">{err}</p>{/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (askOpen = false)}>Cancel</button>
    <button type="submit" form="totp-ask" class="{ask === 'disable' ? 'btn-danger' : 'btn-primary'}" disabled={busy || !askCode.trim()}>{busy ? '…' : ask === 'disable' ? 'Turn off' : 'Replace codes'}</button>
  {/snippet}
</Modal>
