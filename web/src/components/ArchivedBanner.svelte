<script>
  // An archived project (server/archive.go): its apps are paused, its
  // databases stopped and the project is read-only until an admin
  // unarchives it in the project settings' Danger zone.
  import CompactBanner from './CompactBanner.svelte'
  import { fleet, can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'

  let { project } = $props()
  const ar = $derived(fleet.projects.find((x) => x.name === project)?.archived)
  const when = $derived(ar ? new Date(ar.at).toLocaleDateString() : '')
</script>

{#if ar}
  <CompactBanner tone="warn" icon="pause" label="Archived project">
    {#snippet summary()}Project {project} is archived since {when}{ar.reason ? ` (${ar.reason})` : ''}: read-only{/snippet}
    {#snippet actions()}
      {#if can.admin(project)}<a class="btn-outline h-8 text-[12.5px]" href={href.project(project, 'danger', 'archive')}>Unarchive…</a>{/if}
    {/snippet}
    <p class="text-muted">Archived by {ar.by || 'someone'}: every app is paused, the databases are stopped (their volumes and backups stay), previews, pipelines, schedules and GitOps wait. Changes are refused until {can.admin(project) ? 'you unarchive it' : 'an admin of the project unarchives it'}.</p>
  </CompactBanner>
{/if}
