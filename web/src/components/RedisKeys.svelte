<script>
  // Redis key browser (on the Insights tab): keys by a SCAN pattern a page
  // at a time (GET .../insights/keys/browse), a key's value as a preview
  // (GET .../insights/key) and, for the project's admin, a TTL, persist
  // and delete (POST .../insights/key). Keys travel as key_hex, so binary
  // names work; they are shown escaped and marked "binary".
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { bytes } from '../lib/format.js'

  let { id, keyspace = [] } = $props()
  let db = $state(0)
  let pattern = $state('')
  let page = $state(null) // { cursor, keys, ms } of everything loaded so far
  let loading = $state(false)
  let open = $state(false)
  let key = $state(null) // the preview
  let keyErr = $state(null)
  let ttlS = $state(3600)
  let busy = $state(false)
  let confirmDel = $state(false)

  const secs = (s) => (s >= 86400 ? `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h` : s >= 3600 ? `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m` : s >= 60 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${s}s`)
  const ttl = (ms) => (ms < 0 ? 'none' : secs(Math.round(ms / 1000)))
  const num = (n) => (n ?? 0).toLocaleString('en')
  const dbs = $derived(keyspace?.length ? keyspace.map((k) => k.db) : [0])

  async function search(more = false) {
    loading = true
    try {
      const r = await api.redisBrowse(id, { db, pattern, cursor: more ? page.cursor : '0' })
      if (more) {
        const have = new Set(page.keys.map((k) => k.key_hex))
        page = { ...r, keys: [...page.keys, ...r.keys.filter((k) => !have.has(k.key_hex))], ms: page.ms + r.ms }
      } else page = r
    } catch (e) { toast(e.message, 'bad') } finally { loading = false }
  }
  async function show(k) {
    key = { ...k, loading: true }
    keyErr = null
    confirmDel = false
    open = true
    try { key = await api.redisKey(id, page.db, k.key_hex) } catch (e) { keyErr = e }
  }
  async function act(action) {
    busy = true
    try {
      const body = { db: page.db, key_hex: key.key_hex, action, ...(action === 'expire' ? { ttl_s: +ttlS } : {}) }
      await api.redisKeyAction(id, body)
      if (action === 'delete') {
        page = { ...page, keys: page.keys.filter((k) => k.key_hex !== key.key_hex) }
        toast('Key deleted.')
        open = false
        return
      }
      toast(action === 'expire' ? `The key expires in ${secs(+ttlS)}.` : 'The key no longer expires.')
      key = await api.redisKey(id, page.db, key.key_hex)
      page = { ...page, keys: page.keys.map((k) => (k.key_hex === key.key_hex ? { ...k, ttl_ms: key.ttl_ms } : k)) }
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

{#snippet blob(b)}
  <span class="whitespace-pre-wrap break-all">{b.text}</span>{#if b.truncated}<span class="text-faint"> … ({bytes(b.size)})</span>{/if}{#if b.binary}<span class="ml-1 rounded bg-surface-2 px-1 text-[10.5px] text-muted">binary</span>{/if}
{/snippet}

<section class="card overflow-hidden" aria-labelledby="h-kb">
  <div class="border-b border-line px-5 py-3">
    <h2 id="h-kb" class="text-[14px] font-semibold">Keys</h2>
    <p class="text-[12px] text-muted">Browse keys by a pattern (<span class="mono">*</span>, <span class="mono">?</span>, <span class="mono">[abc]</span>) with <span class="mono">SCAN</span>, a page at a time; open one to see its value.</p>
    <form class="mt-3 flex flex-wrap items-center gap-2" onsubmit={(e) => { e.preventDefault(); search() }}>
      <label class="sr-only" for="kb-db">Database</label>
      <select id="kb-db" class="input h-8 w-auto py-0 text-[12.5px]" bind:value={db}>
        {#each dbs as n (n)}<option value={n}>db {n}</option>{/each}
      </select>
      <label class="sr-only" for="kb-pat">Pattern</label>
      <input id="kb-pat" class="input mono h-8 min-w-[16ch] flex-1 py-0 text-[12.5px]" placeholder="user:*" bind:value={pattern} />
      <button type="submit" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={loading}><Icon name="search" class="size-3" />{loading && !page ? 'Searching…' : 'Search'}</button>
    </form>
  </div>
  {#if page}
    {#if !page.keys.length}
      <p class="px-5 py-4 text-[13px] text-muted">{page.cursor === '0' ? `No keys match ${page.pattern} in db ${page.db}.` : 'No matching keys in this part of the key space yet.'}</p>
    {:else}
      <div class="overflow-x-auto">
        <table class="w-full text-[12.5px]">
          <thead class="text-left text-muted"><tr><th class="px-5 py-2 font-medium">Key</th><th class="px-3 py-2 font-medium">Type</th><th class="px-3 py-2 text-right font-medium">TTL</th><th class="px-5 py-2 text-right font-medium">Memory</th></tr></thead>
          <tbody>
            {#each page.keys as k (k.key_hex)}
              <tr class="border-t border-line">
                <td class="mono max-w-[60ch] px-5 py-2">
                  <button type="button" class="line-clamp-1 break-all text-left text-accent hover:underline" title={k.key} onclick={() => show(k)}>{k.key}</button>
                  {#if k.binary}<span class="rounded bg-surface-2 px-1 text-[10.5px] text-muted">binary</span>{/if}
                </td>
                <td class="px-3 py-2 text-muted">{k.type}</td>
                <td class="px-3 py-2 text-right tabular-nums">{ttl(k.ttl_ms)}</td>
                <td class="px-5 py-2 text-right tabular-nums">{bytes(k.bytes)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    <div class="flex items-center gap-3 border-t border-line px-5 py-2.5 text-[12px] text-muted">
      <span>{num(page.keys.length)} keys{page.cursor === '0' ? ', the whole key space scanned' : ''} · {page.ms} ms</span>
      {#if page.cursor !== '0'}<button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" disabled={loading} onclick={() => search(true)}>{loading ? 'Loading…' : 'Load more'}</button>{/if}
    </div>
  {/if}
</section>

<Modal bind:open title="Key" xl>
  {#if key}
    <div class="mono break-all text-[13px] text-ink">{key.key}{#if key.binary}<span class="ml-1 rounded bg-surface-2 px-1 font-sans text-[10.5px] text-muted">binary</span>{/if}</div>
    {#if keyErr}
      <ErrorState error={keyErr} retry={() => show(key)} what="the key" compact class="mt-3" />
    {:else if key.loading}
      <Skeleton kind="lines" rows={4} class="mt-3" />
    {:else}
      <dl class="mt-3 grid grid-cols-2 gap-3 text-[12.5px] sm:grid-cols-4">
        <div><dt class="text-muted">Type</dt><dd class="text-ink">{key.type}</dd></div>
        <div><dt class="text-muted">{key.type === 'string' ? 'Size' : 'Items'}</dt><dd class="tabular-nums text-ink">{key.length < 0 ? '—' : key.type === 'string' ? bytes(key.length) : num(key.length)}</dd></div>
        <div><dt class="text-muted">TTL</dt><dd class="tabular-nums text-ink">{ttl(key.ttl_ms)}</dd></div>
        <div><dt class="text-muted">Memory</dt><dd class="tabular-nums text-ink">{bytes(key.bytes)}</dd></div>
      </dl>
      <div class="mt-3 max-h-[45vh] overflow-auto rounded-lg border border-line bg-surface-2/50 text-[12.5px] text-ink">
        {#if key.type === 'string' && key.value}
          <div class="mono p-3">{@render blob(key.value)}</div>
        {:else if !key.items.length}
          <p class="p-3 text-muted">{key.length < 0 ? `No preview for the type ${key.type}.` : 'Empty.'}</p>
        {:else}
          <table class="mono w-full">
            <tbody>
              {#each key.items as it, i (i)}
                <tr class="border-t border-line align-top first:border-t-0">
                  {#if key.type === 'hash'}
                    <td class="w-1/3 px-3 py-1.5 text-muted">{@render blob(it.field)}</td><td class="px-3 py-1.5">{@render blob(it.value)}</td>
                  {:else if key.type === 'zset'}
                    <td class="px-3 py-1.5">{@render blob(it.value)}</td><td class="w-[16ch] px-3 py-1.5 text-right tabular-nums text-muted">{it.score}</td>
                  {:else if key.type === 'stream'}
                    <td class="w-[22ch] px-3 py-1.5 text-muted">{it.id}</td>
                    <td class="px-3 py-1.5">{#each it.fields as f, j (j)}<div><span class="text-muted">{@render blob(f.field)}</span> {@render blob(f.value)}</div>{/each}</td>
                  {:else}
                    {#if key.type === 'list'}<td class="w-[6ch] px-3 py-1.5 text-right tabular-nums text-faint">{i}</td>{/if}
                    <td class="px-3 py-1.5">{@render blob(it.value)}</td>
                  {/if}
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
      </div>
      {#if key.more}<p class="mt-1.5 text-[12px] text-faint">The first {num(key.items.length)} of {num(key.length)} items.</p>{/if}
      {#if can.admin(id)}
        <div class="mt-4 flex flex-wrap items-center gap-2 border-t border-line pt-4">
          <label class="text-[12.5px] text-muted" for="kb-ttl">Expire in (seconds)</label>
          <input id="kb-ttl" type="number" min="1" class="input h-8 w-[12ch] py-0 text-[12.5px]" bind:value={ttlS} />
          <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={busy || !(ttlS >= 1)} onclick={() => act('expire')}>Set TTL</button>
          {#if key.ttl_ms >= 0}<button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={() => act('persist')}>Persist</button>{/if}
          {#if confirmDel}
            <span class="ml-auto text-[12.5px] text-bad">Delete this key?</span>
            <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={() => (confirmDel = false)}>Keep it</button>
            <button type="button" class="btn-primary h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={() => act('delete')}>{busy ? 'Deleting…' : 'Delete'}</button>
          {:else}
            <button type="button" class="btn-outline ml-auto h-8 px-2.5 text-[12.5px] text-bad" disabled={busy} onclick={() => (confirmDel = true)}><Icon name="x" class="size-3" />Delete</button>
          {/if}
        </div>
      {/if}
    {/if}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
  {/snippet}
</Modal>
