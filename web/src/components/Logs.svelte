<script>
  // Streaming log viewer: follow/pause, filter, wrap, level filter. Lines
  // are parsed in the browser (JSON, logfmt, text: lib/logline.js) and
  // drawn by LogLine. Keeps the newest 4000 lines; sticks to the bottom
  // unless you scroll up.
  import Icon from './Icon.svelte'
  import LogLine from './LogLine.svelte'
  import LogViewOptions from './LogViewOptions.svelte'
  import { instanceHealth } from '../lib/format.js'
  import { api, streamLines } from '../lib/api.js'
  import { parseLine, inherit, atLeast, matches, loadView } from '../lib/logline.js'

  let { kind, id, allocs = [] } = $props()
  const running = $derived(allocs.filter((a) => a.status === 'running'))
  // What crashed can be read too: the newest failed instances (the API lists
  // the newest first), or without any running one whatever stopped last.
  const ended = $derived((running.length ? allocs.filter((a) => a.status === 'failed') : allocs.filter((a) => a.status !== 'running')).slice(0, 5))
  const choices = $derived([...running, ...ended])
  let alloc = $state('')
  // Pick the first instance, and move on when the chosen one goes away (redeploy).
  $effect(() => {
    if (alloc === '*' ? running.length < 2 : !choices.some((a) => a.id === alloc)) alloc = choices[0]?.id ?? ''
  })
  // The task: the app's own, or a sidecar, init or post_stop task of the
  // instance's service (the status' tasks).
  let task = $state('app')
  const tasks = $derived([...new Set((alloc === '*' ? running : choices.filter((a) => a.id === alloc)).flatMap((a) => Object.keys(a.tasks ?? {})))].sort())
  $effect(() => { if (task !== 'app' && !tasks.includes(task)) task = 'app' })

  let lines = $state.raw([]) // parsed lines (not deep state: thousands of objects)
  let seq = 0
  let follow = $state(true)
  const view = loadView()
  let wrap = $state(view.wrap)
  let timeMode = $state(view.time)
  let minLevel = $state('')
  let filter = $state('')
  let state = $state('idle') // idle | streaming | ended | error
  let box = $state()
  let stick = true
  let ctl

  let errMsg = $state('')
  // "*" streams every running instance at once, each line prefixed with its id.
  const targets = $derived(alloc === '*' ? running.filter((a) => task === 'app' || a.tasks?.[task]).map((a) => a.id).join(',') : alloc)
  // An instance that ended writes nothing more. (A derived value: the
  // stream starts again only when it changes, not at every poll.)
  const live = $derived(alloc === '*' || running.some((a) => a.id === alloc))
  $effect(() => {
    const ids = targets ? targets.split(',') : [], f = follow && live, t = task
    if (!ids.length) return
    ctl?.abort()
    ctl = new AbortController()
    const c = ctl
    lines = []
    state = 'streaming'; errMsg = ''
    const many = ids.length > 1
    Promise.all(ids.map((a) => api.logs(kind, id, a, { follow: f, signal: c.signal, task: t })
      .then((res) => streamLines(res, (ls) => {
        const add = ls.map((l) => { const p = parseLine(l); p.seq = ++seq; if (many) p.alloc = a.slice(0, 8); return p })
        inherit([lines.at(-1) ?? { level: '' }, ...add])
        lines = lines.length + add.length > 4000 ? [...lines, ...add].slice(-4000) : [...lines, ...add]
      }))))
      .then(() => { if (!c.signal.aborted) state = 'ended' })
      .catch((e) => { if (!c.signal.aborted) { state = 'error'; errMsg = e.message } })
    return () => c.abort()
  })

  const shown = $derived.by(() => {
    const q = filter.trim().toLowerCase()
    return q || minLevel ? lines.filter((l) => matches(l, q) && atLeast(l.level, minLevel)) : lines
  })
  $effect(() => {
    shown.length
    if (stick && box) queueMicrotask(() => (box.scrollTop = box.scrollHeight))
  })
  const hasTime = $derived(lines.some((l) => l.time))
  // Relative times move on while the tab is open.
  let now = $state(Date.now())
  $effect(() => {
    lines.length
    now = Date.now()
    if (timeMode !== 'relative') return
    const t = setInterval(() => (now = Date.now()), 15000)
    return () => clearInterval(t)
  })
  async function copy() {
    try { await navigator.clipboard.writeText(shown.map((l) => (l.alloc ? `[${l.alloc}] ` : '') + l.raw).join('\n')) } catch {}
  }
</script>

<div class="card overflow-hidden">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
    <label class="sr-only" for="lg-alloc">Instance</label>
    <select id="lg-alloc" bind:value={alloc} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
      {#if running.length > 1}<option value="*">All instances</option>{/if}
      {#each running as a (a.id)}<option value={a.id}>{a.service} · {a.id} · {a.node}</option>{/each}
      {#each ended as a (a.id)}<option value={a.id}>{a.service} · {a.id} · {a.node} · {instanceHealth(a)}</option>{/each}
      {#if !choices.length}<option value="">no instance</option>{/if}
    </select>
    {#if tasks.length}
      <label class="sr-only" for="lg-task">Task</label>
      <select id="lg-task" bind:value={task} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]" title="The app's own task, or a sidecar, init or post_stop task of the service">
        <option value="app">app</option>
        {#each tasks as t (t)}<option value={t}>{t}</option>{/each}
      </select>
    {/if}
    <div class="relative min-w-[160px] flex-1">
      <span class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint"><Icon name="search" class="size-3.5" /></span>
      <input bind:value={filter} placeholder="Filter lines…" aria-label="Filter lines" class="h-8 w-full rounded-lg border border-line bg-surface pl-8 pr-2 text-[13px] focus:border-accent focus:outline-none" />
    </div>
    <button type="button" class="btn-outline" aria-pressed={follow} onclick={() => (follow = !follow)}>
      <Icon name={follow ? 'pause' : 'play'} class="size-3.5" />{follow ? 'Pause' : 'Follow'}
    </button>
    <LogViewOptions bind:level={minLevel} bind:wrap bind:time={timeMode} idp="lg" dense showTime={hasTime} />
    <button type="button" class="btn-ghost" onclick={() => (lines = [])}>Clear</button>
    <button type="button" class="btn-ghost" onclick={copy} aria-label="Copy logs"><Icon name="copy" class="size-3.5" /></button>
  </div>
  <!-- Scrollable region must be keyboard-focusable (WCAG 2.1.1). -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div bind:this={box} onscroll={(e) => { const b = e.currentTarget; stick = b.scrollHeight - b.scrollTop - b.clientHeight < 24 }}
    class="mono h-[60vh] min-h-[320px] overflow-auto bg-[#07090d] px-0 py-2 text-[12.5px] leading-[1.6] text-[#c9d3df]" role="log" aria-live="off" tabindex="0" aria-label="Logs">
    {#each shown as l, i (l.seq)}
      <LogLine line={l} num={i + 1} {wrap} {timeMode} {now} timeCol={hasTime} theme="term">
        {#snippet meta()}{#if l.alloc}<span class="shrink-0 text-[#8b96a8]" title="Instance">[{l.alloc}]</span>{/if}{/snippet}
      </LogLine>
    {:else}
      <p class="px-4 py-6 text-[#848fa0]">{state === 'streaming' ? 'Waiting for logs…' : state === 'error' ? `Could not load logs${errMsg ? `: ${errMsg}` : '.'}` : filter || minLevel ? 'No line matches the filter.' : live ? 'No output from this instance yet.' : alloc ? 'This instance wrote nothing.' : 'No instance to read from.'}</p>
    {/each}
  </div>
  <div class="flex items-center gap-2 border-t border-line px-3 py-1.5 text-[11.5px] text-faint">
    {#if state === 'streaming' && follow && live}<span class="relative flex size-1.5"><span class="animate-ping-soft absolute inset-0 rounded-full bg-ok"></span><span class="relative size-1.5 rounded-full bg-ok"></span></span>live{:else}{state === 'error' ? 'error' : 'paused'}{/if}
    <span class="ml-auto tabular-nums">{shown.length} lines</span>
  </div>
</div>
