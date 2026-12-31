<script>
  // Which machine flotila makes for a database server of shared storage:
  // account, location and size. Network, image and SSH keys follow from the
  // account (GET /api/shared-storage/clouds/{name}).
  import Field from './form/Field.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { providers } from '../lib/autoscaling.js'
  import { plural } from '../lib/plural.js'

  let { accounts, disabled = false, pick = $bindable(null), price = $bindable('') } = $props()
  // svelte-ignore state_referenced_locally (the first one is only where it starts)
  let cloud = $state(accounts[0]?.name ?? '')
  let offer = $state(null)
  let error = $state('')
  let location = $state('')
  let type = $state('')

  $effect(() => {
    const name = cloud
    offer = null; error = ''
    api.storageCloud(name)
      .then((o) => { if (name === cloud) { offer = o; location = o.location } })
      .catch((e) => { if (name === cloud) error = e.message })
  })
  const provider = $derived(accounts.find((a) => a.name === cloud)?.provider ?? 'hetzner')
  const types = $derived((offer?.types ?? []).filter((t) => t.prices[location] != null).sort((a, b) => a.prices[location] - b.prices[location]))
  // The cheapest that is enough, until something else is chosen.
  const chosen = $derived(types.find((t) => t.name === type) ?? types[0])
  const money = (t) => { const v = t?.prices[location]; return v ? `${t.currency === 'USD' ? '$' : '€'}${v.toFixed(2)}` : '' }
  $effect(() => {
    pick = offer && chosen ? { cloud, location, type: chosen.name } : null
    price = money(chosen)
  })
</script>

{#if accounts.length > 1}
  <Field label="Cloud account" id="sc-ac">
    <select id="sc-ac" class="input" bind:value={cloud} {disabled}>
      {#each accounts as a (a.name)}<option value={a.name}>{a.name} ({providers[a.provider]?.name ?? a.provider})</option>{/each}
    </select>
  </Field>
{/if}
{#if error}
  <p role="alert" class="text-[12.5px] text-bad">{error}</p>
{:else if !offer}
  <p role="status" class="inline-flex items-center gap-1.5 text-[13px] text-muted"><Icon name="rotate" class="size-3.5 animate-spin" />Asking {providers[provider]?.name ?? provider}…</p>
{:else}
  <div class="grid gap-4">
    <Field label="Location" id="sc-lo" hint="Near the nodes: every write waits for the database.">
      <select id="sc-lo" class="input" bind:value={location} {disabled}>
        {#each offer.locations as l (l.name)}<option value={l.name}>{l.title} ({l.name}){l.nodes ? ` · ${plural(l.nodes, 'cluster server')}` : ''}</option>{/each}
      </select>
    </Field>
    <Field label="Size" id="sc-ty" hint="The smallest is enough to start with.">
      <select id="sc-ty" class="input" value={chosen?.name} onchange={(e) => (type = e.currentTarget.value)} {disabled}>
        {#each types as t (t.name)}<option value={t.name}>{t.name} · {t.cores} CPU · {t.memory_gb} GB{money(t) ? ` · ${money(t)}` : ''}</option>{/each}
      </select>
    </Field>
  </div>
  <p class="text-[12.5px] text-muted">In the cluster's network <span class="mono">{offer.network}</span>. {offer.ssh_keys.length ? `SSH access with the account's keys: ${offer.ssh_keys.join(', ')}.` : `The account has no SSH key, so ${providers[provider]?.name ?? provider} mails you a root password.`}</p>
{/if}
