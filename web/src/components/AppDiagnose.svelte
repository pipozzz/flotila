<script>
  // Diagnose an app (GET /api/apps/{id}/diagnose, #724): one checklist of
  // what is wrong and what to do, failures first. Each status is an icon
  // and a word (never colour alone); details fold under each check. Copy as
  // Markdown puts the checklist on the clipboard for a support ticket.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import RunbookLink from './RunbookLink.svelte'
  import Icon from './Icon.svelte'
  import QuickFix from './QuickFix.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { diagIcon, diagTone, diagWord, sortChecks, diagMarkdown } from '../lib/diagnose.js'

  let { id } = $props()
  let r = $state(null)
  let error = $state(null)
  let busy = $state(false)

  const load = () => {
    busy = true
    return api.appDiagnose(id).then((x) => { r = x; error = null }).catch((e) => (error = e)).finally(() => (busy = false))
  }
  $effect(() => { id; load() })

  const checks = $derived(sortChecks(r?.checks))
  const summary = $derived(r ? (r.status === 'ok' ? 'Nothing wrong found' : r.counts.fail ? `${r.counts.fail} failing, ${r.counts.warn} to look at` : `${r.counts.warn + r.counts.unknown} to look at`) : '')
  const docsUrl = (p) => `https://flotila.dev${p}`

  async function copy() {
    try {
      await navigator.clipboard.writeText(diagMarkdown(r, location.origin + location.pathname))
      toast('Copied the checklist as Markdown')
    } catch { toast('Could not copy: the browser refused the clipboard', 'bad') }
  }
</script>

<section class="card mb-4 p-4" aria-labelledby="h-diag" aria-busy={busy}>
  <div class="flex flex-wrap items-start gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="h-diag" class="text-[15px] font-semibold">Diagnose</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">What is wrong with this app and what to do, read now from its instances, last deploy, health, the edge, databases, env, volumes, alerts and logs.</p>
    </div>
    <div class="flex shrink-0 items-center gap-2">
      <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={busy} onclick={load}><Icon name="rotate" class="size-3.5" />{busy ? 'Checking…' : 'Run again'}</button>
      <button type="button" class="btn-outline h-8 px-2.5 text-[12.5px]" disabled={!r} onclick={copy}><Icon name="copy" class="size-3.5" />Copy as Markdown</button>
    </div>
  </div>
  {#if error}<ErrorState {error} retry={load} what="the diagnosis" compact={!!r} class="mt-3" />{/if}
  {#if !r}
    {#if !error}<div class="mt-4"><Skeleton rows={5} label="Running the checks" /></div>{/if}
  {:else}
    <p role="status" class="mt-3 flex items-center gap-2 text-[13.5px] font-medium">
      <Icon name={diagIcon[r.status]} class="size-4 {diagTone[r.status]}" />{diagWord[r.status]}: {summary}
      <span class="font-normal text-faint">· {r.counts.ok} ok</span>
    </p>
    <ul class="mt-3 divide-y divide-line rounded-lg border border-line">
      {#each checks as c (c.id)}
        <li class="flex items-start gap-2.5 px-3 py-2.5">
          <Icon name={diagIcon[c.status]} class="mt-0.5 size-4 shrink-0 {diagTone[c.status]}" />
          <div class="min-w-0 flex-1 text-[13px]">
            <p><span class="font-medium">{c.title}</span> <span class="text-[11.5px] font-medium uppercase tracking-wide {diagTone[c.status]}">{diagWord[c.status]}</span></p>
            <p class="mt-0.5 break-words text-muted">{c.finding}</p>
            {#if c.status !== 'ok'}
              {#if c.why}<p class="mt-1 text-[12px] text-faint">Why it matters: {c.why}</p>{/if}
              {#if c.action}<p class="mt-1 text-[12.5px]"><span class="font-medium">What to do:</span> {c.action}</p>{/if}
            {/if}
            {#if c.status !== 'ok' && c.fix}<p class="mt-1.5"><QuickFix fix={c.fix} ondone={load} /></p>{/if}
            {#if c.items?.length && !(c.items.length === 1 && c.items[0] === c.finding)}
              <details class="mt-1.5" open={c.status === 'fail'}>
                <summary class="cursor-pointer text-[12px] text-accent">Details ({c.items.length})</summary>
                <ul class="mono mt-1 space-y-0.5 whitespace-pre-wrap break-words text-[11.5px] text-muted">
                  {#each c.items as it, i (i)}<li>{it}</li>{/each}
                </ul>
              </details>
            {/if}
            {#if c.status !== 'ok' && (c.link || c.docs || c.links?.length)}
              <p class="mt-1.5 flex flex-wrap gap-x-3 text-[12px]">
                {#each c.links ?? [] as l, i (i)}<RunbookLink href={l.url} label={l.label} />{/each}
                {#if c.link}<a class="text-accent hover:underline" href={c.link}>Open<span class="sr-only"> for {c.title}</span></a>{/if}
                {#if c.docs}<a class="text-accent hover:underline" href={docsUrl(c.docs)} target="_blank" rel="noopener noreferrer">Guide<span class="sr-only"> for {c.title}</span></a>{/if}
              </p>
            {/if}
          </div>
        </li>
      {/each}
    </ul>
    {#if r.logs_hidden}<p class="mt-2 text-[12px] text-faint">Log lines are left out: your token has no logs scope.</p>{/if}
  {/if}
</section>
