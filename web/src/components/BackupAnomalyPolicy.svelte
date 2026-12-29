<script>
  // Project settings: thresholds of the backup_anomaly alert
  // (backups.anomaly, #825): a backup this many percent smaller or times
  // slower than the median of the 7 before it, or this many failures in a
  // row. A database's backup.anomaly overrides each one.
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(backups, message)
  let busy = $state(false)
  let off = $state(false), shrink = $state(50), slow = $state(3), failures = $state(3)
  const cur = $derived(p.backups?.anomaly ?? {})
  follow(() => cur, () => { off = !!cur.off; shrink = cur.shrink_percent || 50; slow = cur.slow_factor || 3; failures = cur.failures || 3 })
  const changed = $derived(off !== !!cur.off || Number(shrink) !== (cur.shrink_percent || 50) || Number(slow) !== (cur.slow_factor || 3) || Number(failures) !== (cur.failures || 3))
  const admin = $derived(can.admin(p.name))
  async function submit(e) {
    e.preventDefault()
    const s = Number(shrink), f = Number(slow), n = Number(failures)
    if (!(Number.isInteger(s) && s >= 1 && s <= 99)) { toast('Smaller by: 1-99%', 'bad'); return }
    if (!(Number.isInteger(f) && f >= 2 && f <= 100)) { toast('Slower by: 2-100 times', 'bad'); return }
    if (!(Number.isInteger(n) && n >= 1 && n <= 100)) { toast('Failures in a row: 1-100', 'bad'); return }
    const a = {}
    if (off) a.off = true
    if (s !== 50) a.shrink_percent = s
    if (f !== 3) a.slow_factor = f
    if (n !== 3) a.failures = n
    const { anomaly: _, ...rest } = p.backups ?? {}
    busy = true
    try { await save(Object.keys(a).length ? { ...rest, anomaly: a } : rest, off ? 'Backup anomaly alert turned off' : 'Backup anomaly thresholds saved') }
    catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-bk-anomaly">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="alert" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-bk-anomaly" class="flex items-center text-[15px] font-semibold">Backup anomalies<HelpLink class="ml-1" key="card.backupAnomalies" /></h2>
      <p class="mt-0.5 text-[13px] text-muted">A backup that succeeds but is suddenly much smaller usually means lost data or the wrong database. The backup_anomaly alert compares each new backup with the median of the 7 before it (not the first 3 runs, nor across a restore, refresh or import). A database's own thresholds win.</p>
      <div class="mt-3 flex flex-wrap items-end gap-3">
        <label class="grid gap-1 text-[12px] text-muted" for="ba-shrink">Smaller by (%)
          <input id="ba-shrink" type="number" min="1" max="99" class="input h-9 w-24" bind:value={shrink} disabled={!admin || off} />
        </label>
        <label class="grid gap-1 text-[12px] text-muted" for="ba-slow">Slower by (×)
          <input id="ba-slow" type="number" min="2" max="100" class="input h-9 w-24" bind:value={slow} disabled={!admin || off} />
        </label>
        <label class="grid gap-1 text-[12px] text-muted" for="ba-fail">Failures in a row
          <input id="ba-fail" type="number" min="1" max="100" class="input h-9 w-24" bind:value={failures} disabled={!admin || off} />
        </label>
        <label class="flex h-9 items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={off} disabled={!admin} />Turn the alert off</label>
        {#if admin}<button type="submit" class="btn-outline h-9" disabled={busy || !changed}>{busy ? 'Saving…' : 'Save'}</button>{/if}
      </div>
    </div>
  </div>
</form>
