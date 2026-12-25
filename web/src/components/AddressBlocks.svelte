<script>
  // Address blocks (admins): addresses and networks refused by the API for
  // a while, from responses to suspicious activity or added here; each
  // lifted by hand or when it ends.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  let data = $state(null)
  let error = $state('')
  export function load() { return api.addressBlocks().then((d) => { data = d; error = '' }).catch((e) => (error = e)) }
  $effect(() => { load() })

  const durations = [[15, '15 minutes'], [60, '1 hour'], [240, '4 hours'], [1440, '1 day'], [10080, '1 week'], [43200, '30 days']]
  let open = $state(false)
  let form = $state({ address: '', minutes: 60, reason: '', affects: '' })
  let busy = $state(false)
  function add() { form = { address: '', minutes: 60, reason: '', affects: '' }; open = true }
  async function save(e) {
    e.preventDefault()
    busy = true
    try {
      await api.addAddressBlock({ address: form.address.trim(), minutes: +form.minutes, reason: form.reason.trim(), ...(form.affects ? { confirm: true } : {}) })
      toast(`${form.address.trim()} blocked`); open = false; load()
    } catch (err) {
      if (err.status === 409 && err.body?.code === 'affects_you') form.affects = err.message
      else toast(err.message, 'bad')
    } finally { busy = false }
  }
  async function lift(b) {
    try { await api.removeAddressBlock(b.id); toast(`${b.prefix} unblocked`); load() } catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-blocks">
  <div class="flex flex-wrap items-start gap-4 border-b border-line p-5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="shield" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-blocks" class="text-[15px] font-semibold">Address blocks</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">Addresses and networks the API refuses for a while (403), signed in or not. The root token is never blocked. Private ranges and the edge's proxies cannot be blocked.{#if data?.your_address} Your address: <span class="mono">{data.your_address}</span>.{/if}</p>
    </div>
    <button class="btn-ghost h-9 border border-line" onclick={add}><Icon name="plus" class="size-3.5" />Block an address</button>
  </div>
  {#if error}<ErrorState {error} retry={() => load()} what="the address blocks" compact class="m-3" />{/if}
  {#if data}
    {#if data.blocks.length}
      <ul class="divide-y divide-line">
        {#each data.blocks as b (b.id)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
            <span class="mono font-medium">{b.prefix}</span>
            <span class="text-muted">until {new Date(b.until).toLocaleString()}</span>
            <span class="min-w-0 flex-1 truncate text-[12px] text-faint" title={b.reason}>{b.reason}{b.reason ? ' · ' : ''}by {b.by} {ago(b.at)}</span>
            <button class="btn-ghost h-8 px-2 text-[12px]" onclick={() => lift(b)} aria-label="Unblock {b.prefix}">Unblock</button>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="px-5 py-4 text-[13px] text-muted">No address is blocked.</p>
    {/if}
  {/if}
</section>

<Modal bind:open title="Block an address">
  <form id="block-form" class="space-y-3 text-[13px]" onsubmit={save}>
    <label class="block text-[12.5px] text-muted" for="blk-addr">Address or network (CIDR)
      <input id="blk-addr" class="input mt-1 w-full mono" required bind:value={form.address} oninput={() => (form.affects = '')} placeholder="198.51.100.7 or 198.51.100.0/24" />
    </label>
    <div class="flex flex-wrap gap-3">
      <label class="text-[12.5px] text-muted" for="blk-min">For
        <select id="blk-min" class="input mt-1" bind:value={form.minutes}>{#each durations as [m, l] (m)}<option value={m}>{l}</option>{/each}</select>
      </label>
      <label class="min-w-0 flex-1 text-[12.5px] text-muted" for="blk-reason">Reason (optional)
        <input id="blk-reason" class="input mt-1 w-full" maxlength="200" bind:value={form.reason} />
      </label>
    </div>
    {#if form.affects}<p class="rounded-lg border border-warn/40 bg-warn/10 p-2.5 text-[12.5px]" role="alert">{form.affects}</p>{/if}
  </form>
  {#snippet footer()}
    <button class="btn-ghost h-9" onclick={() => (open = false)}>Cancel</button>
    <button class="{form.affects ? 'btn-danger' : 'btn'} h-9" form="block-form" disabled={busy}>{busy ? 'Blocking…' : form.affects ? 'Block anyway' : 'Block'}</button>
  {/snippet}
</Modal>
