<script>
  // Connect (#797): ready-made connection strings for a database. The
  // credentials come from GET /api/addons/{id}/credentials (the app's user;
  // deployers, a step-up and the audit log) or from a temporary credential
  // made here (postgres, mysql, mariadb: your own user, readonly unless
  // you are the project's admin). From your machine through `flotila
  // proxy`, or the address inside the cluster. Passwords stay masked until
  // Reveal; copies take the real text. Nothing is stored or logged, and
  // closing the dialog forgets what it loaded.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import DatabasePicker from './DatabasePicker.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { tick } from 'svelte'
  import { connection, formats, proxyCommand, proxyPorts, POOL_PORT, connectKinds } from '../lib/connstrings.js'

  // creds: the page's credentials when it loaded them already.
  // onmade: after a temporary credential was made (the list refreshes).
  let { id, kind, pooler = false, creds = null, open = $bindable(false), onmade = null } = $props()
  const tempKinds = ['postgres', 'mysql', 'mariadb']
  const canTemp = $derived(tempKinds.includes(kind))
  let source = $state('main')
  let side = $state('local')
  let pool = $state(false)
  let reveal = $state(false)
  let tab = $state('url')
  let main = $state(null)
  let made = $state(null)
  let busy = $state('')
  let database = $state(null)
  let role = $state('readonly')
  let ttl = $state(60)
  const ttls = [[15, '15 min'], [60, '1 hour'], [240, '4 hours'], [480, '8 hours'], [1440, '1 day']]

  // Opening: the temporary credential first for those who are not the
  // project's admin (they connect without the app's password).
  let wasOpen = false
  $effect(() => {
    if (open && !wasOpen) source = canTemp && !can.admin(id) ? 'temp' : 'main'
    if (!open && wasOpen) { main = null; made = null; reveal = false; pool = false }
    wasOpen = open
  })

  const mainCreds = $derived(main ?? creds)
  const active = $derived(source === 'main' ? mainCreds : made ? { ...made.connection, password: made.password } : null)
  // The pooler knows the app's user only: not for a temporary user.
  const pooled = $derived(pool && pooler && source === 'main' && side === 'local')
  const conn = $derived(active ? connection(kind, active, { local: side === 'local', pool: pooled }) : null)
  const shown = $derived(conn ? formats(conn, { mask: !reveal }) : [])
  const real = $derived(conn ? formats(conn) : [])
  const cur = $derived(shown.find((f) => f.key === tab) ?? shown[0])
  const curReal = $derived(real.find((f) => f.key === cur?.key))
  const noAddress = $derived(side === 'cluster' && active && !active.address)
  const proxyCmd = $derived(proxyCommand(id, kind, { pool: pooled }))
  const connectCmd = $derived(`flotila addon connect ${id.replaceAll('--', '/')}${database ? ` -database ${database}` : ''}`)

  async function loadMain() {
    busy = 'main'
    try { main = await api.dbCredentials(id) } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  async function createTemp(ev) {
    ev.preventDefault()
    busy = 'temp'
    try {
      made = await api.createTempCredential(id, { role, ttl_minutes: +ttl, database: database || undefined })
      onmade?.()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  function key(e, i) {
    const j = { ArrowRight: (i + 1) % shown.length, ArrowLeft: (i - 1 + shown.length) % shown.length, Home: 0, End: shown.length - 1 }[e.key]
    if (j === undefined) return
    e.preventDefault(); tab = shown[j].key
    tick().then(() => document.getElementById(`conn-tab-${tab}`)?.focus())
  }
  const seg = (on) => `flex-1 rounded-md px-2.5 py-1 font-medium ${on ? 'bg-surface text-ink shadow' : 'text-muted hover:text-ink'}`
</script>

{#if connectKinds.includes(kind)}
<Modal bind:open wide title="Connect">
  <div class="flex flex-wrap gap-3 text-[12.5px]">
    {#if canTemp}
      <div class="flex min-w-60 flex-1 gap-1 rounded-lg border border-line bg-surface-2 p-0.5" role="group" aria-label="Credentials">
        <button type="button" aria-pressed={source === 'temp'} class={seg(source === 'temp')} onclick={() => (source = 'temp')}>Temporary user</button>
        <button type="button" aria-pressed={source === 'main'} class={seg(source === 'main')} onclick={() => (source = 'main')}>App's credentials</button>
      </div>
    {/if}
    <div class="flex min-w-60 flex-1 gap-1 rounded-lg border border-line bg-surface-2 p-0.5" role="group" aria-label="Connect from">
      <button type="button" aria-pressed={side === 'local'} class={seg(side === 'local')} onclick={() => (side = 'local')}>From my machine</button>
      <button type="button" aria-pressed={side === 'cluster'} class={seg(side === 'cluster')} onclick={() => (side = 'cluster')}>Inside the cluster</button>
    </div>
  </div>

  {#if side === 'local'}
    <div class="mt-3 rounded-lg border border-line bg-surface-2 px-3.5 py-2.5 text-[12.5px]">
      <p class="text-muted">Start a local tunnel through flotila first, then connect to <code class="mono">127.0.0.1:{pooled ? POOL_PORT : proxyPorts[kind]}</code>:</p>
      <p class="mono mt-1 flex items-center gap-1 break-all">{proxyCmd}<Copy text={proxyCmd} label="Copy the proxy command" /></p>
      {#if pooler && source === 'main'}<label class="mt-1 flex items-center gap-2 text-muted"><input type="checkbox" bind:checked={pool} />Through the connection pooler (PgBouncer)</label>{/if}
      {#if canTemp}<p class="mt-1 text-faint">Or in one go, a temporary user, the tunnel and {kind === 'postgres' ? 'psql' : kind}: <span class="mono">{connectCmd}</span><Copy text={connectCmd} label="Copy the connect command" /></p>{/if}
    </div>
  {:else}
    <p class="mt-3 text-[12.5px] text-muted">The address of the running instance: it changes when the database moves to another node. Apps of the project should link the database instead (Databases in the app's settings), which keeps the address up to date.</p>
  {/if}

  {#if source === 'temp' && !made}
    <form class="mt-4 rounded-lg border border-line px-3.5 py-3" onsubmit={createTemp}>
      <p class="text-[13px]">Your own database user for a while, dropped with its sessions when it expires. Its password is shown only in this dialog.</p>
      <div class="mt-2 flex flex-wrap items-end gap-2">
        <DatabasePicker {id} {kind} bind:value={database} field="conn-db" label />
        <label class="text-[12px] text-muted">Role
          <select class="input mt-1 block h-8 w-36" bind:value={role}>
            <option value="readonly">readonly</option>
            <option value="readwrite" disabled={!can.admin(id)}>readwrite{can.admin(id) ? '' : ' (admins)'}</option>
          </select>
        </label>
        <label class="text-[12px] text-muted">For
          <select class="input mt-1 block h-8 w-28" bind:value={ttl}>{#each ttls as [m, l] (m)}<option value={m}>{l}</option>{/each}</select>
        </label>
        <button type="submit" class="btn-primary h-8 text-[12.5px]" disabled={busy === 'temp' || database === null}><Icon name="key" class="size-3.5" />Create a temporary user</button>
      </div>
    </form>
  {:else if source === 'main' && !mainCreds}
    <div class="mt-4 rounded-lg border border-line px-3.5 py-3">
      <p class="text-[13px]">The app's own user and password. Reading them is recorded in the audit log{canTemp ? '; a temporary user is the safer choice for a person' : ''}.</p>
      <button type="button" class="btn-outline mt-2 h-8 text-[12.5px]" disabled={busy === 'main'} onclick={loadMain}><Icon name="key" class="size-3.5" />Load credentials</button>
    </div>
  {:else if active}
    {#if source === 'temp'}
      <p class="mt-3 text-[12.5px] text-muted"><span class="mono">{made.credential.user}</span> ({made.credential.role}) until {new Date(made.credential.expires).toLocaleString()}. The password is shown only while this dialog is open.</p>
    {/if}
    {#if noAddress}
      <p class="mt-3 text-[12.5px] text-faint">No address while the database is not running.</p>
    {:else}
      <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
        <div class="inline-flex flex-wrap rounded-lg border border-line p-0.5 text-[12.5px]" role="tablist" aria-label="Format">
          {#each shown as f, i (f.key)}
            <button type="button" role="tab" id="conn-tab-{f.key}" aria-selected={cur?.key === f.key} aria-controls="conn-panel" tabindex={cur?.key === f.key ? 0 : -1}
              onclick={() => (tab = f.key)} onkeydown={(e) => key(e, i)}
              class="rounded-md px-2.5 py-1 {cur?.key === f.key ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}">{f.label}</button>
          {/each}
        </div>
        <div class="flex items-center gap-1">
          <button type="button" class="btn-ghost h-7 text-[12px]" aria-pressed={reveal} onclick={() => (reveal = !reveal)}><Icon name="eye" class="size-3.5" />{reveal ? 'Hide' : 'Reveal'}</button>
          {#if curReal}<Copy text={curReal.text} label="Copy {cur.label}" />{/if}
        </div>
      </div>
      <div id="conn-panel" role="tabpanel" aria-labelledby="conn-tab-{cur?.key}">
        <pre class="mono mt-2 max-h-[45vh] overflow-auto whitespace-pre-wrap break-all rounded-xl border border-line bg-surface-2 p-4 text-[12px] leading-relaxed text-ink">{cur?.text}</pre>
      </div>
    {/if}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (open = false)}>Done</button>
  {/snippet}
</Modal>
{/if}
