<script>
  // The edge's page for hosts without an app (admin): HTML the edge answers
  // with (404) on plain HTTP and on wildcard sites. Pages of one service
  // (maintenance, 502/503/504) are set in the app form instead.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  let page = $state(undefined) // undefined: loading
  let loadError = $state(null)
  const load = () => api.edgePages().then((p) => { page = p.unknown_app ?? ''; loadError = null }).catch((e) => (loadError = e))
  load()

  let open = $state(false)
  let draft = $state('')
  let saving = $state(false)
  const example = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Not here</title>
<h1>There is no site at {http.request.host}</h1>
</html>`
  const draftErr = $derived(
    draft.length > 32768 ? 'At most 32 KiB.'
      : draft.includes('FLOTILA_PAGE') ? 'The page must not contain FLOTILA_PAGE.'
      : /\{(\$|env\.|file\.)/.test(draft) ? '{$…}, {env.…} and {file.…} placeholders are not allowed.' : '')

  function edit() { draft = page || example; open = true }
  async function save(e) {
    e?.preventDefault()
    if (draftErr) return
    saving = true
    try {
      page = (await api.putEdgePages({ unknown_app: draft })).unknown_app
      toast(page ? 'Saved; the edge picks it up within seconds' : 'Back to the default')
      open = false
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-epages">
  <div class="flex flex-wrap items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-epages" class="text-[18px] font-semibold tracking-tight">Unknown app page</h2>
      <p class="mt-1 max-w-2xl text-[13px] text-muted">What the edge answers (404) for a domain no app has, over plain HTTP and on wildcard domains. A service's own maintenance and error pages are in its app form (Edit → service → Maintenance & error pages).</p>
    </div>
    {#if page !== undefined}
      <button type="button" class="btn-ghost border border-line" onclick={edit}><Icon name="settings" class="size-3.5" />Edit</button>
    {/if}
  </div>
  {#if loadError}<ErrorState error={loadError} retry={load} what="the unknown app page" compact class="mt-4" />
  {:else if page === undefined}<Skeleton rows={1} h="h-6" class="mt-4" />{/if}
  {#if page !== undefined}
    <div class="card mt-4 px-5 py-4 text-[13px]">
      {#if page}
        <p class="text-muted">Custom page, {page.length.toLocaleString()} characters.</p>
        <pre class="mono mt-2 max-h-40 overflow-auto rounded-lg bg-surface-2 p-3 text-[12px] text-muted">{page}</pre>
      {:else}
        <p class="text-faint">Default: the text “unknown app”.</p>
      {/if}
    </div>
  {/if}
</section>

<Modal bind:open title="Unknown app page" wide>
  <form onsubmit={save} class="grid gap-4">
    <Field label="HTML" id="ep-html" error={draftErr} hint={'A whole page. Caddy placeholders such as {http.request.host} work. Empty restores the default.'}>
      <textarea id="ep-html" class="input mono min-h-72 py-2 text-[12.5px]" spellcheck="false" bind:value={draft} aria-invalid={!!draftErr}></textarea>
    </Field>
    <div class="flex justify-end gap-2">
      <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
      <button class="btn-primary" disabled={saving || !!draftErr}>{saving ? 'Saving…' : 'Save'}</button>
    </div>
  </form>
</Modal>
