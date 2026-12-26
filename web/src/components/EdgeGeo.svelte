<script>
  // The edge's country database (admin): a MaxMind-format country .mmdb
  // the edge job downloads, which services' country rules (geo) need.
  // Saving re-registers the edge job (server/edgegeo.go).
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let { geo = {}, onsaved } = $props()
  let url = $state('')
  let sha = $state('')
  let saving = $state(false)
  $effect(() => { url = geo.geo_db_url ?? ''; sha = geo.geo_db_sha256 ?? '' })

  const dirty = $derived(url.trim() !== (geo.geo_db_url ?? '') || sha.trim().toLowerCase() !== (geo.geo_db_sha256 ?? ''))
  const err = $derived(url.trim() && !/^https?:\/\/\S+$/.test(url.trim()) ? 'An http(s) URL.'
    : url.trim() && !/^[0-9a-fA-F]{64}$/.test(sha.trim()) ? 'The SHA-256 of the file at the URL: 64 hex characters.' : '')

  async function save(e, remove) {
    e?.preventDefault()
    if (!remove && err) return
    saving = true
    try {
      await api.putEdgeSettings(remove ? { geo_db_url: '' } : { geo_db_url: url.trim(), geo_db_sha256: sha.trim().toLowerCase() })
      toast(remove ? 'Country database removed; the edge restarts without it' : 'Saved: the edge downloads the database and restarts, one node at a time')
      onsaved?.()
    } catch (er) { toast(er.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-egeo">
  <h2 id="h-egeo" class="text-[18px] font-semibold tracking-tight">Country database<HelpLink class="ml-1" key="edge.geo" /></h2>
  <p class="mt-1 max-w-2xl text-[13px] text-muted">Services' country rules (app form → Edge → Countries) look the client's IP up in this file. A MaxMind-format country database (<span class="mono">.mmdb</span> or <span class="mono">.mmdb.gz</span>), for example DB-IP's free IP to Country Lite (CC BY 4.0: credit DB-IP where you use it). The edge downloads it when it starts, so keep the URL reachable; a new month's file means a new URL and checksum here.</p>
  <form class="card mt-4 p-5" onsubmit={(e) => save(e, false)} novalidate>
    <p class="flex items-center gap-2 text-[13px]">
      {#if geo.geo}<Icon name="check" class="size-4 text-ok" /><span>In use by the edge.</span>{:else}<Icon name="info" class="size-4 text-muted" /><span class="text-muted">None: services cannot have country rules.</span>{/if}
    </p>
    <div class="mt-4 grid gap-4 sm:grid-cols-2">
      <Field label="Database URL" id="egeo-url" hint="The file itself, not a .tar.gz archive.">
        <input id="egeo-url" class="input mono" bind:value={url} placeholder="https://download.db-ip.com/free/dbip-country-lite-2026-12.mmdb.gz" autocomplete="off" />
      </Field>
      <Field label="SHA-256" id="egeo-sha" hint="Of the file at the URL (sha256sum); checked before the edge uses it.">
        <input id="egeo-sha" class="input mono" bind:value={sha} placeholder="64 hex characters" autocomplete="off" />
      </Field>
    </div>
    {#if err}<p class="mt-2 text-[12px] text-bad" role="alert">{err}</p>{/if}
    <div class="mt-4 flex justify-end gap-2">
      {#if geo.geo}<button type="button" class="btn-ghost border border-line" disabled={saving} onclick={(e) => save(e, true)}>Remove</button>{/if}
      <button class="btn-primary" disabled={saving || !dirty || !url.trim() || !!err}>{saving ? 'Checking…' : 'Save'}</button>
    </div>
  </form>
</section>
