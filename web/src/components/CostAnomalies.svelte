<script>
  // Cost anomalies (#876): the project's and its apps' last 24 hours
  // against the median of the 14 days before, from the hourly cost
  // samples; the settings (enabled, min_daily) for the project's admins.
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project, money, save = null } = $props() // save(costs, message)
  let a = $state(null)
  const load = () => api.costAnomalies(project).then((r) => (a = r)).catch(() => (a = null))
  $effect(() => {
    project
    load()
  })
  const r = $derived(a?.report)
  const series = $derived(r?.series ?? [])
  const top = $derived(Math.max(...series.map((v) => v ?? 0), 0.01))
  const causes = { new: 'new', instances: 'more instances', resources: 'costs more per instance' }
  const short = (id) => id.split('--').slice(2).join('/') || id

  let open = $state(false)
  let busy = $state(false)
  let f = $state({ enabled: true, min: 1 })
  function edit() {
    f = { enabled: a?.enabled ?? true, min: a?.min_daily ?? 1 }
    open = true
  }
  async function submit(e) {
    e?.preventDefault()
    if (!(+f.min >= 0)) return toast('Minimum daily change: 0 or more', 'bad')
    busy = true
    try {
      await save({ anomalies: { enabled: f.enabled, min_daily: +f.min } }, 'Cost anomaly settings saved')
      await load()
      open = false
    } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
</script>

{#if a}
  <div class="mt-4 rounded-lg border border-line p-3">
    <div class="flex flex-wrap items-center gap-2">
      <h3 class="text-[13px] font-medium">Anomalies</h3>
      <span class="text-[11.5px] text-faint">{a.enabled ? `last 24 h against the median of the ${a.baseline_days} days before · over ${a.factor}× and ${money(a.min_daily)} a day` : 'off'}</span>
      {#if series.length}
        <svg class="h-5 w-24" viewBox="0 0 {series.length * 4} 20" role="img" aria-label="Cost per day, the last {series.length} days">
          {#each series as v, i (i)}
            {#if v != null}<rect x={i * 4} y={20 - Math.max(1, (v / top) * 20)} width="3" height={Math.max(1, (v / top) * 20)} class={i === series.length - 1 && r.anomalies.length ? 'fill-warn' : 'fill-muted'} />{/if}
          {/each}
        </svg>
      {/if}
      {#if save && can.admin(project)}<button type="button" class="btn-ghost ml-auto h-7 border border-line text-[12px]" onclick={edit}>Settings</button>{/if}
    </div>
    {#if !a.enabled}
      <p class="mt-1 text-[12.5px] text-muted">Off for this project: no <span class="mono">cost_anomaly</span> alerts.</p>
    {:else if !r.ready}
      <p class="mt-1 text-[12.5px] text-muted">Not enough history yet: {r.days} of {a.min_days} days of hourly samples. Samples need the cluster's prices.</p>
    {:else if !r.anomalies.length}
      <p class="mt-1 text-[12.5px] text-muted">Nothing unusual: the last 24 hours cost {money(r.daily)}, a usual day {money(r.baseline)}.</p>
    {:else}
      <ul class="mt-2 grid gap-1.5 text-[12.5px]">
        {#each r.anomalies as x (x.id ?? '')}
          <li class="flex items-start gap-2">
            <Icon name="alert" class="mt-0.5 size-3.5 shrink-0 text-warn" />
            <span>
              {#if x.id}<a class="mono text-accent hover:underline" href={x.kind === 'database' ? href.db(x.id) : href.app(x.id)}>{short(x.id)}</a>{:else}<span class="font-medium">Project</span>{/if}
              <span class="tabular-nums">{money(x.daily)} a day{x.factor ? ` (${x.factor}×)` : ''}</span>
              <span class="text-faint">· {causes[x.cause] ?? x.cause}</span>
              <span class="block text-[11.5px] text-muted">{x.detail}</span>
            </span>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
{/if}

<Modal bind:open title="Cost anomalies">
  <form id="cost-anomaly-form" class="grid gap-3" onsubmit={submit} novalidate>
    <p class="text-[12.5px] text-muted">The last 24 hours of the project and of each app and database are compared with the median of the {a?.baseline_days ?? 14} days before. More than {a?.factor ?? 1.5}× and at least the minimum below sends a <span class="mono">cost_anomaly</span> alert.</p>
    <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={f.enabled} /> Detect cost anomalies</label>
    <Field label="Minimum daily change" id="ca-min" hint="In {a?.currency || 'the cluster\'s currency'}; smaller changes are never anomalies."><input id="ca-min" class="input mono" type="number" min="0" step="0.5" bind:value={f.min} /></Field>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="cost-anomaly-form" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
