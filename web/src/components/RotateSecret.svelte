<script>
  // Rotate a generated secret (#792): a confirm dialog for one env key of an
  // app (or one of its services) or an env group. The server makes a new
  // random value of the same shape (or the format given) and deploys it as
  // one env change; the value is never shown. target: {app, service?} or
  // {project, group, environment?}; key: the key name.
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), target = null, key = '', ondone } = $props()
  const formats = ['hex', 'HEX', 'alnum', 'digits', 'base64', 'base64url', 'uuid']
  let format = $state('')
  let length = $state('')
  let busy = $state(false)
  let err = $state('')
  $effect(() => { if (open) { format = ''; length = ''; err = '' } })
  const where = $derived(target?.group
    ? `env group ${target.environment ? target.environment + '/' : ''}${target.group}`
    : target?.service ? `service ${target.service}` : 'the app')
  const restarts = $derived(target?.group ? 'Every app that takes the group redeploys with the new value.' : 'The app redeploys with the new value.')

  async function rotate() {
    busy = true; err = ''
    const body = { keys: [key] }
    if (target?.service) body.service = target.service
    if (format) body.format = length ? `${format}:${length}` : format
    try {
      const r = target?.group
        ? await api.rotateGroupEnv(target.project, target.group, target.environment, body)
        : await api.rotateEnv(target.app, body)
      toast(`Rotated ${key} on ${where}: deploying`)
      for (const w of r?.warnings ?? []) toast(w.startsWith('env: ') ? w.slice(5) : `Policy warning: ${w}`, 'bad', 8000)
      open = false
      ondone?.()
    } catch (x) {
      if (x.held) { toast(x.message, 'ok', 6000); open = false; ondone?.() } else err = x.message
    } finally { busy = false }
  }
</script>

<Modal bind:open title="Rotate {key}?">
  {#snippet children()}
    <p>A new random value of the same shape (length, alphabet and a prefix like <code class="mono">sk_</code>) replaces the stored value of <span class="mono">{key}</span> on {where}. {restarts}</p>
    <p class="mt-2 text-[12.5px] text-muted">The value is never shown. Anything outside the cluster that still sends the old value stops working: rotate only secrets your apps make up or share through flotila. References, external and sealed secrets, keys and providers' tokens are refused.</p>
    <details class="mt-3 text-[12.5px]">
      <summary class="cursor-pointer text-muted">Format</summary>
      <div class="mt-2 grid gap-2 sm:grid-cols-2">
        <label class="grid gap-1 text-[12px] text-muted" for="rot-format">Alphabet
          <select id="rot-format" class="input h-8" bind:value={format}>
            <option value="">Like the current value</option>
            {#each formats as f (f)}<option value={f}>{f}</option>{/each}
          </select>
        </label>
        <label class="grid gap-1 text-[12px] text-muted" for="rot-len">Length <span class="text-faint">(after a prefix; empty: the current one)</span>
          <input id="rot-len" type="number" min="8" max="4096" class="input h-8" bind:value={length} disabled={!format || format === 'uuid'} />
        </label>
      </div>
    </details>
    {#if err}<p role="alert" class="mt-3 text-[12.5px] text-bad">{err}</p>{/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={rotate}>{busy ? 'Rotating…' : 'Rotate and deploy'}</button>
  {/snippet}
</Modal>
