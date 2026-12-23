<script>
  // Invites (admin): single-use links that let someone make their own
  // account with the role, projects, project roles and teams set here.
  // Mailed when an email channel exists; the link is shown once.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import Choice from './form/Choice.svelte'
  import TagInput from './form/TagInput.svelte'
  import Bindings from './form/Bindings.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { since } from '../lib/format.js'
  import { roles, segRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { onchange = () => {} } = $props()

  let invites = $state(null)
  let error = $state('')
  let teamNames = $state([])
  async function load() {
    try { invites = await api.invites(); error = '' } catch (e) { error = e }
  }
  load()
  api.teams().then((ts) => (teamNames = ts.filter((t) => !t.scim).map((t) => t.name))).catch(() => {})

  const expiries = [['1d', '1 day'], ['3d', '3 days'], ['7d', '7 days'], ['14d', '14 days'], ['30d', '30 days']]
  const emailRe = /^[^@\s<>,;:"()[\]\\]+@[^@\s<>,;:"()[\]\\]+\.[^@\s<>,;:"()[\]\\]+$/

  let open = $state(false)
  let ed = $state(null)
  let tried = $state(false)
  let saving = $state(false)
  let bindErr = $state('')
  let made = $state(null) // {invite, url, emailed}: the link, shown once
  const errs = $derived(!ed ? {} : {
    ...(ed.email.trim() && !emailRe.test(ed.email.trim()) ? { email: 'Not an email address.' } : {}),
    ...(bindErr ? { bindings: bindErr } : {}),
  })
  const projectErr = (p) => !segRe.test(p) ? 'Not a valid project name.' : ''
  const teamErr = (t) => teamNames.includes(t) ? '' : 'No such team (or one managed by SCIM).'
  const projectNames = $derived(fleet.projects.map((p) => p.name))

  function openNew() {
    ed = { role: 'viewer', projects: [], bindings: [], teams: [], email: '', expires: '7d', require_2fa: false }
    tried = false; made = null; open = true
  }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    saving = true
    try {
      made = await api.createInvite({ role: ed.role, projects: ed.role === 'admin' ? [] : ed.projects, bindings: ed.role === 'admin' ? [] : ed.bindings,
        teams: ed.teams, email: ed.email.trim(), expires_in: ed.expires, require_2fa: ed.require_2fa })
      await load(); onchange()
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }

  let revoking = $state('')
  async function revoke(inv) {
    revoking = inv.id
    try {
      await api.revokeInvite(inv.id)
      toast(`Revoked the invite${inv.email ? ` for ${inv.email}` : ''}`)
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { revoking = '' }
  }
  const left = (t) => {
    const h = Math.round((new Date(t) - Date.now()) / 36e5)
    return h >= 48 ? `${Math.round(h / 24)} days left` : h >= 1 ? `${h} h left` : 'expires soon'
  }
</script>

<section class="mt-10" aria-labelledby="h-invites">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-invites" class="text-[18px] font-semibold tracking-tight">Invites</h2>
      <p class="mt-1 text-[13px] text-muted">A single-use link: the invitee picks their own username and password, or signs in with single sign-on. No password to pass on.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Invite</button>
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  <ul class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={invites === null}>
    {#if invites === null}
      <li class="px-5 py-4 text-[13px] text-faint">{#if error}Not loaded.{:else}<Skeleton kind="lines" rows={2} />{/if}</li>
    {:else}
      {#each invites as inv (inv.id)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
          <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="bell" class="size-4" /></span>
          <div class="min-w-0 flex-1 basis-56">
            <p class="flex items-center gap-2 text-[14px] font-medium {inv.expired ? 'text-faint' : ''}">{inv.email || `Invite ${inv.id}`}
              <span class="chip !text-[10.5px]">{inv.role}</span>
              {#if inv.require_2fa}<span class="chip !text-[10.5px]" title="The invitee sets up two-factor sign-in">2FA</span>{/if}
              {#if inv.expired}<span class="chip !text-[10.5px] text-bad">expired</span>{/if}</p>
            <p class="mt-0.5 text-[12px] text-faint">{[`by ${inv.by}`, `made ${since(inv.created)}`, inv.expired ? `expired ${since(inv.expires)}` : left(inv.expires)].join(' · ')}</p>
          </div>
          <div class="flex min-w-0 flex-wrap gap-1">
            {#each inv.projects ?? [] as p (p)}<span class="chip mono !text-[11.5px]">{p}</span>{/each}
            {#each inv.bindings ?? [] as b (b.project)}<span class="chip mono !text-[11.5px]">{b.project}<span class="text-faint">: {b.role}</span></span>{/each}
            {#each inv.teams ?? [] as t (t)}<span class="chip !text-[11.5px]"><Icon name="users" class="size-3" />{t}</span>{/each}
          </div>
          <button type="button" class="btn-ghost ml-auto h-8 text-[12.5px] text-faint hover:bg-bad/10 hover:text-bad" onclick={() => revoke(inv)} disabled={revoking === inv.id}>
            <Icon name="x" class="size-3.5" />{inv.expired ? 'Remove' : 'Revoke'}
          </button>
        </li>
      {:else}
        <li class="px-5 py-6 text-center text-[13px] text-faint">No pending invites. Accepted ones disappear from here and show in the event log.</li>
      {/each}
    {/if}
  </ul>
</section>

<Modal bind:open wide title={made ? 'Invite link' : 'Invite someone'}>
  {#snippet children()}
    {#if made}
      <div class="grid gap-4 text-ink">
        <p class="text-[13px] text-muted">
          {#if made.emailed}Sent to <b class="text-ink">{made.invite.email}</b> through {made.emailed}. You can also pass the link on yourself:
          {:else if made.invite.email}No email channel is set up, so nothing was sent: pass this link to {made.invite.email} yourself.
          {:else}Pass this link on. It works once, until {new Date(made.invite.expires).toLocaleString()}.{/if}
        </p>
        <div class="flex items-center gap-1 rounded-lg bg-surface-2 px-3 py-2">
          <code class="mono min-w-0 flex-1 break-all text-[12.5px]">{made.url}</code>
          <Copy text={made.url} label="Copy link" />
        </div>
        <p class="text-[12px] text-faint">It is shown only now. Lost it? Revoke the invite and make a new one.</p>
      </div>
    {:else if ed}
      <form id="invite-form" class="grid gap-5 text-ink" onsubmit={save} novalidate>
        <div>
          <p class="mb-1.5 text-[13px] font-medium">Role</p>
          <Choice bind:value={ed.role} label="Role" options={roles.map((r) => ({ ...r }))} />
        </div>
        {#if ed.role !== 'admin'}
          <Field label="Projects" id="iv-proj" hint="Empty = every project.">
            <TagInput id="iv-proj" bind:values={ed.projects} mono placeholder="shop" validate={projectErr} />
            {@const rest = projectNames.filter((p) => !ed.projects.includes(p))}
            {#if rest.length}
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each rest as p (p)}<button type="button" class="chip mono !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => (ed.projects = [...ed.projects, p])}><Icon name="plus" class="size-3" />{p}</button>{/each}
              </div>
            {/if}
          </Field>
          <Field label="Roles in single projects" id="iv-bind" optional error={tried ? errs.bindings : ''} hint="A higher role in single projects.">
            <Bindings id="iv-bind" bind:values={ed.bindings} bind:error={bindErr} />
          </Field>
        {/if}
        {#if teamNames.length}
          <Field label="Teams" id="iv-teams" optional hint="Teams the new account joins.">
            <TagInput id="iv-teams" bind:values={ed.teams} mono placeholder="shop-devs" validate={teamErr} />
            {@const rest = teamNames.filter((t) => !ed.teams.includes(t))}
            {#if rest.length}
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each rest as t (t)}<button type="button" class="chip mono !text-[11.5px] hover:border-accent hover:text-accent" onclick={() => (ed.teams = [...ed.teams, t])}><Icon name="plus" class="size-3" />{t}</button>{/each}
              </div>
            {/if}
          </Field>
        {/if}
        <Field label="Email" id="iv-email" optional error={tried ? errs.email : ''} hint="The link is mailed here through the first email channel, if there is one.">
          <input id="iv-email" class="input" type="email" bind:value={ed.email} placeholder="jana@example.com" autocomplete="off" aria-invalid={tried && !!errs.email} />
        </Field>
        <Field label="Expires in" id="iv-exp">
          <select id="iv-exp" class="input w-40" bind:value={ed.expires}>
            {#each expiries as [v, t] (v)}<option value={v}>{t}</option>{/each}
          </select>
        </Field>
        <label class="flex items-center gap-3 rounded-lg border border-line px-3 py-2.5">
          <input type="checkbox" class="size-4" bind:checked={ed.require_2fa} />
          <span class="min-w-0 flex-1 text-[13px]">Require two-factor sign-in<span class="block text-[12px] text-faint">A password acceptance sets up an authenticator app too. Single sign-on leaves it to the provider.</span></span>
        </label>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    {#if made}
      <button type="button" class="btn-primary" onclick={() => (open = false)}>Done</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
      <button type="submit" form="invite-form" class="btn-primary" disabled={saving}>{saving ? 'Creating…' : 'Create invite'}</button>
    {/if}
  {/snippet}
</Modal>
