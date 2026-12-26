<script>
  // Announcements on every page (docs/guide/ui.md#announcements): one
  // line per active announcement, the most severe first; the Markdown body
  // opens on click. A dismissible one closes for this user everywhere.
  import Icon from './Icon.svelte'
  import Markdown from './Markdown.svelte'
  import { announcements, dismissAnnouncement, levelTone } from '../lib/announcements.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { session } from '../lib/data.svelte.js'

  // Dismissals are kept per user account (not for the install token).
  const canDismiss = $derived(session.me?.via === 'session' || session.me?.via === 'token')

  let open = $state({})
  const until = (t) => t ? new Date(t).toLocaleString('en', { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : ''
  async function dismiss(a) {
    try { await dismissAnnouncement(a.id) } catch (e) { toast(e.message, 'bad') }
  }
</script>

{#each announcements.list as a (a.id)}
  {@const tone = levelTone[a.level] ?? levelTone.info}
  <div role={a.level === 'critical' ? 'alert' : 'status'} class="border-b {tone.box} px-4 py-2 text-[13px] sm:px-6 lg:px-10" data-announcement={a.id}>
    <div class="mx-auto flex max-w-[1400px] items-start gap-2">
      <span class="mt-0.5 {tone.text}"><Icon name={tone.icon} class="size-4" /></span>
      <div class="min-w-0 flex-1">
        <p class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <b class="font-semibold {tone.text}">{a.title}</b>
          {#if a.ends}<span class="text-[12px] text-muted">until {until(a.ends)}</span>{/if}
          {#if a.body}
            <button type="button" class="text-[12px] text-accent hover:underline" aria-expanded={!!open[a.id]} onclick={() => (open[a.id] = !open[a.id])}>{open[a.id] ? 'Less' : 'More'}<span class="sr-only"> about {a.title}</span></button>
          {/if}
        </p>
        {#if a.body && open[a.id]}<Markdown text={a.body} class="mt-1.5 text-ink" />{/if}
      </div>
      {#if a.dismissible && canDismiss}
        <button type="button" class="rounded p-0.5 text-muted hover:text-ink" title="Dismiss" onclick={() => dismiss(a)}><Icon name="x" class="size-4" /><span class="sr-only">Dismiss the announcement {a.title}</span></button>
      {/if}
    </div>
  </div>
{/each}
