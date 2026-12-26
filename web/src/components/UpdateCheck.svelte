<script>
  // Updates (#795, System page): the release this cluster runs, the
  // control plane's daily check of the GitHub releases (admins turn it off
  // or check now) and, when a newer release is out, each newer one's
  // Breaking / action needed text; What's new opens this release's notes.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Markdown from './Markdown.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { whatsNew, loadUpdate, showWhatsNew } from '../lib/whatsnew.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let loadError = $state(null)
  let busy = $state(false)
  let actionError = $state('')
  const u = $derived(whatsNew.update)
  async function load() { loadError = null; if (!(await loadUpdate())) loadError = 'Could not read the update check.' }
  load()
  async function act(f, msg) {
    busy = true; actionError = ''
    try { whatsNew.update = await f(); if (msg) toast(msg) } catch (e) { actionError = e.message } finally { busy = false }
  }
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')
</script>

<section class="card mt-6 overflow-hidden" aria-labelledby="h-upd">
  <div class="flex flex-wrap items-start gap-3 border-b border-line px-5 py-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-upd" class="text-[14px] font-semibold">Updates</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">The control plane asks GitHub for new flotila releases once a day (a plain request, nothing about this cluster is sent) and tells admins and the notification channels (<span class="mono">flotila_update_available</span>).</p>
    </div>
    <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" onclick={() => showWhatsNew()}><Icon name="info" class="size-3.5" />What's new</button>
  </div>
  {#if !u}
    {#if loadError}<ErrorState error={loadError} retry={load} what="the update check" class="m-5" />{:else}<p class="px-5 py-6 text-[13px] text-faint">Loading…</p>{/if}
  {:else}
    <div class="space-y-3 px-5 py-4 text-[13px]">
      {#if u.available}
        <p class="flex items-center gap-2 font-medium text-info"><Icon name="download" class="size-4" />flotila {u.latest.version} is available; this cluster runs {u.version}.</p>
        <ul class="space-y-3">
          {#each u.releases as r (r.version)}
            <li class="rounded-lg border border-line px-3 py-2">
              <p class="flex flex-wrap items-baseline gap-x-2">
                <span class="mono font-medium">{r.version}</span>
                {#if r.published}<span class="text-[12px] text-faint" title={exact(r.published)}>{ago(r.published)}</span>{/if}
                {#if r.url}<a class="ml-auto text-[12.5px] text-accent hover:underline" href={r.url} target="_blank" rel="noopener noreferrer">Release notes<span class="sr-only"> of {r.version}</span></a>{/if}
              </p>
              {#if r.breaking}
                <p class="label mt-2">Breaking / action needed</p>
                <Markdown text={r.breaking} class="mt-1 text-[13px]" />
              {/if}
            </li>
          {/each}
        </ul>
        <p class="text-[12.5px] text-muted">Read each release's actions, then follow <a class="text-accent hover:underline" href="https://flotila.dev/guide/upgrading" target="_blank" rel="noopener noreferrer">Upgrading</a>.</p>
      {:else if !u.configured}
        <p class="text-muted">The update check is off on this control plane (dev mode or <span class="mono">FLOTILA_UPDATE_CHECK_URL=off</span>). Releases: <a class="text-accent hover:underline" href={u.releases_url} target="_blank" rel="noopener noreferrer">GitHub</a>.</p>
      {:else if !u.enabled}
        <p class="text-muted">The update check is turned off{u.by ? ` (by ${u.by})` : ''}. Releases: <a class="text-accent hover:underline" href={u.releases_url} target="_blank" rel="noopener noreferrer">GitHub</a>.</p>
      {:else if u.ok}
        <p class="flex items-center gap-2 text-ok"><Icon name="check" class="size-4" />{u.version} is the newest release <span class="text-faint" title={exact(u.ok)}>(checked {ago(u.ok)})</span></p>
      {:else}
        <p class="text-muted">Not checked yet: the first check runs within a few minutes of the start.</p>
      {/if}
      {#if u.error}<p class="text-[12.5px] text-warn" role="status">The last check failed{u.checked ? ` ${ago(u.checked)}` : ''}: {u.error}</p>{/if}
      {#if actionError}<p class="text-[12.5px] text-bad" role="alert">{actionError}</p>{/if}
      <div class="flex flex-wrap items-center gap-2 pt-1">
        {#if u.configured && u.enabled}
          <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={busy} onclick={() => act(api.checkUpdateNow, 'Checked for updates')}><Icon name="rotate" class="size-3.5" />Check now</button>
        {/if}
        <button type="button" class="btn-ghost h-8 px-3 text-[12.5px]" disabled={busy} onclick={() => act(() => api.putUpdateCheck(!u.enabled), u.enabled ? 'Update check turned off' : 'Update check turned on')}>{u.enabled ? 'Turn the check off' : 'Turn the check on'}</button>
      </div>
    </div>
  {/if}
</section>
