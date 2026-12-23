<script>
  // Own passkeys: add (the browser's passkey prompt), rename, remove. They
  // sign in without a password, and stand in for the 2FA code after one.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { createPasskey, passkeysSupported, cancelled } from '../lib/webauthn.js'
  import { toast } from '../lib/toast.svelte.js'

  let list = $state(null)
  let loadError = $state(null)
  async function load() { try { list = await api.passkeys(); loadError = null } catch (e) { loadError = e } }
  load()
  const supported = passkeysSupported()

  // add: name → browser prompt; a session older than 15 min asks for the password
  let addOpen = $state(false)
  let name = $state('')
  let password = $state('')
  let needPassword = $state(false)
  let busy = $state(false)
  let err = $state('')
  function openAdd() { name = guessName(); password = ''; needPassword = false; err = ''; addOpen = true }
  function guessName() {
    const ua = navigator.userAgent
    const os = /iPhone|iPad/.test(ua) ? 'iPhone' : /Android/.test(ua) ? 'Android' : /Mac/.test(ua) ? 'Mac' : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
    return os ? `${os} passkey` : ''
  }
  async function add(e) {
    e?.preventDefault()
    if (needPassword && !password) return
    busy = true; err = ''
    try {
      const { state, options } = await api.passkeyOptions()
      const cred = await createPasskey(options)
      await api.addPasskey({ ...cred, state, name: name.trim(), ...(needPassword ? { password } : {}) })
      toast('Passkey added')
      addOpen = false
      await load()
    } catch (e) {
      if (cancelled(e)) err = 'The browser prompt was cancelled.'
      else if (e.status === 403 && /password/.test(e.message) && !needPassword) { needPassword = true; err = '' }
      else err = e.message
    } finally { busy = false }
  }

  let renameOpen = $state(false)
  let editing = $state(null)
  let newName = $state('')
  function openRename(p) { editing = p; newName = p.name; err = ''; renameOpen = true }
  async function rename(e) {
    e?.preventDefault()
    if (!newName.trim()) return
    busy = true; err = ''
    try { await api.renamePasskey(editing.id, newName.trim()); renameOpen = false; await load() } catch (e) { err = e.message } finally { busy = false }
  }

  let delOpen = $state(false)
  function openDel(p) { editing = p; delOpen = true }
  async function del() {
    busy = true
    try { await api.deletePasskey(editing.id); toast('Passkey removed'); delOpen = false; await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card mt-6 p-6" aria-labelledby="h-pk">
  <div class="flex flex-wrap items-start gap-4">
    <div class="min-w-0 flex-1">
      <h2 id="h-pk" class="flex items-center gap-2 text-[15px] font-semibold">
        Passkeys
        {#if list?.length}<span class="chip !text-[11px] text-ok"><Icon name="fingerprint" class="size-3" />{list.length}</span>{/if}
      </h2>
      <p class="mt-1 text-[13px] text-muted">Sign in with your fingerprint, face or device PIN instead of a password. With two-factor sign-in on, a passkey also works in place of the code.</p>
    </div>
    <button type="button" class="btn-primary" onclick={openAdd} disabled={!supported || list === null}><Icon name="plus" class="size-3.5" />Add passkey</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={load} what="your passkeys" compact class="mt-3" />{/if}
  {#if !supported}
    <p class="mt-3 text-[12.5px] text-faint">This browser does not support passkeys.</p>
  {/if}
  {#if list?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as p (p.id)}
        <li class="flex flex-wrap items-center gap-3 px-3.5 py-2.5">
          <Icon name="fingerprint" class="size-4 text-muted" />
          <div class="min-w-0 flex-1">
            <p class="flex items-center gap-2 text-[13.5px] font-medium">{p.name}{#if p.synced}<span class="chip !text-[10.5px]" title="Synced across your devices by your password manager or platform">synced</span>{/if}</p>
            <p class="text-[12px] text-faint">Added {ago(p.created)}{p.last_used ? ` · used ${ago(p.last_used)}` : ' · never used'}</p>
          </div>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openRename(p)}>Rename</button>
          <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad hover:bg-bad/10" onclick={() => openDel(p)} aria-label="Remove passkey {p.name}"><Icon name="x" class="size-3.5" /></button>
        </li>
      {/each}
    </ul>
  {/if}
</section>

<Modal bind:open={addOpen} title="Add a passkey">
  {#snippet children()}
    <form id="pk-add" onsubmit={add} class="grid gap-3 text-ink">
      <p class="text-[13px] text-muted">Your browser asks where to keep it: this device, your phone, a security key or a password manager.</p>
      <div>
        <label for="pk-name" class="mb-1.5 block text-[13px] font-medium">Name</label>
        <input id="pk-name" class="input" bind:value={name} maxlength="64" placeholder="MacBook, YubiKey…" />
      </div>
      {#if needPassword}
        <div>
          <label for="pk-pw" class="mb-1.5 block text-[13px] font-medium">Password</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="pk-pw" class="input" type="password" bind:value={password} autocomplete="current-password" autofocus />
          <p class="mt-1.5 text-[12px] text-faint">You signed in a while ago; confirm it is you. Without a password, sign out and in again.</p>
        </div>
      {/if}
      {#if err}<p role="alert" class="text-[12.5px] text-bad">{err}</p>{/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (addOpen = false)}>Cancel</button>
    <button type="submit" form="pk-add" class="btn-primary" disabled={busy || (needPassword && !password)}>{busy ? 'Waiting for the browser…' : 'Continue'}</button>
  {/snippet}
</Modal>

<Modal bind:open={renameOpen} title="Rename passkey">
  {#snippet children()}
    <form id="pk-rename" onsubmit={rename} class="grid gap-3 text-ink">
      <!-- svelte-ignore a11y_autofocus -->
      <input class="input" bind:value={newName} maxlength="64" aria-label="Name" autofocus />
      {#if err}<p role="alert" class="text-[12.5px] text-bad">{err}</p>{/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (renameOpen = false)}>Cancel</button>
    <button type="submit" form="pk-rename" class="btn-primary" disabled={busy || !newName.trim()}>Save</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove passkey?">
  {#snippet children()}
    <p class="text-[13px] text-muted">{editing?.name} will not sign you in any more. Remove it from the device or password manager too.</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={del} disabled={busy}>Remove</button>
  {/snippet}
</Modal>
