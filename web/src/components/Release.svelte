<script>
  // An app's release command: the state of its latest run (for the image
  // being deployed), its output, and a retry after a failure.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api, streamLines } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, took } from '../lib/format.js'

  let { id } = $props()
  let rel = $state(null)
  let error = $state(null)
  let log = $state([])
  let busy = $state(false)

  const load = () => api.release(id).then((r) => { rel = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 4000)
    return () => clearInterval(t)
  })
  const runKey = $derived(rel?.alloc ? `${rel.alloc}|${rel.status === 'running'}` : '')
  $effect(() => {
    if (!runKey) { log = rel && rel.status !== 'none' ? ['Waiting for the release to start…'] : []; return }
    const [alloc, running] = runKey.split('|')
    const c = new AbortController()
    log = []
    api.releaseLogs(id, alloc, { follow: running === 'true', signal: c.signal })
      .then((r) => streamLines(r, (ls) => log.push(...ls)))
      .then(() => { if (!c.signal.aborted && !log.length) log = ['(no output)'] })
      .catch((e) => { if (!c.signal.aborted) log.push(e.message) })
    return () => c.abort()
  })

  async function retry() {
    busy = true
    try {
      await api.retryRelease(id)
      toast('Release started again')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  const stat = {
    succeeded: ['text-ok', 'check', 'Succeeded'], failed: ['text-bad', 'x', 'Failed'],
    running: ['text-info', 'rotate', 'Running'], none: ['text-faint', 'pause', 'Not run yet'],
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the release command" compact={!!rel} class="mb-4" />{/if}
{#if !rel}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  {@const s = rel.waiting?.length ? ['text-warn', 'clock', 'Waiting for databases'] : stat[rel.status] ?? ['text-faint', 'pause', rel.status]}
  <div class="grid gap-4 lg:grid-cols-[minmax(0,420px)_minmax(0,1fr)]">
    <section class="card space-y-3 p-4">
      <div class="flex items-start gap-3">
        <span class="mt-0.5 flex size-8 items-center justify-center rounded-lg border border-line bg-surface-2 {s[0]}"><Icon name={s[1]} class={rel.status === 'running' ? 'animate-spin' : ''} /></span>
        <div class="min-w-0 flex-1">
          <p class="text-[14px] font-semibold">{s[2]}{rel.attempt > 1 ? ` · attempt ${rel.attempt}` : ''}</p>
          {#if rel.started}<p class="text-[12px] text-faint">{ago(rel.started)}{rel.finished ? ` · took ${took(rel.started, rel.finished)}` : ''}</p>{/if}
          {#if rel.error}<p class="mt-1 text-[12.5px] text-bad">{rel.error}</p>{/if}
        </div>
        {#if can.deploy(id) && rel.pending && rel.status === 'failed' && !rel.waiting?.length}
          <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={busy} onclick={retry}><Icon name="rotate" class="size-3" />{busy ? 'Starting…' : 'Retry'}</button>
        {/if}
      </div>
      <dl class="space-y-1.5 text-[12.5px]">
        <div class="flex gap-3"><dt class="w-24 shrink-0 text-muted">Command</dt><dd class="mono min-w-0 break-all">$ {rel.command.join(' ')}</dd></div>
        {#if rel.image}<div class="flex gap-3"><dt class="w-24 shrink-0 text-muted">Image</dt><dd class="mono min-w-0 break-all">{rel.image}</dd></div>{/if}
        <div class="flex gap-3"><dt class="w-24 shrink-0 text-muted">Released</dt><dd class="mono min-w-0 break-all">{rel.released || '—'}</dd></div>
      </dl>
      <p class="text-[12px] text-muted">
        {#if rel.waiting?.length}Starts when {rel.waiting.join(', ')} {rel.waiting.length > 1 ? 'are' : 'is'} up: a database created together with the app has no address before that.
        {:else if rel.pending && rel.status === 'failed'}The new image is not deployed: the previous version keeps running. Fix the cause and retry, or deploy another image.
        {:else if rel.pending}The new image is deployed when its release succeeds.
        {:else}Runs once for every new image before it is deployed.{/if}
      </p>
    </section>
    <div class="card overflow-hidden">
      <div class="border-b border-line px-4 py-2.5 text-[13px] font-medium">Output</div>
      <pre class="mono h-[55vh] overflow-auto bg-[#07090d] p-4 text-[12.5px] leading-[1.6] text-[#c9d3df]">{log.join('\n')}</pre>
    </div>
  </div>
{/if}
