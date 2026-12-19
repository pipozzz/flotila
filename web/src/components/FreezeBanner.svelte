<script>
  // A deploy freeze in force in this app's or database's environment
  // (project freezes, server/freeze.go): deployers' changes are refused
  // (or wait for an approval) until it ends; an admin may override it for
  // their own changes in this tab, which the audit log records.
  import { untrack } from 'svelte'
  import Icon from './Icon.svelte'
  import Toggle from './form/Toggle.svelte'
  import { setFreezeOverride, freezeOverridden } from '../lib/api.js'
  import { fleet, can } from '../lib/data.svelte.js'
  import { splitId } from '../lib/format.js'
  import { untilText } from '../lib/freeze.js'

  let { id } = $props()
  const where = $derived(splitId(id))
  const proj = $derived(fleet.projects.find((x) => x.name === where.project))
  const frozen = $derived(proj?.frozen?.[where.environment])
  const protectedEnv = $derived(!!proj?.protected?.some((x) => x.environment === where.environment))
  let override = $state(freezeOverridden())
  $effect(() => { const on = override; untrack(() => setFreezeOverride(on)) })
</script>

{#if frozen}
  <section class="card mt-6 flex flex-wrap items-start gap-3 border-warn/40 bg-warn/[.06] px-5 py-3" aria-label="Deploy freeze">
    <span class="mt-0.5 text-warn"><Icon name="lock" class="size-4" /></span>
    <div class="min-w-0 flex-1 text-[13px]">
      <p class="font-medium">Deploys to {where.environment} are frozen until {untilText(frozen.until)}{#if frozen.reason} ({frozen.reason}){/if}</p>
      <p class="mt-0.5 text-muted">
        {#if can.admin(where.project)}
          Changes by deployers {protectedEnv ? 'wait for an approval, which only admins give during the freeze' : 'are refused'}. You can override the freeze for your own changes; each one is recorded in the audit log.
        {:else}
          Your changes {protectedEnv ? 'wait for an approval by an admin of the project' : 'are refused until it ends; an admin of the project can deploy if it cannot wait'}.
        {/if}
      </p>
    </div>
    {#if can.admin(where.project)}
      <label class="flex items-center gap-2 text-[12.5px] {override ? 'font-medium text-warn' : 'text-muted'}">
        <Toggle bind:checked={override} id="freeze-override" label="Override the freeze for my changes" />Override for my changes
      </label>
    {/if}
  </section>
{/if}
