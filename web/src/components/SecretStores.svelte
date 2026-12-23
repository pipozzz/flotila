<script>
  // Secret stores of a project: connections to Vault, 1Password Connect or
  // Infisical. Env values reference their secrets as
  // ${{secret:<store>:<path>#<key>}}; flotila fetches them before each
  // deploy (and every refresh_minutes). Credentials are write-only.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  let stores = $state(null)
  let loadError = $state('')
  async function load() {
    try { stores = await api.secretStores(project); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { project; load() })

  const admin = $derived(can.admin(project))
  const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  const kinds = { vault: 'HashiCorp Vault / OpenBao', onepassword: '1Password Connect', infisical: 'Infisical' }
  const auths = { token: 'token', approle: 'AppRole', universal_auth: 'machine identity', none: 'no credentials' }
  const example = { vault: 'myapp/db#password', onepassword: 'Production/Stripe#credential', infisical: '/backend#DB_PASSWORD' }
  const shortUser = (id) => id.startsWith('group:') ? id : id.split('--').slice(1).join('/')
  const userHref = (id) => id.startsWith('group:') ? null : href.app(id)

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.isNew && (!segRe.test(ed.name) || ed.name.length > 30)) e.name = 'Lowercase letters, digits and single dashes, at most 30 characters.'
    if (ed.isNew && stores?.some((s) => s.name === ed.name)) e.name = 'A store with this name exists.'
    if (!/^https?:\/\/[^\s?#]+$/.test(ed.address.trim())) e.address = 'The store’s URL, e.g. https://vault.example.com:8200.'
    if (ed.kind === 'infisical' && (!ed.infisical_project.trim() || !ed.infisical_env.trim())) e.infisical = 'The project ID and the environment slug.'
    const r = Number(ed.refresh_minutes)
    if (!Number.isInteger(r) || r < 0 || r > 10080 || (r > 0 && r < 5)) e.refresh = '0 (only on deploys) or 5 to 10080 minutes.'
    const keep = !ed.isNew && ed.kind === ed.oldKind
    const c = ed.cred
    const given = ed.kind === 'vault' ? (ed.vaultAuth === 'token' ? c.token : c.role_id && c.secret_id) : ed.kind === 'infisical' ? c.client_id && c.client_secret : c.token
    const any = Object.values(c).some(Boolean)
    if (!keep && !given) e.cred = 'Required.'
    if (keep && any && !given) e.cred = 'Fill in all of them, or none to keep the stored ones.'
    return e
  })

  function openNew() {
    ed = { isNew: true, name: '', kind: 'vault', address: '', mount: 'secret', kv_version: 2, namespace: '', infisical_project: '', infisical_env: '', refresh_minutes: 0,
      vaultAuth: 'token', cred: { token: '', role_id: '', secret_id: '', client_id: '', client_secret: '' } }
    tried = false; open = true
  }
  function openEdit(s) {
    ed = { isNew: false, name: s.name, kind: s.kind, oldKind: s.kind, auth: s.auth, address: s.address, mount: s.mount ?? 'secret', kv_version: s.kv_version ?? 2, namespace: s.namespace ?? '',
      infisical_project: s.infisical_project ?? '', infisical_env: s.infisical_env ?? '', refresh_minutes: s.refresh_minutes ?? 0,
      vaultAuth: s.auth === 'approle' ? 'approle' : 'token', cred: { token: '', role_id: '', secret_id: '', client_id: '', client_secret: '' } }
    tried = false; open = true
  }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, address: ed.address.trim(), refresh_minutes: Number(ed.refresh_minutes) }
    if (ed.kind === 'vault') Object.assign(body, { mount: ed.mount.trim(), kv_version: Number(ed.kv_version), namespace: ed.namespace.trim() })
    if (ed.kind === 'infisical') Object.assign(body, { infisical_project: ed.infisical_project.trim(), infisical_env: ed.infisical_env.trim() })
    const c = ed.cred
    if (ed.kind === 'vault' && ed.vaultAuth === 'token' && c.token) body.token = c.token
    if (ed.kind === 'vault' && ed.vaultAuth === 'approle' && c.role_id) Object.assign(body, { role_id: c.role_id, secret_id: c.secret_id })
    if (ed.kind === 'onepassword' && c.token) body.token = c.token
    if (ed.kind === 'infisical' && c.client_id) Object.assign(body, { client_id: c.client_id, client_secret: c.client_secret })
    try {
      const r = await api.putSecretStore(project, ed.name, body)
      toast(`${ed.isNew ? 'Added' : 'Saved'} ${ed.name}${r.rollout ? ' · redeploying the apps whose secrets changed' : ''}`)
      open = false
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  // Test: sign in, and look a secret up when a reference is given.
  let testOpen = $state(false)
  let test = $state(null)
  function openTest(s) { test = { store: s, ref: '', result: null, busy: false }; testOpen = true }
  async function runTest(e) {
    e?.preventDefault()
    const [path, key] = test.ref.split('#')
    test.busy = true
    try { test.result = await api.testSecretStore(project, test.store.name, path?.trim() && key?.trim() ? { path, key } : {}) }
    catch (err) { test.result = { ok: false, error: err.message } } finally { test.busy = false }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteSecretStore(project, del.name); toast(`Deleted ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-ss">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <div class="mr-auto max-w-2xl">
      <h2 id="h-ss" class="text-[15px] font-semibold">Secret stores</h2>
      <p class="text-[12.5px] text-muted">Secrets kept in Vault, 1Password or Infisical. Reference them in env values or env groups as <code class="mono">{'${{secret:<store>:<path>#<key>}}'}</code>; they are fetched before each deploy and never shown here.</p>
    </div>
    {#if admin}<button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />Add store</button>{/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  <ul class="divide-y divide-line" aria-busy={stores === null}>
    {#each stores ?? [] as s (s.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="key" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-60">
          <p class="text-[14px] font-medium"><span class="mono">{s.name}</span>
            <span class="ml-2 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{kinds[s.kind] ?? s.kind}</span></p>
          <p class="mt-0.5 truncate text-[12px] text-faint"><span class="mono">{s.address}</span>{s.kind === 'vault' ? ` · ${s.mount} (KV v${s.kv_version})` : ''} · {auths[s.auth] ?? s.auth} · {s.refresh_minutes ? `checked every ${s.refresh_minutes} min` : 'fetched on deploys'}</p>
          {#if s.used_by.length}
            <p class="mt-1 flex flex-wrap gap-1">{#each s.used_by as u (u)}{#if userHref(u)}<a class="chip mono hover:text-accent" href={userHref(u)}>{shortUser(u)}</a>{:else}<span class="chip mono">{u}</span>{/if}{/each}</p>
          {/if}
        </div>
        <div class="ml-auto flex items-center gap-1">
          {#if can.deploy(project)}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openTest(s)}>Test</button>{/if}
          {#if admin}
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(s)}>Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad disabled:hover:bg-transparent disabled:hover:text-faint" disabled={s.used_by.length > 0}
              aria-label="Delete {s.name}" title={s.used_by.length ? 'Referenced by apps or env groups' : 'Delete'} onclick={() => { del = s; delOpen = true }}><Icon name="x" class="size-4" /></button>
          {/if}
        </div>
      </li>
    {:else}
      {#if stores === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No secret stores. Env values are kept by flotila.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open title={ed?.isNew ? 'Add secret store' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="ss-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        <div class="grid gap-4 sm:grid-cols-2">
          {#if ed.isNew}
            <Field label="Name" id="ss-name" error={tried ? errs.name : ''} hint="Used in references: secret:<name>:…">
              <input id="ss-name" class="input mono" bind:value={ed.name} placeholder="vault" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
            </Field>
          {/if}
          <Field label="Kind" id="ss-kind">
            <select id="ss-kind" class="input" bind:value={ed.kind}>
              {#each Object.entries(kinds) as [k, l] (k)}<option value={k}>{l}</option>{/each}
            </select>
          </Field>
        </div>
        <Field label="Address" id="ss-addr" error={tried ? errs.address : ''} hint={ed.kind === 'onepassword' ? 'The Connect server, e.g. http://op-connect:8080.' : ed.kind === 'infisical' ? 'https://app.infisical.com or your own instance.' : 'e.g. https://vault.example.com:8200'}>
          <input id="ss-addr" class="input mono" bind:value={ed.address} placeholder="https://" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.address} />
        </Field>
        {#if ed.kind === 'vault'}
          <div class="grid gap-4 sm:grid-cols-3">
            <Field label="KV mount" id="ss-mount"><input id="ss-mount" class="input mono" bind:value={ed.mount} placeholder="secret" /></Field>
            <Field label="KV version" id="ss-kv">
              <select id="ss-kv" class="input" bind:value={ed.kv_version}><option value={2}>2</option><option value={1}>1</option></select>
            </Field>
            <Field label="Namespace" id="ss-ns" optional><input id="ss-ns" class="input mono" bind:value={ed.namespace} placeholder="admin" /></Field>
          </div>
        {:else if ed.kind === 'infisical'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Project ID" id="ss-ip" error={tried ? errs.infisical : ''}><input id="ss-ip" class="input mono" bind:value={ed.infisical_project} autocomplete="off" /></Field>
            <Field label="Environment" id="ss-ie"><input id="ss-ie" class="input mono" bind:value={ed.infisical_env} placeholder="prod" /></Field>
          </div>
        {/if}
        <div>
          <p class="text-[13px] font-medium">Credentials</p>
          {#if !ed.isNew && ed.kind === ed.oldKind}<p class="mt-1 text-[12.5px] text-muted">Stored: {auths[ed.auth]}. Leave empty to keep them.</p>{/if}
          {#if ed.kind === 'vault'}
            <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Vault sign-in">
              {#each [['token', 'Token'], ['approle', 'AppRole']] as [m, l] (m)}
                <button type="button" role="radio" aria-checked={ed.vaultAuth === m} onclick={() => (ed.vaultAuth = m)}
                  class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.vaultAuth === m ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
              {/each}
            </div>
          {/if}
          <div class="mt-2 grid gap-2 sm:grid-cols-2">
            {#if ed.kind === 'infisical'}
              <input class="input mono" bind:value={ed.cred.client_id} placeholder="Client ID" aria-label="Client ID" autocomplete="off" />
              <input class="input mono" type="password" bind:value={ed.cred.client_secret} placeholder="Client secret" aria-label="Client secret" autocomplete="new-password" />
            {:else if ed.kind === 'vault' && ed.vaultAuth === 'approle'}
              <input class="input mono" bind:value={ed.cred.role_id} placeholder="Role ID" aria-label="Role ID" autocomplete="off" />
              <input class="input mono" type="password" bind:value={ed.cred.secret_id} placeholder="Secret ID" aria-label="Secret ID" autocomplete="new-password" />
            {:else}
              <input class="input mono sm:col-span-2" type="password" bind:value={ed.cred.token} placeholder={ed.kind === 'vault' ? 'Vault token' : 'Connect token'} aria-label="Token" autocomplete="new-password" />
            {/if}
          </div>
          {#if tried && errs.cred}<p class="mt-1 text-[12px] text-bad">{errs.cred}</p>{/if}
          <p class="mt-1 text-[12px] text-faint">A read-only policy for the paths apps use is enough.</p>
        </div>
        <Field label="Check for changes every" id="ss-ref" error={tried ? errs.refresh : ''} hint="Minutes; apps whose secrets changed are redeployed. 0 = fetch only on deploys.">
          <input id="ss-ref" class="input w-32" type="number" min="0" max="10080" bind:value={ed.refresh_minutes} />
        </Field>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="ss-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={testOpen} title="Test {test?.store.name ?? ''}">
  {#snippet children()}
    {#if test}
      <form id="ss-test" class="grid gap-3 text-ink" onsubmit={runTest} novalidate>
        <Field label="Secret" id="ss-tref" optional hint="path#key; empty checks only the sign-in. The value is never shown.">
          <input id="ss-tref" class="input mono" bind:value={test.ref} placeholder={example[test.store.kind]} autocomplete="off" spellcheck="false" />
        </Field>
        {#if test.result}
          <p role="status" class="text-[13px] {test.result.ok && test.result.found !== false ? 'text-good' : 'text-bad'}">
            {#if !test.result.ok}{test.result.error}{:else if test.result.found === true}Signed in; the secret exists.{:else if test.result.found === false}Signed in, but there is no such secret.{:else}Signed in.{/if}
          </p>
          {#if test.result.found}<p class="text-[12px] text-faint">Use it as <code class="mono">{`\${{secret:${test.store.name}:${test.ref.trim()}}}`}</code></p>{/if}
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (testOpen = false)}>Close</button>
    <button type="submit" form="ss-test" class="btn-primary" disabled={test?.busy}>{test?.busy ? 'Testing…' : 'Test'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  <p>flotila forgets the store and its credentials. The secrets in it stay where they are.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Delete</button>
  {/snippet}
</Modal>
