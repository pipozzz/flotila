<script>
  // Browser sessions of an account: the own (base /api/me/sessions) or a
  // user's for an admin (/api/users/<name>/sessions). Revoke one, or all.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let { base = '/api/me/sessions', own = true } = $props()

  let list = $state(null)
  let busy = $state(false)
  async function load() { try { list = await api.sessions(base) } catch (e) { toast(e.message, 'bad') } }
  load()

  // "Firefox on Linux" from a user agent, roughly.
  function device(ua = '') {
    const b = /Edg\//.test(ua) ? 'Edge' : /OPR\//.test(ua) ? 'Opera' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : /curl|Go-http|python/i.test(ua) ? 'Script' : 'Browser'
    const o = /iPhone|iPad/.test(ua) ? 'iOS' : /Android/.test(ua) ? 'Android' : /Mac OS X/.test(ua) ? 'macOS' : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
    return o ? `${b} on ${o}` : b
  }
  const method = (m = '') => m === 'password+passkey' ? 'password + passkey' : m.startsWith('sso:') ? `single sign-on (${m.slice(4)})` : m

  async function revoke(s) {
    busy = true
    try {
      await api.revokeSession(base, s.id)
      if (s.current) { location.reload(); return }
      toast('Session signed out')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function revokeAll() {
    busy = true
    try {
      await api.revokeSessions(base, keep)
      toast(keep ? 'Your other sessions were signed out' : 'All sessions were signed out')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  const others = $derived((list ?? []).filter((s) => !s.current).length)
  // Keep this browser's own session (a token sign-in has none to keep).
  const keep = $derived(own && (list ?? []).some((s) => s.current))
</script>

<div>
  {#if list === null}
    <p class="text-[13px] text-faint">Loading…</p>
  {:else if !list.length}
    <p class="text-[13px] text-faint">No signed-in browsers.</p>
  {:else}
    <ul class="divide-y divide-line rounded-lg border border-line">
      {#each list as s (s.id)}
        <li class="flex flex-wrap items-center gap-3 px-3.5 py-2.5">
          <Icon name="monitor" class="size-4 text-muted" />
          <div class="min-w-0 flex-1">
            <p class="flex items-center gap-2 text-[13.5px] font-medium">{device(s.user_agent)}{#if s.current}<span class="chip !text-[10.5px] text-ok">this browser</span>{/if}</p>
            <p class="text-[12px] text-faint" title={s.user_agent}>{s.ip || 'unknown address'} · {method(s.method)} · signed in {ago(s.created)} · active {ago(s.last_seen)}</p>
          </div>
          <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={() => revoke(s)} disabled={busy}>{s.current ? 'Sign out' : 'Revoke'}</button>
        </li>
      {/each}
    </ul>
  {/if}
  {#if keep ? others > 0 : list?.length}
    <div class="mt-3 flex justify-end">
      <button type="button" class="btn-ghost h-8 border border-line text-[12.5px] text-bad hover:bg-bad/10" onclick={revokeAll} disabled={busy}>
        <Icon name="logout" class="size-3.5" />{keep ? 'Sign out all other sessions' : 'Sign out everywhere'}
      </button>
    </div>
  {/if}
</div>
