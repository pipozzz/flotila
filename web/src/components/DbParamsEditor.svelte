<script>
  // Configuration parameters in the database form (a database's params):
  // rows of a name from the kind's allow list (GET /api/addon-params/{kind})
  // and a value, checked by the API by type. Changing one restarts the
  // database.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'

  let { kind, rows = $bindable([]), changed = false, editing = false } = $props()
  let defs = $state(null)
  let managed = $state([])
  let loadError = $state(null)

  const load = () => {
    const k = kind
    return api.dbParamDefs(k).then((r) => { if (k === kind) { defs = r.params; managed = r.managed; loadError = null } }).catch((e) => (loadError = e))
  }
  $effect(() => {
    kind
    defs = null
    load()
  })
  const defOf = (n) => defs?.find((d) => d.name === n)
  const fmt = (x) => (Math.abs(x) >= 1e12 ? x.toExponential(0) : String(x))
  function hint(d) {
    if (!d) return ''
    let r = ''
    if (d.type === 'enum') r = `One of ${d.values.join(', ')}.`
    else if (d.type === 'bool') r = `${boolVals.join(' or ')}.`
    else if (d.type === 'bytes') r = `Size, e.g. ${kind === 'postgres' ? '256MB' : redisKind ? '256mb' : '512M'}; ${fmt(d.min)} to ${fmt(d.max)} ${d.unit === 'B' ? 'bytes' : d.unit}.`
    else if (d.type === 'duration') r = `Time, e.g. 30s or 5min; a bare number is ${d.unit}; ${fmt(d.min)} to ${fmt(d.max)} ${d.unit}.`
    else if (d.type === 'int' || d.type === 'float') r = `${fmt(d.min)} to ${fmt(d.max)}${d.unit ? ' ' + d.unit : ''}.`
    return `${d.help} ${r}`
  }
  const redisKind = $derived(kind === 'redis' || kind === 'valkey')
  // Booleans as the API stores them per engine.
  const boolVals = $derived({ postgres: ['on', 'off'], mysql: ['ON', 'OFF'], mariadb: ['ON', 'OFF'], mongodb: ['true', 'false'], redis: ['yes', 'no'], valkey: ['yes', 'no'] }[kind] ?? ['on', 'off'])
  const used = $derived(new Set(rows.map((r) => r.name)))
  function add() { rows = [...rows, { name: '', value: '' }] }
  function remove(i) { rows = rows.filter((_, j) => j !== i) }
</script>

<div>
  <p class="text-[14px] font-medium">Configuration parameters</p>
  <p class="mt-0.5 max-w-xl text-[12.5px] text-muted">Engine settings from an allow list, set on the server's command line; the database page shows the values it runs with.{#if managed.length}{' '}flotila sets {managed.slice(0, 3).map((m) => m.name).join(', ')} and a few others itself.{/if}{#if editing && changed}{' '}<span class="text-warn">Saving restarts the database (a few seconds without connections).</span>{/if}</p>
  {#if loadError}
    <ErrorState error={loadError} retry={load} what="the parameters" compact class="mt-3" />
  {:else if defs}
    {#if rows.length}
      <ul class="mt-4 space-y-3">
        {#each rows as r, i (i)}
          {@const d = defOf(r.name)}
          <li class="grid gap-2 sm:grid-cols-[minmax(0,16rem)_minmax(0,1fr)_auto] sm:items-start">
            <select class="input mono" aria-label="Parameter {i + 1}" bind:value={r.name}>
              <option value="" disabled>Choose…</option>
              {#each defs as p (p.name)}<option value={p.name} disabled={used.has(p.name) && p.name !== r.name}>{p.name}</option>{/each}
            </select>
            <div class="min-w-0">
              {#if d?.type === 'enum' || d?.type === 'bool'}
                <select class="input mono w-full" aria-label="Value of {r.name || 'parameter ' + (i + 1)}" bind:value={r.value}>
                  <option value="">Choose…</option>
                  {#each d.type === 'bool' ? boolVals : d.values as v}<option value={v}>{v}</option>{/each}
                </select>
              {:else}
                <input class="input mono w-full" aria-label="Value of {r.name || 'parameter ' + (i + 1)}" placeholder={d ? 'value' : 'choose a parameter'} bind:value={r.value} />
              {/if}
              {#if d}<p class="mt-1 text-[12px] leading-snug text-faint">{hint(d)}</p>{/if}
            </div>
            <button type="button" class="btn-ghost h-9 px-2 text-bad" aria-label="Remove {r.name || 'parameter'}" onclick={() => remove(i)}><Icon name="x" class="size-3.5" /></button>
          </li>
        {/each}
      </ul>
    {/if}
    <button type="button" id="d-params-add" class="btn-outline mt-3" onclick={add} disabled={rows.length >= defs.length}><Icon name="plus" class="size-3.5" />Add parameter</button>
  {:else}
    <Skeleton kind="lines" rows={2} class="mt-4" />
  {/if}
</div>
