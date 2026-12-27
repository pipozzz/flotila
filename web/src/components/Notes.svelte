<script>
  // Notes of an app or a database: Markdown (runbook, owners, links)
  // shown without HTML (Markdown.svelte), edited by the project's
  // deployers, the previous 10 versions viewable and restorable.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Markdown from './Markdown.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // focus: a heading's anchor to scroll to (a runbook link #/apps/<id>?note=<anchor>).
  let { kind, id, focus = '', class: cls = '' } = $props() // kind: 'apps' | 'addons'
  const MAX = 32 << 10
  let note = $state(null)
  let error = $state('')
  let editing = $state(false)
  let draft = $state('')
  let preview = $state(false)
  let busy = $state(false)
  let histOpen = $state(false)
  let shown = $state(null) // a previous version with its text
  let dlg = $state(false)
  $effect(() => { if (!dlg) shown = null })

  const load = () => api.notes(kind, id).then((n) => { note = n; error = '' }).catch((e) => (error = e))
  $effect(() => { load() })

  // Scroll to the heading a runbook link names, once the notes are shown.
  let focused = $state('')
  $effect(() => {
    if (!focus || focused === focus || !note?.text || editing) return
    focused = focus
    requestAnimationFrame(() => {
      const el = document.getElementById(`note-${id}-${focus}`)
      if (!el) return
      el.scrollIntoView({ block: 'start' })
      el.classList.add('bg-warn/10', 'rounded')
    })
  })
  async function copyRef(slug) {
    try { await navigator.clipboard.writeText(`notes#${slug}`); toast(`Copied notes#${slug}: use it as an alert rule's runbook`) }
    catch { toast('Could not copy: the browser refused the clipboard', 'bad') }
  }

  const bytes = $derived(new TextEncoder().encode(draft).length)
  function edit() { draft = note?.text ?? ''; preview = false; editing = true }
  async function save(text = draft, base = note?.version ?? 0) {
    busy = true
    try {
      note = await api.putNotes(kind, id, { text, version: base })
      editing = false
      dlg = false
      toast('Notes saved')
    } catch (e) {
      toast(e.message, 'bad', 8000)
      if (e.status === 409) load()
    } finally { busy = false }
  }
  async function view(v) {
    try { shown = await api.noteVersion(kind, id, v.version); dlg = true } catch (e) { toast(e.message, 'bad') }
  }
  const full = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const size = (n) => (n < 1024 ? `${n} B` : `${(n / 1024).toFixed(1)} KiB`)
</script>

<section class="card p-5 {cls}" aria-labelledby="h-notes-{id}">
  <div class="flex flex-wrap items-center gap-2">
    <h2 id="h-notes-{id}" class="mr-auto text-[14px] font-semibold">Notes</h2>
    {#if note?.version}<span class="text-[12px] text-faint">v{note.version} · {note.by} <time datetime={note.updated} title={full(note.updated)}>{ago(note.updated)}</time></span>{/if}
    {#if can.deploy(id) && note && !editing}
      <button type="button" class="btn-outline h-7 px-2.5 text-[12px]" onclick={edit}><Icon name={note.text ? 'settings' : 'plus'} class="size-3" />{note.text ? 'Edit' : 'Add notes'}</button>
    {/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} what="the notes" compact class="mt-2" />{/if}
  {#if note === null}
    {#if !error}<div class="mt-3 h-12 animate-pulse rounded-lg bg-surface-2"></div>{/if}
  {:else if editing}
    <div class="mt-3 flex gap-1 text-[12px]" role="tablist">
      <button type="button" role="tab" aria-selected={!preview} class="rounded-md px-2 py-1 {preview ? 'text-muted hover:text-ink' : 'bg-surface-2 text-ink'}" onclick={() => (preview = false)}>Write</button>
      <button type="button" role="tab" aria-selected={preview} class="rounded-md px-2 py-1 {preview ? 'bg-surface-2 text-ink' : 'text-muted hover:text-ink'}" onclick={() => (preview = true)}>Preview</button>
    </div>
    {#if preview}
      <div class="mt-2 min-h-32 rounded-lg border border-line p-3">{#if draft.trim()}<Markdown text={draft} />{:else}<p class="text-[13px] text-faint">Nothing to preview.</p>{/if}</div>
    {:else}
      <textarea class="input mono mt-2 min-h-56 w-full text-[12.5px] leading-relaxed" bind:value={draft} aria-label="Notes (Markdown)"
        placeholder={'# Runbook\n\nOwners: …\n\n- How to restart: …\n- Dashboards: [Grafana](https://…)'}></textarea>
    {/if}
    <div class="mt-2 flex flex-wrap items-center gap-2">
      <span class="mr-auto text-[12px] {bytes > MAX ? 'text-bad' : 'text-faint'}">Markdown: headings, lists, **bold**, *italic*, `code`, links. {size(bytes)} of 32 KiB.</span>
      <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => (editing = false)}>Cancel</button>
      <button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy || bytes > MAX} onclick={() => save()}>Save</button>
    </div>
  {:else if note?.text}
    <Markdown text={note.text} class="mt-3" anchors="note-{id}-" onanchor={copyRef} />
  {:else}
    <p class="mt-2 text-[13px] text-faint">No notes yet. Keep a runbook, the owners and useful links here; global search finds them.</p>
  {/if}

  {#if note?.history?.length}
    <div class="mt-4 border-t border-line pt-3">
      <button type="button" class="inline-flex items-center gap-1.5 text-[12.5px] text-muted hover:text-ink" aria-expanded={histOpen} onclick={() => (histOpen = !histOpen)}>
        <Icon name="chevron" class="size-3 transition-transform {histOpen ? 'rotate-90' : ''}" />History <span class="chip !text-[10.5px]">{note.history.length}</span>
      </button>
      {#if histOpen}
        <ol class="mt-2 grid gap-1.5">
          {#each note.history as v (v.version)}
            <li class="flex flex-wrap items-center gap-2 rounded-lg border border-line px-3 py-1.5 text-[12.5px]">
              <span class="mono text-[12px] text-faint">v{v.version}</span>
              <span class="mr-auto text-muted"><span class="text-ink">{v.by}</span> <time datetime={v.updated} title={full(v.updated)}>{ago(v.updated)}</time> · {size(v.bytes)}</span>
              <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => view(v)}><Icon name="eye" class="size-3" />View</button>
            </li>
          {/each}
        </ol>
      {/if}
    </div>
  {/if}
</section>

<Modal bind:open={dlg} wide title={shown ? `Notes, version ${shown.version}` : 'Notes'}>
  {#if shown}
    <p class="text-[12.5px]">{shown.by} · {full(shown.updated)}</p>
    <div class="mt-3 max-h-[55vh] overflow-auto rounded-lg border border-line p-3 text-ink">{#if shown.text}<Markdown text={shown.text} />{:else}<p class="text-[13px] text-faint">Empty.</p>{/if}</div>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (dlg = false)}>Close</button>
    {#if shown && can.deploy(id)}
      <button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy} onclick={() => save(shown.text)}><Icon name="rotate" class="size-3" />Restore this version</button>
    {/if}
  {/snippet}
</Modal>
