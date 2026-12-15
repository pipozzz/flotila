<script>
  // API tokens of one user: list, create (secret shown once), revoke.
  // base is /api/me/tokens or /api/users/<name>/tokens.
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { since } from '../lib/format.js'
  import { roles, segRe } from '../lib/forms.js'
  import { fleet } from '../lib/data.svelte.js'
  import TagInput from './form/TagInput.svelte'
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
  const projectErr = (p) => !segRe.test(p) ? 'Not a valid project name.' : ''

  async function load() {
    try { tokens = await api.tokens(base); error = '' } catch (e) { error = e.message; tokens ??= [] }
  }
  $effect(() => { base; fresh = null; load() })

  async function create(e) {
    e.preventDefault()
    if (!name.trim()) return
    creating = true
    try {
      const r = await api.createToken(base, name.trim(), limit ? { projects: limProjects, role: limRole } : {})
      fresh = { name: r.name, token: r.token, limited: !!(r.projects?.length || r.role) }
      name = ''; limit = false; limProjects = []; limRole = ''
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
  <button class="btn-primary" disabled={creating || !name.trim()}><Icon name="plus" class="size-3.5" />{creating ? 'Creating…' : 'Create token'}</button>
  <label class="flex w-full items-center gap-2 text-[12.5px] text-muted">
    <input type="checkbox" bind:checked={limit} />Limit to projects or a lower role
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
    <p class="mt-2 text-[12px] text-muted">Send it as <code class="mono">Authorization: Bearer …</code>. It acts with this user's role{#if fresh.limited}, within its limits{/if}.</p>
  </div>
{/if}

{#if error}<p class="mt-3 text-[13px] text-bad">{error}</p>{/if}

<ul class="mt-4 divide-y divide-line overflow-hidden rounded-xl border border-line" aria-label="API tokens" aria-busy={tokens === null}>
  {#if tokens === null}
    <li class="px-4 py-4 text-[13px] text-faint">Loading…</li>
  {:else}
    {#each tokens as t (t.id)}
      <li class="flex items-center gap-3 px-4 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="key" class="size-4" /></span>
        <span class="min-w-0 flex-1">
          <span class="block truncate text-[13.5px] font-medium">{t.name}</span>
          <span class="block text-[12px] text-faint"><span class="mono">{t.id}</span> · created <span title={new Date(t.created).toLocaleString()}>{since(t.created)}</span>{#if t.projects?.length} · only {t.projects.join(', ')}{/if}{#if t.role} · at most {t.role}{/if}</span>
        </span>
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
