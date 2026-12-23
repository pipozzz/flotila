<script>
  // Install or change a platform component from its job file: the job's
  // variables, a preview of what Nomad would change, then apply.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { open = $bindable(false), key, ondone } = $props()
  let form = $state(null)
  let values = $state({})
  let error = $state('')
  let plan = $state(null)
  let planning = $state(false)
  let applying = $state(false)
  let loadError = $state(null)

  $effect(() => {
    if (!open || !key) return
    form = null; plan = null; error = ''; loadError = null
    load()
  })
  const load = () => api.componentInstall(key).then((f) => {
    form = f; loadError = null
    values = Object.fromEntries(f.variables.map((v) => [v.name, v.value]))
  }).catch((e) => (loadError = e))
  // A change of a value makes the preview stale.
  $effect(() => { JSON.stringify(values); plan = null })

  async function preview() {
    planning = true; error = ''
    try { plan = await api.planComponent(key, values) } catch (e) { error = e.message } finally { planning = false }
  }
  async function apply() {
    applying = true; error = ''
    try {
      await api.putComponent(key, values)
      toast(`${form.title} ${form.installed ? 'updated' : 'installed'}: Nomad is placing it`)
      open = false
      ondone?.()
    } catch (e) { error = e.message } finally { applying = false }
  }
  const nothing = $derived(plan && (plan.type === 'None' || !plan.changes.length))
</script>

<Modal bind:open title={form ? `${form.installed ? 'Settings of' : 'Install'} ${form.title}` : 'Component'} wide>
  {#if loadError}<ErrorState error={loadError} retry={load} what="the component" compact class="mb-3" />{/if}
  {#if !form}
    {#if !loadError}<Skeleton kind="lines" rows={5} />{/if}
  {:else}
    <p>From <code class="mono">{form.file}</code> of this flotila release, with these variables.</p>
    {#if form.updates?.length}
      <div class="mt-2 rounded-lg border border-info/30 bg-info/5 p-2.5 text-[12.5px]">
        <p class="font-medium text-info">This release updates</p>
        {#each form.updates as u (u.variable)}<p class="mono mt-0.5 break-all text-[11.5px]">{u.variable}: {u.from} → {u.to}</p>{/each}
      </div>
    {/if}
    {#each form.notes ?? [] as n, i (i)}
      <p class="mt-2 flex gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />{n}</p>
    {/each}
    <div class="mt-4 grid gap-3">
      {#each form.variables as v (v.name)}
        <div>
          {#if v.type === 'bool'}
            <label class="flex items-center gap-2 text-[13px] font-medium text-ink"><input type="checkbox" class="size-4" checked={values[v.name] === 'true'} onchange={(e) => (values[v.name] = String(e.currentTarget.checked))} /><span class="mono">{v.name}</span></label>
          {:else}
            <label for="cv-{v.name}" class="mb-1 flex items-baseline gap-2 text-[13px] font-medium text-ink"><span class="mono">{v.name}</span>{#if v.required}<span class="text-[11.5px] font-normal text-bad">required</span>{/if}</label>
            <input id="cv-{v.name}" class="input {v.type === 'number' ? '' : 'mono'}" type={v.type === 'number' ? 'number' : 'text'} bind:value={values[v.name]} placeholder={v.default} autocomplete="off" />
          {/if}
          {#if v.description}<p class="mt-1 text-[12px] text-faint">{v.description}</p>{/if}
          {#if v.default && values[v.name] !== v.default}<p class="mt-0.5 text-[11.5px] text-faint">Default: <span class="mono">{v.default}</span></p>{/if}
        </div>
      {/each}
    </div>
    {#if plan}
      <div class="mt-4 rounded-lg border border-line bg-surface-2 p-3 text-[12.5px]">
        <p class="font-medium text-ink">{plan.type === 'Added' ? 'A new job' : nothing ? 'Nothing changes' : 'Changes'}</p>
        {#if plan.type !== 'Added' && plan.changes.length}
          <ul class="mono mt-1.5 max-h-48 space-y-0.5 overflow-y-auto text-[11.5px]">{#each plan.changes as c, i (i)}<li class="break-all">{c}</li>{/each}</ul>
        {/if}
        {#each Object.entries(plan.failed_placements ?? {}) as [g, why] (g)}
          <p class="mt-2 text-warn"><Icon name="alert" class="mr-1 inline size-3.5" />Group <span class="mono">{g}</span> cannot be placed now: {why}</p>
        {/each}
        {#if plan.warnings}<p class="mt-2 text-warn">{plan.warnings}</p>{/if}
      </div>
    {/if}
  {/if}
  {#if error}<p role="alert" class="mt-3 text-[13px] text-bad">{error}</p>{/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if !plan}
      <button type="button" class="btn-outline" disabled={!form || planning} onclick={preview}>{planning ? 'Planning…' : 'Preview changes'}</button>
    {:else}
      <button type="button" class="btn-primary" disabled={applying || (nothing && form?.installed)} onclick={apply}>{applying ? 'Applying…' : form?.installed ? 'Apply' : 'Install'}</button>
    {/if}
  {/snippet}
</Modal>
