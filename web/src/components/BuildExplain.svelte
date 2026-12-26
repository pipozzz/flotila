<script>
  // Why a failed build failed (GET /api/apps/{id}/builds/{build}/explain):
  // the kind, one line, a hint with the guide's section and the log lines
  // that matched. Shown above the failed build's log on the Builds tab.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { plural } from '../lib/plural.js'

  let { id, build } = $props()
  let e = $state(null)
  let showLines = $state(true)
  $effect(() => {
    const b = build
    e = null
    if (!b) return
    api.buildExplain(id, b).then((r) => { if (build === b) e = r }).catch(() => {})
  })
  const kinds = {
    dockerfile_missing: 'Dockerfile missing', stack_unknown: 'Stack not detected', git: 'Clone failed', platform: 'Platform not available',
    secrets: 'Secrets found', build_secret: 'Build secret missing', disk_full: 'Disk full', oom: 'Out of memory', push: 'Push refused', base_image: 'Base image',
    dependencies: 'Dependencies', compile: 'Compile error', timeout: 'Timed out', repo_config: 'Config file', start: 'Did not start', lost: 'Node lost', unknown: 'Failed',
  }
</script>

{#if e?.kind}
  <div class="border-b border-line bg-bad/5 px-4 py-3 text-[13px]" role="status">
    <div class="flex items-start gap-2">
      <Icon name="alert" class="mt-0.5 size-4 shrink-0 text-bad" />
      <div class="min-w-0 flex-1">
        <p class="break-words"><span class="chip mr-1.5 h-5 text-[11px] text-bad">{kinds[e.kind] ?? e.kind}</span>{e.summary}</p>
        {#if e.hint}<p class="mt-1 text-muted"><span class="font-medium text-ink">Hint:</span> {e.hint}{#if e.docs}{' '}<a class="text-accent hover:underline" href={e.docs} target="_blank" rel="noopener">Docs</a>{/if}</p>{/if}
        {#if e.lines?.length}
          <button type="button" class="mt-1 inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline" aria-expanded={showLines} onclick={() => (showLines = !showLines)}>
            <Icon name="chevron" class="size-3 transition-transform {showLines ? 'rotate-90' : ''}" />{plural(e.lines.length, 'matching log line')}
          </button>
          {#if showLines}<pre class="mono mt-1.5 max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[11.5px]">{e.lines.join('\n')}</pre>{/if}
        {/if}
      </div>
    </div>
  </div>
{/if}
