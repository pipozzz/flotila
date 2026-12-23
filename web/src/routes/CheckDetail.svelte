<script>
  // One uptime check: state, uptime over time, response times, recent runs.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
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
  let error = $state(null)
  let busy = $state('')
  async function load() {
    try { c = await api.check(id); error = null } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 15000)
    return () => clearInterval(t)
  })

  const st = $derived(c ? checkStatus[c.status] ?? checkStatus.pending : null)
  const days = $derived(lastDays(c?.days ?? []))
  // Several locations (control plane, edge nodes): a row and a series each.
  const multi = $derived((c?.results?.length ?? 0) > 1 || (c?.locations ?? []).some((l) => l.startsWith('edge')))
  const locLabel = (l) => (l === 'control-plane' ? 'Control plane' : l?.startsWith('edge:') ? l.slice(5) : l)
  // Response times of the successful recent runs, a series per location.
  const chart = $derived.by(() => {
    const rs = (c?.recent ?? []).filter((r) => r.ok)
    const locs = [...new Set(rs.map((r) => r.location ?? ''))]
    return {
      title: 'Response time', unit: 'seconds',
      series: locs.map((l) => ({ name: l ? locLabel(l) : 'Response', points: rs.filter((r) => (r.location ?? '') === l).map((r) => [Date.parse(r.time) / 1000, r.ms / 1000]) })),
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
    const { type, target, interval_seconds, timeout_seconds, expect_status, keyword, json, dns, steps, grace_seconds, locations, down_when, ignore_tls, cert_expiry_days } = c
    try {
      await api.putCheck(id, type === 'heartbeat' ? { type, interval_seconds, grace_seconds, paused } : { type, target, interval_seconds, timeout_seconds, expect_status, keyword, json, dns, steps, locations, down_when, ignore_tls, cert_expiry_days, paused })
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
  // https: the certificate the control plane's latest run saw.
  const https = $derived((c?.type === 'http' || c?.type === 'http-steps') && /^https:\/\//i.test(c?.target ?? ''))
  const fromCP = $derived(!c?.locations?.length || c.locations.includes('control-plane'))
  const cert = $derived(c?.cert)
  const certTone = $derived(!cert ? '' : cert.days_left < 0 || (!cert.valid && !c.ignore_tls) ? 'text-bad' : cert.expiring ? 'text-warn' : 'text-ok')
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
  {#if error && c}<ErrorState error={error} retry={load} what="the check" compact class="mt-4" />{/if}
  {#if error?.status === 404 && !c}
    <EmptyState icon="search" title="No check {id}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.uptime()}>Uptime</a>{/snippet}</EmptyState>
  {:else if error && !c}
    <ErrorState {error} retry={load} what="the check" class="mt-6" />
  {:else if !c}
    <Skeleton rows={3} class="mt-6" />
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
        {#if c.type === 'http-steps'}
        <p class="mt-1 text-[12.5px] text-muted">{c.steps?.length ?? 0} step{c.steps?.length === 1 ? '' : 's'} from <span class="mono break-all">{c.target}</span></p>
        {:else}
        <p class="mono mt-1 break-all text-[12.5px] text-muted">{c.type === 'tcp' ? 'tcp://' : c.type === 'dns' ? `${c.dns?.record ?? 'A'} ` : 'GET '}{c.target}{c.type === 'dns' && c.dns?.resolver ? ` @${c.dns.resolver}` : ''}</p>
        {/if}
        <p class="mt-1 text-[12.5px] text-faint">{c.project} · {every(c.interval_seconds)} · timeout {c.timeout_seconds} s{c.type === 'http' ? ` · expects ${c.expect_status}` : ''}{c.keyword ? ` · contains “${c.keyword}”` : ''}{c.type === 'dns' ? (c.dns?.values?.length ? ` · expects ${c.dns.values.length > 1 ? (c.dns.match === 'all' ? 'all of ' : 'any of ') : ''}${c.dns.values.join(', ')}` : ' · any answer') : ''}{multi ? ` · from ${(c.locations ?? []).map((l) => (l === 'edge' ? 'every edge node' : l === 'control-plane' ? 'the control plane' : l.slice(5))).join(', ')} · down when ${c.down_when === 'all' ? 'all fail' : c.down_when === 'majority' ? 'most fail' : 'any fails'}` : ''}</p>
        {#if c.json?.length}
          <ul class="mono mt-1.5 flex flex-wrap gap-1.5 text-[11.5px]" aria-label="JSON assertions">
            {#each c.json as a, i (i)}<li class="rounded-md bg-surface-2 px-2 py-0.5 text-muted">{a.path} {a.op === 'exists' ? 'exists' : `${a.op === 'not_equals' ? '≠' : '='} ${JSON.stringify(a.value)}`}</li>{/each}
          </ul>
        {/if}
        {/if}
      </div>
      {#if can.deploy(c?.project)}
        <div class="flex flex-wrap gap-2">
          {#if c.type !== 'heartbeat' && (!c.locations?.length || c.locations.includes('control-plane'))}<button type="button" class="btn-outline" onclick={run} disabled={!!busy}><Icon name="play" class="size-3.5" />{busy === 'run' ? 'Running…' : 'Run now'}</button>{/if}
          <button type="button" class="btn-outline" onclick={() => setPaused(!c.paused)} disabled={!!busy}><Icon name={c.paused ? 'play' : 'pause'} class="size-3.5" />{c.paused ? 'Resume' : 'Pause'}</button>
          <button type="button" class="btn-outline" onclick={() => (editOpen = true)}><Icon name="settings" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost text-bad" onclick={() => (delOpen = true)} aria-label="Delete check"><Icon name="x" class="size-4" /></button>
        </div>
      {/if}
    </div>

    {#if c.status === 'down' && c.last}
      <div role="status" class="mt-5 flex items-start gap-2.5 rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-[13px]">
        <span class="text-bad"><Icon name="alert" class="size-4" /></span>
        <p><b class="font-semibold">Down for {took(c.since)}</b>, {c.failures} failed run{c.failures === 1 ? '' : 's'} in a row{multi && c.failing?.length ? ` from ${c.failing.map(locLabel).join(', ')}` : ''}. <span class="text-muted">{c.last.error}</span></p>
      </div>
    {/if}

    {#if c.type === 'http-steps' && c.steps?.length}
      {@const failed = c.status === 'down' ? +(c.last?.error?.match(/^step (\d+) /)?.[1] ?? 0) : 0}
      <section class="card mt-5 p-5" aria-labelledby="steps-h">
        <h2 id="steps-h" class="text-[14px] font-semibold">Steps</h2>
        <ol class="mt-3 grid gap-2">
          {#each c.steps as s, i (i)}
            <li class="rounded-lg border px-3.5 py-2.5 text-[12.5px] {failed === i + 1 ? 'border-bad/40 bg-bad/5' : 'border-line'}">
              <div class="flex flex-wrap items-baseline gap-2">
                <span class="grid size-5 place-items-center rounded-full bg-surface-2 text-[11px] font-semibold text-muted">{i + 1}</span>
                {#if s.name}<b class="font-semibold">{s.name}</b>{/if}
                <span class="mono break-all text-muted">{s.method} {s.url}</span>
                {#if failed === i + 1}<span class="text-bad">failing</span>{/if}
              </div>
              <p class="mt-1 text-faint">expects {s.expect_status}{s.keyword ? ` · contains “${s.keyword}”` : ''}{s.headers?.length ? ` · headers ${s.headers.map((h) => h.name + (h.secret ? ' (secret)' : '')).join(', ')}` : ''}{s.body || s.body_secret ? ` · body${s.body_secret ? ' (secret)' : ''}` : ''}</p>
              {#if s.json?.length || s.captures?.length}
                <ul class="mono mt-1.5 flex flex-wrap gap-1.5 text-[11.5px]">
                  {#each s.json ?? [] as a, j (j)}<li class="rounded-md bg-surface-2 px-2 py-0.5 text-muted">{a.path} {a.op === 'exists' ? 'exists' : `${a.op === 'not_equals' ? '≠' : '='} ${JSON.stringify(a.value)}`}</li>{/each}
                  {#each s.captures ?? [] as cp (cp.name)}<li class="rounded-md bg-accent/10 px-2 py-0.5 text-accent">{`{{${cp.name}}}`} ← {cp.from === 'header' ? `header ${cp.path}` : cp.path}</li>{/each}
                </ul>
              {/if}
            </li>
          {/each}
        </ol>
      </section>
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

    {#if https}
      <section class="card mt-4 p-5" aria-labelledby="cert-h">
        <h2 id="cert-h" class="flex flex-wrap items-center gap-2 text-[14px] font-semibold">
          TLS certificate
          {#if cert}
            {#if cert.days_left < 0}<span class="chip !border-bad/40 !text-bad">expired</span>
            {:else if cert.expiring}<span class="chip !border-warn/40 !text-warn">expiring</span>{/if}
            {#if !cert.valid}<span class="chip {c.ignore_tls ? '' : '!border-bad/40 !text-bad'}">{c.ignore_tls ? 'not verified (ignored)' : 'invalid'}</span>{/if}
          {/if}
          <span class="ml-auto text-[12px] font-normal text-faint">{c.cert_expiry_days ? `warns ${c.cert_expiry_days} days before` : 'no expiry warning'}</span>
        </h2>
        {#if cert}
          <dl class="mt-3 grid gap-x-6 gap-y-2 text-[12.5px] sm:grid-cols-[max-content_1fr]">
            <dt class="text-faint">Expires</dt>
            <dd><span class="font-medium {certTone}">{new Date(cert.not_after).toLocaleString()}</span> <span class="text-muted">· {cert.days_left < 0 ? `${-cert.days_left} days ago` : `in ${cert.days_left} days`}</span></dd>
            <dt class="text-faint">Issuer</dt><dd>{cert.issuer}</dd>
            <dt class="text-faint">Subject</dt><dd class="mono break-all">{cert.subject}</dd>
            <dt class="text-faint">Names</dt>
            <dd class="flex flex-wrap gap-1.5">{#each cert.names ?? [] as n (n)}<span class="chip mono">{n}</span>{:else}<span class="text-faint">none</span>{/each}</dd>
            {#if cert.error}<dt class="text-faint">Problem</dt><dd class="text-bad">{cert.error}</dd>{/if}
            <dt class="text-faint">Fingerprint</dt><dd class="mono break-all text-muted">SHA-256 {cert.fingerprint}</dd>
            <dt class="text-faint">Seen</dt><dd class="text-muted">{ago(cert.checked)} · valid from {new Date(cert.not_before).toLocaleDateString()}</dd>
          </dl>
        {:else}
          <p class="mt-2 text-[13px] text-faint">{fromCP ? 'Recorded by the next run from the control plane.' : 'Certificate details come from the control plane\'s runs: add the control plane to the locations. Edge nodes still fail the check when the certificate does not verify.'}</p>
        {/if}
      </section>
    {/if}

    {#if multi}
      <section class="card mt-4 overflow-x-auto" aria-labelledby="locs-h">
        <h2 id="locs-h" class="px-5 pb-2 pt-4 text-[14px] font-semibold">Locations <span class="font-normal text-faint">· {c.results.length} reporting</span></h2>
        <table class="w-full min-w-[560px] border-t border-line text-[12.5px]">
          <thead class="text-left text-[11px] uppercase tracking-wide text-faint">
            <tr class="border-b border-line">
              <th class="px-5 py-2 font-medium">Location</th>
              <th class="px-3 py-2 text-right font-medium">24 hours</th>
              <th class="px-3 py-2 text-right font-medium">30 days</th>
              <th class="px-3 py-2 text-right font-medium">Response</th>
              <th class="px-5 py-2 text-right font-medium">Last run</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each c.results as l (l.location)}
              {@const ls = l.status === 'stale' ? { dot: 'bg-line-strong', label: 'Not reporting' } : checkStatus[l.status] ?? checkStatus.pending}
              <tr>
                <td class="max-w-0 px-5 py-2.5">
                  <span class="flex items-center gap-2"><span class="size-2 shrink-0 rounded-full {ls.dot}" title={ls.label}></span><span class="truncate font-medium">{locLabel(l.location)}</span>{#if l.location.startsWith('edge:')}<span class="chip">edge</span>{/if}{#if l.status === 'stale'}<span class="text-faint">not reporting</span>{/if}</span>
                  {#if l.status === 'down' && l.last?.error}<p class="mt-0.5 truncate pl-4 text-bad" title={l.last.error}>{l.last.error}{l.failures > 1 ? ` · ${l.failures} in a row` : ''}</p>{/if}
                </td>
                <td class="px-3 py-2.5 text-right tabular-nums">{fmtUptime(l.uptime?.['24h'])}</td>
                <td class="px-3 py-2.5 text-right tabular-nums">{fmtUptime(l.uptime?.['30d'])}</td>
                <td class="px-3 py-2.5 text-right tabular-nums text-muted">{fmtMs(l.avg_ms)}</td>
                <td class="px-5 py-2.5 text-right text-muted">{l.last ? ago(l.last.time) : '—'}</td>
              </tr>
            {:else}
              <tr><td colspan="5" class="px-5 py-3 text-faint">No location has reported yet. Edge nodes run the check with the edge job's probe group.</td></tr>
            {/each}
          </tbody>
        </table>
      </section>
    {/if}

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
        {#each recent as r (r.time + (r.location ?? ''))}
          <li class="flex flex-wrap items-baseline gap-x-3 px-5 py-2 text-[12.5px]">
            <span class="w-24 shrink-0 text-faint tabular-nums" title={new Date(r.time).toLocaleString()}>{ago(r.time)}</span>
            <span class="inline-flex w-14 items-center gap-1 font-medium {r.ok ? 'text-ok' : 'text-bad'}"><Icon name={r.ok ? 'check' : 'x'} class="size-3" />{r.ok ? 'Up' : 'Down'}</span>
            <span class="w-16 tabular-nums text-muted">{fmtMs(r.ms)}</span>
            {#if multi}<span class="w-28 truncate text-muted" title={r.location}>{locLabel(r.location)}</span>{/if}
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
