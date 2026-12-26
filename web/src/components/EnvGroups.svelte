<script>
  import { plural } from '../lib/plural.js'
  // Env groups of a project: shared variables apps take by name (one secret,
  // many apps). A group is for every environment or for one; values are
  // write-only. Saving a group redeploys the apps whose env changed.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import ShowAsCode from './ShowAsCode.svelte'
  import Field from './form/Field.svelte'
  import EnvImport from './EnvImport.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { envKeyRe, parseEnv } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'
  import { loadRefs } from '../lib/refs.js'
  import RefPicker from './RefPicker.svelte'
  import RefWarn from './RefWarn.svelte'

  let { project, environments = [] } = $props()

  let groups = $state(null)
  let loadError = $state('')
  async function load() {
    try { groups = await api.envGroups(project); loadError = '' } catch (e) { loadError = e }
  }
  $effect(() => { project; load() })

  const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  const shortApp = (id) => id.split('--').slice(1).join('/')

  let open = $state(false)
  let ed = $state(null)
  // References in values (#648): checked against the group's environment
  // (a group for all environments: the picker lists the first one's).
  let lastRow = $state(0)
  let refs = $state(null)
  $effect(() => {
    const env = ed?.environment
    refs = null
    if (open && env) loadRefs(project, env).then((r) => { if (ed?.environment === env) refs = r }).catch(() => {})
  })
  let tried = $state(false)
  let saving = $state(false)
  const errs = $derived.by(() => {
    if (!ed) return {}
    const e = {}
    if (ed.isNew && (!segRe.test(ed.name) || ed.name.length > 30)) e.name = 'Lowercase letters, digits and single dashes, at most 30 characters.'
    if (ed.isNew && groups?.some((g) => g.name === ed.name && (g.environment ?? '') === ed.environment)) e.name = 'A group with this name exists there.'
    if (ed.mode === 'replace') ed.rows.forEach((r, i) => { if ((r.k || r.v) && !envKeyRe.test(r.k)) e[`env${i}`] = 'Invalid variable name.' })
    return e
  })

  function openNew() {
    ed = { isNew: true, name: '', environment: '', description: '', keys: [], mode: 'replace', rows: [{ k: '', v: '' }] }
    tried = false; open = true
  }
  function openEdit(g) {
    ed = { isNew: false, name: g.name, environment: g.environment ?? '', description: g.description ?? '', keys: g.env_keys, mode: 'keep', rows: g.env_keys.map((k) => ({ k, v: '' })) }
    tried = false; open = true
  }
  function pasteEnv(e, i) {
    const t = e.clipboardData?.getData('text') ?? ''
    if (!t.includes('\n') && !/^[^=\s]+=/.test(t)) return
    const rows = parseEnv(t)
    if (!rows.length) return
    e.preventDefault()
    ed.rows.splice(i, ed.rows[i].k || ed.rows[i].v ? 0 : 1, ...rows)
  }

  function groupBody() {
    const body = { description: ed.description.trim() }
    if (ed.mode === 'replace') body.env = Object.fromEntries(ed.rows.filter((r) => r.k).map((r) => [r.k, r.v]))
    if (ed.mode === 'clear') body.env = {}
    return body
  }
  // Show as code: kept values as null (the file keeps them).
  const codeBody = () => {
    const b = groupBody()
    if (ed.mode === 'keep') b.env = Object.fromEntries((ed.keys ?? []).map((k) => [k, null]))
    return b
  }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = groupBody()
    try {
      const r = await api.putEnvGroup(project, ed.name, ed.environment, body)
      toast(`${ed.isNew ? 'Created' : 'Saved'} ${ed.name}${r.rollout ? ' · redeploying the apps that take it' : ''}`)
      for (const w of r?.warnings ?? []) toast(w.startsWith('env: ') ? w.slice(5) : `Policy warning: ${w}`, 'bad', 8000)
      open = false
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let impOpen = $state(false)
  let imp = $state(null)

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteEnvGroup(project, del.name, del.environment ?? ''); toast(`Deleted ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-eg">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
    <div class="mr-auto max-w-2xl">
      <div class="flex items-center gap-1">
        <h2 id="h-eg" class="text-[15px] font-semibold">Env groups</h2>
        <HelpLink key="card.envGroups" />
      </div>
      <p class="text-[12.5px] text-muted">Variables shared by apps: set a secret once, apps take the group by name. An environment's own group wins over one for every environment. Values may reference other apps and databases: <code class="mono">{'${{api.URL}}'}</code>, <code class="mono">{'${{db.DATABASE_URL}}'}</code>.</p>
    </div>
    <button type="button" class="btn-primary" onclick={openNew}><Icon name="plus" class="size-3.5" />New group</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  <ul class="divide-y divide-line" aria-busy={groups === null}>
    {#each groups ?? [] as g (`${g.environment ?? ''}/${g.name}`)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
        <span class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted"><Icon name="key" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-60">
          <p class="text-[14px] font-medium"><span class="mono">{g.name}</span>
            <span class="ml-2 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{g.environment ? g.environment : 'all environments'}</span></p>
          <p class="mt-0.5 truncate text-[12px] text-faint">{g.description ? `${g.description} · ` : ''}{plural(g.env_keys.length, 'variable')}{g.env_keys.length ? `: ${g.env_keys.join(', ')}` : ''}</p>
          {#if g.apps.length}
            <p class="mt-1 flex flex-wrap gap-1">{#each g.apps as a (a)}<a class="chip mono hover:text-accent" href={href.app(a)}>{shortApp(a)}</a>{/each}</p>
          {/if}
        </div>
        <div class="ml-auto flex items-center gap-1">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(g)}><Icon name="key" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => { imp = g; impOpen = true }}><Icon name="upload" class="size-3.5" />Import .env</button>
          <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad disabled:hover:bg-transparent disabled:hover:text-faint" disabled={g.apps.length > 0}
            aria-label="Delete {g.name}" title={g.apps.length ? 'Apps take this group' : 'Delete'} onclick={() => { del = g; delOpen = true }}><Icon name="x" class="size-4" /></button>
        </div>
      </li>
    {:else}
      {#if groups === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No env groups. Each app has its own variables.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open title={ed?.isNew ? 'New env group' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="eg-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <div class="grid gap-4 sm:grid-cols-2">
            <Field label="Name" id="eg-name" error={tried ? errs.name : ''} hint="Apps list it under Env groups.">
              <input id="eg-name" class="input mono" bind:value={ed.name} placeholder="mail" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
            </Field>
            <Field label="For" id="eg-env">
              <select id="eg-env" class="input" bind:value={ed.environment}>
                <option value="">All environments</option>
                {#each environments as e (e)}<option value={e}>{e}</option>{/each}
              </select>
            </Field>
          </div>
        {/if}
        <Field label="Description" id="eg-desc" optional>
          <input id="eg-desc" class="input" bind:value={ed.description} maxlength="200" placeholder="Outgoing mail" />
        </Field>
        <div>
          <p class="text-[13px] font-medium">Variables</p>
          {#if !ed.isNew}
            <div class="mt-2 flex flex-wrap gap-1.5" role="radiogroup" aria-label="Variables">
              {#each [['keep', 'Keep'], ['replace', 'Replace'], ['clear', 'Clear']] as [m, l] (m)}
                <button type="button" role="radio" aria-checked={ed.mode === m} onclick={() => (ed.mode = m)}
                  class="h-8 rounded-lg border px-3 text-[13px] font-medium {ed.mode === m ? (m === 'clear' ? 'border-bad bg-bad/10 text-bad' : 'border-accent bg-accent/10 text-accent') : 'border-line text-muted hover:text-ink'}">{l}</button>
              {/each}
              <button type="button" class="ml-auto h-8 rounded-lg px-2 text-[12.5px] text-muted hover:text-ink" onclick={() => { imp = groups.find((g) => g.name === ed.name && (g.environment ?? '') === ed.environment); open = false; impOpen = !!imp }}><Icon name="upload" class="mr-1 inline size-3.5" />Import .env…</button>
            </div>
            {#if ed.mode === 'keep'}<p class="mt-2 text-[12.5px] text-muted">{ed.keys.length ? `Keeps ${ed.keys.join(', ')}.` : 'No variables yet.'}</p>{/if}
          {/if}
          {#if ed.mode === 'replace'}
            {#if !ed.isNew && ed.keys.length}<p class="mt-2 text-[12.5px] text-warn">Saving replaces every variable with the ones below. The API never returns values, so fill them in.</p>{/if}
            <div class="mt-2 grid gap-2">
              {#each ed.rows as r, i}
                <div class="grid grid-cols-[1fr_1.4fr_auto] gap-2">
                  <input class="input mono" bind:value={r.k} placeholder="KEY" aria-label="Variable name" onpaste={(e) => pasteEnv(e, i)} aria-invalid={tried && !!errs[`env${i}`]} />
                  <input id="egv-{i}" class="input mono" onfocus={() => (lastRow = i)} bind:value={r.v} placeholder="value" aria-label="Value of {r.k || 'variable'}" autocomplete="off" />
                  <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove variable" onclick={() => (ed.rows.length > 1 ? ed.rows.splice(i, 1) : (ed.rows[0] = { k: '', v: '' }))}><Icon name="x" /></button>
                  {#if tried && errs[`env${i}`]}<p class="col-span-3 -mt-1 text-[12px] text-bad">{errs[`env${i}`]}</p>{/if}
                  {#if ed.environment && r.v?.includes('${{')}<div class="col-span-3 -mt-1"><RefWarn value={r.v} {refs} /></div>{/if}
                </div>
              {/each}
            </div>
            <div class="mt-2 flex flex-wrap items-center gap-3">
              <button type="button" class="btn-ghost" onclick={() => ed.rows.push({ k: '', v: '' })}><Icon name="plus" class="size-3.5" />Variable</button>
              {#if ed.environment || environments.length}<RefPicker {project} environment={ed.environment || environments[0]} target="egv-{lastRow}" oninsert={(v) => { if (ed.rows[lastRow]) ed.rows[lastRow].v = v }} />{/if}
              <span class="text-[12px] text-faint">Tip: paste a whole <code class="mono">.env</code> into a KEY field.</span>
            </div>
          {:else if ed.mode === 'clear'}
            <p class="mt-2 text-[12.5px] text-bad">Saving removes every variable of the group.</p>
          {/if}
        </div>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if ed}<ShowAsCode kind="env_group" id={() => [project, ed.environment, ed.name].filter(Boolean).join('/')} spec={codeBody} class="btn-ghost mr-auto" />{/if}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="eg-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Create' : 'Save'}</button>
  {/snippet}
</Modal>

{#if imp}<EnvImport bind:open={impOpen} target={{ project, environment: imp.environment ?? '', group: imp.name }} label={imp.name} onapplied={load} />{/if}

<Modal bind:open={delOpen} title="Delete {del?.name}?">
  <p>The group and its values are gone. No app takes it now.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Delete</button>
  {/snippet}
</Modal>
