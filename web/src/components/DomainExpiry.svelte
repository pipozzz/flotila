<script>
  // Domain registrations (RDAP): when each registrable domain flotila
  // serves expires, its registrar and registry statuses. On the Edge page
  // (every domain, the warning days) and inside a project's Domains card
  // (its own, for its admins).
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project = '' } = $props()
  let data = $state(null)
  let error = $state('')
  let busy = $state('')
  let days = $state('')
  let editing = $state(false)

  async function load() {
    try {
      data = project ? await api.projectDomainExpiry(project) : await api.domainExpiry()
      error = ''
    } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  async function refresh(domain = '') {
    busy = domain || 'all'
    try {
      data = await api.refreshDomainExpiry(project, domain ? { domain } : {})
      toast(domain ? `${domain} looked up` : 'Domains looked up')
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  function edit() { days = data.warn_days.join(', '); editing = true }
  async function save(e) {
    e.preventDefault()
    const list = days.split(/[\s,]+/).filter(Boolean).map(Number)
    if (list.some((n) => !Number.isInteger(n))) { toast('Warning days: whole numbers, separated by commas', 'bad'); return }
    busy = 'save'
    try {
      const r = await api.putDomainExpirySettings({ warn_days: list })
      data = { ...data, warn_days: r.warn_days }
      editing = false
      toast('Warning days saved')
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }

  const full = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const day = (t) => new Date(t).toLocaleDateString('en', { dateStyle: 'medium' })
  // level -> [label, tone]
  const look = {
    ok: ['OK', 'text-ok bg-ok/10'],
    warn: ['Expiring', 'text-warn bg-warn/10'],
    critical: ['Critical', 'text-bad bg-bad/10'],
    unknown: ['Unknown', 'text-muted bg-surface-2'],
  }
  function label(d) {
    if (d.holds?.length) return ['On hold', 'text-bad bg-bad/10']
    if (d.days_left != null && d.days_left <= 0) return ['Expired', 'text-bad bg-bad/10']
    if (d.state === 'pending') return ['Not looked up', 'text-muted bg-surface-2']
    if (d.state === 'unknown') return ['No RDAP', 'text-muted bg-surface-2']
    if (d.state === 'not_found') return ['Not found', 'text-warn bg-warn/10']
    if (d.state === 'error' && d.days_left == null) return ['Lookup failed', 'text-warn bg-warn/10']
    return look[d.level] ?? [d.level, 'text-muted bg-surface-2']
  }
  function note(d) {
    if (d.state === 'unknown') return 'Its registry has no RDAP server: not checked.'
    if (d.state === 'pending') return 'Looked up within the next minutes.'
    if (d.state === 'not_found') return 'The registry does not know this name.'
    if (d.state === 'error') return d.error
    return ''
  }
</script>

<section class={project ? 'mt-5 border-t border-line pt-5' : 'card mt-6 overflow-hidden'} aria-labelledby="h-dx{project ? '-' + project : ''}">
  <div class="flex flex-wrap items-start gap-3 {project ? '' : 'border-b border-line px-5 py-3.5'}">
    <div class="mr-auto min-w-0 flex-1 basis-72">
      <svelte:element this={project ? 'h3' : 'h2'} id="h-dx{project ? '-' + project : ''}" class="flex items-center gap-1.5 {project ? 'text-[14px]' : 'text-[15px]'} font-semibold">Domain registrations <HelpLink key="card.domainExpiry" /></svelte:element>
      <p class="mt-0.5 text-[12.5px] text-muted">When the registration of each domain {project ? 'this project serves' : 'flotila serves'} runs out, looked up daily over RDAP. Certificates renew themselves; registrations do not.
        {#if data}Alerts at {data.warn_days.join(', ')} days before.{/if}</p>
    </div>
    <div class="flex shrink-0 gap-2">
      {#if !project && data && !editing}<button type="button" class="btn-outline h-8 text-[12.5px]" onclick={edit}><Icon name="settings" class="size-3.5" />Warning days</button>{/if}
      <button type="button" class="btn-outline h-8 text-[12.5px]" disabled={!data?.domains?.length || !!busy} onclick={() => refresh()}><Icon name="rotate" class="size-3.5 {busy === 'all' ? 'animate-spin' : ''}" />{busy === 'all' ? 'Looking up…' : 'Refresh'}</button>
    </div>
  </div>

  {#if editing}
    <form class="flex flex-wrap items-end gap-2 {project ? 'mt-3' : 'border-b border-line px-5 py-3'}" onsubmit={save}>
      <label class="grid gap-1 text-[12.5px]">
        <span class="text-muted">Warning days (1-365, up to 6; empty: 30, 14, 7, 1)</span>
        <input class="input mono h-8 w-64" bind:value={days} placeholder="30, 14, 7, 1" aria-label="Warning days" />
      </label>
      <button class="btn-primary h-8 text-[12.5px]" disabled={busy === 'save'}>{busy === 'save' ? 'Saving…' : 'Save'}</button>
      <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => (editing = false)}>Cancel</button>
    </form>
  {/if}

  {#if error}
    <ErrorState {error} retry={load} compact class={project ? 'mt-3' : 'm-5'} />
  {:else if !data}
    <Skeleton kind="lines" rows={2} class={project ? 'mt-3' : 'm-5'} />
  {:else if !data.domains.length}
    <p class="text-[13px] text-muted {project ? 'mt-3' : 'px-5 py-6 text-center'}">No domains yet.</p>
  {:else}
    <div class="overflow-x-auto {project ? 'mt-3 rounded-lg border border-line' : ''}">
      <table class="w-full text-left text-[13px]">
        <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-4 py-2 font-medium">Domain</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Expires</th><th class="px-3 py-2 font-medium">Registrar</th><th class="px-3 py-2 font-medium">Used by</th><th class="px-3 py-2"><span class="sr-only">Actions</span></th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each data.domains as d (d.domain)}
            {@const [l, tone] = label(d)}
            <tr>
              <td class="px-4 py-2.5 align-top">
                <span class="mono text-[12.5px] font-medium">{d.domain}</span>
                {#if d.looked_up}<span class="block text-[11.5px] text-faint">registered as <span class="mono">{d.looked_up}</span></span>{/if}
                {#if d.nameservers?.length}<span class="mono block truncate text-[11.5px] text-faint" title={d.nameservers.join(', ')}>NS {d.nameservers.join(', ')}</span>{/if}
              </td>
              <td class="px-3 py-2.5 align-top">
                <span class="whitespace-nowrap rounded-md px-1.5 py-0.5 text-[12px] font-semibold {tone}">{l}</span>
                {#if d.holds?.length}<span class="mono mt-1 block text-[11.5px] text-bad">{d.holds.join(', ')}</span>{/if}
                {#if note(d)}<span class="mt-1 block max-w-xs text-[11.5px] {d.state === 'error' ? 'text-bad' : 'text-muted'}">{note(d)}</span>{/if}
              </td>
              <td class="whitespace-nowrap px-3 py-2.5 align-top text-[12.5px] {d.level === 'critical' ? 'text-bad' : d.level === 'warn' ? 'text-warn' : 'text-muted'}">
                {#if d.expires}{day(d.expires)} <span class="text-faint">({d.days_left > 0 ? `${d.days_left} d` : 'expired'})</span>{:else}—{/if}
                {#if d.checked}<span class="block text-[11.5px] text-faint">checked <time datetime={d.checked} title={full(d.checked)}>{ago(d.checked)}</time></span>{/if}
              </td>
              <td class="px-3 py-2.5 align-top text-[12.5px] text-muted">{d.registrar || '—'}</td>
              <td class="max-w-xs px-3 py-2.5 align-top text-[12px] text-muted">
                <span class="mono block truncate" title={d.names.join(', ')}>{d.names.join(', ')}</span>
                {#if d.projects?.length || d.cluster}<span class="block text-faint">{[...(d.projects ?? []), ...(d.cluster ? ['cluster'] : [])].join(', ')}</span>{/if}
              </td>
              <td class="px-3 py-2.5 text-right align-top">
                <button type="button" class="btn-ghost h-7 text-[12px]" disabled={!!busy} onclick={() => refresh(d.domain)} aria-label="Look up {d.domain} now"><Icon name="rotate" class="size-3.5 {busy === d.domain ? 'animate-spin' : ''}" /></button>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>
