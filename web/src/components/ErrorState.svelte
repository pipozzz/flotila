<script>
  // An API error where the content would be: what it means (lib/errors.js),
  // the API's message and Retry. compact: one line above content that is
  // still shown (an older copy of a list whose refresh failed).
  import Icon from './Icon.svelte'
  import { explain } from '../lib/errors.js'
  import { href } from '../lib/router.svelte.js'
  import { sys } from '../lib/system.svelte.js'

  let { error, retry = null, what = '', compact = false, class: cls = '' } = $props()
  const x = $derived(explain(error))
  // A role, a freeze, read-only or a conflict is the headline; other
  // failures say what did not load and keep the meaning for the hint.
  const own = $derived(['forbidden', 'frozen', 'readonly', 'conflict', 'held'].includes(x?.kind))
  const title = $derived(own || !what ? (x?.title || 'Something went wrong') : `Could not load ${what}`)
  const hint = $derived(own || !what || !x?.title ? x?.hint : `${x.title}. ${x.hint}`.replace(/\. $/, '.'))
  const icon = $derived({ forbidden: 'lock', frozen: 'pause', readonly: 'pause', conflict: 'rotate' }[x?.kind] ?? 'alert')
  // Not a fault of the page: a role, a freeze or an upgrade (amber); the rest red.
  const warn = $derived(['forbidden', 'frozen', 'readonly', 'held'].includes(x?.kind))
  const box = $derived(warn ? 'border-warn/30 bg-warn/10' : 'border-bad/30 bg-bad/10')
  const ink = $derived(warn ? 'text-warn' : 'text-bad')
  const badge = $derived(warn ? 'bg-warn/10 text-warn' : 'bg-bad/10 text-bad')
  let busy = $state(false)
  async function again() {
    busy = true
    try { await retry() } finally { busy = false }
  }
</script>

{#if x}
  {#if compact}
    <p role="alert" class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border {box} px-3 py-2 text-[13px] {cls}">
      <Icon name={icon} class="size-4 shrink-0 {ink}" />
      <b class="font-medium">{title}</b>
      {#if x.message !== title}<span class="min-w-0 break-words text-muted">{x.message}</span>{/if}
      {#if x.trace}<a class="mono text-[12px] text-info hover:underline" href={href.traces({ trace: x.trace })} title="The control plane's trace of this request">trace {x.trace.slice(0, 8)}</a>{/if}
      {#if retry}<button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px]" onclick={again} disabled={busy}><Icon name="rotate" class="size-3.5 {busy ? 'animate-spin' : ''}" />Retry</button>{/if}
    </p>
  {:else}
    <div role="alert" class="card flex flex-col items-center px-6 py-10 text-center {cls}">
      <span class="flex size-11 items-center justify-center rounded-2xl {badge}"><Icon name={icon} class="size-5" /></span>
      <h2 class="mt-3 text-[15px] font-semibold">{title}</h2>
      {#if x.message !== title && !x.need}<p class="mt-1 max-w-lg break-words text-[13px] text-muted">{x.message}</p>{/if}
      {#if hint}<p class="mt-1 max-w-lg text-[12.5px] text-faint">{hint}</p>{/if}
      <div class="mt-4 flex flex-wrap justify-center gap-2">
        {#if retry && x.kind !== 'forbidden'}<button type="button" class="btn-outline" onclick={again} disabled={busy}><Icon name="rotate" class="size-3.5 {busy ? 'animate-spin' : ''}" />{busy ? 'Retrying…' : 'Retry'}</button>{/if}
        {#if x.trace}<a class="btn-outline" href={href.traces({ trace: x.trace })} title="The control plane's trace of this request"><Icon name="search" class="size-3.5" />Trace {x.trace.slice(0, 8)}</a>{/if}
        {#if x.access && sys.info?.features?.access !== false}<a class="btn-outline" href={href.access()}><Icon name="key" class="size-3.5" />Ask for access</a>{/if}
      </div>
    </div>
  {/if}
{/if}
