<script>
  // Account page: the caller's Slack links (GET /api/me/slack). A link lets
  // the Approve, Reject and Acknowledge buttons in flotila's Slack messages
  // act as this user. A one-time code (10 minutes) is typed into Slack as
  // /flotila link CODE; a link is removed here or with /flotila unlink.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import HelpLink from './HelpLink.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let data = $state(null) // {links, channels}
  let error = $state(null)
  let code = $state(null) // {code, expires, command}
  let busy = $state(false)

  const load = () => api.mySlack().then((d) => { data = d; error = null }).catch((e) => { error = e })
  load()

  async function make() {
    busy = true
    try { code = await api.createSlackCode() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  async function unlink(l) {
    busy = true
    try {
      await api.deleteSlackLink(l.id)
      toast('Slack account unlinked.')
      await load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
  const exact = (t) => (t ? new Date(t).toLocaleString() : '')
</script>

<section class="card mt-6 p-6" aria-labelledby="h-slack">
  <div class="flex items-center gap-1">
    <h2 id="h-slack" class="text-[15px] font-semibold">Slack</h2>
    <HelpLink key="card.slackButtons" />
  </div>
  <p class="mt-1 text-[13px] text-muted">Link your Slack account so the Approve, Reject and Acknowledge buttons in flotila's Slack messages act as you, with your roles.</p>
  {#if error}<ErrorState {error} retry={load} what="your Slack links" compact class="mt-3" />{/if}
  {#if !data}
    {#if !error}<Skeleton rows={1} h="h-10" kind="lines" class="mt-4" />{/if}
  {:else}
    {#if !data.channels.length}
      <p class="mt-3 text-[12.5px] text-faint">No Slack channel has buttons yet: an admin turns them on in a Slack channel's settings on the Notifications page.</p>
    {/if}
    {#if data.links.length}
      <ul class="mt-4 divide-y divide-line rounded-lg border border-line">
        {#each data.links as l (l.id)}
          <li class="flex flex-wrap items-center gap-3 px-3.5 py-2.5 text-[13px]">
            <Icon name="check" class="size-3.5 text-ok" />
            <span class="min-w-0 flex-1"><span class="font-medium">{l.slack_name || l.slack_user}</span>
              <span class="mono text-[12px] text-faint">{l.team}/{l.slack_user}</span>
              <span class="block text-[12px] text-faint">Linked <span title={exact(l.linked)}>{ago(l.linked)}</span> {l.via === 'sso_email' ? 'by your SSO email' : 'with a code'}</span></span>
            <button type="button" class="btn-ghost h-8 text-[12.5px] text-bad" disabled={busy} onclick={() => unlink(l)} aria-label="Unlink {l.slack_name || l.slack_user}"><Icon name="x" class="size-3.5" />Unlink</button>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="mt-4 text-[13px] text-faint">No Slack account linked.</p>
    {/if}
    {#if code}
      <div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]" aria-live="polite">
        <p class="font-medium">Type this in Slack</p>
        <p class="mono mt-1.5 flex items-center gap-1 text-[14px]">{code.command}<Copy text={code.command} label="Copy the Slack command" /></p>
        <p class="mt-1 text-muted">Works once, until {new Date(code.expires).toLocaleTimeString()}. Anyone who types it acts as you: keep it to yourself.</p>
      </div>
    {/if}
    <div class="mt-4">
      <button type="button" class="btn-outline h-9 text-[12.5px]" disabled={busy} onclick={make}><Icon name="plus" class="size-3" />{code ? 'Make a new code' : 'Make a link code'}</button>
    </div>
  {/if}
</section>
