<script>
  // Image watches: newer tags for labelled apps, reported or rolled out.
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { selectorParts } from '../lib/rollouts.js'
  import { appStatus, policies, every, counts } from '../lib/watches.js'

  let list = $state(null)
  let error = $state(null)
  async function load() {
    try { list = await api.watches(); error = null } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 30000)
    return () => clearInterval(t)
  })
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Watches</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1.5">
        <h1 class="text-[26px] font-semibold tracking-tight">Image watches</h1>
        <HelpLink key="page.watches" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">Look for newer tags of the images of labelled apps, then tell you or roll them out in batches. Only tags of the same shape count, by the policy you pick.</p>
    </div>
    {#if can.deployAny()}<a class="btn-primary" href={href.newWatch()}><Icon name="plus" class="size-3.5" />New watch</a>{/if}
  </div>

  {#if error && list}<ErrorState {error} retry={load} what="the watches" compact class="mt-4" />{/if}

  {#if list === null}
    {#if error}<ErrorState {error} retry={load} what="the watches" class="mt-6" />{:else}<Skeleton rows={2} class="mt-6" />{/if}
  {:else if !list.length}
    <EmptyState icon="eye" title="No watches yet" doc="https://flotila.dev/guide/rollouts#image-watches" class="mt-6">
      <p class="mt-1 max-w-md text-[13px] text-muted">A watch looks for new image tags and tells you or rolls them out. For example: every 6 hours, look for a newer minor Ghost release for apps labelled <code class="mono">template=ghost</code> and roll it out, a canary first.</p>
      {#snippet action()}{#if can.deployAny()}<a class="btn-primary" href={href.newWatch()}><Icon name="plus" class="size-3.5" />New watch</a>{/if}{/snippet}
    </EmptyState>
  {:else}
    <ul class="card mt-6 divide-y divide-line overflow-hidden">
      {#each list as w (w.name)}
        {@const n = counts(w)}
        {@const pol = policies.find((p) => p.value === w.policy)}
        <li>
          <a href={href.watch(w.name)} class="group grid gap-x-5 gap-y-2 px-5 py-4 hover:bg-surface-2/60 md:grid-cols-[minmax(0,1fr)_15rem]">
            <div class="min-w-0">
              <p class="flex flex-wrap items-center gap-2">
                <span class="text-[14.5px] font-semibold group-hover:text-accent">{w.name}</span>
                <span class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11.5px] font-medium {w.action === 'rollout' ? 'bg-accent/10 text-accent' : 'bg-surface-2 text-muted'}">
                  <Icon name={w.action === 'rollout' ? 'rollout' : 'bell'} class="size-3" />{w.action === 'rollout' ? 'Rolls out' : 'Notifies'}</span>
                <span class="text-[12px] text-faint">{pol?.title ?? w.policy} updates · {every(w.every_minutes)}</span>
              </p>
              <p class="mt-1.5 flex flex-wrap items-center gap-1 text-[12px] text-faint">
                {#each selectorParts(w.selector) as s (s)}<span class="mono rounded-md border border-line bg-surface-2 px-1.5 text-[11px] text-muted">{s}</span>{/each}
                <span class="ml-1">{w.created_by}{w.last_check ? ` · checked ${ago(w.last_check)}` : ' · not checked yet'}</span>
              </p>
              {#if w.last_error}<p class="mt-1 flex items-center gap-1.5 truncate text-[12px] text-bad"><Icon name="alert" class="size-3.5 shrink-0" /><span class="truncate">{w.last_error}</span></p>{/if}
            </div>
            <div class="flex flex-wrap content-center items-center gap-1.5 md:justify-end">
              {#each ['update', 'rollout', 'failed', 'current', 'skipped'] as s (s)}
                {#if n[s]}<span class="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11.5px] font-medium {appStatus[s].tone}"><span class="size-1.5 rounded-full {appStatus[s].dot}"></span>{n[s]} {appStatus[s].label.toLowerCase()}</span>{/if}
              {/each}
              {#if !w.apps?.length}<span class="text-[12px] text-faint">{w.last_check ? 'No matching apps' : '—'}</span>{/if}
            </div>
          </a>
        </li>
      {/each}
    </ul>
  {/if}
</div>
