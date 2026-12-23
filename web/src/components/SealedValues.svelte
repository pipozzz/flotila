<script>
  // Sealed values: encrypt a secret for this project's flotila.yaml with
  // the cluster's public key, so the file can live in git; only the
  // control plane opens it on plan/apply/GitOps. Shows the current key
  // (and older ones kept for opening); global admins rotate and delete.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { session } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  let k = $state(null)
  let loadError = $state('')
  async function load() {
    try { k = await api.sealKey(); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { load() })

  // Keys are the cluster's: only an admin of the whole cluster changes them.
  const globalAdmin = $derived(session.me?.role === 'admin' && !session.me?.projects?.length)
  const adminWhy = 'Only an admin of the whole cluster rotates or deletes keys.'
  const exact = (t) => new Date(t).toLocaleString()

  // The form.
  let key = $state('')
  let value = $state('')
  let bind = $state(true)
  let tried = $state(false)
  let sealing = $state(false)
  let out = $state(null) // {sealed, key_id, key}
  let sealError = $state('')
  const keyErr = $derived(!key.trim() ? 'The env key the value is for.' : !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(key.trim()) ? 'Letters, digits and _, not starting with a digit (at most 64).' : '')
  async function seal(e) {
    e?.preventDefault()
    tried = true
    if (keyErr) return
    sealing = true; sealError = ''
    try {
      const r = await api.seal({ key: key.trim(), value, project: bind ? project : '' })
      out = { ...r, key: key.trim(), project: bind ? project : '' }
      value = ''; tried = false
    } catch (e) { sealError = e.message } finally { sealing = false }
  }
  const yamlLine = $derived(out ? `${out.key}: ${out.sealed}` : '')

  let rotateOpen = $state(false)
  let busy = $state(false)
  async function rotate() {
    busy = true
    try { k = await api.rotateSealKey(); toast(`New key ${k.key_id}; values sealed with older keys still open`); rotateOpen = false }
    catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  let delKey = $state(null)
  let delOpen = $state(false)
  async function remove() {
    busy = true
    try { k = await api.deleteSealKey(delKey.key_id); toast(`Key ${delKey.key_id} deleted`); delOpen = false }
    catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-sealed">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="lock" class="size-5" /></span>
    <div class="mr-auto max-w-2xl">
      <h2 id="h-sealed" class="text-[15px] font-semibold">Sealed values</h2>
      <p class="text-[12.5px] text-muted">Encrypt a secret for this project’s flotila.yaml so the file can live in git: only this cluster opens it, when the file is planned and applied (also by GitOps).</p>
    </div>
    {#if k}
      <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={!globalAdmin} title={globalAdmin ? 'Make a new key for sealing; older keys still open their values' : adminWhy} onclick={() => (rotateOpen = true)}><Icon name="rotate" class="size-3.5" />Rotate key</button>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  {#if k === null && !loadError}
    <Skeleton kind="lines" rows={2} class="px-5 py-4" />
  {:else if k}
    <div class="grid gap-x-6 gap-y-3 px-5 py-4 text-[13px] sm:grid-cols-[auto_1fr]">
      <span class="text-muted">Cluster key</span>
      <span class="flex min-w-0 flex-wrap items-center gap-2">
        <span class="mono">{k.key_id}</span>
        <span class="text-faint" title={exact(k.created)}>made {ago(k.created)}</span>
      </span>
      <span class="text-muted">Public key</span>
      <span class="flex min-w-0 items-center gap-1">
        <span class="mono min-w-0 truncate text-[12.5px]" title={k.public_key}>{k.public_key}</span>
        <Copy text={k.public_key} label="Copy the public key" />
      </span>
      {#if k.keys.length > 1}
        <span class="text-muted">Older keys</span>
        <ul class="space-y-1">
          {#each k.keys.filter((x) => !x.current) as o (o.key_id)}
            <li class="flex flex-wrap items-center gap-2">
              <span class="mono">{o.key_id}</span>
              <span class="text-faint" title={exact(o.created)}>made {ago(o.created)}</span>
              <span class="chip !text-[10.5px]"><Icon name="check" class="size-3" />still opens values</span>
              <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" disabled={!globalAdmin} title={globalAdmin ? `Delete key ${o.key_id}` : adminWhy} onclick={() => { delKey = o; delOpen = true }}>Delete</button>
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    <form onsubmit={seal} novalidate class="border-t border-line px-5 py-4">
      <h3 class="text-[13px] font-semibold">Seal a value</h3>
      <div class="mt-3 grid gap-4 sm:grid-cols-[minmax(0,14rem)_1fr]">
        <Field label="Env key" id="seal-key" error={tried ? keyErr : ''} hint="The value opens only under this name.">
          <input id="seal-key" class="input mono" bind:value={key} placeholder="DB_PASSWORD" autocomplete="off" spellcheck="false" />
        </Field>
        <Field label="Value" id="seal-value" hint="Sent to the server over TLS to be sealed, never stored or logged.">
          <textarea id="seal-value" class="input mono min-h-[2.5rem] [-webkit-text-security:disc]" rows="1" bind:value={value} autocomplete="off" spellcheck="false" placeholder="the secret"></textarea>
        </Field>
      </div>
      <label class="mt-3 flex items-start gap-3"><Toggle bind:checked={bind} id="seal-bind" label="Only for this project" /><span class="text-[13px]"><span class="font-medium">Only for project {project}</span><span class="block text-muted">The value does not open in another project’s file.</span></span></label>
      {#if sealError}<p role="alert" class="mt-3 text-[12.5px] text-bad">{sealError}</p>{/if}
      <div class="mt-3 flex flex-wrap items-center gap-3">
        <button type="submit" class="btn-primary" disabled={sealing}><Icon name="lock" class="size-3.5" />{sealing ? 'Sealing…' : 'Seal'}</button>
        <span class="text-[12px] text-faint">Or locally: <span class="mono">flotila seal -p {project} KEY=-</span> (the value from stdin)</span>
      </div>
      {#if out}
        <div class="mt-4 rounded-lg bg-surface-2 px-3 py-2.5">
          <div class="flex items-center gap-2 text-[12.5px]">
            <Icon name="check" class="size-3.5 text-ok" />
            <span class="mr-auto">Sealed for <span class="mono">{out.key}</span>{out.project ? ` in ${out.project}` : ''} with key <span class="mono">{out.key_id}</span>. Paste it into the env map:</span>
            <Copy text={yamlLine} label="Copy the env line" />
          </div>
          <p class="mono mt-1.5 break-all text-[12px]" title={yamlLine}>{out.key}: {out.sealed}</p>
        </div>
      {/if}
    </form>
  {/if}
</section>

<Modal bind:open={rotateOpen} title="Rotate the seal key?">
  <p>A new key seals from now on, for every project of the cluster. Values sealed with key <span class="mono">{k?.key_id}</span> still open; seal them again, then delete the old key to retire it.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (rotateOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={rotate}>{busy ? 'Rotating…' : 'Rotate key'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete key {delKey?.key_id ?? ''}?">
  <p>Values sealed with key <span class="mono">{delKey?.key_id}</span> stop opening, in every project: a plan or GitOps sync of a file that still has one fails. This cannot be undone.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn h-9 bg-bad px-4 text-white hover:opacity-90" disabled={busy} onclick={remove}>{busy ? 'Deleting…' : 'Delete key'}</button>
  {/snippet}
</Modal>
