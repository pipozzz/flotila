<script>
  // S3 storage browser (an s3 service's Browser tab): its buckets, one
  // folder level of objects at a time, the total size under the current
  // folder, uploads into it, downloads and deletes (an object or a whole
  // folder). Everything goes through the control plane with the
  // service's own key; writes are in the audit log.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago, bytes } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()
  let buckets = $state([])
  let bucket = $state('')
  let prefix = $state('')
  let list = $state(null) // { prefixes, objects, next_token }
  let error = $state(null)
  let retryFn = null
  let usage = $state(null)
  let busy = $state(false)
  let uploading = $state('')
  let pick = $state(null) // { key } or { prefix }
  let open = $state(false)
  let fileInput = $state()

  async function loadBuckets() {
    try {
      const r = await api.s3Buckets(id)
      buckets = r.buckets ?? []
      bucket = r.default && buckets.some((b) => b.name === r.default) ? r.default : (buckets[0]?.name ?? r.default)
    } catch (e) { error = e; retryFn = loadBuckets }
  }
  async function load(more = false) {
    if (!bucket) return
    try {
      const r = await api.s3Objects(id, bucket, prefix, more ? list?.next_token : '')
      list = more ? { ...r, prefixes: [...list.prefixes, ...r.prefixes], objects: [...list.objects, ...r.objects] } : r
      error = null
    } catch (e) { error = e; list = null; retryFn = () => load(more) }
  }
  $effect(() => { loadBuckets() })
  $effect(() => {
    bucket; prefix
    usage = null
    load()
  })

  const crumbs = $derived(prefix.split('/').filter(Boolean).map((part, i, all) => ({ part, prefix: all.slice(0, i + 1).join('/') + '/' })))
  const base = (p) => p.slice(prefix.length)

  async function size() {
    busy = true
    try { usage = await api.s3Usage(id, bucket, prefix) } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function upload(files) {
    const all = [...files]
    let done = 0
    try {
      for (const f of all) {
        uploading = `${f.name} (${done + 1}/${all.length})`
        await api.s3Put(id, bucket, prefix + f.name, f)
        done++
      }
      toast(done === 1 ? `Uploaded ${all[0].name}.` : `Uploaded ${done} files.`)
    } catch (e) { toast(e.message, 'bad') } finally {
      uploading = ''
      if (fileInput) fileInput.value = ''
      usage = null
      await load()
    }
  }
  async function download(key) {
    try { await api.s3Download(id, bucket, key) } catch (e) { toast(e.message, 'bad') }
  }
  async function remove() {
    busy = true
    try {
      const r = await api.s3Delete(id, bucket, pick)
      toast(pick.key ? `Deleted ${base(pick.key)}.` : `Deleted ${r.deleted} objects${r.more ? '; more remain, delete again' : ''}.`)
      open = false
      usage = null
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card overflow-hidden" aria-labelledby="h-s3">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-s3" class="text-[14px] font-semibold">Objects</h2>
    {#if buckets.length > 1}
      <label class="flex items-center gap-2 text-[12.5px] text-muted">Bucket
        <select class="input h-8 text-[12.5px]" bind:value={bucket} onchange={() => (prefix = '')}>
          {#each buckets as b (b.name)}<option value={b.name}>{b.name}</option>{/each}
        </select>
      </label>
    {/if}
    <nav aria-label="Folder" class="flex flex-wrap items-center gap-1 font-mono text-[12.5px]">
      <button type="button" class="text-accent hover:underline" onclick={() => (prefix = '')}>{bucket || '…'}</button>
      {#each crumbs as c (c.prefix)}
        <span class="text-faint">/</span>
        <button type="button" class="text-accent hover:underline" onclick={() => (prefix = c.prefix)}>{c.part}</button>
      {/each}
    </nav>
    <div class="ml-auto flex items-center gap-2">
      {#if usage}
        <span class="text-[12.5px] text-muted">{usage.objects}{usage.complete ? '' : '+'} objects, {bytes(usage.bytes)}</span>
      {:else}
        <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={busy || !bucket} onclick={size}><Icon name="layers" class="size-3" />Size</button>
      {/if}
      <input bind:this={fileInput} type="file" multiple class="hidden" onchange={(e) => e.currentTarget.files.length && upload(e.currentTarget.files)} />
      <button type="button" class="btn-primary h-8 px-2.5 text-[12.5px]" disabled={!!uploading || !bucket} onclick={() => fileInput.click()}><Icon name="upload" class="size-3" />{uploading ? `Uploading ${uploading}…` : 'Upload'}</button>
    </div>
  </div>
  {#if error}
    <ErrorState {error} retry={() => retryFn?.()} what="the bucket" compact class="m-3" />
  {:else if !list}
    <Skeleton kind="lines" rows={4} class="m-5" />
  {:else if !list.prefixes.length && !list.objects.length}
    <p class="px-5 py-4 text-[13px] text-muted">{prefix ? 'This folder is empty.' : 'The bucket is empty. Upload files here, or let an app write them with its S3 keys.'}</p>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-[12.5px]">
        <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Name</th><th class="px-3 py-2 text-right font-medium">Size</th><th class="px-3 py-2 font-medium">Modified</th><th class="px-5 py-2"><span class="sr-only">Actions</span></th></tr></thead>
        <tbody>
          {#each list.prefixes as p (p)}
            <tr class="border-t border-line">
              <td class="px-5 py-1.5"><button type="button" class="flex items-center gap-2 font-mono text-accent hover:underline" onclick={() => (prefix = p)}><Icon name="layers" class="size-3.5" />{base(p)}</button></td>
              <td class="px-3 py-1.5 text-right text-faint">—</td><td class="px-3 py-1.5"></td>
              <td class="px-5 py-1.5 text-right"><button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" aria-label="Delete folder {base(p)}" onclick={() => { pick = { prefix: p }; open = true }}><Icon name="x" class="size-3" /></button></td>
            </tr>
          {/each}
          {#each list.objects as o (o.key)}
            <tr class="border-t border-line">
              <td class="max-w-[28rem] truncate px-5 py-1.5 font-mono" title={o.key}>{base(o.key)}</td>
              <td class="px-3 py-1.5 text-right tabular-nums">{bytes(o.size)}</td>
              <td class="px-3 py-1.5 text-muted" title={o.modified}>{ago(o.modified)}</td>
              <td class="px-5 py-1.5 text-right whitespace-nowrap">
                <button type="button" class="btn-ghost h-7 px-2 text-[12px]" aria-label="Download {base(o.key)}" onclick={() => download(o.key)}><Icon name="download" class="size-3" /></button>
                <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" aria-label="Delete {base(o.key)}" onclick={() => { pick = { key: o.key }; open = true }}><Icon name="x" class="size-3" /></button>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if list.next_token}
      <div class="border-t border-line px-5 py-2"><button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" onclick={() => load(true)}>Load more</button></div>
    {/if}
  {/if}
</section>

<Modal bind:open title={pick?.key ? 'Delete the object?' : 'Delete the folder?'}>
  {#if pick?.key}<p><span class="mono">{pick.key}</span> is deleted from <span class="mono">{bucket}</span>. Apps that use it get a 404.</p>
  {:else}<p>Every object under <span class="mono">{pick?.prefix}</span> in <span class="mono">{bucket}</span> is deleted (up to 10,000 per click). There is no undo, except restoring a backup.</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Keep it</button>
    <button type="button" class="btn-danger" disabled={busy} onclick={remove}>{busy ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
