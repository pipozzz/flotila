<script>
  // Add a cloud account (the API token of a Hetzner Cloud project or a
  // DigitalOcean team), or replace the token of one. flotila checks the
  // token with the provider before saving; it is never shown again.
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'
  import { providers } from '../lib/autoscaling.js'
  import { onOpen } from '../lib/follow.svelte.js'

  // account: name to replace its token; accountProvider: its provider.
  let { open = $bindable(false), account = null, accountProvider = 'hetzner', onsaved } = $props()
  let provider = $state('hetzner')
  let name = $state('hetzner')
  let token = $state('')
  let saving = $state(false)
  let error = $state('')
  onOpen(() => open, () => { token = ''; error = ''; if (!account) { provider = 'hetzner'; name = 'hetzner' } })
  const p = $derived(account ? accountProvider : provider)
  function pick(v) {
    if (name === provider || !name.trim()) name = v // keep a name the user typed
    provider = v
  }

  const help = {
    hetzner: 'One Hetzner Cloud project. In its console: Security → API tokens → Generate, with Read & Write.',
    digitalocean: 'One DigitalOcean team. In its control panel: API → Tokens → Generate New Token, with full access or the droplet, VPC, SSH key, tag, region, size and image scopes (create, read, delete for droplets and tags).',
  }

  async function save(e) {
    e?.preventDefault()
    const n = account ?? name.trim()
    const ne = account ? '' : nameError(n, 'Name')
    if (ne) { error = ne; return }
    if (!token.trim()) { error = `Paste an API token of the ${p === 'digitalocean' ? 'DigitalOcean team' : 'Hetzner Cloud project'}.`; return }
    saving = true; error = ''
    try {
      if (!account) {
        let exists = false
        try { await api.cloud(n); exists = true } catch {}
        if (exists) { error = `An account named ${n} already exists.`; return }
      }
      const c = await api.putCloud(n, { provider: p, token: token.trim() })
      token = ''
      toast(account ? `Token of ${n} replaced` : `Cloud account ${n} added`)
      open = false
      onsaved?.(c)
    } catch (e2) { error = e2.message } finally { saving = false }
  }
</script>

<Modal bind:open title={account ? `Replace the token of ${account}` : 'Add a cloud account'}>
  <form id="cloud-form" class="space-y-4" onsubmit={save} novalidate>
    {#if !account}
      <fieldset>
        <legend class="mb-1.5 text-[13px] font-medium">Provider</legend>
        <div class="grid gap-2 sm:grid-cols-2">
          {#each Object.entries(providers) as [key, pr] (key)}
            <label class="flex cursor-pointer items-center gap-2.5 rounded-lg border px-3 py-2.5 text-[13.5px] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-accent {provider === key ? 'border-accent bg-accent/[.06]' : 'border-line hover:border-line-strong'}">
              <input type="radio" class="sr-only" name="cloud-provider" value={key} checked={provider === key} onchange={() => pick(key)} />
              <span class="flex size-7 items-center justify-center rounded-md text-[10.5px] font-bold" style="background: color-mix(in srgb, {pr.color} 12%, transparent); color: {pr.color}" aria-hidden="true">{pr.short}</span>
              <span class="font-medium">{pr.name}</span>
            </label>
          {/each}
        </div>
      </fieldset>
    {/if}
    <p>{help[p]} The token is checked with {providers[p].name}, stored in Nomad Variables and never shown again.</p>
    {#if !account}
      <Field label="Name" id="c-name" hint="How autoscaling groups refer to it, e.g. the project's or team's name.">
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
