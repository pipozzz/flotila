<script>
  // "Install the build registry" in place (admin; the app form's git
  // source and the Setup page's registry step): the managed registry's
  // domain (PUT /api/registry, only while it has neither a domain nor a
  // private address), then the component's job from this release's file
  // (PUT /api/components/registry, the values the Components page would
  // use), then waits until Nomad runs it. Each phase shows; an error
  // stops there with what the server said.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { sys, loadSystem } from '../lib/system.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onready = undefined, wait = 5 * 60000 } = $props()

  let reg = $state(null)
  let loadError = $state('')
  let domain = $state('')
  $effect(() => {
    api.registrySettings().then((r) => {
      reg = r
      // Under the apps domain the wildcard DNS record covers it already.
      domain = r.domain || (sys.info?.apps_domain ? `registry.${sys.info.apps_domain}` : '')
    }).catch((e) => (loadError = e.message))
  })
  // A domain only when the registry has no place yet (bootstrap.sh gives
  // it the first node's private address).
  const needsDomain = $derived(reg && !reg.address && !reg.domain)
  const norm = $derived(domain.trim().toLowerCase().replace(/\.$/, ''))
  const domainErr = $derived(needsDomain && !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(norm) ? 'A host name such as registry.example.com.' : '')
  let tried = $state(false)
  // The wait stops when the component goes (the page was left).
  let gone = false
  $effect(() => () => { gone = true })
  let retrying = false

  // phase: '' (not started), settings, install, wait, done
  let phase = $state('')
  let error = $state('')
  let status = $state('')
  const phases = [
    { id: 'settings', title: 'Settings and logins' },
    { id: 'install', title: 'Install the job' },
    { id: 'wait', title: 'Wait until it runs' },
  ]
  const order = ['settings', 'install', 'wait', 'done']
  const at = (id) => order.indexOf(phase) - order.indexOf(id) // <0 later, 0 now, >0 done

  async function install() {
    tried = true
    if (domainErr) return
    error = ''; status = ''
    try {
      phase = 'settings'
      const placed = needsDomain
      if (placed) reg = await api.putRegistrySettings({ domain: norm, endpoint: '', region: '', bucket: '', access_key: '', secret_key: '' })
      phase = 'install'
      // A job from before the domain was set runs it nowhere, and a try
      // after a failure registers it again: both install the job.
      if (placed || retrying || !reg.component?.installed) await api.putComponent('registry')
      retrying = false
      phase = 'wait'
      const until = Date.now() + wait
      for (;;) {
        if (gone) return
        reg = await api.registrySettings()
        const c = reg.component ?? {}
        if (c.health === 'ok') break
        if (c.error) throw new Error(c.error)
        status = `${c.running ?? 0} of ${c.desired || 1} running${c.failed ? `, ${c.failed} failed (Nomad tries again)` : ''}`
        if (Date.now() > until) throw new Error(`still not running after ${Math.round(wait / 60000)} min (${status}); see the Components page`)
        await new Promise((r) => setTimeout(r, 2000))
      }
      if (gone) return
      phase = 'done'
      await loadSystem()
      toast(`Build registry running at ${reg.active || reg.address || reg.domain}`)
      onready?.()
    } catch (e) { error = e.message; retrying = true }
  }
  const busy = $derived(phase && phase !== 'done' && !error)
</script>

<div class="mt-2 rounded-lg border border-line bg-surface p-3 text-[12.5px] text-ink" aria-label="Install the build registry" role="group">
  {#if loadError}
    <p class="text-bad">Could not read the registry settings: {loadError}. <a class="underline" href={href.components()}>Components</a></p>
  {:else if !reg}
    <div class="h-9 animate-pulse rounded bg-surface-2" aria-busy="true"></div>
  {:else}
    {#if needsDomain && !phase}
      <label for="ir-domain" class="mb-1 block font-medium">Registry domain</label>
      <input id="ir-domain" class="input mono" bind:value={domain} placeholder="registry.example.com" autocomplete="off" aria-invalid={tried && !!domainErr} />
      {#if tried && domainErr}<p class="mt-1 text-bad">{domainErr}</p>{/if}
      <p class="mt-1 text-faint">{sys.info?.apps_domain && norm.endsWith('.' + sys.info.apps_domain) ? 'Under the apps domain: its DNS record covers it.' : "Point it at the edge like an app's domain."} Images are kept on the registry's node; S3 storage can be set later on the Components page.</p>
    {/if}
    {#if phase}
      <ol class="grid gap-1" aria-live="polite">
        {#each phases as p (p.id)}
          {@const d = at(p.id)}
          <li class="flex items-center gap-2 {d < 0 ? 'text-faint' : ''}">
            <span class="flex size-4 items-center justify-center" aria-hidden="true">
              {#if d > 0}<Icon name="check" class="size-3.5 text-ok" />{:else if d === 0 && error}<Icon name="alert" class="size-3.5 text-bad" />{:else if d === 0}<span class="size-3 animate-spin rounded-full border-2 border-accent border-t-transparent"></span>{:else}<span class="size-1.5 rounded-full bg-line-strong"></span>{/if}
            </span>
            {p.title}{#if p.id === 'wait' && d === 0 && status && !error}<span class="text-faint">: {status}</span>{/if}
          </li>
        {/each}
      </ol>
    {/if}
    {#if error}<p role="alert" class="mt-2 flex items-start gap-1.5 text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{error}</span></p>{/if}
    {#if phase === 'done'}
      <p class="mt-2 flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />Running: builds push to <span class="mono">{reg.active}</span>.</p>
    {:else}
      <div class="mt-2 flex flex-wrap items-center gap-2">
        <button type="button" class="btn-primary h-8 px-3 text-[12.5px]" disabled={busy} onclick={install}><Icon name="download" class="size-3.5" />{busy ? 'Installing…' : error ? 'Try again' : 'Install the build registry'}</button>
        <a class="text-[12px] text-accent hover:underline" href={href.components()}>More settings on Components</a>
      </div>
    {/if}
  {/if}
</div>
