<script>
  // What a session in an app or database needs before it starts (a
  // project's terminal policy, server/sessiongate.go): a reason, and in a
  // protected environment that requires approval a grant, asked for here
  // and waited for. ready says the session may start; reason is what it
  // sends (X-Flotila-Reason). Renders nothing when nothing is needed.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'

  let { kind, id, what = 'this session', ready = $bindable(false), reason = $bindable(''), compact = false } = $props()
  let info = $state(null)
  let error = $state('')
  let minutes = $state(60)
  let busy = $state(false)
  const uid = $props.id()

  async function load() {
    try { info = await api.sessionAccess(kind, id); error = '' } catch (e) {
      // An older control plane without the route checks nothing.
      if (e.status === 404 || e.status === 405) info = {}
      else error = e.message
    }
  }
  $effect(() => { kind; id; info = null; load() })

  const grant = $derived(info?.grant ?? null)
  const pending = $derived(info?.request ?? null)
  const needGrant = $derived(!!info?.require_approval && !grant)
  const needReason = $derived(!!info?.require_reason && !grant)
  const valid = $derived(reason.trim().length >= 3 && reason.trim().length <= 500)
  const choices = $derived([15, 30, 60, 120, 240].filter((m) => m >= (info?.min_minutes ?? 15) && m <= (info?.max_minutes ?? 240)))
  $effect(() => { if (grant && !reason) reason = grant.reason })
  // A lockdown (server/lockdown.go): admins say why, others cannot start one.
  const refused = $derived(!!info?.lockdown_refused)
  $effect(() => { ready = !!info && !refused && !needGrant && (!needReason || valid) })
  $effect(() => { if (!choices.includes(minutes) && choices.length) minutes = choices[choices.length - 1] >= 60 ? 60 : choices[0] })

  // While a request waits, look again every 5 s.
  $effect(() => {
    if (!pending || grant) return
    const t = setInterval(load, 5000)
    return () => clearInterval(t)
  })

  async function ask() {
    busy = true
    error = ''
    try { await api.requestAccess({ kind: 'session', target: id, minutes, reason: reason.trim() }); await load() } catch (e) { error = e.message } finally { busy = false }
  }
  const until = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
</script>

{#if error}
  <p class="text-[12.5px] text-bad" role="alert">{error}</p>
{/if}
{#if refused}
  <p class="rounded-xl border border-bad/40 bg-bad/10 p-3 text-[13px] text-bad {compact ? '' : 'mb-3'}" role="alert">Lockdown: {what} is for admins only until it is lifted.</p>
{:else if info && (needGrant || needReason || grant)}
  <div class="rounded-xl border border-line bg-surface-2 p-3 text-[13px] {compact ? '' : 'mb-3'}" aria-live="polite">
    {#if grant}
      <p class="flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />Approved by {grant.decided_by || 'an approver'} until {until(grant.until)}: {grant.reason}</p>
    {:else if needGrant && pending}
      <p class="flex items-center gap-1.5 text-warn"><Icon name="clock" class="size-3.5" />Waiting for approval of request <span class="mono">{pending.id}</span> ({pending.minutes} min): {pending.reason}</p>
      <p class="mt-1 text-[12px] text-muted">An admin of the project approves it on the <a class="underline" href="#/access">Access</a> page; this opens by itself then.</p>
    {:else}
      {#if needGrant}
        <p class="text-ink">Environment <b>{info.environment}</b> is protected: {what} needs an approval first.</p>
      {:else}
        <p class="text-ink">{info.lockdown ? `Lockdown: say why before ${what}.` : `This project asks why before ${what}.`}</p>
      {/if}
      <div class="mt-2 flex flex-wrap items-end gap-2">
        <div class="min-w-48 flex-1">
          <label class="mb-1 block text-[12px] text-muted" for="{uid}-reason">Reason</label>
          <input id="{uid}-reason" class="input w-full" bind:value={reason} maxlength="500" placeholder="e.g. INC-142: stuck queue" />
        </div>
        {#if needGrant}
          <div>
            <label class="mb-1 block text-[12px] text-muted" for="{uid}-min">For</label>
            <select id="{uid}-min" class="input" bind:value={minutes}>
              {#each choices as m (m)}<option value={m}>{m < 60 ? `${m} min` : `${m / 60} h`}</option>{/each}
            </select>
          </div>
          <button type="button" class="btn-primary" disabled={!valid || busy} onclick={ask}>{busy ? 'Asking…' : 'Ask for approval'}</button>
        {/if}
      </div>
      <p class="mt-1.5 text-[12px] text-faint">Kept in the recording, the session's event and the audit log.</p>
    {/if}
  </div>
{/if}
