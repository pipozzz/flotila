<script>
  // Temporary database credentials: your own user for 15 minutes to a
  // day (readonly; readwrite for the project's admins), its password
  // shown once, dropped with its sessions on expiry or revoke.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import DatabasePicker from './DatabasePicker.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { db, kind } = $props()
  let list = $state(null)
  let error = $state('')
  let database = $state(null)
  let role = $state('readonly')
  let ttl = $state(60)
  let reason = $state('')
  let busy = $state('')
  let made = $state(null)
  let madeOpen = $state(false)
  const ttls = [[15, '15 min'], [60, '1 hour'], [240, '4 hours'], [480, '8 hours'], [1440, '1 day']]

  async function load() {
    try { list = await api.tempCredentials(db); error = '' } catch (e) { error = e }
  }
  load()
  async function create(ev) {
    ev.preventDefault()
    busy = 'new'
    try {
      made = await api.createTempCredential(db, { role, ttl_minutes: +ttl, reason: reason.trim(), database: database || undefined })
      madeOpen = true
      reason = ''
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  async function revoke(c) {
    busy = c.user
    try { await api.revokeTempCredential(db, c.user); toast(`${c.user} revoked`); await load() }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const left = (t) => {
    const m = Math.max(0, Math.round((Date.parse(t) - Date.now()) / 60000))
    return m >= 90 ? `${Math.round(m / 60)} h left` : `${m} min left`
  }
  const connectCmd = $derived(`flotila addon connect ${db.replaceAll('--', '/')}${database ? ` -database ${database}` : ''}`)
</script>

<section class="card p-5" aria-labelledby="h-tmp">
  <h2 id="h-tmp" class="text-[14px] font-semibold">Temporary credentials</h2>
  <p class="mt-1 text-[12.5px] text-muted">Your own database user for a while instead of the app's password. Dropped when it expires, with its open sessions. From a terminal: <span class="mono">{connectCmd}</span><Copy text={connectCmd} label="Copy command" /></p>
  {#if error}<ErrorState error={error} retry={() => load()} what="the credentials" compact class="mt-2" />{/if}
  <ul class="mt-3 divide-y divide-line rounded-lg border border-line" aria-busy={list === null}>
    {#if list === null}
      {#if error}<li class="px-3 py-2 text-[12.5px] text-faint">Not loaded.</li>{:else}<li class="h-10 animate-pulse bg-surface-2"></li>{/if}
    {:else}
      {#each list as c (c.user)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-[12.5px]">
          <span class="mono font-medium">{c.user}</span>
          <span class="chip !text-[11px] {c.role === 'readwrite' ? 'text-warn' : ''}">{c.role}</span>
          {#if c.database}<span class="chip !text-[11px]" title="Database">{c.database}</span>{/if}
          <span class="text-muted">{c.by} · {ago(c.created)}</span>
          {#if c.reason}<span class="min-w-0 truncate text-faint" title={c.reason}>“{c.reason}”</span>{/if}
          <span class="ml-auto text-muted" title={new Date(c.expires).toLocaleString()}>{left(c.expires)}</span>
          <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" disabled={busy === c.user} onclick={() => revoke(c)}>Revoke</button>
        </li>
      {:else}
        <li class="px-3 py-2.5 text-[12.5px] text-faint">None active.</li>
      {/each}
    {/if}
  </ul>
  <form class="mt-3 flex flex-wrap items-end gap-2" onsubmit={create}>
    <DatabasePicker id={db} {kind} bind:value={database} field="tmp-db" label />
    <label class="text-[12px] text-muted">Role
      <select class="input mt-1 block h-8 w-32" bind:value={role}>
        <option value="readonly">readonly</option>
        <option value="readwrite" disabled={!can.admin(db)}>readwrite{can.admin(db) ? '' : ' (admins)'}</option>
      </select>
    </label>
    <label class="text-[12px] text-muted">For
      <select class="input mt-1 block h-8 w-28" bind:value={ttl}>{#each ttls as [m, l] (m)}<option value={m}>{l}</option>{/each}</select>
    </label>
    <label class="min-w-48 flex-1 text-[12px] text-muted">Reason <span class="text-faint">optional, in the event log</span>
      <input class="input mt-1 h-8" bind:value={reason} maxlength="200" placeholder="investigating slow checkout" />
    </label>
    <button type="submit" class="btn-outline h-8 text-[12.5px]" disabled={busy === 'new' || database === null}><Icon name="key" class="size-3.5" />Create</button>
  </form>
</section>

<Modal bind:open={madeOpen} wide title="Temporary credential">
  {#if made}
    <p class="text-[13.5px] text-muted">The password is shown only now. <span class="mono">{made.credential.user}</span> ({made.credential.role}) works until {new Date(made.credential.expires).toLocaleString()}.</p>
    <dl class="mt-3 grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1.5 text-[13px]">
      <dt class="text-muted">User</dt><dd class="mono flex items-center gap-1">{made.credential.user}<Copy text={made.credential.user} /></dd>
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
