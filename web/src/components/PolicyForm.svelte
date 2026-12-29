<script>
  // Create or edit an escalation policy (modal): levels paged in order
  // until someone acknowledges. onsaved(policy) after a save.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { onOpen } from '../lib/follow.svelte.js'

  // schedules: all visible schedules; users, channels: names ([] = type them).
  let { open = $bindable(false), policy = null, schedules = [], users = [], channels = [], onsaved = () => {} } = $props()

  let f = $state({ project: '', name: '', repeat: 0, levels: [] })
  let tried = $state(false)
  let saving = $state(false)
  const blankLevel = (first) => ({ delay_minutes: first ? 0 : 15, targets: [{ type: 'schedule', name: '' }] })
  onOpen(() => open, () => {
    const p = policy
    f = p
      ? { project: p.project, name: p.name, repeat: p.repeat ?? 0, levels: p.levels.map((l) => ({ delay_minutes: l.delay_minutes, targets: l.targets.map((t) => ({ ...t })) })) }
      : { project: fleet.projects[0]?.name ?? '', name: '', repeat: 0, levels: [blankLevel(true)] }
    tried = false
  })
  const projSchedules = $derived(schedules.filter((s) => s.project === f.project))
  const names = (type) => (type === 'schedule' ? projSchedules.map((s) => s.id) : type === 'user' ? users : channels)
  const errs = $derived.by(() => {
    const e = {}
    if (!f.project) e.project = 'Pick a project.'
    if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(f.name) || f.name.length > 30) e.name = 'Lowercase letters, digits and single dashes, at most 30.'
    f.levels.forEach((l, i) => {
      if (i && !(+l.delay_minutes >= 1 && +l.delay_minutes <= 1440)) e[`delay${i}`] = '1-1440 minutes.'
      if (!l.targets.length || l.targets.some((t) => !t.name)) e[`targets${i}`] = 'Pick whom to page.'
    })
    return e
  })

  async function save(ev) {
    ev?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { repeat: +f.repeat, levels: f.levels.map((l, i) => ({ delay_minutes: i ? +l.delay_minutes : 0, targets: l.targets.map((t) => ({ type: t.type, name: t.name.trim() })) })) }
    try {
      const p = await api.putPolicy(`${f.project}--${f.name}`, body)
      toast(policy ? `Saved ${f.name}` : `Policy ${f.name} created`)
      open = false
      onsaved(p)
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<Modal bind:open wide title={policy ? `Edit ${policy.name}` : 'New escalation policy'}>
  <form id="pol-form" class="grid gap-4" onsubmit={save} novalidate>
    <div class="grid gap-4 sm:grid-cols-3">
      <Field label="Project" id="p-proj" error={tried ? errs.project : ''}>
        <select id="p-proj" class="input" bind:value={f.project} disabled={!!policy}>
          {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
        </select>
      </Field>
      <Field label="Name" id="p-name" error={tried ? errs.name : ''}>
        <input id="p-name" class="input mono" bind:value={f.name} disabled={!!policy} placeholder="urgent" />
      </Field>
      <Field label="Start over" id="p-rep" hint="Times after the last level, 0-5.">
        <input id="p-rep" type="number" min="0" max="5" class="input w-20" bind:value={f.repeat} />
      </Field>
    </div>
    {#each f.levels as l, i (i)}
      <fieldset class="rounded-xl border border-line p-4">
        <legend class="px-1 text-[12.5px] font-medium">Level {i + 1}</legend>
        <div class="grid gap-3">
          {#if i}
            <Field label="After (minutes without an acknowledgement)" id="lv-delay-{i}" error={tried ? errs[`delay${i}`] : ''}>
              <input id="lv-delay-{i}" type="number" min="1" max="1440" class="input w-28" bind:value={l.delay_minutes} />
            </Field>
          {:else}
            <p class="text-[12.5px] text-muted">Paged as soon as the alert fires.</p>
          {/if}
          {#each l.targets as t, j (j)}
            <div class="flex flex-wrap items-center gap-2">
              <select class="input h-9 w-32" bind:value={t.type} aria-label="Target type" onchange={() => (t.name = '')}>
                <option value="schedule">Schedule</option><option value="user">User</option><option value="channel">Channel</option>
              </select>
              {#if names(t.type).length}
                <select class="input h-9 min-w-0 flex-1" bind:value={t.name} aria-label="Target">
                  <option value="">Pick…</option>
                  {#each names(t.type) as n (n)}<option value={n}>{t.type === 'schedule' ? n.replace('--', '/') : n}</option>{/each}
                </select>
              {:else}
                <input class="input mono h-9 min-w-0 flex-1" bind:value={t.name} aria-label="Target" placeholder={t.type === 'schedule' ? 'no schedules in this project yet' : t.type} />
              {/if}
              {#if l.targets.length > 1}<button type="button" class="btn-ghost h-9 px-2" aria-label="Remove target" onclick={() => l.targets.splice(j, 1)}><Icon name="x" class="size-3" /></button>{/if}
            </div>
          {/each}
          {#if tried && errs[`targets${i}`]}<p class="text-[12px] text-bad">{errs[`targets${i}`]}</p>{/if}
          <div class="flex justify-between">
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => l.targets.push({ type: 'user', name: '' })}><Icon name="plus" class="size-3" />Add target</button>
            {#if f.levels.length > 1}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => f.levels.splice(i, 1)}><Icon name="x" class="size-3" />Remove level</button>{/if}
          </div>
        </div>
      </fieldset>
    {/each}
    <div><button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => f.levels.push(blankLevel(false))}><Icon name="plus" class="size-3" />Add level</button></div>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="pol-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save policy'}</button>
  {/snippet}
</Modal>
