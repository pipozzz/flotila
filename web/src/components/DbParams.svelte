<script>
  // A database's configuration parameters (GET /api/addons/{id}/params): the
  // ones set in its params with the value the running server reports, the
  // ones flotila manages, and the rest of the allow list on request.
  import ErrorState from './ErrorState.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'

  let { id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let all = $state(false)

  const load = () => api.dbParams(id).then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => { load() })
  $effect(() => {
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => clearInterval(t)
  })
  const set = $derived((v?.params ?? []).filter((p) => p.value))
  const rest = $derived((v?.params ?? []).filter((p) => !p.value))
</script>

<section class="card overflow-hidden {cls}" aria-labelledby="h-params">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <div class="mr-auto">
      <h2 id="h-params" class="inline text-[14px] font-semibold">Configuration parameters</h2>
      <HelpLink class="ml-1" key="db.params" />
    </div>
    {#if can.deploy(id)}<a class="text-[12.5px] text-accent hover:underline" href={href.editDB(id)}>Change</a>{/if}
  </div>
  {#if error}
    <ErrorState error={error} retry={() => load()} what="the parameters" compact class="m-3" />
  {:else if !v}
    <div class="m-5 h-16 animate-pulse rounded-xl bg-surface-2" aria-busy="true"></div>
  {:else}
    {#if v.live_error}<p class="border-b border-line px-5 py-2.5 text-[12.5px] text-muted">Current values unavailable: {v.live_error}</p>{/if}
    {#if set.length}
      <div class="overflow-x-auto">
        <table class="w-full text-[13px]">
          <thead class="text-left text-[12px] text-faint">
            <tr><th class="px-5 py-2 font-medium">Parameter</th><th class="px-3 py-2 font-medium">Set</th><th class="px-5 py-2 font-medium">Running</th></tr>
          </thead>
          <tbody class="divide-y divide-line border-t border-line">
            {#each set as p (p.name)}
              <tr>
                <td class="mono px-5 py-2 font-medium" title={p.help}>{p.name}</td>
                <td class="mono px-3 py-2">{p.value}</td>
                <td class="mono px-5 py-2 text-muted">{p.current ?? '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <p class="px-5 py-4 text-[13px] text-muted">None set: the engine's defaults{v.kind === 'postgres' || v.kind === 'mysql' || v.kind === 'mariadb' ? ' and the image\'s configuration' : ''}.</p>
    {/if}
    {#if v.managed.length}
      <p class="border-t border-line px-5 py-2.5 text-[12px] text-faint">Set by flotila:
        {#each v.managed as m, i (m.name)}{i ? ', ' : ''}<span class="mono" title={m.reason}>{m.name}</span>{#if m.current}{' '}= <span class="mono">{m.current}</span>{/if}{/each}.</p>
    {/if}
    <div class="border-t border-line px-5 py-2.5">
      <button type="button" class="text-[12.5px] text-accent hover:underline" aria-expanded={all} onclick={() => (all = !all)}>{all ? 'Hide' : 'Show'} the other {rest.length} parameters of the allow list</button>
      {#if all}
        <ul class="mt-2 divide-y divide-line text-[12.5px]">
          {#each rest as p (p.name)}
            <li class="flex flex-wrap items-baseline gap-x-3 py-1.5">
              <span class="mono">{p.name}</span>
              {#if p.current}<span class="mono text-muted">{p.current}</span>{/if}
              <span class="min-w-0 flex-1 text-faint sm:text-right">{p.help}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}
</section>
