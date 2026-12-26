<script>
  // Git over SSH (#832): the app's deploy key (public half; the private
  // half never leaves the build job's variable), where the git host
  // takes it, and the host key pinned at the first fetch or given in
  // source.known_hosts. A deployer rotates the key or pins the host's key
  // again after it changed on purpose.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import Modal from './Modal.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { deployKeySteps } from '../lib/deploykeys.js'

  let { id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let busy = $state(false)
  let confirm = $state('') // 'rotate' | 'pin'
  let open = $state(false)

  const load = () => api.deployKey(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => { id; load() })
  const steps = $derived(v ? deployKeySteps(v.repo) : null)

  async function act(action) {
    busy = true
    try {
      const before = v?.host_keys?.[0]?.fingerprint
      v = await api.deployKeyAction(id, action)
      open = false
      if (action === 'rotate') toast('New deploy key: add it to the git host before the next build, then remove the old one there')
      else toast(v.host_keys?.[0]?.fingerprint === before ? 'The host still presents the pinned key' : `Pinned ${v.host_keys?.[0]?.fingerprint ?? 'the host key'}: compare it with your git host's`)
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  function ask(a) { confirm = a; open = true }
</script>

{#if v === null || v.ssh}
<section class="card overflow-hidden {cls}" aria-labelledby="h-dkey-{id}">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
    <h2 id="h-dkey-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="key" class="size-4 text-muted" />Deploy key<HelpLink key="app.deployKey" /></h2>
    {#if v?.fingerprint}<span class="mono text-[12px] text-faint" title="The deploy key's SHA256 fingerprint">{v.fingerprint}</span>{/if}
    {#if v?.public_key && can.deploy(id)}
      <button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" disabled={busy} onclick={() => ask('rotate')}><Icon name="rotate" class="size-3" />Rotate</button>
    {/if}
  </div>
  {#if error}<ErrorState {error} retry={load} what="the deploy key" compact class="m-3" />{/if}
  {#if v === null}
    {#if !error}<Skeleton rows={2} h="h-8" class="m-4" />{/if}
  {:else if !v.public_key}
    <p class="px-5 py-3 text-[13px] text-faint">No deploy key yet: saving the app makes one.</p>
  {:else}
    <div class="space-y-3 px-5 py-4 text-[13px]">
      <p class="text-muted">Builds clone <span class="mono">{v.repo}</span> over SSH with this key. Add it to the repository with read access on {steps.host}: {steps.steps}</p>
      <div class="flex items-start gap-2 rounded-lg border border-line bg-surface-2 px-3 py-2">
        <span class="mono min-w-0 flex-1 break-all text-[12px]" aria-label="Public deploy key">{v.public_key}</span>
        <Copy text={v.public_key} label="Copy the public key" />
      </div>
      {#if v.created}<p class="text-[12px] text-faint">Created {ago(v.created)}. The private half stays in the build job's own variable; flotila never shows it.</p>{/if}
    </div>
    <div class="border-t border-line px-5 py-3 text-[13px]">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span class="font-medium">Host key of <span class="mono">{v.host}</span></span>
        {#if v.pinned === 'given'}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted">from known_hosts</span>
        {:else if v.pinned === 'first_fetch'}<span class="rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted">pinned at the first fetch</span>
        {:else}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[11px] font-semibold text-warn">not pinned yet</span>{/if}
        {#if v.pinned !== 'given' && can.deploy(id)}
          <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px]" disabled={busy} onclick={() => ask('pin')}><Icon name="fingerprint" class="size-3" />{v.pinned ? 'Pin again' : 'Pin now'}</button>
        {/if}
      </div>
      {#if v.host_keys?.length}
        <ul class="mt-2 space-y-1">
          {#each v.host_keys as k, i (i)}
            <li class="flex flex-wrap gap-x-3 text-[12.5px]"><span class="mono text-muted">{k.type}</span><span class="mono break-all">{k.fingerprint}</span></li>
          {/each}
        </ul>
        <p class="mt-2 text-[12px] text-faint">Compare it with the fingerprint your git host publishes. Builds check it strictly: a host that presents another key fails the build.{#if v.pinned === 'given' && can.deploy(id)} Change it under <a class="text-accent hover:underline" href={href.editApp(id, 'source')}>Source</a>.{/if}</p>
      {:else}
        <p class="mt-1 text-[12px] text-faint">The next build (or Pin now) connects once and pins the key the host presents; or give the host's keys in the app's source settings (ssh-keyscan).</p>
      {/if}
    </div>
  {/if}
</section>
{/if}

<Modal bind:open title={confirm === 'rotate' ? 'Rotate the deploy key?' : 'Pin the host key again?'}>
  {#if confirm === 'rotate'}
    <p class="text-[13.5px] text-muted">A new key replaces this one at once: builds fail until you add the new public key to the git host. Remove the old key there afterwards.</p>
  {:else}
    <p class="text-[13.5px] text-muted">flotila connects to <span class="mono">{v?.host}</span> and trusts the key it presents now. Do this only when the host's key changed on purpose (ask its admin): otherwise someone may be intercepting the connection.</p>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={() => act(confirm)}>{confirm === 'rotate' ? 'Rotate' : 'Pin'}</button>
  {/snippet}
</Modal>
