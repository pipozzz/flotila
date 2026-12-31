<script>
  // Suspicious activity (admins): what the built-in detectors found in
  // the event log, with the events behind each finding, acknowledged one
  // by one, and responses to each (end the user's sessions, disable the
  // user, revoke the token, block an address) with their undo; the
  // detectors' settings and automatic responses in a dialog.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'
  import { paged } from '../lib/lists.svelte.js'
  import MoreRows from './MoreRows.svelte'

  const page = paged(5)

  let data = $state(null)
  let error = $state('')
  let onlyOpen = $state(true)
  let shown = $state({})
  let { onchange = () => {} } = $props()
  const load = () => api.anomalies(onlyOpen).then((d) => { data = d; error = '' }).catch((e) => (error = e))
  $effect(() => { onlyOpen; load() })

  const ACTIONS = {
    end_sessions: { label: 'End sessions', icon: 'logout', what: (f) => `Sign ${f.user} out everywhere: every browser session ends. This cannot be undone; they can sign in again.` },
    disable_user: { label: 'Disable user', icon: 'lock', what: (f) => `Disable ${f.user}: they cannot sign in or use their API tokens, and their sessions end. You can enable them again from here.` },
    revoke_token: { label: 'Revoke token', icon: 'key', what: (f) => `Delete the API token ${f.token} of ${f.user}. This cannot be undone.` },
    block_address: { label: 'Block address…', icon: 'shield', what: () => 'Refuse the API to an address or network for a while (the root token still works). You can lift the block from here.' },
  }
  const done = { end_sessions: 'ended the sessions of', disable_user: 'disabled', revoke_token: 'revoked token', block_address: 'blocked' }
  const durations = [[15, '15 minutes'], [60, '1 hour'], [240, '4 hours'], [1440, '1 day'], [10080, '1 week'], [43200, '30 days']]

  let rsp = $state(null) // { f, action, target, minutes, reason, affects, busy }
  let rspOpen = $state(false)
  function startRespond(f, action) {
    rsp = { f, action, target: f.addresses?.[0] ?? '', minutes: 60, reason: '', affects: '', busy: false }
    rspOpen = true
  }
  async function doRespond(e) {
    e?.preventDefault()
    const r = rsp
    r.busy = true
    const body = { action: r.action, ...(r.action === 'block_address' ? { target: r.target.trim(), minutes: +r.minutes, reason: r.reason.trim() } : {}), ...(r.affects ? { confirm: true } : {}) }
    try {
      await api.respondAnomaly(r.f.id, body)
      toast(`Done: ${ACTIONS[r.action].label.replace('…', '').toLowerCase()}`)
      rspOpen = false; load(); onchange()
    } catch (err) {
      if (err.status === 409 && err.body?.code === 'affects_you') r.affects = err.message
      else toast(err.message, 'bad')
    } finally { r.busy = false }
  }
  async function undo(f, a) {
    try { await api.undoAnomalyAction(f.id, a.n); toast(a.action === 'disable_user' ? `${a.target} enabled again` : `${a.target} unblocked`); load(); onchange() } catch (e) { toast(e.message, 'bad') }
  }
  const undoable = (a) => !a.skipped && !a.undone && (a.action === 'disable_user' || (a.action === 'block_address' && new Date(a.until) > new Date()))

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
      form = Object.fromEntries(pol.detectors.map((d) => { const x = pol.policy.detectors[d.name]; return [d.name, { ...x, respond: [...(x.respond ?? [])], block_min: x.block_min || 60 }] }))
      open = true
    } catch (e) { toast(e.message, 'bad') }
  }
  async function save(e) {
    e.preventDefault()
    saving = true
    try {
      const detectors = Object.fromEntries(pol.detectors.map((d) => [d.name, { enabled: form[d.name].enabled, window_min: +form[d.name].window_min, ...(d.threshold ? { threshold: +form[d.name].threshold } : {}),
        respond: form[d.name].respond, ...(form[d.name].respond.includes('block_address') ? { block_min: +form[d.name].block_min } : {}) }]))
      await api.putAnomalyPolicy({ detectors })
      toast('Detectors saved'); open = false; load()
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }
  const toggleAuto = (name, a, on) => { const r = form[name].respond; form[name].respond = on ? [...r, a] : r.filter((x) => x !== a) }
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
        {#each data.findings.slice(0, page.limit) as f (f.id)}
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
            {#if f.user || f.token || f.addresses?.length}
              <p class="mt-1 text-[12px] text-faint">About{#if f.user} user <span class="mono text-muted">{f.user}</span>{/if}{#if f.token} · token <span class="mono text-muted">{f.token}</span>{/if}{#if f.addresses?.length} · {f.addresses.length === 1 ? 'address' : 'addresses'} <span class="mono text-muted">{f.addresses.join(', ')}</span>{/if}</p>
            {/if}
            {#if f.available?.length}
              <div class="mt-2 flex flex-wrap gap-1.5" role="group" aria-label="Respond to this finding">
                {#each f.available as a (a)}
                  <button class="btn-ghost h-8 border border-line px-2.5 text-[12px]" onclick={() => startRespond(f, a)}><Icon name={ACTIONS[a].icon} class="size-3.5" />{ACTIONS[a].label}</button>
                {/each}
              </div>
            {/if}
            {#if f.actions?.length}
              <ul class="mt-2 space-y-1 text-[12px]" aria-label="Responses taken">
                {#each f.actions as a (a.n)}
                  <li class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                    <Icon name={a.skipped ? 'alert' : 'check'} class="size-3.5 {a.skipped ? 'text-warn' : 'text-ok'}" />
                    <span class={a.undone ? 'text-faint line-through' : 'text-muted'}>
                      {a.auto ? 'Automatically' : a.by} {a.skipped ? `did not ${ACTIONS[a.action]?.label.replace('…', '').toLowerCase() ?? a.action}` : done[a.action] ?? a.action} <span class="mono">{a.target}</span>{#if a.until && !a.skipped} until {new Date(a.until).toLocaleString()}{/if}
                    </span>
                    <span class="text-faint" title={new Date(a.at).toLocaleString()}>{ago(a.at)}</span>
                    {#if a.skipped}<span class="text-faint">({a.skipped})</span>{/if}
                    {#if a.undone}<span class="text-faint">undone by {a.undone_by} {ago(a.undone)}</span>{/if}
                    {#if undoable(a)}<button class="text-accent hover:underline" onclick={() => undo(f, a)}>{a.action === 'disable_user' ? 'Enable again' : 'Unblock'}</button>{/if}
                  </li>
                {/each}
              </ul>
            {/if}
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
      <MoreRows shown={Math.min(page.limit, data.findings.length)} total={data.findings.length} what="findings" step={5} onmore={page.more} onall={() => page.all(data.findings.length)} />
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
          {#if d.actions?.length}
            <div class="mt-2 text-[12px] text-muted">
              <span class="block">Automatic responses <span class="text-faint">(off unless checked; never the last enabled admin)</span></span>
              <div class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">
                {#each d.actions as a (a)}
                  <label class="flex items-center gap-1.5"><input type="checkbox" checked={form[d.name].respond.includes(a)} onchange={(e) => toggleAuto(d.name, a, e.currentTarget.checked)} disabled={!form[d.name].enabled} />{ACTIONS[a].label.replace('…', '')}</label>
                {/each}
                {#if form[d.name].respond.includes('block_address')}
                  <label for="an-{d.name}-b" class="flex items-center gap-1.5">for<input id="an-{d.name}-b" class="input h-8 w-24 mono" type="number" min="5" max="43200" bind:value={form[d.name].block_min} />minutes</label>
                {/if}
              </div>
            </div>
          {/if}
        </fieldset>
      {/each}
    </form>
  {/if}
  {#snippet footer()}
    <button class="btn-ghost h-9" onclick={() => (open = false)}>Cancel</button>
    <button class="btn h-9" form="anom-form" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={rspOpen} title={rsp ? ACTIONS[rsp.action].label.replace('…', '') : ''}>
  {#if rsp}
    <form id="anom-respond" class="space-y-3 text-[13px]" onsubmit={doRespond}>
      <p class="text-muted">{ACTIONS[rsp.action].what(rsp.f)}</p>
      <p class="text-[12px] text-faint">Finding: {rsp.f.title} · <span class="mono">{rsp.f.subject}</span></p>
      {#if rsp.action === 'block_address'}
        <label class="block text-[12.5px] text-muted" for="anom-addr">Address or network (CIDR)
          <input id="anom-addr" class="input mt-1 w-full mono" list="anom-addrs" required bind:value={rsp.target} placeholder="198.51.100.7 or 198.51.100.0/24" />
        </label>
        {#if rsp.f.addresses?.length}
          <datalist id="anom-addrs">{#each rsp.f.addresses as a (a)}<option value={a}></option>{/each}</datalist>
        {/if}
        <div class="flex flex-wrap gap-3">
          <label class="text-[12.5px] text-muted" for="anom-min">For
            <select id="anom-min" class="input mt-1" bind:value={rsp.minutes}>{#each durations as [m, l] (m)}<option value={m}>{l}</option>{/each}</select>
          </label>
          <label class="min-w-0 flex-1 text-[12.5px] text-muted" for="anom-reason">Reason (optional)
            <input id="anom-reason" class="input mt-1 w-full" maxlength="200" bind:value={rsp.reason} />
          </label>
        </div>
      {/if}
      {#if rsp.affects}
        <p class="rounded-lg border border-warn/40 bg-warn/10 p-2.5 text-[12.5px]" role="alert">{rsp.affects}</p>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    <button class="btn-ghost h-9" onclick={() => (rspOpen = false)}>Cancel</button>
    <button class="{rsp?.affects ? 'btn-danger' : 'btn'} h-9" form="anom-respond" disabled={rsp?.busy}>{rsp?.busy ? 'Working…' : rsp?.affects ? 'Do it anyway' : rsp ? ACTIONS[rsp.action].label.replace('…', '') : ''}</button>
  {/snippet}
</Modal>
