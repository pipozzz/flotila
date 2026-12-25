<script>
  import { plural } from '../lib/plural.js'
  // Backup repositories (admin, Components page): the periodic restic
  // check of each repository (settings, Check now, recent runs) and key
  // rotation (progress, the new password shown once).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago, took } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let repos = $state(null)
  let error = $state('')
  const load = () => api.backupRepos().then((r) => { repos = r; error = '' }).catch((e) => (error = e))
  const busyRepo = (r) => r.check.running || (r.rotation && !['done', 'failed'].includes(r.rotation.status))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && repos?.some(busyRepo) && load(), 3000)
    return () => clearInterval(t)
  })

  const title = { primary: 'Cluster repository', copy: 'Second repository' }
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')
  function until(t) {
    const s = (new Date(t) - Date.now()) / 1000
    if (!t || isNaN(s)) return ''
    if (s < 3600) return `in ${Math.max(1, Math.round(s / 60))} min`
    if (s < 86400) return `in ${Math.round(s / 3600)} h`
    return `in ${Math.round(s / 86400)} days`
  }
  function scheduleText(s) {
    const m = s.match(/^(\d+) (\d+) \* \* (\d)$/)
    const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
    if (m && days[+m[3]]) return `Weekly, ${days[+m[3]]} ${m[2].padStart(2, '0')}:${m[1].padStart(2, '0')} UTC`
    const d = s.match(/^(\d+) (\d+) \* \* \*$/)
    if (d) return `Daily, ${d[2].padStart(2, '0')}:${d[1].padStart(2, '0')} UTC`
    return s
  }
  // The state of a repository's checks: [tone, icon, word].
  function checkState(r) {
    if (!r.check.enabled) return ['text-faint bg-surface-2', 'pause', 'Checks off']
    if (r.check.running) return ['text-info bg-info/10', 'rotate', 'Checking']
    const last = r.check.runs[0]
    if (!last) return ['text-faint bg-surface-2', 'clock', 'Not checked yet']
    return last.status === 'succeeded' ? ['text-ok bg-ok/10', 'check', 'Healthy'] : ['text-bad bg-bad/10', 'alert', 'Check failed']
  }
  const steps = [
    ['adding', 'Add the new key'], ['storing', 'Store the new password'], ['draining', 'Wait for running jobs'], ['removing', 'Remove the old key'],
  ]
  const stepIndex = (s) => steps.findIndex(([k]) => k === s)

  let history = $state({})
  let checking = $state('')
  async function checkNow(r) {
    checking = r.id
    try { await api.runRepoCheck(r.id); toast(`Check of the ${title[r.id].toLowerCase()} started`); await load() } catch (e) { toast(e.message, 'bad') } finally { checking = '' }
  }

  // Settings
  let setOpen = $state(false)
  let ed = $state(null)
  let saving = $state(false)
  let setErr = $state('')
  const edErrs = $derived(!ed ? {} : {
    ...(ed.schedule.trim() && ed.schedule.trim().split(/\s+/).length !== 5 && !ed.schedule.trim().startsWith('@') ? { schedule: 'A cron expression: minute hour day month weekday (UTC).' } : {}),
    ...(ed.percent === '' || ed.percent === null || !(Number(ed.percent) >= 0 && Number(ed.percent) <= 100) || !Number.isInteger(Number(ed.percent)) ? { percent: 'A whole number from 0 to 100.' } : {}),
  })
  function openSettings(r) {
    ed = { repo: r.id, enabled: r.check.enabled, schedule: r.check.schedule, percent: r.check.read_data_percent }
    setErr = ''; setOpen = true
  }
  async function saveSettings(e) {
    e?.preventDefault()
    if (Object.keys(edErrs).length) return
    saving = true; setErr = ''
    try {
      const v = await api.putRepoCheck(ed.repo, { enabled: ed.enabled, schedule: ed.schedule.trim(), read_data_percent: Number(ed.percent) })
      repos = repos.map((x) => (x.id === v.id ? v : x))
      toast('Check settings saved'); setOpen = false
    } catch (e) { setErr = e.message } finally { saving = false }
  }

  // Key rotation
  let rotOpen = $state(false)
  let rot = $state(null) // {repo, own, password, retry}
  let rotating = $state(false)
  let rotErr = $state('')
  let newPassword = $state('')
  let stored = $state(false)
  const rotPwErr = $derived(rot?.own && rot.password.length < 16 ? 'At least 16 characters.' : '')
  function openRotate(r) {
    rot = { repo: r.id, own: false, password: '', retry: !!r.rotation?.retry }
    rotErr = ''; newPassword = ''; stored = false; rotOpen = true
  }
  async function rotate(e) {
    e?.preventDefault()
    if (rotPwErr) return
    rotating = true; rotErr = ''
    try {
      const res = await api.rotateRepoKey(rot.repo, rot.own && !rot.retry ? rot.password : '')
      newPassword = res.password
      await load()
    } catch (e) { rotErr = e.message } finally { rotating = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="br-title">
  <h2 id="br-title" class="text-[15px] font-semibold">Backup repositories</h2>
  <p class="mt-1 max-w-3xl text-[12.5px] text-muted">Each repository is checked on a schedule: <code class="mono">restic check</code> verifies its structure and reads a share of the data, so damage shows up before a restore needs it. A failed check raises the <code class="mono">backup_check_failed</code> alert. <a class="text-accent hover:underline" href="https://flotila.dev/guide/database-backups#repository-checks-and-key-rotation" target="_blank" rel="noreferrer">How checks and key rotation work</a></p>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if !repos && !error}
    <div class="mt-4 grid gap-3 lg:grid-cols-2" aria-busy="true">{#each [1, 2] as i (i)}<div class="h-40 animate-pulse rounded-xl bg-surface-2"></div>{/each}</div>
  {:else if repos}
    <div class="mt-4 grid gap-3 lg:grid-cols-2">
      {#each repos as r (r.id)}
        {@const [tone, icon, word] = checkState(r)}
        {@const last = r.check.runs[0]}
        {@const k = r.rotation}
        {@const active = k && !['done', 'failed'].includes(k.status)}
        <article class="min-w-0 rounded-xl border border-line p-4" aria-labelledby="br-{r.id}">
          <div class="flex flex-wrap items-center gap-2">
            <h3 id="br-{r.id}" class="text-[14px] font-semibold">{title[r.id]}</h3>
            <span class="text-[11.5px] text-faint mono">{r.id}</span>
            {#if r.configured}<span class="ml-auto inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11.5px] font-semibold {tone}"><Icon name={icon} class="size-3" />{word}</span>{/if}
          </div>
          {#if !r.configured}
            <p class="mt-2 text-[12.5px] text-faint">
              {#if r.id === 'copy'}Not set up. <a class="text-accent hover:underline" href={href.system()}>Set up a second repository on the System page</a> to check it here.
              {:else}No backup repository: <code class="mono">install.sh</code> sets it (<code class="mono">RESTIC_REPOSITORY</code>, <code class="mono">RESTIC_PASSWORD</code> in <code class="mono">nomad/jobs</code>).{/if}
            </p>
          {:else}
            <p class="mono mt-1 truncate text-[12px] text-muted" title={r.repository}>{r.repository}</p>
            <dl class="mt-3 grid grid-cols-[6.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-[12.5px]">
              <dt class="text-muted">Check</dt>
              <dd>{#if r.check.enabled}<span title={r.check.schedule}>{scheduleText(r.check.schedule)}</span> · reads {r.check.read_data_percent ? `${r.check.read_data_percent}% of the data` : 'the structure only'}{#if r.check.next}<span class="text-faint" title={exact(r.check.next)}> · next {until(r.check.next)}</span>{/if}{:else}<span class="text-faint">Off: the repository is not checked</span>{/if}</dd>
              <dt class="text-muted">Last check</dt>
              <dd>
                {#if last}
                  <span class="inline-flex items-center gap-1 {last.status === 'succeeded' ? 'text-ok' : 'text-bad'}"><Icon name={last.status === 'succeeded' ? 'check' : 'alert'} class="size-3" />{last.status === 'succeeded' ? 'Passed' : 'Failed'}</span>
                  <span title={exact(last.finished)}>{ago(last.finished)}</span><span class="text-faint"> · took {took(last.started, last.finished)} · {last.read_data_percent}%</span>
                {:else}<span class="text-faint">None yet{r.check.enabled ? ': the first runs on the schedule, or now with Check now' : ''}</span>{/if}
              </dd>
              {#if last?.error}
                <dt class="sr-only">Error</dt>
                <dd class="col-span-2"><pre class="mono max-h-32 overflow-auto whitespace-pre-wrap rounded-lg bg-bad/5 p-2 text-[11.5px] text-bad">{last.error}</pre></dd>
              {/if}
              <dt class="text-muted">Key</dt>
              <dd>
                {#if active}
                  <span class="inline-flex items-center gap-1 text-info"><Icon name="rotate" class="size-3" />Rotating: step {stepIndex(k.status) + 1} of 4</span>
                {:else if k?.status === 'failed'}
                  <span class="inline-flex items-center gap-1 text-bad"><Icon name="alert" class="size-3" />Rotation failed</span> <span class="text-faint" title={exact(k.finished)}>{ago(k.finished)}</span>
                {:else if k?.status === 'done'}
                  Rotated <span title={exact(k.finished)}>{ago(k.finished)}</span>{#if k.by}<span class="text-faint"> by {k.by}</span>{/if}<span class="text-faint"> · key <span class="mono">{k.new_key}</span></span>
                {:else}<span class="text-faint">Not rotated through flotila</span>{/if}
              </dd>
            </dl>
            {#if active}
              <ol class="mt-3 grid gap-1 rounded-lg bg-surface-2 p-3 text-[12px]" aria-label="Rotation steps">
                {#each steps as [s, label], i (s)}
                  {@const at = stepIndex(k.status)}
                  <li class="flex items-center gap-2 {i < at ? 'text-ok' : i === at ? 'font-medium text-ink' : 'text-faint'}">
                    <Icon name={i < at ? 'check' : i === at ? 'rotate' : 'clock'} class="size-3 {i === at ? 'animate-spin' : ''}" />{label}{i < at ? ' (done)' : i === at ? ' (now)' : ''}
                  </li>
                {/each}
                {#if k.status === 'draining' && k.waiting?.length}<li class="mt-1 text-faint">Waiting for {plural(k.waiting.length, 'job')} started with the old password: <span class="mono" title={k.waiting.join('\n')}>{k.waiting[0]}{k.waiting.length > 1 ? ` +${k.waiting.length - 1}` : ''}</span></li>{/if}
                {#if k.error}<li class="mt-1 text-bad">{k.error} <span class="text-faint">(retried{k.attempts ? `, ${k.attempts} failed` : ''})</span></li>{/if}
              </ol>
            {:else if k?.status === 'failed' && k.error}
              <p class="mt-2 rounded-lg bg-bad/5 p-2 text-[12px] text-bad">{k.error}{#if k.retry}<span class="text-muted"> Nothing else changed: the stored password is still the old one.</span>{/if}</p>
            {/if}
            <div class="mt-3 flex flex-wrap items-center gap-2">
              <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={!r.check.enabled || r.check.running || checking === r.id} title={!r.check.enabled ? 'Checks are off: turn them on in Settings' : r.check.running ? 'A check is running' : ''} onclick={() => checkNow(r)}><Icon name="play" class="size-3.5" />{r.check.running ? 'Checking…' : 'Check now'}</button>
              <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" onclick={() => openSettings(r)}><Icon name="settings" class="size-3.5" />Settings</button>
              <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" disabled={active} title={active ? 'A rotation is in progress' : ''} onclick={() => openRotate(r)}><Icon name="key" class="size-3.5" />{k?.retry ? 'Retry rotation' : 'Rotate key'}</button>
              {#if r.check.runs.length}
                <button type="button" class="btn-ghost ml-auto h-8 px-2.5 text-[12.5px]" aria-expanded={!!history[r.id]} onclick={() => (history[r.id] = !history[r.id])}><Icon name="list" class="size-3.5" />{history[r.id] ? 'Hide history' : `History (${r.check.runs.length})`}</button>
              {/if}
            </div>
            {#if history[r.id]}
              <ul class="mt-2 divide-y divide-line rounded-lg border border-line text-[12px]">
                {#each r.check.runs as run (run.job)}
                  <li class="flex flex-wrap items-center gap-x-3 gap-y-0.5 px-3 py-1.5">
                    <span class="inline-flex w-16 items-center gap-1 {run.status === 'succeeded' ? 'text-ok' : 'text-bad'}"><Icon name={run.status === 'succeeded' ? 'check' : 'alert'} class="size-3" />{run.status === 'succeeded' ? 'Passed' : 'Failed'}</span>
                    <span title={exact(run.finished)}>{ago(run.finished)}</span>
                    <span class="text-faint">{took(run.started, run.finished)} · {run.read_data_percent}%</span>
                    {#if run.error}<span class="mono min-w-0 flex-1 truncate text-bad" title={run.error}>{run.error.trim().split('\n').at(-1)}</span>{/if}
                  </li>
                {/each}
              </ul>
            {/if}
          {/if}
        </article>
      {/each}
    </div>
  {/if}
</section>

<Modal bind:open={setOpen} title="Check settings: {title[ed?.repo] ?? ''}">
  {#snippet children()}
    {#if ed}
      <form id="br-set" class="grid gap-4" onsubmit={saveSettings}>
        <div class="flex items-center gap-3 text-[13px] text-ink"><Toggle id="br-on" bind:checked={ed.enabled} label="Check this repository" /><label for="br-on">Check this repository</label></div>
        <Field label="Schedule" id="br-sched" error={edErrs.schedule} hint="Cron in UTC, at most hourly. Empty: weekly, Sunday 04:00 (0 4 * * 0).">
          <!-- svelte-ignore a11y_autofocus -->
          <input id="br-sched" class="input mono" bind:value={ed.schedule} placeholder="0 4 * * 0" autocomplete="off" disabled={!ed.enabled} autofocus />
        </Field>
        <Field label="Data read per check (%)" id="br-pct" error={edErrs.percent} hint="A different share of the pack files each run is downloaded and decrypted (5 by default). 0 checks the structure only; 100 reads everything, which downloads the whole repository.">
          <input id="br-pct" class="input w-28" type="number" min="0" max="100" step="1" bind:value={ed.percent} disabled={!ed.enabled} />
        </Field>
        {#if setErr}<p role="alert" class="text-[12.5px] text-bad">{setErr}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (setOpen = false)}>Cancel</button>
    <button type="submit" form="br-set" class="btn-primary" disabled={saving || Object.keys(edErrs).length > 0}>{saving ? 'Saving…' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={rotOpen} wide title={newPassword ? 'Store the new password' : `${rot?.retry ? 'Retry the key rotation' : 'Rotate the key'}: ${title[rot?.repo] ?? ''}`}>
  {#snippet children()}
    {#if newPassword}
      <p>The rotation has started. This is the repository's new password; it is <strong class="text-ink">not shown again</strong>.</p>
      <div class="mt-3 flex items-center gap-1 rounded-lg border border-line bg-surface-2 py-1 pl-3 pr-1">
        <code class="mono min-w-0 flex-1 break-all text-[12.5px] text-ink">{newPassword}</code><Copy text={newPassword} label="Copy the password" />
      </div>
      <p class="mt-3 text-[12.5px]">Keep it with the cluster's recovery secrets{rot?.repo === 'primary' ? ', and update RESTIC_PASSWORD in /etc/flotila/backup.env on the nodes: bootstrap.sh --restore reads it, and running bootstrap.sh again with the old one would write it back' : ''}. The old key is removed once running backup jobs have moved to the new password.</p>
      <label class="mt-3 flex items-center gap-2 text-[13px] text-ink"><input type="checkbox" bind:checked={stored} />I have stored the new password</label>
    {:else if rot}
      <form id="br-rot" class="grid gap-3" onsubmit={rotate}>
        {#if rot.retry}
          <p>The last rotation failed while adding the new key; the stored password is still the old one. Retrying uses the same new password, which is shown again.</p>
        {:else}
          <p>A new key is added to <span class="text-ink">{title[rot.repo]}</span>, the new password is stored where the backup jobs read it, and the old password's key is removed when running jobs have moved over. No data is re-encrypted; other keys of the repository stay.</p>
          <p class="text-[12.5px]">Backups keep working throughout. The new password is shown once, after you start.</p>
          <label class="flex items-center gap-2 text-[13px] text-ink"><input type="checkbox" bind:checked={rot.own} />Use my own password instead of a generated one</label>
          {#if rot.own}
            <Field label="New password" id="br-pw" error={rotPwErr} hint="16 to 256 characters on one line.">
              <!-- svelte-ignore a11y_autofocus -->
              <input id="br-pw" class="input mono" type="password" bind:value={rot.password} autocomplete="new-password" autofocus />
            </Field>
          {/if}
        {/if}
        {#if rotErr}<p role="alert" class="text-[12.5px] text-bad">{rotErr}</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if newPassword}
      <button type="button" class="btn-primary" disabled={!stored} title={stored ? '' : 'Confirm that you stored it first'} onclick={() => (rotOpen = false)}>Done</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (rotOpen = false)}>Cancel</button>
      <button type="submit" form="br-rot" class="btn-primary" disabled={rotating || !!rotPwErr}>{rotating ? 'Starting…' : rot?.retry ? 'Retry' : 'Rotate key'}</button>
    {/if}
  {/snippet}
</Modal>
