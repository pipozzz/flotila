<script>
  // An app's Security tab: the last scan of its image (counts by severity,
  // the vulnerabilities with their fixed versions) and a rescan.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import MoreRows from './MoreRows.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'
  import { paged } from '../lib/lists.svelte.js'
  import { severities, sevTone, sevLabel } from '../lib/scans.js'

  let { id } = $props()
  let scan = $state(null)
  let error = $state(null)
  let busy = $state(false)
  let sev = $state('')
  let q = $state('')

  const load = () => api.appScan(id).then((r) => { scan = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 15000)
    return () => clearInterval(t)
  })

  async function rescan() {
    busy = true
    try {
      await api.scanApp(id)
      toast('Scan queued: it starts within a minute')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  const res = $derived(scan?.result)
  const vulns = $derived((res?.vulns ?? []).filter((v) => (!sev || v.severity === sev) &&
    (!q || [v.id, v.package, v.title].some((x) => x?.toLowerCase().includes(q.toLowerCase())))))
  const page = paged(20)
  $effect(() => { sev; q; page.reset() })
  const total = $derived(Object.values(res?.counts ?? {}).reduce((a, b) => a + b, 0))
  const fixable = $derived((res?.vulns ?? []).filter((v) => v.fixed).length)
  const blocked = $derived(scan?.block_severity && res?.counts && severities.slice(0, severities.indexOf(scan.block_severity) + 1).some((s) => res.counts[s] > 0))
  // Packages (the SBOM), loaded when opened.
  let pkgsOpen = $state(false)
  let pkgs = $state(null)
  let pq = $state('')
  async function openPackages() {
    pkgsOpen = !pkgsOpen
    if (pkgsOpen && !pkgs) {
      try { pkgs = await api.appPackages(id) } catch (e) { toast(e.message, 'bad'); pkgsOpen = false }
    }
  }
  const pkgShown = $derived((pkgs?.packages ?? []).filter((p) => !pq || [p.name, p.version, p.purl].some((x) => x?.toLowerCase().includes(pq.toLowerCase()))))
  const cveURL = (v) => v.startsWith('CVE-') ? `https://nvd.nist.gov/vuln/detail/${v}` : v.startsWith('GHSA-') ? `https://github.com/advisories/${v}` : `https://avd.aquasec.com/nvd/${v.toLowerCase()}`
</script>

{#if error}<ErrorState {error} retry={load} what="the scan" compact={!!scan} class="mb-4" />{/if}
{#if !scan}
  {#if !error}<Skeleton rows={3} />{/if}
{:else}
  <section class="card p-4">
    <div class="flex flex-wrap items-start gap-3">
      <div class="min-w-0 flex-1">
        <p class="text-[12px] text-muted">Image</p>
        <p class="mono break-all text-[13.5px] font-medium">{scan.image}</p>
        <p class="mt-1 text-[12px] text-faint">
          {#if !scan.enabled}Image scanning is off.{#if can.admin(id)}{' '}Turn it on in <a class="text-accent hover:underline" href={href.security()}>Security</a>.{/if}
          {:else if scan.queued}Scan queued or running…
          {:else if res}Scanned {ago(res.scanned)} with Trivy
          {:else}Not scanned yet: new images are scanned within a few minutes.{/if}
        </p>
      </div>
      {#if can.deploy(id) && scan.enabled}
        <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={busy || scan.queued} onclick={rescan}><Icon name="rotate" class="size-3" />{scan.queued ? 'Queued' : busy ? 'Queueing…' : 'Scan now'}</button>
      {/if}
    </div>
    {#if res}
      <dl class="mt-4 grid grid-cols-2 gap-2 sm:grid-cols-4">
        {#each severities as s (s)}
          <div class="rounded-lg border border-line p-3 {res.counts?.[s] ? sevTone[s] : ''}">
            <dt class="text-[11.5px] font-medium uppercase tracking-wide {res.counts?.[s] ? '' : 'text-faint'}">{sevLabel(s)}</dt>
            <dd class="mt-0.5 text-[22px] font-semibold {res.counts?.[s] ? '' : 'text-faint'}">{res.counts?.[s] ?? 0}</dd>
          </div>
        {/each}
      </dl>
      {#if res.error}<p class="mt-3 text-[12.5px] text-bad"><Icon name="alert" class="mr-1 inline size-3.5" />The last scan failed: {res.error}</p>{/if}
      {#if blocked}<p class="mt-3 text-[12.5px] text-warn"><Icon name="alert" class="mr-1 inline size-3.5" />The scanning policy blocks deploying images with {sevLabel(scan.block_severity).toLowerCase()} or worse vulnerabilities: this image could not be deployed again. Use a fixed image.</p>{/if}
      {#if total > 0}<p class="mt-3 text-[12.5px] text-muted">{fixable} of the {res.vulns.length} shown have a fixed version: rebuilding on a newer base image usually removes them.</p>{/if}
    {/if}
  </section>

  {#if res?.vulns?.length}
    <section class="card mt-4 overflow-hidden" aria-label="Vulnerabilities">
      <div class="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3">
        <h2 class="mr-auto text-[14px] font-semibold">Vulnerabilities{#if total > res.vulns.length}<span class="font-normal text-faint"> · the {res.vulns.length} most severe of {total}</span>{/if}</h2>
        <select class="input h-8 w-36 text-[12.5px]" bind:value={sev} aria-label="Severity">
          <option value="">All severities</option>
          {#each severities as s (s)}<option value={s}>{sevLabel(s)}</option>{/each}
        </select>
        <input class="input h-8 w-52 text-[12.5px]" type="search" placeholder="CVE, package…" bind:value={q} aria-label="Filter vulnerabilities" />
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[12.5px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-4 py-2 font-medium">Vulnerability</th><th class="px-3 py-2 font-medium">Package</th><th class="px-3 py-2 font-medium">Installed</th><th class="px-3 py-2 font-medium">Fixed in</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each vulns.slice(0, page.limit) as v, i (v.id + v.package + v.target + i)}
              <tr class="align-top">
                <td class="px-4 py-2">
                  <span class="mr-1.5 rounded px-1.5 py-0.5 text-[11px] font-semibold {sevTone[v.severity] ?? sevTone.UNKNOWN}">{sevLabel(v.severity)}</span>
                  <a class="mono hover:text-accent" href={cveURL(v.id)} target="_blank" rel="noopener">{v.id}</a>
                  {#if v.title}<p class="mt-0.5 text-[12px] text-muted">{v.title}</p>{/if}
                </td>
                <td class="px-3 py-2"><span class="mono">{v.package}</span>{#if v.target}<p class="text-[11.5px] text-faint">{v.target}</p>{/if}</td>
                <td class="mono px-3 py-2">{v.installed}</td>
                <td class="mono px-3 py-2 {v.fixed ? 'text-ok' : 'text-faint'}">{v.fixed || 'no fix yet'}</td>
              </tr>
            {:else}
              <tr><td colspan="4" class="px-4 py-6 text-center text-muted">Nothing matches.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      <MoreRows shown={Math.min(page.limit, vulns.length)} total={vulns.length} what="vulnerabilities" step={20} onmore={page.more} onall={() => page.all(vulns.length)} />
    </section>
  {:else if res && !res.error}
    <p class="card mt-4 p-6 text-center text-[13px] text-muted"><Icon name="check" class="mr-1 inline size-4 text-ok" />No known vulnerabilities in this image.</p>
  {/if}
  {#if res?.packages}
    <section class="card mt-4 overflow-hidden" aria-labelledby="h-pkgs">
      <div class="flex flex-wrap items-center gap-2 px-4 py-3 {pkgsOpen ? 'border-b border-line' : ''}">
        <button type="button" class="mr-auto flex items-center gap-2 text-left" onclick={openPackages} aria-expanded={pkgsOpen}>
          <Icon name="chevron" class="size-3.5 text-faint transition-transform {pkgsOpen ? 'rotate-90' : ''}" />
          <h2 id="h-pkgs" class="text-[14px] font-semibold">Packages <span class="font-normal text-faint">· {res.packages} in the image (SBOM)</span></h2>
        </button>
        {#if pkgsOpen}<input class="input h-8 w-52 text-[12.5px]" type="search" placeholder="Name, version, purl…" bind:value={pq} aria-label="Filter packages" />{/if}
        <a class="btn-outline h-8 px-2.5 text-[12.5px]" href={api.sbomURL(id)} download><Icon name="download" class="size-3" />CycloneDX</a>
      </div>
      {#if pkgsOpen && pkgs}
        {#if pkgs.truncated}<p class="border-b border-line px-4 py-2 text-[12px] text-warn">The list is cut: the image has more packages than flotila keeps.</p>{/if}
        <div class="max-h-[50vh] overflow-auto">
          <table class="w-full text-left text-[12.5px]">
            <thead class="sticky top-0 bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
              <tr><th class="px-4 py-2 font-medium">Package</th><th class="px-3 py-2 font-medium">Version</th><th class="px-3 py-2 font-medium">License</th><th class="px-3 py-2 font-medium">Found in</th></tr>
            </thead>
            <tbody class="divide-y divide-line">
              {#each pkgShown.slice(0, 500) as p, i (p.name + p.version + p.target + i)}
                <tr><td class="mono px-4 py-1.5" title={p.purl}>{p.name}</td><td class="mono px-3 py-1.5">{p.version}</td><td class="px-3 py-1.5 text-muted">{p.licenses?.join(', ') || '—'}</td><td class="px-3 py-1.5 text-faint">{p.target}</td></tr>
              {:else}
                <tr><td colspan="4" class="px-4 py-6 text-center text-muted">Nothing matches.</td></tr>
              {/each}
            </tbody>
          </table>
          {#if pkgShown.length > 500}<p class="px-4 py-2 text-[12px] text-faint">The first 500 of {pkgShown.length}: filter, or download the SBOM.</p>{/if}
        </div>
      {/if}
    </section>
  {/if}
{/if}
