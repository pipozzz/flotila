<script>
  import { plural } from '../lib/plural.js'
  // Import a .env file into an app's env or an env group: paste or pick a
  // file, preview (the server parses it and compares key names with what is
  // stored: added, changed, unchanged; values never come back), then one
  // PATCH env_import, so the env history gets one version.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  // target: { app[, service] } or { project, environment, group }
  let { open = $bindable(false), target, label = '', onapplied = () => {} } = $props()

  let text = $state('')
  let preview = $state(null)
  let previewed = $state('') // the text the preview is of
  let error = $state('')
  let busy = $state(false)
  let removeMissing = $state(false)
  $effect(() => { if (open) { text = ''; preview = null; previewed = ''; error = ''; removeMissing = false } })

  const stale = $derived(preview && previewed !== text)
  const counts = $derived.by(() => {
    const c = { added: 0, changed: 0, unchanged: 0 }
    for (const k of preview?.keys ?? []) c[k.status] = (c[k.status] ?? 0) + 1
    return c
  })
  const changes = $derived(counts.added + counts.changed + (removeMissing ? preview?.missing?.length ?? 0 : 0))
  const canApply = $derived(preview && !stale && !preview.errors.length && preview.keys.length && changes > 0)

  async function pick(e) {
    const f = e.currentTarget.files?.[0]
    e.currentTarget.value = ''
    if (!f) return
    if (f.size > 1 << 20) { error = 'That file is over 1 MiB.'; return }
    text = await f.text(); error = ''
    check()
  }
  async function check(e) {
    e?.preventDefault()
    if (!text.trim()) return
    busy = true
    try {
      preview = await api.previewDotenv(text, target); previewed = text; error = ''
    } catch (err) { error = err.message; preview = null } finally { busy = false }
  }
  async function apply() {
    busy = true
    try {
      const r = target.app
        ? await api.importAppEnv(target.app, text, removeMissing, target.service)
        : await api.importGroupEnv(target.project, target.group, target.environment ?? '', text, removeMissing)
      toast(`Imported ${plural(changes, 'change')}${target.app ? '; deploying' : r?.rollout ? ' · redeploying the apps that take the group' : ''}`)
      for (const w of r?.warnings ?? []) toast(w.startsWith('env: ') ? w.slice(5) : `Policy warning: ${w}`, 'bad', 8000)
      open = false
      onapplied()
    } catch (err) {
      toast(err.message, err.held ? 'ok' : 'bad', 6000)
      if (err.held) open = false
    } finally { busy = false }
  }
  const tone = { added: 'text-ok', changed: 'text-warn', unchanged: 'text-faint' }
  const mark = { added: '+', changed: '~', unchanged: '=' }
</script>

<Modal bind:open title="Import .env{label ? ` into ${label}` : ''}" wide>
  {#snippet children()}
    <form id="envimp-form" class="grid gap-3 text-ink" onsubmit={check} novalidate>
      <div class="flex flex-wrap items-center gap-2">
        <label class="btn-ghost h-8 cursor-pointer text-[12.5px]"><Icon name="upload" class="size-3.5" />Choose file
          <input type="file" accept=".env,text/plain,*" class="sr-only" onchange={pick} /></label>
        <span class="text-[12px] text-faint">or paste it below. <code class="mono">export</code>, comments and quotes are understood; <code class="mono">$VAR</code> is not expanded.</span>
      </div>
      <label class="sr-only" for="envimp-src">.env file</label>
      <textarea id="envimp-src" bind:value={text} spellcheck="false" autocomplete="off" placeholder={'# .env\nDATABASE_URL=postgres://…\nSECRET_KEY="multi\nline"'}
        class="input mono h-40 resize-y py-2 text-[12.5px] leading-relaxed"></textarea>
      {#if error}<p role="alert" class="text-[12.5px] text-bad">{error}</p>{/if}
      {#if preview}
        <div class="rounded-lg border border-line p-3 {stale ? 'opacity-60' : ''}" aria-live="polite">
          {#if stale}<p class="mb-2 text-[12px] text-warn">The text changed: preview again.</p>{/if}
          <p class="text-[12.5px] text-muted">{plural(preview.keys.length, 'variable')}: <span class="text-ok">{counts.added} new</span>, <span class="text-warn">{counts.changed} changed</span>, {counts.unchanged} unchanged</p>
          {#if preview.keys.length}
            <ul class="mt-2 flex flex-wrap gap-1">
              {#each preview.keys as k (k.key)}<li class="chip mono !text-[11px] {tone[k.status] ?? ''}" title="line {k.line}{k.status ? ` · ${k.status}` : ''}{k.credential ? ` · looks like ${k.credential}` : ''}">{mark[k.status] ?? ''}{k.key}{#if k.credential}<Icon name="key" class="ml-1 size-3 text-warn" />{/if}</li>{/each}
            </ul>
            {#if preview.keys.some((k) => k.credential)}
              <p class="mt-2 text-[12px] text-warn">Looks like a credential, so treated as a secret (masked in output, stale secret reminders): {preview.keys.filter((k) => k.credential).map((k) => `${k.key} (${k.credential})`).join(', ')}.</p>
            {/if}
          {/if}
          {#if preview.errors.length}
            <ul class="mt-3 grid gap-0.5 text-[12px] text-bad" role="alert">
              {#each preview.errors as e (e.line)}<li><span class="mono">line {e.line}</span>: {e.error}</li>{/each}
            </ul>
            <p class="mt-1 text-[12px] text-muted">Fix these lines to import; nothing is saved while the file has errors.</p>
          {/if}
          {#each preview.duplicates as d (d.key)}
            <p class="mt-2 text-[12px] text-warn"><span class="mono">{d.key}</span> is set on lines {d.lines.join(', ')}; the last one wins.</p>
          {/each}
          {#if preview.missing?.length}
            <label class="mt-3 flex items-start gap-2 text-[12.5px]">
              <input type="checkbox" class="mt-0.5" bind:checked={removeMissing} />
              <span>Also remove the {plural(preview.missing.length, 'variable')} not in the file:
                {#each preview.missing as k, i (k)}<span class="mono {removeMissing ? 'text-bad line-through' : ''}">{k}</span>{i < preview.missing.length - 1 ? ', ' : ''}{/each}</span>
            </label>
          {/if}
          {#if !preview.errors.length && preview.keys.length && changes === 0}<p class="mt-2 text-[12.5px] text-muted">Nothing to change.</p>{/if}
        </div>
      {/if}
    </form>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    {#if !preview || stale}
      <button type="submit" form="envimp-form" class="btn-primary" disabled={busy || !text.trim()}>{busy ? 'Reading…' : 'Preview'}</button>
    {:else}
      <button type="button" class="btn-primary" disabled={busy || !canApply} onclick={apply}>{busy ? 'Importing…' : `Import ${plural(changes, 'change')}`}</button>
    {/if}
  {/snippet}
</Modal>
