<script>
  import Logo from '../components/Logo.svelte'
  import Icon from '../components/Icon.svelte'
  import { api } from '../lib/api.js'
  import { tick } from 'svelte'
  import { session } from '../lib/data.svelte.js'

  let mode = $state('password')
  let tokenEl = $state()
  let userEl = $state()
  let token = $state('')
  let username = $state('')
  let password = $state('')
  let error = $state('')
  let busy = $state(false)

  async function submit(e) {
    e.preventDefault()
    busy = true; error = ''
    try { session.me = mode === 'token' ? await api.tokenLogin(token.trim()) : await api.login(username, password) }
    catch (err) {
      error = err.status === 429 ? 'Too many attempts, try again in a few minutes.'
        : mode === 'token' ? 'That token is not valid.' : 'Wrong username or password.'
    }
    finally { busy = false }
  }
  async function switchMode() {
    mode = mode === 'token' ? 'password' : 'token'; error = ''
    await tick()
    ;(mode === 'token' ? tokenEl : userEl)?.focus()
  }
</script>

<div class="grid min-h-screen lg:grid-cols-[1.1fr_1fr]">
  <!-- Night harbour: hulls riding the swell. Pure SVG, motion off with reduced-motion. -->
  <div class="relative hidden overflow-hidden bg-[#050a10] lg:block" aria-hidden="true">
    <div class="absolute inset-0" style="background: radial-gradient(60% 50% at 30% 35%, rgb(45 212 191 / .18), transparent 70%), radial-gradient(40% 40% at 80% 80%, rgb(56 189 248 / .12), transparent 70%)"></div>
    <div class="dotgrid absolute inset-0 opacity-40" style="--dot:#13202b"></div>
    <svg class="absolute inset-x-0 bottom-0 h-[55%] w-full" viewBox="0 0 800 400" preserveAspectRatio="none">
      {#each [0, 1, 2, 3, 4] as i}
        <g style="animation: drift {28 + i * 9}s linear infinite; opacity:{0.5 - i * 0.08}">
          <path d="M0 {120 + i * 55} q50 -18 100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0 t100 0"
            fill="none" stroke={i % 2 ? '#38bdf8' : '#2dd4bf'} stroke-width="1.2" />
        </g>
      {/each}
    </svg>
    <div class="absolute left-[18%] top-[44%] flex gap-10">
      {#each [0, 1, 2] as i}
        <div class="flex flex-col items-center gap-2" style="animation: bob {4 + i}s ease-in-out {i * .6}s infinite alternate">
          <div class="h-12 w-28 rounded-xl border border-white/10 bg-white/[.04] backdrop-blur-sm" style="box-shadow:0 0 40px -8px rgb(45 212 191 / .45)">
            <div class="flex h-full items-center gap-1.5 px-3">
              <span class="size-1.5 rounded-full bg-[#34d399]"></span>
              <span class="h-1.5 w-12 rounded bg-white/20"></span>
            </div>
          </div>
          <div class="h-1 w-20 rounded-full bg-[#2dd4bf]/30 blur-sm"></div>
        </div>
      {/each}
    </div>
    <div class="absolute left-12 top-12 flex items-center gap-3 text-white">
      <Logo class="size-9" />
      <span class="text-lg font-semibold tracking-tight">flotila</span>
    </div>
    <div class="absolute bottom-14 left-12 max-w-md text-white">
      <p class="text-[40px] font-semibold leading-[1.05] tracking-tight" style="text-wrap:balance">Your apps,<br /><span class="text-[#5eead4]">safe in harbour.</span></p>
      <p class="mt-4 text-[15px] text-white/55">Projects, environments, databases and deploys on Nomad. One binary, no surprises.</p>
    </div>
  </div>

  <div class="flex items-center justify-center p-6">
    <form onsubmit={submit} class="animate-rise w-full max-w-sm">
      <div class="mb-8 flex items-center gap-3 lg:hidden"><Logo class="size-9" /><span class="text-lg font-semibold">flotila</span></div>
      <h1 class="text-2xl font-semibold tracking-tight">Sign in</h1>
      <p class="mt-1.5 text-muted">{mode === 'token' ? 'With an API token or the install token.' : 'Welcome back aboard.'}</p>

      {#if mode === 'token'}
        <div class="mt-8">
          <label for="t" class="mb-1.5 block text-[13px] font-medium">API token</label>
          <input id="t" bind:this={tokenEl} class="input mono" type="password" bind:value={token} autocomplete="off" spellcheck="false" placeholder="flt_… or FLOTILA_TOKEN" required />
          <p class="mt-1.5 text-[12.5px] text-faint">Kept for this browser tab only. On a fresh install, sign in with <code>FLOTILA_TOKEN</code> and add users.</p>
        </div>
      {:else}
      <div class="mt-8 space-y-4">
        <div>
          <label for="u" class="mb-1.5 block text-[13px] font-medium">Username</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input id="u" bind:this={userEl} class="input" bind:value={username} autocomplete="username" required autofocus />
        </div>
        <div>
          <label for="p" class="mb-1.5 block text-[13px] font-medium">Password</label>
          <input id="p" class="input" type="password" bind:value={password} autocomplete="current-password" required />
        </div>
      </div>
      {/if}
      {#if error}
        <p role="alert" class="mt-4 flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" />{error}</p>
      {/if}
      <button class="btn-primary mt-6 h-10 w-full text-[14px]" disabled={busy}>
        {busy ? 'Signing in…' : 'Sign in'}
      </button>
      <button type="button" onclick={switchMode} class="mt-4 w-full text-center text-[13px] text-muted hover:text-ink">
        {mode === 'token' ? 'Sign in with a password' : 'Use an API token instead'}
      </button>
    </form>
  </div>
</div>

<style>
  @keyframes -global-bob { from { transform: translateY(-4px) rotate(-.6deg) } to { transform: translateY(5px) rotate(.6deg) } }
</style>
