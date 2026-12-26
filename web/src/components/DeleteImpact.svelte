<script>
  // What a delete would break (#828): the server's dry run of the delete
  // (dependents, what is destroyed and kept, the cost freed). load() is
  // called again whenever key changes (the dialog's checkboxes);
  // onresult(impact | undefined while loading | null when the check
  // failed) tells the dialog whether it is refused.
  import Skeleton from './Skeleton.svelte'
  import { href } from '../lib/router.svelte.js'
  let { load, key = '', onresult = () => {} } = $props()
  let impact = $state(null)
  let error = $state('')
  let loading = $state(true)
  let seq = 0
  $effect(() => {
    void key
    const n = ++seq
    loading = true; error = ''
    onresult(undefined) // still checking these choices (null: the check failed)
    load().then((r) => { if (n === seq) { impact = r; onresult(r) } })
      .catch((e) => { if (n === seq) { impact = null; error = e.message; onresult(null) } })
      .finally(() => { if (n === seq) loading = false })
  })
  const show = (id) => (id ?? '').replaceAll('--', '/')
  const link = (d) => d.kind === 'app' || d.kind === 'path_route' ? href.app(d.id) : d.kind === 'database' ? href.db(d.id) : ''
  const kinds = { app: 'App', path_route: 'Same domain', database: 'Database', dashboard: 'Dashboard', check: 'Uptime check', status_page: 'Status page', alert_rule: 'Alert rule', pipeline: 'Pipeline', gitops: 'GitOps' }
</script>

<div class="mt-3 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]" aria-live="polite">
  {#if loading && !impact}
    <Skeleton kind="lines" rows={3} label="Checking what depends on it" />
  {:else if error}
    <p class="text-muted">What depends on it could not be checked: {error}</p>
  {:else if impact}
    {#if impact.refused}<p class="mb-2 font-medium text-bad" role="alert">Refused: {impact.refused}</p>{/if}
    {#if impact.dependents?.length}
      <p class="font-semibold text-ink">Depends on it ({impact.dependents.length})</p>
      <ul class="mt-1 space-y-1">
        {#each impact.dependents as d, i (i)}
          <li><span class="text-faint">{kinds[d.kind] ?? d.kind}</span>
            {#if link(d)}<a class="mono text-ink underline-offset-2 hover:underline" href={link(d)}>{show(d.id)}</a>{:else}<span class="mono text-ink">{show(d.id)}</span>{/if}:
            <span class="text-muted">{d.detail}</span></li>
        {/each}
      </ul>
    {:else}
      <p class="text-muted">Nothing else depends on it.</p>
    {/if}
    {#if impact.contents?.length}
      <p class="mt-2 font-semibold text-ink">Removes {impact.contents.length}</p>
      <p class="mono text-muted">{impact.contents.map((c) => show(c.id).split('/').slice(1).join('/')).join(', ')}</p>
    {/if}
    {#if impact.destroyed?.length}
      <p class="mt-2 font-semibold text-ink">Destroyed</p>
      <ul class="list-disc pl-4 text-muted">{#each impact.destroyed as s, i (i)}<li>{s}</li>{/each}</ul>
    {/if}
    {#if impact.kept?.length}
      <p class="mt-2 font-semibold text-ink">Kept</p>
      <ul class="list-disc pl-4 text-muted">{#each impact.kept as s, i (i)}<li>{s}</li>{/each}</ul>
    {/if}
    {#if impact.cost?.monthly > 0}<p class="mt-2 text-muted">Saves about <b class="text-ink">{impact.cost.monthly.toFixed(2)} {impact.cost.currency}</b> a month.</p>{/if}
    {#if impact.approval}<p class="mt-2 text-muted">{impact.approval.message}</p>{/if}
    {#if impact.freeze}<p class="mt-2 text-muted">{impact.freeze.message}</p>{/if}
  {/if}
</div>
