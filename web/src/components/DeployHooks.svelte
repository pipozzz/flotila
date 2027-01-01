<script>
  // An app's deploy hooks: secret URLs that deploy it when POSTed to (an
  // image tag, a build of a git app, or a redeploy) or that a registry's
  // push webhook calls (Docker Hub, GitHub packages, Harbor, Quay,
  // generic). The token is shown once with setup hints per registry; the
  // list shows each hook's tag filter, whether calls must be signed, and
  // when it was last used and how it ended.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, git = false, follows = '' } = $props() // follows: source.from_app (hooks only redeploy)
  let list = $state(null)
  let error = $state('')
  let name = $state('')
  let busy = $state('')
  let made = $state(null) // { name, url } once
  let madeOpen = $state(false)
  let del = $state(null)
  let delOpen = $state(false)
  let tags = $state('')
  let signed = $state(false)
  let edit = $state(null) // { name, tags, secret: 'keep'|'new'|'remove', value }
  let editOpen = $state(false)
  let reg = $state('dockerhub')

  const splitTags = (t) => t.split(/[\s,]+/).filter(Boolean)
  const newSecret = () => Array.from(crypto.getRandomValues(new Uint8Array(20)), (b) => b.toString(16).padStart(2, '0')).join('')
  const sources = { api: 'API', dockerhub: 'Docker Hub', github: 'GitHub', harbor: 'Harbor', quay: 'Quay', generic: 'generic' }
  // Setup hints per registry: where its webhook is configured and what
  // flotila checks. Signed: only GitHub signs; Harbor sends the secret
  // as its auth header; the others cannot use a hook with a secret.
  const registries = [
    { key: 'dockerhub', label: 'Docker Hub', signs: false, hint: 'Repository → Webhooks → New webhook: paste the URL. Docker Hub cannot sign, so use a hook without a secret.' },
    { key: 'github', label: 'GitHub (GHCR)', signs: true, hint: 'Repository or organization → Settings → Webhooks → Add webhook: the URL, content type application/json, the secret, and the event "Packages" (or "Registry packages"). The package must be linked to the repository.' },
    { key: 'harbor', label: 'Harbor', signs: true, hint: 'Project → Webhooks → New webhook: notify type http, event "Artifact pushed", the URL, and the secret as the auth header (Bearer <secret>).' },
    { key: 'quay', label: 'Quay', signs: false, hint: 'Repository → Settings → Create notification: event "Push to repository", "Webhook POST" to the URL. Quay cannot sign, so use a hook without a secret.' },
    { key: 'generic', label: 'Generic', signs: true, hint: 'POST {"image": "registry/repo", "tag": "v1"} (or "digest"). With a secret, sign the body: X-Hub-Signature-256: sha256=<HMAC-SHA256 hex>.' },
  ]

  async function load() {
    try { list = await api.deployHooks(id); error = '' } catch (e) { error = e }
  }
  load()
  const fullURL = (u) => (u.startsWith('/') ? location.origin + u : u)

  async function create(ev) {
    ev.preventDefault()
    busy = 'new'
    try {
      const secret = signed ? newSecret() : ''
      const r = await api.createDeployHook(id, { name: name.trim(), tags: splitTags(tags), ...(secret ? { secret } : {}) })
      made = { name: r.hook.name, url: fullURL(r.url), secret, tags: r.hook.tags ?? [] }
      madeOpen = true
      name = ''; tags = ''; signed = false
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function remove() {
    busy = 'del'
    try { await api.deleteDeployHook(id, del.name); toast(`Deploy hook ${del.name} deleted`); await load() }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delOpen = false }
  }
  function openEdit(h) {
    edit = { name: h.name, tags: (h.tags ?? []).join(' '), signed: !!h.signed, secret: 'keep', value: '' }
    editOpen = true
  }
  async function save(ev) {
    ev.preventDefault()
    busy = 'edit'
    try {
      const body = { tags: splitTags(edit.tags) }
      if (edit.secret === 'new') { edit.value = newSecret(); body.secret = edit.value }
      if (edit.secret === 'remove') body.secret = ''
      await api.patchDeployHook(id, edit.name, body)
      toast(`Deploy hook ${edit.name} saved`)
      await load()
      if (edit.secret !== 'new') editOpen = false
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  const tone = (s) => (s >= 200 && s < 300 ? 'text-ok' : s === 202 ? 'text-warn' : 'text-bad')
</script>

<section class="card p-5" aria-labelledby="hooks-h">
  <h2 id="hooks-h" class="text-[14px] font-semibold">Deploy hooks</h2>
  <p class="mt-1 text-xs text-faint">
    Secret URLs for CI or a cron elsewhere: a POST {follows ? `redeploys it (its images are the builds of ${follows})` : git ? 'builds the branch (or ?ref=) and deploys it' : 'with ?tag= deploys that image tag; without one it redeploys'}.
    {#if !git && !follows}A registry's push webhook (Docker Hub, GitHub packages, Harbor, Quay) deploys the pushed tag when the repository is the app's image.{/if}
    Approvals, freezes and policies apply.
  </p>
  {#if error}<ErrorState error={error} retry={() => load()} what="the deploy hooks" compact class="mt-2" />{/if}
  <ul class="mt-3 divide-y divide-line rounded-lg border border-line" aria-busy={list === null}>
    {#if list === null}
      {#if error}<li class="px-3 py-2 text-[12.5px] text-faint">Not loaded.</li>{:else}<li class="h-10 animate-pulse bg-surface-2"></li>{/if}
    {:else}
      {#each list as h (h.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-[12.5px]">
          <span class="mono font-medium text-ink">{h.name}</span>
          <span class="text-faint">{h.by ?? ''} {ago(h.created)}</span>
          {#each h.tags ?? [] as t (t)}<span class="chip mono !text-[11px]" title="Deploys only tags matching this glob">{t}</span>{/each}
          {#if h.signed}<span class="chip !text-[11px]" title="Calls must be signed with the hook's secret"><Icon name="lock" class="size-3" />signed</span>{/if}
          <span class="ml-auto min-w-0 max-w-full text-muted">
            {#if h.last_used}
              {h.last_action}{#if h.last_source && h.last_source !== 'api'}{' '}<span class="text-faint">from {sources[h.last_source] ?? h.last_source}</span>{/if} <span class={tone(h.last_status)}>{h.last_status}</span> {ago(h.last_used)}
              {#if h.last_error}<span class="block max-w-80 truncate text-bad" title={h.last_error}>{h.last_error}</span>{/if}
            {:else}never used{/if}
          </span>
          {#if can.deploy(id)}
            <button type="button" class="btn-ghost size-7 px-0" aria-label="Edit deploy hook {h.name}" onclick={() => openEdit(h)}><Icon name="settings" class="size-3.5" /></button>
            <button type="button" class="btn-ghost size-7 px-0" aria-label="Delete deploy hook {h.name}" onclick={() => { del = h; delOpen = true }}><Icon name="x" class="size-3.5" /></button>
          {/if}
        </li>
      {:else}
        <li class="px-3 py-2.5 text-[12.5px] text-faint">No deploy hooks.</li>
      {/each}
    {/if}
  </ul>
  {#if can.deploy(id)}
    <form class="mt-2 flex flex-wrap items-center gap-2" onsubmit={create}>
      <label class="sr-only" for="hook-name">Name of a new deploy hook</label>
      <input id="hook-name" class="input mono h-8 w-48" bind:value={name} placeholder="ci" maxlength="40" pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?" autocomplete="off" />
      {#if !git}
        <label class="sr-only" for="hook-tags">Tag filter (globs)</label>
        <input id="hook-tags" class="input mono h-8 w-56" bind:value={tags} placeholder="tags: v* (optional)" autocomplete="off" title="Space-separated globs; the hook deploys only matching tags" />
      {/if}
      <label class="flex items-center gap-1.5 text-[12.5px] text-muted" title="Calls must carry X-Hub-Signature-256 (GitHub) or the secret as Authorization (Harbor)">
        <input type="checkbox" class="accent-[var(--color-accent)]" bind:checked={signed} />Require a signature
      </label>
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
    {#if made.secret}
      <p class="mt-3 text-[13px] text-muted">The secret, shown only now: calls must be signed with it.</p>
      <div class="mt-1 flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
        <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{made.secret}</span><Copy text={made.secret} />
      </div>
    {/if}
    {#if made.secret}
      <pre class="mono mt-3 overflow-x-auto rounded-lg bg-surface-2 px-3 py-2 text-[12px] leading-relaxed">{`body='{"tag":"v1.2.3"}'
sig=$(printf %s "$body" | openssl dgst -sha256 -hmac "$HOOK_SECRET" | cut -d' ' -f2)
curl -fsS -X POST -H "X-Hub-Signature-256: sha256=$sig" -H 'Content-Type: application/json' -d "$body" "$HOOK_URL"`}</pre>
    {:else}
      <pre class="mono mt-3 overflow-x-auto rounded-lg bg-surface-2 px-3 py-2 text-[12px] leading-relaxed">{follows
        ? `curl -fsS -X POST "$HOOK_URL"                # redeploy`
        : git
        ? `curl -fsS -X POST "$HOOK_URL"                # build the branch\ncurl -fsS -X POST "$HOOK_URL?ref=v1.2.3"     # a tag or commit`
        : `curl -fsS -X POST "$HOOK_URL?tag=v1.2.3"     # deploy that tag\ncurl -fsS -X POST "$HOOK_URL"                # redeploy`}</pre>
    {/if}
    {#if !git && !follows}
      <h3 class="mt-4 text-[13px] font-semibold">From a registry</h3>
      <div class="mt-2 flex flex-wrap gap-1" role="tablist" aria-label="Registry">
        {#each registries as g (g.key)}
          <button type="button" role="tab" aria-selected={reg === g.key} class="rounded-md px-2.5 py-1 text-[12.5px] {reg === g.key ? 'bg-surface-2 font-medium' : 'text-muted hover:text-fg'}" onclick={() => (reg = g.key)}>{g.label}</button>
        {/each}
      </div>
      {#each registries.filter((g) => g.key === reg) as g (g.key)}
        <div role="tabpanel" class="mt-2 rounded-lg border border-line px-3 py-2.5 text-[12.5px] text-muted">
          <p>{g.hint}</p>
          <p class="mt-1.5">Webhook URL: <span class="mono break-all text-ink">{made.url}</span></p>
          {#if made.secret && !g.signs}<p class="mt-1.5 text-warn">This hook requires a signature, which {g.label} cannot send: make one without a secret for it.</p>{/if}
          <p class="mt-1.5 text-faint">The pushed repository must be the app's image{made.tags.length ? `; only tags matching ${made.tags.join(', ')} deploy` : ''}. Other events are answered 200 and ignored.</p>
        </div>
      {/each}
    {/if}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (madeOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={editOpen} title="Deploy hook {edit?.name ?? ''}">
  {#if edit}
    <form id="hook-edit" class="grid gap-3" onsubmit={save}>
      {#if !git}
        <label class="grid gap-1 text-[13px]">
          <span class="font-medium">Tags</span>
          <input class="input mono h-8" bind:value={edit.tags} placeholder="v* 1.*.*" autocomplete="off" />
          <span class="text-[12px] text-faint">Space-separated globs; the hook deploys only matching tags (empty: any tag).</span>
        </label>
      {/if}
      <fieldset class="grid gap-1 text-[13px]">
        <legend class="font-medium">Signing secret</legend>
        <label class="flex items-center gap-2"><input type="radio" bind:group={edit.secret} value="keep" />{edit.signed ? 'Keep the secret' : 'No secret'}</label>
        <label class="flex items-center gap-2"><input type="radio" bind:group={edit.secret} value="new" />{edit.signed ? 'Generate a new secret' : 'Generate a secret'}</label>
        {#if edit.signed}<label class="flex items-center gap-2"><input type="radio" bind:group={edit.secret} value="remove" />Remove the secret (unsigned calls work)</label>{/if}
      </fieldset>
      {#if edit.value}
        <p class="text-[13px] text-muted">The new secret, shown only now:</p>
        <div class="flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
          <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{edit.value}</span><Copy text={edit.value} />
        </div>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    {#if edit?.value}
      <button type="button" class="btn-primary" onclick={() => (editOpen = false)}>Done</button>
    {:else}
      <button type="button" class="btn-ghost" onclick={() => (editOpen = false)}>Cancel</button>
      <button type="submit" form="hook-edit" class="btn-primary" disabled={busy === 'edit'}>Save</button>
    {/if}
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete deploy hook {del?.name ?? ''}?">
  <p class="text-[13.5px] text-muted">Its URL stops working at once.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy === 'del'} onclick={remove}>Delete</button>
  {/snippet}
</Modal>
