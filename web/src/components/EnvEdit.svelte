<script>
  // Inline edits of one env variable on the app's Settings tab (#606): add a
  // key, replace a key's value or remove a key, each one PATCH (env, or a
  // service's own env) and so one deploy and one env history version. Values
  // are write-only: the form never shows a stored value, only names.
  import Icon from './Icon.svelte'
  import EnvKeyAges from './EnvKeyAges.svelte'
  import { api } from '../lib/api.js'
  import { envKeyRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'
  import { splitId } from '../lib/format.js'
  import { loadRefs } from '../lib/refs.js'
  import RefPicker from './RefPicker.svelte'
  import RefWarn from './RefWarn.svelte'
  import RotateSecret from './RotateSecret.svelte'

  // service: '' for the app's env, else that service's own env.
  let { id, keys = [], service = '', editable = false, onchange } = $props()
  const uid = `env-${service || 'app'}-${Math.random().toString(36).slice(2, 7)}`
  let open = $state(false)
  let key = $state('')
  let value = $state('')
  let busy = $state(false)
  let err = $state('')
  let addBtn = $state()
  let keyEl = $state()
  let valEl = $state()
  const where = $derived(service ? `service ${service}` : 'the app')
  const k = $derived(key.trim())
  const exists = $derived(keys.includes(k))

  const target = $derived(splitId(id))
  let refs = $state(null)

  const patch = (env) => (service ? { services: { [service]: { env } } } : { env })

  function start(name = '') {
    key = name; value = ''; err = ''; open = true
    loadRefs(target.project, target.environment).then((r) => (refs = r)).catch(() => {})
    queueMicrotask(() => (name ? valEl : keyEl)?.focus())
  }
  function cancel() {
    open = false; value = ''
    queueMicrotask(() => addBtn?.focus())
  }
  async function save(e) {
    e.preventDefault()
    if (!envKeyRe.test(k) || k.length > 64) { err = 'Letters, digits and _, not starting with a digit, at most 64.'; keyEl?.focus(); return }
    busy = true; err = ''
    try {
      const r = await api.patchApp(id, patch({ [k]: value }))
      offerUndo(id, r, `${exists ? 'Replaced' : 'Added'} ${k} on ${where}: deploying`, () => onchange?.())
      for (const w of r?.warnings ?? []) toast(w.startsWith('env: ') ? w.slice(5) : `Policy warning: ${w}`, 'bad', 8000)
      open = false; value = ''
      onchange?.()
      queueMicrotask(() => addBtn?.focus())
    } catch (x) {
      if (x.held) { toast(x.message, 'ok', 6000); open = false; value = '' } else err = x.message
    } finally { busy = false }
  }
  let rotOpen = $state(false)
  let rotKey = $state('')
  const rotate = (name) => { rotKey = name; rotOpen = true }

  async function remove(name) {
    if (!confirm(`Remove ${name} from ${where}? It redeploys without the variable.`)) return
    busy = true
    try {
      const r = await api.patchApp(id, patch({ [name]: null }))
      offerUndo(id, r, `Removed ${name} from ${where}: deploying`, () => onchange?.())
      onchange?.()
    } catch (x) { toast(x.message, x.held ? 'ok' : 'bad', 6000) } finally { busy = false }
  }
</script>

{#if keys.length || !service}<EnvKeyAges {id} {keys} prefix={service ? `${service}:` : ''} onreplace={editable && !busy ? start : null} onremove={editable && !busy ? remove : null} onrotate={editable && !busy ? rotate : null} />{/if}
{#if editable}<RotateSecret bind:open={rotOpen} target={{ app: id, service }} key={rotKey} ondone={() => onchange?.()} />{/if}

{#if editable}
  {#if open}
    <form class="mt-3 rounded-lg border border-line bg-surface-2/50 p-3" onsubmit={save} aria-label="{exists ? 'Replace' : 'Add'} a variable of {where}">
      <div class="grid gap-2 sm:grid-cols-[minmax(0,12rem)_minmax(0,1fr)]">
        <label class="grid gap-1 text-[12px] text-muted" for="{uid}-k">Name
          <input bind:this={keyEl} id="{uid}-k" class="input mono h-8 text-[12.5px]" bind:value={key} placeholder="FEATURE_FLAG" autocomplete="off" spellcheck="false"
            list="{uid}-keys" aria-invalid={err && !envKeyRe.test(k) ? 'true' : undefined} aria-describedby={err ? `${uid}-err` : undefined} />
        </label>
        <label class="grid gap-1 text-[12px] text-muted" for="{uid}-v">Value
          <textarea bind:this={valEl} id="{uid}-v" class="input mono min-h-8 py-1.5 text-[12.5px]" rows="1" bind:value={value} autocomplete="off" spellcheck="false"
            placeholder={exists ? 'the new value' : 'value'}></textarea>
        </label>
      </div>
      <RefWarn {value} {refs} self={target.name} />
      <datalist id="{uid}-keys">{#each keys as x (x)}<option value={x}></option>{/each}</datalist>
      <p class="mt-2 text-[11.5px] leading-snug text-faint">{exists ? `Replaces the stored value of ${k}.` : 'A new variable.'} Saving redeploys the app; the value is not shown again.</p>
      {#if err}<p id="{uid}-err" role="alert" class="mt-1.5 text-[12px] text-bad">{err}</p>{/if}
      <div class="mt-2.5 flex flex-wrap items-center justify-end gap-2">
        <span class="mr-auto"><RefPicker project={target.project} environment={target.environment} self={target.name} target="{uid}-v" oninsert={(v) => (value = v)} /></span>
        <button type="button" class="btn-ghost h-8 px-3 text-[12.5px]" onclick={cancel}>Cancel</button>
        <button type="submit" class="btn-primary h-8 px-3 text-[12.5px]" disabled={busy || !k}>{busy ? 'Saving…' : exists ? 'Replace and deploy' : 'Add and deploy'}</button>
      </div>
    </form>
  {:else}
    <button bind:this={addBtn} type="button" class="btn-ghost mt-2 h-7 px-2 text-[12px]" disabled={busy} onclick={() => start()}><Icon name="plus" class="size-3" />Add variable{service ? ` to ${service}` : ''}</button>
  {/if}
{/if}
