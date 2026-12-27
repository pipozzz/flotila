<script>
  // A project's quota and usage: what its apps and databases reserve
  // against the limits, what runs now (metrics), per environment; admins
  // edit the limits.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet, refresh } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { bytes } from '../lib/format.js'

  let { project } = $props()
  let u = $state(null)
  let error = $state('')
  const load = () => api.projectUsage(project).then((r) => { u = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    project
    load()
    const t = setInterval(() => !document.hidden && load(), 30000)
    return () => clearInterval(t)
  })

  const dims = [
    { key: 'cpu', label: 'CPU', unit: 'MHz' },
    { key: 'memory_mb', label: 'Memory', unit: 'MB' },
    { key: 'apps', label: 'Apps', unit: '' },
    { key: 'databases', label: 'Databases and services', unit: '' },
    { key: 'volumes', label: 'Volumes', unit: '' },
    { key: 'volume_gb', label: 'Volume size', unit: 'GB' },
    { key: 'gpus', label: 'GPUs', unit: '' },
  ]
  const GiB = 1024 ** 3
  // volume_gb is measured (every hour), not reserved: the volumes' sizes.
  const val = (r, key) => (key === 'volume_gb' ? (r.volume_bytes ?? 0) / GiB : (r[key] ?? 0))
  const fmt = (v, unit) =>
    unit === 'GB' ? `${+v.toFixed(v && v < 10 ? 2 : 1)} GB` : unit === 'MB' && v >= 1024 ? `${(v / 1024).toFixed(v % 1024 ? 1 : 0)} GB` : `${v}${unit ? ' ' + unit : ''}`
  const pct = (v, lim) => Math.min(100, Math.round((100 * v) / lim))
  const tone = (v, lim) => (v > lim ? 'bg-bad' : v >= 0.9 * lim ? 'bg-warn' : 'bg-accent')
  // The volume size quota: refused new volumes at 100%, a warning from 90%.
  const volLim = $derived(u?.quota?.volume_gb || 0)
  const volNow = $derived(u ? val(u.reserved, 'volume_gb') : 0)
  const envs = $derived(u ? Object.entries(u.environments).sort(([a], [b]) => a.localeCompare(b)) : [])

  let open = $state(false)
  let q = $state({})
  let busy = $state(false)
  function edit() {
    q = Object.fromEntries(dims.map((d) => [d.key, u.quota?.[d.key] || '']))
    open = true
  }
  async function save(e) {
    e?.preventDefault()
    busy = true
    try {
      const quota = Object.fromEntries(dims.map((d) => [d.key, Number(q[d.key]) || 0]))
      // The server replaces the project: send the rest as it is.
      const p = fleet.projects.find((x) => x.name === project)
      await api.putProject(project, { description: p?.description ?? '', environments: [...(p?.environments ?? [])], previews: p?.previews ?? null, quota }, p?.etag)
      await Promise.all([load(), refresh()])
      toast(Object.values(quota).some(Boolean) ? 'Quota saved' : 'Quota removed')
      open = false
    } catch (e) {
      if (e.conflict) { await refresh(); toast('The project was changed meanwhile and is reloaded: check the limits and save again', 'bad', 8000) }
      else toast(e.message, 'bad')
    } finally { busy = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-usage">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="cpu" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-usage" class="text-[15px] font-semibold">Quota and usage</h2>
      <p class="mt-0.5 text-[13px] text-muted">What the project's apps and databases reserve in Nomad: every instance (an autoscaled service at its max) and every database, and what their volumes hold (measured hourly). A save that grows past a limit is refused; lowering a limit stops nothing that runs.</p>
    </div>
    {#if u && can.admin()}<button type="button" class="btn-ghost border border-line" onclick={edit}><Icon name="settings" class="size-3.5" />{u.quota ? 'Edit quota' : 'Set quota'}</button>{/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if u}
    {#if volLim && volNow >= 0.9 * volLim}
      <p role="status" class="mt-4 rounded-lg border px-3 py-2 text-[12.5px] {volNow >= volLim ? 'border-bad/40 bg-bad/5 text-bad' : 'border-warn/40 bg-warn/5 text-warn'}">
        <Icon name="alert" class="mr-1 inline size-3.5" />The volumes hold {fmt(volNow, 'GB')} of the {volLim} GB quota ({Math.round((100 * volNow) / volLim)}%).
        {volNow >= volLim ? 'New volumes are refused until it is under; existing services keep running.' : 'At the limit new volumes are refused.'}
      </p>
    {/if}
    <dl class="mt-5 grid gap-3 sm:grid-cols-3 lg:grid-cols-6">
      {#each dims as d (d.key)}
        {@const v = val(u.reserved, d.key)}
        {@const lim = u.quota?.[d.key]}
        <div class="rounded-lg border border-line p-3">
          <dt class="text-[12px] text-muted">{d.label}</dt>
          <dd class="mt-1 text-[16px] font-semibold tabular-nums {lim && v > lim ? 'text-bad' : ''}">{fmt(v, d.unit)}<span class="text-[12px] font-normal text-faint">{lim ? ` of ${fmt(lim, d.unit)}` : ' · no limit'}</span></dd>
          {#if lim}
            <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="{d.label} reserved of the limit" aria-valuemin="0" aria-valuemax={lim} aria-valuenow={v}>
              <div class="h-full rounded-full {tone(v, lim)}" style="width: {pct(v, lim)}%"></div>
            </div>
          {/if}
          {#if u.running && (d.key === 'cpu' || d.key === 'memory_mb')}<p class="mt-1.5 text-[11.5px] text-faint">running now {fmt(u.running[d.key], d.unit)}</p>{/if}
          {#if d.key === 'volumes' && u.reserved.volumes_sized}<p class="mt-1.5 text-[11.5px] text-faint">holding {bytes(u.reserved.volume_bytes)}{u.reserved.volumes_sized < u.reserved.volumes ? ` (${u.reserved.volumes_sized} measured)` : ''}</p>{/if}
          {#if d.key === 'volume_gb'}<p class="mt-1.5 text-[11.5px] text-faint">measured hourly{(u.reserved.volumes_sized ?? 0) < u.reserved.volumes ? `; ${u.reserved.volumes - (u.reserved.volumes_sized ?? 0)} not measured yet (count 0)` : ''}</p>{/if}
        </div>
      {/each}
    </dl>
    {#if u.running_error}<p class="mt-2 text-[12px] text-faint">What runs now needs the metrics (Components → Autoscaler and metrics).</p>{/if}
    {#if envs.length}
      <div class="mt-4 overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="py-1.5 pr-3 font-medium">Environment</th><th class="pr-3 font-medium">CPU</th><th class="pr-3 font-medium">Memory</th><th class="pr-3 font-medium">Apps</th><th class="pr-3 font-medium">Databases and services</th><th class="pr-3 font-medium">Volumes</th><th class="pr-3 font-medium">Volume size</th><th class="font-medium">Running CPU / memory</th></tr></thead>
          <tbody class="tabular-nums">
            {#each envs as [e, x] (e)}
              <tr class="border-t border-line">
                <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={href.env(project, e)}>{e}</a></td>
                <td class="pr-3">{fmt(x.reserved.cpu, 'MHz')}</td><td class="pr-3">{fmt(x.reserved.memory_mb, 'MB')}</td>
                <td class="pr-3">{x.reserved.apps}</td><td class="pr-3">{x.reserved.databases}</td><td class="pr-3">{x.reserved.volumes}</td>
                <td class="pr-3">{x.reserved.volumes_sized ? bytes(x.reserved.volume_bytes) : '—'}{#if volLim && x.reserved.volume_bytes}<span class="text-faint"> · {Math.round((100 * val(x.reserved, 'volume_gb')) / volLim)}% of quota</span>{/if}</td>
                <td class="text-faint">{x.running ? `${fmt(x.running.cpu, 'MHz')} / ${fmt(x.running.memory_mb, 'MB')}` : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if u.volumes?.some((v) => v.bytes != null)}
      {@const top = u.volumes.filter((v) => v.bytes != null).slice(0, 5)}
      <div class="mt-4">
        <h3 class="text-[12.5px] font-medium text-muted">Largest volumes <span class="font-normal text-faint">(measured every hour)</span></h3>
        <ul class="mt-1.5 divide-y divide-line text-[12.5px]">
          {#each top as v (v.name)}
            <li class="flex items-center gap-3 py-1.5">
              <a class="mono min-w-0 flex-1 truncate text-accent hover:underline" href={v.kind === 'app' ? href.app(v.owner) : href.db(v.owner)}>{v.owner.split('--').slice(1).join('/')}{v.volume ? ` · ${v.service}/${v.volume}` : v.member ? ` · member ${v.member}` : ''}</a>
              <span class="text-faint">{v.node}</span>
              {#if v.growth_per_day > 0}<span class="tabular-nums text-warn">+{bytes(v.growth_per_day)}/day</span>{/if}
              <span class="w-20 text-right font-medium tabular-nums">{bytes(v.bytes)}</span>
            </li>
          {/each}
        </ul>
      </div>
    {/if}
  {:else if !error}
    <div class="mt-5 h-20 animate-pulse rounded-lg bg-surface-2"></div>
  {/if}
</section>

<Modal bind:open title="Quota of {project}">
  <form id="quota-form" class="grid gap-3 sm:grid-cols-2" onsubmit={save} novalidate>
    {#each dims as d (d.key)}
      <Field label="{d.label}{d.unit ? ` (${d.unit})` : ''}" id="q-{d.key}" hint={u ? `${d.key === 'volume_gb' ? 'Measured' : 'Reserved'} now: ${fmt(val(u.reserved, d.key), d.unit)}` : ''}>
        <input id="q-{d.key}" class="input mono" type="number" min="0" bind:value={q[d.key]} placeholder="no limit" />
      </Field>
    {/each}
  </form>
  <p class="mt-3 text-[12.5px] text-muted">Empty or 0: no limit. Volume size is the sum of the volumes' sizes as measured every hour (one not measured yet counts 0): at the limit new volumes are refused, existing ones keep running and growing.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="quota-form" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
