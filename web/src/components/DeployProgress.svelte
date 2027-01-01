<script>
  // The app's latest deploy as steps (GET /api/apps/{id}/progress, #710):
  // build, approval or freeze, release command, rollout, verification,
  // then done or failed with the explanation. Shown while a change rolls
  // out and for a while after; read from the server, so a reload shows
  // the same. Polls every 2.5 s while active, every 15 s otherwise (a
  // deploy started elsewhere appears). A finished one can be dismissed.
  import Icon from './Icon.svelte'
  import QuickFix from './QuickFix.svelte'
  import CompactBanner from './CompactBanner.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, took } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { plural, word } from '../lib/plural.js'
  import { desktop, watch, unwatch, watching } from '../lib/desktopnotify.svelte.js'

  // nudge: changed by the page after it started a deploy (read again now).
  // showing: whether the panel is on screen with an explanation (the page
  // then leaves out its own deploy problem banner).
  // unwell: instances are missing now, so an old "Deployed" is left out.
  let { id, app = null, nudge = 0, unwell = false, showing = $bindable(false), onchange } = $props()

  const KEY = 'flotila.progress.dismissed' // app ID → the dismissed deploy's key

  let p = $state(null)
  let open = $state(false)
  let opened = '' // the deploy whose open state was set
  let dismissed = $state(readDismissed(id))
  let busy = $state(false)
  let showLogs = $state(false)
  let announce = $state('')
  let said = ''

  function readDismissed(id) {
    try { return JSON.parse(localStorage.getItem(KEY) ?? '{}')[id] ?? '' } catch { return '' }
  }
  function dismiss() {
    dismissed = p.key
    try {
      const all = JSON.parse(localStorage.getItem(KEY) ?? '{}')
      all[id] = p.key
      localStorage.setItem(KEY, JSON.stringify(all))
    } catch { /* private mode: dismissed for this view only */ }
  }

  async function load() {
    try { p = await api.appProgress(id) } catch { /* keep the last state */ }
  }
  $effect(() => {
    nudge
    let alive = true, t
    const tick = async () => {
      if (!document.hidden) await load()
      if (alive) t = setTimeout(tick, p?.active ? 2500 : 15000)
    }
    tick()
    return () => { alive = false; clearTimeout(t) }
  })

  const label = { build: 'Build', approval: 'Approval', freeze: 'Freeze', release: 'Release command', rollout: 'Rollout', verify: 'Verification' }
  const stepIcon = { done: 'check', failed: 'x', running: 'rotate', waiting: 'clock', skipped: 'skip' } // pending: a dot
  const stepTone = { done: 'text-ok bg-ok/10', failed: 'text-bad bg-bad/10', running: 'text-accent bg-accent/10', waiting: 'text-warn bg-warn/10', pending: 'text-faint bg-surface-2', skipped: 'text-faint bg-surface-2' }
  const stateWord = { done: 'done', failed: 'failed', running: 'in progress', waiting: 'waiting', pending: 'not started', skipped: 'skipped' }

  // Recent enough to show: active, failed within a day, done within 15 min.
  const recent = $derived(p && (p.active || (p.status === 'failed' && Date.now() - new Date(p.finished || p.started) < 864e5) ||
    (p.status === 'succeeded' && !unwell && p.finished && Date.now() - new Date(p.finished) < 15 * 60e3)))
  // Waiting for a hand (an approval, a canary's promotion): the page has a
  // banner with the buttons for that, this one would only repeat it.
  const bannered = $derived(p?.status === 'waiting' && (() => {
    const s = p.steps.find((x) => x.status !== 'done' && x.status !== 'skipped')
    return s?.key === 'approval' || (s?.key === 'rollout' && !!s.services?.some((x) => x.canary && !x.promoted))
  })())
  const visible = $derived(!!(p && !bannered && p.status !== 'none' && p.steps?.length && recent && (p.active || dismissed !== p.key)))
  $effect(() => { showing = visible && !!p?.explain })

  // Opened while it runs or failed, folded once done; the user's choice
  // holds until the next deploy.
  $effect(() => {
    if (!p?.key || opened === p.key) return
    opened = p.key
    open = p.status !== 'succeeded'
  })

  const current = $derived(p?.steps?.find((s) => s.status === 'failed') ?? p?.steps?.find((s) => s.status !== 'done' && s.status !== 'skipped'))
  const rollout = $derived(p?.steps?.find((s) => s.key === 'rollout'))
  const healthy = (s) => (s?.services ?? []).reduce((a, x) => [a[0] + Math.min(x.healthy, x.desired), a[1] + x.desired], [0, 0])
  const build = $derived(p?.steps?.find((s) => s.key === 'build'))
  const follows = $derived(!!app?.source?.from_app)

  // The live region says when a step changes state, not every count.
  $effect(() => {
    if (!visible || !p) return
    const text = p.active ? `${label[current?.key] ?? 'Deploy'} ${stateWord[current?.status] ?? ''}` : p.status === 'failed' ? `Deploy failed at ${label[current?.key] ?? 'a step'}` : 'Deploy done'
    if (said && text !== said) announce = text + '.'
    said = text
  })

  function stepLine(s) {
    if (s.key === 'rollout' && s.services?.length && (s.status === 'running' || s.status === 'waiting')) {
      const [h, d] = healthy(s)
      return `${h}/${d} new ${word(d, 'instance')} healthy`
    }
    return s.detail ?? ''
  }

  async function act(fn, msg) {
    busy = true
    try { await fn(); toast(msg); await load(); onchange?.() } catch (e) { toast(e.message, e.held ? 'ok' : 'bad') } finally { busy = false }
  }
  const retryBuild = () => act(() => api.build(id, ''), 'Build started')
  const retryRelease = () => act(() => api.retryRelease(id), 'Release command started again')
  const redeploy = () => act(() => api.patchApp(id, { restarted: new Date().toISOString() }), 'Redeploying')

  // "Notify me when done" (#800): a desktop notification when this deploy
  // ends, from any tab of this browser (lib/desktopnotify.svelte.js).
  const notifying = $derived(watching('deploy', id))
  async function toggleNotify() {
    if (notifying) { unwatch('deploy', id); toast('No notification for this deploy'); return }
    if (desktop.permission === 'unsupported') { toast('This browser cannot show notifications', 'bad'); return }
    if (await watch('deploy', id, p.key)) toast('You get a desktop notification when it is done')
    else toast('The browser blocks notifications for this site: allow them in its site settings', 'bad')
  }
</script>

{#if visible}
  {@const tone = p.status === 'failed' ? 'bad' : p.status === 'succeeded' ? 'ok' : p.status === 'waiting' ? 'warn' : 'info'}
  {@const [h, d] = healthy(rollout)}
  <CompactBanner {tone} icon={p.status === 'failed' ? 'alert' : p.status === 'succeeded' ? 'check' : 'rocket'} label="Deploy progress" bind:open class="mt-5">
    {#snippet summary()}
      {#if p.status === 'failed'}Deploy failed at {label[current?.key] ?? 'a step'}{#if current?.detail}<span class="font-normal text-muted">: {current.detail}</span>{/if}
      {:else if p.status === 'succeeded'}Deployed{#if p.version}{' '}version {p.version}{/if}<span class="font-normal text-muted">{' '}· took {took(p.started, p.finished)} · {ago(p.finished)}</span>
      {:else if p.status === 'waiting'}Deploy waiting: {label[current?.key] ?? ''}<span class="font-normal text-muted">{#if current?.detail || stepLine(current ?? {})}{' '}· {current.detail || stepLine(current)}{/if}</span>
      {:else}Deploying{#if build && build.status !== 'done'}{' '}build #{build.build}{:else if p.version}{' '}version {p.version}{/if}<span class="font-normal text-muted">{' '}· {label[current?.key] ?? ''}{#if current?.key === 'rollout' && d}{' '}{h}/{d}{/if}{#if p.started}{' '}· {took(p.started)}{/if}</span>{/if}
    {/snippet}
    {#snippet actions()}
      {#if p.active && desktop.running && desktop.permission !== 'unsupported'}<button type="button" class="btn-ghost -my-1 h-7 gap-1.5 px-2 text-[12.5px] {notifying ? 'text-accent' : ''}" aria-pressed={notifying} aria-label="Notify me when done" title={notifying ? 'A desktop notification comes when this deploy ends' : 'Get a desktop notification when this deploy ends'} onclick={toggleNotify}><Icon name="bell" class="size-3.5" /><span class="hidden sm:inline" aria-hidden="true">Notify me when done</span></button>{/if}
      {#if !p.active}<button type="button" class="btn-ghost -my-1 size-7 px-0" aria-label="Dismiss" title="Dismiss" onclick={dismiss}><Icon name="x" class="size-3.5" /></button>{/if}
    {/snippet}
    <ol class="grid gap-2" aria-label="Deploy steps">
      {#each p.steps as s (s.key)}
        <li class="flex items-start gap-3">
          <span class="mt-px flex size-6 shrink-0 items-center justify-center rounded-full {stepTone[s.status] ?? stepTone.pending}">{#if stepIcon[s.status]}<Icon name={stepIcon[s.status]} class="size-3.5 {s.status === 'running' ? 'animate-spin [animation-duration:3s]' : ''}" />{:else}<span class="size-1.5 rounded-full bg-current"></span>{/if}</span>
          <div class="min-w-0 flex-1">
            <p class="flex flex-wrap items-baseline gap-x-2">
              <span class="font-medium {s.status === 'pending' || s.status === 'skipped' ? 'text-muted' : ''}">{label[s.key] ?? s.key}{#if s.key === 'build' && s.build}{' '}#{s.build}{/if}</span>
              <span class="sr-only">{stateWord[s.status] ?? s.status}</span>
              {#if stepLine(s)}<span class="min-w-0 break-words text-muted">{stepLine(s)}</span>{/if}
              {#if s.started && s.status !== 'pending'}<span class="ml-auto text-[12px] tabular-nums text-faint">{took(s.started, s.finished)}</span>{/if}
            </p>
            {#if s.key === 'rollout' && s.services?.length > 1 || s.services?.some((x) => x.canary)}
              <ul class="mt-1 flex flex-wrap gap-x-4 gap-y-0.5 text-[12px] text-muted">
                {#each s.services as x (x.name)}
                  <li><span class="mono">{x.name}</span> {Math.min(x.healthy, x.desired)}/{x.desired} healthy{#if x.unhealthy}<span class="text-bad">{' '}· {x.unhealthy} unhealthy</span>{/if}{#if x.canary && !x.promoted}{' '}· {x.weight == null ? 'starts beside the old ones' : `canary, ${x.weight}% of traffic`}{/if}</li>
                {/each}
              </ul>
            {/if}
            {#if s.key === 'build' && s.logs?.length}
              <pre class="mono mt-1.5 max-h-40 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[11.5px]">{s.logs.join('\n')}</pre>
            {/if}
            {#if s.key === 'build' && s.status !== 'pending'}
              <a class="mt-1 inline-block text-[12.5px] text-accent hover:underline" href={href.app(id, 'builds')}>Full build log</a>
            {/if}
            {#if s.key === 'approval'}<a class="mt-1 inline-block text-[12.5px] text-accent hover:underline" href={href.approvals()}>Open approvals</a>{/if}
            {#if s.key === 'release' && (s.status === 'failed' || s.status === 'running')}<a class="mt-1 inline-block text-[12.5px] text-accent hover:underline" href={href.app(id, 'release')}>Release output</a>{/if}
          </div>
        </li>
      {/each}
      <li class="flex items-start gap-3">
        {#if p.status === 'succeeded'}
          <span class="mt-px flex size-6 shrink-0 items-center justify-center rounded-full {stepTone.done}"><Icon name="check" class="size-3.5" /></span>
          <p class="font-medium">Done<span class="ml-2 font-normal text-muted">{#if p.version}version {p.version} is live{/if}</span></p>
        {:else if p.status === 'failed'}
          <span class="mt-px flex size-6 shrink-0 items-center justify-center rounded-full {stepTone.failed}"><Icon name="alert" class="size-3.5" /></span>
          <div class="min-w-0 flex-1">
            <p class="font-medium">Failed</p>
            {#if p.explain?.kind}
              <p class="mt-0.5 break-words">{p.explain.reason}{#if p.explain.service}<span class="text-faint">{' '}· service {p.explain.service}</span>{/if}</p>
              {#if p.explain.hint}<p class="mt-0.5 text-muted"><span class="font-medium text-ink">Hint:</span> {p.explain.hint}</p>{/if}
              {#if p.explain.fix}<p class="mt-1.5"><QuickFix fix={p.explain.fix} ondone={() => { load(); onchange?.() }} /></p>{/if}
              {#if p.explain.logs?.length}
                <button type="button" class="mt-1 inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline" aria-expanded={showLogs} onclick={() => (showLogs = !showLogs)}>
                  <Icon name="chevron" class="size-3 transition-transform {showLogs ? 'rotate-90' : ''}" />Last {plural(p.explain.logs.length, 'log line')}
                </button>
                {#if showLogs}<pre class="mono mt-1.5 max-h-64 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[11.5px]">{p.explain.logs.join('\n')}</pre>{/if}
              {/if}
            {/if}
            {#if can.deploy(id)}
              <div class="mt-2 flex flex-wrap gap-2">
                {#if current?.key === 'build' && !follows}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={retryBuild}><Icon name="hammer" class="size-3.5" />Build again</button>
                {:else if current?.key === 'release'}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={retryRelease}><Icon name="rotate" class="size-3.5" />Retry the release</button>
                {:else}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} title="Replace every instance with the current image and settings" onclick={redeploy}><Icon name="rotate" class="size-3.5" />Retry</button>{/if}
                {#if p.version}<a class="btn-outline h-7 px-2.5 text-[12.5px]" href={href.app(id, 'deploys')}><Icon name="rollout" class="size-3.5" />Roll back…</a>{/if}
              </div>
            {/if}
          </div>
        {:else if p.explain?.kind}
          <span class="mt-px flex size-6 shrink-0 items-center justify-center rounded-full {stepTone.waiting}"><Icon name="alert" class="size-3.5" /></span>
          <div class="min-w-0 flex-1">
            <p class="font-medium">Not healthy yet</p>
            <p class="mt-0.5 break-words">{p.explain.reason}</p>
            {#if p.explain.hint}<p class="mt-0.5 text-muted"><span class="font-medium text-ink">Hint:</span> {p.explain.hint}</p>{/if}
            {#if p.explain.fix}<p class="mt-1.5"><QuickFix fix={p.explain.fix} ondone={() => { load(); onchange?.() }} /></p>{/if}
          </div>
        {:else}
          <span class="mt-px flex size-6 shrink-0 items-center justify-center rounded-full {stepTone.pending}"><span class="size-1.5 rounded-full bg-current"></span></span>
          <p class="font-medium text-muted">Done<span class="sr-only"> not yet</span></p>
        {/if}
      </li>
    </ol>
  </CompactBanner>
{/if}
<p class="sr-only" aria-live="polite">{announce}</p>
