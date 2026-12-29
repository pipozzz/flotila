<script>
  // Change one thing of a service from the app's Overview, without the
  // whole form: its size or its domains. One PATCH, so one deploy.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import SizePresetPicker from './SizePresetPicker.svelte'
  import Field from './form/Field.svelte'
  import Stepper from './form/Stepper.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { domainError } from '../lib/forms.js'
  import { href } from '../lib/router.svelte.js'
  import { defaultPresets, loadPresets } from '../lib/sizes.js'
  import { splitId } from '../lib/format.js'
  import { sys } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { offerUndo } from '../lib/undo.js'
  import { onOpen } from '../lib/follow.svelte.js'

  // edit: null (closed) or { what: 'size' | 'domains', service: <the record's> }.
  let { id, edit = $bindable(null), onchange = () => {} } = $props()
  const uid = 'quick'
  let open = $state(false)
  let cpu = $state(0), mem = $state(0), limit = $state(0)
  let domains = $state([])
  let busy = $state(false)
  let err = $state('')
  let presets = $state({ presets: defaultPresets, currency: '' })
  const s = $derived(edit?.service)

  onOpen(() => edit, () => {
    ;({ cpu = 0, memory_mb: mem = 0, memory_max_mb: limit = 0 } = edit.service)
    domains = [...(edit.service.domains ?? [])]
    err = ''; open = true
    if (edit.what === 'size') loadPresets(splitId(id).project).then((r) => (presets = r)).catch(() => {})
  })
  $effect(() => { if (!open && edit) edit = null })

  function pick(p) {
    cpu = p.cpu; mem = p.memory_mb
    const burst = p.memory_max_mb > p.memory_mb && (presets.memory_oversubscription ?? sys.info?.memory_oversubscription) === true
    limit = burst ? p.memory_max_mb : 0
  }
  async function save(e) {
    e.preventDefault()
    const name = s.name
    const patch = edit.what === 'size'
      ? { cpu: +cpu, memory_mb: +mem, memory_max_mb: +limit > +mem ? +limit : null }
      : { domains: [...domains] }
    busy = true; err = ''
    try {
      const r = await api.patchApp(id, { services: { [name]: patch } })
      offerUndo(id, r, `${edit.what === 'size' ? 'New size' : 'New domains'} of ${name}: deploying`, onchange)
      for (const w of r?.warnings ?? []) toast(w, 'bad', 8000)
      open = false
      onchange()
    } catch (x) {
      if (x.held) { toast(x.message, 'ok', 6000); open = false } else err = x.message
    } finally { busy = false }
  }
</script>

<Modal bind:open title={edit?.what === 'domains' ? `Domains of ${s?.name}` : `Size of ${s?.name ?? ''}`}>
  {#if edit}
    <form id="{uid}-form" onsubmit={save} novalidate class="space-y-4">
      {#if edit.what === 'size'}
        <SizePresetPicker id="{uid}-size" presets={presets.presets} currency={presets.currency} {cpu} {mem} max={limit} onpick={pick} />
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="CPU" id="{uid}-cpu"><Stepper id="{uid}-cpu" bind:value={cpu} min={10} max={16000} step={100} suffix="MHz" /></Field>
          <Field label="Memory" id="{uid}-mem"><Stepper id="{uid}-mem" bind:value={mem} min={16} max={65536} step={128} suffix="MB" /></Field>
        </div>
      {:else}
        <Field label="Domains" id="{uid}-dom" hint="Enter or comma adds a domain. Point its DNS at the edge; the certificate comes by itself.">
          <TagInput id="{uid}-dom" bind:values={domains} placeholder="app.example.com" validate={domainError} mono />
        </Field>
      {/if}
      <p class="text-[12.5px] text-faint">Saving replaces the instances one by one. <a class="text-accent hover:underline" href={href.editApp(id, 'services')}>All settings of the service</a></p>
      {#if err}<p class="rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[12.5px] text-bad" role="alert">{err}</p>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="{uid}-form" class="btn-primary" disabled={busy}><Icon name="rocket" class="size-3.5" />{busy ? 'Saving…' : 'Save and deploy'}</button>
  {/snippet}
</Modal>
