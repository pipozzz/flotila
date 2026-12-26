<script>
  // One-off runs of an app (flotila run): a command in the app's image with
  // its env and databases, in its own container. A run's output is its log;
  // an interactive run opens a terminal (Shell with run) and is removed when
  // the terminal closes. Finished runs are kept for an hour.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Shell from './Shell.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { watchRun } from '../lib/desktopnotify.svelte.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, took } from '../lib/format.js'

  let { id, hasImage = true } = $props()
  let runs = $state(null)
  let error = $state('')
  let sel = $state('')
  let log = $state([])
  let line = $state('')
  let interactive = $state(false)
  let timeout = $state(3600)
  let busy = $state('')

  const load = () => api.runs(id).then((r) => { runs = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 3000)
    return () => clearInterval(t)
  })
  $effect(() => { if (runs && !runs.some((r) => r.id === sel)) sel = runs.find((r) => !r.interactive)?.id ?? '' })
  const open = $derived(runs?.find((r) => r.id === sel))
  const active = (r) => r.status === 'pending' || r.status === 'running'

  // Output of a non-interactive run; followed while it runs.
  const logKey = $derived(open && !open.interactive ? `${open.job}|${open.alloc ?? ''}|${active(open)}` : '')
  $effect(() => {
    if (!logKey) return
    const [job, alloc, running] = logKey.split('|')
    if (!alloc) { log = ['Waiting for the run to start…']; return }
    const c = new AbortController()
    log = []
    api.runLogs(id, job, { follow: running === 'true', signal: c.signal })
      .then((r) => streamLines(r, (ls) => log.push(...ls)))
      .then(() => { if (!c.signal.aborted && !log.length) log = ['(no output)'] })
      .catch((e) => { if (!c.signal.aborted) log.push(e.message) })
    return () => c.abort()
  })

  // A line with shell syntax runs through sh -c, else it is split on spaces.
  const command = (l) => /[|&;<>$`'"\\*?]/.test(l) ? ['/bin/sh', '-c', l] : l.trim().split(/\s+/)

  async function start(e) {
    e.preventDefault()
    if (!line.trim()) return
    busy = 'start'
    try {
      const r = await api.startRun(id, { command: command(line), interactive, timeout_seconds: Number(timeout) })
      toast(interactive ? 'Run started: open its terminal' : 'Run started')
      if (!interactive) watchRun(id, r.id) // a desktop notification when it ends (#800), if on
      await load()
      sel = r.id
    } catch (err) { toast(err.message, 'bad') } finally { busy = '' }
  }
  async function stop(r) {
    busy = r.id
    try {
      await api.stopRun(id, r.id)
      toast(active(r) ? 'Run stopped' : 'Run removed')
      await load()
    } catch (err) { toast(err.message, 'bad') } finally { busy = '' }
  }

  const stat = {
    succeeded: ['text-ok', 'check', 'Succeeded'], failed: ['text-bad', 'x', 'Failed'], stopped: ['text-faint', 'pause', 'Stopped'],
    running: ['text-info', 'rotate', 'Running'], pending: ['text-warn', 'clock', 'Starting'],
  }
  const timeouts = [[600, '10 minutes'], [3600, '1 hour'], [21600, '6 hours'], [86400, '24 hours']]
</script>

<div class="grid gap-4 lg:grid-cols-[minmax(0,400px)_minmax(0,1fr)]">
  <div class="space-y-4">
    {#if can.deploy(id)}
      <form class="card space-y-3 p-4" onsubmit={start}>
        <div>
          <label for="run-cmd" class="text-[13px] font-medium">Run a command</label>
          <p class="text-[12px] text-muted">In a new container with the app's image, env and databases.</p>
        </div>
        <input id="run-cmd" bind:value={line} placeholder={interactive ? 'bin/rails console' : 'bin/rails db:seed'} autocomplete="off" spellcheck="false"
          class="mono h-9 w-full rounded-lg border border-line bg-surface px-3 text-[13px]" />
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
          <span class="flex items-center gap-2"><Toggle id="run-tty" bind:checked={interactive} label="Interactive" /><label for="run-tty" class="text-[13px]">Interactive</label></span>
          <label class="flex items-center gap-2 text-[13px]">Stop after
            <select bind:value={timeout} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
              {#each timeouts as [v, l] (v)}<option value={v}>{l}</option>{/each}
            </select>
          </label>
        </div>
        {#if interactive}<p class="text-[12px] text-muted">A terminal like <span class="mono">flotila run -i</span>; the image needs <span class="mono">sleep</span> to keep the container up.</p>{/if}
        <button class="btn-primary" disabled={!hasImage || !line.trim() || busy === 'start'}><Icon name="play" class="size-3.5" />{busy === 'start' ? 'Starting…' : 'Run'}</button>
        {#if !hasImage}<p class="text-[12px] text-warn">The app has no image yet: its first build has not finished.</p>{/if}
      </form>
    {/if}

    <section class="card overflow-hidden" aria-labelledby="h-runs">
      <h2 id="h-runs" class="border-b border-line px-4 py-2.5 text-[13px] font-medium">Recent runs</h2>
      {#if error}<ErrorState {error} retry={load} what="the runs" compact class="m-3" />{/if}
      {#if !runs}
        {#if !error}<Skeleton rows={2} h="h-8" class="m-4" />{/if}
      {:else if !runs.length}
        <p class="px-4 py-4 text-[13px] text-muted">No runs in the last hour. From a terminal: <span class="mono">flotila run -a APP -- COMMAND</span>.</p>
      {:else}
        <ul class="divide-y divide-line">
          {#each runs as r (r.id)}
            {@const st = stat[r.status] ?? ['text-faint', 'pause', r.status]}
            <li class="flex items-start gap-2.5 px-4 py-2.5 {r.id === sel ? 'bg-surface-2/60' : ''}">
              <span class="mt-0.5 {st[0]}" title={st[2]}><Icon name={st[1]} class="size-3.5 {r.status === 'running' ? 'animate-spin' : ''}" /></span>
              <button type="button" class="min-w-0 flex-1 text-left" onclick={() => (sel = r.id)} aria-pressed={r.id === sel}>
                <span class="mono block truncate text-[12.5px]" title={r.command.join(' ')}>{r.interactive ? '⌨ ' : ''}{r.command.join(' ')}</span>
                <span class="block text-[11.5px] text-faint">{st[2]}{r.exit_code != null && !r.interactive ? ` (exit ${r.exit_code})` : ''} · {r.user || '—'} · {ago(r.created)}{r.finished && r.started ? ` · took ${took(r.started, r.finished)}` : ''}</span>
              </button>
              {#if can.deploy(id)}
                <button type="button" class="btn-ghost h-7 shrink-0 px-2 text-[12px]" disabled={busy === r.id} onclick={() => stop(r)}
                  aria-label="{active(r) ? 'Stop' : 'Remove'} run {r.id}">{active(r) ? 'Stop' : 'Remove'}</button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  </div>

  {#if open?.interactive}
    {#if open.status === 'running' && can.deploy(id)}
      {#key open.id}<Shell kind="apps" {id} run={open} onended={load} />{/key}
    {:else}
      <div class="card flex h-[60vh] items-center justify-center p-6 text-center text-[13.5px] text-muted">
        {open.status === 'pending' ? 'Starting the container…' : open.error || `The run is ${open.status}.`}
      </div>
    {/if}
  {:else}
    <div class="card overflow-hidden">
      <div class="flex items-center gap-2 border-b border-line px-4 py-2.5 text-[13px] font-medium">Output
        {#if open?.error}<span class="ml-auto truncate text-[12px] font-normal text-bad">{open.error}</span>{/if}
      </div>
      <pre class="mono h-[55vh] overflow-auto bg-[#07090d] p-4 text-[12.5px] leading-[1.6] text-[#c9d3df]">{open ? log.join('\n') : 'Pick a run to see its output.'}</pre>
    </div>
  {/if}
</div>
