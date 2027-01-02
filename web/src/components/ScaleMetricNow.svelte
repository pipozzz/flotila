<script>
  // A service's custom metric target on the app page: what it reads, the
  // target per instance and the value the autoscaler sees now (from
  // GET /api/apps/{id}/scaling's "metric").
  import Icon from './Icon.svelte'
  let { metric, now = null, loaded = false } = $props()
  const fmt = (v) => (v == null ? '–' : Math.abs(v) >= 100 ? Math.round(v).toLocaleString() : (+v.toPrecision(3)).toString())
  const what = $derived(metric.queue ? `queue ${metric.queue.name} in ${metric.queue.addon}` : now?.describe ?? `${metric.query?.func} of ${metric.query?.metric}`)
  const state = $derived(now?.value == null ? 'none' : now.value > metric.target * 1.1 ? 'above' : now.value < metric.target * 0.9 ? 'below' : 'near')
</script>

<span class="inline-flex min-w-0 items-center gap-1.5 max-sm:flex-wrap" title={now?.query ? `PromQL: ${now.query}` : ''}>
  <Icon name={metric.queue ? 'list' : 'chart'} class="size-3 shrink-0" />
  <span class="min-w-0 truncate"><span class="mono">{what}</span>: target {fmt(metric.target)}/instance</span>
  {#if !loaded}
    <span class="text-faint">· reading…</span>
  {:else if now?.value != null}
    <span class="chip !py-0 text-[11px] {state === 'above' ? '!border-warn/40 !text-warn' : ''}" title={now.total != null ? `${fmt(now.total)} in total, divided by the running instances` : 'As read, per instance'}>
      <Icon name={state === 'above' ? 'alert' : 'check'} class="size-3" />now {fmt(now.value)}{now.total != null ? ` (${fmt(now.total)} total)` : ''} · {state === 'above' ? 'above target' : state === 'below' ? 'below target' : 'at target'}
    </span>
  {:else}
    <span class="chip !py-0 text-[11px] text-faint" title={now?.error ?? ''}><Icon name="clock" class="size-3" />{now?.error?.startsWith('no data') ? 'no data yet' : 'value unavailable'}</span>
  {/if}
</span>
