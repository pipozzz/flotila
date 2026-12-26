<script>
  // Hardening (admin): the root token's mode (full or break-glass only)
  // and who may reach the admin UI at flotila's domain (everyone, a list
  // of addresses, or private networks). A list that leaves out the
  // caller's own address asks before saving (409 admin_lockout). Which
  // kinds of outbound requests may reach private networks (the rest
  // never: loopback, cloud metadata and the cluster's ports stay refused).
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'

  let view = $state(null)
  let error = $state(null)
  let rootMode = $state('full')
  let access = $state('all') // all | list | private
  let list = $state('')
  let saving = $state(false)
  let lockout = $state('') // the 409's message, asking to confirm
  let lockoutOpen = $state(false)
  let outbound = $state([]) // kinds allowed on private networks
  let publicShares = $state(false)

  // What each opt-in kind is, for the checkboxes.
  const outboundInfo = {
    webhooks: ["Project webhooks", "Outgoing webhooks and status page subscribers' webhooks (set by project admins and deployers)."],
    checks: ['Uptime checks', 'HTTP, TCP and DNS checks the control plane runs, e.g. of internal services (set by deployers).'],
    contacts: ['Users\' contact methods', 'Webhook, Slack, ntfy… URLs users give for on-call pages and personal notifications.'],
    gitops: ['GitOps URLs and SSH git hosts', 'flotila.yaml files a project follows at a URL (set by project admins), and git hosts the control plane reaches over SSH for deploy keys (set by deployers).'],
    log_drains: ['Log drains', 'Loki, HTTP and syslog drains (set by project admins).'],
  }

  function show(v) {
    view = v
    rootMode = v.root_token
    access = !v.admin_allow.length ? 'all' : v.admin_allow[0] === 'private' ? 'private' : 'list'
    list = access === 'list' ? v.admin_allow.join('\n') : ''
    outbound = [...(v.outbound_private ?? [])]
    publicShares = !!v.public_shares
  }
  const load = () => api.hardening().then((v) => { show(v); error = null }).catch((e) => { error = e })
  load()

  const entries = $derived(list.split(/[\s,]+/).filter(Boolean))
  const cidrRe = /^([0-9]{1,3}(\.[0-9]{1,3}){3}|[0-9a-fA-F:]*:[0-9a-fA-F:.]*)(\/[0-9]{1,3})?$/
  const listErr = $derived(access !== 'list' ? ''
    : !entries.length ? 'Add at least one address or CIDR range, or choose Everyone.'
    : entries.length > 20 ? 'At most 20 entries: use wider ranges.'
    : entries.find((e) => !cidrRe.test(e)) ? `“${entries.find((e) => !cidrRe.test(e))}” is not an address or CIDR range.`
    : '')
  const allow = $derived(access === 'all' ? [] : access === 'private' ? ['private'] : entries)
  const outboundSorted = $derived([...outbound].sort())
  const outboundChanged = $derived(view && JSON.stringify(outboundSorted) !== JSON.stringify([...(view.outbound_private ?? [])].sort()))
  const changed = $derived(view && (rootMode !== view.root_token || JSON.stringify(allow) !== JSON.stringify(view.admin_allow) || outboundChanged || publicShares !== !!view.public_shares))
  const noAdmin = $derived(view && view.admins === 0)

  async function put(confirm = false) {
    saving = true
    try {
      const body = { confirm }
      if (rootMode !== view.root_token) body.root_token = rootMode
      if (JSON.stringify(allow) !== JSON.stringify(view.admin_allow)) body.admin_allow = allow
      if (outboundChanged) body.outbound_private = outboundSorted
      if (publicShares !== !!view.public_shares) body.public_shares = publicShares
      show(await api.putHardening(body))
      lockoutOpen = false
      toast('Hardening saved')
    } catch (e) {
      if (e.status === 409 && e.body?.code === 'admin_lockout') { lockout = e.message; lockoutOpen = true }
      else toast(e.message, 'bad')
    } finally { saving = false }
  }
  function save(e) {
    e.preventDefault()
    if (listErr) return
    put(false)
  }
</script>

<section class="mt-10" aria-labelledby="h-hardening">
  <div>
    <h2 id="h-hardening" class="inline text-[18px] font-semibold tracking-tight">Hardening</h2>
    <HelpLink class="ml-1" key="card.hardening" />
  </div>
  <p class="mt-1 text-[13px] text-muted">Limit the root token (<code>FLOTILA_TOKEN</code>) to emergencies and keep the admin UI off the open internet. <a class="text-accent hover:underline" href="https://flotila.dev/guide/hardening" target="_blank" rel="noreferrer">Production checklist</a></p>
  {#if error}<ErrorState {error} retry={load} what="the hardening settings" compact={!!view} class="mt-4" />{/if}
  {#if !view && !error}<Skeleton rows={3} h="h-14" class="mt-4" />{/if}
  {#if view}
    {#if view.dev}
      <p class="mt-3 flex items-center gap-2 rounded-lg border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" class="size-4" />Development mode (<code>FLOTILA_DEV=true</code>): without a root token and users anyone is an admin. Never run it like this in production.</p>
    {/if}
    <form class="card mt-4 grid gap-6 px-5 py-4" onsubmit={save} novalidate>
      <fieldset>
        <legend class="text-[13.5px] font-medium">Root token</legend>
        <div class="mt-2 grid gap-2.5">
          <label class="flex items-start gap-2.5 text-[13px]">
            <input type="radio" class="mt-0.5 size-4" name="hd-root" value="full" bind:group={rootMode} />
            <span>Full admin<span class="block text-[12px] text-faint">Works like an admin's API token, without two-factor sign-in, scopes or rate limits.</span></span>
          </label>
          <label class="flex items-start gap-2.5 text-[13px] {noAdmin ? 'opacity-60' : ''}" title={noAdmin ? 'Add an enabled admin user first: until then the root token is the only way in.' : ''}>
            <input type="radio" class="mt-0.5 size-4" name="hd-root" value="break_glass" bind:group={rootMode} disabled={noAdmin && view.root_token !== 'break_glass'} />
            <span>Break-glass only
              <span class="block text-[12px] text-faint">Every use must give a reason (the sign-in form asks; the CLI reads <code>FLOTILA_BREAK_GLASS</code>), sends <code>root_token_used</code> to the notification channels and names the reason in the audit log. Applies while an enabled admin user exists ({view.admins} now).</span>
            </span>
          </label>
        </div>
        {#if view.root_token === 'break_glass' && !view.root_token_restricted}
          <p class="mt-2 flex items-center gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="size-3.5" />No enabled admin user: the root token works fully until there is one.</p>
        {/if}
      </fieldset>

      <fieldset>
        <legend class="text-[13.5px] font-medium">Admin UI and API at {#if view.admin_domain}<span class="mono">{view.admin_domain}</span>{:else}flotila's domain{/if}</legend>
        {#if !view.admin_domain}
          <p class="mt-1 text-[12.5px] text-faint">flotila has no domain on the edge: it is reachable only on the private network (an SSH tunnel), whatever is set here.</p>
        {/if}
        <div class="mt-2 grid gap-2.5">
          <label class="flex items-start gap-2.5 text-[13px]">
            <input type="radio" class="mt-0.5 size-4" name="hd-access" value="all" bind:group={access} />
            <span>Everyone<span class="block text-[12px] text-faint">Anyone on the internet reaches the sign-in page.</span></span>
          </label>
          <label class="flex items-start gap-2.5 text-[13px]">
            <input type="radio" class="mt-0.5 size-4" name="hd-access" value="list" bind:group={access} />
            <span>Only these addresses<span class="block text-[12px] text-faint">An office, a VPN's exit, a bastion host.</span></span>
          </label>
          {#if access === 'list'}
            <div class="ml-6.5">
              <label class="sr-only" for="hd-list">Addresses and CIDR ranges</label>
              <textarea id="hd-list" class="input mono h-24 w-full max-w-md py-2 text-[12.5px]" bind:value={list} placeholder={'203.0.113.0/24\n198.51.100.7'} spellcheck="false" aria-invalid={!!listErr} aria-describedby="hd-list-hint"></textarea>
              <p id="hd-list-hint" class="mt-1 text-[12px] {listErr ? 'text-bad' : 'text-faint'}">{listErr || 'One per line, up to 20; IPv4 or IPv6.'}{#if !listErr && view.your_address}{' '}You are at <button type="button" class="mono text-accent hover:underline" onclick={() => (list = [...entries, view.your_address].join('\n'))} title="Add your address">{view.your_address}</button>.{/if}</p>
            </div>
          {/if}
          <label class="flex items-start gap-2.5 text-[13px]">
            <input type="radio" class="mt-0.5 size-4" name="hd-access" value="private" bind:group={access} />
            <span>Private networks only<span class="block text-[12px] text-faint">RFC 1918 and loopback addresses: through a VPN into the cluster's network or an SSH tunnel to an edge node.</span></span>
          </label>
        </div>
        {#if access !== 'all'}
          <p class="mt-2 text-[12px] text-faint">Still open from anywhere (they carry their own secret): <span class="mono">{view.open_paths.join(' ')}</span>. Edge sign-in and private status pages that sign in through flotila need the same access.</p>
        {/if}
        {#if view.edge_enforces === false && (access !== 'all' || view.admin_allow.length)}
          <p class="mt-2 flex items-start gap-1.5 text-[12.5px] text-warn"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />The running edge job predates this setting and does not enforce it: update the edge (Components page, or run bootstrap.sh again).</p>
        {/if}
      </fieldset>

      {#if view.outbound_classes}
        <fieldset>
          <legend class="text-[13.5px] font-medium">Outbound requests to private networks</legend>
          <p class="mt-1 text-[12.5px] text-faint">flotila never connects to loopback, link-local or cloud metadata addresses or to Nomad's and Consul's ports for addresses users give. Notification channels, SSO, Git connections, registries, secret stores and audit sinks may reach private networks; these may only when allowed here. <a class="text-accent hover:underline" href="https://flotila.dev/guide/hardening#outbound-requests" target="_blank" rel="noreferrer">Outbound requests</a></p>
          <div class="mt-2 grid gap-2.5">
            {#each view.outbound_classes as kind (kind)}
              <label class="flex items-start gap-2.5 text-[13px]">
                <input type="checkbox" class="mt-0.5 size-4" value={kind} bind:group={outbound} />
                <span>{outboundInfo[kind]?.[0] ?? kind}<span class="block text-[12px] text-faint">{outboundInfo[kind]?.[1] ?? ''}</span></span>
              </label>
            {/each}
          </div>
        </fieldset>
      {/if}

      <fieldset>
        <legend class="text-[13.5px] font-medium">Share links</legend>
        <label class="mt-2 flex items-start gap-2.5 text-[13px]">
          <input type="checkbox" class="mt-0.5 size-4" bind:checked={publicShares} />
          <span>Allow public share links<span class="block text-[12px] text-faint">Deployers may then make links to log, trace, deploy and error snapshots that open without a sign-in (secret values masked, expiring within 7 days). Off: every link needs a sign-in as a member of its project, also the public ones made while it was on. <a class="text-accent hover:underline" href="https://flotila.dev/guide/hardening#share-links" target="_blank" rel="noreferrer">Share links</a></span></span>
        </label>
      </fieldset>

      <div class="flex flex-wrap items-center gap-3">
        <button class="btn-primary h-9" disabled={saving || !changed || !!listErr}>{saving ? 'Saving…' : 'Save'}</button>
        <span class="text-[12px] text-faint">Locked out? On the first node: <code>bootstrap.sh --admin-allow off</code>.</span>
      </div>
    </form>
  {/if}
</section>

<Modal bind:open={lockoutOpen} title="Lock yourself out?">
  {#snippet children()}
    <p>{lockout}</p>
    <p class="mt-2">You would lose the admin UI from this address. The way back is <code>bootstrap.sh --admin-allow off</code> on the first node.</p>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost h-9" onclick={() => (lockoutOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger h-9" disabled={saving} onclick={() => put(true)}>{saving ? 'Saving…' : 'Save anyway'}</button>
  {/snippet}
</Modal>
