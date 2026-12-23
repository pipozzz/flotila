<script>
  // Profiles tab of an app (continuous profiling, Pyroscope through the
  // control plane): a service, a profile type and a window; the merged
  // flame graph, or Compare: the window against an earlier one as a diff
  // graph. Below, the functions by self time as a table (the accessible
  // view of the same data, searchable like the graph).
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import FlameGraph from './FlameGraph.svelte'
  import MissingComponent from './MissingComponent.svelte'
  import { api } from '../lib/api.js'
  import { fmtValue, typeLabel, functions } from '../lib/profiles.js'

  let { id, services = [] } = $props()
  const ranges = ['15m', '1h', '6h', '24h', '7d']
  const spans = { '15m': 9e5, '1h': 36e5, '6h': 216e5, '24h': 864e5, '7d': 6048e5 }
  const baselines = [
    { key: 'previous', label: 'the window before' },
    { key: 'day', label: 'the same window a day earlier' },
    { key: 'week', label: 'the same window a week earlier' },
  ]

  let status = $state(null)
  let service = $state('')
  let range = $state('1h')
  let mode = $state('single') // single | diff
  let baseline = $state('previous')
  let types = $state(null)
  let type = $state('')
  let data = $state(null)
  let error = $state('')
  let loading = $state(false)
  let search = $state('')
  let showAll = $state(false)

  $effect(() => { if (!service && services.length) service = services[0].name })
  // A failed status read is an error to retry, not "not installed".
  let statusErr = $state(null)
  const loadStatus = () => api.profilesStatus().then((s) => { status = s; statusErr = null }).catch((e) => (statusErr = e))
  loadStatus()

  // Types of the service in the window; keep the chosen one when it is there.
  async function loadTypes() {
    if (!service || !status?.available) return
    error = ''; types = null
    try {
      const r = await api.profileTypes(id, new URLSearchParams({ service, range }))
      types = r.types
      if (!types.some((t) => t.id === type)) type = types[0]?.id ?? ''
    } catch (e) { error = e; types = [] }
  }
  $effect(() => { service; range; status; loadTypes() })

  const iso = (ms) => new Date(ms).toISOString().replace(/\.\d{3}Z$/, 'Z')
  // Computed at each load (not a $derived: Refresh must move the windows to now).
  const windowsNow = () => {
    const now = Math.floor(Date.now() / 6e4) * 6e4, d = spans[range]
    const shift = baseline === 'previous' ? d : baseline === 'day' ? 864e5 : 6048e5
    return { right: [now - d, now], left: [now - d - shift, now - shift] }
  }
  let seq = 0
  async function load() {
    if (!type) { data = null; return }
    const my = ++seq
    loading = true; error = ''
    try {
      let r
      const w = mode === 'diff' ? windowsNow() : null
      if (w) {
        r = await api.profileDiff(id, new URLSearchParams({ service, type, left_from: iso(w.left[0]), left_to: iso(w.left[1]), right_from: iso(w.right[0]), right_to: iso(w.right[1]) }))
      } else {
        r = await api.profile(id, new URLSearchParams({ service, type, range }))
      }
      if (my === seq) data = { ...r, diff: !!w, windows: w }
    } catch (e) { if (my === seq) { error = e; data = null } } finally { if (my === seq) loading = false }
  }
  $effect(() => { type; mode; baseline; load() })

  const current = $derived(types?.find((t) => t.id === type))
  const unit = $derived(current?.unit ?? data?.type?.unit ?? '')
  const fns = $derived(data ? functions(data.flamegraph, data.diff) : [])
  const needle = $derived(search.trim().toLowerCase())
  const rows = $derived.by(() => {
    const f = needle ? fns.filter((x) => x.name.toLowerCase().includes(needle)) : fns
    return showAll ? f.slice(0, 500) : f.slice(0, 25)
  })
  const total = $derived(data?.flamegraph?.total ?? 0)
  const lticks = $derived(data?.flamegraph?.left_ticks ?? 0)
  const rticks = $derived(data?.flamegraph?.right_ticks ?? 0)
  const pct = (v, of) => (of ? `${(Math.round((v / of) * 1000) / 10).toLocaleString('en')} %` : '–')
  const points = (e) => {
    const c = (rticks ? e.rself / rticks : 0) - (lticks ? e.self / lticks : 0)
    return { c, txt: `${c >= 0 ? '+' : '−'}${Math.abs(Math.round(c * 1000) / 10)}` }
  }
  const fmtWhen = (a, b) => `${new Date(a).toLocaleString()} – ${new Date(b).toLocaleTimeString()}`
</script>

{#if statusErr && status === null}
  <ErrorState error={statusErr} retry={loadStatus} what="profiling" />
{:else if status === null}
  <Skeleton rows={3} />
{:else if !status.available}
  <div class="card px-5 py-8 text-center text-[13px]">
    <Icon name="cpu" class="mx-auto size-6 text-faint" />
    <p class="mt-2 font-medium">Continuous profiling is not installed</p>
    <p class="mx-auto mt-1 max-w-xl text-muted">With Pyroscope running, apps send CPU and memory profiles with a Pyroscope SDK or agent, and this tab shows them as flame graphs per service, also compared with an earlier window.</p>
    <MissingComponent what="continuous profiling" />
  </div>
{:else}
  <div class="flex flex-wrap items-center gap-2">
    {#if services.length > 1}
      <select class="input h-8 w-auto text-[12.5px]" bind:value={service} aria-label="Service">
        {#each services as s (s.name)}<option value={s.name}>{s.name}</option>{/each}
      </select>
    {/if}
    <select class="input h-8 w-auto max-w-[16rem] text-[12.5px]" bind:value={type} aria-label="Profile type" disabled={!types?.length} title={type}>
      {#if !types?.length}<option value="">No profile types</option>{/if}
      {#each types ?? [] as t (t.id)}<option value={t.id}>{typeLabel(t)}</option>{/each}
    </select>
    <div class="inline-flex rounded-lg border border-line p-0.5" role="group" aria-label="Range">
      {#each ranges as r (r)}
        <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {range === r ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={range === r} onclick={() => (range = r)}>{r}</button>
      {/each}
    </div>
    <div class="inline-flex rounded-lg border border-line p-0.5" role="group" aria-label="View">
      <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {mode === 'single' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={mode === 'single'} onclick={() => (mode = 'single')}>Flame graph</button>
      <button type="button" class="h-7 rounded-md px-2.5 text-[12.5px] {mode === 'diff' ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}" aria-pressed={mode === 'diff'} onclick={() => (mode = 'diff')}>Compare</button>
    </div>
    {#if mode === 'diff'}
      <label class="inline-flex items-center gap-1.5 text-[12.5px] text-muted">with
        <select class="input h-8 w-auto text-[12.5px]" bind:value={baseline}>
          {#each baselines as b (b.key)}<option value={b.key}>{b.label}</option>{/each}
        </select>
      </label>
    {/if}
    <button type="button" class="btn-ghost ml-auto h-8 text-[12.5px]" onclick={() => (types === null || !types.length ? loadTypes() : load())} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Refresh</button>
  </div>
  {#if !status.env}
    <p class="mt-2 text-[12.5px] text-warn"><Icon name="alert" class="mr-1 inline size-3.5" />Deploys do not set the profiling env right now (the profiling component, Pyroscope, is not running in this cluster): apps must be pointed at it by hand.</p>
  {/if}

  {#if error}
    <ErrorState {error} retry={() => (types === null || !types.length ? loadTypes() : load())} what="the profiles" class="mt-4" />
  {:else if types === null || (loading && !data)}
    <Skeleton rows={1} h="h-56" class="mt-4" />
  {:else if !types.length}
    <div class="card mt-4 px-5 py-8 text-center text-[13px]">
      <p class="font-medium">No profiles from {service} in the last {range}</p>
      <p class="mx-auto mt-1 max-w-xl text-muted">Deploys give each service <code class="mono">PYROSCOPE_SERVER_ADDRESS</code> and <code class="mono">PYROSCOPE_APPLICATION_NAME</code>. The Java, .NET, Python, Ruby and Node agents read them; a Go program passes them to <code class="mono">pyroscope.Start</code>. Redeploy after installing profiling, then give it a minute.</p>
      <a class="mt-2 inline-block text-accent hover:underline" href="https://flotila.dev/guide/profiling" target="_blank" rel="noopener">Profiling guide</a>
    </div>
  {:else if data}
    <section class="card mt-4 px-4 py-3" aria-labelledby="h-prof">
      <div class="mb-2 flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h3 id="h-prof" class="text-[13px] font-semibold">{current ? typeLabel(current) : type}</h3>
        {#if data.diff}
          <span class="text-[12px] text-muted">baseline {fmtWhen(data.windows.left[0], data.windows.left[1])} ({fmtValue(lticks, unit)}) · comparison {fmtWhen(data.windows.right[0], data.windows.right[1])} ({fmtValue(rticks, unit)})</span>
        {:else}
          <span class="text-[12px] text-muted tabular-nums">{fmtValue(total, unit)} in the last {range}</span>
        {/if}
        <label class="ml-auto inline-flex items-center gap-1.5">
          <span class="sr-only">Search functions</span>
          <Icon name="search" class="size-3.5 text-faint" />
          <input class="input h-8 w-56 text-[12.5px]" type="search" placeholder="Highlight functions…" bind:value={search} />
        </label>
      </div>
      {#if !data.flamegraph.levels.length || !total}
        <p class="py-12 text-center text-[12px] text-faint">No samples in this window.</p>
      {:else}
        <FlameGraph graph={data.flamegraph} diff={data.diff} {unit} {search} />
      {/if}
    </section>

    {#if fns.length}
      <section class="card mt-4 overflow-hidden" aria-labelledby="h-fns">
        <div class="flex items-baseline gap-2 border-b border-line px-4 py-2.5">
          <h3 id="h-fns" class="text-[13px] font-semibold">Functions</h3>
          <span class="text-[11.5px] text-faint">by self{data.diff ? ' (both windows)' : ''}; total counts a recursive function once{needle ? ` · matching “${search.trim()}”` : ''}</span>
        </div>
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead>
              <tr class="text-left text-[11.5px] text-faint">
                <th class="px-4 py-1.5 font-medium">Function</th>
                {#if data.diff}
                  <th class="px-2 py-1.5 text-right font-medium">Baseline self</th>
                  <th class="px-2 py-1.5 text-right font-medium">Comparison self</th>
                  <th class="px-4 py-1.5 text-right font-medium">Change, points</th>
                {:else}
                  <th class="px-2 py-1.5 text-right font-medium">Self</th>
                  <th class="px-4 py-1.5 text-right font-medium">Total</th>
                {/if}
              </tr>
            </thead>
            <tbody>
              {#each rows as e (e.name)}
                <tr class="border-t border-line/60">
                  <td class="max-w-0 px-4 py-1.5"><button type="button" class="mono block w-full truncate text-left hover:text-accent" title="{e.name} (highlight in the graph)" onclick={() => (search = e.name)}>{e.name}</button></td>
                  {#if data.diff}
                    {@const p = points(e)}
                    <td class="whitespace-nowrap px-2 py-1.5 text-right tabular-nums">{fmtValue(e.self, unit)} <span class="text-faint">{pct(e.self, lticks)}</span></td>
                    <td class="whitespace-nowrap px-2 py-1.5 text-right tabular-nums">{fmtValue(e.rself, unit)} <span class="text-faint">{pct(e.rself, rticks)}</span></td>
                    <td class="whitespace-nowrap px-4 py-1.5 text-right tabular-nums {p.c > 0.0005 ? 'text-bad' : p.c < -0.0005 ? 'text-ok' : 'text-muted'}">
                      {#if p.c > 0.0005}<Icon name="chevron" class="inline size-3 -rotate-90" />{:else if p.c < -0.0005}<Icon name="chevron" class="inline size-3 rotate-90" />{/if}{p.txt}
                      <span class="sr-only">{p.c > 0.0005 ? 'more' : p.c < -0.0005 ? 'less' : 'same'}</span>
                    </td>
                  {:else}
                    <td class="whitespace-nowrap px-2 py-1.5 text-right tabular-nums">{fmtValue(e.self, unit)} <span class="text-faint">{pct(e.self, total)}</span></td>
                    <td class="whitespace-nowrap px-4 py-1.5 text-right tabular-nums">{fmtValue(e.total, unit)} <span class="text-faint">{pct(e.total, total)}</span></td>
                  {/if}
                </tr>
              {:else}
                <tr><td colspan="4" class="px-4 py-6 text-center text-faint">No function matches.</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if !showAll && (needle ? fns.filter((x) => x.name.toLowerCase().includes(needle)).length : fns.length) > 25}
          <button type="button" class="w-full border-t border-line px-4 py-2 text-[12.5px] text-accent hover:bg-surface-2" onclick={() => (showAll = true)}>Show more</button>
        {/if}
      </section>
    {/if}
  {/if}
{/if}
