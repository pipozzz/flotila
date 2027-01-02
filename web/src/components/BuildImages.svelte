<script>
  // A git app's build images in the build registry: newest first, with
  // size and age, why each one is kept (the newest keep_images, or in use:
  // the app's image, a deploy of the rollback window, a running
  // allocation, a preview) and, for the project's admin, Delete on those
  // the retention would remove anyway or that are simply not in use.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago, bytes } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let showAll = $state(false)
  let del = $state(null)
  let delOpen = $state(false)
  let busy = $state(false)

  const load = () => api.appImages(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => { id; load() })

  const images = $derived(v?.images ?? [])
  const shown = $derived(showAll ? images : images.slice(0, 10))
  const total = $derived(images.reduce((n, x) => n + (x.size || 0), 0))
  const going = $derived(images.filter((x) => !x.kept))
  const short = (d) => (d ? d.slice(7, 19) : '')

  async function remove() {
    busy = true
    try {
      await api.deleteAppImage(id, del.tag)
      toast(`Image ${del.tag} deleted; the registry frees its layers at its next garbage collection`)
      delOpen = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card overflow-hidden {cls}" aria-labelledby="h-images-{id}">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
    <h2 id="h-images-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="box" class="size-4 text-muted" />Images</h2>
    {#if v?.registry}
      <span class="text-[12px] text-faint">
        {images.length} in <span class="mono">{v.repository}</span>{total ? `, ${bytes(total)}` : ''}.
        {#if v.retention}Keeps the newest {v.keep} and every image in use{going.length ? `; ${going.length} go at the next hourly run` : ''}.{:else}Retention is off for the cluster.{/if}
      </span>
    {/if}
  </div>
  {#if error}<ErrorState {error} retry={load} what="the images" compact class="m-3" />{/if}
  {#if v === null}
    {#if !error}<Skeleton rows={2} h="h-8" class="m-4" />{/if}
  {:else if !v.registry}
    <p class="px-5 py-3 text-[13px] text-faint">No build registry: builds are off. An admin installs the Build registry on the Components page (or sets FLOTILA_REGISTRY).</p>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-[12.5px]">
        <thead><tr class="text-left [&>th]:label [&>th]:px-5 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Tag</th><th scope="col">Size</th><th scope="col">Built</th><th scope="col">Kept</th><th scope="col"><span class="sr-only">Actions</span></th></tr></thead>
        <tbody class="divide-y divide-line">
          {#each shown as x (x.tag)}
            <tr>
              <td class="px-5 py-2"><span class="mono font-medium">{x.tag}</span><span class="mono block text-[11px] text-faint" title={x.digest}>{short(x.digest)}{#if x.platforms?.length}<span title="An image index: one image per platform"> · {x.platforms.join(', ')}</span>{/if}</span></td>
              <td class="px-5 py-2 tabular-nums text-muted">{x.size ? bytes(x.size) : '—'}</td>
              <td class="px-5 py-2 text-muted">{x.created ? ago(x.created) : '—'}</td>
              <td class="max-sm:min-w-52 px-5 py-2">
                {#if x.kept === 'in use'}
                  <span class="rounded-md bg-accent/15 px-1.5 py-0.5 text-[11px] font-semibold text-accent">in use</span>
                  <span class="block text-[11.5px] text-faint">{x.in_use.join('; ')}</span>
                {:else if x.kept === 'newest'}<span class="text-muted">newest {v.keep}</span>
                {:else if x.kept === 'shared'}<span class="text-muted" title="Another kept tag points to the same image">shared</span>
                {:else if x.kept}<span class="text-muted">{x.kept}</span>
                {:else}<span class="text-warn">deleted at the next run</span>{/if}
              </td>
              <td class="px-5 py-2 text-right">
                {#if can.admin(id) && !x.in_use}
                  <button type="button" class="btn-ghost size-7 px-0" aria-label="Delete image {x.tag}" onclick={() => { del = x; delOpen = true }}><Icon name="x" class="size-3.5" /></button>
                {/if}
              </td>
            </tr>
          {:else}
            <tr><td colspan="5" class="px-5 py-6 text-center text-[13px] text-faint">No build images yet.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-2.5 text-[12px] text-muted">
      {#if images.length > 10}
        <button type="button" class="text-accent hover:underline" onclick={() => (showAll = !showAll)}>{showAll ? 'Show the newest 10' : `Show all ${images.length}`}</button>
      {/if}
      {#if v.cache}<span>Build cache <span class="mono">:{v.cache.tag}</span>{v.cache.size ? `, ${bytes(v.cache.size)}` : ''} (always kept)</span>{/if}
      <span class="ml-auto">How many to keep: <span class="mono">source.keep_images</span> (Build images to keep in the app's settings).</span>
    </div>
  {/if}
</section>

<Modal bind:open={delOpen} title="Delete image {del?.tag ?? ''}?">
  <p class="text-[13.5px] text-muted">The image goes from the build registry now (other tags of the same image too); a rollback to its build is no longer possible. The registry frees its layers at its next garbage collection.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy} onclick={remove}>Delete</button>
  {/snippet}
</Modal>
