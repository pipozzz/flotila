<script>
  // Sign-in history of an account: the own (base /api/me/signins) or a
  // user's for an admin (/api/users/<name>/signins). Successful and failed
  // attempts of the last 90 days, newest first; new devices marked.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'

  let { base = '/api/me/signins' } = $props()

  let list = $state(null)
  let all = $state(false)
  let error = $state(null)
  async function load() { try { list = await api.signIns(base); error = null } catch (e) { error = e } }
  load()

  const method = (m = '') => m.startsWith('reauth:') ? `confirmed (${method(m.slice(7))})` : m === 'password+passkey' ? 'password + passkey' : m === 'password+totp' ? 'password + code' : m.startsWith('sso:') ? `single sign-on (${m.slice(4)})` : m
  const failures = $derived((list ?? []).filter((x) => x.result !== 'ok').length)
  const shown = $derived(all ? (list ?? []) : (list ?? []).slice(0, 10))
</script>

<div>
  {#if error}<ErrorState {error} retry={load} what="the sign-ins" compact class="mb-2" />{/if}
  {#if list === null}
    {#if !error}<Skeleton kind="lines" rows={3} label="Loading sign-ins" />{/if}
  {:else if !list.length}
    <p class="text-[13px] text-faint">No sign-ins in the last 90 days.</p>
  {:else}
    {#if failures}
      <p class="mb-2 text-[12.5px] text-muted">{failures} failed {failures === 1 ? 'attempt' : 'attempts'} in the last 90 days.</p>
    {/if}
    <ul class="divide-y divide-line rounded-lg border border-line">
      {#each shown as x, i (i)}
        <li class="flex flex-wrap items-center gap-3 px-3.5 py-2.5">
          <Icon name={x.result === 'ok' ? 'check' : 'x'} class="size-4 {x.result === 'ok' ? 'text-ok' : 'text-bad'}" />
          <div class="min-w-0 flex-1">
            <p class="flex flex-wrap items-center gap-2 text-[13.5px] font-medium">
              {x.agent || 'Unknown device'}
              {#if x.new_device}<span class="chip !text-[10.5px] text-warn">new device</span>{/if}
              {#if x.result === 'failed'}<span class="chip !text-[10.5px] text-bad">failed</span>{:else if x.result === 'refused'}<span class="chip !text-[10.5px] text-bad">refused</span>{/if}
            </p>
            <p class="text-[12px] text-faint">{x.ip || 'unknown address'} · {method(x.method)}{x.reason ? ` · ${x.reason}` : ''}</p>
            {#if x.groups?.length || x.synced?.length}
              <p class="truncate text-[12px] text-muted" title={[x.groups?.length && `Mapped groups: ${x.groups.join(', ')}`, x.synced?.length && `Changed: ${x.synced.join(', ')}`].filter(Boolean).join('\n')}>
                {#if x.groups?.length}<span class="text-faint">groups</span> {x.groups.join(', ')}{/if}{#if x.synced?.length}{x.groups?.length ? ' · ' : ''}<span class="text-faint">changed</span> {x.synced.join(', ')}{/if}
              </p>
            {/if}
          </div>
          <span class="text-[12px] text-faint" title={new Date(x.time).toLocaleString()}>{ago(x.time)}</span>
        </li>
      {/each}
    </ul>
    {#if list.length > 10}
      <div class="mt-3 flex justify-end">
        <button type="button" class="btn-ghost h-8 border border-line text-[12.5px]" onclick={() => (all = !all)}>{all ? 'Show fewer' : `Show all ${list.length}`}</button>
      </div>
    {/if}
  {/if}
</div>
