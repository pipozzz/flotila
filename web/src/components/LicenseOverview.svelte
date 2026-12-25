<script>
  import { plural } from '../lib/plural.js'
  // Security page: the licenses in each app's image (from the SBOMs the
  // scans keep) and what the license rules of the policies say, with a CSV
  // of each app's packages.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import MoreRows from './MoreRows.svelte'
  import { debounced, paged } from '../lib/lists.svelte.js'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'

  let rows = $state(null)
  let error = $state('')
  let only = $state('')
  let filter = $state('')

  async function load() {
    try { rows = await api.scanLicenses(); error = '' } catch (e) { error = e }
  }
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 60000)
    return () => clearInterval(t)
  })

  // verdict: how an app stands, as an icon and a word.
  const verdict = (r) =>
    r.deny?.length ? { k: 'denied', icon: 'x', word: 'Denied', cls: 'text-bad', rank: 0 }
    : r.warn?.length && r.sbom ? { k: 'warned', icon: 'alert', word: 'Warned', cls: 'text-warn', rank: 1 }
    : !r.sbom ? { k: 'nosbom', icon: 'clock', word: 'No SBOM yet', cls: 'text-faint', rank: 3 }
    : r.policies.length ? { k: 'ok', icon: 'check', word: 'Passes', cls: 'text-ok', rank: 2 }
    : { k: 'none', icon: 'shield', word: 'No rules', cls: 'text-faint', rank: 4 }
  // The filter applies after a pause in typing; a page of rows at a time.
  const typed = debounced(() => filter.trim().toLowerCase())
  const page = paged()
  $effect(() => { typed.current; only; page.reset() })
  const withVerdict = $derived((rows ?? []).map((r) => ({ ...r, v: verdict(r) })))
  const shown = $derived(withVerdict
    .filter((r) => (!only || (only === 'breaking' ? r.v.rank < 2 : r.v.k === only)) &&
      (!typed.current || [r.app, r.image, ...r.licenses.map((l) => l.license)].some((x) => x.toLowerCase().includes(typed.current))))
    .toSorted((a, b) => a.v.rank - b.v.rank || a.app.localeCompare(b.app)))
  const breaking = $derived(withVerdict.filter((r) => r.v.rank < 2).length)
  const short = (id) => id?.split('--').slice(1).join('/') || id
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-lics">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3.5">
    <div class="mr-auto min-w-0 flex-1 basis-64">
      <h2 id="h-lics" class="text-[15px] font-semibold">Licenses{#if breaking}<span class="ml-2 rounded-md bg-bad/10 px-1.5 py-0.5 text-[11.5px] font-medium text-bad">{breaking} breaking a policy</span>{/if}</h2>
      <p class="text-[12.5px] text-muted">The licenses of the packages in each app's image, checked against the license rules of the <a class="text-accent hover:underline" href="https://flotila.dev/guide/policies#licenses" target="_blank" rel="noopener">policies</a> (global and per project). Rules are checked when an image is new to an app.</p>
    </div>
    <select class="input h-9 w-44" bind:value={only} aria-label="Show">
      <option value="">All apps</option><option value="breaking">Breaking a policy</option><option value="nosbom">No SBOM yet</option><option value="none">No license rules</option>
    </select>
    <input class="input h-9 w-56" type="search" placeholder="Filter apps, licenses…" bind:value={filter} aria-label="Filter apps by name or license" />
  </div>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if !rows}
    {#if !error}<div class="m-5 h-20 animate-pulse rounded-lg bg-surface-2" aria-busy="true"></div>{/if}
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-left text-[13px]">
        <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-5 py-2 font-medium">App</th><th class="px-3 py-2 font-medium">Most common licenses</th><th class="px-3 py-2 text-right font-medium">Unknown</th><th class="px-3 py-2 font-medium">Verdict</th><th class="px-3 py-2"><span class="sr-only">CSV</span></th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each shown.slice(0, page.limit) as r (r.app)}
            <tr class="align-top">
              <td class="px-5 py-2.5">
                <a class="mono text-[12.5px] hover:text-accent" href={href.app(r.app, 'security')}>{short(r.app)}</a><span class="ml-1 text-[11.5px] text-faint">{r.project}</span>
                <p class="mono max-w-72 truncate text-[11.5px] text-faint" title={r.image}>{r.image}</p>
              </td>
              <td class="px-3 py-2.5">
                {#if r.sbom}
                  <p class="flex flex-wrap gap-1">{#each r.licenses.slice(0, 4) as l (l.license)}<span class="chip mono max-w-48 truncate text-[11.5px]" title="{l.license}: {plural(l.packages, 'package')}">{l.license} <span class="text-faint">{l.packages}</span></span>{/each}{#if r.licenses.length > 4}<span class="text-[11.5px] text-faint" title={r.licenses.slice(4).map((l) => l.license).join(', ')}>+{r.licenses.length - 4}</span>{/if}</p>
                  <p class="mt-0.5 text-[11.5px] text-faint">{r.packages} packages · scanned <span title={new Date(r.scanned).toLocaleString()}>{ago(r.scanned)}</span></p>
                {:else}<span class="text-[12px] text-faint">not scanned yet</span>{/if}
              </td>
              <td class="px-3 py-2.5 text-right">{#if r.sbom}<span class={r.unknown ? '' : 'text-faint'}>{r.unknown}</span>{:else}<span class="text-faint">·</span>{/if}</td>
              <td class="px-3 py-2.5">
                <span class="inline-flex items-center gap-1 text-[12.5px] {r.v.cls}"><Icon name={r.v.icon} class="size-3.5" />{r.v.word}</span>
                {#each [...(r.deny ?? []), ...(r.warn ?? [])].slice(0, 2) as m, i (i)}<p class="max-w-96 truncate text-[11.5px] text-muted" title={m}>{m}</p>{/each}
              </td>
              <td class="px-3 py-2.5 text-right">{#if r.sbom}<a class="btn-ghost h-7 px-2 text-[12px]" href={api.licensesCSVURL(r.app)} download aria-label="Download the licenses of {r.app} as CSV"><Icon name="download" class="size-3" />CSV</a>{/if}</td>
            </tr>
          {:else}
            <tr><td colspan="5" class="px-5 py-6 text-center text-muted">{filter || only ? 'Nothing matches.' : 'No apps with an image yet.'}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <MoreRows shown={Math.min(page.limit, shown.length)} total={shown.length} what="apps" onmore={page.more} onall={() => page.all(shown.length)} />
  {/if}
</section>
