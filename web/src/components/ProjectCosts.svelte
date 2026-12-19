<script>
  // A project's monthly cost estimate: the cluster's prices (admin) applied
  // to what its apps and databases reserve now and to what they use, per
  // environment and app, and what the right-sizing suggestions would save.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let c = $state(null)
  let error = $state('')
  const load = () => api.projectCosts(project).then((r) => { c = r; error = '' }).catch((e) => (error = e.message))
  $effect(() => {
    project
    load()
  })

  const money = (v) => {
    try { return new Intl.NumberFormat(undefined, { style: 'currency', currency: c?.pricing?.currency ?? 'EUR', maximumFractionDigits: v >= 100 ? 0 : 2 }).format(v ?? 0) } catch { return `${(v ?? 0).toFixed(2)} ${c?.pricing?.currency ?? ''}` }
  }
  const mem = (mb) => (mb >= 1024 ? `${(mb / 1024).toFixed(mb % 1024 ? 1 : 0)} GB` : `${mb} MB`)
  const short = (id) => id.split('--').slice(2).join('/') || id
  const envs = $derived(c ? Object.entries(c.environments).sort(([a], [b]) => a.localeCompare(b)) : [])
  let all = $state(false)
  const shown = $derived(c ? (all ? c.items : c.items.slice(0, 8)) : [])

  // Price editor (admin).
  let open = $state(false)
  let busy = $state(false)
  let f = $state({})
  function edit() {
    const p = c?.pricing ?? {}
    f = { currency: p.currency ?? 'EUR', byNode: !!p.node, cpu: p.cpu_ghz_month ?? '', memory: p.memory_gb_month ?? '', volume: p.volume_gb_month ?? '', size: p.volume_size_gb ?? 10,
      nodeName: p.node?.name ?? '', monthly: p.node?.monthly ?? '', ghz: p.node?.cpu_ghz ?? '', gb: p.node?.memory_gb ?? '' }
    open = true
  }
  const derived = $derived(f.byNode && +f.monthly > 0 && +f.ghz > 0 && +f.gb > 0 ? { cpu: +f.monthly / 2 / +f.ghz, memory: +f.monthly / 2 / +f.gb } : null)
  async function save(e) {
    e?.preventDefault()
    busy = true
    try {
      await api.putPricing({ currency: f.currency, volume_gb_month: +f.volume || 0, volume_size_gb: +f.size || 0,
        ...(f.byNode ? { node: { name: f.nodeName.trim(), monthly: +f.monthly, cpu_ghz: +f.ghz, memory_gb: +f.gb } } : { cpu_ghz_month: +f.cpu || 0, memory_gb_month: +f.memory || 0 }) })
      await load()
      toast('Prices saved: every project\'s estimate uses them')
      open = false
    } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
  async function remove() {
    busy = true
    try { await api.deletePricing(); await load(); toast('Prices removed'); open = false } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-costs">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="chart" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-costs" class="text-[15px] font-semibold">Cost estimate</h2>
      <p class="mt-0.5 text-[13px] text-muted">A month at the cluster's prices: what the running instances and databases reserve, and what they actually use. An estimate for planning and showback, not a bill.</p>
    </div>
    {#if c && can.admin()}<button type="button" class="btn-ghost border border-line" onclick={edit}><Icon name="settings" class="size-3.5" />{c.pricing ? 'Edit prices' : 'Set prices'}</button>{/if}
  </div>
  {#if error}<p role="alert" class="mt-3 text-[13px] text-bad">{error}</p>{/if}
  {#if c && !c.pricing}
    <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px] text-muted">No prices set. {can.admin() ? 'Set a price per vCPU-GHz, GB of memory and GB of volume, or a server\'s monthly price.' : 'An admin sets them for the whole cluster.'}</p>
  {:else if c}
    <dl class="mt-5 grid gap-3 sm:grid-cols-3">
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Reserved, per month</dt>
        <dd class="mt-1 text-[20px] font-semibold tabular-nums">{money(c.total.cost.total)}</dd>
        <p class="mt-1 text-[11.5px] text-faint">CPU {money(c.total.cost.cpu)} · memory {money(c.total.cost.memory)} · volumes {money(c.total.cost.volumes)}</p>
      </div>
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Used, per month</dt>
        {#if c.total.running_cost}
          <dd class="mt-1 text-[20px] font-semibold tabular-nums">{money(c.total.running_cost.total)}</dd>
          <p class="mt-1 text-[11.5px] text-faint">at the CPU and memory used now{c.total.cost.total ? `: ${Math.round((100 * c.total.running_cost.total) / c.total.cost.total)}% of the reserved` : ''}</p>
        {:else}
          <dd class="mt-1 text-[20px] font-semibold text-faint">—</dd>
          <p class="mt-1 text-[11.5px] text-faint">needs the metrics (Components → Autoscaler and metrics)</p>
        {/if}
      </div>
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Right-sizing would change</dt>
        {#if c.savings?.cost}
          <dd class="mt-1 text-[20px] font-semibold tabular-nums {c.savings.cost.total > 0 ? 'text-ok' : c.savings.cost.total < 0 ? 'text-warn' : ''}">{c.savings.cost.total > 0 ? '−' : c.savings.cost.total < 0 ? '+' : ''}{money(Math.abs(c.savings.cost.total))}</dd>
          <p class="mt-1 text-[11.5px] text-faint">{c.savings.cost.total ? `per month with every suggestion of the last ${c.savings.range} applied (${c.savings.cost.total > 0 ? 'saves' : 'grows services that are too small'})` : 'nothing: every service fits its use'} · <button type="button" class="text-accent hover:underline" onclick={() => document.getElementById(`h-rs-${project}`)?.scrollIntoView({ behavior: 'smooth' })}>see below</button></p>
        {:else}
          <dd class="mt-1 text-[20px] font-semibold text-faint">—</dd>
          <p class="mt-1 text-[11.5px] text-faint">needs the metrics history</p>
        {/if}
      </div>
    </dl>
    {#if envs.length > 1}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">Environment</th><th class="pr-3 text-right font-medium">Reserved</th><th class="text-right font-medium">Used</th></tr></thead>
          <tbody class="tabular-nums">
            {#each envs as [e, x] (e)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={href.env(project, e)}>{e}</a></td>
                <td class="pr-3 text-right">{money(x.cost.total)}</td>
                <td class="text-right text-muted">{x.running_cost ? money(x.running_cost.total) : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if c.items.length}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">App or database</th><th class="pr-3 font-medium">Reserves</th><th class="pr-3 text-right font-medium">Reserved</th><th class="text-right font-medium">Used</th></tr></thead>
          <tbody class="tabular-nums">
            {#each shown as it (it.id)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={it.kind === 'app' ? href.app(it.id) : href.db(it.id)}>{short(it.id)}</a> <span class="text-faint">{it.environment}{it.kind === 'database' ? ' · database' : ''}</span></td>
                <td class="pr-3 text-muted">{it.instances} × · {it.reserved.cpu} MHz · {mem(it.reserved.memory_mb)}{it.reserved.volumes ? ` · ${it.reserved.volumes} vol` : ''}</td>
                <td class="pr-3 text-right">{money(it.cost.total)}</td>
                <td class="text-right text-muted">{it.running_cost ? money(it.running_cost.total) : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
        {#if c.items.length > 8}<button type="button" class="btn-ghost mt-2 h-8 text-[12.5px]" onclick={() => (all = !all)}>{all ? 'Show fewer' : `Show ${c.items.length - 8} more`}</button>{/if}
      </div>
    {/if}
    <p class="mt-3 text-[12px] text-faint">Prices: {money(c.pricing.cpu_ghz_month)} per vCPU-GHz, {money(c.pricing.memory_gb_month)} per GB of memory, {money(c.pricing.volume_gb_month)} per GB of volume ({c.pricing.volume_size_gb} GB assumed per volume), each per month{c.pricing.node ? `; from ${c.pricing.node.name || 'a server'} at ${money(c.pricing.node.monthly)}` : ''}.</p>
  {:else if !error}
    <div class="mt-5 h-20 animate-pulse rounded-lg bg-surface-2"></div>
  {/if}
</section>

<Modal bind:open title="Prices for cost estimates">
  <form id="pricing-form" class="grid gap-3" onsubmit={save} novalidate>
    <p class="text-[12.5px] text-muted">For the whole cluster, per month. Every project's estimate uses them.</p>
    <div class="grid gap-3 sm:grid-cols-[8rem_minmax(0,1fr)]">
      <Field label="Currency" id="pr-cur"><input id="pr-cur" class="input mono" maxlength="3" bind:value={f.currency} placeholder="EUR" /></Field>
      <Field label="CPU and memory" id="pr-mode">
        <select id="pr-mode" class="input" bind:value={f.byNode}><option value={false}>Price per unit</option><option value={true}>From a server's price</option></select>
      </Field>
    </div>
    {#if f.byNode}
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Server" id="pr-node" optional><input id="pr-node" class="input" bind:value={f.nodeName} placeholder="Hetzner CCX23" /></Field>
        <Field label="Its monthly price" id="pr-mon"><input id="pr-mon" class="input mono" type="number" min="0" step="0.01" bind:value={f.monthly} /></Field>
        <Field label="Its CPU (GHz)" id="pr-ghz" hint="vCPUs × GHz, what Nomad sees: 4 × 2.5 = 10."><input id="pr-ghz" class="input mono" type="number" min="0" step="0.1" bind:value={f.ghz} /></Field>
        <Field label="Its memory (GB)" id="pr-gb"><input id="pr-gb" class="input mono" type="number" min="0" step="1" bind:value={f.gb} /></Field>
      </div>
      <p class="text-[12px] text-muted">Half the price goes to its CPU, half to its memory{derived ? `: ${derived.cpu.toFixed(2)} per vCPU-GHz, ${derived.memory.toFixed(2)} per GB` : ''}.</p>
    {:else}
      <div class="grid gap-3 sm:grid-cols-2">
        <Field label="Per vCPU-GHz" id="pr-cpu" hint="1000 MHz of Nomad CPU for a month."><input id="pr-cpu" class="input mono" type="number" min="0" step="0.01" bind:value={f.cpu} /></Field>
        <Field label="Per GB of memory" id="pr-mem"><input id="pr-mem" class="input mono" type="number" min="0" step="0.01" bind:value={f.memory} /></Field>
      </div>
    {/if}
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Per GB of volume" id="pr-vol" optional><input id="pr-vol" class="input mono" type="number" min="0" step="0.01" bind:value={f.volume} /></Field>
      <Field label="Assumed size of a volume (GB)" id="pr-size" hint="Volumes are directories without a size."><input id="pr-size" class="input mono" type="number" min="0" step="1" bind:value={f.size} /></Field>
    </div>
  </form>
  {#snippet footer()}
    {#if c?.pricing}<button type="button" class="btn-ghost mr-auto hover:!text-bad" onclick={remove} disabled={busy}>Remove prices</button>{/if}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="pricing-form" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
