<script>
  // The managed build registry's settings: its private address (set by
  // bootstrap.sh, read-only here), its domain, where it keeps
  // images (the backups' bucket, another S3 bucket such as Cloudflare R2, or
  // the node's disk) and a test of the bucket. Keys are write-only: empty fields keep the stored ones.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { sys } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), ondone } = $props()
  let st = $state(null)
  let f = $state({ domain: '', store: 'disk', survive: false, endpoint: '', region: '', bucket: '', access_key: '', secret_key: '' })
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
    f = { domain: r.domain, store: !r.bucket ? 'disk' : r.backup_bucket ? 'backups' : 's3', survive: r.survive, endpoint: r.endpoint, region: r.region, bucket: r.bucket, access_key: '', secret_key: '' }
    if (r.backup_bucket) Object.assign(f, { endpoint: '', region: '', bucket: '' })
  }).catch((e) => (loadError = e))

  // Where the images live and what they are named by decide whether the
  // registry can start on another machine.
  const norm = $derived(f.domain.trim().toLowerCase())
  const surviveNeeds = $derived([f.store === 'disk' && 'an S3 bucket', !norm && 'a domain'].filter(Boolean).join(' and '))
  function setSurvive(on) {
    f.survive = on
    if (on) {
      if (f.store === 'disk') f.store = st?.backup_bucket_name ? 'backups' : 's3'
      if (!f.domain && sys.info?.apps_domain) f.domain = `registry.${sys.info.apps_domain}`
    }
  }

  function body() {
    if (f.store === 'backups') return { survive: f.survive, domain: f.domain, backup_bucket: true }
    if (f.store === 'disk') return { survive: false, domain: f.domain, endpoint: '', region: '', bucket: '', access_key: '', secret_key: '' }
    const b = { survive: f.survive, domain: f.domain, endpoint: f.endpoint, region: f.region, bucket: f.bucket }
    if (f.access_key) b.access_key = f.access_key
    if (f.secret_key) b.secret_key = f.secret_key
    return b
  }
  async function test() {
    testing = true; error = ''; tested = ''
    try { await api.testRegistryStorage(body()); tested = 'The bucket takes writes with the keys.' } catch (e) { error = e.message } finally { testing = false }
  }
  async function save() {
    busy = true; error = ''
    try {
      st = await api.putRegistrySettings(body())
      toast(st.move ? 'Saved. flotila moves the registry in the background: this page shows how far it is' : st.component.installed ? 'Registry settings saved: the registry restarts with them' : 'Registry settings saved: install the registry next')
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
    {#if st.address && !(st.survive && !st.move)}
      <p>flotila runs the registry (zot) on the private address <span class="mono">{st.address}</span> (set by bootstrap.sh): builds push there and every node's Docker pulls from it over the cluster's private network. Two generated logins: one pushes, a read-only one pulls.</p>
    {:else}
      <p>flotila runs the registry (zot) at this domain through the edge, gives it generated logins (one pushes, a read-only one pulls) and pushes builds there.</p>
    {/if}
    {#if st.env_registry}
      <p class="mt-2 flex gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />Builds push to <span class="mono">{st.env_registry}</span> (FLOTILA_REGISTRY of the control plane) while it is set.</p>
    {/if}
    {#if st.move}
      <div role="status" class="mt-3 rounded-lg border border-line bg-surface-2 p-3 text-[12.5px]">
        <p class="font-medium text-ink">{st.move.step === 'apps' ? `Deploying the apps under their images' new name${st.move.left ? `: ${st.move.left} to go` : ''}` : st.survive ? 'Freeing the registry from its machine' : `Binding the registry to ${st.address} again`}</p>
        {#if st.move.error}<p class="mt-1 break-words text-muted">{st.move.error}</p>{/if}
      </div>
    {/if}
    <div class="mt-4 grid gap-3">
      <label class="flex items-start gap-2 text-[13px]">
        <input type="checkbox" class="mt-0.5" checked={f.survive} onchange={(e) => setSurvive(e.currentTarget.checked)} aria-describedby="rg-survive-help" />
        <span><span class="font-medium text-ink">Survive a machine failure</span>
          <span id="rg-survive-help" class="block text-[12px] text-faint">Nomad starts the registry on another machine when its own fails. Images live in a bucket and are pulled through a domain.{#if !st.survive && f.survive}{' '}Images on the disk are copied to the bucket, and apps built here are deployed again one at a time under the new name, without a new build.{/if}</span></span>
      </label>
      {#if f.survive && surviveNeeds}<p class="text-[12.5px] text-warn">Needs {surviveNeeds}.</p>{/if}
      <div>
        <label for="rg-domain" class="mb-1 block text-[13px] font-medium text-ink">Domain{#if st.address && !f.survive}{' '}<span class="font-normal text-faint">(optional)</span>{/if}</label>
        <input id="rg-domain" class="input mono" bind:value={f.domain} placeholder="registry.example.com" autocomplete="off" />
        <p class="mt-1 text-[12px] text-faint">{f.survive ? 'Point it at every edge machine (Edge DNS does that): a record of one machine only fails with it.' : st.address ? 'Only to reach the registry from outside the cluster too (over HTTPS through the edge); builds keep the private address.' : "Point it at the edge like an app's domain; nodes pull over HTTPS."}</p>
      </div>
      {#if st.username}
        <p class="text-[12.5px] text-muted">Login <span class="mono">{st.username}</span> pushes (builds, image retention); the read-only <span class="mono">flotila-pull</span> is in Registries for pulls.</p>
      {/if}
      <fieldset>
        <legend class="mb-1 text-[13px] font-medium text-ink">Images are kept</legend>
        <label class="flex items-center gap-2 text-[13px]"><input type="radio" name="rg-store" checked={f.store === 'disk'} disabled={f.survive} onchange={() => (f.store = 'disk')} />On the registry's node (its disk; for one node or a trial)</label>
        {#if st.backup_bucket_name}
          <label class="mt-1 flex items-center gap-2 text-[13px]"><input type="radio" name="rg-store" checked={f.store === 'backups'} onchange={() => (f.store = 'backups')} /><span>In the backups' bucket <span class="mono break-all">{st.backup_bucket_name}</span></span></label>
        {/if}
        <label class="mt-1 flex items-center gap-2 text-[13px]"><input type="radio" name="rg-store" checked={f.store === 's3'} onchange={() => (f.store = 's3')} />In {st.backup_bucket_name ? 'another' : 'an'} S3 bucket (Cloudflare R2, AWS S3, Backblaze B2, MinIO)</label>
        {#if f.store === 'backups'}<p class="mt-1.5 text-[12px] text-faint">Under <span class="mono">zot/</span>, with the keys of the backup repository; when those change, the registry gets the new ones. One key then opens both, so keep a second copy of the backups in another bucket.</p>{/if}
      </fieldset>
      {#if f.store === 's3'}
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
        <p class="text-[12px] text-faint">The keys go to the registry's variable <span class="mono">nomad/jobs/flotila-registry</span>; the API never shows them again. Images on the registry's disk are copied to the bucket; images in another bucket are not.</p>
      {/if}
    </div>
    {#if tested}<p class="mt-3 flex items-center gap-1.5 text-[12.5px] text-ok"><Icon name="check" class="size-3.5" />{tested}</p>{/if}
  {/if}
  {#if error}<p role="alert" class="mt-3 text-[13px] text-bad">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if f.store !== 'disk'}<button type="button" class="btn-outline" disabled={!st || testing} onclick={test}>{testing ? 'Testing…' : 'Test bucket'}</button>{/if}
    <button type="button" class="btn-primary" disabled={!st || busy || (f.survive ? !!surviveNeeds : !f.domain && !st.address)} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
