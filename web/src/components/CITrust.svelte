<script>
  // Project settings: CI trust rules (keyless deploys). A CI job's OIDC ID
  // token whose claims match a rule is exchanged for a short-lived token
  // limited to this project (POST /api/auth/ci-token).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { nameError, ipRangeError, tokenScopes } from '../lib/forms.js'
  import TagInput from './form/TagInput.svelte'
  import TokenUsage from './TokenUsage.svelte'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = await api.ciTrust(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  const presets = {
    github: { label: 'GitHub Actions', claims: [['repository', ''], ['ref', 'refs/heads/main']] },
    gitlab: { label: 'GitLab CI', claims: [['project_path', ''], ['ref', 'main']] },
    custom: { label: 'Other OIDC issuer', claims: [['sub', '']] },
  }
  const issuerLabel = (u) => (u === 'https://token.actions.githubusercontent.com' ? 'GitHub Actions' : u === 'https://gitlab.com' ? 'GitLab.com' : u)

  let open = $state(false)
  let kind = $state('github')
  let name = $state('')
  let issuerUrl = $state('')
  let audience = $state('flotila')
  let rows = $state([])
  let role = $state('deployer')
  let ttl = $state(15)
  let allowIPs = $state([])
  let scopes = $state([])
  let tried = $state(false)
  let busy = $state(false)
  function start() { kind = 'github'; name = ''; issuerUrl = ''; audience = 'flotila'; role = 'deployer'; ttl = 15; allowIPs = []; scopes = []; tried = false; rows = presets.github.claims.map(([k, v]) => ({ k, v })); open = true }
  $effect(() => { const k = kind; rows = presets[k].claims.map(([c, v]) => ({ k: c, v })) })

  const err = $derived({
    name: nameError(name, 'Name') || (list?.some((t) => t.name === name) ? 'A rule with this name exists.' : ''),
    issuer: kind === 'custom' && !/^https:\/\/[^\s/]+/.test(issuerUrl.trim()) ? 'The issuer URL, e.g. https://gitlab.example.com' : '',
    claims: rows.some((r) => !r.k.trim() || !r.v.trim()) ? 'Each claim needs a value (* matches anything).'
      : !rows.some((r) => ['sub', 'repository', 'repository_id', 'repository_owner', 'repository_owner_id', 'project_path', 'project_id', 'namespace_path', 'namespace_id'].includes(r.k.trim()) && !r.v.trim().startsWith('*'))
        ? 'Pin the repository (or sub, owner, project path) to a value, or any repository could deploy.' : '',
  })

  async function save(e) {
    e.preventDefault()
    tried = true
    if (Object.values(err).some(Boolean)) return
    busy = true
    try {
      await api.putCITrust(project, name, { issuer: kind === 'custom' ? issuerUrl.trim() : kind, audience: audience.trim() || 'flotila',
        claims: Object.fromEntries(rows.map((r) => [r.k.trim(), r.v.trim()])), role, ttl_minutes: +ttl, allow_ips: allowIPs, scopes })
      toast(`CI trust rule ${name} saved`)
      open = false
      load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }
  // Save the rule again with the scopes its tokens used.
  async function narrow(t, b) {
    try {
      await api.putCITrust(project, t.name, { issuer: t.issuer, audience: t.audience, claims: t.claims, role: t.role, ttl_minutes: t.ttl_minutes, allow_ips: t.allow_ips ?? [], scopes: b.scopes })
      toast(`Rule ${t.name} narrowed to ${b.scopes.join(', ')}`)
      load()
    } catch (e) { toast(e.message, 'bad', 6000); throw e }
  }
  async function remove(t) {
    if (!confirm(`Remove the rule ${t.name}? Tokens it gave stop working at once.`)) return
    try { await api.deleteCITrust(project, t.name); toast(`Rule ${t.name} removed`); load() } catch (e) { toast(e.message, 'bad') }
  }

  const ghSnippet = $derived(`permissions:
  id-token: write   # lets the job ask GitHub for an OIDC token
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - run: flotila deploy -a ${project}--production--web -image ghcr.io/acme/web:\${{ github.sha }} -wait
        env:
          FLOTILA_URL: ${location.origin}
          FLOTILA_OIDC: "true"`)
  let showSnippet = $state(false)
</script>

<section class="card mt-6 p-5" aria-labelledby="h-ci">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-ok/10 text-ok"><Icon name="shield" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-ci" class="text-[15px] font-semibold">CI deploys without a stored token</h2>
      <p class="mt-0.5 text-[13px] text-muted">Trust the OIDC tokens GitHub Actions or GitLab CI give their jobs: a job whose repository and branch match a rule gets a token for this project that lasts minutes. No API token to store in the CI, rotate or leak.
        <button type="button" class="text-accent hover:underline" aria-expanded={showSnippet} onclick={() => (showSnippet = !showSnippet)}>{showSnippet ? 'Hide' : 'Show'} a GitHub Actions example</button></p>
    </div>
    {#if can.admin(project) && !open}<button type="button" class="btn-outline h-8 shrink-0" onclick={start}><Icon name="plus" class="size-3.5" />Add rule</button>{/if}
  </div>

  {#if showSnippet}
    <div class="relative mt-4 animate-rise">
      <pre class="mono overflow-x-auto rounded-lg bg-surface-2 p-4 text-[12px] leading-relaxed">{ghSnippet}</pre>
      <div class="absolute right-2 top-2"><Copy text={ghSnippet} label="Copy the workflow example" /></div>
    </div>
  {/if}

  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if list?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as t (t.name)}
        <li class="flex flex-wrap items-start gap-3 px-4 py-2.5">
          <div class="min-w-0 flex-1">
            <p class="text-[13.5px]"><span class="mono font-medium">{t.name}</span> <span class="text-muted">· {issuerLabel(t.issuer)} · {t.role}, {t.ttl_minutes} min</span></p>
            <p class="mt-1 flex flex-wrap gap-1">{#each Object.entries(t.claims) as [k, v] (k)}<span class="chip mono !text-[11px]">{k} = {v}</span>{/each}</p>
            <p class="mt-1 text-[12px] text-faint">{#if t.last_used}Last used <time datetime={t.last_used}>{ago(t.last_used)}</time> by <span class="mono">{t.last_subject}</span>{:else}Not used yet{/if}{#if t.audience !== 'flotila'}{' '}· audience <span class="mono">{t.audience}</span>{/if}{#if t.allow_ips?.length}{' '}· only from <span class="mono">{t.allow_ips.join(', ')}</span>{/if}{#if t.scopes?.length}{' '}· scopes {t.scopes.join(', ')}{/if}</p>
          </div>
          <TokenUsage usage={t.usage} name={t.name} canNarrow={can.admin(project)} onnarrow={(b) => narrow(t, b)} undo="Save the rule again to give its tokens more." />
          {#if can.admin(project)}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => remove(t)} aria-label="Remove the rule {t.name}"><Icon name="x" class="size-3.5" />Remove</button>{/if}
        </li>
      {/each}
    </ul>
  {:else if list && !open}
    <p class="mt-4 text-[13px] text-muted">No rules: CI jobs need an API token to deploy.</p>
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={save} novalidate>
      <Choice label="CI system" bind:value={kind} options={[
        { value: 'github', title: 'GitHub Actions', sub: 'token.actions.githubusercontent.com', icon: 'branch' },
        { value: 'gitlab', title: 'GitLab CI', sub: 'gitlab.com', icon: 'branch' },
        { value: 'custom', title: 'Other', sub: 'Self-hosted GitLab, any OIDC issuer', icon: 'globe' }]} />
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Rule name" id="ci-name" error={tried ? err.name : ''}><input id="ci-name" class="input mono" bind:value={name} placeholder="web-main" aria-invalid={tried && !!err.name} /></Field>
        {#if kind === 'custom'}
          <Field label="Issuer URL" id="ci-iss" error={tried ? err.issuer : ''}><input id="ci-iss" class="input mono" bind:value={issuerUrl} placeholder="https://gitlab.example.com" aria-invalid={tried && !!err.issuer} /></Field>
        {:else}
          <Field label="Audience" id="ci-aud" hint={kind === 'gitlab' ? 'id_tokens: FLOTILA_ID_TOKEN: aud: flotila' : 'What the job asks its token for (the CLI uses flotila).'}><input id="ci-aud" class="input mono" bind:value={audience} /></Field>
        {/if}
      </div>
      <fieldset>
        <legend class="label">Claims that must match <span class="font-normal normal-case text-muted">(* matches anything)</span></legend>
        <div class="mt-2 grid gap-2">
          {#each rows as r, i (i)}
            <div class="flex gap-2">
              <input class="input mono h-9 w-44 text-[12.5px]" bind:value={r.k} aria-label="Claim name" />
              <input class="input mono h-9 flex-1 text-[12.5px]" bind:value={r.v} aria-label="Pattern for {r.k}" placeholder={r.k === 'repository' ? 'acme/web' : r.k === 'project_path' ? 'acme/web' : ''} />
              <button type="button" class="btn-ghost h-9 px-2" onclick={() => (rows = rows.filter((_, j) => j !== i))} aria-label="Remove claim {r.k}"><Icon name="x" class="size-3.5" /></button>
            </div>
          {/each}
          <button type="button" class="btn-ghost h-8 w-fit text-[12.5px]" onclick={() => (rows = [...rows, { k: '', v: '' }])}><Icon name="plus" class="size-3.5" />Claim</button>
        </div>
        {#if tried && err.claims}<p class="mt-1.5 text-[12.5px] text-bad">{err.claims}</p>{/if}
      </fieldset>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Role" id="ci-role"><select id="ci-role" class="input" bind:value={role}><option value="deployer">deployer: deploy, change apps</option><option value="viewer">viewer: read only</option></select></Field>
        <Field label="Token lifetime (minutes)" id="ci-ttl" hint="5-60"><input id="ci-ttl" type="number" min="5" max="60" class="input" bind:value={ttl} /></Field>
      </div>
      <Field label="Allowed addresses" id="ci-ips" optional hint="CIDR ranges of your own runners (up to 20). Empty = anywhere; hosted runners change addresses.">
        <TagInput id="ci-ips" bind:values={allowIPs} mono max={20} placeholder="203.0.113.0/24" validate={ipRangeError} />
      </Field>
      <fieldset>
        <legend class="label">Scopes <span class="font-normal normal-case text-muted">(optional)</span></legend>
        <div class="mt-2 grid gap-1.5 sm:grid-cols-2">
          {#each tokenScopes as sc (sc.value)}
            <label class="flex items-start gap-2 text-[12.5px]"><input type="checkbox" class="mt-0.5" value={sc.value} bind:group={scopes} /><span><span class="font-medium">{sc.title}</span> <span class="text-faint">{sc.sub}</span></span></label>
          {/each}
        </div>
        <p class="mt-1 text-[12px] text-faint">None = everything the role allows. A pipeline that only deploys needs Deploy (and Env if it sets env).</p>
      </fieldset>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Add rule'}</button>
      </div>
    </form>
  {/if}
</section>
