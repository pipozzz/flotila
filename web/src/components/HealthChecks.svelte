<script>
  import { plural } from '../lib/plural.js'
  // Platform health checks (admin, Cluster page): GET /api/health/checks.
  // Problems first with their hint and the docs link; ok checks folded.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'

  let rep = $state(null)
  let error = $state('')
  let busy = $state(false)
  let showOk = $state(false)
  async function load(refresh = false) {
    busy = true
    try { rep = await api.healthChecks(refresh); error = '' } catch (e) { error = e } finally { busy = false }
  }
  load()

  const order = { fail: 0, warn: 1, ok: 2 }
  const problems = $derived((rep?.checks ?? []).filter((c) => c.status !== 'ok').sort((a, b) => order[a.status] - order[b.status]))
  const fine = $derived((rep?.checks ?? []).filter((c) => c.status === 'ok'))
  const tone = { ok: 'text-ok', warn: 'text-warn', fail: 'text-bad' }
  const icon = { ok: 'check', warn: 'alert', fail: 'x' }
  const label = { ok: 'OK', warn: 'Warning', fail: 'Failing' }
</script>

<section class="card mt-6" aria-labelledby="h-health">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <h2 id="h-health" class="text-[14px] font-semibold">Health</h2>
    {#if rep}
      <span class="inline-flex items-center gap-1.5 text-[12.5px] font-medium {tone[rep.status]}"><Icon name={icon[rep.status]} class="size-3.5" />{label[rep.status]}</span>
      <span class="text-[12px] text-faint">{rep.counts.ok} ok · {plural(rep.counts.warn, 'warning')} · {rep.counts.fail} failing · checked {ago(rep.checked)}</span>
    {/if}
    <button type="button" class="btn-outline ml-auto h-8 text-[12.5px]" disabled={busy} onclick={() => load(true)}><Icon name="rotate" class="size-3.5 {busy ? 'animate-spin' : ''}" />Check now</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if rep === null && !error}
    <div class="space-y-2 p-5" aria-busy="true">{#each [1, 2] as i (i)}<div class="h-8 animate-pulse rounded-lg bg-surface-2"></div>{/each}</div>
  {:else if rep}
    <ul class="divide-y divide-line">
      {#each problems as c (c.id)}
        <li class="flex gap-3 px-5 py-3">
          <span class="mt-0.5 {tone[c.status]}"><Icon name={icon[c.status]} class="size-4" /></span>
          <div class="min-w-0 flex-1">
            <p class="text-[13.5px] font-medium">{c.title} <span class="ml-1 text-[11.5px] font-normal uppercase tracking-wide text-faint">{c.category}</span></p>
            <p class="mt-0.5 text-[13px] text-muted">{c.finding}</p>
            {#if c.items?.length > 1}
              <ul class="mt-1 list-disc pl-5 text-[12.5px] text-muted">{#each c.items.slice(0, 12) as it (it)}<li class="mono">{it}</li>{/each}{#if c.items.length > 12}<li>and {c.items.length - 12} more</li>{/if}</ul>
            {/if}
            {#if c.hint}<p class="mt-1 text-[12.5px]"><span class="text-faint">Fix:</span> {c.hint}</p>{/if}
          </div>
          {#if c.docs}<a class="shrink-0 self-start text-[12.5px] text-accent hover:underline" href={'https://flotila.dev' + c.docs} target="_blank" rel="noopener">Docs</a>{/if}
        </li>
      {/each}
      {#if !problems.length}
        <li class="px-5 py-3 text-[13px] text-ok">Every check passes.</li>
      {/if}
      <li class="px-5 py-2">
        <button type="button" class="text-[12.5px] text-muted hover:text-ink" aria-expanded={showOk} onclick={() => (showOk = !showOk)}>
          <Icon name={showOk ? 'down' : 'chevron'} class="inline size-3.5" /> {fine.length} passing check{fine.length === 1 ? '' : 's'}
        </button>
      </li>
      {#if showOk}
        {#each fine as c (c.id)}
          <li class="flex items-center gap-3 px-5 py-2 text-[13px]">
            <span class="text-ok"><Icon name="check" class="size-3.5" /></span>
            <span class="w-56 shrink-0 font-medium">{c.title}</span>
            <span class="min-w-0 truncate text-muted" title={c.finding}>{c.finding}</span>
          </li>
        {/each}
      {/if}
    </ul>
  {/if}
</section>
