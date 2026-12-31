<script>
  // Image vulnerabilities of every app the user sees (from the last Trivy
  // scan of its image), and the scanning settings (admins change them).
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Field from '../components/form/Field.svelte'
  import TerminalSessions from '../components/TerminalSessions.svelte'
  import AnomalyFindings from '../components/AnomalyFindings.svelte'
  import JobDrift from '../components/JobDrift.svelte'
  import AddressBlocks from '../components/AddressBlocks.svelte'
  import LicenseOverview from '../components/LicenseOverview.svelte'
  import MoreRows from '../components/MoreRows.svelte'
  import { debounced, paged } from '../lib/lists.svelte.js'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'
  import { severities, sevTone, sevLabel } from '../lib/scans.js'

  let scans = $state(null)
  let set = $state(null)
  let error = $state(null)
  let form = $state({ enabled: false, image: '', rescan_hours: 24, block_severity: '', ignore_unfixed: false })
  const toForm = (s) => ({ enabled: s.enabled, image: s.image ?? '', rescan_hours: s.rescan_hours || 24, block_severity: s.block_severity ?? '', ignore_unfixed: !!s.ignore_unfixed })

  async function load() {
    try { scans = await api.scans(); error = null } catch (e) { error = e }
    try {
      const next = await api.scanning()
      // Unsaved edits stay; compared with the settings they started from.
      const keep = dirty
      set = next
      if (!keep) form = toForm(set)
    } catch (e) { error ||= e }
  }
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 20000)
    return () => clearInterval(t)
  })

  const dirty = $derived(set && JSON.stringify(form) !== JSON.stringify(toForm(set)))
  let saving = $state(false)
  async function save(e) {
    e.preventDefault()
    saving = true
    try {
      set = await api.putScanning({ ...form, rescan_hours: Number(form.rescan_hours) || 0 })
      form = toForm(set)
      toast(set.enabled ? 'Saved: images are scanned within a minute' : 'Saved')
      load()
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }

  let filter = $state('')
  let only = $state('')
  // The filter applies after a pause in typing; a page of rows at a time.
  const typed = debounced(() => filter.trim().toLowerCase())
  const page = paged()
  $effect(() => { typed.current; only; page.reset() })
  const rank = (s) => (s.worst ? severities.indexOf(s.worst) : s.scanned ? 5 : 6)
  const shown = $derived((scans ?? [])
    .filter((s) => (!typed.current || [s.app, s.image].some((x) => x.toLowerCase().includes(typed.current))) &&
      (!only || (only === 'vulnerable' ? s.worst === 'CRITICAL' || s.worst === 'HIGH' : only === 'unscanned' ? !s.scanned : !!s.error)))
    .toSorted((a, b) => rank(a) - rank(b) || (b.counts?.[a.worst] ?? 0) - (a.counts?.[a.worst] ?? 0) || a.app.localeCompare(b.app)))
  const totals = $derived(severities.map((s) => [s, (scans ?? []).filter((x) => x.worst === s).length]))
  const unscanned = $derived((scans ?? []).filter((s) => !s.scanned).length)
  // Which apps ship a package (from the SBOMs the scans keep).
  let pq = $state('')
  let hits = $state(null)
  let searching = $state(false)
  async function findPackage(e) {
    e.preventDefault()
    if (pq.trim().length < 2) return
    searching = true
    try { hits = await api.searchPackages(pq.trim()) } catch (err) { toast(err.message, 'bad') } finally { searching = false }
  }
  const short = (id) => id?.split('--').slice(1).join('/') || id
  let blocks = $state()
</script>

<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Security</span>
  </nav>
  <div class="mt-3">
    <div>
      <h1 class="inline text-[26px] font-semibold tracking-tight">Security</h1>
      <HelpLink class="ml-1" key="page.security" />
    </div>
    <p class="mt-1 text-[13.5px] text-muted">Known vulnerabilities in the images the apps run, from Trivy scans in the cluster. Images are scanned when they are new and again every day; a new critical vulnerability sends a <span class="mono">vulnerabilities_found</span> notification.</p>
  </div>
  {#if error && scans}<ErrorState {error} retry={load} what="the scans" compact class="mt-4" />{/if}

  {#if set && !set.enabled}
    <p class="card mt-5 border-warn/40 p-4 text-[13px]"><Icon name="alert" class="mr-1 inline size-4 text-warn" />Image scanning is off.{#if can.admin()}{' '}Turn it on in the settings below.{:else}{' '}An admin turns it on here.{/if}</p>
  {/if}

  {#if scans}
    <dl class="mt-5 grid grid-cols-2 gap-3 sm:grid-cols-5">
      {#each totals as [s, n] (s)}
        <div class="card p-4"><dt class="text-[12px] text-muted">Worst: {sevLabel(s).toLowerCase()}</dt><dd class="mt-1 text-[20px] font-semibold {n ? sevTone[s].split(' ')[1] : 'text-faint'}">{n}<span class="ml-1 text-[13px] font-normal text-faint">app{n === 1 ? '' : 's'}</span></dd></div>
      {/each}
      <div class="card p-4"><dt class="text-[12px] text-muted">Not scanned yet</dt><dd class="mt-1 text-[20px] font-semibold {unscanned ? '' : 'text-faint'}">{unscanned}</dd></div>
    </dl>

    <section class="card mt-6 overflow-hidden" aria-labelledby="h-sa">
      <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3.5">
        <div class="mr-auto min-w-0 flex-1 basis-64">
          <h2 id="h-sa" class="text-[15px] font-semibold">Apps</h2>
          <p class="text-[12.5px] text-muted">The last scan of each app's image; the most severe first.</p>
        </div>
        <select class="input h-9 w-40" bind:value={only} aria-label="Show">
          <option value="">All apps</option><option value="vulnerable">Critical or high</option><option value="unscanned">Not scanned</option><option value="error">Scan failed</option>
        </select>
        <input class="input h-9 w-56" type="search" placeholder="Filter apps, images…" bind:value={filter} aria-label="Filter apps" />
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">App</th><th class="px-3 py-2 font-medium">Image</th>{#each severities as s (s)}<th class="px-2 py-2 text-right font-medium">{sevLabel(s)}</th>{/each}<th class="px-3 py-2 text-right font-medium">Scanned</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each shown.slice(0, page.limit) as s (s.app)}
              <tr>
                <td class="px-5 py-2.5"><a class="mono text-[12.5px] hover:text-accent" href={href.app(s.app, 'security')}>{short(s.app)}</a><span class="ml-1 text-[11.5px] text-faint">{s.project}</span></td>
                <td class="mono max-w-72 truncate px-3 py-2.5 text-[12px] text-muted" title={s.image}>{s.image}</td>
                {#each severities as sv (sv)}
                  {@const n = s.counts?.[sv] ?? 0}
                  <td class="px-2 py-2.5 text-right">{#if !s.scanned}<span class="text-faint">·</span>{:else if n}<span class="rounded px-1.5 py-0.5 text-[12px] font-semibold {sevTone[sv]}">{n}</span>{:else}<span class="text-faint">0</span>{/if}</td>
                {/each}
                <td class="px-3 py-2.5 text-right text-[12px]">
                  {#if s.error}<span class="text-bad" title={s.error}>failed</span>{:else if s.scanned}<span class="text-muted">{ago(s.scanned)}</span>{:else}<span class="text-faint">pending</span>{/if}
                </td>
              </tr>
            {:else}
              <tr><td colspan="7" class="px-5 py-6 text-center text-muted">{filter || only ? 'Nothing matches.' : 'No apps with an image yet.'}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      <MoreRows shown={Math.min(page.limit, shown.length)} total={shown.length} what="apps" onmore={page.more} onall={() => page.all(shown.length)} />
    </section>
    <LicenseOverview />
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-pf">
      <form class="flex flex-wrap items-center gap-2 px-5 py-3.5 {hits ? 'border-b border-line' : ''}" onsubmit={findPackage}>
        <div class="mr-auto min-w-0 flex-1 basis-64">
          <h2 id="h-pf" class="text-[15px] font-semibold">Find a package</h2>
          <p class="text-[12.5px] text-muted">Which apps ship it, from each image's SBOM: a name, or <span class="mono">name@version</span> (a version prefix).</p>
        </div>
        <input class="input mono h-9 w-64" type="search" placeholder="openssl@3.0" bind:value={pq} aria-label="Package" />
        <button class="btn-outline h-9 px-3" disabled={searching || pq.trim().length < 2}><Icon name="search" class="size-3.5" />{searching ? 'Searching…' : 'Find'}</button>
      </form>
      {#if hits}
        <ul class="divide-y divide-line">
          {#each hits as h (h.app)}
            <li class="px-5 py-2.5 text-[13px]">
              <a class="mono text-[12.5px] hover:text-accent" href={href.app(h.app, 'security')}>{short(h.app)}</a><span class="ml-1 text-[11.5px] text-faint">{h.project}</span>
              <span class="mono ml-2 text-[12px] text-muted">{h.image}</span>
              <p class="mt-0.5 flex flex-wrap gap-1.5">{#each h.packages as p, i (p.name + p.version + i)}<span class="chip mono" title={p.target}>{p.name}@{p.version}</span>{/each}</p>
            </li>
          {:else}
            <li class="px-5 py-6 text-center text-[13px] text-muted">No scanned image has it.</li>
          {/each}
        </ul>
      {/if}
    </section>
  {:else if error}
    <ErrorState {error} retry={load} what="the scans" class="mt-6" />
  {:else}
    <Skeleton kind="cards" rows={5} h="h-20" cols="grid-cols-2 sm:grid-cols-5" class="mt-6" />
  {/if}

  {#if set}
    <form class="card mt-6 p-5" onsubmit={save} aria-labelledby="h-ss" novalidate>
      <h2 id="h-ss" class="text-[15px] font-semibold">Scanning settings</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">
        Scans run as batch jobs <code class="mono">flotila-scan-…</code> in <code class="mono">flotila-system</code>; Trivy downloads its vulnerability database on each run and pulls images with the registry credentials stored in flotila.
        {#if set.job}<span class="text-info"> Scanning {set.scanning?.length ?? 0} image{set.scanning?.length === 1 ? '' : 's'} now (started {ago(set.started)}).</span>{/if}
      </p>
      <fieldset class="mt-4 grid gap-4 sm:grid-cols-2" disabled={!can.admin()}>
        <label class="flex items-start gap-2 text-[13px] sm:col-span-2"><input type="checkbox" class="mt-0.5 size-4" bind:checked={form.enabled} /> <span><span class="font-medium">Scan images</span><span class="block text-[12px] text-faint">The images of all apps, built and pulled.</span></span></label>
        <Field label="Block deploys at" id="sc-block" hint="Deploying an image whose last scan found this severity or worse is refused (422). Images not scanned yet are not blocked.">
          <select id="sc-block" class="input" bind:value={form.block_severity}>
            <option value="">Never block</option>
            {#each severities as s (s)}<option value={s}>{sevLabel(s)}{s === 'LOW' ? '' : ' or worse'}</option>{/each}
          </select>
        </Field>
        <Field label="Rescan every" id="sc-every" hint="Hours; new vulnerabilities are found in old images.">
          <input id="sc-every" class="input" type="number" min="1" max="720" bind:value={form.rescan_hours} />
        </Field>
        <Field label="Trivy image" id="sc-image" optional hint={`Default ${set.default_image}; a mirror for air-gapped clusters.`}>
          <input id="sc-image" class="input mono" bind:value={form.image} placeholder={set.default_image} autocomplete="off" />
        </Field>
        <label class="flex items-start gap-2 self-center text-[13px]"><input type="checkbox" class="mt-0.5 size-4" bind:checked={form.ignore_unfixed} /> <span><span class="font-medium">Only fixable</span><span class="block text-[12px] text-faint">Leave out vulnerabilities without a fixed version.</span></span></label>
      </fieldset>
      {#if can.admin()}<div class="mt-4 flex justify-end"><button class="btn-primary" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button></div>{/if}
    </form>
  {/if}
  {#if can.admin()}<AnomalyFindings onchange={() => blocks?.load()} /><AddressBlocks bind:this={blocks} /><JobDrift /><TerminalSessions />{/if}
</div>
