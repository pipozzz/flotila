<script>
  // A build's secret scan findings (GET /api/apps/{id}/secret-scans?build=):
  // file, line, rule, the value's first 4 characters and its hash (never
  // the value). Shown above the build's log on the Builds tab; a false
  // positive's hash goes to source.secret_scan.ignore.
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { plural } from '../lib/plural.js'

  let { id, build } = $props()
  let r = $state(null)
  let showIgnored = $state(false)
  $effect(() => {
    const b = build
    r = null
    if (!b) return
    api.secretScans(id, b).then((x) => { if (build === b) r = x }).catch(() => {})
  })
  const scan = $derived(r?.scans?.[0])
  const titles = $derived(Object.fromEntries((r?.rules ?? []).map((x) => [x.name, x.title])))
  const open = $derived((scan?.findings ?? []).filter((f) => !f.ignored))
  const ignored = $derived((scan?.findings ?? []).filter((f) => f.ignored))
  const shown = $derived(showIgnored ? scan?.findings ?? [] : open)
</script>

{#if scan}
  <div class="border-b border-line bg-bad/5 px-4 py-3 text-[13px]" role="status">
    <div class="flex items-start gap-2">
      <Icon name="key" class="mt-0.5 size-4 shrink-0 text-bad" />
      <div class="min-w-0 flex-1">
        <p class="break-words">
          <span class="chip mr-1.5 h-5 text-[11px] text-bad">{scan.status === 'blocked' ? 'Build blocked' : 'Secrets found'}</span>
          The secret scan found {plural(open.length, 'credential')} in the repository{#if scan.summary} ({plural(scan.summary.scanned, 'file')} scanned{scan.summary.scope === 'changed' ? ', changed since the last clean build' : ''}){/if}.
        </p>
        <p class="mt-1 text-muted">Remove them from the repository and rotate them: they are in its history. A false positive: add its hash (or the path) to the secret scan's ignore list in the app's build settings.</p>
        {#if shown.length}
          <div class="mt-2 overflow-x-auto">
            <table class="w-full text-left text-[12.5px]">
              <thead class="text-[11.5px] text-faint"><tr><th class="py-1 pr-3 font-medium">File</th><th class="py-1 pr-3 font-medium">Kind</th><th class="py-1 pr-3 font-medium">Starts with</th><th class="py-1 font-medium">Hash</th></tr></thead>
              <tbody>
                {#each shown as f (f.hash + f.file + f.line)}
                  <tr class="border-t border-line {f.ignored ? 'text-faint' : ''}">
                    <td class="mono break-all py-1 pr-3">{f.file}:{f.line}</td>
                    <td class="py-1 pr-3">{titles[f.rule] ?? f.rule}{#if f.ignored} <span class="chip h-5 text-[11px]">ignored</span>{/if}</td>
                    <td class="mono py-1 pr-3">{f.prefix ? f.prefix + '…' : ''}</td>
                    <td class="mono py-1"><span class="inline-flex items-center gap-1">{f.hash}<Copy text={f.hash} label="Copy the hash of {f.file}:{f.line}" /></span></td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
        {#if ignored.length}
          <button type="button" class="mt-1 text-[12.5px] text-accent hover:underline" aria-pressed={showIgnored} onclick={() => (showIgnored = !showIgnored)}>{showIgnored ? 'Hide' : 'Show'} {plural(ignored.length, 'ignored finding')}</button>
        {/if}
      </div>
    </div>
  </div>
{/if}
