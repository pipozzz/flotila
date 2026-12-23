<script>
  // Monthly cost reports (project admins): last months' reserved and used
  // cost per environment and app, from hourly samples of the estimate,
  // with the budget; JSON view, CSV download, the running month now.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let months = $state([])
  let month = $state('')
  let r = $state(null)
  let error = $state(null)
  let listed = $state(false)
  let busy = $state(false)
  let all = $state(false)

  const loadList = () => api.costReports(project).then((l) => {
    months = l.projects.find((x) => x.project === project)?.months ?? []
    month = months[0] ?? ''
    if (!month) r = null
    listed = true; error = null
  }).catch((e) => (error = e))
  const loadMonth = () => {
    const m = month
    r = null
    error = null
    return api.costReport(project, m).then((x) => { if (m === month) r = x }).catch((e) => (error = e))
  }
  $effect(() => {
    project
    if (!can.admin(project)) return
    loadList()
  })
  $effect(() => {
    if (!month) return
    loadMonth()
  })

  async function generate() {
    busy = true
    try { r = await api.generateCostReport(project); month = ''; error = null } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function download() {
    try { await api.downloadCostReport(project, month) } catch (e) { toast(e.message, 'bad') }
  }

  const money = (v) => {
    try { return new Intl.NumberFormat(undefined, { style: 'currency', currency: r?.currency || 'EUR', maximumFractionDigits: 2 }).format(v ?? 0) } catch { return `${(v ?? 0).toFixed(2)} ${r?.currency ?? ''}` }
  }
  const monthName = (m) => new Date(`${m}-01T00:00:00Z`).toLocaleDateString(undefined, { month: 'long', year: 'numeric', timeZone: 'UTC' })
  const short = (id) => id.split('--').slice(2).join('/') || id
  const envs = $derived(r ? Object.entries(r.environments).sort(([a], [b]) => a.localeCompare(b)) : [])
  const shown = $derived(r ? (all ? r.items : r.items.slice(0, 8)) : [])
</script>

{#if can.admin(project)}
<section class="card mt-6 p-5" aria-labelledby="h-cost-reports">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="chart" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-cost-reports" class="text-[15px] font-semibold">Monthly cost reports</h2>
      <p class="mt-0.5 text-[13px] text-muted">Each month's reserved and used cost per environment and app, from hourly samples of the estimate, against the budget. Kept 24 months; for chargeback as CSV.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      {#if months.length}
        <label class="sr-only" for="cr-month">Month</label>
        <select id="cr-month" class="input h-8 w-auto text-[12.5px]" bind:value={month}>
          {#if !month}<option value="">This month, now</option>{/if}
          {#each months as m (m)}<option value={m}>{monthName(m)}</option>{/each}
        </select>
      {/if}
      <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" onclick={generate} disabled={busy}><Icon name="rotate" class="size-3.5" />{busy ? 'Generating…' : 'This month now'}</button>
      {#if r}<button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" onclick={download}><Icon name="download" class="size-3.5" />CSV</button>{/if}
    </div>
  </div>
  {#if error}<ErrorState {error} retry={listed ? loadMonth : loadList} what={listed ? 'the report' : 'the cost reports'} compact class="mt-3" />{/if}
  {#if !listed && !r}
    {#if !error}<Skeleton rows={2} h="h-10" class="mt-4" />{/if}
  {:else if !months.length && !r && !error}
    <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px] text-muted">No reports yet. With the cluster's prices set, the project's cost is sampled every hour; the first report shows up within the hour.</p>
  {:else if r}
    <div class="mt-4 flex flex-wrap items-center gap-2 text-[12.5px]">
      <span class="chip {r.status === 'final' ? 'text-ok' : 'text-warn'}">{r.status === 'final' ? 'Final' : 'So far'}</span>
      <span class="text-muted">{monthName(r.month)} · {new Date(r.from).toLocaleString()} – {new Date(r.to).toLocaleString()} · {r.hours} of {r.month_hours} h · {r.samples} samples</span>
    </div>
    <dl class="mt-3 grid gap-3 sm:grid-cols-3">
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Reserved</dt>
        <dd class="mt-1 text-[20px] font-semibold tabular-nums">{money(r.total.reserved.total)}</dd>
        <p class="mt-1 text-[11.5px] text-faint">CPU {money(r.total.reserved.cpu)} · memory {money(r.total.reserved.memory)} · volumes {money(r.total.reserved.volumes)}</p>
      </div>
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Used</dt>
        {#if r.total.used}
          <dd class="mt-1 text-[20px] font-semibold tabular-nums">{money(r.total.used.total)}</dd>
          <p class="mt-1 text-[11.5px] text-faint">from {r.used_samples} of {r.samples} samples with metrics</p>
        {:else}
          <dd class="mt-1 text-[20px] font-semibold text-faint">—</dd>
          <p class="mt-1 text-[11.5px] text-faint">no metrics in the month</p>
        {/if}
      </div>
      <div class="rounded-lg border border-line p-3">
        <dt class="text-[12px] text-muted">Budget</dt>
        {#if r.total.budget}
          <dd class="mt-1 text-[20px] font-semibold tabular-nums {r.total.percent >= 100 ? 'text-bad' : ''}">{r.total.percent ?? '—'}%</dd>
          <p class="mt-1 text-[11.5px] text-faint">{r.total.actual != null ? money(r.total.actual) : '—'} of {money(r.total.budget)} ({r.budget_basis}){r.total.forecast != null ? ` · forecast at the start ${money(r.total.forecast)}` : ''}</p>
        {:else}
          <dd class="mt-1 text-[20px] font-semibold text-faint">—</dd>
          <p class="mt-1 text-[11.5px] text-faint">no project budget</p>
        {/if}
      </div>
    </dl>
    {#if envs.length}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">Environment</th><th class="pr-3 text-right font-medium">Reserved</th><th class="pr-3 text-right font-medium">Used</th><th class="text-right font-medium">Budget</th></tr></thead>
          <tbody class="tabular-nums">
            {#each envs as [e, x] (e)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={href.env(project, e)}>{e}</a></td>
                <td class="pr-3 text-right">{money(x.reserved.total)}</td>
                <td class="pr-3 text-right text-muted">{x.used ? money(x.used.total) : '—'}</td>
                <td class="text-right {x.percent >= 100 ? 'text-bad' : 'text-muted'}">{x.budget ? `${x.percent ?? '—'}% of ${money(x.budget)}` : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if r.items.length}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">App or database</th><th class="pr-3 font-medium">Reserved on average</th><th class="pr-3 text-right font-medium">Reserved</th><th class="text-right font-medium">Used</th></tr></thead>
          <tbody class="tabular-nums">
            {#each shown as it (it.id)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><span class="mono">{short(it.id)}</span> <span class="text-faint">{it.environment}{it.kind === 'database' ? ' · database' : ''}</span></td>
                <td class="pr-3 text-muted">{it.instances} × · {Math.round(it.cpu)} MHz · {Math.round(it.memory_mb)} MB{it.volumes ? ` · ${it.volumes} vol` : ''}</td>
                <td class="pr-3 text-right">{money(it.reserved.total)}</td>
                <td class="text-right text-muted">{it.used ? money(it.used.total) : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
        {#if r.items.length > 8}<button type="button" class="btn-ghost mt-2 h-8 text-[12.5px]" onclick={() => (all = !all)}>{all ? 'Show fewer' : `Show ${r.items.length - 8} more`}</button>{/if}
      </div>
    {/if}
    {#if r.notes.length}
      <ul class="mt-3 grid gap-0.5 text-[12px] text-faint">{#each r.notes as n (n)}<li>{n}</li>{/each}</ul>
    {/if}
  {:else if !error}
    <Skeleton rows={2} h="h-10" class="mt-4" />
  {/if}
</section>
{/if}
