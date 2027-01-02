<script>
  // Shared storage (admin, /api/shared-storage): volumes that are not tied
  // to a node. flotila installs the database servers of its metadata; here
  // they are added (one command per machine), watched and removed, next to
  // the nodes that mount, the volumes and the backups.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Modal from '../components/Modal.svelte'
  import Copy from '../components/Copy.svelte'
  import History from '../components/History.svelte'
  import Field from '../components/form/Field.svelte'
  import Choice from '../components/form/Choice.svelte'
  import VolumeMoveDialog from '../components/VolumeMoveDialog.svelte'
  import CloudAccountModal from '../components/CloudAccountModal.svelte'
  import CloudMachine from '../components/CloudMachine.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { fromLocalInput, toLocalInput } from '../lib/oncall.js'
  import { ago, bytes } from '../lib/format.js'
  import { plural } from '../lib/plural.js'
  import { toast } from '../lib/toast.svelte.js'
  import { providers } from '../lib/autoscaling.js'

  let s = $state(null)
  let error = $state(null)
  const load = () => api.sharedStorage().then((v) => { s = v; error = null }).catch((e) => (error = e))
  const starting = $derived(!!s?.configured && (s.restore?.status === 'running' || s.update?.status === 'running' || (s.installed ?? []).some((h) => !['running', 'streaming'].includes(h.state))))
  $effect(() => {
    load()
    let n = 0
    const t = setInterval(() => { if (!document.hidden && s?.configured && (starting || ++n % 3 === 0)) load() }, 5000)
    return () => clearInterval(t)
  })

  const servers = $derived(!s?.configured ? [] : s.managed
    ? (s.installed ?? []).map((h) => ({ ...h, sync: (s.members ?? []).find((m) => m.name === h.name) }))
    : (s.servers ?? []).map((a) => { const m = (s.members ?? []).find((x) => x.host === a); return { name: m?.name ?? a, address: a, state: m?.state ?? 'unknown', role: m?.role === 'leader' ? 'primary' : m ? 'replica' : '', sync: m } }))
  const good = (h) => ['running', 'streaming'].includes(h.state)
  const nodes = $derived(s?.nodes ?? [])
  const volumes = $derived(s?.volumes ?? [])
  // Apps whose volumes are still on a node's disk: they stay there until moved.
  let apps = $state([])
  const loadApps = () => api.apps().then((l) => (apps = l)).catch(() => {})
  const configured = $derived(!!s?.configured)
  $effect(() => { if (configured) loadApps() })
  const onNodes = $derived(apps.flatMap((a) => (a.services ?? []).filter((x) => x.node_volumes || x.moving).map((x) => ({ id: a.id, name: x.name, n: x.node_volumes ?? 0, moving: x.moving }))))
  const moving = $derived(onNodes.some((x) => x.moving))
  $effect(() => {
    if (!moving) return
    const t = setInterval(() => { if (!document.hidden) { loadApps(); load() } }, 3000)
    return () => clearInterval(t)
  })
  let moveOpen = $state(false)
  let move = $state(null)
  const lastBackup = $derived((s?.installed ?? []).map((h) => h.last_backup).filter(Boolean).sort().at(-1))
  const role = (h) => h.role === 'primary' ? 'Primary' : h.sync?.role === 'sync_standby' ? 'Synchronous copy' : h.role === 'replica' ? 'Copy' : '—'
  const tone = { ok: 'bg-ok/10 text-ok', warn: 'bg-warn/10 text-warn', fail: 'bg-bad/10 text-bad' }
  const statusLabel = { ok: 'Healthy', warn: 'Needs attention', fail: 'Not working' }
  const ms = (v) => (v < 10 ? v.toFixed(1) : Math.round(v)) + ' ms'
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')

  // Set up, or change the keys and the backup.
  let setOpen = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  const urlRe = /^https?:\/\/[^\s/]+\/?$/
  const errs = $derived(!ed ? {} : {
    ...(!urlRe.test(ed.endpoint.trim()) ? { endpoint: 'The address without the bucket, like https://s3.example.com.' } : {}),
    ...(!ed.bucket.trim() ? { bucket: 'Required.' } : {}),
    ...(!s?.configured && !ed.access_key.trim() ? { access_key: 'Required.' } : {}),
    ...(!s?.configured && !ed.secret_key ? { secret_key: 'Required.' } : {}),
    ...(ed.backupTo === 'repo' && s?.repository?.bucket === ed.bucket.trim() && s.repository.endpoint === ed.endpoint.trim().replace(/\/$/, '') ? { repo: 'The volumes are in the bucket of the backup repository: losing it must not lose both. Use another bucket for one of them.' } : {}),
    ...(ed.backupTo === 'own' ? {
      ...(!/^https:\/\/[^\s/]+\/?$/.test(ed.b.endpoint.trim()) ? { b_endpoint: 'An https address without the bucket.' } : {}),
      ...(!ed.b.bucket.trim() ? { b_bucket: 'Required.' }
        : ed.b.bucket.trim() === ed.bucket.trim() && ed.b.endpoint.trim() === ed.endpoint.trim() ? { b_bucket: 'Another bucket than the files: losing one must not lose both.' } : {}),
      ...(!ownBackup && !ed.b.access_key.trim() ? { b_access_key: 'Required.' } : {}),
      ...(!ownBackup && !ed.b.secret_key ? { b_secret_key: 'Required.' } : {}),
    } : {}),
  })
  const repoOk = $derived(!!s?.repository && !s.repository.reason)
  // Its keys are kept when they are left empty.
  const ownBackup = $derived(!!s?.backup && !s.backup.repository)
  function edit() {
    const b = s?.backup, own = ownBackup ? b : null
    ed = { endpoint: s?.endpoint ?? '', region: s?.region ?? '', bucket: s?.bucket ?? '', access_key: '', secret_key: '',
      backupTo: b?.repository || !own && repoOk ? 'repo' : own || !s?.configured ? 'own' : 'off', b: { endpoint: own?.endpoint ?? '', region: own?.region ?? '', bucket: own?.bucket ?? '', path: own?.path ?? '', access_key: '', secret_key: '' }, files: !b || !!b.files, replace: !!s?.replace }
    tried = false; saveError = ''; setOpen = true
  }
  const filled = (o) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k, v.trim()]).filter(([, v]) => v))
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true; saveError = ''
    const { b, backupTo, files, replace, ...data } = ed
    try {
      const first = !s?.configured
      await api.putSharedStorage({ managed: true, replace, ...filled(data), ...(backupTo === 'repo' ? { backup: { repository: true, files } } : backupTo === 'own' ? { backup: { ...filled(b), files } } : {}) })
      setOpen = false
      toast(first ? 'Shared storage set up · add its database servers' : 'Shared storage saved')
      await load()
    } catch (x) { saveError = x.message } finally { saving = false }
  }

  // The backup with one button: into the bucket the cluster backs up to.
  let using = $state(false)
  async function useRepository() {
    using = true
    try {
      await api.putSharedStorage({ managed: true, endpoint: s.endpoint, region: s.region, bucket: s.bucket, backup: { repository: true, files: true } })
      toast('Shared storage is backed up now: the first backup starts within minutes')
      await load()
    } catch (e) { toast(e.message, 'bad', 8000) } finally { using = false }
  }
  const repoFits = $derived(repoOk && !(s.repository.bucket === s.bucket && s.repository.endpoint === s.endpoint))

  // Add a database server: flotila makes it in a cloud account, or the
  // address of one's own machine and then the command to run on it.
  let how = $state('own')
  let accounts = $state(null)
  let accountOpen = $state(false)
  let pick = $state(null) // {cloud, location, type}, null until complete
  let pickPrice = $state('')
  let addOpen = $state(false)
  let address = $state('')
  let addError = $state('')
  let adding = $state(false)
  let cmd = $state(null)
  let both = $state(true) // the first time: the pair
  let creating = $state(1)
  let made = $state([]) // names, of this dialog
  async function openAdd() {
    address = ''; addError = ''; cmd = null; pick = null; both = true; made = []
    try { accounts = await api.clouds() } catch { accounts = [] }
    how = accounts.length ? 'cloud' : 'own'
    addOpen = true
  }
  const pair = $derived(how === 'cloud' && !servers.length && both)
  async function add(body, n = 1) {
    adding = true; addError = ''; creating = n
    try {
      let last
      for (let i = 0; i < n; i++) { last = await api.addStorageServer(body); made = [...made, last.name] }
      cmd = last
    } catch (e) { addError = made.length ? `${made.join(', ')} is created, the next one is not: ${e.message}` : e.message } finally { adding = false; load() }
  }
  function submitAdd(e) { e.preventDefault(); if (how === 'own') add({ address: address.trim() }); else if (pick) add(pick, pair ? 2 : 1) }
  function command(h) { how = 'own'; address = h.address; addError = ''; cmd = null; addOpen = true; add({ address: h.address }) }
  // The dialog of the account takes the place of this one and gives it back.
  function connect() { addOpen = false; accountOpen = true }
  const added = $derived(!cmd ? [] : servers.filter((h) => h.name === cmd.name || made.includes(h.name)))
  const pending = $derived(added.find((h) => !good(h)))

  // Confirmations. The API answers 409 with "?force=true" where going on
  // costs the data's safety: then it is asked for apart.
  let ask = $state(null)
  let askOpen = $state(false)
  let force = $state(false)
  let forceMsg = $state('')
  let busy = $state(false)
  function confirm(a) { ask = a; force = false; forceMsg = ''; askOpen = true }
  async function go() {
    busy = true
    try {
      await ask.run(force)
      askOpen = false; toast(ask.done); await load()
    } catch (e) {
      if (e.status === 409 && /force=true/.test(e.message)) forceMsg = e.message.replace(/ ?\(\?force=true[^)]*\)/, '')
      else { askOpen = false; toast(e.message, 'bad', 8000) }
    } finally { busy = false }
  }
  const machineAt = (h) => `${h.machine.name} in ${providers[h.machine.provider]?.name ?? h.machine.provider} (${h.machine.cloud})`
  const removeServer = (h) => confirm({ title: `Remove ${h.name}?`, text: h.machine && ['waiting', 'installing'].includes(h.state) ? `It has not started yet, so its machine ${machineAt(h)} is deleted, too.` : `Its database stops and its data stays on ${h.address}.${h.role === 'primary' ? ' It is the primary: another server takes over first.' : ''}${h.machine ? ` The machine ${machineAt(h)} keeps costing money until you delete it there.` : ''}`, button: 'Remove', done: `${h.name} removed`, run: (f) => api.removeStorageServer(h.name, f) })
  const makePrimary = (h) => confirm({ title: `Make ${h.name} the primary?`, text: 'The other server hands over to it and follows it afterwards. Volumes wait for a few seconds.', button: 'Make primary', plain: true, done: `${h.name} is the primary`, run: () => api.makeStoragePrimary(h.name) })
  // Updates of the servers' packages.
  const updating = $derived(s?.update?.status === 'running')
  const due = (h) => [h.updates ? plural(h.updates, 'update') + (h.updates_security ? `, ${h.updates_security} for security` : '') : '', h.reboot ? 'restart needed' : ''].filter(Boolean).join(' · ')
  const updateServers = () => confirm({ title: 'Update the database servers?', text: 'One server after the other installs its updates and restarts when it has to. The primary comes last, after the other server took over from it: volumes wait for a few seconds then. Meanwhile there is no second copy for some minutes. Whatever goes wrong stops the update.', button: 'Update', plain: true, done: 'Update started: it shows here how far it is', run: () => api.updateStorageServers() })
  const on = (v) => (v.holders ?? []).filter((h) => h.state !== 'idle')
  const detach = (v, h) => confirm({ title: `Take ${v.name} from ${h.node_name}?`, text: `Only when ${h.node_name} does not let go of it by itself. The instance there gets I/O errors at once and does not recover: restart the app afterwards.`, button: 'Take it', done: `${v.name} taken from ${h.node_name}`, run: () => api.detachSharedVolume(v.name, h.node) })
  const removeVolume = (v) => confirm({ title: `Delete ${v.name}?`, text: `Its files${v.bytes != null ? ` (${bytes(v.bytes)})` : ''} are deleted from the bucket an hour later and cannot be brought back.`, button: 'Delete', done: `${v.name} deleted`, run: () => api.deleteSharedVolume(v.name) })
  const removeAll = () => confirm({ title: 'Remove shared storage?', text: s.managed ? 'The database servers stop and the nodes no longer mount volumes. The data stays on the servers and in the buckets, but setting it up again starts empty.' : 'The nodes no longer mount volumes. Your database servers and the bucket stay as they are.', button: 'Remove', done: 'Shared storage removed', run: (f) => api.deleteSharedStorage(f) })

  const restore = () => confirm({ title: 'Restore missing files?', text: `Files that are missing in ${s.bucket} are copied back from the second bucket. Files that are there stay as they are and apps may keep running. No copy is made meanwhile.`, button: 'Restore', done: 'Restore started: it shows here when it is done', run: () => api.restoreSharedStorage() })
  let copying = $state(false)
  async function copyNow() {
    copying = true
    try { await api.copySharedStorage(); toast('Copy started: it shows here when it is done'); await load() } catch (e) { toast(e.message, 'bad') } finally { copying = false }
  }
  const restoring = $derived(s?.copy?.restore?.status === 'running')
  // The metadata database from its backup.
  const metaRestore = $derived(s?.restore)
  const metaRestoring = $derived(metaRestore?.status === 'running')
  let back = $state({ open: false, to: 'latest', at: '', error: '', busy: false })
  const openRestore = () => (back = { open: true, to: 'latest', at: toLocalInput(new Date(Date.now() - 36e5)), error: '', busy: false })
  async function restoreMeta(e) {
    e.preventDefault()
    back.busy = true; back.error = ''
    try {
      await api.restoreStorageMetadata(back.to === 'time' ? fromLocalInput(back.at) : '')
      back.open = false; toast('Restore started: it shows here when it is done'); await load()
    } catch (err) { back.error = err.message } finally { back.busy = false }
  }
  let backing = $state(false)
  async function backup() {
    backing = true
    try { await api.backupSharedStorage(); toast('Backup started: it shows here when it is done') } catch (e) { toast(e.message, 'bad') } finally { backing = false }
  }
</script>

{#snippet chip(text, t)}<span class="whitespace-nowrap rounded-md px-1.5 py-0.5 text-[12px] font-semibold {t}">{text}</span>{/snippet}

<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.components()} class="hover:text-ink">Components</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Shared storage</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-start gap-3">
    <div class="min-w-0 flex-1 basis-80">
      <h1 class="inline text-[26px] font-semibold tracking-tight">Shared storage</h1>
      <HelpLink class="ml-1" key="page.storage" />
      {#if s?.configured}<span class="ml-2 align-middle">{@render chip(statusLabel[s.status] ?? s.status, tone[s.status])}</span>{/if}
      <p class="mt-1 max-w-3xl text-[13.5px] text-muted">Volumes that are not tied to a node: the files are in an S3 bucket, their metadata in a Postgres pair beside the cluster. When a node is lost, the app starts on another one with its data.</p>
    </div>
    {#if s?.configured}
      <div class="flex flex-wrap gap-2">
        {#if s.managed}<button type="button" class="btn-outline" onclick={edit}><Icon name="settings" class="size-3.5" />Settings</button>{/if}
        <button type="button" class="btn-ghost text-bad" onclick={removeAll}>Remove</button>
      </div>
    {/if}
  </div>

  <p class="mt-4 flex items-start gap-2 rounded-lg bg-info/10 px-3 py-2 text-[12.5px] text-info"><Icon name="info" class="mt-0.5 size-3.5 shrink-0" /><span>Preview. New services put their volumes here; those already on a node stay there until you move them.</span></p>
  {#if error && s}<ErrorState {error} retry={load} what="shared storage" compact class="mt-4" />{/if}

  {#if !s && error}
    <ErrorState {error} retry={load} what="shared storage" class="mt-6" />
  {:else if !s}
    <Skeleton kind="cards" rows={4} h="h-24" cols="sm:grid-cols-2 lg:grid-cols-4" class="mt-6" />
  {:else if !s.configured}
    <EmptyState icon="layers" title="Not set up" class="mt-6">
      <ul class="mt-3 grid max-w-lg gap-1.5 text-left text-[13px] text-muted">
        <li class="flex gap-2"><Icon name="server" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span><b class="font-medium text-ink">Two machines outside the cluster</b> in its private network, for the database. flotila creates them at Hetzner or DigitalOcean, or gives you a command for each of your own.</span></li>
        <li class="flex gap-2"><Icon name="layers" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span><b class="font-medium text-ink">An S3 bucket</b> for the files.</span></li>
        <li class="flex gap-2"><Icon name="rotate" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span><b class="font-medium text-ink">A second S3 bucket</b> for backups of the metadata and a copy of the files{repoOk ? `: your backup repository (${s.repository.bucket}) does` : ', best at another provider'}.</span></li>
      </ul>
      {#snippet action()}<button type="button" class="btn-primary" onclick={edit}><Icon name="plus" class="size-3.5" />Set up</button>{/snippet}
    </EmptyState>
  {:else}
    {#if s.problems?.length}
      <section class="card mt-4 p-4 {s.status === 'fail' ? 'border-bad/40' : 'border-warn/40'}" aria-label="Problems">
        <ul class="grid gap-1.5 text-[13px]">
          {#each s.problems as p, i (i)}<li class="flex items-start gap-2"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0 {s.status === 'fail' ? 'text-bad' : 'text-warn'}" /><span class="min-w-0 break-words">{p[0].toUpperCase() + p.slice(1)}</span></li>{/each}
        </ul>
      </section>
    {/if}

    <dl class="mt-5 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <div class="card p-4"><dt class="text-[12px] text-muted">Database servers</dt><dd class="mt-1 text-[20px] font-semibold">{servers.filter(good).length}<span class="text-[14px] font-normal text-faint"> / {servers.length} running</span></dd></div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Nodes that mount</dt><dd class="mt-1 text-[20px] font-semibold">{nodes.filter((n) => n.ready).length}<span class="text-[14px] font-normal text-faint"> / {nodes.length}</span></dd></div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Volumes</dt><dd class="mt-1 text-[20px] font-semibold">{volumes.length}</dd></div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Last backup of the metadata</dt><dd class="mt-1 text-[20px] font-semibold {s.managed && !lastBackup ? 'text-warn' : ''}" title={exact(lastBackup)}>{lastBackup ? ago(lastBackup) : s.managed ? 'none' : '—'}</dd>{#if !s.managed}<dd class="mt-0.5 text-[11.5px] text-faint">backed up by you</dd>{/if}</div>
    </dl>

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-ss">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
        <div class="mr-auto min-w-0 flex-1 basis-72">
          <h2 id="h-ss" class="text-[15px] font-semibold">Database servers</h2>
          <p class="text-[12.5px] text-muted">{s.managed ? 'Postgres under Patroni on machines outside the cluster. The second one has every change before it counts and takes over by itself.' : 'Your own Postgres servers under Patroni.'}</p>
          {#if s.update && s.update.status !== 'failed'}<p class="mt-1 text-[12.5px]" role="status">
            {#if updating}<span class="inline-flex items-center gap-1.5 text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{s.update.now ? `Updating ${s.update.now}` : 'Updating: waiting for the next server'}, {s.update.done?.length ?? 0} of {servers.length} done</span>
            {:else}<span class="text-muted" title={exact(s.update.finished)}>Updated {ago(s.update.finished)}.</span>{/if}
          </p>{/if}
        </div>
        {#if s.managed && servers.length > 1 && !updating && servers.some(due)}<button type="button" class="btn-outline" onclick={updateServers} disabled={!servers.every(good)} title={servers.every(good) ? '' : 'Every server has to run first'}><Icon name="rotate" class="size-3.5" />Update servers</button>{/if}
        {#if s.managed && servers.length < 3}<button type="button" id="add-server" class={servers.length < 2 ? 'btn-primary' : 'btn-outline'} onclick={openAdd}><Icon name="plus" class="size-3.5" />Add server</button>{/if}
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">Server</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Role</th><th class="px-3 py-2 font-medium">Version</th><th class="px-3 py-2 font-medium">Load</th><th class="px-3 py-2 font-medium">Disk free</th><th class="px-3 py-2"><span class="sr-only">Actions</span></th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each servers as h (h.name)}
              <tr>
                <td class="px-5 py-2.5"><span class="font-medium">{h.name}</span>{#if h.address !== h.name}<span class="mono block text-[12px] text-faint">{h.address}</span>{/if}{#if h.machine}<span class="block text-[12px] text-faint">{h.machine.name} · {h.machine.type} · {h.machine.location}</span>{/if}</td>
                <td class="px-3 py-2.5">
                  {#if h.state === 'waiting'}{@render chip('Waiting for its command', 'bg-info/10 text-info')}
                  {:else if h.state === 'installing'}{@render chip('Installing', 'bg-info/10 text-info')}
                  {:else if good(h)}{@render chip('Running', tone.ok)}
                  {:else}{@render chip(h.state === 'error' ? 'Error' : h.state, tone.warn)}{/if}
                  {#if h.message}<span class="mt-1 block max-w-sm break-words text-[12px] text-bad">{h.message}</span>{/if}
                </td>
                <td class="px-3 py-2.5 text-muted">{role(h)}</td>
                <td class="px-3 py-2.5 text-[12.5px] text-muted">{h.postgres ? `Postgres ${h.postgres}` : '—'}{#if due(h)}<span class="block min-w-36 text-[12px] {h.updates_security || h.reboot ? 'text-warn' : 'text-faint'}">{due(h)}</span>{/if}</td>
                <td class="whitespace-nowrap px-3 py-2.5 text-[12.5px] text-muted">{#if h.load}{h.load.cpu_percent}% CPU<span class="block">{Math.round(100 - (100 * h.load.memory_free) / h.load.memory_size)}% memory</span>{:else}—{/if}</td>
                <td class="whitespace-nowrap px-3 py-2.5 text-[12.5px] text-muted">{h.disk_size ? `${bytes(h.disk_free)} of ${bytes(h.disk_size)}` : '—'}</td>
                <td class="px-3 py-2.5">
                  {#if s.managed}<div class="flex justify-end gap-1">
                    {#if !updating && h.sync?.role === 'sync_standby' && h.sync.state === 'streaming'}<button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={() => makePrimary(h)} aria-label="Make {h.name} the primary">Make primary</button>{/if}
                    {#if h.state !== 'installing'}<button type="button" class="{h.state === 'waiting' ? 'btn-outline' : 'btn-ghost'} h-8 px-2.5 text-[12.5px]" onclick={() => command(h)} aria-label="Install command of {h.name}">Command</button>{/if}
                    <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px] text-bad" onclick={() => removeServer(h)} aria-label="Remove {h.name}">Remove</button>
                  </div>{/if}
                </td>
              </tr>
            {:else}
              <tr><td colspan="7" class="px-5 py-6 text-center text-muted">No server yet: add the first one, then a second that takes over when it is lost.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>

    {#if s.replaced?.status === 'succeeded' && Date.now() - new Date(s.replaced.at) < 14 * 864e5}
      <p class="mt-3 flex items-start gap-2 text-[12.5px] text-muted"><Icon name="info" class="mt-0.5 size-3.5 shrink-0" /><span>{s.replaced.name} was lost and {s.replaced.new} took its place {ago(s.replaced.at)}. When you no longer need its data, delete the machine <span class="mono">{s.replaced.machine}</span> in the cloud account {s.replaced.cloud}.</span></p>
    {/if}

    {#if s.managed}
      <section class="card mt-6 p-5" aria-labelledby="h-sb">
        <div class="flex flex-wrap items-center gap-3">
          <div class="mr-auto min-w-0 flex-1 basis-72">
            <h2 id="h-sb" class="text-[15px] font-semibold">Backup of the metadata</h2>
            {#if s.backup}<p class="text-[12.5px] text-muted">Every day, and each change within a minute, encrypted, to <span class="mono [overflow-wrap:anywhere]">{s.backup.bucket}/{s.backup.path}</span> at <span class="[overflow-wrap:anywhere]">{s.backup.endpoint || 'Amazon S3'}</span>.</p>
            {:else}<p class="text-[12.5px] text-warn">Not backed up: losing the database servers loses every shared volume.</p>{#if repoFits}<p class="mt-1 text-[12.5px] text-muted">The cluster's backups already go to <span class="mono [overflow-wrap:anywhere]">{s.repository.bucket}</span>. This one, and an hourly copy of the files, can go there too.</p>{/if}{/if}
            {#if metaRestore}<p class="mt-1.5 text-[12.5px]" role="status">
              {#if metaRestoring}<span class="inline-flex items-center gap-1.5 text-info"><Icon name="rotate" class="size-3.5 animate-spin" />Restoring {metaRestore.to ? `the state of ${exact(metaRestore.to)}` : 'the latest state'}, started {ago(metaRestore.started)}</span>
              {:else}<span class="text-muted" title={exact(metaRestore.finished)}>Restored {ago(metaRestore.finished)}{metaRestore.to ? ` to ${exact(metaRestore.to)}` : ''}.</span>{/if}
            </p>{/if}
          </div>
          {#if s.backup}<button type="button" class="btn-ghost" onclick={openRestore} disabled={!servers.length} title={servers.length ? '' : 'Add a database server first'}>Restore…</button>
          <button type="button" class="btn-outline" onclick={backup} disabled={backing || metaRestoring || !servers.some(good)} title={servers.some(good) ? '' : 'No database server is running'}><Icon name="download" class="size-3.5" />Back up now</button>
          {:else if repoFits}<button type="button" class="btn-ghost" onclick={edit} disabled={using}>Another bucket…</button><button type="button" class="btn-primary" onclick={useRepository} disabled={using}>{using ? 'Testing the bucket…' : 'Back up there'}</button>
          {:else}<button type="button" class="btn-primary" onclick={edit}>Set up</button>{/if}
        </div>
      </section>
    {/if}

    {#if s.managed || s.copy}
      <section class="card mt-6 p-5" aria-labelledby="h-sc">
        <div class="flex flex-wrap items-center gap-3">
          <div class="mr-auto min-w-0 flex-1 basis-72">
            <h2 id="h-sc" class="text-[15px] font-semibold">Copy of the files</h2>
            {#if s.copy}
              <p class="text-[12.5px] text-muted">New files every hour to <span class="mono [overflow-wrap:anywhere]">{s.copy.bucket}</span>. A file deleted from the volumes stays there for {s.copy.keep_days} more days.</p>
              <p class="mt-1.5 text-[12.5px]" role="status">
                {#if restoring}<span class="text-info">Restoring missing files, started {ago(s.copy.restore.started)}</span>
                {:else if s.copy.restore?.status === 'failed'}<span class="text-bad">The restore failed: {s.copy.restore.error}</span>
                {:else if s.copy.running}<span class="text-info">Copying now…</span>
                {:else if s.copy.last_run?.status === 'failed'}<span class="break-words text-bad">The last copy failed {ago(s.copy.last_run.finished)}: {s.copy.last_run.error}</span>
                {:else if !s.copy.last_ok}<span class="text-muted">No copy yet: the first one starts within a minute.</span>{/if}
                {#if s.copy.last_ok}<span class="text-muted" title={exact(s.copy.last_ok.finished)}>Last copy {ago(s.copy.last_ok.finished)}: {plural(s.copy.last_ok.files, 'object')}, {bytes(s.copy.last_ok.bytes)}.</span>{/if}
                {#if s.copy.restore?.status === 'succeeded'}<span class="text-muted" title={exact(s.copy.restore.finished)}>Last restore {ago(s.copy.restore.finished)}.</span>{/if}
              </p>
            {:else}<p class="text-[12.5px] text-warn">Not copied: losing the bucket {s.bucket} loses the files of every shared volume.</p>{/if}
          </div>
          {#if s.copy}
            <button type="button" class="btn-ghost" onclick={restore} disabled={restoring || !s.copy.last_ok || !volumes.length}>Restore files</button>
            <button type="button" class="btn-outline" onclick={copyNow} disabled={copying || restoring || s.copy.running}><Icon name="download" class="size-3.5" />Copy now</button>
          {:else}<button type="button" class="btn-primary" onclick={edit}>Set up</button>{/if}
        </div>
      </section>
    {/if}

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-sv">
      <div class="border-b border-line px-5 py-3.5">
        <h2 id="h-sv" class="text-[15px] font-semibold">Volumes</h2>
        <p class="text-[12.5px] text-muted">One node holds a volume at a time, or several when the app allows several instances. It moves by itself when its node is down.</p>
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint"><tr><th class="px-5 py-2 font-medium">Volume</th><th class="px-3 py-2 font-medium">Size</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Node</th><th class="px-3 py-2"><span class="sr-only">Actions</span></th></tr></thead>
          <tbody class="divide-y divide-line">
            {#each volumes as v (v.name)}
              <tr>
                <td class="px-5 py-2.5">{#if v.app}{#if v.unused || v.state === 'deleting'}{v.app.replaceAll('--', '/')}{:else}<a class="hover:underline" href={href.app(v.app)}>{v.app.replaceAll('--', '/')}</a>{/if}<span class="text-muted"> · {v.service} / {v.volume}</span>{/if}<span class="mono block text-[11.5px] text-faint">{v.name}</span></td>
                <td class="whitespace-nowrap px-3 py-2.5 tabular-nums text-muted">{v.bytes != null ? bytes(v.bytes) : '—'}{#if v.limit_bytes}{' '}<span class="text-faint">of {bytes(v.limit_bytes)}</span>{/if}</td>
                <td class="px-3 py-2.5">{#if v.state === 'held'}{@render chip('In use', tone.ok)}{:else if v.state === 'fencing'}{@render chip('Being taken', tone.warn)}{:else if v.state === 'deleting'}{@render chip('Being deleted', 'bg-surface-2 text-muted')}{:else}{@render chip('Not mounted', 'bg-surface-2 text-muted')}{/if}{#if v.unused}<span class="block text-[12px] text-warn">No app has it</span>{/if}</td>
                <td class="px-3 py-2.5 text-muted">{#if v.state === 'deleting'}—{:else}{#each on(v) as h (h.node)}<span class="block py-1.5">{h.node_name}</span>{:else}—{/each}{/if}{#if v.waiting_node && !on(v).some((h) => h.node === v.waiting_node)}<span class="block text-[12px] text-warn">{v.waiting_node_name} waits for it</span>{/if}</td>
                <td class="px-3 py-2.5 text-right">{#if v.state !== 'deleting'}{#each on(v) as h (h.node)}<span class="block">{#if h.state === 'held'}<button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={() => detach(v, h)} aria-label="Take {v.name} from {h.node_name}">Take from node</button>{/if}</span>{/each}{/if}{#if v.unused}<button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px] hover:!text-bad" onclick={() => removeVolume(v)} aria-label="Delete {v.name}">Delete</button>{/if}</td>
              </tr>
            {:else}
              <tr><td colspan="5" class="px-5 py-6 text-center text-muted">No volumes yet: a new service with volumes gets them here.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>

    {#if onNodes.length}
      <section class="card mt-6 overflow-hidden" aria-labelledby="h-so">
        <div class="border-b border-line px-5 py-3.5">
          <h2 id="h-so" class="text-[15px] font-semibold">Still on a node's disk</h2>
          <p class="text-[12.5px] text-muted">When that node is lost, these services wait for it. One with an SQLite database is better left there.</p>
        </div>
        <ul class="divide-y divide-line text-[13px]">
          {#each onNodes as x (x.id + '/' + x.name)}
            <li class="flex min-h-12 flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2">
              <span class="min-w-0 flex-1 break-words"><a class="font-medium hover:underline" href={href.app(x.id)}>{x.id.replaceAll('--', '/')}</a><span class="text-muted"> · {x.name}{x.n ? ` · ${plural(x.n, 'volume')}` : ''}</span></span>
              {#if x.moving}{@render chip('Moving…', 'bg-info/10 text-info')}
              {:else}<button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={!nodes.some((n) => n.ready)} title={nodes.some((n) => n.ready) ? '' : 'No node mounts shared volumes yet'} onclick={() => { move = x; moveOpen = true }} aria-label="Move {x.id.replaceAll('--', '/')} {x.name} here">Move here…</button>{/if}
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-sn">
      <div class="border-b border-line px-5 py-3.5">
        <h2 id="h-sn" class="text-[15px] font-semibold">Nodes</h2>
        <p class="text-[12.5px] text-muted">Each node installs what it needs by itself. One that stays not ready needs this release's bootstrap.sh run again.</p>
      </div>
      <ul class="divide-y divide-line text-[13px]">
        {#each nodes as n (n.id)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5">
            <span class="font-medium">{n.name}</span>
            {#if n.ready}{@render chip('Ready', tone.ok)}{:else if n.status !== 'ready'}{@render chip('Node is ' + n.status, 'bg-surface-2 text-muted')}{:else}{@render chip('Not ready', tone.warn)}{/if}
            {#if !n.ready && (n.message || n.agent)}<span class="min-w-0 break-words text-[12px] text-muted">{n.message || n.agent}</span>{/if}
          </li>
        {:else}<li class="px-5 py-6 text-center text-muted">No nodes yet: they are set up once a database server runs.</li>{/each}
      </ul>
    </section>

    {#if servers.length}
      <section class="mt-8" aria-labelledby="h-sm">
        <div class="mb-3 flex flex-wrap items-center gap-3">
          <div class="mr-auto min-w-0 flex-1 basis-72">
            <h2 id="h-sm" class="text-[15px] font-semibold">Monitoring</h2>
            <p class="text-[12.5px] text-muted">{#if s.database_ms}The database commits in {ms(s.database_ms)}{#if s.s3_ms}, the bucket answers in {ms(s.s3_ms)}{/if}. {/if}Problems are sent to your notification channels within minutes.</p>
          </div>
          <a class="btn-ghost" href="#/notifications/alerts">Alert rules</a>
        </div>
        <History kind="storage" />
      </section>
    {/if}
  {/if}
</div>

<Modal bind:open={setOpen} wide title={s?.configured ? 'Shared storage settings' : 'Set up shared storage'}>
  {#if ed}
    <form id="ss-form" class="grid gap-5" onsubmit={save}>
      <fieldset class="grid gap-4">
        <legend class="mb-1 text-[14px] font-semibold">Bucket for the files</legend>
        {#if volumes.length}<p class="text-[12.5px] text-muted">The bucket is fixed while there are volumes ({volumes.length}). New keys reach them within a minute, without a restart: delete the old ones at the provider after that.</p>{/if}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="S3 endpoint" id="ss-ep" error={tried ? errs.endpoint : ''}><input id="ss-ep" class="input mono" bind:value={ed.endpoint} disabled={!!volumes.length} placeholder="https://s3.example.com" autocomplete="off" /></Field>
          <Field label="Bucket" id="ss-bk" error={tried ? errs.bucket : ''}><input id="ss-bk" class="input mono" bind:value={ed.bucket} disabled={!!volumes.length} placeholder="acme-volumes" autocomplete="off" /></Field>
          <Field label="Access key" id="ss-ak" error={tried ? errs.access_key : ''} hint={s?.configured ? 'Empty keeps it.' : ''}><input id="ss-ak" class="input mono" bind:value={ed.access_key} autocomplete="off" /></Field>
          <Field label="Secret key" id="ss-sk" error={tried ? errs.secret_key : ''} hint={s?.configured ? 'Empty keeps it.' : ''}><input id="ss-sk" type="password" class="input mono" bind:value={ed.secret_key} autocomplete="new-password" /></Field>
          <Field label="Region" id="ss-rg" optional><input id="ss-rg" class="input mono" bind:value={ed.region} disabled={!!volumes.length} placeholder="us-east-1" autocomplete="off" /></Field>
        </div>
      </fieldset>
      <fieldset class="grid gap-4 border-t border-line pt-4">
        <legend class="mb-1 float-left w-full text-[14px] font-semibold">Backup</legend>
        <Field label="Where the backup goes" id="ss-bto" error={tried ? errs.repo : ''} hint={ed.backupTo === 'repo' ? 'Beside the backups of your databases, with the same keys.' : ed.backupTo === 'own' ? 'Best at another provider; it must speak https.' : 'Losing the database servers or the bucket then loses every volume.'}>
          <select id="ss-bto" class="input" bind:value={ed.backupTo}>
            {#if repoOk || ed.backupTo === 'repo'}<option value="repo">The cluster's backup repository{s?.repository?.bucket ? ` (${s.repository.bucket})` : ''}</option>{/if}
            <option value="own">Another bucket</option>
            <option value="off">No backup</option>
          </select>
        </Field>
        {#if ed.backupTo === 'own'}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Backup endpoint" id="ss-bep" error={tried ? errs.b_endpoint : ''}><input id="ss-bep" class="input mono" bind:value={ed.b.endpoint} placeholder="https://s3.another.example" autocomplete="off" /></Field>
            <Field label="Backup bucket" id="ss-bbk" error={tried ? errs.b_bucket : ''}><input id="ss-bbk" class="input mono" bind:value={ed.b.bucket} placeholder="acme-metadata" autocomplete="off" /></Field>
            <Field label="Backup access key" id="ss-bak" error={tried ? errs.b_access_key : ''} hint={ownBackup ? 'Empty keeps it.' : ''}><input id="ss-bak" class="input mono" bind:value={ed.b.access_key} autocomplete="off" /></Field>
            <Field label="Backup secret key" id="ss-bsk" error={tried ? errs.b_secret_key : ''} hint={ownBackup ? 'Empty keeps it.' : ''}><input id="ss-bsk" type="password" class="input mono" bind:value={ed.b.secret_key} autocomplete="new-password" /></Field>
            <Field label="Backup region" id="ss-brg" optional><input id="ss-brg" class="input mono" bind:value={ed.b.region} placeholder="us-east-1" autocomplete="off" /></Field>
          </div>
        {/if}
        {#if ed.backupTo !== 'off'}
          <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={ed.files} /><span>Copy the files there too, every hour<span class="block text-[12px] text-muted">It takes as much room again as the volumes, and somewhat more: deleted files stay for 35 days.</span></span></label>
        {/if}
      </fieldset>
      {#if s?.replace || servers.some((h) => h.machine)}
        <label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={ed.replace} /><span>Replace a lost database server by itself<span class="block text-[12px] text-muted">When one that flotila created does not answer for 15 minutes, a new one of the same size is created. Your provider bills it; the lost machine stays until you delete it.</span></span></label>
      {/if}
      {#if saveError}<p role="alert" class="text-[12.5px] text-bad">{saveError}</p>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (setOpen = false)}>Cancel</button>
    <button type="submit" form="ss-form" class="btn-primary" disabled={saving}>{saving ? 'Testing the buckets…' : 'Test and save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={addOpen} wide title={cmd ? `Install ${made.length > 1 ? made.join(' and ') : cmd.name}` : 'Add a database server'}>
  {#if cmd}
    {#if cmd.machine}<p class="text-[13px]">{#if made.length > 1}Both servers are created and install{:else}<span class="mono">{cmd.machine.name}</span> is created and installs{/if} Postgres, Patroni and a firewall by {made.length > 1 ? 'themselves' : 'itself'} in about three minutes. You can close this.</p>
    {:else}
    <p class="text-[13px]">Run this as root on <span class="mono">{cmd.address}</span>. It installs Postgres, Patroni and a firewall in about two minutes; running it again repairs an installation.</p>
    <div class="mt-3 flex items-start gap-1 rounded-lg border border-line bg-surface-2 p-2.5">
      <pre class="mono min-w-0 flex-1 overflow-x-auto whitespace-pre-wrap break-all text-[12px]">{cmd.command}</pre><Copy text={cmd.command} label="Copy the command" />
    </div>
    <p class="mt-2 text-[12px] text-faint">The command holds a token for this server only, valid until {exact(cmd.expires)}.</p>
    {/if}
    <p class="mt-3 text-[13px]" role="status">
      {#if added.length && !pending}<span class="inline-flex items-center gap-1.5 text-ok"><Icon name="check" class="size-3.5" />{added.map((h) => h.name).join(' and ')} {added.length > 1 ? 'are' : 'is'} running</span>
      {:else if pending && !['waiting', 'installing'].includes(pending.state)}<span class="inline-flex items-center gap-1.5 text-info"><Icon name="rotate" class="size-3.5 animate-spin" />{pending.message ? `${pending.name}: ${pending.message}` : `${pending.name} is starting…`}</span>
      {:else}<span class="inline-flex items-center gap-1.5 text-muted"><Icon name="rotate" class="size-3.5 animate-spin" />Waiting for {pending?.name ?? 'the server'}…</span>{/if}
    </p>
  {:else}
    <form id="ss-add" class="grid gap-4" onsubmit={submitAdd}>
      <Choice bind:value={how} label="Where the server comes from" disabled={adding} options={[
        { value: 'cloud', title: 'Create it for me', sub: 'At Hetzner or DigitalOcean, installed by itself', icon: 'cloud' },
        { value: 'own', title: 'My own machine', sub: 'One command to run on it', icon: 'server' }]} />
      {#if how === 'own'}
        <Field label="Private IP address" id="ss-ad" error={addError} hint="A machine with Debian or Ubuntu in the cluster's private network that is not a node of it.">
          <input id="ss-ad" class="input mono" bind:value={address} placeholder="10.0.0.31" autocomplete="off" />
        </Field>
      {:else if !accounts?.length}
        <div class="rounded-lg border border-line bg-surface-2 p-4 text-[13px]">
          <p class="text-muted">flotila needs an API token of the cloud your cluster runs in.</p>
          <button type="button" class="btn-outline mt-3" onclick={connect}><Icon name="plus" class="size-3.5" />Add a cloud account</button>
        </div>
      {:else}
        <CloudMachine {accounts} load={api.storageCloud} near="Near the nodes: every write waits for the database." disabled={adding} bind:pick bind:price={pickPrice} />
        {#if !servers.length}<label class="flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={both} disabled={adding} /><span>Create both servers<span class="block text-[12px] text-muted">The second has every change and takes over when the first is lost. At Hetzner they run on different physical machines.</span></span></label>{/if}
        {#if addError}<p role="alert" class="text-[12.5px] text-bad">{addError}</p>{/if}
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    {#if cmd}<button type="button" class="btn-primary" onclick={() => (addOpen = false)}>Done</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (addOpen = false)}>Cancel</button>
      <button type="submit" form="ss-add" class="btn-primary" disabled={adding || (how === 'own' ? !address.trim() : !pick)}>{how === 'own' ? (adding ? 'Adding…' : 'Add') : adding ? (creating > 1 ? `Creating server ${made.length + 1} of ${creating}…` : 'Creating the server…') : pair ? `Create 2 servers${pickPrice ? ` · 2 × ${pickPrice}/month` : ''}` : `Create server${pickPrice ? ` · ${pickPrice}/month` : ''}`}</button>
    {/if}
  {/snippet}
</Modal>

<VolumeMoveDialog bind:open={moveOpen} id={move?.id} svc={move && { name: move.name, shared: false }} onsaved={loadApps} />
<CloudAccountModal bind:open={accountOpen} onsaved={openAdd} />

<Modal bind:open={back.open} title="Restore the metadata">
  <form id="ss-back" class="grid gap-4" onsubmit={restoreMeta}>
    <p class="text-[13px]">For when the database is lost or damaged, or somebody deleted files. The metadata says which files there are, so every shared volume goes back to that moment.</p>
    <Choice bind:value={back.to} label="Which state" disabled={back.busy} options={[
      { value: 'latest', title: 'The latest', sub: 'At most a minute old when the servers were lost', icon: 'rotate' },
      { value: 'time', title: 'An earlier moment', sub: 'What was written after it is gone', icon: 'clock' }]} />
    {#if back.to === 'time'}<Field label="Date and time" id="ss-back-at" hint="Your browser's time. The backups reach about four weeks back."><input id="ss-back-at" type="datetime-local" class="input" bind:value={back.at} max={toLocalInput()} required disabled={back.busy} /></Field>{/if}
    <ul class="grid gap-1.5 text-[12.5px] text-muted">
      <li class="flex gap-2"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0 text-warn" /><span>Apps with shared volumes stop for a few minutes and start again by themselves.</span></li>
      <li class="flex gap-2"><Icon name="info" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>The database there is now is put aside on its servers, not deleted.</span></li>
      {#if s?.backup?.files}<li class="flex gap-2"><Icon name="info" class="mt-0.5 size-3.5 shrink-0 text-faint" /><span>Files missing in the bucket come back from the second bucket meanwhile.</span></li>{/if}
    </ul>
    {#if metaRestoring}<p class="text-[12.5px] text-warn">A restore is running. This one takes its place.</p>{/if}
    {#if back.error}<p role="alert" class="text-[12.5px] text-bad">{back.error}</p>{/if}
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (back.open = false)}>Cancel</button>
    <button type="submit" form="ss-back" class="btn-danger" disabled={back.busy || (back.to === 'time' && !back.at)}>{back.busy ? 'Starting…' : 'Restore'}</button>
  {/snippet}
</Modal>

<Modal bind:open={askOpen} title={ask?.title}>
  <p class="text-[13px]">{ask?.text}</p>
  {#if forceMsg}
    <p role="alert" class="mt-3 text-[13px] text-bad">{forceMsg}</p>
    <label class="mt-2 flex items-start gap-2 text-[13px] text-ink"><input type="checkbox" class="mt-0.5" bind:checked={force} />Go on anyway</label>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (askOpen = false)}>Cancel</button>
    <button type="button" class={ask?.plain ? 'btn-primary' : 'btn-danger'} disabled={busy || (!!forceMsg && !force)} onclick={go}>{busy ? 'Working…' : ask?.button}</button>
  {/snippet}
</Modal>
