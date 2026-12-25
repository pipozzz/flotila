<script>
  // Interactive shell in one running instance: xterm.js over the
  // /api/{kind}/{id}/exec websocket (see internal/server/exec.go).
  //   binary frames = terminal bytes both ways
  //   text frames   = JSON control: up {resize:{cols,rows}}, down {exit} | {error}
  // xterm is loaded on first use, so it never weighs on the rest of the UI.
  // With run (an interactive one-off run) it runs that run's command in
  // its own container instead of a shell in an instance (exec?run=<job>);
  // the server removes the run when the session ends.
  import { tick } from 'svelte'
  import Icon from './Icon.svelte'
  import FileCopy from './FileCopy.svelte'
  import SessionGate from './SessionGate.svelte'
  import { isMock, wsProtocols } from '../lib/api.js'

  let { kind, id, allocs = [], run = null, onended } = $props()
  const running = $derived(run ? [{ id: run.alloc, status: 'running' }] : allocs.filter((a) => a.status === 'running'))
  let alloc = $state('')
  let filesOpen = $state(false)
  // A reason or an approval the project may ask for (SessionGate).
  let ready = $state(false)
  let reason = $state('')
  $effect(() => { if (!running.some((a) => a.id === alloc)) alloc = running[0]?.id ?? '' })
  // The instance's running sidecars (status tasks); "app" is the app's own task.
  let task = $state('app')
  const tasks = $derived(Object.entries(running.find((a) => a.id === alloc)?.tasks ?? {}).filter(([, st]) => st === 'running').map(([n]) => n).sort())
  $effect(() => { if (task !== 'app' && !tasks.includes(task)) task = 'app' })
  const what = $derived(run ? 'command' : 'shell')

  let phase = $state('idle') // idle | loading | connecting | open | closed
  let note = $state('')
  let box = $state()
  let term, ws, ro, fit

  const dim = (s) => `\x1b[2m${s}\x1b[0m`

  async function open() {
    if (!alloc || !ready || phase === 'loading' || phase === 'connecting' || phase === 'open') return
    phase = 'loading'
    let Terminal, FitAddon
    try {
      ;[{ Terminal }, { FitAddon }] = await Promise.all([
        import('@xterm/xterm'), import('@xterm/addon-fit'), import('@xterm/xterm/css/xterm.css'),
      ])
    } catch (e) { phase = 'idle'; note = 'Could not load the terminal.'; return }

    dispose()
    term = new Terminal({
      cursorBlink: true, fontSize: 13, lineHeight: 1.25, scrollback: 5000,
      fontFamily: '"Geist Mono Variable", ui-monospace, SFMono-Regular, Menlo, monospace',
      theme: {
        background: '#07090d', foreground: '#c9d3df', cursor: '#2dd4bf', cursorAccent: '#07090d',
        selectionBackground: '#2dd4bf44', black: '#0b0f14', brightBlack: '#5b6675',
        green: '#34d399', brightGreen: '#6ee7b7', cyan: '#2dd4bf', brightCyan: '#5eead4',
        blue: '#60a5fa', brightBlue: '#93c5fd', yellow: '#fbbf24', red: '#f87171',
      },
    })
    fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box)

    const target = alloc
    phase = 'connecting'
    note = ''
    await tick() // the box is visible from now on, so it can take focus
    try { fit.fit() } catch {}
    term.focus()
    const q = run ? `run=${encodeURIComponent(run.job)}` : `alloc=${encodeURIComponent(target)}${task !== 'app' ? `&task=${encodeURIComponent(task)}` : ''}`
    const url = `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/${kind}/${encodeURIComponent(id)}/exec?${q}`
    ws = isMock ? (await import('../lib/mock.js')).mockSocket(url) : new WebSocket(url, wsProtocols(reason.trim()))
    ws.binaryType = 'arraybuffer'
    const sock = ws
    const enc = new TextEncoder()
    const resize = () => {
      try { fit.fit() } catch {}
      if (sock.readyState === 1 && term) sock.send(JSON.stringify({ resize: { cols: term.cols, rows: term.rows } }))
    }
    sock.onopen = () => { phase = 'open'; resize(); term?.writeln(dim(run ? `$ ${run.command.join(' ')}` : `connected to ${target}`)) }
    sock.onmessage = (ev) => {
      if (typeof ev.data !== 'string') { term?.write(new Uint8Array(ev.data)); return }
      const m = JSON.parse(ev.data)
      if ('exit' in m) term?.writeln(`\r\n${dim(`[${what} exited with code ${m.exit}]`)}`)
      if (m.error) term?.writeln(`\r\n\x1b[31m${m.error}\x1b[0m`)
      if (m.recording) term?.writeln(dim('[this session is recorded: input and output]'))
    }
    sock.onclose = (ev) => {
      if (sock !== ws) return
      phase = 'closed'
      if (run) onended?.()
      term?.writeln(`\r\n${dim(`[disconnected${ev.code === 1006 ? ': connection refused or lost' : ''}]`)}`)
    }
    term.onData((d) => { if (sock.readyState === 1) sock.send(enc.encode(d)) })
    ro = new ResizeObserver(resize)
    ro.observe(box)
  }

  function dispose() {
    const s = ws
    ws = null
    try { s?.close() } catch {}
    ro?.disconnect(); ro = null
    term?.dispose(); term = null
  }
  function close() { dispose(); phase = 'idle' }
  $effect(() => () => dispose())

  const live = $derived(phase === 'connecting' || phase === 'open')
  const dot = $derived({ open: 'bg-ok', connecting: 'bg-warn animate-pulse', loading: 'bg-warn animate-pulse', closed: 'bg-faint', idle: 'bg-faint' }[phase])
  const label = $derived({ open: 'connected', connecting: 'connecting…', loading: 'loading…', closed: 'disconnected', idle: 'not connected' }[phase])
</script>

<SessionGate {kind} {id} what={run ? 'this terminal' : 'a shell'} bind:ready bind:reason />
<div class="card overflow-hidden">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
    {#if run}
      <span class="mono min-w-0 truncate text-[12.5px]" title={run.command.join(' ')}>$ {run.command.join(' ')}</span>
    {:else}
      <label class="sr-only" for="sh-alloc">Instance</label>
      <select id="sh-alloc" bind:value={alloc} disabled={live} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px] disabled:opacity-60">
        {#each running as a (a.id)}<option value={a.id}>{a.service ? `${a.service} · ` : ''}{a.id} · {a.node}</option>{/each}
        {#if !running.length}<option value="">no running instance</option>{/if}
      </select>
      {#if tasks.length}
        <label class="sr-only" for="sh-task">Task</label>
        <select id="sh-task" bind:value={task} disabled={live} class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px] disabled:opacity-60" title="The app's own task or one of the service's sidecars">
          <option value="app">app</option>
          {#each tasks as t (t)}<option value={t}>{t} (sidecar)</option>{/each}
        </select>
      {/if}
    {/if}
    <span class="flex items-center gap-1.5 text-[12px] text-muted"><span class="size-1.5 rounded-full {dot}"></span>{label}</span>
    <div class="ml-auto flex items-center gap-1">
      {#if !run}
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (filesOpen = true)} disabled={!alloc} title="Download or upload files of this instance"><Icon name="download" class="size-3.5" />Files</button>
      {/if}
      {#if live}
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={close}><Icon name="x" class="size-3.5" />Close</button>
      {:else if phase === 'closed' && !run}
        <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={close}>Clear</button>
        <button type="button" class="btn-primary h-8 text-[12.5px]" onclick={() => { dispose(); phase = 'idle'; open() }} disabled={!alloc || !ready}><Icon name="rotate" class="size-3.5" />Reconnect</button>
      {/if}
    </div>
  </div>

  <div class="relative h-[60vh] min-h-72 bg-[#07090d]">
    <div bind:this={box} class="absolute inset-0 p-3 {phase === 'idle' || phase === 'loading' ? 'invisible' : ''}"></div>
    {#if phase === 'idle' || phase === 'loading'}
      <div class="absolute inset-0 flex flex-col items-center justify-center gap-3 px-6 text-center">
        <span class="flex size-11 items-center justify-center rounded-xl border border-white/10 bg-white/5 text-[#5eead4]"><Icon name="terminal" class="size-5" /></span>
        {#if run}
          <p class="text-[15px] font-medium text-[#e6edf3]">Interactive run</p>
          <p class="max-w-md text-[13px] leading-relaxed text-[#8b96a5]">Runs the command with a terminal in its own container, with the app's env and databases. The run is removed when you close the terminal or the command exits.</p>
        {:else}
          <p class="text-[15px] font-medium text-[#e6edf3]">Shell inside the running container</p>
          <p class="max-w-md text-[13px] leading-relaxed text-[#8b96a5]">Opens bash (or sh) as the image's user. Everything you type runs for real, and the session is recorded in the audit log.</p>
        {/if}
        <button type="button" class="btn-primary mt-1" onclick={open} disabled={!alloc || !ready || phase === 'loading'}>
          <Icon name="terminal" class="size-3.5" />{phase === 'loading' ? 'Loading…' : run ? 'Open terminal' : 'Open shell'}
        </button>
        {#if !running.length && !run}<p class="text-[12px] text-[#8b96a5]">No running instance to connect to.</p>{/if}
        {#if note}<p class="text-[12px] text-[#f87171]">{note}</p>{/if}
      </div>
    {/if}
  </div>
</div>

{#if !run && alloc}<FileCopy {kind} {id} {alloc} {task} bind:open={filesOpen} />{/if}
