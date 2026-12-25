<script>
  import { plural } from '../lib/plural.js'
  // Git connections (admin): a GitLab or Gitea/Forgejo instance with an
  // access token. App forms list its repositories and branches; saving an
  // app adds the repository's webhook; pushes build, merge/pull requests
  // get previews, builds show as commit statuses.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let cs = $state(null)
  let loadError = $state('')
  async function load() {
    try { cs = await api.gitConnections(); loadError = '' } catch (e) { loadError = e }
  }
  load()

  const kinds = [
    { value: 'gitlab', title: 'GitLab', sub: 'gitlab.com or self-managed', icon: 'branch' },
    { value: 'gitea', title: 'Gitea or Forgejo', sub: 'Codeberg, self-hosted', icon: 'branch' },
  ]
  const kindTitle = { gitlab: 'GitLab', gitea: 'Gitea' }
  const tokenHint = {
    gitlab: 'A personal, group or project access token with the api scope, from a user who is a Maintainer of the repositories (to add their webhook).',
    gitea: 'An access token with read and write on repository and read on user, from a user who may manage the repositories\' webhooks.',
  }

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let busy = $state(false)
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && !/^[a-z][a-z0-9-]{0,30}$/.test(ed.name) ? { name: 'Lowercase letters, digits and dashes.' } : {}),
    ...(ed.isNew && cs?.some((c) => c.name === ed.name) ? { name: 'A connection with this name exists.' } : {}),
    ...(!/^https?:\/\/[^/\s]+(\/\S*)?$/.test(ed.url.trim()) ? { url: 'The instance\'s address, e.g. https://gitlab.com.' } : {}),
    ...(ed.isNew && !ed.token.trim() ? { token: 'Required.' } : {}),
  })
  function openNew() {
    const taken = new Set((cs ?? []).map((c) => c.name))
    ed = { isNew: true, name: taken.has('gitlab') ? '' : 'gitlab', kind: 'gitlab', url: 'https://gitlab.com', token: '' }
    tried = false; open = true
  }
  function openEdit(c) {
    ed = { isNew: false, name: c.name, kind: c.kind, url: c.url, token: '' }
    tried = false; open = true
  }
  $effect(() => { // suggest a name and address for the kind
    if (!ed?.isNew) return
    const k = ed.kind
    if (k === 'gitea' && ed.url === 'https://gitlab.com') { ed.url = 'https://codeberg.org'; if (ed.name === 'gitlab') ed.name = 'codeberg' }
    if (k === 'gitlab' && ed.url === 'https://codeberg.org') { ed.url = 'https://gitlab.com'; if (ed.name === 'codeberg') ed.name = 'gitlab' }
  })
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    busy = true
    try {
      const body = { kind: ed.kind, url: ed.url.trim() }
      if (ed.token.trim()) body.token = ed.token.trim()
      const c = await api.putGitConnection(ed.name, body)
      toast(`${ed.isNew ? 'Connected' : 'Saved'} ${c.name} as ${c.login}`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  let checking = $state('')
  async function check(c) {
    checking = c.name
    try {
      const r = await api.gitConnection(c.name)
      if (r.error) toast(`${c.name}: ${r.error}`, 'bad'); else toast(`${c.name}: the token works (${r.login})`)
    } catch (e) { toast(e.message, 'bad') } finally { checking = '' }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteGitConnection(del.name); toast(`Removed ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-gitc">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-gitc" class="text-[18px] font-semibold tracking-tight">GitLab and Gitea</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Connect an instance with an access token: app forms list its repositories and branches, saving an app adds the repository's webhook, pushes build, merge and pull requests get previews, and builds show on commits as statuses.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add connection</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="mt-3" />{/if}
  <ul class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={cs === null}>
    {#each cs ?? [] as c (c.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="branch" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="text-[13.5px] font-medium"><span class="mono">{c.name}</span>
            <span class="ml-2 text-[12px] font-normal text-muted">{kindTitle[c.kind] ?? c.kind} · <a class="hover:text-ink" href={c.url} target="_blank" rel="noreferrer">{c.url.replace(/^https?:\/\//, '')}<Icon name="external" class="ml-0.5 inline size-3" /></a></span>
          </p>
          <p class="mt-0.5 flex flex-wrap items-center gap-x-1 text-[12px] text-faint">
            <span>as {c.login} · {c.apps.length ? `${plural(c.apps.length, 'app')}` : 'no apps yet'} · webhook</span>
            <code class="mono text-muted">{c.hook_url}</code><Copy text={c.hook_url} label="Copy the webhook URL" />
          </p>
        </div>
        <div class="ml-auto flex items-center gap-1">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => check(c)} disabled={checking === c.name}>{checking === c.name ? 'Checking…' : 'Check'}</button>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(c)}><Icon name="settings" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {c.name}" title="Remove" onclick={() => { del = c; delOpen = true }}><Icon name="x" class="size-4" /></button>
        </div>
      </li>
    {:else}
      {#if cs === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No GitLab or Gitea connections.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add a git connection' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="gitc-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <div>
            <p class="mb-1.5 text-[13px] font-medium">Kind</p>
            <Choice bind:value={ed.kind} label="Kind" options={kinds} />
          </div>
          <Field label="Name in flotila" id="gitc-name" error={tried ? errs.name : ''} hint="Apps refer to the connection by it.">
            <input id="gitc-name" class="input mono" bind:value={ed.name} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <Field label="Address" id="gitc-url" error={tried ? errs.url : ''} hint="The instance's web address; repositories are <address>/<owner>/<name>.">
          <input id="gitc-url" class="input mono" bind:value={ed.url} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.url} />
        </Field>
        <Field label="Access token" id="gitc-tok" error={tried ? errs.token : ''} hint={(ed.isNew ? '' : 'Empty: keep the current one. ') + tokenHint[ed.kind]}>
          <input id="gitc-tok" class="input mono" type="password" bind:value={ed.token} autocomplete="off" placeholder={ed.isNew ? '' : 'unchanged'} aria-invalid={tried && !!errs.token} />
        </Field>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="gitc-form" class="btn-primary" disabled={busy}>{busy ? 'Checking the token…' : ed?.isNew ? 'Connect' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.name}?">
  <p>flotila forgets the token. The webhooks it added stay on the repositories (and are refused from now on); remove them there.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
