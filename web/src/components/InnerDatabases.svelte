<script>
  // The databases inside the add-on: its main one and those app links made
  // (a link's database). One that no app uses is deleted here, by an admin.
  import ErrorState from './ErrorState.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { can } from '../lib/data.svelte.js'
  import { bytes } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { db } = $props()
  let list = $state(null)
  let err = $state(null)
  let drop = $state(null)
  let open = $state(false)
  let typed = $state('')
  let busy = $state(false)

  async function load() {
    try { list = (await api.dbDatabases(db)).databases; err = null } catch (e) { err = e }
  }
  $effect(() => { db; load() })
  const admin = $derived(can.admin(db))

  async function remove() {
    busy = true
    try {
      await api.deleteDbDatabase(db, drop.name)
      open = false
      toast(`${drop.name} deleted`)
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }
</script>

<section class="card p-5" aria-labelledby="h-idb">
  <div>
    <h2 id="h-idb" class="inline text-[14px] font-semibold">Databases inside</h2>
    <HelpLink class="ml-1" key="db.databases" />
  </div>
  {#if err}
    <ErrorState error={err} retry={load} what="the databases" compact class="mt-3" />
  {:else if !list}
    <div class="mt-3 h-10 animate-pulse rounded-xl bg-surface-2"></div>
  {:else}
    <ul class="mt-2 divide-y divide-line text-[13px]">
      {#each list as d (d.name)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
          <span class="mono font-medium">{d.name}</span>
          {#if d.main}<span class="chip !text-[11px]">main</span>{/if}
          <span class="text-[12px] text-faint">{bytes(d.size)}</span>
          <span class="text-muted">{#each d.apps as a, i (a.app)}{i ? ', ' : ''}<a class="hover:underline" href={href.app(a.app)}>{a.app.split('--').pop()}</a>{:else}no app{/each}</span>
          {#if admin && !d.main && !d.apps.length}
            <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px] text-bad" aria-label="Delete the database {d.name}" onclick={() => { drop = d; typed = ''; open = true }}>Delete</button>
          {/if}
        </li>
      {/each}
    </ul>
    <p class="mt-2 text-[12px] text-faint">Several apps can share this add-on, each with its own database: app → Edit → Add-ons → Database. Backups hold them all.</p>
  {/if}
</section>

<Modal bind:open title="Delete the database">
  {#if drop}
    <p class="text-[13.5px] text-muted"><span class="mono">{drop.name}</span> ({bytes(drop.size)}) is dropped with everything in it. It comes back only from a backup of the whole add-on.</p>
    <label class="mt-3 block text-[13px]">Type <span class="mono">{drop.name}</span> to confirm
      <input class="input mono mt-1" bind:value={typed} autocomplete="off" spellcheck="false" />
    </label>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy || typed !== drop?.name} onclick={remove}>{busy ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
