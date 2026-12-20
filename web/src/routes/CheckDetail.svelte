<script>
  // One uptime check: state, uptime over time, response times, recent runs.
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import TimeChart from '../components/TimeChart.svelte'
  import UptimeBars from '../components/UptimeBars.svelte'
  import CheckForm from '../components/CheckForm.svelte'
  import Copy from '../components/Copy.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago, took } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { checkStatus, fmtUptime, fmtMs, lastDays, every } from '../lib/uptime.js'

  let { id } = $props()
  let c = $state(null)
  let error = $state('')
  let busy = $state('')
  async function load() {
    try { c = await api.check(id); error = '' } catch (e) { error = e.message }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 15000)
    return () => clearInterval(t)
  })

  const st = $derived(c ? checkStatus[c.status] ?? checkStatus.pending : null)
  const days = $derived(lastDays(c?.days ?? []))
  // Response times of the recent runs, and the failed ones as a second series.
  const chart = $derived.by(() => {
    const rs = c?.recent ?? []
    return {
      title: 'Response time', unit: 'seconds',
      series: [{ name: 'Response', points: rs.filter((r) => r.ok).map((r) => [Date.parse(r.time) / 1000, r.ms / 1000]) }],
    }
  })
  const span = $derived.by(() => {
    const rs = c?.recent ?? []
    const end = rs.length ? Date.parse(rs.at(-1).time) / 1000 : Date.now() / 1000
    const start = rs.length ? Date.parse(rs[0].time) / 1000 : end - 3600
    return { start, end: Math.max(end, start + 60) }
  })
  const recent = $derived([...(c?.recent ?? [])].reverse().slice(0, 25))

  async function run() {
    busy = 'run'
    try {
      const r = await api.runCheck(id)
      toast(r.ok ? `Up · ${fmtMs(r.ms)}` : `Failed: ${r.error}`, r.ok ? 'ok' : 'bad')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function setPaused(paused) {
    busy = 'pause'
    const { type, target, interval_seconds, timeout_seconds, expect_status, keyword, grace_seconds } = c
    try {
      await api.putCheck(id, type === 'heartbeat' ? { type, interval_seconds, grace_seconds, paused } : { type, target, interval_seconds, timeout_seconds, expect_status, keyword, paused })
      toast(paused ? 'Paused' : 'Resumed')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  // Heartbeats: a new ping URL (the old one stops working).
  let rotateOpen = $state(false)
  async function rotate() {
    busy = 'rotate'
    const { type, interval_seconds, grace_seconds, paused } = c
    try { await api.putCheck(id, { type, interval_seconds, grace_seconds, paused }, true); toast('New ping URL: update your jobs'); rotateOpen = false; await load() }
    catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const pingURL = $derived(c?.ping_path ? location.origin + c.ping_path : '')
  let editOpen = $state(false)
  let delOpen = $state(false)
  async function remove() {
    busy = 'delete'
    try { await api.deleteCheck(id); toast(`Deleted ${c.name}`); go(href.uptime()) }
    catch (e) { toast(e.message, 'bad'); delOpen = false } finally { busy = '' }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.uptime()} class="hover:text-ink">Uptime</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">{c?.name ?? id}</span>
  </nav>
  {#if error && !c}
    <p role="alert" class="mt-6 text-[13px] text-bad">{error}</p>
  {:else if !c}
    <div class="mt-6 h-40 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    <div class="mt-3 flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="flex items-center gap-3 text-[26px] font-semibold tracking-tight">
          {c.name}
          <span class="inline-flex items-center gap-1.5 rounded-full bg-surface-2 px-2.5 py-0.5 text-[12.5px] font-medium {st.text}"><span class="size-2 rounded-full {st.dot}"></span>{st.label}</span>
        </h1>
        {#if c.type === 'heartbeat'}
          <p class="mt-1 text-[12.5px] text-faint">{c.project} · heartbeat, expected {every(c.interval_seconds)} · grace {c.grace_seconds} s{c.due && !c.paused ? ` · next ping due ${new Date(c.due).toLocaleString()}` : ''}{c.started && (!c.last || c.started > c.last.time) ? ` · running since ${ago(c.started)}` : ''}</p>
        {:else}
        <p class="mono mt-1 break-all text-[12.5px] text-muted">{c.type === 'tcp' ? 'tcp://' : 'GET '}{c.target}</p>
        <p class="mt-1 text-[12.5px] text-faint">{c.project} · {every(c.interval_seconds)} · timeout {c.timeout_seconds} s{c.type === 'http' ? ` · expects ${c.expect_status}` : ''}{c.keyword ? ` · contains “${c.keyword}”` : ''}</p>
        {/if}
      </div>
      {#if can.deploy(c?.project)}
        <div class="flex flex-wrap gap-2">
          {#if c.type !== 'heartbeat'}<button type="button" class="btn-outline" onclick={run} disabled={!!busy}><Icon name="play" class="size-3.5" />{busy === 'run' ? 'Running…' : 'Run now'}</button>{/if}
          <button type="button" class="btn-outline" onclick={() => setPaused(!c.paused)} disabled={!!busy}><Icon name={c.paused ? 'play' : 'pause'} class="size-3.5" />{c.paused ? 'Resume' : 'Pause'}</button>
          <button type="button" class="btn-outline" onclick={() => (editOpen = true)}><Icon name="settings" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost text-bad" onclick={() => (delOpen = true)} aria-label="Delete check"><Icon name="x" class="size-4" /></button>
        </div>
      {/if}
    </div>

    {#if c.status === 'down' && c.last}
      <div role="status" class="mt-5 flex items-start gap-2.5 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13px]">
        <span class="text-bad"><Icon name="alert" class="size-4" /></span>
        <p><b class="font-semibold">Down for {took(c.since)}</b>, {c.failures} failed run{c.failures === 1 ? '' : 's'} in a row. <span class="text-muted">{c.last.error}</span></p>
      </div>
    {/if}

    {#if pingURL}
      <section class="card mt-5 p-5" aria-labelledby="ping-h">
        <div class="flex flex-wrap items-center gap-2">
          <h2 id="ping-h" class="mr-auto text-[14px] font-semibold">Ping URL</h2>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (rotateOpen = true)}><Icon name="rotate" class="size-3.5" />New URL</button>
        </div>
        <p class="mono mt-2 flex items-center gap-1 break-all text-[13px]">{pingURL}<Copy text={pingURL} label="Copy ping URL" /></p>
        <p class="mt-3 text-[12.5px] text-muted">Call it when the job succeeded; <code class="mono">/start</code> before it runs records how long it took, <code class="mono">/fail</code> (with the error as the body) marks a failed run. Anyone with the URL can ping: keep it with the job's secrets.</p>
        <pre class="mono mt-2 overflow-x-auto rounded-lg bg-surface-2 p-3 text-[12px] leading-relaxed">{`# crontab
0 3 * * * curl -fsS -m 10 ${pingURL}/start; ./export.sh && curl -fsS -m 10 ${pingURL} || curl -fsS -m 10 --data-raw "exit $?" ${pingURL}/fail`}</pre>
      </section>
    {/if}

    <div class="mt-6 grid grid-cols-2 gap-3 sm:grid-cols-5">
      {#each [['24 hours', fmtUptime(c.uptime?.['24h'])], ['7 days', fmtUptime(c.uptime?.['7d'])], ['30 days', fmtUptime(c.uptime?.['30d'])], ['90 days', fmtUptime(c.uptime?.['90d'])], ['Avg response, 24 h', fmtMs(c.avg_ms)]] as [l, v] (l)}
        <div class="card px-4 py-3">
          <p class="text-[11.5px] text-faint">{l}</p>
          <p class="mt-0.5 text-[20px] font-semibold tabular-nums">{v}</p>
        </div>
      {/each}
    </div>

    <section class="card mt-4 p-5" aria-labelledby="days-h">
      <h2 id="days-h" class="mb-3 text-[14px] font-semibold">Daily uptime</h2>
      <UptimeBars {days} />
    </section>

    <section class="card mt-4 p-5" aria-labelledby="rt-h">
      <h2 id="rt-h" class="mb-3 text-[14px] font-semibold">{c.type === 'heartbeat' ? 'Run time' : 'Response time'} <span class="font-normal text-faint">· last {c.recent?.length ?? 0} runs</span></h2>
      {#if chart.series[0].points.length > 1}
        <TimeChart {chart} start={span.start} end={span.end} step={c.interval_seconds} />
      {:else}
        <p class="text-[13px] text-faint">Not enough successful runs yet.</p>
      {/if}
    </section>

    <section class="card mt-4 overflow-hidden" aria-labelledby="runs-h">
      <h2 id="runs-h" class="px-5 pb-2 pt-4 text-[14px] font-semibold">Recent runs</h2>
      <ul class="divide-y divide-line border-t border-line">
        {#each recent as r (r.time)}
          <li class="flex flex-wrap items-baseline gap-x-3 px-5 py-2 text-[12.5px]">
            <span class="w-24 shrink-0 text-faint tabular-nums" title={new Date(r.time).toLocaleString()}>{ago(r.time)}</span>
            <span class="inline-flex w-14 items-center gap-1 font-medium {r.ok ? 'text-ok' : 'text-bad'}"><Icon name={r.ok ? 'check' : 'x'} class="size-3" />{r.ok ? 'Up' : 'Down'}</span>
            <span class="w-16 tabular-nums text-muted">{fmtMs(r.ms)}</span>
            {#if r.code}<span class="mono w-10 text-muted">{r.code}</span>{/if}
            {#if r.error}<span class="min-w-0 flex-1 truncate text-bad" title={r.error}>{r.error}</span>{/if}
          </li>
        {:else}
          <li class="px-5 py-4 text-[13px] text-faint">{c.paused ? 'Paused: no runs.' : c.type === 'heartbeat' ? 'No ping yet.' : 'The first run comes within a few seconds.'}</li>
        {/each}
      </ul>
    </section>
  {/if}
</div>

{#if c}<CheckForm bind:open={editOpen} check={c} onsaved={load} />{/if}

<Modal bind:open={rotateOpen} title="New ping URL for {c?.name ?? ''}?">
  {#snippet children()}<p>The current URL stops working right away: jobs that still ping it get 404 and the check goes down until they use the new one.</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (rotateOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={rotate} disabled={busy === 'rotate'}>New URL</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete {c?.name ?? ''}?">
  {#snippet children()}<p>The check and its 90 days of results are removed. A status page that shows it must drop it first.</p>{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove} disabled={busy === 'delete'}>Delete</button>
  {/snippet}
</Modal>
