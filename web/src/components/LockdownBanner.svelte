<script>
  // The red banner every signed-in user sees while a lockdown is on
  // (docs/guide/hardening.md#lockdown).
  import Icon from './Icon.svelte'
  import { lockdown } from '../lib/lockdown.svelte.js'
  import { href } from '../lib/router.svelte.js'

  const l = $derived(lockdown.info)
  const since = $derived(l?.since ? new Date(l.since).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' }) : '')
</script>

{#if l?.on}
  <div role="alert" class="border-b border-bad/40 bg-bad/15 px-4 py-2.5 text-[13px] sm:px-6 lg:px-10">
    <p class="mx-auto flex max-w-[1400px] flex-wrap items-center gap-x-2 gap-y-1">
      <span class="text-bad"><Icon name="alert" class="size-4" /></span>
      <b class="font-semibold text-bad">Lockdown{l.scope && l.scope !== 'cluster' ? ` of project ${l.scope}` : ''}: changes are stopped.</b>
      <span class="text-muted">
        Since {since}{l.by ? ` by ${l.by}` : ''}{l.reason ? `: ${l.reason}` : ''}.
        {#if l.exempt}As an admin your changes still work; terminals and file copies ask why.{:else}Everything can be viewed; changes, API tokens and terminals are refused until an admin lifts it.{/if}
      </span>
      {#if l.exempt}<a href={href.users('security')} class="ml-auto text-accent hover:underline">Lift it</a>{/if}
    </p>
  </div>
{/if}
