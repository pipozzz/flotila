<script>
  // Teams (admin): groups of users with roles in projects. A member's
  // role in a project is the highest of their own and their teams'.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import TagInput from './form/TagInput.svelte'
  import Bindings from './form/Bindings.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { users = [], onchange = () => {} } = $props()

  let teams = $state(null)
  let error = $state('')
  async function load() {
    try { teams = await api.teams(); error = '' } catch (e) { error = e }
  }
  load()

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let bindErr = $state('')
  const nameRe = /^[a-z][a-z0-9-]{1,30}$/
  const userNames = $derived(users.map((u) => u.name))
  const errs = $derived(!ed ? {} : {
    ...(ed.isNew && !nameRe.test(ed.name) ? { name: '2–31 lowercase letters, digits and dashes; starts with a letter.' } : {}),
    ...(ed.isNew && teams?.some((t) => t.name === ed.name) ? { name: 'A team with this name exists.' } : {}),
    ...(bindErr ? { bindings: bindErr } : {}),
  })
  const memberErr = (m) => userNames.includes(m) ? '' : 'No such user.'

  function openNew() {
    ed = { isNew: true, name: '', description: '', members: [], bindings: [] }
    tried = false; open = true
  }
  function openEdit(t) {
    ed = { isNew: false, name: t.name, description: t.description ?? '', members: [...t.members], bindings: t.bindings.map((b) => ({ ...b })), scim: t.scim ?? '' }
    tried = false; open = true
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    try {
      await api.putTeam(ed.name, { description: ed.description, members: ed.members, bindings: ed.bindings })
      toast(ed.isNew ? `Added team ${ed.name}` : `Saved team ${ed.name}`)
      open = false
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let delOpen = $state(false)
  let del = $state(null)
  let deleting = $state(false)
  async function doDelete() {
    deleting = true
    try {
      await api.deleteTeam(del.name)
      toast(`Deleted team ${del.name}`)
      delOpen = false
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { deleting = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-teams">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-teams" class="text-[18px] font-semibold tracking-tight">Teams</h2>
      <p class="mt-1 text-[13px] text-muted">Give a group of users a role in projects. A member's role in a project is the highest of their own and their teams'.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Add team</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  <ul class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={teams === null}>
    {#if teams === null}
      <li class="px-5 py-4 text-[13px] text-faint">{#if error}Not loaded.{:else}<Skeleton kind="lines" rows={2} />{/if}</li>
    {:else}
      {#each teams as t (t.name)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
          <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="users" class="size-4" /></span>
          <div class="min-w-0 flex-1 basis-56">
            <p class="flex items-center gap-2 text-[14px] font-medium">{t.name}{#if t.scim}<span class="chip !text-[10.5px]" title="A group from {t.scim}: its members come from there">SCIM</span>{/if}</p>
            <p class="mt-0.5 truncate text-[12px] text-faint">{[t.description, `${t.members.length} ${t.members.length === 1 ? 'member' : 'members'}`, t.members.join(', ')].filter(Boolean).join(' · ')}</p>
          </div>
          <div class="flex min-w-0 flex-wrap gap-1">
            {#each t.bindings as b (b.project)}<span class="chip mono !text-[11.5px]">{b.project}<span class="text-faint">: {b.role}</span></span>{:else}<span class="text-[12.5px] text-faint">No project roles</span>{/each}
          </div>
          <div class="ml-auto flex items-center gap-1">
            <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openEdit(t)}><Icon name="settings" class="size-3.5" />Edit</button>
            <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Delete team {t.name}" title="Delete" onclick={() => { del = t; delOpen = true }}><Icon name="x" class="size-4" /></button>
          </div>
        </li>
      {:else}
        <li class="px-5 py-6 text-center text-[13px] text-faint">No teams. A team gives its members a role in projects, e.g. “shop-devs” deploy in shop.</li>
      {/each}
    {/if}
  </ul>
</section>

<Modal bind:open wide title={ed?.isNew ? 'Add team' : `Edit team ${ed?.name ?? ''}`}>
  {#snippet children()}
    {#if ed}
      <form id="team-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        {#if ed.isNew}
          <Field label="Name" id="t-name" error={tried ? errs.name : ''} hint="Lowercase letters, digits and dashes.">
            <!-- svelte-ignore a11y_autofocus -->
            <input id="t-name" class="input mono" bind:value={ed.name} placeholder="shop-devs" autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
          </Field>
        {/if}
        {#if ed.scim}
          <p class="rounded-lg bg-surface-2 px-3 py-2.5 text-[12.5px] text-muted">A group from <b>{ed.scim}</b> (SCIM): its name and members ({ed.members.join(', ') || 'none'}) come from the identity provider. Give it roles in projects here.</p>
        {:else}
        <Field label="Description" id="t-desc" optional>
          <input id="t-desc" class="input" bind:value={ed.description} maxlength="200" placeholder="Developers of the shop" />
        </Field>
        <Field label="Members" id="t-members" hint="Existing users.">
          <TagInput id="t-members" bind:values={ed.members} mono placeholder="eva" validate={memberErr} />
          {@const rest = userNames.filter((n) => !ed.members.includes(n))}
          {#if rest.length}
            <div class="mt-2 flex flex-wrap gap-1.5">
              {#each rest as n (n)}<button type="button" class="chip mono !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => (ed.members = [...ed.members, n])}><Icon name="plus" class="size-3" />{n}</button>{/each}
            </div>
          {/if}
        </Field>
        {/if}
        <Field label="Roles in projects" id="t-bind" error={tried ? errs.bindings : ''} hint="What members may do in each project, on top of their own role.">
          <Bindings id="t-bind" bind:values={ed.bindings} bind:error={bindErr} />
        </Field>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="team-form" class="btn-primary" disabled={saving}>{saving ? 'Saving…' : ed?.isNew ? 'Add team' : 'Save'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete team {del?.name}?">
  {#snippet children()}Its members lose the roles the team gave them. Their own roles and accounts stay.{/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete} disabled={deleting}>{deleting ? 'Deleting…' : 'Delete team'}</button>
  {/snippet}
</Modal>
