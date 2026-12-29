<script>
  import { plural } from '../lib/plural.js'
  // Project settings: the weekly or daily digest (deploys, alerts, uptime,
  // SLOs, cost, what expires) sent to notification channels; a preview
  // and Send now.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(digest, message); {} removes it

  const days = ['monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday']
  const localTZ = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  let on = $state(false)
  let freq = $state('weekly')
  let day = $state('monday')
  let hour = $state(9)
  let tz = $state(localTZ)
  let chans = $state([])
  let costReport = $state(false)
  let busy = $state(false)
  let known = $state([])
  follow(() => p.digest, (d) => {
    on = !!d
    freq = d?.frequency ?? 'weekly'
    day = d?.day || 'monday'
    hour = d?.hour ?? 9
    tz = d?.time_zone || localTZ
    chans = [...(d?.channels ?? [])]
    costReport = !!d?.cost_report
  })
  if (can.admin()) api.notifications().then((n) => (known = n.channels.filter((c) => !['pagerduty', 'opsgenie'].includes(c.kind)).map((c) => c.name))).catch(() => {})
  const editable = $derived(can.admin(p.name))
  const body = () => ({ frequency: freq, ...(freq === 'weekly' ? { day } : {}), hour: +hour, time_zone: tz, channels: chans, ...(costReport ? { cost_report: true } : {}) })

  async function submit(e) {
    e.preventDefault()
    if (on && !chans.length) { toast('Add at least one channel', 'bad'); return }
    busy = true
    try { await save(on ? body() : {}, on ? 'Digest saved' : 'Digest turned off') } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }

  let prevOpen = $state(false)
  let prev = $state(null)
  let prevErr = $state(null)
  async function preview() {
    prevOpen = true; prev = null; prevErr = null
    try { prev = await api.projectDigest(p.name, freq === 'daily' ? 'day' : 'week') } catch (x) { prevErr = x }
  }
  let sending = $state(false)
  async function sendNow() {
    sending = true
    try {
      const r = await api.sendDigest(p.name)
      toast(r.errors?.length ? `Sent to ${r.sent}; failed: ${r.errors.join('; ')}` : `Digest sent to ${plural(r.sent, 'channel')}`, r.errors?.length ? 'bad' : 'ok', 6000)
    } catch (x) { toast(x.message, 'bad', 6000) } finally { sending = false }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-digest">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="chart" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-digest" class="text-[15px] font-semibold">Digest</h2>
      <p class="mt-0.5 text-[13px] text-muted">A summary of the project once a week or a day: deploys and their failure rate, builds, alerts and incidents with time to resolve, uptime, SLO budgets, cost against the budget, new vulnerabilities, environments and certificates about to expire, approvals waiting. Email gets HTML, chat channels a short text.</p>
    </div>
    <button type="button" role="switch" aria-checked={on} aria-label="Send a digest" disabled={!editable} onclick={() => (on = !on)}
      class="relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 {on ? 'bg-accent' : 'bg-line-strong'}">
      <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {on ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
    </button>
  </div>
  {#if on}
    <div class="mt-4 grid gap-3 sm:grid-cols-4">
      <label class="text-[12.5px] text-muted">Frequency
        <select class="input mt-1 h-9 w-full" bind:value={freq} disabled={!editable}><option value="weekly">Weekly</option><option value="daily">Daily</option></select>
      </label>
      {#if freq === 'weekly'}
        <label class="text-[12.5px] text-muted">Day
          <select class="input mt-1 h-9 w-full capitalize" bind:value={day} disabled={!editable}>{#each days as d (d)}<option value={d}>{d}</option>{/each}</select>
        </label>
      {/if}
      <label class="text-[12.5px] text-muted">Hour
        <select class="input mono mt-1 h-9 w-full" bind:value={hour} disabled={!editable}>{#each Array.from({ length: 24 }, (_, i) => i) as h (h)}<option value={h}>{String(h).padStart(2, '0')}:00</option>{/each}</select>
      </label>
      <label class="text-[12.5px] text-muted">Time zone
        <input class="input mono mt-1 h-9 w-full" bind:value={tz} placeholder="UTC" disabled={!editable} />
      </label>
    </div>
    <div class="mt-3">
      <p class="text-[12.5px] text-muted">Channels <span class="text-faint">(notification channel names; not PagerDuty)</span></p>
      <div class="mt-1"><TagInput bind:values={chans} id="digest-chans" mono placeholder={known.length ? known.join(', ') : 'channel name'} validate={(v) => (/^[a-z][a-z0-9-]{0,30}$/.test(v) ? '' : 'a channel name')} /></div>
      {#if known.length}
        <p class="mt-1 flex flex-wrap gap-1.5 text-[12px] text-faint">Channels: {#each known.filter((k) => !chans.includes(k)) as k (k)}<button type="button" class="chip mono hover:text-ink" onclick={() => chans.push(k)}>+ {k}</button>{/each}</p>
      {/if}
    </div>
    <label class="mt-3 flex items-center gap-2 text-[12.5px]">
      <input type="checkbox" bind:checked={costReport} disabled={!editable} />
      Also send each month's cost report on the 1st <span class="text-faint">(email gets the CSV attached)</span>
    </label>
  {/if}
  <div class="mt-4 flex flex-wrap items-center justify-end gap-2">
    <button type="button" class="btn-outline" onclick={preview}><Icon name="eye" class="size-3.5" />Preview</button>
    {#if p.digest && editable}<button type="button" class="btn-outline" disabled={sending} onclick={sendNow}>{sending ? 'Sending…' : 'Send now'}</button>{/if}
    {#if editable}<button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save digest'}</button>{/if}
  </div>
</form>

<Modal bind:open={prevOpen} xl title={prev?.title ?? 'Digest preview'}>
  {#if prevErr}<ErrorState error={prevErr} retry={preview} what="the preview" compact />
  {:else if !prev}<Skeleton rows={1} h="h-40" kind="cards" cols="" />
  {:else}
    <iframe title="Email preview" sandbox="" srcdoc={prev.html} class="h-[420px] w-full rounded-lg border border-line bg-white"></iframe>
    <details class="mt-3"><summary class="cursor-pointer text-[12.5px]">Chat text</summary><pre class="mono mt-2 whitespace-pre-wrap rounded-lg bg-surface-2 p-3 text-[12px] text-ink">{prev.text}</pre></details>
    {#if prev.last_sent}<p class="mt-2 text-[12px] text-faint">Last sent {ago(prev.last_sent)}{prev.last_error ? ` · failed: ${prev.last_error}` : ''}</p>{/if}
  {/if}
  {#snippet footer()}<button type="button" class="btn-outline" onclick={() => (prevOpen = false)}>Close</button>{/snippet}
</Modal>
