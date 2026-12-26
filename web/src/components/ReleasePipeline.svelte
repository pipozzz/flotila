<script>
  // Project page: the release pipeline. Environments in order; an app's
  // image moves from each stage to the next once its deploy there stayed
  // healthy for the stage's soak time and the conditions hold (no firing
  // alert of the app, its verification passed, SLO burn under a limit).
  // The promotion is a normal change as pipeline:<project>, so protected
  // environments ask for an approval and freezes make it wait. Admins
  // edit, pause and remove it; everyone sees where each app stands.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, environments = [], save } = $props() // save(pipeline, message); {} removes it

  let view = $state(null)
  let error = $state('')
  let loaded = $state(false)
  async function load() {
    try { view = await api.pipeline(p.name); error = '' } catch (e) { error = e } finally { loaded = true }
  }
  $effect(() => {
    void p.pipeline
    load()
    const t = setInterval(load, 30000)
    return () => clearInterval(t)
  })

  const admin = $derived(can.admin(p.name))
  const pl = $derived(p.pipeline)
  const noAdmin = 'Only an admin of the project can change the pipeline'

  // ---- the form ----
  let open = $state(false)
  let stages = $state([])
  let apps = $state([])
  let paused = $state(false)
  let tried = $state(false)
  let busy = $state(false)
  let firstEl = $state()

  const soakRe = /^(\d+d|(\d+h)?(\d+m)?(\d+s)?)$/
  const soakMs = (v) => {
    const m = v.trim().match(/^(\d+)d$/)
    if (m) return +m[1] * 864e5
    const g = v.trim().match(/^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/)
    return g ? ((+g[1] || 0) * 3600 + (+g[2] || 0) * 60 + (+g[3] || 0)) * 1000 : NaN
  }
  const stageErr = (s, i) => {
    const e = {}
    if (!s.environment) e.environment = 'Pick an environment.'
    else if (stages.slice(0, i).some((o) => o.environment === s.environment)) e.environment = `${s.environment} is already a stage.`
    if (i < stages.length - 1) {
      const ms = soakMs(s.soak || '')
      if (!s.soak?.trim() || !soakRe.test(s.soak.trim()) || isNaN(ms)) e.soak = 'A duration such as 30m, 2h or 1d.'
      else if (ms < 60e3 || ms > 30 * 864e5) e.soak = '1 minute to 30 days.'
      if (s.burn !== '' && !(Number(s.burn) >= 0 && Number(s.burn) <= 1000)) e.burn = '0 (not checked) to 1000.'
    }
    return e
  }
  const errs = $derived(stages.map(stageErr))
  const invalid = $derived(stages.length < 2 || errs.some((e) => Object.keys(e).length))

  function startEdit() {
    const src = pl?.stages ?? [
      { environment: environments.includes('staging') ? 'staging' : environments[0] ?? '', soak: '2h' },
      { environment: environments.includes('production') ? 'production' : environments.find((e) => e !== 'staging') ?? '' },
    ]
    stages = src.map((s) => ({ environment: s.environment, soak: s.soak ?? '', alerts: !!s.allow_alerts, burn: s.max_burn_rate ? String(s.max_burn_rate) : '' }))
    apps = [...(pl?.apps ?? [])]
    paused = !!pl?.paused
    tried = false
    open = true
    queueMicrotask(() => firstEl?.focus())
  }
  function addStage() {
    stages = [...stages, { environment: environments.find((e) => !stages.some((s) => s.environment === e)) ?? '', soak: '', alerts: false, burn: '' }]
  }
  function removeStage(i) { stages = stages.filter((_, k) => k !== i) }
  function move(i, d) {
    const s = [...stages];
    [s[i], s[i + d]] = [s[i + d], s[i]]
    stages = s
  }
  const body = () => ({
    stages: stages.map((s, i) => i === stages.length - 1 ? { environment: s.environment } : {
      environment: s.environment, soak: s.soak.trim(), ...(s.alerts ? { allow_alerts: true } : {}), ...(Number(s.burn) > 0 ? { max_burn_rate: Number(s.burn) } : {}),
    }),
    ...(apps.length ? { apps } : {}),
    ...(paused ? { paused: true } : {}),
  })
  async function submit(e) {
    e.preventDefault()
    tried = true
    if (invalid) return
    busy = true
    try { await save(body(), 'Release pipeline saved'); open = false } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  async function setPaused(v) {
    busy = true
    try { await save({ ...pl, paused: v }, v ? 'Pipeline paused: nothing is promoted' : 'Pipeline resumed') } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  async function remove() {
    if (!confirm(`Remove the release pipeline of ${p.name}? Apps stay as they are; promotions are then done by hand.`)) return
    busy = true
    try { await save({}, 'Release pipeline removed'); open = false } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  function onKey(e) { if (e.key === 'Escape' && open) { e.stopPropagation(); open = false } }

  // ---- how a stage and a move look ----
  const left = (t) => {
    const ms = new Date(t) - Date.now()
    if (ms <= 0) return 'done'
    const m = Math.ceil(ms / 60e3)
    return m < 60 ? `${m} min left` : m < 48 * 60 ? `${Math.floor(m / 60)} h ${m % 60} min left` : `${Math.round(m / 1440)} days left`
  }
  const deployLook = {
    healthy: { icon: 'check', tone: 'text-ok', word: 'Healthy' },
    deploying: { icon: 'rotate', tone: 'text-info', word: 'Deploying' },
    failed: { icon: 'alert', tone: 'text-bad', word: 'Failed' },
    paused: { icon: 'pause', tone: 'text-muted', word: 'Paused' },
    stopped: { icon: 'pause', tone: 'text-muted', word: 'No instances' },
  }
  const holdWord = { alert: 'firing alert', verify: 'verification', slo: 'SLO burn', frozen: 'freeze', unhealthy: 'failed deploy', paused: 'app paused', stopped: 'no instances' }
  function moveLook(m) {
    switch (m.status) {
      case 'in_sync': return { icon: 'check', tone: 'bg-ok/10 text-ok', word: `In sync with ${m.to}` }
      case 'soaking': return { icon: 'clock', tone: 'bg-info/10 text-info', word: `Soaking · ${left(m.soak_until)}` }
      case 'ready': return { icon: 'rocket', tone: 'bg-accent/10 text-accent', word: `Promoting to ${m.to}` }
      case 'held': return { icon: 'alert', tone: 'bg-warn/10 text-warn', word: `Held: ${holdWord[m.hold] ?? m.hold}` }
      case 'pending_approval': return { icon: 'check', tone: 'bg-warn/10 text-warn', word: 'Waits for approval' }
      case 'rejected': return { icon: 'x', tone: 'bg-bad/10 text-bad', word: 'Approval declined' }
      case 'failed': return { icon: 'alert', tone: 'bg-bad/10 text-bad', word: 'Promotion failed' }
      case 'paused': return { icon: 'pause', tone: 'bg-surface-2 text-muted', word: 'Pipeline paused' }
      case 'deploying': return { icon: 'rotate', tone: 'bg-surface-2 text-muted', word: 'Waits for a healthy deploy' }
      case 'no_target': return { icon: 'skip', tone: 'bg-surface-2 text-muted', word: `No app in ${m.to}` }
      default: return null
    }
  }
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')
  const conds = (s) => [s.allow_alerts ? 'alerts allowed' : 'no alerts', s.max_burn_rate ? `burn ≤ ${s.max_burn_rate}×` : ''].filter(Boolean).join(', ')
</script>

<svelte:window onkeydown={onKey} />

<section class="card mt-6 p-5" aria-labelledby="h-pipe">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="rollout" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1">
        <h2 id="h-pipe" class="text-[15px] font-semibold">Release pipeline</h2>
        <HelpLink key="card.pipeline" />
      </div>
      <p class="mt-0.5 text-[13px] text-muted">Images move through the environments in order: once an app's deploy in a stage has stayed healthy for the soak time, with no firing alert, a passed verification and its SLO burn under the limit, its image is promoted to the next stage as <code class="mono">pipeline:{p.name}</code>. Protected environments still ask for an approval and freezes make it wait. A new deploy in a stage starts its soak again.</p>
    </div>
    {#if pl && !open}
      <div class="flex items-center gap-1">
        <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={!admin || busy} title={admin ? (pl.paused ? 'Promote again' : 'Promote nothing until resumed') : noAdmin} onclick={() => setPaused(!pl.paused)}>
          <Icon name={pl.paused ? 'play' : 'pause'} class="size-3.5" />{pl.paused ? 'Resume' : 'Pause'}</button>
        <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={!admin || busy} title={admin ? 'Change the stages' : noAdmin} onclick={startEdit}>Edit</button>
        <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={!admin || busy} title={admin ? 'Remove the pipeline' : noAdmin} onclick={remove} aria-label="Remove the release pipeline"><Icon name="x" class="size-3.5" />Remove</button>
      </div>
    {/if}
  </div>

  {#if pl && !open}
    <ol class="mt-4 flex flex-wrap items-center gap-2 text-[12.5px]" aria-label="Stages">
      {#each pl.stages as s, i (s.environment)}
        <li class="flex items-center gap-2">
          <span class="rounded-lg border border-line px-2.5 py-1">
            <span class="mono font-medium">{s.environment}</span>
            {#if i < pl.stages.length - 1}<span class="text-muted"> · soak {s.soak} · {conds(s)}</span>{/if}
          </span>
          {#if i < pl.stages.length - 1}<span class="text-faint" aria-hidden="true">→</span>{/if}
        </li>
      {/each}
      {#if pl.apps?.length}<li class="text-muted">only {pl.apps.join(', ')}</li>{/if}
      {#if pl.paused}<li class="flex items-center gap-1 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted"><Icon name="pause" class="size-3" />Paused</li>{/if}
    </ol>
  {/if}

  {#if error}
    <ErrorState error={error} retry={() => load()} compact class="mt-4" />
  {:else if !loaded}
    <Skeleton kind="lines" rows={3} class="mt-4" />
  {:else if !pl && !open}
    <div class="mt-4 flex flex-wrap items-center gap-3 rounded-lg border border-dashed border-line px-4 py-3">
      <p class="min-w-0 flex-1 text-[13px] text-muted">No pipeline: images move between environments only when someone promotes them. Set one up to promote from staging to production after a soak time.</p>
      <button type="button" class="btn-outline h-8 shrink-0" disabled={!admin || environments.length < 2} title={!admin ? noAdmin : environments.length < 2 ? 'Add a second environment first' : ''} onclick={startEdit}><Icon name="plus" class="size-3.5" />Set up pipeline</button>
    </div>
  {:else if pl && !open && view}
    {#if !view.apps.length}
      <p class="mt-4 text-[13px] text-muted">No apps in the pipeline's stages yet.</p>
    {:else}
      <div class="mt-4 overflow-x-auto rounded-lg border border-line">
        <table class="w-full min-w-[36rem] text-left text-[13px]">
          <thead class="bg-surface-2 text-[12px] text-muted">
            <tr><th class="px-3 py-2 font-medium">App</th>{#each pl.stages as s (s.environment)}<th class="mono px-3 py-2 font-medium">{s.environment}</th>{/each}</tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each view.apps as a (a.name)}
              <tr class="align-top">
                <td class="mono px-3 py-2.5 font-medium">{a.name}</td>
                {#each a.stages as s (s.environment)}
                  {@const d = deployLook[s.deploy]}
                  {@const m = s.next && moveLook(s.next)}
                  <td class="px-3 py-2.5">
                    {#if s.id}
                      <a href={href.app(s.id)} class="mono block max-w-[16rem] truncate text-[12.5px] hover:text-accent" title={s.image || 'not built yet'}>{s.image || '(not built yet)'}</a>
                      {#if d}<span class="mt-0.5 flex items-center gap-1 text-[12px] {d.tone}" title={s.deploy_reason || (s.healthy_since ? `healthy since ${exact(s.healthy_since)}` : '')}><Icon name={d.icon} class="size-3" />{d.word}{#if s.healthy_since}{' '}<span class="text-faint">{ago(s.healthy_since).replace(' ago', '')}</span>{/if}</span>{/if}
                    {:else}
                      <span class="text-[12.5px] text-faint">—</span>
                    {/if}
                    {#if m}
                      <span class="mt-1.5 inline-flex max-w-full items-center gap-1 rounded-md px-1.5 py-0.5 text-[11.5px] font-semibold {m.tone}" title={[s.next.reason, s.next.soak_until ? `soaked at ${exact(s.next.soak_until)}` : ''].filter(Boolean).join(' · ')}>
                        <Icon name={m.icon} class="size-3 shrink-0" /><span class="truncate">{m.word}</span></span>
                      {#if s.next.reason && s.next.status !== 'deploying'}<p class="mt-1 max-w-[18rem] text-[12px] leading-snug text-muted">{s.next.reason}</p>{/if}
                      {#if s.next.status === 'pending_approval'}<a class="mt-0.5 block text-[12px] text-accent hover:underline" href={href.approvals()}>Open approvals</a>{/if}
                      {#if s.next.promoted}<p class="mt-0.5 text-[11.5px] text-faint" title="{exact(s.next.promoted)}{s.next.promoted_image ? ' · ' + s.next.promoted_image : ''}">last promoted {ago(s.next.promoted)}</p>{/if}
                    {/if}
                  </td>
                {/each}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if view.checked}<p class="mt-2 text-[11.5px] text-faint" title={exact(view.checked)}>Checked {ago(view.checked)}; the pipeline runs every 30 seconds.</p>{/if}
    {/if}
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={submit} novalidate>
      <ol class="grid gap-3">
        {#each stages as s, i (i)}
          {@const e = tried ? errs[i] : {}}
          {@const last = i === stages.length - 1}
          <li class="rounded-lg border border-line p-3">
            <div class="flex flex-wrap items-start gap-3">
              <span class="mt-8 text-[12px] font-semibold text-faint">{i + 1}</span>
              <div class="w-44"><Field label="Environment" id="pl-env-{i}" error={e.environment}>
                {#if i === 0}<select bind:this={firstEl} id="pl-env-{i}" class="input mono" bind:value={s.environment}>{#each environments as x (x)}<option value={x}>{x}</option>{/each}</select>
                {:else}<select id="pl-env-{i}" class="input mono" bind:value={s.environment}>{#each environments as x (x)}<option value={x}>{x}</option>{/each}</select>{/if}
              </Field></div>
              {#if !last}
                <div class="w-36"><Field label="Soak" id="pl-soak-{i}" error={e.soak} hint="30m, 2h, 1d">
                  <input id="pl-soak-{i}" class="input mono" bind:value={s.soak} placeholder="2h" aria-invalid={!!e.soak} />
                </Field></div>
                <div class="w-40"><Field label="Max SLO burn" id="pl-burn-{i}" optional error={e.burn} hint="1h burn rate; empty: not checked">
                  <input id="pl-burn-{i}" class="input mono" type="number" min="0" max="1000" step="0.1" bind:value={s.burn} placeholder="2" aria-invalid={!!e.burn} />
                </Field></div>
                <label class="mt-7 flex items-center gap-2 text-[12.5px]"><Toggle bind:checked={s.alerts} id="pl-alerts-{i}" label="Allow alerts in {s.environment}" />Promote despite firing alerts</label>
              {:else}
                <p class="mt-8 text-[12.5px] text-muted">The last stage: images arrive here and go no further.</p>
              {/if}
              <div class="ml-auto mt-7 flex items-center gap-1">
                <button type="button" class="btn-ghost h-8 px-2" disabled={i === 0} onclick={() => move(i, -1)} aria-label="Move {s.environment || 'stage'} up" title="Earlier">↑</button>
                <button type="button" class="btn-ghost h-8 px-2" disabled={last} onclick={() => move(i, 1)} aria-label="Move {s.environment || 'stage'} down" title="Later">↓</button>
                <button type="button" class="btn-ghost h-8 px-2 text-bad" disabled={stages.length <= 2} onclick={() => removeStage(i)} aria-label="Remove stage {s.environment}" title={stages.length <= 2 ? 'A pipeline has at least two stages' : 'Remove this stage'}><Icon name="x" class="size-3.5" /></button>
              </div>
            </div>
          </li>
        {/each}
      </ol>
      {#if tried && stages.length < 2}<p class="text-[12px] text-bad">A pipeline needs at least two stages.</p>{/if}
      <div><button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={stages.length >= Math.min(6, environments.length)} onclick={addStage}><Icon name="plus" class="size-3.5" />Add stage</button></div>
      <div class="grid gap-1 text-[13px]">
        <label for="pl-apps" class="font-medium">Only these apps <span class="text-[11.5px] font-normal text-faint">optional; empty: every app</span></label>
        <TagInput id="pl-apps" bind:values={apps} mono max={100} placeholder="web api" validate={(v) => (/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(v) ? '' : 'an app name')} />
      </div>
      <label class="flex items-center gap-3 text-[13px]"><Toggle bind:checked={paused} id="pl-paused" label="Paused" />Paused: show where apps stand, promote nothing</label>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save pipeline'}</button>
      </div>
    </form>
  {/if}
</section>
