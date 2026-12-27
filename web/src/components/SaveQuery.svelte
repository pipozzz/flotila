<script>
  // Save the console's text as a saved query (POST /api/addons/{id}/queries):
  // name, description, mine or shared with the project, this database or
  // every database of its kind, writes (the project's admins), and a type
  // and default per :name parameter found in the text.
  import { untrack } from 'svelte'
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { queryParams } from '../lib/sqlqueries.js'

  let { id, kind, sql = '', write = false, open = $bindable(false), saved } = $props()

  let name = $state('')
  let description = $state('')
  let shared = $state(false)
  let scope = $state('database')
  let writes = $state(false)
  let params = $state([])
  let busy = $state(false)
  let error = $state('')

  $effect(() => {
    if (!open) return
    const names = queryParams(kind, sql)
    const prev = untrack(() => Object.fromEntries(params.map((p) => [p.name, p])))
    params = names.map((n) => prev[n] ?? { name: n, type: 'string', default: '' })
    writes = untrack(() => write) && can.admin(id)
    error = ''
  })

  async function save(e) {
    e.preventDefault()
    if (busy) return
    busy = true
    error = ''
    try {
      const q = await api.saveDbQuery(id, { name, description, sql, write: writes, shared, scope, params: params.map((p) => ({ ...p })) })
      toast(`Saved “${q.name}”.`)
      saved?.(q)
      open = false
      name = description = ''
    } catch (err) { error = err.message } finally { busy = false }
  }
</script>

<Modal bind:open title="Save query" wide>
  <form id="save-query" class="grid gap-3" onsubmit={save}>
    <div class="grid gap-3 sm:grid-cols-2">
      <div>
        <label for="sq-name" class="mb-1.5 block text-[13px] font-medium text-ink">Name</label>
        <input id="sq-name" class="input" maxlength="60" required bind:value={name} placeholder="Orders of a customer" />
      </div>
      <div>
        <label for="sq-where" class="mb-1.5 block text-[13px] font-medium text-ink">For</label>
        <select id="sq-where" class="input" bind:value={scope}>
          <option value="database">This database</option>
          <option value="kind">Every {kind} database{shared ? ' of the project' : ''}</option>
        </select>
      </div>
    </div>
    <div>
      <label for="sq-desc" class="mb-1.5 block text-[13px] font-medium text-ink">Description <span class="font-normal text-faint">(optional)</span></label>
      <input id="sq-desc" class="input" maxlength="500" bind:value={description} />
    </div>
    <pre class="max-h-40 overflow-auto rounded-lg border border-line bg-surface-2 p-2 font-mono text-[12px] whitespace-pre-wrap">{sql}</pre>
    <fieldset class="grid gap-2">
      <legend class="mb-1 text-[13px] font-medium text-ink">Parameters</legend>
      {#if params.length}
        {#each params as p, i (p.name)}
          <div class="grid items-center gap-2 sm:grid-cols-[8rem_7rem_1fr]">
            <span class="mono text-[12.5px]">:{p.name}</span>
            <label class="sr-only" for="sq-t-{i}">Type of {p.name}</label>
            <select id="sq-t-{i}" class="input h-8 text-[12.5px]" bind:value={p.type}>
              <option value="string">string</option><option value="int">int</option><option value="float">float</option><option value="bool">bool</option>
            </select>
            <label class="sr-only" for="sq-d-{i}">Default of {p.name}</label>
            <input id="sq-d-{i}" class="input h-8 text-[12.5px]" placeholder="Default (empty: asked each run)" bind:value={p.default} />
          </div>
        {/each}
      {:else}
        <p class="text-[12.5px] text-muted">None. Write <span class="mono">:name</span> in the text where a value goes; it is bound as a literal of its type, never as text.</p>
      {/if}
    </fieldset>
    <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={shared} disabled={!can.deploy(id)} />Share with the project</label>
    {#if can.admin(id)}
      <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={writes} />Writes (runs as the superuser; only the project's admins run it)</label>
    {/if}
    {#if error}<p role="alert" class="text-[12.5px] text-bad">{error}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="save-query" class="btn-primary" disabled={busy || !name.trim()}><Icon name="check" class="size-3.5" />{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
