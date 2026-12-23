<script>
  // Project settings: status badges, public SVG images for READMEs (an
  // app's deploy state or version, a check's uptime, a status page's
  // state). The URL holds the token and is shown once, with Markdown and
  // HTML to paste; a badge shows only its label and value.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = await api.badges(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  const metrics = {
    app: [['status', 'Deploy state'], ['version', 'Version (image tag)']],
    check: [['30d', 'Uptime, 30 days'], ['7d', 'Uptime, 7 days'], ['90d', 'Uptime, 90 days'], ['24h', 'Uptime, 24 hours'], ['status', 'Up or down']],
    page: [['status', 'Overall state']],
  }
  const kinds = [['app', 'App'], ['check', 'Uptime check'], ['page', 'Status page']]
  const defaultLabel = (k, m) => (k === 'app' ? (m === 'version' ? 'version' : 'deploy') : k === 'check' ? (m === 'status' ? 'check' : `uptime ${m}`) : 'status')

  let checks = $state([])
  let pages = $state([])
  let open = $state(false)
  let kind = $state('app')
  let target = $state('')
  let metric = $state('status')
  let label = $state('')
  let busy = $state(false)
  const targets = $derived(kind === 'app' ? fleet.apps.filter((a) => a.project === project).map((a) => [a.id, `${a.environment} / ${a.name}`])
    : kind === 'check' ? checks.filter((c) => c.project === project).map((c) => [c.id, c.name])
      : pages.filter((x) => x.project === project).map((x) => [x.name, x.title || x.name]))
  $effect(() => { kind; metric = metrics[kind][0][0]; target = '' })
  $effect(() => { if (!target && targets.length) target = targets[0][0] })

  async function start() {
    kind = 'app'; label = ''; open = true
    try { [checks, pages] = await Promise.all([api.checks(), api.statusPages()]) } catch { checks = []; pages = [] }
  }

  let made = $state(null) // { badge, url } once
  let madeOpen = $state(false)
  const fullURL = (u) => (u.startsWith('/') ? location.origin + u : u)
  const md = $derived(made ? `![${made.badge.label}](${made.url})` : '')
  const htmlTag = $derived(made ? `<img src="${made.url}" alt="${made.badge.label.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c])}">` : '')

  async function create(e) {
    e.preventDefault()
    if (!target) return
    busy = true
    try {
      const r = await api.createBadge(project, { kind, target, metric, label: label.trim() })
      made = { badge: r.badge, url: fullURL(r.url) }
      madeOpen = true
      open = false
      load()
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = false }
  }
  let del = $state(null)
  let delOpen = $state(false)
  async function remove() {
    try { await api.deleteBadge(project, del.id); toast(`Badge ${del.label} revoked`); load() } catch (e) { toast(e.message, 'bad') } finally { delOpen = false }
  }
  const what = (b) => `${kinds.find(([k]) => k === b.kind)?.[1] ?? b.kind} ${b.target} · ${metrics[b.kind]?.find(([m]) => m === b.metric)?.[1] ?? b.metric}`
</script>

{#snippet pill(b)}
  <span class="inline-flex h-5 overflow-hidden rounded-[3px] text-[11px] leading-5 text-white" style="font-family: Verdana, Geneva, 'DejaVu Sans', sans-serif" role="img" aria-label="{b.label}: {b.value ?? ''}">
    <span class="bg-[#555] px-1.5">{b.label}</span><span class="px-1.5" style="background: {b.color ?? '#9f9f9f'}">{b.value ?? '…'}</span>
  </span>
{/snippet}

<section class="card mt-6 p-5" aria-labelledby="h-badges">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="check" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-badges" class="text-[15px] font-semibold">Status badges</h2>
      <p class="mt-0.5 text-[13px] text-muted">Images for a README or wiki: an app's deploy state or version, a check's uptime, a status page's state. Anyone with the URL sees the label and the value, nothing else; revoke a badge to turn its URL grey.</p>
    </div>
    {#if can.admin(project) && !open}<button type="button" class="btn-outline h-8 shrink-0" onclick={start}><Icon name="plus" class="size-3.5" />New badge</button>{/if}
  </div>

  {#if error}<ErrorState error={error} retry={() => load()} compact class="mt-3" />{/if}
  {#if list?.length}
    <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
      {#each list as b (b.id)}
        <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
          {@render pill(b)}
          <div class="min-w-0 flex-1">
            <p class="truncate text-[12.5px] text-muted">{what(b)}</p>
            <p class="text-[12px] text-faint">{b.by ?? ''} {ago(b.created)}</p>
          </div>
          {#if can.admin(project)}<button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" onclick={() => { del = b; delOpen = true }} aria-label="Revoke the badge {b.label} ({what(b)})"><Icon name="x" class="size-3.5" />Revoke</button>{/if}
        </li>
      {/each}
    </ul>
  {:else if list && !open}
    <p class="mt-4 text-[13px] text-muted">No badges.</p>
  {/if}

  {#if open}
    <form class="mt-5 grid animate-rise gap-4 rounded-lg border border-line p-4" onsubmit={create} novalidate>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Shows" id="bd-kind"><select id="bd-kind" class="input" bind:value={kind}>{#each kinds as [k, t] (k)}<option value={k}>{t}</option>{/each}</select></Field>
        <Field label={kinds.find(([k]) => k === kind)[1]} id="bd-target" error={targets.length ? '' : `No ${kind === 'app' ? 'apps' : kind === 'check' ? 'uptime checks' : 'status pages'} in this project.`}>
          <select id="bd-target" class="input mono" bind:value={target} disabled={!targets.length}>{#each targets as [v, t] (v)}<option value={v}>{t}</option>{/each}</select>
        </Field>
        <Field label="Value" id="bd-metric"><select id="bd-metric" class="input" bind:value={metric}>{#each metrics[kind] as [m, t] (m)}<option value={m}>{t}</option>{/each}</select></Field>
        <Field label="Label" id="bd-label" hint="The only text shown besides the value; no app or check names unless you write them here."><input id="bd-label" class="input" bind:value={label} maxlength="40" placeholder={defaultLabel(kind, metric)} /></Field>
      </div>
      <div class="flex items-center gap-3">
        <span class="text-[12px] text-faint">Preview</span>
        {@render pill({ label: label.trim() || defaultLabel(kind, metric), value: kind === 'check' && metric !== 'status' ? '99.95%' : kind === 'app' ? (metric === 'version' ? '1.4.2' : 'running') : kind === 'page' ? 'operational' : 'up', color: '#4c1' })}
        <div class="ml-auto flex gap-2">
          <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
          <button class="btn-primary" disabled={busy || !target}>{busy ? 'Creating…' : 'Create badge'}</button>
        </div>
      </div>
    </form>
  {/if}
</section>

<Modal bind:open={madeOpen} wide title="Badge {made?.badge.label ?? ''}">
  {#if made}
    <div class="flex items-center gap-3">{@render pill(made.badge)}<span class="text-[12.5px] text-faint">now; refreshed at most every minute</span></div>
    <p class="mt-3 text-[13.5px] text-muted">The URL is shown only now. Paste it where the badge goes; revoke the badge to retire it.</p>
    {#each [['URL', made.url], ['Markdown', md], ['HTML', htmlTag]] as [t, v] (t)}
      <p class="label mt-3">{t}</p>
      <div class="mt-1 flex items-center gap-2 rounded-lg bg-surface-2 px-3 py-2">
        <span class="mono min-w-0 flex-1 break-all text-[12.5px]">{v}</span><Copy text={v} label="Copy the {t}" />
      </div>
    {/each}
  {/if}
  {#snippet footer()}
    <button type="button" class="btn-primary" onclick={() => (madeOpen = false)}>Done</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Revoke the badge {del?.label ?? ''}?">
  <p class="text-[13.5px] text-muted">Its URL shows a grey "unknown" from now on (caches may keep the old image for a minute).</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Revoke</button>
  {/snippet}
</Modal>
