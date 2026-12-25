<script>
  import { plural } from '../lib/plural.js'
  // Cluster → a node's meta (admin): the agent's configuration keys and
  // those set through Nomad's node meta API, edited here. Placement spreads
  // services over a meta key (placement.spread). Keys flotila_* (edge, edge
  // DNS) and connect.* (Nomad) are reserved: a change needs a confirmation.
  // edit(node) opens the dialog from the node table.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  const keyRe = /^[a-zA-Z0-9_]{1,64}$/
  const isReserved = (k) => k.startsWith('flotila_') || k.startsWith('connect.')

  let open = $state(false)
  let node = $state(null)
  let view = $state(null)
  let loadError = $state(null)
  // rows: { key, value, orig (the current value; null: new or a removed
  // configuration key), entry, remove, restore (set a removed one again) }
  let rows = $state([])
  let add = $state({ key: '', value: '' })
  let addError = $state('')
  let confirmed = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  let keyInput = $state()

  function fill(v) {
    view = v
    rows = v.entries.map((e) => ({ key: e.key, value: e.value, orig: e.removed ? null : e.value, entry: e, remove: false, restore: false }))
  }
  export async function edit(n) {
    node = n
    view = null
    loadError = null; saveError = addError = ''
    add = { key: '', value: '' }
    confirmed = false
    open = true
    await load()
  }
  async function load() {
    try { fill(await api.nodeMeta(node.id)); loadError = null } catch (e) { loadError = e }
  }

  // The change the rows describe.
  const change = $derived.by(() => {
    const set = {}, unset = []
    for (const r of rows) {
      if (r.remove) { if (r.orig !== null) unset.push(r.key); continue }
      if (r.entry?.removed && !r.restore) continue
      if (r.orig === null || r.value !== r.orig) set[r.key] = r.value
    }
    return { set, unset }
  })
  const count = $derived(Object.keys(change.set).length + change.unset.length)
  const reservedTouched = $derived([...Object.keys(change.set), ...change.unset].filter(isReserved).sort())
  const valueError = (r) => r.value.length > 512 ? 'At most 512 characters' : /[\u0000-\u001f\u007f]/.test(r.value) ? 'No control characters' : ''
  const invalid = $derived(rows.some((r) => !r.remove && valueError(r)))

  function addRow(e) {
    e?.preventDefault()
    const k = add.key.trim()
    if (!keyRe.test(k)) { addError = 'Letters, digits and _ (up to 64), so placement.spread can use it'; return }
    const have = rows.find((r) => r.key === k)
    if (have) {
      if (have.entry?.removed || have.remove) { have.remove = false; have.restore = true; have.value = add.value; add = { key: '', value: '' }; addError = ''; return }
      addError = `${k} is already set: change its value above`
      return
    }
    rows.push({ key: k, value: add.value, orig: null, entry: null, remove: false, restore: false })
    add = { key: '', value: '' }
    addError = ''
    keyInput?.focus()
  }

  async function save() {
    saving = true
    saveError = ''
    try {
      const v = await api.patchNodeMeta(node.id, { set: change.set, unset: change.unset, confirm: reservedTouched.length > 0 && confirmed })
      fill(v)
      confirmed = false
      toast(`${node.name}: meta saved; the node list shows it within about 10 s`)
      open = false
      onchange()
    } catch (e) { saveError = e.message } finally { saving = false }
  }
  $effect(() => { if (open && view) keyInput?.focus() })
</script>

<Modal bind:open title="Meta of {node?.name}" wide>
  {#snippet children()}
    <p class="text-[13px]">Labels on the node, such as <code class="mono">zone=a</code>. Services spread over a key with <span class="text-ink">Placement → Spread instances</span>, and job constraints read it as <code class="mono">{'${meta.KEY}'}</code>.</p>
    {#if loadError}
      <ErrorState error={loadError} retry={load} what="the node's meta" compact class="mt-4" />
    {:else if !view}
      <Skeleton kind="lines" rows={3} class="mt-4" />
    {:else}
      {#if !rows.length}
        <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px]">No meta on this node yet. Add a key below, for example <code class="mono">zone</code> with the machine's data center.</p>
      {:else}
        <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
          {#each rows as r (r.key)}
            {@const removedCfg = r.entry?.removed && !r.restore}
            <li class="grid gap-2 px-3 py-2 sm:grid-cols-[minmax(0,11rem)_minmax(0,1fr)_auto] sm:items-center">
              <div class="min-w-0">
                <p class="mono truncate text-[12.5px] text-ink {r.remove ? 'line-through opacity-60' : ''}" title={r.key}>{r.key}</p>
                <p class="mt-0.5 flex flex-wrap gap-1 text-[11px]">
                  {#if !r.entry}<span class="rounded bg-accent/10 px-1.5 py-px font-medium text-accent">new</span>
                  {:else if r.entry.source === 'api'}<span class="rounded bg-surface-2 px-1.5 py-px text-muted" title="Set through the node meta API (here or nomad node meta apply)">API</span>
                  {:else}<span class="rounded bg-surface-2 px-1.5 py-px text-muted" title="From the Nomad agent's configuration file">config</span>{/if}
                  {#if r.entry?.reserved || (!r.entry && isReserved(r.key))}<span class="inline-flex items-center gap-0.5 rounded bg-warn/10 px-1.5 py-px font-medium text-warn" title="Used by flotila (edge, edge DNS) or Nomad: changing it needs a confirmation"><Icon name="lock" class="size-3" />reserved</span>{/if}
                </p>
              </div>
              {#if removedCfg}
                <p class="text-[12px] text-faint" title="The configuration says {r.entry.value}">Removed through the API (config: <span class="mono">{r.entry.value}</span>)</p>
              {:else}
                <div class="min-w-0">
                  <input class="input mono h-8 text-[12.5px] {r.remove ? 'opacity-60' : ''}" aria-label="Value of {r.key}" bind:value={r.value} disabled={r.remove} spellcheck="false" autocomplete="off" />
                  {#if valueError(r)}<p class="mt-1 text-[11.5px] text-bad">{valueError(r)}</p>
                  {:else if r.entry?.overrides !== undefined && !r.remove}<p class="mt-1 text-[11.5px] text-faint" title="The configuration file's value">overrides config: <span class="mono">{r.entry.overrides}</span></p>{/if}
                </div>
              {/if}
              <div class="flex justify-end">
                {#if removedCfg}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { r.restore = true; r.value = r.entry.value }} title="Set it again (to the configuration's value unless you change it)">Restore</button>
                {:else if r.entry?.removed}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { r.restore = false; r.value = r.entry.value }} title="Leave it removed">Undo</button>
                {:else if !r.entry}
                  <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (rows = rows.filter((x) => x !== r))} aria-label="Drop the new key {r.key}"><Icon name="x" class="size-3.5" /></button>
                {:else}
                  <button type="button" class="btn-ghost h-8 text-[12.5px] {r.remove ? '' : 'hover:!text-bad'}" onclick={() => { r.remove = !r.remove; if (r.remove) r.value = r.orig }}
                    title={r.remove ? 'Keep it' : r.entry.source === 'config' ? 'Hide it through the API (the configuration file keeps it)' : 'Remove it from the node'}>{r.remove ? 'Undo' : 'Remove'}</button>
                {/if}
              </div>
            </li>
          {/each}
        </ul>
      {/if}

      <form class="mt-4 grid gap-2 sm:grid-cols-[minmax(0,11rem)_minmax(0,1fr)_auto] sm:items-start" onsubmit={addRow}>
        <Field label="Key" id="nm-key" error={addError}>
          <input id="nm-key" bind:this={keyInput} class="input mono h-8 text-[12.5px]" bind:value={add.key} placeholder="zone" spellcheck="false" autocomplete="off" aria-invalid={!!addError} />
        </Field>
        <Field label="Value" id="nm-val">
          <input id="nm-val" class="input mono h-8 text-[12.5px]" bind:value={add.value} placeholder="fsn1-dc14" spellcheck="false" autocomplete="off" />
        </Field>
        <button type="submit" class="btn-ghost mt-6 h-8 border border-line text-[12.5px]" disabled={!add.key.trim()}><Icon name="plus" class="size-3.5" />Add</button>
      </form>

      {#if reservedTouched.length}
        <div class="mt-4 rounded-lg border border-warn/40 bg-warn/5 px-3 py-2.5 text-[12.5px] text-ink">
          <p><span class="font-medium text-warn">Reserved keys:</span> <span class="mono">{reservedTouched.join(', ')}</span>. flotila_edge and flotila_public_ip decide where the edge runs and which addresses edge DNS publishes; connect.* configure Nomad's Consul Connect.</p>
          <label class="mt-2 flex items-center gap-2"><input type="checkbox" bind:checked={confirmed} />I know what changing them does</label>
        </div>
      {/if}
      {#if saveError}<p role="alert" class="mt-3 text-[13px] text-bad">{saveError}</p>{/if}
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={save} disabled={!view || !count || saving || invalid || (reservedTouched.length > 0 && !confirmed)}
      title={reservedTouched.length && !confirmed ? 'Confirm the reserved keys first' : ''}>{saving ? 'Saving…' : count ? `Save ${plural(count, 'change')}` : 'Save'}</button>
  {/snippet}
</Modal>
