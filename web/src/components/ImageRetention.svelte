<script>
  import { plural } from '../lib/plural.js'
  // The cluster's build image retention: how many of the newest build
  // images each app keeps (unless its source.keep_images says), on or off,
  // what the last hourly run deleted, and Run now.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago, bytes } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false) } = $props()
  let st = $state(null)
  let keep = $state('')
  let on = $state(true)
  let error = $state('')
  let loadError = $state(null)
  let busy = $state('')

  const take = (r) => { st = r; keep = r.keep_images ? String(r.keep_images) : ''; on = !r.off }
  $effect(() => {
    if (!open) return
    st = null; error = ''; loadError = null
    load()
  })
  const load = () => api.imageRetention().then((r) => { take(r); loadError = null }).catch((e) => (loadError = e))
  async function save() {
    busy = 'save'; error = ''
    try { take(await api.putImageRetention({ keep_images: +keep || 0, off: !on })); toast('Image retention saved'); open = false }
    catch (e) { error = e.message } finally { busy = '' }
  }
  async function run() {
    busy = 'run'; error = ''
    try {
      const r = await api.runImageRetention()
      st = { ...st, last_run: r }
      toast(r.error ? `Retention ran with errors: ${r.error}` : `Retention deleted ${plural(r.deleted, 'image')}`, r.error ? 'bad' : 'ok')
    } catch (e) { error = e.message } finally { busy = '' }
  }
</script>

<Modal bind:open title="Build image retention">
  {#if loadError}<ErrorState error={loadError} retry={load} what="the retention settings" compact class="mb-3" />{/if}
  {#if !st}
    {#if !loadError}<Skeleton kind="lines" rows={4} />{/if}
  {:else}
    <p>Every hour flotila deletes old build images from the build registry: per app it keeps the newest ones and every image still in use (the live image, deploys you can roll back to, running instances, previews, builds not deployed yet). The build cache stays; the registry frees the layers at its garbage collection.</p>
    <div class="mt-4 grid gap-3">
      <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={on} class="accent-accent" />Delete old images every hour</label>
      <div>
        <label for="ir-keep" class="mb-1 block text-[13px] font-medium text-ink">Images kept per app</label>
        <input id="ir-keep" class="input mono w-32" type="number" min="1" max="1000" bind:value={keep} placeholder={String(st.default_keep_images)} />
        <p class="mt-1 text-[12px] text-faint">Apps can set their own (<span class="mono">source.keep_images</span>). Empty: {st.default_keep_images}.</p>
      </div>
      <p class="text-[12.5px] text-muted">
        {#if !st.registry}No build registry yet.
        {:else if st.last_run?.last}Last run {ago(st.last_run.last)} on <span class="mono">{st.last_run.registry || st.registry}</span>: {st.last_run.deleted} deleted{st.last_run.freed ? ` (${bytes(st.last_run.freed)})` : ''} of {st.last_run.apps} repositories, {st.last_run.total_deleted} in all.
          {#if st.last_run.error}<span class="block text-bad">{st.last_run.error}</span>{/if}
        {:else}Not run yet.{/if}
      </p>
    </div>
  {/if}
  {#if error}<p role="alert" class="mt-3 text-[13px] text-bad">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-outline" disabled={!st?.registry || !!busy} onclick={run}><Icon name="play" class="size-3.5" />{busy === 'run' ? 'Running…' : 'Run now'}</button>
    <button type="button" class="btn-primary" disabled={!st || !!busy} onclick={save}>{busy === 'save' ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
