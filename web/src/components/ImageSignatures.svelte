<script>
  // Project settings: the image signature policy (cosign key pairs and
  // keyless identities). Deploys in the covered environments need an image
  // signed by a trusted key or identity and run pinned to the verified
  // digest; flotila can sign its own builds with the project's key.
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, save } = $props() // save(signatures, message)
  const envs = $derived(p.environments.filter((e) => !/^(pr-\d+$|br-)/.test(e)))
  const cur = $derived(p.signatures ?? null)

  const toForm = (s) => ({ require: !!s?.require, sign_builds: !!s?.sign_builds, require_provenance: !!s?.require_provenance, environments: [...(s?.environments ?? [])], keys: (s?.keys ?? []).map((k) => ({ ...k })),
    identities: (s?.identities ?? []).map((x) => ({ ...x })) })
  let form = $state(toForm(null))
  let seen = $state('')
  $effect(() => { const k = JSON.stringify(cur); if (k !== seen) { seen = k; form = toForm(cur) } })
  const dirty = $derived(JSON.stringify(form) !== JSON.stringify(toForm(cur)))

  let keyName = $state('')
  let keyPem = $state('')
  let busy = $state(false)
  const keyErr = $derived(!/^[a-z0-9][a-z0-9-]{0,39}$/.test(keyName.trim()) || keyName.trim() === 'flotila' ? 'Lowercase letters, digits and -, not "flotila".'
    : form.keys.some((k) => k.name === keyName.trim()) ? 'A key with this name exists.' : !keyPem.includes('BEGIN PUBLIC KEY') ? 'Paste cosign.pub (a PEM public key).' : '')
  let triedKey = $state(false)

  function addKey(e) {
    e.preventDefault()
    triedKey = true
    if (keyErr) return
    form.keys = [...form.keys, { name: keyName.trim(), public_key: keyPem.trim() }]
    keyName = ''; keyPem = ''; triedKey = false
  }
  // Keyless identities: an OIDC issuer and a subject pattern.
  const issuers = [
    { url: 'https://token.actions.githubusercontent.com', label: 'GitHub Actions', example: 'https://github\\.com/acme/web/\\.github/workflows/release\\.yml@refs/tags/v.+' },
    { url: 'https://gitlab.com', label: 'GitLab CI', example: 'https://gitlab\\.com/acme/web//\\.gitlab-ci\\.yml@refs/heads/main' },
    { url: 'https://accounts.google.com', label: 'Google', example: 'release@acme\\.iam\\.gserviceaccount\\.com' },
  ]
  const issuerLabel = (u) => issuers.find((x) => x.url === u)?.label ?? u
  let idIssuer = $state(issuers[0].url)
  let idOther = $state('')
  let idSubject = $state('')
  let triedId = $state(false)
  const idIssuerURL = $derived(idIssuer === 'other' ? idOther.trim() : idIssuer)
  const idErr = $derived.by(() => {
    if (!/^https:\/\/[^\s/]+/.test(idIssuerURL)) return 'The issuer is an https URL.'
    if (!idSubject.trim()) return 'A pattern of the signer\'s URI or email.'
    try { new RegExp(`^(?:${idSubject.trim()})$`) } catch { return 'Not a regular expression.' }
    if (form.identities.some((x) => x.issuer === idIssuerURL && x.subject === idSubject.trim())) return 'Already trusted.'
    return ''
  })
  function addIdentity(e) {
    e.preventDefault()
    triedId = true
    if (idErr) return
    form.identities = [...form.identities, { issuer: idIssuerURL, subject: idSubject.trim() }]
    idSubject = ''; triedId = false
  }
  let trust = $state(null)
  $effect(() => { if (form.identities.length && !trust) api.trustRoot().then((t) => (trust = t)).catch(() => {}) })

  const toggleEnv = (e) => (form.environments = form.environments.includes(e) ? form.environments.filter((x) => x !== e) : [...form.environments, e])

  async function submit(e) {
    e.preventDefault()
    busy = true
    try {
      await save({ ...form, require_provenance: form.require && form.require_provenance }, form.require ? 'Signed images required' : 'Signature settings saved')
    } catch (err) { toast(err.message, 'bad', 6000) } finally { busy = false }
  }

  let testImage = $state('')
  let test = $state(null)
  async function check(e) {
    e.preventDefault()
    if (!testImage.trim()) return
    test = { busy: true }
    try { test = await api.verifySignature(p.name, testImage.trim()) } catch (err) { test = { error: err.message } }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-sig">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-ok/10 text-ok"><Icon name="shield" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-sig" class="text-[15px] font-semibold">Image signatures</h2>
      <p class="mt-0.5 text-[13px] text-muted">Deploy only images signed with <a class="text-accent hover:underline" href="https://docs.sigstore.dev/cosign/signing/signing_with_containers/" target="_blank" rel="noopener">cosign</a> by a key you trust, or keyless by an identity you trust (a CI workflow). A verified image runs pinned to the digest that was checked, so a tag pushed over later changes nothing. Images an app already runs are not checked again.</p>
    </div>
  </div>

  <div class="mt-4 grid gap-3">
    <label class="flex items-center gap-3 text-[13.5px]"><Toggle bind:checked={form.require} label="Require signed images" /> Require signed images</label>
    {#if form.require}
      <div class="flex flex-wrap items-center gap-2 pl-14 text-[12.5px] text-muted">In
        {#each envs as e (e)}
          <button type="button" class="chip mono {form.environments.includes(e) ? 'border-accent text-accent' : ''}" aria-pressed={form.environments.includes(e)} onclick={() => toggleEnv(e)}>{e}</button>
        {/each}
        <span>{form.environments.length ? '' : '(none picked: every environment)'}</span>
      </div>
      <label class="flex items-center gap-3 pl-14 text-[13px]"><Toggle bind:checked={form.require_provenance} label="Also require SLSA provenance" /> Also require SLSA build provenance signed by a trusted key</label>
    {/if}
    <label class="flex items-center gap-3 text-[13.5px]"><Toggle bind:checked={form.sign_builds} label="Sign the images flotila builds" /> Sign the images flotila builds with the project's key</label>
  </div>

  {#if cur?.public_key}
    <div class="mt-4 rounded-lg border border-line p-3">
      <p class="flex items-center gap-2 text-[12.5px] font-medium">The project's key <span class="chip mono">flotila</span><Copy text={cur.public_key} label="Copy public key" /></p>
      <p class="mt-1 text-[12px] text-muted">Trusted here. To check these images elsewhere: save it as <span class="mono">flotila.pub</span> and run <span class="mono">cosign verify --key flotila.pub --insecure-ignore-tlog IMAGE</span>.</p>
    </div>
  {/if}

  <h3 class="mt-5 text-[13px] font-semibold">Trusted keys</h3>
  {#if form.keys.length}
    <ul class="mt-2 divide-y divide-line rounded-lg border border-line">
      {#each form.keys as k, i (k.name)}
        <li class="flex items-center gap-3 px-3 py-2 text-[13px]">
          <Icon name="key" class="size-3.5 text-faint" /><span class="mono font-medium">{k.name}</span>
          <span class="mono min-w-0 flex-1 truncate text-[11.5px] text-faint">{k.public_key.replace(/-----[A-Z ]+-----/g, '').trim().slice(0, 48)}…</span>
          <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" onclick={() => (form.keys = form.keys.filter((_, j) => j !== i))}>Remove</button>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="mt-1 text-[12.5px] text-faint">None yet: add the public key your CI signs with (<span class="mono">cosign generate-key-pair</span> writes <span class="mono">cosign.pub</span>).</p>
  {/if}
  <div class="mt-3 grid gap-2 sm:grid-cols-[180px_minmax(0,1fr)_auto] sm:items-start">
    <Field label="Name" id="sig-kn" error={triedKey && keyErr.startsWith('Lower') || triedKey && keyErr.startsWith('A key') ? keyErr : ''}><input id="sig-kn" class="input mono" bind:value={keyName} placeholder="github-ci" /></Field>
    <Field label="Public key" id="sig-kp" error={triedKey && keyErr.startsWith('Paste') ? keyErr : ''}><textarea id="sig-kp" class="input mono min-h-16 py-2 text-[12px]" rows="3" bind:value={keyPem} placeholder="-----BEGIN PUBLIC KEY-----"></textarea></Field>
    <button type="button" class="btn-outline mt-6 h-9" onclick={addKey}><Icon name="plus" class="size-3.5" />Add key</button>
  </div>

  <h3 class="mt-6 text-[13px] font-semibold">Trusted identities <span class="font-normal text-faint">keyless</span></h3>
  <p class="mt-0.5 text-[12.5px] text-muted">Signatures made with <span class="mono">cosign sign</span> without a key: a short-lived Sigstore certificate names who signed (a CI workflow, an account), and the public Rekor log records it.</p>
  {#if form.identities.length}
    <ul class="mt-2 divide-y divide-line rounded-lg border border-line">
      {#each form.identities as x, i (x.issuer + x.subject)}
        <li class="flex items-center gap-3 px-3 py-2 text-[13px]">
          <Icon name="users" class="size-3.5 text-faint" /><span class="chip">{issuerLabel(x.issuer)}</span>
          <span class="mono min-w-0 flex-1 truncate text-[12px]" title={x.subject}>{x.subject}</span>
          <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" onclick={() => (form.identities = form.identities.filter((_, j) => j !== i))}>Remove</button>
        </li>
      {/each}
    </ul>
    {#if trust}
      <p class="mt-1.5 text-[11.5px] text-faint">Sigstore trust root: {trust.source === 'tuf' ? `from Sigstore's TUF repository (root v${trust.root_version}), fetched ${new Date(trust.fetched).toLocaleString()}` : trust.source === 'stored' ? 'the copy fetched before (the TUF repository did not answer)' : `built into this release${trust.error ? ' (the TUF repository did not answer)' : ''}`}.</p>
    {/if}
  {/if}
  <div class="mt-3 grid gap-2 sm:grid-cols-[180px_minmax(0,1fr)_auto] sm:items-start">
    <Field label="Issuer" id="sig-ii">
      <select id="sig-ii" class="input" bind:value={idIssuer}>
        {#each issuers as x (x.url)}<option value={x.url}>{x.label}</option>{/each}
        <option value="other">Other…</option>
      </select>
    </Field>
    <Field label="Subject (a regular expression of all of it)" id="sig-is" error={triedId ? idErr : ''} hint={idIssuer === 'other' ? '' : `E.g. ${issuers.find((x) => x.url === idIssuer)?.example}`}>
      {#if idIssuer === 'other'}<input class="input mono mb-2" bind:value={idOther} placeholder="https://issuer.example.com" aria-label="Issuer URL" />{/if}
      <input id="sig-is" class="input mono" bind:value={idSubject} placeholder={issuers.find((x) => x.url === idIssuer)?.example ?? '.+@example\\.com'} />
    </Field>
    <button type="button" class="btn-outline mt-6 h-9" onclick={addIdentity}><Icon name="plus" class="size-3.5" />Add identity</button>
  </div>
  <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={busy || !dirty}>{busy ? 'Saving…' : 'Save signature policy'}</button></div>
</form>

<form class="card mt-3 flex flex-wrap items-center gap-2 p-4" onsubmit={check} aria-label="Check an image">
  <span class="text-[13px] font-medium">Check an image</span>
  <input class="input mono h-9 min-w-0 flex-1 basis-64" bind:value={testImage} placeholder="ghcr.io/acme/web:1.4.0" aria-label="Image" />
  <button class="btn-outline h-9 px-3" disabled={!testImage.trim() || test?.busy}>{test?.busy ? 'Checking…' : 'Check'}</button>
  {#if test && !test.busy}
    <p class="basis-full text-[12.5px] {test.verified ? 'text-ok' : 'text-bad'}" role="status">
      {#if test.verified}<Icon name="check" class="mr-1 inline size-3.5" />Signed by <span class="mono">{test.key || test.identity}</span>{#if test.issuer}{' '}({issuerLabel(test.issuer)}){/if} at <span class="mono">{test.digest?.slice(0, 19)}</span>{:else}{test.error}{/if}
    </p>
  {/if}
</form>
