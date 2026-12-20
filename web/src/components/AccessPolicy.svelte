<script>
  // Project settings: just-in-time access. Users ask for a higher role
  // in the project for up to max_hours; admins (and the approvers team)
  // approve; break glass lets a request approve itself (notified).
  import Icon from './Icon.svelte'
  import Toggle from './form/Toggle.svelte'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, teams = [], save } = $props() // save(access, message); {} removes it
  const cur = $derived(p.access ?? null)
  const toForm = (a) => ({ on: !!a, max_hours: a?.max_hours ?? 8, approvers: a?.approvers ?? '', break_glass: !!a?.break_glass, credentials: !!a?.credentials })
  let form = $state(toForm(null))
  let seen = $state('')
  $effect(() => { const k = JSON.stringify(cur); if (k !== seen) { seen = k; form = toForm(cur) } })
  const dirty = $derived(JSON.stringify(form) !== JSON.stringify(toForm(cur)))
  const err = $derived(form.on && !(form.max_hours >= 1 && form.max_hours <= 168) ? '1 to 168 hours.' : '')
  let busy = $state(false)

  async function submit(e) {
    e.preventDefault()
    if (err) return
    busy = true
    const a = form.on ? { max_hours: +form.max_hours, ...(form.approvers.trim() ? { approvers: form.approvers.trim() } : {}), ...(form.break_glass ? { break_glass: true } : {}), ...(form.credentials ? { credentials: true } : {}) } : {}
    try { await save(a, form.on ? 'Access requests on' : 'Access requests off') } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-jit">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="key" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-jit" class="text-[15px] font-semibold">Just-in-time access</h2>
      <p class="mt-0.5 text-[13px] text-muted">Let people who see this project ask for deployer or admin here for a few hours, with a reason, on the <a class="text-accent hover:underline" href={href.access()}>Access</a> page. An admin of the project approves (not one who is admin by an approved request), and the role ends by itself.</p>
    </div>
    <Toggle bind:checked={form.on} label="Just-in-time access" />
  </div>
  {#if form.on}
    <div class="mt-4 grid gap-4 sm:grid-cols-3">
      <label class="block"><span class="label">Longest request (hours)</span>
        <input class="input mt-1.5" type="number" min="1" max="168" bind:value={form.max_hours} aria-invalid={!!err} />
        {#if err}<span class="mt-1 block text-[12px] text-bad">{err}</span>{/if}</label>
      <label class="block"><span class="label">Approvers team (optional)</span>
        <input class="input mono mt-1.5" list="jit-teams" bind:value={form.approvers} placeholder="admins only" />
        <datalist id="jit-teams">{#each teams as t (t)}<option value={t}></option>{/each}</datalist></label>
      <label class="flex items-center gap-3 self-end pb-2 text-[13px]"><Toggle bind:checked={form.break_glass} label="Allow break glass" /> Allow break glass</label>
      <label class="flex items-center gap-3 pb-2 text-[13px] sm:col-span-3"><Toggle bind:checked={form.credentials} label="Database credentials need access" /> Temporary database credentials only with access in force <span class="text-faint">(they end with it)</span></label>
    </div>
    {#if form.break_glass}<p class="mt-2 text-[12.5px] text-warn">Break glass puts a request in force at once without an approval, and sends <span class="mono">access_break_glass</span> to the notification channels.</p>{/if}
  {/if}
  <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={busy || !dirty}>{busy ? 'Saving…' : 'Save access'}</button></div>
</form>
