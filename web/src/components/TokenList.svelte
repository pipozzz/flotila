<script>
  // API tokens of one user: list (last used, expiry), create (secret shown
  // once, with an expiry; required when the cluster sets a maximum
  // lifetime), IP allowlists, scopes, revoke. base is /api/me/tokens or
  // /api/users/<name>/tokens.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { since, ago } from '../lib/format.js'
  import { roles, segRe, ipRangeError, tokenScopes } from '../lib/forms.js'
  import { fleet } from '../lib/data.svelte.js'
  import TagInput from './form/TagInput.svelte'
  import TokenUsage from './TokenUsage.svelte'
  import { toast } from '../lib/toast.svelte.js'

  let { base, onchange = () => {} } = $props()
  let tokens = $state(null)
  let error = $state('')
  let name = $state('')
  let creating = $state(false)
  let fresh = $state(null) // { name, token } right after creation
  let revoke = $state(null)
  let confirmOpen = $state(false)
  let busy = $state(false)
  // Optional limits: only these projects (elsewhere nothing), at most this role.
  let limit = $state(false)
  let limProjects = $state([])
  let limRole = $state('')
  let limIPs = $state([])
  let limScopes = $state([])
  const projectErr = (p) => !segRe.test(p) ? 'Not a valid project name.' : ''
  const ipErr = ipRangeError
  // Editing a token's allowlist.
  let ipsOf = $state(null)
  let ipsOpen = $state(false)
  let ipsDraft = $state([])
  function editIPs(t) { ipsOf = t; ipsDraft = [...(t.allow_ips ?? [])]; ipsOpen = true }
  async function saveIPs(e) {
    e.preventDefault()
    busy = true
    try {
      const r = await api.setTokenAllowIPs(base, ipsOf.id, ipsDraft)
      toast(r.allow_ips?.length ? `“${r.name}” works only from ${r.allow_ips.length === 1 ? r.allow_ips[0] : `${r.allow_ips.length} ranges`}` : `“${r.name}” works from anywhere`)
      ipsOpen = false
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  // Narrowing a token to what it used (its usage's suggestion).
  async function narrow(t, body) {
    try {
      await api.narrowToken(base, t.id, body)
      toast(`“${t.name}” narrowed to what it used`)
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad', 6000); throw e }
  }
  // Expiry: the cluster's maximum (0 = none) limits the choices.
  let maxDays = $state(0)
  let expires = $state('90d')
  const lifetimes = [['7d', '7 days'], ['30d', '30 days'], ['90d', '90 days'], ['365d', '1 year']]
  const choices = $derived([
    ...(maxDays ? [] : [['', 'No expiry']]),
    ...lifetimes.filter(([v]) => !maxDays || parseInt(v) <= maxDays),
    ...(maxDays && !lifetimes.some(([v]) => parseInt(v) === maxDays) ? [[`${maxDays}d`, `${maxDays} days (the maximum)`]] : []),
  ])
  $effect(() => { if (!choices.some(([v]) => v === expires)) expires = choices.findLast(([v]) => v)?.[0] ?? '' })
  api.tokenSettings().then((r) => { maxDays = r.max_days ?? 0 }).catch(() => {})
  const daysLeft = (t) => Math.ceil((new Date(t) - Date.now()) / 864e5)
  const expired = (t) => t.expires_at && new Date(t.expires_at) <= Date.now()

  async function load() {
    try { tokens = await api.tokens(base); error = '' } catch (e) { error = e }
  }
  $effect(() => { base; fresh = null; load() })

  async function create(e) {
    e.preventDefault()
    if (!name.trim()) return
    creating = true
    try {
      const opts = { ...(limit ? { projects: limProjects, role: limRole, allow_ips: limIPs, scopes: limScopes } : {}), ...(expires ? { expires_in: expires } : {}) }
      const r = await api.createToken(base, name.trim(), opts)
      fresh = { name: r.name, token: r.token, limited: !!(r.projects?.length || r.role || r.allow_ips?.length || r.scopes?.length), scopes: r.scopes ?? [], expires: r.expires_at }
      name = ''; limit = false; limProjects = []; limRole = ''; limIPs = []; limScopes = []
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { creating = false }
  }
  async function doRevoke() {
    busy = true
    try {
      await api.revokeToken(base, revoke.id)
      toast(`Token “${revoke.name}” revoked`)
      confirmOpen = false
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<form onsubmit={create} class="flex flex-wrap gap-2">
  <label class="sr-only" for="tk-name-{base}">Token name</label>
  <input id="tk-name-{base}" class="input min-w-0 flex-1" bind:value={name} maxlength="60" placeholder="What is it for? e.g. GitHub Actions" autocomplete="off" />
  <label class="sr-only" for="tk-exp-{base}">Expires</label>
  <select id="tk-exp-{base}" class="input h-9 w-40" bind:value={expires} title={maxDays ? `Tokens live at most ${maxDays} days on this cluster` : 'When the token stops working'}>
    {#each choices as [v, label] (v)}<option value={v}>{v ? `Expires in ${label}` : label}</option>{/each}
  </select>
  <button class="btn-primary" disabled={creating || !name.trim()}><Icon name="plus" class="size-3.5" />{creating ? 'Creating…' : 'Create token'}</button>
  <label class="flex w-full items-center gap-2 text-[12.5px] text-muted">
    <input type="checkbox" bind:checked={limit} />Limit to projects, a lower role, addresses or scopes
  </label>
  {#if limit}
    <div class="grid w-full gap-3 rounded-lg border border-line p-3 sm:grid-cols-[minmax(0,1fr)_10rem]">
      <div>
        <label class="mb-1 block text-[12.5px] font-medium" for="tk-proj-{base}">Projects</label>
        <TagInput id="tk-proj-{base}" bind:values={limProjects} mono placeholder={fleet.projects[0]?.name ?? 'shop'} validate={projectErr} />
        <p class="mt-1 text-[12px] text-faint">Empty = every project the user has. With projects, the token sees nothing else.</p>
      </div>
      <div>
        <label class="mb-1 block text-[12.5px] font-medium" for="tk-role-{base}">At most</label>
        <select id="tk-role-{base}" class="input h-9 w-full" bind:value={limRole}>
          <option value="">The user's role</option>
          {#each roles as r (r.value)}<option value={r.value}>{r.title}</option>{/each}
        </select>
      </div>
      <div class="sm:col-span-2">
        <label class="mb-1 block text-[12.5px] font-medium" for="tk-ips-{base}">Allowed addresses</label>
        <TagInput id="tk-ips-{base}" bind:values={limIPs} mono max={20} placeholder="203.0.113.0/24" validate={ipErr} />
        <p class="mt-1 text-[12px] text-faint">Empty = anywhere. With addresses or CIDR ranges (up to 20), a request from elsewhere is refused (403) and audited.</p>
      </div>
      <fieldset class="sm:col-span-2">
        <legend class="mb-1 block text-[12.5px] font-medium">Scopes</legend>
        <div class="grid gap-1.5 sm:grid-cols-2">
          {#each tokenScopes as sc (sc.value)}
            <label class="flex items-start gap-2 text-[12.5px]">
              <input type="checkbox" class="mt-0.5" value={sc.value} bind:group={limScopes} />
              <span><span class="font-medium">{sc.title}</span> <span class="text-faint">{sc.sub}</span></span>
            </label>
          {/each}
        </div>
        <p class="mt-1 text-[12px] text-faint">None = everything the role allows. Read comes with any scope; e.g. Deploy alone deploys but cannot read logs, open a shell or change env. Scopes never raise the role.</p>
      </fieldset>
    </div>
  {/if}
</form>

{#if fresh}
  <div class="mt-4 animate-rise rounded-xl border border-accent/40 bg-accent/[.07] p-4" role="status">
    <p class="flex items-center gap-2 text-[13px] font-medium"><Icon name="key" class="size-4 text-accent" />Token “{fresh.name}” created. Copy it now; it is not shown again.</p>
    <div class="mt-3 flex items-center gap-2 rounded-lg border border-line bg-surface py-1 pl-3 pr-1">
      <code class="mono min-w-0 flex-1 break-all text-[12.5px]">{fresh.token}</code>
      <Copy text={fresh.token} label="Copy token" />
    </div>
    <p class="mt-2 text-[12px] text-muted">Send it as <code class="mono">Authorization: Bearer …</code>. It acts with this user's role{#if fresh.limited}, within its limits{/if}{#if fresh.scopes.length}, only for {fresh.scopes.join(', ')}{/if}{#if fresh.expires}, until {new Date(fresh.expires).toLocaleString()}{/if}.</p>
  </div>
{/if}

{#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}

<ul class="mt-4 divide-y divide-line overflow-hidden rounded-xl border border-line" aria-label="API tokens" aria-busy={tokens === null}>
  {#if tokens === null}
    <li class="px-4 py-4 text-[13px] text-faint">{#if error}Not loaded.{:else}<Skeleton kind="lines" rows={2} />{/if}</li>
  {:else}
    {#each tokens as t (t.id)}
      <li class="flex flex-wrap items-center gap-3 px-4 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="key" class="size-4" /></span>
        <span class="row-text">
          <span class="block truncate text-[13.5px] font-medium">{t.name}</span>
          <span class="block text-[12px] text-faint"><span class="mono">{t.id}</span> · created <span title={new Date(t.created).toLocaleString()}>{since(t.created)}</span>{#if t.projects?.length}{' '}· only {t.projects.join(', ')}{/if}{#if t.role}{' '}· at most {t.role}{/if}{#if t.scopes?.length}{' '}· <span title="Scopes: what the token may do">scopes {t.scopes.join(', ')}</span>{/if}{#if t.allow_ips?.length}{' '}· <span class="mono" title="Only from {t.allow_ips.join(', ')}">from {t.allow_ips.length === 1 ? t.allow_ips[0] : `${t.allow_ips[0]} +${t.allow_ips.length - 1}`}</span>{/if}
            · {#if t.last_used}<span title={new Date(t.last_used).toLocaleString()}>used {ago(t.last_used)}</span>{:else}not used yet{/if}</span>
        </span>
        {#if expired(t)}
          <span class="chip !text-[11px] text-bad" title="Expired {new Date(t.expires_at).toLocaleString()}; it is refused">expired</span>
        {:else if t.expires_at}
          <span class="chip !text-[11px] {daysLeft(t.expires_at) <= 7 ? 'text-warn' : ''}" title="Expires {new Date(t.expires_at).toLocaleString()}">expires in {daysLeft(t.expires_at)} {daysLeft(t.expires_at) === 1 ? 'day' : 'days'}</span>
        {:else}
          <span class="text-[12px] text-faint">no expiry</span>
        {/if}
        <TokenUsage usage={t.usage} name={t.name} onnarrow={(b) => narrow(t, b)} />
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => editIPs(t)} title="Addresses this token may be used from" aria-label="Allowed addresses of {t.name}"><Icon name="shield" class="size-3.5" />IPs</button>
        <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad hover:bg-bad/10" onclick={() => { revoke = t; confirmOpen = true }}>Revoke</button>
      </li>
    {:else}
      <li class="px-4 py-6 text-center text-[13px] text-faint">No tokens yet. Tokens act with the role of their user; use them for CI and scripts.</li>
    {/each}
  {/if}
</ul>

<Modal bind:open={confirmOpen} title="Revoke “{revoke?.name}”?">
  {#snippet children()}Anything that uses this token stops working right away.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doRevoke} disabled={busy}>{busy ? 'Revoking…' : 'Revoke token'}</button>
  {/snippet}
</Modal>

<Modal bind:open={ipsOpen} title="Allowed addresses of “{ipsOf?.name}”">
  {#snippet children()}
    <form id="tk-ips-form-{base}" onsubmit={saveIPs} novalidate>
      <label class="mb-1 block text-[12.5px] font-medium" for="tk-ips-edit-{base}">Addresses or CIDR ranges</label>
      <TagInput id="tk-ips-edit-{base}" bind:values={ipsDraft} mono max={20} placeholder="203.0.113.0/24" validate={ipErr} />
      <p class="mt-2 text-[12px] text-faint">Empty = anywhere. Requests from other addresses get 403 and an audit entry. The address is the client's as the edge saw it; <code class="mono">X-Forwarded-For</code> counts only from trusted proxies.</p>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (ipsOpen = false)}>Cancel</button>
    <button type="submit" form="tk-ips-form-{base}" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
