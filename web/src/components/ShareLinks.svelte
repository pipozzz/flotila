<script>
  // Share links: the caller's own (Account page) or, with project, every
  // link of the project (its admins, project settings). Views, expiry,
  // who can open it, revoke.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project = '' } = $props()
  const uid = $props.id()
  let data = $state(null)
  let error = $state('')
  async function load() {
    try { data = project ? await api.projectShares(project) : await api.myShares(); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  const kinds = { logs: 'Logs', trace: 'Trace', deploy: 'Deploy diff', error: 'Error group' }
  const left = (s) => {
    const h = (Date.parse(s.expires) - Date.now()) / 36e5
    return h >= 48 ? `${Math.round(h / 24)} days left` : h >= 1 ? `${Math.round(h)} h left` : `${Math.max(1, Math.round(h * 60))} min left`
  }
  let del = $state(null)
  let delOpen = $state(false)
  async function revoke() {
    try { await api.deleteShare(del.id); toast(`Link “${del.title}” revoked`); load() } catch (e) { toast(e.message, 'bad') } finally { delOpen = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="{uid}-h">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="link" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="{uid}-h" class="text-[15px] font-semibold">Share links</h2>
      <p class="mt-0.5 text-[13px] text-muted">
        {project ? 'Links to frozen, masked snapshots of logs, traces, deploy diffs and error groups of this project.' : 'Links you made to frozen, masked snapshots of logs, traces, deploy diffs and error groups.'}
        Make one with Share on the Logs and Traces pages or an app's Deploys and Errors tabs.
        {#if data && !data.public_allowed}Public links are off: every link needs a sign-in as a member of the project.{/if}
      </p>
    </div>
  </div>
  {#if error}<ErrorState {error} retry={load} compact class="mt-3" />{/if}
  {#if data?.shares?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each data.shares as s (s.id)}
        <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <div class="min-w-0 flex-1">
            <p class="truncate text-[13px] font-medium">{s.title}</p>
            <p class="text-[12px] text-muted">
              {kinds[s.kind] ?? s.kind}{#if !project} · {s.project}{/if} · {s.public ? 'anyone with the link' : 'members'} ·
              {s.views} {s.views === 1 ? 'view' : 'views'}{#if s.last_view} (last {ago(s.last_view)}){/if} ·
              {s.expired ? 'expired' : left(s)}{#if project} · by {s.by}{/if} · made {ago(s.created)}
            </p>
          </div>
          {#if !s.expired}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => { del = s; delOpen = true }} aria-label="Revoke the link {s.title}"><Icon name="x" class="size-3.5" />Revoke</button>{/if}
        </li>
      {/each}
    </ul>
  {:else if data}
    <p class="mt-4 text-[13px] text-muted">No share links.</p>
  {/if}
</section>

<Modal bind:open={delOpen} title="Revoke the link {del?.title ?? ''}?">
  <p class="text-[13.5px] text-muted">The link stops working at once for everyone who has it.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={revoke}>Revoke</button>
  {/snippet}
</Modal>
