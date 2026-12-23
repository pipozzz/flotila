<script>
  // Streaming log viewer: follow/pause, filter, wrap, level highlighting.
  // Keeps the newest 4000 lines; sticks to the bottom unless you scroll up.
  import Icon from './Icon.svelte'
  import { api, streamLines } from '../lib/api.js'

  let { kind, id, allocs = [] } = $props()
  const running = $derived(allocs.filter((a) => a.status === 'running'))
  let alloc = $state('')
  // Pick the first instance, and move on when the chosen one goes away (redeploy).
  $effect(() => {
    if (alloc === '*' ? running.length < 2 : !running.some((a) => a.id === alloc)) alloc = running[0]?.id ?? ''
  })
  // The task: the app's own, or a sidecar, init or post_stop task of the
  // instance's service (the status' tasks).
  let task = $state('app')
  const tasks = $derived([...new Set((alloc === '*' ? running : running.filter((a) => a.id === alloc)).flatMap((a) => Object.keys(a.tasks ?? {})))].sort())
  $effect(() => { if (task !== 'app' && !tasks.includes(task)) task = 'app' })

  let lines = $state([])
  let follow = $state(true)
  let wrap = $state(false)
  let filter = $state('')
  let state = $state('idle') // idle | streaming | ended | error
  let box = $state()
  let stick = true
  let ctl

  let errMsg = $state('')
  // "*" streams every running instance at once, each line prefixed with its id.
  const targets = $derived(alloc === '*' ? running.filter((a) => task === 'app' || a.tasks?.[task]).map((a) => a.id).join(',') : alloc)
  $effect(() => {
    const ids = targets ? targets.split(',') : [], f = follow, t = task
    if (!ids.length) return
    ctl?.abort()
    ctl = new AbortController()
    const c = ctl
    lines = []
    state = 'streaming'; errMsg = ''
    const many = ids.length > 1
    Promise.all(ids.map((a) => api.logs(kind, id, a, { follow: f, signal: c.signal, task: t })
      .then((res) => streamLines(res, (ls) => {
        lines.push(...(many ? ls.map((l) => `[${a.slice(0, 8)}] ${l}`) : ls))
        if (lines.length > 4000) lines.splice(0, lines.length - 4000)
      }))))
      .then(() => { if (!c.signal.aborted) state = 'ended' })
      .catch((e) => { if (!c.signal.aborted) { state = 'error'; errMsg = e.message } })
    return () => c.abort()
  })

  const shown = $derived.by(() => {
    const q = filter.trim().toLowerCase()
    return q ? lines.filter((l) => l.toLowerCase().includes(q)) : lines
  })
  $effect(() => {
    shown.length
    if (stick && box) queueMicrotask(() => (box.scrollTop = box.scrollHeight))
  })
  const level = (l) => /\b(error|fatal|panic|exception)\b/i.test(l) ? 'bad' : /\bwarn(ing)?\b/i.test(l) ? 'warn' : ''

  async function copy() {
    try { await navigator.clipboard.writeText(shown.join('\n')) } catch {}
  }
</script>

<div class="card overflow-hidden">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
    <label class="sr-only" for="lg-alloc">Instance</label>
    <select id="lg-alloc" bind:value={alloc} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]">
      {#if running.length > 1}<option value="*">All instances</option>{/if}
      {#each running as a (a.id)}<option value={a.id}>{a.service} · {a.id} · {a.node}</option>{/each}
      {#if !running.length}<option value="">no running instance</option>{/if}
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
    <button type="button" class="btn-ghost" aria-pressed={wrap} onclick={() => (wrap = !wrap)}>Wrap</button>
    <button type="button" class="btn-ghost" onclick={() => (lines = [])}>Clear</button>
    <button type="button" class="btn-ghost" onclick={copy} aria-label="Copy logs"><Icon name="copy" class="size-3.5" /></button>
  </div>
  <!-- Scrollable region must be keyboard-focusable (WCAG 2.1.1). -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div bind:this={box} onscroll={(e) => { const b = e.currentTarget; stick = b.scrollHeight - b.scrollTop - b.clientHeight < 24 }}
    class="mono h-[60vh] min-h-[320px] overflow-auto bg-[#07090d] px-0 py-2 text-[12.5px] leading-[1.6] text-[#c9d3df]" role="log" aria-live="off" tabindex="0" aria-label="Logs">
    {#each shown as l, i}
      {@const lv = level(l)}
      <div class="flex gap-3 px-3 hover:bg-white/[.03] {lv === 'bad' ? 'bg-[#fb7185]/[.07] text-[#fda4af]' : lv === 'warn' ? 'text-[#fcd34d]' : ''}">
        <span class="w-10 shrink-0 select-none text-right text-[#7c8798]">{i + 1}</span>
        <span class={wrap ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'}>{l}</span>
      </div>
    {:else}
      <p class="px-4 py-6 text-[#848fa0]">{state === 'streaming' ? 'Waiting for logs…' : state === 'error' ? `Could not load logs${errMsg ? `: ${errMsg}` : '.'}` : filter ? 'No line matches the filter.' : 'No output from this instance yet.'}</p>
    {/each}
  </div>
  <div class="flex items-center gap-2 border-t border-line px-3 py-1.5 text-[11.5px] text-faint">
    {#if state === 'streaming' && follow}<span class="relative flex size-1.5"><span class="animate-ping-soft absolute inset-0 rounded-full bg-ok"></span><span class="relative size-1.5 rounded-full bg-ok"></span></span>live{:else}{state === 'error' ? 'error' : 'paused'}{/if}
    <span class="ml-auto tabular-nums">{shown.length} lines</span>
  </div>
</div>
