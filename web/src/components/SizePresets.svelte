<script>
  // Size presets (#834): the named CPU/memory sizes the app and database
  // forms offer, with what each costs a month (the cluster's prices) and,
  // in a project, how many more instances its quota has room for. On the
  // Cluster page (no project) cluster admins edit the list; in a project's
  // settings they edit its overrides: an allow list and presets of its own
  // (same name: replaced). Records keep numbers, so edits change nothing
  // that runs.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { forgetPresets, presetCost } from '../lib/sizes.js'

  let { project = '' } = $props()
  let r = $state(null)
  let error = $state(null)
  const load = () => api.sizePresets(project).then((x) => { r = x; error = null }).catch((e) => { error = e })
  $effect(() => { project; load() })

  const admin = $derived(!!r?.record && can.admin())
  let seq = 0
  let edit = $state(null) // { rows: [{key, name, cpu, memory_mb, memory_max_mb}], allow: [names] }
  const row = (p) => ({ key: ++seq, name: p.name, cpu: p.cpu, memory_mb: p.memory_mb, memory_max_mb: p.memory_max_mb || '' })
  function start() {
    const rec = r.record
    if (project) {
      const own = rec.projects?.[project] ?? {}
      edit = { rows: (own.presets ?? []).map(row), allow: [...(own.allow ?? [])] }
    } else edit = { rows: rec.presets.map(row), allow: [] }
  }
  // Names a project may allow: the cluster's and its own rows.
  const allNames = $derived(edit && project ? [...new Set([...(r.record.presets ?? []).map((p) => p.name), ...edit.rows.map((x) => x.name.trim().toLowerCase()).filter(Boolean)])] : [])
  const body = (x) => ({ name: x.name.trim().toLowerCase(), cpu: +x.cpu, memory_mb: +x.memory_mb, ...(+x.memory_max_mb ? { memory_max_mb: +x.memory_max_mb } : {}) })
  let busy = $state(false)
  async function save(e) {
    e.preventDefault()
    const rec = structuredClone($state.snapshot(r.record))
    rec.projects ??= {}
    if (project) {
      const own = { presets: edit.rows.map(body), allow: edit.allow.filter((a) => allNames.includes(a)) }
      if (own.presets.length || own.allow.length) rec.projects[project] = own
      else delete rec.projects[project]
    } else rec.presets = edit.rows.map(body)
    delete rec.updated_by
    busy = true
    try {
      await api.putSizePresets(rec)
      forgetPresets()
      toast(project ? `Size presets of ${project} saved` : 'Size presets saved')
      edit = null
      await load()
    } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  async function reset() {
    busy = true
    try {
      await api.deleteSizePresets()
      forgetPresets()
      toast('Size presets: back to the defaults')
      edit = null
      await load()
    } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  const fits = (n) => (n == null ? '–' : n < 0 ? 'no limit' : String(n))
</script>

<section class="card mt-6 p-5" aria-labelledby="h-sizes-{project || 'cluster'}">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="cpu" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-sizes-{project || 'cluster'}" class="flex items-center gap-1 text-[15px] font-semibold">Size presets <HelpLink key="card.sizePresets" /></h2>
      <p class="mt-0.5 text-[12.5px] text-muted">{project ? 'The sizes the app and database forms offer in this project' : 'Named CPU and memory sizes the app and database forms offer'}; apps keep the numbers, so a change here changes nothing that runs.{#if r?.defaults} The built-in defaults until an admin saves a list.{/if}</p>
    </div>
    {#if admin && !edit}<button type="button" class="btn-ghost border border-line" onclick={start}><Icon name="settings" class="size-3.5" />{project ? 'Edit for this project' : 'Edit'}</button>{/if}
  </div>

  {#if error}
    <ErrorState {error} retry={() => load()} compact class="mt-4" />
  {:else if !r}
    <Skeleton rows={2} class="mt-4" />
  {:else if !edit}
    <div class="mt-4 overflow-x-auto">
      <table class="w-full text-left text-[13px]">
        <thead class="text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-3 py-1.5 font-medium">Size</th><th class="px-3 py-1.5 font-medium">CPU</th><th class="px-3 py-1.5 font-medium">Memory</th><th class="px-3 py-1.5 font-medium">Limit</th><th class="px-3 py-1.5 font-medium">A month</th>{#if r.quota}<th class="px-3 py-1.5 font-medium">Fit the quota</th>{/if}</tr>
        </thead>
        <tbody>
          {#each r.presets as p (p.name)}
            <tr class="border-t border-line">
              <td class="px-3 py-2 font-semibold uppercase">{p.name}</td>
              <td class="mono px-3 py-2">{p.cpu} MHz</td>
              <td class="mono px-3 py-2">{p.memory_mb} MB</td>
              <td class="mono px-3 py-2 text-muted">{p.memory_max_mb ? `${p.memory_max_mb} MB` : '–'}</td>
              <td class="px-3 py-2">{p.monthly != null ? presetCost(p, r.currency) : '–'}</td>
              {#if r.quota}<td class="px-3 py-2">{fits(p.fits)}</td>{/if}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if r.memory_oversubscription === false}<p class="mt-2 text-[12px] text-faint">Memory oversubscription is off in Nomad's scheduler: a preset's limit is left out when it is picked.</p>{/if}
    {#if r.presets.some((p) => p.monthly == null)}<p class="mt-2 text-[12px] text-faint">Set the cluster's prices (Cost estimate) to see what each size costs.</p>{/if}
  {:else}
    <form class="mt-4 grid gap-3" onsubmit={save} novalidate>
      {#if project}
        <fieldset>
          <legend class="text-[13px] font-medium">Offer only</legend>
          <p class="text-[12px] text-faint">None checked: every size.</p>
          <div class="mt-1.5 flex flex-wrap gap-3">
            {#each allNames as n (n)}
              <label class="flex items-center gap-1.5 text-[13px]"><input type="checkbox" checked={edit.allow.includes(n)} onchange={(e) => { edit.allow = e.currentTarget.checked ? [...edit.allow, n] : edit.allow.filter((x) => x !== n) }} /><span class="uppercase">{n}</span></label>
            {/each}
          </div>
        </fieldset>
        <p class="text-[13px] font-medium">Sizes of this project <span class="text-[11.5px] font-normal text-faint">replace the cluster's of the same name</span></p>
      {/if}
      {#each edit.rows as x, i (x.key)}
        <div class="grid grid-cols-2 gap-2 sm:grid-cols-[1fr_1fr_1fr_1fr_auto]">
          <input class="input mono" bind:value={x.name} placeholder="m" aria-label="Name of size {i + 1}" maxlength="16" />
          <input class="input mono" type="number" min="10" bind:value={x.cpu} aria-label="CPU of size {i + 1} (MHz)" title="CPU (MHz)" />
          <input class="input mono" type="number" min="16" bind:value={x.memory_mb} aria-label="Memory of size {i + 1} (MB)" title="Memory reserved (MB)" />
          <input class="input mono" type="number" min="0" bind:value={x.memory_max_mb} aria-label="Memory limit of size {i + 1} (MB, optional)" title="Memory limit (MB), empty = the reservation" placeholder="limit" />
          <button type="button" class="btn-ghost h-9 hover:!text-bad" aria-label="Remove size {i + 1}" onclick={() => edit.rows.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
        </div>
      {/each}
      <div class="flex flex-wrap items-center gap-2">
        <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={edit.rows.length >= 20} onclick={() => edit.rows.push({ key: ++seq, name: '', cpu: 500, memory_mb: 512, memory_max_mb: '' })}><Icon name="plus" class="size-3" />Size</button>
        {#if !project && !r.defaults}<button type="button" class="btn-ghost mr-auto h-8 text-[12.5px] hover:!text-bad" onclick={reset} disabled={busy}>Back to the defaults</button>{:else}<span class="mr-auto"></span>{/if}
        <button type="button" class="btn-ghost" onclick={() => (edit = null)}>Cancel</button>
        <button type="submit" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
      </div>
    </form>
  {/if}
</section>
