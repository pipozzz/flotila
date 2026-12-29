<script>
  // Project settings: how many pinned snapshots each database or app may
  // keep per repository (backups.max_pinned; default 10). Pinned snapshots
  // are kept by the retention policy until someone unpins them.
  import Icon from './Icon.svelte'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(backups, message); {} removes it
  let busy = $state(false)
  let max = $state(0)
  follow(() => p.backups?.max_pinned ?? 10, (v) => { max = v })
  const changed = $derived(Number(max) !== (p.backups?.max_pinned ?? 10))
  async function submit(e) {
    e.preventDefault()
    const n = Number(max)
    if (!(Number.isInteger(n) && n >= 1 && n <= 100)) { toast('Pinned snapshots: 1-100', 'bad'); return }
    busy = true
    const { max_pinned: _, ...rest } = p.backups ?? {} // other backup settings (anomaly) stay
    try { await save(n === 10 ? rest : { ...rest, max_pinned: n }, `Up to ${n} pinned snapshots per database or app`) }
    catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-pins">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="pin" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-pins" class="text-[15px] font-semibold">Pinned backups</h2>
      <p class="mt-0.5 text-[13px] text-muted">A pinned snapshot is kept by the retention policy (in both repositories) until someone unpins it; pin one on a database's or app's Backups tab, or start a pinned backup there. This limits how many each database or app keeps per repository.</p>
    </div>
    <div class="flex items-end gap-2">
      <label class="grid gap-1 text-[12px] text-muted" for="pins-max">Per database
        <input id="pins-max" type="number" min="1" max="100" class="input h-9 w-24" bind:value={max} disabled={!can.admin(p.name)} />
      </label>
      {#if can.admin(p.name)}<button type="submit" class="btn-outline h-9" disabled={busy || !changed}>{busy ? 'Saving…' : 'Save'}</button>{/if}
    </div>
  </div>
</form>
