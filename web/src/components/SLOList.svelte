<script>
  // Every service with objectives the user sees, worst error budget first
  // (the Overview's fleet view). Hidden when there are none.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'

  let list = $state([])
  api.slos().then((r) => (list = r.services)).catch(() => {})
  const worst = (sv) => sv.objectives.reduce((m, o) => (o.budget_left < m.budget_left ? o : m), sv.objectives[0])
  const tone = (o) => (!o ? 'muted' : o.budget_left <= 0 || o.fast_burn ? 'bad' : o.slow_burn || o.budget_left < 0.25 ? 'warn' : 'ok')
  const text = { ok: 'text-ok', warn: 'text-warn', bad: 'text-bad', muted: 'text-muted' }
  const bar = { ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', muted: 'bg-line' }
</script>

{#if list.length}
  <h2 id="h-slos" class="mb-3 mt-6 text-[15px] font-semibold">Service level objectives</h2>
  <ul class="card divide-y divide-line overflow-hidden" aria-labelledby="h-slos">
    {#each list.slice(0, 8) as sv (sv.app + sv.service)}
      {@const o = worst(sv)}
      <li>
        <a href={href.app(sv.app, 'metrics')} class="block px-4 py-3 hover:bg-surface-2/60">
          <span class="flex items-center gap-2">
            <span class="min-w-0 flex-1 truncate text-[13.5px] font-medium">{sv.app.split('--').at(-1)} <span class="text-muted">· {sv.service}</span></span>
            {#if o?.fast_burn || o?.slow_burn}<Icon name="alert" class="size-3.5 {text[tone(o)]}" />{/if}
            <span class="mono text-[12.5px] tabular-nums {text[tone(o)]}">{o ? Math.round(o.budget_left * 100) + '%' : '–'}</span>
          </span>
          <span class="mt-0.5 block truncate text-xs text-faint">{sv.project} / {sv.environment} · {o ? o.objective : sv.error} · {sv.window}</span>
          {#if o}<span class="mt-1.5 block h-1.5 overflow-hidden rounded-full bg-surface-2"><span class="block h-full rounded-full {bar[tone(o)]}" style="width:{Math.max(0, Math.min(1, o.budget_left)) * 100}%"></span></span>{/if}
        </a>
      </li>
    {/each}
  </ul>
{/if}
