<script>
  // Inside the project's Domains card: managed DNS records. With it on,
  // flotila keeps the A records of the apps' domains pointing at the edge
  // nodes, through edge DNS's provider. Only names this project proved with
  // a TXT record, and only records flotila created itself.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago, splitId } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project } = $props()
  let data = $state(null)
  let error = $state('')
  let busy = $state('')
  async function load() {
    try { data = await api.managedDNS(project); error = '' } catch (e) { error = e }
  }
  $effect(() => { project; load() })

  const admin = $derived(can.admin(project))
  const full = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const owned = $derived((data?.names ?? []).filter((n) => n.addresses.length))
  const canToggle = $derived(admin && (data?.manage || data?.available))
  const toggleWhy = $derived(!admin ? 'Only an admin of the project can change this' : !data?.manage && !data?.available ? data?.unavailable : '')

  async function toggle() {
    const on = !data.manage
    if (!on && owned.length && !confirm(`Stop managing DNS records? flotila deletes the A records it created for ${owned.map((n) => n.name).join(', ')} within a few minutes. Records it did not create stay as they are.`)) return
    busy = 'toggle'
    try {
      data = await api.putManagedDNS(project, { manage: on })
      toast(on ? 'DNS records are managed: the first sync runs within a minute' : 'DNS records are no longer managed')
    } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }
  async function sync() {
    busy = 'sync'
    try { data = await api.syncManagedDNS(project); toast('DNS records synced') } catch (e) { toast(e.message, 'bad', 6000) } finally { busy = '' }
  }

  // status -> [label, icon, tone]
  const look = {
    ok: ['In sync', 'check', 'text-ok bg-ok/10'],
    pending: ['Pending', 'clock', 'text-info bg-info/10'],
    waiting: ['Waiting for the edge', 'clock', 'text-warn bg-warn/10'],
    conflict: ['Conflict', 'alert', 'text-bad bg-bad/10'],
    error: ['Failed', 'alert', 'text-bad bg-bad/10'],
    no_zone: ['No zone', 'x', 'text-warn bg-warn/10'],
    removing: ['Removing', 'rotate', 'text-warn bg-warn/10'],
    off: ['Not managed', 'pause', 'text-muted bg-surface-2'],
    unmanaged: ['Skipped', 'skip', 'text-muted bg-surface-2'],
  }
  const appName = (id) => { const p = splitId(id); return `${p.environment}/${p.name}` }
</script>

<section class="mt-5 border-t border-line pt-5" aria-labelledby="h-mdns">
  <div class="flex items-start gap-4">
    <div class="min-w-0 flex-1">
      <h3 id="h-mdns" class="flex flex-wrap items-center gap-2 text-[14px] font-semibold">DNS records
        {#if data}<span class="chip !text-[11px] {data.manage ? 'bg-ok/10 text-ok' : ''}">{data.manage ? 'managed' : 'not managed'}</span>{/if}</h3>
      <p class="mt-0.5 text-[13px] text-muted">flotila can create the A records of this project's app domains and keep them on the healthy edge nodes, through the DNS provider of edge DNS{#if data?.provider_name}{' '}({data.provider_name}){/if}.
        Only names this project proved above, and only records flotila created: a name that already has other A records is left alone.
        Records go when the domain is removed or the app is purged (not while it is in the trash).</p>
    </div>
    <span title={toggleWhy} class="shrink-0">
      <button type="button" role="switch" aria-checked={!!data?.manage} aria-label="Manage DNS records" disabled={!data || busy === 'toggle' || !canToggle} onclick={toggle}
        class="relative inline-flex h-6 w-11 items-center rounded-full transition-colors disabled:opacity-50 {data?.manage ? 'bg-accent' : 'bg-line-strong'}">
        <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {data?.manage ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
      </button>
    </span>
  </div>

  {#if error}
    <ErrorState error={error} retry={() => load()} compact class="mt-3" />
  {:else if !data}
    <Skeleton kind="lines" rows={2} class="mt-3" />
  {:else}
    {#if !data.available}
      <p class="mt-3 flex items-start gap-1.5 text-[12.5px] text-muted"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0 text-warn" /><span>{data.unavailable}{#if data.manage}: records stay as they are until it works again{/if}. <a class="text-accent hover:underline" href="#/edge">Edge page</a></span></p>
    {:else if data.manage}
      <div class="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-muted">
        <span>Points at <span class="mono text-ink">{data.targets.length ? data.targets.join(', ') : 'no edge node yet'}</span></span>
        {#if data.checked}<span>· checked <time datetime={data.checked} title={full(data.checked)}>{ago(data.checked)}</time></span>{/if}
        {#if data.updated_by}<span>· turned on by {data.updated_by}</span>{/if}
        {#if admin}<button type="button" class="btn-outline ml-auto h-8 text-[12.5px]" disabled={busy === 'sync'} onclick={sync}><Icon name="rotate" class="size-3.5 {busy === 'sync' ? 'animate-spin' : ''}" />{busy === 'sync' ? 'Syncing…' : 'Sync now'}</button>{/if}
      </div>
    {/if}
    {#if data.error && data.manage}<p class="mt-2 text-[12.5px] text-bad">{data.error}</p>{/if}

    {#if data.names.length}
      <ul class="mt-3 divide-y divide-line rounded-lg border border-line">
        {#each data.names as n (n.name)}
          {@const [label, icon, tone] = look[n.status] ?? [n.status, 'alert', 'text-muted bg-surface-2']}
          <li class="px-4 py-2.5">
            <div class="flex flex-wrap items-center gap-2">
              <span class="mono min-w-0 max-w-full truncate text-[13px] font-medium" title={n.name}>{n.name}</span>
              <span class="chip !text-[11px] {tone}"><Icon name={icon} class="size-3" />{label}</span>
              {#if n.addresses.length}<span class="mono truncate text-[12px] text-muted" title="A records flotila created: {n.addresses.join(', ')}">A {n.addresses.join(', ')}</span>{/if}
              <span class="ml-auto truncate text-[12px] text-faint" title={n.apps.join(', ')}>{n.apps.map(appName).join(', ')}</span>
            </div>
            {#if n.message}<p class="mt-1 text-[12.5px] {n.status === 'error' || n.status === 'conflict' ? 'text-bad' : 'text-muted'}">{n.message}</p>{/if}
            {#if n.checked || n.zone}
              <p class="mt-0.5 text-[12px] text-faint">{#if n.zone}zone <span class="mono">{n.zone}</span>{/if}{#if n.checked}{n.zone ? ' · ' : ''}checked <time datetime={n.checked} title={full(n.checked)}>{ago(n.checked)}</time>{/if}{#if n.changed}{' '}· changed <time datetime={n.changed} title={full(n.changed)}>{ago(n.changed)}</time>{/if}</p>
            {/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="mt-3 text-[13px] text-muted">No app of this project has a domain yet. Add one to an app's web service, prove it above, and its record appears here.</p>
    {/if}
  {/if}
</section>
