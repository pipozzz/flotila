<script>
  // What a token (or a CI trust rule's tokens) used against what it was
  // granted: "uses 2 of 7 scopes", and after 14 days of history a
  // "Narrow to used" button with a confirmation when it used less than it
  // has. usage is the API's report (GET /api/tokens/{id}/usage);
  // onnarrow({scopes, projects}) applies the suggestion.
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { ago } from '../lib/format.js'

  let { usage, name, onnarrow = null, canNarrow = true, undo = 'A token is never widened again: make a new one for more.' } = $props()
  const total = $derived(usage?.granted_count ?? 7)
  const used = $derived(usage?.used_scopes ?? [])
  const suggestion = $derived(!!(usage?.suggested_scopes?.length || usage?.suggested_projects?.length))
  const title = $derived(!usage?.first ? 'Not used since usage is recorded'
    : `Used: ${used.join(', ') || 'nothing'}${usage.used_projects?.length ? ` in ${usage.used_projects.join(', ')}` : ''}. Granted: ${usage.granted_scopes?.length ? usage.granted_scopes.join(', ') : 'every scope'}${usage.granted_projects?.length ? ` in ${usage.granted_projects.join(', ')}` : ''}. ${usage.history_days} days of history${usage.note ? `; ${usage.note}` : ''}.`)
  let open = $state(false)
  let busy = $state(false)
  async function apply() {
    busy = true
    try {
      await onnarrow({ scopes: usage.suggested_scopes ?? null, projects: usage.suggested_projects ?? null })
      open = false
    } finally { busy = false }
  }
</script>

{#if usage}
  <span class="chip !text-[11px] {suggestion ? 'text-warn' : ''}" {title}>{#if usage.first}uses {usage.used_count ?? used.length} of {total} scopes{:else}no usage yet{/if}</span>
  {#if suggestion && onnarrow && canNarrow}
    <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (open = true)} aria-label="Narrow {name} to what it used"><Icon name="shield" class="size-3.5" />Narrow to used</button>
    <Modal bind:open title="Narrow “{name}” to what it used?">
      {#snippet children()}
        <p class="text-[13px]">In {usage.history_days} days (last use {ago(usage.last)}) it used less than it may. After this it can do only:</p>
        <ul class="mt-2 list-disc pl-5 text-[13px]">
          {#if usage.suggested_scopes?.length}<li>scopes <span class="mono">{usage.suggested_scopes.join(', ')}</span> <span class="text-faint">(now {usage.granted_scopes?.length ? usage.granted_scopes.join(', ') : 'all'})</span></li>{/if}
          {#if usage.suggested_projects?.length}<li>projects <span class="mono">{usage.suggested_projects.join(', ')}</span> <span class="text-faint">(now {usage.granted_projects?.length ? usage.granted_projects.join(', ') : 'all'})</span></li>{/if}
        </ul>
        {#if usage.suggested_projects?.length}<p class="mt-2 text-[12px] text-faint">Lists (apps, databases, events) then answer only with these projects.</p>{/if}
        <p class="mt-2 text-[12px] text-faint">Work it did not do in that time (a monthly job, an incident runbook) will be refused with 403. {undo}</p>
      {/snippet}
      {#snippet footer()}
        <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
        <button type="button" class="btn-primary" onclick={apply} disabled={busy}>{busy ? 'Narrowing…' : 'Narrow'}</button>
      {/snippet}
    </Modal>
  {/if}
{/if}
