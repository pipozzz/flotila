<script>
  // Channel form: message templates by event kind (or "default") replacing
  // the built-in text; a preview with sample data per template, and for a
  // saved channel a sample sent to it (one per channel every 10 seconds).
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  // templates: { key: text } (bound); name/kind of the channel; saved: the
  // channel exists (sending needs it); events: the event names; fields and
  // functions: what a template may use (from GET /api/notifications).
  let { templates = $bindable({}), name, kind, saved, events = [], fields = [], functions = [] } = $props()

  const MAX = 4096, COUNT = 20
  const label = (k) => (k === 'default' ? 'Default (every event without its own)' : k.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase()))
  const keys = $derived(Object.keys(templates))
  const free = $derived(['default', ...events].filter((k) => !keys.includes(k)))
  let pick = $state('')
  $effect(() => { if (!free.includes(pick)) pick = free[0] ?? '' })

  const example = '{{.Icon}} {{upper .Kind}}: {{.App}}\n{{.Message}}{{if .Link}}\n{{.Link}}{{end}}'
  function add() {
    if (!pick || keys.length >= COUNT) return
    templates = { ...templates, [pick]: pick === 'default' || !templates.default ? example : templates.default }
    preview(pick)
  }
  function remove(k) {
    const { [k]: _, ...rest } = templates
    templates = rest
    delete previews[k]
  }

  // Previews per key: { loading, text, title, body, error, templated }.
  let previews = $state({})
  let sending = $state('')
  const chanName = () => (/^[a-z][a-z0-9-]{0,30}$/.test(name) ? name : 'new-channel')
  async function preview(k) {
    previews[k] = { ...(previews[k] ?? {}), loading: true }
    try {
      const r = await api.previewNotifyTemplate(chanName(), { kind, event: k, template: templates[k] ?? '' })
      previews[k] = { ...r, loading: false }
    } catch (e) { previews[k] = { loading: false, error: e.message, failed: true } }
  }
  async function send(k) {
    sending = k
    try {
      await api.previewNotifyTemplate(name, { event: k, template: templates[k] ?? '', send: true })
      toast(`Sample of ${label(k).toLowerCase()} sent to ${name}`)
    } catch (e) { toast(e.message, 'bad', 8000) } finally { sending = '' }
  }
  // The server counts bytes (UTF-8), not characters.
  const enc = new TextEncoder()
  const size = (k) => enc.encode(templates[k] ?? '').length
  const tooLong = (k) => size(k) > MAX
</script>

<div>
  <div class="flex flex-wrap items-baseline gap-2">
    <p class="text-[13px] font-medium">Message templates <span class="font-normal text-faint">optional</span></p>
    <p class="text-[12px] text-faint">Your own text instead of the built-in one. The first line is the title (the email subject).</p>
  </div>

  {#if keys.length}
    <ul class="mt-2 grid gap-3">
      {#each keys as k (k)}
        {@const pv = previews[k]}
        <li class="rounded-xl border border-line p-3">
          <div class="flex flex-wrap items-center gap-2">
            <label for="tpl-{k}" class="min-w-0 flex-1 truncate text-[12.5px] font-medium" title={k}>{label(k)}</label>
            <span class="mono text-[11px] {tooLong(k) ? 'text-bad' : 'text-faint'}">{size(k)}/{MAX} B</span>
            <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => preview(k)} disabled={pv?.loading}><Icon name="eye" class="size-3.5" />{pv?.loading ? 'Rendering…' : 'Preview'}</button>
            <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => send(k)} disabled={!saved || sending === k || tooLong(k)}
              title={saved ? 'Send this template with sample data to the channel, as a test message' : 'Save the channel first'}><Icon name="play" class="size-3.5" />{sending === k ? 'Sending…' : 'Send sample'}</button>
            <button type="button" class="btn-ghost size-7 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove the template for {label(k)}" title="Remove" onclick={() => remove(k)}><Icon name="x" class="size-3.5" /></button>
          </div>
          <textarea id="tpl-{k}" class="input mono mt-2 min-h-24 w-full text-[12.5px]" rows="4" spellcheck="false" bind:value={templates[k]} aria-invalid={tooLong(k)}
            onblur={() => previews[k] && preview(k)}></textarea>
          {#if tooLong(k)}<p class="mt-1 text-[12px] text-bad">At most {MAX} bytes.</p>{/if}
          {#if pv && !pv.loading}
            {#if pv.error}
              <p class="mt-2 flex items-start gap-1.5 text-[12px] text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{pv.error}{pv.failed ? '' : ' The built-in text would be sent:'}</span></p>
            {/if}
            {#if pv.text}
              <div class="mt-2 rounded-lg bg-surface-2 px-3 py-2 text-[12.5px]" aria-live="polite">
                <p class="mb-1 text-[11px] uppercase tracking-wide text-faint">{pv.templated ? 'Preview' : 'Built-in text'} · sample {label(pv.event ?? k).toLowerCase()}</p>
                <p class="font-semibold break-words">{pv.title}</p>
                {#if pv.body}<pre class="mt-0.5 whitespace-pre-wrap break-words font-sans">{pv.body}</pre>{/if}
              </div>
            {/if}
          {/if}
        </li>
      {/each}
    </ul>
  {/if}

  <div class="mt-2 flex flex-wrap items-center gap-2">
    {#if free.length && keys.length < COUNT}
      <select class="input h-8 w-auto text-[12.5px]" bind:value={pick} aria-label="Event for the new template">
        {#each free as k (k)}<option value={k}>{label(k)}</option>{/each}
      </select>
      <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={add}><Icon name="plus" class="size-3.5" />Add template</button>
    {:else if keys.length >= COUNT}
      <p class="text-[12px] text-faint">At most {COUNT} templates per channel.</p>
    {/if}
  </div>

  <details class="mt-2 text-[12px] text-muted">
    <summary class="cursor-pointer select-none text-faint hover:text-ink">Fields and functions</summary>
    <div class="mt-2 grid gap-2">
      <p>Go <span class="mono">text/template</span> syntax. Fields: {#each fields as f, i (f)}<span class="mono text-ink">.{f}</span>{i < fields.length - 1 ? ', ' : ''}{/each}.</p>
      <p>Functions: {#each functions as f, i (f)}<span class="mono text-ink">{f}</span>{i < functions.length - 1 ? ', ' : ''}{/each}; for example <span class="mono">{'{{trunc 80 .Message}}'}</span>, <span class="mono">{'{{date "Jan 2 15:04" .Time "Europe/Bratislava"}}'}</span>, <span class="mono">{'{{default "cluster" .Project}}'}</span>.</p>
      <p>No <span class="mono">range</span>, <span class="mono">define</span> or <span class="mono">template</span>. Values are escaped for the channel's format. A template that fails (or takes longer than 200 ms, or writes more than 8 KiB) sends the built-in text. Templates are checked with sample data when you save.</p>
    </div>
  </details>
</div>
