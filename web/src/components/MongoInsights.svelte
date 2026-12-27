<script>
  // MongoDB insights (GET /api/addons/{id}/insights for a mongodb database):
  // a serverStatus summary (connections, operations, memory, WiredTiger
  // cache), the slowest operations from the profiler (the database's
  // profile option), collections with sizes and index sizes, and the client
  // operations in progress, which an admin can kill (killOp).
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago, bytes } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  let error = $state(null)
  let pick = $state(null) // an operation to kill
  let open = $state(false)
  let busy = $state(false)
  let shown = $state({}) // collections with their indexes open

  const load = () => api.dbInsights(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 10000)
    return () => clearInterval(t)
  })
  const d = $derived(v?.data ?? {})
  const conn = $derived(d.connections ?? {})
  const ops = $derived(d.opcounters ?? {})
  const cache = $derived(d.cache ?? {})
  const cachePct = $derived(cache.max_bytes ? Math.min(100, (cache.bytes / cache.max_bytes) * 100) : 0)
  const userDBs = $derived((d.databases ?? []).filter((x) => !x.system))
  const num = (n) => (n ?? 0).toLocaleString('en')
  const secs = (s) => (s >= 86400 ? `${Math.floor(s / 86400)}d` : s >= 3600 ? `${Math.floor(s / 3600)}h` : s >= 60 ? `${Math.floor(s / 60)}m` : `${s}s`)
  const ms = (n) => (n >= 1000 ? `${(n / 1000).toFixed(2)} s` : `${n} ms`)
  const running = (us) => (us >= 1e6 ? `${(us / 1e6).toFixed(1)} s` : us >= 1000 ? `${(us / 1000).toFixed(0)} ms` : `${us} µs`)
  const unused = (i) => i.ops === 0 && i.name !== '_id_'

  async function reset() {
    busy = true
    try { await api.resetInsights(id); toast('The profiler starts over.'); await load() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function kill() {
    busy = true
    try {
      await api.stopConnection(id, pick.opid, 'kill')
      toast(`Operation ${pick.opid} killed.`)
      open = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the insights" compact={!!v} class="mb-4" />{/if}
{#if !v}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <div class="grid gap-4">
    <div class="grid gap-4 lg:grid-cols-2">
      <section class="card p-5" aria-labelledby="h-srv">
        <div class="flex flex-wrap items-center gap-3">
          <h2 id="h-srv" class="text-[14px] font-semibold">Server</h2>
          <span class="text-[12px] text-faint">MongoDB {d.version} · up {secs(d.uptime_s ?? 0)}</span>
        </div>
        <dl class="mt-3 grid grid-cols-2 gap-4 text-[12.5px] sm:grid-cols-3">
          <div><dt class="text-muted">Connections</dt><dd class="text-[18px] font-semibold tabular-nums">{num(conn.current)}</dd><dd class="text-[11.5px] text-faint">{num(conn.active)} active · {num(conn.available)} free</dd></div>
          <div><dt class="text-muted">Resident memory</dt><dd class="text-[18px] font-semibold tabular-nums">{num(d.memory?.resident_mb)} MB</dd><dd class="text-[11.5px] text-faint">{num(d.memory?.virtual_mb)} MB virtual</dd></div>
          <div><dt class="text-muted">Created connections</dt><dd class="tabular-nums">{num(conn.total_created)}</dd></div>
        </dl>
        <h3 class="mt-4 text-[12.5px] text-muted">Operations since the start</h3>
        <dl class="mt-1 grid grid-cols-3 gap-x-4 gap-y-1 text-[12.5px] sm:grid-cols-6">
          {#each [['insert', 'Insert'], ['query', 'Query'], ['update', 'Update'], ['delete', 'Delete'], ['getmore', 'Getmore'], ['command', 'Command']] as [k, label] (k)}
            <div><dt class="text-faint">{label}</dt><dd class="tabular-nums">{num(ops[k])}</dd></div>
          {/each}
        </dl>
      </section>
      <section class="card p-5" aria-labelledby="h-cache">
        <h2 id="h-cache" class="text-[14px] font-semibold">WiredTiger cache</h2>
        <div class="mt-3 flex flex-wrap items-baseline gap-x-2 text-[13px]">
          <span class="text-[20px] font-semibold tabular-nums">{bytes(cache.bytes)}</span>
          <span class="text-muted">of {bytes(cache.max_bytes)}</span>
        </div>
        <div class="mt-2 h-2 overflow-hidden rounded-full bg-surface-2" role="meter" aria-label="Cache used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(cachePct)}>
          <div class="h-full rounded-full {cachePct > 95 ? 'bg-warn' : 'bg-accent'}" style="width: {cachePct}%"></div>
        </div>
        <dl class="mt-4 grid grid-cols-3 gap-4 text-[12.5px]">
          <div><dt class="text-muted">Dirty</dt><dd class="tabular-nums">{bytes(cache.dirty_bytes)}</dd></div>
          <div><dt class="text-muted" title="Read from disk into the cache since the start; growing fast means the working set does not fit">Read in</dt><dd class="tabular-nums">{bytes(cache.read_bytes)}</dd></div>
          <div><dt class="text-muted">Written out</dt><dd class="tabular-nums">{bytes(cache.written_bytes)}</dd></div>
        </dl>
      </section>
    </div>

    <section class="card overflow-hidden" aria-labelledby="h-slow">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-slow" class="text-[14px] font-semibold">Slow operations</h2>
        {#if d.profile_level}<span class="text-[12px] text-faint">profiler: slower than {d.slowms} ms</span>{/if}
        {#if v.enabled}<button type="button" class="btn-outline ml-auto h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={reset}><Icon name="rotate" class="size-3" />Clear profiler</button>{/if}
      </div>
      {#if !d.profile_level}
        <p class="px-5 py-4 text-[13px] text-muted">
          {#if v.enabled}The profiler is set but MongoDB has not restarted since; slow operations appear after the next restart or deploy of the database.
          {:else}The profiler is off. Set a slow operation threshold (<span class="mono">profile.slowms</span>) in <a class="text-accent hover:underline" href={href.editDB(id)}>the settings</a>; saving restarts the database.{/if}
        </p>
      {:else if !(d.slow ?? []).length}
        <p class="px-5 py-4 text-[13px] text-muted">No operation slower than {d.slowms} ms recorded.</p>
      {:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Operation</th><th class="px-3 py-2 text-right font-medium">Time</th><th class="px-3 py-2 text-right font-medium" title="Documents read to answer; far more than returned hints at a missing index">Examined</th><th class="px-3 py-2 text-right font-medium">Returned</th><th class="px-5 py-2 font-medium">Plan</th></tr></thead>
            <tbody>
              {#each d.slow as s, i (i)}
                <tr class="border-t border-line align-top">
                  <td class="max-w-[60ch] px-5 py-2"><span class="mono">{s.op}</span> <span class="mono text-muted">{s.ns}</span><div class="mono line-clamp-2 break-all text-[11.5px] text-faint" title={s.command}>{s.command}</div><div class="text-[11.5px] text-faint">{ago(s.ts)}{s.app ? ` · ${s.app}` : ''}</div></td>
                  <td class="px-3 py-2 text-right tabular-nums">{ms(s.millis)}</td>
                  <td class="px-3 py-2 text-right tabular-nums {s.docs_examined > 100 * Math.max(s.returned, 1) ? 'text-warn' : ''}">{num(s.docs_examined)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(s.returned)}</td>
                  <td class="mono px-5 py-2 {s.plan === 'COLLSCAN' ? 'text-warn' : 'text-muted'}">{s.plan || '—'}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-coll">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 id="h-coll" class="text-[14px] font-semibold">Collections</h2>
        <span class="text-[12px] text-faint">{userDBs.map((x) => `${x.name} ${bytes(x.size_bytes)}`).join(' · ')}</span>
      </div>
      {#if !(d.collections ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No collections.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Collection</th><th class="px-3 py-2 text-right font-medium">Documents</th><th class="px-3 py-2 text-right font-medium" title="Uncompressed">Data</th><th class="px-3 py-2 text-right font-medium">On disk</th><th class="px-5 py-2 text-right font-medium">Indexes</th></tr></thead>
            <tbody>
              {#each d.collections as c (c.database + '.' + c.name)}
                {@const key = c.database + '.' + c.name}
                <tr class="border-t border-line align-top">
                  <td class="px-5 py-2">
                    <button type="button" class="mono text-left hover:underline" aria-expanded={!!shown[key]} onclick={() => (shown[key] = !shown[key])}><span class="text-muted">{c.database}.</span>{c.name}</button>
                    {#if c.capped}<span class="ml-1 rounded bg-surface-2 px-1 text-[11px] text-muted">capped</span>{/if}
                    {#if c.indexes.some(unused)}<span class="ml-1 rounded bg-warn/15 px-1 text-[11px] text-warn">unused index</span>{/if}
                    {#if c.error}<div class="text-[11.5px] text-bad">{c.error}</div>{/if}
                  </td>
                  <td class="px-3 py-2 text-right tabular-nums">{num(c.count)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{bytes(c.size_bytes)}</td>
                  <td class="px-3 py-2 text-right tabular-nums">{bytes(c.storage_bytes)}</td>
                  <td class="px-5 py-2 text-right tabular-nums">{bytes(c.index_bytes)} <span class="text-faint">({c.indexes.length})</span></td>
                </tr>
                {#if shown[key]}
                  {#each c.indexes as i (i.name)}
                    <tr class="bg-surface-2/40 text-[12px]">
                      <td class="mono px-5 py-1.5 pl-9">{i.name} <span class="text-muted">{i.keys}</span></td>
                      <td class="px-3 py-1.5 text-right tabular-nums {unused(i) ? 'text-warn' : 'text-muted'}" colspan="3">{i.ops == null ? '' : `${num(i.ops)} uses${i.since ? ` since ${ago(i.since)}` : ''}`}</td>
                      <td class="px-5 py-1.5 text-right tabular-nums">{bytes(i.bytes)}</td>
                    </tr>
                  {/each}
                {/if}
              {/each}
            </tbody>
          </table>
        </div>
        {#if d.truncated}<p class="border-t border-line px-5 py-2 text-[12px] text-faint">Only the first collections are measured.</p>{/if}
      {/if}
    </section>

    <section class="card overflow-hidden" aria-labelledby="h-ops">
      <h2 id="h-ops" class="border-b border-line px-5 py-3 text-[14px] font-semibold">Current operations <span class="font-normal text-muted">{(d.operations ?? []).length}</span></h2>
      {#if !(d.operations ?? []).length}<p class="px-5 py-4 text-[13px] text-muted">No client operations running.</p>{:else}
        <div class="overflow-x-auto">
          <table class="w-full text-[12.5px]">
            <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">opid</th><th class="px-3 py-2 font-medium">Client</th><th class="px-3 py-2 font-medium">Operation</th><th class="px-3 py-2 text-right font-medium">Running</th><th class="px-5 py-2"></th></tr></thead>
            <tbody>
              {#each d.operations as o (o.opid)}
                <tr class="border-t border-line align-top">
                  <td class="mono px-5 py-2">{o.opid}</td>
                  <td class="px-3 py-2"><span class="mono">{o.user || '—'}</span>{#if o.app}<span class="text-muted"> · {o.app}</span>{/if}<div class="text-[11.5px] text-faint">{o.client}</div></td>
                  <td class="max-w-[55ch] px-3 py-2"><span class="mono">{o.op}</span> <span class="mono text-muted">{o.ns}</span>{#if o.waiting_for_lock}<span class="ml-1 text-[11px] text-warn">waiting for a lock</span>{/if}<div class="mono line-clamp-2 break-all text-[11.5px] text-faint" title={o.command}>{o.command}</div></td>
                  <td class="px-3 py-2 text-right tabular-nums">{running(o.micros_running)}</td>
                  <td class="whitespace-nowrap px-5 py-2 text-right">
                    {#if can.admin(id)}<button type="button" class="btn-outline h-7 px-2 text-[12px] text-bad" onclick={() => { pick = o; open = true }}>Kill</button>{/if}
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

<Modal bind:open title="Kill the operation?">
  <p>Operation <span class="mono">{pick?.opid}</span> ({pick?.op} on <span class="mono">{pick?.ns || '—'}</span>) is stopped with <span class="mono">killOp</span>; the client gets an error, its connection stays open.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Keep it</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={kill}>{busy ? 'Working…' : 'Kill'}</button>
  {/snippet}
</Modal>
