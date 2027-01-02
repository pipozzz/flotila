<script>
  // Single sign-on providers (admin): OpenID Connect issuers, GitHub and SAML
  // 2.0 identity providers; SCIM provisioning per provider (token shown once).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import TagInput from './form/TagInput.svelte'
  import SsoGroupMappings from './SsoGroupMappings.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { roles } from '../lib/forms.js'

  let { providers = $bindable([]), onchange = () => {} } = $props()

  const kinds = [
    { value: 'oidc', title: 'OpenID Connect', sub: 'Google, Microsoft, GitLab, Keycloak, Authentik…', icon: 'shield' },
    { value: 'github', title: 'GitHub', sub: 'Sign in with a GitHub account', icon: 'branch' },
    { value: 'saml', title: 'SAML 2.0', sub: 'Okta, Entra ID, ADFS, JumpCloud…', icon: 'key' },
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
  let mapErr = $state('')
  const nameRe = /^[a-z][a-z0-9-]{1,30}$/
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && (!nameRe.test(ed.name) || ed.name === 'providers') ? { name: '2–31 lowercase letters, digits and dashes.' } : {}),
    ...(ed.isNew && providers.some((p) => p.name === ed.name) ? { name: 'A provider with this name exists.' } : {}),
    ...(ed.kind === 'oidc' && (!/^(https:\/\/[^/]+|http:\/\/(localhost|127\.0\.0\.1)(:\d+)?)/.test(ed.issuer.trim()) || /[<>]/.test(ed.issuer)) ? { issuer: 'The issuer URL, https://…' } : {}),
    ...(ed.kind !== 'saml' && !ed.client_id.trim() ? { client_id: 'Required.' } : {}),
    ...(ed.kind !== 'saml' && !ed.has_secret && !ed.client_secret ? { client_secret: 'Required.' } : {}),
    ...(ed.kind === 'saml' && ed.mdMode === 'url' && !/^https:\/\/\S+$/.test(ed.metadata_url.trim()) ? { metadata: 'The metadata URL, https://…' } : {}),
    ...(ed.kind === 'saml' && ed.mdMode === 'xml' && !ed.metadata.includes('EntityDescriptor') && !(ed.has_metadata && !ed.metadata) ? { metadata: 'Paste the identity provider’s metadata XML.' } : {}),
    ...(mapErr ? { mappings: mapErr } : {}),
    ...(ed.auto_create && !ed.domains.length && !(ed.kind === 'github' ? ed.orgs : ed.groups).length ? { auto: 'Limit who gets in with domains or ' + (ed.kind === 'github' ? 'organisations' : 'groups') + ' first.' } : {}),
  })

  function openNew() {
    ed = { isNew: true, name: '', kind: 'oidc', title: '', issuer: '', client_id: '', client_secret: '', has_secret: false, domains: [], orgs: [], groups: [], auto_create: '', group_mappings: [],
      mdMode: 'url', metadata_url: '', metadata: '', has_metadata: false, email_attribute: '', name_attribute: '', groups_attribute: '' }
    tried = false; open = true
  }
  function openEdit(p) {
    ed = { isNew: false, ...$state.snapshot(p), client_secret: '', domains: p.domains ?? [], orgs: p.orgs ?? [], groups: p.groups ?? [], auto_create: p.auto_create ?? '',
      group_mappings: (p.group_mappings ?? []).map((m) => ({ group: m.group, team: m.team ?? '', project: m.project ?? '', role: m.role ?? '' })),
      mdMode: p.metadata_url ? 'url' : 'xml', metadata_url: p.metadata_url ?? '', metadata: '', has_metadata: !!p.metadata,
      email_attribute: p.email_attribute ?? '', name_attribute: p.name_attribute ?? '', groups_attribute: p.groups_attribute ?? '' }
    tried = false; open = true
  }
  function preset(pr) {
    ed.issuer = pr.issuer
    if (!ed.title) ed.title = pr.title
    if (!ed.name) ed.name = pr.title.toLowerCase()
  }
  const callback = $derived(ed ? `${location.origin}/api/sso/${ed.name || '<name>'}/callback` : '')
  const entityID = $derived(ed ? `${location.origin}/api/sso/${ed.name || '<name>'}/metadata` : '')

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { kind: ed.kind, title: ed.title.trim(), domains: ed.domains, auto_create: ed.auto_create,
      group_mappings: ed.group_mappings.map((m) => ({ group: m.group.trim(), team: m.team, project: m.project.trim(), role: m.role })) }
    if (ed.kind !== 'saml') body.client_id = ed.client_id.trim()
    if (ed.kind === 'oidc') { body.issuer = ed.issuer.trim(); body.groups = ed.groups } else if (ed.kind === 'github') body.orgs = ed.orgs
    if (ed.kind === 'saml') {
      body.groups = ed.groups
      if (ed.mdMode === 'url') body.metadata_url = ed.metadata_url.trim()
      else if (ed.metadata) body.metadata = ed.metadata
      for (const k of ['email_attribute', 'name_attribute', 'groups_attribute']) if (ed[k].trim()) body[k] = ed[k].trim()
    }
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
  // SCIM: turning it on (or rotating) shows the token once.
  let scimOpen = $state(false)
  let scim = $state(null)
  async function enableScim(p) {
    try { scim = { provider: p, ...(await api.enableScim(p.name)) }; scimOpen = true; onchange() }
    catch (e) { toast(e.message, 'bad') }
  }
  async function disableScim(p) {
    try { await api.disableScim(p.name); toast(`SCIM off for ${p.title || p.name}`); onchange() }
    catch (e) { toast(e.message, 'bad') }
  }
  const kindLabel = (p) => p.kind === 'github' ? 'GitHub' : p.kind === 'saml' ? 'SAML' : p.issuer
  const limits = (p) => [
    p.domains?.length && `domains ${p.domains.join(', ')}`,
    p.orgs?.length && `orgs ${p.orgs.join(', ')}`,
    p.groups?.length && `groups ${p.groups.join(', ')}`,
    p.group_mappings?.length && `${p.group_mappings.length} group ${p.group_mappings.length === 1 ? 'mapping' : 'mappings'}`,
  ].filter(Boolean)
</script>

<section class="mt-10" aria-labelledby="h-sso">
  <div class="flex flex-wrap items-end gap-3">
    <div class="row-text">
      <h2 id="h-sso" class="text-[18px] font-semibold tracking-tight">Single sign-on</h2>
      <p class="mt-1 text-[13px] text-muted">Sign in with Google, Microsoft, GitLab, Keycloak or any OpenID Connect provider, GitHub, or a SAML 2.0 identity provider (Okta, Entra ID…). Two-factor sign-in is then up to the provider. SCIM lets the provider create and deactivate accounts and sync groups to teams.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add provider</button>
  </div>
  <ul class="card mt-4 divide-y divide-line overflow-hidden">
    {#each providers as p (p.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name={p.kind === 'github' ? 'branch' : p.kind === 'saml' ? 'key' : 'shield'} class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="text-[14px] font-medium">{p.title || p.name} <span class="mono text-[12px] font-normal text-faint">{p.name}</span></p>
          <p class="mt-0.5 truncate text-[12px] text-faint">
            {[kindLabel(p), ...limits(p), p.auto_create ? `new people become ${p.auto_create}` : 'linked users only', p.scim ? 'SCIM on' : ''].filter(Boolean).join(' · ')}
          </p>
          {#if p.scim}<p class="mt-0.5 flex min-w-0 items-center gap-1 text-[12px] text-muted">SCIM <span class="mono truncate">{p.scim_url}</span><Copy text={p.scim_url} label="Copy SCIM URL" /></p>{/if}
        </div>
        <span class="flex min-w-0 items-center gap-1 text-[12px] text-muted"><span class="mono truncate">{p.callback}</span><Copy text={p.callback} label="Copy callback URL" /></span>
        <div class="ml-auto flex flex-wrap justify-end items-center gap-1">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => enableScim(p)} title={p.scim ? 'A new SCIM token; the old one stops working' : 'Let the provider manage accounts and teams'}>{p.scim ? 'New SCIM token' : 'Enable SCIM'}</button>
          {#if p.scim}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => disableScim(p)}>SCIM off</button>{/if}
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
        {#if ed.kind === 'saml'}
          <div class="rounded-lg bg-surface-2 px-3 py-2.5 text-[12.5px]">
            <p class="text-muted">At the identity provider, add an app with this ACS (reply) URL and entity ID (also flotila's metadata URL):</p>
            <p class="mt-1 flex items-center gap-1"><span class="w-16 shrink-0 text-faint">ACS</span><code class="mono min-w-0 flex-1 break-all">{callback}</code><Copy text={callback} label="Copy ACS URL" /></p>
            <p class="mt-1 flex items-center gap-1"><span class="w-16 shrink-0 text-faint">Entity ID</span><code class="mono min-w-0 flex-1 break-all">{entityID}</code><Copy text={entityID} label="Copy entity ID" /></p>
          </div>
          <div>
            <p class="text-[13px] font-medium">Identity provider metadata</p>
            <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Metadata">
              {#each [['url', 'URL'], ['xml', 'XML']] as [m, l] (m)}
                <button type="button" role="radio" aria-checked={ed.mdMode === m} onclick={() => (ed.mdMode = m)}
                  class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.mdMode === m ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:text-ink'}">{l}</button>
              {/each}
            </div>
            {#if ed.mdMode === 'url'}
              <input class="input mono mt-2" bind:value={ed.metadata_url} placeholder="https://acme.okta.com/app/…/sso/saml/metadata" spellcheck="false" aria-label="Metadata URL" aria-invalid={tried && !!errs.metadata} />
              <p class="mt-1 text-[12px] text-faint">Read again on every save.</p>
            {:else}
              <textarea class="input mono mt-2 h-28 text-[12px]" bind:value={ed.metadata} placeholder={ed.has_metadata ? 'Empty = keep the stored metadata' : '<EntityDescriptor …>'} spellcheck="false" aria-label="Metadata XML" aria-invalid={tried && !!errs.metadata}></textarea>
            {/if}
            {#if tried && errs.metadata}<p class="mt-1 text-[12px] text-bad">{errs.metadata}</p>{/if}
          </div>
          <div class="grid gap-4 sm:grid-cols-3">
            <Field label="Email attribute" id="sso-ea" optional hint="Default: email, mail or the NameID.">
              <input id="sso-ea" class="input mono" bind:value={ed.email_attribute} placeholder="email" spellcheck="false" />
            </Field>
            <Field label="Name attribute" id="sso-na" optional>
              <input id="sso-na" class="input mono" bind:value={ed.name_attribute} placeholder="displayName" spellcheck="false" />
            </Field>
            <Field label="Groups attribute" id="sso-ga" optional>
              <input id="sso-ga" class="input mono" bind:value={ed.groups_attribute} placeholder="groups" spellcheck="false" />
            </Field>
          </div>
        {:else}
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
        {/if}
        <Field label="Allowed email domains" id="sso-dom" optional hint="Verified emails only. Empty = any.">
          <TagInput id="sso-dom" bind:values={ed.domains} mono placeholder="firma.sk" />
        </Field>
        {#if ed.kind === 'github'}
          <Field label="Allowed organisations" id="sso-org" optional hint="Members of any of these. Empty = any GitHub account.">
            <TagInput id="sso-org" bind:values={ed.orgs} mono placeholder="acme" />
          </Field>
        {:else}
          <Field label="Allowed groups" id="sso-grp" optional hint={ed.kind === 'saml' ? 'Values of the groups attribute. Empty = any.' : 'Values of the token’s “groups” claim. Empty = any.'}>
            <TagInput id="sso-grp" bind:values={ed.groups} mono lower={false} placeholder="flotila-users" />
          </Field>
        {/if}
        <div>
          <p class="text-[13px] font-medium">Group mappings <span class="font-normal text-faint">(optional)</span></p>
          <p class="mb-2 mt-0.5 text-[12px] text-faint">{ed.kind === 'github' ? 'Members of a GitHub organisation' : ed.kind === 'saml' ? 'People with a value of the groups attribute' : 'People with a value of the “groups” claim'} join a team and/or get a role in a project, checked at every sign-in: leaving the group takes back what its mapping gave, never more.</p>
          <SsoGroupMappings bind:values={ed.group_mappings} bind:error={mapErr} kind={ed.kind} provider={ed.isNew ? '' : ed.name} {tried} />
        </div>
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

<Modal bind:open={scimOpen} title="SCIM for {scim?.provider.title || scim?.provider.name || ''}">
  {#snippet children()}
    {#if scim}
      <div class="grid gap-3 text-[13px]">
        <p>Enter these in the identity provider’s provisioning settings. The token is shown only now.</p>
        <p class="flex items-center gap-1"><span class="w-20 shrink-0 text-faint">Base URL</span><code class="mono min-w-0 flex-1 break-all">{scim.url}</code><Copy text={scim.url} label="Copy SCIM URL" /></p>
        <p class="flex items-center gap-1"><span class="w-20 shrink-0 text-faint">Token</span><code class="mono min-w-0 flex-1 break-all">{scim.token}</code><Copy text={scim.token} label="Copy SCIM token" /></p>
        <p class="text-[12px] text-muted">Users it creates get the role of “New people” ({scim.provider.auto_create || 'viewer'}); groups become teams, which you give roles in projects under Teams.</p>
      </div>
    {/if}
  {/snippet}
  {#snippet footer()}<button type="button" class="btn-primary" onclick={() => (scimOpen = false)}>Done</button>{/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.title || del?.name}?">
  {#snippet children()}Nobody can sign in through it any more. Users keep their accounts, passwords and tokens.{#if del?.group_mappings?.length}{' '}The teams and project roles its group mappings gave are taken back.{/if}{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
