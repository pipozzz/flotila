<script>
  import { plural } from '../lib/plural.js'
  // One watch: its apps from the last check (current image → newest tag),
  // check now, dry run (anyone), retry failed rollouts, edit, delete.
  import ErrorState from '../components/ErrorState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import Modal from '../components/Modal.svelte'
  import { api } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago, splitId } from '../lib/format.js'
  import { selectorParts } from '../lib/rollouts.js'
  import { appStatus, policies, actions, every, counts, withTag } from '../lib/watches.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id: name } = $props()

  let w = $state(null)
  let error = $state('')
  let loadError = $state(null)
  let dry = $state(null) // result of a dry run, shown instead of the stored check
  let busy = $state('') // 'check' | 'dry' | 'retry' | 'delete'
  let delOpen = $state(false)

  async function load() {
    try { w = await api.watch(name); loadError = null } catch (e) { loadError = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden && !busy) load() }, 15000)
    return () => clearInterval(t)
  })

  const shown = $derived(dry ?? w)
  const n = $derived(shown ? counts(shown) : {})
  const pol = $derived(policies.find((p) => p.value === w?.policy))
  const act = $derived(actions.find((a) => a.value === w?.action))
  const anyFailed = $derived((w?.apps ?? []).some((a) => a.status === 'failed'))

  async function check(mode) {
    busy = mode; error = ''
    try {
      const r = await api.checkWatch(name, { dry: mode === 'dry', retry: mode === 'retry' })
      if (mode === 'dry') { dry = r; return }
      dry = null; w = r
      const started = (r.apps ?? []).filter((a) => a.status === 'rollout' && a.detail?.endsWith('started')).length
      toast(started ? `Started a rollout for ${plural(started, 'app')}` : r.last_error ? 'Checked, with errors' : 'Checked', r.last_error ? 'bad' : 'ok')
    } catch (e) { error = e.message } finally { busy = '' }
  }
  async function del() {
    busy = 'delete'
    try { await api.deleteWatch(name); toast(`Deleted watch ${name}`); go(href.watches()) }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delOpen = false }
  }
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" />
    <a href={href.watches()} class="hover:text-ink">Watches</a><Icon name="chevron" class="size-3 text-faint" /><span aria-current="page" class="text-ink">{name}</span>
  </nav>

  {#if loadError && w}<ErrorState error={loadError} retry={load} what="the watch" compact class="mt-4" />{/if}
  {#if loadError?.status === 404 && !w}
    <EmptyState icon="search" title="No watch {name}" text="It may have been deleted or renamed, or you cannot see it." class="mt-6">{#snippet action()}<a class="btn-outline" href={href.watches()}>Watches</a>{/snippet}</EmptyState>
  {:else if loadError && !w}
    <ErrorState error={loadError} retry={load} what="the watch" class="mt-6" />
  {:else if !w}
    <Skeleton rows={3} class="mt-6" />
  {:else}
    <div class="mt-3 flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <h1 class="text-[26px] font-semibold tracking-tight">{w.name}</h1>
        <p class="mt-1.5 flex flex-wrap items-center gap-1 text-[12.5px] text-faint">
          {#each selectorParts(w.selector) as s (s)}<span class="mono rounded-md border border-line bg-surface-2 px-1.5 text-[11.5px] text-muted">{s}</span>{/each}
          <span class="ml-1">by {w.created_by}</span>
        </p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="btn-outline" disabled={!!busy} onclick={() => check('dry')} title="What a check would do now; changes nothing">
          <Icon name="eye" class="size-3.5" />{busy === 'dry' ? 'Checking…' : 'Dry run'}</button>
        {#if (w?.selector?.project ? can.deploy(w.selector.project) : can.deploy())}
          {#if anyFailed}<button type="button" class="btn-outline" disabled={!!busy} onclick={() => check('retry')}><Icon name="rotate" class="size-3.5" />{busy === 'retry' ? 'Retrying…' : 'Retry failed'}</button>{/if}
          <button type="button" class="btn-primary" disabled={!!busy} onclick={() => check('check')}><Icon name="play" class="size-3.5" />{busy === 'check' ? 'Checking…' : 'Check now'}</button>
          <a class="btn-ghost size-9 px-0" href={href.editWatch(w.name)} aria-label="Edit watch" title="Edit"><Icon name="settings" /></a>
          <button type="button" class="btn-ghost size-9 px-0 hover:!text-bad" aria-label="Delete watch" title="Delete" onclick={() => (delOpen = true)}><Icon name="x" /></button>
        {/if}
      </div>
    </div>

    <dl class="mt-6 grid gap-3 sm:grid-cols-4">
      <div class="card p-4"><dt class="label">Policy</dt><dd class="mt-1 text-[14px] font-medium">{pol?.title ?? w.policy}</dd><dd class="mono mt-0.5 text-[11.5px] text-faint">{pol?.example}</dd></div>
      <div class="card p-4"><dt class="label">Then</dt><dd class="mt-1 flex items-center gap-1.5 text-[14px] font-medium"><Icon name={act?.icon ?? 'bell'} class="size-3.5 text-accent" />{act?.title ?? w.action}</dd>
        {#if w.action === 'rollout'}<dd class="mt-0.5 text-[11.5px] text-faint">canary {w.rollout?.first_batch || 1}, then {w.rollout?.batch_size || 1} · pause {w.rollout?.wait_seconds ?? 60}s{w.rollout?.backup ? ' · backup' : ''}</dd>
        {:else}<dd class="mt-0.5 text-[11.5px] text-faint"><a class="hover:text-accent" href={href.notifications()}>update_available</a> event</dd>{/if}</div>
      <div class="card p-4"><dt class="label">Checks</dt><dd class="mt-1 text-[14px] font-medium">{every(w.every_minutes)}</dd><dd class="mt-0.5 text-[11.5px] text-faint">{w.last_check ? `last ${ago(w.last_check)}` : 'not checked yet'}</dd></div>
      <div class="card p-4"><dt class="label">Apps</dt><dd class="mt-1 text-[14px] font-medium">{shown.last_check ? (shown.apps?.length ?? 0) : '—'}</dd>
        <dd class="mt-0.5 text-[11.5px] text-faint">{[n.update && `${n.update} to update`, n.rollout && `${n.rollout} rolling out`, n.failed && `${n.failed} failed`].filter(Boolean).join(' · ') || (shown.last_check ? (shown.apps?.length ? 'all current' : 'none match') : 'not checked yet')}</dd></div>
    </dl>

    {#if error}<p role="alert" class="mt-4 rounded-xl border border-bad/40 bg-bad/5 px-4 py-3 text-[13px] text-bad">{error}</p>{/if}
    {#if shown.last_error}
      <p class="mt-4 flex items-start gap-2 rounded-xl border border-bad/30 bg-bad/5 px-4 py-3 text-[13px] text-bad"><Icon name="alert" class="mt-0.5 size-4 shrink-0" /><span>{shown.last_error}</span></p>
    {/if}

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-apps" aria-live="polite">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-apps" class="text-[14px] font-semibold">{dry ? 'Dry run' : 'Last check'}</h2>
        {#if dry}
          <span class="rounded-full bg-warn/10 px-2 py-0.5 text-[11.5px] font-medium text-warn">nothing was changed</span>
          <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12.5px]" onclick={() => (dry = null)}>Back to last check</button>
        {:else if w.last_check}<span class="text-[12px] text-faint">{ago(w.last_check)}</span>{/if}
      </div>
      {#if !shown.apps?.length}
        <p class="px-5 py-8 text-center text-[13px] text-faint">{shown.last_check ? 'No app matches the selector.' : 'Not checked yet. Check now, or wait for the first scheduled check.'}</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[13px]">
            <thead class="border-b border-line text-left">
              <tr class="[&>th]:label [&>th]:px-5 [&>th]:py-2.5 [&>th]:font-medium"><th scope="col">App</th><th scope="col">Image</th><th scope="col">Status</th></tr>
            </thead>
            <tbody class="divide-y divide-line">
              {#each shown.apps as a (a.id)}
                {@const ids = splitId(a.id)}
                {@const st = appStatus[a.status] ?? appStatus.skipped}
                <tr class="align-top">
                  <th scope="row" class="px-5 py-3 text-left font-medium">
                    {#if fleet.apps.some((x) => x.id === a.id)}<a href={href.app(a.id)} class="hover:text-accent">{ids.name}</a>{:else}{ids.name}{/if}
                    <span class="block text-[11.5px] font-normal text-faint">{ids.project}/{ids.environment}</span>
                  </th>
                  <td class="mono px-5 py-3 text-[12px]">
                    <span class={a.newest ? 'text-muted' : ''}>{a.image || '—'}</span>
                    {#if a.newest}<span class="block text-ink"><span class="text-faint" aria-hidden="true">{"→ "}</span><span class="sr-only">newest: </span>{withTag(a.image, a.newest)}</span>{/if}
                    {#if a.found && a.newest}<span class="block font-sans text-[11px] text-faint">found {ago(a.found)}</span>{/if}
                  </td>
                  <td class="px-5 py-3">
                    <span class="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11.5px] font-medium {st.tone}"><span class="size-1.5 rounded-full {st.dot}"></span>{st.label}</span>
                    {#if a.rollout}<a href={href.rollout(a.rollout)} class="ml-1.5 inline-flex items-center gap-1 text-[12px] text-accent hover:underline"><Icon name="rollout" class="size-3" />{a.rollout}</a>{/if}
                    {#if a.detail}<p class="mt-1 max-w-sm text-[12px] {a.status === 'failed' ? 'text-bad' : 'text-faint'}">{a.detail}</p>{/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}
</div>

<Modal bind:open={delOpen} title="Delete watch {name}?">
  <p>It stops checking. Rollouts it started keep going; the apps keep their images.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy === 'delete'} onclick={del}>{busy === 'delete' ? 'Deleting…' : 'Delete'}</button>
  {/snippet}
</Modal>
