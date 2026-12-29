<script>
  // Create or edit an on-call schedule (modal): layers of rotations, a
  // later layer winning where it applies. onsaved(schedule) after a save.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { weekdays, toLocalInput, fromLocalInput, browserZone } from '../lib/oncall.js'
  import { onOpen } from '../lib/follow.svelte.js'

  // schedule: the one to edit (null = new); users: names to pick from
  // ([] = type them).
  let { open = $bindable(false), schedule = null, users = [], onsaved = () => {} } = $props()

  const blankLayer = () => ({ name: '', users: [], usersText: '', start: toLocalInput(), rotation_days: 7, days: [], from: '', to: '', hours: false })
  let f = $state({ project: '', name: '', time_zone: '', layers: [] })
  let tried = $state(false)
  let saving = $state(false)
  onOpen(() => open, () => {
    const sc = schedule
    f = sc
      ? { project: sc.project, name: sc.name, time_zone: sc.time_zone ?? '', layers: (sc.layers ?? []).map((l) => ({
          name: l.name ?? '', users: [...l.users], usersText: l.users.join(', '), start: toLocalInput(l.start), rotation_days: l.rotation_days ?? 7,
          days: [...(l.days ?? [])], from: l.from ?? '', to: l.to ?? '', hours: !!l.from })) }
      : { project: fleet.projects[0]?.name ?? '', name: '', time_zone: browserZone(), layers: [blankLayer()] }
    tried = false
  })
  const layerUsers = (l) => (users.length ? l.users : l.usersText.split(/[\s,]+/).filter(Boolean))
  const errs = $derived.by(() => {
    const e = {}
    if (!f.project) e.project = 'Pick a project.'
    if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(f.name) || f.name.length > 30) e.name = 'Lowercase letters, digits and single dashes, at most 30.'
    f.layers.forEach((l, i) => {
      if (!layerUsers(l).length) e[`users${i}`] = 'At least one person.'
      if (!l.start) e[`start${i}`] = 'When the first turn starts.'
      if (!(+l.rotation_days >= 1 && +l.rotation_days <= 365)) e[`rot${i}`] = '1-365 days.'
      if (l.hours && (!/^\d\d:\d\d$/.test(l.from) || !/^\d\d:\d\d$/.test(l.to))) e[`hours${i}`] = 'Both times, HH:MM.'
    })
    if (!f.layers.length) e.layers = 'At least one layer.'
    return e
  })
  const toggle = (arr, v) => (arr.includes(v) ? arr.filter((x) => x !== v) : [...arr, v])

  async function save(ev) {
    ev?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = {
      time_zone: f.time_zone.trim(),
      layers: f.layers.map((l) => ({ name: l.name.trim() || undefined, users: layerUsers(l), start: fromLocalInput(l.start), rotation_days: +l.rotation_days,
        days: l.days.length ? weekdays.filter((d) => l.days.includes(d)) : undefined, from: l.hours ? l.from : undefined, to: l.hours ? l.to : undefined })),
      overrides: schedule?.overrides ?? [],
    }
    try {
      const sc = await api.putSchedule(`${f.project}--${f.name}`, body)
      toast(schedule ? `Saved ${f.name}` : `Schedule ${f.name} created`)
      open = false
      onsaved(sc)
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<Modal bind:open wide title={schedule ? `Edit ${schedule.name}` : 'New schedule'}>
  <form id="sched-form" class="grid gap-4" onsubmit={save} novalidate>
    <div class="grid gap-4 sm:grid-cols-3">
      <Field label="Project" id="s-proj" error={tried ? errs.project : ''}>
        <select id="s-proj" class="input" bind:value={f.project} disabled={!!schedule}>
          {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
        </select>
      </Field>
      <Field label="Name" id="s-name" error={tried ? errs.name : ''}>
        <input id="s-name" class="input mono" bind:value={f.name} disabled={!!schedule} placeholder="primary" />
      </Field>
      <Field label="Time zone" id="s-tz" hint="For layer days and hours.">
        <input id="s-tz" class="input mono" bind:value={f.time_zone} placeholder="UTC" />
      </Field>
    </div>
    <p class="text-[12.5px] text-muted">People take turns in each layer. Where several layers apply, the lowest one in the list wins; overrides win over all of them.</p>
    {#each f.layers as l, i (i)}
      <fieldset class="rounded-xl border border-line p-4">
        <legend class="px-1 text-[12.5px] font-medium">Layer {i + 1}</legend>
        <div class="grid gap-3">
          <div class="grid gap-3 sm:grid-cols-3">
            <Field label="Name" id="l-name-{i}" optional><input id="l-name-{i}" class="input" bind:value={l.name} placeholder="layer {i + 1}" /></Field>
            <Field label="First turn starts" id="l-start-{i}" error={tried ? errs[`start${i}`] : ''}><input id="l-start-{i}" type="datetime-local" class="input" bind:value={l.start} /></Field>
            <Field label="Turn length (days)" id="l-rot-{i}" error={tried ? errs[`rot${i}`] : ''}>
              <div class="flex gap-1.5">
                <input id="l-rot-{i}" type="number" min="1" max="365" class="input w-20" bind:value={l.rotation_days} />
                <button type="button" class="btn-ghost h-9 px-2 text-[12px] {+l.rotation_days === 1 ? 'text-accent' : ''}" onclick={() => (l.rotation_days = 1)}>Daily</button>
                <button type="button" class="btn-ghost h-9 px-2 text-[12px] {+l.rotation_days === 7 ? 'text-accent' : ''}" onclick={() => (l.rotation_days = 7)}>Weekly</button>
              </div>
            </Field>
          </div>
          <Field label="People, in turn order" id="l-users-{i}" error={tried ? errs[`users${i}`] : ''}>
            {#if users.length}
              <div id="l-users-{i}" class="flex flex-wrap gap-2" role="group" aria-label="People">
                {#each users as u (u)}
                  {@const on = l.users.includes(u)}
                  <button type="button" aria-pressed={on} onclick={() => (l.users = toggle(l.users, u))}
                    class="inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] {on ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted hover:border-line-strong'}">{#if on}<span class="font-semibold">{l.users.indexOf(u) + 1}</span>{/if}{u}</button>
                {/each}
              </div>
            {:else}
              <input id="l-users-{i}" class="input mono" bind:value={l.usersText} placeholder="ana, ben" />
            {/if}
          </Field>
          <div>
            <p class="mb-1.5 text-[13px] font-medium">Days <span class="text-[11.5px] font-normal text-faint">none picked: every day</span></p>
            <div class="flex flex-wrap gap-1.5" role="group" aria-label="Days">
              {#each weekdays as d (d)}
                <button type="button" aria-pressed={l.days.includes(d)} onclick={() => (l.days = toggle(l.days, d))}
                  class="rounded-md border px-2.5 py-1 text-[12px] capitalize {l.days.includes(d) ? 'border-accent bg-accent/10 text-accent' : 'border-line text-muted'}">{d}</button>
              {/each}
            </div>
          </div>
          <div class="flex flex-wrap items-end gap-3">
            <label class="flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={l.hours} />Only some hours</label>
            {#if l.hours}
              <label class="flex items-center gap-1.5 text-[12.5px] text-muted">from <input type="time" class="input h-8 w-28" bind:value={l.from} /></label>
              <label class="flex items-center gap-1.5 text-[12.5px] text-muted">to <input type="time" class="input h-8 w-28" bind:value={l.to} /></label>
              <span class="text-[12px] text-faint">{l.from && l.to && l.to <= l.from ? 'past midnight' : ''}</span>
            {/if}
          </div>
          {#if tried && errs[`hours${i}`]}<p class="text-[12px] text-bad">{errs[`hours${i}`]}</p>{/if}
          {#if f.layers.length > 1}
            <div class="flex justify-end"><button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => f.layers.splice(i, 1)}><Icon name="x" class="size-3" />Remove layer</button></div>
          {/if}
        </div>
      </fieldset>
    {/each}
    <div><button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => f.layers.push(blankLayer())}><Icon name="plus" class="size-3" />Add layer</button></div>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="sched-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save schedule'}</button>
  {/snippet}
</Modal>
