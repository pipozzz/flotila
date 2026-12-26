<script>
  // A Share button for a view (logs, a trace, a deploy diff, an error
  // group): POST /api/shares makes a frozen, masked snapshot on the server
  // from the same view as the caller and answers a link /s/<token>, shown
  // once. body() is the request's kind and target (read when the link is
  // made, so it follows the view's filters).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { body, label = 'Share', what = 'this view', disabled = false, hint = '', class: cls = 'btn-outline h-8' } = $props()
  const uid = $props.id()

  let open = $state(false)
  let expires = $state('24h')
  let title = $state('')
  let access = $state('members')
  let publicAllowed = $state(false)
  let busy = $state(false)
  let made = $state(null) // { url, share, truncated } once

  async function start() {
    made = null; title = ''; expires = '24h'; access = 'members'; open = true
    try { publicAllowed = !!(await api.myShares()).public_allowed } catch { publicAllowed = false }
  }
  const fullURL = (r) => r.url || location.origin + r.path
  async function create(e) {
    e.preventDefault()
    busy = true
    try {
      const r = await api.createShare({ ...body(), expires_in: expires, title: title.trim(), members_only: access !== 'public' })
      made = { url: fullURL(r), share: r.share, truncated: r.truncated }
    } catch (err) { toast(err.message, 'bad', 6000) } finally { busy = false }
  }
  const expiries = [['1h', '1 hour'], ['24h', '24 hours'], ['3d', '3 days'], ['7d', '7 days']]
</script>

<button type="button" class={cls} onclick={start} {disabled} title={disabled ? hint : `Share ${what} as a read-only link`}><Icon name="link" class="size-3.5" />{label}</button>

<Modal bind:open title={made ? 'Share link' : `Share ${what}`}>
  {#if made}
    <p class="text-[13.5px] text-muted">
      {made.share.public ? 'Anyone with the link' : `Signed-in members of ${made.share.project}`} can open it until
      {new Date(made.share.expires).toLocaleString()}. The link is shown only now; revoke it from your Account page.
    </p>
    <div class="mt-3 flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
      <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{made.url}</span><Copy text={made.url} label="Copy the link" />
    </div>
    {#if made.truncated}<p class="mt-2 text-[12.5px] text-warn">More matched than a snapshot holds: the newest part is in it.</p>{/if}
  {:else}
    <form id="{uid}-form" class="grid gap-4" onsubmit={create} novalidate>
      <p class="text-[13.5px] text-muted">A frozen copy of {what} as it is now, made on the server with the apps' secret values masked. It does not change afterwards.</p>
      <Field label="Link expires after" id="{uid}-exp">
        <select id="{uid}-exp" class="input" bind:value={expires}>{#each expiries as [v, t] (v)}<option value={v}>{t}</option>{/each}</select>
      </Field>
      <Field label="Title" id="{uid}-title" hint="Optional; the page's heading (default: what it shows).">
        <input id="{uid}-title" class="input" bind:value={title} maxlength="120" />
      </Field>
      <fieldset class="grid gap-2">
        <legend class="label mb-1">Who can open it</legend>
        <label class="flex items-center gap-2 text-[13px]"><input type="radio" name="{uid}-access" value="members" bind:group={access} />Signed-in members of the project</label>
        <label class="flex items-center gap-2 text-[13px] {publicAllowed ? '' : 'text-faint'}"><input type="radio" name="{uid}-access" value="public" bind:group={access} disabled={!publicAllowed} />Anyone with the link</label>
        {#if !publicAllowed}<p class="text-[12px] text-faint">Public links are off; an admin allows them under Users → Hardening.</p>{/if}
      </fieldset>
    </form>
  {/if}
  {#snippet footer()}
    {#if made}
      <button type="button" class="btn-primary" onclick={() => (open = false)}>Done</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
      <button type="submit" form="{uid}-form" class="btn-primary" disabled={busy}>{busy ? 'Creating…' : 'Create link'}</button>
    {/if}
  {/snippet}
</Modal>
