<script>
  // DORA metrics of a project over 7/30/90 days: deployment frequency, lead
  // time for changes (commit to running), change failure rate and time to
  // restore, each with the previous window as the trend, per environment
  // and per week.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'

  let { project } = $props()
  let days = $state(30)
  let d = $state(null)
  let error = $state(null)
  const load = () => api.projectDORA(project, days).then((r) => { d = r; error = null }).catch((e) => (error = e))
  $effect(() => { project; days; load() })

  const dur = (s) => {
    if (!s) return '–'
    if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`
    if (s < 86400) return `${(s / 3600).toFixed(s < 36000 ? 1 : 0)} h`
    return `${(s / 86400).toFixed(s < 864000 ? 1 : 0)} d`
  }
  const pct = (v) => `${Math.round((v ?? 0) * 1000) / 10} %`
  const rate = (v) => (v >= 1 ? `${v.toFixed(1)} / day` : v > 0 ? `${(v * 7).toFixed(1)} / week` : '0')
  const tone = { elite: 'bg-ok/10 text-ok', high: 'bg-accent/10 text-accent', medium: 'bg-warn/10 text-warn', low: 'bg-bad/10 text-bad' }
  // better: whether a higher value is better, for the trend arrow's color.
  const tiles = $derived(d ? [
    { key: 'deploy_frequency', label: 'Deployment frequency', value: rate(d.total.deploys_per_day), sub: `${d.total.deploys} deploys`, now: d.total.deploys_per_day, prev: d.previous.deploys_per_day, better: true },
    { key: 'lead_time', label: 'Lead time for changes', value: dur(d.total.lead_time_median_s), sub: d.total.lead_time_samples ? `median of ${d.total.lead_time_samples} builds` : 'no git builds deployed', now: d.total.lead_time_median_s, prev: d.previous.lead_time_median_s, better: false },
    { key: 'change_failure_rate', label: 'Change failure rate', value: d.total.deploys + d.total.failures ? pct(d.total.change_failure_rate) : '–', sub: `${d.total.failures} failed · ${d.total.rollbacks} rolled back`, now: d.total.change_failure_rate, prev: d.previous.change_failure_rate, better: false },
    { key: 'time_to_restore', label: 'Time to restore', value: dur(d.total.time_to_restore_mean_s), sub: d.total.restores ? `mean of ${d.total.restores} incidents` : 'no resolved alerts', now: d.total.time_to_restore_mean_s, prev: d.previous.time_to_restore_mean_s, better: false },
  ] : [])
  const trend = (t) => {
    if (!t.now || !t.prev || t.now === t.prev) return null
    const up = t.now > t.prev
    return { up, good: up === t.better, text: `${up ? '+' : '−'}${Math.round((Math.abs(t.now - t.prev) / t.prev) * 100)} % vs previous ${d.days} days` }
  }
  const envs = $derived(d ? Object.entries(d.environments).sort(([a], [b]) => a.localeCompare(b)) : [])
  const peak = $derived(d ? Math.max(1, ...d.weeks.map((w) => w.deploys + w.failures)) : 1)
  const day = (t) => new Date(t).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
</script>

<section class="card mt-6 p-5" aria-labelledby="h-dora">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="chart" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-dora" class="text-[15px] font-semibold">Delivery performance</h2>
      <p class="mt-0.5 text-[13px] text-muted">The four DORA metrics from the event log: how often the project deploys, how long a commit takes to run, how many changes fail and how fast alerts resolve.</p>
    </div>
    <label class="sr-only" for="dora-days">Window</label>
    <select id="dora-days" bind:value={days} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
      <option value={7}>7 days</option>
      <option value={30}>30 days</option>
      <option value={90}>90 days</option>
    </select>
  </div>
  {#if error}<ErrorState {error} retry={load} what="the delivery metrics" compact class="mt-3" />{/if}
  {#if !d && !error}<Skeleton kind="cards" rows={4} h="h-24" cols="sm:grid-cols-2 lg:grid-cols-4" class="mt-5" />{/if}
  {#if d}
    <dl class="mt-5 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      {#each tiles as t (t.key)}
        {@const tr = trend(t)}
        <div class="rounded-lg border border-line p-3">
          <dt class="flex items-center justify-between gap-2 text-[12px] text-muted">{t.label}
            {#if d.total.ratings[t.key]}<span class="rounded-full px-1.5 py-0.5 text-[10.5px] font-medium capitalize {tone[d.total.ratings[t.key]]}">{d.total.ratings[t.key]}</span>{/if}
          </dt>
          <dd class="mt-1 text-[20px] font-semibold tabular-nums">{t.value}</dd>
          <p class="mt-1 text-[11.5px] text-faint">{t.sub}</p>
          {#if tr}<p class="mt-0.5 text-[11.5px] {tr.good ? 'text-ok' : 'text-bad'}">{tr.text}</p>{/if}
        </div>
      {/each}
    </dl>

    {#if d.weeks.length}
      <figure class="mt-5">
        <figcaption class="text-[12px] text-muted">Deploys per week <span class="text-faint">(failed in red)</span></figcaption>
        <div class="mt-2 flex h-24 items-end gap-1.5" role="img" aria-label="Deploys per week">
          {#each d.weeks as w (w.start)}
            <div class="group relative flex h-full flex-1 flex-col justify-end gap-0.5" title="Week of {day(w.start)}: {w.deploys} deployed, {w.failures} failed{w.lead_time_median_s ? `, lead time ${dur(w.lead_time_median_s)}` : ''}{w.time_to_restore_mean_s ? `, restore ${dur(w.time_to_restore_mean_s)}` : ''}">
              {#if w.failures}<div class="rounded-t-[4px] bg-bad/70" style="height: {(w.failures / peak) * 100}%"></div>{/if}
              {#if w.deploys}<div class="{w.failures ? '' : 'rounded-t-[4px]'} bg-accent/70 group-hover:bg-accent" style="height: {(w.deploys / peak) * 100}%"></div>{/if}
              {#if !w.deploys && !w.failures}<div class="h-px bg-line"></div>{/if}
            </div>
          {/each}
        </div>
        <div class="mt-1 flex justify-between text-[11px] text-faint"><span>{day(d.weeks[0].start)}</span><span>{day(d.to)}</span></div>
      </figure>
    {/if}

    {#if envs.length}
      <div class="mt-5 overflow-x-auto">
        <table class="w-full text-[13px]">
          <thead class="text-left text-[12px] text-muted">
            <tr><th class="py-1.5 font-medium">Environment</th><th class="py-1.5 text-right font-medium">Deploys</th><th class="py-1.5 text-right font-medium">Lead time</th><th class="py-1.5 text-right font-medium">Failure rate</th><th class="py-1.5 text-right font-medium">Time to restore</th></tr>
          </thead>
          <tbody>
            {#each envs as [name, m] (name)}
              <tr class="border-t border-line">
                <td class="py-1.5 mono">{name}</td>
                <td class="py-1.5 text-right tabular-nums">{m.deploys}</td>
                <td class="py-1.5 text-right tabular-nums">{dur(m.lead_time_median_s)}</td>
                <td class="py-1.5 text-right tabular-nums">{m.deploys + m.failures ? pct(m.change_failure_rate) : '–'}</td>
                <td class="py-1.5 text-right tabular-nums">{dur(m.time_to_restore_mean_s)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px] text-muted">No deploys in the last {d.days} days.</p>
    {/if}
  {/if}
</section>
