<script>
  // An app's error groups (GET /api/apps/{id}/errors): the errors it
  // printed, grouped from central logs by service, exception type and top
  // frames, with errors per hour over 7 days (deploys marked), new and
  // regression badges; a row opens its latest occurrence with links to
  // the log search and the trace; deployers resolve, ignore or reopen.
  // Groups from Sentry SDK events (source sdk) show their top frames; the
  // DSN card below makes the key they send with.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import EmptyState from './EmptyState.svelte'
  import HelpLink from './HelpLink.svelte'
  import ShareButton from './ShareButton.svelte'
  import SentryDsn from './SentryDsn.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()

  const statuses = [['open', 'Open'], ['resolved', 'Resolved'], ['ignored', 'Ignored'], ['all', 'All']]
  let status = $state('open')
  let res = $state(null)
  let error = $state(null)
  let open = $state('') // the group shown
  let detail = $state(null)
  let detailErr = $state(null)
  let busy = $state(false)
  let markers = $state([])

  let seq = 0
  async function load() {
    const n = ++seq
    try {
      const r = await api.appErrors(id, status)
      if (n !== seq) return // a newer filter answered meanwhile
      res = r
      error = null
    } catch (e) {
      if (n === seq) error = e
    }
  }
  $effect(() => { status; id; res = null; load() })
  $effect(() => {
    id
    const to = Math.ceil(Date.now() / 1000 / 3600) * 3600, from = to - 168 * 3600
    api.chartMarkers('apps', id, from, to).then((r) => { markers = (r.markers ?? []).map((m) => ({ ...m, t: Date.parse(m.time) / 1000, from, to })) }).catch(() => { markers = [] })
  })

  async function show(g) {
    if (open === g.id) { open = ''; return }
    open = g.id
    detail = null
    detailErr = null
    try {
      detail = await api.appError(id, g.id)
    } catch (e) {
      detailErr = e
    }
  }

  async function act(g, action) {
    busy = true
    try {
      const r = await api.appErrorAction(id, g.id, action)
      toast(`${r.title.slice(0, 60)}: ${r.status}`)
      if (open === g.id) detail = r
      await load()
    } catch (e) {
      toast(e.message, 'bad')
    } finally {
      busy = false
    }
  }

  const ago = (t) => {
    const s = (Date.now() - Date.parse(t)) / 1000
    if (s < 60) return 'just now'
    if (s < 3600) return `${Math.floor(s / 60)}m ago`
    if (s < 172800) return `${Math.floor(s / 3600)}h ago`
    return `${Math.floor(s / 86400)}d ago`
  }
  const W = 168, H = 24
  const bars = (hourly) => {
    const max = Math.max(1, ...hourly)
    return hourly.map((v, i) => ({ x: i, h: v ? Math.max(2, (v / max) * H) : 0 }))
  }
  const tick = (m) => ((m.t - m.from) / 3600)
</script>

<div class="mb-4 flex flex-wrap items-center gap-1.5" role="group" aria-label="Filter by status">
  {#each statuses as [k, label]}
    <button type="button" class="chip !text-[12px] {status === k ? 'ring-1 ring-accent' : ''}" aria-pressed={status === k} onclick={() => (status = k)}>
      {label}{#if res?.counts && k !== 'all'}<span class="ml-1 text-faint">{res.counts[k] ?? 0}</span>{/if}
    </button>
  {/each}
  <span class="ml-auto"><HelpLink key="tab.errors" /></span>
</div>

{#if error}<ErrorState {error} retry={load} what="the error groups" compact={!!res} class="mb-4" />{/if}
{#if res && !res.available}
  <p class="card mb-4 px-4 py-3 text-[13px] text-muted">Errors from the logs need central logs, which are not running: {res.reason}. Exceptions a Sentry SDK sends (below) are grouped all the same.</p>
{/if}
{#if !res}
  {#if !error}<Skeleton rows={4} />{/if}
{:else if !res.groups.length}
  <EmptyState icon="check" title={status === 'open' ? 'No open errors' : 'No error groups'} text="Errors the app prints (stack traces of Go, Python, Node, Java, Ruby and PHP, error lines) and exceptions its Sentry SDK sends are grouped here by kind, with how often they happen." doc="/guide/logs#error-tracking" />
{:else}
  <ul class="card divide-y divide-line overflow-hidden">
    {#each res.groups as g (g.id)}
      <li>
        <div class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <button type="button" class="min-w-0 flex-1 text-left" aria-expanded={open === g.id} onclick={() => show(g)}>
            <p class="flex flex-wrap items-center gap-1.5 text-[13px]">
              <span class="break-all font-medium">{g.title}</span>
              {#if g.new && g.regression}<span class="chip !text-[11px] border-bad/50 bg-bad/10 text-bad">regression</span>{:else if g.new}<span class="chip !text-[11px] border-warn/50 bg-warn/10 text-warn">new</span>{/if}
              {#if g.status !== 'open'}<span class="chip !text-[11px]">{g.status}</span>{/if}
            </p>
            <p class="mt-0.5 text-[12px] text-muted">
              {#if g.source === 'sdk'}<span class="chip !text-[11px]" title="From a Sentry SDK">sdk</span>{:else}<span class="mono">{g.service}</span>{/if}{#if g.culprit} · at <span class="mono">{g.culprit}</span>{/if}
              · last {ago(g.last_seen)} · first {ago(g.first_seen)}{#if g.first_deploy}{' '}(deploy #{g.first_deploy.seq}){/if}
            </p>
          </button>
          <svg class="h-6 w-28 shrink-0 text-bad sm:w-40" viewBox="0 0 {W} {H}" preserveAspectRatio="none" role="img" aria-label="{g.count} errors, per hour over 7 days">
            {#each markers as m}<line x1={tick(m)} x2={tick(m)} y1="0" y2={H} class="stroke-accent" stroke-width="0.6" stroke-dasharray="2 2"><title>{m.kind} {new Date(m.time).toLocaleString()}</title></line>{/each}
            {#each bars(g.hourly) as b}{#if b.h}<rect x={b.x} y={H - b.h} width="0.9" height={b.h} fill="currentColor" />{/if}{/each}
          </svg>
          <span class="w-14 shrink-0 text-right text-[13px] tabular-nums">{g.count}</span>
        </div>
        {#if open === g.id}
          <div class="border-t border-line bg-line/20 px-4 py-3">
            {#if detailErr}<ErrorState error={detailErr} what="the group" compact />
            {:else if !detail}<Skeleton rows={2} />
            {:else}
              <p class="mb-2 text-[12px] text-muted">Latest occurrence {new Date(detail.sample_time).toLocaleString()}{#if detail.sample_alloc} · instance <span class="mono">{detail.sample_alloc}</span>{/if} · {detail.count} in all{#if detail.regressions} · came back {detail.regressions}×{/if}{#if detail.status_by} · {detail.status} by {detail.status_by}{/if}</p>
              {#if detail.frames?.length}
                <ol class="mb-2 text-[12px]" aria-label="Top frames, innermost first">
                  {#each detail.frames as f}<li class="mono break-all">{f}</li>{/each}
                </ol>
              {/if}
              {#if detail.release}<p class="mb-2 text-[12px] text-muted">Release <span class="mono">{detail.release}</span></p>{/if}
              <pre class="mono max-h-80 overflow-auto whitespace-pre-wrap break-words rounded-md border border-line bg-surface p-3 text-[12px]">{detail.sample}</pre>
              <div class="mt-3 flex flex-wrap items-center gap-2">
                <a class="btn-outline h-7 px-2.5 text-[12.5px]" href={detail.logs_url}>Search the logs</a>
                {#if detail.trace_url}<a class="btn-outline h-7 px-2.5 text-[12.5px]" href={detail.trace_url}>Open the trace</a>{/if}
                {#if can.deploy(id)}<ShareButton class="btn-outline h-7 px-2.5 text-[12.5px]" what="this error group" body={() => ({ kind: 'error', app: id, group: g.id })} />{/if}
                {#if can.deploy(id)}
                  <span class="ml-auto flex gap-2">
                    {#if detail.status !== 'resolved'}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={() => act(g, 'resolve')}>Resolve</button>{/if}
                    {#if detail.status !== 'ignored'}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={() => act(g, 'ignore')}>Ignore</button>{/if}
                    {#if detail.status !== 'open'}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={() => act(g, 'reopen')}>Reopen</button>{/if}
                  </span>
                {/if}
              </div>
            {/if}
          </div>
        {/if}
      </li>
    {/each}
  </ul>
  {#if res.groups.length && res.counts}<p class="mt-2 text-[12px] text-faint">At most {res.max} groups an app; the one seen longest ago makes room for a new one.</p>{/if}
{/if}

<SentryDsn {id} />
