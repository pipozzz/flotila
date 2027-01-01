<script>
  // The database's own users: those of the apps that link with a role
  // (a link's role) and those the project's admin made by hand (a BI
  // tool, a person), whose password is shown once at create and rotate.
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { db } = $props()
  let v = $state(null)
  let name = $state('')
  let role = $state('readonly')
  let schema = $state('')
  let rotateWithDb = $state(false)
  let busy = $state('')
  let made = $state(null)
  let madeOpen = $state(false)
  let drop = $state(null)
  let dropOpen = $state(false)

  function load() {
    return api.dbUsers(db).then((r) => (v = r)).catch(() => {})
  }
  $effect(() => {
    db
    load()
  })
  const roles = { owner: 'owner', readwrite: 'read and write', readonly: 'read only' }
  const links = $derived((v?.users ?? []).filter((u) => !u.manual))
  const manual = $derived((v?.users ?? []).filter((u) => u.manual))
  const admin = $derived(can.admin(db))

  async function create(ev) {
    ev.preventDefault()
    busy = 'new'
    try {
      made = { ...(await api.createDbUser(db, { user: name.trim(), role, schema: schema.trim() || undefined, rotate_with_addon: rotateWithDb })), title: 'User created' }
      madeOpen = true
      name = ''; schema = ''; rotateWithDb = false
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  async function rotate(u) {
    busy = u.user
    try {
      made = { ...(await api.rotateDbUser(db, u.user)), title: 'New password' }
      madeOpen = true
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  async function remove() {
    const u = drop
    dropOpen = false
    busy = u.user
    try { await api.deleteDbUser(db, u.user); toast(`${u.user} dropped`); await load() }
    catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
</script>

{#if v?.supported}
  <section class="card p-5" aria-labelledby="h-dbu">
    <div>
      <h2 id="h-dbu" class="inline text-[14px] font-semibold">Database users</h2>
      <HelpLink class="ml-1" key="db.users" />
    </div>

    <h3 class="mt-3 text-[12.5px] font-medium text-muted">Per app</h3>
    {#if links.length}
      <ul class="mt-1 divide-y divide-line text-[13px]">
        {#each links as u (u.user)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
            <a class="font-medium hover:underline" href={href.app(u.app)}>{u.app.split('--').pop()}</a>
            <span class="mono text-[12px] text-faint">{u.user}</span>
            {#if u.database}<span class="text-[12px] text-muted">database <span class="mono">{u.database}</span></span>{/if}
            <span class="ml-auto rounded bg-surface-2 px-1.5 py-0.5 text-[12px] {u.role === 'owner' ? 'text-accent' : 'text-muted'}">{roles[u.role] ?? u.role}</span>
          </li>
        {/each}
      </ul>
      <p class="mt-2 text-[12px] text-faint">Other linked apps use the shared user <span class="mono">{v.shared_user}</span>.</p>
    {:else}
      <p class="mt-1 text-[13px] text-muted">Every linked app uses the shared user <span class="mono">{v.shared_user}</span>. Give a link a role (app → Edit → Add-ons → User) for a user of its own with only the rights it needs.</p>
    {/if}

    <h3 class="mt-4 text-[12.5px] font-medium text-muted">Made by hand</h3>
    <ul class="mt-1 divide-y divide-line rounded-lg border border-line text-[12.5px]">
      {#each manual as u (u.user)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
          <span class="mono font-medium">{u.user}</span>
          <span class="chip !text-[11px] {u.role === 'owner' ? 'text-accent' : u.role === 'readwrite' ? 'text-warn' : ''}">{roles[u.role] ?? u.role}</span>
          {#if u.schema}<span class="text-muted">schema <span class="mono">{u.schema}</span></span>{/if}
          {#if u.rotate_with_addon}<span class="text-faint" title="The database's password rotation gives it a new password too">rotates with the database</span>{/if}
          <span class="text-muted">{u.by ? `${u.by} · ` : ''}{u.created ? ago(u.created) : ''}{u.rotated ? ` · rotated ${ago(u.rotated)}` : ''}</span>
          {#if admin}
            <span class="ml-auto flex gap-1">
              <button type="button" class="btn-ghost h-7 px-2 text-[12px]" disabled={busy === u.user} onclick={() => rotate(u)}>Rotate</button>
              <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" disabled={busy === u.user} onclick={() => { drop = u; dropOpen = true }}>Delete</button>
            </span>
          {/if}
        </li>
      {:else}
        <li class="px-3 py-2.5 text-faint">None. {admin ? 'Make one for a tool or a person that is not an app of the cluster.' : ''}</li>
      {/each}
    </ul>
    {#if admin}
      <form class="mt-3 flex flex-wrap items-end gap-2" onsubmit={create}>
        <label class="text-[12px] text-muted">Name
          <input class="input mono mt-1 block h-8 w-40" bind:value={name} required maxlength="31" pattern="[a-z][a-z0-9_]*" placeholder="metabase" />
        </label>
        <label class="text-[12px] text-muted">Role
          <select class="input mt-1 block h-8 w-32" bind:value={role}>
            <option value="readonly">readonly</option>
            <option value="readwrite">readwrite</option>
            <option value="owner">owner</option>
          </select>
        </label>
        {#if v.kind === 'postgres'}
          <label class="text-[12px] text-muted">Schema <span class="text-faint">optional</span>
            <input class="input mono mt-1 block h-8 w-32" bind:value={schema} maxlength="63" placeholder="public" disabled={role === 'owner'} />
          </label>
        {/if}
        <label class="flex h-8 items-center gap-1.5 text-[12px] text-muted"><input type="checkbox" bind:checked={rotateWithDb} />Rotate with the database</label>
        <button type="submit" class="btn-outline h-8 text-[12.5px]" disabled={busy === 'new'}><Icon name="key" class="size-3.5" />Create</button>
      </form>
    {/if}
  </section>
{/if}

<Modal bind:open={madeOpen} wide title={made?.title ?? ''}>
  {#if made}
    <p class="text-[13.5px] text-muted">The password is shown only now. <span class="mono">{made.user.user}</span> ({made.user.role}{made.user.schema ? `, schema ${made.user.schema}` : ''}).</p>
    <dl class="mt-3 grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1.5 text-[13px]">
      <dt class="text-muted">User</dt><dd class="mono flex items-center gap-1">{made.user.user}<Copy text={made.user.user} /></dd>
      <dt class="text-muted">Password</dt><dd class="mono flex items-center gap-1 break-all">{made.password}<Copy text={made.password} /></dd>
      {#if made.connection?.database}<dt class="text-muted">Database</dt><dd class="mono">{made.connection.database}</dd>{/if}
      {#if made.connection?.url}<dt class="text-muted">In-cluster</dt><dd class="mono flex items-center gap-1 break-all">{made.connection.url}<Copy text={made.connection.url} /></dd>{/if}
    </dl>
    <p class="mt-3 text-[12.5px] text-faint">From your machine, through a tunnel: <span class="mono">flotila proxy {db.replaceAll('--', '/')}</span>, then connect to 127.0.0.1 with these.</p>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (madeOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={dropOpen} title="Delete the user">
  {#if drop}
    <p class="text-[13.5px] text-muted"><span class="mono">{drop.user}</span> is dropped and its open sessions end now. What it owned goes to the shared user <span class="mono">{v?.shared_user}</span>.</p>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (dropOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Delete</button>
  {/snippet}
</Modal>
