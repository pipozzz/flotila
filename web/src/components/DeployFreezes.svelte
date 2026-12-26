<script>
  // Project settings: deploy freeze windows (recurring or once). While one
  // lasts, deployers' changes in its environments are refused, or wait for
  // an approval in a protected environment; admins override explicitly.
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import { windowText, untilText, durationRe } from '../lib/freeze.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, save } = $props() // save(freezes, message)
  const envs = $derived(p.environments.filter((e) => !/^(pr-\d+$|br-)/.test(e)))
  const list = $derived(p.freezes ?? [])

  let open = $state(false)
  let kind = $state('recurring')
  let sel = $state([])
  let cron = $state('0 16 * * 5')
  let duration = $state('64h')
  let tz = $state(Intl.DateTimeFormat().resolvedOptions().timeZone || '')
  let from = $state('')
  let until = $state('')
  let reason = $state('')
  let tried = $state(false)
  let busy = $state(false)

  const err = $derived.by(() => {
    if (kind === 'recurring') {
      if (cron.trim().split(/\s+/).length !== 5) return { cron: 'Five cron fields, e.g. 0 16 * * 5 (Fridays 16:00).' }
      if (!durationRe.test(duration.trim()) || !duration.trim()) return { duration: 'Hours and minutes, e.g. 64h or 1h30m (at most 744h).' }
      return {}
    }
    if (!from || !until) return { until: 'When it starts and ends.' }
    if (new Date(until) <= new Date(from)) return { until: 'The end comes after the start.' }
    return {}
  })

  function reset() { kind = 'recurring'; sel = []; cron = '0 16 * * 5'; duration = '64h'; from = ''; until = ''; reason = ''; tried = false }

  async function add(e) {
    e.preventDefault()
    tried = true
    if (Object.keys(err).length) return
    const f = kind === 'recurring'
      ? { cron: cron.trim(), duration: duration.trim(), ...(tz.trim() ? { time_zone: tz.trim() } : {}) }
      : { from: new Date(from).toISOString(), until: new Date(until).toISOString() }
    if (sel.length) f.environments = [...sel]
    if (reason.trim()) f.reason = reason.trim()
    busy = true
    try { await save([...list, f], 'Freeze window added'); open = false; reset() } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  async function remove(i) {
    busy = true
    try { await save(list.filter((_, j) => j !== i), 'Freeze window removed') } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  const toggleEnv = (e) => (sel = sel.includes(e) ? sel.filter((x) => x !== e) : [...sel, e])
</script>

<section class="card mt-6 p-5" aria-labelledby="h-freeze">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="lock" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1">
        <h2 id="h-freeze" class="text-[15px] font-semibold">Deploy freezes</h2>
        <HelpLink key="card.freezes" />
      </div>
      <p class="mt-0.5 text-[13px] text-muted">Windows when nothing ships: a weekend, a launch, the holidays. While one lasts, a deployer's change in its environments is refused (in a protected environment it waits for an approval, which only admins give then); rollouts and watches wait before their next batch and pushed builds deploy when it ends. Admins override it explicitly, and the audit log records it.</p>
    </div>
    {#if !open}<button type="button" class="btn-outline h-8 shrink-0" onclick={() => (open = true)}><Icon name="plus" class="size-3.5" />Add window</button>{/if}
  </div>

  {#if envs.some((e) => p.frozen?.[e])}
    <ul class="mt-4 grid gap-1.5">
      {#each envs.filter((e) => p.frozen?.[e]) as e (e)}
        <li class="flex items-center gap-2 rounded-lg bg-warn/10 px-3 py-2 text-[13px] text-warn"><Icon name="lock" class="size-3.5" /><span><span class="mono font-medium">{e}</span> is frozen until {untilText(p.frozen[e].until)}{#if p.frozen[e].reason}{' '}({p.frozen[e].reason}){/if}</span></li>
      {/each}
    </ul>
  {/if}

  {#if list.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as f, i (i)}
        <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <Icon name={f.cron ? 'rotate' : 'clock'} class="size-4 text-muted" />
          <div class="min-w-0 flex-1">
            <p class="text-[13.5px] font-medium">{windowText(f)}</p>
            <p class="text-[12.5px] text-muted">
              {#if f.environments?.length}{#each f.environments as e, k (e)}{k ? ', ' : ''}<span class="mono">{e}</span>{/each}{:else}all environments{/if}{#if f.reason}{' '}· {f.reason}{/if}
            </p>
          </div>
          <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={busy} onclick={() => remove(i)} aria-label="Remove the window {windowText(f)}"><Icon name="x" class="size-3.5" />Remove</button>
        </li>
      {/each}
    </ul>
  {:else if !open}
    <p class="mt-4 text-[13px] text-muted">No freeze windows: deploys go out any time.</p>
  {/if}

  {#if envs.some((e) => p.next_freeze?.[e] && !p.frozen?.[e])}
    {@const next = envs.filter((e) => p.next_freeze?.[e] && !p.frozen?.[e]).sort((a, b) => Date.parse(p.next_freeze[a].start) - Date.parse(p.next_freeze[b].start))[0]}
    <p class="mt-2 text-[12.5px] text-muted">Next: <span class="mono">{next}</span> from {untilText(p.next_freeze[next].start)} to {untilText(p.next_freeze[next].until)}.</p>
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={add} novalidate>
      <Choice label="Kind of window" bind:value={kind} options={[
        { value: 'recurring', title: 'Recurring', sub: 'Starts on a cron schedule, lasts a set time', icon: 'rotate' },
        { value: 'once', title: 'Once', sub: 'A date range: a launch, the holidays', icon: 'clock' }]} />
      {#if kind === 'recurring'}
        <div class="grid gap-4 sm:grid-cols-3">
          <Field label="Starts (cron)" id="fz-cron" error={tried ? err.cron : ''} hint="0 16 * * 5: Fridays 16:00">
            <input id="fz-cron" class="input mono" bind:value={cron} aria-invalid={tried && !!err.cron} />
          </Field>
          <Field label="Lasts" id="fz-dur" error={tried ? err.duration : ''} hint="64h: until Monday 08:00">
            <input id="fz-dur" class="input mono" bind:value={duration} aria-invalid={tried && !!err.duration} />
          </Field>
          <Field label="Time zone" id="fz-tz" hint="IANA name; empty: UTC">
            <input id="fz-tz" class="input mono" bind:value={tz} placeholder="Europe/Bratislava" />
          </Field>
        </div>
      {:else}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="From" id="fz-from"><input id="fz-from" type="datetime-local" class="input" bind:value={from} /></Field>
          <Field label="Until" id="fz-until" error={tried ? err.until : ''}><input id="fz-until" type="datetime-local" class="input" bind:value={until} aria-invalid={tried && !!err.until} /></Field>
        </div>
      {/if}
      <fieldset>
        <legend class="label">Environments <span class="font-normal normal-case text-muted">(none checked: all)</span></legend>
        <div class="mt-2 flex flex-wrap gap-2">
          {#each envs as e (e)}
            <label class="chip cursor-pointer gap-1.5 {sel.includes(e) ? '!border-accent !text-ink' : ''}"><input type="checkbox" class="accent-[var(--color-accent)]" checked={sel.includes(e)} onchange={() => toggleEnv(e)} /><span class="mono">{e}</span></label>
          {/each}
        </div>
      </fieldset>
      <Field label="Reason" id="fz-reason" hint="Shown to whoever runs into the freeze.">
        <input id="fz-reason" class="input" bind:value={reason} maxlength="200" placeholder="weekend" />
      </Field>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={() => { open = false; reset() }}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Add window'}</button>
      </div>
    </form>
  {/if}
</section>
