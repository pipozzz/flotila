<script>
  // What a deploy changes (GET /api/apps/{id}/deploys/diff, or an
  // approval's diff): settings value by value (env values never shown,
  // only that they changed) and, for git builds, the commits in between.
  // changes: [{path, kind, from, to}]; commits: {available, reason, back,
  // commits, total, url} or null (not loaded / not asked for).
  import { ago } from '../lib/format.js'

  let { changes = [], commits = null, empty = 'No settings changed.' } = $props()
  const tone = { added: 'bg-ok/12 text-ok', removed: 'bg-bad/12 text-bad', changed: 'bg-warn/12 text-warn' }
  const isEnv = (p) => p.startsWith('env.')
  const clip = (s) => (s && s.length > 80 ? s.slice(0, 80) + '…' : s)
</script>

<div class="grid grid-cols-[minmax(0,1fr)] gap-3 text-[12.5px]">
  {#if changes?.length}
    <ul class="divide-y divide-line rounded-lg border border-line">
      {#each changes as c (c.path)}
        <li class="flex flex-wrap items-baseline gap-2 px-3 py-1.5">
          <span class="rounded px-1.5 text-[11px] font-medium {tone[c.kind] ?? 'bg-surface-2 text-muted'}">{c.kind}</span>
          <span class="mono min-w-0 break-words text-ink">{c.path}</span>
          {#if isEnv(c.path)}
            <span class="text-faint">value {c.kind}</span>
          {:else if c.kind === 'changed'}
            <span class="mono min-w-0 truncate text-muted line-through decoration-faint" title={c.from}>{clip(c.from)}</span>
            <span class="text-faint">→</span>
            <span class="mono min-w-0 truncate" title={c.to}>{clip(c.to)}</span>
          {:else if c.kind === 'added'}
            <span class="mono min-w-0 truncate" title={c.to}>{clip(c.to)}</span>
          {:else}
            <span class="mono min-w-0 truncate text-muted line-through decoration-faint" title={c.from}>{clip(c.from)}</span>
          {/if}
        </li>
      {/each}
    </ul>
  {:else if changes}
    <p class="text-muted">{empty}</p>
  {/if}
  {#if commits}
    {#if !commits.available}
      <p class="text-faint">Commits: {commits.reason}</p>
    {:else if !commits.commits?.length}
      <p class="text-muted">Same commit.</p>
    {:else}
      <div>
        <p class="label mb-1.5">{commits.back ? 'Commits rolled back' : 'Commits'}{#if commits.total}{' '}· {commits.total}{/if}</p>
        {#if commits.back}<p class="mb-1.5 text-warn">These commits are rolled back: the target runs older code.</p>{/if}
        <ul class="divide-y divide-line rounded-lg border border-line">
          {#each commits.commits as c (c.sha)}
            <li class="flex items-baseline gap-2 px-3 py-1.5">
              {#if c.url}<a class="mono text-accent hover:underline" href={c.url} target="_blank" rel="noopener">{c.sha.slice(0, 7)}</a>{:else}<span class="mono">{c.sha.slice(0, 7)}</span>{/if}
              <span class="min-w-0 flex-1 truncate" title={c.message}>{c.message}</span>
              <span class="shrink-0 text-faint">{c.author}{#if c.time}{' '}· {ago(c.time)}{/if}</span>
            </li>
          {/each}
        </ul>
        <p class="mt-1.5 flex gap-3 text-muted">
          {#if commits.total > commits.commits.length}<span>and {commits.total - commits.commits.length} more</span>{/if}
          {#if commits.url}<a class="text-accent hover:underline" href={commits.url} target="_blank" rel="noopener">View on the forge</a>{/if}
        </p>
      </div>
    {/if}
  {/if}
</div>
