<script>
  // Save an app as a template: env choices per key, a preview of the
  // inputs and the YAML, then save as a custom template (admins).
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { can, session } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { onOpen } from '../lib/follow.svelte.js'

  let { id, name: appName, envKeys = [], open = $bindable(false) } = $props()

  const secretRe = /PASSWORD|PASSWD|PASSPHRASE|SECRET|TOKEN|KEY|PRIVATE|CREDENTIAL|SALT|SIGNING|DSN|(^|_)PASS($|_)|(^|_)AUTH($|_)/
  let name = $state('')
  let title = $state('')
  let env = $state({})
  let includeValues = $state(false)
  let replace = $state(false)
  let preview = $state(null)
  let error = $state('')
  let busy = $state(false)
  const projectAdmin = $derived(can.admin(id))
  const admin = $derived(session.me?.role === 'admin')

  // Reset the choices each time the dialog opens.
  onOpen(() => open, () => {
    name = appName ?? ''
    title = ''
    includeValues = false
    replace = false
    env = Object.fromEntries(envKeys.map((k) => [k, secretRe.test(k.toUpperCase()) ? 'secret' : 'input']))
  })

  const body = (save) => ({ name, title, env: $state.snapshot(env), include_values: includeValues, save, replace })
  // The preview follows the choices.
  $effect(() => {
    if (!open) return
    const b = body(false)
    let alive = true
    const t = setTimeout(() => api.appTemplate(id, b).then((r) => { if (alive) { preview = r; error = '' } })
      .catch((e) => { if (alive) { preview = null; error = e.message } }), 250)
    return () => { alive = false; clearTimeout(t) }
  })

  async function save() {
    busy = true
    try {
      const r = await api.appTemplate(id, body(true))
      toast(`Saved the template ${r.name}`)
      open = false
      go(href.templates())
    } catch (e) {
      error = e.message
    } finally {
      busy = false
    }
  }
  const kindLabel = { env: 'input', secret: 'generated', domain: 'domain', literal: 'literal' }
</script>

<Modal bind:open title="Save {appName} as a template" xl>
  <div class="grid gap-4 sm:grid-cols-2">
    <div>
      <label for="st-name" class="mb-1.5 block text-[13px] font-medium text-ink">Template name</label>
      <input id="st-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" maxlength="30" />
    </div>
    <div>
      <label for="st-title" class="mb-1.5 block text-[13px] font-medium text-ink">Title</label>
      <input id="st-title" class="input" bind:value={title} autocomplete="off" placeholder={name} />
    </div>
  </div>
  <p class="mt-3 text-[12.5px]">The app with its linked databases (renamed after the new instance) and every domain as a required input. Data is not copied.</p>

  {#if envKeys.length}
    <p class="label mb-1.5 mt-4">Environment variables</p>
    <div class="max-h-48 divide-y divide-line overflow-auto rounded-lg border border-line">
      {#each envKeys as k (k)}
        <div class="flex items-center gap-3 px-3 py-1.5 text-[12.5px]">
          <span class="mono min-w-0 flex-1 truncate text-ink">{k}</span>
          <select class="input h-7 w-40 py-0 text-[12px]" aria-label="{k} in the template" bind:value={env[k]}>
            <option value="input">input</option>
            <option value="secret">secret (generated)</option>
            <option value="omit">leave out</option>
          </select>
        </div>
      {/each}
    </div>
    {#if projectAdmin}
      <label class="mt-2 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={includeValues} class="accent-accent" />Current values as the inputs' defaults</label>
      <p class="mt-1 text-[12px] text-faint">{includeValues ? 'A saved template is readable by every user. Secret inputs never carry a value.' : 'Values stay on the server: inputs have no default.'}</p>
    {/if}
  {/if}

  {#if error}<p class="mt-3 text-[12.5px] text-bad" role="alert">{error}</p>{/if}
  {#if preview}
    <p class="label mb-1.5 mt-4">Inputs when deploying</p>
    <div class="max-h-48 overflow-auto rounded-lg border border-line">
      <table class="w-full text-[12.5px]">
        <tbody class="divide-y divide-line">
          {#each preview.inputs as p (p.name)}
            <tr>
              <td class="mono px-3 py-1.5 text-ink">{p.name}</td>
              <td class="px-3 py-1.5"><span class="chip">{kindLabel[p.kind] ?? p.kind}</span>{#if p.required}<span class="ml-1 text-[11px] text-warn">required</span>{/if}</td>
              <td class="mono max-w-[260px] truncate px-3 py-1.5 text-faint" title={p.default ?? p.description}>{p.default ?? p.description ?? ''}</td>
            </tr>
          {:else}
            <tr><td class="px-3 py-2 text-faint">No inputs besides the name.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#each preview.notes ?? [] as n}<p class="mt-1.5 flex items-start gap-1.5 text-[12px] text-warn"><Icon name="alert" class="mt-0.5 size-3 shrink-0" />{n}</p>{/each}
    <div class="mt-4 flex items-center justify-between"><p class="label">YAML</p><Copy text={preview.yaml} label="Copy YAML" /></div>
    <pre class="mono mt-1.5 max-h-64 overflow-auto rounded-lg border border-line bg-surface-2 p-3 text-[12px] leading-relaxed text-ink">{preview.yaml}</pre>
    {#if admin}
      <label class="mt-2 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={replace} class="accent-accent" />Replace a custom template of the same name</label>
    {:else}
      <p class="mt-2 text-[12px] text-faint">Only admins save templates: copy the YAML, or ask an admin. The <a class="text-accent hover:underline" href={href.templates()}>Templates</a> page deploys saved ones.</p>
    {/if}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    {#if admin}
      <button type="button" class="btn-primary" disabled={busy || !preview} onclick={save}><Icon name="plus" class="size-3.5" />{busy ? 'Saving…' : 'Save template'}</button>
    {/if}
  {/snippet}
</Modal>
