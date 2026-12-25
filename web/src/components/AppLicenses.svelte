<script>
  import { plural } from '../lib/plural.js'
  // An app's Security tab, below the vulnerabilities: the licenses of the
  // packages in its image (from the SBOM image scanning keeps) and what the
  // license rules of the guardrail policies say about each package.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { statusLook } from '../lib/licenses.js'

  let { id, project = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let open = $state(false)
  let q = $state('')
  let only = $state('')
  let allChips = $state(false)

  const load = () => api.appLicenses(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => {
    v = null
    error = null
    load()
  })

  const counts = $derived(Object.fromEntries(['denied', 'warned', 'allowed'].map((s) => [s, (v?.list ?? []).filter((p) => p.status === s).length])))
  const shown = $derived((v?.list ?? []).filter((p) =>
    (!only || (only === 'unknown' ? p.licenses.includes('unknown') : p.status === only)) &&
    (!q || [p.name, p.version, ...p.licenses].some((x) => x?.toLowerCase().includes(q.toLowerCase())))))
  const chips = $derived(allChips ? (v?.licenses ?? []) : (v?.licenses ?? []).slice(0, 12))
</script>

<section class="card mt-4 overflow-hidden" aria-labelledby="h-lic">
  <div class="flex flex-wrap items-start gap-2 px-4 py-3 {v?.sbom ? 'border-b border-line' : ''}">
    <div class="mr-auto min-w-0 flex-1 basis-64">
      <h2 id="h-lic" class="text-[14px] font-semibold">Licenses</h2>
      <p class="text-[12.5px] text-muted">
        {#if v?.sbom}{v.packages} packages{#if v.unknown}{' '}· {v.unknown} without a license{/if} · scanned <span title={new Date(v.scanned).toLocaleString()}>{ago(v.scanned)}</span>{/if}
        {#if v}
          {#if v.policies.length} · checked against {#each v.policies as p, i (p)}{i ? ', ' : ''}<span class="mono">{p}</span>{/each}{:else}{v.sbom ? ' · ' : ''}No policy has license rules here{#if project}: add them in the <a class="text-accent hover:underline" href={href.project(project, 'safety', 'policies')}>project's policies</a>{/if}.{/if}
        {/if}
      </p>
    </div>
    {#if v?.sbom}
      <a class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" href={api.licensesCSVURL(id)} download title="Every package with its licenses and verdict"><Icon name="download" class="size-3" />CSV</a>
    {/if}
  </div>

  {#if error}<ErrorState {error} retry={load} what="the licenses" compact class="m-3" />{/if}
  {#if !v}
    {#if !error}<Skeleton rows={2} h="h-8" class="m-4" />{/if}
  {:else}
    {#if v.deny?.length || v.warn?.length}
      <ul class="grid gap-1 border-b border-line px-4 py-2.5 text-[12.5px]">
        {#each v.deny ?? [] as m, i (i)}<li class="flex gap-1.5 text-bad"><Icon name="x" class="mt-0.5 size-3.5 shrink-0" /><span><span class="font-medium">Denied:</span> {m}</span></li>{/each}
        {#each v.warn ?? [] as m, i (i)}<li class="flex gap-1.5 text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span><span class="font-medium">Warning:</span> {m}</span></li>{/each}
      </ul>
      {#if v.deny?.length}<p class="border-b border-line px-4 py-2 text-[12px] text-muted">The next deploy of a new image that still ships these packages is refused; the running one keeps running.</p>{/if}
    {:else if v.sbom && v.policies.length}
      <p class="flex items-center gap-1.5 border-b border-line px-4 py-2.5 text-[12.5px] text-ok"><Icon name="check" class="size-3.5" />Every package passes the license rules.</p>
    {/if}

    {#if !v.sbom}
      <p class="px-4 pb-3 text-[12.5px] text-muted">No SBOM for this image yet: the licenses show after its first scan (image scanning, above).</p>
    {:else}
      {#if chips.length}
        <div class="flex flex-wrap gap-1.5 px-4 py-3">
          {#each chips as c (c.license)}
            <button type="button" class="chip mono max-w-72 truncate {q === c.license ? '!border-accent !text-ink' : ''}" title="{c.license}: {plural(c.packages, 'package')} (show them)" onclick={() => { q = q === c.license ? '' : c.license; open = true }}>{c.license} <span class="text-faint">{c.packages}</span></button>
          {/each}
          {#if v.licenses.length > 12}<button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={() => (allChips = !allChips)}>{allChips ? 'Fewer' : `+${v.licenses.length - 12} more`}</button>{/if}
        </div>
      {/if}
      <div class="flex flex-wrap items-center gap-2 border-t border-line px-4 py-2.5">
        <button type="button" class="mr-auto flex items-center gap-2 text-left text-[13px] font-medium" onclick={() => (open = !open)} aria-expanded={open}>
          <Icon name="chevron" class="size-3.5 text-faint transition-transform {open ? 'rotate-90' : ''}" />Packages and verdicts
          {#if v.policies.length}<span class="font-normal text-faint">· {counts.denied} denied, {counts.warned} warned</span>{/if}
        </button>
        {#if open}
          <select class="input h-8 w-36 text-[12.5px]" bind:value={only} aria-label="Show">
            <option value="">All packages</option>
            {#if v.policies.length}<option value="denied">Denied</option><option value="warned">Warned</option><option value="allowed">Allowed</option>{/if}
            <option value="unknown">Without a license</option>
          </select>
          <input class="input h-8 w-52 text-[12.5px]" type="search" placeholder="Package, license…" bind:value={q} aria-label="Filter packages" />
        {/if}
      </div>
      {#if open}
        {#if v.truncated}<p class="border-t border-line px-4 py-2 text-[12px] text-warn">The list is cut: the image has more packages than flotila keeps, so some are not checked.</p>{/if}
        <div class="max-h-[50vh] overflow-auto border-t border-line">
          <table class="w-full text-left text-[12.5px]">
            <thead class="sticky top-0 bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
              <tr><th class="px-4 py-2 font-medium">Package</th><th class="px-3 py-2 font-medium">Version</th><th class="px-3 py-2 font-medium">License</th>{#if v.policies.length}<th class="px-3 py-2 font-medium">Verdict</th>{/if}</tr>
            </thead>
            <tbody class="divide-y divide-line">
              {#each shown.slice(0, 500) as p, i (p.name + p.version + (p.target ?? '') + i)}
                {@const s = statusLook[p.status]}
                <tr>
                  <td class="mono max-w-64 truncate px-4 py-1.5" title={p.purl || p.name}>{p.name}</td>
                  <td class="mono max-w-40 truncate px-3 py-1.5" title={p.version}>{p.version}</td>
                  <td class="max-w-80 truncate px-3 py-1.5 {p.licenses.includes('unknown') ? 'text-faint' : 'text-muted'}" title={p.licenses.join(', ')}>{p.licenses.join(', ')}</td>
                  {#if v.policies.length}
                    <td class="px-3 py-1.5">{#if s}<span class="inline-flex items-center gap-1 {s.cls}" title={p.refused_by?.length ? `Refused by ${p.refused_by.join(', ')}` : ''}><Icon name={s.icon} class="size-3" />{s.word}</span>{/if}</td>
                  {/if}
                </tr>
              {:else}
                <tr><td colspan="4" class="px-4 py-6 text-center text-muted">Nothing matches.</td></tr>
              {/each}
            </tbody>
          </table>
          {#if shown.length > 500}<p class="px-4 py-2 text-[12px] text-faint">The first 500 of {shown.length}: filter, or download the CSV.</p>{/if}
        </div>
      {/if}
    {/if}
  {/if}
</section>
