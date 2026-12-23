<script>
  // Account page: the caller's on-call calendar feed (GET/POST/DELETE
  // /api/me/oncall/calendar), a secret URL with their own shifts across
  // every schedule of their projects for calendar apps. The URL is shown
  // only when made; a new one stops the old one.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let feed = $state(null) // {enabled, created}
  let error = $state(null)
  let url = $state('') // only right after making it
  let busy = $state(false)
  let confirm = $state('') // '' | 'rotate' | 'remove'
  let confirmOpen = $state(false)

  const load = () => api.myCalendarFeed().then((f) => { feed = f; error = null }).catch((e) => { error = e })
  load()

  const full = (u) => (u.startsWith('/') ? location.origin + u : u)
  const webcal = $derived(url.replace(/^https?:\/\//, 'webcal://'))
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')

  async function make() {
    busy = true
    try {
      const r = await api.createMyCalendarFeed()
      feed = { enabled: true, created: r.created }
      url = full(r.url)
      toast(confirm === 'rotate' ? 'New calendar URL made; the old one no longer works.' : 'Calendar URL made.')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false; confirmOpen = false }
  }
  async function remove() {
    busy = true
    try {
      await api.deleteMyCalendarFeed()
      feed = { enabled: false }
      url = ''
      toast('Calendar URL removed.')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false; confirmOpen = false }
  }
  function ask(what) { confirm = what; confirmOpen = true }
</script>

<section class="card mt-6 p-6" aria-labelledby="h-ocal">
  <h2 id="h-ocal" class="text-[15px] font-semibold">On-call calendar</h2>
  <p class="mt-1 text-[13px] text-muted">Your own shifts across every <a class="text-accent hover:underline" href={href.oncall()}>on-call schedule</a> of your projects, from last week to 90 days ahead, as a feed for Google Calendar, Apple Calendar or Outlook. They subscribe to the URL without signing in, so keep it to yourself.</p>
  {#if error}<ErrorState {error} retry={load} what="your calendar feed" compact class="mt-3" />{/if}
  {#if !feed}
    {#if !error}<Skeleton rows={1} h="h-10" kind="lines" class="mt-4" />{/if}
  {:else}
    {#if url}
      <div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]">
        <p class="font-medium">Your calendar URL</p>
        <p class="mt-0.5 text-muted">Shown only now. Paste it into your calendar app's "subscribe" or "from URL" option, or open the subscribe link.</p>
        <p class="mono mt-1.5 flex items-center gap-1 break-all">{url}<Copy text={url} label="Copy the calendar URL" /></p>
        <a class="btn-outline mt-2 h-8 text-[12.5px]" href={webcal}><Icon name="clock" class="size-3.5" />Subscribe in your calendar app</a>
      </div>
    {:else if feed.enabled}
      <p class="mt-4 flex items-center gap-2 text-[13px]"><Icon name="check" class="size-3.5 text-ok" /><span>On: a calendar URL made <span title={exact(feed.created)}>{ago(feed.created)}</span>.</span></p>
      <p class="mt-1 text-[12.5px] text-faint">The URL is shown only when made. Lost it? Make a new one; the old one then stops working.</p>
    {:else}
      <p class="mt-4 text-[13px] text-faint">Off: no calendar URL yet.</p>
    {/if}
    <div class="mt-4 flex flex-wrap items-center gap-2">
      {#if feed.enabled}
        <button type="button" class="btn-outline h-9 text-[12.5px]" disabled={busy} onclick={() => ask('rotate')}><Icon name="rotate" class="size-3.5" />New URL</button>
        <button type="button" class="btn-ghost h-9 text-[12.5px] text-bad" disabled={busy} onclick={() => ask('remove')}><Icon name="x" class="size-3.5" />Remove</button>
      {:else}
        <button type="button" class="btn-primary h-9" disabled={busy} onclick={make}><Icon name="plus" class="size-3" />{busy ? 'Making…' : 'Make a calendar URL'}</button>
      {/if}
    </div>
  {/if}
</section>

<Modal bind:open={confirmOpen} title={confirm === 'rotate' ? 'Make a new calendar URL?' : 'Remove the calendar URL?'}>
  <p>{confirm === 'rotate' ? 'The current URL stops working at once: calendars subscribed to it stop updating until you subscribe to the new one.' : 'The URL stops working at once and calendars subscribed to it stop updating. You can make a new one later.'}</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    {#if confirm === 'rotate'}
      <button type="button" class="btn-primary" disabled={busy} onclick={make}>{busy ? 'Making…' : 'Make a new URL'}</button>
    {:else}
      <button type="button" class="btn-danger" disabled={busy} onclick={remove}>{busy ? 'Removing…' : 'Remove'}</button>
    {/if}
  {/snippet}
</Modal>
