<script>
  // The Overview's "Setup checklist" (admins): the first-run steps from
  // GET /api/setup and what the platform health checks find, until every
  // step is done or skipped, or an admin hides it.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { setup, loadSetup, setupOpen, patchSetup } from '../lib/setup.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let health = $state(null)
  $effect(() => { loadSetup() })
  // The health checks only while the checklist shows (they take a moment).
  $effect(() => { if (setupOpen() && !health) api.healthChecks().then((h) => (health = h)).catch((e) => (health = { checks: [], error: e.message })) })
  const st = $derived(setup.status)
  // Once the admin account and the first app are there (or skipped), what
  // is left makes the cluster production-ready.
  const started = $derived(!!st && st.steps.filter((s) => s.group === 'start').every((s) => s.state !== 'todo'))
  // Health findings to look at (fail first), at most four.
  const issues = $derived((health?.checks ?? []).filter((c) => c.status !== 'ok').sort((a, b) => (a.status === 'fail' ? -1 : 0) - (b.status === 'fail' ? -1 : 0)).slice(0, 4))
  const more = $derived(Math.max(0, (health?.checks ?? []).filter((c) => c.status !== 'ok').length - issues.length))
  let hiding = $state(false)
  async function hide() {
    hiding = true
    try { await patchSetup({ dismissed: true }); toast('Checklist hidden: Setup stays in search (⌘K)') } catch (e) { toast(e.message, 'bad') } finally { hiding = false }
  }
  const tone = { done: 'bg-ok/15 text-ok', skipped: 'bg-surface-3 text-muted', todo: 'border border-line-strong text-faint' }
  const word = { done: 'Done', skipped: 'Skipped', todo: 'To do' }
</script>

{#if setupOpen()}
  <section class="card animate-rise mt-7 overflow-hidden" aria-labelledby="h-setup">
    <div class="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3">
      <span class="flex size-9 items-center justify-center rounded-xl bg-accent/15 text-accent"><Icon name="rocket" /></span>
      <div class="min-w-0 flex-1">
        <h2 id="h-setup" class="text-[15px] font-semibold">{started ? 'Make it production-ready' : 'Setup checklist'}</h2>
        <p class="text-[12.5px] text-muted">{st.done} of {st.total} done or skipped. {started ? 'Backups, alerts, builds and app addresses: a few minutes now saves a bad day later.' : 'Your admin account and a first app, then a few steps that keep it safe.'}</p>
      </div>
      <a href={href.setup(st.steps.find((s) => s.state === 'todo')?.id)} class="btn-primary h-8 px-3 text-[12.5px]">{started ? 'Continue' : 'Continue setup'}</a>
      <button type="button" class="btn-ghost h-8 px-2 text-[12.5px]" onclick={hide} disabled={hiding} title="Hide the checklist (Setup stays in search, ⌘K)">Hide</button>
    </div>
    <div class="h-1 bg-surface-3" aria-hidden="true"><div class="h-full bg-accent transition-[width] duration-700" style="width:{(st.done / st.total) * 100}%"></div></div>
    <div class="grid md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <ul class="divide-y divide-line">
        {#each st.steps as s (s.id)}
          <li>
            <a href={href.setup(s.id)} class="flex items-center gap-3 px-4 py-2.5 text-[13px] hover:bg-surface-2/60">
              <span class="flex size-5 shrink-0 items-center justify-center rounded-full {tone[s.state]}" aria-hidden="true">
                {#if s.state === 'done'}<Icon name="check" class="size-3" />{:else if s.state === 'skipped'}<Icon name="skip" class="size-3" />{/if}
              </span>
              <span class="min-w-0 flex-1">
                <span class="block font-medium {s.state === 'todo' ? '' : 'text-muted'}">{s.title}</span>
                {#if s.detail}<span class="block truncate text-[12px] text-faint" title={s.detail}>{s.detail}</span>{/if}
              </span>
              <span class="text-[11.5px] {s.state === 'done' ? 'text-ok' : 'text-faint'}">{word[s.state]}</span>
            </a>
          </li>
        {/each}
      </ul>
      <div class="border-t border-line px-4 py-3 md:border-l md:border-t-0">
        <h3 class="label">Platform health</h3>
        {#if !health}
          <div class="mt-2 h-16 animate-pulse rounded-lg bg-surface-2" aria-busy="true"></div>
        {:else if health.error}
          <p class="mt-2 text-[12.5px] text-faint">Could not run the checks: {health.error}</p>
        {:else if !issues.length}
          <p class="mt-2 flex items-center gap-2 text-[13px] text-muted"><Icon name="check" class="size-4 text-ok" />All {health.checks.length} checks pass.</p>
        {:else}
          <ul class="mt-2 space-y-2">
            {#each issues as c (c.id)}
              <li class="flex gap-2 text-[12.5px]">
                <span class="mt-0.5 shrink-0 {c.status === 'fail' ? 'text-bad' : 'text-warn'}"><Icon name="alert" class="size-3.5" /></span>
                <span class="min-w-0">
                  <span class="font-medium">{c.title}</span> <span class="{c.status === 'fail' ? 'text-bad' : 'text-warn'}">{c.status === 'fail' ? 'failing' : 'warning'}</span>
                  <span class="block truncate text-faint" title={c.finding}>{c.finding}</span>
                </span>
              </li>
            {/each}
          </ul>
          <a href={href.cluster()} class="mt-2 inline-block text-[12.5px] text-accent hover:underline">{more ? `${more} more on` : 'All checks on'} the Cluster page</a>
        {/if}
      </div>
    </div>
  </section>
{/if}
