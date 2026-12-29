<script>
  import { plural } from '../lib/plural.js'
  // Project page: idle apps. Apps nobody uses over the project's window
  // (idle_days, default 14): no edge requests but from bots, no deploy and
  // low CPU, with what each costs a month and what to do (sleep_after,
  // pause, delete). A signal whose source is missing (central logs, the
  // metrics history) is unknown: such an app is listed as unknown, never
  // idle. Pause is one click (resume on the app page).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(idle_days, message)
  const project = $derived(p.name)
  let r = $state(null)
  let error = $state('')
  let all = $state(false)
  const load = () => api.idleApps(project).then((x) => { r = x; error = '' }).catch((e) => { error = e; r = null })
  follow(() => [project, p.idle_days], load)

  let days = $state(14)
  follow(() => p.idle_days ?? 14, (v) => { days = v })
  const changed = $derived(Number(days) !== (p.idle_days ?? 14))
  let saving = $state(false)
  async function saveDays(e) {
    e.preventDefault()
    const n = Number(days)
    if (!(Number.isInteger(n) && n >= 0 && n <= 90)) { toast('Idle window: 0-90 days', 'bad'); return }
    saving = true
    try { await save(n, n === 0 ? 'Idle apps: no app_idle events or digest section (the report uses 14 days)' : `Apps unused for ${plural(n, 'day')} are reported as idle`) }
    catch (x) { toast(x.message, 'bad', 6000) } finally { saving = false }
  }

  let busy = $state('')
  async function pause(a) {
    busy = a.id
    try {
      await api.pauseApp(a.id)
      toast(`${a.environment}/${a.name} paused; resume it on the app page`)
      await Promise.all([load(), refresh()])
    } catch (x) { toast(x.message, x.held ? 'ok' : 'bad', 8000) } finally { busy = '' }
  }

  const rows = $derived((r?.apps ?? []).filter((a) => all || a.status === 'idle'))
  const hidden = $derived((r?.apps?.length ?? 0) - (r?.apps ?? []).filter((a) => a.status === 'idle').length)
  const money = (v) => `${v.toFixed(2)} ${r?.currency ?? ''}`.trim()
  const status = {
    idle: { icon: 'pause', label: 'Idle', tone: 'text-warn' },
    unknown: { icon: 'alert', label: 'Unknown', tone: 'text-faint' },
    paused: { icon: 'pause', label: 'Paused', tone: 'text-muted' },
    active: { icon: 'check', label: 'In use', tone: 'text-ok' },
  }
  // What keeps an app from being idle (active) or from being judged (unknown).
  const why = (a) => Object.values(a.signals).filter((s) => s.state === (a.status === 'unknown' ? 'unknown' : 'active')).map((s) => s.detail)
  const sources = $derived(r ? [['Requests', r.traffic], ['CPU', r.metrics]].filter(([, s]) => !s.available && s.reason !== 'no apps') : [])
</script>

<section class="card mt-6 p-5" aria-labelledby="h-idle">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="clock" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-idle" class="text-[15px] font-semibold">Idle apps</h2>
      <p class="mt-0.5 text-[13px] text-muted">Apps nobody seems to use: no requests at the edge (bots aside), no deploy and low CPU over the window. Each one shows what it costs a month and what to do with it. The <code class="mono">app_idle</code> event goes out once per window an app stays idle, and the digest lists them.</p>
    </div>
    <form class="flex items-end gap-2" onsubmit={saveDays} novalidate>
      <label class="grid gap-1 text-[12px] text-muted" for="idle-days" title={can.admin(project) ? '' : 'Only an admin of the project can change the window'}>Window, days (0: no events)
        <input id="idle-days" type="number" min="0" max="90" class="input h-9 w-24" bind:value={days} disabled={!can.admin(project)} />
      </label>
      {#if can.admin(project)}<button type="submit" class="btn-outline h-9" disabled={saving || !changed}>{saving ? 'Saving…' : 'Save'}</button>{/if}
    </form>
  </div>

  {#if error}
    <ErrorState error={error} retry={() => load()} compact class="mt-3" />
  {:else if r === null}
    <div class="mt-4 h-16 animate-pulse rounded-lg bg-surface-2"></div>
  {:else if !r.apps.length}
    <p class="mt-4 text-[13px] text-muted">No apps in this project yet.</p>
  {:else}
    {#each sources as [what, s] (what)}
      <p class="mt-3 flex items-start gap-1.5 text-[12.5px] text-muted"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span><strong class="font-medium text-ink">{what} unknown:</strong> {s.reason}. Apps are not called idle without it.</span></p>
    {/each}
    <p class="mt-4 text-[13px]">
      {#if r.idle}
        <strong>{r.idle} idle app{r.idle === 1 ? '' : 's'}</strong> over the last {r.days} days{#if r.idle_cost != null}, about <strong class="tabular-nums">{money(r.idle_cost)}</strong> a month{/if}.
      {:else}
        No idle apps: every app had requests, a deploy or CPU use in the last {r.days} days{r.unknown ? `, or could not be judged (${r.unknown})` : ''}.
      {/if}
      {#if !r.notify}<span class="text-faint"> Events and the digest section are off.</span>{/if}
    </p>
    {#if rows.length}
      <div class="mt-3 overflow-x-auto rounded-lg border border-line">
        <table class="w-full text-[13px]">
          <thead class="bg-surface-2 text-left text-[12px] text-muted">
            <tr>
              <th scope="col" class="px-3 py-2 font-medium">App</th>
              <th scope="col" class="px-3 py-2 font-medium">Why</th>
              <th scope="col" class="px-3 py-2 text-right font-medium">A month</th>
              <th scope="col" class="px-3 py-2"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each rows as a (a.id)}
              {@const st = status[a.status] ?? status.unknown}
              <tr class="align-top">
                <td class="px-3 py-2">
                  <a class="mono text-accent hover:underline" href={href.app(a.id)} title={a.id.replaceAll('--', '/')}>{a.environment}/{a.name}</a>
                  <span class="mt-0.5 flex items-center gap-1 text-[11.5px] {st.tone}"><Icon name={st.icon} class="size-3" />{st.label}{#if a.idle_since}<span class="text-faint" title={new Date(a.idle_since).toLocaleString()}>· since {ago(a.idle_since)}</span>{/if}</span>
                </td>
                <td class="px-3 py-2 text-[12.5px]">
                  {#if a.status === 'idle'}
                    <ul class="grid gap-0.5 text-muted">{#each a.reasons ?? [] as x (x)}<li>{x}</li>{/each}</ul>
                    {#if a.suggestions?.length}
                      <p class="mt-1 text-[11.5px] text-faint">Consider:
                        {#each a.suggestions as sg, i (sg)}{i ? ', ' : ''}{#if sg === 'sleep_after'}<a class="text-accent hover:underline" href={href.app(a.id, 'config')} title="Scale it to 0 without requests; a request wakes it">sleep after idle</a>{:else if sg === 'pause'}pausing it{:else if sg === 'delete'}<a class="text-accent hover:underline" href={href.app(a.id, 'config')} title="Delete on the app's Settings tab (to the trash when the project keeps one)">deleting it</a>{:else}{sg}{/if}{/each}
                      </p>
                    {/if}
                  {:else if a.status === 'paused'}
                    <span class="text-muted">Paused: it reserves only its volumes.</span>
                  {:else}
                    <ul class="grid gap-0.5 text-muted">{#each why(a) as x (x)}<li>{x}</li>{/each}</ul>
                  {/if}
                </td>
                <td class="px-3 py-2 text-right tabular-nums">{a.monthly_cost ? money(a.monthly_cost.total) : '—'}</td>
                <td class="px-3 py-2 text-right">
                  {#if a.status === 'idle' && a.suggestions?.includes('pause')}
                    <button type="button" class="btn-outline h-7 px-2.5 text-[12px]" disabled={!!busy || !can.deploy(a.id)} title={can.deploy(a.id) ? 'Scale every service to 0; resume on the app page' : 'Pausing needs the deployer role in this project'}
                      onclick={() => pause(a)} aria-label="Pause {a.environment}/{a.name}"><Icon name="pause" class="size-3" />{busy === a.id ? 'Pausing…' : 'Pause'}</button>
                  {/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if hidden || all}
      <button type="button" class="mt-2 text-[12.5px] text-muted hover:text-ink" onclick={() => (all = !all)}>{all ? 'Only idle apps' : `Show ${hidden} more (in use, unknown or paused)`}</button>
    {/if}
    {#if r.errors?.length}<p class="mt-2 text-[12.5px] text-bad">Not read: {r.errors.join('; ')}</p>{/if}
  {/if}
</section>
