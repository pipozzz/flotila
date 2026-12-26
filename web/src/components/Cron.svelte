<script>
  // An app's cron jobs: schedule, next run, recent runs with their logs,
  // and "Run now". Nomad keeps finished runs for a few hours; the recorded
  // history (30 days, exit codes, the last lines of output) opens per entry.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, took } from '../lib/format.js'

  let { id } = $props()
  let entries = $state(null)
  let error = $state(null)
  let open = $state(null) // { cron, run }
  let log = $state([])
  let busy = $state('')
  // Per entry: the 30-day history when opened ({ runs, stats, since }),
  // and its filter (all | failed).
  let hist = $state({})
  let histFilter = $state({})
  let histErr = $state({})

  const load = () => api.cron(id).then((c) => { entries = c; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 5000)
    return () => clearInterval(t)
  })
  // Open the newest run of the first entry that has one.
  $effect(() => {
    if (open || !entries) return
    const c = entries.find((e) => e.runs.length)
    if (c) open = { cron: c.name, run: c.runs[0].id }
  })
  const loadHistory = (name) => api.cronHistory(id, name)
    .then((h) => { hist[name] = h; histErr[name] = '' }).catch((e) => (histErr[name] = e.message))
  const toggleHistory = (name) => { if (hist[name]) delete hist[name]; else loadHistory(name) }
  const runsOf = (c) => {
    const h = hist[c.name]
    if (!h) return c.runs
    return histFilter[c.name] === 'failed' ? h.runs.filter((r) => r.status === 'failed' || r.status === 'lost') : h.runs
  }
  const openRun = $derived.by(() => {
    const c = entries?.find((e) => e.name === open?.cron)
    return c?.runs.find((r) => r.id === open?.run) ?? hist[open?.cron]?.runs.find((r) => r.id === open?.run)
  })
  // A Go duration in milliseconds (max_duration).
  const durMs = (v) => [...(v ?? '').matchAll(/(\d+(?:\.\d+)?)(h|m|s)/g)].reduce((t, x) => t + +x[1] * { h: 36e5, m: 6e4, s: 1e3 }[x[2]], 0)
  const slow = (c, r) => !!c.max_duration && (Date.parse(r.finished || new Date()) - Date.parse(r.started)) > durMs(c.max_duration)
  const secs = (n) => (n >= 3600 ? `${(n / 3600).toFixed(1)} h` : n >= 60 ? `${Math.round(n / 60)} min` : `${Math.round(n)} s`)
  const runKey = $derived(openRun ? `${openRun.id}|${openRun.alloc ?? ''}|${openRun.status === 'running'}` : '')
  $effect(() => {
    if (!runKey) return
    const [run, alloc, running] = runKey.split('|')
    const kept = openRun?.log
    if (!alloc) { log = [kept ?? 'Waiting for the run to start…']; return }
    const c = new AbortController()
    log = []
    // Nomad collects finished runs after a few hours: then the recorded
    // last lines are all there is.
    const fallback = (msg) => { log = kept ? [...kept.split('\n'), '', '(the last lines, recorded when the run ended)'] : msg ? [msg] : ['(no output)'] }
    api.cronLogs(id, run, alloc, { follow: running === 'true', signal: c.signal })
      .then((r) => streamLines(r, (ls) => log.push(...ls)))
      .then(() => { if (!c.signal.aborted && !log.length) fallback('') })
      .catch((e) => { if (!c.signal.aborted) fallback(e.message) })
    return () => c.abort()
  })

  async function runNow(c) {
    busy = c.name
    try {
      await api.runCron(id, c.name)
      toast(`Started ${c.name}`)
      open = null
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }

  const stat = {
    succeeded: ['text-ok', 'check', 'Succeeded'], failed: ['text-bad', 'x', 'Failed'], lost: ['text-bad', 'alert', 'Lost'],
    running: ['text-info', 'rotate', 'Running'], pending: ['text-faint', 'pause', 'Pending'],
  }
  // Cron chains: entries after their upstream entries, indented by depth.
  const onText = { success: 'succeeds', failure: 'fails', always: 'ends' }
  const indent = ['', 'ml-4', 'ml-8', 'ml-12', 'ml-16']
  const ordered = $derived.by(() => {
    if (!entries) return []
    const by = new Map(entries.map((e) => [e.name, e]))
    const depth = new Map()
    const d = (e, seen = new Set()) => {
      if (depth.has(e.name)) return depth.get(e.name)
      if (seen.has(e.name)) return 0
      seen.add(e.name)
      const v = Math.max(0, ...(e.after ?? []).map((a) => (by.has(a.entry) ? d(by.get(a.entry), seen) + 1 : 0)))
      depth.set(e.name, v)
      return v
    }
    const out = []
    const placed = new Set()
    const place = (e) => {
      if (placed.has(e.name)) return
      placed.add(e.name)
      out.push({ c: e, depth: d(e) })
      for (const n of entries.filter((x) => (x.after ?? []).some((a) => a.entry === e.name))) {
        if ((n.after ?? []).every((a) => placed.has(a.entry) || !by.has(a.entry))) place(n)
      }
    }
    entries.filter((e) => !(e.after ?? []).some((a) => by.has(a.entry))).forEach(place)
    entries.forEach(place) // anything left (a cycle in an old record)
    return out
  })
  const when = (t) => new Date(t).toLocaleString('en', { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
</script>

{#if error}<ErrorState {error} retry={load} what="the cron jobs" compact={!!entries} class="mb-4" />{/if}
{#if !entries}
  {#if !error}<Skeleton rows={3} />{/if}
{:else if !entries.length}
  <div class="card flex flex-col items-center gap-3 px-6 py-12 text-center">
    <span class="flex size-11 items-center justify-center rounded-xl border border-line bg-surface-2 text-accent"><Icon name="clock" class="size-5" /></span>
    <p class="text-[14px] font-medium">No cron jobs</p>
    <p class="max-w-md text-[13px] text-muted">Run a command on a schedule with this app's image, variables and databases: cleanups, reports, syncs.</p>
    {#if can.deploy(id)}<a class="btn-outline mt-1" href={href.editApp(id)}><Icon name="plus" class="size-3.5" />Add a cron job</a>{/if}
  </div>
{:else}
  <div class="grid gap-4 lg:grid-cols-[minmax(0,440px)_minmax(0,1fr)]">
    <div class="space-y-4">
      {#each ordered as { c, depth } (c.name)}
        {@const h = hist[c.name]}
        <section class="card overflow-hidden {indent[Math.min(depth, 4)]}" aria-label="Cron job {c.name}">
          <div class="flex items-start gap-3 px-4 py-3.5">
            <span class="mt-0.5 flex size-8 items-center justify-center rounded-lg border border-line bg-surface-2 {c.suspended ? 'text-faint' : 'text-accent'}"><Icon name="clock" /></span>
            <div class="min-w-0 flex-1">
              <p class="flex items-center gap-2 text-[14px] font-semibold">{c.name}
                {#if c.suspended}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[11px] font-semibold text-warn">suspended</span>{/if}</p>
              {#if c.schedule}<p class="mono mt-0.5 truncate text-[12px] text-muted">{c.schedule}{c.time_zone ? ` · ${c.time_zone}` : ' · UTC'}</p>{/if}
              {#if c.after?.length}
                <p class="mt-0.5 flex flex-wrap items-center gap-1 text-[12px] text-muted"><Icon name="branch" class="size-3 text-faint" />{c.schedule ? 'Also runs' : 'Runs'} after
                  {#each c.after as a, k}<span class="mono">{a.entry}</span> {onText[a.on] ?? a.on}{k < c.after.length - 1 ? ',' : ''}{/each}</p>
              {/if}
              <p class="mono truncate text-[12px] text-faint" title={c.command.join(' ')}>$ {c.command.join(' ')}</p>
              {#if c.next}<p class="mt-1 text-[12px] text-muted">Next run {when(c.next)}</p>{/if}
              {#if c.max_duration || c.grace}
                <p class="mt-1 flex flex-wrap gap-1.5 text-[11px]">
                  {#if c.max_duration}<span class="chip" title="A run taking longer raises cron_slow">max {c.max_duration}</span>{/if}
                  {#if c.grace}<span class="chip" title="No run started this long after a scheduled time raises cron_missed">grace {c.grace}</span>{/if}
                </p>
              {/if}
            </div>
            {#if can.deploy(id)}
              <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={c.suspended || busy === c.name} onclick={() => runNow(c)}
                title={c.suspended ? 'Suspended: turn it on in Settings to run it' : 'Start a run now'}><Icon name="play" class="size-3" />{busy === c.name ? 'Starting…' : 'Run now'}</button>
            {/if}
          </div>
          <div class="flex items-center gap-2 border-t border-line px-4 py-2 text-[12px]">
            {#if h}
              <span class="min-w-0 flex-1 truncate text-muted">{h.stats.runs} runs in 30 days · {h.stats.failed} failed{h.stats.slow ? ` · ${h.stats.slow} slow` : ''}{h.stats.avg_seconds ? ` · ${secs(h.stats.avg_seconds)} on average` : ''}</span>
              <div class="flex rounded-lg border border-line p-0.5" role="group" aria-label="Show runs">
                {#each [['', 'All'], ['failed', 'Failed']] as [f, label]}
                  <button type="button" class="rounded-md px-2 py-0.5 {(histFilter[c.name] ?? '') === f ? 'bg-surface-2 text-ink' : 'text-muted'}" aria-pressed={(histFilter[c.name] ?? '') === f} onclick={() => (histFilter[c.name] = f)}>{label}</button>
                {/each}
              </div>
            {:else}
              <span class="min-w-0 flex-1 truncate text-faint">{histErr[c.name] || 'Recent runs'}</span>
            {/if}
            <button type="button" class="btn-ghost h-7 px-2 text-[12px]" aria-expanded={!!h} onclick={() => toggleHistory(c.name)}><Icon name="clock" class="size-3" />{h ? 'Recent only' : 'History'}</button>
          </div>
          <ol class="divide-y divide-line border-t border-line {h ? 'max-h-[420px] overflow-y-auto' : ''}">
            {#each runsOf(c) as r (r.id)}
              {@const s = stat[r.status] ?? ['text-faint', 'pause', r.status]}
              {@const sel = open?.run === r.id}
              <li>
                <button type="button" class="flex w-full items-center gap-3 px-4 py-2.5 text-left {sel ? 'bg-surface-2' : 'hover:bg-surface-2/60'}" aria-pressed={sel} onclick={() => (open = { cron: c.name, run: r.id })}>
                  <span class="flex size-6 items-center justify-center rounded-full border border-line bg-surface {s[0]}"><Icon name={s[1]} class="size-3 {r.status === 'running' ? 'animate-spin' : ''}" /></span>
                  <span class="min-w-0 flex-1">
                    <span class="flex items-center gap-1.5 text-[13px]">{s[2]}{r.error ? ` · ${r.error}` : r.exit_code != null && r.status !== 'failed' ? ` · exit ${r.exit_code}` : ''}
                      {#if slow(c, r)}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[10.5px] font-semibold text-warn" title="Longer than max_duration {c.max_duration}">slow</span>{/if}</span>
                    <span class="block text-[11.5px] text-faint">{h ? when(r.started) : ago(r.started)}{r.finished ? ` · took ${took(r.started, r.finished)}` : ''}</span>
                  </span>
                </button>
                {#if r.after}
                  <button type="button" class="mb-2 ml-13 text-[11.5px] text-accent hover:underline" onclick={() => { open = { cron: r.after.entry, run: r.after.run }; if (!hist[r.after.entry]) loadHistory(r.after.entry) }}
                    title="Open the run of {r.after.entry} that started this one">after {r.after.entry}'s run</button>
                {/if}
              </li>
            {:else}
              <li class="px-4 py-3 text-[12.5px] text-faint">{h ? 'No runs recorded.' : 'No recent runs.'}</li>
            {/each}
          </ol>
        </section>
      {/each}
    </div>
    <div class="card overflow-hidden">
      <div class="border-b border-line px-4 py-2.5 text-[13px] font-medium">{openRun ? `${open.cron} · ${ago(openRun.started)}` : 'Select a run to see its output'}</div>
      <pre class="mono h-[55vh] overflow-auto bg-[#07090d] p-4 text-[12.5px] leading-[1.6] text-[#c9d3df]">{log.join('\n')}</pre>
    </div>
  </div>
{/if}
