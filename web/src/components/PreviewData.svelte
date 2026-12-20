<script>
  // How a preview's database was filled (previews.data): the latest backup
  // of the source environment restored, or a seed command run by the
  // preview's app. Nothing when the database started empty.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  async function load() { try { v = await api.previewData(id) } catch { v = null } }
  $effect(() => { load() })
  const active = $derived(['waiting', 'restoring', 'seeding', 'masking'].includes(v?.status))
  $effect(() => {
    if (!active) return
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  })
  const label = { waiting: 'Waiting for the database', restoring: 'Restoring the backup', seeding: 'Seeding', masking: 'Masking', done: 'Filled', failed: 'Not filled' }
  const tone = $derived(v?.status === 'done' ? 'text-ok' : v?.status === 'failed' ? 'text-bad' : 'text-info')
</script>

{#if v?.status}
  <section class="card mb-6 p-5" aria-labelledby="h-pvd" aria-live="polite">
    <div class="flex items-start gap-3">
      <span class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-info/10 text-info"><Icon name={v.mode === 'seed' ? 'play' : 'download'} class="size-4" /></span>
      <div class="min-w-0 flex-1">
        <h2 id="h-pvd" class="text-[14px] font-semibold">{v.clone ? 'Restore with masking' : 'Preview data'}: <span class={tone}>{label[v.status] ?? v.status}</span>{#if active}<span class="ml-2 inline-block size-2 animate-pulse rounded-full bg-info"></span>{/if}</h2>
        <p class="mt-0.5 text-[13px] text-muted">
          {#if v.clone}
            Snapshot <span class="mono">{v.snapshot}</span>, masked with the rules of <a class="mono text-accent hover:underline" href={href.db(v.source)}>{v.source}</a>.
          {:else if v.mode === 'backup'}
            The latest backup of <a class="mono text-accent hover:underline" href={href.db(v.source)}>{v.source}</a>{#if v.snapshot}: snapshot <span class="mono">{v.snapshot}</span>{#if v.snapshot_time} from {ago(v.snapshot_time)}{/if}{/if}.
          {:else}
            Seed command <code class="mono">{(v.command ?? []).join(' ')}</code> run by <a class="mono text-accent hover:underline" href={href.app(v.app, 'runs')}>{v.app}</a>{#if v.run} (run <span class="mono">{v.run}</span>){/if}.
          {/if}
          Started {ago(v.started)}{#if v.finished}, finished {ago(v.finished)}{/if}.
        </p>
        {#if v.masked}<p class="mt-1.5 flex items-center gap-1.5 text-[12.5px] text-ok"><Icon name="shield" class="size-3.5" />{v.masked} masking rule{v.masked === 1 ? '' : 's'} of the source ran on this copy.</p>{/if}
        {#if v.reason && v.status !== 'masking'}<p class="mt-1.5 text-[12.5px] {v.status === 'failed' ? 'text-bad' : 'text-muted'}">{v.reason}</p>{/if}
      </div>
    </div>
  </section>
{/if}
