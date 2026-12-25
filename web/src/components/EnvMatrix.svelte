<script>
  // Project settings → Env & secrets: the env matrix (#730). One app's env
  // keys (rows) across the project's environments (columns): set, missing,
  // equal values (a letter per distinct value in a row, worked out on the
  // server: values never reach the browser), env groups and database links.
  // A cell sets a new value (write-only) or copies the value from another
  // environment on the server; both are the app's normal PATCH, so a
  // protected environment asks for an approval and a freeze refuses.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import EmptyState from './EmptyState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // bare: inside another card (the app page for non-admins, who do not
  // see project settings): no card, no heading, no app picker.
  let { project, environments = [], app = '', bare = false } = $props()
  const uid = $props.id()

  const names = $derived([...new Set(fleet.apps.filter((a) => a.project === project && environments.includes(a.environment)).map((a) => a.name))].sort())
  let picked = $state('')
  $effect(() => { if (!picked || !names.includes(picked)) picked = names.includes(app) ? app : names[0] ?? '' })

  let m = $state(null)
  let err = $state(null)
  let loading = $state(false)
  let onlyDiff = $state(false)
  async function load() {
    if (!picked) { m = null; return }
    loading = true
    try { m = await api.envMatrix(project, picked); err = null } catch (x) { err = x; m = null } finally { loading = false }
  }
  $effect(() => { void picked; load() })

  const cols = $derived((m?.environments ?? []).filter((e) => environments.includes(e.name)))
  const rows = $derived((m?.keys ?? []).filter((r) => !onlyDiff || !r.same))
  const diffs = $derived((m?.keys ?? []).filter((r) => !r.same).length)
  const letter = (n) => String.fromCharCode(64 + n) // 1 → A
  const tints = ['bg-accent/10 text-accent', 'bg-info/10 text-info', 'bg-surface-3 text-ink', 'bg-ok/10 text-ok']
  const tint = (n) => tints[(n - 1) % tints.length]

  function cellText(c) {
    switch (c?.state) {
      case 'no_app': return 'no app'
      case 'no_service': return 'no service'
      case 'missing': return 'missing'
    }
    if (c.source === 'link') return `link ${c.database}`
    const v = c.state === 'empty' ? 'empty' : c.class ? letter(c.class) : 'set'
    return c.source === 'group' ? `${v} · group ${c.group}` : v
  }
  function cellTitle(r, e, c) {
    const parts = [`${r.key} in ${e}`]
    if (c.state === 'missing') parts.push('not set')
    if (c.source === 'group') parts.push(`from env group ${c.group}`)
    if (c.overrides) parts.push(`the app's own value, over env group ${c.group}`)
    if (c.source === 'link') parts.push(`set by the link to database ${c.database}`)
    if (c.ref) parts.push('a ${{…}} reference')
    if (c.same_as?.length) parts.push(`same value as ${c.same_as.join(', ')}`)
    else if (c.class) parts.push('a value no other environment has')
    return parts.join('; ')
  }

  // The cell dialog: set a value, or copy one here from another environment.
  let open = $state(false)
  let cur = $state(null) // { row, env, cell, appId }
  let mode = $state('set') // set | copy | spread
  let value = $state('')
  let from = $state('')
  let to = $state([])
  let busy = $state(false)
  let dlgErr = $state('')
  const editable = (e) => !!e.app && can.deploy(e.app)
  // Environments that hold a value of the row that can be copied (the app's or a service's own).
  const sources = (r, except) => cols.filter((e) => e.name !== except && ['app', 'service'].includes(r.cells[e.name]?.source))

  function start(r, e) {
    const c = r.cells[e.name]
    cur = { row: r, env: e.name, cell: c, appId: e.app }
    value = ''; dlgErr = ''
    const src = sources(r, e.name)
    from = src.find((x) => r.cells[x.name].class !== c.class)?.name ?? src[0]?.name ?? ''
    to = []
    mode = c.state === 'missing' && from ? 'copy' : 'set'
    open = true
  }
  const patch = (key, v) => {
    const [svc, k] = key.includes(':') ? key.split(':') : ['', key]
    return svc ? { services: { [svc]: { env: { [k]: v } } } } : { env: { [k]: v } }
  }
  function report(results) {
    for (const x of results) {
      if (x.status === 'failed') toast(`${x.environment}: ${x.error}`, 'bad', 7000)
      else if (x.status === 'pending approval') toast(`${x.environment}: waiting for an approval`, 'ok', 6000)
      else if (x.status === 'skipped') toast(`${x.environment}: skipped, ${x.error}`, 'bad', 6000)
      else toast(`${x.environment}: ${x.status}`)
    }
  }
  async function submit(e) {
    e.preventDefault()
    busy = true; dlgErr = ''
    const key = cur.row.key
    try {
      if (mode === 'set') {
        await api.patchApp(cur.appId, patch(key, value))
        toast(`Set ${key} in ${cur.env}: deploying`)
      } else if (mode === 'copy') {
        if (!from) throw new Error('Pick the environment to copy from.')
        const r = await api.envMatrixCopy(project, { app: picked, key, from, to: [cur.env] })
        report(r.results)
      } else {
        if (!to.length) throw new Error('Pick at least one environment.')
        const r = await api.envMatrixCopy(project, { app: picked, key, from: cur.env, to })
        report(r.results)
      }
      open = false; value = ''
      load()
    } catch (x) {
      if (x.held) { toast(x.message, 'ok', 6000); open = false; value = '' } else dlgErr = x.message
    } finally { busy = false }
  }
  async function remove() {
    const key = cur.row.key
    if (!confirm(`Remove ${key} from ${picked} in ${cur.env}? It redeploys without the variable.`)) return
    busy = true
    try {
      await api.patchApp(cur.appId, patch(key, null))
      toast(`Removed ${key} in ${cur.env}: deploying`)
      open = false
      load()
    } catch (x) { toast(x.message, x.held ? 'ok' : 'bad', 6000) } finally { busy = false }
  }
  const own = $derived(cur && ['app', 'service'].includes(cur.cell.source))
  const spreadTargets = $derived(cur ? cols.filter((e) => e.name !== cur.env && e.app && cur.row.cells[e.name]?.state !== 'no_service') : [])
</script>

<section class={bare ? '' : 'card mt-6 p-5'} aria-labelledby={bare ? undefined : `h-${uid}`} aria-label={bare ? `Env matrix of ${app}` : undefined}>
  {#if !bare}<div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="layers" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-{uid}" class="text-[15px] font-semibold">Env matrix</h2>
      <p class="mt-0.5 text-[13px] text-muted">One app's variables across the environments: what is set, what is missing, and which environments hold the same value (the same letter in a row). Values are never shown; copying one to another environment happens on the server, as a normal change of each app (approvals and freezes apply).</p>
    </div>
  </div>{/if}

  {#if !names.length}
    <EmptyState icon="layers" title="No apps yet" text="Apps of this project show up here by name." bare class="mt-2" />
  {:else}
    <div class="{bare ? 'mt-2' : 'mt-4'} flex flex-wrap items-end gap-3">
      {#if !bare}<label class="grid gap-1 text-[12px] text-muted" for="{uid}-app">App
        <select id="{uid}-app" class="input h-9 min-w-40" bind:value={picked}>
          {#each names as n (n)}<option value={n}>{n}</option>{/each}
        </select>
      </label>{/if}
      <label class="flex h-9 items-center gap-2 text-[12.5px] text-muted">
        <input type="checkbox" bind:checked={onlyDiff} /> Only differences{#if m}&nbsp;({diffs}){/if}
      </label>
    </div>

    {#if err}
      <ErrorState error={err} retry={load} what="the env matrix" compact class="mt-3" />
    {:else if !m && loading}
      <Skeleton rows={4} h="h-8" label="Loading the env matrix" class="mt-4" />
    {:else if m}
      <div class="mt-4 overflow-x-auto rounded-lg border border-line">
        <table class="w-full min-w-max text-[12.5px]">
          <caption class="sr-only">Env keys of {picked} by environment</caption>
          <thead class="bg-surface-2 text-left text-[11.5px] uppercase tracking-wide text-faint">
            <tr>
              <th scope="col" class="px-3 py-2 font-medium">Key</th>
              {#each cols as e (e.name)}
                <th scope="col" class="px-3 py-2 font-medium">
                  {#if e.app}<a class="hover:underline" href={href.app(e.app)}>{e.name}</a>{:else}{e.name}{/if}
                  {#if e.protected}<Icon name="shieldCheck" class="ml-0.5 inline size-3" aria-label="protected" />{/if}
                  {#if e.missing}<span class="ml-1 normal-case tracking-normal text-warn">{e.missing} missing</span>{/if}
                </th>
              {/each}
            </tr>
          </thead>
          <tbody>
            {#each rows as r (r.key)}
              <tr class="border-t border-line">
                <th scope="row" class="mono whitespace-nowrap px-3 py-1.5 text-left font-normal">
                  {#if r.service}<span class="text-faint">{r.service}:</span>{/if}{r.name}
                  {#if r.secret}<Icon name="key" class="ml-1 inline size-3 text-faint" aria-label="secret" />{/if}
                  {#if !r.same}<span class="ml-1 text-[10.5px] font-sans text-warn">differs</span>{/if}
                </th>
                {#each cols as e (e.name)}
                  {@const c = r.cells[e.name]}
                  <td class="px-2 py-1">
                    {#if c.state === 'no_app' || c.state === 'no_service'}
                      <span class="px-1 text-faint" title={cellTitle(r, e.name, c)}>—</span>
                    {:else}
                      <button type="button" class="chip !text-[11.5px] {c.state === 'missing' ? 'text-warn' : c.class ? tint(c.class) : 'text-muted'} {editable(e) ? 'hover:ring-1 hover:ring-line-strong' : ''}"
                        title={cellTitle(r, e.name, c)} disabled={!editable(e)} aria-label="{r.key} in {e.name}: {cellText(c)}" onclick={() => start(r, e)}>
                        {cellText(c)}{#if c.overrides}<span class="text-faint"> · over {c.group}</span>{/if}{#if c.ref}<span class="text-faint"> · ref</span>{/if}
                      </button>
                    {/if}
                  </td>
                {/each}
              </tr>
            {:else}
              <tr><td colspan={cols.length + 1} class="px-3 py-3 text-faint">{onlyDiff ? 'Every key is the same in all environments.' : 'The app has no env variables.'}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      <p class="mt-2 text-[11.5px] leading-snug text-faint">A, B, …: the same letter in a row is the same value. “group”: from an env group (change it in Env groups); “link”: set by a linked database. Click a cell to set or copy a value.</p>
    {/if}
  {/if}
</section>

<Modal bind:open title={cur ? `${cur.row.key} in ${cur.env}` : ''}>
  {#snippet children()}
    {#if cur}
      <form id="{uid}-form" class="grid gap-3 text-ink" onsubmit={submit} novalidate>
        {#if cur.cell.source === 'group'}
          <p class="text-[12.5px] text-muted">The value comes from env group <a class="mono text-accent hover:underline" href={href.project(project, 'env', 'env-groups')}>{cur.cell.group}</a>. A value set here is the app's own and wins over the group.</p>
        {:else if cur.cell.source === 'link'}
          <p class="text-[12.5px] text-muted">Set by the link to database <span class="mono">{cur.cell.database}</span>; change the link in the app's settings.</p>
        {/if}
        {#if cur.cell.source !== 'link'}
          <fieldset class="flex flex-wrap gap-3 text-[12.5px]">
            <legend class="sr-only">What to do</legend>
            <label class="flex items-center gap-1.5"><input type="radio" bind:group={mode} value="set" /> Set a new value</label>
            {#if sources(cur.row, cur.env).length}<label class="flex items-center gap-1.5"><input type="radio" bind:group={mode} value="copy" /> Copy from another environment</label>{/if}
            {#if own && spreadTargets.length}<label class="flex items-center gap-1.5"><input type="radio" bind:group={mode} value="spread" /> Copy this value to…</label>{/if}
          </fieldset>
          {#if mode === 'set'}
            <label class="grid gap-1 text-[12px] text-muted" for="{uid}-v">Value
              <textarea id="{uid}-v" class="input mono min-h-8 py-1.5 text-[12.5px]" rows="2" bind:value={value} autocomplete="off" spellcheck="false" placeholder="the new value"></textarea>
            </label>
            <p class="text-[11.5px] text-faint">Saving redeploys {picked} in {cur.env}; the value is not shown again.</p>
          {:else if mode === 'copy'}
            <label class="grid gap-1 text-[12px] text-muted" for="{uid}-from">From
              <select id="{uid}-from" class="input h-9" bind:value={from}>
                {#each sources(cur.row, cur.env) as e (e.name)}<option value={e.name}>{e.name}{e.protected ? ' (protected: admins only)' : ''}</option>{/each}
              </select>
            </label>
            <p class="text-[11.5px] text-faint">The server copies the stored value; it never passes through the browser.</p>
          {:else}
            <fieldset class="grid gap-1.5 text-[12.5px]">
              <legend class="mb-1 text-[12px] text-muted">To</legend>
              {#each spreadTargets as e (e.name)}
                <label class="flex items-center gap-2"><input type="checkbox" bind:group={to} value={e.name} /> {e.name}{#if e.protected}<span class="text-faint">(protected: may wait for an approval)</span>{/if}</label>
              {/each}
            </fieldset>
          {/if}
          {#if dlgErr}<p role="alert" class="text-[12px] text-bad">{dlgErr}</p>{/if}
        {/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if cur && own}<button type="button" class="btn-ghost mr-auto text-bad" disabled={busy} onclick={remove}>Remove</button>{/if}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if cur && cur.cell.source !== 'link'}<button type="submit" form="{uid}-form" class="btn-primary" disabled={busy}>{busy ? 'Saving…' : mode === 'set' ? 'Set and deploy' : 'Copy'}</button>{/if}
  {/snippet}
</Modal>
