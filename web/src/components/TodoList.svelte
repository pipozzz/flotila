<script>
  // The Overview's to-do list (GET /api/todo): what to act on next, the
  // worst first, each with one button. Hidden while there is nothing.
  import Icon from './Icon.svelte'
  import QuickFix from './QuickFix.svelte'
  import { api } from '../lib/api.js'
  import { diagIcon, diagTone } from '../lib/diagnose.js'
  import { setupOpen } from '../lib/setup.svelte.js'

  const FIRST = 5
  let r = $state(null)
  let all = $state(false)
  let busy = $state(false)
  let failed = $state(false)
  let timer
  let gone = false
  async function load(refresh = false) {
    clearTimeout(timer)
    busy = true
    try { r = await api.todo(refresh === true); failed = false } catch { failed = true } finally { busy = false }
    // What the server is still reading comes with the next look.
    if (!gone) timer = setTimeout(load, r?.pending?.length ? 8000 : 120000)
  }
  $effect(() => { load(); return () => { gone = true; clearTimeout(timer) } })

  // The setup checklist above lists the health checks while it is open.
  const items = $derived((r?.items ?? []).filter((x) => x.kind !== 'health' || !setupOpen()))
  const shown = $derived(all ? items : items.slice(0, FIRST))
  const word = { fail: 'Urgent', warn: 'Soon', info: 'When you have time' }
</script>

{#if items.length}
  <section class="card animate-rise mt-7 overflow-hidden" aria-labelledby="h-todo">
    <div class="flex items-center gap-3 border-b border-line px-4 py-2.5">
      <h2 id="h-todo" class="text-[15px] font-semibold">To do <span class="ml-1 font-normal tabular-nums text-faint">{items.length}</span></h2>
      {#if failed}<span class="text-[12px] text-warn">Could not refresh</span>{/if}
      <button type="button" class="btn-ghost ml-auto h-8 px-2 text-[12.5px]" disabled={busy} onclick={() => load(true)}><Icon name="rotate" class="size-3.5 {busy ? 'animate-spin' : ''}" />Check again</button>
    </div>
    <ul class="divide-y divide-line">
      {#each shown as x (x.id)}
        <li class="flex flex-wrap items-start gap-x-3 gap-y-2 px-4 py-3 sm:flex-nowrap sm:items-center">
          <span class="mt-0.5 shrink-0 sm:mt-0 {diagTone[x.level] ?? 'text-info'}" title={word[x.level]}><Icon name={diagIcon[x.level] ?? 'info'} class="size-4" /><span class="sr-only">{word[x.level]}:</span></span>
          <div class="min-w-0 flex-1 basis-[80%] sm:basis-0">
            <p class="break-words text-[13.5px] font-medium">{x.title}</p>
            {#if x.detail}<p class="mt-0.5 break-words text-[12.5px] text-muted">{x.detail}</p>{/if}
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-2 pl-7 sm:pl-0">
            {#if x.fix}<QuickFix fix={x.fix} ondone={load} />{/if}
            {#if x.link}<a href={x.link} class="{x.fix ? 'btn-ghost' : 'btn-outline'} h-7 px-2.5 text-[12.5px]">{x.button || 'Open'}<span class="sr-only">: {x.title}</span></a>{/if}
          </div>
        </li>
      {/each}
    </ul>
    {#if items.length > FIRST}
      <button type="button" class="w-full border-t border-line px-4 py-2.5 text-[12.5px] font-medium text-accent hover:bg-surface-2/60" aria-expanded={all} onclick={() => (all = !all)}>{all ? `Show the first ${FIRST}` : `Show all ${items.length}`}</button>
    {/if}
  </section>
{/if}
