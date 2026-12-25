<script>
  import { plural } from '../lib/plural.js'
  // Registry credentials (admin): pull credentials per registry host, used
  // by every app whose image is on that host and by image watches.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let regs = $state(null)
  let loadError = $state('')
  async function load() {
    try { regs = await api.registries(); loadError = '' } catch (e) { loadError = e }
  }
  load()

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  const hostRe = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:\d{1,5})?$/
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && !hostRe.test(ed.host.trim()) ? { host: 'A registry host: ghcr.io, registry.example.com:5000.' } : {}),
    ...(!ed.username.trim() ? { username: 'Required.' } : {}),
    ...(!ed.has_password && !ed.password ? { password: 'Required.' } : {}),
  })

  function openNew() { ed = { isNew: true, host: '', username: '', password: '', has_password: false }; tried = false; open = true }
  function openEdit(r) { ed = { isNew: false, host: r.host, username: r.username, password: '', has_password: r.has_password }; tried = false; open = true }

  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    const body = { username: ed.username.trim() }
    if (ed.password) body.password = ed.password
    try {
      const r = await api.putRegistry(ed.host.trim(), body)
      toast(`${ed.isNew ? 'Added' : 'Saved'} ${r.host}${r.apps ? ` · ${plural(r.apps, 'app')} updated` : ''}`)
      open = false
      load()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteRegistry(del.host); toast(`Removed ${del.host}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-reg">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-reg" class="text-[18px] font-semibold tracking-tight">Registries</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Credentials for private images. Every app whose image is on the host pulls with them, and image watches list its tags. Changes apply at the next pull, without a redeploy.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add registry</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="mt-3" />{/if}
  <ul class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={regs === null}>
    {#each regs ?? [] as r (r.host)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="box" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="mono text-[13.5px] font-medium">{r.host}</p>
          <p class="mt-0.5 truncate text-[12px] text-faint">{r.username} · {r.apps ? `${plural(r.apps, 'app')}` : 'no apps yet'}</p>
        </div>
        <div class="ml-auto flex items-center gap-1">
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(r)}><Icon name="key" class="size-3.5" />Edit</button>
          <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {r.host}" title="Remove" onclick={() => { del = r; delOpen = true }}><Icon name="x" class="size-4" /></button>
        </div>
      </li>
    {:else}
      {#if regs === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">No registries. Apps pull public images anonymously.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open title={ed?.isNew ? 'Add registry' : `Edit ${ed?.host ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="reg-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Host" id="reg-host" error={tried ? errs.host : ''} hint="As in the image name: ghcr.io/acme/web → ghcr.io. Docker Hub: docker.io.">
            <input id="reg-host" class="input mono" bind:value={ed.host} placeholder="ghcr.io" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.host} />
          </Field>
        {/if}
        <Field label="Username" id="reg-user" error={tried ? errs.username : ''}>
          <input id="reg-user" class="input mono" bind:value={ed.username} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.username} />
        </Field>
        <Field label="Password or token" id="reg-pw" error={tried ? errs.password : ''} hint={ed.has_password ? 'Empty = keep the stored one.' : 'A read-only pull token: apps can see it in their environment.'}>
          <input id="reg-pw" class="input mono" type="password" bind:value={ed.password} autocomplete="new-password" placeholder={ed.has_password ? '••••••••' : ''} aria-invalid={tried && !!errs.password} />
        </Field>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="reg-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.host}?">
  <p>Apps on this host pull anonymously from their next start; a private image then fails to pull. Running instances keep running.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
