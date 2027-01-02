<script>
  // A database with replicas (GET /api/addons/{id}/members): each member's role,
  // node and replication lag; promote a replica to primary, or make one
  // copy the data again (resync).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  // failover: the database's automatic failover settings (null: manual);
  // failovers: the latest automatic promotes, newest last. kind: postgres
  // streams WAL (lag in bytes and seconds); mysql and mariadb replicate
  // transactions (lag in seconds); mongodb elects its primary by itself.
  let { id, kind = 'postgres', failover = null, failovers = [], onchange = () => {} } = $props()
  const pg = $derived(kind === 'postgres')
  const mongo = $derived(kind === 'mongodb')
  const flowing = $derived(pg ? 'streaming' : 'replicating')
  let m = $state(null)
  let error = $state('')
  let busy = $state(false)
  let pick = $state(null) // { what: 'promote' | 'resync', member }
  let open = $state(false)

  const load = () => api.dbMembers(id).then((v) => { m = v; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 5000)
    return () => clearInterval(t)
  })

  async function act() {
    busy = true
    try {
      if (pick.what === 'promote') {
        await api.promoteDB(id, pick.member)
        toast(`Member ${pick.member} becomes the primary; the old one follows it as a replica.`)
      } else {
        await api.resyncDB(id, pick.member)
        toast(`Member ${pick.member} copies the data from the primary again.`)
      }
      open = false
      await load()
      onchange()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  const bytes = (n) => (n < 1024 ? `${n} B` : n < 1 << 20 ? `${(n / 1024).toFixed(1)} KB` : `${(n / (1 << 20)).toFixed(1)} MB`)
  const roleOf = (x) => !x.role ? { h: 'stopped', t: x.status === 'pending' ? 'starting' : x.status }
    : x.role === 'primary' ? { h: 'ok', t: x.primary ? 'primary' : 'primary (being replaced)' }
    : x.primary ? { h: 'warn', t: 'becoming the primary' }
    : x.streaming ? { h: 'ok', t: `replica, ${flowing}` } : { h: 'warn', t: `replica, not ${flowing}` }
</script>

<section class="card overflow-hidden lg:col-span-2" aria-labelledby="h-rep">
  <div class="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-line px-5 py-3">
    <div>
      <h2 id="h-rep" class="inline text-[14px] font-semibold">Replicas</h2>
      <HelpLink class="ml-1" key="db.replicas" />
    </div>
    <span class="text-[12.5px] text-muted">{#if mongo}Links name all members, so apps find the primary themselves; a link with <span class="mono">replica</span> reads from a replica.{:else if m?.address}Apps keep one address (<span class="mono break-all">{m.address}</span>) and are not restarted when the primary changes; a link with <span class="mono">replica</span> reads from a replica.{:else}Links follow the primary; a link with <span class="mono">replica</span> reads from a {flowing} replica.{/if} Backups are taken from a replica.</span>
    <span class="inline-flex items-center gap-1.5 text-[12.5px] {failover || mongo ? 'text-ok' : 'text-muted'}"><Icon name={failover || mongo ? 'check' : 'shield'} class="size-3.5" />{mongo ? 'The members elect a new primary by themselves; two of the three must run' : failover ? `Automatic failover after ${failover.after_seconds} s with the primary's node down` : 'Manual failover: promote a replica when the primary is lost'}</span>
  </div>
  {#if failovers.length}
    <ul class="border-b border-line px-5 py-2 text-[12.5px]" aria-label="Automatic failovers">
      {#each failovers.toReversed().slice(0, 3) as f (f.time)}
        <li class="flex flex-wrap gap-x-2 py-0.5"><Icon name="alert" class="size-3.5 self-center text-warn" /><span>Failover {ago(f.time)}: member {f.to} promoted (was {f.from})</span><span class="text-faint">{f.reason}</span></li>
      {/each}
    </ul>
  {/if}
  {#if error}
    <ErrorState error={error} retry={() => load()} what="the replicas" compact class="m-3" />
  {:else if !m}
    <div class="h-24 animate-pulse bg-surface-2/50"></div>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-[12.5px]">
        <thead><tr class="text-left [&>th]:label [&>th]:px-5 [&>th]:py-2 [&>th]:font-medium"><th scope="col">Member</th><th scope="col">Node</th><th scope="col">Role</th><th scope="col">Lag</th><th scope="col"><span class="sr-only">Actions</span></th></tr></thead>
        <tbody class="divide-y divide-line">
          {#each m.members as x (x.member)}
            {@const s = roleOf(x)}
            <tr>
              <td class="px-5 py-2"><span class="mono">{x.group}</span>{#if x.alloc}<span class="mono ml-2 text-faint">{x.alloc}</span>{/if}</td>
              <td class="mono whitespace-nowrap px-5 py-2 text-muted">{x.node || '–'}</td>
              <td class="px-5 py-2"><span class="inline-flex items-center gap-1.5 {s.h === 'ok' ? 'text-ok' : s.h === 'warn' ? 'text-warn' : 'text-faint'}"><Icon name={x.role === 'primary' ? 'db' : s.h === 'warn' ? 'alert' : s.h === 'ok' ? 'check' : 'clock'} class="size-3.5" />{s.t}</span>
                {#if x.error}<span class="block text-[11.5px] text-faint">{x.error}</span>{/if}</td>
              <td class="mono whitespace-nowrap px-5 py-2 text-muted">{x.role === 'replica' ? `${pg ? `${bytes(x.lag_bytes ?? 0)} · ` : ''}${(x.lag_seconds ?? 0).toFixed(1)} s` : ''}</td>
              <td class="whitespace-nowrap px-5 py-2 text-right">
                {#if can.admin(id) && !x.primary}
                  <button type="button" class="btn-ghost h-7 text-[12px]" disabled={busy} onclick={() => { pick = { what: 'resync', member: x.member }; open = true }}><Icon name="rotate" class="size-3.5" />Resync</button>
                  <button type="button" class="btn-outline h-7 text-[12px]" disabled={busy} onclick={() => { pick = { what: 'promote', member: x.member }; open = true }}><Icon name="rocket" class="size-3.5" />Promote</button>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<Modal bind:open title={pick?.what === 'promote' ? `Make member ${pick?.member} the primary?` : `Copy member ${pick?.member}'s data again?`}>
  {#if pick?.what === 'promote' && mongo}
    <p>The current primary steps down once this member has its last writes, and apps reconnect within seconds. Nothing is copied again and no write is lost.</p>
  {:else if pick?.what === 'promote'}
    <p>Apps reconnect to it within seconds. The current primary, if it runs, hands over its last {pg ? 'WAL' : 'transactions'} first, then restarts as a replica and copies the data from the new primary.</p>
    <p class="mt-2">If the current primary is down, writes it made after this member's last received {pg ? 'WAL' : 'transaction'} are lost (the lag above), and its data is replaced when its node comes back.</p>
  {:else}
    <p>The replica drops its data and copies the whole database from the primary again. Use it when the replica stopped {flowing} (it fell too far behind{pg ? '' : mongo ? ', or the primary no longer has the operations it needs' : ', or the primary no longer has the binary logs it needs'}).</p>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={act}>{busy ? 'Working…' : pick?.what === 'promote' ? 'Promote' : 'Resync'}</button>
  {/snippet}
</Modal>
