<script>
  // Right-sizing: each service's reserved CPU and memory against what its
  // busiest instance used over 7 or 14 days (the metrics history), with a
  // suggestion and Apply (a PATCH of the service, deployed like any
  // change). For one app (id) or a whole project (project).
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import AutoSizeFields from './form/AutoSizeFields.svelte'
  import { autoSizeForm, autoSizeBody, autoSizeError, autoSizeText } from '../lib/autosize.js'
  import { ago } from '../lib/format.js'
  import { plural } from '../lib/plural.js'
  import { loadPresets, presetLabel } from '../lib/sizes.js'

  let { id = '', project = '', onchange = () => {} } = $props()
  // environment/name of an app ID (project--environment--name).
  const appName = (a) => a.split('--').slice(1).join('/') || a
  let range = $state('7d')
  let r = $state(null)
  let error = $state(null)
  let all = $state(false)
  const load = () => (project ? api.projectRightsizing(project, range) : api.appRightsizing(id, range))
    .then((x) => { r = x; error = null }).catch((e) => { error = e; r = null })
  $effect(() => { id; project; range; load() })

  const rows = $derived((r?.services ?? []).filter((s) => all || !project || s.verdict === 'under' || s.verdict === 'over'))
  const hidden = $derived((r?.services?.length ?? 0) - rows.length)
  const tone = { under: 'text-bad', over: 'text-warn', ok: 'text-ok', unknown: 'text-faint' }
  const label = { under: 'Too small', over: 'Too big', ok: 'Fits', unknown: 'Not enough data' }
  const mb = (v) => (v >= 1024 ? `${(v / 1024).toFixed(v % 1024 ? 1 : 0)} GB` : `${v} MB`)
  const fmt = (v, mem) => (mem ? mb(v) : `${v} MHz`)
  const signed = (v, mem) => (v >= 0 ? `${fmt(v, mem)} less` : `${fmt(-v, mem)} more`)

  let pick = $state(null)
  let dlg = $state(false)
  let busy = $state(false)
  // The nearest size preset (#834) the dialog offers instead of the exact numbers.
  let presets = $state(null)
  $effect(() => { if (!dlg) { pick = null; presets = null } })
  $effect(() => {
    if (!pick?.preset || presets) return
    loadPresets(pick.app.split('--')[0]).then((x) => { presets = x })
  })
  const preset = $derived(presets?.presets?.find((x) => x.name === pick?.preset) ?? null)
  async function apply(asPreset = false) {
    busy = true
    try {
      let sv = { cpu: pick.cpu.suggested, memory_mb: pick.memory.suggested }
      // A bursting service (memory_max_mb) gets its limit from the peak too.
      if (pick.memory.suggested_max) sv.memory_max_mb = pick.memory.suggested_max
      if (asPreset && preset) {
        const burst = preset.memory_max_mb > preset.memory_mb && presets.memory_oversubscription === true
        sv = { cpu: preset.cpu, memory_mb: preset.memory_mb, memory_max_mb: burst ? preset.memory_max_mb : null }
      }
      await api.patchApp(pick.app, { services: { [pick.service]: sv } })
      toast(`${pick.service}: ${sv.cpu} MHz, ${mb(sv.memory_mb)}${sv.memory_max_mb ? ` (limit ${mb(sv.memory_max_mb)})` : ''}; deploying`)
      dlg = false
      await load()
      onchange()
    } catch (e) {
      toast(e.message, e.held ? 'ok' : 'bad', 6000)
      if (e.held) dlg = false
    } finally { busy = false }
  }

  // Self-adjusting size (auto_size): bounds set, changed or turned off.
  let auto = $state(null) // the service
  let autoOpen = $state(false)
  let bounds = $state({})
  const askAuto = (s) => { auto = s; bounds = autoSizeForm(s.auto_size, s.cpu.reserved, s.memory.reserved); autoOpen = true }
  const autoErr = $derived(auto && autoOpen ? autoSizeError(bounds, auto.cpu.reserved, auto.memory.reserved) : '')
  async function saveAuto(on) {
    busy = true
    try {
      // A merge patch: null drops bounds that were turned off.
      const z = on ? { min_memory_mb: null, max_memory_mb: null, min_cpu: null, max_cpu: null, ...autoSizeBody(bounds) } : null
      await api.patchApp(auto.app, { services: { [auto.service]: { auto_size: z } } })
      toast(on ? `${auto.service} adjusts its size: ${autoSizeText(autoSizeBody(bounds))}` : `${auto.service} keeps its size`)
      autoOpen = false
      await load()
      onchange()
    } catch (e) {
      toast(e.message, e.held ? 'ok' : 'bad', 6000)
      if (e.held) autoOpen = false
    } finally { busy = false }
  }
  const kindWord = { raised: 'Raised', lowered: 'Lowered', undone: 'Went back' }
</script>

<section class="card {project ? 'mt-6' : ''} p-5" aria-labelledby="h-rs-{id || project}">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="memory" class="size-5" /></span>
    <div class="row-text">
      <h2 id="h-rs-{id || project}" class="text-[15px] font-semibold">Right-sizing</h2>
      <p class="mt-0.5 text-[13px] text-muted">What each service reserves against what its busiest instance used: CPU at the 95th percentile, memory at its peak (a service with a memory limit: the reservation from typical use, the limit from the peak), plus headroom. Suggestions need a day of metrics history and speak up only when the change is worth a redeploy.</p>
    </div>
    <div class="flex rounded-lg border border-line p-0.5 text-[12.5px]" role="group" aria-label="Window">
      {#each ['7d', '14d'] as w (w)}
        <button type="button" class="rounded-md px-2.5 py-1 {range === w ? 'bg-surface-2 text-ink' : 'text-muted hover:text-ink'}" aria-pressed={range === w} onclick={() => (range = w)}>{w}</button>
      {/each}
    </div>
  </div>
  {#if error?.message?.includes('metrics history')}
    <p class="mt-3 text-[13px] text-muted">{error.message}</p>
  {:else if error}
    <ErrorState {error} retry={load} what="the sizing suggestions" compact class="mt-3" />
  {:else if r === null}
    <Skeleton kind="lines" rows={3} class="mt-4" />
  {:else}
    {#if r.savings.cpu || r.savings.memory_mb}
      <p class="mt-4 text-[13px]">Applying every suggestion: <strong class="tabular-nums">{signed(r.savings.cpu, false)}</strong> CPU and <strong class="tabular-nums">{signed(r.savings.memory_mb, true)}</strong> memory reserved{#if r.quota}{' '}(against the project quota){/if}.</p>
    {/if}
    <div class="mt-4 overflow-x-auto rounded-lg border border-line">
      <table class="w-full text-[13px]">
        <thead class="bg-surface-2 text-left text-[12px] text-muted">
          <tr>
            <th scope="col" class="px-3 py-2 font-medium">Service</th>
            <th scope="col" class="px-3 py-2 font-medium">CPU</th>
            <th scope="col" class="px-3 py-2 font-medium">Memory</th>
            <th scope="col" class="px-3 py-2 font-medium">Verdict</th>
            <th scope="col" class="px-3 py-2"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each rows as s (s.app + '/' + s.service)}
            <tr class="align-top">
              <td class="px-3 py-2">
                {#if project}<a class="text-accent hover:underline" href={href.app(s.app, 'metrics')}>{appName(s.app)}</a> / {/if}<span class="font-medium">{s.service}</span>
                <span class="block text-[11.5px] text-faint">{plural(s.count, 'instance')}{s.autoscaled ? ', autoscaled' : ''}{#if s.oom_kills}{' '}· <span class="text-bad">{s.oom_kills} OOM kills</span>{/if}</span>
              </td>
              {#each [[s.cpu, false], [s.memory, true]] as [x, mem], i (i)}
                <td class="px-3 py-2 tabular-nums max-sm:min-w-36">
                  {#if x.suggested !== x.reserved}
                    <span class="text-faint line-through">{fmt(x.reserved, mem)}</span> → <span class={tone[x.verdict]}>{fmt(x.suggested, mem)}</span>
                  {:else}{fmt(x.reserved, mem)}{/if}
                  {#if mem && x.reserved_max}
                    <span class="block text-[11.5px] text-muted">limit {#if x.suggested_max !== x.reserved_max}<span class="text-faint line-through">{mb(x.reserved_max)}</span> → <span class={tone[x.verdict]}>{mb(x.suggested_max)}</span>{:else}{mb(x.reserved_max)}{/if}</span>
                  {/if}
                  {#if s.verdict !== 'unknown'}<span class="block text-[11.5px] text-faint">busy {fmt(Math.round(x.busy), mem)} · peak {fmt(Math.round(x.peak), mem)}</span>{/if}
                </td>
              {/each}
              <td class="max-sm:min-w-52 px-3 py-2">
                <span class="chip {tone[s.verdict]}">{label[s.verdict]}</span>
                {#if s.auto_size}
                  <span class="chip" title="flotila sets the size within these bounds">Automatic {autoSizeText(s.auto_size)}</span>
                  {#if s.auto_state?.last}{@const l = s.auto_state.last}<span class="mt-0.5 block text-[11.5px] text-muted">{kindWord[l.kind]} {ago(l.at)} from {l.from_cpu} MHz, {mb(l.from_memory_mb)}: {l.reason}</span>{/if}
                  {#if s.auto_state?.error}<span class="mt-0.5 block text-[11.5px] text-bad">Not changed: {s.auto_state.error}</span>{/if}
                {/if}
                {#each [s.cpu, s.memory] as x, i (i)}{#if x.reason && (x.verdict !== 'unknown' || i === 0)}<span class="block text-[11.5px] text-muted">{x.reason}</span>{/if}{/each}
                {#if s.preset && s.preset !== s.current_preset}<span class="block text-[11.5px] text-muted">Size <span class="uppercase">{s.current_preset || 'custom'}</span> → <span class="font-medium uppercase text-ink">{s.preset}</span></span>{/if}
              </td>
              <td class="px-3 py-2 text-right">
                {#if !s.auto_size && (s.verdict === 'under' || s.verdict === 'over') && can.deploy(s.app)}
                  <button type="button" class="btn-outline h-7 px-2.5 text-[12px]" onclick={() => { pick = s; dlg = true }}><Icon name="check" class="size-3" />Apply</button>
                {/if}
                {#if can.deploy(s.app) && (s.auto_size || !s.memory.reserved_max && !s.autoscaled)}
                  <button type="button" class="btn-ghost h-7 px-2.5 text-[12px]" aria-label="{s.auto_size ? 'Change the automatic size of' : 'Adjust automatically:'} {s.service}" onclick={() => askAuto(s)}>{s.auto_size ? 'Change' : 'Automatic…'}</button>
                {/if}
              </td>
            </tr>
          {:else}
            <tr><td colspan="5" class="px-3 py-3 text-[12.5px] text-faint">{r.services.length ? 'Every service fits what it reserves.' : 'No services yet.'}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if project && (hidden || all)}
      <button type="button" class="mt-2 text-[12.5px] text-muted hover:text-ink" onclick={() => (all = !all)}>{all ? 'Only suggestions' : `Show ${hidden} more (fits or not enough data)`}</button>
    {/if}
    {#if r.errors}
      <p class="mt-2 text-[12.5px] text-bad">Not sized: {Object.entries(r.errors).map(([a, e]) => `${appName(a)} (${e})`).join('; ')}</p>
    {/if}
  {/if}
</section>

<Modal bind:open={dlg} title="Resize {pick?.service}">
  {#if pick}
    <p class="text-[13.5px] text-muted">The service's reservation becomes <strong class="text-ink">{pick.cpu.suggested} MHz</strong> CPU and <strong class="text-ink">{mb(pick.memory.suggested)}</strong> memory (now {pick.cpu.reserved} MHz and {mb(pick.memory.reserved)}){#if pick.memory.suggested_max}; it may use up to <strong class="text-ink">{mb(pick.memory.suggested_max)}</strong> (now {mb(pick.memory.reserved_max)}){/if}. The app deploys like any change{#if pick.autoscaled}; autoscaling keeps its counts{/if}.</p>
    {#if preset && preset.name !== pick.current_preset}<p class="mt-2 text-[12.5px] text-muted">Or the nearest size preset, <strong class="uppercase text-ink">{preset.name}</strong> ({presetLabel(preset)}), which holds the suggestion.</p>{/if}
    <div class="mt-5 flex justify-end gap-2">
      <button type="button" class="btn-ghost" onclick={() => (dlg = false)}>Cancel</button>
      {#if preset && preset.name !== pick.current_preset}<button type="button" class="btn-outline" disabled={busy} onclick={() => apply(true)} title={presetLabel(preset)}>Use size <span class="uppercase">{preset.name}</span></button>{/if}
      <button type="button" class="btn-primary" disabled={busy} onclick={() => apply()}>{busy ? 'Applying…' : 'Apply'}</button>
    </div>
  {/if}
</Modal>

<Modal bind:open={autoOpen} title="Automatic size of {auto?.service}">
  {#if auto}
    <p class="text-[13.5px] text-muted">flotila raises the memory when an instance runs out of it, and fits memory and CPU to the use at most once a day, within these bounds. A smaller size that fails is undone. Each change is a deploy; a service with volumes is only raised, after it ran out of memory.</p>
    <div class="mt-4"><AutoSizeFields bind:v={bounds} id="rs-auto" error={autoErr} /></div>
    <div class="mt-5 flex flex-wrap justify-end gap-2">
      {#if auto.auto_size}<button type="button" class="btn-ghost mr-auto" disabled={busy} onclick={() => saveAuto(false)}>Turn off</button>{/if}
      <button type="button" class="btn-ghost" onclick={() => (autoOpen = false)}>Cancel</button>
      <button type="button" class="btn-primary" disabled={busy || !!autoErr} onclick={() => saveAuto(true)}>{busy ? 'Saving…' : auto.auto_size ? 'Save' : 'Turn on'}</button>
    </div>
  {/if}
</Modal>
