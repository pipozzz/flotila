<script>
  // Project settings (admin): own TLS certificates. A PEM chain and its key
  // for names the project may use; the edge serves them instead of ACME
  // for those sites (a wildcard for the names one level below). The key is
  // never shown again; they do not renew.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = await api.certificates(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  let open = $state(false)
  let cert = $state('')
  let key = $state('')
  let domains = $state('')
  let tried = $state(false)
  let busy = $state(false)
  let formErr = $state('')
  const certErr = $derived(!cert.includes('-----BEGIN CERTIFICATE-----') ? 'Paste the PEM chain: the certificate first, then the intermediates.' : '')
  const keyErr = $derived(!/-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(key) ? 'Paste the unencrypted PEM private key.' : /ENCRYPTED/.test(key) ? 'Encrypted keys are not supported: decrypt it first.' : '')

  function start() { cert = ''; key = ''; domains = ''; tried = false; formErr = ''; open = true }
  async function pick(e, which) {
    const f = e.currentTarget.files?.[0]
    if (!f) return
    if (f.size > 16384) { toast(`${f.name} is over 16 KiB`, 'bad'); return }
    const text = await f.text()
    if (which === 'key') key = text
    else cert = text
    e.currentTarget.value = ''
  }
  async function upload(e) {
    e.preventDefault()
    tried = true
    if (certErr || keyErr) return
    busy = true; formErr = ''
    try {
      const ds = domains.split(/[\s,]+/).map((d) => d.trim()).filter(Boolean)
      const c = await api.uploadCertificate(project, { certificate: cert, key, ...(ds.length ? { domains: ds } : {}) })
      toast(`Certificate for ${c.domains.join(', ')} uploaded; the edge serves it in moments`)
      open = false; cert = ''; key = ''
      load()
    } catch (err) { formErr = err.message } finally { busy = false }
  }
  let del = $state(null)
  let delOpen = $state(false)
  async function remove() {
    try { await api.deleteCertificate(project, del.id); toast(`Certificate for ${del.domains.join(', ')} removed`); load() } catch (e) { toast(e.message, 'bad', 6000) } finally { delOpen = false }
  }
  const date = (t) => new Date(t).toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' })
  const tone = { ok: 'bg-ok/10 text-ok', expiring: 'bg-warn/10 text-warn', expired: 'bg-bad/10 text-bad' }
  const label = { ok: 'valid', expiring: 'expires soon', expired: 'expired' }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-certs">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="lock" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-certs" class="text-[15px] font-semibold">Certificates</h2>
      <p class="mt-0.5 text-[13px] text-muted">Your own TLS certificates, e.g. from a company CA, for names this project may use. The edge serves them instead of Let's Encrypt; a wildcard covers the names one level below it. They do not renew: upload the next one before the end, then remove the old one.</p>
    </div>
    {#if !open}<button type="button" class="btn-outline h-8 shrink-0" onclick={start}><Icon name="upload" class="size-3.5" />Upload certificate</button>{/if}
  </div>

  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={upload} novalidate>
      {#each [['certificate', 'Certificate chain (PEM)', '-----BEGIN CERTIFICATE-----\n(the certificate for the domains)\n-----END CERTIFICATE-----\n-----BEGIN CERTIFICATE-----\n(the intermediate that signed it)\n-----END CERTIFICATE-----', certErr], ['key', 'Private key (PEM)', '-----BEGIN PRIVATE KEY-----\n…\n-----END PRIVATE KEY-----', keyErr]] as [which, title, ph, err] (which)}
        <div>
          <div class="mb-1 flex items-center gap-2">
            <label class="label" for="ct-{which}">{title}</label>
            <label class="btn-ghost ml-auto h-7 cursor-pointer text-[12px]"><Icon name="upload" class="size-3.5" />Choose file
              <input type="file" accept=".pem,.crt,.cer,.key,text/plain" class="sr-only" onchange={(e) => pick(e, which)} /></label>
          </div>
          {#if which === 'key'}
            <textarea id="ct-key" bind:value={key} spellcheck="false" autocomplete="off" placeholder={ph} aria-invalid={tried && !!err}
              class="input mono h-28 resize-y py-2 text-[12px] leading-snug"></textarea>
          {:else}
            <textarea id="ct-certificate" bind:value={cert} spellcheck="false" autocomplete="off" placeholder={ph} aria-invalid={tried && !!err}
              class="input mono h-36 resize-y py-2 text-[12px] leading-snug"></textarea>
          {/if}
          {#if tried && err}<p class="mt-1 text-[12px] text-bad">{err}</p>{/if}
        </div>
      {/each}
      <Field label="Domains" id="ct-domains" optional hint="Names or *.names to serve it for, each covered by the certificate. Empty: the certificate's own names.">
        <input id="ct-domains" class="input mono" bind:value={domains} placeholder="shop.example.com, *.example.com" />
      </Field>
      <p class="text-[12px] text-faint"><Icon name="lock" class="mr-1 inline size-3.5" />The key is kept where only the edge reads it and is never shown again.</p>
      {#if formErr}<p role="alert" class="text-[12.5px] text-bad">{formErr}</p>{/if}
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Checking…' : 'Upload'}</button>
      </div>
    </form>
  {/if}

  {#if list?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as c (c.id)}
        <li class="px-4 py-3">
          <div class="flex flex-wrap items-center gap-2">
            {#each c.domains as d (d)}<span class="mono text-[13.5px] font-medium">{d}</span>{/each}
            <span class="chip !text-[11px] {tone[c.status]}">{label[c.status] ?? c.status}</span>
            {#if c.self_signed}<span class="chip !text-[11px]" title="Browsers trust it only where its issuer is installed">self-signed</span>{:else if !c.trusted}<span class="chip !text-[11px]" title="Its issuer is not among the public roots: browsers need your CA installed">private CA</span>{/if}
            <button type="button" class="btn-ghost ml-auto h-8 text-[12.5px] text-bad" onclick={() => { del = c; delOpen = true }} aria-label="Remove the certificate for {c.domains.join(', ')}"><Icon name="x" class="size-3.5" />Remove</button>
          </div>
          <p class="mt-1 text-[12.5px] text-muted">
            {c.issuer} · until <time datetime={c.not_after} class={c.status === 'ok' ? '' : 'text-warn'}>{date(c.not_after)}</time> ({c.days_left} d) · {c.key_type} · chain of {c.chain}
          </p>
          <p class="mt-0.5 flex items-center gap-1 text-[12px] text-faint"><span class="mono truncate" title="SHA-256 fingerprint">{c.fingerprint.match(/.{2}/g).slice(0, 16).join(':')}…</span><Copy text={c.fingerprint} label="Copy the SHA-256 fingerprint" /></p>
          <p class="mt-0.5 text-[12px] text-faint">
            {#if c.serves.length}Serves {#each c.serves as d, i (d)}{i ? ', ' : ''}<span class="mono">{d}</span>{/each}{:else}No site uses it yet{/if}
            {#if c.shadowed?.length} · <span class="text-warn">{c.shadowed.join(', ')} served by a certificate that expires later</span>{/if}
            · uploaded {ago(c.created)}{#if c.by}{' '}by {c.by}{/if}
          </p>
        </li>
      {/each}
    </ul>
  {:else if list && !open}
    <p class="mt-4 text-[13px] text-muted">No certificates: the edge gets them from Let's Encrypt.</p>
  {/if}
</section>

<Modal bind:open={delOpen} title="Remove the certificate?">
  {#if del}
    <p class="text-[13.5px] text-muted">The edge stops serving it for <span class="mono">{del.domains.join(', ')}</span> and gets a certificate from Let's Encrypt (or uses another one you uploaded).</p>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Remove</button>
  {/snippet}
</Modal>
