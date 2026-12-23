<script>
  // Password rotation of a database (rotate): the schedule, the state of a
  // run (the grace period of MySQL and Redis), recent runs and rotating now.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { since, redisLike } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, kind, linked = 0, onrotated } = $props()

  let v = $state(null)
  let err = $state('')
  let busy = $state(false)
  let confirming = $state(false)
  async function load() {
    err = ''
    try { v = await api.rotation(id) } catch (e) { err = e }
  }
  $effect(() => { load() })
  $effect(() => {
    if (v?.status !== 'grace' && v?.status !== 'rotating') return
    const t = setInterval(load, 10000)
    return () => clearInterval(t)
  })

  async function rotate() {
    busy = true
    try {
      v = await api.rotate(id)
      toast('Password rotated')
      onrotated?.()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false; confirming = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const grace = kind === 'mysql' || redisLike(kind)
</script>

<section class="card p-5 lg:col-span-2" aria-labelledby="h-rot">
  <div class="flex flex-wrap items-center gap-2">
    <h2 id="h-rot" class="mr-auto text-[14px] font-semibold">Password rotation</h2>
    {#if can.deploy(id) && v?.enabled}
      <button type="button" class="btn-outline h-8 text-[12.5px]" onclick={() => (confirming = true)} disabled={busy || v.status !== 'idle'}><Icon name="key" class="size-3.5" />{busy ? 'Rotating…' : 'Rotate now'}</button>
    {/if}
  </div>
  {#if err}
    <ErrorState error={err} retry={() => load()} what="the rotation" compact class="mt-3" />
  {:else if !v}
    <div class="mt-3 h-10 animate-pulse rounded-xl bg-surface-2"></div>
  {:else if !v.enabled}
    <p class="mt-2 text-[13px] text-muted">Off. With rotation on, flotila sets a new password in the running database and hands it to the linked apps, on demand or on a schedule.{#if can.deploy(id)}{' '}<a class="text-accent hover:underline" href={href.editDB(id)}>Turn it on in Settings</a>{/if}</p>
  {:else}
    <p class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px]">
      <span class="flex items-center gap-1.5"><span class="text-ok"><Icon name="key" /></span>{v.every ? `Every ${v.every}` : 'On demand'}</span>
      {#if v.last}<span class="text-muted" title={when(v.last)}>last {since(v.last)}</span>{/if}
      {#if v.next}<span class="text-muted">next {when(v.next)}</span>{/if}
    </p>
    {#if v.status === 'grace'}
      <p class="mt-2 flex items-center gap-2 text-[13px] text-accent"><Icon name="clock" class="size-3.5" />The old password works until {when(v.grace_until)}, while the apps restart with the new one.</p>
    {:else if v.status === 'rotating'}
      <p class="mt-2 flex items-center gap-2 text-[13px] text-accent"><Icon name="rotate" class="size-3.5 animate-spin" />Rotating…</p>
    {/if}
    {#if v.error}<p class="mt-2 flex items-start gap-2 text-[13px] text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />{v.error}</p>{/if}
    {#if v.runs.length}
      <ul class="mt-3 divide-y divide-line rounded-xl border border-line">
        {#each v.runs.slice(0, 5) as r (r.time)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 text-[12.5px]">
            {#if r.ok}<span class="flex items-center gap-1.5 font-medium text-ok"><Icon name="check" class="size-3.5" />Rotated</span>{:else}<span class="flex items-center gap-1.5 font-medium text-bad"><Icon name="x" class="size-3.5" />Failed</span>{/if}
            <span class="text-muted" title={when(r.time)}>{since(r.time)}</span>
            <span class="text-faint">by {r.by}</span>
            {#if r.error}<span class="w-full text-bad">{r.error}</span>{/if}
          </li>
        {/each}
      </ul>
    {/if}
  {/if}
</section>

<Modal bind:open={confirming} title="Rotate the password?">
  <p class="text-[13.5px] text-muted">The database gets a new password now{#if linked}, and {linked === 1 ? 'the linked app restarts' : `the ${linked} linked apps restart`} with it (a few seconds apart){/if}.
    {#if grace}The old password keeps working for 5 minutes.{:else}Connections already open stay; new ones with the old password are refused until an app has restarted.{/if}
    Copies of the password outside flotila stop working.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirming = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={rotate} disabled={busy}>{busy ? 'Rotating…' : 'Rotate'}</button>
  {/snippet}
</Modal>
