<script>
  // The app's Sentry DSN (GET/POST/DELETE /api/apps/{id}/sentry): apps
  // with a Sentry SDK send their errors into the error groups with it.
  // The key is kept by its hash, so the DSN shows once, when the
  // project's admin makes or rotates it; revoking stops it at once.
  import Copy from './Copy.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id } = $props()
  let st = $state(null)
  let dsn = $state('') // shown once
  let busy = $state(false)

  async function load() {
    try { st = await api.sentryKey(id) } catch { st = null }
  }
  $effect(() => { id; dsn = ''; load() })

  async function make() {
    if (st?.enabled && !confirm('Rotate the DSN key? Apps sending with the old DSN stop being accepted at once.')) return
    busy = true
    try {
      const r = await api.sentryKeyMake(id)
      dsn = r.dsn
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function revoke() {
    if (!confirm('Revoke the DSN key? Events sent with it are refused from now on.')) return
    busy = true
    try {
      await api.sentryKeyRevoke(id)
      dsn = ''
      await load()
      toast('DSN key revoked')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

{#if st}
  <section class="card mt-4 px-4 py-3" aria-labelledby="sentry-dsn-h">
    <div class="flex flex-wrap items-center gap-2">
      <h3 id="sentry-dsn-h" class="text-[13px] font-medium">Sentry SDKs</h3>
      <HelpLink key="sentry.dsn" />
      {#if st.enabled}<span class="chip !text-[11px] border-ok/50 bg-ok/10 text-ok">DSN on</span>{/if}
      {#if can.admin(id)}
        <span class="ml-auto flex gap-2">
          <button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={make}>{st.enabled ? 'Rotate' : 'Make a DSN'}</button>
          {#if st.enabled}<button type="button" class="btn-outline h-7 px-2.5 text-[12.5px]" disabled={busy} onclick={revoke}>Revoke</button>{/if}
        </span>
      {/if}
    </div>
    <p class="mt-1 text-[12px] text-muted">
      Apps that use a Sentry SDK can send their exceptions here: set the SDK's DSN and they are grouped with the errors from the logs (marked <span class="mono">sdk</span>). User, request, cookie and header data is dropped.
    </p>
    {#if dsn}
      <div class="mt-2 rounded-md border border-warn/50 bg-warn/10 px-3 py-2">
        <p class="text-[12px]">Copy it now: the DSN is shown only once.</p>
        <div class="mt-1 flex items-center gap-1">
          <code class="mono min-w-0 flex-1 break-all text-[12px]">{dsn}</code>
          <Copy text={dsn} label="Copy the DSN" />
        </div>
      </div>
    {:else if st.enabled && st.key}
      <p class="mt-2 text-[12px] text-muted">Key <span class="mono">{st.key.hint}…</span> made {new Date(st.key.created).toLocaleString()}{#if st.key.by} by {st.key.by}{/if}; events go to <span class="mono break-all">{st.endpoint}/{st.key.project_id}</span>.</p>
    {/if}
  </section>
{/if}
