<script>
  // Project settings: environment schedules. An environment's apps are
  // paused and resumed on cron entries (staging off at night and over the
  // weekend); deployers override it until the next entry, admins edit it.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { cronText, untilText } from '../lib/freeze.js'
  import { toast } from '../lib/toast.svelte.js'

  // schedules is bindable so the environments list shows the next change.
  let { project, environments, protectedEnvs = [], schedules = $bindable([]) } = $props()

  let loaded = $state(false)
  let error = $state('')
  async function load() {
    try { schedules = (await api.envSchedules(project)).schedules ?? []; error = '' } catch (e) { error = e } finally { loaded = true }
  }
  $effect(() => { project; load() })

  const admin = $derived(can.admin(project))
  const deployer = $derived(can.deploy(project))
  const free = $derived(environments.filter((e) => !protectedEnvs.includes(e) && !schedules.some((s) => s.environment === e)))

  // ---- the form ----
  let open = $state(false)
  let editing = $state('') // environment being edited ('' new)
  let env = $state('')
  let pause = $state('0 20 * * 1-5')
  let resume = $state('0 7 * * 1-5')
  let tz = $state(Intl.DateTimeFormat().resolvedOptions().timeZone || '')
  let exclude = $state('')
  let suspendCron = $state(false)
  let tried = $state(false)
  let busy = $state(false)

  const lines = (v) => v.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean)
  const cronOK = (v) => lines(v).length > 0 && lines(v).every((c) => c.split(/\s+/).length === 5)
  const err = $derived.by(() => {
    const e = {}
    if (!env) e.env = 'Pick an environment.'
    if (!cronOK(pause)) e.pause = 'One or more cron entries of five fields, e.g. 0 20 * * 1-5.'
    if (!cronOK(resume)) e.resume = 'One or more cron entries of five fields, e.g. 0 7 * * 1-5.'
    return e
  })

  function startNew() {
    editing = ''; env = free[0] ?? ''; pause = '0 20 * * 1-5'; resume = '0 7 * * 1-5'; exclude = ''; suspendCron = false; tried = false; open = true
  }
  function startEdit(s) {
    editing = s.environment; env = s.environment; pause = s.schedule.pause.join('\n'); resume = s.schedule.resume.join('\n')
    tz = s.schedule.time_zone ?? ''; exclude = (s.schedule.exclude ?? []).join(', '); suspendCron = !!s.schedule.suspend_cron; tried = false; open = true
  }

  async function save(e) {
    e.preventDefault()
    tried = true
    if (Object.keys(err).length) return
    busy = true
    try {
      const body = { pause: lines(pause), resume: lines(resume), ...(tz.trim() ? { time_zone: tz.trim() } : {}), ...(lines(exclude).length ? { exclude: lines(exclude) } : {}), ...(suspendCron ? { suspend_cron: true } : {}) }
      await api.putEnvSchedule(project, env, body)
      toast(`Schedule of ${env} saved`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  async function remove(s) {
    if (!confirm(`Remove the schedule of ${s.environment}? Apps it paused stay paused until someone resumes them.`)) return
    busy = true
    try { await api.deleteEnvSchedule(project, s.environment); toast(`Schedule of ${s.environment} removed`); await load() } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  async function override(s, action) {
    busy = true
    try {
      await api.overrideEnvSchedule(project, s.environment, action)
      toast(`${s.environment} ${action === 'pause' ? 'paused' : 'resumed'} until ${s.next ? untilText(s.next.since) : 'the next entry'}`)
      await load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  const verb = (a) => (a === 'pause' ? 'Paused' : 'Running')
  const errorsOf = (s) => Object.entries(s.state?.errors ?? {})
</script>

<section class="card mt-6 p-5" aria-labelledby="h-envsched">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="clock" class="size-5" /></span>
    <div class="row-text">
      <h2 id="h-envsched" class="text-[15px] font-semibold">Environment schedules</h2>
      <p class="mt-0.5 text-[13px] text-muted">Pause a whole environment at set times, e.g. staging off at night and over the weekend, and resume it in the morning. Every app of the environment is paused, apps added later included; a scheduled resume never resumes an app someone paused by hand. Resuming one app or the whole environment by hand lasts until the next entry. Freezes do not hold a schedule; protected environments cannot have one.</p>
    </div>
    {#if admin && !open && free.length}<button type="button" class="btn-outline h-8 shrink-0" onclick={startNew}><Icon name="plus" class="size-3.5" />Add schedule</button>{/if}
  </div>

  {#if error}
    <ErrorState error={error} retry={() => load()} compact class="mt-4" />
  {:else if schedules.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each schedules as s (s.environment)}
        <li class="px-4 py-3">
          <div class="flex flex-wrap items-center gap-3">
            <span class="mono min-w-24 text-[13.5px] font-medium">{s.environment}</span>
            {#if s.protected}
              <span class="rounded-md bg-bad/10 px-1.5 py-0.5 text-[11px] font-semibold text-bad" title="The environment became protected: the schedule waits">protected: on hold</span>
            {:else if s.state}
              <span class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold {s.state.action === 'pause' ? 'bg-surface-2 text-muted' : 'bg-ok/10 text-ok'}">{verb(s.state.action)}{#if s.state.override}{' '}(by {s.state.by || 'hand'}){/if}</span>
            {/if}
            <span class="min-w-0 flex-1 text-[12.5px] text-muted">
              {#if s.next}Next: <span class="font-medium text-ink">{s.next.action === 'pause' ? 'pauses' : 'resumes'}</span> {untilText(s.next.since)}{/if}
              · {s.paused?.length ?? 0} of {s.apps} apps paused{#if s.paused_by_hand?.length}{' '}({s.paused_by_hand.length} by hand){/if}
            </span>
            <div class="flex items-center gap-1">
              {#if deployer && !s.protected}
                {#if s.state?.action === 'pause'}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => override(s, 'resume')} title="Resume {s.environment} now, until the next entry"><Icon name="play" class="size-3.5" />Resume now</button>
                {:else}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => override(s, 'pause')} title="Pause {s.environment} now, until the next entry"><Icon name="pause" class="size-3.5" />Pause now</button>{/if}
              {/if}
              {#if admin}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => startEdit(s)}>Edit</button>
                <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={busy} onclick={() => remove(s)} aria-label="Remove the schedule of {s.environment}"><Icon name="x" class="size-3.5" />Remove</button>
              {/if}
            </div>
          </div>
          <p class="mt-1 text-[12.5px] text-muted">
            Pause {s.schedule.pause.map(cronText).join(', ')} · resume {s.schedule.resume.map(cronText).join(', ')} ({s.schedule.time_zone || 'UTC'}){#if s.schedule.exclude?.length}{' '}· leaves {#each s.schedule.exclude as x, k (x)}{k ? ', ' : ''}<span class="mono">{x}</span>{/each} alone{/if}{#if s.schedule.suspend_cron}{' '}· suspends cron jobs{/if}
          </p>
          {#if errorsOf(s).length}
            <ul class="mt-1.5 grid gap-1">
              {#each errorsOf(s) as [a, msg] (a)}<li class="text-[12.5px] text-bad"><span class="mono">{a}</span>: {msg} (retried)</li>{/each}
            </ul>
          {/if}
        </li>
      {/each}
    </ul>
  {:else if loaded && !open}
    <p class="mt-4 text-[13px] text-muted">No schedules: environments run until someone pauses them.</p>
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={save} novalidate>
      <div class="grid gap-4 sm:grid-cols-3">
        <Field label="Environment" id="es-env" error={tried ? err.env : ''}>
          {#if editing}<input id="es-env" class="input mono" value={editing} disabled />
          {:else}<select id="es-env" class="input mono" bind:value={env}>{#each free as e (e)}<option value={e}>{e}</option>{/each}</select>{/if}
        </Field>
        <Field label="Pause at (cron)" id="es-pause" error={tried ? err.pause : ''} hint="0 20 * * 1-5: weekdays 20:00; one per line">
          <textarea id="es-pause" class="input mono min-h-[38px]" rows="2" bind:value={pause} aria-invalid={tried && !!err.pause}></textarea>
        </Field>
        <Field label="Resume at (cron)" id="es-resume" error={tried ? err.resume : ''} hint="0 7 * * 1-5: weekdays 07:00">
          <textarea id="es-resume" class="input mono min-h-[38px]" rows="2" bind:value={resume} aria-invalid={tried && !!err.resume}></textarea>
        </Field>
      </div>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Time zone" id="es-tz" hint="IANA name; empty: UTC">
          <input id="es-tz" class="input mono" bind:value={tz} placeholder="Europe/Bratislava" />
        </Field>
        <Field label="Leave these apps alone" id="es-ex" hint="App names, comma separated">
          <input id="es-ex" class="input mono" bind:value={exclude} placeholder="docs, status" />
        </Field>
      </div>
      <label class="flex items-center gap-3 text-[13px]"><Toggle bind:checked={suspendCron} id="es-cron" label="Suspend cron" />Also suspend the apps' cron jobs while paused</label>
      <p class="text-[12.5px] text-muted">The entry in force applies within half a minute of saving: a schedule saved at night pauses the environment right away.</p>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save schedule'}</button>
      </div>
    </form>
  {/if}
</section>
