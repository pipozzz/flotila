<script>
  // The latest audited writes of an app or database with what each changed
  // (the event log's change sets, #827).
  import Icon from './Icon.svelte'
  import AuditChanges from './AuditChanges.svelte'
  import ErrorState from './ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'

  let { id, class: cls = '' } = $props()
  let events = $state(null)
  let error = $state(null)
  async function load() {
    try {
      const r = await api.events({ type: 'audit', name: id, limit: 5 })
      events = r.events.filter((e) => e.changes?.length); error = null
    } catch (e) { error = e }
  }
  load()
  // The first save adds everything, its ID too: a list of all settings
  // says nothing.
  const created = (e) => e.method === 'PUT' && e.changes.some((c) => c.path === 'id' && c.kind === 'added')
</script>

<section class="card overflow-hidden {cls}" aria-labelledby="h-recent-changes">
  <div class="flex items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-recent-changes" class="text-[14px] font-semibold">Recent changes</h2>
    <a class="ml-auto text-[12.5px] text-muted hover:text-ink" href={href.events({ type: 'audit', name: id })}>All in the event log <Icon name="chevron" class="inline size-3" /></a>
  </div>
  {#if error}
    <ErrorState {error} retry={load} what="the changes" compact class="m-4" />
  {:else if events === null}
    <div class="h-16 animate-pulse"></div>
  {:else if !events.length}
    <p class="px-5 py-4 text-[13px] text-muted">No change through the API recorded lately.</p>
  {:else}
    <ol class="divide-y divide-line">
      {#each events as e (e.seq)}
        <li class="px-5 py-3">
          <p class="flex flex-wrap items-center gap-x-2 text-[13px]"><span class="font-medium">{e.user}</span><span class="mono text-[12px] text-muted">{e.method}</span><time class="ml-auto text-[12px] text-faint" datetime={e.time}>{ago(e.time)}</time></p>
          {#if created(e)}<p class="mt-1 text-[12.5px] text-muted">Created</p>
          {:else}<AuditChanges changes={e.changes} more={e.changes_more} class="mt-1" />{/if}
        </li>
      {/each}
    </ol>
  {/if}
</section>
