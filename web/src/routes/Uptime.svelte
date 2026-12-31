<script>
  import { plural } from '../lib/plural.js'
  // Uptime: HTTP/TCP checks run by the control plane, and public status
  // pages built from them.
  import EmptyState from '../components/EmptyState.svelte'
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Modal from '../components/Modal.svelte'
  import Field from '../components/form/Field.svelte'
  import CheckForm from '../components/CheckForm.svelte'
  import { api } from '../lib/api.js'
  import { can, fleet } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { checkStatus, fmtUptime, fmtMs, every } from '../lib/uptime.js'

  let checks = $state(null)
  let pages = $state(null)
  let error = $state(null)
  async function load() {
    try {
      ;[checks, pages] = await Promise.all([api.checks(), api.statusPages()])
      error = null
    } catch (e) { error = e }
  }
  load()
  $effect(() => {
    const t = setInterval(() => { if (!document.hidden) load() }, 15000)
    return () => clearInterval(t)
  })

  const down = $derived((checks ?? []).filter((c) => c.status === 'down').length)

  let formOpen = $state(false)

  let pageOpen = $state(false)
  let np = $state({ name: '', project: '', title: '' })
  let npTried = $state(false)
  let npSaving = $state(false)
  const npErr = $derived.by(() => {
    const e = {}
    if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(np.name) || np.name.length > 30) e.name = 'Lowercase letters, digits and single dashes, at most 30.'
    if (!np.project) e.project = 'Pick a project.'
    if (!np.title.trim()) e.title = 'A title.'
    return e
  })
  function newPage() {
    np = { name: '', project: fleet.projects[0]?.name ?? '', title: '' }
    npTried = false
    pageOpen = true
  }
  async function createPage(ev) {
    ev.preventDefault()
    npTried = true
    if (Object.keys(npErr).length) return
    npSaving = true
    try {
      await api.putStatusPage(np.name, { project: np.project, title: np.title.trim(), components: [] })
      toast(`Status page ${np.name} created`)
      pageOpen = false
      go(href.statusPage(np.name))
    } catch (e) { toast(e.message, 'bad') } finally { npSaving = false }
  }
  const publicURL = (p) => (p.domain ? `https://${p.domain}/` : `${location.origin}/status/${p.name}`)
</script>

<div class="mx-auto max-w-5xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Uptime</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="row-text">
      <div>
        <h1 class="inline text-[26px] font-semibold tracking-tight">Uptime</h1>
        <HelpLink class="ml-1" key="page.uptime" />
      </div>
      <p class="mt-1 max-w-2xl text-[13.5px] text-muted">The control plane, or every edge node, requests a URL or opens a TCP connection on a schedule and keeps 90 days of results. Failing checks raise the <b class="font-medium">Check down</b> alert; status pages show them to your users.</p>
    </div>
    {#if can.deployAny()}<button type="button" class="btn-primary" onclick={() => (formOpen = true)}><Icon name="plus" class="size-3.5" />New check</button>{/if}
  </div>

  {#if error && checks}<ErrorState {error} retry={load} what="the checks and status pages" compact class="mt-4" />{/if}

  <section class="mt-6" aria-labelledby="checks-h">
    <h2 id="checks-h" class="flex items-baseline gap-2 text-[15px] font-semibold">Checks
      {#if checks?.length}<span class="text-[12.5px] font-normal text-faint">{checks.length}{down ? ` · ${down} down` : ''}</span>{/if}</h2>
    {#if checks === null}
      {#if error}<ErrorState {error} retry={load} what="the checks and status pages" class="mt-3" />{:else}<Skeleton rows={3} h="h-10" class="mt-3" />{/if}
    {:else if !checks.length}
      <EmptyState icon="globe" title="No checks yet" doc="https://flotila.dev/guide/uptime#set-up-a-check" class="mt-3">
        <p class="mt-1 max-w-md text-[13px] text-muted">For example: request <code class="mono">https://shop.example.com/health</code> every minute and expect a 2xx, open a connection to a database port, or expect a nightly job to ping a heartbeat URL.</p>
        {#snippet action()}{#if can.deployAny()}<button type="button" class="btn-primary" onclick={() => (formOpen = true)}><Icon name="plus" class="size-3.5" />New check</button>{/if}{/snippet}
      </EmptyState>
    {:else}
      <div class="card mt-3 overflow-x-auto">
        <table class="w-full min-w-[640px] text-[13px]">
          <thead class="text-left text-[11.5px] uppercase tracking-wide text-faint">
            <tr class="border-b border-line">
              <th class="px-5 py-2.5 font-medium">Check</th>
              <th class="px-3 py-2.5 text-right font-medium">24 hours</th>
              <th class="px-3 py-2.5 text-right font-medium">30 days</th>
              <th class="px-3 py-2.5 text-right font-medium">Response</th>
              <th class="px-5 py-2.5 text-right font-medium">Last run</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each checks as c (c.id)}
              {@const st = checkStatus[c.status] ?? checkStatus.pending}
              <tr class="group hover:bg-surface-2/60">
                <td class="max-w-0 px-5 py-3 max-sm:min-w-56">
                  <a href={href.check(c.id)} class="flex items-center gap-2.5">
                    <span class="size-2.5 shrink-0 rounded-full {st.dot}" title={st.label}></span>
                    <span class="min-w-0">
                      <span class="block truncate font-medium group-hover:text-accent">{c.name} <span class="font-normal text-faint">· {c.project}</span>{#if c.cert?.expiring}<span class="chip ml-2 !border-warn/40 !text-warn" title="TLS certificate expires {new Date(c.cert.not_after).toLocaleDateString()}">{c.cert.days_left < 0 ? 'cert expired' : `cert ${c.cert.days_left} d`}</span>{:else if c.cert && !c.cert.valid && !c.ignore_tls}<span class="chip ml-2 !border-bad/40 !text-bad" title={c.cert.error}>cert invalid</span>{/if}</span>
                      <span class="mono block truncate text-[11.5px] text-faint">{#if c.type === 'heartbeat'}heartbeat · expected {every(c.interval_seconds)}{:else}{c.type === 'tcp' ? 'tcp://' : c.type === 'dns' ? `${c.dns?.record ?? 'A'} ` : c.type === 'http-steps' ? `${c.steps?.length ?? 0} steps · ` : ''}{c.target} · {every(c.interval_seconds)}{#if c.locations?.some((l) => l.startsWith('edge'))}{' '}· {c.results?.length ?? 0} location{c.results?.length === 1 ? '' : 's'}{/if}{/if}</span>
                    </span>
                  </a>
                  {#if c.status === 'down' && c.last?.error}<p class="mt-1 truncate pl-5 text-[12px] text-bad">{#if c.locations?.length && c.failing?.length}{c.failing.map((l) => (l === 'control-plane' ? 'control plane' : l.replace(/^edge:/, ''))).join(', ')}: {/if}{c.last.error}</p>{/if}
                </td>
                <td class="px-3 py-3 text-right tabular-nums">{fmtUptime(c.uptime?.['24h'])}</td>
                <td class="px-3 py-3 text-right tabular-nums">{fmtUptime(c.uptime?.['30d'])}</td>
                <td class="px-3 py-3 text-right tabular-nums text-muted">{fmtMs(c.avg_ms)}</td>
                <td class="px-5 py-3 text-right text-muted">{c.status === 'paused' ? 'paused' : c.last ? ago(c.last.time) : '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section class="mt-10" aria-labelledby="pages-h">
    <div class="flex flex-wrap items-end gap-3">
      <div class="row-text">
        <h2 id="pages-h" class="text-[15px] font-semibold">Status pages</h2>
        <p class="mt-0.5 text-[13px] text-muted">Pages with the checks you pick, 90 days of uptime and the incidents you write. Public, behind a password or only for your project's users; optionally on their own domain.</p>
      </div>
      {#if can.deployAny()}<button type="button" class="btn-outline" onclick={newPage}><Icon name="plus" class="size-3.5" />New status page</button>{/if}
    </div>
    {#if pages?.length}
      <ul class="card mt-3 divide-y divide-line overflow-hidden">
        {#each pages as p (p.name)}
          {@const open = p.incidents.filter((i) => i.status !== 'resolved').length}
          <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3.5">
            <a href={href.statusPage(p.name)} class="row-text">
              <span class="block font-medium hover:text-accent">{p.title} <span class="font-normal text-faint">· {p.project}</span>{#if p.access && p.access !== 'public'}<span class="ml-2 inline-flex items-center gap-1 rounded-full bg-surface-2 px-2 py-0.5 align-middle text-[11px] font-normal text-muted"><Icon name="lock" class="size-3" />{p.access === 'password' ? 'Password' : 'Sign-in'}</span>{/if}</span>
              <span class="text-[12px] text-faint">{plural(p.components.length, 'component')}{open ? ` · ${open} open incident${open === 1 ? '' : 's'}` : ''}</span>
            </a>
            <a href={publicURL(p)} target="_blank" rel="noopener" class="mono inline-flex items-center gap-1 text-[12px] text-muted hover:text-accent">{publicURL(p).replace(/^https?:\/\//, '')}<Icon name="external" class="size-3" /></a>
          </li>
        {/each}
      </ul>
    {:else if pages}
      <EmptyState icon="globe" title="No status pages yet" text="A status page shows your users the state of the checks you pick, with incidents and scheduled maintenance." doc="https://flotila.dev/guide/uptime#status-pages" class="mt-3">
        {#snippet action()}{#if can.deployAny()}<button type="button" class="btn-primary" onclick={newPage}><Icon name="plus" class="size-3.5" />New status page</button>{/if}{/snippet}
      </EmptyState>
    {:else if !error}<Skeleton rows={1} class="mt-3" />
    {/if}
  </section>
</div>

<CheckForm bind:open={formOpen} onsaved={(c) => go(href.check(c.id))} />

<Modal bind:open={pageOpen} title="New status page">
  {#snippet children()}
    <form id="page-form" class="grid gap-4 text-ink" onsubmit={createPage} novalidate>
      <Field label="Title" id="p-title" error={npTried ? npErr.title : ''} hint="Shown at the top, e.g. Acme status">
        <!-- svelte-ignore a11y_autofocus -->
        <input id="p-title" class="input" bind:value={np.title} maxlength="100" autofocus aria-invalid={npTried && !!npErr.title} />
      </Field>
      <div class="grid gap-4 sm:grid-cols-2">
        <Field label="Name" id="p-name" error={npTried ? npErr.name : ''} hint="Its address: /status/<name>">
          <input id="p-name" class="input mono" bind:value={np.name} autocomplete="off" aria-invalid={npTried && !!npErr.name} />
        </Field>
        <Field label="Project" id="p-proj" error={npTried ? npErr.project : ''} hint="Its checks can be shown.">
          <select id="p-proj" class="input" bind:value={np.project}>
            {#each fleet.projects as p (p.name)}<option value={p.name}>{p.name}</option>{/each}
          </select>
        </Field>
      </div>
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (pageOpen = false)}>Cancel</button>
    <button type="submit" form="page-form" class="btn-primary" disabled={npSaving}>{npSaving ? 'Creating…' : 'Create'}</button>
  {/snippet}
</Modal>
