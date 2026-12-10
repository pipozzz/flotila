<script>
  // Single sign-on providers (admin): OpenID Connect issuers and GitHub.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { roles } from '../lib/forms.js'

  let { providers = $bindable([]), onchange = () => {} } = $props()

  const kinds = [
    { value: 'oidc', title: 'OpenID Connect', sub: 'Google, Microsoft, GitLab, Keycloak, Authentik…', icon: 'shield' },
    { value: 'github', title: 'GitHub', sub: 'Sign in with a GitHub account', icon: 'branch' },
  ]
  const presets = [
    { title: 'Google', issuer: 'https://accounts.google.com' },
    { title: 'Microsoft', issuer: 'https://login.microsoftonline.com/<tenant-id>/v2.0' },
    { title: 'GitLab', issuer: 'https://gitlab.com' },
  ]
  const autoOptions = [{ value: '', title: 'Off', sub: 'Only users an admin linked', icon: 'users' }, ...roles]

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const nameRe = /^[a-z][a-z0-9-]{1,30}$/
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && (!nameRe.test(ed.name) || ed.name === 'providers') ? { name: '2–31 lowercase letters, digits and dashes.' } : {}),
    ...(ed.isNew && providers.some((p) => p.name === ed.name) ? { name: 'A provider with this name exists.' } : {}),
    ...(ed.kind === 'oidc' && (!/^(https:\/\/[^/]+|http:\/\/(localhost|127\.0\.0\.1)(:\d+)?)/.test(ed.issuer.trim()) || /[<>]/.test(ed.issuer)) ? { issuer: 'The issuer URL, https://…' } : {}),
    ...(!ed.client_id.trim() ? { client_id: 'Required.' } : {}),
    ...(!ed.has_secret && !ed.client_secret ? { client_secret: 'Required.' } : {}),
    ...(ed.auto_create && !ed.domains.length && !(ed.kind === 'github' ? ed.orgs : ed.groups).length ? { auto: 'Limit who gets in with domains or ' + (ed.kind === 'github' ? 'organisations' : 'groups') + ' first.' } : {}),
  })

  function openNew() {
    ed = { isNew: true, name: '', kind: 'oidc', title: '', issuer: '', client_id: '', client_secret: '', has_secret: false, domains: [], orgs: [], groups: [], auto_create: '' }
    tried = false; open = true
  }
  function openEdit(p) {
    ed = { isNew: false, ...$state.snapshot(p), client_secret: '', domains: p.domains ?? [], orgs: p.orgs ?? [], groups: p.groups ?? [], auto_create: p.auto_create ?? '' }
    tried = false; open = true
  }
  function preset(pr) {
    ed.issuer = pr.issuer
    if (!ed.title) ed.title = pr.title
    if (!ed.name) ed.name = pr.title.toLowerCase()
  }
  const callback = $derived(ed ? `${location.origin}/api/sso/${ed.name || '<name>'}/callback` : '')

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, title: ed.title.trim(), client_id: ed.client_id.trim(), domains: ed.domains, auto_create: ed.auto_create }
    if (ed.kind === 'oidc') { body.issuer = ed.issuer.trim(); body.groups = ed.groups } else body.orgs = ed.orgs
    if (ed.client_secret) body.client_secret = ed.client_secret
    try {
      await api.putSsoProvider(ed.name, body)
      toast(ed.isNew ? `Added ${ed.title || ed.name}` : `Saved ${ed.title || ed.name}`)
      open = false
      onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteSsoProvider(del.name); toast(`Removed ${del.title || del.name}`); delOpen = false; onchange() }
    catch (e) { toast(e.message, 'bad') }
  }
  const limits = (p) => [
    p.domains?.length && `domains ${p.domains.join(', ')}`,
    p.orgs?.length && `orgs ${p.orgs.join(', ')}`,
    p.groups?.length && `groups ${p.groups.join(', ')}`,
  ].filter(Boolean)
</script>

<section class="mt-10" aria-labelledby="h-sso">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-sso" class="text-[18px] font-semibold tracking-tight">Single sign-on</h2>
      <p class="mt-1 text-[13px] text-muted">Sign in with Google, Microsoft, GitLab, Keycloak or any OpenID Connect provider, or GitHub. Two-factor sign-in is then up to the provider.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add provider</button>
  </div>
  <ul class="card mt-4 divide-y divide-line overflow-hidden">
    {#each providers as p (p.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name={p.kind === 'github' ? 'branch' : 'shield'} class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="text-[14px] font-medium">{p.title || p.name} <span class="mono text-[12px] font-normal text-faint">{p.name}</span></p>
          <p class="mt-0.5 truncate text-[12px] text-faint">
            {[p.kind === 'github' ? 'GitHub' : p.issuer, ...limits(p), p.auto_create ? `new people become ${p.auto_create}` : 'linked users only'].join(' · ')}
          </p>
        </div>
        <span class="flex min-w-0 items-center gap-1 text-[12px] text-muted"><span class="mono truncate">{p.callback}</span><Copy text={p.callback} label="Copy callback URL" /></span>
        <div class="ml-auto flex items-center gap-1">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(p)}><Icon name="settings" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {p.title || p.name}" title="Remove" onclick={() => { del = p; delOpen = true }}><Icon name="x" class="size-4" /></button>
        </div>
      </li>
    {:else}
      <li class="px-5 py-8 text-center text-[13px] text-faint">No providers. People sign in with a password or an API token.</li>
    {/each}
  </ul>
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add sign-in provider' : `Edit ${ed?.title || ed?.name || ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="sso-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}<Choice bind:value={ed.kind} label="Kind" options={kinds} />{/if}
        <div class="grid gap-4 sm:grid-cols-2">
          {#if ed.isNew}
            <Field label="Name" id="sso-name" error={tried ? errs.name : ''} hint="In the callback URL.">
              <input id="sso-name" class="input mono" bind:value={ed.name} placeholder={ed.kind === 'github' ? 'github' : 'google'} autocomplete="off" aria-invalid={tried && !!errs.name} />
            </Field>
          {/if}
          <Field label="Button title" id="sso-title" optional hint="“Continue with …”">
            <input id="sso-title" class="input" bind:value={ed.title} placeholder={ed.kind === 'github' ? 'GitHub' : 'Google'} maxlength="40" />
          </Field>
        </div>
        {#if ed.kind === 'oidc'}
          <Field label="Issuer" id="sso-iss" error={tried ? errs.issuer : ''} hint="flotila reads /.well-known/openid-configuration from it.">
            <input id="sso-iss" class="input mono" bind:value={ed.issuer} placeholder="https://accounts.google.com" spellcheck="false" aria-invalid={tried && !!errs.issuer} />
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each presets as pr (pr.title)}<button type="button" class="chip !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => preset(pr)}>{pr.title}</button>{/each}
            </div>
          </Field>
        {/if}
        <div class="rounded-lg bg-surface-2 px-3 py-2.5 text-[12.5px]">
          <p class="text-muted">Register this redirect / callback URL at the provider:</p>
          <p class="mt-1 flex items-center gap-1"><code class="mono min-w-0 flex-1 break-all">{callback}</code><Copy text={callback} label="Copy callback URL" /></p>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Client ID" id="sso-cid" error={tried ? errs.client_id : ''}>
            <input id="sso-cid" class="input mono" bind:value={ed.client_id} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.client_id} />
          </Field>
          <Field label="Client secret" id="sso-sec" error={tried ? errs.client_secret : ''} hint={ed.has_secret ? 'Empty = keep the stored one.' : 'Stored write-only.'}>
            <input id="sso-sec" class="input mono" type="password" bind:value={ed.client_secret} autocomplete="new-password" placeholder={ed.has_secret ? '••••••••' : ''} aria-invalid={tried && !!errs.client_secret} />
          </Field>
        </div>
        <Field label="Allowed email domains" id="sso-dom" optional hint="Verified emails only. Empty = any.">
          <TagInput id="sso-dom" bind:values={ed.domains} mono placeholder="firma.sk" />
        </Field>
        {#if ed.kind === 'github'}
          <Field label="Allowed organisations" id="sso-org" optional hint="Members of any of these. Empty = any GitHub account.">
            <TagInput id="sso-org" bind:values={ed.orgs} mono placeholder="acme" />
          </Field>
        {:else}
          <Field label="Allowed groups" id="sso-grp" optional hint="Values of the token's “groups” claim. Empty = any.">
            <TagInput id="sso-grp" bind:values={ed.groups} mono lower={false} placeholder="flotila-users" />
          </Field>
        {/if}
        <div>
          <p class="mb-1.5 text-[13px] font-medium">New people</p>
          <Choice bind:value={ed.auto_create} label="Create accounts on first sign-in" options={autoOptions} />
          <p class="mt-1.5 text-[12px] {tried && errs.auto ? 'text-bad' : 'text-faint'}">
            {tried && errs.auto ? errs.auto : ed.auto_create ? `Anyone allowed above gets a ${ed.auto_create} account on first sign-in.` : 'Link users under Edit user; nobody else gets in.'}
          </p>
        </div>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="sso-form" class="btn-primary" disabled={saving}>{saving ? 'Checking…' : ed?.isNew ? 'Add provider' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.title || del?.name}?">
  {#snippet children()}Nobody can sign in through it any more. Users keep their accounts, passwords and tokens.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
