<script>
  // GitOps: the project follows a flotila.yaml kept in git (a GitHub App
  // or GitLab/Gitea connection's repository, or a plain URL). Status,
  // the commit read last, what differs (drift), recent runs and the
  // plans of open pull requests that change the file; Sync now for
  // deployers, the config for admins.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import Choice from './form/Choice.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()

  let g = $state(null)
  let loadError = $state('')
  async function load() {
    try { g = await api.gitops(project); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { project; load() })
  // Poll while a check is due or running.
  $effect(() => {
    if (!g || g.status === 'off' || g.config?.paused) return
    const soon = g.running || g.status === 'pending'
    const t = setTimeout(load, soon ? 3000 : 30000)
    return () => clearTimeout(t)
  })

  const admin = $derived(can.admin(project))
  const statusText = { pending: 'Waiting for the first check', synced: 'In sync', drift: 'Differs from the file', waiting: 'Applied, waiting for approvals', error: 'Failed' }
  const statusTone = { synced: 'text-ok bg-ok/10', drift: 'text-warn bg-warn/10', waiting: 'text-info bg-info/10', error: 'text-bad bg-bad/10', pending: 'text-muted bg-surface-2' }
  const resultTone = { applied: 'text-ok', waiting: 'text-info', drift: 'text-warn', failed: 'text-bad' }
  const short = (s) => (s ?? '').slice(0, 7)
  const ago = (t) => { const s = Math.max(0, (Date.now() - new Date(t)) / 1000); return s < 90 ? `${Math.round(s)} s ago` : s < 5400 ? `${Math.round(s / 60)} min ago` : s < 129600 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString() }
  const source = (c) => c.url ? c.url : `${c.repo.replace(/^https:\/\//, '')} · ${c.branch} · ${c.path}`
  const commitURL = (c, sha) => c.github && c.repo ? `${c.repo}/commit/${sha}` : c.git && c.repo ? `${c.repo}/-/commit/${sha}` : ''
  const changes = $derived((g?.plan?.changes ?? []))
  const exact = (t) => new Date(t).toLocaleString()
  // Pull/merge request plans: result word, icon and tone.
  const prResult = {
    changes: { text: 'Changes', icon: 'list', tone: 'text-info' },
    no_changes: { text: 'No changes', icon: 'check', tone: 'text-ok' },
    failed: { text: 'Plan failed', icon: 'x', tone: 'text-bad' },
    unchanged: { text: 'File not changed', icon: 'check', tone: 'text-muted' },
  }
  const prSummary = (p) => {
    if (p.result === 'failed') return p.error
    if (p.result !== 'changes') return ''
    const parts = [`${p.changes} ${p.changes === 1 ? 'change' : 'changes'}`]
    if (p.approvals) parts.push(`${p.approvals} ${p.approvals === 1 ? 'waits' : 'wait'} for approval`)
    if (p.denied) parts.push(`${p.denied} denied by policy`)
    if (p.warnings) parts.push(`${p.warnings} policy ${p.warnings === 1 ? 'warning' : 'warnings'}`)
    return parts.join(' · ')
  }
  const plansPRs = (c) => !c.url && c.pr_comments !== false

  let syncing = $state(false)
  async function sync(apply = false) {
    syncing = true
    try {
      g = await api.syncGitops(project, apply)
      toast(g.status === 'error' ? `Sync failed: ${g.error}` : `${statusText[g.status] ?? g.status}`, g.status === 'error' ? 'bad' : 'ok')
    } catch (e) { toast(e.message, 'bad') } finally { syncing = false }
  }

  // The form.
  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let conns = $state({ github: [], git: [] })
  let repos = $state([])
  async function loadConns() {
    const [gh, gc] = await Promise.all([api.githubApps().catch(() => []), api.gitConnections().catch(() => [])])
    conns = { github: gh.filter((a) => !a.pending).map((a) => a.name), git: gc.map((c) => c.name) }
  }
  async function loadRepos() {
    repos = []
    try {
      if (ed.kind === 'github' && ed.github) repos = (await api.githubRepos(ed.github)).map((r) => `https://github.com/${r.full_name}`)
      if (ed.kind === 'git' && ed.git) repos = (await api.gitRepos(ed.git)).map((r) => r.clone_url.replace(/\.git$/, ''))
    } catch { repos = [] }
  }
  function openForm() {
    const c = g?.config
    ed = {
      kind: c?.github ? 'github' : c?.git ? 'git' : c?.url ? 'url' : 'github',
      github: c?.github ?? '', git: c?.git ?? '', repo: c?.repo ?? '', branch: c?.branch ?? 'main', path: c?.path ?? 'flotila.yaml', url: c?.url ?? '',
      mode: c?.mode ?? 'plan', role: c?.role ?? 'deployer', self_heal: !!c?.self_heal, prune: !!c?.prune, interval: c?.interval ?? '5m', paused: !!c?.paused,
      pr_comments: c?.pr_comments !== false,
    }
    tried = false; open = true
    loadConns().then(() => {
      if (ed.kind === 'github' && !ed.github) ed.github = conns.github[0] ?? ''
      if (ed.kind === 'git' && !ed.git) ed.git = conns.git[0] ?? ''
      if (!conns.github.length && !conns.git.length && !c) ed.kind = 'url'
      loadRepos()
    })
  }
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.kind === 'url') { if (!/^https?:\/\/[^\s]+$/.test(ed.url.trim())) e.url = 'An http(s) URL of the file.' }
    else {
      if (ed.kind === 'github' && !ed.github) e.conn = 'Connect a GitHub App first (Settings → Git).'
      if (ed.kind === 'git' && !ed.git) e.conn = 'Add a GitLab or Gitea connection first (Settings → Git).'
      if (!/^https:\/\/[^\s/]+\/[^\s]+\/[^\s]+$/.test(ed.repo.trim())) e.repo = 'The repository’s https URL.'
      if (!ed.branch.trim() || /[\s~^:?*[\\]/.test(ed.branch)) e.branch = 'A branch name.'
      if (!ed.path.trim() || ed.path.includes('..')) e.path = 'A file in the repository.'
    }
    if (!/^\d+(m|h)$/.test(ed.interval) || (ed.interval.endsWith('m') && +ed.interval.slice(0, -1) < 1)) e.interval = 'e.g. 5m or 1h (at least 1m).'
    return e
  })
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { mode: ed.mode, role: ed.role, self_heal: ed.mode === 'apply' && ed.self_heal, prune: ed.prune, interval: ed.interval, paused: ed.paused }
    if (ed.kind === 'url') body.url = ed.url.trim()
    else Object.assign(body, { repo: ed.repo.trim(), branch: ed.branch.trim(), path: ed.path.trim(), [ed.kind]: ed[ed.kind], pr_comments: ed.pr_comments })
    try {
      g = await api.putGitops(project, body)
      toast(ed.paused ? 'Saved; checks are paused' : 'Saved; the first check runs within a minute')
      open = false
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let delOpen = $state(false)
  async function remove() {
    try { await api.deleteGitops(project); toast('The project no longer follows the file'); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-gitops">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="branch" class="size-5" /></span>
    <div class="mr-auto max-w-2xl">
      <div class="flex items-center gap-1">
        <h2 id="h-gitops" class="text-[15px] font-semibold">GitOps</h2>
        <HelpLink key="card.gitops" />
      </div>
      <p class="text-[12.5px] text-muted">Keep this project’s flotila.yaml in git: every push is planned against the project and, in apply mode, applied with the same checks as <span class="mono">flotila apply</span>.</p>
    </div>
    {#if g && g.status !== 'off'}
      {#if can.deploy(project)}<button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={syncing || g.running} onclick={() => sync(false)}><Icon name="rotate" class="size-3.5" />{syncing || g.running ? 'Checking…' : 'Sync now'}</button>{/if}
      {#if admin}<button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={openForm}>Edit</button>{/if}
    {:else if admin}
      <button type="button" class="btn-primary" onclick={openForm}><Icon name="plus" class="size-3.5" />Follow a file</button>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  {#if g === null && !loadError}
    <Skeleton kind="lines" rows={2} class="px-5 py-4" />
  {:else if g && g.status === 'off'}
    <p class="px-5 py-4 text-[13px] text-muted">The project is changed through the UI, the API and <span class="mono">flotila apply</span>. {admin ? 'Follow a file to manage it from a repository instead.' : 'An admin can make it follow a file in a repository.'}</p>
  {:else if g}
    {@const c = g.config}
    <div class="grid gap-x-6 gap-y-3 px-5 py-4 text-[13px] sm:grid-cols-[auto_1fr]">
      <span class="text-muted">Status</span>
      <span class="flex flex-wrap items-center gap-2">
        <span class="rounded-md px-2 py-0.5 text-[12px] font-semibold {statusTone[g.status] ?? 'bg-surface-2'}">{c.paused ? 'Paused' : statusText[g.status] ?? g.status}</span>
        {#if g.commit}{@const u = commitURL(c, g.commit)}at {#if u}<a class="mono underline" href={u} target="_blank" rel="noopener">{short(g.commit)}</a>{:else}<span class="mono">{short(g.commit)}</span>{/if}{/if}
        {#if g.checked}<span class="text-faint">checked {ago(g.checked)}</span>{/if}
        {#if g.applied_at}<span class="text-faint">· applied {ago(g.applied_at)}</span>{/if}
      </span>
      <span class="text-muted">Source</span>
      <span class="mono min-w-0 truncate" title={source(c)}>{source(c)}</span>
      <span class="text-muted">Mode</span>
      <span>{c.mode === 'apply' ? 'Apply each new version' : 'Plan only (report drift)'} · as {c.role}{c.self_heal ? ' · self-heal' : ''}{c.prune ? ' · prune' : ''} · every {c.interval}{c.url ? '' : ' and on push'}{plansPRs(c) ? ' · plans pull requests' : ''}</span>
    </div>
    {#if g.error}<p role="alert" class="mx-5 mb-3 rounded-lg bg-bad/10 px-3 py-2 text-[12.5px] text-bad">{g.error}</p>{/if}
    {#if changes.length && g.status !== 'synced'}
      <div class="border-t border-line px-5 py-3">
        <div class="flex flex-wrap items-center gap-2">
          <h3 class="mr-auto text-[13px] font-semibold">{g.status === 'drift' ? `${changes.length} ${changes.length === 1 ? 'change' : 'changes'} between the file and the project` : 'The last apply'}</h3>
          {#if admin && g.status === 'drift' && c.mode === 'apply'}<button type="button" class="btn-primary h-8 text-[12.5px]" disabled={syncing} onclick={() => sync(true)}>Apply the file</button>{/if}
        </div>
        <ul class="mt-2 space-y-1 text-[12.5px]">
          {#each changes as ch, i (i)}
            <li class="flex flex-wrap items-center gap-2">
              <span class="chip !text-[10.5px] {ch.action === 'delete' ? 'text-bad' : ch.action === 'create' ? 'text-ok' : ''}">{ch.action}</span>
              <span class="text-faint">{ch.kind}</span><span class="mono">{ch.id}</span>
              {#if ch.fields?.length}<span class="text-faint">{ch.fields.join(', ')}</span>{/if}
              {#if ch.error}<span class="text-bad">{ch.error}</span>{:else if ch.approval}<span class="text-info">waits for approval</span>{:else if ch.done}<Icon name="check" class="size-3.5 text-ok" />{/if}
            </li>
          {/each}
        </ul>
        {#each g.plan?.notes ?? [] as n}<p class="mt-1 text-[12px] text-faint">{n}</p>{/each}
      </div>
    {/if}
    {#if plansPRs(c)}
      <div class="border-t border-line px-5 py-3">
        <h3 class="text-[13px] font-semibold">Pull requests</h3>
        {#if g.pull_requests?.length}
          <ul class="mt-2 space-y-1.5 text-[12.5px]">
            {#each g.pull_requests as p (p.number)}
              {@const r = prResult[p.result] ?? { text: p.result, icon: 'list', tone: '' }}
              <li class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                {#if p.url}<a class="mono font-medium underline" href={p.url} target="_blank" rel="noopener">#{p.number}</a>{:else}<span class="mono font-medium">#{p.number}</span>{/if}
                {#if p.branch}<span class="mono max-w-40 truncate text-faint" title={p.branch}>{p.branch}</span>{/if}
                <span class="mono text-faint">{short(p.commit)}</span>
                <span class="inline-flex items-center gap-1 font-medium {r.tone}"><Icon name={r.icon} class="size-3.5" />{r.text}</span>
                {#if prSummary(p)}<span class="min-w-0 max-w-full truncate {p.result === 'failed' ? 'text-bad' : 'text-muted'}" title={prSummary(p)}>{prSummary(p)}</span>{/if}
                <span class="ml-auto text-faint" title={exact(p.time)}>{ago(p.time)}</span>
                {#if p.report}<span class="flex w-full items-start gap-1 text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span class="min-w-0 truncate" title={p.report}>Not reported to the request: {p.report}</span></span>{/if}
              </li>
            {/each}
          </ul>
        {:else}
          <p class="mt-1 text-[12.5px] text-muted">Pull requests to <span class="mono">{c.branch}</span> that change <span class="mono">{c.path}</span> get the plan as a comment, updated on every push, and a commit status <span class="mono">flotila/plan/{project}</span>. None is open now.</p>
        {/if}
      </div>
    {/if}
    {#if g.runs.length}
      <div class="border-t border-line px-5 py-3">
        <h3 class="text-[13px] font-semibold">Recent runs</h3>
        <ul class="mt-2 space-y-1 text-[12.5px]">
          {#each g.runs.slice(0, 6) as r (r.time)}
            <li class="flex flex-wrap gap-x-2"><span class="w-28 text-faint">{ago(r.time)}</span><span class="w-16 font-medium {resultTone[r.result] ?? ''}">{r.result}</span>
              <span class="text-muted">{r.error ? r.error : `${r.changes} ${r.changes === 1 ? 'change' : 'changes'}`}{r.commit ? ` · ${short(r.commit)}` : ''} · {r.by}</span></li>
          {/each}
        </ul>
      </div>
    {/if}
  {/if}
</section>

<Modal bind:open title={g?.config ? 'GitOps' : 'Follow a file in git'} wide>
  {#if ed}
    <form onsubmit={save} novalidate class="space-y-4">
      <Choice bind:value={ed.kind} label="Where the file is" options={[
        { value: 'github', title: 'GitHub', sub: 'A repository of a GitHub App connection; pushes sync at once.', icon: 'branch' },
        { value: 'git', title: 'GitLab or Gitea', sub: 'A repository of a git connection; flotila adds its webhook.', icon: 'branch' },
        { value: 'url', title: 'A URL', sub: 'Any http(s) URL of the file, read every interval.', icon: 'globe' },
      ]} />
      {#if ed.kind === 'url'}
        <Field label="URL" id="go-url" error={tried ? errs.url : ''} hint="e.g. https://raw.githubusercontent.com/acme/infra/main/flotila.yaml">
          <input id="go-url" class="input mono" bind:value={ed.url} placeholder="https://…/flotila.yaml" />
        </Field>
      {:else}
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Connection" id="go-conn" error={tried ? errs.conn : ''}>
            <select id="go-conn" class="input" bind:value={ed[ed.kind]} onchange={loadRepos}>
              {#each conns[ed.kind] as n}<option value={n}>{n}</option>{:else}<option value="">none yet</option>{/each}
            </select>
          </Field>
          <Field label="Repository" id="go-repo" error={tried ? errs.repo : ''} hint={repos.length ? 'Pick one or type its URL.' : 'Its https URL.'}>
            <input id="go-repo" class="input mono" list="go-repos" bind:value={ed.repo} placeholder="https://github.com/acme/infra" />
            <datalist id="go-repos">{#each repos as r}<option value={r}></option>{/each}</datalist>
          </Field>
          <Field label="Branch" id="go-branch" error={tried ? errs.branch : ''}>
            <input id="go-branch" class="input mono" bind:value={ed.branch} />
          </Field>
          <Field label="File" id="go-path" error={tried ? errs.path : ''} hint="From the repository’s root.">
            <input id="go-path" class="input mono" bind:value={ed.path} />
          </Field>
        </div>
      {/if}
      <Choice bind:value={ed.mode} label="Mode" options={[
        { value: 'plan', title: 'Plan only', sub: 'Show what differs and notify; change nothing.', icon: 'eye' },
        { value: 'apply', title: 'Apply', sub: 'Apply each new version of the file.', icon: 'rocket' },
      ]} />
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Apply as" id="go-role" hint="A deployer’s changes wait in protected environments and freezes; project settings need admin.">
          <select id="go-role" class="input" bind:value={ed.role}><option value="deployer">deployer</option><option value="admin">admin</option></select>
        </Field>
        <Field label="Check every" id="go-int" error={tried ? errs.interval : ''} hint="Besides pushes.">
          <input id="go-int" class="input mono" bind:value={ed.interval} />
        </Field>
      </div>
      <div class="space-y-3">
        {#if ed.mode === 'apply'}
          <label class="flex items-start gap-3"><Toggle bind:checked={ed.self_heal} id="go-heal" label="Self-heal" /><span class="text-[13px]"><span class="font-medium">Self-heal</span><span class="block text-muted">Also apply the file when the project drifted from it without a new version (a change made in the UI is undone).</span></span></label>
        {/if}
        {#if ed.kind !== 'url'}
          <label class="flex items-start gap-3"><Toggle bind:checked={ed.pr_comments} id="go-prs" label="Plan pull requests" /><span class="text-[13px]"><span class="font-medium">Plan pull requests</span><span class="block text-muted">Pull requests to the branch that change the file get its plan as a comment and a commit status. Requests from forks are skipped.</span></span></label>
        {/if}
        <label class="flex items-start gap-3"><Toggle bind:checked={ed.prune} id="go-prune" label="Prune" /><span class="text-[13px]"><span class="font-medium">Prune</span><span class="block text-muted">Delete apps, databases and env groups the file does not name, in the environments it names.</span></span></label>
        <label class="flex items-start gap-3"><Toggle bind:checked={ed.paused} id="go-paused" label="Paused" /><span class="text-[13px]"><span class="font-medium">Paused</span><span class="block text-muted">Stop checking for now.</span></span></label>
      </div>
      <div class="flex flex-wrap items-center gap-2 border-t border-line pt-4">
        {#if g?.config}<button type="button" class="btn-danger mr-auto" onclick={() => { open = false; delOpen = true }}>Stop following</button>{/if}
        <button type="button" class="btn-ghost ml-auto" onclick={() => (open = false)}>Cancel</button>
        <button type="submit" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
      </div>
    </form>
  {/if}
</Modal>

<Modal bind:open={delOpen} title="Stop following the file?">
  <p class="text-[13.5px] text-muted">The project keeps everything applied so far; changes go through the UI and the API again.</p>
  <div class="mt-4 flex justify-end gap-2">
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Stop following</button>
  </div>
</Modal>
