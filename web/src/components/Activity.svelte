<script>
  // An app's timeline (GET /api/apps/{id}/activity): deploys with what
  // changed, builds, env keys, scaling, alerts, incidents, approvals,
  // cron failures and notes, newest first and grouped by day; chips filter
  // by kind, Load more pages back with the cursor.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import EmptyState from './EmptyState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'

  let { id } = $props()

  const groups = [
    ['deploy', 'Deploys', 'rocket'], ['build', 'Builds', 'hammer'], ['env', 'Env', 'key'], ['scale', 'Scaling', 'scale'],
    ['restart', 'Restarts', 'rotate'], ['alert', 'Alerts', 'siren'], ['incident', 'Incidents', 'bell'],
    ['approval', 'Approvals', 'stamp'], ['cron', 'Cron', 'clock'], ['notes', 'Notes', 'list'], ['other', 'Other', 'activity'],
  ]
  const iconOf = Object.fromEntries(groups.map(([k, , i]) => [k, i]))
  const bad = new Set(['failed', 'build_failed', 'release_failed', 'cron'])

  let items = $state(null)
  let next = $state('')
  let error = $state(null)
  let loadingMore = $state(false)
  let kinds = $state([]) // empty: all

  async function load(more = false) {
    const params = { kinds: kinds.join(','), before: more ? next : '' }
    if (more) loadingMore = true
    try {
      const r = await api.appActivity(id, params)
      items = more ? [...(items ?? []), ...r.items] : r.items
      next = r.next ?? ''
      error = null
    } catch (e) {
      error = e
    } finally {
      loadingMore = false
    }
  }
  $effect(() => { kinds; id; items = null; load() })

  function toggle(k) {
    kinds = kinds.includes(k) ? kinds.filter((x) => x !== k) : [...kinds, k]
  }

  const dayOf = (t) => new Date(t).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' })
  const timeOf = (t) => new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  const days = $derived.by(() => {
    const out = []
    for (const it of items ?? []) {
      const d = dayOf(it.time)
      if (!out.length || out[out.length - 1].day !== d) out.push({ day: d, items: [] })
      out[out.length - 1].items.push(it)
    }
    return out
  })
  const shortImage = (s) => (s ?? '').split('/').pop()
</script>

<div class="mb-4 flex flex-wrap items-center gap-1.5" role="group" aria-label="Filter by kind">
  <button type="button" class="chip !text-[12px] {kinds.length === 0 ? 'ring-1 ring-accent' : ''}" aria-pressed={kinds.length === 0} onclick={() => (kinds = [])}>All</button>
  {#each groups as [k, label]}
    <button type="button" class="chip !text-[12px] {kinds.includes(k) ? 'ring-1 ring-accent' : ''}" aria-pressed={kinds.includes(k)} onclick={() => toggle(k)}>{label}</button>
  {/each}
</div>

{#if error}<ErrorState {error} retry={() => load()} what="the activity" compact={!!items} class="mb-4" />{/if}
{#if !items}
  {#if !error}<Skeleton rows={4} />{/if}
{:else if !items.length}
  <EmptyState icon="activity" title="No activity yet" text={kinds.length ? 'Nothing of these kinds in what flotila keeps.' : 'Deploys, builds, env changes, alerts and other changes of this app show up here.'} doc="/guide/ui#activity" />
{:else}
  <div class="grid gap-5">
    {#each days as d (d.day)}
      <section>
        <h3 class="label mb-2">{d.day}</h3>
        <ol class="card divide-y divide-line overflow-hidden">
          {#each d.items as it (it.key)}
            <li class="flex gap-3 px-4 py-2.5">
              <span class="w-12 shrink-0 pt-0.5 text-[12px] tabular-nums text-faint">{timeOf(it.time)}</span>
              <Icon name={iconOf[it.group] ?? 'activity'} class="mt-0.5 size-3.5 shrink-0 {bad.has(it.kind) || (it.group === 'alert' && !it.resolved) ? 'text-bad' : 'text-muted'}" />
              <div class="min-w-0 flex-1">
                <p class="text-[13px]">
                  {#if it.link}<a class="font-medium hover:underline" href={it.link}>{it.title}</a>{:else}<span class="font-medium">{it.title}</span>{/if}
                  {#if it.by}<span class="text-muted"> · by {it.by}</span>{/if}
                  {#if it.commit}<span class="mono text-[12px] text-muted"> · {it.commit.slice(0, 7)}</span>
                  {:else if it.image && it.group === 'deploy'}<span class="mono text-[12px] text-muted" title={it.image}> · {shortImage(it.image)}</span>{/if}
                </p>
                {#if it.changes?.length}
                  <p class="mt-0.5 text-[12px] text-muted">changed <span class="mono">{it.changes.join(', ')}</span>{#if it.changes_more} and {it.changes_more} more{/if}</p>
                {/if}
                {#if it.added?.length || it.changed?.length || it.removed?.length}
                  <p class="mono mt-0.5 flex flex-wrap gap-x-2 text-[12px]">
                    {#each it.added ?? [] as k}<span class="text-ok">+{k}</span>{/each}
                    {#each it.changed ?? [] as k}<span class="text-warn">~{k}</span>{/each}
                    {#each it.removed ?? [] as k}<span class="text-bad">-{k}</span>{/each}
                  </p>
                {/if}
                {#if it.detail}<p class="mt-0.5 break-words text-[12px] text-muted">{it.detail}</p>{/if}
              </div>
            </li>
          {/each}
        </ol>
      </section>
    {/each}
  </div>
  {#if next}
    <div class="mt-4 text-center">
      <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={loadingMore} onclick={() => load(true)}>{loadingMore ? 'Loading…' : 'Load more'}</button>
    </div>
  {/if}
{/if}
