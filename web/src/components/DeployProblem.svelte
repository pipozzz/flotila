<script>
  // Why a deploy failed or is stuck, or what ended its instances later (GET /api/apps/{id}/explain): one
  // line, a hint and the last log lines of the failing instance. Shows
  // nothing while all is well. Without a version it follows the latest
  // deployment and looks again every 10 s.
  import Icon from './Icon.svelte'
  import QuickFix from './QuickFix.svelte'
  import { api } from '../lib/api.js'
  import { when } from '../lib/oncall.js'
  import { href } from '../lib/router.svelte.js'

  let { id, version = undefined, inline = false } = $props()
  let e = $state(null)
  let showLogs = $state(false)
  async function load() {
    try { e = await api.explain(id, version) } catch { e = null }
  }
  $effect(() => {
    load()
    if (version !== undefined) return
    const t = setInterval(load, 10000)
    return () => clearInterval(t)
  })
  const title = $derived(e?.kind === 'node_down' ? 'The app waits for its node' : e?.after_deploy ? 'Why instances are missing' : e?.status === 'failed' ? 'Why the deploy failed' : e?.kind === 'placement' ? 'The deploy cannot start' : 'The deploy is not healthy yet')
  const kindLabel = { node_down: 'Node', stopped: 'Stopped', placement: 'No room', image_pull: 'Image', config: 'Settings', oom: 'Out of memory', crash: 'Crash', depends_on: 'Depends on', health_check: 'Health check', deadline: 'Deadline', verify: 'Verification', verify_alert: 'Alert after deploy' }
</script>

{#if e?.kind}
  {@const bad = e.status === 'failed' || e.after_deploy}
  <section class="{inline ? '' : 'mt-5'} rounded-xl border px-4 py-3 text-[13px] {bad ? 'border-bad/40 bg-bad/[.05]' : 'border-warn/40 bg-warn/[.06]'}" aria-label={title}>
    <div class="flex items-start gap-3">
      <span class="mt-0.5 {bad ? 'text-bad' : 'text-warn'}"><Icon name="alert" class="size-4" /></span>
      <div class="min-w-0 flex-1">
        <p class="font-medium">{title} <span class="ml-1 rounded-md bg-surface-2 px-1.5 py-0.5 text-[11px] font-semibold text-muted">{kindLabel[e.kind] ?? e.kind}</span>
          <span class="ml-1 text-[12px] font-normal text-faint">version {e.version}{#if e.service}{' '}· service {e.service}{/if}</span></p>
        <p class="mt-1 break-words">{e.reason}</p>
        {#if e.hint}<p class="mt-1 text-muted"><span class="font-medium text-ink">Hint:</span> {e.hint}</p>{/if}
        {#if e.fix && version === undefined}<p class="mt-1.5"><QuickFix fix={e.fix} ondone={load} /></p>{/if}
        {#if e.next_try}<p class="mt-1 text-muted">The next instance starts {when(e.next_try)}; Redeploy starts one now.</p>{/if}
        {#if e.kind === 'node_down'}<a class="mt-2 inline-block text-[12.5px] text-accent hover:underline" href={href.cluster()}>Open the Cluster page</a>{/if}
        {#if e.logs?.length}
          <button type="button" class="mt-2 inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline" aria-expanded={showLogs} onclick={() => (showLogs = !showLogs)}>
            <Icon name="chevron" class="size-3 transition-transform {showLogs ? 'rotate-90' : ''}" />Last {e.logs.length} log lines
          </button>
          {#if showLogs}<pre class="mono mt-2 max-h-64 overflow-auto whitespace-pre-wrap rounded-lg bg-surface-2 px-3 py-2 text-[12px]">{e.logs.join('\n')}</pre>{/if}
        {/if}
      </div>
    </div>
  </section>
{/if}
