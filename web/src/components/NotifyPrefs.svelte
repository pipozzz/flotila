<script>
  // The caller's personal notifications (GET/PUT /api/me/notifications):
  // events of projects they see, sent to their email or contact methods,
  // held during quiet hours (alerts where they are on call go through).
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // The events most people want first; the rest under "More events".
  const common = [
    ['deploy_failed', 'Deploy failed'], ['deploy_succeeded', 'Deploy succeeded'], ['build_failed', 'Build failed'],
    ['alerts', 'Alerts (incidents)'], ['approval_requested', 'Approval waiting for me'], ['approval_partial', 'Approval partly given, waiting for more'], ['access_requested', 'Access request waiting for me'],
  ]
  const mine = ['deploy_failed', 'deploy_succeeded', 'deploy_verified', 'deploy_rolled_back']
  const zones = (() => { try { return Intl.supportedValuesOf('timeZone') } catch { return ['UTC'] } })()
  const kindName = { email: 'Email', slack: 'Slack', discord: 'Discord', teams: 'Teams', telegram: 'Telegram', ntfy: 'ntfy', webhook: 'Webhook', pagerduty: 'PagerDuty', mattermost: 'Mattermost', googlechat: 'Google Chat', gotify: 'Gotify', pushover: 'Pushover', matrix: 'Matrix', opsgenie: 'Opsgenie' }

  let view = $state(null)
  let subs = $state([])
  let quiet = $state({ on: false, from: '22:00', to: '07:00', time_zone: 'UTC' })
  let error = $state(null)
  let saving = $state(false)
  let more = $state({})

  function load(v) {
    view = v
    subs = (v.subscriptions ?? []).map((s) => ({ ...s, events: [...s.events], via: [...(s.via ?? [])] }))
    quiet = v.quiet ? { on: true, ...v.quiet, time_zone: v.quiet.time_zone || 'UTC' }
      : { on: false, from: '22:00', to: '07:00', time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' }
  }
  const fetchPrefs = () => api.myNotifications().then((v) => { load(v); error = null }).catch((e) => { error = e })
  fetchPrefs()

  const vias = $derived(view ? [['email', 'My email'], ['contacts', 'All contact methods'],
    ...view.contacts.map((k, i) => [`contact-${i + 1}`, `Contact ${i + 1}: ${kindName[k] ?? k}`])] : [])
  const others = $derived(view ? view.events.filter((e) => !common.some(([v]) => v === e)) : [])
  const toggle = (list, v) => { const i = list.indexOf(v); i >= 0 ? list.splice(i, 1) : list.push(v) }
  const add = () => subs.push({ project: fleet.projects[0]?.name ?? '*', events: ['deploy_failed'], only_mine: true, via: ['email'] })

  async function save(ev) {
    ev.preventDefault()
    saving = true
    try {
      const body = { subscriptions: subs.map((s) => ({ project: s.project, events: s.events, only_mine: !!s.only_mine, via: s.via })) }
      if (quiet.on) body.quiet = { from: quiet.from, to: quiet.to, time_zone: quiet.time_zone }
      load(await api.putMyNotifications(body))
      toast('Notification preferences saved')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<form class="card mt-6 p-6" onsubmit={save} novalidate aria-labelledby="h-notify">
  <h2 id="h-notify" class="text-[15px] font-semibold">Notifications</h2>
  <p class="mt-1 text-[13px] text-muted">Events you want to hear about yourself, besides the team's channels. Only projects you can see; approvals and access requests only when you may decide them.</p>
  {#if error}<ErrorState {error} retry={fetchPrefs} what="your notification preferences" compact class="mt-3" />
  {:else if !view}<Skeleton kind="lines" rows={4} class="mt-4" />{/if}
  {#if view}
    {#if !view.email}
      <p class="mt-3 rounded-lg border border-line bg-surface-2 px-3 py-2 text-[12.5px] text-muted">"My email" reaches nobody yet: add an email contact method above (or sign in through SSO with an email address).</p>
    {/if}
    <div class="mt-4 grid gap-3">
      {#each subs as s, i (i)}
        <div class="rounded-xl border border-line p-4">
          <div class="grid gap-3 sm:grid-cols-[12rem_1fr_auto] sm:items-end">
            <Field label="Project" id="np-proj-{i}">
              <select id="np-proj-{i}" class="input" bind:value={s.project}>
                <option value="*">Every project</option>
                {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
              </select>
            </Field>
            <fieldset>
              <legend class="mb-1.5 text-[12.5px] font-medium">Send to</legend>
              <div class="flex flex-wrap gap-x-4 gap-y-1.5 text-[13px]">
                {#each vias as [v, l] (v)}
                  <label class="flex items-center gap-1.5"><input type="checkbox" checked={s.via.includes(v)} onchange={() => toggle(s.via, v)} />{l}</label>
                {/each}
              </div>
            </fieldset>
            <button type="button" class="btn-ghost h-9 px-2 text-bad" aria-label="Remove subscription {i + 1}" onclick={() => subs.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
          </div>
          <fieldset class="mt-3">
            <legend class="mb-1.5 text-[12.5px] font-medium">Events</legend>
            <div class="flex flex-wrap gap-x-4 gap-y-1.5 text-[13px]">
              {#each common as [v, l] (v)}
                <label class="flex items-center gap-1.5"><input type="checkbox" checked={s.events.includes(v)} onchange={() => toggle(s.events, v)} />{l}</label>
              {/each}
              <button type="button" class="text-[12.5px] text-accent hover:underline" aria-expanded={!!more[i]} onclick={() => (more[i] = !more[i])}>{more[i] ? 'Fewer events' : `More events${s.events.some((e) => others.includes(e)) ? ` (${s.events.filter((e) => others.includes(e)).length})` : ''}`}</button>
            </div>
            {#if more[i]}
              <div class="mt-2 flex flex-wrap gap-x-4 gap-y-1.5 text-[12.5px]">
                {#each others as v (v)}
                  <label class="mono flex items-center gap-1.5"><input type="checkbox" checked={s.events.includes(v)} onchange={() => toggle(s.events, v)} />{v}</label>
                {/each}
              </div>
            {/if}
          </fieldset>
          {#if s.events.some((e) => mine.includes(e))}
            <label class="mt-3 flex items-center gap-1.5 text-[13px]"><input type="checkbox" bind:checked={s.only_mine} />Deploys only when I started them</label>
          {/if}
        </div>
      {:else}
        <p class="text-[13px] text-faint">No subscriptions: you hear only from the channels you are in.</p>
      {/each}
    </div>
    {#if subs.length < 20}<button type="button" class="btn-outline mt-3 h-9 text-[12.5px]" onclick={add}><Icon name="plus" class="size-3" />Add subscription</button>{/if}

    <div class="mt-5 rounded-xl border border-line p-4">
      <label class="flex items-center gap-1.5 text-[13px] font-medium"><input type="checkbox" bind:checked={quiet.on} />Quiet hours</label>
      <p class="mt-1 text-[12.5px] text-muted">Notices are held and sent as one summary when they end. Alerts of a project where you are on call come through anyway.</p>
      {#if quiet.on}
        <div class="mt-3 grid gap-3 sm:grid-cols-3">
          <Field label="From" id="np-from"><input id="np-from" class="input" type="time" bind:value={quiet.from} /></Field>
          <Field label="To" id="np-to"><input id="np-to" class="input" type="time" bind:value={quiet.to} /></Field>
          <Field label="Time zone" id="np-tz">
            <select id="np-tz" class="input" bind:value={quiet.time_zone}>
              {#if !zones.includes(quiet.time_zone)}<option value={quiet.time_zone}>{quiet.time_zone}</option>{/if}
              {#each zones as z (z)}<option value={z}>{z}</option>{/each}
            </select>
          </Field>
        </div>
      {/if}
    </div>
    <div class="mt-4 flex justify-end"><button class="btn-primary h-9" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button></div>
  {/if}
</form>
