<script>
  // "Insert reference" (#648): a searchable list of what a value in the
  // environment may reference (apps' env keys, URL/DOMAIN, service
  // addresses, databases' parts, secret stores), inserted at the cursor of
  // the input or textarea `target` (its id). Names only: no value is read.
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { loadRefs, refEntries, insertAt } from '../lib/refs.js'

  // oninsert(newValue): the field's whole new value. where: 'env' or 'file'.
  let { project, environment, self = '', target, oninsert, where = 'env', label = 'Insert reference' } = $props()
  let open = $state(false)
  let q = $state('')
  let refs = $state(null)
  let err = $state('')
  let loading = $state(false)
  const uid = $props.id()

  const entries = $derived(refEntries(refs, { self, where }))
  const shown = $derived.by(() => {
    const t = q.trim().toLowerCase()
    return t ? entries.filter((e) => `${e.group} ${e.label} ${e.ref}`.toLowerCase().includes(t)) : entries
  })
  const groups = $derived.by(() => {
    const m = new Map()
    for (const e of shown) m.set(e.group, [...(m.get(e.group) ?? []), e])
    return [...m]
  })

  async function start() {
    open = true; q = ''; err = ''
    if (!environment) { err = 'Choose an environment first: references resolve inside one environment.'; return }
    loading = true
    try { refs = await loadRefs(project, environment) } catch (x) { err = x.message } finally { loading = false }
  }
  function pick(e) {
    const el = document.getElementById(target)
    open = false
    oninsert?.(insertAt(el, e.ref))
  }
</script>

<button type="button" class="btn-ghost h-7 shrink-0 px-2 text-[12px]" onclick={start} aria-haspopup="dialog" aria-expanded={open} title="Insert a reference to an app, a service address, a database or a secret store">
  <Icon name="code" class="size-3" />{label}
</button>

<Modal bind:open title="Insert a reference">
  {#snippet children()}
    <p class="text-[12.5px] text-muted">What a {where === 'file' ? 'config file' : 'value'} in <span class="mono">{project}/{environment || '…'}</span> may reference. Inserted at the cursor; resolved when the app deploys.</p>
    <label class="sr-only" for="{uid}-q">Search references</label>
    <input id="{uid}-q" class="input mt-3 h-9 text-[13px]" placeholder="Search apps, keys, databases…" bind:value={q} autocomplete="off" spellcheck="false"
      onkeydown={(ev) => { if (ev.key === 'Enter') { ev.preventDefault(); if (shown.length === 1) pick(shown[0]) } }} />
    <div class="mt-3 max-h-[50vh] overflow-y-auto pr-1">
      {#if err}
        <p role="alert" class="text-[12.5px] text-bad">{err}</p>
      {:else if loading}
        <p class="text-[12.5px] text-faint">Loading…</p>
      {:else if !entries.length}
        <p class="text-[12.5px] text-faint">Nothing to reference yet in this environment: no other apps, databases or secret stores.</p>
      {:else if !shown.length}
        <p class="text-[12.5px] text-faint">No reference matches “{q}”.</p>
      {:else}
        {#each groups as [g, list] (g)}
          <h3 class="mt-3 text-[11.5px] font-semibold uppercase tracking-wide text-faint first:mt-0">{g}</h3>
          <ul class="mt-1 grid gap-0.5">
            {#each list as e (e.ref)}
              <li>
                <button type="button" class="grid w-full gap-0.5 rounded-md px-2 py-1.5 text-left hover:bg-surface-2 focus-visible:bg-surface-2" onclick={() => pick(e)}>
                  <span class="mono text-[12.5px] text-ink">{e.ref}</span>
                  <span class="text-[11.5px] text-muted">{e.note}</span>
                </button>
              </li>
            {/each}
          </ul>
        {/each}
      {/if}
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
  {/snippet}
</Modal>
