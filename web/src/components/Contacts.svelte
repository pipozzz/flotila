<script>
  // The caller's on-call contact methods (GET/PUT /api/me/contacts): how
  // escalation policies reach them. Stored URLs and tokens are not shown;
  // left empty they are kept.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  const kinds = [['email', 'Email'], ['slack', 'Slack'], ['discord', 'Discord'], ['teams', 'Microsoft Teams'], ['telegram', 'Telegram'], ['ntfy', 'ntfy'], ['webhook', 'Webhook']]
  let list = $state(null)
  let error = $state(null)
  let saving = $state(false)
  let testing = $state(false)
  const toForm = (c) => ({ kind: c.kind, to: c.to?.[0] ?? '', via: c.via ?? '', chat: c.chat ?? '', topic: c.topic ?? '', url: c.kind === 'ntfy' ? (c.url ?? '') : '', token: '', url_set: !!c.url_set })
  // A failed load leaves list null: saving an empty list would remove them.
  const load = () => api.myContacts().then((cs) => { list = cs.map(toForm); error = null }).catch((e) => { error = e })
  load()

  function body() {
    return list.map((c) => {
      switch (c.kind) {
        case 'email': return { kind: 'email', to: [c.to.trim()], via: c.via.trim() }
        case 'telegram': return { kind: 'telegram', token: c.token.trim(), chat: c.chat.trim() }
        case 'ntfy': return { kind: 'ntfy', url: c.url.trim(), topic: c.topic.trim() }
        default: return { kind: c.kind, url: c.url.trim() }
      }
    })
  }
  async function save(ev) {
    ev.preventDefault()
    saving = true
    try { list = (await api.putMyContacts(body())).map(toForm); toast('Contact methods saved') } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
  async function test() {
    testing = true
    try {
      const r = await api.testMyContacts()
      r.errors?.length ? toast(r.errors.join('; '), 'bad') : toast('Test page sent to every contact method.')
    } catch (e) { toast(e.message, 'bad') } finally { testing = false }
  }
</script>

<form class="card mt-6 p-6" onsubmit={save} novalidate aria-labelledby="h-contacts">
  <h2 id="h-contacts" class="text-[15px] font-semibold">On-call contact methods</h2>
  <p class="mt-1 text-[13px] text-muted">Where <a class="text-accent hover:underline" href={href.oncall()}>escalation policies</a> page you when you are on call. Up to 5; each one gets every page.</p>
  {#if error}<ErrorState {error} retry={load} what="your contact methods" compact class="mt-3" />
  {:else if !list}<Skeleton kind="lines" rows={2} class="mt-4" />{/if}
  {#if list}
    <div class="mt-4 grid gap-3">
      {#each list as c, i (i)}
        <div class="grid gap-3 rounded-xl border border-line p-4 sm:grid-cols-[10rem_1fr_auto] sm:items-end">
          <Field label="Kind" id="ct-kind-{i}">
            <select id="ct-kind-{i}" class="input" bind:value={c.kind} onchange={() => (c.url_set = false)}>
              {#each kinds as [v, l] (v)}<option value={v}>{l}</option>{/each}
            </select>
          </Field>
          <div class="grid gap-3 sm:grid-cols-2">
            {#if c.kind === 'email'}
              <Field label="Address" id="ct-to-{i}"><input id="ct-to-{i}" class="input" type="email" bind:value={c.to} placeholder="you@example.com" /></Field>
              <Field label="Sent through" id="ct-via-{i}" hint="An email channel whose SMTP server sends it."><input id="ct-via-{i}" class="input mono" bind:value={c.via} placeholder="ops-mail" /></Field>
            {:else if c.kind === 'telegram'}
              <Field label="Bot token" id="ct-tok-{i}"><input id="ct-tok-{i}" class="input mono" bind:value={c.token} placeholder={c.url_set ? 'stored: leave empty to keep' : '123456:ABC…'} /></Field>
              <Field label="Chat ID" id="ct-chat-{i}"><input id="ct-chat-{i}" class="input mono" bind:value={c.chat} /></Field>
            {:else if c.kind === 'ntfy'}
              <Field label="Server" id="ct-url-{i}"><input id="ct-url-{i}" class="input mono" bind:value={c.url} placeholder="https://ntfy.sh" /></Field>
              <Field label="Topic" id="ct-topic-{i}"><input id="ct-topic-{i}" class="input mono" bind:value={c.topic} /></Field>
            {:else}
              <div class="sm:col-span-2"><Field label="Webhook URL" id="ct-url-{i}"><input id="ct-url-{i}" class="input mono" bind:value={c.url} placeholder={c.url_set ? 'stored: leave empty to keep' : 'https://…'} /></Field></div>
            {/if}
          </div>
          <button type="button" class="btn-ghost h-9 px-2 text-bad" aria-label="Remove contact method {i + 1}" onclick={() => list.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
        </div>
      {:else}
        <p class="text-[13px] text-faint">None yet: pages for you go nowhere.</p>
      {/each}
    </div>
    <div class="mt-4 flex flex-wrap items-center gap-2">
      {#if list.length < 5}<button type="button" class="btn-outline h-9 text-[12.5px]" onclick={() => list.push(toForm({ kind: 'email' }))}><Icon name="plus" class="size-3" />Add</button>{/if}
      <span class="flex-1"></span>
      <button type="button" class="btn-ghost h-9 text-[12.5px]" disabled={testing} onclick={test}><Icon name="bell" class="size-3.5" />{testing ? 'Sending…' : 'Send a test'}</button>
      <button class="btn-primary h-9" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  {/if}
</form>
