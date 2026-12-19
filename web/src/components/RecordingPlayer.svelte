<script>
  // Plays an asciicast v2 recording of a terminal session in xterm.js:
  // play/pause, speed, idle time capped at 2 s, a progress bar to seek
  // (replayed from the start), and typed input shown on demand.
  import { onDestroy } from 'svelte'
  import Icon from './Icon.svelte'

  let { cast } = $props() // the .cast text
  let box = $state()
  let term = null
  let playing = $state(false)
  let speed = $state(1)
  let pos = $state(0) // seconds into the (idle-capped) timeline
  let showInput = $state(false)
  let error = $state('')

  const parsed = $derived.by(() => {
    const lines = (cast ?? '').split('\n').filter(Boolean)
    if (!lines.length) return null
    try {
      const header = JSON.parse(lines[0])
      let last = 0, t = 0
      const events = []
      for (const l of lines.slice(1)) {
        const [at, kind, data] = JSON.parse(l)
        t += Math.min(at - last, 2) // idle capped
        last = at
        events.push({ t, kind, data })
      }
      return { header, events, duration: t }
    } catch (e) { error = `Not a recording: ${e.message}`; return null }
  })

  let next = 0, timer = null, startedAt = 0, startPos = 0
  function render(upto) {
    term.reset()
    next = 0
    feed(upto)
  }
  function feed(upto) {
    const ev = parsed.events
    while (next < ev.length && ev[next].t <= upto) {
      const e = ev[next++]
      if (e.kind === 'o') term.write(e.data)
      else if (e.kind === 'r') { const [c, r] = e.data.split('x').map(Number); if (c && r) term.resize(c, r) }
      else if (e.kind === 'i' && showInput) term.write(`\x1b[2;33m${e.data.replace(/\r/g, '⏎')}\x1b[0m`)
    }
  }
  function tickFn() {
    pos = Math.min(parsed.duration, startPos + ((performance.now() - startedAt) / 1000) * speed)
    feed(pos)
    if (pos >= parsed.duration) { playing = false; return }
    timer = requestAnimationFrame(tickFn)
  }
  function play() {
    if (!term || !parsed) return
    if (pos >= parsed.duration) { pos = 0; render(0) }
    playing = true; startedAt = performance.now(); startPos = pos
    timer = requestAnimationFrame(tickFn)
  }
  function pause() { playing = false; cancelAnimationFrame(timer) }
  function seek(e) {
    const r = e.currentTarget.getBoundingClientRect()
    const was = playing
    pause()
    pos = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)) * parsed.duration
    render(pos)
    if (was) play()
  }
  $effect(() => { speed; if (playing) { pause(); play() } })
  $effect(() => { showInput; if (term && parsed) { const was = playing; pause(); render(pos); if (was) play() } })

  $effect(() => {
    if (!box || !parsed || term) return
    Promise.all([import('@xterm/xterm'), import('@xterm/xterm/css/xterm.css')]).then(([{ Terminal }]) => {
      term = new Terminal({ cols: parsed.header.width || 80, rows: parsed.header.height || 24, fontSize: 13, lineHeight: 1.2, disableStdin: true, convertEol: false,
        fontFamily: '"Geist Mono Variable", ui-monospace, SFMono-Regular, Menlo, monospace',
        theme: { background: '#07090d', foreground: '#c9d3df', cursor: '#2dd4bf' } })
      term.open(box)
      play()
    }).catch(() => (error = 'Could not load the terminal.'))
  })
  onDestroy(() => { pause(); term?.dispose() })
  const fmt = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`
</script>

{#if error}<p role="alert" class="text-[13px] text-bad">{error}</p>{/if}
{#if parsed}
  <div class="overflow-x-auto rounded-lg bg-[#07090d] p-2"><div bind:this={box}></div></div>
  <div class="mt-3 flex flex-wrap items-center gap-3 text-[12.5px]">
    <button type="button" class="btn-ghost h-8 border border-line" onclick={() => (playing ? pause() : play())} aria-label={playing ? 'Pause' : 'Play'}>
      <Icon name={playing ? 'pause' : 'play'} class="size-3.5" />{playing ? 'Pause' : 'Play'}
    </button>
    <button type="button" class="relative h-2 min-w-40 flex-1 cursor-pointer rounded-full bg-surface-2" onclick={seek} aria-label="Seek">
      <span class="absolute inset-y-0 left-0 rounded-full bg-accent" style="width: {parsed.duration ? (pos / parsed.duration) * 100 : 0}%"></span>
    </button>
    <span class="tabular-nums text-muted">{fmt(pos)} / {fmt(parsed.duration)}</span>
    <label class="sr-only" for="rp-speed">Speed</label>
    <select id="rp-speed" class="h-8 rounded-lg border border-line bg-surface px-2" bind:value={speed}>
      {#each [0.5, 1, 2, 4, 8] as v (v)}<option value={v}>{v}×</option>{/each}
    </select>
    <label class="flex items-center gap-1.5"><input type="checkbox" class="size-4" bind:checked={showInput} /> Show typed input</label>
  </div>
  <p class="mt-2 text-[11.5px] text-faint">{parsed.header.title} · started {new Date(parsed.header.timestamp * 1000).toLocaleString()} · pauses over 2 s are shortened</p>
{/if}
