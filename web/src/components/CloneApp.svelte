<script>
  // Clone an app into another environment or project: target, name,
  // domains per web service, env values (the source project's admins),
  // then what came along (links, env keys, settings left out).
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { onOpen } from '../lib/follow.svelte.js'

  let { id, app, envKeys = [], open = $bindable(false) } = $props()

  let project = $state('')
  let environment = $state('')
  let name = $state('')
  let domains = $state({})
  let envValues = $state(false)
  let suspendCron = $state(false)
  let error = $state('')
  let busy = $state(false)
  let result = $state(null)

  const projectAdmin = $derived(can.admin(id))
  const projects = $derived(fleet.projects.filter((p) => can.deploy(p.name + '--')))
  const environments = $derived(fleet.projects.find((p) => p.name === project)?.environments ?? [])
  const webServices = $derived((app?.services ?? []).filter((s) => s.port && !s.tcp_port && !s.udp_port))
  const same = $derived(project === app?.project && environment === app?.environment && (name || app?.name) === app?.name)

  onOpen(() => open, () => {
    project = app?.project ?? ''
    environment = (fleet.projects.find((p) => p.name === project)?.environments ?? []).find((e) => e !== app?.environment) ?? app?.environment ?? ''
    name = app?.name ?? ''
    domains = {}
    envValues = can.admin(id)
    suspendCron = false
    error = ''
    result = null
  })
  // A project without the chosen environment: its first one.
  $effect(() => {
    if (open && environments.length && !environments.includes(environment)) environment = environments[0]
  })

  async function clone(e) {
    e?.preventDefault()
    busy = true
    error = ''
    try {
      const d = {}
      for (const [svc, text] of Object.entries(domains)) {
        const list = text.split(/[\s,]+/).filter(Boolean)
        if (list.length) d[svc] = list
      }
      const body = { project, environment, name, suspend_cron: suspendCron, ...(Object.keys(d).length ? { domains: d } : {}) }
      if (envKeys.length) body.env_values = projectAdmin && envValues
      result = await api.cloneApp(id, body)
      toast(result.status === 'pending approval' ? `The clone waits for an approval` : `Created ${result.app.replaceAll('--', '/')}`)
      refresh()
    } catch (err) {
      error = err.message
    } finally {
      busy = false
    }
  }
  const short = (x) => x.replaceAll('--', '/')
</script>

<Modal bind:open title="Clone {app?.name}" wide>
  {#if !result}
    <form id="clone-form" onsubmit={clone}>
      <div class="grid gap-3 sm:grid-cols-3">
        <div>
          <label for="cl-project" class="mb-1.5 block text-[13px] font-medium text-ink">Project</label>
          <select id="cl-project" class="input" bind:value={project}>
            {#each projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
          </select>
        </div>
        <div>
          <label for="cl-env" class="mb-1.5 block text-[13px] font-medium text-ink">Environment</label>
          <select id="cl-env" class="input" bind:value={environment}>
            {#each environments as e (e)}<option value={e}>{e}</option>{/each}
          </select>
        </div>
        <div>
          <label for="cl-name" class="mb-1.5 block text-[13px] font-medium text-ink">Name</label>
          <input id="cl-name" class="input mono" bind:value={name} autocomplete="off" spellcheck="false" maxlength="30" />
        </div>
      </div>
      <p class="mt-3 text-[12.5px]">A new app with the same services, resources, health checks, cron jobs, config files, labels and source. Links follow databases of the same name in the target environment; volumes start empty and backups are not copied.</p>

      {#if webServices.length}
        <p class="label mb-1.5 mt-4">Domains</p>
        {#each webServices as s (s.name)}
          <div class="mb-2 flex items-center gap-3 text-[12.5px]">
            <label for="cl-dom-{s.name}" class="mono w-24 shrink-0 truncate text-ink">{s.name}</label>
            <input id="cl-dom-{s.name}" class="input mono h-8 text-[12.5px]" placeholder="none (edge settings of the domain are left out)" bind:value={domains[s.name]} autocomplete="off" spellcheck="false" />
          </div>
        {/each}
      {/if}

      {#if envKeys.length}
        <p class="label mb-1.5 mt-4">Environment variables</p>
        {#if projectAdmin}
          <label class="flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={envValues} class="accent-accent" />Copy the values and secret config files</label>
          <p class="mt-1 text-[12px] text-faint">{envValues ? `All ${envKeys.length} values come along.` : `${envKeys.length} keys with empty values; secret files are left out.`}</p>
        {:else}
          <p class="text-[12px] text-faint">{envKeys.length} keys come with empty values (values and secret files are copied only for the project's admins): fill them in on the clone.</p>
        {/if}
      {/if}
      {#if app?.cron?.length}
        <label class="mt-3 flex items-center gap-2 text-[12.5px]"><input type="checkbox" bind:checked={suspendCron} class="accent-accent" />Suspend the {app.cron.length} cron {app.cron.length === 1 ? 'job' : 'jobs'} in the clone</label>
      {/if}
      {#if same}<p class="mt-3 text-[12.5px] text-warn">Pick another environment, project or name.</p>{/if}
      {#if error}<p class="mt-3 text-[12.5px] text-bad" role="alert">{error}</p>{/if}
    </form>
  {:else}
    <p class="flex items-center gap-2 text-[13px] text-ink"><Icon name={result.status === 'created' ? 'check' : 'clock'} class="size-4" />
      {result.status === 'created' ? 'Created' : 'Waiting for an approval:'} <span class="mono">{short(result.app)}</span>{#if result.build_id}<span class="text-faint">, building</span>{/if}</p>
    {#if result.links?.length}
      <p class="label mb-1.5 mt-4">Add-on links</p>
      <ul class="divide-y divide-line rounded-lg border border-line text-[12.5px]">
        {#each result.links as l (l.from)}
          <li class="flex items-center gap-2 px-3 py-1.5">
            <span class="mono min-w-0 flex-1 truncate">{short(l.from)}</span>
            {#if l.status === 'linked'}<span class="chip">→ {short(l.to)}</span>{:else}<span class="text-warn">dropped: no database of that name</span>{/if}
          </li>
        {/each}
      </ul>
    {/if}
    {#if result.env_keys?.length && !result.env_values}
      <p class="mt-3 text-[12.5px]">Fill in the env values: <span class="mono">{result.env_keys.join(', ')}</span></p>
    {/if}
    {#if result.dropped?.length}
      <p class="label mb-1.5 mt-4">Not copied</p>
      {#each result.dropped as d}<p class="flex items-start gap-1.5 text-[12px] text-warn"><Icon name="alert" class="mt-0.5 size-3 shrink-0" />{d}</p>{/each}
    {/if}
    {#each result.warnings ?? [] as w}<p class="mt-1.5 text-[12px] text-warn">{w}</p>{/each}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    {#if !result}
      <button type="submit" form="clone-form" class="btn-primary" disabled={busy || same || !project || !environment || !name}><Icon name="copy" class="size-3.5" />{busy ? 'Cloning…' : 'Clone'}</button>
    {:else if result.status === 'created'}
      <button type="button" class="btn-primary" onclick={() => { open = false; go(href.app(result.app)) }}><Icon name="external" class="size-3.5" />Open the clone</button>
    {/if}
  {/snippet}
</Modal>
