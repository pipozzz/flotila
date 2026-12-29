<script>
  // The primary backup repository (admin, GET/PUT /api/backups/repository):
  // where every database and volume backup and the Raft snapshots go.
  // Secrets are write-only; a save tests the repository in a one-shot job
  // (and creates it with "init"); a generated password is shown once.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, took } from '../lib/format.js'
  import { loadSystem } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // embedded: inside another page's step (Setup): no heading, no top margin.
  // onchange: after a save, test or removal.
  let { embedded = false, onchange } = $props()
  let c = $state(null)
  let loadError = $state('')
  const load = () => api.backupRepository().then((v) => { c = v; loadError = '' }).catch((e) => (loadError = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && c?.test?.status === 'running' && load(), 3000)
    return () => clearInterval(t)
  })
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  const repoRe = /^(s3|rest):\S{3,}$/
  // A new password only for a new repository: the stored one opens the
  // current address (its key is rotated on Components).
  const canGenerate = $derived(!!ed && (!c?.password_set || ed.repository.trim() !== (c?.repository ?? '')))
  const pwMode = $derived(ed?.pwMode === 'generate' && canGenerate ? 'generate' : 'own')
  // Providers show the endpoint without the bucket.
  const noBucket = $derived(!!ed && /^s3:(https?:)?(\/\/)?[^/]*\/*$/.test(ed.repository.trim()))
  const errs = $derived(!ed ? {} : {
    ...(!repoRe.test(ed.repository.trim()) || /["'`$\\]/.test(ed.repository) ? { repository: 'An S3 address (s3:https://host/bucket/path) or a REST server (rest:https://host/path).' }
      : noBucket ? { repository: 'The bucket\'s name is missing: add /your-bucket after the address.' } : {}),
    ...(pwMode === 'own' && !(c?.password_set && !ed.password) && ed.password.length < 8 ? { password: 'At least 8 characters.' } : {}),
    ...(ed.access_key_id.trim() && !ed.secret_access_key && !c?.secret_access_key_set ? { secret: 'Required with an access key.' } : {}),
    ...(ed.region && !/^[a-z0-9-]{1,64}$/.test(ed.region.trim()) ? { region: 'Like eu-central-1.' } : {}),
  })
  function edit() {
    ed = { repository: c?.repository ?? '', pwMode: c?.password_set ? 'own' : 'generate', password: '', access_key_id: c?.access_key_id ?? '', secret_access_key: '', region: c?.region ?? '', init: !c?.configured }
    tried = false; saveError = ''; open = true
  }
  // A generated password, shown once after the save.
  let newPassword = $state('')
  let stored = $state(false)
  let pwOpen = $state(false)
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true; saveError = ''
    const body = { repository: ed.repository.trim(), access_key_id: ed.access_key_id.trim(), region: ed.region.trim(), init: ed.init }
    if (pwMode === 'generate') body.generate_password = true
    else if (ed.password) body.password = ed.password
    if (ed.secret_access_key) body.secret_access_key = ed.secret_access_key
    try {
      const r = await api.putBackupRepository(body)
      const { password, warnings, ...view } = r
      c = view
      open = false
      toast('Backup repository saved · testing it')
      for (const w of warnings ?? []) toast(w, 'bad', 8000)
      if (password) { newPassword = password; stored = false; pwOpen = true }
      loadSystem(); onchange?.()
    } catch (e) { saveError = e.message } finally { saving = false }
  }
  let testing = $state(false)
  async function test(init = false) {
    testing = true
    try { const r = await api.testBackupRepository(init); c = { ...c, test: r.test }; toast(init ? 'Creating the repository…' : 'Testing the repository…') } catch (e) { toast(e.message, 'bad') } finally { testing = false }
  }
  let rmOpen = $state(false)
  async function remove() {
    try { c = await api.putBackupRepository({ repository: '' }); rmOpen = false; toast('Backup repository removed'); loadSystem(); onchange?.() } catch (e) { toast(e.message, 'bad') }
  }
  const t = $derived(c?.test)
  const noRepo = $derived(t?.status === 'failed' && /test again with init/.test(t.error ?? ''))
</script>

<section class={embedded ? '' : 'mt-10'} aria-labelledby={embedded ? undefined : 'h-brepo'} aria-label={embedded ? 'Backup repository' : undefined} id="backup-repository">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      {#if !embedded}<h2 id="h-brepo" class="text-[18px] font-semibold tracking-tight">Backup repository</h2>{/if}
      <p class="{embedded ? '' : 'mt-1'} max-w-2xl text-[13px] text-muted">The encrypted restic repository every database and volume backup goes to, and the hourly snapshots of flotila's own state. S3-compatible storage (AWS, Backblaze B2, Cloudflare R2, MinIO) or a restic REST server.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={edit} disabled={!c}><Icon name={c?.configured ? 'settings' : 'plus'} class="size-3.5" />{c?.configured ? 'Change' : 'Set up'}</button>
  </div>
  {#if loadError}
    <ErrorState error={loadError} retry={() => load()} compact class="mt-4" />
  {:else if !c}
    <div class="mt-4 h-20 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else if !c.configured}
    <div role="alert" class="card mt-4 border-bad/40 bg-bad/5 p-4 text-[13px]">
      <p class="flex items-center gap-2 font-semibold text-bad"><Icon name="alert" class="size-4" />No backups: no repository is set up</p>
      <p class="mt-1 text-muted">{c.backups ? `${c.backups} scheduled backup${c.backups === 1 ? '' : 's'} of databases and apps fail${c.backups === 1 ? 's' : ''} every run.` : 'Databases and volumes are not backed up anywhere.'} A lost disk loses their data. Set up a repository at another provider than the servers.</p>
      <button type="button" class="btn-primary mt-3 h-8 px-3 text-[12.5px]" onclick={edit}><Icon name="plus" class="size-3.5" />Set up the backup repository</button>
    </div>
  {:else}
    <div class="card mt-4 p-4 text-[13px]">
      <div class="flex flex-wrap items-center gap-x-6 gap-y-2">
        <span class="mono min-w-0 flex-1 break-all" title={c.repository}>{c.repository}</span>
        {#if c.access_key_id}<span class="text-muted">key <span class="mono">{c.access_key_id}</span>{c.region ? ` · ${c.region}` : ''}</span>{/if}
        <span class="text-muted">{c.backups} scheduled backup{c.backups === 1 ? '' : 's'}</span>
      </div>
      <dl class="mt-3 grid gap-x-6 gap-y-1.5 text-[12.5px] sm:grid-cols-[auto_1fr]">
        <dt class="text-faint">Test</dt>
        <dd>
          {#if !t}<span class="text-faint">Not tested yet</span>
          {:else if t.status === 'running'}<span class="inline-flex items-center gap-1 text-muted"><Icon name="rotate" class="size-3 animate-spin" />{t.init ? 'Opening or creating the repository…' : 'Opening the repository…'}</span> <span class="text-faint" title={exact(t.started)}>started {ago(t.started)}</span>
          {:else if t.status === 'failed'}<span class="inline-flex items-center gap-1 text-bad"><Icon name="alert" class="size-3" />Failed</span> <span class="text-faint" title={exact(t.finished)}>{ago(t.finished)}</span>
          {:else}<span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />{t.status === 'initialized' ? 'Created and opened' : 'Opened'}</span> <span class="text-faint" title={exact(t.finished)}>{ago(t.finished)} · took {took(t.started, t.finished)}{t.by ? ` · by ${t.by}` : ''}</span>{/if}
        </dd>
        <dt class="text-faint">Password</dt>
        <dd>{c.password_set ? 'Set (never shown)' : 'Missing'} · <a class="text-accent hover:underline" href={href.components()}>rotate the key or schedule checks on Components</a></dd>
        <dt class="text-faint">State snapshots</dt>
        <dd>{#if c.snapshots && c.snapshots_encrypted}<span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />Hourly, encrypted</span> <span class="text-muted">to the snapshot key you keep outside the cluster.</span>{:else if c.snapshots}<span class="inline-flex items-center gap-1 text-warn"><Icon name="alert" class="size-3" />Hourly, not encrypted</span> <span class="text-muted">Run bootstrap.sh of this release again on the first server: it encrypts them to a key only you keep.</span>{:else}<span class="inline-flex items-center gap-1 text-warn"><Icon name="alert" class="size-3" />Not installed</span> <span class="text-muted">Run bootstrap.sh again on the first server: it installs them with a token only it holds.</span>{/if}</dd>
      </dl>
      {#if t?.status === 'failed' && t.error}<pre class="mono mt-3 max-h-40 overflow-auto whitespace-pre-wrap rounded-lg bg-bad/5 p-2 text-[12px] text-bad">{t.error}</pre>{/if}
      <div class="mt-3 flex flex-wrap items-center gap-2">
        <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={testing || t?.status === 'running'} title={t?.status === 'running' ? 'A test is running' : ''} onclick={() => test(false)}><Icon name="play" class="size-3.5" />{t?.status === 'running' ? 'Testing…' : 'Test'}</button>
        {#if noRepo}<button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={testing} onclick={() => test(true)}><Icon name="plus" class="size-3.5" />Create the repository</button>{/if}
        <button type="button" class="btn-ghost ml-auto h-8 px-2.5 text-[12.5px] text-bad" disabled={c.backups > 0} title={c.backups > 0 ? 'Databases and apps back up to it: turn their backups off first, or change the repository' : ''} onclick={() => (rmOpen = true)}>Remove</button>
      </div>
    </div>
  {/if}
</section>

<Modal bind:open wide title={c?.configured ? 'Change the backup repository' : 'Set up the backup repository'}>
  {#snippet children()}
    {#if ed}
      <form id="brepo-form" class="grid gap-4" onsubmit={save}>
        <Field label="Repository" id="brp-repo" error={tried ? errs.repository : ''} hint={c?.configured ? 'Changing it starts a new repository: backups made so far stay in the old one.' : 'Use storage at another provider than the servers, so one outage cannot take both.'}>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="brp-repo" class="input mono" bind:value={ed.repository} placeholder="s3:https://s3.eu-central-003.backblazeb2.com/flotila-backups" autocomplete="off" autofocus />
        </Field>
        <fieldset class="grid gap-2">
          <legend class="label">Password</legend>
          {#if canGenerate}
            <label class="flex items-center gap-2 text-[13px] text-ink"><input type="radio" name="brp-pw" value="generate" bind:group={ed.pwMode} />Generate one for a new repository (shown once after saving)</label>
            <label class="flex items-center gap-2 text-[13px] text-ink"><input type="radio" name="brp-pw" value="own" bind:group={ed.pwMode} />{c?.password_set ? 'Keep the stored one, or enter an existing repository\'s' : 'Enter an existing repository\'s, or my own'}</label>
          {/if}
          {#if pwMode === 'own'}
            <Field label="Repository password" id="brp-pw-in" error={tried ? errs.password : ''} optional={c?.password_set} hint={c?.password_set ? 'Empty keeps it. A different password does not re-encrypt anything: use Rotate key on Components for that.' : 'The repository is encrypted with it: an existing repository\'s password, or a new one for a new repository.'}>
              <input id="brp-pw-in" class="input mono" type="password" bind:value={ed.password} autocomplete="new-password" placeholder={c?.password_set ? 'unchanged' : ''} />
            </Field>
          {/if}
        </fieldset>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="S3 access key" id="brp-ak" optional hint="Not needed for a REST server."><input id="brp-ak" class="input mono" bind:value={ed.access_key_id} autocomplete="off" /></Field>
          <Field label="S3 secret key" id="brp-sk" optional error={tried ? errs.secret : ''}><input id="brp-sk" class="input mono" type="password" bind:value={ed.secret_access_key} autocomplete="new-password" placeholder={c?.secret_access_key_set ? 'unchanged' : ''} /></Field>
        </div>
        <Field label="S3 region" id="brp-rg" optional error={tried ? errs.region : ''}><input id="brp-rg" class="input mono" bind:value={ed.region} placeholder="eu-central-1" autocomplete="off" /></Field>
        <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={ed.init} /><span>Create the repository if there is none at this address<span class="block text-[12px] text-muted">After saving, a short job opens the repository with these settings; with this on it runs <span class="mono">restic init</span> when the address is empty.</span></span></label>
        {#if saveError}<p role="alert" class="text-[12.5px] text-bad">{saveError}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="brepo-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save and test'}</button>
  {/snippet}
</Modal>

<Modal bind:open={pwOpen} wide title="Store the repository password">
  {#snippet children()}
    <p>This is the backup repository's password; it is <strong class="text-ink">not shown again</strong>. Without it no backup can be restored, not even by a new cluster after a disaster.</p>
    <div class="mt-3 flex items-center gap-1 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1">
      <code class="mono min-w-0 flex-1 break-all text-[12.5px] text-ink">{newPassword}</code><Copy text={newPassword} label="Copy the password" />
    </div>
    <p class="mt-3 text-[12.5px]">Keep it in your password manager with the repository's address, outside this cluster. For <span class="mono">bootstrap.sh --restore latest</span> it goes into <span class="mono">RESTIC_PASSWORD</span>.</p>
    <label class="mt-3 flex items-center gap-2 text-[13px] text-ink"><input type="checkbox" bind:checked={stored} />I have stored the password</label>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-primary" disabled={!stored} onclick={() => { pwOpen = false; newPassword = '' }}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={rmOpen} title="Remove the backup repository?">
  {#snippet children()}
    <p>Flotila forgets <span class="mono text-ink">{c?.repository}</span> and its keys; the backups in it stay there. Until another repository is set, nothing is backed up.</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (rmOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Remove</button>
  {/snippet}
</Modal>
