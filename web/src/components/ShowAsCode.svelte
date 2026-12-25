<script>
  // "Show as code": what a form describes (or a saved app, database or
  // project) as flotila.yaml, CLI commands, a curl request and a Terraform
  // resource, rendered by the server (POST /api/as-code). Secret values are
  // never printed.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { href, go } from '../lib/router.svelte.js'
  import { setDraft } from '../lib/plan.js'

  // kind: app | database | project | env_group | alert_rule | check.
  // id: the record's address (app/database <project>--<env>--<name>, env
  // group <project>/[<env>/]<name>, ...). spec: a function returning the
  // form's body when the dialog opens; without it the saved record is shown.
  // button: false when something else (a "⋯" menu) opens it via bind:open.
  let { kind, id, spec = null, open = $bindable(false), button = true, class: cls = 'btn-ghost', label = 'Show as code' } = $props()
  const tabs = [['yaml', 'flotila.yaml'], ['cli', 'CLI'], ['curl', 'curl'], ['terraform', 'Terraform']]
  let tab = $state('yaml')
  let res = $state(null)
  let error = $state(null)
  let loading = $state(false)

  function load() {
    let body
    try {
      body = { kind, id: typeof id === 'function' ? id() : id }
      if (spec) body.spec = spec()
    } catch (e) { error = e; return }
    loading = true; error = null
    return api.asCode(body).then((r) => {
      res = r
      if (!r[tab]) tab = tabs.find(([k]) => r[k])?.[0] ?? 'yaml'
    }).catch((e) => (error = e)).finally(() => (loading = false))
  }
  $effect(() => { if (open) load() })
  const text = $derived(res?.[tab] ?? '')
  const missing = {
    yaml: 'Not part of flotila.yaml.', cli: 'No CLI command for this yet.',
    curl: 'No API request for this.', terraform: 'Not in the Terraform provider.',
  }
  function plan() {
    setDraft(res.yaml)
    open = false
    go(href.plan())
  }
  function key(e, i) {
    const j = { ArrowRight: (i + 1) % tabs.length, ArrowLeft: (i - 1 + tabs.length) % tabs.length }[e.key]
    if (j === undefined) return
    e.preventDefault(); tab = tabs[j][0]
    queueMicrotask(() => document.getElementById(`ascode-tab-${tab}`)?.focus())
  }
</script>

{#if button}<button type="button" class={cls} aria-haspopup="dialog" aria-expanded={open} onclick={() => (open = true)}><Icon name="code" class="size-3.5" />{label}</button>{/if}

<Modal bind:open wide title="Show as code">
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div class="inline-flex rounded-lg border border-line p-0.5 text-[12.5px]" role="tablist" aria-label="Format">
      {#each tabs as [k, l], i}
        <button type="button" role="tab" id="ascode-tab-{k}" aria-selected={tab === k} aria-controls="ascode-panel" tabindex={tab === k ? 0 : -1}
          onclick={() => (tab = k)} onkeydown={(e) => key(e, i)}
          class="rounded-md px-2.5 py-1 {tab === k ? 'bg-surface-2 font-medium text-ink' : 'text-muted hover:text-ink'} {res && !res[k] ? 'opacity-60' : ''}">{l}</button>
      {/each}
    </div>
    {#if text}<Copy {text} label="Copy {tabs.find(([k]) => k === tab)[1]}" />{/if}
  </div>
  <div id="ascode-panel" role="tabpanel" aria-labelledby="ascode-tab-{tab}">
    {#if error}
      <ErrorState {error} retry={load} what="the code" compact class="mt-3" />
    {:else if res && !text}
      <p class="mt-3 rounded-xl border border-line bg-surface-2 p-4 text-[13px] text-muted">{missing[tab]}</p>
    {:else}
      <pre class="mono mt-3 max-h-[50vh] min-h-40 overflow-auto rounded-xl border border-line bg-surface-2 p-4 text-[12px] leading-relaxed text-ink {loading ? 'opacity-50' : ''}" aria-busy={loading}>{text}</pre>
    {/if}
  </div>
  <p class="mt-3 text-[12.5px] leading-snug">
    Secret values are never shown: env values become <span class="mono">${'{'}NAME{'}'}</span> in flotila.yaml (the CLI reads them
    from its environment{spec ? '' : '; null keeps the saved value'}), <span class="mono">&lt;set me&gt;</span> in commands and
    sensitive variables in Terraform. Run with <span class="mono">FLOTILA_URL</span> and <span class="mono">FLOTILA_TOKEN</span> set.
  </p>
  {#if res?.secrets?.length}
    <p class="mt-1.5 text-[12.5px] leading-snug">Values to fill in: <span class="mono text-ink">{res.secrets.join(', ')}</span></p>
  {/if}
  {#each res?.notes ?? [] as n}
    <p class="mt-1.5 text-[12.5px] leading-snug text-muted">{n}</p>
  {/each}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    {#if res?.yaml && !res.cli_only}<button type="button" class="btn-outline" onclick={plan} disabled={loading}><Icon name="code" class="size-3.5" />Edit and plan…</button>{/if}
  {/snippet}
</Modal>
