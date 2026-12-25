<script>
  // One rollout: batches and targets, live while running; pause, resume, abort.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import { untrack } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import Announce from '../components/Announce.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, took, splitId } from '../lib/format.js'
  import { rolloutStatus, targetStatus, patchSummary, selectorParts, batches, done, active } from '../lib/rollouts.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id: idProp } = $props()
  const id = untrack(() => idProp)
  let r = $state(null)
  let error = $state(null)
  let busy = $state('')
  let abortOpen = $state(false)

  async function load() {
    try { r = await api.rollout(id); error = null } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden && active(r)) load() }, 2000)
    return () => clearInterval(t)
  })

  async function act(a) {
    busy = a
    try { r = await api.rolloutAction(id, a); toast({ pause: 'Rollout paused', resume: 'Rollout resumed', abort: 'Rollout aborted' }[a]); abortOpen = false }
    catch (e) { toast(e.message, 'bad') }
    finally { busy = '' }
  }

  const st = $derived(rolloutStatus[r?.status] ?? rolloutStatus.aborted)
  const groups = $derived(batches(r?.targets))
  const ok = $derived(r?.targets.filter((t) => ['healthy', 'unchanged'].includes(t.status)).length ?? 0)
  const left = $derived(r?.targets.filter((t) => !done(t)).length ?? 0)
  const curBatch = $derived(groups.find((g) => g.targets.some((t) => !done(t)))?.n)
  const batchState = (g) => g.targets.some((t) => t.status === 'failed') ? 'failed'
    : g.targets.every(done) ? 'done' : g.targets.some((t) => t.status !== 'pending') ? 'active' : 'waiting'
  const fmtTime = (t) => (t ? new Date(t).toLocaleTimeString('en', { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : '')
</script>

<div class="mx-auto max-w-5xl">
  <Announce text={r ? `Rollout ${st.label.toLowerCase()}: ${ok} of ${r.targets.length} apps done.` : ''} />
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.rollouts()} class="hover:text-ink">Rollouts</a><Icon name="chevron" class="size-3 text-faint" />
    <span class="mono text-ink">{id}</span>
  </nav>

  {#if error && r}<ErrorState error={error} retry={load} what="the rollout" compact class="mt-4" />{/if}
  {#if error?.status === 404 && !r}
    <EmptyState icon="search" title="No rollout {id}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.rollouts()}>Rollouts</a>{/snippet}</EmptyState>
  {:else if error && !r}
    <ErrorState {error} retry={load} what="the rollout" class="mt-6" />
  {:else if !r}
    <Skeleton rows={4} class="mt-6" />
  {:else}
    <div class="mt-3 flex flex-wrap items-start gap-4">
      <div class="min-w-0 flex-1">
        <div class="flex flex-wrap items-center gap-3">
          <h1 class="mono text-[22px] font-semibold tracking-tight">{patchSummary(r.patch).join(' · ') || 'Rollout'}</h1>
          <span class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[12px] font-medium {st.tone}"><span class="size-1.5 rounded-full {st.dot}"></span>{st.label}</span>
        </div>
        <p class="mt-1.5 text-[13px] text-muted">Started by {r.created_by} {ago(r.created)} · {ok} of {r.targets.length} apps done{left && active(r) ? ` · ${left} to go` : ''}</p>
      </div>
      {#if can.deployAny() && active(r)}
        <div class="flex gap-2">
          {#if r.status === 'running'}
            <button type="button" class="btn-outline" disabled={!!busy} onclick={() => act('pause')}><Icon name="pause" class="size-3.5" />{busy === 'pause' ? 'Pausing…' : 'Pause'}</button>
          {:else}
            <button type="button" class="btn-primary" disabled={!!busy} onclick={() => act('resume')}><Icon name="play" class="size-3.5" />{busy === 'resume' ? 'Resuming…' : 'Resume'}</button>
          {/if}
          <button type="button" class="btn-danger" disabled={!!busy} onclick={() => (abortOpen = true)}><Icon name="x" class="size-3.5" />Abort</button>
        </div>
      {/if}
    </div>

    {#if r.message}
      <div role={r.status === 'failed' ? 'alert' : 'status'} class="mt-5 flex items-start gap-3 rounded-xl border px-4 py-3 text-[13.5px] {r.status === 'failed' ? 'border-bad/30 bg-bad/10 text-bad' : 'border-line bg-surface-2 text-muted'}">
        <Icon name={r.status === 'failed' ? 'alert' : r.status === 'paused' ? 'pause' : 'rotate'} class="mt-0.5 size-4 shrink-0" />
        <span>{r.message}{#if r.status === 'failed'}<span class="block text-[12.5px] opacity-80">Nomad put the failed app's instances back and flotila restored the values the change touched, so its config matches what runs. Apps after it were not touched.</span>{/if}</span>
      </div>
    {/if}

    <div class="mt-6 grid gap-6 lg:grid-cols-[minmax(0,1fr)_17rem]">
      <!-- Batches -->
      <ol class="space-y-4">
        {#each groups as g (g.n)}
          {@const bs = batchState(g)}
          <li class="card overflow-hidden {g.n === curBatch && active(r) ? 'ring-1 ring-accent/40' : ''}">
            <div class="flex items-center gap-3 border-b border-line px-5 py-3">
              <span class="flex size-7 items-center justify-center rounded-full text-[12px] font-semibold
                {bs === 'done' ? 'bg-ok/15 text-ok' : bs === 'failed' ? 'bg-bad/15 text-bad' : bs === 'active' ? 'bg-info/15 text-info' : 'bg-surface-3 text-muted'}">
                {#if bs === 'done'}<Icon name="check" class="size-3.5" />{:else if bs === 'failed'}<Icon name="x" class="size-3.5" />{:else}{g.n}{/if}
              </span>
              <h2 class="text-[14px] font-semibold">Batch {g.n}{#if g.canary}<span class="ml-2 rounded-md bg-accent/10 px-1.5 py-0.5 text-[11px] font-medium text-accent">canary</span>{/if}</h2>
              <span class="ml-auto text-[12px] text-faint">{g.targets.length} {g.targets.length === 1 ? 'app' : 'apps'}</span>
            </div>
            <ul class="divide-y divide-line">
              {#each g.targets as t (t.id)}
                {@const ts = targetStatus[t.status] ?? targetStatus.pending}
                {@const ids = splitId(t.id)}
                <li class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1 px-5 py-3">
                  <div class="min-w-0">
                    <a href={href.app(t.id)} class="text-[13.5px] font-medium hover:text-accent">{ids.name}</a>
                    <span class="ml-1.5 text-[12px] text-faint">{ids.project} / <span class={ids.environment === 'production' ? 'text-warn' : ''}>{ids.environment}</span></span>
                    {#if t.error && t.status !== 'failed' && /^superseded/.test(t.error)}
                      <p class="mt-0.5 text-[12px] text-muted" title={t.error}>Deployed again since this rollout ({t.error}).</p>
                    {:else if t.error}<p class="mt-0.5 text-[12px] {t.status === 'failed' ? 'text-bad' : 'text-muted'}">{t.error}</p>{/if}
                    {#if t.status === 'deploying' && t.started && active(r)}<p class="mt-0.5 text-[12px] text-faint">Waiting for a healthy deployment for {took(t.started)}; Nomad gives up after 10 min.</p>{/if}
                    {#if ['backing_up', 'deploying'].includes(t.status) && !active(r)}<p class="mt-0.5 text-[12px] text-faint">The rollout ended before this app finished; its deployment carries on in Nomad. Check the app.</p>{/if}
                  </div>
                  <div class="flex items-center gap-3 text-right">
                    {#if t.started && (t.finished || active(r))}<span class="mono hidden text-[11.5px] text-faint sm:inline" title="Started {fmtTime(t.started)}{t.finished ? `, finished ${fmtTime(t.finished)}` : ''}">{took(t.started, t.finished)}</span>{/if}
                    <span class="inline-flex min-w-24 items-center justify-end gap-1.5 text-[12.5px] font-medium {ts.tone}">
                      {#if ['backing_up', 'deploying'].includes(t.status) && active(r)}<span class="size-3 animate-spin rounded-full border-[1.5px] border-current border-t-transparent"></span>
                      {:else if ts.icon}<Icon name={ts.icon} class="size-3.5" />{/if}
                      {['backing_up', 'deploying'].includes(t.status) && !active(r) ? `${ts.label} when stopped` : t.status === 'pending' && !active(r) ? 'Not reached' : ts.label}
                    </span>
                  </div>
                </li>
              {/each}
            </ul>
          </li>
        {/each}
      </ol>

      <!-- Settings -->
      <aside class="space-y-4">
        <div class="card p-5">
          <h2 class="label">Change</h2>
          {#if r.reason}<p class="mt-2 text-[13px]">Redeploy: {r.reason}.</p>{/if}
          <pre class="mono mt-2 whitespace-pre-wrap break-all rounded-lg bg-surface-2 p-3 text-[12px] leading-relaxed">{JSON.stringify(r.patch, null, 2)}</pre>
          {#if r.patch?.env}<p class="mt-2 text-[11.5px] text-faint">Variable values are not shown.</p>{/if}
        </div>
        <div class="card p-5">
          <h2 class="label">Apps</h2>
          <div class="mt-2 flex flex-wrap gap-1">{#each selectorParts(r.selector) as s (s)}<span class="mono rounded-md border border-line bg-surface-2 px-1.5 py-0.5 text-[11.5px]">{s}</span>{/each}</div>
          <dl class="mt-4 space-y-2 text-[13px]">
            <div class="flex justify-between gap-3"><dt class="text-muted">Canary</dt><dd>{r.first_batch} {r.first_batch === 1 ? 'app' : 'apps'}</dd></div>
            <div class="flex justify-between gap-3"><dt class="text-muted">Then</dt><dd>{r.batch_size} at a time</dd></div>
            <div class="flex justify-between gap-3"><dt class="text-muted">Pause between</dt><dd>{r.wait_seconds ? `${r.wait_seconds} s` : 'none'}</dd></div>
            <div class="flex justify-between gap-3"><dt class="text-muted">Backup first</dt><dd class={r.backup ? 'text-ok' : 'text-faint'}>{r.backup ? 'yes' : 'no'}</dd></div>
            <div class="flex justify-between gap-3"><dt class="text-muted">Updated</dt><dd>{ago(r.updated)}</dd></div>
          </dl>
        </div>
      </aside>
    </div>
  {/if}
</div>

<Modal bind:open={abortOpen} title="Abort this rollout?">
  Apps that were already changed keep the new configuration. Apps not started yet are left as they are. An aborted rollout cannot be resumed.
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (abortOpen = false)}>Keep going</button>
    <button type="button" class="btn-danger" disabled={!!busy} onclick={() => act('abort')}>{busy === 'abort' ? 'Aborting…' : 'Abort rollout'}</button>
  {/snippet}
</Modal>
