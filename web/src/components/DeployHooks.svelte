<script>
  // An app's deploy hooks: secret URLs that deploy it when POSTed to (an
  // image tag, a build of a git app, or a redeploy). The token is shown
  // once; the list shows when each was last used and how it ended.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, git = false } = $props()
  let list = $state(null)
  let error = $state('')
  let name = $state('')
  let busy = $state('')
  let made = $state(null) // { name, url } once
  let madeOpen = $state(false)
  let del = $state(null)
  let delOpen = $state(false)

  async function load() {
    try { list = await api.deployHooks(id); error = '' } catch (e) { error = e.message; list ??= [] }
  }
  load()
  const fullURL = (u) => (u.startsWith('/') ? location.origin + u : u)

  async function create(ev) {
    ev.preventDefault()
    busy = 'new'
    try {
      const r = await api.createDeployHook(id, { name: name.trim() })
      made = { name: r.hook.name, url: fullURL(r.url) }
      madeOpen = true
      name = ''
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function remove() {
    busy = 'del'
    try { await api.deleteDeployHook(id, del.name); toast(`Deploy hook ${del.name} deleted`); await load() }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delOpen = false }
  }
  const tone = (s) => (s >= 200 && s < 300 ? 'text-ok' : s === 202 ? 'text-warn' : 'text-bad')
</script>

<section class="card p-5" aria-labelledby="hooks-h">
  <h2 id="hooks-h" class="text-[14px] font-semibold">Deploy hooks</h2>
  <p class="mt-1 text-xs text-faint">
    Secret URLs for CI or a cron elsewhere: a POST {git ? 'builds the branch (or ?ref=) and deploys it' : 'with ?tag= deploys that image tag; without one it redeploys'}.
    Approvals, freezes and policies apply.
  </p>
  {#if error}<p class="mt-2 text-[12.5px] text-bad">{error}</p>{/if}
  <ul class="mt-3 divide-y divide-line rounded-lg border border-line" aria-busy={list === null}>
    {#if list === null}
      <li class="h-10 animate-pulse bg-surface-2"></li>
    {:else}
      {#each list as h (h.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-[12.5px]">
          <span class="mono font-medium text-ink">{h.name}</span>
          <span class="text-faint">{h.by ?? ''} {ago(h.created)}</span>
          <span class="ml-auto text-muted">
            {#if h.last_used}
              {h.last_action} <span class={tone(h.last_status)}>{h.last_status}</span> {ago(h.last_used)}
              {#if h.last_error}<span class="block max-w-80 truncate text-bad" title={h.last_error}>{h.last_error}</span>{/if}
            {:else}never used{/if}
          </span>
          {#if can.deploy(id)}
            <button type="button" class="btn-ghost size-7 px-0" aria-label="Delete deploy hook {h.name}" onclick={() => { del = h; delOpen = true }}><Icon name="x" class="size-3.5" /></button>
          {/if}
        </li>
      {:else}
        <li class="px-3 py-2.5 text-[12.5px] text-faint">No deploy hooks.</li>
      {/each}
    {/if}
  </ul>
  {#if can.deploy(id)}
    <form class="mt-2 flex gap-2" onsubmit={create}>
      <label class="sr-only" for="hook-name">Name of a new deploy hook</label>
      <input id="hook-name" class="input mono h-8 w-48" bind:value={name} placeholder="ci" maxlength="40" pattern="[a-z0-9]([a-z0-9-]*[a-z0-9])?" autocomplete="off" />
      <button type="submit" class="btn-outline h-8 text-[12.5px]" disabled={busy === 'new' || !name.trim()}><Icon name="plus" class="size-3.5" />New hook</button>
    </form>
  {/if}
</section>

<Modal bind:open={madeOpen} wide title="Deploy hook {made?.name ?? ''}">
  {#if made}
    <p class="text-[13.5px] text-muted">Shown only now: the URL is the secret. Store it in your CI's secrets.</p>
    <div class="mt-3 flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
      <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{made.url}</span><Copy text={made.url} />
    </div>
    <pre class="mono mt-3 overflow-x-auto rounded-lg bg-surface-2 px-3 py-2 text-[12px] leading-relaxed">{git
      ? `curl -fsS -X POST "$HOOK_URL"                # build the branch\ncurl -fsS -X POST "$HOOK_URL?ref=v1.2.3"     # a tag or commit`
      : `curl -fsS -X POST "$HOOK_URL?tag=v1.2.3"     # deploy that tag\ncurl -fsS -X POST "$HOOK_URL"                # redeploy`}</pre>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (madeOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete deploy hook {del?.name ?? ''}?">
  <p class="text-[13.5px] text-muted">Its URL stops working at once.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy === 'del'} onclick={remove}>Delete</button>
  {/snippet}
</Modal>
