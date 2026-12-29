<script>
  // Guardrail policies: rules every app and database save must pass. Used
  // twice: a project's own (envs = its environments, project = its name:
  // also lists what breaks them now) and the global list on the System
  // page (envs = null: any environment name, typed in; a global policy may
  // also name the projects it covers).
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { splitLicenses, licenseErrors, canonID } from '../lib/licenses.js'

  let { list = [], envs = null, project = '', save, title = 'Policies', intro = '' } = $props() // save(policies, message)

  let open = $state(false)
  let editing = $state(-1)
  let f = $state(blank())
  let tried = $state(false)
  let busy = $state(false)
  let findings = $state(null)

  function blank() {
    return { name: '', mode: 'deny', envs: [], envText: '', registries: '', no_latest: false, digest: false, min_instances: '', verify: false, max_cpu: '', max_memory_mb: '', max_memory_max_mb: '', backups: false, replicas: false, capacity: false, secret_scan: '', lic_allow: '', lic_deny: '', lic_missing: 'warn', node_pools: '', sizes: '', projects: '', c_non_root: false, c_read_only: false, c_no_new_privileges: false, c_cap_drop_all: false }
  }

  // Node pools for the picker under the field (GET /api/pools).
  let pools = $state([])
  let poolsLoaded = false
  $effect(() => {
    if (!open || poolsLoaded) return
    poolsLoaded = true
    api.pools().then((x) => (pools = x ?? [])).catch(() => {})
  })
  const split = (v) => v.split(/[\s,]+/).filter(Boolean)
  const poolPat = (x) => x.length <= 128 && /^[a-zA-Z0-9_*?-]*$/.test(x.replaceAll('{project}', ''))
  function addPool(n) {
    const cur = split(f.node_pools)
    f.node_pools = (cur.includes(n) ? cur.filter((x) => x !== n) : [...cur, n]).join(', ')
  }

  async function loadFindings() {
    if (!project) return
    try { findings = await api.policyViolations(project) } catch { findings = null }
  }
  $effect(() => { list; loadFindings() })

  const num = (v) => (v === '' || v == null ? 0 : Number(v))
  const err = $derived.by(() => {
    const e = {}
    if (!/^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/.test(f.name)) e.name = 'Lowercase letters, digits and dashes, at most 40.'
    else if (list.some((p, i) => p.name === f.name && i !== editing)) e.name = 'Another policy has this name.'
    for (const k of ['min_instances', 'max_cpu', 'max_memory_mb', 'max_memory_max_mb']) if (!(Number.isInteger(num(f[k])) && num(f[k]) >= 0)) e[k] = 'A whole number.'
    const la = splitLicenses(f.lic_allow), ld = splitLicenses(f.lic_deny)
    if (licenseErrors(la)) e.lic_allow = licenseErrors(la)
    if (licenseErrors(ld)) e.lic_deny = licenseErrors(ld)
    const both = la.find((x) => ld.some((y) => canonID(y) === canonID(x)))
    if (both && !e.lic_deny) e.lic_deny = `${both} is also allowed.`
    const bad = split(f.node_pools).find((x) => !poolPat(x))
    if (bad) e.node_pools = `${bad}: a pool name or glob of letters, digits, -, _, * and ?, or {project}.`
    const badSize = split(f.sizes).find((x) => !/^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$/i.test(x))
    if (badSize) e.sizes = `${badSize}: a size preset's name.`
    const badp = split(f.projects).find((x) => !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(x.replace(/^!/, '')))
    if (badp) e.projects = `${badp}: a project name, or !name to leave it out.`
    const lic = la.length || ld.length || f.lic_missing === 'deny'
    const any = f.registries.trim() || f.no_latest || f.digest || num(f.min_instances) || f.verify || num(f.max_cpu) || num(f.max_memory_mb) || num(f.max_memory_max_mb) || f.backups || f.replicas || f.capacity || f.secret_scan || lic || split(f.node_pools).length || split(f.sizes).length || CONTAINER.some(([k]) => f['c_' + k])
    if (!any) e.rules = 'Pick at least one rule.'
    return e
  })

  // CONTAINER: the container hardening rules (key, title, explanation, phrase).
  const CONTAINER = [
    ['non_root', 'Not as root', 'container.user set, or the image\'s user is not root (read from its registry; an unreadable image only warns)', 'not as root'],
    ['read_only', 'Read-only root filesystem', 'container.read_only', 'read-only root'],
    ['no_new_privileges', 'No new privileges', 'container.no_new_privileges', 'no new privileges'],
    ['cap_drop_all', 'All capabilities dropped', 'container.cap_drop: ALL', 'capabilities dropped'],
  ]

  function toPolicy() {
    const p = { name: f.name }
    const es = envs ? f.envs : f.envText.split(/[\s,]+/).filter(Boolean)
    if (es.length) p.environments = es
    if (f.mode === 'warn') p.mode = 'warn'
    const regs = f.registries.split(/[\s,]+/).filter(Boolean)
    if (regs.length) p.registries = regs
    for (const k of ['no_latest', 'digest', 'verify', 'backups', 'replicas', 'capacity']) if (f[k]) p[k] = true
    if (f.secret_scan) p.secret_scan = f.secret_scan
    for (const k of ['min_instances', 'max_cpu', 'max_memory_mb', 'max_memory_max_mb']) if (num(f[k])) p[k] = num(f[k])
    const np = split(f.node_pools)
    if (np.length) p.node_pools = np
    const sz = split(f.sizes).map((x) => x.toLowerCase())
    if (sz.length) p.sizes = sz
    const ct = CONTAINER.filter(([k]) => f['c_' + k])
    if (ct.length) p.container = Object.fromEntries(ct.map(([k]) => [k, true]))
    const pr = envs ? [] : split(f.projects)
    if (pr.length) p.projects = pr
    const la = splitLicenses(f.lic_allow), ld = splitLicenses(f.lic_deny)
    if (la.length || ld.length || f.lic_missing === 'deny') {
      p.licenses = {}
      if (la.length) p.licenses.allow = la
      if (ld.length) p.licenses.deny = ld
      if (f.lic_missing !== 'warn') p.licenses.missing = f.lic_missing
    }
    return p
  }

  function edit(i) {
    const p = list[i]
    f = { ...blank(), ...p, mode: p.mode || 'deny', envs: [...(p.environments ?? [])], envText: (p.environments ?? []).join(', '), registries: (p.registries ?? []).join(', '),
      min_instances: p.min_instances || '', max_cpu: p.max_cpu || '', max_memory_mb: p.max_memory_mb || '', max_memory_max_mb: p.max_memory_max_mb || '',
      lic_allow: (p.licenses?.allow ?? []).join(', '), lic_deny: (p.licenses?.deny ?? []).join(', '), lic_missing: p.licenses?.missing || 'warn',
      node_pools: (p.node_pools ?? []).join(', '), sizes: (p.sizes ?? []).join(', '), projects: (p.projects ?? []).join(', '),
      ...Object.fromEntries(CONTAINER.map(([k]) => ['c_' + k, !!p.container?.[k]])) }
    editing = i
    open = true
    tried = false
  }

  function close() { open = false; editing = -1; f = blank(); tried = false }

  async function submit(e) {
    e.preventDefault()
    tried = true
    if (Object.keys(err).length) return
    const next = [...list]
    if (editing >= 0) next[editing] = toPolicy()
    else next.push(toPolicy())
    busy = true
    try { await save(next, editing >= 0 ? 'Policy saved' : 'Policy added'); close() } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  async function remove(i) {
    busy = true
    try { await save(list.filter((_, j) => j !== i), 'Policy removed') } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }

  // rules: the policy's rules as short phrases.
  function rules(p) {
    const r = []
    if (p.registries?.length) r.push(`images from ${p.registries.join(', ')}`)
    if (p.no_latest) r.push('a tag, not latest')
    if (p.digest) r.push('pinned by digest')
    if (p.min_instances) r.push(`at least ${p.min_instances} instances`)
    if (p.verify) r.push('verified deploys')
    if (p.max_cpu) r.push(`at most ${p.max_cpu} MHz`)
    if (p.max_memory_mb) r.push(`at most ${p.max_memory_mb} MB`)
    if (p.max_memory_max_mb) r.push(`limit at most ${p.max_memory_max_mb} MB`)
    if (p.backups) r.push('backups')
    if (p.replicas) r.push('database replicas')
    if (p.capacity) r.push('fits the cluster')
    if (p.secret_scan) r.push(`secret scan ${p.secret_scan}`)
    if (p.node_pools?.length) r.push(`node pools ${p.node_pools.join(', ')}`)
    if (p.sizes?.length) r.push(`sizes ${p.sizes.join(', ').toUpperCase()}`)
    if (p.licenses?.allow?.length) r.push(`licenses only ${p.licenses.allow.length > 4 ? `${p.licenses.allow.slice(0, 4).join(', ')} +${p.licenses.allow.length - 4}` : p.licenses.allow.join(', ')}`)
    if (p.licenses?.deny?.length) r.push(`no ${p.licenses.deny.length > 4 ? `${p.licenses.deny.slice(0, 4).join(', ')} +${p.licenses.deny.length - 4}` : p.licenses.deny.join(', ')}`)
    if (p.licenses?.missing === 'deny') r.push('an SBOM')
    for (const [k, , , short] of CONTAINER) if (p.container?.[k]) r.push(short)
    return r.join(' · ')
  }

  const toggleEnv = (e) => (f.envs = f.envs.includes(e) ? f.envs.filter((x) => x !== e) : [...f.envs, e])
  const link = (x) => (x.kind === 'app' ? href.app(x.id) : href.db(x.id))
</script>

<section class="card mt-6 p-5" aria-labelledby="h-pol-{project || 'global'}">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="shield" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div>
        <h2 id="h-pol-{project || 'global'}" class="inline text-[15px] font-semibold">{title}</h2>
        <HelpLink class="ml-1" key="card.policies" />
      </div>
      <p class="mt-0.5 text-[13px] text-muted">{intro}</p>
    </div>
    {#if !open}<button type="button" class="btn-outline h-8 shrink-0" onclick={() => (open = true)}><Icon name="plus" class="size-3.5" />Add policy</button>{/if}
  </div>

  {#if list.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as p, i (p.name)}
        <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          <span class="rounded-md px-1.5 py-0.5 text-[11px] font-medium {p.mode === 'warn' ? 'bg-warn/10 text-warn' : 'bg-bad/10 text-bad'}">{p.mode === 'warn' ? 'warn' : 'deny'}</span>
          <div class="min-w-0 flex-1">
            <p class="mono text-[13.5px] font-medium">{p.name}</p>
            <p class="text-[12.5px] text-muted">
              {#if p.projects?.length}{#each p.projects as e, k (e)}{k ? ', ' : ''}<span class="mono">{e}</span>{/each} · {/if}{#if p.environments?.length}{#each p.environments as e, k (e)}{k ? ', ' : ''}<span class="mono">{e}</span>{/each}{:else}all environments{/if} · {rules(p)}
            </p>
          </div>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={busy} onclick={() => edit(i)} aria-label="Edit the policy {p.name}">Edit</button>
          <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={busy} onclick={() => remove(i)} aria-label="Remove the policy {p.name}"><Icon name="x" class="size-3.5" />Remove</button>
        </li>
      {/each}
    </ul>
  {:else if !open}
    <p class="mt-4 text-[13px] text-muted">No policies here.</p>
  {/if}

  {#if findings && findings.policies > 0}
    {#if findings.findings.length}
      <div class="mt-4 rounded-lg border border-line">
        <p class="border-b border-line px-4 py-2 text-[12.5px] font-medium">Breaking the policies now ({findings.findings.length}) <span class="font-normal text-muted">· the next save of each is refused (deny) or warned about</span></p>
        <ul class="divide-y divide-line">
          {#each findings.findings as x (x.kind + x.id)}
            <li class="px-4 py-2 text-[13px]">
              <a class="mono font-medium text-accent hover:underline" href={link(x)}>{x.id}</a> <span class="text-faint">{x.kind}</span>
              {#each x.deny ?? [] as m, k (k)}<p class="text-[12.5px] text-bad">{m}</p>{/each}
              {#each x.warn ?? [] as m, k (k)}<p class="text-[12.5px] text-warn">{m}</p>{/each}
            </li>
          {/each}
        </ul>
      </div>
    {:else}
      <p class="mt-3 flex items-center gap-1.5 text-[12.5px] text-ok"><Icon name="check" class="size-3.5" />Every app and database here follows the policies ({findings.policies}, global ones included).</p>
    {/if}
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={submit} novalidate>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Name" id="pol-name-{project}" error={tried ? err.name : ''}>
          <input id="pol-name-{project}" class="input mono" bind:value={f.name} placeholder="production" aria-invalid={tried && !!err.name} />
        </Field>
        {#if !envs}
          <Field label="Environments" id="pol-envs" hint="Names, comma separated; empty: all">
            <input id="pol-envs" class="input mono" bind:value={f.envText} placeholder="production" />
          </Field>
          <Field label="Projects" id="pol-projects" error={tried ? err.projects : ''} hint="Names, comma separated; !name leaves one out; empty: all">
            <input id="pol-projects" class="input mono" bind:value={f.projects} placeholder="!ml" autocomplete="off" spellcheck="false" aria-invalid={tried && !!err.projects} />
          </Field>
        {/if}
      </div>
      <Choice label="When a save breaks it" bind:value={f.mode} options={[
        { value: 'deny', title: 'Refuse it', sub: 'The save fails with the reason', icon: 'lock' },
        { value: 'warn', title: 'Warn', sub: 'The save goes through, with a warning', icon: 'alert' }]} />
      {#if envs}
        <fieldset>
          <legend class="label">Environments <span class="font-normal normal-case text-muted">(none checked: all)</span></legend>
          <div class="mt-2 flex flex-wrap gap-2">
            {#each envs as e (e)}
              <label class="chip cursor-pointer gap-1.5 {f.envs.includes(e) ? '!border-accent !text-ink' : ''}"><input type="checkbox" class="accent-[var(--color-accent)]" checked={f.envs.includes(e)} onchange={() => toggleEnv(e)} /><span class="mono">{e}</span></label>
            {/each}
          </div>
        </fieldset>
      {/if}
      <fieldset class="grid gap-4">
        <legend class="label">Rules</legend>
        <Field label="Allowed registries" id="pol-reg-{project}" hint="Image prefixes, comma separated: ghcr.io/acme/. Built images are not checked.">
          <input id="pol-reg-{project}" class="input mono" bind:value={f.registries} placeholder="ghcr.io/acme/" />
        </Field>
        <Field label="Allowed node pools" id="pol-pools-{project}" error={tried ? err.node_pools : ''} hint={'Pools services, cron jobs, one-off runs and databases may run in: names or globs, {project} for the project\'s name. default is where everything without a placement runs; leave it out to require a pool.'}>
          <input id="pol-pools-{project}" class="input mono" bind:value={f.node_pools} placeholder={'default, {project}'} autocomplete="off" spellcheck="false" aria-invalid={tried && !!err.node_pools} />
        </Field>
        {#if pools.length}
          <div class="-mt-2 flex flex-wrap items-center gap-1.5" role="group" aria-label="Node pools of the cluster">
            <span class="text-[12px] text-muted">Pools:</span>
            {#each [...pools.map((x) => x.name), ...(envs ? [] : ['{project}'])] as n (n)}
              {@const on = split(f.node_pools).includes(n)}
              <button type="button" class="chip mono cursor-pointer text-[12px] {on ? '!border-accent !text-ink' : ''}" aria-pressed={on} onclick={() => addPool(n)}>{#if on}<Icon name="check" class="size-3" />{/if}{n}</button>
            {/each}
          </div>
        {/if}
        <div class="grid gap-3 sm:grid-cols-2">
          {#each [['no_latest', 'A tag, not latest', 'Images name a tag other than latest'], ['digest', 'Pinned by digest', 'Images as name@sha256:…'], ['verify', 'Verified deploys', 'Services with domains check each deploy'], ['backups', 'Backups', 'Databases and apps with volumes have a schedule'], ['replicas', 'Database replicas', 'PostgreSQL, MySQL, MariaDB and MongoDB run highly available'], ['capacity', 'Fits the cluster', 'Instances fit the free resources of their node pools (else a warning)']] as [k, t, sub] (k)}
            <div class="flex items-center gap-3 rounded-lg border border-line px-3 py-2">
              <Toggle bind:checked={f[k]} id="pol-{k}-{project}" label={t} />
              <span class="text-[13px]"><span class="font-medium">{t}</span><span class="block text-[12px] text-muted">{sub}</span></span>
            </div>
          {/each}
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Minimum instances" id="pol-min-{project}" error={tried ? err.min_instances : ''} hint="Services with a port">
            <input id="pol-min-{project}" type="number" min="0" class="input" bind:value={f.min_instances} placeholder="none" />
          </Field>
          <Field label="Max CPU per instance" id="pol-cpu-{project}" error={tried ? err.max_cpu : ''} hint="MHz">
            <input id="pol-cpu-{project}" type="number" min="0" class="input" bind:value={f.max_cpu} placeholder="none" />
          </Field>
          <Field label="Max memory per instance" id="pol-mem-{project}" error={tried ? err.max_memory_mb : ''} hint="MB">
            <input id="pol-mem-{project}" type="number" min="0" class="input" bind:value={f.max_memory_mb} placeholder="none" />
          </Field>
          <Field label="Secret scan of git builds" id="pol-sscan-{project}" hint="Git apps scan each build for committed credentials at least this way">
            <select id="pol-sscan-{project}" class="input" bind:value={f.secret_scan}>
              <option value="">No rule</option>
              <option value="warn">Warn (report findings)</option>
              <option value="block">Block builds with findings</option>
            </select>
          </Field>
          <Field label="Max memory limit per instance" id="pol-mmx-{project}" error={tried ? err.max_memory_max_mb : ''} hint="MB an app may burst to (memory_max_mb, or its memory without one)">
            <input id="pol-mmx-{project}" type="number" min="0" class="input" bind:value={f.max_memory_max_mb} placeholder="none" />
          </Field>
          <Field label="Allowed sizes" id="pol-sizes-{project}" error={tried ? err.sizes : ''} hint="Size presets every service and database must match (CPU and memory), comma separated; empty: any numbers.">
            <input id="pol-sizes-{project}" class="input mono" bind:value={f.sizes} placeholder="s, m, l" autocomplete="off" spellcheck="false" aria-invalid={tried && !!err.sizes} />
          </Field>
        </div>
        <fieldset class="grid gap-3 rounded-lg border border-line p-3">
          <legend class="px-1 text-[12.5px] font-medium">Licenses <span class="font-normal text-muted">· the packages in an app's image, from its SBOM (image scanning); checked when the image is new to the app</span></legend>
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Allowed licenses" id="pol-la-{project}" error={tried ? err.lic_allow : ''} hint="SPDX identifiers, comma separated; empty: anything not denied. unknown: packages without one.">
              <input id="pol-la-{project}" class="input mono" bind:value={f.lic_allow} placeholder="MIT, Apache-2.0, BSD-3-Clause" autocomplete="off" spellcheck="false" aria-invalid={tried && !!err.lic_allow} />
            </Field>
            <Field label="Denied licenses" id="pol-ld-{project}" error={tried ? err.lic_deny : ''} hint="Never these; A OR B passes when either does, A AND B needs both.">
              <input id="pol-ld-{project}" class="input mono" bind:value={f.lic_deny} placeholder="GPL-3.0-only, AGPL-3.0-only" autocomplete="off" spellcheck="false" aria-invalid={tried && !!err.lic_deny} />
            </Field>
          </div>
          <Field label="Image without an SBOM yet" id="pol-lm-{project}" hint="Not scanned yet, or scanning off. Images flotila builds deploy before their first scan, so for them refuse only warns.">
            <select id="pol-lm-{project}" class="input sm:w-80" bind:value={f.lic_missing}>
              <option value="warn">Warn (default): deploys are not held by a scan</option>
              <option value="deny">Refuse until the image is scanned</option>
              <option value="allow">Say nothing</option>
            </select>
          </Field>
        </fieldset>
        <fieldset class="grid gap-3 rounded-lg border border-line p-3">
          <legend class="px-1 text-[12.5px] font-medium">Container hardening <span class="font-normal text-muted">· every service and sidecar</span></legend>
          <div class="grid gap-3 sm:grid-cols-2">
            {#each CONTAINER as [k, t, sub] (k)}
              <div class="flex items-center gap-3 rounded-lg border border-line px-3 py-2">
                <Toggle bind:checked={f['c_' + k]} id="pol-c-{k}-{project}" label={t} />
                <span class="text-[13px]"><span class="font-medium">{t}</span><span class="block text-[12px] text-muted">{sub}</span></span>
              </div>
            {/each}
          </div>
        </fieldset>
        {#if tried && err.rules}<p role="alert" class="text-[12.5px] text-bad">{err.rules}</p>{/if}
      </fieldset>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn-ghost" onclick={close}>Cancel</button>
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : editing >= 0 ? 'Save policy' : 'Add policy'}</button>
      </div>
    </form>
  {/if}
</section>
