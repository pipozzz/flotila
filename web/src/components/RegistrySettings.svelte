<script>
  // The managed build registry's settings: its private address (set by
  // bootstrap.sh, read-only here), its domain, where it keeps
  // images (S3 such as Cloudflare R2, or the node's disk) and a test of the
  // bucket. Keys are write-only: empty fields keep the stored ones.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), ondone } = $props()
  let st = $state(null)
  let f = $state({ domain: '', s3: false, endpoint: '', region: '', bucket: '', access_key: '', secret_key: '' })
  let error = $state('')
  let busy = $state(false)
  let testing = $state(false)
  let tested = $state('')
  let loadError = $state(null)

  $effect(() => {
    if (!open) return
    st = null; error = ''; tested = ''; loadError = null
    load()
  })
  const load = () => api.registrySettings().then((r) => {
    st = r; loadError = null
    f = { domain: r.domain, s3: !!r.bucket, endpoint: r.endpoint, region: r.region, bucket: r.bucket, access_key: '', secret_key: '' }
  }).catch((e) => (loadError = e))

  function body() {
    if (!f.s3) return { domain: f.domain, endpoint: '', region: '', bucket: '', access_key: '', secret_key: '' }
    const b = { domain: f.domain, endpoint: f.endpoint, region: f.region, bucket: f.bucket }
    if (f.access_key) b.access_key = f.access_key
    if (f.secret_key) b.secret_key = f.secret_key
    return b
  }
  async function test() {
    testing = true; error = ''; tested = ''
    try { await api.testRegistryStorage(body()); tested = 'The bucket takes writes with these keys.' } catch (e) { error = e.message } finally { testing = false }
  }
  async function save() {
    busy = true; error = ''
    try {
      st = await api.putRegistrySettings(body())
      toast(st.component.installed ? 'Registry settings saved: the registry restarts with them' : 'Registry settings saved: install the registry next')
      open = false
      ondone?.(st)
    } catch (e) { error = e.message } finally { busy = false }
  }
</script>

<Modal bind:open title="Build registry settings" wide>
  {#if loadError}<ErrorState error={loadError} retry={load} what="the registry settings" compact class="mb-3" />{/if}
  {#if !st}
    {#if !loadError}<Skeleton kind="lines" rows={5} />{/if}
  {:else}
    {#if st.address}
      <p>flotila runs the registry (zot) on the private address <span class="mono">{st.address}</span> (set by bootstrap.sh): builds push there and every node's Docker pulls from it over the cluster's private network. Two generated logins: one pushes, a read-only one pulls.</p>
    {:else}
      <p>flotila runs the registry (zot) at this domain through the edge, gives it generated logins (one pushes, a read-only one pulls) and pushes builds there.</p>
    {/if}
    {#if st.env_registry}
      <p class="mt-2 flex gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />Builds push to <span class="mono">{st.env_registry}</span> (FLOTILA_REGISTRY of the control plane) while it is set.</p>
    {/if}
    <div class="mt-4 grid gap-3">
      <div>
        <label for="rg-domain" class="mb-1 block text-[13px] font-medium text-ink">Domain{#if st.address}{' '}<span class="font-normal text-faint">(optional)</span>{/if}</label>
        <input id="rg-domain" class="input mono" bind:value={f.domain} placeholder="registry.example.com" autocomplete="off" />
        <p class="mt-1 text-[12px] text-faint">{st.address ? 'Only to reach the registry from outside the cluster too (over HTTPS through the edge); builds keep the private address. Then reinstall it on this page.' : "Point it at the edge like an app's domain; nodes pull over HTTPS."}</p>
      </div>
      {#if st.username}
        <p class="text-[12.5px] text-muted">Login <span class="mono">{st.username}</span> pushes (builds, image retention); the read-only <span class="mono">flotila-pull</span> is in Registries for pulls.</p>
      {/if}
      <fieldset>
        <legend class="mb-1 text-[13px] font-medium text-ink">Images are kept</legend>
        <label class="flex items-center gap-2 text-[13px]"><input type="radio" name="rg-store" checked={!f.s3} onchange={() => (f.s3 = false)} />On the registry's node (its disk; for one node or a trial)</label>
        <label class="mt-1 flex items-center gap-2 text-[13px]"><input type="radio" name="rg-store" checked={f.s3} onchange={() => (f.s3 = true)} />In an S3 bucket (Cloudflare R2, AWS S3, Backblaze B2, MinIO)</label>
      </fieldset>
      {#if f.s3}
        <div class="grid gap-3 sm:grid-cols-2">
          <div class="sm:col-span-2">
            <label for="rg-endpoint" class="mb-1 block text-[13px] font-medium text-ink">Endpoint</label>
            <input id="rg-endpoint" class="input mono" bind:value={f.endpoint} placeholder="https://<account>.r2.cloudflarestorage.com" autocomplete="off" />
            <p class="mt-1 text-[12px] text-faint">Empty for AWS S3.</p>
          </div>
          <div>
            <label for="rg-bucket" class="mb-1 block text-[13px] font-medium text-ink">Bucket</label>
            <input id="rg-bucket" class="input mono" bind:value={f.bucket} autocomplete="off" />
          </div>
          <div>
            <label for="rg-region" class="mb-1 block text-[13px] font-medium text-ink">Region</label>
            <input id="rg-region" class="input mono" bind:value={f.region} placeholder={f.endpoint.includes('r2.cloudflarestorage') ? 'auto' : 'us-east-1'} autocomplete="off" />
          </div>
          <div>
            <label for="rg-ak" class="mb-1 block text-[13px] font-medium text-ink">Access key</label>
            <input id="rg-ak" class="input mono" bind:value={f.access_key} placeholder={st.access_key_set ? 'stored (leave empty to keep)' : ''} autocomplete="off" />
          </div>
          <div>
            <label for="rg-sk" class="mb-1 block text-[13px] font-medium text-ink">Secret key</label>
            <input id="rg-sk" class="input mono" type="password" bind:value={f.secret_key} placeholder={st.secret_key_set ? 'stored (leave empty to keep)' : ''} autocomplete="new-password" />
          </div>
        </div>
        <p class="text-[12px] text-faint">The keys go to the registry's variable <span class="mono">nomad/jobs/flotila-registry</span>; the API never shows them again. Images already in the old storage are not moved.</p>
      {/if}
    </div>
    {#if tested}<p class="mt-3 flex items-center gap-1.5 text-[12.5px] text-ok"><Icon name="check" class="size-3.5" />{tested}</p>{/if}
  {/if}
  {#if error}<p role="alert" class="mt-3 text-[13px] text-bad">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if f.s3}<button type="button" class="btn-outline" disabled={!st || testing} onclick={test}>{testing ? 'Testing…' : 'Test bucket'}</button>{/if}
    <button type="button" class="btn-primary" disabled={!st || busy || (!f.domain && !st.address)} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
