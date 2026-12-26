<script>
  // Release notes of one deploy (GET/PUT /api/apps/{id}/deploys/{seq}/notes):
  // generated from the commits since the deploy before and the settings it
  // changed (env keys by name, never values), or the deployers' own
  // Markdown (8 KiB); saving an empty text goes back to the generated notes.
  import Icon from './Icon.svelte'
  import Markdown from './Markdown.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, seq } = $props()
  const MAX = 8 << 10
  let notes = $state(null)
  let error = $state('')
  let editing = $state(false)
  let draft = $state('')
  let busy = $state(false)
  const bytes = $derived(new TextEncoder().encode(draft).length)

  $effect(() => { api.releaseNotes(id, seq).then((n) => { notes = n; error = '' }).catch((e) => (error = e.message)) })

  async function save(text) {
    busy = true
    try {
      notes = await api.putReleaseNotes(id, seq, text)
      editing = false
      toast(text.trim() ? 'Release notes saved' : 'Back to the generated notes')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  function edit() { draft = notes.text; editing = true }
</script>

<div>
  <div class="mb-1.5 flex flex-wrap items-center gap-2">
    <p class="label mr-auto">Release notes</p>
    {#if notes?.custom}<span class="text-[12px] text-faint">written by {notes.by} · {ago(notes.updated)}</span>{:else if notes}<span class="text-[12px] text-faint">generated</span>{/if}
    {#if notes && !editing && can.deploy(id)}
      <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={edit}><Icon name="settings" class="size-3" />Edit</button>
    {/if}
  </div>
  {#if error}
    <p class="text-[12.5px] text-bad">{error}</p>
  {:else if !notes}
    <div class="h-12 animate-pulse rounded-lg bg-surface-2"></div>
  {:else if editing}
    <textarea class="input mono min-h-40 w-full text-[12.5px] leading-relaxed" bind:value={draft} aria-label="Release notes of deploy #{seq} (Markdown)"></textarea>
    <div class="mt-2 flex flex-wrap items-center gap-2">
      <span class="mr-auto text-[12px] {bytes > MAX ? 'text-bad' : 'text-faint'}">Markdown, {(bytes / 1024).toFixed(1)} of 8 KiB. Empty: the generated notes.</span>
      {#if notes.custom}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => save('')}>Use generated</button>{/if}
      <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => (editing = false)}>Cancel</button>
      <button type="button" class="btn-primary h-8 text-[12.5px]" disabled={busy || bytes > MAX} onclick={() => save(draft)}>Save</button>
    </div>
  {:else}
    <div class="rounded-lg border border-line bg-surface p-3"><Markdown text={notes.text} class="!text-[13px]" /></div>
  {/if}
</div>
