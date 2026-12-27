<script>
  // Redpanda insights (GET /api/addons/{id}/insights for a redpanda service):
  // the broker's version and disk, the topics with partitions, messages and
  // retention, and the consumer groups with their lag per topic, read by
  // rpk through exec in the broker's task. Topic and group names are the
  // apps' data: shown as text only.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { bytes } from '../lib/format.js'
  import Icon from './Icon.svelte'

  let { id } = $props()
  let v = $state(null)
  let error = $state(null)
  let filter = $state('')
  let open = $state({}) // group name → its topics shown

  const load = () => api.dbInsights(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const q = $derived(filter.trim().toLowerCase())
  const topics = $derived((d.topics ?? []).filter((t) => !q || t.name.toLowerCase().includes(q)))
  const groups = $derived((d.groups ?? []).filter((g) => !q || g.name.toLowerCase().includes(q) || g.topics.some((t) => t.topic.toLowerCase().includes(q))))
  const diskPct = $derived(d.disk_total ? Math.min(100, ((d.disk_total - d.disk_free) / d.disk_total) * 100) : 0)
  const num = (n) => (n ?? 0).toLocaleString('en')
  // Retention: -1 is forever; otherwise the largest whole unit.
  const dur = (ms) => {
    if (ms == null) return '–'
    if (ms < 0) return 'forever'
    const s = ms / 1000
    return s >= 86400 && s % 86400 === 0 ? `${s / 86400} d` : s >= 3600 ? `${Math.round(s / 3600)} h` : s >= 60 ? `${Math.round(s / 60)} min` : `${s} s`
  }
  const retention = (t) => {
    const parts = [dur(t.retention_ms)]
    if (t.retention_bytes != null && t.retention_bytes >= 0) parts.push(`${bytes(t.retention_bytes)} per partition`)
    return parts.join(' · ')
  }
  // Group states as Kafka names them; never colour alone.
  const groupState = (s) => ({
    Stable: { icon: 'check', cls: 'text-ok', word: 'Stable' },
    Empty: { icon: 'pause', cls: 'text-faint', word: 'No members' },
    PreparingRebalance: { icon: 'rotate', cls: 'text-warn', word: 'Rebalancing' },
    CompletingRebalance: { icon: 'rotate', cls: 'text-warn', word: 'Rebalancing' },
    Dead: { icon: 'x', cls: 'text-bad', word: 'Dead' },
  })[s] ?? { icon: 'alert', cls: 'text-muted', word: s || 'Unknown' }
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card p-5" aria-labelledby="h-rp-broker">
        <div class="flex flex-wrap items-center gap-3">
          <h2 id="h-rp-broker" class="text-[14px] font-semibold">Broker</h2>
          <span class="text-[12px] text-faint">Redpanda {d.version || '–'}</span>
          {#if d.alive === false}<span class="inline-flex items-center gap-1 text-[12px] text-bad"><Icon name="alert" class="size-3.5" />Not alive</span>{/if}
        </div>
        <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-3">
          <div><dt class="text-muted">Topics</dt><dd class="text-[18px] font-semibold tabular-nums">{num(d.topic_count)}</dd><dd class="text-[11.5px] text-faint">{num(d.partitions)} partitions</dd></div>
          <div><dt class="text-muted">Messages</dt><dd class="text-[18px] font-semibold tabular-nums">{num(d.messages)}</dd><dd class="text-[11.5px] text-faint">kept, all topics</dd></div>
          <div><dt class="text-muted">Consumer lag</dt><dd class="text-[18px] font-semibold tabular-nums">{num(d.total_lag)}</dd><dd class="text-[11.5px] text-faint">{num(d.group_count)} groups</dd></div>
        </dl>
      </section>
      <section class="card p-5" aria-labelledby="h-rp-disk">
        <h2 id="h-rp-disk" class="text-[14px] font-semibold">Disk</h2>
        {#if d.disk_total}
          <div class="mt-3 flex flex-wrap items-baseline gap-x-2 text-[13px]">
            <span class="text-[20px] font-semibold tabular-nums">{bytes(d.disk_total - d.disk_free)}</span>
            <span class="text-muted">of {bytes(d.disk_total)} used on the volume's disk</span>
          </div>
          <div class="mt-2 h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Disk used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(diskPct)}>
            <div class="h-full rounded-full {diskPct > 90 ? 'bg-bad' : diskPct > 80 ? 'bg-warn' : 'bg-accent'}" style="width: {diskPct}%"></div>
          </div>
        {:else}
          <p class="mt-3 text-[13px] text-muted">The broker did not report its disk.</p>
        {/if}
        {#if d.data_bytes}<p class="mt-2 text-[12px] text-faint">The data directory holds {bytes(d.data_bytes)}. Producers are refused below 1 GiB free.</p>{/if}
      </section>
    </div>

    <div class="flex items-center gap-3">
      <input class="input h-8 w-60 text-[12.5px]" placeholder="Filter topics and groups" aria-label="Filter topics and consumer groups" bind:value={filter} />
      {#if d.truncated}<span class="text-[12px] text-faint">Only the first 500 topics and groups are listed.</span>{/if}
    </div>

    <section class="card overflow-hidden" aria-labelledby="h-rp-topics">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-rp-topics" class="text-[14px] font-semibold">Topics</h2>
        <span class="text-[12px] text-faint">{num(d.topic_count)}, most messages first; internal topics left out</span>
      </div>
      {#if !(d.topics ?? []).length}
        <p class="px-5 py-4 text-[13px] text-muted">No topics yet: apps create them when they first produce (or with <code class="mono">rpk topic create</code> in the terminal).</p>
      {:else if !topics.length}
        <p class="px-5 py-4 text-[13px] text-muted">No topic matches the filter.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr>
              <th scope="col" class="px-5 py-2 font-medium">Topic</th>
              <th scope="col" class="px-3 py-2 text-right font-medium">Partitions</th>
              <th scope="col" class="px-3 py-2 text-right font-medium" title="Offsets between each partition's start and end; compacted topics hold fewer">Messages</th>
              <th scope="col" class="px-3 py-2 font-medium">Retention</th>
              <th scope="col" class="px-5 py-2 font-medium">Cleanup</th>
            </tr></thead>
            <tbody>
              {#each topics as t (t.name)}
                <tr class="border-t border-line align-top">
                  <td class="max-w-[22rem] px-5 py-2">
                    <span class="mono block truncate" title={t.name}>{t.name}</span>
                    {#if t.error}<span class="inline-flex items-center gap-1 text-[11.5px] text-bad"><Icon name="alert" class="size-3" />{t.error}</span>{/if}
                  </td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(t.partitions)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(t.messages)}</td>
                  <td class="px-3 py-2 text-muted">{retention(t)}</td>
                  <td class="px-5 py-2 text-muted">{t.cleanup_policy || '–'}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-rp-groups">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-rp-groups" class="text-[14px] font-semibold">Consumer groups</h2>
        <span class="text-[12px] text-faint">{num(d.group_count)}, most lag first</span>
      </div>
      {#if !(d.groups ?? []).length}
        <p class="px-5 py-4 text-[13px] text-muted">No consumer groups yet: they appear when a consumer with a group ID commits offsets.</p>
      {:else if !groups.length}
        <p class="px-5 py-4 text-[13px] text-muted">No group matches the filter.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr>
              <th scope="col" class="px-5 py-2 font-medium">Group</th>
              <th scope="col" class="px-3 py-2 font-medium">State</th>
              <th scope="col" class="px-3 py-2 text-right font-medium">Members</th>
              <th scope="col" class="px-5 py-2 text-right font-medium" title="Messages produced but not yet committed by the group">Lag</th>
            </tr></thead>
            <tbody>
              {#each groups as g (g.name)}
                {@const st = groupState(g.state)}
                <tr class="border-t border-line align-top">
                  <td class="max-w-[22rem] px-5 py-2">
                    {#if g.topics.length}
                      <button type="button" class="inline-flex max-w-full items-center gap-1 text-left hover:underline" aria-expanded={!!open[g.name]} onclick={() => (open[g.name] = !open[g.name])}>
                        <Icon name="chevron" class="size-3 shrink-0 transition-transform {open[g.name] ? 'rotate-90' : ''}" />
                        <span class="mono truncate" title={g.name}>{g.name}</span>
                      </button>
                    {:else}
                      <span class="mono block truncate" title={g.name}>{g.name}</span>
                    {/if}
                    {#if open[g.name]}
                      <ul class="mt-1 space-y-0.5 pl-4 text-[11.5px] text-muted">
                        {#each g.topics as t (t.topic)}
                          <li class="flex gap-2"><span class="mono truncate" title={t.topic}>{t.topic}</span><span class="text-faint">{num(t.partitions)} partitions</span><span class="ml-auto tabular-nums">lag {num(t.lag)}</span></li>
                        {/each}
                      </ul>
                    {/if}
                  </td>
                  <td class="px-3 py-2"><span class="inline-flex items-center gap-1 {st.cls}"><Icon name={st.icon} class="size-3.5" />{st.word}</span></td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(g.members)}</td>
                  <td class="px-5 py-2 text-right font-medium tabular-nums {g.lag > 0 ? '' : 'text-muted'}">{num(g.lag)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
{/if}
