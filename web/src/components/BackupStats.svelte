<script>
  // Backup history (#825): size and duration of each recorded backup run,
  // with markers on anomalies (a backup much smaller or slower than the
  // median of the ones before it), failed runs and the restore, refresh or
  // import after which runs are judged afresh; a banner while one fires.
  import Icon from './Icon.svelte'
  import TimeChart from './TimeChart.svelte'
  import HelpLink from './HelpLink.svelte'
  import { plural } from '../lib/plural.js'
  import { api } from '../lib/api.js'
  import { bytes } from '../lib/format.js'

  // kind: 'addons' or 'apps'
  let { kind, id } = $props()
  let v = $state(null)
  let err = $state('')

  $effect(() => {
    let alive = true
    api.backupStats(kind, id).then((r) => { if (alive) { v = r; err = '' } }).catch((e) => { if (alive) err = e.message })
    return () => { alive = false }
  })

  const t = (s) => Date.parse(s) / 1000
  const ok = $derived((v?.runs ?? []).filter((r) => r.status === 'succeeded' && r.stats))
  const range = $derived.by(() => {
    const ts = (v?.runs ?? []).map((r) => t(r.at))
    if (!ts.length) return null
    const start = Math.min(...ts), end = Math.max(...ts)
    let step = 3600
    for (let i = 1; i < ts.length; i++) step = Math.max(step, ts[i] - ts[i - 1])
    return { start: start - step / 4, end: end + step / 4, step }
  })
  const markers = $derived.by(() => {
    if (!v) return []
    const out = []
    const byJob = Object.fromEntries((v.runs ?? []).map((r) => [r.job, r]))
    for (const f of v.findings ?? []) {
      const r = byJob[f.job]
      if (r) out.push({ t: t(r.at), kind: 'anomaly', detail: f.message })
    }
    for (const r of v.runs ?? []) if (r.status !== 'succeeded') out.push({ t: t(r.at), kind: 'backup_failed' })
    if (v.reset) out.push({ t: t(v.reset), kind: v.reset_reason || 'restore', detail: 'Later backups are judged against the runs after it' })
    return out
  })
  const sizeChart = $derived({ title: 'Backup size', unit: 'bytes', series: [{ name: 'Size', points: ok.map((r) => [t(r.at), r.size]) }] })
  const timeChart = $derived({ title: 'Backup duration', unit: 'seconds', series: [{ name: 'Duration', points: (v?.runs ?? []).filter((r) => r.status === 'succeeded').map((r) => [t(r.at), r.seconds ?? 0]) }] })
  const lastOk = $derived(ok.at(-1))
  const th = $derived(v?.thresholds)
  const label = { shrink: 'smaller than usual', slow: 'slower than usual', failing: 'failing' }
</script>

{#if v?.findings?.length}
  <div class="flex items-start gap-3 rounded-xl border border-bad/40 bg-bad/[.06] px-4 py-3 text-[13px]" role="alert">
    <Icon name="alert" class="mt-0.5 size-4 shrink-0 text-bad" />
    <div class="min-w-0">
      <p class="font-semibold text-bad">Backup anomaly: {v.findings.map((f) => label[f.kind] ?? f.kind).join(', ')}</p>
      {#each v.findings as f (f.kind)}<p class="mt-0.5 text-muted">{f.message}</p>{/each}
      <p class="mt-1 text-[12px] text-faint">A backup much smaller than usual can mean lost data or the wrong database: check the snapshot before the older ones age out.</p>
    </div>
  </div>
{/if}

<section class="card overflow-hidden" aria-labelledby="h-bk-stats">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-bk-stats" class="text-[14px] font-semibold">Backup history</h2>
    <HelpLink class="ml-1" key="card.backupAnomalies" />
    {#if th}
      <span class="ml-auto text-[12px] text-faint">{#if th.off}Anomaly alert off{:else}Alerts at {th.shrink_percent}% smaller, {th.slow_factor}× slower or {th.failures} failures in a row{/if}</span>
    {/if}
  </div>
  {#if err}
    <p class="px-5 py-6 text-[13px] text-bad">{err}</p>
  {:else if !v}
    <p class="px-5 py-6 text-[13px] text-faint">Loading…</p>
  {:else if !v.runs.length}
    <p class="px-5 py-6 text-[13px] text-faint">No backup run recorded yet: each run's size and duration appear here after it ends.</p>
  {:else}
    <div class="grid gap-4 p-5 md:grid-cols-2">
      <div>
        <p class="mb-1 text-[12px] font-medium text-muted">Size{#if lastOk} · last {bytes(lastOk.size)}, {plural(lastOk.files ?? 0, 'file')}, {bytes(lastOk.added ?? 0)} new{/if}</p>
        {#if ok.length}
          <TimeChart chart={sizeChart} start={range.start} end={range.end} step={range.step} height={140} {markers} />
        {:else}
          <p class="py-8 text-center text-[12px] text-faint">No sizes yet (the backup job predates them; the next run reports one).</p>
        {/if}
      </div>
      <div>
        <p class="mb-1 text-[12px] font-medium text-muted">Duration · {plural(v.runs.length, 'run')}, {v.runs.filter((r) => r.status !== 'succeeded').length} failed</p>
        <TimeChart chart={timeChart} start={range.start} end={range.end} step={range.step} height={140} {markers} />
      </div>
    </div>
  {/if}
</section>
