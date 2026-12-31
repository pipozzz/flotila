<script>
  import { plural } from '../lib/plural.js'
  // Template registries: external sources of templates (a GitHub
  // repository or a URL serving index.json). Everyone sees them; admins
  // add, edit, refresh and remove. onchange reloads the gallery.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  let regs = $state(null)
  let loadError = $state('')
  async function load() {
    try { regs = await api.templateRegistries(); loadError = '' } catch (e) { loadError = e }
  }
  load()

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const isGitHub = (u) => /^https?:\/\/(www\.)?github\.com\//.test(u.trim())
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && nameError(ed.name, 'Name') ? { name: nameError(ed.name, 'Name') } : {}),
    ...(!/^https?:\/\/[^\s/]+/.test(ed.url.trim()) ? { url: 'An http(s) URL: https://github.com/owner/repo, or where index.json is served.' } : {}),
    ...(ed.ref.trim() && !isGitHub(ed.url) ? { ref: 'Only for github.com repositories; put the version in the URL otherwise.' } : {}),
    ...(ed.public_key.trim() && !/^[A-Za-z0-9+/]{43}=$/.test(ed.public_key.trim()) ? { public_key: 'A base64 ed25519 public key (flotila templates keygen).' } : {}),
    ...(!(ed.refresh_hours >= 0 && ed.refresh_hours <= 720) ? { refresh_hours: '0 (only on demand) to 720.' } : {}),
  })

  const short = (u) => u.replace(/^https?:\/\/(www\.)?/, '').replace(/\/$/, '')

  // The official registry: the built-in templates and new ones between
  // releases, signed by flotila's CI (github.com/pipozzz/flotila-templates).
  const OFFICIAL = { name: 'official', url: 'https://github.com/pipozzz/flotila-templates', ref: 'main', public_key: 'qhGru9XXLsTEfC0nfHoO2oM6Dyjyk4pvogNY3nQ5iTc=', refresh_hours: 24 }
  const hasOfficial = $derived((regs ?? []).some((r) => r.name === OFFICIAL.name || short(r.url) === short(OFFICIAL.url)))
  function openOfficial() { ed = { isNew: true, ...OFFICIAL }; tried = false; open = true }
  function openNew() { ed = { isNew: true, name: '', url: '', ref: '', public_key: '', refresh_hours: 24 }; tried = false; open = true }
  function openEdit(r) { ed = { isNew: false, name: r.name, url: r.url, ref: r.ref ?? '', public_key: r.public_key ?? '', refresh_hours: r.refresh_hours }; tried = false; open = true }

  function report(r) {
    if (r.error) toast(`${r.name}: ${r.error}`, 'bad')
    else toast(`${r.name}: ${plural(r.templates, 'template')}${r.problems ? `, ${Object.keys(r.problems).length} skipped` : ''}`)
  }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    try {
      const r = await api.putTemplateRegistry(ed.name.trim(), { url: ed.url.trim(), ref: ed.ref.trim(), public_key: ed.public_key.trim(), refresh_hours: +ed.refresh_hours })
      report(r)
      open = false
      load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let refreshing = $state('')
  async function refreshOne(r) {
    refreshing = r.name
    try { report(await api.refreshTemplateRegistry(r.name)) }
    catch (e) { toast(`${r.name}: ${e.message}`, 'bad') }
    finally { refreshing = ''; load(); onchange() }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteTemplateRegistry(del.name); toast(`Removed ${del.name}`); delOpen = false; load(); onchange() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<details class="group card mt-5" aria-labelledby="h-treg" open={!!loadError || (regs ?? []).some((r) => r.error)}>
  <summary class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3 text-[13px]">
    <Icon name="chevron" class="size-3.5 text-faint transition-transform group-open:rotate-90" />
    <h2 id="h-treg" class="text-[14px] font-semibold">Registries</h2>
    <span class="min-w-0 flex-1 truncate text-muted">{#if regs?.length}{regs.map((r) => `${r.name} · ${plural(r.templates, 'template')}${r.refreshed_at ? ` · refreshed ${ago(r.refreshed_at)}` : ''}`).join(', ')}{:else if regs}none: only built-in and custom templates{/if}</span>
  </summary>
  <div class="flex flex-wrap items-center gap-3 border-t border-line px-5 py-3">
    <p class="min-w-0 flex-1 basis-72 text-[13px] text-muted">Repositories of templates. flotila keeps a copy of each and refreshes it; a registry template replaces a built-in one of the same name.</p>
    {#if can.admin() && regs !== null && !hasOfficial}<button type="button" class="btn-ghost border border-line" onclick={openOfficial}><Icon name="shield" class="size-3.5" />Add the official registry</button>{/if}
    {#if can.admin()}<button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add registry</button>{/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="m-3" />{/if}
  <ul class="divide-y divide-line border-t border-line" aria-busy={regs === null}>
    {#each regs ?? [] as r (r.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name={r.signed ? 'shield' : 'template'} class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="flex flex-wrap items-center gap-x-2 text-[13.5px]"><span class="font-medium">{r.name}</span>
            <a class="mono truncate text-[12px] text-faint hover:text-accent" href={r.url} target="_blank" rel="noreferrer">{short(r.url)}{r.ref ? `@${r.ref}` : ''}</a></p>
          <p class="mt-0.5 text-[12px] text-faint">
            {plural(r.templates, 'template')}{r.signed ? ' · signed' : ''}
            · {r.refreshed_at ? `refreshed ${ago(r.refreshed_at)}` : 'never fetched'}
            · {r.refresh_hours ? `every ${r.refresh_hours} h` : 'on demand'}
          </p>
          {#if r.error}<p class="mt-1 text-[12px] text-bad" role="status">Last refresh failed: {r.error}</p>{/if}
          {#if r.problems}
            <details class="mt-1 text-[12px] text-warn"><summary class="cursor-pointer">{plural(Object.keys(r.problems).length, 'template')} skipped</summary>
              <ul class="mt-1 grid gap-0.5">{#each Object.entries(r.problems) as [n, why] (n)}<li><span class="mono">{n}</span>: {why}</li>{/each}</ul>
            </details>
          {/if}
        </div>
        {#if can.admin()}
          <div class="ml-auto flex items-center gap-1">
            <button type="button" class="btn-ghost h-8 text-[12.5px]" disabled={refreshing === r.name} onclick={() => refreshOne(r)}><Icon name="rotate" class="size-3.5 {refreshing === r.name ? 'animate-spin' : ''}" />{refreshing === r.name ? 'Refreshing…' : 'Refresh'}</button>
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(r)}><Icon name="settings" class="size-3.5" />Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {r.name}" title="Remove" onclick={() => { del = r; delOpen = true }}><Icon name="x" class="size-4" /></button>
          </div>
        {/if}
      </li>
    {:else}
      {#if regs === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No registries: only built-in and custom templates.</li>
      {/if}
    {/each}
  </ul>
</details>

<Modal bind:open title={ed?.isNew ? 'Add template registry' : `Edit ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="treg-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="treg-name" error={tried ? errs.name : ''} hint="Templates from it are deployed as name:template.">
            <input id="treg-name" class="input mono" bind:value={ed.name} placeholder="official" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        <Field label="URL" id="treg-url" error={tried ? errs.url : ''} hint="A GitHub repository, or the URL of a folder with index.json.">
          <input id="treg-url" class="input mono" bind:value={ed.url} placeholder="https://github.com/owner/flotila-templates" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.url} />
        </Field>
        {#if isGitHub(ed.url)}
          <Field label="Ref" id="treg-ref" error={tried ? errs.ref : ''} hint="Branch, tag or commit; empty = main. A commit or tag pins the registry.">
            <input id="treg-ref" class="input mono" bind:value={ed.ref} placeholder="main" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.ref} />
          </Field>
        {/if}
        <Field label="Public key" id="treg-key" error={tried ? errs.public_key : ''} hint="Optional. With it, index.json.sig must verify, or nothing is fetched.">
          <input id="treg-key" class="input mono" bind:value={ed.public_key} placeholder="base64 ed25519" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.public_key} />
        </Field>
        <Field label="Refresh every (hours)" id="treg-hours" error={tried ? errs.refresh_hours : ''} hint="0 = only when you press Refresh.">
          <input id="treg-hours" class="input w-28" type="number" min="0" max="720" bind:value={ed.refresh_hours} aria-invalid={tried && !!errs.refresh_hours} />
        </Field>
        {#if !ed.isNew}<p class="text-[12.5px] text-muted">Changing the URL, ref or key drops the cached templates and fetches them again.</p>{/if}
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="treg-form" class="btn-primary" disabled={saving}>{saving ? 'Fetching…' : ed?.isNew ? 'Add and fetch' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.name}?">
  <p>Its templates leave the gallery; apps deployed from them stay as they are. Built-in templates it replaced come back.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
