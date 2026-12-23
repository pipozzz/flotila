<script>
  // Service level objectives of an app (a service's slo): per objective the
  // error budget left in the window, the burn rate now and the hourly burn
  // rate over the window. Burn 1 spends the budget exactly over the window.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import TimeChart from './TimeChart.svelte'
  import MarkersToggle from './MarkersToggle.svelte'
  import { chartMarkers } from '../lib/markers.svelte.js'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'

  let { id } = $props()
  let v = $state(null)
  let err = $state('')
  async function load() {
    try { v = await api.appSLO(id); err = '' } catch (e) { err = e }
  }
  $effect(() => { load() })

  const pct = (x) => (x == null ? '–' : `${x >= 99.99 ? x.toFixed(3) : x.toFixed(2)}%`)
  const left = (o) => Math.max(0, Math.min(1, o.budget_left))
  const tone = (o) => (o.budget_left <= 0 || o.fast_burn ? 'bad' : o.slow_burn || o.budget_left < 0.25 ? 'warn' : 'ok')
  const burn = (b) => (b == null ? '–' : b < 10 ? b.toFixed(2) + '×' : Math.round(b) + '×')
  function chart(sv) {
    const kinds = sv.objectives.map((o) => o.kind)
    return { title: 'Burn rate (1h)', unit: 'burn', series: kinds.map((k) => ({ name: k, points: (sv.history ?? []).filter((p) => p.kind === k).map((p) => [p.t, p.burn]) })) }
  }
  const span = (sv) => {
    const ts = (sv.history ?? []).map((p) => p.t)
    return ts.length ? [Math.min(...ts), Math.max(...ts)] : [0, 1]
  }
  // Deploy markers over every service's window at once.
  const marks = chartMarkers(() => {
    const spans = (v?.services ?? []).filter((sv) => sv.history?.length).map(span)
    return spans.length ? { kind: 'apps', id, start: Math.min(...spans.map((x) => x[0])), end: Math.max(...spans.map((x) => x[1])) } : null
  })
</script>

{#if err}
  <ErrorState error={err} retry={() => load()} what="the SLOs" compact class="" />
{:else if v && v.services.length}
  <section aria-labelledby="h-slo">
    <h2 id="h-slo" class="mb-3 text-[15px] font-semibold">Service level objectives</h2>
    <div class="grid gap-4">
      {#each v.services as sv (sv.service)}
        <div class="card p-5">
          <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h3 class="text-[14px] font-semibold">{sv.service}</h3>
            <span class="text-[12.5px] text-muted">rolling {sv.window}</span>
            <a class="ml-auto text-[12px] text-accent hover:underline" href={href.editApp(id)}>Edit objectives</a>
          </div>
          {#if sv.error}
            <p class="mt-2 flex items-center gap-2 text-[13px] text-muted"><Icon name="alert" class="size-3.5 text-warn" />{sv.error}</p>
          {:else}
            <div class="mt-3 grid gap-4 md:grid-cols-2">
              {#each sv.objectives as o (o.kind)}
                <div class="rounded-xl border border-line p-4">
                  <div class="flex items-baseline justify-between gap-2">
                    <p class="text-[13px] font-medium">{o.objective}</p>
                    <p class="mono text-[12.5px] tabular-nums text-muted" title="Good requests in the window">{pct(o.good)} good</p>
                  </div>
                  <div class="mt-3 flex items-baseline gap-2">
                    <span class="text-[24px] font-semibold tabular-nums {tone(o) === 'bad' ? 'text-bad' : tone(o) === 'warn' ? 'text-warn' : 'text-ink'}">{Math.round(o.budget_left * 100)}%</span>
                    <span class="text-[12.5px] text-muted">of the error budget left</span>
                  </div>
                  <div class="mt-2 h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(left(o) * 100)} aria-label="Error budget left">
                    <div class="h-full rounded-full {tone(o) === 'bad' ? 'bg-bad' : tone(o) === 'warn' ? 'bg-warn' : 'bg-ok'}" style="width:{left(o) * 100}%"></div>
                  </div>
                  <dl class="mt-3 grid grid-cols-4 gap-2 text-[12px]">
                    {#each ['5m', '30m', '1h', '6h'] as w (w)}
                      <div><dt class="text-faint">burn {w}</dt><dd class="mono tabular-nums">{burn(o.burn[w])}</dd></div>
                    {/each}
                  </dl>
                  <p class="mt-2 flex flex-wrap items-center gap-2 text-[12px]">
                    {#if o.fast_burn}<span class="chip !text-[11px] text-bad"><Icon name="alert" class="size-3" />fast burn</span>{/if}
                    {#if o.slow_burn && !o.fast_burn}<span class="chip !text-[11px] text-warn"><Icon name="alert" class="size-3" />slow burn</span>{/if}
                    {#if o.budget_lasts}<span class="text-muted">at the last hour's rate the budget lasts {o.budget_lasts}</span>{/if}
                    {#if !o.requests}<span class="text-faint">no requests in the window</span>{/if}
                  </p>
                </div>
              {/each}
            </div>
            {#if sv.history?.length}
              {@const c = chart(sv)}
              {@const [s0, s1] = span(sv)}
              <div class="mt-4">
                <div class="mb-1 flex flex-wrap items-center gap-3 text-[12px] text-muted">
                  <span class="font-medium text-ink">Burn rate per hour</span>
                  {#each c.series as s, i (s.name)}<span class="inline-flex items-center gap-1.5"><span class="size-2 rounded-full" style="background:var(--s{i + 1})"></span>{s.name}</span>{/each}
                  <span class="text-faint">1× spends the budget exactly over {sv.window}</span>
                  <span class="ml-auto"><MarkersToggle error={marks.error} /></span>
                </div>
                <TimeChart chart={c} start={s0} end={s1} step={3600} height={140} markers={marks.list} />
              </div>
            {/if}
          {/if}
        </div>
      {/each}
    </div>
  </section>
{/if}
