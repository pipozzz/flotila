<script>
  // Browser login of the CLI: flotila login opened this page with the code
  // it prints. The signed-in user checks that the codes match and approves
  // (an API token named cli@<host> goes to that CLI, once) or denies.
  import { onDestroy } from 'svelte'
  import Icon from '../components/Icon.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import { api } from '../lib/api.js'
  import { session } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { code = '' } = $props()

  let typed = $state('')
  let req = $state(null)
  let error = $state(null)
  let busy = $state('')
  let days = $state(90)
  let scoped = $state(false)
  let scopes = $state(['deploy', 'logs'])
  let now = $state(Date.now())
  const timer = setInterval(() => (now = Date.now()), 1000)
  onDestroy(() => clearInterval(timer))

  const allScopes = [
    ['deploy', 'Deploy'], ['env', 'Environment variables'], ['logs', 'Logs'], ['exec', 'Shell (exec)'], ['addons', 'Add-ons'], ['admin', 'Settings'],
  ]

  async function load(c) {
    if (!c) return
    error = null; req = null
    try {
      req = await api.cliAuth(c)
      days = req.default_days || 90
    } catch (e) { error = e }
  }
  $effect(() => { load(code) })

  const left = $derived(req ? Math.max(0, Math.round((new Date(req.expires) - now) / 1000)) : 0)
  const lifetimes = $derived([7, 30, 90].filter((d) => !req?.max_days || d <= req.max_days).concat(req?.max_days && req.max_days < 90 && ![7, 30].includes(req.max_days) ? [req.max_days] : []))

  async function decide(how) {
    busy = how
    try {
      req = how === 'approve'
        ? await api.approveCliAuth(req.code, { expires_in: `${days}d`, ...(scoped && scopes.length ? { scopes } : {}) })
        : await api.denyCliAuth(req.code)
      toast(how === 'approve' ? 'CLI signed in' : 'CLI login denied')
    } catch (e) {
      toast(e.message, 'bad', 6000)
      if (e.status === 409 || e.status === 404) load(code) // decided or gone meanwhile
    } finally { busy = '' }
  }

  function lookup(ev) {
    ev.preventDefault()
    const c = typed.trim().toUpperCase()
    if (c) location.hash = `#/cli-auth?code=${encodeURIComponent(c)}`
  }
  const mmss = (s) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
</script>

<div class="mx-auto max-w-xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.account()} class="hover:text-ink">Account</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">CLI login</span>
  </nav>
  <h1 class="mt-3 text-[26px] font-semibold tracking-tight">Sign in the CLI</h1>
  <p class="mt-1 text-[13.5px] text-muted">
    <span class="mono">flotila login</span> asks for an API token of your account. Approve only a login you started yourself, on a computer you trust.
  </p>

  {#if !code}
    <form class="card mt-6 p-5" onsubmit={lookup}>
      <label for="cli-code" class="block text-[13px] font-medium">The code your terminal shows</label>
      <div class="mt-2 flex gap-2">
        <input id="cli-code" class="input mono flex-1 uppercase tracking-[.2em]" placeholder="XXXX-XXXX" autocomplete="off" bind:value={typed} />
        <button class="btn-primary">Continue</button>
      </div>
    </form>
  {:else if error}
    <ErrorState {error} retry={() => load(code)} what="the CLI login request" class="mt-6" />
  {:else if !req}
    <div class="card mt-6 p-5"><Skeleton kind="lines" rows={4} label="Loading the request" /></div>
  {:else if req.status === 'approved'}
    <section class="card mt-6 p-6 text-center" aria-live="polite">
      <span class="mx-auto flex size-11 items-center justify-center rounded-full bg-ok/15 text-ok"><Icon name="check" class="size-5" /></span>
      <h2 class="mt-3 text-[17px] font-semibold">The CLI on {req.host} is signed in</h2>
      <p class="mt-1 text-[13.5px] text-muted">Go back to the terminal. The token <span class="mono">{req.name}</span> is listed on your <a href={href.account()} class="text-accent hover:underline">Account</a> page, where you can revoke it.</p>
    </section>
  {:else if req.status === 'denied'}
    <section class="card mt-6 p-6 text-center" aria-live="polite">
      <span class="mx-auto flex size-11 items-center justify-center rounded-full bg-surface-2 text-muted"><Icon name="x" class="size-5" /></span>
      <h2 class="mt-3 text-[17px] font-semibold">Login denied</h2>
      <p class="mt-1 text-[13.5px] text-muted">The CLI on {req.host} gets no token. If you did not start it, nothing else is needed.</p>
    </section>
  {:else}
    <section class="card mt-6 p-5" aria-labelledby="h-code">
      <h2 id="h-code" class="label">Code</h2>
      <p class="mono mt-1 text-[30px] font-semibold tracking-[.18em]">{req.code}</p>
      <p class="mt-1 text-[13px] text-muted">It must match the code in your terminal. {#if left > 0}Expires in {mmss(left)}.{:else}<span class="text-bad">Expired: run flotila login again.</span>{/if}</p>
      <dl class="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-[13px]">
        <dt class="text-faint">Computer</dt><dd class="mono break-all">{req.host}</dd>
        <dt class="text-faint">From</dt><dd><span class="mono">{req.addr}</span>{#if req.agent}<span class="text-muted"> · {req.agent}</span>{/if}</dd>
        <dt class="text-faint">Token</dt><dd><span class="mono">{req.name}</span> <span class="text-muted">for {session.me?.name}</span></dd>
      </dl>

      <div class="mt-5 border-t border-line pt-4">
        <label for="cli-days" class="block text-[13px] font-medium">Token lifetime</label>
        <select id="cli-days" class="input mt-1.5 w-48" bind:value={days}>
          {#each lifetimes as d}<option value={d}>{d} days</option>{/each}
        </select>
        {#if req.max_days}<p class="mt-1 text-[12px] text-faint">The cluster allows tokens of at most {req.max_days} days.</p>{/if}
        <label class="mt-3 flex items-center gap-2 text-[13px]"><input type="checkbox" bind:checked={scoped} /> Only some work (scopes)</label>
        {#if scoped}
          <fieldset class="mt-2 flex flex-wrap gap-x-4 gap-y-1.5 pl-6 text-[13px]">
            <legend class="sr-only">Scopes</legend>
            {#each allScopes as [id, title]}
              <label class="flex items-center gap-1.5"><input type="checkbox" value={id} bind:group={scopes} /> {title}</label>
            {/each}
            <p class="w-full text-[12px] text-faint">Reading always works; without a scope the token can do what your role allows.</p>
          </fieldset>
        {/if}
      </div>

      <div class="mt-5 flex flex-wrap justify-end gap-2">
        <button type="button" class="btn-danger" disabled={!!busy || left <= 0} onclick={() => decide('deny')}>{busy === 'deny' ? 'Denying…' : 'Deny'}</button>
        <button type="button" class="btn-primary" disabled={!!busy || left <= 0 || (scoped && !scopes.length)} onclick={() => decide('approve')}>{busy === 'approve' ? 'Approving…' : 'Approve'}</button>
      </div>
    </section>
  {/if}
</div>
