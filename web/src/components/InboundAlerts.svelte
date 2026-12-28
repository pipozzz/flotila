<script>
  import { plural } from '../lib/plural.js'
  // Inbound alert endpoints (on-call): secret URLs where Alertmanager,
  // Grafana or any JSON sender posts alerts. A firing alert opens an
  // incident that pages the endpoint's policy; resolved resolves it. The
  // URL is shown once; the list shows the last payloads as received.
  import Skeleton from './Skeleton.svelte'
  import EmptyState from './EmptyState.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { when } from '../lib/oncall.js'

  let { policies = [] } = $props()
  let list = $state(null)
  let error = $state('')
  let busy = $state('')
  let formOpen = $state(false)
  let edit = $state(null)
  let f = $state({ project: '', name: '', format: 'alertmanager', policy: '' })
  let made = $state(null) // { id, format, url } once
  let madeOpen = $state(false)
  let del = $state(null)
  let delOpen = $state(false)
  let shown = $state({}) // id → payloads shown

  const formats = { alertmanager: 'Alertmanager', grafana: 'Grafana', generic: 'Generic JSON' }
  const adminProjects = $derived(fleet.projects.filter((p) => can.admin(p.name)).map((p) => p.name))
  const projPolicies = $derived(policies.filter((p) => p.project === f.project))

  async function load() {
    try { list = await api.inboundEndpoints(); error = '' } catch (e) { error = e }
  }
  load()
  const fullURL = (u) => (u.startsWith('/') ? location.origin + u : u)

  function openForm(e) {
    edit = e
    f = e
      ? { project: e.project, name: e.name, format: e.format, policy: e.policy }
      : { project: adminProjects[0] ?? '', name: '', format: 'alertmanager', policy: '' }
    formOpen = true
  }
  $effect(() => {
    if (formOpen && !edit && !projPolicies.some((p) => p.id === f.policy)) f.policy = projPolicies[0]?.id ?? ''
  })

  async function save(ev) {
    ev.preventDefault()
    busy = 'save'
    try {
      const r = await api.putInboundEndpoint(`${f.project}--${f.name.trim()}`, { format: f.format, policy: f.policy })
      formOpen = false
      if (r.url) {
        made = { id: r.endpoint.id, format: r.endpoint.format, url: fullURL(r.url) }
        madeOpen = true
      } else toast('Saved')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = '' }
  }
  async function remove() {
    busy = 'del'
    try { await api.deleteInboundEndpoint(del.id); toast(`Endpoint ${del.name} deleted`); await load() }
    catch (e) { toast(e.message, 'bad') } finally { busy = ''; delOpen = false }
  }
  const tone = (s) => (s >= 200 && s < 300 ? 'text-ok' : 'text-bad')

  function sample(format, url) {
    if (format === 'alertmanager')
      return `# alertmanager.yml\nreceivers:\n  - name: flotila\n    webhook_configs:\n      - url: ${url}\n        send_resolved: true\n        max_alerts: 100`
    if (format === 'grafana')
      return `Alerting → Contact points → New: integration "Webhook",\nURL ${url}, HTTP method POST.`
    return `curl -fsS -X POST -H 'Content-Type: application/json' "${url}" \\\n  -d '{"title":"Queue stuck","severity":"critical","dedup_key":"queue-mail","status":"firing"}'`
  }
</script>

<section class="mt-8" aria-labelledby="inb-h">
  <div class="flex flex-wrap items-center gap-3">
    <h2 id="inb-h" class="text-[15px] font-semibold">Inbound alerts</h2>
    {#if adminProjects.length}<button type="button" class="btn-outline ml-auto h-8 text-[12.5px]" onclick={() => openForm(null)}><Icon name="plus" class="size-3" />New endpoint</button>{/if}
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-2" />{/if}
  {#if !list}
    {#if !error}<Skeleton rows={1} h="h-12" class="mt-3" />{/if}
  {:else if !list.length}
    <EmptyState icon="send" title="No inbound alert endpoints yet" text="An endpoint takes alerts from Alertmanager, Grafana or any JSON sender: a firing alert opens an incident that pages a policy, resolved resolves it." doc="https://flotila.dev/guide/notifications#inbound-alerts" class="mt-3">
      {#snippet action()}{#if adminProjects.length}<button type="button" class="btn-primary" onclick={() => openForm(null)}><Icon name="plus" class="size-3.5" />New endpoint</button>{/if}{/snippet}
    </EmptyState>
  {:else}
    <ul class="card mt-3 divide-y divide-line">
      {#each list as e (e.id)}
        <li class="px-5 py-3.5">
          <div class="flex flex-wrap items-start gap-3">
            <div class="min-w-0 flex-1">
              <p class="text-[13.5px] font-semibold"><span class="font-normal text-muted">{e.project} /</span> {e.name} <span class="ml-1 rounded bg-surface-2 px-1.5 py-0.5 text-[11.5px] font-normal text-muted">{formats[e.format] ?? e.format}</span></p>
              <p class="mt-1 text-[12px] text-faint">
                pages {e.policy.replace(`${e.project}--`, '')} ·
                {#if e.last_used}last call {ago(e.last_used)} <span class={tone(e.last_status)}>{e.last_status}</span>{:else}never called{/if}
                {#if e.last_error}<span class="block max-w-xl truncate text-bad" title={e.last_error}>{e.last_error}</span>{/if}
              </p>
            </div>
            <div class="flex shrink-0 flex-wrap gap-1.5 max-sm:w-full">
              {#if e.recent?.length}<button type="button" class="btn-ghost h-8 text-[12.5px]" aria-expanded={!!shown[e.id]} onclick={() => (shown[e.id] = !shown[e.id])}><Icon name="list" class="size-3.5" />Payloads</button>{/if}
              {#if can.admin(e.project)}
                <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => openForm(e)}><Icon name="settings" class="size-3.5" />Edit</button>
                <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => { del = e; delOpen = true }}>Delete</button>
              {/if}
            </div>
          </div>
          {#if shown[e.id]}
            <ol class="mt-3 space-y-2">
              {#each e.recent as p, i (i)}
                <li class="rounded-lg border border-line px-3 py-2 text-[12.5px]">
                  <p class="text-muted">
                    <span class="tabular-nums text-faint">{when(p.time)}</span> ·
                    {plural(p.alerts, 'alert')} ({p.firing} firing, {p.resolved} resolved){#if p.opened}{' '}· {p.opened} opened{/if}{#if p.updated}{' '}· {p.updated} updated{/if}{#if p.closed}{' '}· {p.closed} resolved{/if}{#if p.dropped}{' '}· <span class="text-warn">{p.dropped} dropped</span>{/if}
                  </p>
                  {#if p.error}<p class="mt-0.5 text-bad">{p.error}</p>{/if}
                  {#if p.body}<pre class="mono mt-1.5 max-h-40 overflow-auto rounded bg-surface-2 px-2 py-1.5 text-[11.5px] leading-relaxed whitespace-pre-wrap break-all">{p.body}</pre>{/if}
                </li>
              {/each}
            </ol>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</section>

<Modal bind:open={formOpen} title={edit ? `Endpoint ${edit.name}` : 'New alert endpoint'}>
  <form id="inb-form" class="grid gap-4" onsubmit={save}>
    <div class="grid gap-4 sm:grid-cols-2">
      <Field label="Project" id="inb-proj">
        <select id="inb-proj" class="input" bind:value={f.project} disabled={!!edit}>
          {#each adminProjects as p (p)}<option value={p}>{p}</option>{/each}
        </select>
      </Field>
      <Field label="Name" id="inb-name">
        <input id="inb-name" class="input mono" bind:value={f.name} disabled={!!edit} placeholder="prometheus" required pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?" maxlength="30" />
      </Field>
    </div>
    <Field label="Sender" id="inb-format">
      <select id="inb-format" class="input" bind:value={f.format}>
        {#each Object.entries(formats) as [k, v] (k)}<option value={k}>{v}</option>{/each}
      </select>
    </Field>
    <Field label="Escalation policy" id="inb-pol" hint={projPolicies.length ? 'Paged when an alert fires.' : 'Make a policy in this project first.'}>
      <select id="inb-pol" class="input" bind:value={f.policy} required>
        {#each projPolicies as p (p.id)}<option value={p.id}>{p.name}</option>{/each}
      </select>
    </Field>
  </form>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (formOpen = false)}>Cancel</button>
    <button type="submit" form="inb-form" class="btn-primary" disabled={busy === 'save' || !f.policy}>{edit ? 'Save' : 'Create'}</button>
  {/snippet}
</Modal>

<Modal bind:open={madeOpen} wide title="Endpoint {made?.id?.replace('--', ' / ') ?? ''}">
  {#if made}
    <p class="text-[13.5px] text-muted">Shown only now: the URL is the secret. Put it in the sender's configuration.</p>
    <div class="mt-3 flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
      <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{made.url}</span><Copy text={made.url} />
    </div>
    <pre class="mono mt-3 overflow-x-auto rounded-lg bg-surface-2 px-3 py-2 text-[12px] leading-relaxed">{sample(made.format, made.url)}</pre>
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (madeOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Delete endpoint {del?.name ?? ''}?">
  <p class="text-[13.5px] text-muted">Its URL stops working at once. Incidents it opened stay open until resolved by hand.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" disabled={busy === 'del'} onclick={remove}>Delete</button>
  {/snippet}
</Modal>
