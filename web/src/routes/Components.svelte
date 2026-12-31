<script>
  // flotila's own Nomad jobs (admin): their state, what needs them,
  // installing, changing and removing the optional ones; the build
  // registry's storage and login.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Copy from '../components/Copy.svelte'
  import ComponentInstall from '../components/ComponentInstall.svelte'
  import RegistrySettings from '../components/RegistrySettings.svelte'
  import ImageRetention from '../components/ImageRetention.svelte'
  import PlatformJobs from '../components/PlatformJobs.svelte'
  import BackupRepos from '../components/BackupRepos.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let list = $state(null)
  let error = $state(null)
  // The build registry's per-project logins (shown on its card).
  let reg = $state(null)
  const load = () => {
    api.registrySettings().then((r) => (reg = r)).catch(() => (reg = null))
    return api.components().then((l) => { list = l; error = null }).catch((e) => (error = e))
  }
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })

  const tone = {
    ok: ['text-ok bg-ok/10', 'Healthy'], degraded: ['text-warn bg-warn/10', 'Degraded'], down: ['text-bad bg-bad/10', 'Down'],
    missing: ['text-faint bg-surface-2', 'Not installed'], periodic: ['text-info bg-info/10', 'Scheduled'], unknown: ['text-warn bg-warn/10', 'Unknown'],
  }
  const installed = $derived((list ?? []).filter((c) => c.installed).length)
  const updates = $derived((list ?? []).filter((c) => c.update).length)
  const problems = $derived((list ?? []).filter((c) => c.health === 'down' || c.health === 'degraded').length)
  const docs = (p) => 'https://flotila.dev' + p
  const runCmd = (c) => `nomad job run ${c.spec}`
  const managedLink = { edge: href.edge(), storage: href.storage() }

  let installKey = $state(null)
  let installOpen = $state(false)
  function openInstall(c) { installKey = c.key; installOpen = true }
  let registryOpen = $state(false)
  let retentionOpen = $state(false)
  // Saved settings of a registry not installed yet: install it next.
  function registrySaved(r) { load(); if (!r.component.installed) openInstall({ key: 'registry' }) }

  let removeOf = $state(null)
  let removeOpen = $state(false)
  let confirm = $state('')
  let busy = $state(false)
  function askRemove(c) { removeOf = c; confirm = ''; removeOpen = true }
  async function remove() {
    busy = true
    try {
      await api.deleteComponent(removeOf.key)
      toast(`${removeOf.title} removed`)
      removeOpen = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Components</span>
  </nav>
  <div class="mt-3">
    <div>
      <h1 class="inline text-[26px] font-semibold tracking-tight">Components</h1>
      <HelpLink class="ml-1" key="page.components" />
    </div>
    <p class="mt-1 text-[13.5px] text-muted">flotila's own jobs in Nomad: the control plane, the edge and the optional services behind logs, metrics, builds and backups of the cluster state.</p>
  </div>
  {#if error && list}<ErrorState {error} retry={load} what="the components" compact class="mt-4" />{/if}

  {#if list}
    <dl class="mt-5 grid grid-cols-2 gap-3 sm:grid-cols-3">
      <div class="card p-4"><dt class="text-[12px] text-muted">Installed</dt><dd class="mt-1 text-[20px] font-semibold">{installed}<span class="text-[14px] font-normal text-faint"> / {list.length}</span></dd></div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Need attention</dt><dd class="mt-1 text-[20px] font-semibold {problems ? 'text-bad' : 'text-faint'}">{problems}{#if updates}<span class="ml-2 text-[13px] font-normal text-info">{updates} {updates === 1 ? 'update' : 'updates'}</span>{/if}</dd></div>
      <div class="card col-span-2 p-4 sm:col-span-1"><dt class="text-[12px] text-muted">Not installed</dt><dd class="mt-1 truncate text-[13.5px]">{list.filter((c) => !c.installed).map((c) => c.title).join(', ') || '—'}</dd></div>
    </dl>

    <ul class="mt-6 grid gap-4 lg:grid-cols-2">
      {#each list as c (c.key)}
        {@const t = tone[c.health] ?? tone.unknown}
        <li class="card flex flex-col p-5">
          <div class="flex items-start gap-3">
            <div class="min-w-0 flex-1">
              <h2 class="flex flex-wrap items-center gap-2 text-[15px] font-semibold">{c.title}
                <span class="rounded-md px-1.5 py-0.5 text-[11.5px] font-semibold {t[0]}">{t[1]}</span>
                {#if c.required}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-medium text-muted">required</span>{/if}
                {#if c.update}<span class="rounded-md bg-info/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-info">Update available</span>{/if}
              </h2>
              <p class="mt-1 text-[12.5px] text-muted">{c.description}</p>
            </div>
            <a class="btn-ghost h-7 shrink-0 px-2 text-[12px]" href={docs(c.docs)} target="_blank" rel="noopener" title="Documentation"><Icon name="external" class="size-3.5" /></a>
          </div>

          {#if c.installed}
            <dl class="mt-3 grid grid-cols-[7rem_minmax(0,1fr)] gap-x-3 gap-y-1 text-[12.5px]">
              <dt class="text-muted">Job</dt><dd class="mono truncate">{c.job} <span class="font-sans text-faint">· {c.namespace} · {c.type} · v{c.job_version}</span></dd>
              {#if c.image}<dt class="text-muted">Image</dt><dd class="mono truncate" title={c.image}>{c.image}</dd>{/if}
              {#if c.periodic}
                <dt class="text-muted">Schedule</dt><dd class="mono">{c.periodic}{#if c.next_run}<span class="font-sans text-faint"> · next {new Date(c.next_run).toLocaleString()}</span>{/if}</dd>
                <dt class="text-muted">Last run</dt><dd>{#if c.last_run}<span class={c.last_run.status === 'failed' ? 'text-bad' : c.last_run.status === 'running' ? 'text-info' : 'text-ok'}>{c.last_run.status}</span> <span class="text-faint">{ago(c.last_run.time)}</span>{:else}<span class="text-faint">none yet</span>{/if}</dd>
              {:else}
                <dt class="text-muted">Instances</dt><dd><span class={c.running < c.desired ? 'text-warn' : ''}>{c.running} / {c.desired} running</span>{#if c.failed}<span class="text-bad"> · {c.failed} failed</span>{/if}</dd>
                {#if c.nodes?.length}<dt class="text-muted">Nodes</dt><dd class="mono truncate">{c.nodes.join(', ')}</dd>{/if}
              {/if}
              {#if c.update}<dt class="text-muted">This release</dt><dd class="mono text-[12px]">{#each c.update.images as l, i (i)}<span class="block truncate" title={l}>{l}</span>{/each}</dd>{/if}
              {#if c.submitted}<dt class="text-muted">Changed</dt><dd class="text-faint">{ago(c.submitted)}</dd>{/if}
              {#if c.key === 'snapshots' && c.encryption}
                <dt class="text-muted">Encryption</dt>
                <dd>{#if c.encryption === 'age'}<span class="inline-flex items-center gap-1 text-ok"><Icon name="lock" class="size-3" />encrypted</span> <span class="text-faint">· to</span> <span class="mono text-[12px]" title="The age public key; only its private key (kept outside the cluster) opens the snapshots">{c.recipient.slice(0, 12)}…{c.recipient.slice(-6)}</span>{:else}<span class="inline-flex items-center gap-1 text-warn"><Icon name="alert" class="size-3" />not encrypted</span> <span class="text-faint">· the snapshots hold Nomad's ACL tokens: run <code class="mono">bootstrap.sh</code> of this release again on the first server, it encrypts them to a key only you keep</span>{/if}</dd>
              {/if}
              {#if c.key === 'registry' && reg && !reg.env_registry}
                <dt class="text-muted">Machine failure</dt>
                <dd class="min-w-0">{#if reg.move}<span class="text-info">{reg.move.step === 'apps' ? `moving the apps to the new address${reg.move.left ? `, ${reg.move.left} to go` : ''}` : reg.survive ? 'switching on' : 'switching off'}</span>{#if reg.move.error} <span class="break-words text-faint">· {reg.move.error}</span>{/if}{:else if reg.survive}<span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />survives</span> <span class="text-faint">· starts on another machine</span>{:else}<span class="text-muted">does not survive</span> <span class="text-faint">· bound to one machine: turn it on under Storage and login</span>{/if}</dd>
              {/if}
              {#if c.key === 'registry' && reg?.project_users}{@const pu = reg.project_users}
                <dt class="text-muted">Project logins</dt>
                <dd>{#if pu.enabled}<span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />on</span> <span class="text-faint">· {pu.projects} {pu.projects === 1 ? 'project' : 'projects'}, each limited to its own images</span>{:else}<span class="inline-flex items-center gap-1 text-warn" title={pu.reason}><Icon name="alert" class="size-3" />off</span> <span class="text-faint">· {pu.reason}</span>{/if}</dd>
              {/if}
            </dl>
          {:else if c.error}
            <p class="mt-3 text-[12.5px] text-bad">{c.error}</p>
          {/if}
          {#if c.warning}
            <p class="mt-3 flex items-start gap-1.5 rounded-lg bg-warn/10 px-2.5 py-2 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{c.warning}</span></p>
          {/if}

          <p class="mt-3 text-[12px] text-faint">Needed for: {c.needed_for.join(', ')}</p>

          <div class="mt-auto flex flex-wrap items-center gap-2 pt-4">
            {#if c.key === 'registry'}
              <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" onclick={() => (registryOpen = true)}><Icon name="key" class="size-3.5" />Storage and login</button>
              <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" onclick={() => (retentionOpen = true)}><Icon name="layers" class="size-3.5" />Image retention</button>
            {/if}
            {#if !c.installed && c.managed_on}
              <a class="btn-outline h-8 px-2.5 text-[12.5px]" href={managedLink[c.managed_on]}>Set up on the {c.managed_on} page</a>
            {:else if !c.installed && c.installable}
              <button type="button" class="btn-primary h-8 px-3 text-[12.5px]" onclick={() => openInstall(c)}><Icon name="download" class="size-3.5" />Install</button>
              <div class="flex min-w-0 flex-1 items-center gap-1 rounded-lg border border-line bg-surface-2 py-1 pl-2.5 pr-1" title="Or by hand">
                <code class="mono min-w-0 flex-1 truncate text-[12px]">$ {runCmd(c)}</code><Copy text={runCmd(c)} label="Copy the command" />
              </div>
            {:else if c.installer}
              <p class="flex items-start gap-1.5 text-[12px] text-faint" title="The control plane may read this job but not change it"><Icon name="lock" class="mt-0.5 size-3.5 shrink-0" /><span>{#if c.installed}Installed by <code class="mono">{c.installer}</code> in {c.namespace}, which flotila cannot change; it updates with each run of <code class="mono">{c.installer}</code>.{:else}<code class="mono">{c.installer}</code> installs it in flotila-ops once a backup repository is set: set one on the System page, then run <code class="mono">{c.installer}</code> again.{/if}</span></p>
            {:else if c.managed_on}
              <a class="btn-ghost h-8 px-2.5 text-[12.5px]" href={managedLink[c.managed_on]}>Manage on the {c.managed_on} page →</a>
            {:else if c.installable}
              {#if c.update}<button type="button" class="btn-primary h-8 px-3 text-[12.5px]" onclick={() => openInstall(c)}><Icon name="download" class="size-3.5" />Update</button>{/if}
              <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" onclick={() => openInstall(c)}><Icon name="settings" class="size-3.5" />Settings</button>
              <button type="button" class="btn-ghost ml-auto h-8 px-2.5 text-[12.5px] text-bad" onclick={() => askRemove(c)}>Remove</button>
            {/if}
          </div>
        </li>
      {/each}
    </ul>
    <PlatformJobs />
    <BackupRepos />
    <p class="mt-4 text-[12.5px] text-faint">Install, Update and Settings run the job file of this flotila release (an image that followed the previous release's default moves to this one's; one you set stays) with the variables you set, after a preview of what changes. Credentials a component needs stay in its variable: the build registry's from Storage and login (write-only), the others' (S3 keys, tokens) from <code class="mono">install.sh</code> or <code class="mono">nomad var put</code>.</p>
  {:else if error}
    <ErrorState {error} retry={load} what="the components" class="mt-6" />
  {:else}
    <Skeleton kind="cards" rows={4} h="h-44" cols="lg:grid-cols-2" class="mt-6" />
  {/if}
</div>

<Modal bind:open={removeOpen} title="Remove {removeOf?.title}?">
  <p>The job <code class="mono">{removeOf?.job}</code> is stopped and purged. Its variable (settings and credentials) stays, so installing it again picks them up.</p>
  {#if removeOf}<p class="mt-2">Stops working: {removeOf.needed_for.join(', ')}.</p>{/if}
  {#if removeOf?.key === 'edge'}<p class="mt-2 font-medium text-bad">No domain is served while the edge is gone.</p>{/if}
  <label class="mt-4 block text-[13px] font-medium" for="rm-confirm">Type <span class="mono">{removeOf?.job}</span> to confirm</label>
  <input id="rm-confirm" class="input mono mt-1.5" bind:value={confirm} autocomplete="off" />
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (removeOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy || confirm !== removeOf?.job} onclick={remove}>{busy ? 'Removing…' : 'Remove'}</button>
  {/snippet}
</Modal>

<ComponentInstall bind:open={installOpen} key={installKey} ondone={load} />
<RegistrySettings bind:open={registryOpen} ondone={registrySaved} />
<ImageRetention bind:open={retentionOpen} />
