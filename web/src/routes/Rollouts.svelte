<script>
  // Rollouts: one change applied to many apps, batch by batch. Newest first;
  // refreshes every 3 s while one is running or paused.
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { rolloutStatus, patchSummary, selectorParts, active } from '../lib/rollouts.js'

  let list = $state(null)
  let error = $state(null)

  async function load() {
    try { list = await api.rollouts(); error = null } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden && list?.some(active)) load() }, 3000)
    return () => clearInterval(t)
  })

  const count = (r, s) => r.targets.filter((t) => s.includes(t.status)).length
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Rollouts</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1.5">
        <h1 class="text-[26px] font-semibold tracking-tight">Rollouts</h1>
        <HelpLink key="page.rollouts" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">One change for many apps at once, e.g. a new image for every app labelled <code class="mono">template=ghost</code>. It goes batch by batch and stops at the first failure.</p>
    </div>
    {#if can.deployAny()}
      <a class="btn-primary" href={href.newRollout()}><Icon name="plus" class="size-3.5" />New rollout</a>
    {/if}
  </div>

  {#if error && list}<ErrorState {error} retry={load} what="the rollouts" compact class="mt-4" />{/if}

  {#if list === null}
    {#if error}<ErrorState {error} retry={load} what="the rollouts" class="mt-6" />{:else}<Skeleton rows={3} class="mt-6" />{/if}
  {:else if !list.length}
    <EmptyState icon="rollout" title="No rollouts yet" doc="https://flotila.dev/guide/rollouts" class="mt-6">
      <p class="mt-1 max-w-md text-[13px] text-muted">Label apps in their settings (for example <code class="mono">template=ghost</code>), then roll a change out to all of them: a canary first, the rest in batches.</p>
      {#snippet action()}{#if can.deployAny()}<a class="btn-primary" href={href.newRollout()}><Icon name="plus" class="size-3.5" />New rollout</a>{/if}{/snippet}
    </EmptyState>
  {:else}
    <ul class="card mt-6 divide-y divide-line overflow-hidden">
      {#each list as r (r.id)}
        {@const st = rolloutStatus[r.status] ?? rolloutStatus.aborted}
        {@const total = r.targets.length}
        {@const ok = count(r, ['healthy', 'unchanged'])}
        {@const bad = count(r, ['failed'])}
        <li>
          <a href={href.rollout(r.id)} class="group grid gap-x-5 gap-y-2 px-5 py-4 hover:bg-surface-2/60 md:grid-cols-[minmax(0,1fr)_12rem_7rem]">
            <div class="min-w-0">
              <p class="flex flex-wrap items-center gap-2">
                <span class="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11.5px] font-medium {st.tone}"><span class="size-1.5 rounded-full {st.dot}"></span>{st.label}</span>
                <span class="mono truncate text-[13.5px] font-medium group-hover:text-accent">{patchSummary(r.patch).join(' · ') || r.reason || 'no change'}</span>
              </p>
              <p class="mt-1.5 flex flex-wrap items-center gap-1 text-[12px] text-faint">
                {#each selectorParts(r.selector) as s (s)}<span class="mono rounded-md border border-line bg-surface-2 px-1.5 text-[11px] text-muted">{s}</span>{/each}
                <span class="ml-1">{r.created_by} · {ago(r.created)}</span>
              </p>
              {#if r.message && r.status !== 'succeeded'}<p class="mt-1 truncate text-[12px] {r.status === 'failed' ? 'text-bad' : 'text-muted'}">{r.message}</p>{/if}
            </div>
            <div class="self-center">
              <div class="flex h-1.5 overflow-hidden rounded-full bg-surface-3" role="img" aria-label="{ok} of {total} apps done{bad ? `, ${bad} failed` : ''}">
                <span class="bg-ok transition-[width] duration-500" style="width:{(ok / total) * 100}%"></span>
                <span class="bg-bad" style="width:{(bad / total) * 100}%"></span>
              </div>
              <p class="mt-1.5 text-[12px] text-muted">{ok} / {total} apps{bad ? ` · ${bad} failed` : ''}</p>
            </div>
            <p class="self-center text-[12px] text-faint md:text-right">batches of {r.batch_size}{r.backup ? ' · backup' : ''}</p>
          </a>
        </li>
      {/each}
    </ul>
  {/if}
</div>
