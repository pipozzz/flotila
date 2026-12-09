<script>
  // "Export as code": the project as flotila.yaml (or JSON), to copy, download,
  // or carry on to the plan page. Secrets come back as null (= keep).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'
  import { setDraft } from '../lib/plan.js'

  let { project, class: cls = 'btn-outline' } = $props()
  let open = $state(false)
  let format = $state('yaml')
  let text = $state('')
  let error = $state('')
  let loading = $state(false)

  $effect(() => {
    if (!open) return
    const f = format
    loading = true; error = ''
    api.exportProject(project, f).then((t) => { if (format === f) text = f === 'json' ? pretty(t) : t })
      .catch((e) => (error = e.message)).finally(() => (loading = false))
  })
  const pretty = (t) => { try { return JSON.stringify(JSON.parse(t), null, 2) + '\n' } catch { return t } }
  const file = $derived(format === 'json' ? 'flotila.json' : 'flotila.yaml')
  function download() {
    const url = URL.createObjectURL(new Blob([text], { type: format === 'json' ? 'application/json' : 'application/yaml' }))
    const a = Object.assign(document.createElement('a'), { href: url, download: file })
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  function plan() {
    setDraft(text)
    open = false
    go(href.plan())
  }
</script>

<button type="button" class={cls} onclick={() => (open = true)} title="Export as code"><Icon name="code" class="size-3.5" />Code</button>

<Modal bind:open wide title="Export {project} as code">
  <div class="flex items-center justify-between gap-3">
    <div class="inline-flex rounded-lg border border-line p-0.5 text-[12.5px]" role="group" aria-label="Format">
      {#each [['yaml', 'YAML'], ['json', 'JSON']] as [v, l]}
        <button type="button" aria-pressed={format === v} onclick={() => (format = v)}
          class="rounded-md px-2.5 py-1 {format === v ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'}">{l}</button>
      {/each}
    </div>
    <div class="flex items-center gap-1">
      <Copy {text} label="Copy {file}" />
      <button type="button" class="btn-ghost h-7 px-2 text-[12px]" onclick={download} disabled={!text || loading}><Icon name="download" class="size-3.5" />{file}</button>
    </div>
  </div>
  {#if error}
    <p role="alert" class="mt-3 rounded-lg border border-bad/40 bg-bad/5 px-3 py-2 text-[13px] text-bad">{error}</p>
  {:else}
    <pre class="mono mt-3 max-h-[50vh] min-h-40 overflow-auto rounded-xl border border-line bg-surface-2 p-4 text-[12px] leading-relaxed text-ink {loading ? 'opacity-50' : ''}" aria-busy={loading}>{text}</pre>
  {/if}
  <p class="mt-3 text-[12.5px] leading-snug">
    Keep it in git and run <span class="mono text-ink">flotila plan</span> / <span class="mono text-ink">flotila apply</span> with
    <span class="mono">FLOTILA_URL</span> and <span class="mono">FLOTILA_TOKEN</span>.
    <span class="mono">null</span> keeps a secret value (env values, backup sources) as it is on the server.
  </p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    <button type="button" class="btn-outline" onclick={plan} disabled={!text || loading}><Icon name="code" class="size-3.5" />Edit and plan…</button>
  {/snippet}
</Modal>
