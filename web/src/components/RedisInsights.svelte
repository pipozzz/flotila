<script>
  // Redis insights (GET /api/addons/{id}/insights for a redis or valkey database):
  // memory against maxmemory, hit rate, evictions, persistence, key space
  // per database, the clients (an admin can kill one), the slow log and a
  // sampled scan for the biggest keys (GET .../insights/keys); the key
  // browser is RedisKeys.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import RedisKeys from './RedisKeys.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, bytes } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  let error = $state(null)
  let pick = $state(null) // a client to kill
  let open = $state(false)
  let busy = $state(false)
  let scanDB = $state(0)
  let scan = $state(null)
  let scanning = $state(false)

  const load = () => api.dbInsights(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const engine = $derived(v?.kind ?? 'redis') // redis or valkey
  const mem = $derived(d.memory ?? {})
  const st = $derived(d.stats ?? {})
  const per = $derived(d.persistence ?? {})
  const memPct = $derived(mem.maxmemory ? Math.min(100, (mem.used / mem.maxmemory) * 100) : 0)
  const num = (n) => (n ?? 0).toLocaleString('en')
  const dur = (us) => (us >= 1e6 ? `${(us / 1e6).toFixed(2)} s` : us >= 1000 ? `${(us / 1000).toFixed(1)} ms` : `${us} µs`)
  const secs = (s) => (s >= 86400 ? `${Math.floor(s / 86400)}d` : s >= 3600 ? `${Math.floor(s / 3600)}h` : s >= 60 ? `${Math.floor(s / 60)}m` : `${s}s`)
  const ttl = (ms) => (ms < 0 ? 'none' : secs(Math.round(ms / 1000)))

  async function reset() {
    busy = true
    try { await api.resetInsights(id); toast('Statistics and the slow log start over.'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function kill() {
    busy = true
    try {
      await api.stopConnection(id, pick.id, 'kill')
      toast(`Client ${pick.id} disconnected.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function scanKeys() {
    scanning = true
    try { scan = await api.redisKeys(id, scanDB) } catch (e) { toast(e.message, 'bad') } finally { scanning = false }
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <section class="card p-5" aria-labelledby="h-m">
      <div class="flex flex-wrap items-center gap-3">
        <h2 id="h-m" class="text-[14px] font-semibold">Memory</h2>
        <span class="text-[12px] text-faint">{engine} {d.version} · up {secs(d.uptime_s ?? 0)}</span>
        <button type="button" class="btn-outline ml-auto h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={reset}><Icon name="rotate" class="size-3" />Reset statistics</button>
      </div>
      <div class="mt-3 flex flex-wrap items-baseline gap-x-2 text-[13px]">
        <span class="text-[20px] font-semibold tabular-nums">{bytes(mem.used)}</span>
        <span class="text-muted">{mem.maxmemory ? `of ${bytes(mem.maxmemory)} maxmemory` : 'used, no maxmemory'}</span>
        <span class="mono ml-auto text-[12px] text-muted">{mem.policy}</span>
      </div>
      {#if mem.maxmemory}
        <div class="mt-2 h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Memory used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(memPct)}>
          <div class="h-full rounded-full {memPct > 90 ? 'bg-bad' : memPct > 75 ? 'bg-warn' : 'bg-accent'}" style="width: {memPct}%"></div>
        </div>
      {:else}
        <p class="mt-1 text-[12px] text-muted">Without a limit {engine} is killed when it outgrows the container. Save <a class="text-accent hover:underline" href={`${href.editDB(id)}?section=size`}>its settings</a> once: it gets a limit that fits its memory (a short restart).</p>
      {/if}
      <dl class="mt-4 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-4">
        <div><dt class="text-muted">Peak</dt><dd class="tabular-nums">{bytes(mem.peak)}</dd></div>
        <div><dt class="text-muted">Resident (RSS)</dt><dd class="tabular-nums">{bytes(mem.rss)}</dd></div>
        <div><dt class="text-muted">Fragmentation</dt><dd class="tabular-nums {mem.fragmentation > 1.5 && (mem.rss ?? 0) > 64 * 1024 * 1024 ? 'text-warn' : ''}">{(mem.fragmentation ?? 0).toFixed(2)}</dd></div>
        <div><dt class="text-muted">Evicted keys</dt><dd class="tabular-nums {st.evicted ? 'text-warn' : ''}">{num(st.evicted)}</dd></div>
      </dl>
    </section>

    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card p-5" aria-labelledby="h-s">
        <h2 id="h-s" class="text-[14px] font-semibold">Traffic</h2>
        <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-3">
          <div><dt class="text-muted">Hit rate</dt><dd class="text-[18px] font-semibold tabular-nums {st.hit_rate != null && st.hit_rate < 0.8 ? 'text-warn' : ''}">{st.hit_rate == null ? '—' : `${(st.hit_rate * 100).toFixed(1)}%`}</dd><dd class="text-[11.5px] text-faint">{num(st.hits)} hits · {num(st.misses)} misses</dd></div>
          <div><dt class="text-muted">Operations</dt><dd class="text-[18px] font-semibold tabular-nums">{num(st.ops_per_sec)}/s</dd><dd class="text-[11.5px] text-faint">{num(st.commands)} commands</dd></div>
          <div><dt class="text-muted">Clients</dt><dd class="text-[18px] font-semibold tabular-nums">{num(st.connected_clients)}</dd><dd class="text-[11.5px] text-faint">{st.blocked_clients ? `${st.blocked_clients} blocked · ` : ''}{st.connections_rejected ? `${st.connections_rejected} rejected` : `of ${num(st.max_clients)}`}</dd></div>
          <div><dt class="text-muted">Expired keys</dt><dd class="tabular-nums">{num(st.expired)}</dd></div>
          <div><dt class="text-muted">Connections</dt><dd class="tabular-nums">{num(st.connections_received)}</dd></div>
        </dl>
      </section>
      <section class="card p-5" aria-labelledby="h-p">
        <h2 id="h-p" class="text-[14px] font-semibold">Persistence</h2>
        <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px]">
          <div><dt class="text-muted">Append-only file</dt><dd>{#if per.aof}<span class={per.aof_status === 'ok' ? 'text-ok' : 'text-bad'}>{per.aof_status === 'ok' ? 'writing' : `last write: ${per.aof_status}`}</span>{per.aof_rewriting ? ' · rewriting' : ''}{:else}off{/if}</dd></div>
          <div><dt class="text-muted">Snapshot (RDB)</dt><dd><span class={per.rdb_status === 'err' ? 'text-bad' : ''}>{per.rdb_saving ? 'saving' : per.rdb_status === 'err' ? 'last save failed' : per.last_save ? `saved ${ago(per.last_save)}` : '—'}</span></dd></div>
          <div><dt class="text-muted">Changes since save</dt><dd class="tabular-nums">{num(per.changes_since_save)}</dd></div>
          <div><dt class="text-muted">State</dt><dd>{per.loading ? 'loading data' : d.role ?? '—'}</dd></div>
        </dl>
      </section>
    </div>

    <section class="card overflow-hidden" aria-labelledby="h-k">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-k" class="text-[14px] font-semibold">Key space</h2>
        <div class="ml-auto flex items-center gap-2">
          <label class="text-[12.5px] text-muted" for="r-db">Biggest keys in</label>
          <select id="r-db" class="input h-8 w-auto py-0 text-[12.5px]" bind:value={scanDB}>
            {#each (d.keyspace?.length ? d.keyspace : [{ db: 0 }]) as k (k.db)}<option value={k.db}>db {k.db}</option>{/each}
          </select>
          <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={scanning} onclick={scanKeys}><Icon name="search" class="size-3" />{scanning ? 'Scanning…' : 'Scan'}</button>
        </div>
      </div>
      {#if !(d.keyspace ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No keys.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Database</th><th class="px-3 py-2 text-right font-medium">Keys</th><th class="px-3 py-2 text-right font-medium">With a TTL</th><th class="px-5 py-2 text-right font-medium">Average TTL</th></tr></thead>
            <tbody>
              {#each d.keyspace as k (k.db)}
                <tr class="border-t border-line"><td class="mono px-5 py-2">db {k.db}</td><td class="px-3 py-2 text-right tabular-nums">{num(k.keys)}</td><td class="px-3 py-2 text-right tabular-nums">{num(k.expires)}</td><td class="px-5 py-2 text-right tabular-nums">{k.avg_ttl_ms ? secs(Math.round(k.avg_ttl_ms / 1000)) : '—'}</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
      {#if scan}
        <div class="border-t border-line px-5 py-3 text-[12px] text-muted">
          Biggest keys of db {scan.db}: {num(scan.scanned)} of {num(scan.total)} keys measured in {scan.ms} ms{scan.sampled ? ' — a sample: the scan stops after 2 seconds or 20,000 keys, so bigger keys may exist.' : ', all of them.'}
        </div>
        {#if !scan.keys.length}<p class="px-5 pb-4 text-[13px] text-muted">No keys.</p>{:else}
          <div class="overflow-x-auto">
            <table class="w-full text-[12.5px]">
              <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Key</th><th class="px-3 py-2 font-medium">Type</th><th class="px-3 py-2 text-right font-medium">TTL</th><th class="px-5 py-2 text-right font-medium">Memory</th></tr></thead>
              <tbody>
                {#each scan.keys as k (k.key)}
                  <tr class="border-t border-line"><td class="mono max-w-[60ch] px-5 py-2"><span class="line-clamp-1 break-all" title={k.key}>{k.key}</span></td><td class="px-3 py-2 text-muted">{k.type}</td><td class="px-3 py-2 text-right tabular-nums">{ttl(k.ttl_ms)}</td><td class="px-5 py-2 text-right tabular-nums">{bytes(k.bytes)}</td></tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      {/if}
    </section>

    <RedisKeys {id} keyspace={d.keyspace} />

    <section class="card overflow-hidden" aria-labelledby="h-sl">
      <div class="border-b border-line px-5 py-3"><h2 id="h-sl" class="text-[14px] font-semibold">Slow log</h2><p class="text-[12px] text-muted">Commands that took longer than <span class="mono">slowlog-log-slower-than</span> (10 ms by default), newest first.</p></div>
      {#if d.slowlog == null}<p class="px-5 py-4 text-[13px] text-muted">The slow log needs redis 7 (or valkey) or newer here.</p>
      {:else if !d.slowlog.length}<p class="px-5 py-4 text-[13px] text-muted">No slow commands.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Command</th><th class="px-3 py-2 text-right font-medium">Took</th><th class="px-3 py-2 font-medium">Client</th><th class="px-5 py-2 text-right font-medium">When</th></tr></thead>
            <tbody>
              {#each d.slowlog as e (e.id)}
                <tr class="border-t border-line align-top">
                  <td class="mono max-w-[60ch] px-5 py-2"><span class="line-clamp-2 break-all" title={e.command.join(' ')}>{e.command.join(' ')}</span></td>
                  <td class="px-3 py-2 text-right tabular-nums">{dur(e.duration_us)}</td>
                  <td class="px-3 py-2 text-muted">{e.name || e.client || '—'}</td>
                  <td class="px-5 py-2 text-right text-muted">{ago(e.time)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-c">
      <h2 id="h-c" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Clients <span class="font-normal text-muted">{(d.clients ?? []).length}</span></h2>
      {#if !(d.clients ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No clients.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">ID</th><th class="px-3 py-2 font-medium">Client</th><th class="px-3 py-2 font-medium">Last command</th><th class="px-3 py-2 text-right font-medium">Idle</th><th class="px-3 py-2 text-right font-medium">Memory</th><th class="px-5 py-2"></th></tr></thead>
            <tbody>
              {#each d.clients as c (c.id)}
                <tr class="border-t border-line align-top">
                  <td class="mono px-5 py-2">{c.id}</td>
                  <td class="px-3 py-2"><span class="mono">{c.addr}</span>{#if c.name}<span class="text-muted"> · {c.name}</span>{/if}<div class="text-[11.5px] text-faint">db {c.db}{c.user ? ` · ${c.user}` : ''} · connected {secs(c.age_s)}</div></td>
                  <td class="mono px-3 py-2">{c.cmd}{#if c.flags?.includes('b')}<div class="text-[11.5px] text-warn">blocked</div>{/if}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{secs(c.idle_s)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{c.mem_bytes ? bytes(c.mem_bytes) : '—'}</td>
                  <td class="whitespace-nowrap px-5 py-2 text-right">
                    {#if can.admin(id)}<button type="button" class="btn-outline h-7 px-2 text-[12px] text-bad" onclick={() => { pick = c; open = true }}>Kill</button>{/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  </div>
{/if}

<Modal bind:open title="Disconnect the client?">
  <p>Client <span class="mono">{pick?.id}</span> ({pick?.addr}) is disconnected; a command it is running finishes first. Apps usually reconnect.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Keep it</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={kill}>{busy ? 'Working…' : 'Kill'}</button>
  {/snippet}
</Modal>
