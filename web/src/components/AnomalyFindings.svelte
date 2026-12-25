<script>
  // Suspicious activity (admins): what the built-in detectors found in
  // the event log, with the events behind each finding, acknowledged one
  // by one; the detectors' settings in a dialog.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  let data = $state(null)
  let error = $state('')
  let onlyOpen = $state(true)
  let shown = $state({})
  const load = () => api.anomalies(onlyOpen).then((d) => { data = d; error = '' }).catch((e) => (error = e))
  $effect(() => { onlyOpen; load() })

  async function ack(f, undo = false) {
    try { await api.ackAnomaly(f.id, undo); toast(undo ? 'Finding opened again' : 'Finding acknowledged'); load() } catch (e) { toast(e.message, 'bad') }
  }

  let open = $state(false)
  let pol = $state(null)
  let form = $state({})
  let saving = $state(false)
  async function settings() {
    try {
      pol = await api.anomalyPolicy()
      form = Object.fromEntries(pol.detectors.map((d) => [d.name, { ...pol.policy.detectors[d.name] }]))
      open = true
    } catch (e) { toast(e.message, 'bad') }
  }
  async function save(e) {
    e.preventDefault()
    saving = true
    try {
      const detectors = Object.fromEntries(pol.detectors.map((d) => [d.name, { enabled: form[d.name].enabled, window_min: +form[d.name].window_min, ...(d.threshold ? { threshold: +form[d.name].threshold } : {}) }]))
      await api.putAnomalyPolicy({ detectors })
      toast('Detectors saved'); open = false; load()
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }
  const win = (m) => (m % 1440 === 0 ? `${m / 1440} d` : m % 60 === 0 ? `${m / 60} h` : `${m} min`)
  const evText = (e) => (e.type === 'audit' ? `${e.method} ${e.path ?? ''}` : e.type) + (e.status && e.status !== 200 ? ` → ${e.status}` : '')
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-anom">
  <div class="flex flex-wrap items-start gap-4 border-b border-line p-5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-bad/10 text-bad"><Icon name="alert" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-anom" class="text-[15px] font-semibold">Suspicious activity</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">Detectors read the event log as it grows: many deletes or secret reads by one credential, a fresh token used from a new network, the root token outside break glass, role escalation, sign-ins from many networks, rate-limit storms. Findings go to admins' inbox and the channels that take <code class="mono">suspicious_activity</code>.</p>
      {#if data}
        <p class="mt-1 text-[12px] text-faint">{data.enabled} of {data.detectors} detectors on{#if data.run} · last look {ago(data.run)}{/if}</p>
      {/if}
    </div>
    <button class="btn-ghost h-9 border border-line" onclick={settings}><Icon name="settings" class="size-3.5" />Detectors</button>
  </div>
  {#if error}<ErrorState {error} retry={() => load()} what="the findings" compact class="m-3" />{/if}
  {#if data}
    <div class="flex items-center gap-3 px-5 pt-3 text-[12.5px]">
      <span class="font-medium {data.open ? 'text-bad' : 'text-ok'}">{data.open ? `${data.open} open` : 'Nothing open'}</span>
      <label class="flex items-center gap-1.5 text-muted"><input type="checkbox" bind:checked={onlyOpen} />Only open</label>
    </div>
    {#if data.findings.length}
      <ul class="mt-2 divide-y divide-line">
        {#each data.findings as f (f.id)}
          <li class="px-5 py-3 text-[13px]">
            <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span class="w-28 shrink-0 text-muted" title={new Date(f.time).toLocaleString()}>{ago(f.time)}</span>
              <span class="rounded-md px-1.5 py-0.5 text-[11.5px] font-medium {f.acked ? 'bg-line text-muted' : 'bg-bad/10 text-bad'}">{f.title}</span>
              <span class="mono">{f.subject}</span>
              <span class="flex-1"></span>
              {#if f.acked}
                <span class="text-[12px] text-faint">acknowledged by {f.acked_by} {ago(f.acked)}</span>
                <button class="btn-ghost h-8 px-2 text-[12px]" onclick={() => ack(f, true)}>Open again</button>
              {:else}
                <button class="btn-outline h-8 px-3 text-[12px]" onclick={() => ack(f)}><Icon name="check" class="size-3.5" />Acknowledge</button>
              {/if}
            </div>
            <p class="mt-1 text-[12.5px] text-muted">{f.detail}</p>
            {#if f.behind?.length}
              <button class="mt-1 text-[12px] text-accent hover:underline" aria-expanded={!!shown[f.id]} onclick={() => (shown[f.id] = !shown[f.id])}>{shown[f.id] ? 'Hide' : 'Show'} the {f.behind.length} event{f.behind.length === 1 ? '' : 's'} behind it</button>
              {#if shown[f.id]}
                <ul class="mt-1.5 space-y-0.5 rounded-lg bg-surface-2 p-2 text-[12px]">
                  {#each f.behind as e (e.seq)}
                    <li class="flex flex-wrap gap-x-3"><span class="mono text-faint">#{e.seq}</span><span class="text-muted">{new Date(e.time).toLocaleString()}</span><span>{e.user}</span><span class="mono">{evText(e)}</span><span class="min-w-0 flex-1 truncate text-faint" title={e.detail}>{e.detail}</span></li>
                  {/each}
                </ul>
              {/if}
            {/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="px-5 py-4 text-[13px] text-muted">{onlyOpen && data.total ? 'No open findings.' : 'Nothing suspicious found yet.'}</p>
    {/if}
  {/if}
</section>

<Modal bind:open title="Suspicious activity detectors" wide>
  {#if pol}
    <form id="anom-form" class="space-y-3" onsubmit={save}>
      {#each pol.detectors as d (d.name)}
        <fieldset class="rounded-xl border border-line p-3">
          <legend class="sr-only">{d.title}</legend>
          <label class="flex items-center gap-2 text-[13.5px] font-medium"><input type="checkbox" bind:checked={form[d.name].enabled} />{d.title}</label>
          <p class="mt-0.5 text-[12px] text-muted">{d.description}</p>
          <div class="mt-2 flex flex-wrap gap-3 text-[12px] text-muted">
            {#if d.threshold}
              <label for="an-{d.name}-t">Threshold ({d.unit})<input id="an-{d.name}-t" class="input mt-1 w-24 mono" type="number" min="2" max="1000" bind:value={form[d.name].threshold} disabled={!form[d.name].enabled} /></label>
            {/if}
            <label for="an-{d.name}-w">Window (minutes)<input id="an-{d.name}-w" class="input mt-1 w-28 mono" type="number" min="1" max="10080" bind:value={form[d.name].window_min} disabled={!form[d.name].enabled} /></label>
            <span class="self-end pb-2 text-faint">default {d.threshold ? `${d.threshold} ${d.unit} in ` : ''}{win(d.window_min)}</span>
          </div>
        </fieldset>
      {/each}
    </form>
  {/if}
  {#snippet footer()}
    <button class="btn-ghost h-9" onclick={() => (open = false)}>Cancel</button>
    <button class="btn h-9" form="anom-form" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>
