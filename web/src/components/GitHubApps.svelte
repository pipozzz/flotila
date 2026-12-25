<script>
  import { plural } from '../lib/plural.js'
  // GitHub App connections (admin): flotila creates the app on GitHub from a
  // manifest, the user installs it on accounts, and app forms then list its
  // repositories and branches. Pushes build, pull requests get previews,
  // builds show as commit statuses.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let gs = $state(null)
  let loadError = $state('')
  async function load() {
    try { gs = await api.githubApps(); loadError = '' } catch (e) { loadError = e }
  }
  load()

  let open = $state(false)
  let ed = $state({ name: 'github', org: '' })
  let tried = $state(false)
  let busy = $state(false)
  const errs = $derived({
    ...(!/^[a-z][a-z0-9-]{0,30}$/.test(ed.name) ? { name: 'Lowercase letters, digits and dashes.' } : {}),
    ...(ed.org && !/^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/.test(ed.org) ? { org: 'An organization login, e.g. acme.' } : {}),
  })
  function openNew() {
    const taken = new Set((gs ?? []).map((g) => g.name))
    ed = { name: taken.has('github') ? '' : 'github', org: '' }; tried = false; open = true
  }
  // GitHub creates the app from a form post with the manifest, then sends
  // the browser back to flotila, which stores the key and opens the install page.
  async function connect(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    busy = true
    try {
      const r = await api.createGitHubApp({ name: ed.name, org: ed.org.trim() })
      const f = document.createElement('form')
      f.method = 'post'; f.action = r.post_url
      const i = document.createElement('input')
      i.type = 'hidden'; i.name = 'manifest'; i.value = r.manifest
      f.append(i); document.body.append(f); f.submit()
    } catch (e) { toast(e.message, 'bad'); busy = false }
  }

  let delOpen = $state(false)
  let del = $state(null)
  async function doDelete() {
    try { await api.deleteGitHubApp(del.name); toast(`Removed ${del.name}`); delOpen = false; load() }
    catch (e) { toast(e.message, 'bad') }
  }
</script>

<section class="mt-10" aria-labelledby="h-gh">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-gh" class="text-[18px] font-semibold tracking-tight">GitHub</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">Connect a GitHub App: app forms list its repositories and branches, every push builds, pull requests get preview environments with a comment, and builds show on commits as statuses and as GitHub deployments of each environment. No tokens to copy.</p>
    </div>
    <button type="button" class="btn-ghost border border-line" onclick={openNew}><Icon name="plus" class="size-3.5" />Connect GitHub</button>
  </div>
  {#if loadError}<ErrorState error={loadError} retry={() => load()} compact class="mt-3" />{/if}
  <ul class="card mt-4 divide-y divide-line overflow-hidden" aria-busy={gs === null}>
    {#each gs ?? [] as g (g.name)}
      <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3.5">
        <span class="flex size-9 shrink-0 items-center justify-center rounded-xl bg-surface-2"><Icon name="branch" class="size-4" /></span>
        <div class="min-w-0 flex-1 basis-56">
          <p class="text-[13.5px] font-medium"><span class="mono">{g.name}</span>
            {#if g.pending}<span class="ml-2 rounded-full bg-warn/10 px-2 py-0.5 text-[11.5px] font-medium text-warn">Not finished</span>
            {:else if g.slug}<a class="ml-2 text-[12px] font-normal text-muted hover:text-ink" href={g.html_url} target="_blank" rel="noreferrer">{g.slug}<Icon name="external" class="ml-0.5 inline size-3" /></a>{/if}
          </p>
          <p class="mt-0.5 text-[12px] text-faint">
            {#if g.pending}Create the app on GitHub to finish, or start again.
            {:else if g.error}<span class="text-bad">{g.error}</span>
            {:else if !g.installations.length}Not installed anywhere yet: install it on an account to pick repositories.
            {:else}Installed on {#each g.installations as i, n (i.id)}{n ? ', ' : ''}<a class="text-muted hover:text-ink" href={i.url} target="_blank" rel="noreferrer">{i.account}</a>{/each}
              · {g.apps.length ? `${plural(g.apps.length, 'app')}` : 'no apps yet'}{/if}
          </p>
        </div>
        <div class="ml-auto flex items-center gap-1">
          {#if g.install_url}<a class="btn-ghost h-8 text-[12.5px]" href={g.install_url}><Icon name="plus" class="size-3.5" />Install</a>{/if}
          <button type="button" class="btn-ghost size-8 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {g.name}" title="Remove" onclick={() => { del = g; delOpen = true }}><Icon name="x" class="size-4" /></button>
        </div>
      </li>
    {:else}
      {#if gs === null}
        {#if !loadError}<li class="px-5 py-4"><Skeleton kind="lines" rows={2} /></li>{/if}
      {:else}
        <li class="px-5 py-8 text-center text-[13px] text-faint">Not connected. Git apps can still build from any https URL with a token and a webhook.</li>
      {/if}
    {/each}
  </ul>
</section>

<Modal bind:open title="Connect GitHub">
  {#snippet children()}
    <form id="gh-form" class="grid gap-4 text-ink" onsubmit={connect} novalidate>
      <p class="text-[13px] text-muted">flotila asks GitHub to create a private GitHub App for this cluster (read code, write commit statuses, deployments and pull request comments). GitHub shows it to you first; then install it on the accounts and repositories flotila may build.</p>
      <Field label="Name in flotila" id="gh-name" error={tried ? errs.name : ''} hint="Apps refer to the connection by it.">
        <input id="gh-name" class="input mono" bind:value={ed.name} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
      </Field>
      <Field label="Organization" id="gh-org" optional error={tried ? errs.org : ''} hint="Owner of the GitHub App. Empty: your personal account (it can still be installed on organizations).">
        <input id="gh-org" class="input mono" bind:value={ed.org} placeholder="acme" autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.org} />
      </Field>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="gh-form" class="btn-primary" disabled={busy}>{busy ? 'Opening GitHub…' : 'Continue on GitHub'}</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove {del?.name}?">
  <p>flotila forgets the app's key: its repositories stop building from pushes. Delete the app on GitHub too ({del?.slug ?? 'its settings page'}), so its webhook stops.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={doDelete}>Remove</button>
  {/snippet}
</Modal>
