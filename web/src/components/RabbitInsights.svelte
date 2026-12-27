<script>
  // RabbitMQ insights (GET /api/addons/{id}/insights for a rabbitmq service):
  // the broker's totals and message rates, memory and disk against their
  // alarms, and the queues of the service's vhost with messages ready and
  // unacknowledged, consumers and rates, read from the management API.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { bytes } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  let error = $state(null)
  let filter = $state('')

  const load = () => api.dbInsights(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const tot = $derived(d.totals ?? {})
  const memPct = $derived(d.memory?.limit ? Math.min(100, (d.memory.used / d.memory.limit) * 100) : 0)
  const queues = $derived((d.queues ?? []).filter((q) => !filter || q.name.toLowerCase().includes(filter.toLowerCase())))
  const num = (n) => (n ?? 0).toLocaleString('en')
  const rate = (r) => (r ? `${r >= 10 ? Math.round(r) : r.toFixed(1)}/s` : '0/s')
  const secs = (s) => (s >= 86400 ? `${Math.floor(s / 86400)}d` : s >= 3600 ? `${Math.floor(s / 3600)}h` : s >= 60 ? `${Math.floor(s / 60)}m` : `${s}s`)
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card p-5" aria-labelledby="h-broker">
        <div class="flex flex-wrap items-center gap-3">
          <h2 id="h-broker" class="text-[14px] font-semibold">Broker</h2>
          <span class="text-[12px] text-faint">RabbitMQ {d.version} · Erlang {d.erlang} · up {secs(d.uptime_s ?? 0)}</span>
        </div>
        <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-3">
          <div><dt class="text-muted">Messages</dt><dd class="text-[18px] font-semibold tabular-nums">{num(tot.messages)}</dd><dd class="text-[11.5px] text-faint">{num(tot.ready)} ready · {num(tot.unacked)} unacked</dd></div>
          <div><dt class="text-muted">Connections</dt><dd class="text-[18px] font-semibold tabular-nums">{num(tot.connections)}</dd><dd class="text-[11.5px] text-faint">{num(tot.channels)} channels · {num(tot.consumers)} consumers</dd></div>
          <div><dt class="text-muted">Queues</dt><dd class="text-[18px] font-semibold tabular-nums">{num(tot.queues)}</dd><dd class="text-[11.5px] text-faint">{num(tot.exchanges)} exchanges</dd></div>
        </dl>
        <h3 class="mt-4 text-[12.5px] text-muted">Message rates</h3>
        <dl class="mt-1 grid grid-cols-3 gap-x-4 gap-y-1 text-[12.5px]">
          <div><dt class="text-faint">Publish</dt><dd class="tabular-nums">{rate(d.rates?.publish)}</dd></div>
          <div><dt class="text-faint">Deliver</dt><dd class="tabular-nums">{rate(d.rates?.deliver)}</dd></div>
          <div><dt class="text-faint">Ack</dt><dd class="tabular-nums">{rate(d.rates?.ack)}</dd></div>
        </dl>
      </section>
      <section class="card p-5" aria-labelledby="h-res">
        <h2 id="h-res" class="text-[14px] font-semibold">Memory and disk</h2>
        <div class="mt-3 flex flex-wrap items-baseline gap-x-2 text-[13px]">
          <span class="text-[20px] font-semibold tabular-nums">{bytes(d.memory?.used)}</span>
          <span class="text-muted">of {bytes(d.memory?.limit)} (high watermark)</span>
        </div>
        <div class="mt-2 h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Memory used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(memPct)}>
          <div class="h-full rounded-full {d.memory?.alarm ? 'bg-bad' : memPct > 80 ? 'bg-warn' : 'bg-accent'}" style="width: {memPct}%"></div>
        </div>
        <dl class="mt-4 grid grid-cols-2 gap-4 text-[12.5px]">
          <div><dt class="text-muted">Free disk</dt><dd class="tabular-nums">{bytes(d.disk?.free)}</dd><dd class="text-[11.5px] text-faint">alarm below {bytes(d.disk?.limit)}</dd></div>
          <div><dt class="text-muted">Alarms</dt><dd class={d.memory?.alarm || d.disk?.alarm ? 'font-medium text-bad' : ''}>{d.memory?.alarm ? 'memory' : ''}{d.memory?.alarm && d.disk?.alarm ? ', ' : ''}{d.disk?.alarm ? 'disk' : ''}{!d.memory?.alarm && !d.disk?.alarm ? 'none' : ' (publishers blocked)'}</dd></div>
        </dl>
      </section>
    </div>

    <section class="card overflow-hidden" aria-labelledby="h-queues">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-queues" class="text-[14px] font-semibold">Queues</h2>
        <span class="text-[12px] text-faint">vhost <span class="mono">{d.vhost}</span> · {num(d.queue_count)}{d.truncated ? `, the ${num((d.queues ?? []).length)} with the most messages shown` : ''}</span>
        <input class="input ml-auto h-8 w-48 text-[12.5px]" placeholder="Filter by name" aria-label="Filter queues" bind:value={filter} />
      </div>
      {#if !(d.queues ?? []).length}
        <p class="px-5 py-4 text-[13px] text-muted">No queues in this vhost yet: apps declare them when they connect.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr>
              <th class="px-5 py-2 font-medium">Queue</th>
              <th class="px-3 py-2 text-right font-medium">Ready</th>
              <th class="px-3 py-2 text-right font-medium" title="Delivered to a consumer, not acknowledged yet">Unacked</th>
              <th class="px-3 py-2 text-right font-medium">Consumers</th>
              <th class="px-3 py-2 text-right font-medium">Publish</th>
              <th class="px-3 py-2 text-right font-medium">Deliver</th>
              <th class="px-3 py-2 text-right font-medium">Ack</th>
              <th class="px-5 py-2 text-right font-medium">Memory</th>
            </tr></thead>
            <tbody>
              {#each queues as q (q.name)}
                <tr class="border-t border-line">
                  <td class="px-5 py-2"><span class="mono">{q.name}</span> <span class="text-[11.5px] text-faint">{q.type}{q.durable ? '' : ' · transient'}{q.state && q.state !== 'running' ? ` · ${q.state}` : ''}</span></td>
                  <td class="px-3 py-2 text-right tabular-nums {q.ready > 0 && !q.consumers ? 'text-warn' : ''}" title={q.ready > 0 && !q.consumers ? 'Messages wait and nothing consumes them' : undefined}>{num(q.ready)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(q.unacked)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(q.consumers)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{rate(q.publish_rate)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{rate(q.deliver_rate)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{rate(q.ack_rate)}</td>
                  <td class="px-5 py-2 text-right tabular-nums">{bytes(q.memory_bytes)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
{/if}
