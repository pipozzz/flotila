<script>
  // New project (admin): name, environments, description.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import ShowAsCode from './ShowAsCode.svelte'
  import Field from './form/Field.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { fleet, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { nameError, segRe } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let open = $state(false)
  let name = $state('')
  let envs = $state(['production', 'staging'])
  let desc = $state('')
  let tried = $state(false)
  let busy = $state(false)
  const errs = $derived({
    name: nameError(name, 'Project name') || (fleet.projects.some((p) => p.name === name) ? 'This project exists.' : ''),
    envs: envs.length ? '' : 'At least one environment.',
  })
  function start() { name = ''; envs = ['production', 'staging']; desc = ''; tried = false; open = true }
  async function save(e) {
    e?.preventDefault()
    tried = true
    if (errs.name || errs.envs) return
    busy = true
    try {
      await api.putProject(name, { description: desc.trim(), environments: envs })
      await refresh()
      toast(`Project ${name} created`)
      open = false
      go(href.env(name, envs[0]))
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<button type="button" class="btn-outline h-8 text-[12.5px]" onclick={start}><Icon name="plus" class="size-3.5" />New project</button>

<Modal bind:open title="New project">
  {#snippet children()}
    <form id="np-form" class="grid gap-4 text-ink" onsubmit={save} novalidate>
      <Field label="Name" id="np-name" error={tried ? errs.name : ''} hint="Part of every app's address, e.g. shop.">
        <!-- svelte-ignore a11y_autofocus -->
        <input id="np-name" class="input mono" bind:value={name} placeholder="shop" autocomplete="off" autofocus aria-invalid={tried && !!errs.name} />
      </Field>
      <Field label="Environments" id="np-envs" error={tried ? errs.envs : ''} hint="Enter or comma adds one. The first opens by default.">
        <TagInput id="np-envs" bind:values={envs} mono placeholder="qa" validate={(v) => (segRe.test(v) ? '' : 'Lowercase letters, digits and dashes.')} />
      </Field>
      <Field label="Description" id="np-desc" optional>
        <input id="np-desc" class="input" bind:value={desc} maxlength="200" placeholder="What runs here?" />
      </Field>
    </form>
  {/snippet}
  {#snippet footer()}
    <ShowAsCode kind="project" id={() => name} spec={() => ({ description: desc.trim(), environments: envs })} class="btn-ghost mr-auto" />
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="np-form" class="btn-primary" disabled={busy}>{busy ? 'Creating…' : 'Create project'}</button>
  {/snippet}
</Modal>
