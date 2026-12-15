<script>
  // An app's cron jobs: schedule, next run, recent runs with their logs,
  // and "Run now". Nomad keeps finished runs for a few hours.
  import Icon from './Icon.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, took } from '../lib/format.js'

  let { id } = $props()
  let entries = $state(null)
  let error = $state('')
  let open = $state(null) // { cron, run }
  let log = $state([])
  let busy = $state('')

  const load = () => api.cron(id).then((c) => { entries = c; error = '' }).catch((e) => (error = e.message))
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
  const openRun = $derived(entries?.find((e) => e.name === open?.cron)?.runs.find((r) => r.id === open?.run))
  const runKey = $derived(openRun ? `${openRun.id}|${openRun.alloc ?? ''}|${openRun.status === 'running'}` : '')
  $effect(() => {
    if (!runKey) return
    const [run, alloc, running] = runKey.split('|')
    if (!alloc) { log = ['Waiting for the run to start…']; return }
    const c = new AbortController()
    log = []
    api.cronLogs(id, run, alloc, { follow: running === 'true', signal: c.signal })
      .then((r) => streamLines(r, (ls) => log.push(...ls)))
      .then(() => { if (!c.signal.aborted && !log.length) log = ['(no output)'] })
      .catch((e) => { if (!c.signal.aborted) log.push(e.message) })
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
  const when = (t) => new Date(t).toLocaleString('en', { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
</script>

{#if error}
  <div role="alert" class="card border-bad/40 p-4 text-bad">{error}</div>
{:else if !entries}
  <div class="h-40 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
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
      {#each entries as c (c.name)}
        <section class="card overflow-hidden">
          <div class="flex items-start gap-3 px-4 py-3.5">
            <span class="mt-0.5 flex size-8 items-center justify-center rounded-lg border border-line bg-surface-2 {c.suspended ? 'text-faint' : 'text-accent'}"><Icon name="clock" /></span>
            <div class="min-w-0 flex-1">
              <p class="flex items-center gap-2 text-[14px] font-semibold">{c.name}
                {#if c.suspended}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[11px] font-semibold text-warn">suspended</span>{/if}</p>
              <p class="mono mt-0.5 truncate text-[12px] text-muted">{c.schedule}{c.time_zone ? ` · ${c.time_zone}` : ' · UTC'}</p>
              <p class="mono truncate text-[12px] text-faint" title={c.command.join(' ')}>$ {c.command.join(' ')}</p>
              {#if c.next}<p class="mt-1 text-[12px] text-muted">Next run {when(c.next)}</p>{/if}
            </div>
            {#if can.deploy(id)}
              <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={c.suspended || busy === c.name} onclick={() => runNow(c)}
                title={c.suspended ? 'Suspended: turn it on in Settings to run it' : 'Start a run now'}><Icon name="play" class="size-3" />{busy === c.name ? 'Starting…' : 'Run now'}</button>
            {/if}
          </div>
          <ol class="divide-y divide-line border-t border-line">
            {#each c.runs as r (r.id)}
              {@const s = stat[r.status] ?? ['text-faint', 'pause', r.status]}
              {@const sel = open?.run === r.id}
              <li>
                <button type="button" class="flex w-full items-center gap-3 px-4 py-2.5 text-left {sel ? 'bg-surface-2' : 'hover:bg-surface-2/60'}" aria-pressed={sel} onclick={() => (open = { cron: c.name, run: r.id })}>
                  <span class="flex size-6 items-center justify-center rounded-full border border-line bg-surface {s[0]}"><Icon name={s[1]} class="size-3 {r.status === 'running' ? 'animate-spin' : ''}" /></span>
                  <span class="min-w-0 flex-1">
                    <span class="block text-[13px]">{s[2]}{r.error ? ` · ${r.error}` : ''}</span>
                    <span class="block text-[11.5px] text-faint">{ago(r.started)}{r.finished ? ` · took ${took(r.started, r.finished)}` : ''}</span>
                  </span>
                </button>
              </li>
            {:else}
              <li class="px-4 py-3 text-[12.5px] text-faint">No recent runs.</li>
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
