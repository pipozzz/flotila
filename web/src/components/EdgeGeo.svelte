<script>
  // The edge's country database (admin), which services' country rules
  // (geo) need: DB-IP's free one with a click, kept current by flotila, or
  // another .mmdb by URL and checksum. Saving re-registers the edge job
  // (server/edgegeo.go, edgegeo_dbip.go).
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { geo = {}, onsaved } = $props()
  let url = $state('')
  let sha = $state('')
  let own = $state(false) // the form for another database
  let saving = $state('') // which button
  $effect(() => { url = geo.geo_db_month ? '' : geo.geo_db_url ?? ''; sha = geo.geo_db_month ? '' : geo.geo_db_sha256 ?? '' })

  const month = $derived(geo.geo_db_month ? new Date(geo.geo_db_month + '-01T00:00:00Z').toLocaleDateString('en', { month: 'long', year: 'numeric', timeZone: 'UTC' }) : '')
  const dirty = $derived(url.trim() !== (geo.geo_db_url ?? '') || sha.trim().toLowerCase() !== (geo.geo_db_sha256 ?? ''))
  const err = $derived(url.trim() && !/^https?:\/\/\S+$/.test(url.trim()) ? 'An http(s) URL.'
    : url.trim() && !/^[0-9a-fA-F]{64}$/.test(sha.trim()) ? 'The SHA-256 of the file at the URL: 64 hex characters.' : '')

  async function save(which) {
    saving = which
    try {
      await api.putEdgeSettings(which === 'remove' ? { geo_db_url: '' } : which === 'dbip' ? { geo_db: 'dbip' } : { geo_db_url: url.trim(), geo_db_sha256: sha.trim().toLowerCase() })
      toast(which === 'remove' ? 'Country database removed; the edge restarts without it' : 'Saved: the edge downloads the database and restarts, one node at a time')
      own = false
      onsaved?.()
    } catch (er) { toast(er.message, 'bad') } finally { saving = '' }
  }
  const submit = (e) => { e.preventDefault(); if (!err) save('own') }
</script>

<section class="mt-10" aria-labelledby="h-egeo">
  <h2 id="h-egeo" class="text-[18px] font-semibold tracking-tight">Country database<HelpLink class="ml-1" key="edge.geo" /></h2>
  <p class="mt-1 max-w-2xl text-[13px] text-muted">Lets services allow or refuse visitors by country (app form → Edge → Countries).</p>
  <div class="card mt-4 p-5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <p class="flex min-w-0 items-start gap-2 text-[13px]">
        {#if month}
          <Icon name="check" class="mt-0.5 size-4 shrink-0 text-ok" /><span>On: DB-IP, {month}. <span class="text-muted">flotila moves to each new month's file at night; the edge restarts with it, one node at a time.</span></span>
        {:else if geo.geo}
          <Icon name="check" class="mt-0.5 size-4 shrink-0 text-ok" /><span class="min-w-0">On: <span class="mono break-all">{geo.geo_db_url}</span>. <span class="text-muted">Keep the file there: the edge downloads it when it starts.</span></span>
        {:else}
          <Icon name="info" class="mt-0.5 size-4 shrink-0 text-muted" /><span class="text-muted">Off: services cannot have country rules.</span>
        {/if}
      </p>
      <div class="flex flex-wrap gap-2">
        {#if geo.geo}<button type="button" class="btn-ghost border border-line" disabled={!!saving} onclick={() => save('remove')}>{saving === 'remove' ? 'Removing…' : 'Remove'}</button>{/if}
        {#if !month}<button type="button" class={geo.geo ? 'btn-ghost border border-line' : 'btn-primary'} disabled={!!saving} onclick={() => save('dbip')}>{saving === 'dbip' ? 'Downloading…' : geo.geo ? "Use DB-IP's instead" : 'Turn on'}</button>{/if}
      </div>
    </div>
    {#if month || !geo.geo}<p class="mt-2 text-[12px] text-muted">The free IP to Country Lite by <a class="text-accent hover:underline" href="https://db-ip.com" target="_blank" rel="noopener noreferrer">DB-IP</a> (CC BY 4.0): credit DB-IP on your site where you use country rules.</p>{/if}
    <button type="button" class="mt-3 text-[12.5px] text-accent hover:underline" aria-expanded={own} aria-controls="egeo-own" onclick={() => (own = !own)}>{geo.geo && !month ? 'Change the file' : 'Use another database'}</button>
    {#if own}
      <form id="egeo-own" class="mt-3" onsubmit={submit} novalidate>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="Database URL" id="egeo-url" hint="A MaxMind-format country database, .mmdb or .mmdb.gz; not a .tar.gz archive.">
            <input id="egeo-url" class="input mono" bind:value={url} placeholder="https://files.example.com/GeoLite2-Country.mmdb" autocomplete="off" />
          </Field>
          <Field label="SHA-256" id="egeo-sha" hint="Of the file at the URL (sha256sum); checked before the edge uses it.">
            <input id="egeo-sha" class="input mono" bind:value={sha} placeholder="64 hex characters" autocomplete="off" />
          </Field>
        </div>
        {#if err}<p class="mt-2 text-[12px] text-bad" role="alert">{err}</p>{/if}
        <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={!!saving || !dirty || !url.trim() || !!err}>{saving === 'own' ? 'Checking…' : 'Save'}</button></div>
      </form>
    {/if}
  </div>
</section>
