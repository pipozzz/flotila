<script>
  import { plural } from '../lib/plural.js'
  // The second backup repository (admin, PUT /api/backups/copy): databases
  // with "Copy to the second repository" store each backup there too.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let c = $state(null)
  let loadError = $state('')
  const load = () => api.backupCopy().then((v) => { c = v; loadError = '' }).catch((e) => (loadError = e))
  load()

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const errs = $derived(!ed ? {} : {
    ...(!ed.repository.trim() || /[\s"'`$\\]/.test(ed.repository.trim()) ? { repository: 'A restic repository: s3:https://s3.example.com/bucket/flotila, b2:bucket:path, rest:https://host/repo.' } : {}),
    ...(!c?.configured && !ed.password ? { password: 'Required: the repository is encrypted with it.' } : {}),
    ...(ed.access_key_id.trim() && !ed.secret_access_key && !(c?.access_key_id) ? { secret: 'Required with an access key.' } : {}),
  })
  function edit() {
    ed = { repository: c?.repository ?? '', password: '', access_key_id: c?.access_key_id ?? '', secret_access_key: '', region: c?.region ?? '' }
    tried = false; open = true
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { repository: ed.repository.trim(), access_key_id: ed.access_key_id.trim(), region: ed.region.trim() }
    if (ed.password) body.password = ed.password
    if (ed.secret_access_key) body.secret_access_key = ed.secret_access_key
    try {
      c = await api.putBackupCopy(body)
      toast(`Second repository saved${c.databases.length ? ` · ${c.databases.length} backup job${c.databases.length === 1 ? '' : 's'} updated` : ''}`)
      open = false
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  async function remove() {
    try { c = await api.putBackupCopy({ repository: '' }); toast('Second repository removed') } catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-bcopy">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-bcopy" class="text-[18px] font-semibold tracking-tight">Second backup repository</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">A restic repository at another provider. Databases with <em>Copy to the second repository</em> store each backup there too, with their retention, so losing one provider loses no backups.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={edit} disabled={!c}><Icon name={c?.configured ? 'settings' : 'plus'} class="size-3.5" />{c?.configured ? 'Change' : 'Set up'}</button>
  </div>
  {#if loadError}
    <ErrorState error={loadError} retry={() => load()} compact class="mt-4" />
  {:else if c?.configured}
    <div class="card mt-4 flex flex-wrap items-center gap-x-6 gap-y-2 p-4 text-[13px]">
      <span class="mono min-w-0 flex-1 break-all">{c.repository}</span>
      {#if c.access_key_id}<span class="text-muted">key <span class="mono">{c.access_key_id}</span>{c.region ? ` · ${c.region}` : ''}</span>{/if}
      <span class="text-muted">{c.databases.length ? `${plural(c.databases.length, 'database')} copy to it` : 'No database copies to it yet'}</span>
      {#if !c.databases.length}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={remove}>Remove</button>{/if}
    </div>
    {#if c.databases.length}
      <p class="mt-2 flex flex-wrap gap-1.5 text-[12px]">{#each c.databases as d (d)}<a class="chip mono hover:text-ink" href={href.db(d, 'backups')}>{d}</a>{/each}</p>
    {/if}
  {:else if c}
    <p class="mt-4 text-[13px] text-faint">Not set up: backups live in the cluster's one repository only.</p>
  {/if}
</section>

<Modal bind:open title={c?.configured ? 'Change the second repository' : 'Set up a second repository'}>
  {#snippet children()}
    {#if ed}
      <form id="bcopy-form" class="grid gap-4" onsubmit={save}>
        <Field label="Repository" id="bc-repo" error={tried ? errs.repository : ''} hint="Any restic repository URL. Changing it starts an empty one: earlier copies stay in the old place.">
          <input id="bc-repo" class="input mono" bind:value={ed.repository} placeholder="s3:https://s3.eu-central-003.backblazeb2.com/flotila-copy" autocomplete="off" />
        </Field>
        <Field label="Password" id="bc-pw" error={tried ? errs.password : ''} optional={c?.configured} hint={c?.configured ? 'Leave empty to keep it.' : 'Encrypts the repository; keep it somewhere safe.'}>
          <input id="bc-pw" class="input mono" type="password" bind:value={ed.password} autocomplete="new-password" placeholder={c?.configured ? 'unchanged' : ''} />
        </Field>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="S3 access key" id="bc-ak" optional hint="Empty: the first repository's keys."><input id="bc-ak" class="input mono" bind:value={ed.access_key_id} autocomplete="off" /></Field>
          <Field label="S3 secret key" id="bc-sk" optional error={tried ? errs.secret : ''}><input id="bc-sk" class="input mono" type="password" bind:value={ed.secret_access_key} autocomplete="new-password" placeholder={c?.access_key_id ? 'unchanged' : ''} /></Field>
        </div>
        <Field label="S3 region" id="bc-rg" optional><input id="bc-rg" class="input mono" bind:value={ed.region} placeholder="eu-central-1" autocomplete="off" /></Field>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="bcopy-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
