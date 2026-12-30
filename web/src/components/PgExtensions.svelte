<script>
  // Postgres extensions of a database (GET /api/addons/{id}/extensions): the
  // ones on its pg_extensions list (created with CREATE EXTENSION IF NOT
  // EXISTS when saved, or by the maintenance loop once it runs), what else
  // is installed, and what the allow list offers. One taken off the list
  // stays installed: the project's admin drops it here (no CASCADE).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  let { id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let drop = $state(null) // the extension to drop
  let open = $state(false)
  let busy = $state(false)

  const load = () => api.dbExtensions(id).then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => { load() })
  // Faster while one is waiting to be created.
  const pending = $derived(v?.pending?.length > 0)
  $effect(() => {
    const t = setInterval(() => !document.hidden && load(), pending ? 5000 : 30000)
    return () => clearInterval(t)
  })
  const rows = $derived((v?.extensions ?? []).filter((x) => x.wanted || x.installed_version))
  const offered = $derived((v?.extensions ?? []).filter((x) => !x.wanted && !x.installed_version && x.allowed).map((x) => x.name))

  function ask(x) { drop = x; open = true }
  async function confirm() {
    busy = true
    try {
      await api.dropDbExtension(id, drop.name)
      toast(`${drop.name} dropped.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card overflow-hidden {cls}" aria-labelledby="h-pgext">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-pgext" class="mr-auto text-[14px] font-semibold">Extensions</h2>
    {#if can.deploy(id)}<a class="text-[12.5px] text-accent hover:underline" href={href.editDB(id)}>Change the list</a>{/if}
  </div>
  {#if error}
    <ErrorState error={error} retry={() => load()} what="the extensions" compact class="m-3" />
  {:else if !v}
    <div class="m-5 h-16 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    {#if v.pending.length}
      <p class="flex items-center gap-2 border-b border-line bg-info/[.06] px-5 py-2.5 text-[12.5px] text-info">
        <Icon name="rotate" class="size-3.5 animate-spin" />Waiting to create {v.pending.join(', ')}{v.error ? '' : ' once the database runs'}.
      </p>
    {/if}
    {#if v.error}<p class="border-b border-line px-5 py-2.5 text-[12.5px] text-bad">Last try{v.tried ? ` ${ago(v.tried)}` : ''}: {v.error}</p>{/if}
    {#if v.extensions == null}
      <p class="px-5 py-4 text-[13px] text-muted">{v.live_error || 'The database is not running.'}{v.wanted.length ? ` On the list: ${v.wanted.join(', ')}.` : ''}</p>
    {:else if rows.length}
      <ul class="divide-y divide-line text-[13px]">
        {#each rows as x (x.name)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5">
            <span class="mono font-medium">{x.name}</span>
            {#if x.installed_version}<span class="mono text-[12px] text-faint">{x.installed_version}{x.default_version && x.default_version !== x.installed_version ? ` (image has ${x.default_version})` : ''}</span>{/if}
            {#if x.comment}<span class="hidden min-w-0 flex-1 truncate text-[12px] text-muted sm:block">{x.comment}</span>{/if}
            <span class="ml-auto flex items-center gap-2">
              {#if x.wanted && !x.installed_version && !x.available}<span class="rounded bg-bad/10 px-1.5 py-0.5 text-[12px] text-bad">not in the image</span>
              {:else if x.wanted && !x.installed_version}<span class="rounded bg-info/10 px-1.5 py-0.5 text-[12px] text-info">pending</span>
              {:else if x.wanted}<span class="rounded bg-ok/10 px-1.5 py-0.5 text-[12px] text-ok">on the list</span>
              {:else if x.left}<span class="rounded bg-warn/10 px-1.5 py-0.5 text-[12px] text-warn">left installed</span>
              {:else}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-[12px] text-muted">installed</span>{/if}
              {#if x.droppable && can.admin(id)}
                <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-bad" onclick={() => ask(x)}><Icon name="x" class="size-3" />Drop</button>
              {/if}
            </span>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="px-5 py-4 text-[13px] text-muted">No extensions besides the built-in ones.</p>
    {/if}
    {#if offered.length}
      <p class="border-t border-line px-5 py-2.5 text-[12px] text-faint">Available: {offered.join(', ')}. Add them with <b>Change the list</b>.</p>
    {/if}
  {/if}
</section>

<Modal bind:open title={drop ? `Drop ${drop.name}?` : ''}>
  <p><span class="mono">DROP EXTENSION {drop?.name}</span> runs in the database, without CASCADE: if a table, index or function uses it, nothing is dropped and the error says what depends on it.</p>
  <p class="mt-2 text-[12.5px] text-muted">The drop is recorded in the audit log.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Not now</button>
    <button type="button" class="btn-danger" disabled={busy} onclick={confirm}>{busy ? 'Dropping…' : 'Drop'}</button>
  {/snippet}
</Modal>
