<script>
  // Lockdown (cluster admin): one switch that stops changes while admins
  // investigate a suspected compromise (POST/DELETE
  // /api/hardening/lockdown). Optional on enable: end every other browser
  // session, delete non-admin API tokens. docs/guide/hardening.md#lockdown
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { lockdown } from '../lib/lockdown.svelte.js'
  import { fleet } from '../lib/data.svelte.js'

  let view = $state(null)
  let error = $state(null)
  let busy = $state(false)
  let open = $state(false) // the enable dialog
  let liftOpen = $state(false)
  let reason = $state('')
  let scope = $state('cluster')
  let allow = $state('')
  let revokeSessions = $state(false)
  let revokeTokens = $state(false)

  const show = (v) => { view = v; lockdown.info = v }
  const load = () => api.lockdown().then((v) => { show(v); error = null }).catch((e) => { error = e })
  load()

  const allowList = $derived(allow.split(/[\s,]+/).filter(Boolean))
  const reasonErr = $derived(reason.trim().length < 3 ? 'Say why, in 3-500 characters.' : reason.trim().length > 500 ? 'At most 500 characters.' : '')
  const projectNames = $derived((fleet.projects ?? []).map((p) => p.name).sort())

  function edit() {
    reason = view?.on ? view.reason ?? '' : ''
    scope = view?.on ? view.scope ?? 'cluster' : 'cluster'
    allow = view?.on ? (view.allow_tokens ?? []).join('\n') : ''
    revokeSessions = revokeTokens = false
    open = true
  }
  async function enable(e) {
    e.preventDefault()
    if (reasonErr) return
    busy = true
    try {
      show(await api.lockdownOn({ reason: reason.trim(), scope, allow_tokens: allowList, revoke_sessions: revokeSessions, revoke_tokens: revokeTokens }))
      open = false
      toast(view.on ? 'Lockdown on' : 'Lockdown saved', 'bad')
    } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
  async function lift() {
    busy = true
    try { show(await api.lockdownOff()); liftOpen = false; toast('Lockdown lifted') } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
</script>

<section class="mt-10" aria-labelledby="h-lockdown">
  <h2 id="h-lockdown" class="text-[18px] font-semibold tracking-tight">Lockdown</h2>
  <p class="mt-1 text-[13px] text-muted">Suspect a compromise? Stop every change but admins' while you investigate. <a class="text-accent hover:underline" href="https://flotila.dev/guide/hardening#lockdown" target="_blank" rel="noreferrer">Lockdown</a></p>
  {#if error}<ErrorState {error} retry={load} what="the lockdown" compact={!!view} class="mt-4" />{/if}
  {#if !view && !error}<Skeleton rows={1} h="h-14" class="mt-4" />{/if}
  {#if view}
    <div class="card mt-4 px-5 py-4 {view.on ? 'border-bad/50' : ''}">
      {#if view.on}
        <p class="flex items-center gap-2 text-[14px] font-semibold text-bad"><Icon name="alert" class="size-4" />On{view.scope !== 'cluster' ? ` for project ${view.scope}` : ' for the whole cluster'} since {when(view.since)} by {view.by}</p>
        <dl class="mt-2 grid gap-1 text-[13px] sm:grid-cols-[10rem_1fr]">
          <dt class="text-muted">Reason</dt><dd>{view.reason}</dd>
          <dt class="text-muted">Tokens still allowed</dt><dd class="mono text-[12.5px]">{view.allow_tokens?.length ? view.allow_tokens.join(', ') : 'none'}</dd>
          {#if view.revoked_sessions || view.revoked_tokens}
            <dt class="text-muted">Revoked</dt><dd>{view.revoked_sessions ?? 0} sessions, {view.revoked_tokens ?? 0} tokens</dd>
          {/if}
        </dl>
        <div class="mt-3 flex flex-wrap gap-2">
          <button type="button" class="btn-primary h-9" onclick={() => (liftOpen = true)}>Lift the lockdown</button>
          <button type="button" class="btn-ghost h-9" onclick={edit}>Change…</button>
        </div>
      {:else}
        <p class="text-[13px]">Off.{#if view.lifted_by}<span class="text-faint"> Last lifted by {view.lifted_by} on {when(view.lifted_at)}.</span>{/if}</p>
        <p class="mt-1 text-[12.5px] text-faint">While on: non-admins only read, their API and CI tokens are refused, terminals and file copies need an admin and a reason, deploy hooks, pipelines, GitOps applies, scheduled deploys and watch rollouts wait. Backups, alerts and uptime checks keep running.</p>
        <button type="button" class="btn-danger mt-3 h-9" onclick={edit}>Turn on lockdown…</button>
      {/if}
    </div>
  {/if}
</section>

<Modal bind:open title={view?.on ? 'Change the lockdown' : 'Turn on lockdown'}>
  {#snippet children()}
    <form id="lockdown-form" class="grid gap-4" onsubmit={enable} novalidate>
      <div>
        <label class="mb-1 block text-[13px] font-medium" for="ld-reason">Reason</label>
        <input id="ld-reason" class="input w-full" bind:value={reason} maxlength="500" placeholder="e.g. INC-42: a deploy token leaked in a CI log" aria-invalid={!!reasonErr && reason !== ''} aria-describedby="ld-reason-hint" />
        <p id="ld-reason-hint" class="mt-1 text-[12px] text-faint">Sent to every notification channel and shown to admins.</p>
      </div>
      <div>
        <label class="mb-1 block text-[13px] font-medium" for="ld-scope">Scope</label>
        <select id="ld-scope" class="input w-full" bind:value={scope}>
          <option value="cluster">The whole cluster</option>
          {#each projectNames as p (p)}<option value={p}>Project {p}</option>{/each}
        </select>
      </div>
      <div>
        <label class="mb-1 block text-[13px] font-medium" for="ld-allow">Tokens that keep working</label>
        <textarea id="ld-allow" class="input mono h-20 w-full py-2 text-[12.5px]" bind:value={allow} spellcheck="false" placeholder={'alice/3f9c2a1b\nci:shop/deploy'} aria-describedby="ld-allow-hint"></textarea>
        <p id="ld-allow-hint" class="mt-1 text-[12px] text-faint">Non-admin API tokens as <code>user/token-id</code>, CI trust rules as <code>ci:project/rule</code>; one per line.</p>
      </div>
      {#if !view?.on}
        <fieldset class="grid gap-2">
          <legend class="text-[13px] font-medium">Also</legend>
          <label class="flex items-start gap-2.5 text-[13px]"><input type="checkbox" class="mt-0.5 size-4" bind:checked={revokeSessions} /><span>End every browser session but mine<span class="block text-[12px] text-faint">Everyone signs in again.</span></span></label>
          <label class="flex items-start gap-2.5 text-[13px]"><input type="checkbox" class="mt-0.5 size-4" bind:checked={revokeTokens} /><span>Delete non-admin API tokens<span class="block text-[12px] text-faint">Also admins' tokens capped below admin or limited to projects; not the ones above.</span></span></label>
        </fieldset>
      {/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost h-9" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="lockdown-form" class="btn-danger h-9" disabled={busy || !!reasonErr}>{busy ? 'Saving…' : view?.on ? 'Save' : 'Turn on lockdown'}</button>
  {/snippet}
</Modal>

<Modal bind:open={liftOpen} title="Lift the lockdown?">
  {#snippet children()}
    <p>Changes, API tokens, terminals and automated deploys work again; waiting GitOps applies, pipeline moves, scheduled deploys and builds finished before it go ahead (pushes made during it were not built: push again or use Build now).</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost h-9" onclick={() => (liftOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary h-9" disabled={busy} onclick={lift}>{busy ? 'Lifting…' : 'Lift it'}</button>
  {/snippet}
</Modal>
