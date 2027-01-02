<script>
  // One log line (#746), shared by an app's and a database's Logs tab and
  // the central log search: time, level, the message of a JSON or logfmt
  // line with a preview of its fields, expandable into all of them. Every
  // value is printed as text (never HTML), masked secrets as they came.
  // theme "term" is the dark live view, "card" the search's light rows.
  import Icon from './Icon.svelte'
  import { fmtTime, preview } from '../lib/logline.js'

  let { line, time = '', num = 0, wrap = false, timeMode = 'absolute', theme = 'card', highlight = false, timeCol = false, id = undefined, now = Date.now(), meta, actions } = $props()
  let open = $state(false)
  const at = $derived(time || line.time)
  const lv = $derived(line.level)
  const bad = $derived(lv === 'error' || lv === 'fatal')
  const term = $derived(theme === 'term')
  const rowTone = $derived(term
    ? (bad ? 'bg-[#fb7185]/[.07] text-[#fda4af]' : lv === 'warn' ? 'text-[#fcd34d]' : lv === 'debug' || lv === 'trace' ? 'text-[#9aa5b6]' : '')
    : (bad ? 'bg-bad/[.05]' : ''))
  const lvTone = $derived(term
    ? (bad ? 'text-[#fda4af]' : lv === 'warn' ? 'text-[#fcd34d]' : lv === 'info' ? 'text-[#93c5fd]' : 'text-[#9aa5b6]')
    : (bad ? 'text-bad' : lv === 'warn' ? 'text-warn' : lv === 'info' ? 'text-muted' : 'text-faint'))
  const faint = $derived(term ? 'text-[#8b96a8]' : 'text-faint')
  const structured = $derived(line.format !== 'text')
  const fieldText = $derived(structured && line.fields.length ? preview(line.fields) : '')
  const flow = $derived(wrap ? 'whitespace-pre-wrap break-all' : 'whitespace-pre')
  async function copy() { try { await navigator.clipboard.writeText(line.raw) } catch {} }
</script>

<div {id} class="group {term ? 'px-3 max-sm:pb-1 hover:bg-white/[.03]' : 'border-b border-line/60 px-4 py-1 hover:bg-surface-2'} {rowTone} {highlight ? (term ? 'outline outline-1 outline-[#60a5fa]/60' : 'bg-info/[.08] ring-1 ring-inset ring-info/40') : ''}">
  <!-- On a phone: time, level and source on one line, the message under them. -->
  <div class="flex gap-3 max-sm:flex-wrap {term ? 'max-sm:gap-y-0' : 'max-sm:gap-y-0.5'}">
    {#if num}<span class="w-10 shrink-0 select-none text-right max-sm:hidden {term ? 'text-[#7c8798]' : 'text-faint'}">{num}</span>{/if}
    {#if at || timeCol}<span class="shrink-0 tabular-nums {timeCol ? 'min-w-[12ch]' : ''} {faint}" title={at || undefined}>{fmtTime(at, timeMode, now)}</span>{/if}
    <span class="w-11 shrink-0 uppercase {lvTone}" title={line.inherited ? 'Continues the line above' : lv ? `Level ${lv}` : 'No level'}>{lv || '·'}</span>
    {@render meta?.()}
    <span class="min-w-0 flex-1 max-sm:order-last max-sm:basis-full {wrap ? '' : 'overflow-hidden text-ellipsis'}">
      {#if structured}
        <span class={flow}>{line.msg || ''}</span>{#if fieldText}<span class="{flow} {faint}">{line.msg ? '  ' : ''}{fieldText}{line.fields.length > 4 ? ` +${line.fields.length - 4}` : ''}</span>{/if}
      {:else}
        <span class={flow}>{line.msg}</span>
      {/if}
    </span>
    {#if structured}
      <button type="button" class="shrink-0 self-start rounded px-1 font-sans text-[11px] {faint} hover:underline" aria-expanded={open}
        aria-label="{open ? 'Hide' : 'Show'} the fields of this line" onclick={() => (open = !open)}>
        <Icon name={open ? 'down' : 'chevron'} class="inline size-3" />{line.format}
      </button>
    {/if}
    {@render actions?.()}
  </div>
  {#if open}
    <div class="my-1 ml-2 rounded-md border {term ? 'border-white/10 bg-white/[.03]' : 'border-line bg-surface-2'} px-3 py-2 font-mono text-[12px]">
      <dl class="grid grid-cols-[minmax(6rem,max-content)_1fr] gap-x-4 gap-y-0.5">
        {#if at}<dt class={faint}>time</dt><dd class="break-all">{at}</dd>{/if}
        {#if lv}<dt class={faint}>level</dt><dd>{lv}</dd>{/if}
        {#if line.msg}<dt class={faint}>message</dt><dd class="whitespace-pre-wrap break-all">{line.msg}</dd>{/if}
        {#each line.fields as [k, v], i (i)}<dt class="break-all {faint}">{k}</dt><dd class="whitespace-pre-wrap break-all">{v}</dd>{/each}
      </dl>
      <button type="button" class="mt-1.5 inline-flex items-center gap-1 font-sans text-[11.5px] {faint} hover:underline" onclick={copy}><Icon name="copy" class="size-3" />Copy the raw line</button>
    </div>
  {/if}
</div>
