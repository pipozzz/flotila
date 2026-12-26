<script>
  // An app deployed from a template: a banner when the template has a
  // newer version, and a dialog listing what the update changes. Settings
  // the user changed since the deploy are kept unless ticked; env values
  // are never shown; a setting that needs a secret param is never applied
  // (an update never generates a secret again).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, onchange = () => {}, class: cls = '' } = $props()
  let u = $state(null)
  const load = () => api.templateUpdate(id).then((r) => (u = r)).catch(() => (u = null)) // 404: not from a template
  $effect(() => { id; u = null; load() })

  const show = $derived(u && !u.error && (u.available || u.changes.length > 0))
  const label = $derived(u ? (u.latest ? `${u.template} ${u.latest}` : `${u.template} (changed)`) : '')

  let open = $state(false)
  let picked = $state({})
  let backup = $state(false)
  let busy = $state(false)
  let err = $state('')
  function review() {
    picked = Object.fromEntries(u.changes.map((c) => [c.path, c.default]))
    backup = false; err = ''; open = true
  }
  const chosen = $derived(u ? u.changes.filter((c) => picked[c.path]).map((c) => c.path) : [])
  async function apply() {
    busy = true; err = ''
    try {
      const r = await api.applyTemplateUpdate(id, { changes: chosen, backup })
      open = false
      if (r.status === 'pending approval') toast(`The update waits for an approval (${r.approval})`)
      else if (r.status === 'rollout') toast(`Updating with backups first: rollout ${r.rollout}`)
      else toast(r.status === 'up to date' ? `Marked as up to date with ${label}` : `Updated to ${label}`)
      await load()
      onchange()
    } catch (e) { err = e.message } finally { busy = false }
  }
  const kindTone = { added: 'text-ok', removed: 'text-bad', changed: 'text-info' }
</script>

{#if show}
  <div role="status" class="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-accent/30 bg-accent/[.06] px-4 py-2.5 text-[13px] {cls}" data-testid="template-update">
    <span class="text-accent"><Icon name="template" class="size-4" /></span>
    <span class="min-w-0 flex-1">Template update: <span class="font-medium">{label}</span>
      <span class="text-muted">(deployed from {u.version ? `${u.template} ${u.version}` : u.ref}; {u.changes.length === 1 ? '1 change' : `${u.changes.length} changes`})</span></span>
    {#if u.pending}<span class="text-[12.5px] text-muted">an update to {u.pending.version || 'the newer version'} is pending (approval or rollout)</span>{/if}
    <button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" onclick={review}>Review…</button>
  </div>
{/if}

<Modal bind:open xl title="Update from {label}">
  {#if u}
    <p class="text-[13px] text-muted">What the template's newer version changes in this app, compared setting by setting. Settings you changed since the deploy are kept unless you tick them; env values are never shown.</p>
    {#if u.changes.length === 0}
      <p class="mt-3 text-[13px]">The app already has everything the newer version sets. Apply to mark it up to date.</p>
    {:else}
      <ul class="mt-3 divide-y divide-line rounded-lg border border-line">
        {#each u.changes as c (c.path)}
          <li class="flex items-start gap-3 px-3 py-2 text-[12.5px]">
            <input id="tu-{c.path}" type="checkbox" class="mt-0.5" bind:checked={picked[c.path]} disabled={c.secret || !can.deploy(id)} />
            <label for="tu-{c.path}" class="min-w-0 flex-1">
              <span class="mono font-medium">{c.path}</span>
              <span class="ml-1.5 {kindTone[c.kind]}">{c.kind}{c.item ? ' (whole entry)' : ''}</span>
              {#if c.user_changed}<span class="chip ml-1.5" title="The app's value is not what the template made">you changed this</span>{/if}
              {#if c.secret}<span class="chip ml-1.5" title="The new value uses a secret param, which an update never generates: set it by hand">needs a secret</span>{/if}
              {#if !c.hidden && (c.from || c.to)}
                <span class="mono mt-0.5 block break-all text-[11.5px] text-muted">{c.from || '—'} → {c.to || (c.kind === 'removed' ? '—' : '…')}</span>
              {/if}
            </label>
          </li>
        {/each}
      </ul>
    {/if}
    {#each u.databases ?? [] as d (d.name)}
      <p class="mt-2 text-[12.5px] text-muted">Database <span class="mono">{d.name}</span>: the template uses {d.to}{d.from ? `, it runs ${d.from}` : ''}. {d.note}.</p>
    {/each}
    {#if u.changes.length > 0}
      <label class="mt-3 flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={backup} /><span>Back up the linked databases first (runs as a <a class="text-accent hover:underline" href={href.rollouts()}>rollout</a>)</span></label>
    {/if}
    {#if err}<p role="alert" class="mt-2 text-[12.5px] text-bad">{err}</p>{/if}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if can.deploy(id)}
      <button type="button" class="btn-primary" disabled={busy || (u?.changes.length > 0 && chosen.length === 0)} onclick={apply}>{busy ? 'Applying…' : u?.changes.length ? `Apply ${chosen.length === 1 ? '1 change' : `${chosen.length} changes`}` : 'Mark up to date'}</button>
    {/if}
  {/snippet}
</Modal>
