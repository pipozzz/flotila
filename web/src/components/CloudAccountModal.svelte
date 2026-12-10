<script>
  // Add a Hetzner Cloud account (an API token of one project), or replace
  // the token of one. flotila checks the token with Hetzner before saving.
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), account = null, onsaved } = $props() // account: name to replace its token
  let name = $state('hetzner')
  let token = $state('')
  let saving = $state(false)
  let error = $state('')
  $effect(() => { if (open) { token = ''; error = ''; if (!account) name = 'hetzner' } })

  async function save(e) {
    e?.preventDefault()
    const n = account ?? name.trim()
    const ne = account ? '' : nameError(n, 'Name')
    if (ne) { error = ne; return }
    if (!token.trim()) { error = 'Paste an API token of the Hetzner Cloud project.'; return }
    saving = true; error = ''
    try {
      if (!account) {
        let exists = false
        try { await api.cloud(n); exists = true } catch {}
        if (exists) { error = `An account named ${n} already exists.`; return }
      }
      const c = await api.putCloud(n, { provider: 'hetzner', token: token.trim() })
      toast(account ? `Token of ${n} replaced` : `Cloud account ${n} added`)
      open = false
      onsaved?.(c)
    } catch (e2) { error = e2.message } finally { saving = false }
  }
</script>

<Modal bind:open title={account ? `Replace the token of ${account}` : 'Add a Hetzner Cloud account'}>
  <form id="cloud-form" class="space-y-4" onsubmit={save} novalidate>
    <p>One Hetzner Cloud project. In its console: Security → API tokens → Generate, with <b>Read & Write</b>. The token is checked with Hetzner, stored in Nomad Variables and never shown again.</p>
    {#if !account}
      <Field label="Name" id="c-name" hint="How autoscaling groups refer to it, e.g. the project's name.">
        <input id="c-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" />
      </Field>
    {/if}
    <Field label="API token" id="c-token">
      <input id="c-token" class="input mono" type="password" bind:value={token} autocomplete="off" />
    </Field>
    {#if error}<p role="alert" class="text-[13px] text-bad">{error}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="cloud-form" class="btn-primary" disabled={saving}>{saving ? 'Checking…' : account ? 'Replace' : 'Add account'}</button>
  {/snippet}
</Modal>
