<script>
  // The in-app inbox as a page (#/inbox): everything the header's bell
  // lists, with older events on demand.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import InboxList from '../components/InboxList.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { inbox, loadInbox, loadOlder, markAllRead } from '../lib/inbox.svelte.js'

  loadInbox()
  let more = $state(false)
  async function older() {
    more = true
    try { await loadOlder() } catch (e) { toast(e.message, 'bad') } finally { more = false }
  }
  async function allRead() {
    try { await markAllRead() } catch (e) { toast(e.message, 'bad') }
  }
</script>

<div class="mx-auto max-w-3xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Inbox</span>
  </nav>
  <div class="mt-3 flex flex-wrap items-end gap-3">
    <div class="flex items-center gap-1.5 flex-1">
      <h1 class="text-[26px] font-semibold tracking-tight">Inbox</h1>
      <HelpLink key="page.inbox" />
    </div>
    <button type="button" class="btn-outline" onclick={allRead} disabled={!inbox.unread}><Icon name="check" class="size-3.5" />Mark all read</button>
  </div>
  <p class="mt-1 text-[13.5px] text-muted">
    What concerns you: what waits for you (approvals, access requests, incidents that paged you), your own deploys and
    tokens, or the events of your <a href={href.account()} class="text-accent hover:underline">personal notifications</a>.
    {inbox.unread ? `${inbox.unread >= 100 ? 'Over 99' : inbox.unread} unread.` : ''}
  </p>

  <div class="mt-6">
    {#if !inbox.available}
      <EmptyState icon="bell" title="No inbox for this sign-in" text="The install token is no user account. Sign in as a user to see what concerns you." doc="/guide/notifications#in-app-inbox" />
    {:else if inbox.error && !inbox.items.length}
      <ErrorState error={inbox.error} retry={loadInbox} what="the inbox" />
    {:else if !inbox.loaded}
      <Skeleton rows={5} />
    {:else if !inbox.items.length}
      <EmptyState icon="bell" title="Nothing here yet" text="Failed and finished deploys you started, approvals waiting for you and incidents that page you show up here." doc="/guide/notifications#in-app-inbox" />
    {:else}
      <div class="card p-1">
        <InboxList items={inbox.items} />
      </div>
      {#if inbox.next}
        <div class="mt-4 text-center"><button type="button" class="btn-outline" onclick={older} disabled={more}>{more ? 'Loading…' : 'Older'}</button></div>
      {/if}
    {/if}
  </div>
</div>
