<script>
  // Project settings: the project's logins in the managed build registry.
  // Its builds push with one, its apps pull with the other, and the
  // registry lets both reach only this project's repositories. No
  // passwords here: flotila copies them to the build and app tasks.
  // Rotating (project admin) sets new passwords for both.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let st = $state(null)
  let error = $state('')
  async function load() {
    try { st = await api.projectRegistry(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  let askOpen = $state(false)
  let busy = $state(false)
  async function rotate() {
    busy = true
    try {
      st = await api.rotateProjectRegistry(project)
      toast('Registry logins rotated: apps pull with the new password from their next image pull, builds from their next start')
      askOpen = false
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }
  const admin = $derived(can.admin(project))
  const when = (t) => new Date(t).toLocaleString()
</script>

<!-- Hidden on clusters without a managed build registry. -->
{#if error || (st && (st.enabled || st.reason !== 'no managed build registry'))}
  <section class="card mt-6 p-5" aria-labelledby="h-preg">
    <div class="flex items-start gap-4">
      <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="key" class="size-5" /></span>
      <div class="min-w-0 flex-1">
        <h2 id="h-preg" class="flex flex-wrap items-center gap-2 text-[15px] font-semibold">Build registry logins
          {#if st}
            {#if st.enabled}<span class="inline-flex items-center gap-1 rounded-md bg-ok/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-ok"><Icon name="check" class="size-3" />per project</span>
            {:else}<span class="inline-flex items-center gap-1 rounded-md bg-warn/10 px-1.5 py-0.5 text-[11.5px] font-semibold text-warn"><Icon name="alert" class="size-3" />shared</span>{/if}
          {/if}
        </h2>
        <p class="mt-0.5 text-[13px] text-muted">This project's builds push to the build registry with their own login and its apps pull with a read-only one; neither reaches another project's images.</p>
      </div>
      {#if st?.enabled}
        <button type="button" class="btn-outline h-8 shrink-0" disabled={!admin} title={admin ? 'New passwords for both logins' : 'Only an admin of the project rotates the logins'} onclick={() => (askOpen = true)}><Icon name="rotate" class="size-3.5" />Rotate</button>
      {/if}
    </div>

    {#if error}
      <ErrorState {error} retry={() => load()} compact class="mt-3" />
    {:else if !st.enabled}
      <p class="mt-3 flex gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />Builds and apps use the registry's shared logins: {st.reason}.</p>
    {:else}
      <dl class="mt-4 grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-[12.5px]">
        <dt class="text-muted">Registry</dt><dd class="mono truncate" title={st.host}>{st.host}</dd>
        <dt class="text-muted">Repositories</dt><dd class="mono truncate" title={st.repositories.join(', ')}>{st.repositories.join(', ')}</dd>
        {#if st.push_user}
          <dt class="text-muted">Builds push as</dt><dd class="mono truncate">{st.push_user}</dd>
          <dt class="text-muted">Apps pull as</dt><dd class="mono truncate">{st.pull_user} <span class="font-sans text-faint">(read-only)</span></dd>
          <dt class="text-muted">Passwords</dt><dd>{#if st.rotated}rotated <span title={when(st.rotated)}>{ago(st.rotated)}</span>{#if st.rotated_by}<span class="text-faint"> by {st.rotated_by}</span>{/if}{:else}set <span title={when(st.created)}>{ago(st.created)}</span>{/if}</dd>
        {:else}
          <dt class="text-muted">Logins</dt><dd class="text-faint">made at the project's first build or deploy</dd>
        {/if}
      </dl>
    {/if}
  </section>
{:else if !st}
  <div class="card mt-6 h-24 animate-pulse bg-surface-2" aria-busy="true"></div>
{/if}

<Modal bind:open={askOpen} title="Rotate the registry logins of {project}?">
  <p class="text-[13.5px] text-muted">Both logins get new passwords. Apps get the new pull password at once (used at their next image pull); a build running now cannot push and has to run again.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (askOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={rotate}>{busy ? 'Rotating…' : 'Rotate'}</button>
  {/snippet}
</Modal>
